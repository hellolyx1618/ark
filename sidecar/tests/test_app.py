"""HTTP 接口的测试。运行方式（sidecar 目录下）：pytest

这些测试用替身代替真实的嵌入模型，不依赖 MLX，也不需要下载权重。
"""
from __future__ import annotations

import hashlib
import os
import time
import zipfile
from datetime import datetime, timezone
from io import BytesIO
from pathlib import Path
from threading import Event
from types import SimpleNamespace
from typing import Any

import pytest
from fastapi.testclient import TestClient
from PIL import Image

from ark_sidecar import config
from ark_sidecar.app import create_app
from ark_sidecar.config import DEFAULT_VLM, EMBEDDING_MODEL_ID, FACE_EMBEDDING_DIM, Role
from ark_sidecar.core import model_store

HEIC_FIXTURE = Path(__file__).parent / "fixtures" / "sample.heic"


def test_models_dir_default_is_dot_myark(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("ARK_MODELS_DIR", raising=False)
    assert config.models_dir() == Path.home() / ".myark" / "models"


def test_face_model_urls_follow_hf_endpoint(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv("HF_ENDPOINT", raising=False)
    assert config.face_model_urls() == [config.FACE_MODEL_URL]

    monkeypatch.setenv("HF_ENDPOINT", "https://hf-mirror.com/")
    assert config.face_model_urls() == [
        "https://hf-mirror.com" + config.FACE_MODEL_MIRROR_PATH,
        config.FACE_MODEL_URL,
    ]


class FakeEmbedder:
    """按文本长度和是否查询生成向量，用来检查参数是否被如实传递。"""

    def embed(self, texts: list[str], *, query: bool = False) -> list[list[float]]:
        return [[float(len(t)), 1.0 if query else 0.0] for t in texts]


@pytest.fixture
def fake_model_dir(tmp_path: Path) -> Path:
    """放一个只有配置和空权重文件的模型目录，让服务认为模型已下载。"""
    d = tmp_path / EMBEDDING_MODEL_ID
    d.mkdir()
    (d / "config.json").write_text("{}", encoding="utf-8")
    (d / "model.safetensors").touch()
    return tmp_path


def test_pid_endpoint_reports_sidecar_process(tmp_path: Path) -> None:
    with TestClient(create_app(models_dir=tmp_path, embedding_loader=FakeEmbedder)) as client:
        resp = client.get("/pid")
        assert resp.status_code == 200
        assert resp.json() == {"pid": os.getpid()}


def test_health_without_model_reports_not_loaded(tmp_path: Path) -> None:
    with TestClient(create_app(models_dir=tmp_path, embedding_loader=FakeEmbedder)) as client:
        body = client.get("/health").json()
        assert body == {"status": "ok", "role": "all", "embedding_loaded": False}
        resp = client.post("/embed", json={"texts": ["你好"]})
        assert resp.status_code == 503


def test_role_is_reported(tmp_path: Path) -> None:
    client = TestClient(create_app(Role.EMBEDDER, models_dir=tmp_path))
    assert client.get("/health").json()["role"] == "embedder"


def test_stats_reports_process_memory(tmp_path: Path) -> None:
    with TestClient(create_app(models_dir=tmp_path, embedding_loader=FakeEmbedder)) as client:
        body = client.get("/stats").json()
    assert body["rss_bytes"] > 0
    assert body["peak_bytes"] >= body["rss_bytes"]
    assert body["cpu_seconds"] >= 0


def test_embed_returns_one_vector_per_text(fake_model_dir: Path) -> None:
    app = create_app(models_dir=fake_model_dir, embedding_loader=lambda path: FakeEmbedder())
    with TestClient(app) as client:
        assert client.get("/health").json()["embedding_loaded"] is True

        resp = client.post("/embed", json={"texts": ["海边", "公司财报"]})
        assert resp.status_code == 200
        assert resp.json() == {"vectors": [[2.0, 1.0], [4.0, 1.0]]}  # 默认按查询处理

        resp = client.post("/embed", json={"texts": ["海边"], "priority": "index"})
        assert resp.json() == {"vectors": [[2.0, 0.0]]}  # 建库写入不带查询指令

        assert client.post("/embed", json={"texts": []}).json() == {"vectors": []}


def test_embed_rejects_bad_requests(fake_model_dir: Path) -> None:
    app = create_app(models_dir=fake_model_dir, embedding_loader=lambda path: FakeEmbedder())
    with TestClient(app) as client:
        assert client.post("/embed", json={"texts": ["a"], "priority": "urgent"}).status_code == 422
        too_many = {"texts": ["a"] * 65}
        assert client.post("/embed", json=too_many).status_code == 422


def test_models_list_and_download_errors(tmp_path: Path) -> None:
    with TestClient(create_app(models_dir=tmp_path)) as client:
        models = client.get("/models").json()
        ids = {m["id"] for m in models}
        assert DEFAULT_VLM in ids
        assert "Qwen3-VL-8B-Instruct-4bit" not in ids
        embedding = next(m for m in models if m["id"] == EMBEDDING_MODEL_ID)
        assert {k: embedding[k] for k in (
            "id", "kind", "loaded", "pinned", "downloaded",
            "download_status", "runtime_status", "selectable",
        )} == {
            "id": EMBEDDING_MODEL_ID,
            "kind": "embedding",
            "loaded": False,
            "pinned": True,
            "downloaded": False,
            "download_status": "not_downloaded",
            "runtime_status": "unloaded",
            "selectable": False,
        }
        assert embedding["reason"]
        assert client.post("/models/download", json={"model_id": "nope"}).status_code == 404


def test_download_job_reports_progress(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    def fake_download(
        model_id: str,
        root: Path | None,
        progress: Any | None = None,
        cancel: Any | None = None,
    ) -> Path:
        target = model_store.model_dir(model_id, root)
        target.mkdir(parents=True, exist_ok=True)
        (target / "config.json").write_text("{}", encoding="utf-8")
        (target / "model.safetensors").touch()
        if progress is not None:
            progress(1024, 2048)
        return target

    monkeypatch.setattr(model_store, "download", fake_download)
    with TestClient(create_app(models_dir=tmp_path)) as client:
        resp = client.post("/models/download", json={"model_id": "Qwen3-ASR-0.6B-8bit"})
        assert resp.status_code == 200, resp.text
        job = resp.json()
        assert job["status"] == "downloading"
        assert job["model_id"] == "Qwen3-ASR-0.6B-8bit"

        for _ in range(100):
            job = client.get(f"/models/download/{job['job_id']}").json()
            if job["status"] == "downloaded":
                break
            time.sleep(0.01)
        assert job["status"] == "downloaded"
        assert job["progress"] == 100
        assert job["downloaded_bytes"] >= 0
        assert job["total_bytes"] >= 0

        models = client.get("/models").json()
        asr = next(m for m in models if m["id"] == "Qwen3-ASR-0.6B-8bit")
        assert asr["download_status"] == "downloaded"
        assert asr["runtime_status"] == "unsupported"
        assert asr["selectable"] is False
        assert client.get("/models/download/missing").status_code == 404


def test_hf_progress_class_is_silent_and_reports_bytes() -> None:
    reported: list[tuple[int, int]] = []
    controller = model_store._HubDownloadProgress(
        lambda downloaded, total: reported.append((downloaded, total)), 0, Event()
    )
    cls = controller.tqdm_class()
    bar = cls(name="huggingface_hub.snapshot_download", total=10, initial=0)

    assert bar.disable is True
    bar.update(3)
    assert reported == [(3, 0)]


def test_hf_progress_refines_chunked_updates() -> None:
    reported: list[tuple[int, int]] = []
    controller = model_store._HubDownloadProgress(
        lambda downloaded, total: reported.append((downloaded, total)), 0, Event()
    )
    controller.add(10 * 1024 * 1024)
    controller.report_absolute(12 * 1024 * 1024)
    controller.report_absolute(11 * 1024 * 1024)

    assert reported == [(10 * 1024 * 1024, 0), (12 * 1024 * 1024, 0)]

    capped: list[tuple[int, int]] = []
    model_store._HubDownloadProgress(
        lambda downloaded, total: capped.append((downloaded, total)), 100, Event()
    ).add(120)
    assert capped == [(100, 100)]


def test_hf_disk_bytes_counts_active_incomplete_and_reused_files(tmp_path: Path) -> None:
    target = tmp_path / "model"
    cache = target / ".cache" / "huggingface" / "download"
    cache.mkdir(parents=True)
    (target / "config.json").write_text("{}", encoding="utf-8")
    (target / "model.safetensors").write_bytes(b"x" * 40)
    active = cache / "active.incomplete"
    active.write_bytes(b"y" * 25)
    stale = cache / "stale.incomplete"
    stale.write_bytes(b"z" * 100)
    old = time.time() - 60
    os.utime(stale, (old, old))

    started_at = time.time() - 1
    assert model_store._hf_disk_bytes(target, started_at) == 2 + 40 + 25


def test_hf_download_reports_progress_between_chunks(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    import huggingface_hub

    def fake_snapshot_download(**kwargs: Any) -> Any:
        if kwargs.get("dry_run"):
            return [SimpleNamespace(file_size=100)]
        target = Path(kwargs["local_dir"])
        cache = target / ".cache" / "huggingface" / "download"
        cache.mkdir(parents=True, exist_ok=True)
        partial = cache / "part.incomplete"
        for size in (20, 40, 60, 80, 100):
            partial.write_bytes(b"x" * size)
            time.sleep(0.2)
        partial.rename(target / "model.safetensors")
        return str(target)

    monkeypatch.setattr(huggingface_hub, "snapshot_download", fake_snapshot_download)
    reported: list[tuple[int, int]] = []
    target = model_store.download(
        EMBEDDING_MODEL_ID,
        tmp_path,
        lambda downloaded, total: reported.append((downloaded, total)),
    )

    assert target == model_store.model_dir(EMBEDDING_MODEL_ID, tmp_path)
    assert len(reported) >= 3
    values = [downloaded for downloaded, _ in reported]
    assert values == sorted(values)
    assert reported[-1] == (100, 100)


def test_download_job_can_be_cancelled(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    started = Event()

    def fake_download(
        model_id: str,
        root: Path | None,
        progress: Any | None = None,
        cancel: Any | None = None,
    ) -> Path:
        started.set()
        assert cancel is not None
        while not cancel.wait(0.01):
            pass
        raise model_store.DownloadCancelled()

    monkeypatch.setattr(model_store, "download", fake_download)
    with TestClient(create_app(models_dir=tmp_path)) as client:
        resp = client.post("/models/download", json={"model_id": "Qwen3-ASR-0.6B-8bit"})
        assert resp.status_code == 200, resp.text
        job_id = resp.json()["job_id"]
        assert started.wait(2)

        cancelled = client.post(f"/models/download/{job_id}/cancel")
        assert cancelled.status_code == 200, cancelled.text
        assert cancelled.json()["status"] == "download_cancelled"
        assert cancelled.json()["error"] == "下载已取消"

        for _ in range(100):
            job = client.get(f"/models/download/{job_id}").json()
            if job["status"] == "download_cancelled":
                break
            time.sleep(0.01)
        assert job["status"] == "download_cancelled"

        models = client.get("/models").json()
        asr = next(m for m in models if m["id"] == "Qwen3-ASR-0.6B-8bit")
        assert asr["download_status"] == "download_cancelled"
        assert client.post("/models/download/missing/cancel").status_code == 404


def test_load_and_unload_report_runtime_status(fake_vlm_dir: Path) -> None:
    app = create_app(
        models_dir=fake_vlm_dir,
        captioner_loader=lambda path, model_id: FakeCaptioner(),
    )
    with TestClient(app) as client:
        resp = client.post("/models/load", json={"model_id": DEFAULT_VLM})
        assert resp.status_code == 200, resp.text
        assert resp.json()["runtime_status"] == "active"
        assert next(
            m for m in client.get("/models").json() if m["id"] == DEFAULT_VLM
        )["loaded"] is True

        resp = client.post("/models/unload", json={"model_id": DEFAULT_VLM})
        assert resp.status_code == 200, resp.text
        assert resp.json()["runtime_status"] == "unloaded"
        assert client.post("/models/unload", json={"model_id": EMBEDDING_MODEL_ID}).status_code == 400
        assert client.post(
            "/models/load", json={"model_id": "Qwen3-ASR-0.6B-8bit"}
        ).status_code == 400


def test_unimplemented_routes_say_so(tmp_path: Path) -> None:
    client = TestClient(create_app(models_dir=tmp_path))
    resp = client.post("/process/video", json={"path": "/tmp/a.mov", "item_id": 1})
    assert resp.status_code == 501
    assert "尚未实现" in resp.json()["detail"]


def test_index_requests_are_split_into_small_batches(fake_model_dir: Path) -> None:
    """建库请求按小批进入队列，结果仍按原来的顺序拼回。"""

    class RecordingEmbedder(FakeEmbedder):
        def __init__(self) -> None:
            self.batch_sizes: list[int] = []

        def embed(self, texts: list[str], *, query: bool = False) -> list[list[float]]:
            self.batch_sizes.append(len(texts))
            # 向量取自文本里的编号，拼回后即可检查顺序。
            return [[float(t.split()[1])] for t in texts]

    recording = RecordingEmbedder()
    app = create_app(models_dir=fake_model_dir, embedding_loader=lambda path: recording)
    texts = [f"记忆 {i}" for i in range(20)]
    with TestClient(app) as client:
        vectors = client.post("/embed", json={"texts": texts, "priority": "index"}).json()["vectors"]
    assert vectors == [[float(i)] for i in range(20)]
    assert len(recording.batch_sizes) == 3  # 8 + 8 + 4


def test_weight_precision_is_reported(tmp_path: Path) -> None:
    from ark_sidecar.workers.stations import weight_bits

    d = tmp_path / "m"
    d.mkdir()
    (d / "config.json").write_text('{"quantization": {"group_size": 64, "bits": 4}}', encoding="utf-8")
    assert weight_bits(d) == 4
    (d / "config.json").write_text('{"model_type": "qwen3"}', encoding="utf-8")
    assert weight_bits(d) is None  # 未压缩的权重


def test_weights_of_another_precision_are_refused(tmp_path: Path) -> None:
    """精度是锁定的一部分：换成别的精度会让新生成的向量与已有的向量库不兼容。"""
    d = tmp_path / EMBEDDING_MODEL_ID
    d.mkdir()
    (d / "config.json").write_text('{"quantization": {"group_size": 64, "bits": 8}}', encoding="utf-8")
    (d / "model.safetensors").touch()
    with TestClient(create_app(models_dir=tmp_path)) as client:  # 使用真实的加载函数
        assert client.get("/health").json()["embedding_loaded"] is False
        assert client.post("/embed", json={"texts": ["你好"]}).status_code == 503


class FakeCaptioner:
    """看图模型的替身：不读取图片，按路径生成描述，并记下被调用的次数。"""

    model_id = DEFAULT_VLM

    def __init__(self, fail: Exception | None = None) -> None:
        self.calls = 0
        self.fail = fail

    def caption(self, image_path: str) -> tuple[str, str]:
        self.calls += 1
        if self.fail is not None:
            raise self.fail
        return f"一张照片：{image_path}", self.model_id


@pytest.fixture
def fake_vlm_dir(tmp_path: Path) -> Path:
    d = tmp_path / DEFAULT_VLM
    d.mkdir()
    (d / "config.json").write_text("{}", encoding="utf-8")
    (d / "model.safetensors").touch()
    return tmp_path


def test_process_heic_photo_and_thumbnail(fake_vlm_dir: Path) -> None:
    """真实 HEIC：导入链路能读元数据，缩略图接口返回 JPEG 字节。"""
    assert HEIC_FIXTURE.is_file()
    with TestClient(create_app(models_dir=fake_vlm_dir, captioner_loader=lambda path, model_id: FakeCaptioner())) as client:
        resp = client.post("/process/photo", json={"path": str(HEIC_FIXTURE), "item_id": 7})
        assert resp.status_code == 200, resp.text
        assert resp.json()["caption"] == f"一张照片：{HEIC_FIXTURE}"

        resp = client.post("/process/thumb", json={"path": str(HEIC_FIXTURE), "max_side": 32})
        assert resp.status_code == 200, resp.text
        assert resp.headers["content-type"].startswith("image/jpeg")
        with Image.open(BytesIO(resp.content)) as thumb:
            assert thumb.format == "JPEG"
            assert max(thumb.size) <= 32


def test_process_photo_captions_with_lazily_loaded_model(fake_vlm_dir: Path, tmp_path: Path) -> None:
    photo = tmp_path / "beach.jpg"
    photo.write_bytes(b"not a real image, the stand-in never opens it")
    loads = []

    def loader(path: Path, model_id: str) -> FakeCaptioner:
        loads.append(model_id)
        return FakeCaptioner()

    app = create_app(models_dir=fake_vlm_dir, captioner_loader=loader)
    with TestClient(app) as client:
        # 看图模型用的时候才加载：启动后不在内存里。
        assert client.get("/health").json()["embedding_loaded"] is False
        assert not _model(client, DEFAULT_VLM)["loaded"]
        for _ in range(2):
            resp = client.post("/process/photo", json={"path": str(photo), "item_id": 7})
            assert resp.status_code == 200, resp.text
            expected_time = datetime.fromtimestamp(photo.stat().st_mtime, tz=timezone.utc)
            body = resp.json()
            assert body["caption"] == f"一张照片：{photo}"
            assert body["faces"] == []
            assert body["ocr_text"] == ""
            assert body["caption_model"] == DEFAULT_VLM
            assert datetime.fromisoformat(body["taken_at"].replace("Z", "+00:00")) == expected_time
            assert body["latitude"] is None and body["longitude"] is None
        assert _model(client, DEFAULT_VLM)["loaded"] is True
    assert loads == [DEFAULT_VLM]  # 只加载一次，之后的请求复用


def test_process_photo_reports_missing_photo_and_missing_model(fake_vlm_dir: Path) -> None:
    with TestClient(create_app(models_dir=fake_vlm_dir)) as client:
        resp = client.post("/process/photo", json={"path": "/no/such/photo.jpg", "item_id": 1})
        assert resp.status_code == 404

    empty = fake_vlm_dir.parent / "empty-models"
    with TestClient(create_app(models_dir=empty)) as client:
        resp = client.post("/process/photo", json={"path": str(fake_vlm_dir / "x.jpg"), "item_id": 1})
        assert resp.status_code == 404  # 照片不存在时先报照片，不去加载模型
        (fake_vlm_dir / "x.jpg").touch()
        resp = client.post("/process/photo", json={"path": str(fake_vlm_dir / "x.jpg"), "item_id": 1})
        assert resp.status_code == 503
        assert "尚未下载" in resp.json()["detail"]


def test_process_photo_reports_unreadable_image(fake_vlm_dir: Path, tmp_path: Path) -> None:
    photo = tmp_path / "broken.jpg"
    photo.write_bytes(b"")
    loader = lambda path, model_id: FakeCaptioner(fail=OSError("cannot identify image file"))  # noqa: E731
    app = create_app(models_dir=fake_vlm_dir, captioner_loader=loader)
    with TestClient(app) as client:
        resp = client.post("/process/photo", json={"path": str(photo), "item_id": 1})
        assert resp.status_code == 422
        assert "无法读取照片" in resp.json()["detail"]


def _model(client: TestClient, model_id: str) -> dict:
    return next(m for m in client.get("/models").json() if m["id"] == model_id)


def _face_vector(first: float) -> list[float]:
    v = [0.0] * FACE_EMBEDDING_DIM
    v[0] = first
    return v


def test_face_model_dir_is_directly_under_models_root(tmp_path: Path) -> None:
    assert model_store.model_dir(config.FACE_MODEL_ID, tmp_path) == tmp_path / config.FACE_MODEL_PACKAGE


def _fake_face_dir(tmp_path: Path) -> Path:
    d = model_store.model_dir(config.FACE_MODEL_ID, tmp_path)
    d.mkdir(parents=True, exist_ok=True)
    for name in config.FACE_MODEL_FILES:
        (d / name).touch()
    return tmp_path


class FakeFaceDetector:
    def __init__(self) -> None:
        self.calls: list[str] = []

    def detect(self, image_path: str) -> list[dict]:
        self.calls.append(image_path)
        return [{"cluster_id": -1, "box": [1, 2, 3, 4], "embedding": _face_vector(1.0)}]


def test_process_photo_returns_faces_when_face_model_is_available(
    fake_vlm_dir: Path, tmp_path: Path
) -> None:
    photo = tmp_path / "people.jpg"
    photo.write_bytes(b"stand-in")
    detector = FakeFaceDetector()
    _fake_face_dir(fake_vlm_dir)
    app = create_app(
        models_dir=fake_vlm_dir,
        captioner_loader=lambda path, model_id: FakeCaptioner(),
        face_detector_loader=lambda path: detector,
    )
    with TestClient(app) as client:
        body = client.post("/process/photo", json={"path": str(photo), "item_id": 1}).json()
    assert body["faces"] == [{"cluster_id": -1, "box": [1, 2, 3, 4], "embedding": _face_vector(1.0)}]
    assert detector.calls == [str(photo)]
    assert _model(client, config.FACE_MODEL_ID)["loaded"] is True


def test_process_photo_still_works_without_face_model(fake_vlm_dir: Path, tmp_path: Path) -> None:
    photo = tmp_path / "plain.jpg"
    photo.write_bytes(b"stand-in")
    app = create_app(models_dir=fake_vlm_dir, captioner_loader=lambda path, model_id: FakeCaptioner())
    with TestClient(app) as client:
        resp = client.post("/process/photo", json={"path": str(photo), "item_id": 1})
    assert resp.status_code == 200
    assert resp.json()["faces"] == []


def test_cluster_faces_groups_similar_vectors(tmp_path: Path) -> None:
    with TestClient(create_app(models_dir=tmp_path)) as client:
        resp = client.post("/cluster/faces", json={"embeddings": [
            _face_vector(1.0), _face_vector(0.9), _face_vector(-1.0),
        ]})
    assert resp.status_code == 200, resp.text
    assert resp.json() == {"clusters": [0, 0, 1]}
    with TestClient(create_app(models_dir=tmp_path)) as client:
        bad = client.post("/cluster/faces", json={"embeddings": [[1.0, 0.0]]})
    assert bad.status_code == 422


def test_download_face_pack_verifies_checksum_and_installs(tmp_path: Path, monkeypatch) -> None:
    archive = tmp_path / "buffalo_l.zip"
    uncompressed = 0
    license_text = "non-commercial research only"
    with zipfile.ZipFile(archive, "w") as zf:
        for name in config.FACE_MODEL_FILES:
            payload = os.urandom(1_200_000)
            uncompressed += len(payload)
            zf.writestr(f"buffalo_l/{name}", payload)
        zf.writestr("buffalo_l/MODEL.LICENSE", license_text)
        uncompressed += len(license_text)
    monkeypatch.setattr(config, "FACE_MODEL_URL", archive.as_uri())
    monkeypatch.setattr(config, "FACE_MODEL_SHA256", hashlib.sha256(archive.read_bytes()).hexdigest())

    reported: list[tuple[int, int]] = []
    target = model_store.download(
        config.FACE_MODEL_ID,
        tmp_path,
        lambda downloaded, total: reported.append((downloaded, total)),
    )
    assert target == model_store.model_dir(config.FACE_MODEL_ID, tmp_path)
    assert model_store.is_downloaded(config.FACE_MODEL_ID, tmp_path)
    assert (target / "MODEL.LICENSE").read_text(encoding="utf-8") == license_text

    archive_size = archive.stat().st_size
    total_work = archive_size + uncompressed
    assert len(reported) >= 3
    assert {total for _, total in reported} == {archive_size, total_work}
    values = [downloaded for downloaded, _ in reported]
    assert values == sorted(values)
    assert reported[-1] == (total_work, total_work)

    monkeypatch.setattr(config, "FACE_MODEL_SHA256", "0" * 64)
    with pytest.raises(ValueError, match="校验失败"):
        model_store.download(config.FACE_MODEL_ID, tmp_path / "other")


def test_download_face_pack_falls_back_after_mirror_failure(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    archive = tmp_path / "buffalo_l.zip"
    with zipfile.ZipFile(archive, "w") as zf:
        for name in config.FACE_MODEL_FILES:
            zf.writestr(f"buffalo_l/{name}", name)
    monkeypatch.setattr(config, "FACE_MODEL_SHA256", hashlib.sha256(archive.read_bytes()).hexdigest())
    monkeypatch.setattr(config, "face_model_urls", lambda: [
        (tmp_path / "missing.zip").as_uri(),
        archive.as_uri(),
    ])

    target = model_store.download(config.FACE_MODEL_ID, tmp_path)
    assert target == model_store.model_dir(config.FACE_MODEL_ID, tmp_path)
    assert model_store.is_downloaded(config.FACE_MODEL_ID, tmp_path)
