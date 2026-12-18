package chat

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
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
	step := groupStep(t, rt, StepThink, "think-"+msgID, "思考过程")
	act := NewActivity(id, "Think")
	act.ActionName = "深度思考"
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
			act.ActionName = toolDisplayName(name)
		}
		return act
	}
	if name == "" {
		name = key
	}
	step := groupStep(t, rt, StepTools, "tools-"+key, "执行过程")
	act := NewActivity(key, name)
	act.ActionName = toolDisplayName(name)
	act.Status.Set(ActivityRunning)
	appendActivity(rt, step, act)
	return act
}

// toolResultFailed 从工具结果 JSON 里判断是否失败（顶层 error 非空）。
func addActivityArtifact(act *ActivityState, id string) {
	if act == nil || id == "" {
		return
	}
	for _, existing := range act.ArtifactIDs {
		if existing == id {
			return
		}
	}
	act.ArtifactIDs = append(act.ArtifactIDs, id)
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

func artifactID(name string, version int64) string {
	return fmt.Sprintf("%s@%d", name, version)
}

func addArtifact(s *Session, t *Turn, name string, version int64) {
	if name == "" {
		return
	}
	id := artifactID(name, version)

	// 本轮已经出现更高版本的同一生成物时，忽略迟到的旧版本。
	for _, existingID := range t.ArtifactIDs {
		if oldVersion, ok := artifactIDVersion(existingID, name); ok && oldVersion > version {
			return
		}
	}

	// 本轮只引用同名生成物的最新版本；旧版本仍留在 Session.Artifacts 中，
	// 供其他轮次或历史快照使用。
	ids := make([]string, 0, len(t.ArtifactIDs)+1)
	found := false
	for _, existingID := range t.ArtifactIDs {
		if existingID == id {
			found = true
			ids = append(ids, existingID)
			continue
		}
		if oldVersion, ok := artifactIDVersion(existingID, name); ok && oldVersion < version {
			continue
		}
		ids = append(ids, existingID)
	}
	if !found {
		ids = append(ids, id)
	}
	t.ArtifactIDs = ids

	existing := false
	for _, a := range s.Artifacts.Peek() {
		if a.ID == id {
			existing = true
			break
		}
	}
	if !existing {
		a := NewArtifact(id, ArtifactUnknown, name, "")
		a.Version = version
		a.Status.Set(ArtifactComplete)
		s.Artifacts.Set(append(slices.Clone(s.Artifacts.Peek()), a))
		return
	}
	s.Artifacts.Set(slices.Clone(s.Artifacts.Peek()))
}

// artifactIDVersion 从 "name@version" 里取出指定生成物的版本。
func artifactIDVersion(id, name string) (int64, bool) {
	prefix := name + "@"
	if !strings.HasPrefix(id, prefix) {
		return 0, false
	}
	version, err := strconv.ParseInt(strings.TrimPrefix(id, prefix), 10, 64)
	if err != nil {
		return 0, false
	}
	return version, true
}

func applyArtifactCustom(s *Session, t *Turn, e *events.CustomEvent) {
	if e.Name != "artifact_delta" {
		return
	}
	raw, err := json.Marshal(e.Value)
	if err != nil {
		return
	}
	var entries []struct {
		ArtifactName    string `json:"artifactName"`
		ArtifactVersion int64  `json:"artifactVersion"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return
	}
	for _, entry := range entries {
		if entry.ArtifactName == "" {
			continue
		}
		addArtifact(s, t, entry.ArtifactName, entry.ArtifactVersion)
	}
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
func failTurn(t *Turn, rt *turnRuntime, message, code string) {
	flushText(t, rt)
	failRunningActivities(t)
	if message == "" && code == "" {
		message = "这一轮出错了"
	}
	t.Error.Set(TurnError{Message: message, Code: code})
	t.Status.Set(TurnFailed)
}

// applyTurnEvent 把一条 AG-UI 事件折叠进新的 Session/Turn/StepState/ActivityState 模型。
// s 只用于把 artifact_delta 登记到会话级 Artifacts；不持有任何界面依赖。
func applyTurnEvent(s *Session, t *Turn, rt *turnRuntime, ev events.Event) {
	if s == nil || t == nil || rt == nil || ev == nil {
		return
	}
	if terminalStatus(t.Status.Peek()) {
		return
	}
	switch e := ev.(type) {
	case *events.RunStartedEvent:
		t.Status.Set(TurnRunning)
	case *events.TextMessageStartEvent:
		if e.Role != nil && *e.Role == "user" {
			return
		}
		if rt.textMessageID != "" && rt.textMessageID != e.MessageID {
			flushText(t, rt)
		}
		rt.textMessageID = e.MessageID
	case *events.TextMessageContentEvent:
		if rt.textMessageID != "" && rt.textMessageID != e.MessageID {
			flushText(t, rt)
		}
		if rt.textMessageID == "" {
			rt.textMessageID = e.MessageID
		}
		t.Final.Update(func(v string) string { return v + e.Delta })
	case *events.ReasoningMessageStartEvent:
		flushText(t, rt)
		thinkActivity(t, rt, e.MessageID)
	case *events.ReasoningMessageContentEvent:
		flushText(t, rt)
		act := thinkActivity(t, rt, e.MessageID)
		act.Detail.Update(func(v string) string { return v + e.Delta })
	case *events.ReasoningMessageEndEvent:
		if act := rt.actByID["think-act-"+e.MessageID]; act != nil {
			act.Status.Set(ActivityCompleted)
		}
	case *events.ReasoningEndEvent:
		if act := rt.actByID["think-act-"+e.MessageID]; act != nil {
			act.Status.Set(ActivityCompleted)
		}
	case *events.ToolCallStartEvent:
		flushText(t, rt)
		toolActivity(t, rt, e.ToolCallID, e.ToolCallName)
	case *events.ToolCallResultEvent:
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
		act.Detail.Set(summarizeToolResult(name, e.Content))
		if id, ok := toolResultArtifactID(e.Content); ok {
			addActivityArtifact(act, id)
		}
		if toolResultFailed(e.Content) {
			act.Status.Set(ActivityFailed)
		} else {
			act.Status.Set(ActivityCompleted)
		}
	case *events.CustomEvent:
		applyArtifactCustom(s, t, e)
	case *events.RunFinishedEvent:
		if e.Usage != nil {
			t.Usage.Set(e.Usage)
		}
		closeThinkActivities(t)
		if e.Outcome == nil || e.Outcome.Type == events.RunFinishedOutcomeTypeSuccess {
			t.Status.Set(TurnCompleted)
			return
		}
		if e.Outcome.Type == events.RunFinishedOutcomeTypeInterrupt {
			// 用户停止由 Stop() 直接把 Turn 置为 TurnCancelled 并取消 ctx，
			// 这里只处理运行暂停等待外部输入/审批的情况。Interrupt.Reason
			// 是自由字符串，不用来驱动状态机。
			t.Status.Set(TurnWaitingApproval)
			return
		}
		t.Status.Set(TurnCompleted)
	case *events.RunErrorEvent:
		if e.Usage != nil {
			t.Usage.Set(e.Usage)
		}
		code := ""
		if e.Code != nil {
			code = *e.Code
		}
		failTurn(t, rt, e.Message, code)
	}
}
