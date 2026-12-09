"""模型文件的下载与查找。"""
from __future__ import annotations

from pathlib import Path

from ..config import MODELS, ModelSpec
from ..config import models_dir as default_models_dir


class ModelNotDownloaded(Exception):
    """模型的权重文件不在本地。"""


def model_dir(model_id: str, root: Path | None = None) -> Path:
    """返回一个模型在本地的目录。"""
    base = default_models_dir() if root is None else root
    return base / MODELS[model_id].id


def is_downloaded(model_id: str, root: Path | None = None) -> bool:
    """目录里已有配置和至少一个权重文件，才算下载完成。

    下载中途的文件落在目录内的缓存子目录里，不会被当成交付物。
    """
    d = model_dir(model_id, root)
    return (d / "config.json").is_file() and any(d.glob("*.safetensors"))


def download(model_id: str, root: Path | None = None) -> Path:
    """下载一个模型的全部文件，返回本地目录。这是阻塞调用，应放到线程里执行。"""
    spec: ModelSpec = MODELS[model_id]
    if spec.repo is None:
        raise ValueError(f"{model_id} 的权重来源尚未确定，不能下载")

    from huggingface_hub import snapshot_download

    return Path(
        snapshot_download(
            repo_id=spec.repo,
            local_dir=model_dir(model_id, root),
            allow_patterns=["*.json", "*.safetensors", "*.txt", "*.jinja"],
        )
    )
