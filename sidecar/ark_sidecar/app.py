"""FastAPI 应用的组装。"""
from __future__ import annotations

import asyncio
import logging
from contextlib import asynccontextmanager
from pathlib import Path
from typing import AsyncIterator, Callable

from fastapi import FastAPI

from .api.routes import build_routers
from .config import FACE_MODEL_ID, Role
from .core.exif import read_photo_metadata
from .core.images import register_image_codecs
from .core.model_manager import ModelManager
from .core.model_store import ModelNotDownloaded
from .core.queues import OfflineQueue, OnlineQueue
from .schemas import EmbedRequest, Face, ProcessPhotoRequest, ProcessPhotoResult
from .workers.stations import Captioner, Embedder, FaceDetector

log = logging.getLogger(__name__)


def create_app(
    role: Role = Role.ALL,
    models_dir: Path | None = None,
    embedding_loader: Callable[[Path], Embedder] | None = None,
    captioner_loader: Callable[[Path, str], Captioner] | None = None,
    face_detector_loader: Callable[[Path], FaceDetector] | None = None,
) -> FastAPI:
    """创建应用实例。

    进程启动时只加载 pinned 的 embedding 模型；VLM / ASR / insightface 等到用到才加载。
    models_dir 与三个 loader 供测试替换：前者指向临时的模型目录，后者返回不依赖
    MLX / insightface 的替身。
    """
    register_image_codecs()
    online = OnlineQueue()
    offline = OfflineQueue()
    models = ModelManager(models_dir, embedding_loader, captioner_loader, face_detector_loader)

    async def process_photo(req: ProcessPhotoRequest) -> ProcessPhotoResult:
        captioner = await models.acquire_captioner()
        caption, model_id = await asyncio.to_thread(captioner.caption, req.path)
        metadata = await asyncio.to_thread(read_photo_metadata, req.path)
        # 人脸是可选增强：模型没下载或检测失败时仍要完成照片描述与入库。
        faces: list[Face] = []
        try:
            detector = await models.acquire_face_detector()
            raw_faces = await asyncio.to_thread(detector.detect, req.path)
            faces = [Face(**face) for face in raw_faces]
        except ModelNotDownloaded:
            log.info("%s 尚未下载，本次跳人脸检测", FACE_MODEL_ID)
        except Exception:
            log.warning("%s：人脸检测失败，本次跳过", req.path, exc_info=True)
        return ProcessPhotoResult(
            caption=caption, faces=faces, ocr_text="", caption_model=model_id, **metadata
        )

    async def embed(req: EmbedRequest) -> list[list[float]]:
        assert models.embedder is not None  # 路由已确认模型就绪
        # "query" 是用户的提问，带上查询指令；"index" 是建库写入，原样向量化。
        return await asyncio.to_thread(
            models.embedder.embed, req.texts, query=req.priority == OnlineQueue.QUERY
        )

    @asynccontextmanager
    async def lifespan(app: FastAPI) -> AsyncIterator[None]:
        await online.start(embed)
        await offline.start(process_photo)
        try:
            await models.load_pinned()
        except ModelNotDownloaded as exc:
            log.warning("%s；在下载完成之前 /embed 不可用", exc)
        except Exception:
            log.exception("嵌入模型加载失败；/embed 不可用")
        try:
            yield
        finally:
            # 两个队列都会先做完正在执行的任务再退出；排队中的任务以 QueueStopped 结束。
            await models.close()
            await online.stop()
            await offline.stop()

    app = FastAPI(
        title="ark-sidecar",
        docs_url=None,
        redoc_url=None,
        openapi_url=None,
        lifespan=lifespan,
    )

    for router in build_routers(online, offline, models, role.value):
        app.include_router(router)

    return app
