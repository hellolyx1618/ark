package chat

import (
	"encoding/json"
	"errors"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/approval"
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

// decideApproval 是兼容入口：按单次授权记录审批决定。
func (m *Model) decideApproval(s *Session, turn *Turn, act *ActivityState, approve bool) {
	m.decideApprovalWithScope(s, turn, act, approve, approval.ScopeOnce)
}

// decideApprovalWithScope 记录用户对一项审批的决定。同一轮的全部待处理项都决定后，
// 把它们作为一次 resume 一起交回 Runner；不能只恢复其中一个。
func (m *Model) decideApprovalWithScope(s *Session, turn *Turn, act *ActivityState, approve bool, scope approval.Scope) {
	if s == nil || turn == nil || act == nil || act.Decision == nil {
		return
	}
	if turn.Status.Peek() != TurnWaitingApproval || act.Decision.Peek() != ApprovalPending {
		return
	}
	if approve {
		if scope == "" {
			scope = approval.ScopeOnce
		}
		act.ApprovalScope = scope
		act.Decision.Set(ApprovalApproved)
	} else {
		act.ApprovalScope = approval.ScopeOnce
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
		payload := map[string]any{"confirmed": item.Decision.Peek() == ApprovalApproved}
		if item.Decision.Peek() == ApprovalApproved && item.ApprovalScope != "" && item.ApprovalScope != approval.ScopeOnce {
			payload["payload"] = map[string]any{"scope": string(item.ApprovalScope)}
		}
		entries = append(entries, types.ResumeEntry{
			InterruptID: id,
			Status:      types.ResumeStatusResolved,
			Payload:     payload,
		})
	}
	m.resumeTurn(ui.Current(), s, turn, entries)
}

// approvalScopesFromMetadata 从审批请求的 metadata.payload.options 中解析
// 该审批支持的授权范围。只有 ManagedTool 的审批请求会带 options；旧式审批
// （写入文件、运行命令等）返回 nil，界面只显示单次批准/拒绝。
func approvalScopesFromMetadata(metadata types.Metadata) []approval.Scope {
	raw, ok := metadata["payload"]
	if !ok || raw == nil {
		return nil
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var payload struct {
		Options []string `json:"options"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	seen := make(map[approval.Scope]bool, len(payload.Options))
	scopes := make([]approval.Scope, 0, len(payload.Options))
	for _, option := range payload.Options {
		scope, err := normalizeApprovalScope(option)
		if err != nil || seen[scope] {
			continue
		}
		seen[scope] = true
		scopes = append(scopes, scope)
	}
	return scopes
}

func normalizeApprovalScope(value string) (approval.Scope, error) {
	switch approval.Scope(value) {
	case approval.ScopeOnce, approval.ScopeSession, approval.ScopeAlways:
		return approval.Scope(value), nil
	default:
		return "", errInvalidApprovalScope
	}
}

var errInvalidApprovalScope = errors.New("invalid approval scope")

func activitySupportsApprovalScope(act *ActivityState, scope approval.Scope) bool {
	if act == nil {
		return false
	}
	for _, available := range act.ApprovalScopes {
		if available == scope {
			return true
		}
	}
	return false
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
	m.streamTurn(c, s, turn, agent.RunInput{SessionID: s.ID, Resume: entries})
}
