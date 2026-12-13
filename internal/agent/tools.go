// Package agent 承载记忆检索工具，以及 adk-go 事件到 MyGo 事件的桥接。
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ark/internal/app"
	"ark/internal/sidecar"
	"ark/internal/store"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark/agent: 尚未实现（当前为框架骨架）")

// ErrInvalidArgs 表示模型给出的工具参数不合法。
//
// adk-go 的 openaimodel 发送 function tools 时关闭了 strict 参数校验且不可配置，
// 模型返回的参数只是"尽力而为"——每个工具都必须自己解析并校验入参，
// 遇到非法输入返回本错误，而不是 panic。
var ErrInvalidArgs = errors.New("ark/agent: 工具参数不合法")

// Embedder 把文本变成查询向量（由 sidecar 的 /embed 在线队列提供）。
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// QueryEmbedder 把 sidecar 客户端用作 Embedder：始终按查询优先级向量化，
// 也就是用户的提问会带上查询指令，并且优先于建库写入。
type QueryEmbedder struct {
	Client *sidecar.Client
}

// Embed 以查询优先级把文本变成向量。
func (q QueryEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return q.Client.Embed(ctx, texts, sidecar.PriorityQuery)
}

// searchMemoryLimit 是 search_memory 单次返回条数的上限。
const searchMemoryLimit = 50

// Tools 是暴露给对话模型的四个检索工具。它们的 Go 侧依赖是记忆库与嵌入服务。
type Tools struct {
	store   *store.Store
	embeder Embedder
	svc     *app.Service // 非空时才暴露导入任务工具
}

// NewTools 创建工具集。
func NewTools(st *store.Store, emb Embedder) *Tools { return &Tools{store: st, embeder: emb} }

// NewToolsWithService 创建带导入任务能力的工具集。
func NewToolsWithService(st *store.Store, emb Embedder, svc *app.Service) *Tools {
	return &Tools{store: st, embeder: emb, svc: svc}
}

// SearchMemoryArgs 是 search_memory 的入参。
type SearchMemoryArgs struct {
	Query string `json:"query"`           // 用户的检索意图，自然语言
	Limit int    `json:"limit,omitempty"` // 返回条数上限，缺省 10
}

// SearchMemory 做一次语义向量检索：问句 → /embed → sqlite-vec KNN → 记忆条目。
// 入参以原始 JSON 传入，由本方法负责解析与校验。
func (t *Tools) SearchMemory(ctx context.Context, raw json.RawMessage) ([]store.Item, error) {
	var args SearchMemoryArgs
	if err := json.Unmarshal(raw, &args); err != nil || args.Query == "" {
		return nil, ErrInvalidArgs
	}
	limit := args.Limit
	if limit == 0 {
		limit = 10
	}
	if limit < 0 || limit > searchMemoryLimit {
		return nil, fmt.Errorf("%w：limit 应在 1 到 %d 之间，实际 %d", ErrInvalidArgs, searchMemoryLimit, args.Limit)
	}
	vectors, err := t.embeder.Embed(ctx, []string{args.Query})
	if err != nil {
		return nil, fmt.Errorf("问句向量化失败：%w", err)
	}
	if len(vectors) != 1 || len(vectors[0]) != store.EmbeddingDim {
		return nil, fmt.Errorf("ark/agent: 嵌入服务返回的向量应为 1 个 %d 维向量，实际得到 %d 个", store.EmbeddingDim, len(vectors))
	}
	return t.store.SearchMemoryRelevant(ctx, vectors[0], limit)
}

// QueryTimelineArgs 是 query_timeline 的入参（RFC 3339 时间）。
type QueryTimelineArgs struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// QueryTimeline 按时间范围查记忆。
func (t *Tools) QueryTimeline(ctx context.Context, raw json.RawMessage) ([]store.Item, error) {
	var args QueryTimelineArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, ErrInvalidArgs
	}
	start, err := time.Parse(time.RFC3339, strings.TrimSpace(args.Start))
	if err != nil {
		return nil, fmt.Errorf("%w：start 应为 RFC 3339 时间：%q", ErrInvalidArgs, args.Start)
	}
	end, err := time.Parse(time.RFC3339, strings.TrimSpace(args.End))
	if err != nil {
		return nil, fmt.Errorf("%w：end 应为 RFC 3339 时间：%q", ErrInvalidArgs, args.End)
	}
	if start.After(end) {
		return nil, fmt.Errorf("%w：start 不能晚于 end", ErrInvalidArgs)
	}
	return t.store.QueryTimeline(ctx, start, end)
}

// QueryPlacesArgs 是 query_places 的入参（WGS84 经纬度包围盒）。
type QueryPlacesArgs struct {
	MinLat float64 `json:"minLat"`
	MinLng float64 `json:"minLng"`
	MaxLat float64 `json:"maxLat"`
	MaxLng float64 `json:"maxLng"`
}

// QueryPlaces 按地理范围查足迹。
func (t *Tools) QueryPlaces(ctx context.Context, raw json.RawMessage) ([]store.Place, error) {
	return nil, ErrNotImplemented
}

// QueryPeopleArgs 是 query_people 的入参。
type QueryPeopleArgs struct {
	Name string `json:"name"` // 人物名称，如 "妈妈"
}

// QueryPeople 按人物查关联记忆。
func (t *Tools) QueryPeople(ctx context.Context, raw json.RawMessage) ([]store.Item, error) {
	var args QueryPeopleArgs
	if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Name) == "" {
		return nil, ErrInvalidArgs
	}
	return t.store.QueryPeople(ctx, strings.TrimSpace(args.Name))
}

// ---------- 导入任务工具 ----------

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
