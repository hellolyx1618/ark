"""HTTP 路由。接口契约见 docs/design.md §9。"""
from __future__ import annotations

import asyncio
import os
import resource
import subprocess
import sys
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


def _process_stats() -> schemas.ProcessStats:
    """读取当前进程 RSS、峰值 RSS 与累计 CPU 秒数；ps 不可用时回落到 resource 的峰值。"""
    usage = resource.getrusage(resource.RUSAGE_SELF)
    peak = usage.ru_maxrss
    cpu_seconds = usage.ru_utime + usage.ru_stime
    if sys.platform != "darwin":  # Linux 的 ru_maxrss 单位是 KB
        peak *= 1024
    try:
        out = subprocess.check_output(
            ["ps", "-o", "rss=", "-p", str(os.getpid())], text=True, timeout=1
        )
        rss = int(out.strip().splitlines()[-1]) * 1024
    except (OSError, ValueError, IndexError, subprocess.SubprocessError):
        rss = peak
    if rss <= 0:
        rss = peak
    return schemas.ProcessStats(
        rss_bytes=rss, peak_bytes=max(peak, rss), cpu_seconds=cpu_seconds
    )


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

    @health.get("/stats", response_model=schemas.ProcessStats)
    async def process_stats() -> schemas.ProcessStats:
        # ps 会短暂阻塞，放到线程里，避免占住事件循环。
        return await asyncio.to_thread(_process_stats)

    @health.get("/pid")
    async def process_id() -> dict[str, int]:
        # Go 侧接管外部已启动的 sidecar 时记录 PID，关闭时才能真正结束它。
        return {"pid": os.getpid()}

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

    @model_routes.post("/models/download", response_model=schemas.DownloadJobAccepted)
    async def download_model(req: schemas.ModelIDRequest) -> schemas.DownloadJobAccepted:
        """创建下载任务，立即返回 job_id；进度通过 GET /models/download/{job_id} 轮询。"""
        try:
            job_id = await models.start_download(req.model_id)
        except KeyError as exc:
            raise HTTPException(status_code=404, detail=f"未知的模型：{req.model_id}") from exc
        except ValueError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
        return schemas.DownloadJobAccepted(job_id=job_id, model_id=req.model_id)

    @model_routes.get("/models/download/{job_id}", response_model=schemas.DownloadJob)
    async def download_job(job_id: str) -> schemas.DownloadJob:
        try:
            return schemas.DownloadJob(**models.download_job(job_id))
        except KeyError as exc:
            raise HTTPException(status_code=404, detail=f"未知的下载任务：{job_id}") from exc

    @model_routes.post("/models/download/{job_id}/cancel", response_model=schemas.DownloadJob)
    async def cancel_download_job(job_id: str) -> schemas.DownloadJob:
        try:
            return schemas.DownloadJob(**await models.cancel_download(job_id))
        except KeyError as exc:
            raise HTTPException(status_code=404, detail=f"未知的下载任务：{job_id}") from exc

    @model_routes.post("/models/load", response_model=schemas.ModelInfo)
    async def load_model(req: schemas.ModelIDRequest) -> schemas.ModelInfo:
        try:
            info = await models.load(req.model_id)
        except KeyError as exc:
            raise HTTPException(status_code=404, detail=f"未知的模型：{req.model_id}") from exc
        except ModelNotDownloaded as exc:
            raise HTTPException(status_code=503, detail=str(exc)) from exc
        except ValueError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
        except RuntimeError as exc:
            raise HTTPException(status_code=409, detail=str(exc)) from exc
        return schemas.ModelInfo(**info)

    @model_routes.post("/models/unload", response_model=schemas.ModelInfo)
    async def unload_model(req: schemas.ModelIDRequest) -> schemas.ModelInfo:
        try:
            info = await models.unload(req.model_id)
        except KeyError as exc:
            raise HTTPException(status_code=404, detail=f"未知的模型：{req.model_id}") from exc
        except ValueError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
        return schemas.ModelInfo(**info)

    @model_routes.post("/models/switch")
    async def switch_model(req: schemas.ModelIDRequest) -> dict[str, Any]:
        raise _not_implemented("模型切换")

    return [health, embed, process, model_routes]
