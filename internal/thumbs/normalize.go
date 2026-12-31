package thumbs

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"mime"
	"net/http"

	"golang.org/x/image/draw"
	"golang.org/x/image/webp"
)

const (
	normalizeJPEGQuality = 85
	normalizePNGLimit    = 4 << 20
)

// NormalizeImage 把用户选择的图片摆正方向、缩放到长边不超过 maxSide、去掉
// EXIF 等元数据，返回可直接发给模型的字节与 MIME。
//
// macOS 先走系统 ImageIO（能读 HEIC/WebP/TIFF 并应用 EXIF 方向），再按需
// 转成目标格式；其他平台用 Go 图像库解码 JPEG/PNG/GIF/WebP。
func NormalizeImage(data []byte, maxSide int) ([]byte, string, error) {
	if len(data) == 0 {
		return nil, "", errors.New("ark/thumbs: 图片为空")
	}
	if maxSide <= 0 {
		maxSide = 2048
	}
	mediaType, _, err := mime.ParseMediaType(http.DetectContentType(data))
	if err != nil {
		return nil, "", fmt.Errorf("ark/thumbs: 识别图片格式失败：%w", err)
	}
	target, known := targetMIME(mediaType)

	var img image.Image
	if converted, convErr := decodePlatformImage(data, maxSide); convErr == nil && len(converted) > 0 {
		// 平台解码器已按 EXIF 方向摆正并缩放到 maxSide 以内，输出 PNG。
		img, err = png.Decode(bytes.NewReader(converted))
	} else if known {
		img, err = decodeStdImage(data, mediaType)
	} else {
		return nil, "", fmt.Errorf("ark/thumbs: 不支持的图片格式 %q", mediaType)
	}
	if err != nil {
		return nil, "", fmt.Errorf("ark/thumbs: 解码图片失败：%w", err)
	}
	if maxSideSide(img.Bounds()) > maxSide {
		img = resizeImage(img, maxSide)
	}
	return encodeTarget(img, target)
}

// targetMIME 返回规范化后要输出的格式；known 为 false 时只能靠平台解码器。
func targetMIME(mediaType string) (string, bool) {
	switch mediaType {
	case "image/jpeg", "image/jpg":
		return "image/jpeg", true
	case "image/png", "image/gif", "image/webp":
		return "image/png", true
	default:
		return "image/png", false
	}
}

func decodeStdImage(data []byte, mediaType string) (image.Image, error) {
	r := bytes.NewReader(data)
	switch mediaType {
	case "image/jpeg", "image/jpg":
		return jpeg.Decode(r)
	case "image/png":
		return png.Decode(r)
	case "image/gif":
		return gif.Decode(r)
	case "image/webp":
		return webp.Decode(r)
	default:
		return nil, fmt.Errorf("不支持的图片格式 %q", mediaType)
	}
}

func encodeTarget(img image.Image, target string) ([]byte, string, error) {
	if target == "image/jpeg" {
		out, err := encodeJPEG(img)
		if err != nil {
			return nil, "", err
		}
		return out, "image/jpeg", nil
	}
	out, err := encodePNG(img)
	if err != nil {
		return nil, "", err
	}
	if len(out) > normalizePNGLimit {
		out, err = encodeJPEG(img)
		if err != nil {
			return nil, "", err
		}
		return out, "image/jpeg", nil
	}
	return out, "image/png", nil
}

func maxSideSide(b image.Rectangle) int {
	w, h := b.Dx(), b.Dy()
	if w > h {
		return w
	}
	return h
}

func resizeImage(img image.Image, maxSide int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	scale := float64(maxSide) / float64(max(w, h))
	dstW := max(1, int(float64(w)*scale+0.5))
	dstH := max(1, int(float64(h)*scale+0.5))
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return dst
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("ark/thumbs: 编码 PNG 失败：%w", err)
	}
	return buf.Bytes(), nil
}

func encodeJPEG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: normalizeJPEGQuality}); err != nil {
		return nil, fmt.Errorf("ark/thumbs: 编码 JPEG 失败：%w", err)
	}
	return buf.Bytes(), nil
}
