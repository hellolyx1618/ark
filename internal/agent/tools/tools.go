// Package tools 提供对话 Agent 可用的工具：照片检索、文件、图片生成、导入任务、长期记忆。
// 各领域工具按域放在对应文件中。
package tools

import (
	"errors"
	"fmt"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/service"
	arktool "github.com/hellolyx1618/ark/internal/tool"
)

// 这里是**工具契约**：工具叫什么、返回什么结构。
//
// 这一层不含任何展示文案——标题、参数摘要、结果摘要、图标类别都是「怎么显示」，
// 归 gui 包（internal/gui/toolcard.go）。分界判据：「结果是什么」归 agent，
// 「怎么显示」归 gui。改字段只动这里，改文案只动 gui。
//
// 工具名用常量导出：gui 包的 ToolPresenter 注册表用它们做 key，
// 这样 internal/gui 下搜不到任何工具名字面串。

// 工具名常量。
const (
	ToolQueryPhotosByContent = "query_photos_by_content"
	ToolQueryPhotosByTime    = "query_photos_by_time"
	ToolQueryPhotosByPeople  = "query_photos_by_people"
	ToolQueryPhotosByPlace   = "query_photos_by_place"
	ToolReadFile             = "read_file"
	ToolWriteFile            = "write_file"
	ToolEditFile             = "edit_file"
	ToolListDirectory        = "list_directory"
	ToolGlob                 = "glob"
	ToolGrep                 = "grep"
	ToolRunCommand           = "run_command"
	ToolMemory               = "memory"
	ToolGenerateImage        = "generate_image"
	ToolCreateImportTask     = "create_import_task"
	ToolGetImportTask        = "get_import_task"
	ToolListImportTasks      = "list_import_tasks"
	ToolCancelImportTask     = "cancel_import_task"
	ToolRetryImportTask      = "retry_import_task"
	ToolListArtifacts        = "list_artifacts"
	ToolLoadArtifacts        = "load_artifacts"
	// ADK skilltoolset 暴露的技能工具名。
	ToolListSkills        = "list_skills"
	ToolLoadSkill         = "load_skill"
	ToolLoadSkillResource = "load_skill_resource"
)

// DisplayArgs 是所有内置工具可选的展示字段。模型填写一句简短用途，
// 宿主只用于工具行描述，不参与执行与审批；字段名与 arktool.DisplayArgName 一致。
type DisplayArgs struct {
	Description string `json:"_description,omitempty" jsonschema:"一句话中文用途，仅界面展示"`
}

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
	Approval       *approval.Guard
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
	approval       *approval.Guard // 与 MCP 工具共用的审批守卫

	built []tool.Tool
	errs  []error
}

// NewTools 创建工具集，并在此时把各领域工具注册进 Tools。
// 依赖为 nil 时对应能力不暴露；注册错误留给 Tools 方法返回。
func NewTools(deps ToolDeps) *Tools {
	guard := deps.Approval
	if guard == nil {
		// 测试或未显式注入时使用临时守卫；生产环境由 main 注入共享的持久化 Guard。
		// 即使未读盘，也要按 Paths 保护控制面文件。
		guard, _ = approval.NewGuard("", approval.WithProtectedPaths(deps.Paths.ControlFiles()...))
	}
	t := &Tools{
		photos:         deps.Photos,
		imports:        deps.Imports,
		workspaceFiles: deps.WorkspaceFiles,
		contextFiles:   deps.ContextFiles,
		settings:       deps.Settings,
		artifacts:      deps.Artifacts,
		paths:          deps.Paths,
		approval:       guard,
	}
	t.registerTools()
	return t
}

// registerFunc 构建声明式工具并收集到 Tools；注册错误留给 Tools() 返回。
func (t *Tools) registerFunc[In, Out any](
	cfg functiontool.Config,
	handler func(adkagent.Context, In) (Out, error),
	opts ...Option,
) {
	meta := resolveMeta(ToolMeta{}, opts)
	// 内置工具的条件审批由 handler 内按需调用 checkApproval；
	// 外层 ManagedTool 前置执行 Deny 规则，覆盖工具原本免审的分支。
	meta.Approval = arktool.ApprovalDenyOnly
	built, err := arktool.NewFunctionTool(cfg, handler, meta, t.approval)
	if err != nil {
		t.addTool(nil, fmt.Errorf("failed to build function tool %q: %w", cfg.Name, err))
		return
	}
	t.addTool(built, nil)
}

func (t *Tools) addTool(built tool.Tool, err error) {
	if err != nil {
		t.errs = append(t.errs, err)
		return
	}
	if built == nil {
		t.errs = append(t.errs, fmt.Errorf("cannot register nil tool"))
		return
	}
	name := built.Name()
	if name == "" {
		t.errs = append(t.errs, fmt.Errorf("cannot register tool with empty name"))
		return
	}
	for _, existing := range t.built {
		if existing.Name() == name {
			t.errs = append(t.errs, fmt.Errorf("duplicate tool name registered: %s", name))
			return
		}
	}
	t.built = append(t.built, built)
}

// registerTools 按固定顺序注册各领域工具；缺少依赖的领域由各自的
// register 方法直接返回，保持工具暴露顺序不变。
func (t *Tools) registerTools() {
	t.registerPhotoTools()
	t.registerFileTools()
	t.registerCommandTool()
	t.registerMemoryTool()
	t.registerImageTools()
	t.registerImportTaskTools()
	t.registerArtifactTools()
}

// Tools 返回已构建工具的副本；注册期错误由这里统一返回。
func (t *Tools) Tools() ([]tool.Tool, error) {
	if t == nil {
		return nil, nil
	}
	if len(t.errs) > 0 {
		return nil, fmt.Errorf("tool registry initialization failed: %w", errors.Join(t.errs...))
	}
	out := make([]tool.Tool, len(t.built))
	copy(out, t.built)
	return out, nil
}

// HasTool 报告当前注册表中是否有指定名称的工具，供技能依赖检查使用。
func (t *Tools) HasTool(name string) bool {
	if t == nil {
		return false
	}
	list, err := t.Tools()
	if err != nil {
		return false
	}
	for _, tool := range list {
		if tool.Name() == name {
			return true
		}
	}
	return false
}
