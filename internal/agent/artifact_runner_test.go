package agent

import (
	"context"
	"iter"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/adk/v2/artifact"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
)

type artifactLoadModel struct {
	text       string
	calls      int
	sawContent bool
}

func (*artifactLoadModel) Name() string { return "fake-artifact-load-model" }

func (*artifactLoadModel) Capabilities() adkmodel.Capabilities {
	return adkmodel.Capabilities{}
}

func (m *artifactLoadModel) GenerateContent(_ context.Context, req *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		m.calls++
		if m.calls == 1 {
			yield(&adkmodel.LLMResponse{
				Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{
					FunctionCall: &genai.FunctionCall{
						ID: "call_load_artifact", Name: tools.ToolLoadArtifacts,
						Args: map[string]any{"artifact_names": []string{"notes.txt"}},
					},
				}}},
				TurnComplete: true,
			}, nil)
			return
		}
		for _, content := range req.Contents {
			for _, part := range content.Parts {
				if part != nil && strings.Contains(part.Text, m.text) {
					m.sawContent = true
				}
			}
		}
		yield(&adkmodel.LLMResponse{
			Content: genai.NewContentFromText("生成物已加载", genai.RoleModel), TurnComplete: true,
		}, nil)
	}
}

func TestLoadArtifactsAppendsContentToNextModelRequest(t *testing.T) {
	dir := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(dir, "ark.db"), filepath.Join(dir, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	const body = "artifact-secret-body"
	mdl := &artifactLoadModel{text: body}
	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, mdl)
	ctx := context.Background()
	convID, err := r.createSession(ctx, "artifact 测试")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.NewArtifactService(st).Save(ctx, &artifact.SaveRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: convID,
		FileName: "notes.txt", Part: genai.NewPartFromText(body),
	}); err != nil {
		t.Fatal(err)
	}

	evs := runStream(t, r, ctx, convID, "请加载生成物")
	if msg := streamError(evs); msg != "" {
		t.Fatalf("加载生成物不应产生 RUN_ERROR：%s", msg)
	}
	if mdl.calls != 2 {
		t.Fatalf("模型调用次数 = %d，期望 2", mdl.calls)
	}
	if !mdl.sawContent {
		t.Fatal("load_artifacts 后的下一次模型请求没有包含生成物内容")
	}
}
