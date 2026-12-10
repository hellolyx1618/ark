package agent

import (
	"context"
	"iter"
	"strings"
	"testing"

	"google.golang.org/adk/v2/model"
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

func TestBuildInstructionIncludesHistory(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.EnsureConversation(ctx, 7, "旧对话"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendMessage(ctx, 7, "user", "上次我说过北京", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendMessage(ctx, 7, "assistant", "我记得了", ""); err != nil {
		t.Fatal(err)
	}

	r := NewRunnerWithModel(st, fakeEmbedder{}, &streamingModel{}, nil)
	instruction, err := r.buildInstruction(ctx, 7)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, "上次我说过北京") || !strings.Contains(instruction, "我记得了") {
		t.Fatalf("指令里没有带上历史消息：%s", instruction)
	}
}

func TestRunnerSendStreamsAndPersists(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var deltas strings.Builder
	done := 0
	r := NewRunnerWithModel(st, fakeEmbedder{}, &streamingModel{chunks: []string{"你", "好"}},
		func(p app.AgentTokenPayload) {
			deltas.WriteString(p.Delta)
			if p.Done {
				done++
			}
		})

	msgID, err := r.Send(context.Background(), 7, "你好")
	if err != nil {
		t.Fatal(err)
	}
	if msgID == 0 {
		t.Fatal("没有返回回复消息 ID")
	}
	if deltas.String() != "你好" {
		t.Fatalf("流式增量应为“你好”，实际 %q", deltas.String())
	}
	if done != 1 {
		t.Fatalf("应只推送一次 Done，实际 %d 次", done)
	}
	msgs, err := st.RecentMessages(context.Background(), 7, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Role != "assistant" || msgs[1].Content != "你好" {
		t.Fatalf("对话历史落库不正确：%+v", msgs)
	}
}
