package chat

import (
	"context"
	"iter"
	"testing"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/uitest"
)

type stopUsageRunner struct {
	started chan struct{}
}

func (r *stopUsageRunner) Run(ctx context.Context, _ agent.RunInput) iter.Seq2[events.Event, error] {
	return func(yield func(events.Event, error) bool) {
		if !yield(runStartedWithInvocation("session-1", "run-1", "inv-1"), nil) {
			return
		}
		close(r.started)
		<-ctx.Done()
		yield(events.NewRunFinishedEventWithOptions("session-1", "run-1",
			events.WithInterruptOutcome([]types.Interrupt{{ID: "run-1", Reason: "user_stop"}}),
			events.WithUsage([]events.TokenUsage{{
				TotalTokens: events.TokenCount(15),
			}})), nil)
	}
}

func TestStopDeliversUsageFromCancelledRun(t *testing.T) {
	t.Setenv("ARK_ROOT_DIR", t.TempDir())
	runner := &stopUsageRunner{started: make(chan struct{})}
	m := NewModel(nil, nil, runner, nil, testPaths(t))
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("你好")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-runner.started:
	case <-time.After(3 * time.Second):
		t.Fatal("runner 没有启动")
	}
	uitest.WaitUntil(t, tt, func() bool {
		s := m.Current()
		return s != nil && len(s.Turns.Peek()) == 1 && s.Turns.Peek()[0].Status.Peek() == TurnRunning
	})

	m.Stop()
	uitest.WaitUntil(t, tt, func() bool {
		s := m.Current()
		return s != nil && len(s.Turns.Peek()) == 1 && usageTotal(s.Turns.Peek()[0].Usage.Peek()) == 15
	})
	turn := m.Current().Turns.Peek()[0]
	if turn.Status.Peek() != TurnCancelled {
		t.Fatalf("轮次状态 = %v，期望 TurnCancelled", turn.Status.Peek())
	}
	uitest.CheckClean(t, tt)
}

func TestApplyTurnEventKeepsUsageAfterStop(t *testing.T) {
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, events.NewRunStartedEvent("s1", "r1"))

	// Stop() 会先把 Turn 置为 TurnCancelled，之后到达的终态只更新用量。
	turn.Status.Set(TurnCancelled)
	usage := []events.TokenUsage{{
		InputTokens: events.TokenCount(12), OutputTokens: events.TokenCount(3), TotalTokens: events.TokenCount(15),
	}}
	applyTurnEvent(turn, rt, events.NewRunFinishedEventWithOptions("s1", "r1",
		events.WithInterruptOutcome([]types.Interrupt{{ID: "r1", Reason: "user_stop"}}),
		events.WithUsage(usage)))

	if got := usageTotal(turn.Usage.Peek()); got != 15 {
		t.Fatalf("停止后仍应保留已消耗的用量，实际 %d，期望 15：%v", got, turn.Usage.Peek())
	}
	if turn.Status.Peek() != TurnCancelled {
		t.Fatalf("停止后的轮次状态不应被终态事件改写：%v", turn.Status.Peek())
	}
}
