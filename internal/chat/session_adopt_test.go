package chat

import (
	"testing"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// 侧栏里留着一个没发送过的「新对话」草稿时，当前已有会话再发消息，
// session_meta 只能更新这个会话自己的标题，不能拿草稿覆盖它。
func TestSessionMetaKeepsOpenSessionWhenDraftExists(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("ARK_ROOT_DIR", dataDir)

	batch := func(title, prompt, answer, runID, invocationID string) []aguiev.Event {
		return []aguiev.Event{
			agentagui.NewSessionMetaEvent(agentagui.SessionMeta{SessionID: "session-1", Title: title}),
			runStartedWithInvocation("session-1", runID, invocationID),
			aguiev.NewTextMessageStartEvent("msg-"+runID, aguiev.WithRole("assistant")),
			aguiev.NewTextMessageContentEvent("msg-"+runID, answer),
			aguiev.NewTextMessageEndEvent("msg-" + runID),
			aguiev.NewRunFinishedEventWithOptions("session-1", runID, aguiev.WithSuccessOutcome()),
		}
	}
	runner := &fakeChatRunner{batches: [][]aguiev.Event{
		batch("测试会话", "hi7", "你好，我在。", "run-1", "inv-1"),
		batch("测试会话", "hi8", "我在。", "run-2", "inv-2"),
		batch("测试会话", "hi9", "随时说。", "run-3", "inv-3"),
	}}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	send := func(text string, wantTurns int) {
		t.Helper()
		if err := tt.Focus("问点什么"); err != nil {
			t.Fatal(err)
		}
		tt.Type(text)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		uitest.WaitUntil(t, tt, func() bool {
			s := m.Current()
			if s == nil {
				return false
			}
			turns := s.Turns.Peek()
			return len(turns) == wantTurns && turns[len(turns)-1].Status.Peek() == TurnCompleted
		})
		tt.Frame()
		if _, ok := tt.Find(text); !ok {
			t.Fatalf("发送后界面应出现提问 %q，当前文本：%v", text, tt.Texts())
		}
	}

	// 首问把草稿提升为真实会话。
	send("hi7", 1)
	real := m.Current()
	if real == nil || real.ID != "session-1" {
		t.Fatalf("首问后应提升为真实会话：%+v", real)
	}
	if m.sessionsByID[draftSessionID] != nil {
		t.Fatal("首问后不应还留着旧草稿")
	}

	// 新建一个没发送的草稿，再切回已有会话。
	m.startNewChat()
	draft := m.Current()
	if draft == nil || draft.ID != draftSessionID {
		t.Fatal("应创建一个未落库的新对话草稿")
	}
	m.OpenThread(real.ID)
	tt.Frame()
	if m.Current() != real {
		t.Fatal("切回后当前会话应还是原来的真实会话")
	}

	send("hi8", 2)
	if got := m.Current(); got != real {
		t.Fatalf("已有会话收到 session_meta 后被草稿替换了")
	}
	if m.sessionsByID[real.ID] != real {
		t.Fatal("会话索引不应指向草稿")
	}
	if m.sessionsByID[draftSessionID] != draft {
		t.Fatal("没发送过的新对话草稿不应被改名或删除")
	}
	count := 0
	for _, sess := range m.Sessions.Peek() {
		if sess.ID == real.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("侧栏里同一会话应只出现一次，实际 %d 次", count)
	}

	// 再发一轮，确认后续消息仍写进界面正在显示的同一个会话。
	send("hi9", 3)
	if got := len(real.Turns.Peek()); got != 3 {
		t.Fatalf("当前会话轮次数 = %d，期望 3", got)
	}
	for _, prompt := range []string{"hi7", "hi8", "hi9"} {
		if _, ok := tt.Find(prompt); !ok {
			t.Fatalf("界面应能看到 %q：%v", prompt, tt.Texts())
		}
	}
	uitest.CheckClean(t, tt)
}
