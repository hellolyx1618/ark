//go:build !darwin

package thumbs

import "errors"

// 非 macOS 上没有 ImageIO；HEIC 等格式仍交给本地模型 sidecar 转码。
func decodePlatformImage([]byte, int) ([]byte, error) {
	return nil, errors.New("ark/thumbs: 当前平台没有系统图片解码器")
}
