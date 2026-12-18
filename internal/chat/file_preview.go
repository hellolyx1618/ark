package chat

import "strings"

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
