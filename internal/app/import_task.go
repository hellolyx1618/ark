package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ark/internal/pipeline"
	"ark/internal/sidecar"
	"ark/internal/store"
)

// 任务与明细类型直接复用 Store 的定义，手动导入与 Agent 导入共用同一个 task_id 空间。
type (
	ImportTask     = store.ImportTask
	ImportTaskItem = store.ImportTaskItem
)

// 状态常量转发自 Store，避免 GUI 再依赖 store 包。
const (
	StoreTaskQueued    = store.ImportTaskQueued
	StoreTaskRunning   = store.ImportTaskRunning
	StoreTaskPaused    = store.ImportTaskPaused
	StoreTaskSucceeded = store.ImportTaskSucceeded
	StoreTaskPartial   = store.ImportTaskPartial
	StoreTaskFailed    = store.ImportTaskFailed
	StoreTaskCanceled  = store.ImportTaskCanceled

	StoreItemPending   = store.ImportItemPending
	StoreItemRunning   = store.ImportItemRunning
	StoreItemSucceeded = store.ImportItemSucceeded
	StoreItemFailed    = store.ImportItemFailed
	StoreItemSkipped   = store.ImportItemSkipped
	StoreItemCanceled  = store.ImportItemCanceled
)

// ImportSource 描述任务来源。agent 场景用 SessionID/ToolCallID 生成 source_ref 供 GUI 回跳。
type ImportSource struct {
	Kind       string // manual | agent
	SessionID  string
	ToolCallID string
}

// ImportOptions 是创建任务时的可选策略。
type ImportOptions struct {
	ReprocessExisting bool
	ModelOverrides    map[string]string
}

// ImportTaskEvent 是 Service 推给 GUI 的任务快照或明细变化。
type ImportTaskEvent struct {
	Type   string          `json:"type"` // snapshot | item | terminal
	TaskID string          `json:"taskId"`
	Task   *ImportTask     `json:"task,omitempty"`
	Item   *ImportTaskItem `json:"item,omitempty"`
}

// ImportService 是导入任务能力的契约；Service 实现它。
type ImportService interface {
	CreateImportTask(ctx context.Context, paths []string, source ImportSource, opts ImportOptions) (ImportTask, error)
	GetImportTask(ctx context.Context, id string) (ImportTask, []ImportTaskItem, error)
	ListImportTasks(ctx context.Context, limit int) ([]ImportTask, error)
	StartImportTask(ctx context.Context, id string) error
	PauseImportTask(ctx context.Context, id string) error
	ResumeImportTask(ctx context.Context, id string) error
	CancelImportTask(ctx context.Context, id string) error
	RetryImportTask(ctx context.Context, id string, itemIDs []int64) error
	HideImportTask(ctx context.Context, id string) error
	SubscribeImportTask(ctx context.Context, id string) (<-chan ImportTaskEvent, func(), error)
}

type importSubscription struct {
	ch   chan ImportTaskEvent
	done chan struct{}
}

type importTaskManager struct {
	store     *store.Store
	client    *sidecar.Client
	recluster func(context.Context) (store.ReclusterResult, error)

	mu          sync.Mutex
	runningID   string
	kickPending bool
	cancels     map[string]context.CancelFunc
	subs        map[string]map[uint64]*importSubscription
	nextSub     uint64
	lastEmit    map[string]time.Time
	lastDone    map[string]int
	lastState   map[string]string
}

func newImportTaskManager(st *store.Store, client *sidecar.Client, recluster func(context.Context) (store.ReclusterResult, error)) *importTaskManager {
	m := &importTaskManager{
		store:     st,
		client:    client,
		recluster: recluster,
		cancels:   make(map[string]context.CancelFunc),
		subs:      make(map[string]map[uint64]*importSubscription),
		lastEmit:  make(map[string]time.Time),
		lastDone:  make(map[string]int),
		lastState: make(map[string]string),
	}
	if err := st.RecoverRunningImportTasks(context.Background()); err == nil {
		m.kick()
	}
	return m
}

// Close 取消正在执行的任务并关闭所有订阅。应用退出时可以安全调用多次。
func (m *importTaskManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	for id, cancel := range m.cancels {
		cancel()
		delete(m.cancels, id)
	}
	for _, byID := range m.subs {
		for _, sub := range byID {
			close(sub.done)
		}
	}
	m.subs = make(map[string]map[uint64]*importSubscription)
	m.runningID = ""
	m.mu.Unlock()
}

var imageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".heic": true, ".heif": true,
	".webp": true, ".gif": true, ".bmp": true, ".tif": true, ".tiff": true,
}

func expandImportPath(raw string) (string, error) {
	// 路径来自用户明确选择的文件夹，或 Agent 转述的用户明确路径；这里只规范化后 Stat，
	// 不拼接任何不受信任的子路径，目录遍历交给 Clean 消除，读取仍受本机文件权限约束。
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("路径不能为空")
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		raw = filepath.Join(home, strings.TrimPrefix(raw, "~/"))
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if _, err := os.Stat(abs); err != nil {
		return "", fmt.Errorf("路径不存在或不可读：%s：%w", raw, err)
	}
	return abs, nil
}

// collectImportFiles 把用户选择的文件夹展开为图片文件；直接选中的图片也可以使用。
func collectImportFiles(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("没有选择要导入的文件夹")
	}
	seen := map[string]bool{}
	for _, raw := range paths {
		path, err := expandImportPath(raw)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			if imageExts[strings.ToLower(filepath.Ext(path))] {
				seen[path] = true
			}
			continue
		}
		err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != path && strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if imageExts[strings.ToLower(filepath.Ext(p))] {
				seen[p] = true
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("扫描文件夹 %s：%w", path, err)
		}
	}
	files := make([]string, 0, len(seen))
	for path := range seen {
		files = append(files, path)
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, errors.New("所选文件夹里没有找到支持的图片")
	}
	return files, nil
}

func newImportTaskID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "t_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return "t_" + strconv.FormatInt(time.Now().UnixNano(), 36) + "_" + hex.EncodeToString(b)
}

func importTaskTitle(paths []string) string {
	if len(paths) == 0 {
		return "新的导入"
	}
	name := filepath.Base(paths[0])
	if len(paths) > 1 {
		return name + " 等 " + strconv.Itoa(len(paths)) + " 项"
	}
	return name
}

func sourceRef(src ImportSource) string {
	switch src.Kind {
	case "agent":
		if src.SessionID != "" && src.ToolCallID != "" {
			return src.SessionID + ":" + src.ToolCallID
		}
		return src.SessionID
	default:
		return ""
	}
}

// CreateImportTask 创建并立即排队任务；扫描文件夹是同步的，实际加工在后台 worker 里进行。
func (m *importTaskManager) CreateImportTask(ctx context.Context, paths []string, source ImportSource, opts ImportOptions) (ImportTask, error) {
	files, err := collectImportFiles(paths)
	if err != nil {
		return ImportTask{}, err
	}
	kind := source.Kind
	if kind == "" {
		kind = "manual"
	}
	options, _ := json.Marshal(opts)
	items := make([]ImportTaskItem, 0, len(files))
	for _, path := range files {
		items = append(items, ImportTaskItem{Path: path})
	}
	task, err := m.store.CreateImportTask(ctx, ImportTask{
		ID:          newImportTaskID(),
		Title:       importTaskTitle(paths),
		SourceKind:  kind,
		SourceRef:   sourceRef(source),
		Paths:       paths,
		Status:      store.ImportTaskQueued,
		OptionsJSON: string(options),
	}, items)
	if err != nil {
		return ImportTask{}, err
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: task.ID, Task: taskSnapshot(task)})
	m.kick()
	return task, nil
}

func (m *importTaskManager) GetImportTask(ctx context.Context, id string) (ImportTask, []ImportTaskItem, error) {
	task, err := m.store.GetImportTask(ctx, id)
	if err != nil {
		return ImportTask{}, nil, err
	}
	items, err := m.store.ListImportTaskItems(ctx, id)
	return task, items, err
}

func (m *importTaskManager) ListImportTasks(ctx context.Context, limit int) ([]ImportTask, error) {
	return m.store.ListImportTasks(ctx, limit)
}

func (m *importTaskManager) StartImportTask(ctx context.Context, id string) error {
	task, err := m.store.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status != store.ImportTaskQueued {
		return fmt.Errorf("任务 %s 当前状态 %s 不能开始", id, task.Status)
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: id, Task: taskSnapshot(task)})
	m.kick()
	return nil
}

func (m *importTaskManager) PauseImportTask(ctx context.Context, id string) error {
	task, err := m.store.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status != store.ImportTaskRunning {
		return fmt.Errorf("任务 %s 当前状态 %s 不能暂停", id, task.Status)
	}
	task.Status = store.ImportTaskPaused
	if err := m.store.SaveImportTask(ctx, task); err != nil {
		return err
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: id, Task: taskSnapshot(task)})
	return nil
}

func (m *importTaskManager) ResumeImportTask(ctx context.Context, id string) error {
	task, err := m.store.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status != store.ImportTaskPaused {
		return fmt.Errorf("任务 %s 当前状态 %s 不能继续", id, task.Status)
	}
	task.Status = store.ImportTaskQueued
	if err := m.store.SaveImportTask(ctx, task); err != nil {
		return err
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: id, Task: taskSnapshot(task)})
	m.kick()
	return nil
}

func (m *importTaskManager) CancelImportTask(ctx context.Context, id string) error {
	task, err := m.store.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	switch task.Status {
	case store.ImportTaskQueued, store.ImportTaskRunning, store.ImportTaskPaused:
	default:
		return fmt.Errorf("任务 %s 当前状态 %s 不能取消", id, task.Status)
	}
	m.mu.Lock()
	cancel := m.cancels[id]
	if cancel != nil {
		cancel()
	}
	m.mu.Unlock()
	if err := m.store.CancelPendingImportItems(ctx, id); err != nil {
		return err
	}
	task.Status = store.ImportTaskCanceled
	task.CurrentPath = ""
	task.FinishedAt = time.Now().UTC()
	if err := m.store.SaveImportTask(ctx, task); err != nil {
		return err
	}
	m.publish(ImportTaskEvent{Type: "terminal", TaskID: id, Task: taskSnapshot(task)})
	m.kick()
	return nil
}

func (m *importTaskManager) RetryImportTask(ctx context.Context, id string, itemIDs []int64) error {
	task, err := m.store.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status != store.ImportTaskFailed && task.Status != store.ImportTaskPartial {
		return fmt.Errorf("任务 %s 当前状态 %s 没有可重试的失败项", id, task.Status)
	}
	if len(itemIDs) > 0 {
		items, err := m.store.ListImportTaskItems(ctx, id)
		if err != nil {
			return err
		}
		byID := make(map[int64]ImportTaskItem, len(items))
		for _, it := range items {
			byID[it.ID] = it
		}
		for _, itemID := range itemIDs {
			it, ok := byID[itemID]
			if !ok || it.State != store.ImportItemFailed {
				continue
			}
			it.State, it.Error, it.RetryCount = store.ImportItemPending, "", it.RetryCount+1
			if err := m.store.SaveImportTaskItem(ctx, it); err != nil {
				return err
			}
		}
	} else if _, err := m.store.ResetFailedImportItems(ctx, id); err != nil {
		return err
	}
	if err := m.refreshTaskCounts(ctx, &task); err != nil {
		return err
	}
	task.Status = store.ImportTaskQueued
	task.Error, task.FinishedAt = "", time.Time{}
	if err := m.store.SaveImportTask(ctx, task); err != nil {
		return err
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: id, Task: taskSnapshot(task)})
	m.kick()
	return nil
}

func (m *importTaskManager) HideImportTask(ctx context.Context, id string) error {
	return m.store.HideImportTask(ctx, id)
}

// SubscribeImportTask 订阅任务快照。id 为空表示订阅所有任务。
func (m *importTaskManager) SubscribeImportTask(ctx context.Context, id string) (<-chan ImportTaskEvent, func(), error) {
	sub := &importSubscription{ch: make(chan ImportTaskEvent, 32), done: make(chan struct{})}
	m.mu.Lock()
	if m.subs[id] == nil {
		m.subs[id] = make(map[uint64]*importSubscription)
	}
	n := m.nextSub
	m.nextSub++
	m.subs[id][n] = sub
	m.mu.Unlock()
	unsubscribe := func() {
		m.mu.Lock()
		if byID := m.subs[id]; byID != nil {
			if _, ok := byID[n]; ok {
				delete(byID, n)
				close(sub.done)
			}
			if len(byID) == 0 {
				delete(m.subs, id)
			}
		}
		m.mu.Unlock()
	}
	go func() {
		select {
		case <-ctx.Done():
			unsubscribe()
		case <-sub.done:
		}
	}()
	return sub.ch, unsubscribe, nil
}

func taskSnapshot(t ImportTask) *ImportTask {
	out := t
	out.Paths = append([]string(nil), t.Paths...)
	return &out
}

func itemSnapshot(it ImportTaskItem) *ImportTaskItem {
	out := it
	return &out
}

func (m *importTaskManager) publish(ev ImportTaskEvent) {
	if ev.Task == nil && ev.TaskID != "" {
		if task, err := m.store.GetImportTask(context.Background(), ev.TaskID); err == nil {
			ev.Task = &task
		}
	}
	m.mu.Lock()
	now := time.Now()
	last := m.lastEmit[ev.TaskID]
	state := ""
	if ev.Task != nil {
		state = ev.Task.Status
	}
	terminal := ev.Type == "terminal" || state != m.lastState[ev.TaskID]
	changed := ev.Task != nil && ev.Task.Done != m.lastDone[ev.TaskID]
	if !terminal && now.Sub(last) < 100*time.Millisecond && !changed {
		m.mu.Unlock()
		return
	}
	if ev.Task != nil {
		m.lastEmit[ev.TaskID], m.lastDone[ev.TaskID], m.lastState[ev.TaskID] = now, ev.Task.Done, state
	}
	targets := make([]chan ImportTaskEvent, 0)
	for _, key := range []string{ev.TaskID, ""} {
		for _, sub := range m.subs[key] {
			targets = append(targets, sub.ch)
		}
	}
	m.mu.Unlock()
	for _, ch := range targets {
		select {
		case ch <- ev:
		default: // GUI 慢时丢掉旧快照；下一次变化会带上最新状态。
		}
	}
}

// kick 启动一个空闲 worker；同时只允许一个任务处于 running。
func (m *importTaskManager) kick() {
	m.mu.Lock()
	if m.runningID != "" {
		// worker 正在退出，退出时会再次 kick；记住这次请求，避免竞态丢任务。
		m.kickPending = true
		m.mu.Unlock()
		return
	}
	m.kickPending = false
	tasks, err := m.store.ListImportTasks(context.Background(), 0)
	if err != nil {
		m.mu.Unlock()
		return
	}
	var next *ImportTask
	for i := range tasks {
		if tasks[i].Status == store.ImportTaskQueued {
			next = &tasks[i]
			break
		}
	}
	if next == nil {
		m.mu.Unlock()
		return
	}
	m.runningID = next.ID
	m.mu.Unlock()
	go m.run(next.ID)
}

func (m *importTaskManager) run(taskID string) {
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.cancels[taskID] = cancel
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.cancels, taskID)
		if m.runningID == taskID {
			m.runningID = ""
		}
		m.mu.Unlock()
		m.kick()
	}()

	task, err := m.store.GetImportTask(ctx, taskID)
	if err != nil {
		return
	}
	task.Status, task.Error = store.ImportTaskRunning, ""
	if task.StartedAt.IsZero() {
		task.StartedAt = time.Now().UTC()
	}
	if err := m.store.SaveImportTask(ctx, task); err != nil {
		return
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: taskID, Task: taskSnapshot(task)})

	items, err := m.store.ListPendingImportTaskItems(ctx, taskID)
	if err != nil {
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		current, err := m.store.GetImportTask(ctx, taskID)
		if err != nil || current.Status == store.ImportTaskPaused || current.Status == store.ImportTaskCanceled {
			break
		}
		item.State, item.Stage, item.Error = store.ImportItemRunning, "scan", ""
		if err := m.store.SaveImportTaskItem(ctx, item); err != nil {
			break
		}
		task.CurrentPath = item.Path
		if err := m.store.SaveImportTask(ctx, task); err != nil {
			break
		}
		m.publish(ImportTaskEvent{Type: "item", TaskID: taskID, Task: taskSnapshot(task), Item: itemSnapshot(item)})

		item = m.processImportItem(ctx, taskID, item)
		if err := m.store.SaveImportTaskItem(ctx, item); err != nil {
			break
		}
		if errors.Is(ctx.Err(), context.Canceled) || item.State == store.ImportItemCanceled {
			break
		}
		if err := m.refreshTaskCounts(ctx, &task); err != nil {
			break
		}
		task.CurrentPath = ""
		if err := m.store.SaveImportTask(ctx, task); err != nil {
			break
		}
		m.publish(ImportTaskEvent{Type: "item", TaskID: taskID, Task: taskSnapshot(task), Item: itemSnapshot(item)})
	}

	final, err := m.store.GetImportTask(ctx, taskID)
	if err != nil {
		return
	}
	switch final.Status {
	case store.ImportTaskCanceled, store.ImportTaskPaused:
	default:
		if err := m.refreshTaskCounts(ctx, &final); err != nil {
			return
		}
		final.Status = m.finishStatus(final)
		final.CurrentPath = ""
		final.FinishedAt = time.Now().UTC()
		if err := m.store.SaveImportTask(ctx, final); err != nil {
			return
		}
		if final.Success > 0 {
			_, _ = m.reclusterFaces(ctx)
		}
	}
	m.publish(ImportTaskEvent{Type: "terminal", TaskID: taskID, Task: taskSnapshot(final)})
}

func (m *importTaskManager) processImportItem(ctx context.Context, taskID string, item ImportTaskItem) ImportTaskItem {
	seen, err := m.store.HasOriginPath(ctx, item.Path)
	switch {
	case err != nil:
		item.State, item.Error = store.ImportItemFailed, err.Error()
	case seen:
		item.State, item.Stage, item.Error = store.ImportItemSkipped, "store", ""
	case ctx.Err() != nil:
		item.State, item.Stage = store.ImportItemCanceled, ""
	default:
		result, err := pipeline.ProcessPhoto(ctx, m.store, m.client, pipeline.Photo{
			Path: item.Path, TaskID: taskID, ItemID: item.ID,
		})
		switch {
		case err == nil:
			item.State, item.Stage = store.ImportItemSucceeded, "store"
			item.MemoryItemID, item.Error = result.ID, ""
		case errors.Is(err, sidecar.ErrUnavailable):
			item.State, item.Error = store.ImportItemFailed, err.Error()
			task, taskErr := m.store.GetImportTask(ctx, taskID)
			if taskErr == nil {
				task.Error = err.Error()
				_ = m.store.SaveImportTask(ctx, task)
			}
			_ = m.store.CancelPendingImportItems(ctx, taskID)
			return item
		case ctx.Err() != nil:
			item.State, item.Stage = store.ImportItemCanceled, ""
		default:
			item.State, item.Error = store.ImportItemFailed, err.Error()
		}
	}
	return item
}

func (m *importTaskManager) refreshTaskCounts(ctx context.Context, task *ImportTask) error {
	items, err := m.store.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		return err
	}
	task.Total, task.Done, task.Success, task.Failed, task.Skipped = len(items), 0, 0, 0, 0
	for _, item := range items {
		switch item.State {
		case store.ImportItemSucceeded:
			task.Success++
			task.Done++
		case store.ImportItemFailed:
			task.Failed++
			task.Done++
		case store.ImportItemSkipped:
			task.Skipped++
			task.Done++
		}
	}
	return nil
}

func (m *importTaskManager) finishStatus(task ImportTask) string {
	if task.Failed == 0 {
		return store.ImportTaskSucceeded
	}
	if task.Success == 0 && task.Skipped == 0 {
		return store.ImportTaskFailed
	}
	return store.ImportTaskPartial
}

func (m *importTaskManager) reclusterFaces(ctx context.Context) (store.ReclusterResult, error) {
	// 复用 Service 的聚类实现；一批任务只做一次全库聚类。
	if m.recluster == nil {
		return store.ReclusterResult{}, nil
	}
	return m.recluster(ctx)
}

// ---------- Service 对外的导入任务 API ----------

var _ ImportService = (*Service)(nil)

// CreateImportTask 创建导入任务并立即排队，不等待加工完成。
func (s *Service) CreateImportTask(ctx context.Context, paths []string, source ImportSource, opts ImportOptions) (ImportTask, error) {
	return s.tasks.CreateImportTask(ctx, paths, source, opts)
}

// GetImportTask 返回任务快照和全部明细。
func (s *Service) GetImportTask(ctx context.Context, id string) (ImportTask, []ImportTaskItem, error) {
	return s.tasks.GetImportTask(ctx, id)
}

// ListImportTasks 返回最近的导入任务。
func (s *Service) ListImportTasks(ctx context.Context, limit int) ([]ImportTask, error) {
	return s.tasks.ListImportTasks(ctx, limit)
}

// StartImportTask 让排队任务进入调度队列。
func (s *Service) StartImportTask(ctx context.Context, id string) error {
	return s.tasks.StartImportTask(ctx, id)
}

// PauseImportTask 暂停运行中的任务；当前文件处理完后停止取下一项。
func (s *Service) PauseImportTask(ctx context.Context, id string) error {
	return s.tasks.PauseImportTask(ctx, id)
}

// ResumeImportTask 继续已暂停的任务。
func (s *Service) ResumeImportTask(ctx context.Context, id string) error {
	return s.tasks.ResumeImportTask(ctx, id)
}

// CancelImportTask 取消排队、运行或暂停的任务；已入库记忆保留。
func (s *Service) CancelImportTask(ctx context.Context, id string) error {
	return s.tasks.CancelImportTask(ctx, id)
}

// RetryImportTask 重试失败项；itemIDs 为空表示重试全部失败项。
func (s *Service) RetryImportTask(ctx context.Context, id string, itemIDs []int64) error {
	return s.tasks.RetryImportTask(ctx, id, itemIDs)
}

// IgnoreFailedImportItems 把本任务的失败项标成跳过，不写全局忽略清单。
func (s *Service) IgnoreFailedImportItems(ctx context.Context, id string) (int64, error) {
	n, err := s.store.IgnoreFailedImportItems(ctx, id)
	if err != nil {
		return 0, err
	}
	task, err := s.store.GetImportTask(ctx, id)
	if err == nil {
		if refreshErr := s.tasks.refreshTaskCounts(ctx, &task); refreshErr == nil {
			if task.Failed == 0 {
				task.Status, task.FinishedAt = store.ImportTaskSucceeded, time.Now().UTC()
			}
			_ = s.store.SaveImportTask(ctx, task)
			s.tasks.publish(ImportTaskEvent{Type: "terminal", TaskID: id, Task: taskSnapshot(task)})
		}
	}
	return n, nil
}

// HideImportTask 从任务列表隐藏记录，不删除记忆。
func (s *Service) HideImportTask(ctx context.Context, id string) error {
	return s.tasks.HideImportTask(ctx, id)
}

// SubscribeImportTask 订阅任务快照。id 为空表示订阅所有任务。
func (s *Service) SubscribeImportTask(ctx context.Context, id string) (<-chan ImportTaskEvent, func(), error) {
	return s.tasks.SubscribeImportTask(ctx, id)
}

// Close 取消正在执行的导入并关闭订阅；可安全重复调用。
func (s *Service) Close() { s.tasks.Close() }
