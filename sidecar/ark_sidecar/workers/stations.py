"""加工管线的六个工位（见 docs/design.md §5）。

Embedder 与 Captioner 已实现；其余各类只声明职责与输入输出，方法体在 M1 起分步实现：
  Embedder      Qwen3-Embedding-0.6B-4bit-DWQ   文本 → 向量（pinned 常驻）
  Captioner     Qwen3-VL-4B/8B-Instruct-4bit   照片 / 视频帧 → 中文画面描述
  Transcriber   Qwen3-ASR-1.7B         音轨 → 带时间戳的文字稿
  FaceDetector  insightface            人脸 → 脸部向量 → 人物簇
  OCR           macOS Vision           照片内文字
"""
from __future__ import annotations

import json
from pathlib import Path

from ..config import (
    CAPTION_MAX_TOKENS,
    DEFAULT_VLM,
    EMBEDDING_DIM,
    EMBEDDING_MAX_TOKENS,
    EMBEDDING_WEIGHT_BITS,
    PHOTO_MAX_EDGE,
    QUERY_INSTRUCTION,
)


def weight_bits(model_path: Path) -> int | None:
    """读取权重配置里记录的每个参数的位数；未压缩的权重返回 None。"""
    config = json.loads((model_path / "config.json").read_text(encoding="utf-8"))
    quantization = config.get("quantization")
    return quantization.get("bits") if quantization else None


def describe_bits(bits: int | None) -> str:
        return f"{bits} 位" if bits else "未压缩"


class Embedder:
    """文本向量化。模型 pinned 常驻，实例随进程启动创建、永不卸载。

    向量化的方式与 Qwen3-Embedding 官方示例一致：查询带一句任务说明，文档不带；
    左侧填充后取每个序列最后一个 token 的隐藏状态，再做 L2 归一化。
    这是同步的阻塞调用，由在线队列的 worker 放到线程里执行。
    """

    def __init__(self, model, tokenizer, max_tokens: int = EMBEDDING_MAX_TOKENS) -> None:
        self._model = model
        self._tokenizer = tokenizer
        self._max_tokens = max_tokens

    @classmethod
    def load(cls, model_path: Path) -> Embedder:
        """从本地目录加载权重。MLX 与 mlx-lm 只在真正加载模型时才导入。

        加载前核对权重精度：把另一个精度的权重放进目录，会生成与已有向量库不兼容的向量。
        """
        bits = weight_bits(model_path)
        if bits != EMBEDDING_WEIGHT_BITS:
            raise ValueError(
                f"{model_path} 的权重精度是 {describe_bits(bits)}，与锁定的 {EMBEDDING_WEIGHT_BITS} 位不符"
            )
        from mlx_lm.utils import load

        model, tokenizer = load(str(model_path))
        model.eval()
        if model.model.args.hidden_size != EMBEDDING_DIM:
            raise ValueError(
                f"{model_path} 的向量维度是 {model.model.args.hidden_size}，"
                f"与锁定的 {EMBEDDING_DIM} 维不符"
            )
        return cls(model, tokenizer)

    def embed(self, texts: list[str], *, query: bool = False) -> list[list[float]]:
        """把一批文本变成单位向量。query 为 True 时按用户提问处理。"""
        if not texts:
            return []
        import mlx.core as mx

        prepared = [self._format(t, query) for t in texts]
        if any(not t.strip() for t in texts):
            raise ValueError("文本为空，无法向量化")
        encoded = [
            self._tokenizer.encode(t, truncation=True, max_length=self._max_tokens) for t in prepared
        ]

        pad_id = self._tokenizer.pad_token_id
        if pad_id is None:
            pad_id = self._tokenizer.eos_token_id
        width = max(len(ids) for ids in encoded)
        input_ids = mx.array([[pad_id] * (width - len(ids)) + ids for ids in encoded])
        valid = mx.array([[False] * (width - len(ids)) + [True] * len(ids) for ids in encoded])

        hidden = self._hidden_states(input_ids, valid)
        vectors = hidden[:, -1, :].astype(mx.float32)
        vectors = vectors / mx.sqrt(mx.sum(vectors * vectors, axis=-1, keepdims=True))
        mx.eval(vectors)
        return vectors.tolist()

    @staticmethod
    def _format(text: str, query: bool) -> str:
        if not query:
            return text
        return f"Instruct: {QUERY_INSTRUCTION}\nQuery:{text}"

    def _hidden_states(self, input_ids, valid):
        """跑一遍Transformer，返回最后一层归一化后的隐藏状态，形状 (批, 序列长, 维度)。"""
        import mlx.core as mx
        from mlx_lm.models.base import create_causal_mask

        core = self._model.model
        length = input_ids.shape[1]
        hidden = core.embed_tokens(input_ids)
        if length == 1:
            mask = None
        else:
            # True 表示可以关注：只能看当前位置及之前的真实 token，看不到左侧的填充。
            left_padding = mx.sum(~valid, axis=-1).astype(mx.int32)
            mask = create_causal_mask(length, left_padding=left_padding)
            # 填充位置的查询行整行放开：它们的结果会被丢弃，但不能让整行都被屏蔽。
            mask = mask | ~valid[:, None, :, None]
        for layer in core.layers:
            hidden = layer(hidden, mask, None)
        return core.norm(hidden)


class Captioner:
    """看图说话。同一时间只有一个 VLM 档位（4B 或 8B）在内存中。

    描述里要写明照片的类型或场合（如婚纱照、毕业合影），因为用户回忆时常说"我的结婚照"，
    而不会复述画面细节；只描述画面而不点明场合的照片，按这类问句会检索不到。
    看不出场合时不写，避免编造。

    这是同步的阻塞调用，由离线队列的 worker 放到线程里执行。
    """

    PROMPT = (
        "用两到三句话描述这张照片，供日后按内容检索：拍到了什么场景和主体，人物在做什么，"
        "以及画面里能看出的时间、地点线索（例如日落、海边、雪地、招牌上的文字）。"
        "如果从服装、布置等线索能看出这是什么类型或场合的照片（例如婚纱照、婚礼、毕业合影、旅行留念），"
        "在最后一句写明；看不出来就不要写。"
        "只写画面里确实可见的内容，不要猜测人物的身份，也不要给出照片之外的信息。"
        "直接写描述，不要加标题。"
    )

    def __init__(self, model, processor, config, model_id: str = DEFAULT_VLM, max_edge: int = PHOTO_MAX_EDGE) -> None:
        self._model = model
        self._processor = processor
        self._config = config
        self.model_id = model_id
        self._max_edge = max_edge

    @classmethod
    def load(cls, model_path: Path, model_id: str = DEFAULT_VLM) -> Captioner:
        """从本地目录加载权重。MLX、mlx-vlm 与 Pillow 只在真正加载模型时才导入。"""
        from mlx_vlm.utils import load as load_vlm
        from mlx_vlm.utils import load_config

        model, processor = load_vlm(str(model_path))
        model.eval()
        return cls(model, processor, load_config(str(model_path)), model_id)

    @staticmethod
    def fit(source, max_edge: int = PHOTO_MAX_EDGE):
        """按拍摄方向摆正，并缩小到最长边不超过 max_edge；小图保持原样。"""
        from PIL import Image, ImageOps

        image = ImageOps.exif_transpose(source).convert("RGB")
        image.thumbnail((max_edge, max_edge))
        return image

    def caption(self, image_path: str) -> tuple[str, str]:
        """返回 (画面描述, 生成描述所用模型名)。"""
        from mlx_vlm import generate
        from mlx_vlm.prompt_utils import apply_chat_template
        from PIL import Image

        with Image.open(image_path) as source:
            image = self.fit(source, self._max_edge)
            prompt = apply_chat_template(self._processor, self._config, self.PROMPT, num_images=1)
            # 温度设为 0：同一张照片每次得到相同的描述。
            output = generate(
                self._model, self._processor, prompt, [image],
                max_tokens=CAPTION_MAX_TOKENS, temperature=0, verbose=False,
            )
        text = (output.text if hasattr(output, "text") else str(output)).strip()
        if not text:
            raise ValueError(f"{image_path}：模型没有生成描述")
        return text, self.model_id


class Transcriber:
    """语音转文字。长音频按窗口分块后拼接。"""

    async def transcribe(self, audio_path: str) -> list[dict]:
        """返回 [{"start": 秒, "end": 秒, "text": 文本}, ...]。"""
        raise NotImplementedError


class FaceDetector:
    """人脸检测与聚类。聚类结果写入人物簇，由用户在界面上改名。"""

    async def detect(self, image_path: str) -> list[dict]:
        """返回 [{"cluster_id": int, "box": [x, y, w, h]}, ...]。"""
        raise NotImplementedError

    async def cluster_all(self) -> list[dict]:
        raise NotImplementedError


class OCR:
    """照片内文字识别。默认 macOS Vision；备胎 RapidOCR（仅在 Vision 表现不佳时启用）。"""

    async def recognize(self, image_path: str) -> str:
        raise NotImplementedError
