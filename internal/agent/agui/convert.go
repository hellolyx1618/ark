package agui

import (
	"encoding/json"
	"sort"
	"sync"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// ArtifactDeltaEntry 是生成物增量事件里的一项：只带确定的 name 与 version。
//
// 生成物的路径、MIME、体积会随文件被删、改名、重新生成而变化，
// 不能塞进事件参与实时/重放的一致性比较，界面按需另行补全。
type ArtifactDeltaEntry struct {
	Name    string `json:"name"`
	Version int64  `json:"version"`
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
type Converter struct {
	threadID string
	// runID 是本轮的 runID：取首条 ADK 事件带的 invocationID；零事件轮次为空。
	runID string

	hasAssistantText bool // 是否产出过**助手**可见正文
	// usage：本轮用量累计器。
	usage       []events.TokenUsage
	partialSeen map[string]partialFlags

	mu               sync.Mutex
	currentMessageID string // 当前打开的正文消息
	messageStarted   bool

	currentReasoningMessageID string
	reasoningMessageStarted   bool

	// 二期扩展点（一期只定义字段，不启用）：
	pendingToolCallIDs   map[string]bool
	answeredInterruptIDs map[string]bool
}

// NewConverter 建转换器。
//
// threadID 是 AG-UI threadId = ADK sessionID。
func NewConverter(threadID string) *Converter {
	return &Converter{
		threadID:    threadID,
		partialSeen: map[string]partialFlags{},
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

// SetRunID 设置本轮 runID（取首条 ADK 事件的 invocationID）。
func (c *Converter) SetRunID(runID string) { c.runID = runID }

// AddUsage 累计一条 ADK 事件的用量。
func (c *Converter) AddUsage(ev *session.Event) {
	c.usage = AddUsage(c.usage, ev)
}

// StartRun generates the RUN_STARTED event
func (c *Converter) StartRun() events.Event {
	return events.NewRunStartedEvent(c.threadID, c.runID)
}

// closeOpenMessagesLocked 关闭仍打开的思考/正文消息。调用方必须持有 c.mu。
func (c *Converter) closeOpenMessagesLocked() []events.Event {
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
	c.mu.Lock()
	defer c.mu.Unlock()

	result := c.closeOpenMessagesLocked()
	result = append(result, events.NewRunFinishedEventWithOptions(c.threadID, c.runID,
		events.WithSuccessOutcome(), events.WithUsage(c.usage)))
	return result
}

// FinishRunStopped 生成用户主动停止的终态：关闭仍打开的消息，并以 interrupt
// outcome（reason=user_stop）结束本轮。用户停止不是 RUN_ERROR。
func (c *Converter) FinishRunStopped() []events.Event {
	c.mu.Lock()
	defer c.mu.Unlock()

	result := c.closeOpenMessagesLocked()
	result = append(result, events.NewRunFinishedEventWithOptions(c.threadID, c.runID,
		events.WithInterruptOutcome([]types.Interrupt{{
			ID:      "ark_stop_" + c.runID,
			Reason:  "user_stop",
			Message: "用户停止了这一轮",
		}})))
	return result
}

// ErrorRun generates the RUN_ERROR event(s)
func (c *Converter) ErrorRun(err error) []events.Event {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err == nil {
		return nil
	}

	result := c.closeOpenMessagesLocked()
	result = append(result, events.NewRunErrorEvent(err.Error(), events.WithRunID(c.runID),
		events.WithErrorUsage(c.usage)))
	return result
}

// HasAssistantText 报告本轮是否已产出过助手可见正文。
// user 文本与思考内容都不计入。
func (c *Converter) HasAssistantText() bool { return c.hasAssistantText }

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
func (c *Converter) IsMessageStarted() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.messageStarted
}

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
	if ev.Author != "user" {
		// 只有助手可见正文才算「有正文」：user 文本也产 TEXT_MESSAGE_CONTENT，
		// 但那是用户气泡，不能计入助手正文。
		c.hasAssistantText = true
	}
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
	callID := toolCallMessageID(call.ID)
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
	if resp.ID == "" {
		return nil
	}
	raw, err := json.Marshal(resp.Response)
	if err != nil {
		return nil
	}
	content := string(raw)
	if content == "" {
		// 空结果填占位：Validate() 要求 content 非空。
		content = "(empty)"
	}
	return []events.Event{events.NewToolCallResultEvent(toolResultMessageID(resp.ID), resp.ID, content)}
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
		entries = append(entries, ArtifactDeltaEntry{Name: name, Version: delta[name]})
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
