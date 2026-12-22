package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/store"
)

func TestHostContextText(t *testing.T) {
	now := time.Date(2026, 12, 19, 20, 12, 7, 0, time.FixedZone("CST", 8*60*60))
	got := hostContextText("/Users/example/MyArk/会话", now)
	want := "<host_context>\n" +
		"当前时间：2026-12-19 20:12:07 +08:00\n" +
		"当前会话目录：/Users/example/MyArk/会话\n" +
		"</host_context>"
	if got != want {
		t.Fatalf("hostContextText = %q, want %q", got, want)
	}
	if withoutDir := hostContextText("", now); strings.Contains(withoutDir, "当前会话目录") {
		t.Fatalf("没有会话目录时不应输出目录行：%q", withoutDir)
	}
}

func TestInjectHostContextPrependsLatestUserText(t *testing.T) {
	old := genai.NewContentFromText("上一轮", genai.RoleUser)
	assistant := genai.NewContentFromText("上一条回答", genai.RoleModel)
	current := genai.NewContentFromText("这一轮", genai.RoleUser)
	req := &adkmodel.LLMRequest{Contents: []*genai.Content{old, assistant, current}}

	host := "<host_context>\n当前时间：2026-12-19 20:12:07 +08:00\n</host_context>"
	injectHostContext(req, host)

	if got, want := req.Contents[0].Parts[0].Text, "上一轮"; got != want {
		t.Fatalf("不应改动旧用户消息：%q", got)
	}
	if got := req.Contents[2].Parts[0].Text; got != host+"\n\n这一轮" {
		t.Fatalf("宿主上下文应拼到最近用户消息前：%q", got)
	}
	if got := current.Parts[0].Text; got != "这一轮" {
		t.Fatalf("不应改写原始内容：%q", got)
	}
}

func TestHostContextInjectedIntoModelRequestOnly(t *testing.T) {
	t.Setenv("ARK_ROOT_DIR", t.TempDir())
	root := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(root, "ark.db"), filepath.Join(root, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	mdl := &recordingModel{}
	ps := newTestPersonal(t)
	svc := newTestService(t, st, nil)
	r := NewRunner(svc.runnerDeps(nil, ps))
	r.model = mdl

	convID, err := r.createSession(ctx, "宿主上下文")
	if err != nil {
		t.Fatal(err)
	}
	if msg := streamError(runStream(t, r, ctx, convID, "你好")); msg != "" {
		t.Fatalf("运行失败：%s", msg)
	}

	var seen string
	for _, texts := range mdl.seen {
		for _, text := range texts {
			if strings.Contains(text, "<host_context>") {
				seen = text
			}
		}
	}
	if seen == "" {
		t.Fatal("模型请求里应包含 host_context")
	}
	if !strings.HasPrefix(seen, "<host_context>\n") || !strings.Contains(seen, "\n\n你好") {
		t.Fatalf("host_context 应位于用户消息开头：%q", seen)
	}
	if !strings.Contains(seen, "当前时间：") {
		t.Fatalf("host_context 应包含当前时间：%q", seen)
	}
	dir, err := svc.WorkspaceFileService.SessionDir(convID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seen, "当前会话目录："+dir) {
		t.Fatalf("host_context 应包含会话目录 %q：%q", dir, seen)
	}

	events, err := svc.SessionEvents(ctx, convID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev == nil || ev.Content == nil {
			continue
		}
		for _, part := range ev.Content.Parts {
			if part != nil && strings.Contains(part.Text, "<host_context>") {
				t.Fatalf("host_context 不应落进会话事件：%q", part.Text)
			}
		}
	}
}
