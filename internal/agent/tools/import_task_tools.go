package tools

import (
	"fmt"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/service"
)

// ---------- 导入任务工具 ----------

func (t *Tools) buildImportTaskTools() ([]tool.Tool, error) {
	createImportTask, err := NewManagedFunc(functiontool.Config{
		Name:        ToolCreateImportTask,
		Description: "用户明确要求导入本地照片文件或文件夹时调用。单张照片也创建只含 1 个文件的任务。只创建任务并立即返回 task_id，不等待导入完成。paths 可以是用户明确说出的单张图片文件，也可以是用户确认或明确说出的文件夹。",
	}, writeMeta(), t.CreateImportTask)
	if err != nil {
		return nil, err
	}
	getImportTask, err := NewManagedFunc(functiontool.Config{
		Name:        ToolGetImportTask,
		Description: "按 task_id 查询导入任务的状态、进度、统计和最近失败项。",
	}, readOnlyMeta(), t.GetImportTask)
	if err != nil {
		return nil, err
	}
	listImportTasks, err := NewManagedFunc(functiontool.Config{
		Name:        ToolListImportTasks,
		Description: "列出最近的导入任务。用户问“我之前的导入怎么样了”时调用。",
	}, readOnlyMeta(), t.ListImportTasks)
	if err != nil {
		return nil, err
	}
	cancelImportTask, err := NewManagedFunc(functiontool.Config{
		Name:        ToolCancelImportTask,
		Description: "取消排队、运行或暂停中的导入任务；已入库的照片不会被删除。只在用户明确要求取消时调用。",
	}, writeMeta(), t.CancelImportTask)
	if err != nil {
		return nil, err
	}
	retryImportTask, err := NewManagedFunc(functiontool.Config{
		Name:        ToolRetryImportTask,
		Description: "重试导入任务的失败项；item_ids 为空表示重试全部失败项。",
	}, writeMeta(), t.RetryImportTask)
	if err != nil {
		return nil, err
	}
	return []tool.Tool{createImportTask, getImportTask, listImportTasks, cancelImportTask, retryImportTask}, nil
}

// CreateImportTaskArgs 是 create_import_task 的入参。
type CreateImportTaskArgs struct {
	Paths []string `json:"paths"`
	Title string   `json:"title,omitempty"`
}

// GetImportTaskArgs 是 get_import_task 的入参。
type GetImportTaskArgs struct {
	TaskID string `json:"task_id"`
}

// ListImportTasksArgs 是 list_import_tasks 的入参。
type ListImportTasksArgs struct {
	Limit int `json:"limit,omitempty"`
}

// CancelImportTaskArgs 是 cancel_import_task 的入参。
type CancelImportTaskArgs struct {
	TaskID string `json:"task_id"`
}

// RetryImportTaskArgs 是 retry_import_task 的入参。
type RetryImportTaskArgs struct {
	TaskID  string  `json:"task_id"`
	ItemIDs []int64 `json:"item_ids,omitempty"`
}

// ImportTaskOp 是取消导入任务的结果。
type ImportTaskOp struct {
	TaskID string `json:"taskId"`
	OK     bool   `json:"ok"`
	Status string `json:"status,omitempty"`
}

func importSummary(task service.ImportTask) ImportTaskSummary {
	return ImportTaskSummary{
		TaskID: task.ID, Title: task.Title, Status: task.Status,
		Total: task.Total, Done: task.Done, Success: task.Success, Failed: task.Failed,
	}
}

func (t *Tools) requireImports() error {
	if t == nil || t.imports == nil {
		return fmt.Errorf("%w：导入任务工具需要导入服务", ErrNotImplemented)
	}
	return nil
}

// CreateImportTask 创建任务后立即返回，不等待加工完成；sessionID 与 toolCallID 用于 GUI 回跳。
func (t *Tools) CreateImportTask(ctx agent.Context, args CreateImportTaskArgs) (ImportTaskSummary, error) {
	if err := t.requireImports(); err != nil {
		return ImportTaskSummary{}, err
	}
	paths := make([]string, 0, len(args.Paths))
	for _, p := range args.Paths {
		if strings.TrimSpace(p) != "" {
			paths = append(paths, strings.TrimSpace(p))
		}
	}
	if len(paths) == 0 {
		return ImportTaskSummary{}, fmt.Errorf("%w：paths 不能为空", ErrInvalidArgs)
	}
	task, err := t.imports.CreateImportTask(ctx, paths, service.ImportSource{
		Kind: "agent", SessionID: ctx.SessionID(), ToolCallID: ctx.FunctionCallID(),
	}, service.ImportOptions{})
	if err != nil {
		return ImportTaskSummary{}, err
	}
	summary := importSummary(task)
	summary.Message = "任务已创建，可在导入页查看进度和失败项。"
	return summary, nil
}

// GetImportTask 返回任务状态、统计和最近失败项。
func (t *Tools) GetImportTask(ctx agent.Context, args GetImportTaskArgs) (ImportTaskDetail, error) {
	if err := t.requireImports(); err != nil {
		return ImportTaskDetail{}, err
	}
	taskID := strings.TrimSpace(args.TaskID)
	if taskID == "" {
		return ImportTaskDetail{}, ErrInvalidArgs
	}
	task, items, err := t.imports.GetImportTask(ctx, taskID)
	if err != nil {
		return ImportTaskDetail{}, err
	}
	detail := ImportTaskDetail{
		ImportTaskSummary: importSummary(task),
		SourceKind:        task.SourceKind,
		SourceRef:         task.SourceRef,
		Skipped:           task.Skipped,
		CurrentPath:       task.CurrentPath,
		Error:             task.Error,
	}
	for _, item := range items {
		if item.State == model.ImportItemFailed && len(detail.RecentFailure) < 5 {
			detail.RecentFailure = append(detail.RecentFailure, ImportItemSummary{
				ID: item.ID, Path: item.Path, State: item.State, Error: item.Error,
			})
		}
	}
	return detail, nil
}

// ListImportTasks 返回最近的任务列表。
func (t *Tools) ListImportTasks(ctx agent.Context, args ListImportTasksArgs) ([]ImportTaskSummary, error) {
	if err := t.requireImports(); err != nil {
		return nil, err
	}
	limit := args.Limit
	if limit == 0 {
		limit = 10
	}
	if limit < 0 || limit > 50 {
		return nil, fmt.Errorf("%w：limit 应在 1 到 50 之间", ErrInvalidArgs)
	}
	tasks, err := t.imports.ListImportTasks(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ImportTaskSummary, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, importSummary(task))
	}
	return out, nil
}

// CancelImportTask 取消任务；已入库记忆保留。
func (t *Tools) CancelImportTask(ctx agent.Context, args CancelImportTaskArgs) (ImportTaskOp, error) {
	if err := t.requireImports(); err != nil {
		return ImportTaskOp{}, err
	}
	id := strings.TrimSpace(args.TaskID)
	if id == "" {
		return ImportTaskOp{}, ErrInvalidArgs
	}
	if err := t.imports.CancelImportTask(ctx, id); err != nil {
		return ImportTaskOp{}, err
	}
	return ImportTaskOp{TaskID: id, OK: true, Status: model.ImportTaskCanceled}, nil
}

// RetryImportTask 重试失败项；itemIDs 为空表示重试全部失败项。
func (t *Tools) RetryImportTask(ctx agent.Context, args RetryImportTaskArgs) (ImportTaskSummary, error) {
	if err := t.requireImports(); err != nil {
		return ImportTaskSummary{}, err
	}
	id := strings.TrimSpace(args.TaskID)
	if id == "" {
		return ImportTaskSummary{}, ErrInvalidArgs
	}
	if err := t.imports.RetryImportTask(ctx, id, args.ItemIDs); err != nil {
		return ImportTaskSummary{}, err
	}
	task, _, err := t.imports.GetImportTask(ctx, id)
	if err != nil {
		return ImportTaskSummary{}, err
	}
	summary := importSummary(task)
	summary.Message = "失败项已重新排队，可在导入页查看进度。"
	return summary, nil
}

// ImportItemSummary 是导入任务里单个文件的状态。
type ImportItemSummary struct {
	ID    int64  `json:"id"`
	Path  string `json:"path"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// ImportTaskSummary 是导入任务的概览。
type ImportTaskSummary struct {
	TaskID  string `json:"taskId"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Total   int    `json:"total"`
	Done    int    `json:"done"`
	Success int    `json:"success"`
	Failed  int    `json:"failed"`
	Message string `json:"message,omitempty"`
}

// ImportTaskDetail 是导入任务的详情。
type ImportTaskDetail struct {
	ImportTaskSummary
	SourceKind    string              `json:"sourceKind"`
	SourceRef     string              `json:"sourceRef,omitempty"`
	Skipped       int                 `json:"skipped"`
	CurrentPath   string              `json:"currentPath,omitempty"`
	Error         string              `json:"error,omitempty"`
	RecentFailure []ImportItemSummary `json:"recentFailures,omitempty"`
}
