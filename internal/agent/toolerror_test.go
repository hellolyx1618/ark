package agent

import (
	"context"
	"iter"
	"sync/atomic"
	"testing"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/store"
)

type invalidArgToolErrorModel struct {
	calls atomic.Int64
}

func (*invalidArgToolErrorModel) Name() string { return "fake-invalid-arg-tool-error" }

func (*invalidArgToolErrorModel) Capabilities() adkmodel.Capabilities {
	return adkmodel.Capabilities{}
}

func (m *invalidArgToolErrorModel) GenerateContent(_ context.Context, _ *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		if m.calls.Add(1) == 1 {
			yield(&adkmodel.LLMResponse{
				Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{
					FunctionCall: &genai.FunctionCall{
						ID:   "call_bad_read",
						Name: "read_file",
						Args: map[string]any{"path": "relative.txt"},
					},
				}}},
				TurnComplete: true,
			}, nil)
			return
		}
		yield(&adkmodel.LLMResponse{
			Content:      genai.NewContentFromText("已完成", genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

func TestToolErrorsReachModelAsStructuredFunctionResponse(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, &invalidArgToolErrorModel{})
	convID, err := r.createSession(ctx, "结构化错误")
	if err != nil {
		t.Fatal(err)
	}
	evs := runStream(t, r, ctx, convID, "读一个相对路径")
	if runErr := runErrorEventOf(evs); runErr != nil {
		t.Fatalf("工具错误应交给模型恢复，而不是 RUN_ERROR：%+v", runErr)
	}

	var response map[string]any
	for _, ev := range storedSessionEvents(t, r, convID) {
		if ev.Content == nil {
			continue
		}
		for _, part := range ev.Content.Parts {
			if part != nil && part.FunctionResponse != nil && part.FunctionResponse.Name == "read_file" {
				response = part.FunctionResponse.Response
			}
		}
	}
	if response == nil {
		t.Fatal("会话事件里没有 read_file 的 FunctionResponse")
	}
	body, ok := response["error"].(map[string]any)
	if !ok {
		t.Fatalf("FunctionResponse.error 应是结构化对象：%#v", response)
	}
	if body["code"] != "invalid_argument" || body["retryable"] != false {
		t.Fatalf("结构化错误内容不正确：%#v", body)
	}
	if body["message"] == "" || body["hint"] == "" {
		t.Fatalf("结构化错误必须带 message 和 hint：%#v", body)
	}
}
