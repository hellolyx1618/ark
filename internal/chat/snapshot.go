package chat

import (
	"fmt"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
)

// ActivitySnapshot 是 ActivityState 的纯值快照，不含界面信号。
type ActivitySnapshot struct {
	ID          string   `json:"id"`
	Action      string   `json:"action"`
	ActionName  string   `json:"actionName,omitempty"`
	Detail      string   `json:"detail"`
	Status      string   `json:"status"`
	Decision    string   `json:"decision"`
	ArtifactIDs []string `json:"artifactIds"`
}

// StepSnapshot 是 StepState 的纯值快照。
type StepSnapshot struct {
	ID         string             `json:"id"`
	Kind       string             `json:"kind"`
	Title      string             `json:"title"`
	Message    string             `json:"message"`
	Activities []ActivitySnapshot `json:"activities"`
}

// TurnSnapshot 是一轮对话的纯值快照，写到 sessions 目录时一行一个。
type TurnSnapshot struct {
	ID          string              `json:"id"`
	Prompt      string              `json:"prompt"`
	Started     time.Time           `json:"started"`
	Final       string              `json:"final"`
	Error       TurnError           `json:"error"`
	Steps       []StepSnapshot      `json:"steps"`
	Status      string              `json:"status"`
	ArtifactIDs []string            `json:"artifactIds"`
	Usage       []events.TokenUsage `json:"usage"`
}

// ArtifactSnapshot 是 Artifact 的纯值快照。
type ArtifactSnapshot struct {
	ID       string `json:"id"`
	Version  int64  `json:"version"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType,omitempty"`
	Path     string `json:"path,omitempty"`
	Content  string `json:"content,omitempty"`
	Status   string `json:"status"`
	Size     int64  `json:"size"`
}

// SessionSnapshot 是整个会话的纯值快照。
type SessionSnapshot struct {
	ID        string             `json:"id"`
	Title     string             `json:"title"`
	Running   bool               `json:"running"`
	Turns     []TurnSnapshot     `json:"turns"`
	Artifacts []ArtifactSnapshot `json:"artifacts"`
}

// StateSnapshot 是整个聊天状态的纯值快照。
type StateSnapshot struct {
	Sessions []SessionSnapshot `json:"sessions"`
	ActiveID string            `json:"activeId"`
}

// ToSnapshot 导出活动当前的值。
func (a *ActivityState) ToSnapshot() ActivitySnapshot {
	if a == nil {
		return ActivitySnapshot{}
	}
	return ActivitySnapshot{
		ID:          a.ID,
		Action:      a.Action,
		ActionName:  a.ActionName,
		Detail:      snapshotSignalValue(a.Detail),
		Status:      activityStatusName(snapshotSignalValue(a.Status)),
		Decision:    approvalDecisionName(snapshotSignalValue(a.Decision)),
		ArtifactIDs: copyStrings(a.ArtifactIDs),
	}
}

// ToSnapshot 导出步骤当前的值。
func (s *StepState) ToSnapshot() StepSnapshot {
	if s == nil {
		return StepSnapshot{}
	}
	activities := snapshotSignalValue(s.Activities)
	out := StepSnapshot{
		ID:         s.ID,
		Kind:       stepKindName(s.Kind),
		Title:      snapshotSignalValue(s.Title),
		Message:    snapshotSignalValue(s.Message),
		Activities: make([]ActivitySnapshot, 0, len(activities)),
	}
	for _, a := range activities {
		if a != nil {
			out.Activities = append(out.Activities, a.ToSnapshot())
		}
	}
	return out
}

// ToSnapshot 导出轮次当前的值，包括嵌套的步骤、活动和用量。
func (t *Turn) ToSnapshot() TurnSnapshot {
	if t == nil {
		return TurnSnapshot{}
	}
	steps := snapshotSignalValue(t.Steps)
	out := TurnSnapshot{
		ID:          t.ID,
		Prompt:      t.Prompt,
		Started:     t.Started,
		Final:       snapshotSignalValue(t.Final),
		Error:       snapshotSignalValue(t.Error),
		Steps:       make([]StepSnapshot, 0, len(steps)),
		Status:      turnStatusName(snapshotSignalValue(t.Status)),
		ArtifactIDs: copyStrings(t.ArtifactIDs),
		Usage:       append([]events.TokenUsage{}, snapshotSignalValue(t.Usage)...),
	}
	for _, step := range steps {
		if step != nil {
			out.Steps = append(out.Steps, step.ToSnapshot())
		}
	}
	return out
}

// ToSnapshot 导出生成物当前的值。
func (a *Artifact) ToSnapshot() ArtifactSnapshot {
	if a == nil {
		return ArtifactSnapshot{}
	}
	return ArtifactSnapshot{
		ID:       a.ID,
		Version:  a.Version,
		Kind:     artifactKindName(snapshotSignalValue(a.Kind)),
		Name:     a.Name,
		MimeType: snapshotSignalValue(a.MimeType),
		Path:     snapshotSignalValue(a.Path),
		Content:  snapshotSignalValue(a.Content),
		Status:   artifactStatusName(snapshotSignalValue(a.Status)),
		Size:     snapshotSignalValue(a.Size),
	}
}

// ToSnapshot 导出会话当前的标题、运行状态、轮次和生成物。
func (s *Session) ToSnapshot() SessionSnapshot {
	if s == nil {
		return SessionSnapshot{}
	}
	turns := snapshotSignalValue(s.Turns)
	artifacts := snapshotSignalValue(s.Artifacts)
	out := SessionSnapshot{
		ID:        s.ID,
		Title:     snapshotSignalValue(s.Title),
		Running:   snapshotSignalValue(s.Running),
		Turns:     make([]TurnSnapshot, 0, len(turns)),
		Artifacts: make([]ArtifactSnapshot, 0, len(artifacts)),
	}
	for _, t := range turns {
		if t != nil {
			out.Turns = append(out.Turns, t.ToSnapshot())
		}
	}
	for _, a := range artifacts {
		if a != nil {
			out.Artifacts = append(out.Artifacts, a.ToSnapshot())
		}
	}
	return out
}

// ToSnapshot 导出整个聊天状态的纯值快照。
func (m *State) ToSnapshot() StateSnapshot {
	if m == nil {
		return StateSnapshot{}
	}
	sessions := snapshotSignalValue(m.Sessions)
	out := StateSnapshot{
		Sessions: make([]SessionSnapshot, 0, len(sessions)),
		ActiveID: snapshotSignalValue(m.ActiveID),
	}
	for _, s := range sessions {
		if s != nil {
			out.Sessions = append(out.Sessions, s.ToSnapshot())
		}
	}
	return out
}

func snapshotSignalValue[T any](s *ui.Signal[T]) T {
	var zero T
	if s == nil {
		return zero
	}
	return s.Peek()
}

func copyStrings(in []string) []string {
	return append([]string{}, in...)
}

func turnStatusName(v TurnStatus) string {
	switch v {
	case TurnRunning:
		return "running"
	case TurnWaitingApproval:
		return "waiting_approval"
	case TurnCompleted:
		return "completed"
	case TurnFailed:
		return "failed"
	case TurnCancelled:
		return "cancelled"
	default:
		return fmt.Sprintf("turn_status(%d)", int(v))
	}
}

func stepKindName(v StepKind) string {
	switch v {
	case StepMessage:
		return "message"
	case StepThink:
		return "think"
	case StepTools:
		return "tools"
	case StepApproval:
		return "approval"
	default:
		return fmt.Sprintf("step_kind(%d)", int(v))
	}
}

func activityStatusName(v ActivityStatus) string {
	switch v {
	case ActivityRunning:
		return "running"
	case ActivityCompleted:
		return "completed"
	case ActivityFailed:
		return "failed"
	case ActivityTimeout:
		return "timeout"
	default:
		return fmt.Sprintf("activity_status(%d)", int(v))
	}
}

func approvalDecisionName(v ApprovalDecision) string {
	switch v {
	case ApprovalPending:
		return "pending"
	case ApprovalApproved:
		return "approved"
	case ApprovalRejected:
		return "rejected"
	default:
		return fmt.Sprintf("approval_decision(%d)", int(v))
	}
}

func artifactKindName(v ArtifactKind) string {
	switch v {
	case ArtifactFile:
		return "file"
	case ArtifactImage:
		return "image"
	case ArtifactCode:
		return "code"
	case ArtifactDiff:
		return "diff"
	case ArtifactLink:
		return "link"
	case ArtifactUnknown:
		return "unknown"
	default:
		return fmt.Sprintf("artifact_kind(%d)", int(v))
	}
}

func artifactStatusName(v ArtifactStatus) string {
	switch v {
	case ArtifactGenerating:
		return "generating"
	case ArtifactComplete:
		return "complete"
	case ArtifactFailed:
		return "failed"
	default:
		return fmt.Sprintf("artifact_status(%d)", int(v))
	}
}
