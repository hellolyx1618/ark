package chat

import (
	"testing"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func stoppedCardTestTurn() *Turn {
	turn := NewTurn("stop-1", "帮我修复这个问题")
	turn.Status.Set(TurnFailed)
	total := int64(756_000)
	turn.Usage.Set([]aguiev.TokenUsage{{TotalTokens: &total}})
	turn.Error.Set(TurnError{
		Message: "本轮模型调用次数已达上限（30 次），已停止。",
		Code:    "model_call_budget",
		Limit:   30,
		Used:    30,
	})
	return turn
}

func TestStoppedTurnCardShowsReasonActionsAndDetails(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := stoppedCardTestTurn()
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasExactText("本轮已停止") {
		t.Fatalf("预算类停止应显示「本轮已停止」标题：%v", tt.Texts())
	}
	if !tt.HasExactText("本轮模型调用次数已达上限（30 次），已停止。") {
		t.Fatalf("应显示带上限数字的用户可读说明：%v", tt.Texts())
	}
	if !tt.HasExactText("已完成的步骤和生成的文件都已保留，可以继续接着做。") {
		t.Fatalf("应说明已完成内容已保留：%v", tt.Texts())
	}
	if tt.HasText("错误码：model_call_budget") {
		t.Fatalf("错误码不应直接显示在主文案里：%v", tt.Texts())
	}
	if _, ok := tt.Find("继续本轮"); !ok {
		t.Fatalf("最后一轮失败时应显示「继续本轮」：%v", tt.Texts())
	}
	if _, ok := tt.Find("查看用量"); ok {
		t.Fatalf("停止卡不应再显示「查看用量」按钮：%v", tt.Texts())
	}
	if _, ok := tt.Find("错误详情"); ok {
		t.Fatalf("停止卡不应再显示「错误详情」按钮：%v", tt.Texts())
	}
	if _, ok := tt.Find("详情"); ok {
		t.Fatalf("停止卡不应再显示「详情」入口：%v", tt.Texts())
	}
	if tt.HasText("30 / 30 次") || tt.HasText("756,000 tok") {
		t.Fatalf("停止卡不再展示上限/用量明细：%v", tt.Texts())
	}
	if tt.HasText("model_call_budget") {
		t.Fatalf("停止卡不应直接展示原始错误码：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestStoppedTurnCardContinueStartsFollowUpTurn(t *testing.T) {
	t.Setenv("ARK_ROOT_DIR", t.TempDir())
	runner := &fakeChatRunner{}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
	turn := stoppedCardTestTurn()
	s := m.Current()
	s.Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("继续本轮"); err != nil {
		t.Fatalf("点击继续本轮：%v", err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return len(s.Turns.Peek()) == 2 && s.Turns.Peek()[1].Prompt == "继续"
	})
	if _, ok := tt.Find("继续本轮"); ok {
		t.Fatalf("旧失败轮次不再允许继续：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestStoppedTurnCardHidesContinueWhenNotLatest(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := stoppedCardTestTurn()
	next := NewTurn("next-1", "下一问")
	next.Status.Set(TurnCompleted)
	m.Current().Turns.Set([]*Turn{turn, next})

	tt := ui.NewTesterWith(mountChat(m), 1000, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.Find("继续本轮"); ok {
		t.Fatalf("不是最后一轮的失败不应显示继续按钮：%v", tt.Texts())
	}
	if !tt.HasExactText("本轮已停止") {
		t.Fatalf("历史里的预算停止仍应显示停止卡：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestHistoryRestoresStoppedTurnDetails(t *testing.T) {
	s := NewSession("s1", "历史")
	ev := &session.Event{
		ID:           "e1",
		InvocationID: "inv-1",
		Author:       "ark_agent",
		ErrorMessage: "本轮模型调用次数已达上限（30 次），已停止。",
		ErrorCode:    "model_call_budget",
		CustomMetadata: map[string]any{
			agui.RunErrorLimitCustomMetadataKey: float64(30),
			agui.RunErrorUsedCustomMetadataKey:  float64(30),
		},
	}
	turn := buildHistoryTurn(s, invocationGroup{InvocationID: "inv-1", Events: []*session.Event{ev}})
	if turn == nil {
		t.Fatal("历史恢复应生成失败轮次")
	}
	err := turn.Error.Peek()
	if turn.Status.Peek() != TurnFailed || err.Code != "model_call_budget" || err.Limit != 30 || err.Used != 30 {
		t.Fatalf("历史恢复应还原上限与已用量：%+v，状态 %v", err, turn.Status.Peek())
	}
}

func TestNonBudgetErrorKeepsErrorCard(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := NewTurn("err-1", "问题")
	turn.Status.Set(TurnFailed)
	turn.Error.Set(TurnError{Message: "模型炸了", Code: "model_error"})
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if tt.HasExactText("本轮已停止") {
		t.Fatalf("普通错误不应套用预算停止卡：%v", tt.Texts())
	}
	if !tt.HasExactText("模型炸了") || !tt.HasExactText("错误码：model_error") {
		t.Fatalf("普通错误应保留原有红色错误卡内容：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}
