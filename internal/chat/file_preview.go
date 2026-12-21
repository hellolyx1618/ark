package chat

import (
	"mime"
	"strings"
)

// maxFilePreviewBytes 限制自动读入内存的文本预览大小；更大的文本保留按需加载。
const maxFilePreviewBytes = 1 << 20

func fileKindFromMime(mime string) FileKind {
	if isImageMime(mime) {
		return FileImage
	}
	return FileDocument
}

func isImageMime(mime string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/")
}

func isTextFileMime(mime string) bool {
	mime = strings.ToLower(strings.TrimSpace(mime))
	return strings.HasPrefix(mime, "text/") ||
		mime == "application/json" || strings.HasSuffix(mime, "+json") ||
		mime == "application/xml" || strings.HasSuffix(mime, "+xml")
}

// isMarkdownMime 只匹配明确声明为 Markdown 的文本类型。不能根据文件名或
// 内容猜：普通 .txt、代码和用户自定义文本必须继续按原样预览。
func isMarkdownMime(mimeType string) bool {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(mimeType))
	if err != nil {
		return false
	}
	return mediaType == "text/markdown" || mediaType == "text/x-markdown"
}
