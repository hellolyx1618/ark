package llm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// TestOpenAICompatibleCustomBaseURLReplaysReasoning 验证自定义 BaseURL 的
// OpenAI 兼容服务会按 text dialect 解码并回传 reasoning_content。火山方舟的
// 豆包等思考模型在工具调用后的下一轮需要这份历史；官方 OpenAI 接口不会
// 返回该字段，因此只在自定义地址时启用。
func TestOpenAICompatibleCustomBaseURLReplaysReasoning(t *testing.T) {
	var calls atomic.Int32
	var replayBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"回答","reasoning_content":"先想一下"},"finish_reason":"stop"}]}`)
			return
		}
		replayBody.Store(string(body))
		_, _ = io.WriteString(w, `{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	m, err := NewRegistry().Build(context.Background(), OpenAI, "test-key", srv.URL, "test-model")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	req := &model.LLMRequest{
		Config:   &genai.GenerateContentConfig{},
		Contents: []*genai.Content{{Role: genai.RoleUser, Parts: []*genai.Part{{Text: "hi"}}}},
	}
	var first *model.LLMResponse
	for resp, err := range m.GenerateContent(context.Background(), req, false) {
		if err != nil {
			t.Fatalf("first GenerateContent: %v", err)
		}
		first = resp
	}
	if first == nil || first.Content == nil || len(first.Content.Parts) != 2 {
		t.Fatalf("first response = %#v, want reasoning + answer", first)
	}
	if !first.Content.Parts[0].Thought || first.Content.Parts[0].Text != "先想一下" {
		t.Fatalf("first response thought = %#v", first.Content.Parts[0])
	}

	history := []*genai.Content{
		{Role: genai.RoleUser, Parts: []*genai.Part{{Text: "hi"}}},
		first.Content,
		{Role: genai.RoleUser, Parts: []*genai.Part{{Text: "继续"}}},
	}
	for _, err := range m.GenerateContent(context.Background(), &model.LLMRequest{
		Config:   &genai.GenerateContentConfig{},
		Contents: history,
	}, false) {
		if err != nil {
			t.Fatalf("second GenerateContent: %v", err)
		}
	}
	got, _ := replayBody.Load().(string)
	if !strings.Contains(got, `"reasoning_content":"先想一下"`) {
		t.Fatalf("第二轮请求没有回传 reasoning_content：%s", got)
	}
}
