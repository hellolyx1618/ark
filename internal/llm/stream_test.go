package llm

import (
	"context"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// scriptedLLM yields prepared responses, like the completions adapter does:
// one partial response per text delta, then one final non-partial response.
type scriptedLLM struct {
	responses  []*model.LLMResponse
	lastStream bool
}

func (*scriptedLLM) Name() string { return "scripted" }

func (*scriptedLLM) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *scriptedLLM) GenerateContent(_ context.Context, _ *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	m.lastStream = stream
	return func(yield func(*model.LLMResponse, error) bool) {
		for _, resp := range m.responses {
			if !yield(resp, nil) {
				return
			}
		}
	}
}

func collectResponses(t *testing.T, seq iter.Seq2[*model.LLMResponse, error]) []*model.LLMResponse {
	t.Helper()
	var out []*model.LLMResponse
	for resp, err := range seq {
		if err != nil {
			t.Fatalf("GenerateContent: %v", err)
		}
		out = append(out, resp)
	}
	return out
}

func TestStreamTextModelRebuildsFinalAnswerText(t *testing.T) {
	partialOne := &model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "想", Thought: true},
			{Text: "你"},
		}},
		Partial: true,
	}
	partialTwo := &model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "法", Thought: true},
			{Text: "好"},
		}},
		Partial: true,
	}
	originalFinal := &model.LLMResponse{
		Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
			{Text: "想法", Thought: true},
			{Text: "你\n好"},
			{FunctionCall: &genai.FunctionCall{ID: "call-1", Name: "lookup", Args: map[string]any{"q": "x"}}},
		}},
		TurnComplete:  true,
		ModelVersion:  "scripted-v1",
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{TotalTokenCount: 42},
	}
	inner := &scriptedLLM{responses: []*model.LLMResponse{partialOne, partialTwo, originalFinal}}
	got := collectResponses(t, (&streamTextModel{LLM: inner}).GenerateContent(context.Background(), nil, true))
	if len(got) != 3 {
		t.Fatalf("got %d responses, want 3", len(got))
	}
	if !inner.lastStream {
		t.Fatal("wrapper did not request streaming from the inner model")
	}
	if got[0] != partialOne || got[1] != partialTwo {
		t.Fatal("partial responses should pass through unchanged")
	}
	final := got[2]
	if final == originalFinal {
		t.Fatal("the final response should be copied before changing its text")
	}
	if originalFinal.Content.Parts[1].Text != "你\n好" {
		t.Fatal("the inner model's final response was mutated")
	}
	if len(final.Content.Parts) != 3 {
		t.Fatalf("final response has %d parts, want 3", len(final.Content.Parts))
	}
	if part := final.Content.Parts[0]; part == nil || !part.Thought || part.Text != "想法" {
		t.Errorf("thought part = %#v, want unchanged reasoning", part)
	}
	if part := final.Content.Parts[1]; part == nil || part.Thought || part.Text != "你好" {
		t.Errorf("answer part = %#v, want concatenated streamed text", part)
	}
	if part := final.Content.Parts[2]; part == nil || part.FunctionCall == nil || part.FunctionCall.Name != "lookup" {
		t.Errorf("function call part = %#v, want unchanged tool call", part)
	}
	if final.UsageMetadata != originalFinal.UsageMetadata {
		t.Error("usage metadata should be preserved")
	}
	if final.ModelVersion != "scripted-v1" || !final.TurnComplete {
		t.Errorf("final metadata changed: model=%q turnComplete=%v", final.ModelVersion, final.TurnComplete)
	}
}

func TestStreamTextModelKeepsNewlinesInsideDeltas(t *testing.T) {
	first := &model.LLMResponse{
		Content: genai.NewContentFromText("第一行\n", genai.RoleModel),
		Partial: true,
	}
	second := &model.LLMResponse{
		Content: genai.NewContentFromText("第二行", genai.RoleModel),
		Partial: true,
	}
	final := &model.LLMResponse{
		Content:      genai.NewContentFromText("第一行\n\n第二行", genai.RoleModel),
		TurnComplete: true,
	}
	inner := &scriptedLLM{responses: []*model.LLMResponse{first, second, final}}
	got := collectResponses(t, (&streamTextModel{LLM: inner}).GenerateContent(context.Background(), nil, true))
	if text := got[2].Content.Parts[0].Text; text != "第一行\n第二行" {
		t.Errorf("final text = %q, want the deltas concatenated without the join newline", text)
	}
}

func TestStreamTextModelLeavesFinalWithoutPartialTextAlone(t *testing.T) {
	final := &model.LLMResponse{
		Content:      genai.NewContentFromText("a\nb", genai.RoleModel),
		TurnComplete: true,
	}
	inner := &scriptedLLM{responses: []*model.LLMResponse{final}}
	got := collectResponses(t, (&streamTextModel{LLM: inner}).GenerateContent(context.Background(), nil, true))
	if got[0] != final {
		t.Fatal("a final response with no streamed text should pass through unchanged")
	}
	if got[0].Content.Parts[0].Text != "a\nb" {
		t.Fatal("final text was changed without streamed text to rebuild it from")
	}
}

// TestBuildRepairsStreamedAnswerText drives the real completions adapter with
// an SSE server. Before the wrapper, its final response joined these deltas as
// "你\n好\n，\n世界"; that is what ADK stored and what reopening restored.
func TestBuildRepairsStreamedAnswerText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w,
			`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"先想"},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"reasoning_content":"一下"},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"你"},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"好"},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"，"},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"世界"},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"x","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n"+
				"data: [DONE]\n\n")
	}))
	defer srv.Close()

	m, err := NewRegistry().Build(context.Background(), DeepSeek, "test-key", srv.URL, "test-model")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var final *model.LLMResponse
	partials := 0
	for resp, err := range m.GenerateContent(context.Background(), &model.LLMRequest{
		Config:   &genai.GenerateContentConfig{},
		Contents: []*genai.Content{{Role: genai.RoleUser, Parts: []*genai.Part{{Text: "hi"}}}},
	}, true) {
		if err != nil {
			t.Fatalf("GenerateContent: %v", err)
		}
		if resp.Partial {
			partials++
			continue
		}
		final = resp
	}
	if final == nil {
		t.Fatal("no final response")
	}
	if partials == 0 {
		t.Fatal("the adapter did not yield streamed partial responses")
	}
	parts := final.Content.Parts
	if len(parts) != 2 {
		t.Fatalf("final response has %d parts, want reasoning + answer: %#v", len(parts), parts)
	}
	if !parts[0].Thought || parts[0].Text != "先想一下" {
		t.Errorf("thought part = %#v, want concatenated reasoning", parts[0])
	}
	if parts[1].Thought || parts[1].Text != "你好，世界" {
		t.Errorf("answer part = %q, want the streamed text without inserted newlines", parts[1].Text)
	}
}
