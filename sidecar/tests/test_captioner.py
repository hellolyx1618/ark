"""照片描述工位（Captioner）的测试。

分两部分：
  照片预处理   只需要 Pillow，用程序生成的图片检查"摆正并缩小"的结果。
  真实模型     需要先安装 vlm 组的依赖并下载权重（见 README）；缺少任一项时整组跳过。
测试用的图片都由程序生成，不依赖任何外部文件。
运行方式（sidecar 目录下）：pytest tests/test_captioner.py
"""
from __future__ import annotations

from pathlib import Path

import pytest
from PIL import Image, ImageDraw

from ark_sidecar.config import DEFAULT_VLM, PHOTO_MAX_EDGE
from ark_sidecar.core import model_store
from ark_sidecar.workers.stations import Captioner

try:
    import mlx_vlm  # noqa: F401

    have_vlm_runtime = True
except ImportError:
    have_vlm_runtime = False


def draw_picture(image: Image.Image) -> Image.Image:
    """一张简单的图：浅蓝天空、绿色地面、红色圆形、棕色方块和三角形屋顶。"""
    draw = ImageDraw.Draw(image)
    width, height = image.size
    draw.rectangle([0, height * 7 // 10, width, height], fill=(90, 150, 90))
    draw.ellipse([width * 3 // 8, height // 4, width * 5 // 8, height * 7 // 12], fill=(220, 40, 40))
    draw.rectangle([width // 10, height * 11 // 30, width * 13 // 40, height * 7 // 10], fill=(120, 90, 60))
    draw.polygon(
        [(width * 21 // 80, height * 7 // 30), (width * 3 // 40, height * 2 // 5), (width * 7 // 20, height * 2 // 5)],
        fill=(150, 60, 40),
    )
    return image


def test_phone_sized_photo_is_reduced_to_the_longest_edge() -> None:
    """手机照片有几千像素；缩小后最长边等于上限，宽高比不变。"""
    with Image.new("RGB", (4032, 3024), (235, 240, 248)) as large:
        reduced = Captioner.fit(large)
    assert reduced.size == (PHOTO_MAX_EDGE, 1200)


def test_photo_taken_sideways_is_turned_upright_first(tmp_path: Path) -> None:
    """竖着拿手机拍的照片，靠 EXIF 的方向标记摆正；先摆正再缩小，方向才不会错。

    手机把竖拍的照片存成横图，并记下"显示时顺时针转 90 度"。
    """
    exif = Image.Exif()
    exif[274] = 6
    path = tmp_path / "sideways.jpg"
    Image.new("RGB", (4032, 3024), (235, 240, 248)).save(path, exif=exif)
    with Image.open(path) as stored:
        assert stored.size == (4032, 3024)  # 不摆正直接看，是横的
        reduced = Captioner.fit(stored)
    assert reduced.size == (1200, PHOTO_MAX_EDGE)


def test_small_photo_keeps_its_size(tmp_path: Path) -> None:
    path = tmp_path / "small.png"
    draw_picture(Image.new("RGB", (800, 600), (235, 240, 248))).save(path)
    with Image.open(path) as small:
        assert Captioner.fit(small).size == (800, 600)


@pytest.mark.skipif(
    not have_vlm_runtime or not model_store.is_downloaded(DEFAULT_VLM),
    reason="需要 mlx-vlm 运行时和已下载的看图模型",
)
class TestRealModel:
    @pytest.fixture(scope="class")
    @classmethod
    def captioner(cls):
        return Captioner.load(model_store.model_dir(DEFAULT_VLM), DEFAULT_VLM)

    @pytest.fixture(scope="class")
    @classmethod
    def drawings(cls, tmp_path_factory: pytest.TempPathFactory) -> tuple[Path, Path]:
        """同一幅画的小图（800 像素）和手机尺寸的大图（4032 像素）。"""
        directory = tmp_path_factory.mktemp("photos")
        small = draw_picture(Image.new("RGB", (800, 600), (235, 240, 248)))
        large = draw_picture(Image.new("RGB", (4032, 3024), (235, 240, 248)))
        small.save(directory / "small.png")
        large.save(directory / "large.png")
        return directory / "small.png", directory / "large.png"

    def test_caption_describes_what_is_visible(self, captioner, drawings: tuple[Path, Path]) -> None:
        caption, model_id = captioner.caption(str(drawings[0]))
        assert model_id == DEFAULT_VLM
        # 画面里确实可见的颜色：红、绿、棕。
        for seen in ("红", "绿", "棕"):
            assert seen in caption, f"描述里没有提到{seen}色：{caption}"
        assert caption == caption.strip() and "\n" not in caption

    def test_caption_is_the_same_every_time(self, captioner, drawings: tuple[Path, Path]) -> None:
        assert captioner.caption(str(drawings[0]))[0] == captioner.caption(str(drawings[0]))[0]

    def test_caption_does_not_invent_an_occasion(self, captioner, drawings: tuple[Path, Path]) -> None:
        """描述会点明照片的场合（如婚纱照），但这幅画看不出任何场合，就不能编一个出来。"""
        caption = captioner.caption(str(drawings[0]))[0]
        for occasion in ("婚纱照", "婚礼", "毕业", "结婚"):
            assert occasion not in caption, f"画面里看不出{occasion}，描述却提到了：{caption}"

    def test_phone_sized_photo_keeps_the_visible_content(self, captioner, drawings: tuple[Path, Path]) -> None:
        """大图缩小后交给模型，画面里的内容仍然描述得出来。

        缩放会改动像素，模型可能换一种措辞，所以这里不要求与小图的描述逐字相同。
        """
        caption, model_id = captioner.caption(str(drawings[1]))
        assert model_id == DEFAULT_VLM
        for seen in ("红", "绿", "棕"):
            assert seen in caption, f"描述里没有提到{seen}色：{caption}"
