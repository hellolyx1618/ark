package gui

import (
	"context"
	"iter"
	"testing"

	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"ark/internal/agent"
	"ark/internal/app"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

type runnerEmbedder struct{}

func (runnerEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = make([]float32, store.EmbeddingDim)
		out[i][0] = 1
	}
	return out, nil
}

type runnerModel struct{}

func (*runnerModel) Name() string { return "fake-runner-model" }

func (*runnerModel) Capabilities() model.Capabilities { return model.Capabilities{} }

func (*runnerModel) GenerateContent(_ context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		for _, chunk := range []string{"你", "好"} {
			if !yield(&model.LLMResponse{
				Content: genai.NewContentFromText(chunk, genai.RoleModel),
				Partial: true,
			}, nil) {
				return
			}
		}
		yield(&model.LLMResponse{
			Content:      genai.NewContentFromText("你好", genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

func TestChatStreamsFromRunner(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))
	runner := agent.NewRunnerWithModel(st, runnerEmbedder{}, &runnerModel{}, nil)

	sh := New(svc)
	sh.Runner = runner
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	reply := ask(t, sh, tt, "你好")
	if reply.Text.Peek() != "你好" {
		t.Fatalf("流式回复应为“你好”，实际 %q", reply.Text.Peek())
	}
	if !reply.Real || !reply.Done.Peek() || !reply.Complete.Peek() {
		t.Errorf("真实回复应标记为完成：%+v", reply)
	}
	checkClean(t, tt)
}
