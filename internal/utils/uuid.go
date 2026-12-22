// Package utils 提供 Ark 的通用基础工具：本地 ID 生成与时间存储转换。
package utils

import (
	"fmt"

	"github.com/google/uuid"
)

// NewUUIDv7 生成 UUIDv7。生成的 ID 带时间序，适合做数据库主键和稳定排序依据。
func NewUUIDv7() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("utils: 生成 UUIDv7 失败：%w", err)
	}
	return id.String(), nil
}

// UUIDv7Provider 返回一个生成 UUIDv7 的函数，可直接交给 adk-go 的
// platform.WithUUIDProvider，让框架生成的 ID 也带时序。
//
// google/uuid 的 NewV7 用包级单调计数器保证同一毫秒内严格递增，字典序就是生成序，
// 所以同一个进程里 Ark 自己生成的 ID 与框架生成的 ID 排在一起，顺序仍然正确。
func UUIDv7Provider() func() string {
	return func() string {
		id, err := NewUUIDv7()
		if err != nil {
			// 随机源不可用时退回 v4：ID 仍然唯一，只是失去时序。
			return uuid.NewString()
		}
		return id
	}
}
