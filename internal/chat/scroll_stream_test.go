package chat

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/agent"
	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// pausingChatRunner 在 first 之后停住，等测试操作完滚动再放行 rest。
type pausingChatRunner struct {
	first   []events.Event
	rest    []events.Event
	release chan struct{}
}

func (r *pausingChatRunner) Run(ctx context.Context, _ agent.RunInput) iter.Seq2[events.Event, error] {
	return func(yield func(events.Event, error) bool) {
		for _, ev := range r.first {
			if !yield(ev, nil) {
				return
			}
		}
		select {
		case <-r.release:
		case <-ctx.Done():
			return
		}
		for _, ev := range r.rest {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

// 流式增长时用户向上翻看历史，后续内容不能把视图重新拽回底部。
func TestStreamingDoesNotYankScrolledUpView(t *testing.T) {
	var first strings.Builder
	for i := range 40 {
		fmt.Fprintf(&first, "第一段第 %d 行，用来把对话撑高。\n\n", i)
	}
	first.WriteString("第一段结束")
	var rest strings.Builder
	for i := range 10 {
		fmt.Fprintf(&rest, "尾段第 %d 行。\n\n", i)
	}
	rest.WriteString("尾段结束")

	release := make(chan struct{})
	runner := &pausingChatRunner{
		release: release,
		first: []events.Event{
			agentagui.NewSessionMetaEvent(agentagui.SessionMeta{SessionID: "session-1", Title: "流式滚动"}),
			events.NewRunStartedEvent("session-1", "run-1"),
			events.NewTextMessageStartEvent("msg-1", events.WithRole("assistant")),
			events.NewTextMessageContentEvent("msg-1", first.String()),
		},
		rest: []events.Event{
			events.NewTextMessageContentEvent("msg-1", rest.String()),
			events.NewTextMessageEndEvent("msg-1"),
			events.NewRunFinishedEventWithOptions("session-1", "run-1", events.WithSuccessOutcome()),
		},
	}

	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
	sess := m.Current()
	turns := make([]*Turn, 0, 6)
	for i := range 6 {
		turn := NewTurn(fmt.Sprintf("old-%d", i), fmt.Sprintf("问题 %d", i))
		turn.Final.Set(fmt.Sprintf("回答 %d：这是一段比较长的旧内容，用来让列表可以滚动。", i))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	sess.Turns.Set(turns)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("流式输出测试")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	lastTurn := func() *Turn {
		list := sess.Turns.Peek()
		if len(list) == 0 {
			return nil
		}
		return list[len(list)-1]
	}
	uitest.WaitUntil(t, tt, func() bool {
		turn := lastTurn()
		return turn != nil && strings.Contains(turn.Final.Peek(), "第一段结束")
	})
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("第一段结束") })

	// 向上翻到最早的一轮，模拟用户在流式输出期间查看历史。
	tt.Scroll(ui.Point{X: 450, Y: 300}, 0, -100000)
	tt.Frame()
	before, ok := tt.Find("问题 0")
	if !ok {
		t.Fatalf("向上滚动后应看到最早一轮，当前文本：%v", tt.Texts())
	}

	close(release)
	uitest.WaitUntil(t, tt, func() bool {
		turn := lastTurn()
		return turn != nil && turn.Status.Peek() == TurnCompleted
	})

	after, ok := tt.Find("问题 0")
	if !ok {
		t.Fatalf("后续内容到达后视图被拽回底部，最早一轮已不可见")
	}
	if after.Y != before.Y {
		t.Fatalf("后续内容到达后历史位置移动：%v -> %v", before.Y, after.Y)
	}
	uitest.CheckClean(t, tt)
}
