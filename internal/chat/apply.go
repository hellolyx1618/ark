package chat

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

// turnFold 是折叠一轮事件时的运行期索引；只存在于内存中，不属于 Model。
type turnFold struct {
	textMessageID string
	thinkActs     map[string]*ActivityState // 推理消息 ID → 活动
	tools         map[string]*ActivityState // toolCallID → 工具活动
}

func newTurnFold() *turnFold {
	return &turnFold{
		thinkActs: make(map[string]*ActivityState),
		tools:     make(map[string]*ActivityState),
	}
}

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

func flushText(t *Turn, rt *turnRuntime, f *turnFold) {
	text := t.Final.Peek()
	if text == "" {
		f.textMessageID = ""
		return
	}
	msgID := f.textMessageID
	if msgID == "" {
		msgID = newTurnID()
	}
	step := NewStep("msg-"+msgID, StepMessage, "")
	step.Message.Set(text)
	appendStep(t, rt, step)
	t.Final.Set("")
	f.textMessageID = ""
}

// thinkActivity 为一条推理消息找到或新建活动。相邻推理共用一个 StepThink。
func thinkActivity(t *Turn, rt *turnRuntime, f *turnFold, msgID string) *ActivityState {
	if msgID == "" {
		msgID = newTurnID()
	}
	if act := f.thinkActs[msgID]; act != nil {
		return act
	}
	step := groupStep(t, rt, StepThink, "think-"+msgID, "思考过程")
	act := NewActivity("think-act-"+msgID, "Think")
	appendActivity(rt, step, act)
	f.thinkActs[msgID] = act
	return act
}

func toolActivity(t *Turn, rt *turnRuntime, f *turnFold, callID, name string) *ActivityState {
	key := toolKey(callID)
	if key == "" {
		key = newTurnID()
	}
	if act := f.tools[key]; act != nil {
		return act
	}
	if name == "" {
		name = key
	}
	step := groupStep(t, rt, StepTools, "tools-"+key, "执行过程")
	act := NewActivity(key, name)
	act.Status.Set(ActivityRunning)
	appendActivity(rt, step, act)
	f.tools[key] = act
	return act
}

// toolResultFailed 从工具结果 JSON 里判断是否失败（顶层 error 非空）。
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

func addArtifact(s *Session, t *Turn, name string, version int64) {
	if name == "" {
		return
	}
	id := fmt.Sprintf("%s@%d", name, version)
	existing := false
	for _, a := range s.Artifacts.Peek() {
		if a.ID == id {
			existing = true
			break
		}
	}
	if !existing {
		a := NewArtifact(id, ArtifactFile, name, "")
		a.Status.Set(ArtifactComplete)
		s.Artifacts.Set(append(slices.Clone(s.Artifacts.Peek()), a))
	}
	for _, existingID := range t.ArtifactIDs {
		if existingID == id {
			// 即使生成物早已存在，也唤醒一次签名，让该轮重新筛选自己的 ArtifactIDs。
			s.Artifacts.Set(slices.Clone(s.Artifacts.Peek()))
			return
		}
	}
	t.ArtifactIDs = append(t.ArtifactIDs, id)
	s.Artifacts.Set(slices.Clone(s.Artifacts.Peek()))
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
		Name    string `json:"name"`
		Version int64  `json:"version"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Name == "" {
			continue
		}
		addArtifact(s, t, entry.Name, entry.Version)
	}
}

func appendNotice(t *Turn, rt *turnRuntime, title, message string) {
	step := NewStep("notice-"+newTurnID(), StepMessage, title)
	step.Message.Set(message)
	appendStep(t, rt, step)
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

// applyTurnEvent 把一条 AG-UI 事件折叠进新的 Session/Turn/StepState/ActivityState 模型。
// s 只用于把 artifact_delta 登记到会话级 Artifacts；不持有任何界面依赖。
func applyTurnEvent(s *Session, t *Turn, rt *turnRuntime, f *turnFold, ev events.Event) {
	if s == nil || t == nil || f == nil || ev == nil {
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
		if f.textMessageID != "" && f.textMessageID != e.MessageID {
			flushText(t, rt, f)
		}
		f.textMessageID = e.MessageID
	case *events.TextMessageContentEvent:
		if f.textMessageID != "" && f.textMessageID != e.MessageID {
			flushText(t, rt, f)
		}
		if f.textMessageID == "" {
			f.textMessageID = e.MessageID
		}
		t.Final.Update(func(v string) string { return v + e.Delta })
	case *events.ReasoningMessageStartEvent:
		flushText(t, rt, f)
		thinkActivity(t, rt, f, e.MessageID)
	case *events.ReasoningMessageContentEvent:
		flushText(t, rt, f)
		act := thinkActivity(t, rt, f, e.MessageID)
		act.Detail.Update(func(v string) string { return v + e.Delta })
	case *events.ReasoningMessageEndEvent:
		if act := f.thinkActs[e.MessageID]; act != nil {
			act.Status.Set(ActivityCompleted)
		}
	case *events.ReasoningEndEvent:
		if act := f.thinkActs[e.MessageID]; act != nil {
			act.Status.Set(ActivityCompleted)
		}
	case *events.ToolCallStartEvent:
		flushText(t, rt, f)
		toolActivity(t, rt, f, e.ToolCallID, e.ToolCallName)
	case *events.ToolCallResultEvent:
		// 结果缺少对应的调用时，也先把活动建出来，避免结果丢掉。
		key := toolKey(e.ToolCallID)
		act := f.tools[key]
		if act == nil {
			act = toolActivity(t, rt, f, key, key)
		}
		act.Detail.Set(e.Content)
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
		reason := ""
		if e.Outcome != nil {
			if len(e.Outcome.Interrupts) > 0 {
				reason = e.Outcome.Interrupts[0].Reason
			}
		}
		closeThinkActivities(t)
		if e.Outcome == nil || e.Outcome.Type == events.RunFinishedOutcomeTypeSuccess {
			t.Status.Set(TurnCompleted)
			return
		}
		if e.Outcome.Type == events.RunFinishedOutcomeTypeInterrupt {
			switch reason {
			case "user_stop":
				appendNotice(t, rt, "已停止", "用户停止了这一轮")
				t.Status.Set(TurnCancelled)
			case "incomplete":
				appendNotice(t, rt, "未完成", "这一轮没有最终回答")
				t.Status.Set(TurnCancelled)
			default:
				t.Status.Set(TurnWaitingApproval)
			}
			return
		}
		t.Status.Set(TurnCompleted)
	case *events.RunErrorEvent:
		if e.Usage != nil {
			t.Usage.Set(e.Usage)
		}
		message := e.Message
		if message == "" && e.Code != nil {
			message = *e.Code
		}
		if message == "" {
			message = "这一轮出错了"
		}
		closeThinkActivities(t)
		appendNotice(t, rt, "错误", message)
		t.Status.Set(TurnFailed)
	}
}
