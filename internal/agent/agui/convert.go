package agui

import (
	"encoding/json"
	"sort"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"
)

// InvocationIDMetadataKey 是 RUN_STARTED 元数据里携带 ADK invocation ID 的键。
// AG-UI 的 runId 标识一次 run，ADK 的 invocation ID 则可能跨审批暂停/恢复复用，
// 两者不是同一个东西：界面用这个值归并逻辑轮次，用 runId 标识当前这一轮流。
const InvocationIDMetadataKey = "invocationId"

// AG-UI 的 Interrupt.Reason 是协议定义的分类路由，核心值见官方 Interrupts 文档。
// 它不是状态机本身：Turn 是否进入等待由 RUN_FINISHED 的 outcome 决定，reason
// 只用来分派这一项中断该走哪种交互（工具审批、表单输入等）。
const (
	InterruptReasonToolCall      = "tool_call"
	InterruptReasonInputRequired = "input_required"
	InterruptReasonUserStop      = "user_stop"
)

// ArtifactDeltaEntry 是生成物增量事件里的一项：只带确定的 artifactName 与 artifactVersion。
//
// 生成物的路径、MIME、体积会随文件被删、改名、重新生成而变化，
// 不能塞进事件参与实时/重放的一致性比较，界面按需另行补全。
type ArtifactDeltaEntry struct {
	ArtifactName    string `json:"artifactName"`
	ArtifactVersion int64  `json:"artifactVersion"`
}

// partialFlags 标记同一事件 ID 的正文/思考是否已经以增量形式推过。
type partialFlags struct {
	text    bool
	thought bool
}

// Converter 把 ADK 事件逐条转成官方 AG-UI 事件。
//
// 它是**纯转换**：不持有 Emitter，不投递任何东西，只产出 events.Event。
// 调用方拿到结果交给 Emitter.Emit 即可（§5.4）。
//
// 它只持有转换所需的状态：threadID/runID、正文段与思考段的开合、用量。
// 一轮的开始、错误、结束属于调用方的生命周期，不在 Converter 里记录。
//
// Converter 不是并发安全的：同一轮的 Convert、终止事件和后续读取应由调用方
// 在同一条调用链上顺序进行。
type Converter struct {
	threadID string
	// runID 是本轮 AG-UI run 的 ID：每次 Run 一个，恢复也是新 run。
	runID string
	// invocationID 是 ADK invocation ID：审批恢复时可能复用，只用于轮次归属。
	invocationID string

	// pending 是尚未被回答的 interrupt，按请求出现的顺序保存。
	pending      []types.Interrupt
	pendingIndex map[string]int

	// usage：本轮用量累计器。
	usage       []events.TokenUsage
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

// Convert 把一条 ADK 事件里的内容转成官方 AG-UI 事件。
//
// 只处理思考、正文、工具调用、工具结果与动作；开始、错误、中断、结束由调用方处理。
// 返回的事件序列就是这一条 ADK 事件的全部产物，顺序即投递顺序；
// 返回 nil 表示这条事件没有产出任何官方事件。
//
// 转换层不投递：调用方把结果交给 Emitter.Emit。
func (c *Converter) Convert(ev *session.Event) []events.Event {
	if ev == nil {
		return nil
	}

	// 用量累计：错误事件也可能带用量，那部分 token 已经花掉了。
	c.AddUsage(ev)

	var out []events.Event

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
	// Handle state changes
	if len(ev.Actions.StateDelta) > 0 {
		out = append(out, c.handleStateDelta(ev.Actions.StateDelta)...)
	}

	// Handle artifact changes
	if len(ev.Actions.ArtifactDelta) > 0 {
		out = append(out, c.handleArtifactDelta(ev.Actions.ArtifactDelta)...)
	}

	// Handle agent transfer
	if ev.Actions.TransferToAgent != "" {
		out = append(out, c.handleTransferToAgent(ev.Actions.TransferToAgent)...)
	}
	if ev.TurnComplete {
		// TurnComplete 只表示一次模型响应完成，封口后继续，**不产终态**。
		if c.reasoningMessageStarted {
			id := c.currentReasoningMessageID
			c.reasoningMessageStarted = false
			c.currentReasoningMessageID = ""
			out = append(out,
				events.NewReasoningMessageEndEvent(id),
				events.NewReasoningEndEvent(id),
			)
		}
		if c.messageStarted {
			id := c.currentMessageID
			c.messageStarted = false
			c.currentMessageID = ""
			out = append(out, events.NewTextMessageEndEvent(id))
		}
	}
	return out
}

// SetRunID 设置本轮 AG-UI runId。每次 Run 应由调用方生成独立的 ID。
func (c *Converter) SetRunID(runID string) { c.runID = runID }

// SetInvocationID 设置本轮 ADK invocation ID，写到 RUN_STARTED 的元数据里。
func (c *Converter) SetInvocationID(invocationID string) { c.invocationID = invocationID }

// AddUsage 累计一条 ADK 事件的用量。
func (c *Converter) AddUsage(ev *session.Event) {
	c.usage = AddUsage(c.usage, ev)
}

// StartRun generates the RUN_STARTED event
func (c *Converter) StartRun() events.Event {
	ev := events.NewRunStartedEvent(c.threadID, c.runID)
	if c.invocationID != "" {
		ev.BaseEvent.Metadata = types.Metadata{InvocationIDMetadataKey: c.invocationID}
	}
	return ev
}

// closeOpenMessages 关闭仍打开的思考/正文消息。
func (c *Converter) closeOpenMessages() []events.Event {
	var result []events.Event
	if c.reasoningMessageStarted {
		id := c.currentReasoningMessageID
		c.reasoningMessageStarted = false
		c.currentReasoningMessageID = ""
		result = append(result,
			events.NewReasoningMessageEndEvent(id),
			events.NewReasoningEndEvent(id),
		)
	}
	if c.messageStarted {
		id := c.currentMessageID
		c.messageStarted = false
		c.currentMessageID = ""
		result = append(result, events.NewTextMessageEndEvent(id))
	}
	return result
}

// FinishRun generates the RUN_FINISHED event(s)
func (c *Converter) FinishRun() []events.Event {
	result := c.closeOpenMessages()
	result = append(result, events.NewRunFinishedEventWithOptions(c.threadID, c.runID,
		events.WithSuccessOutcome(), events.WithUsage(c.usage)))
	return result
}

// FinishRunInterrupted 生成等待人工处理的终态。待处理的确认请求都来自
// adk_request_confirmation，客户端用 RUN_FINISHED 里的 interrupt 列表恢复。
func (c *Converter) FinishRunInterrupted() []events.Event {
	interrupts := c.PendingInterrupts()
	if len(interrupts) == 0 {
		return c.FinishRun()
	}
	result := c.closeOpenMessages()
	result = append(result, events.NewRunFinishedEventWithOptions(c.threadID, c.runID,
		events.WithInterruptOutcome(interrupts), events.WithUsage(c.usage)))
	return result
}

// FinishRunStopped 生成用户主动停止的终态：关闭仍打开的消息，并以 interrupt
// outcome（reason=user_stop）结束本轮。用户停止不是 RUN_ERROR。
func (c *Converter) FinishRunStopped() []events.Event {
	result := c.closeOpenMessages()
	result = append(result, events.NewRunFinishedEventWithOptions(c.threadID, c.runID,
		events.WithInterruptOutcome([]types.Interrupt{{
			ID:      "ark_stop_" + c.runID,
			Reason:  InterruptReasonUserStop,
			Message: "用户停止了这一轮",
		}})))
	return result
}

// ErrorRun generates the RUN_ERROR event(s)
func (c *Converter) ErrorRun(err error) []events.Event {
	if err == nil {
		return nil
	}

	result := c.closeOpenMessages()
	result = append(result, events.NewRunErrorEvent(err.Error(), events.WithRunID(c.runID),
		events.WithErrorUsage(c.usage)))
	return result
}

// RunID 返回本轮的 runID。
func (c *Converter) RunID() string { return c.runID }

// ThreadID 返回本轮的 threadID。
func (c *Converter) ThreadID() string { return c.threadID }

// Usage 返回本轮已累计的用量快照。
func (c *Converter) Usage() []events.TokenUsage {
	if len(c.usage) == 0 {
		return nil
	}
	out := make([]events.TokenUsage, len(c.usage))
	copy(out, c.usage)
	return out
}

// IsMessageStarted returns whether a message is currently being streamed
func (c *Converter) IsMessageStarted() bool { return c.messageStarted }

// handleThoughtPart 产思考事件。同一条思考消息在关闭前持续追加流式内容。
func (c *Converter) handleThoughtPart(ev *session.Event, text string) []events.Event {
	// 完整响应里的思考内容已由 partial 推过：不重复产，也不新开思考段。
	if !ev.Partial && c.partialSeen[ev.ID].thought {
		return nil
	}
	var out []events.Event
	if !c.reasoningMessageStarted {
		c.currentReasoningMessageID = reasoningMessageID(ev.ID)
		c.reasoningMessageStarted = true
		out = append(out, events.NewReasoningStartEvent(c.currentReasoningMessageID))
		out = append(out, events.NewReasoningMessageStartEvent(c.currentReasoningMessageID, "assistant"))
	}
	out = append(out, events.NewReasoningMessageContentEvent(c.currentReasoningMessageID, text))
	if ev.Partial {
		c.markPartial(ev.ID, false, true)
	}
	return out
}

// handleTextPart 产正文事件。正文前先封思考段，同一事件 ID 的多个文本部件落在同一条正文里。
func (c *Converter) handleTextPart(ev *session.Event, text string) []events.Event {
	// 完整响应的正文已由 partial 推过：不重复产。
	if !ev.Partial && c.partialSeen[ev.ID].text {
		return nil
	}
	var out []events.Event
	// 正文前先封思考段。
	if c.reasoningMessageStarted {
		id := c.currentReasoningMessageID
		c.reasoningMessageStarted = false
		c.currentReasoningMessageID = ""
		out = append(out,
			events.NewReasoningMessageEndEvent(id),
			events.NewReasoningEndEvent(id),
		)
	}
	want := messageID(ev.ID)
	if c.messageStarted && c.currentMessageID != want {
		id := c.currentMessageID
		c.messageStarted = false
		c.currentMessageID = ""
		out = append(out, events.NewTextMessageEndEvent(id))
	}
	if !c.messageStarted {
		c.currentMessageID = want
		role := "assistant"
		if ev.Author == "user" {
			role = "user"
		}
		c.messageStarted = true
		out = append(out, events.NewTextMessageStartEvent(want, events.WithRole(role)))
	}
	out = append(out, events.NewTextMessageContentEvent(want, text))
	if ev.Partial {
		c.markPartial(ev.ID, true, false)
	}
	return out
}

// handleFunctionCall 产工具调用事件。参数一次性给全量，只在完整响应里产出。
func (c *Converter) handleFunctionCall(ev *session.Event, call *genai.FunctionCall) []events.Event {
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
	var out []events.Event
	// 工具卡前先封思考段与正文段。
	if c.reasoningMessageStarted {
		id := c.currentReasoningMessageID
		c.reasoningMessageStarted = false
		c.currentReasoningMessageID = ""
		out = append(out,
			events.NewReasoningMessageEndEvent(id),
			events.NewReasoningEndEvent(id),
		)
	}
	if c.messageStarted {
		id := c.currentMessageID
		c.messageStarted = false
		c.currentMessageID = ""
		out = append(out, events.NewTextMessageEndEvent(id))
	}
	callID := call.ID
	out = append(out, events.NewToolCallStartEvent(callID, call.Name))
	if len(call.Args) > 0 {
		raw, err := json.Marshal(call.Args)
		if err == nil {
			out = append(out, events.NewToolCallArgsEvent(callID, string(raw)))
		}
	}
	out = append(out, events.NewToolCallEndEvent(callID))
	return out
}

// handleFunctionResponse 产工具结果事件。
func (c *Converter) handleFunctionResponse(resp *genai.FunctionResponse) []events.Event {
	if resp.Name == toolconfirmation.FunctionCallName {
		c.removePending(resp.ID)
		return nil
	}
	if resp.ID == "" {
		return nil
	}
	raw, err := json.Marshal(resp.Response)
	if err != nil {
		return nil
	}
	content := string(raw)
	return []events.Event{events.NewToolCallResultEvent(toolResultMessageID(resp.ID), resp.ID, content)}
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
func (c *Converter) handleStateDelta(delta map[string]any) []events.Event {
	keys := make([]string, 0, len(delta))
	for key := range delta {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ops := make([]events.JSONPatchOperation, 0, len(keys))
	for _, key := range keys {
		ops = append(ops, events.JSONPatchOperation{
			Op:    "replace",
			Path:  "/" + key,
			Value: delta[key],
		})
	}
	return []events.Event{events.NewStateDeltaEvent(ops)}
}

// handleArtifactDelta 把生成物增量转成自定义事件。
func (c *Converter) handleArtifactDelta(delta map[string]int64) []events.Event {
	names := make([]string, 0, len(delta))
	for name := range delta {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]ArtifactDeltaEntry, 0, len(names))
	for _, name := range names {
		entries = append(entries, ArtifactDeltaEntry{ArtifactName: name, ArtifactVersion: delta[name]})
	}
	return []events.Event{events.NewCustomEvent("artifact_delta", events.WithValue(entries))}
}

// handleTransferToAgent 转子 agent 切换事件。
func (c *Converter) handleTransferToAgent(agentName string) []events.Event {
	// 子 agent 切换：事件照转，界面不展示、不分组。
	return []events.Event{
		events.NewCustomEvent("agent_transfer",
			events.WithValue(map[string]string{"agent": agentName})),
		events.NewStepStartedEvent(agentName),
		events.NewStepFinishedEvent(agentName),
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
