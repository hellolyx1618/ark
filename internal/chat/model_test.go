package chat

import (
	"context"
	"encoding/json"
	"iter"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

import (
	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/hellolyx1618/ark/internal/agent"
	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/uikit"
	"github.com/hellolyx1618/ark/internal/uitest"
	usagepkg "github.com/hellolyx1618/ark/internal/usage"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"
)

type fakeChatRunner struct {
	events []aguiev.Event
	// batches 非空时按第 n 次 Run 取对应事件；events 是旧的单批写法。
	batches [][]aguiev.Event

	mu     sync.Mutex
	calls  int
	inputs []agent.RunInput
}

func (f *fakeChatRunner) Run(_ context.Context, in agent.RunInput) iter.Seq2[aguiev.Event, error] {
	f.mu.Lock()
	index := f.calls
	f.calls++
	f.inputs = append(f.inputs, in)
	f.mu.Unlock()

	batch := f.events
	if index < len(f.batches) {
		batch = f.batches[index]
	}
	return func(yield func(aguiev.Event, error) bool) {
		for _, ev := range batch {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func (f *fakeChatRunner) inputAt(index int) (agent.RunInput, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if index < 0 || index >= len(f.inputs) {
		return agent.RunInput{}, false
	}
	return f.inputs[index], true
}

func runStartedWithInvocation(threadID, runID, invocationID string) *aguiev.RunStartedEvent {
	start := aguiev.NewRunStartedEvent(threadID, runID)
	start.BaseEvent.Metadata = types.Metadata{agentagui.InvocationIDMetadataKey: invocationID}
	return start
}

func mountChat(m *Model) func() {
	return func() {
		c := ui.Current()
		c.SetThemes(uikit.Theme(false), uikit.Theme(true))
		View(m)
	}
}

func TestChatStreamsWithSmoothReveal(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	r := m.md.Reveal
	if r == nil {
		t.Fatal("最终回答应显式配置流式 Reveal，而不是依赖默认的较快节奏")
	}
	if r.Unit != markdown.ByWord {
		t.Fatalf("Reveal.Unit = %v，期望按词显示（中文按字）", r.Unit)
	}
	if r.CatchUp != chatStreamRevealCatchUp {
		t.Fatalf("Reveal.CatchUp = %v，期望 %v", r.CatchUp, chatStreamRevealCatchUp)
	}
	if r.Fade != chatStreamRevealFade {
		t.Fatalf("Reveal.Fade = %v，期望 %v", r.Fade, chatStreamRevealFade)
	}
}

func TestModuleSendStreamsIntoNewModel(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("ARK_ROOT_DIR", dataDir)

	meta := agentagui.NewSessionMetaEvent(agentagui.SessionMeta{SessionID: "session-1", Title: "测试会话"})
	runner := &fakeChatRunner{events: []aguiev.Event{
		meta,
		aguiev.NewRunStartedEvent("session-1", "run-1"),
		aguiev.NewReasoningStartEvent("reason-1"),
		aguiev.NewReasoningMessageStartEvent("reason-1", "assistant"),
		aguiev.NewReasoningMessageContentEvent("reason-1", "想一想"),
		aguiev.NewReasoningMessageEndEvent("reason-1"),
		aguiev.NewReasoningEndEvent("reason-1"),
		aguiev.NewToolCallStartEvent("call-1", "query_photos_by_content"),
		aguiev.NewToolCallArgsEvent("call-1", `{"query":"北京"}`),
		aguiev.NewToolCallEndEvent("call-1"),
		aguiev.NewToolCallResultEvent("tool-msg-1", "call-1", `{"result":[{"id":7,"caption":"海边"}]}`),
		aguiev.NewTextMessageStartEvent("msg-1", aguiev.WithRole("assistant")),
		aguiev.NewTextMessageContentEvent("msg-1", "你好"),
		aguiev.NewTextMessageEndEvent("msg-1"),
		aguiev.NewRunFinishedEventWithOptions("session-1", "run-1", aguiev.WithSuccessOutcome()),
	}}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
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
	if turn.ID != "run-1" {
		t.Fatalf("实时轮次 ID 应使用 RUN_STARTED 的 runId：%q", turn.ID)
	}
	if turn.Prompt != "你好" || turn.Final.Peek() != "你好" {
		t.Fatalf("轮次输入输出不正确：%+v / %q", turn, turn.Final.Peek())
	}
	if s.Running.Peek() {
		t.Fatal("回答结束后会话不应继续标记为运行中")
	}

	logPath := filepath.Join(dataDir, "sessions", "session-1.jsonl")
	uitest.WaitUntil(t, tt, func() bool {
		_, err := os.Stat(logPath)
		return err == nil
	})
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("一轮结束应只写一行 jsonl，实际 %d 行", len(lines))
	}
	var snap TurnSnapshot
	if err := json.Unmarshal([]byte(lines[0]), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.ID != "run-1" || snap.Status != "completed" || snap.Final != "你好" {
		t.Fatalf("快照状态不正确：%+v", snap)
	}
	if len(snap.Steps) != 2 || snap.Steps[0].Kind != "think" || snap.Steps[1].Kind != "tools" {
		t.Fatalf("快照步骤不正确：%+v", snap.Steps)
	}
	if len(snap.Steps[1].Activities) != 1 {
		t.Fatalf("快照工具活动不正确：%+v", snap.Steps[1])
	}
	if got := snap.Steps[1].Activities[0]; got.Action != "query_photos_by_content" || got.Name != "照片语义检索" {
		t.Fatalf("快照工具动作不正确：%+v", got)
	}
	uitest.CheckClean(t, tt)
}

func TestThinkingToggleControlsRunInput(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("ARK_ROOT_DIR", dataDir)

	meta := agentagui.NewSessionMetaEvent(agentagui.SessionMeta{SessionID: "session-1", Title: "思考开关"})
	answer := func(runID, msgID, text string) []aguiev.Event {
		return []aguiev.Event{
			aguiev.NewRunStartedEvent("session-1", runID),
			aguiev.NewTextMessageStartEvent(msgID, aguiev.WithRole("assistant")),
			aguiev.NewTextMessageContentEvent(msgID, text),
			aguiev.NewTextMessageEndEvent(msgID),
			aguiev.NewRunFinishedEventWithOptions("session-1", runID, aguiev.WithSuccessOutcome()),
		}
	}
	first := append([]aguiev.Event{meta}, answer("run-1", "msg-1", "回答一")...)
	second := answer("run-2", "msg-2", "回答二")
	runner := &fakeChatRunner{batches: [][]aguiev.Event{first, second}}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.Checked("思考模式开关") {
		t.Fatal("思考模式默认应开启")
	}
	attach, ok := tt.Find("添加照片")
	if !ok {
		t.Fatal("找不到添加照片按钮")
	}
	thinking, ok := tt.Find("思考模式开关")
	if !ok {
		t.Fatal("找不到思考模式开关")
	}
	if thinking.X <= attach.X {
		t.Fatalf("思考模式开关应位于添加照片按钮右侧：添加照片 %+v，开关 %+v", attach, thinking)
	}
	if math.Abs(float64((thinking.Y+thinking.H/2)-(attach.Y+attach.H/2))) > 1 {
		t.Fatalf("思考模式开关应与添加照片按钮同一行：添加照片 %+v，开关 %+v", attach, thinking)
	}
	if err := tt.Hover("思考模式开关"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("关闭思考模式") {
		t.Fatalf("开启时悬浮应提示关闭思考模式，当前文本：%v", tt.Texts())
	}
	if err := tt.Click("思考模式开关"); err != nil {
		t.Fatal(err)
	}
	tt.MoveTo(ui.Point{X: 10, Y: 10})
	tt.Frame()
	if tt.Checked("思考模式开关") || m.Thinking.Peek() {
		t.Fatal("点击后思考模式应关闭")
	}
	if err := tt.Hover("思考模式开关"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("开启思考模式") {
		t.Fatalf("关闭时悬浮应提示开启思考模式，当前文本：%v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: 10, Y: 10})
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
		turns := m.Current().Turns.Peek()
		return len(turns) == 1 && turns[0].Status.Peek() == TurnCompleted
	})
	in, ok := runner.inputAt(0)
	if !ok || in.Thinking != agent.ThinkingOff {
		t.Fatalf("关闭思考后 RunInput.Thinking = %v，期望 ThinkingOff", in.Thinking)
	}

	if err := tt.Click("思考模式开关"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("再问")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		turns := m.Current().Turns.Peek()
		return len(turns) == 2 && turns[1].Status.Peek() == TurnCompleted
	})
	in, ok = runner.inputAt(1)
	if !ok || in.Thinking != agent.ThinkingDefault {
		t.Fatalf("重新开启思考后 RunInput.Thinking = %v，期望 ThinkingDefault", in.Thinking)
	}
	uitest.CheckClean(t, tt)
}

func TestModuleApprovalResumesWaitingTurn(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("ARK_ROOT_DIR", dataDir)

	meta := agentagui.NewSessionMetaEvent(agentagui.SessionMeta{SessionID: "session-1", Title: "审批测试"})
	interrupt := types.Interrupt{
		ID:         "intr-1",
		Reason:     "tool_call",
		Message:    "写入会话目录外的文件：/tmp/report.md",
		ToolCallID: "call-1",
		Metadata:   types.Metadata{"toolName": "write_file"},
	}
	// 审批前后是同一个 Turn 里的两次 run，用量要按 invocation 合计。
	firstUsage := []aguiev.TokenUsage{
		{InputTokens: aguiev.TokenCount(10), OutputTokens: aguiev.TokenCount(5), TotalTokens: aguiev.TokenCount(15)},
	}
	secondUsage := []aguiev.TokenUsage{
		{InputTokens: aguiev.TokenCount(18), OutputTokens: aguiev.TokenCount(7), TotalTokens: aguiev.TokenCount(25)},
	}
	first := []aguiev.Event{
		meta,
		runStartedWithInvocation("session-1", "run-1", "inv-1"),
		aguiev.NewToolCallStartEvent("call-1", "write_file"),
		aguiev.NewToolCallArgsEvent("call-1", `{"path":"/tmp/report.md"}`),
		aguiev.NewToolCallEndEvent("call-1"),
		aguiev.NewRunFinishedEventWithOptions("session-1", "run-1",
			aguiev.WithInterruptOutcome([]types.Interrupt{interrupt}), aguiev.WithUsage(firstUsage)),
	}
	second := []aguiev.Event{
		runStartedWithInvocation("session-1", "run-2", "inv-1"),
		aguiev.NewToolCallResultEvent("tool-msg-1", "call-1", `{"result":{"path":"/tmp/report.md"}}`),
		aguiev.NewTextMessageStartEvent("msg-1", aguiev.WithRole("assistant")),
		aguiev.NewTextMessageContentEvent("msg-1", "已写入"),
		aguiev.NewTextMessageEndEvent("msg-1"),
		aguiev.NewRunFinishedEventWithOptions("session-1", "run-2", aguiev.WithSuccessOutcome(), aguiev.WithUsage(secondUsage)),
	}
	runner := &fakeChatRunner{batches: [][]aguiev.Event{first, second}}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
	m.Thinking.Set(false)
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("写报告")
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
		return len(turns) == 1 && turns[0].Status.Peek() == TurnWaitingApproval
	})

	if in, ok := runner.inputAt(0); !ok || in.Thinking != agent.ThinkingOff {
		t.Fatalf("关闭思考的轮次应带 ThinkingOff：%+v", in)
	}

	s := m.Current()
	turn := s.Turns.Peek()[0]
	if turn.ID != "inv-1" {
		t.Fatalf("轮次应按 ADK invocationID 归并，实际 %q", turn.ID)
	}
	if pending := turn.PendingInterrupts.Peek(); len(pending) != 1 || pending[0] != "intr-1" {
		t.Fatalf("待审批 interrupt 不正确：%v", pending)
	}
	var approval *ActivityState
	for _, step := range turn.Steps.Peek() {
		if step.Kind != StepApproval {
			continue
		}
		for _, act := range step.Activities.Peek() {
			if act.ID == "intr-1" {
				approval = act
			}
		}
	}
	if approval == nil || approval.Decision.Peek() != ApprovalPending || approval.Detail.Peek() != interrupt.Message {
		t.Fatalf("审批活动不正确：%+v", approval)
	}

	if err := tt.Click("批准"); err != nil {
		t.Fatalf("点击批准失败：%v", err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		s := m.Current()
		if s == nil {
			return false
		}
		turns := s.Turns.Peek()
		return len(turns) == 1 && turns[0].Status.Peek() == TurnCompleted
	})
	if approval.Decision.Peek() != ApprovalApproved {
		t.Fatalf("审批决定应记录为批准：%v", approval.Decision.Peek())
	}
	if pending := turn.PendingInterrupts.Peek(); len(pending) != 0 {
		t.Fatalf("恢复后待审批列表应清空：%v", pending)
	}
	turn = s.Turns.Peek()[0]
	if turn.ID != "inv-1" || turn.Prompt != "写报告" || turn.Final.Peek() != "已写入" {
		t.Fatalf("恢复后应仍为同一轮次：%+v / %q", turn, turn.Final.Peek())
	}
	if got := usageTotal(turn.Usage.Peek()); got != 40 {
		t.Fatalf("审批恢复后用量应累加两段 run，实际 %d，期望 40：%v", got, turn.Usage.Peek())
	}

	in, ok := runner.inputAt(1)
	if !ok {
		t.Fatal("没有发出恢复请求")
	}
	if in.SessionID != "session-1" || len(in.Resume) != 1 {
		t.Fatalf("恢复请求不正确：%+v", in)
	}
	if in.Thinking != agent.ThinkingOff {
		t.Fatalf("审批恢复应沿用本轮发送时的思考模式：%v", in.Thinking)
	}
	entry := in.Resume[0]
	if entry.InterruptID != "intr-1" || entry.Status != types.ResumeStatusResolved {
		t.Fatalf("恢复条目不正确：%+v", entry)
	}
	if payload, ok := entry.Payload.(map[string]any); !ok || payload["confirmed"] != true {
		t.Fatalf("恢复载荷不正确：%#v", entry.Payload)
	}
	uitest.CheckClean(t, tt)
}

func TestTurnFoldBuildsStepsAndActivities(t *testing.T) {
	turn := NewTurn("t1", "查一下北京的相册")
	rt := newTurnRuntime(turn)

	applyTurnEvent(turn, rt, aguiev.NewRunStartedEvent("s1", "r1"))
	applyTurnEvent(turn, rt, aguiev.NewTextMessageStartEvent("msg-1", aguiev.WithRole("assistant")))
	applyTurnEvent(turn, rt, aguiev.NewTextMessageContentEvent("msg-1", "先查一下。"))
	applyTurnEvent(turn, rt, aguiev.NewToolCallStartEvent("call-1", "query_photos_by_content"))
	applyTurnEvent(turn, rt, aguiev.NewToolCallArgsEvent("call-1", `{"query":"北京"}`))
	applyTurnEvent(turn, rt, aguiev.NewToolCallEndEvent("call-1"))
	applyTurnEvent(turn, rt, aguiev.NewToolCallResultEvent("tool-msg-1", "call-1", `{"result":[{"id":7,"caption":"海边"}]}`))
	applyTurnEvent(turn, rt, aguiev.NewTextMessageContentEvent("msg-2", "最后回答。"))
	applyTurnEvent(turn, rt, aguiev.NewRunFinishedEventWithOptions("s1", "r1", aguiev.WithSuccessOutcome()))

	if turn.Status.Peek() != TurnCompleted {
		t.Fatalf("轮次状态 = %v", turn.Status.Peek())
	}
	if turn.Ended.IsZero() {
		t.Fatal("完成一轮后应记录结束时间")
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
	if acts[0].ID != "call-1" || acts[0].Action != "query_photos_by_content" || acts[0].Name != "照片语义检索" || acts[0].Status.Peek() != ActivityCompleted {
		t.Fatalf("工具活动不正确：id=%q action=%q name=%q status=%v", acts[0].ID, acts[0].Action, acts[0].Name, acts[0].Status.Peek())
	}
	if got := presentToolRow(acts[0].Action, acts[0].Args.Peek(), acts[0].Result.Peek()).Outcome; got != "找到 1 张照片" {
		t.Fatalf("工具结果摘要 = %q，期望 %q", got, "找到 1 张照片")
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
		UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount: 10, CandidatesTokenCount: 5, TotalTokenCount: 15,
		},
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
	if want := t0.Add(time.Second); !turn.Ended.Equal(want) {
		t.Fatalf("历史轮次结束时间 = %v，期望 %v", turn.Ended, want)
	}
	if usageTotal(turn.Usage.Peek()) != 15 {
		t.Fatalf("历史轮次 token 用量应保留：%v", turn.Usage.Peek())
	}
}

func TestBuildHistoryTurnRestoresUserStopped(t *testing.T) {
	s := NewSession("s1", "测试")
	t0 := time.Unix(1700000000, 0)
	user := &session.Event{
		ID:           "u1",
		InvocationID: "inv-1",
		Author:       "user",
		Timestamp:    t0,
		Content:      genai.NewContentFromText("写一个笔记", genai.RoleUser),
	}
	stopped := &session.Event{
		ID:           "stop-1",
		InvocationID: "inv-1",
		Author:       "ark_agent",
		Timestamp:    t0.Add(time.Second),
	}
	stopped.ErrorCode = agent.RunStopCodeUserStopped
	stopped.TurnComplete = true

	turn := buildHistoryTurn(s, invocationGroup{InvocationID: "inv-1", Events: []*session.Event{user, stopped}})
	if turn == nil {
		t.Fatal("历史应重建出一轮对话")
	}
	if turn.Status.Peek() != TurnCancelled {
		t.Fatalf("历史轮次状态 = %v，期望 TurnCancelled", turn.Status.Peek())
	}
	if err := turn.Error.Peek(); err.Message != "" || err.Code != "" {
		t.Fatalf("用户停止不应恢复成错误：%+v", err)
	}
	if turn.Prompt != "写一个笔记" {
		t.Fatalf("历史提问 = %q", turn.Prompt)
	}
	if want := t0.Add(time.Second); !turn.Ended.Equal(want) {
		t.Fatalf("历史轮次结束时间 = %v，期望 %v", turn.Ended, want)
	}
}

func TestBuildHistoryTurnRestoresPendingApproval(t *testing.T) {
	s := NewSession("s1", "测试")
	original := &genai.FunctionCall{ID: "call-1", Name: "write_file", Args: map[string]any{"path": "/tmp/x"}}
	wrapper := &genai.FunctionCall{
		ID:   "conf-1",
		Name: toolconfirmation.FunctionCallName,
		Args: map[string]any{
			"originalFunctionCall": original,
			"toolConfirmation": toolconfirmation.ToolConfirmation{
				Hint:    "写入会话目录外的文件：/tmp/x",
				Payload: map[string]any{"path": "/tmp/x"},
			},
		},
	}
	evs := []*session.Event{
		{
			ID: "u1", InvocationID: "inv-1", Author: "user", Timestamp: time.Unix(1700000000, 0),
			Content: genai.NewContentFromText("写文件", genai.RoleUser),
		},
		{
			ID: "a1", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000001, 0),
			Content: &genai.Content{
				Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: original}},
			},
		},
		{
			ID: "a2", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000002, 0),
			Content: &genai.Content{
				Role: genai.RoleUser,
				Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{
					ID: "call-1", Name: "write_file", Response: map[string]any{"path": "/tmp/x"},
				}}},
			},
			Actions: session.EventActions{
				RequestedToolConfirmations: map[string]toolconfirmation.ToolConfirmation{
					"call-1": {Hint: "写入会话目录外的文件：/tmp/x"},
				},
			},
		},
		{
			ID: "a3", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000003, 0),
			Content: &genai.Content{
				Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: wrapper}},
			},
		},
	}
	turn := buildHistoryTurn(s, invocationGroup{InvocationID: "inv-1", Events: evs})
	if turn == nil {
		t.Fatal("历史应重建出等待审批的一轮")
	}
	if turn.Status.Peek() != TurnWaitingApproval {
		t.Fatalf("历史中的未回复审批应为等待状态：%v", turn.Status.Peek())
	}
	if pending := turn.PendingInterrupts.Peek(); len(pending) != 1 || pending[0] != "conf-1" {
		t.Fatalf("历史应恢复待审批 interrupt：%v", pending)
	}
	var approval *ActivityState
	for _, step := range turn.Steps.Peek() {
		if step.Kind != StepApproval {
			continue
		}
		for _, act := range step.Activities.Peek() {
			approval = act
		}
	}
	if approval == nil || approval.ID != "conf-1" || approval.Name != "写文件" ||
		approval.Detail.Peek() != "写入会话目录外的文件：/tmp/x" || approval.Decision.Peek() != ApprovalPending {
		t.Fatalf("历史审批卡片不正确：%+v", approval)
	}

	// 追加用户的恢复消息和最终回答后，同一 invocation 的历史应收口为完成。
	evs = append(evs,
		&session.Event{
			ID: "u2", InvocationID: "inv-1", Author: "user", Timestamp: time.Unix(1700000004, 0),
			Content: &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{
				FunctionResponse: &genai.FunctionResponse{
					ID: "conf-1", Name: toolconfirmation.FunctionCallName,
					Response: map[string]any{"confirmed": true},
				},
			}}},
		},
		&session.Event{
			ID: "a4", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000005, 0),
			Content: &genai.Content{
				Role: genai.RoleModel, Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{
					ID: "call-1", Name: "write_file", Response: map[string]any{"path": "/tmp/x"},
				}}},
			},
		},
		&session.Event{
			ID: "a5", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000006, 0),
			Content: genai.NewContentFromText("已写入", genai.RoleModel),
		},
	)
	turn = buildHistoryTurn(s, invocationGroup{InvocationID: "inv-1", Events: evs})
	if turn.Status.Peek() != TurnCompleted {
		t.Fatalf("已恢复的历史轮次应为完成：%v", turn.Status.Peek())
	}
	if pending := turn.PendingInterrupts.Peek(); len(pending) != 0 {
		t.Fatalf("已恢复的历史轮次不应还有待审批：%v", pending)
	}
	var resolved *ActivityState
	for _, step := range turn.Steps.Peek() {
		if step.Kind != StepApproval {
			continue
		}
		for _, act := range step.Activities.Peek() {
			if act.ID == "conf-1" {
				resolved = act
			}
		}
	}
	if resolved == nil || resolved.Decision.Peek() != ApprovalApproved || resolved.ToolCallID != "call-1" {
		t.Fatalf("已恢复的历史轮次应保留已批准的审批卡片：%+v", resolved)
	}
}

func TestBuildHistoryTurnRestoresRejectedApproval(t *testing.T) {
	s := NewSession("s1", "测试")
	original := &genai.FunctionCall{ID: "call-1", Name: "write_file", Args: map[string]any{"path": "/tmp/x"}}
	wrapper := &genai.FunctionCall{
		ID:   "conf-1",
		Name: toolconfirmation.FunctionCallName,
		Args: map[string]any{
			"originalFunctionCall": original,
			"toolConfirmation": toolconfirmation.ToolConfirmation{
				Hint: "写入会话目录外的文件：/tmp/x",
			},
		},
	}
	evs := []*session.Event{
		{
			ID: "u1", InvocationID: "inv-1", Author: "user", Timestamp: time.Unix(1700000000, 0),
			Content: genai.NewContentFromText("写文件", genai.RoleUser),
		},
		{
			ID: "a1", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000001, 0),
			Content: &genai.Content{
				Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: original}},
			},
		},
		{
			ID: "a2", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000002, 0),
			Content: &genai.Content{
				Role: genai.RoleUser,
				Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{
					ID: "call-1", Name: "write_file", Response: map[string]any{"path": "/tmp/x"},
				}}},
			},
			Actions: session.EventActions{
				RequestedToolConfirmations: map[string]toolconfirmation.ToolConfirmation{
					"call-1": {Hint: "写入会话目录外的文件：/tmp/x"},
				},
			},
		},
		{
			ID: "a3", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000003, 0),
			Content: &genai.Content{
				Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: wrapper}},
			},
		},
		{
			ID: "u2", InvocationID: "inv-1", Author: "user", Timestamp: time.Unix(1700000004, 0),
			Content: &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{
				FunctionResponse: &genai.FunctionResponse{
					ID: "conf-1", Name: toolconfirmation.FunctionCallName,
					Response: map[string]any{"confirmed": false},
				},
			}}},
		},
		{
			ID: "a4", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000005, 0),
			Content: &genai.Content{
				Role: genai.RoleUser,
				Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{
					ID: "call-1", Name: "write_file",
					Response: map[string]any{"error": map[string]any{"code": "permission_denied", "message": "用户拒绝了操作"}},
				}}},
			},
		},
		{
			ID: "a5", InvocationID: "inv-1", Author: "ark_agent", Timestamp: time.Unix(1700000006, 0),
			Content: genai.NewContentFromText("已取消写入", genai.RoleModel),
		},
	}

	turn := buildHistoryTurn(s, invocationGroup{InvocationID: "inv-1", Events: evs})
	if turn == nil || turn.Status.Peek() != TurnCompleted {
		t.Fatalf("历史中的已拒绝审批应恢复为完成轮次：%+v", turn)
	}
	var approval, tool *ActivityState
	for _, step := range turn.Steps.Peek() {
		for _, act := range step.Activities.Peek() {
			switch {
			case act.ID == "conf-1":
				approval = act
			case act.ID == "call-1":
				tool = act
			}
		}
	}
	if approval == nil || approval.Decision.Peek() != ApprovalRejected || approval.ToolCallID != "call-1" {
		t.Fatalf("历史恢复应保留已拒绝的审批卡片：%+v", approval)
	}
	if tool == nil || tool.Status.Peek() != ActivityFailed || !activityApprovalRejected(turn, tool) {
		t.Fatalf("历史恢复后被拒绝的工具行应仍标记为已拒绝：%+v", tool)
	}
}

func TestTurnFoldRunError(t *testing.T) {
	turn := NewTurn("t1", "写报告")
	rt := newTurnRuntime(turn)

	applyTurnEvent(turn, rt, aguiev.NewRunErrorEvent("模型炸了", aguiev.WithErrorCode("E_MODEL")))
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

func TestRunInterruptStatusDoesNotDependOnReason(t *testing.T) {
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, aguiev.NewRunFinishedEventWithOptions("s1", "r1",
		aguiev.WithInterruptOutcome([]types.Interrupt{{Reason: "incomplete"}})))
	if turn.Status.Peek() != TurnWaitingApproval {
		t.Fatalf("interrupt 应进入等待审批状态，而不解析 Reason：%v", turn.Status.Peek())
	}
}

func TestInterruptRoutingUsesReason(t *testing.T) {
	// 状态仍然是 outcome 决定的等待；自定义 reason 不生成工具审批卡片。
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, aguiev.NewRunFinishedEventWithOptions("s1", "r1",
		aguiev.WithInterruptOutcome([]types.Interrupt{{
			ID:         "custom-1",
			Reason:     "custom",
			ToolCallID: "call-1",
			Metadata:   types.Metadata{"toolName": "write_file"},
		}})))
	if turn.Status.Peek() != TurnWaitingApproval {
		t.Fatalf("任意 interrupt 都应进入等待状态：%v", turn.Status.Peek())
	}
	if pending := turn.PendingInterrupts.Peek(); len(pending) != 0 {
		t.Fatalf("非 tool_call 的 interrupt 不应进入工具审批：%v", pending)
	}
	for _, step := range turn.Steps.Peek() {
		if step.Kind == StepApproval {
			t.Fatal("非 tool_call 的 interrupt 不应生成审批步骤")
		}
	}

	// tool_call 只看 reason 就会路由到工具审批；展示细节可以来自 metadata。
	approvalTurn := NewTurn("t2", "问题")
	approvalRT := newTurnRuntime(approvalTurn)
	applyTurnEvent(approvalTurn, approvalRT, aguiev.NewRunFinishedEventWithOptions("s1", "r2",
		aguiev.WithInterruptOutcome([]types.Interrupt{{
			ID:         "approval-1",
			Reason:     "tool_call",
			Message:    "写入文件",
			ToolCallID: "call-2",
		}})))
	if pending := approvalTurn.PendingInterrupts.Peek(); len(pending) != 1 || pending[0] != "approval-1" {
		t.Fatalf("tool_call 应进入工具审批：%v", pending)
	}
	var approval *ActivityState
	for _, step := range approvalTurn.Steps.Peek() {
		if step.Kind != StepApproval {
			continue
		}
		for _, act := range step.Activities.Peek() {
			approval = act
		}
	}
	if approval == nil || approval.ID != "approval-1" || approval.Name != "人工审批" || approval.Detail.Peek() != "写入文件" {
		t.Fatalf("tool_call 审批卡片不正确：%+v", approval)
	}
}

func TestRunErrorPreservesOutputAndFailsRunningTool(t *testing.T) {
	turn := NewTurn("t1", "查一下")
	rt := newTurnRuntime(turn)

	applyTurnEvent(turn, rt, aguiev.NewTextMessageStartEvent("msg-1", aguiev.WithRole("assistant")))
	applyTurnEvent(turn, rt, aguiev.NewTextMessageContentEvent("msg-1", "部分回答。"))
	applyTurnEvent(turn, rt, aguiev.NewToolCallStartEvent("call-1", "query_photos_by_content"))
	applyTurnEvent(turn, rt, aguiev.NewTextMessageContentEvent("msg-2", "错误前的输出。"))
	applyTurnEvent(turn, rt, aguiev.NewRunErrorEvent("模型失败了"))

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
	if steps[0].Kind != StepMessage || steps[0].Message.Peek() != "部分回答。" || steps[0].ID != "msg-1" ||
		steps[2].Kind != StepMessage || steps[2].Message.Peek() != "错误前的输出。" || steps[2].ID != "msg-2" {
		t.Fatalf("部分输出应收口为步骤且消息 ID 不应重复前缀：%+v", steps)
	}
	if turn.Error.Peek().Message != "模型失败了" {
		t.Fatalf("错误信息不正确：%+v", turn.Error.Peek())
	}
	acts := steps[1].Activities.Peek()
	if len(acts) != 1 || acts[0].Status.Peek() != ActivityFailed {
		t.Fatalf("仍在运行的工具应标记失败：%+v", acts)
	}
}

func TestHistoryCompactionEventIsNotRenderedAsTurn(t *testing.T) {
	user := &session.Event{
		ID: "ev-user", InvocationID: "inv-1", Author: "user",
		LLMResponse: adkmodel.LLMResponse{Content: genai.NewContentFromText("问题一", genai.RoleUser)},
	}
	answer := &session.Event{
		ID: "ev-answer", InvocationID: "inv-1", Author: "ark_agent",
		LLMResponse: adkmodel.LLMResponse{
			Content: genai.NewContentFromText("回答一", genai.RoleModel),
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount: 100, CandidatesTokenCount: 10, TotalTokenCount: 110,
			},
		},
	}
	compaction := &session.Event{
		ID: "ev-compact", InvocationID: "e-compact", Author: "user",
		Actions: session.EventActions{
			Compaction: &session.EventCompaction{
				CompactedContent: genai.NewContentFromText("摘要：用户问了问题一", genai.RoleModel),
			},
		},
		LLMResponse: adkmodel.LLMResponse{
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
				PromptTokenCount: 1000, CandidatesTokenCount: 50, TotalTokenCount: 1050,
			},
		},
	}
	turnUsage := &session.Event{
		ID: "ev-turn-usage", InvocationID: "inv-1", Author: usagepkg.TurnContextAuthor,
		LLMResponse: adkmodel.LLMResponse{CustomMetadata: usagepkg.TurnContextMetadata(102, true, nil)},
	}
	groups := groupEventsByInvocation([]*session.Event{user, answer, compaction, turnUsage})
	if len(groups) != 1 {
		t.Fatalf("压缩事件与 turn_usage 事件不应自成一轮，组数 = %d", len(groups))
	}
	if len(groups[0].CompactionEvents) != 1 {
		t.Fatalf("压缩事件应并入上一轮，实际 %d 条", len(groups[0].CompactionEvents))
	}
	if !groups[0].HasTurnContext || groups[0].TurnContext.Used != 102 {
		t.Fatalf("turn_usage 侧袋应归到所属轮次：%+v", groups[0].TurnContext)
	}
	s := NewSession("sess-1", "标题")
	turn := buildHistoryTurn(s, groups[0])
	if turn == nil {
		t.Fatal("应重建正常轮次")
	}
	if turn.Prompt != "问题一" || turn.Final.Peek() != "回答一" {
		t.Errorf("重建轮次 = %q / %q", turn.Prompt, turn.Final.Peek())
	}
	var total int64
	for _, u := range turn.Usage.Peek() {
		if u.TotalTokens != nil {
			total += int64(*u.TotalTokens)
		}
	}
	if total != 110 {
		t.Errorf("压缩摘要调用属旁路用量，不应并入本轮页脚，总 token = %d，期望 110", total)
	}
	if turn.ContextUsed != 102 || !turn.ContextEstimated {
		t.Errorf("上下文占用应取持久化的 turn_usage 结果，实际 used=%d estimated=%v", turn.ContextUsed, turn.ContextEstimated)
	}
}

func TestToSnapshotCopiesNestedState(t *testing.T) {
	session := NewSession("s1", "原标题")
	turn := NewTurn("t1", "问题")
	step := NewStep("step-1", StepTools, "执行过程")
	act := NewActivity("call-1", "query_photos_by_content")
	act.Name = "照片检索"
	act.Detail.Set("找到 3 张照片")
	act.Photos.Set([]domain.PhotoHit{{ID: 7, Caption: "海边日落", People: []string{"人物甲"}}})
	act.FileDiff.Set(&agentagui.FileDiff{
		Path: "/tmp/note.md", Added: 1, Deleted: 1,
		Lines: []agentagui.FileDiffLine{{Op: agentagui.DiffOpAdded, Text: "新内容", NewLine: 1}},
	})
	act.Status.Set(ActivityCompleted)
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Final.Set("最终回答")
	turn.Error.Set(TurnError{Message: "出错了", Code: "E1"})
	turn.Status.Set(TurnCompleted)
	turn.Ended = turn.Started.Add(time.Second)
	total := int64(12)
	turn.Usage.Set([]aguiev.TokenUsage{{TotalTokens: &total}})

	turn.FileIDs.Set([]string{"file-1"})
	file := NewGeneratedFile("file-1", "/tmp/report.md", "report.md", "text/markdown", 123, false)
	session.Turns.Set([]*Turn{turn})
	session.Files.Set([]*GeneratedFile{file})
	session.Running.Set(true)

	snap := turn.ToSnapshot()
	if snap.ID != "t1" || snap.Prompt != "问题" || snap.Final != "最终回答" ||
		!snap.Ended.Equal(turn.Ended) ||
		snap.Status != "completed" || snap.Error.Message != "出错了" || snap.Error.Code != "E1" {
		t.Fatalf("轮次快照不正确：%+v", snap)
	}
	if len(snap.Steps) != 1 || snap.Steps[0].Kind != "tools" ||
		len(snap.Steps[0].Activities) != 1 {
		t.Fatalf("步骤/活动快照不正确：%+v", snap.Steps)
	}
	got := snap.Steps[0].Activities[0]
	if got.ID != "call-1" || got.Action != "query_photos_by_content" || got.Name != "照片检索" ||
		got.Detail != "找到 3 张照片" || got.Status != "completed" {
		t.Fatalf("活动快照不正确：%+v", got)
	}
	if len(got.Photos) != 1 || got.Photos[0].ID != 7 || got.Photos[0].Caption != "海边日落" ||
		len(got.Photos[0].People) != 1 || got.Photos[0].People[0] != "人物甲" {
		t.Fatalf("活动照片快照不正确：%+v", got.Photos)
	}
	if got.FileDiff == nil || got.FileDiff.Path != "/tmp/note.md" || len(got.FileDiff.Lines) != 1 ||
		got.FileDiff.Lines[0].Text != "新内容" {
		t.Fatalf("活动文件 diff 快照不正确：%+v", got.FileDiff)
	}
	if len(snap.Usage) != 1 || snap.Usage[0].TotalTokens == nil || *snap.Usage[0].TotalTokens != 12 {
		t.Fatalf("用量快照不正确：%+v", snap.Usage)
	}

	// 快照应是值拷贝，后续模型变化不影响它。
	act.Detail.Set("变了")
	act.Photos.Peek()[0].People[0] = "变的人"
	act.FileDiff.Peek().Lines[0].Text = "变了"
	turn.Status.Set(TurnFailed)
	if snap.Steps[0].Activities[0].Detail != "找到 3 张照片" ||
		snap.Steps[0].Activities[0].Photos[0].People[0] != "人物甲" ||
		snap.Steps[0].Activities[0].FileDiff.Lines[0].Text != "新内容" || snap.Status != "completed" {
		t.Fatal("快照不应引用模型的后续变化")
	}

	sessionSnap := session.ToSnapshot()
	if sessionSnap.Title != "原标题" || !sessionSnap.Running || len(sessionSnap.Turns) != 1 ||
		len(sessionSnap.Files) != 1 || sessionSnap.Files[0].ID != "file-1" ||
		sessionSnap.Files[0].Path != "/tmp/report.md" ||
		sessionSnap.Files[0].Status != "complete" {
		t.Fatalf("会话快照不正确：%+v", sessionSnap)
	}
	if len(snap.FileIDs) != 1 || snap.FileIDs[0] != "file-1" {
		t.Fatalf("轮次文件引用快照不正确：%+v", snap)
	}

	state := NewState()
	state.Sessions.Set([]*Session{session})
	state.ActiveID.Set("s1")
	stateSnap := state.ToSnapshot()
	if stateSnap.ActiveID != "s1" || len(stateSnap.Sessions) != 1 {
		t.Fatalf("状态快照不正确：%+v", stateSnap)
	}
}
