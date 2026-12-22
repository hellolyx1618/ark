package chat

import (
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/agent"
)

// hasWaitingTurn 表示会话里还有等待人工决定的轮次。这时不能发送新消息，
// 否则会留下永久的挂起 interrupt。
func hasWaitingTurn(s *Session) bool {
	if s == nil {
		return false
	}
	for _, turn := range s.Turns.Peek() {
		if turn != nil && turn.Status.Peek() == TurnWaitingApproval {
			return true
		}
	}
	return false
}

// decideApproval 记录用户对一项审批的决定。同一轮的全部待处理项都决定后，
// 把它们作为一次 resume 一起交回 Runner；不能只恢复其中一个。
func (m *Model) decideApproval(s *Session, turn *Turn, act *ActivityState, approve bool) {
	if s == nil || turn == nil || act == nil || act.Decision == nil {
		return
	}
	if turn.Status.Peek() != TurnWaitingApproval || act.Decision.Peek() != ApprovalPending {
		return
	}
	if approve {
		act.Decision.Set(ApprovalApproved)
	} else {
		act.Decision.Set(ApprovalRejected)
	}
	act.Status.Set(ActivityCompleted)

	ids := turn.PendingInterrupts.Peek()
	if len(ids) == 0 {
		return
	}
	rt := m.turnRuntimeFor(s, turn)
	entries := make([]types.ResumeEntry, 0, len(ids))
	for _, id := range ids {
		item := rt.actByID[id]
		if item == nil || item.Decision == nil || item.Decision.Peek() == ApprovalPending {
			return
		}
		entries = append(entries, types.ResumeEntry{
			InterruptID: id,
			Status:      types.ResumeStatusResolved,
			Payload:     map[string]any{"confirmed": item.Decision.Peek() == ApprovalApproved},
		})
	}
	m.resumeTurn(ui.Current(), s, turn, entries)
}

// resumeTurn 把审批决定折回原来的等待轮次。ADK 恢复时会复用原 invocationID，
// 所以这里不新建 Turn，RunStarted 到达时轮次 ID 已经一致。
func (m *Model) resumeTurn(c *ui.Context, s *Session, turn *Turn, entries []types.ResumeEntry) {
	if m == nil || m.runner == nil || s == nil || turn == nil || len(entries) == 0 {
		return
	}
	turn.PendingInterrupts.Set(nil)
	turn.Status.Set(TurnRunning)
	s.Running.Set(true)
	m.streamTurn(c, s, turn, agent.RunInput{SessionID: s.ID, Resume: entries}, nil)
}
