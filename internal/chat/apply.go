package chat

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"

	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/usage"
)

func toolKey(id string) string { return strings.TrimPrefix(id, "tool-") }

func lastStep(t *Turn) *StepState {
	steps := t.Steps.Peek()
	if len(steps) == 0 {
		return nil
	}
	return steps[len(steps)-1]
}

func appendStep(t *Turn, rt *turnRuntime, step *StepState) {
	steps := append(slices.Clone(t.Steps.Peek()), step)
	t.Steps.Set(steps)
	if rt != nil {
		rt.addStep(step)
	}
}

func appendActivity(rt *turnRuntime, step *StepState, act *ActivityState) {
	acts := append(slices.Clone(step.Activities.Peek()), act)
	step.Activities.Set(acts)
	if rt != nil {
		rt.addActivity(step, act)
	}
}

// groupStep 复用相邻同类步骤（思考/工具），否则新建。
func groupStep(t *Turn, rt *turnRuntime, kind StepKind, id, title string) *StepState {
	if last := lastStep(t); last != nil && last.Kind == kind {
		return last
	}
	step := NewStep(id, kind, title)
	appendStep(t, rt, step)
	return step
}

func flushText(t *Turn, rt *turnRuntime) {
	text := t.Final.Peek()
	if text == "" {
		rt.textMessageID = ""
		return
	}
	step := NewStep(messageStepID(rt.textMessageID), StepMessage, "")
	step.Message.Set(text)
	appendStep(t, rt, step)
	t.Final.Set("")
	rt.textMessageID = ""
}

// messageStepID 把 AG-UI MessageID 转成 Step ID。AG-UI 的 MessageID 通常
// 已经带有 "msg-" 前缀，不能再重复添加。
func messageStepID(messageID string) string {
	if messageID == "" {
		return "msg-" + newTurnID()
	}
	if strings.HasPrefix(messageID, "msg-") {
		return messageID
	}
	return "msg-" + messageID
}

// thinkActivity 为一条推理消息找到或新建活动。相邻推理共用一个 StepThink。
func thinkActivity(t *Turn, rt *turnRuntime, msgID string) *ActivityState {
	if msgID == "" {
		msgID = newTurnID()
	}
	id := "think-act-" + msgID
	if act := rt.actByID[id]; act != nil {
		return act
	}
	step := groupStep(t, rt, StepThink, "think-"+msgID, "思考")
	act := NewActivity(id, "Think")
	act.Name = "深度思考"
	appendActivity(rt, step, act)
	return act
}

func toolActivity(t *Turn, rt *turnRuntime, callID, name string) *ActivityState {
	key := toolKey(callID)
	if key == "" {
		key = newTurnID()
	}
	if act := rt.actByID[key]; act != nil {
		if name != "" {
			act.Action = name
			act.Name = toolDisplayName(name)
		}
		return act
	}
	if name == "" {
		name = key
	}
	step := groupStep(t, rt, StepTools, "tools-"+key, "执行过程")
	act := NewActivity(key, name)
	act.Name = toolDisplayName(name)
	act.Status.Set(ActivityRunning)
	appendActivity(rt, step, act)
	return act
}

func addTurnFile(t *Turn, id string) {
	if t == nil || t.FileIDs == nil || id == "" {
		return
	}
	for _, existing := range t.FileIDs.Peek() {
		if existing == id {
			return
		}
	}
	ids := append(slices.Clone(t.FileIDs.Peek()), id)
	t.FileIDs.Set(ids)
}

func addActivityFile(act *ActivityState, id string) {
	if act == nil || act.FileIDs == nil || id == "" {
		return
	}
	for _, existing := range act.FileIDs.Peek() {
		if existing == id {
			return
		}
	}
	ids := append(slices.Clone(act.FileIDs.Peek()), id)
	act.FileIDs.Set(ids)
}

func toolResultFailed(raw string) bool {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return false
	}
	value, ok := m["error"]
	if !ok || value == nil {
		return false
	}
	return fmt.Sprint(value) != ""
}

func terminalStatus(s TurnStatus) bool {
	return s == TurnCompleted || s == TurnFailed || s == TurnCancelled
}

func closeThinkActivities(t *Turn) {
	for _, step := range t.Steps.Peek() {
		if step.Kind != StepThink {
			continue
		}
		for _, act := range step.Activities.Peek() {
			if act.Status.Peek() == ActivityRunning {
				act.Status.Set(ActivityCompleted)
			}
		}
	}
}

func failRunningActivities(t *Turn) {
	for _, step := range t.Steps.Peek() {
		for _, act := range step.Activities.Peek() {
			if act.Status.Peek() == ActivityRunning {
				act.Status.Set(ActivityFailed)
			}
		}
	}
}

// failTurn 把一轮运行错误收口：保留已产生的部分正文，失败正在进行的活动，
// 写入错误信息并置为失败。调用后该轮不再接受后续事件。
func failTurn(t *Turn, rt *turnRuntime, message, code string, details agentagui.RunErrorDetails) {
	flushText(t, rt)
	failRunningActivities(t)
	if message == "" && code == "" {
		message = "这一轮出错了"
	}
	t.Error.Set(TurnError{Message: message, Code: code, Limit: details.Limit, Used: details.Used})
	t.finish(TurnFailed)
}

// applyApprovalInterrupts 按协议的 reason 路由出工具审批：tool_call 变成审批活动，
// 并记录本轮仍需用户回答的 interrupt ID。Turn 是否等待由 RUN_FINISHED 的 outcome
// 决定；reason 只决定中断走哪种交互，不参与状态迁移。
func applyApprovalInterrupts(t *Turn, rt *turnRuntime, interrupts []types.Interrupt) {
	if t == nil || rt == nil {
		return
	}
	ids := make([]string, 0, len(interrupts))
	for _, intr := range interrupts {
		if intr.ID == "" {
			continue
		}
		if intr.Reason != agentagui.InterruptReasonToolCall {
			continue
		}
		if act := rt.actByID[intr.ID]; act != nil {
			act.ToolCallID = intr.ToolCallID
			if scopes := approvalScopesFromMetadata(intr.Metadata); len(scopes) > 0 {
				act.ApprovalScopes = scopes
			}
			act.ApprovalConstraints = approvalConstraintsFromMetadata(intr.Metadata)
			if diff, note := approvalFileDiff(intr.Metadata); diff != nil {
				act.FileDiff.Set(diff)
				if strings.TrimSpace(note) != "" {
					act.Detail.Set(strings.TrimSpace(note))
				}
			}
			if act.Decision != nil && act.Decision.Peek() == ApprovalPending {
				ids = append(ids, intr.ID)
			}
			continue
		}
		toolName, _ := intr.Metadata["toolName"].(string)
		act := NewActivity(intr.ID, toolName)
		act.ToolCallID = intr.ToolCallID
		act.ApprovalScopes = approvalScopesFromMetadata(intr.Metadata)
		act.ApprovalConstraints = approvalConstraintsFromMetadata(intr.Metadata)
		if toolName != "" {
			act.Name = toolDisplayName(toolName)
		} else {
			act.Name = "人工审批"
		}
		act.Detail.Set(intr.Message)
		if diff, note := approvalFileDiff(intr.Metadata); diff != nil {
			act.FileDiff.Set(diff)
			if strings.TrimSpace(note) != "" {
				act.Detail.Set(strings.TrimSpace(note))
			}
		}
		// 所有确认都由同一轮的最后一次 interrupt outcome 带来时，合并进同一个
		// “需要审批”步骤。
		step := groupStep(t, rt, StepApproval, "approval-"+intr.ID, "需要审批")
		appendActivity(rt, step, act)
		ids = append(ids, intr.ID)
	}
	t.PendingInterrupts.Set(ids)
}

// applyTurnEvent 把一条 AG-UI 事件折叠进当前 Turn/StepState/ActivityState
// 模型。终态事件里的 usage 合并进 Turn.Usage，上下文元数据解析为
// Turn.ContextUsed / Turn.ContextEstimated；完整数据流见 internal/usage 包文档。
func applyTurnEvent(t *Turn, rt *turnRuntime, ev aguiev.Event) {
	if t == nil || rt == nil || ev == nil {
		return
	}
	// 用量必须在终态判断之前收：用户停止时 Stop() 已先把 Turn 标成
	// TurnCancelled，随后迟到的 RUN_FINISHED 仍带着停止前已经消耗的 token。
	// 审批恢复复用同一个 Turn，新 run 的用量只覆盖恢复后的部分，所以这里
	// 是累加而不是覆盖（历史重建按 invocation 汇总所有 run，口径与之一致）。
	switch e := ev.(type) {
	case *aguiev.RunFinishedEvent:
		if e.Usage != nil {
			t.Usage.Set(agentagui.MergeUsage(t.Usage.Peek(), e.Usage))
		}
		t.ContextUsed, t.ContextEstimated = terminalContextUsage(e)
	case *aguiev.RunErrorEvent:
		if e.Usage != nil {
			t.Usage.Set(agentagui.MergeUsage(t.Usage.Peek(), e.Usage))
		}
		t.ContextUsed, t.ContextEstimated = terminalContextUsage(e)
	}
	if terminalStatus(t.Status.Peek()) {
		return
	}
	switch e := ev.(type) {
	case *aguiev.RunStartedEvent:
		t.Status.Set(TurnRunning)
	case *aguiev.TextMessageStartEvent:
		if e.Role != nil && *e.Role == "user" {
			return
		}
		if rt.textMessageID != "" && rt.textMessageID != e.MessageID {
			flushText(t, rt)
		}
		rt.textMessageID = e.MessageID
	case *aguiev.TextMessageContentEvent:
		if rt.textMessageID != "" && rt.textMessageID != e.MessageID {
			flushText(t, rt)
		}
		if rt.textMessageID == "" {
			rt.textMessageID = e.MessageID
		}
		t.Final.Update(func(v string) string { return v + e.Delta })
	case *aguiev.ReasoningMessageStartEvent:
		flushText(t, rt)
		thinkActivity(t, rt, e.MessageID)
	case *aguiev.ReasoningMessageContentEvent:
		flushText(t, rt)
		act := thinkActivity(t, rt, e.MessageID)
		act.Detail.Update(func(v string) string { return v + e.Delta })
	case *aguiev.ReasoningMessageEndEvent:
		if act := rt.actByID["think-act-"+e.MessageID]; act != nil {
			act.Status.Set(ActivityCompleted)
		}
	case *aguiev.ReasoningEndEvent:
		if act := rt.actByID["think-act-"+e.MessageID]; act != nil {
			act.Status.Set(ActivityCompleted)
		}
	case *aguiev.ToolCallStartEvent:
		flushText(t, rt)
		toolActivity(t, rt, e.ToolCallID, e.ToolCallName)
	case *aguiev.ToolCallArgsEvent:
		// 参数按 DELTA 发来，先原样拼起来；展开详情时再格式化。
		if act := rt.actByID[toolKey(e.ToolCallID)]; act != nil {
			act.Args.Update(func(v string) string { return v + e.Delta })
		}
	case *aguiev.ToolCallResultEvent:
		// 结果缺少对应的调用时，也先把活动建出来，避免结果丢掉。
		key := toolKey(e.ToolCallID)
		act := rt.actByID[key]
		if act == nil {
			act = toolActivity(t, rt, key, key)
		}
		name := act.Action
		if name == "" {
			name = key
		}
		act.Result.Set(e.Content)
		if diff := toolResultFileDiff(e.Metadata); diff != nil {
			act.FileDiff.Set(diff)
		}
		if isPhotoToolName(name) {
			act.Photos.Set(photoHitsFromResult([]byte(e.Content)))
		}
		// 工具结果只给出 agent_session_files 的文件 ID。
		if ref, ok := toolResultFileRef(e.Content); ok {
			addActivityFile(act, ref.ID)
			addTurnFile(t, ref.ID)
		}
		if toolResultFailed(e.Content) {
			act.Status.Set(ActivityFailed)
		} else {
			act.Status.Set(ActivityCompleted)
		}
	case *aguiev.RunFinishedEvent:
		closeThinkActivities(t)
		if e.Outcome == nil || e.Outcome.Type == aguiev.RunFinishedOutcomeTypeSuccess {
			t.finish(TurnCompleted)
			return
		}
		if e.Outcome.Type == aguiev.RunFinishedOutcomeTypeInterrupt {
			// 用户停止由 Stop() 直接把 Turn 置为 TurnCancelled 并取消 ctx，
			// 这里只处理运行暂停等待外部输入/审批的情况。Turn 状态只看 outcome
			// 类型；每个 Interrupt.Reason 由 applyApprovalInterrupts 分派交互。
			applyApprovalInterrupts(t, rt, e.Outcome.Interrupts)
			t.Status.Set(TurnWaitingApproval)
			return
		}
		t.finish(TurnCompleted)
	case *aguiev.RunErrorEvent:
		code := ""
		if e.Code != nil {
			code = *e.Code
		}
		failTurn(t, rt, e.Message, code, terminalErrorDetails(ev))
	}
}

// terminalErrorDetails 从 RUN_ERROR 元数据里取护栏错误的上限与已用量。
func terminalErrorDetails(ev aguiev.Event) agentagui.RunErrorDetails {
	base := ev.GetBaseEvent()
	if base == nil || base.Metadata == nil {
		return agentagui.RunErrorDetails{}
	}
	return agentagui.RunErrorDetails{
		Limit: metadataInt(base.Metadata[agentagui.RunErrorLimitMetadataKey]),
		Used:  metadataInt(base.Metadata[agentagui.RunErrorUsedMetadataKey]),
	}
}

// metadataInt 读取元数据里的整数值；经 JSON 往返后可能是 float64。
func metadataInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case float32:
		return int(n)
	default:
		return 0
	}
}

// terminalContextUsage 从终态事件元数据里取当前上下文占用与估算标记；
// 没有占用数据时返回 0，界面不显示上下文徽标。
func terminalContextUsage(ev aguiev.Event) (int64, bool) {
	base := ev.GetBaseEvent()
	if base == nil || base.Metadata == nil {
		return 0, false
	}
	used, ok := base.Metadata[agentagui.ContextUsedMetadataKey].(int64)
	if !ok || used <= 0 {
		return 0, false
	}
	estimated, _ := base.Metadata[agentagui.ContextEstimatedMetadataKey].(bool)
	return used, estimated
}

// terminalContextBreakdown 从终态事件元数据里取最近一次请求的三部分估算。
func terminalContextBreakdown(ev aguiev.Event) *usage.ContextUsageBreakdown {
	base := ev.GetBaseEvent()
	if base == nil {
		return nil
	}
	bd, ok := agentagui.ContextBreakdownFromTerminalMetadata(base.Metadata)
	if !ok {
		return nil
	}
	return &bd
}

// photoHitsFromResult 从工具返回的原始 JSON 里解出照片命中。
//
// 工具结果有三种形状：直接数组、包在 result 里的数组、包在 output 里的数组。
func photoHitsFromResult(raw []byte) []domain.PhotoHit {
	if len(raw) == 0 {
		return nil
	}
	var wrapped struct {
		Result []domain.PhotoHit `json:"result"`
		Output []domain.PhotoHit `json:"output"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		if items := cleanPhotoHits(wrapped.Result); len(items) > 0 {
			return items
		}
		if items := cleanPhotoHits(wrapped.Output); len(items) > 0 {
			return items
		}
	}
	var direct []domain.PhotoHit
	if err := json.Unmarshal(raw, &direct); err == nil {
		return cleanPhotoHits(direct)
	}
	return nil
}

// cleanPhotoHits 丢掉空条目。
func cleanPhotoHits(items []domain.PhotoHit) []domain.PhotoHit {
	out := make([]domain.PhotoHit, 0, len(items))
	for _, item := range items {
		if item.ID == 0 && item.OriginPath == "" && item.Caption == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}
