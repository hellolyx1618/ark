package agui

import (
	"errors"
	"testing"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"
)

var testStart = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

// collector 收集投递出来的官方事件。
type collector struct {
	events []events.Event
	stop   bool
}

func (c *collector) yield(ev events.Event) bool {
	c.events = append(c.events, ev)
	return !c.stop
}

// types 列出已产出事件的事件类型序列。
func (c *collector) types() []events.EventType {
	out := make([]events.EventType, 0, len(c.events))
	for _, ev := range c.events {
		out = append(out, ev.Type())
	}
	return out
}

func (c *collector) find(t events.EventType) events.Event {
	for _, ev := range c.events {
		if ev.Type() == t {
			return ev
		}
	}
	return nil
}

func (c *collector) count(t events.EventType) int {
	n := 0
	for _, ev := range c.events {
		if ev.Type() == t {
			n++
		}
	}
	return n
}

// textEvent 建一条带正文的 ADK 事件。
func textEvent(id, invocationID, author, text string, partial bool) *session.Event {
	return &session.Event{
		ID:           id,
		Timestamp:    testStart,
		InvocationID: invocationID,
		Author:       author,
		LLMResponse: model.LLMResponse{
			Partial: partial,
			// 非 partial 的模型响应就是完整响应：带 FinishReason，TurnComplete 为真。
			TurnComplete: !partial,
			Content: &genai.Content{
				Role:  genai.RoleModel,
				Parts: []*genai.Part{{Text: text}},
			},
		},
	}
}

// thoughtEvent 建一条带思考内容的 ADK 事件。
func thoughtEvent(id, invocationID, text string, partial bool) *session.Event {
	return &session.Event{
		ID:           id,
		Timestamp:    testStart,
		InvocationID: invocationID,
		Author:       "ark_agent",
		LLMResponse: model.LLMResponse{
			Partial:      partial,
			TurnComplete: !partial,
			Content: &genai.Content{
				Role:  genai.RoleModel,
				Parts: []*genai.Part{{Text: text, Thought: true}},
			},
		},
	}
}

// toolEvent 建一条带工具调用的 ADK 事件。
func toolEvent(id, invocationID, callID, name string, args map[string]any) *session.Event {
	return &session.Event{
		ID:           id,
		Timestamp:    testStart,
		InvocationID: invocationID,
		Author:       "ark_agent",
		LLMResponse: model.LLMResponse{
			Content: &genai.Content{
				Role:  genai.RoleModel,
				Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: callID, Name: name, Args: args}}},
			},
		},
	}
}

// usageEvent 建一条带用量的完整 ADK 事件。
func usageEvent(id, invocationID, text string, usage *genai.GenerateContentResponseUsageMetadata) *session.Event {
	ev := textEvent(id, invocationID, "ark_agent", text, false)
	ev.UsageMetadata = usage
	ev.ModelVersion = "gemini-test"
	return ev
}

// run 跑一轮转换：逐条喂事件，返回收集器与转换器。
//
// 转换层只造事件，投递层只送事件——两步分开，和生产链路一致。
func run(t *testing.T, evs ...*session.Event) (*collector, *Converter) {
	t.Helper()
	c := &collector{}
	e := NewEmitter(c.yield)
	conv := NewConverter("thread-1")
	started := false
	for _, ev := range evs {
		if ev == nil {
			continue
		}
		if !started {
			conv.SetRunID(ev.InvocationID)
			if !e.Emit(conv.StartRun()) {
				t.Fatal("收集器不应停止")
			}
			started = true
		}
		if ev.ErrorMessage != "" || ev.ErrorCode != "" {
			conv.AddUsage(ev)
			message := ev.ErrorMessage
			if message == "" {
				message = ev.ErrorCode
			}
			if !e.Emit(conv.ErrorRun(errors.New(message))...) {
				t.Fatal("收集器不应停止")
			}
			break
		}
		if !e.Emit(conv.Convert(ev)...) {
			t.Fatal("收集器不应停止")
		}
	}
	return c, conv
}

// finalize 补终态并投递。
func finalize(t *testing.T, c *collector, conv *Converter) {
	t.Helper()
	e := NewEmitter(c.yield)
	e.Emit(conv.FinishRun()...)
}

func TestConvertPureTextRound(t *testing.T) {
	c, _ := run(t, textEvent("ev-1", "inv-1", "ark_agent", "你好", false))

	want := []events.EventType{
		events.EventTypeRunStarted,
		events.EventTypeTextMessageStart,
		events.EventTypeTextMessageContent,
		events.EventTypeTextMessageEnd,
	}
	got := c.types()
	if len(got) < len(want) {
		t.Fatalf("事件不足：%v", got)
	}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("第 %d 个事件类型 = %s，期望 %s（完整序列 %v）", i, got[i], w, got)
		}
	}
}

func TestConvertValidatesSequence(t *testing.T) {
	c, conv := run(t,
		thoughtEvent("ev-1", "inv-1", "想一下", false),
		textEvent("ev-2", "inv-1", "ark_agent", "回答", false),
		toolEvent("ev-3", "inv-1", "call-1", "query_photos_by_content", map[string]any{"query": "海边"}),
	)
	finalize(t, c, conv)
	if err := events.ValidateSequence(c.events); err != nil {
		t.Fatalf("官方序列非法：%v", err)
	}
}

func TestConvertPartialThenCompleteDedupe(t *testing.T) {
	// partial 与完成它的完整响应共享同一个事件 ID：正文只产一次。
	c, _ := run(t,
		textEvent("ev-1", "inv-1", "ark_agent", "你好", true),
		textEvent("ev-1", "inv-1", "ark_agent", "你好", false),
	)
	if got := c.count(events.EventTypeTextMessageContent); got != 1 {
		t.Fatalf("正文事件数 = %d，期望 1", got)
	}
}

func TestConvertUserTextKeepsUserRole(t *testing.T) {
	c, _ := run(t, textEvent("ev-u", "inv-1", "user", "我的问题", false))
	if got := c.count(events.EventTypeTextMessageContent); got != 1 {
		t.Fatalf("user 正文事件数 = %d，期望 1（事件流要完整）", got)
	}
	start, _ := c.find(events.EventTypeTextMessageStart).(*events.TextMessageStartEvent)
	if start == nil || start.Role == nil || *start.Role != "user" {
		t.Fatalf("user 消息 role = %v", start)
	}
}

func TestConvertReasoningIDs(t *testing.T) {
	c, _ := run(t, thoughtEvent("ev-1", "inv-1", "想一想", false))
	start, _ := c.find(events.EventTypeReasoningStart).(*events.ReasoningStartEvent)
	if start == nil || start.MessageID != "reason-msg-ev-1" {
		t.Fatalf("phase ID = %v", start)
	}
	msg, _ := c.find(events.EventTypeReasoningMessageStart).(*events.ReasoningMessageStartEvent)
	if msg == nil || msg.MessageID != "reason-msg-ev-1" {
		t.Fatalf("思考消息 ID = %v", msg)
	}
}

func TestConvertErrorEventProducesRunError(t *testing.T) {
	ev := textEvent("ev-1", "inv-1", "ark_agent", "半截正文", false)
	ev.ErrorCode = "E_MODEL"
	ev.ErrorMessage = "模型炸了"
	c, _ := run(t, ev)
	if got := c.count(events.EventTypeTextMessageContent); got != 0 {
		t.Fatalf("错误事件的正文不该产出，实际 %d 条", got)
	}
	if got := c.count(events.EventTypeRunError); got != 1 {
		t.Fatalf("RUN_ERROR 数 = %d，期望 1", got)
	}
	if got := c.count(events.EventTypeRunFinished); got != 0 {
		t.Fatalf("错误轮不该产 RUN_FINISHED，实际 %d 条", got)
	}
	if err := events.ValidateSequence(c.events); err != nil {
		t.Fatalf("官方序列非法：%v", err)
	}
}

func TestFinishRunStoppedProducesUserStopInterrupt(t *testing.T) {
	c := &collector{}
	e := NewEmitter(c.yield)
	conv := NewConverter("thread-1")
	conv.SetRunID("inv-1")
	e.Emit(conv.StartRun())
	e.Emit(conv.Convert(textEvent("ev-1", "inv-1", "ark_agent", "半截正文", false))...)
	e.Emit(conv.FinishRunStopped()...)

	fin, ok := c.find(events.EventTypeRunFinished).(*events.RunFinishedEvent)
	if !ok || fin.Outcome == nil || fin.Outcome.Type != events.RunFinishedOutcomeTypeInterrupt {
		t.Fatalf("停止应产出 interrupt 终态：%+v", fin)
	}
	if len(fin.Outcome.Interrupts) != 1 || fin.Outcome.Interrupts[0].Reason != "user_stop" {
		t.Fatalf("停止原因应为 user_stop：%+v", fin.Outcome.Interrupts)
	}
	if err := events.ValidateSequence(c.events); err != nil {
		t.Fatalf("官方序列非法：%v", err)
	}
}

func TestConvertUsageAccumulation(t *testing.T) {
	c, conv := run(t,
		usageEvent("ev-1", "inv-1", "一", &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount: 10, CandidatesTokenCount: 5, TotalTokenCount: 15,
		}),
		usageEvent("ev-2", "inv-1", "二", &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount: 20, CandidatesTokenCount: 7, TotalTokenCount: 27,
		}),
	)
	usage := conv.Usage()
	if len(usage) != 1 {
		t.Fatalf("用量分组数 = %d，期望 1", len(usage))
	}
	if usage[0].InputTokens == nil || *usage[0].InputTokens != 30 {
		t.Fatalf("输入 token = %v，期望 30", usage[0].InputTokens)
	}
	if usage[0].OutputTokens == nil || *usage[0].OutputTokens != 12 {
		t.Fatalf("输出 token = %v，期望 12", usage[0].OutputTokens)
	}
	if usage[0].Model != "gemini-test" {
		t.Fatalf("模型标签 = %q", usage[0].Model)
	}
	finalize(t, c, conv)
	fin, _ := c.find(events.EventTypeRunFinished).(*events.RunFinishedEvent)
	if fin == nil || len(fin.Usage) != 1 || *fin.Usage[0].TotalTokens != 42 {
		t.Fatalf("终态 usage = %v", fin)
	}
}

func TestConvertErrorKeepsAccumulatedUsage(t *testing.T) {
	errored := usageEvent("ev-2", "inv-1", "二", &genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount: 20, CandidatesTokenCount: 7, TotalTokenCount: 27,
	})
	errored.ErrorCode = "E_MODEL"
	c, _ := run(t,
		usageEvent("ev-1", "inv-1", "一", &genai.GenerateContentResponseUsageMetadata{
			PromptTokenCount: 10, CandidatesTokenCount: 5, TotalTokenCount: 15,
		}),
		errored,
	)
	runErr, _ := c.find(events.EventTypeRunError).(*events.RunErrorEvent)
	if runErr == nil || len(runErr.Usage) != 1 {
		t.Fatalf("RUN_ERROR usage = %v", runErr)
	}
	if *runErr.Usage[0].TotalTokens != 42 {
		t.Fatalf("错误轮的总 token = %d，期望 42（两条之和）", *runErr.Usage[0].TotalTokens)
	}
}

func TestConvertZeroEventSuccessHasEmptyRunID(t *testing.T) {
	c := &collector{}
	e := NewEmitter(c.yield)
	conv := NewConverter("thread-1")
	e.Emit(conv.FinishRun()...)
	if got := c.count(events.EventTypeRunStarted); got != 0 {
		t.Fatalf("RUN_STARTED 数 = %d，期望 0", got)
	}
	if got := c.count(events.EventTypeRunFinished); got != 1 {
		t.Fatalf("RUN_FINISHED 数 = %d，期望 1", got)
	}
}

func TestConvertZeroEventFailureProducesRunError(t *testing.T) {
	c := &collector{}
	e := NewEmitter(c.yield)
	conv := NewConverter("thread-1")
	e.Emit(conv.ErrorRun(errors.New("首事件前就失败了"))...)
	if got := c.count(events.EventTypeRunError); got != 1 {
		t.Fatalf("RUN_ERROR 数 = %d，期望 1", got)
	}
	if got := c.count(events.EventTypeTextMessageContent); got != 0 {
		t.Fatalf("失败轮不该有正文，实际 %d 条", got)
	}
}

func TestConvertConsumerBreakProducesNoTerminal(t *testing.T) {
	c := &collector{stop: true}
	e := NewEmitter(c.yield)
	conv := NewConverter("thread-1")
	if e.Emit(conv.Convert(textEvent("ev-1", "inv-1", "ark_agent", "回答", false))...) {
		t.Fatal("消费者停止后投递应返回 false")
	}
	// 消费者 break 后调用方不再补终态：转换器不会自己产终态。
	if got := c.count(events.EventTypeRunFinished) + c.count(events.EventTypeRunError); got != 0 {
		t.Fatalf("消费者 break 后不该有终态，实际 %d 条", got)
	}
}

func TestConvertDeterministic(t *testing.T) {
	evs := []*session.Event{
		thoughtEvent("ev-1", "inv-1", "想一想", false),
		textEvent("ev-2", "inv-1", "ark_agent", "回答", false),
		toolEvent("ev-3", "inv-1", "call-1", "query_photos_by_content", map[string]any{"b": 2, "a": 1}),
	}
	c1, conv1 := run(t, evs...)
	finalize(t, c1, conv1)
	c2, conv2 := run(t, evs...)
	finalize(t, c2, conv2)

	if len(c1.events) != len(c2.events) {
		t.Fatalf("两次转换的事件数不同：%d vs %d", len(c1.events), len(c2.events))
	}
	for i := range c1.events {
		if c1.events[i].Type() != c2.events[i].Type() {
			t.Fatalf("第 %d 个事件类型不同", i)
		}
	}
	// 工具参数是全量一条，且 map 键序固定。
	args, _ := c1.find(events.EventTypeToolCallArgs).(*events.ToolCallArgsEvent)
	if args == nil || args.Delta != `{"a":1,"b":2}` {
		t.Fatalf("工具参数 = %v", args)
	}
}

func TestConvertToolCallWithoutArgsSkipsArgsEvent(t *testing.T) {
	c, _ := run(t, toolEvent("ev-1", "inv-1", "call-1", "list_import_tasks", nil))
	if got := c.count(events.EventTypeToolCallArgs); got != 0 {
		t.Fatalf("空参数不该产 TOOL_CALL_ARGS，实际 %d 条", got)
	}
	if got := c.count(events.EventTypeToolCallStart); got != 1 {
		t.Fatalf("TOOL_CALL_START 数 = %d，期望 1", got)
	}
}

func TestStartRunCarriesRunAndInvocationIDs(t *testing.T) {
	conv := NewConverter("thread-1")
	conv.SetRunID("run-1")
	conv.SetInvocationID("inv-1")
	start, ok := conv.StartRun().(*events.RunStartedEvent)
	if !ok {
		t.Fatal("StartRun 应产出 RUN_STARTED")
	}
	if start.RunID() != "run-1" {
		t.Fatalf("runId = %q，期望 run-1", start.RunID())
	}
	if got, _ := start.BaseEvent.Metadata[InvocationIDMetadataKey].(string); got != "inv-1" {
		t.Fatalf("invocationId 元数据 = %q，期望 inv-1", got)
	}
}

func TestConvertConfirmationBecomesInterrupt(t *testing.T) {
	original := &genai.FunctionCall{
		ID:   "call-1",
		Name: "write_file",
		Args: map[string]any{"path": "/tmp/x", "content": "hello"},
	}
	placeholder := &session.Event{
		ID:           "ev-1",
		InvocationID: "inv-1",
		Author:       "ark_agent",
		Timestamp:    testStart,
		LLMResponse: model.LLMResponse{Content: &genai.Content{
			Role: genai.RoleUser,
			Parts: []*genai.Part{{
				FunctionResponse: &genai.FunctionResponse{
					ID:       "call-1",
					Name:     "write_file",
					Response: map[string]any{"path": "/tmp/x"},
				},
			}},
		}},
		Actions: session.EventActions{
			RequestedToolConfirmations: map[string]toolconfirmation.ToolConfirmation{
				"call-1": {Hint: "写入 /tmp/x"},
			},
		},
	}
	confirmation := &session.Event{
		ID:           "ev-2",
		InvocationID: "inv-1",
		Author:       "ark_agent",
		Timestamp:    testStart,
		LLMResponse: model.LLMResponse{Content: &genai.Content{
			Role: genai.RoleModel,
			Parts: []*genai.Part{{
				FunctionCall: &genai.FunctionCall{
					ID:   "conf-1",
					Name: toolconfirmation.FunctionCallName,
					Args: map[string]any{
						"originalFunctionCall": original,
						"toolConfirmation": toolconfirmation.ToolConfirmation{
							Hint:    "写入 /tmp/x",
							Payload: map[string]any{"path": "/tmp/x"},
						},
					},
				},
			}},
		}},
	}
	c, conv := run(t, placeholder, confirmation)
	if got := c.count(events.EventTypeToolCallStart); got != 0 {
		t.Fatalf("确认包装不应变成工具调用，实际 %d 条", got)
	}
	if got := c.count(events.EventTypeToolCallResult); got != 0 {
		t.Fatalf("占位结果不应送出，实际 %d 条", got)
	}
	e := NewEmitter(c.yield)
	e.Emit(conv.FinishRunInterrupted()...)
	finished, ok := c.find(events.EventTypeRunFinished).(*events.RunFinishedEvent)
	if !ok || finished.Outcome == nil || finished.Outcome.Type != events.RunFinishedOutcomeTypeInterrupt {
		t.Fatalf("应以 interrupt 结束：%+v", finished)
	}
	if len(finished.Outcome.Interrupts) != 1 {
		t.Fatalf("interrupt 数 = %d", len(finished.Outcome.Interrupts))
	}
	intr := finished.Outcome.Interrupts[0]
	if intr.ID != "conf-1" || intr.Reason != "tool_call" || intr.ToolCallID != "call-1" {
		t.Fatalf("interrupt 字段不正确：%+v", intr)
	}
	if intr.Message != "写入 /tmp/x" || intr.Metadata["toolName"] != "write_file" {
		t.Fatalf("interrupt 说明或工具信息不正确：%+v", intr)
	}
	if got := conv.PendingInterrupts(); len(got) != 1 || got[0].ID != "conf-1" {
		t.Fatalf("待恢复 interrupt = %+v", got)
	}

	conv.AcknowledgeResume(&session.Event{
		ID:           "ev-3",
		InvocationID: "inv-1",
		Author:       "user",
		Content: &genai.Content{
			Role: genai.RoleUser,
			Parts: []*genai.Part{{
				FunctionResponse: &genai.FunctionResponse{
					ID:   "conf-1",
					Name: toolconfirmation.FunctionCallName,
				},
			}},
		},
	})
	if got := conv.PendingInterrupts(); len(got) != 0 {
		t.Fatalf("回答后仍有待处理 interrupt：%+v", got)
	}
}
