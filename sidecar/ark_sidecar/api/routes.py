"""HTTP 路由。接口契约见 docs/design.md §9。"""
from __future__ import annotations

import asyncio
from pathlib import Path
from typing import Any

from fastapi import APIRouter, HTTPException, Response

from .. import schemas
from ..core.images import decode_thumbnail
from ..core.model_manager import ModelManager
from ..core.model_store import ModelNotDownloaded
from ..core.queues import OfflineQueue, OnlineQueue, QueueStopped
from ..workers.stations import FaceDetector


def _not_implemented(what: str) -> HTTPException:
    return HTTPException(status_code=501, detail=f"{what} 尚未实现")


def build_routers(
    online: OnlineQueue, offline: OfflineQueue, models: ModelManager, role: str
) -> list[APIRouter]:
    """组装全部路由。路由只做参数校验与入队，不直接执行模型计算。"""
    health = APIRouter()
    embed = APIRouter()
    process = APIRouter()
    model_routes = APIRouter()

    @health.get("/health", response_model=schemas.HealthResponse)
    async def health_check() -> schemas.HealthResponse:
        # 进程存活即返回 ok；嵌入模型是否可用看 embedding_loaded，Go 侧据此判断能否对话。
        return schemas.HealthResponse(role=role, embedding_loaded=models.embedding_loaded)

    @embed.post("/embed", response_model=schemas.EmbedResponse)
    async def embed_texts(req: schemas.EmbedRequest) -> schemas.EmbedResponse:
        if not models.embedding_loaded:
            raise HTTPException(status_code=503, detail="嵌入模型尚未就绪")
        if not req.texts:
            return schemas.EmbedResponse(vectors=[])
        try:
            # 在线队列：查询请求优先于建库写入。建库请求切成小批，查询可以在两批之间插队。
            if req.priority == OnlineQueue.INDEX and len(req.texts) > schemas.INDEX_CHUNK:
                vectors = []
                for i in range(0, len(req.texts), schemas.INDEX_CHUNK):
                    chunk = schemas.EmbedRequest(texts=req.texts[i : i + schemas.INDEX_CHUNK])
                    vectors += await online.submit(chunk, req.priority)
            else:
                vectors = await online.submit(req, req.priority)
        except QueueStopped as exc:
            raise HTTPException(status_code=503, detail="服务正在重启") from exc
        except ValueError as exc:
            raise HTTPException(status_code=422, detail=str(exc)) from exc
        return schemas.EmbedResponse(vectors=vectors)

    @process.post("/process/photo", response_model=schemas.ProcessPhotoResult)
    async def process_photo(req: schemas.ProcessPhotoRequest) -> schemas.ProcessPhotoResult:
        """描述一张照片，并解析 EXIF 拍摄时间与 GPS 位置。人脸和文字识别尚未接入。"""
        if not Path(req.path).is_file():
            raise HTTPException(status_code=404, detail=f"找不到照片：{req.path}")
        try:
            # 离线串行队列：同一时间只有一个重型模型在算。
            return await offline.submit(req)
        except QueueStopped as exc:
            raise HTTPException(status_code=503, detail="服务正在重启") from exc
        except ModelNotDownloaded as exc:
            raise HTTPException(status_code=503, detail=f"看图模型尚未下载：{exc}") from exc
        except RuntimeError as exc:
            raise HTTPException(status_code=409, detail=str(exc)) from exc
        except OSError as exc:
            raise HTTPException(status_code=422, detail=f"无法读取照片 {req.path}：{exc}") from exc
        except ValueError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc

    @process.post("/process/thumb")
    async def process_thumb(req: schemas.ThumbRequest) -> Response:
        """把本地照片解成 JPEG 缩略图，供 GUI 显示 HEIC 等格式。"""
        if not Path(req.path).is_file():
            raise HTTPException(status_code=404, detail=f"找不到照片：{req.path}")
        try:
            data = await asyncio.to_thread(decode_thumbnail, req.path, req.max_side)
        except OSError as exc:
            raise HTTPException(status_code=422, detail=f"无法读取照片 {req.path}：{exc}") from exc
        except ValueError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
        return Response(content=data, media_type="image/jpeg")

    @process.post("/process/video", response_model=schemas.ProcessVideoResult)
    async def process_video(req: schemas.ProcessVideoRequest) -> schemas.ProcessVideoResult:
        # 离线串行队列：抽帧去重 → 逐帧 VLM → 音轨转写。
        raise _not_implemented("视频加工")

    @process.post("/cluster/faces", response_model=schemas.ClusterFacesResponse)
    async def cluster_faces(req: schemas.ClusterFacesRequest) -> schemas.ClusterFacesResponse:
        """把一组脸部向量聚类；不需要加载 insightface 模型，只做向量运算。"""
        try:
            clusters = await asyncio.to_thread(
                FaceDetector.cluster_all, req.embeddings, req.threshold
            )
        except ValueError as exc:
            raise HTTPException(status_code=422, detail=str(exc)) from exc
        return schemas.ClusterFacesResponse(clusters=clusters)

    @model_routes.get("/models", response_model=list[schemas.ModelInfo])
    async def list_models() -> list[schemas.ModelInfo]:
        return [schemas.ModelInfo(**info) for info in models.list()]

    @model_routes.post("/models/download", response_model=schemas.ModelInfo)
    async def download_model(req: schemas.ModelIDRequest) -> schemas.ModelInfo:
        """下载一个模型的权重，完成后返回它的状态。

        契约里的进度（SSE）尚未实现：目前请求会一直挂起到下载结束。
        """
        try:
            info = await models.download(req.model_id)
        except KeyError as exc:
            raise HTTPException(status_code=404, detail=f"未知的模型：{req.model_id}") from exc
        except ValueError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
        return schemas.ModelInfo(**info)

    @model_routes.post("/models/switch")
    async def switch_model(req: schemas.ModelIDRequest) -> dict[str, Any]:
        raise _not_implemented("模型切换")

    return [health, embed, process, model_routes]
