package agent

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"
)

const (
	// MaxImageBytes 是单张输入图片的大小上限（10 MiB）。
	MaxImageBytes = 10 << 20
	// MaxImagesPerTurn 是一轮对话最多附带的图片张数。
	MaxImagesPerTurn = 4
)

// InputPart 是一轮输入中的一个片段；Text 与 Image 二选一。
type InputPart struct {
	Text  string      `json:"text,omitempty"`
	Image *ImageInput `json:"image,omitempty"`
}

// ImageInput 是已规范化、可直接放进 genai.Blob 的图片。
type ImageInput struct {
	Data     []byte `json:"-"`
	MIMEType string `json:"mimeType"`
	Name     string `json:"name,omitempty"`
}

// TextInput 构造纯文本输入，收口只有文字的常见调用点。
func TextInput(text string) RunInput {
	return RunInput{Parts: []InputPart{{Text: text}}}
}

// PromptText 返回本轮所有文本片段拼起来的内容。
func (in RunInput) PromptText() string {
	texts := make([]string, 0, len(in.Parts))
	for _, part := range in.Parts {
		if part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// HasImages 报告本轮是否带有图片。
func (in RunInput) HasImages() bool {
	for _, part := range in.Parts {
		if part.Image != nil {
			return true
		}
	}
	return false
}

// SupportedImageMIME 按魔数识别图片格式，并返回下游可直接接收的 MIME。
func SupportedImageMIME(data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("ark/agent: 图片为空")
	}
	if len(data) > MaxImageBytes {
		return "", fmt.Errorf("ark/agent: 单张图片不能超过 %d MB", MaxImageBytes>>20)
	}
	mediaType, _, err := mime.ParseMediaType(http.DetectContentType(data))
	if err != nil {
		return "", fmt.Errorf("ark/agent: 无法识别图片格式：%w", err)
	}
	switch mediaType {
	case "image/jpeg", "image/jpg":
		return "image/jpeg", nil
	case "image/png", "image/gif", "image/webp":
		return mediaType, nil
	default:
		return "", fmt.Errorf("ark/agent: 不支持的图片格式 %q（支持 JPEG / PNG / GIF / WebP）", mediaType)
	}
}
