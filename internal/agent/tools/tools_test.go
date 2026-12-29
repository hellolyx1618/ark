package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/service"
	arktool "github.com/hellolyx1618/ark/internal/tool"
)

func TestClassifyError(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		code      string
		retryable bool
	}{
		{
			name: "invalid argument",
			err:  fmt.Errorf("%w：path 不合法", ErrInvalidArgs),
			code: CodeInvalidArgument,
		},
		{
			name: "ambiguous place even when wrapped as invalid argument",
			err:  fmt.Errorf("%w：%w", ErrInvalidArgs, regions.ErrPlaceAmbiguous),
			code: CodeAmbiguous,
		},
		{
			name: "not found place",
			err:  fmt.Errorf("%w：%w", ErrInvalidArgs, regions.ErrPlaceNotFound),
			code: CodeNotFound,
		},
		{
			name: "permission denied",
			err:  fmt.Errorf("%w：~/.ssh/id_rsa", errSensitiveRead),
			code: CodePermissionDenied,
		},
		{
			name:      "read-only tool can retry unavailable",
			err:       service.ErrSidecarUnavailable,
			code:      CodeUnavailable,
			retryable: true,
		},
		{
			name: "unknown error is internal",
			err:  errors.New("boom"),
			code: CodeInternal,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyError(tc.err)
			if got == nil {
				t.Fatal("ClassifyError 不应返回 nil")
			}
			if got.Code != tc.code || got.Retryable != tc.retryable {
				t.Fatalf("classification = (%q, %v)，期望 (%q, %v)",
					got.Code, got.Retryable, tc.code, tc.retryable)
			}
			if got.Message == "" || got.Hint == "" {
				t.Fatalf("message/hint 不能为空：%+v", got)
			}
		})
	}
}

func TestToolErrorResultShape(t *testing.T) {
	result := ToolErrorResult(fmt.Errorf("%w：bad", ErrInvalidArgs), true)
	errBody, ok := result["error"].(map[string]any)
	if !ok {
		t.Fatalf("error 应是对象：%#v", result)
	}
	for _, key := range []string{"code", "retryable", "message", "hint"} {
		if _, ok := errBody[key]; !ok {
			t.Fatalf("error 缺少字段 %q：%#v", key, errBody)
		}
	}
	if errBody["code"] != CodeInvalidArgument || errBody["retryable"] != false {
		t.Fatalf("结构化错误内容不正确：%#v", errBody)
	}
}

func TestToolErrorResultAppliesReadOnlyPolicy(t *testing.T) {
	readBody := ToolErrorResult(service.ErrSidecarUnavailable, true)["error"].(map[string]any)
	if readBody["retryable"] != true {
		t.Fatalf("只读工具的 unavailable 应可重试：%#v", readBody)
	}
	writeBody := ToolErrorResult(service.ErrSidecarUnavailable, false)["error"].(map[string]any)
	if writeBody["retryable"] != false {
		t.Fatalf("写工具不能自动重试：%#v", writeBody)
	}
	if hint, _ := writeBody["hint"].(string); !strings.Contains(hint, "副作用") {
		t.Fatalf("写工具 hint 应提示先确认状态：%#v", writeBody)
	}
}

func TestToolErrorCallbackReadsReadOnlyFromMeta(t *testing.T) {
	readTool := staticMetaTool{name: "read", meta: readOnlyMeta()}
	writeTool := staticMetaTool{name: "write", meta: writeMeta()}
	cb := NewToolErrorCallback().OnToolError

	readPayload, _ := cb(nil, readTool, nil, service.ErrSidecarUnavailable)
	if got := readPayload["error"].(map[string]any)["retryable"]; got != true {
		t.Fatalf("只读工具的 OnToolError 结果应可重试：%#v", readPayload)
	}
	writePayload, _ := cb(nil, writeTool, nil, service.ErrSidecarUnavailable)
	if got := writePayload["error"].(map[string]any)["retryable"]; got != false {
		t.Fatalf("写工具的 OnToolError 结果不应可重试：%#v", writePayload)
	}
}

type retryTestArgs struct {
	Value string `json:"value,omitempty"`
}

type retryTestResult struct {
	OK bool `json:"ok"`
}

type runnableTool interface {
	Run(adkagent.Context, any) (map[string]any, error)
}

func TestManagedFuncRetriesRetryableReadOnlyErrorOnce(t *testing.T) {
	calls := 0
	tool, err := arktool.NewFunctionTool(
		functiontool.Config{Name: ToolReadFile, Description: "test"},
		func(_ adkagent.Context, _ retryTestArgs) (retryTestResult, error) {
			calls++
			if calls == 1 {
				return retryTestResult{}, service.ErrSidecarUnavailable
			}
			return retryTestResult{OK: true}, nil
		},
		resolveMeta(ToolMeta{}, []Option{readOnlyOption()}), nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Run(newTestToolContext("s"), map[string]any{}); err != nil {
		t.Fatalf("只读工具的可重试错误应自动重试成功：%v", err)
	}
	if calls != 2 {
		t.Fatalf("工具执行次数 = %d，期望 2（首次 + 一次重试）", calls)
	}
}

func TestManagedFuncDoesNotRetryWriteTool(t *testing.T) {
	calls := 0
	tool, err := arktool.NewFunctionTool(
		functiontool.Config{Name: ToolWriteFile, Description: "test"},
		func(_ adkagent.Context, _ retryTestArgs) (retryTestResult, error) {
			calls++
			return retryTestResult{}, service.ErrSidecarUnavailable
		},
		resolveMeta(ToolMeta{}, []Option{writeOption()}), nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Run(newTestToolContext("s"), map[string]any{}); !errors.Is(err, service.ErrSidecarUnavailable) {
		t.Fatalf("写工具应直接返回原错误：%v", err)
	}
	if calls != 1 {
		t.Fatalf("写工具不应自动重试，实际执行 %d 次", calls)
	}
}

func TestExecWithContext(t *testing.T) {
	t.Run("retries retryable error up to MaxAttempts", func(t *testing.T) {
		calls := 0
		result, err := arktool.ExecWithContext(context.Background(), RetryPolicy{
			MaxAttempts: 3, Backoff: time.Millisecond, Retryable: DefaultClassifier,
		}, func(context.Context) (int, error) {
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
			t.Fatalf("MaxAttempts=3 应最多执行 3 次，实际 %d 次", calls)
		}
	})

	t.Run("custom classifier can stop retry", func(t *testing.T) {
		calls := 0
		_, err := arktool.ExecWithContext(context.Background(), RetryPolicy{
			MaxAttempts: 3, Backoff: time.Millisecond,
			Retryable: func(error) bool { return false },
		}, func(context.Context) (int, error) {
			calls++
			return 0, service.ErrSidecarUnavailable
		})
		if !errors.Is(err, service.ErrSidecarUnavailable) || calls != 1 {
			t.Fatalf("Retryable 返回 false 时不应重试：calls=%d err=%v", calls, err)
		}
	})

	t.Run("non retryable error stops immediately", func(t *testing.T) {
		calls := 0
		boom := errors.New("boom")
		_, err := arktool.ExecWithContext(context.Background(), RetryPolicy{
			MaxAttempts: 3, Backoff: time.Millisecond, Retryable: DefaultClassifier,
		}, func(context.Context) (int, error) {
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
	name string
	meta ToolMeta
}

func (t staticMetaTool) Name() string { return t.name }

func (t staticMetaTool) Meta() ToolMeta { return t.meta }

func TestToolsReadsMetaProvider(t *testing.T) {
	meta := ToolMeta{ReadOnly: true, Retry: RetryPolicy{MaxAttempts: 3, Backoff: time.Millisecond}}
	ts := NewTools(ToolDeps{})
	ts.addTool(staticMetaTool{name: "meta-provider", meta: meta}, nil)
	got := toolMetaByName(t, ts, "meta-provider")
	if got.ReadOnly != meta.ReadOnly || got.Retry.MaxAttempts != meta.Retry.MaxAttempts ||
		got.Retry.Backoff != meta.Retry.Backoff {
		t.Fatalf("Meta = %+v，期望 %+v", got, meta)
	}
}

func TestToolsHasTool(t *testing.T) {
	ts := NewTools(ToolDeps{})
	if ts.HasTool("probe") {
		t.Fatal("empty tools should not have probe")
	}
	ts.addTool(staticMetaTool{name: "probe"}, nil)
	if !ts.HasTool("probe") {
		t.Fatal("registered tool should be found")
	}
	var nilTools *Tools
	if nilTools.HasTool("probe") {
		t.Fatal("nil Tools should report no tools")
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

func TestBuildToolsOnlyExposesAvailableCapabilities(t *testing.T) {
	empty, err := NewTools(ToolDeps{}).Tools()
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatalf("没有依赖时不应暴露工具：%v", empty)
	}

	photoTools := NewTools(ToolDeps{Photos: new(service.PhotoService)})
	onlyPhotos, err := photoTools.Tools()
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(onlyPhotos))
	for _, tl := range onlyPhotos {
		names = append(names, tl.Name())
	}
	want := []string{
		ToolQueryPhotosByContent, ToolQueryPhotosByTime,
		ToolQueryPhotosByPeople, ToolQueryPhotosByPlace,
	}
	if !slices.Equal(names, want) {
		t.Fatalf("只有照片服务时应只暴露照片工具：got %v, want %v", names, want)
	}

	// 经 registerFunc 构建的只读工具必须把 ReadOnly 元数据带在工具本身，
	// 否则 OnToolError 会把它误当写工具。
	meta := toolMetaByName(t, photoTools, ToolQueryPhotosByContent)
	if !meta.ReadOnly || meta.Retry.MaxAttempts != 2 || meta.Retry.Retryable == nil {
		t.Fatalf("只读工具元数据没有正确登记：meta=%+v", meta)
	}
}

func TestNewToolsExposesToolMeta(t *testing.T) {
	ts := NewTools(ToolDeps{Photos: new(service.PhotoService)})
	if !toolMetaByName(t, ts, ToolQueryPhotosByContent).ReadOnly {
		t.Fatal("NewTools 应已完成工具注册与元数据登记")
	}
	built, err := ts.Tools()
	if err != nil {
		t.Fatal(err)
	}
	if len(built) != 4 {
		t.Fatalf("Tools 应取到 4 个照片工具，实际 %d 个", len(built))
	}
}
