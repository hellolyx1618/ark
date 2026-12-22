package agent

import (
	"context"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
)

type largeReadFileModel struct {
	path string
}

func (*largeReadFileModel) Name() string { return "fake-large-read-file" }

func (*largeReadFileModel) Capabilities() adkmodel.Capabilities {
	return adkmodel.Capabilities{}
}

func (m *largeReadFileModel) GenerateContent(_ context.Context, req *adkmodel.LLMRequest, _ bool) iter.Seq2[*adkmodel.LLMResponse, error] {
	return func(yield func(*adkmodel.LLMResponse, error) bool) {
		for _, c := range req.Contents {
			for _, p := range c.Parts {
				if p.FunctionResponse != nil && p.FunctionResponse.Name == "read_file" {
					yield(&adkmodel.LLMResponse{
						Content:      genai.NewContentFromText("读完了", genai.RoleModel),
						TurnComplete: true,
					}, nil)
					return
				}
			}
		}
		yield(&adkmodel.LLMResponse{
			Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{
				FunctionCall: &genai.FunctionCall{
					ID:   "call_read_large",
					Name: "read_file",
					Args: map[string]any{"path": m.path, "max_bytes": 65536},
				},
			}}},
			TurnComplete: true,
		}, nil)
	}
}

func TestReadFileLimitAppliesToModelFunctionResponse(t *testing.T) {
	t.Setenv("ARK_ROOT_DIR", t.TempDir())
	root := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(root, "ark.db"), filepath.Join(root, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	model := &largeReadFileModel{}
	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, model)
	convID, err := r.createSession(ctx, "读大文件")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := st.Workspaces.WorkspaceDir(convID)
	if err != nil {
		t.Fatal(err)
	}
	model.path = filepath.Join(dir, "large.txt")
	if err := os.WriteFile(model.path, []byte(strings.Repeat("a", service.DefaultReadBytes+100)), 0o644); err != nil {
		t.Fatal(err)
	}

	evs := runStream(t, r, ctx, convID, "读大文件")
	if msg := streamError(evs); msg != "" {
		t.Fatalf("read_file 输出护栏不应导致 RUN_ERROR：%s", msg)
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
		t.Fatal("没有找到 read_file 的 FunctionResponse")
	}
	content, _ := response["content"].(string)
	if len(content) != service.DefaultReadBytes {
		t.Fatalf("模型看到 content 长度 = %d，期望被护栏限制为 %d", len(content), service.DefaultReadBytes)
	}
	if response["truncated"] != true {
		t.Fatalf("护栏后的结果应标 truncated：%#v", response)
	}
	if got := fmt.Sprint(response["next_offset"]); got != fmt.Sprint(service.DefaultReadBytes) {
		t.Fatalf("护栏后的 next_offset = %s，期望 %d", got, service.DefaultReadBytes)
	}
}
