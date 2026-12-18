package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ark/internal/model"
)

// ImportTaskStore 负责导入任务与明细表的数据访问。
type ImportTaskStore struct {
	db *sql.DB
}

const importTaskColumns = `id, title, source_kind, source_ref, paths_json, status,
	total, done, success, failed, skipped, current_path, options_json, error, hidden,
	created_at, started_at, finished_at, updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanImportTask(row rowScanner) (model.ImportTask, error) {
	var t model.ImportTask
	var sourceRef, currentPath, optionsJSON, taskErr sql.NullString
	var pathsJSON string
	var hidden int
	var created, started, finished, updated sql.NullString
	err := row.Scan(&t.ID, &t.Title, &t.SourceKind, &sourceRef, &pathsJSON, &t.Status,
		&t.Total, &t.Done, &t.Success, &t.Failed, &t.Skipped, &currentPath,
		&optionsJSON, &taskErr, &hidden, &created, &started, &finished, &updated)
	if err != nil {
		return model.ImportTask{}, err
	}
	if err := json.Unmarshal([]byte(pathsJSON), &t.Paths); err != nil {
		return model.ImportTask{}, fmt.Errorf("ark/store: 任务 %s 的路径不是 JSON 数组：%w", t.ID, err)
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
func (s *ImportTaskStore) CreateImportTask(ctx context.Context, task model.ImportTask, items []model.ImportTaskItem) (model.ImportTask, error) {
	paths, err := json.Marshal(task.Paths)
	if err != nil {
		return model.ImportTask{}, err
	}
	options := strings.TrimSpace(task.OptionsJSON)
	if options == "" {
		options = "{}"
	}
	now := time.Now().UTC()
	if task.Status == "" {
		task.Status = model.ImportTaskQueued
	}
	if task.SourceKind == "" {
		task.SourceKind = "manual"
	}
	task.CreatedAt, task.UpdatedAt = now, now
	task.Total, task.Done, task.Success, task.Failed, task.Skipped = len(items), 0, 0, 0, 0

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return model.ImportTask{}, err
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
		return model.ImportTask{}, fmt.Errorf("ark/store: 创建导入任务：%w", err)
	}
	for i := range items {
		res, err := tx.ExecContext(ctx, `INSERT INTO import_task_items
			(task_id, path, state, stage, error, retry_count, photo_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			task.ID, items[i].Path, model.ImportItemPending, "", "", 0, nil, now, now)
		if err != nil {
			return model.ImportTask{}, fmt.Errorf("ark/store: 写入导入明细：%w", err)
		}
		items[i].ID, err = res.LastInsertId()
		if err != nil {
			return model.ImportTask{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return model.ImportTask{}, err
	}
	return task, nil
}

// GetImportTask 按 ID 读取一个任务。
func (s *ImportTaskStore) GetImportTask(ctx context.Context, id string) (model.ImportTask, error) {
	return scanImportTask(s.db.QueryRowContext(ctx,
		"SELECT "+importTaskColumns+" FROM import_tasks WHERE id=?", id))
}

// ListImportTasks 返回未隐藏的任务，新建的排在前面。limit<=0 表示不限制。
func (s *ImportTaskStore) ListImportTasks(ctx context.Context, limit int) ([]model.ImportTask, error) {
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
	tasks := []model.ImportTask{}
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
func (s *ImportTaskStore) ListImportTaskItems(ctx context.Context, taskID string) ([]model.ImportTaskItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, path, state, stage, error, retry_count,
		photo_id, created_at, updated_at
		FROM import_task_items WHERE task_id=? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []model.ImportTaskItem{}
	for rows.Next() {
		var it model.ImportTaskItem
		var stage, itemErr sql.NullString
		var photoID sql.NullInt64
		var created, updated sql.NullString
		if err := rows.Scan(&it.ID, &it.TaskID, &it.Path, &it.State, &stage, &itemErr,
			&it.RetryCount, &photoID, &created, &updated); err != nil {
			return nil, err
		}
		it.Stage, it.Error = stage.String, itemErr.String
		it.PhotoID = photoID.Int64
		it.CreatedAt, it.UpdatedAt = parseImportTime(created), parseImportTime(updated)
		items = append(items, it)
	}
	return items, rows.Err()
}

// ListPendingImportTaskItems 返回任务里还没有处理完的文件，供 worker 顺序执行。
func (s *ImportTaskStore) ListPendingImportTaskItems(ctx context.Context, taskID string) ([]model.ImportTaskItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, path, state, stage, error, retry_count,
		photo_id, created_at, updated_at
		FROM import_task_items WHERE task_id=? AND state IN (?, ?) ORDER BY id`,
		taskID, model.ImportItemPending, model.ImportItemRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []model.ImportTaskItem{}
	for rows.Next() {
		var it model.ImportTaskItem
		var stage, itemErr sql.NullString
		var photoID sql.NullInt64
		var created, updated sql.NullString
		if err := rows.Scan(&it.ID, &it.TaskID, &it.Path, &it.State, &stage, &itemErr,
			&it.RetryCount, &photoID, &created, &updated); err != nil {
			return nil, err
		}
		it.Stage, it.Error = stage.String, itemErr.String
		it.PhotoID = photoID.Int64
		it.CreatedAt, it.UpdatedAt = parseImportTime(created), parseImportTime(updated)
		items = append(items, it)
	}
	return items, rows.Err()
}

// SaveImportTask 保存任务的进度和状态；隐藏位由 HideImportTask 单独维护。
func (s *ImportTaskStore) SaveImportTask(ctx context.Context, task model.ImportTask) error {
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
func (s *ImportTaskStore) SaveImportTaskItem(ctx context.Context, item model.ImportTaskItem) error {
	_, err := s.db.ExecContext(ctx, `UPDATE import_task_items SET state=?, stage=?, error=?,
		retry_count=?, photo_id=?, updated_at=? WHERE id=?`,
		item.State, nullable(item.Stage), nullable(item.Error), item.RetryCount,
		nullableID(item.PhotoID), time.Now().UTC(), item.ID)
	return err
}

// ResetFailedImportItems 把失败项改回 pending，用于重试；每项的 retry_count 加一。
func (s *ImportTaskStore) ResetFailedImportItems(ctx context.Context, taskID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE import_task_items
		SET state=?, error=NULL, retry_count=retry_count+1, updated_at=CURRENT_TIMESTAMP
		WHERE task_id=? AND state=?`, model.ImportItemPending, taskID, model.ImportItemFailed)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// IgnoreFailedImportItems 把失败项标记为跳过，只作用于本任务，不写全局忽略清单。
func (s *ImportTaskStore) IgnoreFailedImportItems(ctx context.Context, taskID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE import_task_items
		SET state=?, error=NULL, updated_at=CURRENT_TIMESTAMP
		WHERE task_id=? AND state=?`, model.ImportItemSkipped, taskID, model.ImportItemFailed)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CancelPendingImportItems 取消尚未结束的明细；已经入库的记忆保持不变。
func (s *ImportTaskStore) CancelPendingImportItems(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE import_task_items
		SET state=?, updated_at=CURRENT_TIMESTAMP
		WHERE task_id=? AND state IN (?, ?)`, model.ImportItemCanceled, taskID, model.ImportItemPending, model.ImportItemRunning)
	return err
}

// HideImportTask 只是把任务从列表里隐藏，不删除已入库的记忆或明细。
func (s *ImportTaskStore) HideImportTask(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE import_tasks SET hidden=1, updated_at=CURRENT_TIMESTAMP WHERE id=?", id)
	return err
}

// RecoverRunningImportTasks 在应用启动时把中断的任务重新排回队列。
func (s *ImportTaskStore) RecoverRunningImportTasks(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE import_tasks SET status=?, current_path=NULL, updated_at=CURRENT_TIMESTAMP
		WHERE status=?`, model.ImportTaskQueued, model.ImportTaskRunning); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE import_task_items SET state=?, updated_at=CURRENT_TIMESTAMP
		WHERE state=?`, model.ImportItemPending, model.ImportItemRunning); err != nil {
		return err
	}
	return tx.Commit()
}

// ErrImportTaskNotFound 表示任务 ID 不存在。
var ErrImportTaskNotFound = errors.New("ark/store: 导入任务不存在")
