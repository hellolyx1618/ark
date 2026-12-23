package eval

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRunSuiteEndToEndWithLocalSSEProvider(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w,
			`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"测试"},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"回答"},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n"+
				"data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := Case{
		ID: "smoke.local_sse", Suite: "smoke", Prompt: "你好",
		Expect: Expectation{NoTools: true, AnswerContains: []string{"测试回答"}},
	}
	report, err := RunSuite(context.Background(), SuiteOptions{
		Cases:   []Case{c},
		Model:   ModelOptions{Provider: "deepseek", APIKey: "test-key", BaseURL: srv.URL, Model: "test-model"},
		Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Cases) != 1 {
		t.Fatalf("应有一个用例结果：%d", len(report.Cases))
	}
	result := report.Cases[0]
	if !result.Pass {
		t.Fatalf("简单问候用例应通过：checks=%+v judge=%+v traceErr=%+v", result.Checks, result.Judge, result.Trace)
	}
	if result.Trace == nil || result.Trace.Status != "completed" || result.Trace.SessionID == "" {
		t.Fatalf("没有完整的真实 Runner trace：%+v", result.Trace)
	}
	if result.Trace.Answer != "测试回答" {
		t.Fatalf("回答 = %q", result.Trace.Answer)
	}
	if len(result.Trace.Tools) != 0 {
		t.Fatalf("不应调用工具：%+v", result.Trace.Tools)
	}
}
