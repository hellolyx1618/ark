"""照片元数据解析：拍摄时间与 GPS 位置。

EXIF 里的时间通常是无时区的本地墙上时间；有 OffsetTimeOriginal 时按该偏移转成
带时区的时刻，没有时则按机器本地时区解释。没有有效 EXIF 时间时回退到文件 mtime。
解析失败不应让照片入库失败，这里始终返回可安全写入的字段。
"""
from __future__ import annotations

import os
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any

TAG_DATETIME = 0x0132
TAG_DATETIME_ORIGINAL = 0x9003
TAG_DATETIME_DIGITIZED = 0x9004
TAG_OFFSET_TIME_ORIGINAL = 0x9011
TAG_GPS_INFO = 0x8825

GPS_LATITUDE_REF = 1
GPS_LATITUDE = 2
GPS_LONGITUDE_REF = 3
GPS_LONGITUDE = 4


def read_photo_metadata(path: str | Path) -> dict[str, Any]:
    """返回 ``taken_at``、``latitude``、``longitude`` 中能解析出的字段。"""
    from PIL import Image

    try:
        with Image.open(path) as image:
            exif = image.getexif()
    except Exception:
        # 图片损坏时交给看图模型报错；这里只退回文件时间，不让元数据解析改变错误类型。
        exif = None
    taken_at = _read_taken_at(exif) if exif else None
    if taken_at is None:
        taken_at = datetime.fromtimestamp(os.path.getmtime(path), tz=timezone.utc).isoformat()
    latitude, longitude = _read_gps(exif) if exif else (None, None)
    result: dict[str, Any] = {"taken_at": taken_at}
    if latitude is not None:
        result["latitude"] = latitude
    if longitude is not None:
        result["longitude"] = longitude
    return result


def _read_taken_at(exif: Any) -> str | None:
    for tag in (TAG_DATETIME_ORIGINAL, TAG_DATETIME_DIGITIZED, TAG_DATETIME):
        raw = exif.get(tag)
        if not raw:
            continue
        text = str(raw).strip("\x00 ")
        try:
            naive = datetime.strptime(text[:19], "%Y:%m:%d %H:%M:%S")
        except ValueError:
            continue
        offset = _parse_offset(exif.get(TAG_OFFSET_TIME_ORIGINAL))
        aware = naive.replace(tzinfo=offset) if offset else naive.astimezone()
        return aware.isoformat()
    return None


def _parse_offset(raw: Any) -> timezone | None:
    if not raw:
        return None
    text = str(raw).strip("\x00 ")
    sign = 1 if text[0] == "+" else -1 if text[0] == "-" else 0
    if sign == 0 or len(text) != 6 or text[3] != ":":
        return None
    try:
        hours, minutes = int(text[1:3]), int(text[4:6])
    except ValueError:
        return None
    if hours > 23 or minutes > 59:
        return None
    return timezone(sign * timedelta(hours=hours, minutes=minutes))


def _read_gps(exif: Any) -> tuple[float | None, float | None]:
    gps = exif.get_ifd(TAG_GPS_INFO) or {}
    latitude = _dms_to_degrees(gps.get(GPS_LATITUDE), str(gps.get(GPS_LATITUDE_REF, "")))
    longitude = _dms_to_degrees(gps.get(GPS_LONGITUDE), str(gps.get(GPS_LONGITUDE_REF, "")))
    if latitude is None or longitude is None:
        return None, None
    if not -90 <= latitude <= 90 or not -180 <= longitude <= 180:
        return None, None
    return latitude, longitude


def _dms_to_degrees(value: Any, ref: str) -> float | None:
    if value is None or len(value) != 3:
        return None
    try:
        degrees, minutes, seconds = (float(part) for part in value)
    except (TypeError, ValueError):
        return None
    result = degrees + minutes / 60 + seconds / 3600
    if ref.upper() in {"S", "W"}:
        result = -result
    elif ref.upper() not in {"N", "E"}:
        return None
    return result
