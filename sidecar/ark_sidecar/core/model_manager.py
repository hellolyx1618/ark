"""模型生命周期管理。

两类生命周期（见 docs/design.md §3）：
- pinned：Qwen3-Embedding-0.6B-4bit-DWQ，随进程启动载入，永不卸载，不参与换挡
- 按需：VLM / ASR / insightface，用到才加载；同一时间只允许一个 VLM 常驻
"""
from __future__ import annotations

import asyncio
import logging
from pathlib import Path
from typing import Any, Callable

from ..config import (
    DEFAULT_VLM,
    EMBEDDING_MODEL_ID,
    FACE_MODEL_ID,
    MODELS,
    ModelKind,
    ModelSpec,
)
from ..workers.stations import Captioner, Embedder, FaceDetector
from . import model_store

log = logging.getLogger(__name__)


class ModelManager:
    """跟踪各模型的加载状态，并串行化模型的加载与切换。"""

    def __init__(
        self,
        models_dir: Path | None = None,
        embedding_loader: Callable[[Path], Embedder] | None = None,
        captioner_loader: Callable[[Path, str], Captioner] | None = None,
        face_detector_loader: Callable[[Path], FaceDetector] | None = None,
    ) -> None:
        self._root = models_dir
        # 加载嵌入模型的函数；测试会换成一个不依赖 MLX 的替身。
        self._embedding_loader = embedding_loader or Embedder.load
        # 加载视觉模型的函数；测试同样会换成替身。
        self._captioner_loader = captioner_loader or Captioner.load
        # 加载人脸模型的函数；测试会换成不依赖 insightface 的替身。
        self._face_detector_loader = face_detector_loader or FaceDetector.load
        self._embedder: Embedder | None = None
        self._captioner: Captioner | None = None
        self._face_detector: FaceDetector | None = None
        self._gate = asyncio.Lock()

    @property
    def embedder(self) -> Embedder | None:
        """常驻的嵌入模型；尚未加载（或加载失败）时为 None。"""
        return self._embedder

    @property
    def embedding_loaded(self) -> bool:
        return self.embedder is not None

    async def load_pinned(self) -> None:
        """加载 pinned 的 embedding 模型。进程启动时调用。

        权重尚未下载时抛出 ModelNotDownloaded：进程继续提供 /health 与 /models/download，
        但 /embed 不可用。加载失败时不保留半加载的实例。
        """
        async with self._gate:
            if self._embedder is not None:
                return
            if not model_store.is_downloaded(EMBEDDING_MODEL_ID, self._root):
                raise model_store.ModelNotDownloaded(f"{EMBEDDING_MODEL_ID} 尚未下载")
            # 加载是阻塞的（读取并求值权重），放到线程里，不卡住事件循环。
            embedder = await asyncio.to_thread(
                self._embedding_loader, model_store.model_dir(EMBEDDING_MODEL_ID, self._root)
            )
            self._embedder = embedder

    async def download(self, model_id: str) -> dict[str, Any]:
        """下载一个模型的权重并返回它的最新状态。"""
        async with self._gate:
            await asyncio.to_thread(model_store.download, model_id, self._root)
        return self.info(model_id)

    def list(self) -> list[dict[str, Any]]:
        return [self.info(model_id) for model_id in MODELS]

    def info(self, model_id: str) -> dict[str, Any]:
        """返回一个模型的状态，供 GET /models 使用。"""
        spec: ModelSpec = MODELS[model_id]
        return {
            "id": spec.id,
            "kind": spec.kind.value,
            "loaded": self.is_loaded(spec),
            "pinned": spec.pinned,
            "downloaded": model_store.is_downloaded(spec.id, self._root),
        }

    def is_loaded(self, spec: ModelSpec) -> bool:
        if spec.kind is ModelKind.EMBEDDING:
            return self._embedder is not None
        if spec.kind is ModelKind.VLM:
            return self._captioner is not None and self._captioner.model_id == spec.id
        if spec.kind is ModelKind.FACES:
            return self._face_detector is not None
        return False

    async def acquire_captioner(self, model_id: str = DEFAULT_VLM) -> Captioner:
        """获取看图说话的模型，尚未加载时先加载。

        同一时间只允许一个 VLM 常驻：另一个档位已经加载时抛出 RuntimeError，
        切换档位要等换挡功能实现（见 switch_vlm）。权重尚未下载时抛出 ModelNotDownloaded。
        """
        spec = MODELS[model_id]
        if spec.kind is not ModelKind.VLM:
            raise ValueError(f"{model_id} 不是视觉模型，不能用来描述照片")
        async with self._gate:
            if self._captioner is not None:
                if self._captioner.model_id == model_id:
                    return self._captioner
                raise RuntimeError(
                    f"{self._captioner.model_id} 已加载，不能同时加载 {model_id}；请先切换档位"
                )
            if not model_store.is_downloaded(model_id, self._root):
                raise model_store.ModelNotDownloaded(f"{model_id} 尚未下载")
            # 首次加载要读取约 3 GB 的权重，放到线程里，不卡住事件循环。
            self._captioner = await asyncio.to_thread(
                self._captioner_loader, model_store.model_dir(model_id, self._root), model_id
            )
            return self._captioner

    async def acquire_face_detector(self) -> FaceDetector:
        """获取人脸检测器，尚未加载时先加载。

        人脸模型与 VLM 不互斥，但同样要用到才加载。模型包尚未下载时抛出
        ModelNotDownloaded；照片导入会跳过人脸检测而不中断。
        """
        async with self._gate:
            if self._face_detector is not None:
                return self._face_detector
            if not model_store.is_downloaded(FACE_MODEL_ID, self._root):
                raise model_store.ModelNotDownloaded(f"{FACE_MODEL_ID} 的人脸模型尚未下载")
            self._face_detector = await asyncio.to_thread(
                self._face_detector_loader, model_store.model_dir(FACE_MODEL_ID, self._root)
            )
            return self._face_detector

    async def switch_vlm(self, model_id: str) -> None:
        """切换 VLM 档位：只允许在 VLM 之间切换，且先卸载旧的再加载新的。"""
        spec = MODELS[model_id]
        if spec.kind is not ModelKind.VLM:
            raise ValueError(f"{model_id} 不是 VLM，不能通过换挡切换")
        raise NotImplementedError
