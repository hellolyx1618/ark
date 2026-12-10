"""API 的请求与响应模型。字段名与 Go 侧 internal/sidecar/client.go 保持一致。"""
from __future__ import annotations

from datetime import datetime
from typing import Literal

from pydantic import BaseModel, Field

from .config import FACE_CLUSTER_THRESHOLD, FACE_EMBEDDING_DIM

# 一次 /embed 请求最多包含的文本条数。
MAX_TEXTS_PER_REQUEST = 64

# 建库写入按这个条数切成小批，逐批进入在线队列。
# 正在执行的一批无法被打断，所以批越小，后到的查询等待的时间越短。
INDEX_CHUNK = 8


class EmbedRequest(BaseModel):
    texts: list[str] = Field(max_length=MAX_TEXTS_PER_REQUEST)
    # "query"：用户提问，高优先，文本会带上查询指令前缀；
    # "index"：建库写入，低优先，文本原样向量化。
    priority: Literal["query", "index"] = "query"


class EmbedResponse(BaseModel):
    vectors: list[list[float]]


class ProcessPhotoRequest(BaseModel):
    path: str
    item_id: int


class ThumbRequest(BaseModel):
    path: str
    max_side: int = Field(default=320, ge=16, le=2048)


class Face(BaseModel):
    cluster_id: int = -1  # 检测时未知，由 Go 侧聚类后回填
    box: list[int] = Field(min_length=4, max_length=4)  # x, y, w, h
    embedding: list[float] = Field(
        min_length=FACE_EMBEDDING_DIM, max_length=FACE_EMBEDDING_DIM
    )


class ProcessPhotoResult(BaseModel):
    caption: str
    faces: list[Face]
    ocr_text: str = ""
    caption_model: str
    taken_at: datetime | None = None
    latitude: float | None = None
    longitude: float | None = None


class ProcessVideoRequest(BaseModel):
    path: str
    item_id: int


class FrameDesc(BaseModel):
    ts: float  # 秒
    caption: str


class TranscriptSegment(BaseModel):
    start: float
    end: float
    text: str


class ProcessVideoResult(BaseModel):
    frames: list[FrameDesc]
    transcript: list[TranscriptSegment]


class ClusterFacesRequest(BaseModel):
    embeddings: list[list[float]]
    threshold: float = Field(default=FACE_CLUSTER_THRESHOLD, ge=0, le=1)


class ClusterFacesResponse(BaseModel):
    clusters: list[int]


class ModelIDRequest(BaseModel):
    model_id: str


class ModelInfo(BaseModel):
    id: str
    kind: str  # embedding | vlm | asr | faces
    loaded: bool = False
    pinned: bool = False
    downloaded: bool = False


class HealthResponse(BaseModel):
    status: str = "ok"  # ok | starting
    role: str
    embedding_loaded: bool = False
