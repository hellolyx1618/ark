package chat

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/artifact"
	"google.golang.org/genai"

	"ark/internal/model"
	"ark/internal/service"
	"ark/internal/store"
	"ark/internal/uitest"
)

func TestArtifactMetadataLoadsAsynchronously(t *testing.T) {
	root := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(t.TempDir(), "ark.db"), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	artifacts := service.NewArtifactService(st)
	resp, err := artifacts.Save(context.Background(), &artifact.SaveRequest{
		AppName:   model.AgentAppName,
		UserID:    model.AgentUserID,
		SessionID: "s1",
		FileName:  "a.txt",
		Part:      genai.NewPartFromText("hello"),
	})
	if err != nil {
		t.Fatalf("保存 artifact：%v", err)
	}

	s := NewSession("s1", "测试")
	turn := NewTurn("t1", "写文件")
	rt := newTurnRuntime(turn)
	applyTurnEvent(s, turn, rt, events.NewCustomEvent("artifact_delta", events.WithValue([]map[string]any{
		{"artifactName": "a.txt", "artifactVersion": resp.Version},
	})))
	arts := s.Artifacts.Peek()
	if len(arts) != 1 || arts[0].Kind.Peek() != ArtifactUnknown || arts[0].MimeType.Peek() != "" {
		t.Fatalf("artifact 应先以未知类型占位：%+v", arts)
	}

	m := NewModel(nil, artifacts, nil, nil, nil)
	tt := ui.NewTesterWith(func() {
		ui.Button("加载").Label("加载元信息").OnClick(func() {
			m.loadPendingArtifactMeta(s)
		})
	}, 320, 200, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("加载元信息"); err != nil {
		t.Fatal(err)
	}
	a := arts[0]
	uitest.WaitUntil(t, tt, func() bool { return a.Content.Peek() == "hello" })
	if a.Kind.Peek() != ArtifactFile || a.MimeType.Peek() != "text/plain" || a.Size.Peek() != 5 {
		t.Fatalf("元信息未写回信号：kind=%v mime=%q size=%d", a.Kind.Peek(), a.MimeType.Peek(), a.Size.Peek())
	}
	if a.Content.Peek() != "hello" {
		t.Fatalf("文本内容未异步加载：%q", a.Content.Peek())
	}
	if a.Status.Peek() != ArtifactComplete {
		t.Fatalf("artifact 状态应保持完成：%v", a.Status.Peek())
	}
	if got := artifactKindFromMime("image/png"); got != ArtifactImage {
		t.Fatalf("image MIME 应映射为图片类型：%v", got)
	}
}
