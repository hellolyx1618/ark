package tools

import (
	"context"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

const defaultRetryBackoff = 100 * time.Millisecond

// ErrorClassifier 判断错误是否适合自动重试。
type ErrorClassifier func(err error) bool

// RetryPolicy 是工具的重试配置。
type RetryPolicy struct {
	MaxRetries int
	Backoff    time.Duration
	Classifier ErrorClassifier
}

// ToolMeta 是 ADK tool.Tool 没有表达的生命周期元数据。
type ToolMeta struct {
	ReadOnly bool
	Retry    RetryPolicy
}

// MetaProvider 是手写工具可选的元数据能力接口，用于自描述 ToolMeta。
type MetaProvider interface {
	adktool.Tool
	Meta() ToolMeta
}

// readOnlyMeta 返回普通只读工具的默认元数据：可重试一次，退避 100ms。
func readOnlyMeta() ToolMeta {
	return ToolMeta{
		ReadOnly: true,
		Retry: RetryPolicy{
			MaxRetries: 1,
			Backoff:    defaultRetryBackoff,
			Classifier: DefaultClassifier,
		},
	}
}

// writeMeta 返回写工具的默认元数据：不自动重试。写操作可能已有副作用。
func writeMeta() ToolMeta {
	return ToolMeta{}
}

// DefaultClassifier 直接基于现有 ClassifyError 的可重试判断。
func DefaultClassifier(err error) bool {
	classified := ClassifyError(err)
	return classified != nil && classified.Retryable
}

// toolMetaOf 读取工具元数据；没有实现 MetaProvider 的工具返回零值。
func toolMetaOf(t adktool.Tool) ToolMeta {
	if provider, ok := t.(MetaProvider); ok {
		return provider.Meta()
	}
	return ToolMeta{}
}

// ExecWithRetry 统一执行工具 handler，按 policy.Classifier 判断错误是否可重试
// 并做退避重试。Classifier 为空时使用 DefaultClassifier。
// 写工具应把 Meta.Retry.MaxRetries 设为 0。
func ExecWithRetry[T any](
	ctx context.Context,
	policy RetryPolicy,
	fn func(context.Context) (T, error),
) (T, error) {
	var zero T
	attempts := 1
	if policy.MaxRetries > 0 {
		attempts += policy.MaxRetries
	}
	backoff := policy.Backoff
	if backoff <= 0 {
		backoff = defaultRetryBackoff
	}
	classifier := policy.Classifier
	if classifier == nil {
		classifier = DefaultClassifier
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if err := ctx.Err(); err != nil {
			return zero, context.Cause(ctx)
		}
		result, err := fn(ctx)
		if err == nil {
			return result, nil
		}
		lastErr = err
		if i == attempts-1 {
			break
		}
		if !classifier(err) {
			break
		}

		timer := time.NewTimer(backoff * time.Duration(i+1))
		select {
		case <-ctx.Done():
			timer.Stop()
			return zero, context.Cause(ctx)
		case <-timer.C:
		}
	}
	return zero, lastErr
}

// NewManagedFunc 替代 functiontool.New，保留所有原生 Config 能力，
// 并把 meta.Retry 交给统一执行器，注入错误分类与退避重试。
func NewManagedFunc[In, Out any](
	cfg functiontool.Config,
	meta ToolMeta,
	handler func(adkagent.Context, In) (Out, error),
) (adktool.Tool, error) {
	wrappedHandler := func(ctx adkagent.Context, in In) (Out, error) {
		return ExecWithRetry(ctx, meta.Retry, func(context.Context) (Out, error) {
			return handler(ctx, in)
		})
	}
	return functiontool.New(cfg, wrappedHandler)
}
