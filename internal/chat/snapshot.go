package chat

import (
	"fmt"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/domain"
)

// ActivitySnapshot 是 ActivityState 的纯值快照，不含界面信号。
type ActivitySnapshot struct {
	ID         string            `json:"id"`
	Action     string            `json:"action"`
	Name       string            `json:"name,omitempty"`
	Detail     string            `json:"detail"`
	Status     string            `json:"status"`
	Decision   string            `json:"decision"`
	FileIDs    []string          `json:"fileIds"`
	Photos     []domain.PhotoHit `json:"photos,omitempty"`
	FileDiff   *agui.FileDiff    `json:"fileDiff,omitempty"`
	ToolCallID string            `json:"toolCallId,omitempty"`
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
	Attachments []AttachmentRef     `json:"attachments,omitempty"`
	Started     time.Time           `json:"started"`
	Ended       time.Time           `json:"ended,omitempty"`
	Final       string              `json:"final"`
	Error       TurnError           `json:"error"`
	Steps       []StepSnapshot      `json:"steps"`
	Status      string              `json:"status"`
	FileIDs     []string            `json:"fileIds"`
	Usage       []aguiev.TokenUsage `json:"usage"`
}

// FileSnapshot 是当前会话生成物文件索引的纯值快照。
type FileSnapshot struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType,omitempty"`
	Size     int64  `json:"size"`
	Status   string `json:"status"`
}

// SessionSnapshot 是整个会话的纯值快照。
type SessionSnapshot struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Running bool           `json:"running"`
	Turns   []TurnSnapshot `json:"turns"`
	Files   []FileSnapshot `json:"files"`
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
		ID:         a.ID,
		Action:     a.Action,
		Name:       a.Name,
		Detail:     snapshotSignalValue(a.Detail),
		Status:     activityStatusName(snapshotSignalValue(a.Status)),
		Decision:   approvalDecisionName(snapshotSignalValue(a.Decision)),
		FileIDs:    copyStrings(snapshotSignalValue(a.FileIDs)),
		Photos:     clonePhotoHits(snapshotSignalValue(a.Photos)),
		FileDiff:   cloneFileDiff(snapshotSignalValue(a.FileDiff)),
		ToolCallID: a.ToolCallID,
	}
}

func cloneFileDiff(diff *agui.FileDiff) *agui.FileDiff {
	if diff == nil {
		return nil
	}
	out := *diff
	out.Lines = append([]agui.FileDiffLine(nil), diff.Lines...)
	return &out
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
	attachments := snapshotSignalValue(t.Attachments)
	refs := make([]AttachmentRef, 0, len(attachments))
	for _, att := range attachments {
		refs = append(refs, att.ref())
	}
	out := TurnSnapshot{
		ID:          t.ID,
		Prompt:      t.Prompt,
		Attachments: refs,
		Started:     t.Started,
		Ended:       t.Ended,
		Final:       snapshotSignalValue(t.Final),
		Error:       snapshotSignalValue(t.Error),
		Steps:       make([]StepSnapshot, 0, len(steps)),
		Status:      turnStatusName(snapshotSignalValue(t.Status)),
		FileIDs:     copyStrings(snapshotSignalValue(t.FileIDs)),
		Usage:       append([]aguiev.TokenUsage{}, snapshotSignalValue(t.Usage)...),
	}
	for _, step := range steps {
		if step != nil {
			out.Steps = append(out.Steps, step.ToSnapshot())
		}
	}
	return out
}

// ToSnapshot 导出生成物文件索引当前的值。
func (f *GeneratedFile) ToSnapshot() FileSnapshot {
	if f == nil {
		return FileSnapshot{}
	}
	return FileSnapshot{
		ID:       f.ID,
		Path:     f.Path,
		Name:     f.Name,
		MimeType: snapshotSignalValue(f.MimeType),
		Size:     snapshotSignalValue(f.Size),
		Status:   fileStatusName(snapshotSignalValue(f.Status)),
	}
}

// ToSnapshot 导出会话当前的标题、运行状态、轮次和生成物。
func (s *Session) ToSnapshot() SessionSnapshot {
	if s == nil {
		return SessionSnapshot{}
	}
	turns := snapshotSignalValue(s.Turns)
	files := snapshotSignalValue(s.Files)
	out := SessionSnapshot{
		ID:      s.ID,
		Title:   snapshotSignalValue(s.Title),
		Running: snapshotSignalValue(s.Running),
		Turns:   make([]TurnSnapshot, 0, len(turns)),
		Files:   make([]FileSnapshot, 0, len(files)),
	}
	for _, t := range turns {
		if t != nil {
			out.Turns = append(out.Turns, t.ToSnapshot())
		}
	}
	for _, f := range files {
		if f != nil {
			out.Files = append(out.Files, f.ToSnapshot())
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

func fileStatusName(v FileStatus) string {
	switch v {
	case FileComplete:
		return "complete"
	case FileFailed:
		return "failed"
	default:
		return fmt.Sprintf("file_status(%d)", int(v))
	}
}
