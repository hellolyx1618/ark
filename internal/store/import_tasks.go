package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/utils"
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

func scanImportTask(row rowScanner) (domain.ImportTask, error) {
	var t domain.ImportTask
	var sourceRef, currentPath, optionsJSON, taskErr sql.NullString
	var pathsJSON string
	var hidden int
	var created, started, finished, updated sql.NullInt64
	err := row.Scan(&t.ID, &t.Title, &t.SourceKind, &sourceRef, &pathsJSON, &t.Status,
		&t.Total, &t.Done, &t.Success, &t.Failed, &t.Skipped, &currentPath,
		&optionsJSON, &taskErr, &hidden, &created, &started, &finished, &updated)
	if err != nil {
		return domain.ImportTask{}, err
	}
	if err := json.Unmarshal([]byte(pathsJSON), &t.Paths); err != nil {
		return domain.ImportTask{}, fmt.Errorf("ark/store: 任务 %s 的路径不是 JSON 数组：%w", t.ID, err)
	}
	t.SourceRef, t.CurrentPath, t.OptionsJSON, t.Error = sourceRef.String, currentPath.String, optionsJSON.String, taskErr.String
	t.Hidden = hidden != 0
	t.CreatedAt, t.StartedAt = timeFromNullMillis(created), timeFromNullMillis(started)
	t.FinishedAt, t.UpdatedAt = timeFromNullMillis(finished), timeFromNullMillis(updated)
	return t, nil
}

func nullableID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// CreateImportTask 在一个事务里写入任务和它所有文件的明细。
func (s *ImportTaskStore) CreateImportTask(ctx context.Context, task domain.ImportTask, items []domain.ImportTaskItem) (domain.ImportTask, error) {
	paths, err := json.Marshal(task.Paths)
	if err != nil {
		return domain.ImportTask{}, err
	}
	options := strings.TrimSpace(task.OptionsJSON)
	if options == "" {
		options = "{}"
	}
	now := utils.Now()
	if task.Status == "" {
		task.Status = domain.ImportTaskQueued
	}
	if task.SourceKind == "" {
		task.SourceKind = "manual"
	}
	task.CreatedAt, task.UpdatedAt = now, now
	task.Total, task.Done, task.Success, task.Failed, task.Skipped = len(items), 0, 0, 0, 0

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.ImportTask{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO import_tasks
		(id, title, source_kind, source_ref, paths_json, status, total, done, success, failed, skipped,
		 current_path, options_json, error, hidden, created_at, started_at, finished_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		task.ID, task.Title, task.SourceKind, nullable(task.SourceRef), string(paths), task.Status,
		task.Total, task.Done, task.Success, task.Failed, task.Skipped,
		nullable(task.CurrentPath), options, nullable(task.Error), 0,
		utils.ToMillis(task.CreatedAt), nullMillis(task.StartedAt), nullMillis(task.FinishedAt), utils.ToMillis(task.UpdatedAt))
	if err != nil {
		return domain.ImportTask{}, fmt.Errorf("ark/store: 创建导入任务：%w", err)
	}
	for i := range items {
		res, err := tx.ExecContext(ctx, `INSERT INTO import_task_items
			(task_id, path, state, stage, error, retry_count, photo_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			task.ID, items[i].Path, domain.ImportItemPending, "", "", 0, nil, utils.ToMillis(now), utils.ToMillis(now))
		if err != nil {
			return domain.ImportTask{}, fmt.Errorf("ark/store: 写入导入明细：%w", err)
		}
		items[i].ID, err = res.LastInsertId()
		if err != nil {
			return domain.ImportTask{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.ImportTask{}, err
	}
	return task, nil
}

// GetImportTask 按 ID 读取一个任务。
func (s *ImportTaskStore) GetImportTask(ctx context.Context, id string) (domain.ImportTask, error) {
	return scanImportTask(s.db.QueryRowContext(ctx,
		"SELECT "+importTaskColumns+" FROM import_tasks WHERE id=?", id))
}

// ListImportTasks 返回未隐藏的任务，新建的排在前面。limit<=0 表示不限制。
func (s *ImportTaskStore) ListImportTasks(ctx context.Context, limit int) ([]domain.ImportTask, error) {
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
	tasks := []domain.ImportTask{}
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
func (s *ImportTaskStore) ListImportTaskItems(ctx context.Context, taskID string) ([]domain.ImportTaskItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, path, state, stage, error, retry_count,
		photo_id, created_at, updated_at
		FROM import_task_items WHERE task_id=? ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.ImportTaskItem{}
	for rows.Next() {
		var it domain.ImportTaskItem
		var stage, itemErr sql.NullString
		var photoID sql.NullInt64
		var created, updated sql.NullInt64
		if err := rows.Scan(&it.ID, &it.TaskID, &it.Path, &it.State, &stage, &itemErr,
			&it.RetryCount, &photoID, &created, &updated); err != nil {
			return nil, err
		}
		it.Stage, it.Error = stage.String, itemErr.String
		it.PhotoID = photoID.Int64
		it.CreatedAt, it.UpdatedAt = timeFromNullMillis(created), timeFromNullMillis(updated)
		items = append(items, it)
	}
	return items, rows.Err()
}

// ListPendingImportTaskItems 返回任务里还没有处理完的文件，供 worker 顺序执行。
func (s *ImportTaskStore) ListPendingImportTaskItems(ctx context.Context, taskID string) ([]domain.ImportTaskItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, task_id, path, state, stage, error, retry_count,
		photo_id, created_at, updated_at
		FROM import_task_items WHERE task_id=? AND state IN (?, ?) ORDER BY id`,
		taskID, domain.ImportItemPending, domain.ImportItemRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.ImportTaskItem{}
	for rows.Next() {
		var it domain.ImportTaskItem
		var stage, itemErr sql.NullString
		var photoID sql.NullInt64
		var created, updated sql.NullInt64
		if err := rows.Scan(&it.ID, &it.TaskID, &it.Path, &it.State, &stage, &itemErr,
			&it.RetryCount, &photoID, &created, &updated); err != nil {
			return nil, err
		}
		it.Stage, it.Error = stage.String, itemErr.String
		it.PhotoID = photoID.Int64
		it.CreatedAt, it.UpdatedAt = timeFromNullMillis(created), timeFromNullMillis(updated)
		items = append(items, it)
	}
	return items, rows.Err()
}

// SaveImportTask 保存任务的进度和状态；隐藏位由 HideImportTask 单独维护。
func (s *ImportTaskStore) SaveImportTask(ctx context.Context, task domain.ImportTask) error {
	if task.Done > task.Total {
		task.Done = task.Total
	}
	_, err := s.db.ExecContext(ctx, `UPDATE import_tasks SET status=?, total=?, done=?, success=?, failed=?,
		skipped=?, current_path=?, error=?, started_at=?, finished_at=?, updated_at=? WHERE id=?`,
		task.Status, task.Total, task.Done, task.Success, task.Failed, task.Skipped,
		nullable(task.CurrentPath), nullable(task.Error), nullMillis(task.StartedAt),
		nullMillis(task.FinishedAt), utils.NowMillis(), task.ID)
	return err
}

// SaveImportTaskItem 保存一个文件的处理结果。
func (s *ImportTaskStore) SaveImportTaskItem(ctx context.Context, item domain.ImportTaskItem) error {
	_, err := s.db.ExecContext(ctx, `UPDATE import_task_items SET path=?, state=?, stage=?, error=?,
		retry_count=?, photo_id=?, updated_at=? WHERE id=?`,
		item.Path, item.State, nullable(item.Stage), nullable(item.Error), item.RetryCount,
		nullableID(item.PhotoID), utils.NowMillis(), item.ID)
	return err
}

// ResetFailedImportItems 把失败项改回 pending，用于重试；每项的 retry_count 加一。
func (s *ImportTaskStore) ResetFailedImportItems(ctx context.Context, taskID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE import_task_items
		SET state=?, error=NULL, retry_count=retry_count+1, updated_at=?
		WHERE task_id=? AND state=?`, domain.ImportItemPending, utils.NowMillis(), taskID, domain.ImportItemFailed)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// IgnoreFailedImportItems 把失败项标记为跳过，只作用于本任务，不写全局忽略清单。
func (s *ImportTaskStore) IgnoreFailedImportItems(ctx context.Context, taskID string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE import_task_items
		SET state=?, error=NULL, updated_at=?
		WHERE task_id=? AND state=?`, domain.ImportItemSkipped, utils.NowMillis(), taskID, domain.ImportItemFailed)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CancelPendingImportItems 取消尚未结束的明细；已经入库的记忆保持不变。
func (s *ImportTaskStore) CancelPendingImportItems(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE import_task_items
		SET state=?, updated_at=?
		WHERE task_id=? AND state IN (?, ?)`, domain.ImportItemCanceled, utils.NowMillis(), taskID, domain.ImportItemPending, domain.ImportItemRunning)
	return err
}

// HideImportTask 只是把任务从列表里隐藏，不删除已入库的记忆或明细。
func (s *ImportTaskStore) HideImportTask(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE import_tasks SET hidden=1, updated_at=? WHERE id=?", utils.NowMillis(), id)
	return err
}

// RecoverRunningImportTasks 在应用启动时把中断的任务重新排回队列。
func (s *ImportTaskStore) RecoverRunningImportTasks(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE import_tasks SET status=?, current_path=NULL, updated_at=?
		WHERE status=?`, domain.ImportTaskQueued, utils.NowMillis(), domain.ImportTaskRunning); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE import_task_items SET state=?, updated_at=?
		WHERE state=?`, domain.ImportItemPending, utils.NowMillis(), domain.ImportItemRunning); err != nil {
		return err
	}
	return tx.Commit()
}

// ErrImportTaskNotFound 表示任务 ID 不存在。
var ErrImportTaskNotFound = errors.New("ark/store: 导入任务不存在")
