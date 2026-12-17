package chat

import (
	"context"
	"iter"
	"testing"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/agent"
	"ark/internal/uikit"
	"ark/internal/uitest"
)

type fakeChatRunner struct {
	events []events.Event
}

func (f *fakeChatRunner) Run(_ context.Context, _ agent.RunInput) iter.Seq2[events.Event, error] {
	return func(yield func(events.Event, error) bool) {
		for _, ev := range f.events {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func mountChat(m *Model) func() {
	return func() {
		c := ui.Current()
		c.SetThemes(uikit.Theme(false), uikit.Theme(true))
		View(m)
	}
}

func TestModuleSendStreamsIntoNewModel(t *testing.T) {
	meta := agent.NewSessionMetaEvent(agent.SessionMeta{ThreadID: "session-1", Title: "测试会话"})
	runner := &fakeChatRunner{events: []events.Event{
		meta,
		events.NewRunStartedEvent("session-1", "run-1"),
		events.NewReasoningStartEvent("reason-1"),
		events.NewReasoningMessageStartEvent("reason-1", "assistant"),
		events.NewReasoningMessageContentEvent("reason-1", "想一想"),
		events.NewReasoningMessageEndEvent("reason-1"),
		events.NewReasoningEndEvent("reason-1"),
		events.NewToolCallStartEvent("call-1", "search_photos"),
		events.NewToolCallArgsEvent("call-1", `{"query":"北京"}`),
		events.NewToolCallEndEvent("call-1"),
		events.NewToolCallResultEvent("tool-msg-1", "call-1", `{"result":[{"id":7,"caption":"海边"}]}`),
		events.NewTextMessageStartEvent("msg-1", events.WithRole("assistant")),
		events.NewTextMessageContentEvent("msg-1", "你好"),
		events.NewTextMessageEndEvent("msg-1"),
		events.NewRunFinishedEventWithOptions("session-1", "run-1", events.WithSuccessOutcome()),
	}}
	m := NewModel(nil, runner, nil)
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
	uitest.WaitUntil(t, tt, func() bool {
		s := m.Current()
		if s == nil || s.ID != "session-1" {
			return false
		}
		turns := s.Turns.Peek()
		return len(turns) == 1 && turns[0].Status.Peek() == TurnCompleted
	})

	s := m.Current()
	if s.Title.Peek() != "测试会话" {
		t.Fatalf("会话标题应来自 session_meta：%q", s.Title.Peek())
	}
	turn := s.Turns.Peek()[0]
	if turn.Prompt != "你好" || turn.Final.Peek() != "你好" {
		t.Fatalf("轮次输入输出不正确：%+v / %q", turn, turn.Final.Peek())
	}
	if s.Running.Peek() {
		t.Fatal("回答结束后会话不应继续标记为运行中")
	}
	uitest.CheckClean(t, tt)
}

func TestTurnFoldBuildsStepsAndActivities(t *testing.T) {
	s := NewSession("s1", "测试")
	turn := NewTurn("t1", "查一下北京的相册")
	rt := newTurnRuntime(turn)

	applyTurnEvent(s, turn, rt, events.NewRunStartedEvent("s1", "r1"))
	applyTurnEvent(s, turn, rt, events.NewTextMessageStartEvent("msg-1", events.WithRole("assistant")))
	applyTurnEvent(s, turn, rt, events.NewTextMessageContentEvent("msg-1", "先查一下。"))
	applyTurnEvent(s, turn, rt, events.NewToolCallStartEvent("call-1", "search_photos"))
	applyTurnEvent(s, turn, rt, events.NewToolCallArgsEvent("call-1", `{"query":"北京"}`))
	applyTurnEvent(s, turn, rt, events.NewToolCallEndEvent("call-1"))
	applyTurnEvent(s, turn, rt, events.NewToolCallResultEvent("tool-msg-1", "call-1", `{"result":[{"id":7,"caption":"海边"}]}`))
	applyTurnEvent(s, turn, rt, events.NewTextMessageContentEvent("msg-2", "最后回答。"))
	applyTurnEvent(s, turn, rt, events.NewRunFinishedEventWithOptions("s1", "r1", events.WithSuccessOutcome()))

	if turn.Status.Peek() != TurnCompleted {
		t.Fatalf("轮次状态 = %v", turn.Status.Peek())
	}
	if turn.Final.Peek() != "最后回答。" {
		t.Fatalf("最终回答 = %q", turn.Final.Peek())
	}
	steps := turn.Steps.Peek()
	if len(steps) != 2 {
		t.Fatalf("应有一个中间消息步骤和一个工具步骤，实际 %d 个", len(steps))
	}
	if steps[0].Kind != StepMessage || steps[0].Message.Peek() != "先查一下。" {
		t.Fatalf("中间消息步骤不正确：%+v", steps[0])
	}
	if steps[1].Kind != StepTools {
		t.Fatalf("第二个步骤应为工具步骤：%+v", steps[1])
	}
	acts := steps[1].Activities.Peek()
	if len(acts) != 1 {
		t.Fatalf("工具活动数 = %d", len(acts))
	}
	if acts[0].ID != "call-1" || acts[0].Action != "search_photos" || acts[0].ActionName != "照片检索" || acts[0].Status.Peek() != ActivityCompleted {
		t.Fatalf("工具活动不正确：id=%q action=%q actionName=%q status=%v", acts[0].ID, acts[0].Action, acts[0].ActionName, acts[0].Status.Peek())
	}
	if acts[0].Detail.Peek() != "找到 1 张照片" {
		t.Fatalf("工具详情应是工具结果摘要：%q", acts[0].Detail.Peek())
	}
}

func TestBuildHistoryTurnUsesNewModel(t *testing.T) {
	s := NewSession("s1", "测试")
	t0 := time.Unix(1700000000, 0)
	user := &session.Event{
		ID:           "u1",
		InvocationID: "inv-1",
		Author:       "user",
		Timestamp:    t0,
		Content:      genai.NewContentFromText("历史提问", genai.RoleUser),
	}
	assistant := &session.Event{
		ID:           "a1",
		InvocationID: "inv-1",
		Author:       "ark_agent",
		Timestamp:    t0.Add(time.Second),
		Content:      genai.NewContentFromText("历史回答", genai.RoleModel),
	}
	turn := buildHistoryTurn(s, invocationGroup{InvocationID: "inv-1", Events: []*session.Event{user, assistant}})
	if turn == nil {
		t.Fatal("历史应重建出一轮对话")
	}
	if turn.ID != "inv-1" || turn.Prompt != "历史提问" || turn.Final.Peek() != "历史回答" {
		t.Fatalf("历史轮次不正确：%+v / %q", turn, turn.Final.Peek())
	}
	if turn.Status.Peek() != TurnCompleted {
		t.Fatalf("历史轮次状态 = %v", turn.Status.Peek())
	}
}

func TestTurnFoldArtifactsAndErrors(t *testing.T) {
	s := NewSession("s1", "测试")
	turn := NewTurn("t1", "写报告")
	rt := newTurnRuntime(turn)

	applyTurnEvent(s, turn, rt, events.NewCustomEvent("artifact_delta", events.WithValue([]map[string]any{
		{"name": "report.md", "version": 2},
	})))
	if len(s.Artifacts.Peek()) != 1 || len(turn.ArtifactIDs) != 1 {
		t.Fatalf("生成物应登记到会话与该轮：session=%d turn=%v", len(s.Artifacts.Peek()), turn.ArtifactIDs)
	}
	if got := s.Artifacts.Peek()[0]; got.Name != "report.md" || got.ID != "report.md@2" {
		t.Fatalf("生成物字段不正确：%+v", got)
	}

	applyTurnEvent(s, turn, rt, events.NewRunErrorEvent("模型炸了", events.WithErrorCode("E_MODEL")))
	if turn.Status.Peek() != TurnFailed {
		t.Fatalf("错误后轮次状态 = %v", turn.Status.Peek())
	}
	if err := turn.Error.Peek(); err.Message != "模型炸了" || err.Code != "E_MODEL" {
		t.Fatalf("错误信息或错误码不正确：%+v", err)
	}
	if steps := turn.Steps.Peek(); len(steps) != 0 {
		t.Fatalf("错误不应再伪装成步骤：%+v", steps)
	}
}

func TestRunInterruptDoesNotDependOnReason(t *testing.T) {
	s := NewSession("s1", "测试")
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	applyTurnEvent(s, turn, rt, events.NewRunFinishedEventWithOptions("s1", "r1",
		events.WithInterruptOutcome([]types.Interrupt{{Reason: "incomplete"}})))
	if turn.Status.Peek() != TurnWaitingApproval {
		t.Fatalf("interrupt 应进入等待审批状态，而不解析 Reason：%v", turn.Status.Peek())
	}
}

func TestRunErrorPreservesOutputAndFailsRunningTool(t *testing.T) {
	s := NewSession("s1", "测试")
	turn := NewTurn("t1", "查一下")
	rt := newTurnRuntime(turn)

	applyTurnEvent(s, turn, rt, events.NewTextMessageStartEvent("msg-1", events.WithRole("assistant")))
	applyTurnEvent(s, turn, rt, events.NewTextMessageContentEvent("msg-1", "部分回答。"))
	applyTurnEvent(s, turn, rt, events.NewToolCallStartEvent("call-1", "search_photos"))
	applyTurnEvent(s, turn, rt, events.NewTextMessageContentEvent("msg-2", "错误前的输出。"))
	applyTurnEvent(s, turn, rt, events.NewRunErrorEvent("模型失败了"))

	if turn.Status.Peek() != TurnFailed {
		t.Fatalf("错误后轮次状态 = %v", turn.Status.Peek())
	}
	if turn.Final.Peek() != "" {
		t.Fatalf("错误前未收口正文应转成步骤，Final 应清空：%q", turn.Final.Peek())
	}
	steps := turn.Steps.Peek()
	if len(steps) != 3 {
		t.Fatalf("步骤数 = %d：%+v", len(steps), steps)
	}
	if steps[0].Kind != StepMessage || steps[0].Message.Peek() != "部分回答。" ||
		steps[2].Kind != StepMessage || steps[2].Message.Peek() != "错误前的输出。" {
		t.Fatalf("部分输出应收口为步骤：%+v", steps)
	}
	if turn.Error.Peek().Message != "模型失败了" {
		t.Fatalf("错误信息不正确：%+v", turn.Error.Peek())
	}
	acts := steps[1].Activities.Peek()
	if len(acts) != 1 || acts[0].Status.Peek() != ActivityFailed {
		t.Fatalf("仍在运行的工具应标记失败：%+v", acts)
	}
}
