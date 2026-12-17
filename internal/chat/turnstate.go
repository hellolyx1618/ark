package chat

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
)

// 这里是**协议归约层**：一轮助手内容的纯 Go 状态机。
//
// 它只由官方 AG-UI 事件驱动，不持有 MyGo 信号，也不依赖界面。
// 查找都走索引而不是扫描：byMessage 按 (Kind, MessageID) 找正文/思考段，
// byTool 按 toolCallID 找工具卡，byPart 按段 ID 找到段（生成物去重用）。
// turnview.go 负责把这里的结果写进对应的 ui.Signal。
type turnState struct {
	parts     []turnPart
	byMessage map[messageKey]int
	byTool    map[string]toolRef
	byPart    map[string]int
}

// messageKey 是正文/思考段的查找键：两种段都是按 MessageID 追加，但类型不同。
type messageKey struct {
	kind PartKind
	id   string
}

// toolRef 是工具卡在 parts 里的位置。
type toolRef struct {
	part int
	card int
}

// turnPart 是一段内容的纯数据形态，不持有任何 UI 信号。
type turnPart struct {
	id        string
	kind      PartKind
	text      string
	tools     []ToolCard
	artifacts []Artifact
	err       ErrMsg
}

// turnChange 记录一次归约中已有段的变化：视图层只同步这些下标的信号，
// 新追加的段由归约前后 len(parts) 的差集得出。
type turnChange struct {
	touched map[int]bool
}

func (ch *turnChange) touch(idx int) {
	if ch == nil || idx < 0 {
		return
	}
	if ch.touched == nil {
		ch.touched = make(map[int]bool)
	}
	ch.touched[idx] = true
}

func newTurnState() *turnState {
	return &turnState{
		byMessage: make(map[messageKey]int),
		byTool:    make(map[string]toolRef),
		byPart:    make(map[string]int),
	}
}

// apply 归约一条官方 AG-UI 事件。
//
// 不做序列校验——校验属于转换器的责任（§5.9），运行时信任上游。
func (st *turnState) apply(ev events.Event) turnChange {
	var ch turnChange
	if st == nil || ev == nil {
		return ch
	}
	switch e := ev.(type) {
	case *events.TextMessageStartEvent:
		st.applyTextStart(e)
	case *events.TextMessageContentEvent:
		st.applyTextContent(e, &ch)
	case *events.ReasoningMessageStartEvent:
		st.applyReasoningStart(e)
	case *events.ReasoningMessageContentEvent:
		st.applyReasoningContent(e, &ch)
	case *events.ToolCallStartEvent:
		st.applyToolCallStart(e, &ch)
	case *events.ToolCallArgsEvent:
		st.applyToolCallArgs(e, &ch)
	case *events.ToolCallEndEvent:
		st.applyToolCallEnd(e, &ch)
	case *events.ToolCallResultEvent:
		st.applyToolCallResult(e, &ch)
	case *events.CustomEvent:
		st.applyCustom(e)
	case *events.RunFinishedEvent:
		st.applyRunFinished(e, &ch)
	case *events.RunErrorEvent:
		st.applyRunError(e, &ch)
	}
	return ch
}

func (st *turnState) appendPart(p turnPart) int {
	idx := len(st.parts)
	st.parts = append(st.parts, p)
	st.byPart[p.id] = idx
	return idx
}

// applyTextStart 开一段正文。role=="user" 的消息丢弃：Ark 的提问是本地渲染的（§6.7）。
func (st *turnState) applyTextStart(e *events.TextMessageStartEvent) {
	if e.Role != nil && *e.Role == "user" {
		return
	}
	key := messageKey{kind: PartText, id: e.MessageID}
	if _, ok := st.byMessage[key]; ok {
		return
	}
	idx := st.appendPart(turnPart{id: e.MessageID, kind: PartText})
	st.byMessage[key] = idx
}

// applyTextContent 往正文段追加增量。
//
// 实时流由 START 先建段；历史恢复只有完整事件，可能直接产出 CONTENT，
// 此时按 MessageID 建出对应段再追加。
func (st *turnState) applyTextContent(e *events.TextMessageContentEvent, ch *turnChange) {
	key := messageKey{kind: PartText, id: e.MessageID}
	idx, ok := st.byMessage[key]
	if !ok {
		idx = st.appendPart(turnPart{id: e.MessageID, kind: PartText})
		st.byMessage[key] = idx
	}
	st.parts[idx].text += e.Delta
	ch.touch(idx)
}

// applyReasoningStart 开一段思考。同一 messageID 复用同一个段。
func (st *turnState) applyReasoningStart(e *events.ReasoningMessageStartEvent) {
	key := messageKey{kind: PartReasoning, id: e.MessageID}
	if _, ok := st.byMessage[key]; ok {
		return
	}
	idx := st.appendPart(turnPart{id: e.MessageID, kind: PartReasoning})
	st.byMessage[key] = idx
}

// applyReasoningContent 往思考段追加增量。
func (st *turnState) applyReasoningContent(e *events.ReasoningMessageContentEvent, ch *turnChange) {
	key := messageKey{kind: PartReasoning, id: e.MessageID}
	idx, ok := st.byMessage[key]
	if !ok {
		idx = st.appendPart(turnPart{id: e.MessageID, kind: PartReasoning})
		st.byMessage[key] = idx
	}
	st.parts[idx].text += e.Delta
	ch.touch(idx)
}

// applyToolCall 建一张工具卡。已有同 ID 的卡就不重复建。
//
// 实时流由 TOOL_CALL_START 调用，此时还没有参数；历史恢复直接传入完整参数，
// 不经过 START/ARGS/END 事件。相邻工具卡合并进同一个工具段。
func (st *turnState) applyToolCall(id, name string, args map[string]any, startedAt time.Time) int {
	if _, ok := st.byTool[id]; ok {
		return -1
	}
	card := NewToolCard(id, name)
	card.StartedAt = startedAt
	if len(args) > 0 {
		card.FillArgsMap(args)
	}
	if n := len(st.parts); n > 0 && st.parts[n-1].kind == PartTools {
		idx := n - 1
		st.parts[idx].tools = append(st.parts[idx].tools, *card)
		st.byTool[id] = toolRef{part: idx, card: len(st.parts[idx].tools) - 1}
		return idx
	}
	idx := st.appendPart(turnPart{
		id:    "tools-" + id,
		kind:  PartTools,
		tools: []ToolCard{*card},
	})
	st.byTool[id] = toolRef{part: idx, card: 0}
	return idx
}

// applyToolCallStart 由 TOOL_CALL_START 建一张工具卡。
func (st *turnState) applyToolCallStart(e *events.ToolCallStartEvent, ch *turnChange) {
	idx := st.applyToolCall(e.ToolCallID, e.ToolCallName, nil, eventTime(e))
	ch.touch(idx)
}

// applyToolCallArgs 暂存参数全文。转换器只发一条全量 JSON（§5.5），这里不解析。
func (st *turnState) applyToolCallArgs(e *events.ToolCallArgsEvent, ch *turnChange) {
	ref, ok := st.byTool[e.ToolCallID]
	if !ok {
		return
	}
	st.parts[ref.part].tools[ref.card].argsRaw = e.Delta
	ch.touch(ref.part)
}

// applyToolCallEnd 收尾：把暂存的参数 JSON 解析成 map 交给 ToolCard 填摘要。
func (st *turnState) applyToolCallEnd(e *events.ToolCallEndEvent, ch *turnChange) {
	ref, ok := st.byTool[e.ToolCallID]
	if !ok {
		return
	}
	finalizeToolArgs(&st.parts[ref.part].tools[ref.card])
	ch.touch(ref.part)
}

// applyToolResult 回填工具卡结果摘要、状态、证据与耗时。
func (st *turnState) applyToolResult(id, content string, at time.Time) bool {
	ref, ok := st.byTool[id]
	if !ok {
		return false
	}
	c := &st.parts[ref.part].tools[ref.card]
	finalizeToolArgs(c)
	c.FillResult(content)
	if errorText([]byte(content)) != "" {
		c.Status = "error"
	} else {
		c.Status = "ok"
	}
	if !c.StartedAt.IsZero() && !at.IsZero() && at.After(c.StartedAt) {
		c.Duration = at.Sub(c.StartedAt)
	}
	return true
}

// applyToolCallResult 从 TOOL_CALL_RESULT 事件回填工具卡。
func (st *turnState) applyToolCallResult(e *events.ToolCallResultEvent, ch *turnChange) {
	if st.applyToolResult(e.ToolCallID, e.Content, eventTime(e)) {
		if ref, ok := st.byTool[e.ToolCallID]; ok {
			ch.touch(ref.part)
		}
	}
}

// finalizeToolArgs 把暂存的参数 JSON 解析成 map 交给 ToolCard 填摘要。
func finalizeToolArgs(c *ToolCard) {
	raw := c.argsRaw
	c.argsRaw = ""
	if raw == "" {
		return
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err == nil {
		c.FillArgsMap(args)
		return
	}
	// 解析失败：回退为原始字符串，不让参数整段消失。
	c.ArgsText = briefText(raw, 120)
	c.refreshLine()
}

// applyCustom 处理 CUSTOM 事件。一期只有 artifact_delta 建段。
func (st *turnState) applyCustom(e *events.CustomEvent) {
	if e.Name != "artifact_delta" {
		// agent_transfer / escalation 不建段（§11.4）。
		return
	}
	id := artifactPartID(e)
	if _, ok := st.byPart[id]; ok {
		return
	}
	st.appendPart(turnPart{
		id:        id,
		kind:      PartArtifacts,
		artifacts: artifactPlaceholders(e.Value),
	})
}

// applyRunFinished 收口本轮：把没跑完的工具卡收成终态，并按中断原因建提示段。
func (st *turnState) applyRunFinished(e *events.RunFinishedEvent, ch *turnChange) {
	interrupts := outcomeInterrupts(e)
	reason := ""
	if len(interrupts) > 0 {
		reason = interrupts[0].Reason
	}
	switch reason {
	case "user_stop":
		st.closeToolCards("interrupted", ch)
		st.appendErrMsg("errmsg-stop-"+e.RunID(), "user_stop",
			interruptText(interrupts, "用户停止了这一轮"))
	case "incomplete":
		st.closeToolCards("interrupted", ch)
		st.appendErrMsg("errmsg-incomplete-"+e.RunID(), "incomplete",
			interruptText(interrupts, "未完成/已中断"))
	case "":
		// 正常结束：还在 running 的卡没有结果，收成 interrupted。
		st.closeToolCards("interrupted", ch)
	default:
		// HITL 中断：卡留成 pending，等用户回答（二期启用）。
		st.closeToolCards("pending", ch)
	}
}

// applyRunError 收口本轮：工具卡标错，并建一段错误提示。
func (st *turnState) applyRunError(e *events.RunErrorEvent, ch *turnChange) {
	st.closeToolCards("error", ch)
	code := ""
	if e.Code != nil {
		code = *e.Code
	}
	msg := e.Message
	if msg == "" {
		msg = code
	}
	if msg == "" {
		msg = "这一轮出错了"
	}
	st.appendErrMsg("errmsg-error-"+e.RunID(), code, msg)
}

func (st *turnState) appendErrMsg(id, code, msg string) {
	st.appendPart(turnPart{
		id:   id,
		kind: PartErrMsg,
		err:  ErrMsg{ErrCode: code, ErrMsg: msg},
	})
}

// closeToolCards 把所有还在 running/pending 的工具卡收成指定状态。
func (st *turnState) closeToolCards(status string, ch *turnChange) {
	for i := range st.parts {
		if st.parts[i].kind != PartTools {
			continue
		}
		cards := st.parts[i].tools
		changed := false
		for j := range cards {
			if cards[j].Status == "running" || cards[j].Status == "pending" {
				finalizeToolArgs(&cards[j])
				cards[j].Status = status
				changed = true
			}
		}
		if changed {
			st.parts[i].tools = cards
			ch.touch(i)
		}
	}
}

// artifactPlaceholders 把 artifact_delta 的载荷解成生成物占位项。
//
// 载荷是 agui.ArtifactDeltaEntry 的数组；解不出来就返回空，不建占位。
func artifactPlaceholders(value any) []Artifact {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var entries []struct {
		Name    string `json:"name"`
		Version int64  `json:"version"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}
	out := make([]Artifact, 0, len(entries))
	seen := make(map[string]bool)
	for _, entry := range entries {
		if entry.Name == "" {
			continue
		}
		key := fmt.Sprintf("%s\x00%d", entry.Name, entry.Version)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Artifact{FileName: entry.Name, Version: entry.Version})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FileName != out[j].FileName {
			return out[i].FileName < out[j].FileName
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// artifactPartID 派生生成物段的 ID。
//
// AG-UI 事件本身没有 ID 字段，BaseEvent.ID() 由事件类型与时间戳拼成；
// Ark 的时间戳是确定性的（§5.2），所以实时流与历史重放得到同一个 ID。
func artifactPartID(e *events.CustomEvent) string {
	base := e.GetBaseEvent()
	if base != nil && base.TimestampMs != nil {
		return "artifact-delta-" + base.ID()
	}
	return "artifact-delta-" + e.RunID()
}

// outcomeInterrupts 取终态里的中断列表。
func outcomeInterrupts(e *events.RunFinishedEvent) []types.Interrupt {
	if e.Outcome == nil {
		return nil
	}
	return e.Outcome.Interrupts
}

// interruptText 取中断文案，缺省用 fallback。
func interruptText(interrupts []types.Interrupt, fallback string) string {
	if len(interrupts) > 0 && interrupts[0].Message != "" {
		return interrupts[0].Message
	}
	return fallback
}

// eventTime 取事件时间戳。折叠层不用 time.Now()：时间必须来自事件，
// 否则实时流与历史重放的 StartedAt/Duration 无法逐字段相等（§6.4.1）。
func eventTime(ev events.Event) time.Time {
	if ev == nil {
		return time.Time{}
	}
	ts := ev.Timestamp()
	if ts == nil {
		return time.Time{}
	}
	return time.UnixMilli(*ts)
}
