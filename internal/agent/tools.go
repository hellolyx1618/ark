// Package agent 持有 Agent 可用的工具，以及 adk-go 事件到 MyGo 事件的桥接。
// 所有照片相关的工具（参数、实现、注册）都在 photo_tools.go。
package agent

import (
	"errors"

	"ark/internal/personal"
	"ark/internal/service"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/agent: 尚未实现（当前为框架骨架）")

// ErrInvalidArgs 表示模型给出的工具参数不合法。
//
// adk-go 的 openaimodel 发送 function tools 时关闭了 strict 参数校验且不可配置，
// 模型返回的参数只是"尽力而为"——每个工具都必须自己解析并校验入参，
// 遇到非法输入返回本错误，而不是 panic。
var ErrInvalidArgs = errors.New("ark/agent: 工具参数不合法")

// Tools 是暴露给对话模型的工具集合。照片能力依赖 service.PhotoService，
// 导入任务与文件工具依赖对应的导入服务和文件服务。
type Tools struct {
	photos   *service.PhotoService
	imports  *service.ImportService // 非空时才暴露导入任务工具
	files    *service.FileService   // 非空时才暴露普通文件工具
	personal *personal.Store        // 非空时才暴露个人上下文文件工具
}

// NewTools 创建工具集。photos、imports、files 或 personal 为 nil 时，对应能力不启用。
func NewTools(photos *service.PhotoService, imports *service.ImportService, files *service.FileService, ps *personal.Store) *Tools {
	return &Tools{photos: photos, imports: imports, files: files, personal: ps}
}
