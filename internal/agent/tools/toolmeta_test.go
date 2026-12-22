package tools

import (
	"context"
	"errors"
	"testing"
	"time"

	adktool "google.golang.org/adk/v2/tool"

	"github.com/hellolyx1618/ark/internal/service"
)

func TestExecWithRetry(t *testing.T) {
	t.Run("retries retryable error up to MaxRetries", func(t *testing.T) {
		calls := 0
		result, err := ExecWithRetry(context.Background(), RetryPolicy{MaxRetries: 2, Backoff: time.Millisecond}, func(context.Context) (int, error) {
			calls++
			if calls < 3 {
				return 0, service.ErrSidecarUnavailable
			}
			return 42, nil
		})
		if err != nil || result != 42 {
			t.Fatalf("重试后应成功：result=%d err=%v", result, err)
		}
		if calls != 3 {
			t.Fatalf("MaxRetries=2 应最多执行 3 次，实际 %d 次", calls)
		}
	})

	t.Run("custom classifier can stop retry", func(t *testing.T) {
		calls := 0
		_, err := ExecWithRetry(context.Background(), RetryPolicy{
			MaxRetries: 2, Backoff: time.Millisecond,
			Classifier: func(error) bool { return false },
		}, func(context.Context) (int, error) {
			calls++
			return 0, service.ErrSidecarUnavailable
		})
		if !errors.Is(err, service.ErrSidecarUnavailable) || calls != 1 {
			t.Fatalf("Classifier 返回 false 时不应重试：calls=%d err=%v", calls, err)
		}
	})

	t.Run("non retryable error stops immediately", func(t *testing.T) {
		calls := 0
		boom := errors.New("boom")
		_, err := ExecWithRetry(context.Background(), RetryPolicy{MaxRetries: 2, Backoff: time.Millisecond}, func(context.Context) (int, error) {
			calls++
			return 0, boom
		})
		if !errors.Is(err, boom) || calls != 1 {
			t.Fatalf("不可重试错误应执行一次后直接返回：calls=%d err=%v", calls, err)
		}
	})

}

type staticMetaTool struct {
	adktool.Tool
	meta ToolMeta
}

func (t staticMetaTool) Meta() ToolMeta { return t.meta }

func TestToolMetaOfReadsMetaProvider(t *testing.T) {
	meta := ToolMeta{ReadOnly: true, Retry: RetryPolicy{MaxRetries: 2, Backoff: time.Millisecond}}
	got := toolMetaOf(staticMetaTool{meta: meta})
	if got.ReadOnly != meta.ReadOnly || got.Retry.MaxRetries != meta.Retry.MaxRetries ||
		got.Retry.Backoff != meta.Retry.Backoff {
		t.Fatalf("toolMetaOf = %+v，期望 %+v", got, meta)
	}
}

func TestDefaultClassifier(t *testing.T) {
	if !DefaultClassifier(service.ErrSidecarUnavailable) {
		t.Fatal("可重试的 ToolError 应返回 true")
	}
	if DefaultClassifier(context.Canceled) {
		t.Fatal("context.Canceled 不应重试")
	}
	if DefaultClassifier(errors.New("boom")) {
		t.Fatal("普通业务错误不应自动重试")
	}
}
