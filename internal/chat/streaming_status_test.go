package chat

import (
	"strings"
	"testing"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uitest"
)

// 流式输出在思考结束到正文开始之间不应是一片静止：没有步骤正在输出时
// 显示生成中提示，思考或工具正在输出时由步骤自己的旋转指示接管。
func TestGeneratingStatusCoversStreamingGaps(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	sess := m.Current()
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	sess.Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	// 刚发送、还没有任何输出：正文位置显示处理状态；还没有处理过程，
	// 所以分割线不出现。
	if !tt.HasText("正在处理中，已用时") {
		t.Fatalf("等待首个输出时应显示处理状态，当前文本：%v", tt.Texts())
	}
	if !tt.HasExactText("正在处理") {
		t.Fatalf("生成中提示应带旋转指示，当前文本：%v", tt.Texts())
	}
	if _, ok := tt.Find("正文分割线"); ok {
		t.Error("还没有处理过程时不应显示分割线")
	}

	// 思考开始输出：处理过程出现，分割线下面仍是处理状态。
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageStartEvent("reason-1", "assistant"))
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageContentEvent("reason-1", "先想一想"))
	tt.Frame()
	if !tt.HasText("正在处理中，已用时") {
		t.Error("思考进行中仍应显示处理状态")
	}
	if !tt.HasExactText("思考进行中") || !tt.HasExactText("处理进行中") {
		t.Errorf("思考中应保留旋转指示，当前文本：%v", tt.Texts())
	}
	processSpinner, ok := tt.Find("处理进行中")
	if !ok {
		t.Fatal("处理过程入口应显示旋转指示")
	}
	statusSpinner, ok := tt.Find("正在处理")
	if !ok {
		t.Fatal("处理状态行应显示旋转指示")
	}
	if processSpinner.X != statusSpinner.X || processSpinner.W != statusSpinner.W || processSpinner.H != statusSpinner.H {
		t.Errorf("两处进行中旋转指示应对齐且同尺寸：处理过程 %v，处理状态 %v", processSpinner, statusSpinner)
	}
	divider, ok := tt.Find("正文分割线")
	if !ok {
		t.Fatal("出现处理过程后应显示正文分割线")
	}
	status, ok := tt.Find("处理状态")
	if !ok {
		t.Fatal("分割线下面应显示处理状态")
	}
	if status.Y < divider.Y+divider.H {
		t.Errorf("处理状态应位于分割线下面：分割线 %v，状态 %v", divider, status)
	}

	// 思考结束、正文还没有开始。
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageEndEvent("reason-1"))
	tt.Frame()
	if !tt.HasText("正在处理中，已用时") {
		t.Fatal("思考结束后等待正文时应重新显示生成中提示")
	}
	if tt.HasExactText("思考进行中") {
		t.Error("思考结束后思考步骤不应继续显示旋转指示")
	}

	// 正文开始流式输出。
	applyTurnEvent(turn, rt, aguiev.NewTextMessageContentEvent("msg-1", "正文开始"))
	tt.Frame()
	if tt.HasText("正在处理中，已用时") {
		t.Error("正文开始输出后不应继续显示生成中提示")
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("正文开始") })

	// 正常结束。
	applyTurnEvent(turn, rt, aguiev.NewRunFinishedEventWithOptions("s1", "r1", aguiev.WithSuccessOutcome()))
	tt.Frame()
	if tt.HasText("正在处理中，已用时") || tt.HasExactText("处理进行中") {
		t.Error("完成后不应再显示进行中提示")
	}
	uitest.CheckClean(t, tt)
}

func TestCompactionReplacesBodyDivider(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	sess := m.Current()
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageStartEvent("reason-1", "assistant"))
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageContentEvent("reason-1", "想一下"))
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageEndEvent("reason-1"))
	applyTurnEvent(turn, rt, aguiev.NewTextMessageContentEvent("msg-1", "正文内容"))
	sess.Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if _, ok := tt.Find("压缩分割线"); ok {
		t.Fatal("未发生压缩时不应显示压缩分割线")
	}
	if _, ok := tt.Find("正文分割线"); !ok {
		t.Fatal("测试前置：未压缩时应显示普通正文分割线")
	}

	turn.Compaction.Set(true)
	tt.Frame()
	divider, ok := tt.Find("压缩分割线")
	if !ok {
		t.Fatal("发生压缩后应显示带压缩标签的分割线")
	}
	if _, ok := tt.Find("正文分割线"); ok {
		t.Fatal("发生压缩时不应再画第二条正文分割线")
	}
	if !tt.HasExactText("正在压缩") || !tt.HasExactText("压缩进行中") {
		t.Fatalf("运行中应显示正在压缩提示，当前文本：%v", tt.Texts())
	}
	if tt.HasExactText("摘要：") {
		t.Fatal("压缩提示不应展示摘要正文")
	}
	body, ok := tt.Find("正文内容")
	if !ok {
		t.Fatal("找不到正文内容")
	}
	if divider.Y+divider.H > body.Y {
		t.Errorf("压缩分割线应在正文上方：分割线 %v，正文 %v", divider, body)
	}

	turn.finish(TurnCompleted)
	tt.Frame()
	if tt.HasExactText("正在压缩") || !tt.HasExactText("上下文已压缩") {
		t.Fatalf("完成后应显示已压缩提示，当前文本：%v", tt.Texts())
	}
	if _, ok := tt.Find("压缩分割线"); !ok {
		t.Fatal("完成后压缩分割线仍应保留")
	}
	if _, ok := tt.Find("正文分割线"); ok {
		t.Fatal("完成后仍不应出现第二条分割线")
	}
	uitest.CheckClean(t, tt)
}

func TestTurnElapsedUpdatesWhileRunningAndStopsAtEnd(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	turn := NewTurn("t1", "问题")
	turn.Started = base
	if got := formatElapsed(turnElapsed(turn, base.Add(65*time.Second))); got != "1 分 05 秒" {
		t.Errorf("运行中的用时 = %q", got)
	}
	turn.Status.Set(TurnCompleted)
	turn.Ended = base.Add(18 * time.Second)
	if got := formatElapsed(turnElapsed(turn, base.Add(100*time.Second))); got != "18 秒" {
		t.Errorf("结束后的用时应停在 Ended，实际 %q", got)
	}
}

func TestGeneratingStatusStaysAboveComposerDuringLongStreaming(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	sess := m.Current()
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	sess.Turns.Set([]*Turn{turn})
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageStartEvent("reason-1", "assistant"))
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageContentEvent("reason-1", strings.Repeat("很长的思考内容\n", 300)))

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	assertAboveComposer := func() {
		t.Helper()
		status, ok := tt.Find("处理状态")
		if !ok {
			t.Fatalf("长流式输出时仍应显示处理状态：%v", tt.Texts())
		}
		composer, ok := tt.Find("聊天输入框")
		if !ok {
			t.Fatal("找不到聊天输入框")
		}
		if status.Y+status.H > composer.Y {
			t.Fatalf("处理状态被输入框遮挡：状态 %v，输入框 %v", status, composer)
		}
	}
	assertAboveComposer()

	// 继续有大量流式输出，列表继续变长，处理状态仍贴在输入框上方。
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageContentEvent("reason-1", strings.Repeat("继续输出\n", 300)))
	tt.Frame()
	assertAboveComposer()

	// 正文开始输出后状态行让位给正文。
	applyTurnEvent(turn, rt, aguiev.NewReasoningMessageEndEvent("reason-1"))
	applyTurnEvent(turn, rt, aguiev.NewTextMessageContentEvent("msg-1", "正文开始"))
	tt.Frame()
	if _, ok := tt.Find("处理状态"); ok {
		t.Fatalf("正文开始后不应再固定显示处理状态：%v", tt.Texts())
	}
}
