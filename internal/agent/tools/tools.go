// Package tools 提供对话 Agent 可用的工具：照片检索、文件、图片生成、导入任务、长期记忆。
// 各领域工具按域放在对应文件中。
package tools

import (
	"errors"

	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/service"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/tools: 尚未实现（当前为框架骨架）")

// ErrInvalidArgs 表示模型给出的工具参数不合法。
//
// adk-go 的 openaimodel 发送 function tools 时关闭了 strict 参数校验且不可配置，
// 模型返回的参数只是"尽力而为"——每个工具都必须自己解析并校验入参，
// 遇到非法输入返回本错误，而不是 panic。
var ErrInvalidArgs = errors.New("ark/tools: 工具参数不合法")

// ToolDeps 是工具集依赖的领域服务。
type ToolDeps struct {
	Photos         *service.PhotoService
	Imports        *service.ImportService
	WorkspaceFiles *service.WorkspaceFileService
	ContextFiles   *contextfiles.Store
	Settings       *service.SettingsService
	Artifacts      *service.ArtifactService
	Paths          config.Paths
}

// Tools 是暴露给对话模型的工具集合，也是所有工具执行的唯一入口。
// 对模型的参数校验、审批编排和结果整理都在这里，Runner 只负责构造和注册。
type Tools struct {
	photos         *service.PhotoService         // 非空时暴露照片检索工具
	imports        *service.ImportService        // 非空时暴露导入任务工具
	workspaceFiles *service.WorkspaceFileService // workspaceFiles 或 contextFiles 非空时暴露文件工具
	contextFiles   *contextfiles.Store           // 用于个人上下文文件和“我”的解析
	settings       *service.SettingsService      // generate_image 读取生成配置，可为 nil
	artifacts      *service.ArtifactService      // 跨工具的大内容快照，可为 nil
	paths          config.Paths
}

// NewTools 创建工具集。依赖为 nil 时对应能力在注册阶段就不暴露。
func NewTools(deps ToolDeps) *Tools {
	return &Tools{
		photos:         deps.Photos,
		imports:        deps.Imports,
		workspaceFiles: deps.WorkspaceFiles,
		contextFiles:   deps.ContextFiles,
		settings:       deps.Settings,
		artifacts:      deps.Artifacts,
		paths:          deps.Paths,
	}
}
