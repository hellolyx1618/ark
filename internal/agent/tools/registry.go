package tools

import (
	"errors"
	"fmt"
	"sync"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// Option 修改 RegisterFunc 注册使用的 ToolMeta。
type Option func(*ToolMeta)

// WithMeta 整体替换元数据。
func WithMeta(meta ToolMeta) Option {
	return func(m *ToolMeta) {
		*m = meta
	}
}

// WithReadOnly 设置工具是否只读。
func WithReadOnly(readOnly bool) Option {
	return func(m *ToolMeta) {
		m.ReadOnly = readOnly
	}
}

// WithRetry 整体替换重试策略。
func WithRetry(policy RetryPolicy) Option {
	return func(m *ToolMeta) {
		m.Retry = policy
	}
}

// WithMaxRetries 设置额外重试次数（0 表示不重试）。
func WithMaxRetries(n int) Option {
	return func(m *ToolMeta) {
		m.Retry.MaxRetries = n
	}
}

// WithBackoff 设置重试退避时间。
func WithBackoff(backoff time.Duration) Option {
	return func(m *ToolMeta) {
		m.Retry.Backoff = backoff
	}
}

// WithClassifier 设置错误分类器。
func WithClassifier(classifier ErrorClassifier) Option {
	return func(m *ToolMeta) {
		m.Retry.Classifier = classifier
	}
}

// WithTimeout 设置单次工具调用的总时限（含内部重试与退避）；0 表示不限时。
func WithTimeout(timeout time.Duration) Option {
	return func(m *ToolMeta) {
		m.Timeout = timeout
	}
}

// Registry 保存一次构建中注册的工具及其元数据。并发安全。
// 元数据按工具名索引，所以工具名必须唯一；名称重复会被记为构建错误。
type Registry struct {
	mu    sync.RWMutex
	tools []adktool.Tool
	metas map[string]ToolMeta
	errs  []error
}

// NewRegistry 创建空的工具注册表。
func NewRegistry() *Registry {
	return &Registry{metas: make(map[string]ToolMeta)}
}

// Register 注册任意原生 adktool.Tool（兼容手写工具）。元数据只取手写工具
// Meta() 的值，未实现 MetaProvider 时按零值（写工具）登记；这里不支持覆盖。
//
// 手写工具要让它 Meta() 里的超时/重试真正生效，必须自己在 handler 里通过
// Exec / ExecWithRetry 执行。registry 只保存这份元数据的快照，供 OnToolError
// 等按工具名查询。
func (r *Registry) Register(t adktool.Tool) {
	if t == nil {
		r.recordErr(fmt.Errorf("cannot register nil tool"))
		return
	}
	var meta ToolMeta
	if provider, ok := t.(MetaProvider); ok {
		meta = provider.Meta()
	}
	r.registerResolved(t, r.resolveMeta(meta, nil))
}

// RegisterFunc 泛型注册函数：使用 opts 声明元数据，并自动织入重试引擎。
func RegisterFunc[In, Out any](
	r *Registry,
	cfg functiontool.Config,
	handler func(adkagent.Context, In) (Out, error),
	opts ...Option,
) {
	meta := r.resolveMeta(ToolMeta{}, opts)
	wrappedHandler := func(ctx adkagent.Context, in In) (Out, error) {
		return Exec(ctx, meta, func(callCtx adkagent.Context) (Out, error) {
			return handler(callCtx, in)
		})
	}

	t, err := functiontool.New(cfg, wrappedHandler)
	if err != nil {
		r.recordErr(fmt.Errorf("failed to build function tool %q: %w", cfg.Name, err))
		return
	}
	r.registerResolved(t, meta)
}

// resolveMeta 应用 opts，并兜底补全默认错误分类器。
func (r *Registry) resolveMeta(meta ToolMeta, opts []Option) ToolMeta {
	for _, opt := range opts {
		if opt != nil {
			opt(&meta)
		}
	}
	if meta.Retry.Classifier == nil {
		meta.Retry.Classifier = DefaultClassifier
	}
	return meta
}

// registerResolved 把已解析好元数据的工具放进注册表。调用方不持有 r.mu。
func (r *Registry) registerResolved(t adktool.Tool, meta ToolMeta) {
	r.mu.Lock()
	defer r.mu.Unlock()

	name := t.Name()
	if name == "" {
		r.errs = append(r.errs, fmt.Errorf("cannot register tool with empty name"))
		return
	}
	if _, exists := r.metas[name]; exists {
		r.errs = append(r.errs, fmt.Errorf("duplicate tool name registered: %s", name))
		return
	}
	r.tools = append(r.tools, t)
	r.metas[name] = meta
}

// MetaByName 按工具名查询元数据。
func (r *Registry) MetaByName(name string) (ToolMeta, bool) {
	if r == nil {
		return ToolMeta{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	meta, ok := r.metas[name]
	return meta, ok
}

// IsReadOnly 报告工具是否登记为只读；未登记的工具返回 false（按写工具处理）。
func (r *Registry) IsReadOnly(name string) bool {
	meta, ok := r.MetaByName(name)
	return ok && meta.ReadOnly
}

// Tools 返回按注册顺序排列的工具副本。任何注册期错误都会让它失败。
func (r *Registry) Tools() ([]adktool.Tool, error) {
	if r == nil {
		return nil, nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.errs) > 0 {
		return nil, fmt.Errorf("tool registry initialization failed: %w", errors.Join(r.errs...))
	}
	out := make([]adktool.Tool, len(r.tools))
	copy(out, r.tools)
	return out, nil
}

func (r *Registry) recordErr(err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs = append(r.errs, err)
}
