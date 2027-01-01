package agui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/usage"
)

// ContextBreakdownFromCustomMetadata 从持久化事件元数据里解析一次模型请求的分项。
func ContextBreakdownFromCustomMetadata(meta map[string]any) (usage.ContextUsageBreakdown, bool) {
	if meta == nil {
		return usage.ContextUsageBreakdown{}, false
	}
	return decodeContextBreakdown(meta[domain.ContextBreakdownCustomMetadataKey])
}

// ContextBreakdownFromTerminalMetadata 从 AG-UI 终态事件元数据里解析一次模型请求的分项。
func ContextBreakdownFromTerminalMetadata(meta map[string]any) (usage.ContextUsageBreakdown, bool) {
	if meta == nil {
		return usage.ContextUsageBreakdown{}, false
	}
	return decodeContextBreakdown(meta[domain.ContextBreakdownMetadataKey])
}

func decodeContextBreakdown(raw any) (usage.ContextUsageBreakdown, bool) {
	switch v := raw.(type) {
	case usage.ContextUsageBreakdown:
		return v, v.System+v.Tools+v.Messages > 0
	case *usage.ContextUsageBreakdown:
		if v == nil {
			return usage.ContextUsageBreakdown{}, false
		}
		return *v, v.System+v.Tools+v.Messages > 0
	case map[string]any:
		bd := usage.ContextUsageBreakdown{
			System:   int64(numberOf(v["system"])),
			Tools:    int64(numberOf(v["tools"])),
			Messages: int64(numberOf(v["messages"])),
		}
		return bd, bd.System+bd.Tools+bd.Messages > 0
	default:
		return usage.ContextUsageBreakdown{}, false
	}
}

func numberOf(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	default:
		return 0
	}
}

// AG-UI 的 Interrupt.Reason 是协议定义的分类路由，核心值见官方 Interrupts 文档。
// 它不是状态机本身：Turn 是否进入等待由 RUN_FINISHED 的 outcome 决定，reason
// 只用来分派这一项中断该走哪种交互（工具审批、表单输入等）。
const (
	InterruptReasonToolCall      = "tool_call"
	InterruptReasonInputRequired = "input_required"
	InterruptReasonUserStop      = "user_stop"
)

// partialFlags 标记同一事件 ID 的正文/思考是否已经以增量形式推过。
type partialFlags struct {
	text    bool
	thought bool
}

// Converter 把 ADK 事件逐条转成官方 AG-UI 事件。
//
// 它是**纯转换**：不持有 Emitter，不投递任何东西，只产出 aguiev.Event。
// 调用方拿到结果交给 Emitter.Emit 即可（§5.4）。
//
// 它持有转换与收口所需的状态：threadID/runID/invocationID、是否已经发出
// RUN_STARTED、正文段与思考段的开合、待回答的 interrupt、用量。
// 错误事件仍由调用方构造并传入。
//
// Converter 不是并发安全的：同一轮的 Convert、终止事件和后续读取应由调用方
// 在同一条调用链上顺序进行。
type Converter struct {
	// 标识与 run 状态。
	threadID string
	// runID 是本轮 AG-UI run 的 ID：每次 Run 一个，恢复也是新 run。
	runID string
	// invocationID 是 ADK invocation ID：审批恢复时可能复用，只用于轮次归属。
	invocationID string
	// runStarted 表示 StartRun 已发出过 RUN_STARTED；一轮只能开始一次。
	runStarted bool

	// 缓冲与待回答队列。
	// pendingCompactions 缓存早于 RUN_STARTED 到达的压缩提示，等 StartRun 后补发。
	pendingCompactions []CompactionInfo
	// pending 是尚未被回答的 interrupt，按请求出现的顺序保存。
	pending      []types.Interrupt
	pendingIndex map[string]int

	// 用量与上下文。
	// replay 为 true 时只做事件转换：不累计用量、不估算上下文、不写终态
	// 上下文元数据。历史回放用它重建界面，统计结果已由持久化的 turn_usage
	// 侧袋事件提供。
	replay bool
	// usage：本轮对话轮次用量累计器（不含压缩摘要等旁路调用）。
	usage []aguiev.TokenUsage
	// tap：流式用量累加器，分片覆盖、TurnComplete 提交一次。
	tap usage.TurnTap
	// fill：当前上下文填充估算（最近实测输入 + 未测尾部估算）。
	fill usage.ContextFill
	// sideUsage：本轮旁路调用（压缩摘要）用量，不进入本轮页脚。
	sideUsage []usage.TurnUsage
	// lastBreakdown 是最近一次请求的三部分上下文估算，随终态事件交给界面。
	lastBreakdown *usage.ContextUsageBreakdown

	// 流式内容与消息开合状态。
	partialSeen map[string]partialFlags

	currentMessageID string // 当前打开的正文消息
	messageStarted   bool

	currentReasoningMessageID string
	reasoningMessageStarted   bool
}

// NewConverter 建转换器。
//
// threadID 是 AG-UI threadId = ADK sessionID。
func NewConverter(threadID string) *Converter {
	return &Converter{
		threadID:     threadID,
		pendingIndex: map[string]int{},
		partialSeen:  map[string]partialFlags{},
	}
}

// NewReplayConverter 建历史回放用的转换器：只把事件转成 AG-UI 事件，
// 不累计用量、不维护上下文估算，终态也不写上下文元数据。历史统计结果由
// 持久化的 turn_usage 侧袋事件提供，不在这里重算。
func NewReplayConverter(threadID string) *Converter {
	c := NewConverter(threadID)
	c.replay = true
	return c
}

// Convert 把一条 ADK 事件里的内容转成官方 AG-UI 事件。
//
// 只处理思考、正文、工具调用、工具结果与动作；开始、错误、中断、结束由调用方处理。
// 返回的事件序列就是这一条 ADK 事件的全部产物，顺序即投递顺序；
// 返回 nil 表示这条事件没有产出任何官方事件。
//
// 转换层不投递：调用方把结果交给 Emitter.Emit。
func (c *Converter) Convert(ev *session.Event) []aguiev.Event {
	if ev == nil {
		return nil
	}
	// 用量累计与最近一次请求的上下文数据统一由 ObserveContext 处理；
	// 压缩摘要事件只累计用量，不记录上下文快照，也不会产出正文事件。
	// 历史回放的转换器不做统计，只转换正文、工具与状态。
	if !c.replay {
		c.ObserveContext(ev)
	}
	if ev.Actions.Compaction != nil {
		return nil
	}

	var out []aguiev.Event

	if ev.Content != nil {
		for _, part := range ev.Content.Parts {
			if part == nil {
				continue
			}
			// 思考内容（Text 上的 Thought 标记）
			if part.Thought && part.Text != "" {
				out = append(out, c.handleThoughtPart(ev, part.Text)...)
				continue
			}

			// Handle text content
			if part.Text != "" {
				out = append(out, c.handleTextPart(ev, part.Text)...)
			}

			// Handle function calls (tool invocations)
			if part.FunctionCall != nil {
				out = append(out, c.handleFunctionCall(ev, part.FunctionCall)...)
			}

			// Handle function responses (tool results)
			if part.FunctionResponse != nil {
				// 工具确认暂停前会先落一条原工具的占位结果；它不代表工具真的
				// 执行完成，不能把它送成 TOOL_CALL_RESULT。
				if _, placeholder := ev.Actions.RequestedToolConfirmations[part.FunctionResponse.ID]; placeholder {
					continue
				}
				out = append(out, c.handleFunctionResponse(part.FunctionResponse)...)
			}
		}
	}
	out = c.handleFileDiff(ev.Actions.StateDelta, out)

	// Handle state changes
	if len(ev.Actions.StateDelta) > 0 {
		out = append(out, c.handleStateDelta(ev.Actions.StateDelta)...)
	}

	// Handle agent transfer
	if ev.Actions.TransferToAgent != "" {
		out = append(out, c.handleTransferToAgent(ev.Actions.TransferToAgent)...)
	}
	if ev.TurnComplete {
		// TurnComplete 只表示一次模型响应完成，封口后继续，**不产终态**。
		out = append(out, c.closeOpenMessages()...)
	}
	return out
}

// decodeFileDiff 从 StateDelta 的值解出结构化 diff。真实运行时值是
// *domain.FileDiff，历史回放里可能是 JSON 往返后的 map，两种都接受。
func decodeFileDiff(value any) *domain.FileDiff {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var diff domain.FileDiff
	if err := json.Unmarshal(raw, &diff); err != nil || diff.CallID == "" {
		return nil
	}
	return &diff
}

// handleFileDiff 把 StateDelta 旁路里的文件 diff 挂到同一事件已产出的
// ToolCallResultEvent 上。它不改普通状态增量：handleStateDelta 会跳过这个内部键。
func (c *Converter) handleFileDiff(delta map[string]any, out []aguiev.Event) []aguiev.Event {
	value, ok := delta[domain.FileDiffStateKey]
	if !ok {
		return out
	}
	fileDiff := decodeFileDiff(value)
	if fileDiff == nil {
		return out
	}
	for _, event := range out {
		result, ok := event.(*aguiev.ToolCallResultEvent)
		if !ok || result.ToolCallID != fileDiff.CallID {
			continue
		}
		if result.Metadata == nil {
			result.Metadata = types.Metadata{}
		}
		result.Metadata[domain.FileDiffMetadataKey] = fileDiff
	}
	return out
}

// SetRunID 设置本轮 AG-UI runId。每次 Run 应由调用方生成独立的 ID。
func (c *Converter) SetRunID(runID string) { c.runID = runID }

// addUsage 累计一条归一化后的对话轮次用量。
func (c *Converter) addUsage(u usage.TurnUsage) {
	c.usage = AddTurnUsage(c.usage, u)
}

// ObserveContext 是 Converter 记录 token 与上下文数据的唯一入口：累计一条
// ADK 事件的对话用量，并保留最近一次完整对话请求的输入 token 与三部分分项。
// 压缩摘要器的 PromptTokenCount 不是对话上下文，摘要用量记为旁路调用并重置
// 上下文估算；分片事件与完整响应带同一份总量，不参与上下文测量。
// 各环节的分工与完整数据流见 internal/usage 包文档。
func (c *Converter) ObserveContext(ev *session.Event) {
	if ev == nil {
		return
	}
	if ev.Actions.Compaction != nil {
		c.observeSideEvent(ev)
		return
	}
	c.tap.Observe(ev)
	if u, ok := c.tap.Commit(ev); ok {
		c.addUsage(u)
	}
	if ev.Partial {
		return
	}
	if ev.UsageMetadata != nil && ev.UsageMetadata.PromptTokenCount > 0 {
		c.fill.Measure(int64(ev.UsageMetadata.PromptTokenCount), usage.EstimateContentTokens(ev.Content))
		if bd, ok := ContextBreakdownFromCustomMetadata(ev.CustomMetadata); ok {
			c.lastBreakdown = &bd
		}
		return
	}
	c.fill.AddPendingTokens(usage.EstimateContentTokens(ev.Content))
}

// observeSideEvent 记录一条压缩摘要事件：用量记为旁路调用，不进入本轮
// 对话页脚；上下文估算从摘要内容重新开始，旧实测输入不再代表当前上下文。
func (c *Converter) observeSideEvent(ev *session.Event) {
	if u := usage.FromEvent(ev); !u.Empty() {
		if !ev.Timestamp.IsZero() {
			u.At = ev.Timestamp
		}
		c.sideUsage = append(c.sideUsage, u)
	}
	var summaryTokens int64
	if ev.Actions.Compaction != nil {
		summaryTokens = usage.EstimateContentTokens(ev.Actions.Compaction.CompactedContent)
	}
	c.fill.ResetBoundary(summaryTokens)
}

// ObserveCompaction 记录一条压缩摘要事件：累计它的用量，并在 RUN_STARTED 之后
// 返回 EventCompaction CUSTOM 事件；压缩早于本轮首个正常事件到达时先缓存，
// 等 StartRun 后由 FlushCompactions 补发，保证 CUSTOM 不早于 RUN_STARTED。
func (c *Converter) ObserveCompaction(ev *session.Event) aguiev.Event {
	if ev == nil || ev.Actions.Compaction == nil {
		return nil
	}
	c.ObserveContext(ev)
	info := CompactionInfo{}
	if !ev.Actions.Compaction.StartTimestamp.IsZero() {
		info.StartTimestamp = ev.Actions.Compaction.StartTimestamp.Format(time.RFC3339Nano)
	}
	if !ev.Actions.Compaction.EndTimestamp.IsZero() {
		info.EndTimestamp = ev.Actions.Compaction.EndTimestamp.Format(time.RFC3339Nano)
	}
	if !c.runStarted {
		c.pendingCompactions = append(c.pendingCompactions, info)
		return nil
	}
	return NewCompactionEvent(info)
}

// FlushCompactions 取出 RUN_STARTED 之前缓存的压缩提示事件并清空缓存。
func (c *Converter) FlushCompactions() []aguiev.Event {
	if len(c.pendingCompactions) == 0 {
		return nil
	}
	out := make([]aguiev.Event, 0, len(c.pendingCompactions))
	for _, info := range c.pendingCompactions {
		out = append(out, NewCompactionEvent(info))
	}
	c.pendingCompactions = nil
	return out
}

// SetContextBreakdown 记录最近一次模型请求的三部分上下文估算，随终态事件输出。
func (c *Converter) SetContextBreakdown(bd usage.ContextUsageBreakdown) {
	c.lastBreakdown = &bd
}

// StartRun 生成 RUN_STARTED；invocationID 写进 metadata。
// 一轮只能开始一次：已经开始时返回 nil。
func (c *Converter) StartRun(invocationID string) aguiev.Event {
	if c.runStarted {
		return nil
	}
	c.runStarted = true
	c.invocationID = invocationID
	ev := aguiev.NewRunStartedEvent(c.threadID, c.runID)
	if invocationID != "" {
		ev.BaseEvent.Metadata = types.Metadata{domain.InvocationIDMetadataKey: invocationID}
	}
	return ev
}

// RunStarted 报告本轮是否已经发出过 RUN_STARTED。
func (c *Converter) RunStarted() bool { return c.runStarted }

// InvocationID 返回 StartRun 收到的 ADK invocation ID。
func (c *Converter) InvocationID() string { return c.invocationID }

// closeOpenMessages 关闭仍打开的思考/正文消息。
func (c *Converter) closeOpenMessages() []aguiev.Event {
	result := c.closeReasoning()
	result = append(result, c.closeMessage()...)
	return result
}

func (c *Converter) closeReasoning() []aguiev.Event {
	if !c.reasoningMessageStarted {
		return nil
	}
	id := c.currentReasoningMessageID
	c.reasoningMessageStarted = false
	c.currentReasoningMessageID = ""
	return []aguiev.Event{
		aguiev.NewReasoningMessageEndEvent(id),
		aguiev.NewReasoningEndEvent(id),
	}
}

func (c *Converter) closeMessage() []aguiev.Event {
	if !c.messageStarted {
		return nil
	}
	id := c.currentMessageID
	c.messageStarted = false
	c.currentMessageID = ""
	return []aguiev.Event{aguiev.NewTextMessageEndEvent(id)}
}

// Finish 结束当前 run：仍有待回答的 interrupt 时以 interrupt outcome 结束，
// 否则以成功结束。尚未发出 RUN_STARTED 时不产出任何事件。
func (c *Converter) Finish() []aguiev.Event {
	if !c.runStarted {
		return nil
	}
	if len(c.pending) > 0 {
		return c.finishInterrupted()
	}
	return c.finishSuccess()
}

func (c *Converter) finishSuccess() []aguiev.Event {
	result := c.closeOpenMessages()
	result = append(result, c.withContextMeta(aguiev.NewRunFinishedEventWithOptions(c.threadID, c.runID,
		aguiev.WithSuccessOutcome(), aguiev.WithUsage(c.usage))))
	return result
}

// finishInterrupted 生成等待人工处理的终态。待处理的确认请求都来自
// adk_request_confirmation，客户端用 RUN_FINISHED 里的 interrupt 列表恢复。
func (c *Converter) finishInterrupted() []aguiev.Event {
	interrupts := c.PendingInterrupts()
	result := c.closeOpenMessages()
	result = append(result, c.withContextMeta(aguiev.NewRunFinishedEventWithOptions(c.threadID, c.runID,
		aguiev.WithInterruptOutcome(interrupts), aguiev.WithUsage(c.usage))))
	return result
}

// FinishRunStopped 生成用户主动停止的终态：关闭仍打开的消息，并以 interrupt
// outcome（reason=user_stop）结束本轮。用户停止不是 RUN_ERROR。
func (c *Converter) FinishRunStopped() []aguiev.Event {
	if !c.runStarted {
		return nil
	}
	result := c.closeOpenMessages()
	result = append(result, c.withContextMeta(aguiev.NewRunFinishedEventWithOptions(c.threadID, c.runID,
		aguiev.WithInterruptOutcome([]types.Interrupt{{
			ID:      c.runID,
			Reason:  InterruptReasonUserStop,
			Message: "用户停止了这一轮",
		}}), aguiev.WithUsage(c.usage))))
	return result
}

// ErrorRun generates the RUN_ERROR event(s). message is the user-visible text;
// code is the stable error code carried into the event. The caller owns both.
func (c *Converter) ErrorRun(message, code string) []aguiev.Event {
	return c.ErrorRunWithDetails(message, code, domain.RunErrorDetails{})
}

// ErrorRunWithDetails 与 ErrorRun 相同，并把护栏类错误的进度（上限与已用量）
// 写进事件元数据，供界面渲染结构化详情。
func (c *Converter) ErrorRunWithDetails(message, code string, details domain.RunErrorDetails) []aguiev.Event {
	if message == "" {
		message = code
	}
	if message == "" {
		return nil
	}

	result := c.closeOpenMessages()
	opts := []aguiev.RunErrorOption{
		aguiev.WithRunID(c.runID),
		aguiev.WithErrorUsage(c.usage),
	}
	if code != "" {
		opts = append(opts, aguiev.WithErrorCode(code))
	}
	ev := c.withContextMeta(aguiev.NewRunErrorEvent(message, opts...))
	if base := ev.GetBaseEvent(); base != nil {
		if details.Limit > 0 || details.Used > 0 {
			if base.Metadata == nil {
				base.Metadata = types.Metadata{}
			}
			if details.Limit > 0 {
				base.Metadata[domain.RunErrorLimitMetadataKey] = details.Limit
			}
			if details.Used > 0 {
				base.Metadata[domain.RunErrorUsedMetadataKey] = details.Used
			}
		}
	}
	result = append(result, ev)
	return result
}

// withContextMeta 把当前上下文占用（最近实测输入 + 未测尾部估算）与最近一次
// 请求的三部分估算放进终态事件元数据，供界面显示上下文占用；没有数据时保持
// 元数据不变。
func (c *Converter) withContextMeta(ev aguiev.Event) aguiev.Event {
	if c.replay {
		return ev
	}
	used, estimated := c.fill.Used()
	if c.lastBreakdown == nil && used <= 0 {
		return ev
	}
	base := ev.GetBaseEvent()
	if base == nil {
		return ev
	}
	if base.Metadata == nil {
		base.Metadata = types.Metadata{}
	}
	if c.lastBreakdown != nil {
		base.Metadata[domain.ContextBreakdownMetadataKey] = *c.lastBreakdown
	}
	if used > 0 {
		base.Metadata[domain.ContextUsedMetadataKey] = used
	}
	if estimated {
		base.Metadata[domain.ContextEstimatedMetadataKey] = true
	}
	return ev
}

// RunID 返回本轮的 runID。
func (c *Converter) RunID() string { return c.runID }

// ThreadID 返回本轮的 threadID。
func (c *Converter) ThreadID() string { return c.threadID }

// ContextState 返回当前上下文占用与估算标记，以及最近一次请求的三部分分项；
// 与终态事件元数据同源。Runner 在一轮收口时把它写成 turn_usage 侧袋事件，
// 历史回放据此直接还原每轮结果。
func (c *Converter) ContextState() (used int64, estimated bool, bd *usage.ContextUsageBreakdown) {
	used, estimated = c.fill.Used()
	if c.lastBreakdown != nil {
		v := *c.lastBreakdown
		bd = &v
	}
	return used, estimated, bd
}

// Usage 返回本轮对话轮次已累计的用量快照（不含旁路调用）。
func (c *Converter) Usage() []aguiev.TokenUsage {
	if len(c.usage) == 0 {
		return nil
	}
	out := make([]aguiev.TokenUsage, len(c.usage))
	copy(out, c.usage)
	return out
}

// SideUsage 返回本轮旁路调用（压缩摘要）的用量快照。
func (c *Converter) SideUsage() []usage.TurnUsage {
	if len(c.sideUsage) == 0 {
		return nil
	}
	out := make([]usage.TurnUsage, len(c.sideUsage))
	copy(out, c.sideUsage)
	return out
}

// IsMessageStarted returns whether a message is currently being streamed
func (c *Converter) IsMessageStarted() bool { return c.messageStarted }

// handleThoughtPart 产思考事件。同一条思考消息在关闭前持续追加流式内容。
func (c *Converter) handleThoughtPart(ev *session.Event, text string) []aguiev.Event {
	// 完整响应里的思考内容已由 partial 推过：不重复产，也不新开思考段。
	if !ev.Partial && c.partialSeen[ev.ID].thought {
		return nil
	}
	var out []aguiev.Event
	if !c.reasoningMessageStarted {
		c.currentReasoningMessageID = reasoningMessageID(ev.ID)
		c.reasoningMessageStarted = true
		out = append(out, aguiev.NewReasoningStartEvent(c.currentReasoningMessageID))
		out = append(out, aguiev.NewReasoningMessageStartEvent(c.currentReasoningMessageID, "assistant"))
	}
	out = append(out, aguiev.NewReasoningMessageContentEvent(c.currentReasoningMessageID, text))
	if ev.Partial {
		c.markPartial(ev.ID, false, true)
	}
	return out
}

// handleTextPart 产正文事件。正文前先封思考段，同一事件 ID 的多个文本部件落在同一条正文里。
func (c *Converter) handleTextPart(ev *session.Event, text string) []aguiev.Event {
	// 完整响应的正文已由 partial 推过：不重复产。
	if !ev.Partial && c.partialSeen[ev.ID].text {
		return nil
	}
	// 正文前先封思考段。
	out := c.closeReasoning()
	want := messageID(ev.ID)
	if c.messageStarted && c.currentMessageID != want {
		out = append(out, c.closeMessage()...)
	}
	if !c.messageStarted {
		c.currentMessageID = want
		role := "assistant"
		if ev.Author == "user" {
			role = "user"
		}
		c.messageStarted = true
		out = append(out, aguiev.NewTextMessageStartEvent(want, aguiev.WithRole(role)))
	}
	out = append(out, aguiev.NewTextMessageContentEvent(want, text))
	if ev.Partial {
		c.markPartial(ev.ID, true, false)
	}
	return out
}

// handleFunctionCall 产工具调用事件。参数一次性给全量，只在完整响应里产出。
func (c *Converter) handleFunctionCall(ev *session.Event, call *genai.FunctionCall) []aguiev.Event {
	// 带 PartialArgs 的分片不产出工具事件：参数还在流式到达，
	// 拼不出合法 JSON，界面也不展示中间态。
	if ev.Partial || len(call.PartialArgs) > 0 {
		return nil
	}
	// adk_request_confirmation 是 ADK 的确认包装，不是真正的工具调用：
	// 它不能让界面多出一张工具卡，而是记录成待恢复的 interrupt。
	if call.Name == toolconfirmation.FunctionCallName {
		c.collectConfirmation(call)
		return nil
	}
	// 工具卡前先封思考段与正文段。
	out := c.closeOpenMessages()
	callID := call.ID
	out = append(out, aguiev.NewToolCallStartEvent(callID, call.Name))
	if len(call.Args) > 0 {
		raw, err := json.Marshal(call.Args)
		if err == nil {
			out = append(out, aguiev.NewToolCallArgsEvent(callID, string(raw)))
		}
	}
	out = append(out, aguiev.NewToolCallEndEvent(callID))
	return out
}

// handleFunctionResponse 产工具结果事件。
func (c *Converter) handleFunctionResponse(resp *genai.FunctionResponse) []aguiev.Event {
	if resp.Name == toolconfirmation.FunctionCallName {
		c.removePending(resp.ID)
		return nil
	}
	if resp.ID == "" {
		return nil
	}
	raw, err := json.Marshal(resp.Response)
	if err != nil {
		// JSON 序列化失败也要发出 TOOL_CALL_RESULT，否则前端的工具卡会
		// 永远处于运行中。降级为可读文本，并保留错误原因给界面显示。
		raw, _ = json.Marshal(map[string]any{
			"error":  "工具结果无法序列化：" + err.Error(),
			"result": fmt.Sprint(resp.Response),
		})
	}
	content := string(raw)
	return []aguiev.Event{aguiev.NewToolCallResultEvent(toolResultMessageID(resp.ID), resp.ID, content)}
}

// collectConfirmation 把 adk_request_confirmation 包装记录成 AG-UI interrupt。
func (c *Converter) collectConfirmation(call *genai.FunctionCall) {
	intr := types.Interrupt{
		ID:     call.ID,
		Reason: InterruptReasonToolCall,
	}
	tc := toolConfirmationFromArgs(call.Args)
	intr.Message = tc.Hint
	if intr.Message == "" {
		intr.Message = "该操作需要你的确认"
	}
	metadata := types.Metadata{
		"adkFunctionCallName": call.Name,
	}
	if original, err := toolconfirmation.OriginalCallFrom(call); err == nil && original != nil {
		intr.ToolCallID = original.ID
		metadata["toolName"] = original.Name
		metadata["toolCallId"] = original.ID
		if intr.ID == "" {
			intr.ID = original.ID
		}
	}
	if tc.Payload != nil {
		metadata["payload"] = tc.Payload
	}
	intr.Metadata = metadata
	if idx, ok := c.pendingIndex[intr.ID]; ok {
		c.pending[idx] = intr
		return
	}
	c.pendingIndex[intr.ID] = len(c.pending)
	c.pending = append(c.pending, intr)
}

// toolConfirmationFromArgs 解出确认参数。进程内事件里它可能是结构体值，
// 经 JSON 往返后则是 map，两种都接受。
func toolConfirmationFromArgs(args map[string]any) toolconfirmation.ToolConfirmation {
	value, ok := args["toolConfirmation"]
	if !ok || value == nil {
		return toolconfirmation.ToolConfirmation{}
	}
	switch v := value.(type) {
	case toolconfirmation.ToolConfirmation:
		return v
	case *toolconfirmation.ToolConfirmation:
		if v != nil {
			return *v
		}
		return toolconfirmation.ToolConfirmation{}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return toolconfirmation.ToolConfirmation{}
	}
	var tc toolconfirmation.ToolConfirmation
	if err := json.Unmarshal(raw, &tc); err != nil {
		return toolconfirmation.ToolConfirmation{}
	}
	return tc
}

// PendingInterrupts 返回当前尚未被回答的 interrupt 副本，按请求顺序排列。
func (c *Converter) PendingInterrupts() []types.Interrupt {
	if len(c.pending) == 0 {
		return nil
	}
	out := make([]types.Interrupt, len(c.pending))
	copy(out, c.pending)
	return out
}

// AcknowledgeResume 用恢复消息里的 FunctionResponse 清掉已解决的 interrupt。
// 历史重建不会把用户恢复消息转换给界面，但仍需要用它们判断审批是否还悬着。
func (c *Converter) AcknowledgeResume(ev *session.Event) {
	if ev == nil || ev.Content == nil {
		return
	}
	for _, part := range ev.Content.Parts {
		if part == nil || part.FunctionResponse == nil {
			continue
		}
		c.removePending(part.FunctionResponse.ID)
	}
}

func (c *Converter) removePending(id string) {
	if id == "" {
		return
	}
	idx, ok := c.pendingIndex[id]
	if !ok {
		return
	}
	c.pending = append(c.pending[:idx], c.pending[idx+1:]...)
	delete(c.pendingIndex, id)
	for i := idx; i < len(c.pending); i++ {
		c.pendingIndex[c.pending[i].ID] = i
	}
}

// handleStateDelta 把状态增量转成 JSON Patch 事件。
func (c *Converter) handleStateDelta(delta map[string]any) []aguiev.Event {
	keys := make([]string, 0, len(delta))
	for key := range delta {
		if key == domain.FileDiffStateKey {
			continue // 内部 UI 旁路键由 handleFileDiff 处理，不作为普通状态下发
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	ops := make([]aguiev.JSONPatchOperation, 0, len(keys))
	for _, key := range keys {
		// RFC 6901：~ 先转义成 ~0，再把 / 转义成 ~1。
		path := "/" + strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
		if delta[key] == nil {
			// ADK 的 StateDelta 用 nil 表示删除该键；JSON Patch 对应 remove。
			ops = append(ops, aguiev.JSONPatchOperation{Op: "remove", Path: path})
			continue
		}
		ops = append(ops, aguiev.JSONPatchOperation{
			Op:    "replace",
			Path:  path,
			Value: delta[key],
		})
	}
	return []aguiev.Event{aguiev.NewStateDeltaEvent(ops)}
}

// handleTransferToAgent 转子 agent 切换事件。
func (c *Converter) handleTransferToAgent(agentName string) []aguiev.Event {
	// 子 agent 切换：事件照转，界面不展示、不分组。
	return []aguiev.Event{
		NewAgentTransferEvent(agentName),
		aguiev.NewStepStartedEvent(agentName),
		aguiev.NewStepFinishedEvent(agentName),
	}
}

// markPartial 记下这个事件 ID 已经以增量形式推过正文/思考。
func (c *Converter) markPartial(eventID string, text, thought bool) {
	if eventID == "" {
		return
	}
	flags := c.partialSeen[eventID]
	flags.text = flags.text || text
	flags.thought = flags.thought || thought
	c.partialSeen[eventID] = flags
}
