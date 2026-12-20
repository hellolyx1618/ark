package chat

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"ark/internal/uitest"
)

func newProcessTestTurn() *Turn {
	turn := NewTurn("t1", "问题")
	turn.Final.Set("最终回答")

	thinkStep := NewStep("think-1", StepThink, "思考过程")
	think := NewActivity("think-act-1", "Think")
	think.Detail.Set("先想一想")
	think.Status.Set(ActivityCompleted)
	thinkStep.Activities.Set([]*ActivityState{think})

	messageStep := NewStep("msg-1", StepMessage, "")
	messageStep.Message.Set("先查一下")

	toolsStep := NewStep("tools-1", StepTools, "执行过程")
	tool := NewActivity("call-1", "query_photos_by_content")
	tool.ActionName = "照片检索"
	tool.Detail.Set("找到 1 张照片")
	tool.Status.Set(ActivityCompleted)
	toolsStep.Activities.Set([]*ActivityState{tool})

	turn.Steps.Set([]*StepState{thinkStep, messageStep, toolsStep})
	return turn
}

func TestProcessSummaryIncludesCountsAndElapsed(t *testing.T) {
	turn := newProcessTestTurn()
	turn.Started = time.Unix(1_700_000_000, 0)
	turn.Status.Set(TurnRunning)
	if got, want := processSummary(turn, turn.Started.Add(12*time.Second)),
		"处理过程 · 进行中 · 思考 1 次 · 工具 1 步 · 已用 12 秒"; got != want {
		t.Errorf("running summary = %q, want %q", got, want)
	}

	turn.Ended = turn.Started.Add(18 * time.Second)
	turn.Status.Set(TurnCompleted)
	if got, want := processSummary(turn, turn.Started.Add(time.Minute)),
		"处理过程 · 思考 1 次 · 工具 1 步 · 用时 18 秒"; got != want {
		t.Errorf("finished summary = %q, want %q", got, want)
	}
}

func TestFormatElapsed(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                                     "<1 秒",
		18 * time.Second:                      "18 秒",
		65 * time.Second:                      "1 分 05 秒",
		3660 * time.Second:                    "1 小时 1 分",
		2*time.Hour + 3*time.Minute:           "2 小时 3 分",
		59*time.Second + 900*time.Millisecond: "59 秒",
	} {
		if got := formatElapsed(d); got != want {
			t.Errorf("formatElapsed(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestProcessStaysOpenWhileRunningAndCollapsesAfterCompletion(t *testing.T) {
	m := NewModel(nil, nil, nil, nil)
	sess := m.Current()
	turn := newProcessTestTurn()
	sess.Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("处理过程") || !tt.HasText("进行中") {
		t.Fatalf("生成中应显示一个展开的处理过程入口，当前文本：%v", tt.Texts())
	}
	if !tt.HasText("先查一下") || !tt.HasText("照片检索") {
		t.Fatal("生成中应显示已完成的中间说明和工具步骤")
	}

	turn.Ended = turn.Started.Add(18 * time.Second)
	turn.Status.Set(TurnCompleted)
	tt.Frame()

	if !tt.HasText("用时 18 秒") {
		t.Fatalf("完成后摘要应显示用时，当前文本：%v", tt.Texts())
	}
	if tt.HasText("先查一下") || tt.HasText("照片检索") {
		t.Fatal("完成后处理过程默认应收起")
	}
	if !tt.HasText("最终回答") {
		t.Fatal("最终回答不应随过程收起")
	}

	if err := tt.Click("处理过程"); err != nil {
		t.Fatalf("点击处理过程：%v", err)
	}
	tt.Frame()
	if !tt.HasText("先查一下") || !tt.HasText("照片检索") {
		t.Fatal("展开后应能看到已完成的中间说明和工具步骤")
	}
	if tt.HasText("执行过程") {
		t.Fatal("不应再出现独立的顶层“执行过程”入口")
	}
	uitest.CheckClean(t, tt)
}
