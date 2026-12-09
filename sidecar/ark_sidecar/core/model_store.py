"""模型文件的下载与查找。"""
from __future__ import annotations

import hashlib
import shutil
import tempfile
import urllib.request
import zipfile
from pathlib import Path

from .. import config
from ..config import MODELS, ModelKind, ModelSpec
from ..config import models_dir as default_models_dir


class ModelNotDownloaded(Exception):
    """模型的权重文件不在本地。"""


def model_dir(model_id: str, root: Path | None = None) -> Path:
    """返回一个模型在本地的目录。"""
    base = default_models_dir() if root is None else root
    spec: ModelSpec = MODELS[model_id]
    if spec.kind is ModelKind.FACES:
        # insightface 按 <root>/models/<包名> 查找模型；root 就是 ARK_MODELS_DIR。
        return base / "models" / config.FACE_MODEL_PACKAGE
    return base / spec.id


def is_downloaded(model_id: str, root: Path | None = None) -> bool:
    """目录里已有完整的权重文件，才算下载完成。

    下载中途的文件落在临时目录里，不会被当成交付物。Qwen 权重以 config.json
    加 safetensors 为交付物；insightface 则是 Buffalo 模型包里的 ONNX 文件。
    """
    d = model_dir(model_id, root)
    if MODELS[model_id].kind is ModelKind.FACES:
        return all((d / name).is_file() for name in config.FACE_MODEL_FILES)
    return (d / "config.json").is_file() and any(d.glob("*.safetensors"))


def download(model_id: str, root: Path | None = None) -> Path:
    """下载一个模型的全部文件，返回本地目录。这是阻塞调用，应放到线程里执行。"""
    spec: ModelSpec = MODELS[model_id]
    if spec.kind is ModelKind.FACES:
        return _download_face_pack(root)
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


def _download_face_pack(root: Path | None) -> Path:
    """下载并校验 insightface 的 Buffalo 模型包，解压到 insightface 约定目录。"""
    target = model_dir(config.FACE_MODEL_ID, root)
    with tempfile.TemporaryDirectory(prefix="ark-face-") as tmp:
        archive = Path(tmp) / f"{config.FACE_MODEL_PACKAGE}.zip"
        _download_file(config.FACE_MODEL_URL, archive, config.FACE_MODEL_SHA256)
        staging = target.parent / f".{target.name}-installing"
        if staging.exists():
            shutil.rmtree(staging)
        staging.mkdir(parents=True)
        try:
            _extract_zip(archive, staging)
            if not all((staging / name).is_file() for name in config.FACE_MODEL_FILES):
                raise ValueError(f"模型包缺少必需文件：{config.FACE_MODEL_PACKAGE}")
            target.parent.mkdir(parents=True, exist_ok=True)
            if target.exists():
                shutil.rmtree(target)
            staging.rename(target)
        except BaseException:
            shutil.rmtree(staging, ignore_errors=True)
            raise
    return target


def _download_file(url: str, dest: Path, sha256: str) -> None:
    """下载文件并核对 SHA-256；网络抖动会重试，不匹配时不留下部分文件。"""
    request = urllib.request.Request(url, headers={"User-Agent": "ark-sidecar/0.1"})
    for attempt in range(3):
        digest = hashlib.sha256()
        try:
            with urllib.request.urlopen(request, timeout=300) as response, dest.open("wb") as out:
                while chunk := response.read(1024 * 1024):
                    digest.update(chunk)
                    out.write(chunk)
        except TimeoutError:
            if attempt == 2:
                raise
            continue
        if digest.hexdigest() == sha256.lower():
            return
        mismatch = digest.hexdigest()
        break
    dest.unlink(missing_ok=True)
    raise ValueError(f"模型包校验失败：期望 SHA-256 {sha256}，实际 {mismatch}")


def _extract_zip(archive: Path, target: Path) -> None:
    """解压模型包；若所有文件都在同一顶层目录里，则去掉那一层。"""
    with zipfile.ZipFile(archive) as zf:
        names = [name for name in zf.namelist() if not name.endswith("/")]
        if not names:
            raise ValueError("模型包为空")
        tops = {name.split("/")[0] for name in names}
        prefix = next(iter(tops)) + "/" if len(tops) == 1 else ""
        for info in zf.infolist():
            if info.is_dir():
                continue
            name = info.filename
            if prefix and name.startswith(prefix):
                name = name[len(prefix) :]
            parts = Path(name).parts
            if not name or name.startswith("/") or ".." in parts:
                continue
            out = target.joinpath(*parts)
            out.parent.mkdir(parents=True, exist_ok=True)
            with zf.open(info) as src, out.open("wb") as dst:
                shutil.copyfileobj(src, dst)
