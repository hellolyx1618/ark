package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/domain"
)

// approvalConfirmLine 把审批说明压成一行确认内容。命令审批只保留命令本身，
// 工作目录与超时属于元信息，不再挤占主行；其他工具把多行提示折叠为一行。
func approvalConfirmLine(act *ActivityState) string {
	if act == nil {
		return ""
	}
	detail := strings.TrimSpace(act.Detail.Get())
	if detail == "" {
		return ""
	}
	if act.Action == domain.ToolRunCommand {
		if info, ok := parseCommandApprovalDetail(detail); ok {
			return strings.TrimSpace(info.Command)
		}
	}
	lines := strings.FieldsFunc(detail, func(r rune) bool { return r == '\n' || r == '\r' })
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, " ")
}

// commandApprovalReasonLine 取出 run_command 审批说明里的触发原因，供审批卡片
// 在确认内容下方展示；没有原因或不是命令审批时返回空串。
func commandApprovalReasonLine(act *ActivityState) string {
	if act == nil || act.Action != domain.ToolRunCommand {
		return ""
	}
	detail := strings.TrimSpace(act.Detail.Get())
	if detail == "" {
		return ""
	}
	info, ok := parseCommandApprovalDetail(detail)
	if !ok || len(info.Reasons) == 0 {
		return ""
	}
	return "审批原因：" + strings.Join(info.Reasons, "；")
}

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
		if item == nil {
			item = approvalActivityInTurn(turn, id)
		}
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

// approvalActivityInTurn 按活动 ID 在轮次的审批步骤里找活动。历史恢复后的轮次
// 可能还没有对应的运行期索引，不能只依赖 rt.actByID。
func approvalActivityInTurn(turn *Turn, id string) *ActivityState {
	if turn == nil {
		return nil
	}
	for _, step := range turn.Steps.Peek() {
		if step == nil || step.Kind != StepApproval {
			continue
		}
		for _, act := range step.Activities.Peek() {
			if act != nil && act.ID == id {
				return act
			}
		}
	}
	return nil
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

// approvalConstraintsFromMetadata 从审批请求的 metadata.payload.constraints
// 解析本会话允许/始终允许将落盘的参数范围，仅用于卡片展示；兼容进程内指针与
// AG-UI 事件 JSON 往返后的 map。
func approvalConstraintsFromMetadata(metadata types.Metadata) *approval.Constraints {
	raw, ok := metadata["payload"]
	if !ok || raw == nil {
		return nil
	}
	body, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var payload struct {
		Constraints *approval.Constraints `json:"constraints"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil
	}
	return payload.Constraints
}

// approvalArgLabel 把约束参数名映射成界面文案；未知参数保留原键名。
func approvalArgLabel(key string) string {
	switch key {
	case "path":
		return "路径"
	case "cwd":
		return "工作目录"
	case "command":
		return "命令"
	case "target":
		return "目标"
	case "action":
		return "操作"
	case "overwrite":
		return "覆盖"
	default:
		return key
	}
}

// approvalScopeDescription 生成「本会话允许 / 始终允许」的授权范围说明，
// 回答用户点击后会放行哪些后续调用。文案归 GUI 层，约束契约归 approval 层。
func approvalScopeDescription(c *approval.Constraints) string {
	if c == nil {
		return "该工具的全部调用（工具级授权）"
	}
	parts := make([]string, 0, len(c.ArgExact)+len(c.ArgPrefix)+1)

	// 固定常见字段顺序，再按字典序补齐其他字段，保证文案稳定。
	ordered := make([]string, 0, len(c.ArgExact))
	for _, key := range []string{"path", "command", "cwd", "target", "action", "overwrite"} {
		if _, ok := c.ArgExact[key]; ok {
			ordered = append(ordered, key)
		}
	}
	seen := make(map[string]bool, len(ordered))
	for _, key := range ordered {
		seen[key] = true
		parts = append(parts, approvalExactPhrase(key, c.ArgExact[key]))
	}
	rest := make([]string, 0, len(c.ArgExact))
	for key := range c.ArgExact {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	for _, key := range rest {
		parts = append(parts, approvalExactPhrase(key, c.ArgExact[key]))
	}

	prefixKeys := make([]string, 0, len(c.ArgPrefix))
	for key := range c.ArgPrefix {
		prefixKeys = append(prefixKeys, key)
	}
	sort.Strings(prefixKeys)
	for _, key := range prefixKeys {
		label := approvalArgLabel(key)
		if key == "path" || key == "cwd" {
			parts = append(parts, fmt.Sprintf("%s位于「%s」目录内", label, c.ArgPrefix[key]))
		} else {
			parts = append(parts, fmt.Sprintf("%s以「%s」开头", label, c.ArgPrefix[key]))
		}
	}
	if len(c.ArgContains) > 0 {
		keywords := make([]string, 0, len(c.ArgContains))
		for _, kw := range c.ArgContains {
			if kw != "" {
				keywords = append(keywords, fmt.Sprintf("「%s」", kw))
			}
		}
		if len(keywords) > 0 {
			parts = append(parts, "参数包含"+strings.Join(keywords, "或"))
		}
	}
	if len(parts) == 0 {
		return "该工具的全部调用（工具级授权）"
	}
	return "仅" + strings.Join(parts, "且") + "；" + approvalScopeTail(c)
}

func approvalExactPhrase(key string, value any) string {
	switch key {
	case "target":
		name := fmt.Sprint(value)
		switch name {
		case "memory":
			name = "长期记忆"
		case "user":
			name = "用户档案"
		}
		return fmt.Sprintf("目标「%s」", name)
	case "action":
		name := fmt.Sprint(value)
		switch name {
		case "add":
			name = "新增"
		case "replace":
			name = "修改"
		case "remove":
			name = "删除"
		}
		return fmt.Sprintf("操作「%s」", name)
	case "overwrite":
		if fmt.Sprint(value) == "true" {
			return "允许覆盖"
		}
		return "不覆盖"
	default:
		return fmt.Sprintf("%s「%v」", approvalArgLabel(key), value)
	}
}

func approvalScopeTail(c *approval.Constraints) string {
	_, hasPath := c.ArgExact["path"]
	if hasPath || c.ArgPrefix["path"] != "" {
		return "其他路径仍需确认"
	}
	_, hasCommand := c.ArgExact["command"]
	_, hasCwd := c.ArgExact["cwd"]
	switch {
	case hasCommand && hasCwd:
		return "其他命令或工作目录仍需确认"
	case hasCommand:
		return "其他命令仍需确认"
	case hasCwd:
		return "其他工作目录仍需确认"
	default:
		return "其他调用仍需确认"
	}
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
	m.streamTurn(c, s, turn, agent.RunInput{SessionID: s.ID, Thinking: turn.Thinking, Resume: entries})
}
