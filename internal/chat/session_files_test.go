package chat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestLoadSessionFilesUsesIndexOnly(t *testing.T) {
	root := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(root, "ark.db"), filepath.Join(root, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	files := service.NewWorkspaceFileService(st)
	conversations := service.NewConversationService(st)
	dir, err := st.Workspaces.WorkspaceDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	agentPath := filepath.Join(dir, "agent.txt")
	result, err := files.WriteUserFilePath(context.Background(), "s1", agentPath, strings.NewReader("hello"), false)
	if err != nil {
		t.Fatal(err)
	}
	// 用户自己放进会话目录的文件不进入索引，也不能因加载列表而补入。
	userPath := filepath.Join(dir, "user.txt")
	if err := os.WriteFile(userPath, []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := NewModel(nil, nil, nil, nil, testPaths(t))
	m.conversations = conversations
	s := NewSession("s1", "测试")
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(func() {
		ui.Button("加载").OnClick(func() { m.loadSessionFiles(s) })
	}, 320, 200, ui.TesterOptions{})
	defer tt.Close()
	if err := tt.Click("加载"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		f := s.Files.Peek()
		return len(f) == 1 && f[0].Content.Peek() == "hello"
	})
	got := s.Files.Peek()
	if len(got) != 1 || got[0].ID != result.FileID || got[0].Path != result.Path || got[0].Name != "agent.txt" {
		t.Fatalf("会话生成物应只来自索引：%+v", got)
	}
	if u, err := os.Stat(userPath); err != nil || u == nil {
		t.Fatal("用户文件不应被删除")
	}

	if err := os.Remove(agentPath); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("加载"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return s.Files.Peek()[0].Status.Peek() == FileFailed })
	uitest.CheckClean(t, tt)
}

func TestToolResultFileRefLinksTurnAndActivity(t *testing.T) {
	turn := NewTurn("t1", "写文件")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, events.NewToolCallStartEvent("call-1", "write_file"))
	applyTurnEvent(turn, rt, events.NewToolCallResultEvent("tool-msg-1", "call-1",
		`{"path":"/tmp/a.md","fileId":"file-1","size":5}`))
	if got := turn.FileIDs.Peek(); len(got) != 1 || got[0] != "file-1" {
		t.Fatalf("轮次应关联工具返回的文件索引：%v", got)
	}
	act := rt.actByID[toolKey("call-1")]
	if act == nil || len(act.FileIDs.Peek()) != 1 || act.FileIDs.Peek()[0] != "file-1" {
		t.Fatalf("活动应关联工具返回的文件索引：%+v", act)
	}
	snap := turn.ToSnapshot()
	if len(snap.FileIDs) != 1 || snap.FileIDs[0] != "file-1" ||
		len(snap.Steps) != 1 || len(snap.Steps[0].Activities) != 1 ||
		len(snap.Steps[0].Activities[0].FileIDs) != 1 {
		t.Fatalf("快照应保留文件索引引用：%+v", snap)
	}
}
