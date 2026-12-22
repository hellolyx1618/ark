package tools

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/service"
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
			err:  fmt.Errorf("%w：%w", ErrInvalidArgs, media.ErrPlaceAmbiguous),
			code: CodeAmbiguous,
		},
		{
			name: "not found place",
			err:  fmt.Errorf("%w：%w", ErrInvalidArgs, media.ErrPlaceNotFound),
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

func TestOnToolErrorReadsReadOnlyFromMeta(t *testing.T) {
	readTool := staticMetaTool{meta: readOnlyMeta()}
	writeTool := staticMetaTool{meta: writeMeta()}

	readPayload, _ := OnToolError(nil, readTool, nil, service.ErrSidecarUnavailable)
	if got := readPayload["error"].(map[string]any)["retryable"]; got != true {
		t.Fatalf("只读工具的 OnToolError 结果应可重试：%#v", readPayload)
	}
	writePayload, _ := OnToolError(nil, writeTool, nil, service.ErrSidecarUnavailable)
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
	tool, err := NewManagedFunc(functiontool.Config{Name: ToolReadFile, Description: "test"}, readOnlyMeta(), func(_ adkagent.Context, _ retryTestArgs) (retryTestResult, error) {
		calls++
		if calls == 1 {
			return retryTestResult{}, service.ErrSidecarUnavailable
		}
		return retryTestResult{OK: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	run := tool.(runnableTool)
	if _, err := run.Run(newTestToolContext("s"), map[string]any{}); err != nil {
		t.Fatalf("只读工具的可重试错误应自动重试成功：%v", err)
	}
	if calls != 2 {
		t.Fatalf("工具执行次数 = %d，期望 2（首次 + 一次重试）", calls)
	}
}

func TestManagedFuncDoesNotRetryWriteTool(t *testing.T) {
	calls := 0
	tool, err := NewManagedFunc(functiontool.Config{Name: ToolWriteFile, Description: "test"}, writeMeta(), func(_ adkagent.Context, _ retryTestArgs) (retryTestResult, error) {
		calls++
		return retryTestResult{}, service.ErrSidecarUnavailable
	})
	if err != nil {
		t.Fatal(err)
	}
	run := tool.(runnableTool)
	if _, err := run.Run(newTestToolContext("s"), map[string]any{}); !errors.Is(err, service.ErrSidecarUnavailable) {
		t.Fatalf("写工具应直接返回原错误：%v", err)
	}
	if calls != 1 {
		t.Fatalf("写工具不应自动重试，实际执行 %d 次", calls)
	}
}
