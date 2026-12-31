package chat

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// 已落库的会话发送新消息时，列表要滚到新的一轮；不能只滚到发送前的最后
// 一条旧消息，否则新提问和回答会停在输入框下面，必须手动下拉。
func TestSendInExistingSessionShowsNewTurn(t *testing.T) {
	runner := &fakeChatRunner{batches: [][]events.Event{{
		agentagui.NewSessionMetaEvent(agentagui.SessionMeta{SessionID: "session-1", Title: "测试会话"}),
		runStartedWithInvocation("session-1", "run-1", "inv-1"),
		events.NewTextMessageStartEvent("msg-1", events.WithRole("assistant")),
		events.NewTextMessageContentEvent("msg-1", "最新回答内容"),
		events.NewTextMessageEndEvent("msg-1"),
		events.NewRunFinishedEventWithOptions("session-1", "run-1", events.WithSuccessOutcome()),
	}}}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})

	// 新会话才会在首问时换 ID；这里直接以已有会话为当前会话，
	// 这样发送不会重建整个对话视图，能覆盖真实使用中的滚动路径。
	sess := NewSession("session-1", "测试会话")
	m.sessionsByID = map[string]*Session{sess.ID: sess}
	m.sessionRt = map[string]*sessionRuntime{sess.ID: newSessionRuntime(sess)}
	m.Sessions.Set([]*Session{sess})
	m.ActiveID.Set(sess.ID)

	turns := make([]*Turn, 0, 20)
	for i := range 20 {
		turn := NewTurn(fmt.Sprintf("old-%d", i), fmt.Sprintf("旧问题 %d", i))
		turn.Final.Set(strings.Repeat(fmt.Sprintf("回答 %d：这是一段比较长的旧内容，用来让列表可以滚动。\n\n", i), 3))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	sess.Turns.Set(slices.Clone(turns))

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("hi8")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		ts := m.Current().Turns.Peek()
		return len(ts) == 21 && ts[20].Status.Peek() == TurnCompleted
	})
	for range 5 {
		tt.Frame()
	}

	composer, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	for _, text := range []string{"hi8", "最新回答内容"} {
		box, ok := tt.Find(text)
		if !ok {
			t.Fatalf("发送完成后应出现 %q，当前文本：%v", text, tt.Texts())
		}
		if box.Y < 0 || box.Y+box.H > composer.Y {
			t.Fatalf("发送完成后 %q 应停在输入框上方可见：文本 %v，输入框 %v", text, box, composer)
		}
	}
	uitest.CheckClean(t, tt)
}
