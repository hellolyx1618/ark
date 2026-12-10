"""图片解码：为 Pillow 注册 HEIC/HEIF 支持，并生成本地缩略图。

所有解码都在本机完成，不上传照片。注册只做一次，且只影响当前 sidecar 进程。
"""

from __future__ import annotations

from io import BytesIO
from pathlib import Path
from typing import Any

from PIL import Image, ImageOps

_registered = False


def register_image_codecs() -> None:
    """让 Pillow 能打开 iPhone 默认的 HEIC/HEIF 照片。"""
    global _registered
    if _registered:
        return
    from pillow_heif import register_heif_opener

    # 缩略图接口自己做缩放，不需要插件再解一遍内嵌缩略图。
    register_heif_opener(thumbnails=False)
    _registered = True


def decode_thumbnail(path: str, max_side: int) -> bytes:
    """把一张本地照片解成 JPEG 缩略图，返回可直接显示的字节。"""
    register_image_codecs()
    with Image.open(Path(path)) as source:
        draft: Any = getattr(source, "draft", None)
        if draft is not None:
            try:
                draft("RGB", (max_side * 2, max_side * 2))
            except Exception:
                # 不是所有格式都有内嵌缩略图；回退到完整解码即可。
                pass
        image = ImageOps.exif_transpose(source).convert("RGB")
    image.thumbnail((max_side, max_side), Image.Resampling.LANCZOS)
    buffer = BytesIO()
    image.save(buffer, format="JPEG", quality=85, optimize=True)
    return buffer.getvalue()
