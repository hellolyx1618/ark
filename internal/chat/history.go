package chat

import (
	"context"
	"fmt"
	"strings"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	aguitypes "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/domain"
	usagepkg "github.com/hellolyx1618/ark/internal/usage"
)

// loadSessionTurns 在打开会话时从 ADK 事件恢复完整历史。
func (m *Model) loadSessionTurns(s *Session) {
	if s == nil || s.ID == draftSessionID || m.conversations == nil || m.loaded[s.ID] {
		return
	}
	m.loaded[s.ID] = true
	c := ui.Current()
	go func() {
		history, err := m.conversations.SessionEvents(context.Background(), s.ID)
		if err != nil {
			c.Post(func() { delete(m.loaded, s.ID) })
			return
		}
		c.Post(func() {
			if m.sessionsByID[s.ID] != s {
				return
			}
			m.applyHistory(s, history)
		})
	}()
}

type invocationGroup struct {
	InvocationID string
	Events       []*session.Event
	// CompactionEvents 是紧随本轮产生的压缩摘要事件，只用于恢复压缩分割线，
	// 不参与正文回放与页脚用量；它们自带独立 InvocationID，不能自成一轮空对话。
	CompactionEvents []*session.Event
	// TurnContext 是本轮结束时落库的上下文占用结果（turn_usage 侧袋事件）；
	// HasTurnContext 表示存在该记录，旧会话没有记录时保持零值。
	TurnContext    usagepkg.TurnContext
	HasTurnContext bool
}

func groupEventsByInvocation(events []*session.Event) []invocationGroup {
	groups := make([]invocationGroup, 0)
	index := make(map[string]int)
	// turn_usage 侧袋事件按 InvocationID 归到所属轮次；同一 invocation 有
	// 多段 run（审批恢复）时以最后一条记录为准。
	records := make(map[string]usagepkg.TurnContext)
	for _, ev := range events {
		if ev == nil {
			continue
		}
		if tc, ok := usagepkg.TurnContextFrom(ev.CustomMetadata); ok {
			if ev.InvocationID != "" {
				records[ev.InvocationID] = tc
			}
			continue
		}
		// 旁路用量事件（标题生成等）没有对话内容，不参与轮次分组。
		if usagepkg.IsSideUsageEvent(ev.CustomMetadata) {
			continue
		}
		if ev.Actions.Compaction != nil {
			if len(groups) > 0 {
				last := &groups[len(groups)-1]
				last.CompactionEvents = append(last.CompactionEvents, ev)
			}
			continue
		}
		id := ev.InvocationID
		pos, ok := index[id]
		if !ok {
			pos = len(groups)
			index[id] = pos
			groups = append(groups, invocationGroup{InvocationID: id})
		}
		groups[pos].Events = append(groups[pos].Events, ev)
	}
	for i := range groups {
		if tc, ok := records[groups[i].InvocationID]; ok {
			groups[i].TurnContext = tc
			groups[i].HasTurnContext = true
		}
	}
	return groups
}

func eventText(ev *session.Event) string {
	if ev == nil || ev.Content == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range ev.Content.Parts {
		if part == nil || part.Thought {
			continue
		}
		b.WriteString(part.Text)
	}
	return b.String()
}

// userEventContent 从 ADK 的用户事件里还原文本与图片附件。
func userEventContent(ev *session.Event) (string, []ImageAttachment) {
	if ev == nil || ev.Content == nil {
		return "", nil
	}
	var text strings.Builder
	var images []ImageAttachment
	for _, part := range ev.Content.Parts {
		if part == nil || part.Thought {
			continue
		}
		if part.Text != "" {
			text.WriteString(part.Text)
		}
		if blob := part.InlineData; blob != nil && len(blob.Data) > 0 {
			images = append(images, ImageAttachment{
				ID:       fmt.Sprintf("%s-%d", ev.ID, len(images)),
				Name:     blob.DisplayName,
				MIMEType: blob.MIMEType,
				Size:     int64(len(blob.Data)),
				Data:     blob.Data,
			})
		}
	}
	return text.String(), images
}

// applyHistory 在主线程把历史事件重建为新的 Session/Turn/StepState/ActivityState。
// 它复用实时链路的事件折叠函数，避免历史与实时出现两套状态机。每轮的上下文
// 占用与最近一次请求分项直接读持久化的 turn_usage 侧袋结果，不在这里重算。
func (m *Model) applyHistory(s *Session, history []*session.Event) {
	temp := NewSession(s.ID, s.Title.Peek())
	groups := groupEventsByInvocation(history)
	turns := make([]*Turn, 0, len(groups))
	for _, group := range groups {
		turn := buildHistoryTurn(temp, group)
		if turn == nil {
			continue
		}
		turns = append(turns, turn)
		// 最近一轮的 turn_usage 结果即当前会话的上下文分项构成；旧会话没有
		// 记录时保持 nil，卡片对应显示 —。
		if group.HasTurnContext {
			if group.TurnContext.Breakdown != nil {
				bd := *group.TurnContext.Breakdown
				s.ContextBreakdown = &bd
			} else {
				s.ContextBreakdown = nil
			}
		}
	}
	s.Turns.Set(turns)
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.syncContextUsage(s)
	m.loadSessionFiles(s)
}

// buildHistoryTurn 从持久化事件重建一轮：页脚用量由 AddUsage 对非分片、
// 非旁路的对话事件简单求和（压缩摘要不入组），上下文占用与估算标记直接取
// 该轮落库的 turn_usage 侧袋结果。实时与历史的完整数据流见 internal/usage
// 包文档。
func buildHistoryTurn(s *Session, group invocationGroup) *Turn {
	if len(group.Events) == 0 {
		return nil
	}
	var prompt string
	var attachments []ImageAttachment
	var started, ended time.Time
	for _, ev := range group.Events {
		if ev == nil {
			continue
		}
		if started.IsZero() && !ev.Timestamp.IsZero() {
			started = ev.Timestamp
		}
		if !ev.Timestamp.IsZero() {
			ended = ev.Timestamp
		}
		if prompt == "" && len(attachments) == 0 && ev.Author == "user" {
			prompt, attachments = userEventContent(ev)
		}
	}
	id := group.InvocationID
	if id == "" {
		id = newTurnID()
	}
	turn := NewTurn(id, prompt)
	turn.Attachments.Set(attachments)
	if !started.IsZero() {
		turn.Started = started
	}
	rt := newTurnRuntime(turn)
	conv := agui.NewReplayConverter(s.ID)
	conv.SetRunID(group.InvocationID)
	conv.StartRun(group.InvocationID)

	var usage []aguiev.TokenUsage
	for _, ev := range group.Events {
		if ev == nil {
			continue
		}
		usage = agui.AddUsage(usage, ev)
		if ev.Author == "user" {
			// 审批恢复消息里的 FunctionResponse 会结束等待中的 interrupt。
			restoreResolvedApprovals(turn, rt, conv, ev)
			conv.AcknowledgeResume(ev)
			continue
		}
		if ev.Partial {
			continue
		}
		if ev.ErrorCode == agent.RunStopCodeUserStopped {
			turn.finish(TurnCancelled)
			break
		}
		if ev.ErrorMessage != "" || ev.ErrorCode != "" {
			failTurn(turn, rt, ev.ErrorMessage, ev.ErrorCode, historyErrorDetails(ev))
			break
		}
		for _, aev := range conv.Convert(ev) {
			applyTurnEvent(turn, rt, aev)
		}
	}
	if turn.Status.Peek() == TurnRunning {
		for _, aev := range conv.Finish() {
			applyTurnEvent(turn, rt, aev)
		}
	}
	if !ended.IsZero() && terminalStatus(turn.Status.Peek()) {
		// 历史轮次用最后一个事件的时间作为结束时间，这样恢复后显示的
		// 用时与当时实际经过的时间一致，而不是恢复时刻的时间。
		turn.Ended = ended
	}
	// 发生压缩的轮次在历史回放时也恢复分割线。
	if len(group.CompactionEvents) > 0 {
		turn.Compaction.Set(true)
	}
	if group.HasTurnContext {
		turn.ContextUsed = group.TurnContext.Used
		turn.ContextEstimated = group.TurnContext.Estimated
	}
	// 历史事件不持久化 ModelVersion，用量里的模型标签可能为空，但 token 计数仍然有效。
	if len(usage) > 0 {
		turn.Usage.Set(usage)
	}
	return turn
}

// historyErrorDetails 从持久化失败事件的 CustomMetadata 还原上限与已用量。
func historyErrorDetails(ev *session.Event) domain.RunErrorDetails {
	if ev == nil || ev.CustomMetadata == nil {
		return domain.RunErrorDetails{}
	}
	return domain.RunErrorDetails{
		Limit: metadataInt(ev.CustomMetadata[domain.RunErrorLimitCustomMetadataKey]),
		Used:  metadataInt(ev.CustomMetadata[domain.RunErrorUsedCustomMetadataKey]),
	}
}

// restoreResolvedApprovals 在回放历史时把用户已经作出的审批决定补回界面状态。
// 历史里只保存了确认响应的 FunctionResponse（confirmed 布尔值）；原来实时轮的
// 审批活动只存在于内存。如果不回放这些决定，重开会话后审批卡片会消失、被拒绝
// 的工具行也会重新显示成“出错了”。
func restoreResolvedApprovals(turn *Turn, rt *turnRuntime, conv *agui.Converter, ev *session.Event) {
	decisions := approvalResumeDecisions(ev)
	if len(decisions) == 0 {
		return
	}
	matched := make([]aguitypes.Interrupt, 0, len(decisions))
	for _, intr := range conv.PendingInterrupts() {
		if _, ok := decisions[intr.ID]; ok {
			matched = append(matched, intr)
		}
	}
	if len(matched) == 0 {
		return
	}
	applyApprovalInterrupts(turn, rt, matched)
	for _, intr := range matched {
		act := rt.actByID[intr.ID]
		if act == nil || act.Decision == nil {
			continue
		}
		if decisions[intr.ID] {
			act.Decision.Set(ApprovalApproved)
		} else {
			act.Decision.Set(ApprovalRejected)
		}
		act.Status.Set(ActivityCompleted)
	}
	// 这些 interrupt 已经由恢复消息回答；后面 conv.Finish 只应结束本轮，
	// 不能再把已决定的审批当等待中。未回答的其它 interrupt 会在 Finish 时由
	// applyApprovalInterrupts 重新登记。
	turn.PendingInterrupts.Set(nil)
}

// approvalResumeDecisions 从用户恢复消息的 adk_request_confirmation 响应里
// 取出 interrupt ID → confirmed。
func approvalResumeDecisions(ev *session.Event) map[string]bool {
	decisions := map[string]bool{}
	if ev == nil || ev.Content == nil {
		return decisions
	}
	for _, part := range ev.Content.Parts {
		if part == nil || part.FunctionResponse == nil {
			continue
		}
		resp := part.FunctionResponse
		if resp.Name != toolconfirmation.FunctionCallName {
			continue
		}
		confirmed, ok := resp.Response["confirmed"].(bool)
		if !ok {
			continue
		}
		decisions[resp.ID] = confirmed
	}
	return decisions
}
