// Package idutil 提供本地 ID 生成工具。
package idutil

import (
	"fmt"

	"github.com/google/uuid"
)

// NewUUIDv7 生成 UUIDv7。生成的 ID 带时间序，适合做数据库主键和稳定排序依据。
func NewUUIDv7() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("idutil: 生成 UUIDv7 失败：%w", err)
	}
	return id.String(), nil
}
