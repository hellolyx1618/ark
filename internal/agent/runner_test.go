package agent

import (
	"context"
	"errors"
	"iter"
	"strings"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/app"
	"ark/internal/store"
)

type fakeEmbedder struct{}

func (fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = make([]float32, store.EmbeddingDim)
		out[i][0] = 1
	}
	return out, nil
}

type streamingModel struct{ chunks []string }

func (*streamingModel) Name() string { return "fake-streaming" }

func (*streamingModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *streamingModel) GenerateContent(_ context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		for _, chunk := range m.chunks {
			resp := &model.LLMResponse{
				Content: genai.NewContentFromText(chunk, genai.RoleModel),
				Partial: true,
			}
			if !yield(resp, nil) {
				return
			}
		}
		yield(&model.LLMResponse{
			Content:      genai.NewContentFromText("你好", genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

type recordingModel struct {
	seen [][]string
}

func (m *recordingModel) Name() string { return "fake-recording" }

func (*recordingModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *recordingModel) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	var texts []string
	for _, content := range req.Contents {
		for _, part := range content.Parts {
			if part != nil {
				texts = append(texts, part.Text)
			}
		}
	}
	m.seen = append(m.seen, texts)
	return func(yield func(*model.LLMResponse, error) bool) {
		for _, chunk := range []string{"好", "的"} {
			if !yield(&model.LLMResponse{
				Content: genai.NewContentFromText(chunk, genai.RoleModel),
				Partial: true,
			}, nil) {
				return
			}
		}
		yield(&model.LLMResponse{
			Content:      genai.NewContentFromText("好的", genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

type titleModel struct {
	text   string
	err    error
	prompt string
}

func (m *titleModel) Name() string { return "fake-title" }

func (*titleModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *titleModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	for _, content := range req.Contents {
		for _, part := range content.Parts {
			if part != nil {
				m.prompt += part.Text
			}
		}
	}
	return func(yield func(*model.LLMResponse, error) bool) {
		if m.err != nil {
			yield(nil, m.err)
			return
		}
		yield(&model.LLMResponse{Content: genai.NewContentFromText(m.text, genai.RoleModel)}, nil)
	}
}

func TestGenerateSessionTitle(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	mdl := &titleModel{text: "  北京三日漫游。\n"}
	r := NewRunnerWithModel(st, fakeEmbedder{}, mdl, nil)
	if got := r.GenerateSessionTitle(ctx, "帮我总结北京三天的行程"); got != "北京三日漫游" {
		t.Fatalf("LLM 标题应被清洗：得到 %q", got)
	}
	if !strings.Contains(mdl.prompt, "帮我总结北京三天的行程") {
		t.Fatalf("标题 prompt 应包含原查询：%q", mdl.prompt)
	}

	failing := NewRunnerWithModel(st, fakeEmbedder{}, &titleModel{err: errors.New("boom")}, nil)
	if got := failing.GenerateSessionTitle(ctx, "任意问题"); got != "" {
		t.Fatalf("模型失败时应返回空串让调用方回退：得到 %q", got)
	}

	sessionID, err := r.CreateSession(ctx, "兜底标题")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateSessionTitle(ctx, sessionID, "北京三日漫游"); err != nil {
		t.Fatal(err)
	}
	convs, err := st.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 1 || convs[0].Title != "北京三日漫游" {
		t.Fatalf("标题更新没有落库：%+v", convs)
	}
}

func TestRunnerUsesNativeSessionHistory(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	mdl := &recordingModel{}
	r := NewRunnerWithModel(st, fakeEmbedder{}, mdl, nil)

	convID, err := r.CreateSession(ctx, "上次我说过北京")
	if err != nil {
		t.Fatal(err)
	}
	if convID == "" {
		t.Fatal("CreateSession 没有返回 session ID")
	}
	if _, err := r.Send(ctx, convID, "上次我说过北京"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Send(ctx, convID, "你还记得吗"); err != nil {
		t.Fatal(err)
	}
	if len(mdl.seen) != 2 {
		t.Fatalf("模型应被调用两次，实际 %d 次", len(mdl.seen))
	}
	joined := strings.Join(mdl.seen[1], "|")
	if !strings.Contains(joined, "上次我说过北京") || !strings.Contains(joined, "好的") {
		t.Fatalf("第二轮请求没有带上 ADK 会话历史：%s", joined)
	}
}

func TestRunnerSendStreamsAndPersists(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	var deltas strings.Builder
	done := 0
	var emittedID string
	r := NewRunnerWithModel(st, fakeEmbedder{}, &streamingModel{chunks: []string{"你", "好"}},
		func(p app.AgentTokenPayload) {
			emittedID = p.ConvID
			deltas.WriteString(p.Delta)
			if p.Done {
				done++
			}
		})

	convID, err := r.CreateSession(ctx, "你好")
	if err != nil {
		t.Fatal(err)
	}
	msgID, err := r.Send(ctx, convID, "你好")
	if err != nil {
		t.Fatal(err)
	}
	if msgID == "" {
		t.Fatal("没有返回回复消息 ID")
	}
	if emittedID != convID {
		t.Fatalf("事件应携带同一个会话 ID：得到 %q，应为 %q", emittedID, convID)
	}
	if deltas.String() != "你好" {
		t.Fatalf("流式增量应为“你好”，实际 %q", deltas.String())
	}
	if done != 1 {
		t.Fatalf("应只推送一次 Done，实际 %d 次", done)
	}
	convs, err := st.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 1 || convs[0].ID != convID {
		t.Fatalf("侧栏 ID 应与 ADK 新建的 session ID 一致：%+v / %q", convs, convID)
	}
	if convs[0].Title != "你好" {
		t.Fatalf("首问应回填为会话标题：%q", convs[0].Title)
	}
	msgs, err := st.RecentMessages(ctx, convID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Role != "assistant" || msgs[1].Content != "你好" {
		t.Fatalf("对话历史落库不正确：%+v", msgs)
	}
	for _, m := range msgs {
		if m.ConvID != convID {
			t.Fatalf("消息没有关联到新建的会话 ID：%+v", m)
		}
	}
}

func TestEvidenceFromResponse(t *testing.T) {
	hit := map[string]any{
		"id":         float64(7),
		"caption":    "她穿着红色长裙",
		"originPath": "/photos/wedding.jpg",
	}
	cases := []struct {
		name     string
		response any
	}{
		{"wrapped", map[string]any{"result": []any{hit}}},
		{"direct", []any{hit}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evidenceFromResponse(tc.response)
			if len(got) != 1 || got[0].ID != 7 || got[0].Caption != "她穿着红色长裙" || got[0].Path != "/photos/wedding.jpg" {
				t.Fatalf("检索命中解析不符：%+v", got)
			}
		})
	}
}

func TestCollectEvidenceDedupes(t *testing.T) {
	var got []app.AgentTokenPayload
	r := &Runner{emit: func(p app.AgentTokenPayload) { got = append(got, p) }}
	content := genai.NewContentFromFunctionResponse("search_memory", map[string]any{
		"result": []any{map[string]any{
			"id":         float64(7),
			"caption":    "婚礼照",
			"originPath": "/photos/wedding.jpg",
		}},
	}, genai.Role("tool"))
	event := &session.Event{LLMResponse: model.LLMResponse{Content: content}}
	seen := map[evidenceKey]bool{}
	r.collectEvidence(event, "conv-1", seen)
	r.collectEvidence(event, "conv-1", seen)
	if len(got) != 1 || got[0].ConvID != "conv-1" || len(got[0].Evidence) != 1 || got[0].Evidence[0].ID != 7 {
		t.Fatalf("同一条命中只应推送一次：%+v", got)
	}
}
