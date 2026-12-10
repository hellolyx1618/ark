"""运行配置：端口、角色、模型清单。"""
from __future__ import annotations

import os
import sys
from enum import Enum
from pathlib import Path

DEFAULT_PORT = 8970
DEFAULT_HOST = "127.0.0.1"  # 仅绑定回环地址，外部无法访问

# 锁定的向量维度（Qwen3-Embedding-0.6B-4bit-DWQ）。嵌入模型一旦建库不可更换。
EMBEDDING_DIM = 1024

# 人脸模型：insightface 2.1 + buffalo_l。512 维 ArcFace 向量一旦建库不可更换；
# 0.5 是 WebFace600K 上常用的余弦经验阈值，需按自己的照片集标定。
FACE_MODEL_ID = "insightface"
FACE_MODEL_PACKAGE = "buffalo_l"  # 本地目录名：<ARK_MODELS_DIR>/buffalo_l
FACE_EMBEDDING_DIM = 512
FACE_CLUSTER_THRESHOLD = 0.5
FACE_DET_SIZE = 640
FACE_MODEL_FILES = (
    "det_10g.onnx",
    "w600k_r50.onnx",
    "2d106det.onnx",
    "1k3d68.onnx",
    "genderage.onnx",
)
# 官方 model-zoo Release；ZIP 的 SHA-256 也来自该 Release（2026-12-10 核对）。
FACE_MODEL_URL = "https://github.com/deepinsight/insightface/releases/download/model-zoo/buffalo_l.zip"
FACE_MODEL_SHA256 = "80ffe37d8a5940d59a7384c201a2a38d4741f2f3c51eef46ebb28218a7b0ca2f"

# 锁定的权重精度：每个参数 4 位。精度不同，同一段文字得到的向量也不同，
# 所以它和 EMBEDDING_DIM 一样属于"建库后不可更换"的部分；加载时会据此核对权重文件。
EMBEDDING_WEIGHT_BITS = 4

# 随进程启动常驻的嵌入模型。名称里带上参数，与模型清单里其他模型的写法一致。
# 具体参数：
#   基座模型   Qwen/Qwen3-Embedding-0.6B，参数量 595,776,512（约 6 亿），Apache 2.0
#   权重       mlx-community/Qwen3-Embedding-0.6B-4bit-DWQ，已转换为 MLX 格式，约 335 MB
#   量化       每个参数 4 位，分组大小 64，DWQ（蒸馏式权重量化）
#   向量维度   1024
#   输入长度   模型上限 32768 token；单条文本按 8192 token 截断（见 EMBEDDING_MAX_TOKENS）
#   常驻内存   加载后进程的峰值内存约 0.7 GB
EMBEDDING_MODEL_ID = "Qwen3-Embedding-0.6B-4bit-DWQ"

# 单条文本的最大 token 数，与 Qwen3-Embedding 官方示例一致。
EMBEDDING_MAX_TOKENS = 8192

# 用户提问前附加的任务说明。Qwen3-Embedding 官方建议按任务定制说明、并用英文书写。
# 查询向量不落库，所以调整这句话不需要重建索引；但文档一侧不带任何说明，这一点不能改。
QUERY_INSTRUCTION = (
    "Given a question about a person's past, retrieve the personal memories "
    "(photos, videos and diary entries) that help answer the question"
)


def models_dir() -> Path:
    """模型文件的缓存目录。

    默认是应用数据目录下的 models/（打包后由 Go 侧按平台约定指定）；
    开发时可用环境变量 ARK_MODELS_DIR 改到别处。
    """
    if env := os.environ.get("ARK_MODELS_DIR"):
        return Path(env).expanduser()
    if sys.platform == "darwin":
        base = Path("~/Library/Application Support")
    elif sys.platform == "win32":
        base = Path(os.environ.get("LOCALAPPDATA", "~/AppData/Local"))
    else:
        base = Path(os.environ.get("XDG_DATA_HOME", "~/.local/share"))
    return base.expanduser() / "ark" / "models"


class Role(str, Enum):
    """二进制的启动角色。P0 只使用 ALL；拆分角色是保留的升级路径。"""

    ALL = "all"
    MLWORKER = "mlworker"
    EMBEDDER = "embedder"


class ModelKind(str, Enum):
    EMBEDDING = "embedding"
    VLM = "vlm"
    ASR = "asr"
    FACES = "faces"


class ModelSpec:
    """一个本地模型的静态描述。"""

    def __init__(
        self, model_id: str, kind: ModelKind, pinned: bool = False, repo: str | None = None
    ) -> None:
        self.id = model_id
        self.kind = kind
        # pinned 表示常驻：随进程启动载入，不参与空闲卸载，也不参与换挡。
        self.pinned = pinned
        # Hugging Face 上已转换为 MLX 格式的权重仓库；None 表示来源尚未确定，不能下载。
        self.repo = repo


# 当前定案的模型清单（见 docs/design.md §8）。
MODELS: dict[str, ModelSpec] = {
    spec.id: spec
    for spec in (
        # 6 亿参数，4 位 DWQ 量化，1024 维。参数明细见文件开头的 EMBEDDING_MODEL_ID。
        # 精度也是锁定的一部分：不同精度的向量不能混在同一个向量库里，见 EMBEDDING_WEIGHT_BITS。
        ModelSpec(
            EMBEDDING_MODEL_ID,
            ModelKind.EMBEDDING,
            pinned=True,
            repo="mlx-community/Qwen3-Embedding-0.6B-4bit-DWQ",
        ),
        # 看图说话的默认档：约 40 亿参数，4 位量化，权重约 3.1 GB，加载后峰值内存约 1.7 GB。
        ModelSpec("Qwen3-VL-4B-Instruct-4bit", ModelKind.VLM, repo="mlx-community/Qwen3-VL-4B-Instruct-4bit"),
        # 备选的高质量档：约 80 亿参数，4 位量化。权重仓库已确认存在，尚未下载和试跑。
        ModelSpec("Qwen3-VL-8B-Instruct-4bit", ModelKind.VLM, repo="mlx-community/Qwen3-VL-8B-Instruct-4bit"),
        ModelSpec("Qwen3-ASR-1.7B-5bit", ModelKind.ASR),
        # buffalo_l 不是 Hugging Face 仓库：model_store.download 按 model-zoo Release 处理。
        ModelSpec(FACE_MODEL_ID, ModelKind.FACES),
    )
}

DEFAULT_VLM = "Qwen3-VL-4B-Instruct-4bit"

# 单张照片送进模型前的最长边（像素）。手机照片通常有四千像素以上，缩小后单张描述约 3 秒，
# 不缩小则要近 40 秒，而两者的描述内容基本相同。
PHOTO_MAX_EDGE = 1600

# 描述的最大长度（token），以及每次最多尝试的次数：模型偶尔不按格式回答，重试一次。
CAPTION_MAX_TOKENS = 256
