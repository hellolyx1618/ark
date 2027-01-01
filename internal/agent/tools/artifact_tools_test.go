package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/adk/v2/artifact"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
)

type testAgentArtifacts struct {
	svc       *service.ArtifactService
	sessionID string
}

func (a testAgentArtifacts) Save(ctx context.Context, name string, part *genai.Part) (*artifact.SaveResponse, error) {
	return a.svc.Save(ctx, &artifact.SaveRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: a.sessionID,
		FileName: name, Part: part,
	})
}

func (a testAgentArtifacts) List(ctx context.Context) (*artifact.ListResponse, error) {
	return a.svc.List(ctx, &artifact.ListRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: a.sessionID,
	})
}

func (a testAgentArtifacts) Load(ctx context.Context, name string) (*artifact.LoadResponse, error) {
	return a.svc.Load(ctx, &artifact.LoadRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: a.sessionID, FileName: name,
	})
}

func (a testAgentArtifacts) LoadVersion(ctx context.Context, name string, version *int64) (*artifact.LoadResponse, error) {
	return a.svc.Load(ctx, &artifact.LoadRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: a.sessionID,
		FileName: name, Version: version,
	})
}

func newArtifactTestEnv(t *testing.T) (*store.Store, *service.ArtifactService, *testToolContext) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(dir, "ark.db"), filepath.Join(dir, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := service.NewArtifactService(st)
	ctx := newTestToolContext("s1")
	ctx.artifacts = testAgentArtifacts{svc: svc, sessionID: ctx.sessionID}
	return st, svc, ctx
}

func TestListArtifactsTool(t *testing.T) {
	_, svc, ctx := newArtifactTestEnv(t)
	for _, text := range []string{"v0", "v1"} {
		if _, err := svc.Save(context.Background(), &artifact.SaveRequest{
			AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: ctx.sessionID,
			FileName: "notes.txt", Part: genai.NewPartFromText(text),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Save(context.Background(), &artifact.SaveRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: ctx.sessionID,
		FileName: "shot.png", Part: genai.NewPartFromBytes([]byte("png"), "image/png"),
	}); err != nil {
		t.Fatal(err)
	}

	all := &artifactTools{artifacts: svc}
	got, err := all.ListArtifacts(ctx, ListArtifactsArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Artifacts) != 2 || got.Artifacts[0].Name != "notes.txt" ||
		len(got.Artifacts[0].Versions) != 2 || got.Artifacts[1].Name != "shot.png" {
		t.Fatalf("ListArtifacts = %+v", got)
	}

	built := mustCatalog(t, ArtifactTools(ArtifactDeps{Artifacts: svc, Approval: newTestGuard(t)})).All()
	names := map[string]bool{}
	for _, tl := range built {
		names[tl.Name()] = true
	}
	if !names[agui.ToolListArtifacts] || !names[agui.ToolLoadArtifacts] {
		t.Fatalf("Tools 应包含生成物工具，实际 %v", names)
	}
}

func TestLoadArtifactsProcessRequestAppendsContentWithoutInstructions(t *testing.T) {
	_, svc, ctx := newArtifactTestEnv(t)
	const content = "这是完整生成物内容"
	if _, err := svc.Save(context.Background(), &artifact.SaveRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: ctx.sessionID,
		FileName: "notes.txt", Part: genai.NewPartFromText(content),
	}); err != nil {
		t.Fatal(err)
	}
	loadTool := newLoadArtifactsTool(svc, nil).(*loadArtifactsTool)
	response, err := loadTool.Run(ctx, map[string]any{"artifact_names": []any{"notes.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	req := &adkmodel.LLMRequest{Contents: []*genai.Content{{
		Role: genai.RoleUser,
		Parts: []*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{
				ID: "call-load", Name: agui.ToolLoadArtifacts, Response: response,
			},
		}},
	}}}
	if err := loadTool.ProcessRequest(ctx, req); err != nil {
		t.Fatal(err)
	}
	if len(req.Contents) != 2 {
		t.Fatalf("ProcessRequest 应追加一条 Content，实际 %d", len(req.Contents))
	}
	appended := req.Contents[1]
	if appended.Role != genai.RoleUser || len(appended.Parts) != 2 ||
		appended.Parts[1] == nil || appended.Parts[1].Text != content {
		t.Fatalf("追加的 Content 不正确：%+v", appended)
	}
	if req.Config != nil && req.Config.SystemInstruction != nil {
		t.Fatal("load_artifacts 不应改写系统提示词")
	}
}

func TestLoadArtifactsProcessRequestImagePart(t *testing.T) {
	_, svc, ctx := newArtifactTestEnv(t)
	if _, err := svc.Save(context.Background(), &artifact.SaveRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: ctx.sessionID,
		FileName: "shot.png", Part: genai.NewPartFromBytes([]byte("PNG"), "image/png"),
	}); err != nil {
		t.Fatal(err)
	}
	loadTool := newLoadArtifactsTool(svc, nil).(*loadArtifactsTool)
	response, err := loadTool.Run(ctx, map[string]any{"artifact_names": []any{"shot.png"}})
	if err != nil {
		t.Fatal(err)
	}
	req := &adkmodel.LLMRequest{Contents: []*genai.Content{{
		Role: genai.RoleUser,
		Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{
			ID: "call-load", Name: agui.ToolLoadArtifacts, Response: response,
		}}},
	}}}
	if err := loadTool.ProcessRequest(ctx, req); err != nil {
		t.Fatal(err)
	}
	if len(req.Contents) != 2 || len(req.Contents[1].Parts) != 2 {
		t.Fatalf("图片生成物应追加为 Content：%+v", req.Contents)
	}
	p := req.Contents[1].Parts[1]
	if p.InlineData == nil || p.InlineData.MIMEType != "image/png" || string(p.InlineData.Data) != "PNG" {
		t.Fatalf("追加的图片 Part 不正确：%+v", p)
	}
	if label := req.Contents[1].Parts[0].Text; !strings.Contains(label, "shot.png") {
		t.Fatalf("图片标签不正确：%q", label)
	}
}

func TestLoadArtifactsProcessRequestVersionSelection(t *testing.T) {
	_, svc, ctx := newArtifactTestEnv(t)
	for _, version := range []string{"first-version", "second-version"} {
		if _, err := svc.Save(context.Background(), &artifact.SaveRequest{
			AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: ctx.sessionID,
			FileName: "notes.txt", Part: genai.NewPartFromText(version),
		}); err != nil {
			t.Fatal(err)
		}
	}
	loadTool := newLoadArtifactsTool(svc, nil).(*loadArtifactsTool)
	response, err := loadTool.Run(ctx, map[string]any{
		"artifact_versions": []any{map[string]any{"name": "notes.txt", "version": 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := &adkmodel.LLMRequest{Contents: []*genai.Content{{
		Role: genai.RoleUser,
		Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{
			ID: "call-load", Name: agui.ToolLoadArtifacts, Response: response,
		}}},
	}}}
	if err := loadTool.ProcessRequest(ctx, req); err != nil {
		t.Fatal(err)
	}
	if len(req.Contents) != 2 || len(req.Contents[1].Parts) != 2 ||
		req.Contents[1].Parts[1].Text != "first-version" {
		t.Fatalf("按版本加载的结果不正确：%+v", req.Contents)
	}
}

func TestLoadArtifactsListVersions(t *testing.T) {
	_, svc, ctx := newArtifactTestEnv(t)
	for _, version := range []string{"first-version", "second-version"} {
		if _, err := svc.Save(context.Background(), &artifact.SaveRequest{
			AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: ctx.sessionID,
			FileName: "notes.txt", Part: genai.NewPartFromText(version),
		}); err != nil {
			t.Fatal(err)
		}
	}
	loadTool := newLoadArtifactsTool(svc, nil).(*loadArtifactsTool)
	response, err := loadTool.Run(ctx, map[string]any{
		"artifact_names": []any{"notes.txt"}, "list_versions": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := &adkmodel.LLMRequest{Contents: []*genai.Content{{
		Role: genai.RoleUser,
		Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{
			ID: "call-load", Name: agui.ToolLoadArtifacts, Response: response,
		}}},
	}}}
	if err := loadTool.ProcessRequest(ctx, req); err != nil {
		t.Fatal(err)
	}
	if len(req.Contents) != 2 || len(req.Contents[1].Parts) != 2 {
		t.Fatalf("list_versions 应追加版本信息 Content：%+v", req.Contents)
	}
	body := req.Contents[1].Parts[1].Text
	if !strings.Contains(body, `"version":1`) || !strings.Contains(body, `"version":2`) {
		t.Fatalf("版本列表不正确：%s", body)
	}
}

func TestCleanArtifactContentStripsInvisibleCharacters(t *testing.T) {
	content := &genai.Content{Parts: []*genai.Part{
		genai.NewPartFromText("artifact\u200B body"),
		{Text: "bidi\u202E override"},
	}}
	cleanArtifactContent(content)
	if content.Parts[0].Text != "artifact body" || content.Parts[1].Text != "bidi override" {
		t.Fatalf("load_artifacts 追加的文本应清洗不可见字符：%q / %q", content.Parts[0].Text, content.Parts[1].Text)
	}
}
