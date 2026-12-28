package tools

import (
	"time"

	adktool "google.golang.org/adk/v2/tool"

	arktool "github.com/hellolyx1618/ark/internal/tool"
)

const defaultRetryBackoff = 100 * time.Millisecond

// ErrorClassifier / RetryPolicy / ToolMeta 统一复用 internal/tool 的定义，
// 内置工具和 MCP 工具共享同一套超时/重试语义。
type (
	ErrorClassifier = arktool.ErrorClassifier
	RetryPolicy     = arktool.RetryPolicy
	ToolMeta        = arktool.ToolMeta
)

// MetaProvider 是手写工具可选的自描述元数据能力接口。
// ManagedTool 自动实现该接口，手写工具需要自己实现 Meta() 并在 Run 内通过
// internal/tool 的 ExecWithRetry / ExecWithContext 执行，元数据才会真正生效。
type MetaProvider interface {
	adktool.Tool
	Meta() ToolMeta
}

// DefaultClassifier 直接基于现有 ClassifyError 的可重试判断。
func DefaultClassifier(err error) bool {
	classified := ClassifyError(err)
	return classified != nil && classified.Retryable
}

// readOnlyMeta 返回普通只读工具的默认元数据：可重试一次，退避 100ms。
func readOnlyMeta() ToolMeta {
	return ToolMeta{
		ReadOnly: true,
		Retry: RetryPolicy{
			MaxAttempts: 2,
			Backoff:     defaultRetryBackoff,
			Retryable:   DefaultClassifier,
		},
	}
}

// writeMeta 返回写工具的默认元数据：不自动重试。写操作可能已有副作用。
func writeMeta() ToolMeta { return ToolMeta{} }

// readOnlyOption / writeOption 是注册只读/写工具时使用的元数据选项。
func readOnlyOption() Option { return WithMeta(readOnlyMeta()) }
func writeOption() Option    { return WithMeta(writeMeta()) }

// Option 修改 built-in 工具构建时使用的 ToolMeta。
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
		if n <= 0 {
			m.Retry.MaxAttempts = 1
			return
		}
		m.Retry.MaxAttempts = n + 1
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
		m.Retry.Retryable = classifier
	}
}

// WithTimeout 设置单次工具调用的总时限（含内部重试与退避）；0 表示不限时。
func WithTimeout(timeout time.Duration) Option {
	return func(m *ToolMeta) {
		m.Timeout = timeout
	}
}

// resolveMeta 应用 opts，并兜底补全默认错误分类器。
func resolveMeta(meta ToolMeta, opts []Option) ToolMeta {
	for _, opt := range opts {
		if opt != nil {
			opt(&meta)
		}
	}
	if meta.Retry.Retryable == nil {
		meta.Retry.Retryable = DefaultClassifier
	}
	return meta
}
