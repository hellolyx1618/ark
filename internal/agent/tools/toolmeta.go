package tools

import (
	"context"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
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
	// Timeout 是单次工具调用的总时限（含内部重试与退避）；0 表示不限时。
	Timeout time.Duration
}

// MetaProvider 是手写工具可选的元数据能力接口，用于自描述 ToolMeta。
// 这份元数据既是 registry 的登记值，也是工具自己执行时的策略来源；手写工具
// 必须用 Exec(ctx, t.Meta(), ...) 执行，超时/重试才会真正生效。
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

// readOnlyOption / writeOption 是注册只读/写工具时使用的元数据选项。
func readOnlyOption() Option { return WithMeta(readOnlyMeta()) }
func writeOption() Option    { return WithMeta(writeMeta()) }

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

// Exec 按 ToolMeta 统一执行工具 handler：Timeout 是一次调用的总时限（含内部
// 重试和退避），Retry 决定重试策略。
//
// ctx 必须是 ADK 工具上下文：超时通过 ctx.WithAgentTimeout 派生，保留
// SessionID / Actions / ToolConfirmation 等 ADK 方法；普通的 context.WithTimeout
// 会得到一个只有 context.Context 方法的值，不能再交给工具 handler 使用。
func Exec[T any](
	ctx adkagent.Context,
	meta ToolMeta,
	fn func(adkagent.Context) (T, error),
) (T, error) {
	callCtx := ctx
	if meta.Timeout > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = ctx.WithAgentTimeout(meta.Timeout)
		defer cancel()
	}
	return ExecWithRetry(callCtx, meta.Retry, func(context.Context) (T, error) {
		return fn(callCtx)
	})
}
