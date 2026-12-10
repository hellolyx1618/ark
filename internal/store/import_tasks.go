package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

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
	ID           int64     `json:"id"`
	TaskID       string    `json:"taskId"`
	Path         string    `json:"path"`
	State        string    `json:"state"`
	Stage        string    `json:"stage,omitempty"`
	Error        string    `json:"error,omitempty"`
	RetryCount   int       `json:"retryCount"`
	MemoryItemID int64     `json:"memoryItemId,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

const importTaskColumns = `id, title, source_kind, source_ref, paths_json, status,
	total, done, success, failed, skipped, current_path, options_json, error, hidden,
	created_at, started_at, finished_at, updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanImportTask(row rowScanner) (ImportTask, error) {
	var t ImportTask
	var sourceRef, currentPath, optionsJSON, taskErr sql.NullString
	var pathsJSON string
	var hidden int
	var created, started, finished, updated sql.NullString
	err := row.Scan(&t.ID, &t.Title, &t.SourceKind, &sourceRef, &pathsJSON, &t.Status,
		&t.Total, &t.Done, &t.Success, &t.Failed, &t.Skipped, &currentPath,
		&optionsJSON, &taskErr, &hidden, &created, &started, &finished, &updated)
	if err != nil {
		return ImportTask{}, err
	}
	if err := json.Unmarshal([]byte(pathsJSON), &t.Paths); err != nil {
		return ImportTask{}, fmt.Errorf("ark/store: 任务 %s 的路径不是 JSON 数组：%w", t.ID, err)
	}
	t.SourceRef, t.CurrentPath, t.OptionsJSON, t.Error = sourceRef.String, currentPath.String, optionsJSON.String, taskErr.String
	t.Hidden, t.CreatedAt, t.StartedAt = hidden != 0, parseImportTime(created), parseImportTime(started)
	t.FinishedAt, t.UpdatedAt = parseImportTime(finished), parseImportTime(updated)
	return t, nil
}

func parseImportTime(v sql.NullString) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	s := strings.TrimSpace(v.String)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		time.RFC3339Nano,
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func importTimeArg(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func nullableID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// CreateImportTask 在一个事务里写入任务和它所有文件的明细。
func (s *Store) CreateImportTask(ctx context.Context, task ImportTask, items []ImportTaskItem) (ImportTask, error) {
	paths, err := json.Marshal(task.Paths)
	if err != nil {
		return ImportTask{}, err
	}
	options := strings.TrimSpace(task.OptionsJSON)
	if options == "" {
		options = "{}"
	}
	now := time.Now().UTC()
	if task.Status == "" {
		task.Status = ImportTaskQueued
	}
	if task.SourceKind == "" {
		task.SourceKind = "manual"
	}
	task.CreatedAt, task.UpdatedAt = now, now
	task.Total, task.Done, task.Success, task.Failed, task.Skipped = len(items), 0, 0, 0, 0

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImportTask{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO import_tasks
		(id, title, source_kind, source_ref, paths_json, status, total, done, success, failed, skipped,
		 current_path, options_json, error, hidden, created_at, started_at, finished_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		task.ID, task.Title, task.SourceKind, nullable(task.SourceRef), string(paths), task.Status,
		task.Total, task.Done, task.Success, task.Failed, task.Skipped,
		nullable(task.CurrentPath), options, nullable(task.Error), 0,
		task.CreatedAt, importTimeArg(task.StartedAt), importTimeArg(task.FinishedAt), task.UpdatedAt)
	if err != nil {
		return ImportTask{}, fmt.Errorf("ark/store: 创建导入任务：%w", err)
	}
	for i := range items {
		res, err := tx.ExecContext(ctx, `INSERT INTO import_task_items
			(task_id, path, state, stage, error, retry_count, memory_item_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			task.ID, items[i].Path, ImportItemPending, "", "", 0, nil, now, now)
		if err != nil {
			return ImportTask{}, fmt.Errorf("ark/store: 写入导入明细：%w", err)
		}
		items[i].ID, err = res.LastInsertId()
		if err != nil {
			return ImportTask{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return ImportTask{}, err
	}
	return task, nil
}

// GetImportTask 按 ID 读取一个任务。
func (s *Store) GetImportTask(ctx context.Context, id string) (ImportTask, error) {
	return scanImportTask(s.db.QueryRowContext(ctx,
		"SELECT "+importTaskColumns+" FROM import_tasks WHERE id=?", id))
}

// ListImportTasks 返回未隐藏的任务，新建的排在前面。limit<=0 表示不限制。
func (s *Store) ListImportTasks(ctx context.Context, limit int) ([]ImportTask, error) {
	query := "SELECT " + importTaskColumns + " FROM import_tasks WHERE hidden=0 ORDER BY created_at DESC, id DESC"
	args := []any{}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []ImportTask{}
	for rows.Next() {
		t, err := scanImportTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// ListImportTaskItems 返回任务的所有明细，按加入顺序排列。
func (s *Store) ListImportTaskItems(ctx context.Context, taskID string) ([]ImportTaskItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, path, state, stage, error, retry_count,
		memory_item_id, created_at, updated_at
		FROM import_task_items WHERE task_id=? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ImportTaskItem{}
	for rows.Next() {
		var it ImportTaskItem
		var stage, itemErr sql.NullString
		var memoryID sql.NullInt64
		var created, updated sql.NullString
		if err := rows.Scan(&it.ID, &it.TaskID, &it.Path, &it.State, &stage, &itemErr,
			&it.RetryCount, &memoryID, &created, &updated); err != nil {
			return nil, err
		}
		it.Stage, it.Error = stage.String, itemErr.String
		it.MemoryItemID = memoryID.Int64
		it.CreatedAt, it.UpdatedAt = parseImportTime(created), parseImportTime(updated)
		items = append(items, it)
	}
	return items, rows.Err()
}

// ListPendingImportTaskItems 返回任务里还没有处理完的文件，供 worker 顺序执行。
func (s *Store) ListPendingImportTaskItems(ctx context.Context, taskID string) ([]ImportTaskItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, path, state, stage, error, retry_count,
		memory_item_id, created_at, updated_at
		FROM import_task_items WHERE task_id=? AND state IN (?, ?) ORDER BY id`,
		taskID, ImportItemPending, ImportItemRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ImportTaskItem{}
	for rows.Next() {
		var it ImportTaskItem
		var stage, itemErr sql.NullString
		var memoryID sql.NullInt64
		var created, updated sql.NullString
		if err := rows.Scan(&it.ID, &it.TaskID, &it.Path, &it.State, &stage, &itemErr,
			&it.RetryCount, &memoryID, &created, &updated); err != nil {
			return nil, err
		}
		it.Stage, it.Error = stage.String, itemErr.String
		it.MemoryItemID = memoryID.Int64
		it.CreatedAt, it.UpdatedAt = parseImportTime(created), parseImportTime(updated)
		items = append(items, it)
	}
	return items, rows.Err()
}

// SaveImportTask 保存任务的进度和状态；隐藏位由 HideImportTask 单独维护。
func (s *Store) SaveImportTask(ctx context.Context, task ImportTask) error {
	if task.Done > task.Total {
		task.Done = task.Total
	}
	_, err := s.db.ExecContext(ctx, `UPDATE import_tasks SET status=?, total=?, done=?, success=?, failed=?,
		skipped=?, current_path=?, error=?, started_at=?, finished_at=?, updated_at=? WHERE id=?`,
		task.Status, task.Total, task.Done, task.Success, task.Failed, task.Skipped,
		nullable(task.CurrentPath), nullable(task.Error), importTimeArg(task.StartedAt),
		importTimeArg(task.FinishedAt), time.Now().UTC(), task.ID)
	return err
}

// SaveImportTaskItem 保存一个文件的处理结果。
func (s *Store) SaveImportTaskItem(ctx context.Context, item ImportTaskItem) error {
	_, err := s.db.ExecContext(ctx, `UPDATE import_task_items SET state=?, stage=?, error=?,
		retry_count=?, memory_item_id=?, updated_at=? WHERE id=?`,
		item.State, nullable(item.Stage), nullable(item.Error), item.RetryCount,
		nullableID(item.MemoryItemID), time.Now().UTC(), item.ID)
	return err
}

// ResetFailedImportItems 把失败项改回 pending，用于重试；每项的 retry_count 加一。
func (s *Store) ResetFailedImportItems(ctx context.Context, taskID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE import_task_items
		SET state=?, error=NULL, retry_count=retry_count+1, updated_at=CURRENT_TIMESTAMP
		WHERE task_id=? AND state=?`, ImportItemPending, taskID, ImportItemFailed)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// IgnoreFailedImportItems 把失败项标记为跳过，只作用于本任务，不写全局忽略清单。
func (s *Store) IgnoreFailedImportItems(ctx context.Context, taskID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE import_task_items
		SET state=?, error=NULL, updated_at=CURRENT_TIMESTAMP
		WHERE task_id=? AND state=?`, ImportItemSkipped, taskID, ImportItemFailed)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CancelPendingImportItems 取消尚未结束的明细；已经入库的记忆保持不变。
func (s *Store) CancelPendingImportItems(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE import_task_items
		SET state=?, updated_at=CURRENT_TIMESTAMP
		WHERE task_id=? AND state IN (?, ?)`, ImportItemCanceled, taskID, ImportItemPending, ImportItemRunning)
	return err
}

// HideImportTask 只是把任务从列表里隐藏，不删除已入库的记忆或明细。
func (s *Store) HideImportTask(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE import_tasks SET hidden=1, updated_at=CURRENT_TIMESTAMP WHERE id=?", id)
	return err
}

// RecoverRunningImportTasks 在应用启动时把中断的任务重新排回队列。
func (s *Store) RecoverRunningImportTasks(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE import_tasks SET status=?, current_path=NULL, updated_at=CURRENT_TIMESTAMP
		WHERE status=?`, ImportTaskQueued, ImportTaskRunning); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE import_task_items SET state=?, updated_at=CURRENT_TIMESTAMP
		WHERE state=?`, ImportItemPending, ImportItemRunning); err != nil {
		return err
	}
	return tx.Commit()
}

// ErrImportTaskNotFound 表示任务 ID 不存在。
var ErrImportTaskNotFound = errors.New("ark/store: 导入任务不存在")
