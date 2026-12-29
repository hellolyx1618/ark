"""Go catalog 与 Python MODELS 的模型 ID 必须一致。"""
from __future__ import annotations

import re
from pathlib import Path

from ark_sidecar import config

CATALOG_GO = Path(__file__).resolve().parents[2] / "internal" / "service" / "local_models_catalog.go"


def test_go_catalog_ids_match_python_models() -> None:
    source = CATALOG_GO.read_text(encoding="utf-8")
    ids = set(re.findall(r'ID:\s+"([^"]+)"', source))
    assert ids == set(config.MODELS)
    assert "Qwen3-VL-4B-Instruct-4bit" in ids
    assert "Qwen3-ASR-0.6B-8bit" in ids
