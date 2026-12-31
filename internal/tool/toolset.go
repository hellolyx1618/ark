package tool

import (
	"io"

	"github.com/hellolyx1618/ark/internal/approval"

	"google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
)

// MetaResolver 根据单个工具动态解析其治理元数据（如按工具名或 MCP Annotations 区分只读/超时）
type MetaResolver func(t adktool.Tool) ToolMeta

// ManagedToolset 包装底层 adktool.Toolset，批量为其产出的工具挂载审批拦截与超时重试。
type ManagedToolset struct {
	inner       adktool.Toolset
	guard       *approval.Guard
	defaultMeta ToolMeta
	resolver    MetaResolver
	policy      PolicyProvider
}

var (
	_ adktool.Toolset = (*ManagedToolset)(nil)
	_ io.Closer       = (*ManagedToolset)(nil)
)

// ToolsetOption 配置 ManagedToolset 的可选参数
type ToolsetOption func(*ManagedToolset)

// WithDefaultMeta 设置该 Toolset 下工具的默认治理元数据
func WithDefaultMeta(meta ToolMeta) ToolsetOption {
	return func(m *ManagedToolset) {
		m.defaultMeta = meta
	}
}

// WithMetaResolver 自定义按工具动态生成 ToolMeta 的解析函数
func WithMetaResolver(fn MetaResolver) ToolsetOption {
	return func(m *ManagedToolset) {
		m.resolver = fn
	}
}

// WithPolicyProvider 设置工具集下工具的运行时超时策略提供方。
func WithPolicyProvider(policy PolicyProvider) ToolsetOption {
	return func(m *ManagedToolset) {
		m.policy = policy
	}
}

// WrapToolset 将任意 adktool.Toolset（例如 mcptoolset）升级为受统一治理的
// ManagedToolset。传入 nil 返回 nil；重复包装同一个工具集直接复用原包装。
func WrapToolset(ts adktool.Toolset, guard *approval.Guard, opts ...ToolsetOption) *ManagedToolset {
	if ts == nil {
		return nil
	}
	if existing, ok := ts.(*ManagedToolset); ok {
		return existing
	}
	m := &ManagedToolset{
		inner: ts,
		guard: guard,
		defaultMeta: ToolMeta{
			ReadOnly: false, // 外部工具默认非只读，确保首次调用触发审批确认
			Timeout:  DefaultTimeout,
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// Name 实现 adktool.Toolset 接口
func (m *ManagedToolset) Name() string {
	if m == nil || m.inner == nil {
		return ""
	}
	return m.inner.Name()
}

// Unwrap 返回底层工具集，便于运行时按需取回未包装的工具集。
func (m *ManagedToolset) Unwrap() adktool.Toolset {
	if m == nil {
		return nil
	}
	return m.inner
}

// Tools 实现 adktool.Toolset 接口：拉取底层工具列表并逐个包装为 ManagedTool
func (m *ManagedToolset) Tools(ctx agent.ReadonlyContext) ([]adktool.Tool, error) {
	if m == nil || m.inner == nil {
		return nil, nil
	}
	rawTools, err := m.inner.Tools(ctx)
	if err != nil {
		return nil, err
	}

	managed := make([]adktool.Tool, 0, len(rawTools))
	for _, t := range rawTools {
		if t == nil {
			continue
		}
		// 1. 已是 ManagedTool 时按需复用；若配置了 resolver，则拆掉旧包装重新计算元数据
		if mt, ok := t.(*ManagedTool); ok {
			if m.resolver == nil {
				managed = append(managed, t)
				continue
			}
			t = mt.Unwrap()
		}

		// 2. 确定当前工具的元数据：resolver 优先，否则使用 defaultMeta
		meta := m.defaultMeta
		if m.resolver != nil {
			meta = m.resolver(t)
		}

		// 3. 统一套上 ManagedTool 包装器
		managed = append(managed, Wrap(t, m.guard, &meta, m.policy))
	}

	return managed, nil
}

// Close 透传 io.Closer，确保关闭 Agent 时底层 mcptoolset 的连接或子进程正常释放
func (m *ManagedToolset) Close() error {
	if m == nil || m.inner == nil {
		return nil
	}
	if closer, ok := m.inner.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}
