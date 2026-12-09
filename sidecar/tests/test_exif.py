from __future__ import annotations

import os
from datetime import datetime, timezone
from pathlib import Path

from PIL import Image
from PIL.TiffImagePlugin import IFDRational

from ark_sidecar.core.exif import read_photo_metadata

TAG_DATETIME_ORIGINAL = 0x9003
TAG_OFFSET_TIME_ORIGINAL = 0x9011
TAG_GPS_INFO = 0x8825


def _write_photo(path: Path, *, exif: Image.Exif | None = None) -> Path:
    image = Image.new("RGB", (16, 16), "white")
    if exif is None:
        image.save(path)
    else:
        image.save(path, exif=exif)
    return path


def test_reads_datetime_offset_and_gps(tmp_path: Path) -> None:
    exif = Image.Exif()
    exif[TAG_DATETIME_ORIGINAL] = "2023:07:14 18:30:00"
    exif[TAG_OFFSET_TIME_ORIGINAL] = "+08:00"
    gps = exif.get_ifd(TAG_GPS_INFO)
    gps[1] = "N"
    gps[2] = (IFDRational(36, 1), IFDRational(6, 1), IFDRational(0, 1))
    gps[3] = "E"
    gps[4] = (IFDRational(120, 1), IFDRational(19, 1), IFDRational(12, 1))
    photo = _write_photo(tmp_path / "with-exif.jpg", exif=exif)

    metadata = read_photo_metadata(photo)

    assert metadata["taken_at"] == "2023-07-14T18:30:00+08:00"
    assert abs(metadata["latitude"] - 36.1) < 1e-6
    assert abs(metadata["longitude"] - 120.32) < 1e-6


def test_falls_back_to_file_mtime_without_exif(tmp_path: Path) -> None:
    photo = _write_photo(tmp_path / "plain.jpg")
    moment = datetime(2024, 3, 5, 9, 8, 7, tzinfo=timezone.utc).timestamp()
    os.utime(photo, (moment, moment))

    metadata = read_photo_metadata(photo)

    assert metadata == {"taken_at": datetime.fromtimestamp(moment, tz=timezone.utc).isoformat()}


def test_ignores_invalid_gps_but_keeps_time(tmp_path: Path) -> None:
    exif = Image.Exif()
    exif[TAG_DATETIME_ORIGINAL] = "2023:07:14 18:30:00"
    exif[TAG_OFFSET_TIME_ORIGINAL] = "+08:00"
    gps = exif.get_ifd(TAG_GPS_INFO)
    gps[1] = "X"
    gps[2] = (IFDRational(36, 1), IFDRational(6, 1), IFDRational(0, 1))
    gps[3] = "E"
    gps[4] = (IFDRational(120, 1), IFDRational(19, 1), IFDRational(12, 1))
    photo = _write_photo(tmp_path / "bad-gps.jpg", exif=exif)

    metadata = read_photo_metadata(photo)

    assert metadata == {"taken_at": "2023-07-14T18:30:00+08:00"}
