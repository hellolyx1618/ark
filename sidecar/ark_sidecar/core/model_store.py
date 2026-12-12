"""模型文件的下载与查找。"""
from __future__ import annotations

import hashlib
import shutil
import tempfile
import time
import urllib.request
import zipfile
from pathlib import Path
from threading import Event, Lock, Thread
from typing import Callable

from .. import config
from ..config import MODELS, ModelKind, ModelSpec
from ..config import models_dir as default_models_dir

DOWNLOAD_PATTERNS = ["*.json", "*.safetensors", "*.txt", "*.jinja"]
DOWNLOAD_SUFFIXES = {".json", ".safetensors", ".txt", ".jinja"}
HF_DISK_SAMPLE_INTERVAL = 0.1
HF_INCOMPLETE_MTIME_GRACE = 2.0


class ModelNotDownloaded(Exception):
    """模型的权重文件不在本地。"""


class DownloadCancelled(Exception):
    """用户取消下载；已完整下载的文件保留，未完成文件由下载库清理。"""


class _DownloadProgress:
    """把字节进度收敛为单调、封顶的 (已下载字节, 总字节) 通知。"""

    def __init__(self, progress: Callable[[int, int], None] | None, total: int = 0) -> None:
        self._progress = progress
        self._total = max(0, total)
        self._chunk_bytes = 0
        self._absolute_bytes = 0
        self._last_reported = 0
        self._mu = Lock()

    def set_total(self, total: int) -> None:
        """下载开始后从响应头拿到总量时调用，让 UI 从不确定进度切换为百分比。"""
        with self._mu:
            previous = self._total
            self._total = max(0, total)
            downloaded = self._last_reported
            total = self._total
        if total > 0 and total != previous and self._progress is not None:
            self._progress(downloaded, total)

    def add(self, n: int) -> None:
        """按块上报的增量字节。"""
        if n <= 0:
            return
        with self._mu:
            self._chunk_bytes += n
            downloaded = max(self._chunk_bytes, self._absolute_bytes)
        self._emit(downloaded)

    def report_absolute(self, downloaded: int) -> None:
        """磁盘采样到的累计字节；与块回调取最大值，避免回退。"""
        if downloaded <= 0:
            return
        with self._mu:
            self._absolute_bytes = max(self._absolute_bytes, downloaded)
            downloaded = max(self._chunk_bytes, self._absolute_bytes)
        self._emit(downloaded)

    def _emit(self, downloaded: int) -> None:
        with self._mu:
            if self._total > 0:
                downloaded = min(downloaded, self._total)
            if downloaded <= self._last_reported:
                return
            self._last_reported = downloaded
        if self._progress is not None:
            self._progress(downloaded, self._total)


class _HubDownloadProgress(_DownloadProgress):
    """把 huggingface_hub 的进度回调接到 Ark，并在每次更新时检查取消。"""

    def __init__(
        self,
        progress: Callable[[int, int], None] | None,
        total: int,
        stop: Event,
    ) -> None:
        super().__init__(progress, total)
        self._stop = stop

    def tqdm_class(self):
        controller = self
        from huggingface_hub.utils import tqdm as hf_tqdm

        class ArkHubProgress(hf_tqdm):
            def __init__(self, *args, name: str | None = None, **kwargs):
                if controller._stop.is_set():
                    raise DownloadCancelled()
                # sidecar 由 GUI 启动时没有终端，HF 自带进度条写 stderr 会 broken pipe；
                # Ark 用自己的字节回调显示进度，这里彻底关闭库内进度条。
                kwargs["disable"] = True
                super().__init__(*args, name=name, **kwargs)
                self._ark_track = name == "huggingface_hub.snapshot_download"

            def update(self, n=1):
                if controller._stop.is_set():
                    raise DownloadCancelled()
                if self._ark_track:
                    controller.add(int(n or 0))
                return super().update(n)

        return ArkHubProgress


def _silent_progress_class():
    """只读文件清单时不显示进度，也不写 stderr。"""
    from huggingface_hub.utils import tqdm as hf_tqdm

    class ArkSilentProgress(hf_tqdm):
        def __init__(self, *args, **kwargs):
            kwargs["disable"] = True
            super().__init__(*args, **kwargs)

    return ArkSilentProgress


def model_dir(model_id: str, root: Path | None = None) -> Path:
    """返回一个模型在本地的目录。"""
    base = default_models_dir() if root is None else root
    spec: ModelSpec = MODELS[model_id]
    if spec.kind is ModelKind.FACES:
        # insightface 直接接收完整模型目录；Ark 约定放在 <root>/buffalo_l。
        return base / config.FACE_MODEL_PACKAGE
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


def download(
    model_id: str,
    root: Path | None = None,
    progress: Callable[[int, int], None] | None = None,
    cancel: Event | None = None,
) -> Path:
    """下载一个模型的全部文件，返回本地目录。这是阻塞调用，应放到线程里执行。

    progress 收到 (已下载字节, 总字节)；总字节未知时传 0。
    cancel 被置位时抛出 DownloadCancelled，已完整下载的文件保留。
    """
    spec: ModelSpec = MODELS[model_id]
    stop = cancel if cancel is not None else Event()
    if stop.is_set():
        raise DownloadCancelled()
    if spec.kind is ModelKind.FACES:
        return _download_face_pack(root, stop, _DownloadProgress(progress))
    if spec.repo is None:
        raise ValueError(f"{model_id} 的权重来源尚未确定，不能下载")

    from huggingface_hub import snapshot_download

    controller = _HubDownloadProgress(
        progress, _expected_hf_bytes(spec, _silent_progress_class()), stop
    )
    target = model_dir(model_id, root)
    done, watcher = _start_hf_disk_progress(controller, target, stop)
    try:
        return Path(
            snapshot_download(
                repo_id=spec.repo,
                local_dir=target,
                allow_patterns=DOWNLOAD_PATTERNS,
                tqdm_class=controller.tqdm_class(),
            )
        )
    finally:
        done.set()
        watcher.join(timeout=1)


def _expected_hf_bytes(spec: ModelSpec, tqdm_class=None) -> int:
    """用 dry-run 从 HF 文件清单取总字节；失败时返回 0，让 UI 显示不确定进度。"""
    if spec.repo is None:
        return 0
    try:
        from huggingface_hub import snapshot_download

        files = snapshot_download(
            repo_id=spec.repo,
            allow_patterns=DOWNLOAD_PATTERNS,
            dry_run=True,
            tqdm_class=tqdm_class or _silent_progress_class(),
        )
        return sum(int(getattr(entry, "file_size", 0) or 0) for entry in files)
    except Exception:
        return 0


def _downloaded_bytes(model_id: str, root: Path | None) -> int:
    """统计已落盘的模型文件字节，忽略 HF 的 .cache 元数据。"""
    target = model_dir(model_id, root)
    if not target.exists():
        return 0
    total = 0
    for path in target.rglob("*"):
        if not path.is_file() or ".cache" in path.relative_to(target).parts:
            continue
        if path.suffix in DOWNLOAD_SUFFIXES:
            try:
                total += path.stat().st_size
            except OSError:
                continue
    return total


def _hf_disk_bytes(target: Path, started_at: float) -> int:
    """统计 HF 下载目录里已写出的字节。

    已完整落盘的文件可直接复用；`.incomplete` 只有在本轮下载开始后仍在写入
    时才计入，避免上一次取消留下的陈旧临时文件把进度虚高。
    """
    if not target.exists():
        return 0
    total = 0
    for path in target.rglob("*"):
        if not path.is_file() or ".cache" in path.relative_to(target).parts:
            continue
        if path.suffix not in DOWNLOAD_SUFFIXES:
            continue
        try:
            total += path.stat().st_size
        except OSError:
            continue
    cache = target / ".cache" / "huggingface" / "download"
    if cache.exists():
        for path in cache.rglob("*.incomplete"):
            if not path.is_file():
                continue
            try:
                stat = path.stat()
            except OSError:
                continue
            if stat.st_mtime >= started_at - HF_INCOMPLETE_MTIME_GRACE:
                total += stat.st_size
    return total


def _start_hf_disk_progress(
    controller: _HubDownloadProgress, target: Path, stop: Event
) -> tuple[Event, Thread]:
    """短周期采样磁盘字节，补齐 HF 10 MB 块回调之间的进度空档。"""
    done = Event()
    started_at = time.time()

    def watch() -> None:
        controller.report_absolute(_hf_disk_bytes(target, started_at))
        while not stop.is_set() and not done.wait(HF_DISK_SAMPLE_INTERVAL):
            controller.report_absolute(_hf_disk_bytes(target, started_at))

    thread = Thread(target=watch, name="ark-hf-progress", daemon=True)
    thread.start()
    return done, thread


def _download_face_pack(
    root: Path | None,
    stop: Event | None = None,
    reporter: _DownloadProgress | None = None,
) -> Path:
    """下载并校验 insightface 的 Buffalo 模型包，解压到 insightface 约定目录。"""
    target = model_dir(config.FACE_MODEL_ID, root)
    with tempfile.TemporaryDirectory(prefix="ark-face-") as tmp:
        archive = Path(tmp) / f"{config.FACE_MODEL_PACKAGE}.zip"
        last_error: Exception | None = None
        for url in config.face_model_urls():
            try:
                _download_file(url, archive, config.FACE_MODEL_SHA256, stop, reporter)
                break
            except DownloadCancelled:
                raise
            except Exception as exc:
                last_error = exc
        else:
            raise ValueError(f"人脸模型包下载失败：{last_error}")
        if stop is not None and stop.is_set():
            raise DownloadCancelled()
        staging = target.parent / f".{target.name}-installing"
        if staging.exists():
            shutil.rmtree(staging)
        staging.mkdir(parents=True)
        try:
            _extract_zip(archive, staging, stop, reporter)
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


def _download_file(
    url: str,
    dest: Path,
    sha256: str,
    stop: Event | None = None,
    reporter: _DownloadProgress | None = None,
) -> None:
    """下载文件并核对 SHA-256；网络抖动会重试，不匹配时不留下部分文件。"""
    request = urllib.request.Request(url, headers={"User-Agent": "ark-sidecar/0.1"})
    for attempt in range(3):
        digest = hashlib.sha256()
        try:
            with urllib.request.urlopen(request, timeout=300) as response, dest.open("wb") as out:
                try:
                    total = max(0, int(response.headers.get("Content-Length") or 0))
                except (TypeError, ValueError):
                    total = 0
                if reporter is not None:
                    reporter.set_total(total)
                while chunk := response.read(1024 * 1024):
                    if stop is not None and stop.is_set():
                        raise DownloadCancelled()
                    digest.update(chunk)
                    out.write(chunk)
                    if reporter is not None:
                        reporter.add(len(chunk))
        except DownloadCancelled:
            dest.unlink(missing_ok=True)
            raise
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


def _extract_zip(
    archive: Path,
    target: Path,
    stop: Event | None = None,
    reporter: _DownloadProgress | None = None,
) -> None:
    """解压模型包；若所有文件都在同一顶层目录里，则去掉那一层。"""
    with zipfile.ZipFile(archive) as zf:
        names = [name for name in zf.namelist() if not name.endswith("/")]
        if not names:
            raise ValueError("模型包为空")
        tops = {name.split("/")[0] for name in names}
        prefix = next(iter(tops)) + "/" if len(tops) == 1 else ""
        entries: list[tuple[zipfile.ZipInfo, Path]] = []
        for info in zf.infolist():
            if info.is_dir():
                continue
            name = info.filename
            if prefix and name.startswith(prefix):
                name = name[len(prefix) :]
            parts = Path(name).parts
            if not name or name.startswith("/") or ".." in parts:
                continue
            entries.append((info, target.joinpath(*parts)))
        if reporter is not None:
            reporter.set_total(archive.stat().st_size + sum(info.file_size for info, _ in entries))
        for info, out in entries:
            if stop is not None and stop.is_set():
                raise DownloadCancelled()
            out.parent.mkdir(parents=True, exist_ok=True)
            with zf.open(info) as src, out.open("wb") as dst:
                while chunk := src.read(1024 * 1024):
                    if stop is not None and stop.is_set():
                        raise DownloadCancelled()
                    dst.write(chunk)
                    if reporter is not None:
                        reporter.add(len(chunk))
