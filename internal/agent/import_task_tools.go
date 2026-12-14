package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"ark/internal/app"
	"ark/internal/store"
)

// ---------- 导入任务工具 ----------

func (r *Runner) buildImportTaskTools() ([]tool.Tool, error) {
	create, err := functiontool.New(functiontool.Config{
		Name:        "create_import_task",
		Description: "用户明确要求导入本地照片文件或文件夹时调用。单张照片也创建只含 1 个文件的任务。只创建任务并立即返回 task_id，不等待导入完成。paths 可以是用户明确说出的单张图片文件，也可以是用户确认或明确说出的文件夹。",
	}, func(ctx agent.Context, args createImportTaskArgs) (importTaskSummary, error) {
		if len(args.Paths) == 0 {
			return importTaskSummary{}, ErrInvalidArgs
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return importTaskSummary{}, err
		}
		sessionID := ctx.SessionID()
		return r.tools.CreateImportTask(ctx, sessionID, ctx.FunctionCallID(), raw)
	})
	if err != nil {
		return nil, err
	}

	getTask, err := functiontool.New(functiontool.Config{
		Name:        "get_import_task",
		Description: "按 task_id 查询导入任务的状态、进度、统计和最近失败项。",
	}, func(ctx agent.Context, args getImportTaskArgs) (importTaskDetail, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			return importTaskDetail{}, err
		}
		return r.tools.GetImportTask(ctx, raw)
	})
	if err != nil {
		return nil, err
	}

	listTasks, err := functiontool.New(functiontool.Config{
		Name:        "list_import_tasks",
		Description: "列出最近的导入任务。用户问“我之前的导入怎么样了”时调用。",
	}, func(ctx agent.Context, args listImportTasksArgs) ([]importTaskSummary, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		return r.tools.ListImportTasks(ctx, raw)
	})
	if err != nil {
		return nil, err
	}

	cancelTask, err := functiontool.New(functiontool.Config{
		Name:        "cancel_import_task",
		Description: "取消排队、运行或暂停中的导入任务；已入库的照片不会被删除。只在用户明确要求取消时调用。",
	}, func(ctx agent.Context, args cancelImportTaskArgs) (importTaskOp, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			return importTaskOp{}, err
		}
		return r.tools.CancelImportTask(ctx, raw)
	})
	if err != nil {
		return nil, err
	}

	retryTask, err := functiontool.New(functiontool.Config{
		Name:        "retry_import_task",
		Description: "重试导入任务的失败项；item_ids 为空表示重试全部失败项。",
	}, func(ctx agent.Context, args retryImportTaskArgs) (importTaskSummary, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			return importTaskSummary{}, err
		}
		return r.tools.RetryImportTask(ctx, raw)
	})
	if err != nil {
		return nil, err
	}

	return []tool.Tool{create, getTask, listTasks, cancelTask, retryTask}, nil
}

type createImportTaskArgs struct {
	Paths []string `json:"paths"`
	Title string   `json:"title,omitempty"`
}

type getImportTaskArgs struct {
	TaskID string `json:"task_id"`
}

type listImportTasksArgs struct {
	Limit int `json:"limit,omitempty"`
}

type cancelImportTaskArgs struct {
	TaskID string `json:"task_id"`
}

type retryImportTaskArgs struct {
	TaskID  string  `json:"task_id"`
	ItemIDs []int64 `json:"item_ids,omitempty"`
}

type importTaskSummary struct {
	TaskID  string `json:"taskId"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Total   int    `json:"total"`
	Done    int    `json:"done"`
	Success int    `json:"success"`
	Failed  int    `json:"failed"`
	Message string `json:"message,omitempty"`
}

type importItemSummary struct {
	ID    int64  `json:"id"`
	Path  string `json:"path"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type importTaskDetail struct {
	importTaskSummary
	SourceKind    string              `json:"sourceKind"`
	SourceRef     string              `json:"sourceRef,omitempty"`
	Skipped       int                 `json:"skipped"`
	CurrentPath   string              `json:"currentPath,omitempty"`
	Error         string              `json:"error,omitempty"`
	RecentFailure []importItemSummary `json:"recentFailures,omitempty"`
}

type importTaskOp struct {
	TaskID string `json:"taskId"`
	OK     bool   `json:"ok"`
	Status string `json:"status,omitempty"`
}

func importSummary(task app.ImportTask) importTaskSummary {
	return importTaskSummary{
		TaskID: task.ID, Title: task.Title, Status: task.Status,
		Total: task.Total, Done: task.Done, Success: task.Success, Failed: task.Failed,
	}
}

func (t *Tools) requireService() error {
	if t == nil || t.svc == nil {
		return fmt.Errorf("%w：导入任务工具需要 Service", ErrNotImplemented)
	}
	return nil
}

// CreateImportTask 创建任务后立即返回，不等待加工完成；sessionID 与 toolCallID 用于 GUI 回跳。
func (t *Tools) CreateImportTask(ctx context.Context, sessionID, toolCallID string, raw json.RawMessage) (importTaskSummary, error) {
	if err := t.requireService(); err != nil {
		return importTaskSummary{}, err
	}
	var args createImportTaskArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return importTaskSummary{}, ErrInvalidArgs
	}
	paths := make([]string, 0, len(args.Paths))
	for _, p := range args.Paths {
		if strings.TrimSpace(p) != "" {
			paths = append(paths, strings.TrimSpace(p))
		}
	}
	if len(paths) == 0 {
		return importTaskSummary{}, fmt.Errorf("%w：paths 不能为空", ErrInvalidArgs)
	}
	task, err := t.svc.CreateImportTask(ctx, paths, app.ImportSource{
		Kind: "agent", SessionID: sessionID, ToolCallID: toolCallID,
	}, app.ImportOptions{})
	if err != nil {
		return importTaskSummary{}, err
	}
	summary := importSummary(task)
	summary.Message = "任务已创建，可在导入页查看进度和失败项。"
	return summary, nil
}

// GetImportTask 返回任务状态、统计和最近失败项。
func (t *Tools) GetImportTask(ctx context.Context, raw json.RawMessage) (importTaskDetail, error) {
	if err := t.requireService(); err != nil {
		return importTaskDetail{}, err
	}
	var args getImportTaskArgs
	if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.TaskID) == "" {
		return importTaskDetail{}, ErrInvalidArgs
	}
	task, items, err := t.svc.GetImportTask(ctx, strings.TrimSpace(args.TaskID))
	if err != nil {
		return importTaskDetail{}, err
	}
	detail := importTaskDetail{
		importTaskSummary: importSummary(task),
		SourceKind:        task.SourceKind,
		SourceRef:         task.SourceRef,
		Skipped:           task.Skipped,
		CurrentPath:       task.CurrentPath,
		Error:             task.Error,
	}
	for _, item := range items {
		if item.State == store.ImportItemFailed && len(detail.RecentFailure) < 5 {
			detail.RecentFailure = append(detail.RecentFailure, importItemSummary{
				ID: item.ID, Path: item.Path, State: item.State, Error: item.Error,
			})
		}
	}
	return detail, nil
}

// ListImportTasks 返回最近的任务列表。
func (t *Tools) ListImportTasks(ctx context.Context, raw json.RawMessage) ([]importTaskSummary, error) {
	if err := t.requireService(); err != nil {
		return nil, err
	}
	var args listImportTasksArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, ErrInvalidArgs
	}
	limit := args.Limit
	if limit == 0 {
		limit = 10
	}
	if limit < 0 || limit > 50 {
		return nil, fmt.Errorf("%w：limit 应在 1 到 50 之间", ErrInvalidArgs)
	}
	tasks, err := t.svc.ListImportTasks(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]importTaskSummary, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, importSummary(task))
	}
	return out, nil
}

// CancelImportTask 取消任务；已入库记忆保留。
func (t *Tools) CancelImportTask(ctx context.Context, raw json.RawMessage) (importTaskOp, error) {
	if err := t.requireService(); err != nil {
		return importTaskOp{}, err
	}
	var args cancelImportTaskArgs
	if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.TaskID) == "" {
		return importTaskOp{}, ErrInvalidArgs
	}
	id := strings.TrimSpace(args.TaskID)
	if err := t.svc.CancelImportTask(ctx, id); err != nil {
		return importTaskOp{}, err
	}
	return importTaskOp{TaskID: id, OK: true, Status: store.ImportTaskCanceled}, nil
}

// RetryImportTask 重试失败项；itemIDs 为空表示重试全部失败项。
func (t *Tools) RetryImportTask(ctx context.Context, raw json.RawMessage) (importTaskSummary, error) {
	if err := t.requireService(); err != nil {
		return importTaskSummary{}, err
	}
	var args retryImportTaskArgs
	if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.TaskID) == "" {
		return importTaskSummary{}, ErrInvalidArgs
	}
	id := strings.TrimSpace(args.TaskID)
	if err := t.svc.RetryImportTask(ctx, id, args.ItemIDs); err != nil {
		return importTaskSummary{}, err
	}
	task, _, err := t.svc.GetImportTask(ctx, id)
	if err != nil {
		return importTaskSummary{}, err
	}
	summary := importSummary(task)
	summary.Message = "失败项已重新排队，可在导入页查看进度。"
	return summary, nil
}
