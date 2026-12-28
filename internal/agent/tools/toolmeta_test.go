package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/functiontool"

	arktool "github.com/hellolyx1618/ark/internal/tool"
)

type registerProbeArgs struct {
	Value string `json:"value,omitempty"`
}

type registerProbeResult struct {
	OK bool `json:"ok"`
}

func TestToolsAddToolReportsErrors(t *testing.T) {
	ts := NewTools(ToolDeps{})
	ts.addTool(nil, errors.New("cannot register nil tool"))
	ts.addTool(staticMetaTool{name: "same"}, nil)
	ts.addTool(staticMetaTool{name: "same"}, nil)

	if _, err := ts.Tools(); err == nil || !strings.Contains(err.Error(), "duplicate tool name") {
		t.Fatalf("重名注册应让 Tools 失败：%v", err)
	}
}

func TestResolveMetaAndDefaults(t *testing.T) {
	got := resolveMeta(ToolMeta{}, []Option{
		WithReadOnly(true), WithMaxRetries(2), WithTimeout(5 * time.Second),
	})
	if !got.ReadOnly || got.Retry.MaxAttempts != 3 {
		t.Fatalf("选项没有落到工具元数据里：%+v", got)
	}
	if got.Retry.Retryable == nil {
		t.Fatal("resolveMeta 应补全默认分类器")
	}
	if got.Timeout != 5*time.Second {
		t.Fatalf("Timeout 元数据没有登记：%+v", got)
	}
}

func TestFunctionToolEnforcesTimeout(t *testing.T) {
	meta := resolveMeta(ToolMeta{}, []Option{readOnlyOption(), WithTimeout(20 * time.Millisecond)})
	built, err := arktool.NewFunctionTool(
		functiontool.Config{Name: ToolReadFile, Description: "test"},
		func(ctx adkagent.Context, _ registerProbeArgs) (registerProbeResult, error) {
			select {
			case <-ctx.Done():
				return registerProbeResult{}, ctx.Err()
			case <-time.After(5 * time.Second):
				return registerProbeResult{OK: true}, nil
			}
		},
		meta, nil,
	)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	_, err = built.Run(newTestToolContext("s"), map[string]any{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时应返回 DeadlineExceeded，实际：%v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("超时应在 20ms 左右生效，实际耗时 %v", elapsed)
	}
}
