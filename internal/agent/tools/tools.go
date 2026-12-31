package tools

import (
	"errors"
	"fmt"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/approval"
	arktool "github.com/hellolyx1618/ark/internal/tool"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/tools: 尚未实现（当前为框架骨架）")

// ErrInvalidArgs 表示模型给出的工具参数不合法。
//
// adk-go 的 openaimodel 发送 function tools 时关闭了 strict 参数校验且不可配置，
// 模型返回的参数只是"尽力而为"——每个工具都必须自己解析并校验入参，
// 遇到非法输入返回本错误，而不是 panic。
var ErrInvalidArgs = errors.New("ark/tools: 工具参数不合法")

// Group 是单个领域构建函数产出的工具集合；构建失败时 err 非空。
type Group struct {
	tools []adktool.Tool
	err   error
}

// NewGroup 用已有工具组成一个 Group，供测试注入夹具工具。
func NewGroup(ts ...adktool.Tool) Group {
	return Group{tools: ts}
}

// Catalog 是内置工具的只读目录：Runner 从这里取全部工具，skill 用它做依赖检查。
type Catalog struct {
	tools []adktool.Tool
	names map[string]bool
}

// NewCatalog 汇总各领域工具并校验名称非空且不重复；任一领域构建出错都会整体失败。
func NewCatalog(groups ...Group) (*Catalog, error) {
	var errs []error
	names := make(map[string]bool)
	var all []adktool.Tool
	for _, g := range groups {
		if g.err != nil {
			errs = append(errs, g.err)
			continue
		}
		for _, t := range g.tools {
			if t == nil {
				errs = append(errs, errors.New("cannot register nil tool"))
				continue
			}
			name := t.Name()
			if name == "" {
				errs = append(errs, errors.New("cannot register tool with empty name"))
				continue
			}
			if names[name] {
				errs = append(errs, fmt.Errorf("duplicate tool name registered: %s", name))
				continue
			}
			names[name] = true
			all = append(all, t)
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("tool catalog initialization failed: %w", errors.Join(errs...))
	}
	return &Catalog{tools: all, names: names}, nil
}

// All 返回全部工具的副本；没有目录时返回 nil。
func (c *Catalog) All() []adktool.Tool {
	if c == nil {
		return nil
	}
	out := make([]adktool.Tool, len(c.tools))
	copy(out, c.tools)
	return out
}

// HasTool 报告目录里是否有指定名称的工具，供技能依赖检查使用。
func (c *Catalog) HasTool(name string) bool {
	if c == nil {
		return false
	}
	return c.names[name]
}

// groupBuilder 收集一个领域内构建出的工具与错误。
type groupBuilder struct {
	guard  *approval.Guard
	policy arktool.PolicyProvider
	tools  []adktool.Tool
	errs   []error
}

func newGroupBuilder(guard *approval.Guard, policy arktool.PolicyProvider) *groupBuilder {
	return &groupBuilder{guard: guard, policy: policy}
}

// addFunc 构建声明式工具：统一补齐 ApprovalDenyOnly、默认超时与错误分类器。
func (b *groupBuilder) addFunc[In, Out any](
	cfg functiontool.Config,
	handler func(adkagent.Context, In) (Out, error),
	meta ToolMeta,
) {
	if b.guard == nil {
		b.errs = append(b.errs, fmt.Errorf("failed to build function tool %q: 缺少审批守卫", cfg.Name))
		return
	}
	timeout, ok := defaultToolTimeouts[cfg.Name]
	if !ok {
		b.errs = append(b.errs, fmt.Errorf("failed to build function tool %q: 缺少默认超时配置", cfg.Name))
		return
	}
	meta.Timeout = timeout
	// 内置工具的条件审批由 handler 内按需调用 checkApproval；
	// 外层 ManagedTool 前置执行 Deny 规则，覆盖工具原本免审的分支。
	meta.Approval = arktool.ApprovalDenyOnly
	if meta.Retry.Retryable == nil {
		meta.Retry.Retryable = DefaultClassifier
	}
	built, err := arktool.NewFunctionTool(cfg, handler, meta, b.guard, b.policy)
	if err != nil {
		b.errs = append(b.errs, fmt.Errorf("failed to build function tool %q: %w", cfg.Name, err))
		return
	}
	b.tools = append(b.tools, built)
}

// add 直接加入手写工具（自行实现 MetaProvider）。
func (b *groupBuilder) add(t adktool.Tool) {
	if t == nil {
		b.errs = append(b.errs, errors.New("cannot register nil tool"))
		return
	}
	b.tools = append(b.tools, t)
}

func (b *groupBuilder) group() Group {
	if len(b.errs) > 0 {
		return Group{err: errors.Join(b.errs...)}
	}
	return Group{tools: b.tools}
}
