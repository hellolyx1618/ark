"""用真实的 Qwen3-Embedding-0.6B-4bit-DWQ 检验向量化。

需要先安装 embedding 组的依赖并下载权重（见 README）；缺少任一项时整组测试跳过。
运行方式（sidecar 目录下）：pytest tests/test_embedder.py
"""
from __future__ import annotations

import math

import pytest

from ark_sidecar.config import EMBEDDING_DIM, EMBEDDING_MODEL_ID
from ark_sidecar.core import model_store

try:
    import mlx.core  # noqa: F401

    have_mlx = True
except ImportError:
    have_mlx = False

pytestmark = pytest.mark.skipif(
    not have_mlx or not model_store.is_downloaded(EMBEDDING_MODEL_ID),
    reason="需要 MLX 运行时和已下载的嵌入模型",
)


def cosine(a: list[float], b: list[float]) -> float:
    return sum(x * y for x, y in zip(a, b, strict=True))


@pytest.fixture(scope="module")
def embedder():
    from ark_sidecar.workers.stations import Embedder

    return Embedder.load(model_store.model_dir(EMBEDDING_MODEL_ID))


def test_vectors_are_unit_length_with_locked_dimension(embedder) -> None:
    vectors = embedder.embed(["海边日落", "公司年度财报"])
    assert len(vectors) == 2
    for v in vectors:
        assert len(v) == EMBEDDING_DIM
        assert math.isclose(math.sqrt(sum(x * x for x in v)), 1.0, abs_tol=1e-4)


def test_related_texts_are_closer(embedder) -> None:
    sunset, beach_evening, report = embedder.embed(["海边日落", "海滩的傍晚", "公司年度财报"])
    assert cosine(sunset, beach_evening) > cosine(sunset, report)


def test_query_instruction_keeps_query_close_to_relevant_memory(embedder) -> None:
    """查询按提问处理、文档原样处理时，相关的记忆排在无关的之前。"""
    query = embedder.embed(["找找和妈妈的合照"], query=True)[0]
    photos, report = embedder.embed(["青岛栈桥上和妈妈的合影", "本季度财务报告已归档"])
    assert cosine(query, photos) > cosine(query, report)


def test_batching_with_padding_matches_single_texts(embedder) -> None:
    """批量处理时左侧填充不能影响任何一条文本的结果。

    权重经过压缩，同一条文本放进不同形状的批次，结果本身就有约万分之一的差异
    （实测：无填充的批次 0.99984，有填充的批次 0.99980）；而填充未加屏蔽时会掉到 0.80。
    所以门槛取 0.999：既能发现填充泄漏，又不会被数值波动误报。
    """
    short = "海边日落"
    long = "那天傍晚我们在青岛的栈桥边散步，海风很大，妈妈把外套裹紧了，我们一直走到天黑才回去。"
    (single_short,) = embedder.embed([short])
    (single_long,) = embedder.embed([long])
    batched = embedder.embed([short, long])
    for name, single, padded in (("短", single_short, batched[0]), ("长", single_long, batched[1])):
        assert cosine(single, padded) > 0.999, f"{name}文本在批量处理时结果变了"


def test_query_and_plain_text_differ(embedder) -> None:
    plain = embedder.embed(["找找和妈妈的合照"])[0]
    query = embedder.embed(["找找和妈妈的合照"], query=True)[0]
    # 带上指令后是另一段文本，向量明显不同（远超数值波动的程度）。
    assert cosine(plain, query) < 0.99


def test_blank_text_is_rejected(embedder) -> None:
    for blank in ("", "   "):
        with pytest.raises(ValueError, match="文本为空"):
            embedder.embed([blank])
