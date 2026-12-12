"""模型生命周期管理。

两类生命周期（见 docs/design.md §3）：
- pinned：Qwen3-Embedding-0.6B-4bit-DWQ，随进程启动载入，永不卸载，不参与换挡
- 按需：VLM / ASR / insightface，用到才加载；同一时间只允许一个 VLM 常驻

下载也在本模块管理：请求只创建后台任务，REST轮询任务状态。
"""
from __future__ import annotations

import asyncio
import gc
import logging
import threading
import uuid
from dataclasses import dataclass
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


@dataclass
class _DownloadJob:
    """一次权重下载任务的可轮询状态。"""

    id: str
    model_id: str
    status: str = "downloading"  # downloading | downloaded | download_failed
    error: str = ""
    progress: int = 0  # 0-100；总字节未知时保持 0，由 UI 显示不确定进度
    downloaded_bytes: int = 0
    total_bytes: int = 0


class ModelManager:
    """跟踪各模型的加载与下载状态，并串行化模型的加载。"""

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
        self._download_gate = asyncio.Lock()
        self._downloads: dict[str, _DownloadJob] = {}
        self._download_tasks: dict[str, asyncio.Task[None]] = {}
        self._download_stops: dict[str, threading.Event] = {}
        self._download_status: dict[str, str] = {}
        self._loading: set[str] = set()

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

    async def start_download(self, model_id: str) -> str:
        """创建下载任务并立即返回 job_id；同一个模型在下载中时复用原任务。"""
        spec: ModelSpec = MODELS[model_id]
        if spec.repo is None and spec.kind is not ModelKind.FACES:
            raise ValueError(f"{model_id} 的权重来源尚未确定，不能下载")
        if not spec.enabled:
            raise ValueError(f"{model_id} 未启用：{spec.reason}")

        async with self._download_gate:
            for job in self._downloads.values():
                if job.model_id == model_id and job.status == "downloading":
                    return job.id
            job = _DownloadJob(id=uuid.uuid4().hex, model_id=model_id)
            self._downloads[job.id] = job
            self._download_stops[job.id] = threading.Event()
            self._download_status[model_id] = "downloading"
            task = asyncio.create_task(self._run_download(job))
            self._download_tasks[job.id] = task
            task.add_done_callback(lambda _task, jid=job.id: self._download_tasks.pop(jid, None))
            return job.id

    async def _run_download(self, job: _DownloadJob) -> None:
        # 下载是阻塞的，放到线程里；不持 _gate，避免挡住模型加载与其他下载。
        def report(downloaded: int, total: int) -> None:
            job.downloaded_bytes = max(0, downloaded)
            job.total_bytes = max(0, total)
            if total > 0:
                job.progress = min(99, int(job.downloaded_bytes * 100 / total))

        try:
            await asyncio.to_thread(
                model_store.download,
                job.model_id,
                self._root,
                report,
                self._download_stops.get(job.id),
            )
        except model_store.DownloadCancelled:
            job.status = "download_cancelled"
            job.error = "下载已取消"
            self._download_status[job.model_id] = "download_cancelled"
        except asyncio.CancelledError:
            if job.status != "download_cancelled":
                job.status = "download_cancelled"
                job.error = "下载已取消"
                self._download_status[job.model_id] = "download_cancelled"
            raise
        except Exception as exc:
            if job.status == "download_cancelled":
                return
            job.status = "download_failed"
            job.error = str(exc)
            self._download_status[job.model_id] = "download_failed"
            log.warning("下载 %s 失败：%s", job.model_id, exc)
        else:
            if job.status == "download_cancelled":
                return
            job.status = "downloaded"
            job.progress = 100
            self._download_status[job.model_id] = "downloaded"

    def download_job(self, job_id: str) -> dict[str, Any]:
        """返回一次下载任务的当前状态。"""
        job = self._downloads[job_id]
        return {
            "job_id": job.id,
            "model_id": job.model_id,
            "status": job.status,
            "error": job.error,
            "progress": job.progress,
            "downloaded_bytes": job.downloaded_bytes,
            "total_bytes": job.total_bytes,
        }

    async def cancel_download(self, job_id: str) -> dict[str, Any]:
        """取消一个下载任务；已完整下载的文件保留，未完成文件由下载库清理。"""
        job = self._downloads[job_id]
        if job.status == "downloading":
            stop = self._download_stops.get(job_id)
            if stop is not None:
                stop.set()
            job.status = "download_cancelled"
            job.error = "下载已取消"
            self._download_status[job.model_id] = "download_cancelled"
        return self.download_job(job_id)

    def download_status(self, model_id: str) -> str:
        """返回模型最近一次的下载状态，磁盘事实优先。"""
        if model_store.is_downloaded(model_id, self._root):
            return "downloaded"
        status = self._download_status.get(model_id)
        if status in ("downloading", "download_failed", "download_cancelled"):
            return status
        return "not_downloaded"

    def runtime_status(self, spec: ModelSpec) -> str:
        """返回模型当前的运行状态，与下载状态分开。"""
        if spec.kind is ModelKind.ASR:
            return "unsupported"
        if spec.id in self._loading:
            return "loading"
        if not self.is_loaded(spec):
            return "unloaded"
        if spec.kind is ModelKind.VLM and spec.id == DEFAULT_VLM:
            return "active"
        return "loaded"

    def list(self) -> list[dict[str, Any]]:
        return [self.info(model_id) for model_id in MODELS]

    def info(self, model_id: str) -> dict[str, Any]:
        """返回一个模型的状态，供 GET /models 使用。"""
        spec: ModelSpec = MODELS[model_id]
        return {
            "id": spec.id,
            "kind": spec.kind.value,
            "label": spec.label,
            "group": spec.group,
            "default": spec.default,
            "selectable": spec.selectable,
            "enabled": spec.enabled,
            "reason": spec.reason,
            "loaded": self.is_loaded(spec),
            "pinned": spec.pinned,
            "downloaded": model_store.is_downloaded(spec.id, self._root),
            "download_status": self.download_status(spec.id),
            "runtime_status": self.runtime_status(spec),
        }

    def is_loaded(self, spec: ModelSpec) -> bool:
        if spec.kind is ModelKind.EMBEDDING:
            return self._embedder is not None
        if spec.kind is ModelKind.VLM:
            return self._captioner is not None and self._captioner.model_id == spec.id
        if spec.kind is ModelKind.FACES:
            return self._face_detector is not None
        return False

    async def load(self, model_id: str) -> dict[str, Any]:
        """按模型种类加载；embedding 是 pinned，ASR 在转写端点完成前不支持。"""
        spec: ModelSpec = MODELS[model_id]
        if spec.kind is ModelKind.ASR:
            raise ValueError(f"{model_id} 的转写功能尚未接入，不能加载")
        if not spec.enabled:
            raise ValueError(f"{model_id} 未启用：{spec.reason}")
        self._loading.add(model_id)
        try:
            if spec.kind is ModelKind.EMBEDDING:
                await self.load_pinned()
            elif spec.kind is ModelKind.VLM:
                await self.acquire_captioner(model_id)
            elif spec.kind is ModelKind.FACES:
                await self.acquire_face_detector()
        finally:
            self._loading.discard(model_id)
        return self.info(model_id)

    async def unload(self, model_id: str) -> dict[str, Any]:
        """卸载按需模型并释放内存；pinned embedding 与 ASR 不允许卸载。"""
        spec: ModelSpec = MODELS[model_id]
        if spec.kind is ModelKind.EMBEDDING:
            raise ValueError(f"{model_id} 是常驻模型，不能卸载")
        if spec.kind is ModelKind.ASR:
            raise ValueError(f"{model_id} 的转写功能尚未接入，不能卸载")
        async with self._gate:
            if spec.kind is ModelKind.VLM:
                if self._captioner is not None and self._captioner.model_id == model_id:
                    self._captioner = None
            elif spec.kind is ModelKind.FACES:
                self._face_detector = None
        # 权重由 MLX/insightface 持有，置空后再做一次回收，确保内存尽快归还。
        gc.collect()
        return self.info(model_id)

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

    async def close(self) -> None:
        """进程退出前取消未完成的下载任务。"""
        for stop in self._download_stops.values():
            stop.set()
        tasks = list(self._download_tasks.values())
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)
