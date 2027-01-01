package chat

import (
	"testing"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent"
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

// assertCancelledFooterWithoutUsage 校验没有用量记录的停止轮次：正文处显示
// 「用户已停止」并保留回答操作栏（复制、点赞、点踩、时间），但不展示 token
// 消耗入口。
func assertCancelledFooterWithoutUsage(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if !tt.HasExactText("用户已停止") {
		t.Fatalf("正文处应显示「用户已停止」：%v", tt.Texts())
	}
	if _, ok := tt.Find("正文分割线"); !ok {
		t.Fatalf("停止轮次应有正文分割线：%v", tt.Texts())
	}
	if _, ok := tt.Find("回答操作栏"); !ok {
		t.Fatalf("停止轮次应显示回答操作栏：%v", tt.Texts())
	}
	for _, label := range []string{"复制回答", "回答有帮助", "回答没有帮助", "回答时间"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("停止轮次操作栏缺少 %s：%v", label, tt.Texts())
		}
	}
	if _, ok := tt.Find("本轮用量明细"); ok {
		t.Fatalf("停止轮次不应显示 token 消耗入口：%v", tt.Texts())
	}
}

func TestCancelledTurnShowsFooterWithoutUsage(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := NewTurn("cancelled-1", "讲个笑话")
	turn.Status.Set(TurnCancelled)
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	assertCancelledFooterWithoutUsage(t, tt)
	uitest.CheckClean(t, tt)
}

func TestHistoryCancelledTurnShowsFooterWithoutUsage(t *testing.T) {
	started := time.Date(2027, 1, 2, 1, 52, 1, 0, time.Local)
	ended := started.Add(time.Second)
	user := &session.Event{
		ID: "u1", InvocationID: "inv-1", Author: "user", Timestamp: started,
		Content: genai.NewContentFromText("讲个笑话", genai.RoleUser),
	}
	stopped := &session.Event{
		ID: "stop-1", InvocationID: "inv-1", Author: "ark_agent", Timestamp: ended,
	}
	stopped.ErrorCode = agent.RunStopCodeUserStopped
	stopped.TurnComplete = true

	m := NewModel(Deps{Paths: testPaths(t)})
	s := m.Current()
	m.applyHistory(s, []*session.Event{user, stopped})

	tt := ui.NewTesterWith(mountChat(m), 1000, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	assertCancelledFooterWithoutUsage(t, tt)
	if !tt.HasExactText(formatMessageTime(ended)) {
		t.Fatalf("历史停止轮次应显示结束时间 %s：%v", formatMessageTime(ended), tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestCancelledTurnWithStepsSeparatesBody(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := NewTurn("cancelled-steps", "写今天的日记")
	turn.Status.Set(TurnCancelled)
	step := NewStep("tools-1", StepTools, "执行过程")
	tool := NewActivity("call-1", "write_file")
	tool.Name = "写文件"
	tool.Status.Set(ActivityCompleted)
	step.Activities.Set([]*ActivityState{tool})
	turn.Steps.Set([]*StepState{step})
	m.Current().Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 1000, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.Find("正文分割线"); !ok {
		t.Fatalf("停止轮次有处理过程时，应画正文分割线把处理过程与「用户已停止」分开：%v", tt.Texts())
	}
	assertCancelledFooterWithoutUsage(t, tt)
	uitest.CheckClean(t, tt)
}
