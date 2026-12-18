package model

import "time"

// 导入任务与明细的状态值。任务状态与 docs/import-task-design.md 一致。
const (
	ImportTaskQueued    = "queued"
	ImportTaskRunning   = "running"
	ImportTaskPaused    = "paused"
	ImportTaskSucceeded = "succeeded"
	ImportTaskPartial   = "partial"
	ImportTaskFailed    = "failed"
	ImportTaskCanceled  = "canceled"

	ImportItemPending   = "pending"
	ImportItemRunning   = "running"
	ImportItemSucceeded = "succeeded"
	ImportItemFailed    = "failed"
	ImportItemSkipped   = "skipped"
	ImportItemCanceled  = "canceled"
)

// ImportTask 是一次可追踪的导入。进度百分比由 Done/Total 计算，不单独存。
type ImportTask struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	SourceKind  string    `json:"sourceKind"` // manual | agent
	SourceRef   string    `json:"sourceRef,omitempty"`
	Paths       []string  `json:"paths"`
	Status      string    `json:"status"`
	Total       int       `json:"total"`
	Done        int       `json:"done"`
	Success     int       `json:"success"`
	Failed      int       `json:"failed"`
	Skipped     int       `json:"skipped"`
	CurrentPath string    `json:"currentPath,omitempty"`
	OptionsJSON string    `json:"options,omitempty"`
	Error       string    `json:"error,omitempty"`
	Hidden      bool      `json:"hidden,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	StartedAt   time.Time `json:"startedAt,omitempty"`
	FinishedAt  time.Time `json:"finishedAt,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Percent 返回 0~1 的导入进度；还没有扫描出文件时按 0 处理。
func (t ImportTask) Percent() float64 {
	if t.Total <= 0 || t.Done <= 0 {
		return 0
	}
	if t.Done > t.Total {
		return 1
	}
	return float64(t.Done) / float64(t.Total)
}

// IsActive 表示任务还在进行中（含排队、暂停和终端前的失败态）。
func (t ImportTask) IsActive() bool {
	switch t.Status {
	case ImportTaskQueued, ImportTaskRunning, ImportTaskPaused, ImportTaskPartial, ImportTaskFailed:
		return true
	}
	return false
}

// ImportTaskItem 是导入任务里的一个文件。重试只更新同一行，不新增明细。
type ImportTaskItem struct {
	ID         int64     `json:"id"`
	TaskID     string    `json:"taskId"`
	Path       string    `json:"path"`
	State      string    `json:"state"`
	Stage      string    `json:"stage,omitempty"`
	Error      string    `json:"error,omitempty"`
	RetryCount int       `json:"retryCount"`
	PhotoID    int64     `json:"photoId,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}
