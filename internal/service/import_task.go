package service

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
	"sync/atomic"
	"time"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/pipeline"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
)

// 任务与明细类型直接复用 Store 的定义，手动导入与 Agent 导入共用同一个 task_id 空间。
type (
	ImportTask     = domain.ImportTask
	ImportTaskItem = domain.ImportTaskItem
)

// 状态常量转发自 Store，避免 GUI 再依赖 store 包。
const (
	StoreTaskQueued    = domain.ImportTaskQueued
	StoreTaskRunning   = domain.ImportTaskRunning
	StoreTaskPaused    = domain.ImportTaskPaused
	StoreTaskSucceeded = domain.ImportTaskSucceeded
	StoreTaskPartial   = domain.ImportTaskPartial
	StoreTaskFailed    = domain.ImportTaskFailed
	StoreTaskCanceled  = domain.ImportTaskCanceled

	StoreItemPending   = domain.ImportItemPending
	StoreItemRunning   = domain.ImportItemRunning
	StoreItemSucceeded = domain.ImportItemSucceeded
	StoreItemFailed    = domain.ImportItemFailed
	StoreItemSkipped   = domain.ImportItemSkipped
	StoreItemCanceled  = domain.ImportItemCanceled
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

type importSubscription struct {
	ch   chan ImportTaskEvent
	done chan struct{}
}

// ImportService 依赖细粒度存储与同包的 PhotoService（原件暂存与导入后重聚类）。
type ImportService struct {
	importTasks *store.ImportTaskStore
	photoStore  *store.PhotoStore
	client      *sidecar.Client
	photos      *PhotoService
	importing   atomic.Bool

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

func NewImportService(
	importTasks *store.ImportTaskStore,
	photoStore *store.PhotoStore,
	client *sidecar.Client,
	photos *PhotoService,
) (*ImportService, error) {
	m := &ImportService{
		importTasks: importTasks,
		photoStore:  photoStore,
		client:      client,
		photos:      photos,
		cancels:     make(map[string]context.CancelFunc),
		subs:        make(map[string]map[uint64]*importSubscription),
		lastEmit:    make(map[string]time.Time),
		lastDone:    make(map[string]int),
		lastState:   make(map[string]string),
	}
	if err := importTasks.RecoverRunningImportTasks(context.Background()); err != nil {
		return nil, fmt.Errorf("ark/service: 恢复运行中的导入任务：%w", err)
	}
	m.kick()
	return m, nil
}

// Close 取消正在执行的任务并关闭所有订阅。应用退出时可以安全调用多次。
func (m *ImportService) Close() error {
	if m == nil {
		return nil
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
	return nil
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
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "t_" + strconv.FormatInt(time.Now().UnixMilli(), 36)
	}
	return "t_" + strconv.FormatInt(time.Now().UnixMilli(), 36) + hex.EncodeToString(b)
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
func (m *ImportService) CreateImportTask(ctx context.Context, paths []string, source ImportSource, opts ImportOptions) (ImportTask, error) {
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
	id := newImportTaskID()
	task, err := m.importTasks.CreateImportTask(ctx, ImportTask{
		ID:          id,
		Title:       id,
		SourceKind:  kind,
		SourceRef:   sourceRef(source),
		Paths:       paths,
		Status:      domain.ImportTaskQueued,
		OptionsJSON: string(options),
	}, items)
	if err != nil {
		return ImportTask{}, err
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: task.ID, Task: taskSnapshot(task)})
	m.kick()
	return task, nil
}

func (m *ImportService) GetImportTask(ctx context.Context, id string) (ImportTask, []ImportTaskItem, error) {
	task, err := m.importTasks.GetImportTask(ctx, id)
	if err != nil {
		return ImportTask{}, nil, err
	}
	items, err := m.importTasks.ListImportTaskItems(ctx, id)
	return task, items, err
}

func (m *ImportService) ListImportTasks(ctx context.Context, limit int) ([]ImportTask, error) {
	return m.importTasks.ListImportTasks(ctx, limit)
}

func (m *ImportService) StartImportTask(ctx context.Context, id string) error {
	task, err := m.importTasks.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status != domain.ImportTaskQueued {
		return fmt.Errorf("任务 %s 当前状态 %s 不能开始", id, task.Status)
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: id, Task: taskSnapshot(task)})
	m.kick()
	return nil
}

func (m *ImportService) PauseImportTask(ctx context.Context, id string) error {
	task, err := m.importTasks.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status != domain.ImportTaskRunning {
		return fmt.Errorf("任务 %s 当前状态 %s 不能暂停", id, task.Status)
	}
	task.Status = domain.ImportTaskPaused
	if err := m.importTasks.SaveImportTask(ctx, task); err != nil {
		return err
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: id, Task: taskSnapshot(task)})
	return nil
}

func (m *ImportService) ResumeImportTask(ctx context.Context, id string) error {
	task, err := m.importTasks.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status != domain.ImportTaskPaused {
		return fmt.Errorf("任务 %s 当前状态 %s 不能继续", id, task.Status)
	}
	task.Status = domain.ImportTaskQueued
	if err := m.importTasks.SaveImportTask(ctx, task); err != nil {
		return err
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: id, Task: taskSnapshot(task)})
	m.kick()
	return nil
}

func (m *ImportService) CancelImportTask(ctx context.Context, id string) error {
	task, err := m.importTasks.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	switch task.Status {
	case domain.ImportTaskQueued, domain.ImportTaskRunning, domain.ImportTaskPaused:
	default:
		return fmt.Errorf("任务 %s 当前状态 %s 不能取消", id, task.Status)
	}
	m.mu.Lock()
	cancel := m.cancels[id]
	if cancel != nil {
		cancel()
	}
	m.mu.Unlock()
	if err := m.importTasks.CancelPendingImportItems(ctx, id); err != nil {
		return err
	}
	task.Status = domain.ImportTaskCanceled
	task.CurrentPath = ""
	task.FinishedAt = time.Now().UTC()
	if err := m.importTasks.SaveImportTask(ctx, task); err != nil {
		return err
	}
	m.publish(ImportTaskEvent{Type: "terminal", TaskID: id, Task: taskSnapshot(task)})
	m.kick()
	return nil
}

func (m *ImportService) RetryImportTask(ctx context.Context, id string, itemIDs []int64) error {
	task, err := m.importTasks.GetImportTask(ctx, id)
	if err != nil {
		return err
	}
	if task.Status != domain.ImportTaskFailed && task.Status != domain.ImportTaskPartial {
		return fmt.Errorf("任务 %s 当前状态 %s 没有可重试的失败项", id, task.Status)
	}
	if len(itemIDs) > 0 {
		items, err := m.importTasks.ListImportTaskItems(ctx, id)
		if err != nil {
			return err
		}
		byID := make(map[int64]ImportTaskItem, len(items))
		for _, it := range items {
			byID[it.ID] = it
		}
		for _, itemID := range itemIDs {
			it, ok := byID[itemID]
			if !ok || it.State != domain.ImportItemFailed {
				continue
			}
			it.State, it.Error, it.RetryCount = domain.ImportItemPending, "", it.RetryCount+1
			if err := m.importTasks.SaveImportTaskItem(ctx, it); err != nil {
				return err
			}
		}
	} else if _, err := m.importTasks.ResetFailedImportItems(ctx, id); err != nil {
		return err
	}
	if err := m.refreshTaskCounts(ctx, &task); err != nil {
		return err
	}
	task.Status = domain.ImportTaskQueued
	task.Error, task.FinishedAt = "", time.Time{}
	if err := m.importTasks.SaveImportTask(ctx, task); err != nil {
		return err
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: id, Task: taskSnapshot(task)})
	m.kick()
	return nil
}

func (m *ImportService) HideImportTask(ctx context.Context, id string) error {
	return m.importTasks.HideImportTask(ctx, id)
}

// IgnoreFailedImportItems 把本任务的失败项标成跳过，不写全局忽略清单。
func (m *ImportService) IgnoreFailedImportItems(ctx context.Context, id string) (int64, error) {
	n, err := m.importTasks.IgnoreFailedImportItems(ctx, id)
	if err != nil {
		return 0, err
	}
	task, err := m.importTasks.GetImportTask(ctx, id)
	if err == nil {
		if refreshErr := m.refreshTaskCounts(ctx, &task); refreshErr == nil {
			if task.Failed == 0 {
				task.Status, task.FinishedAt = domain.ImportTaskSucceeded, time.Now().UTC()
			}
			_ = m.importTasks.SaveImportTask(ctx, task)
			m.publish(ImportTaskEvent{Type: "terminal", TaskID: id, Task: taskSnapshot(task)})
		}
	}
	return n, nil
}

// ImportPaths 把一批照片逐个加工成记录并写入媒体库，返回时全部处理完毕。
// 本地服务没有运行时返回包装了 ErrSidecarUnavailable 的错误。
func (m *ImportService) ImportPaths(ctx context.Context, paths []string, onProgress func(ImportProgressPayload)) error {
	if !m.importing.CompareAndSwap(false, true) {
		return ErrImportRunning
	}
	defer m.importing.Store(false)
	if _, err := m.client.Health(ctx); err != nil {
		return fmt.Errorf("%w：%v", ErrSidecarUnavailable, err)
	}
	for _, path := range paths {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		progress := ImportProgressPayload{Path: path, State: ImportFailed}
		source, prepareErr := m.prepareOrigin(path)
		var seen bool
		var err error
		if prepareErr == nil {
			seen, err = m.photoStore.HasPhotoOriginPath(ctx, source)
		}
		switch {
		case prepareErr != nil:
			progress.Error = prepareErr.Error()
		case err != nil:
			progress.Error = err.Error()
		case seen:
			progress.State = ImportSkipped
		default:
			var item domain.Photo
			item, err = pipeline.ProcessPhoto(ctx, m.photoStore, m.client, pipeline.Photo{Path: source})
			switch {
			case err == nil:
				progress.State, progress.ItemID, progress.Caption = ImportDone, item.ID, item.Caption
			case errors.Is(err, sidecar.ErrUnavailable):
				return fmt.Errorf("%w：%v", ErrSidecarUnavailable, err)
			default:
				progress.Error = err.Error()
			}
		}
		if onProgress != nil {
			onProgress(progress)
		}
	}
	if _, err := m.reclusterFaces(ctx); err != nil {
		return err
	}
	return nil
}

// SubscribeImportTask 订阅任务快照。id 为空表示订阅所有任务。
func (m *ImportService) SubscribeImportTask(ctx context.Context, id string) (<-chan ImportTaskEvent, func(), error) {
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

func (m *ImportService) publish(ev ImportTaskEvent) {
	if ev.Task == nil && ev.TaskID != "" {
		if task, err := m.importTasks.GetImportTask(context.Background(), ev.TaskID); err == nil {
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
func (m *ImportService) kick() {
	m.mu.Lock()
	if m.runningID != "" {
		// worker 正在退出，退出时会再次 kick；记住这次请求，避免竞态丢任务。
		m.kickPending = true
		m.mu.Unlock()
		return
	}
	m.kickPending = false
	tasks, err := m.importTasks.ListImportTasks(context.Background(), 0)
	if err != nil {
		m.mu.Unlock()
		return
	}
	var next *ImportTask
	for i := range tasks {
		if tasks[i].Status == domain.ImportTaskQueued {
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

func (m *ImportService) run(taskID string) {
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

	task, err := m.importTasks.GetImportTask(ctx, taskID)
	if err != nil {
		return
	}
	task.Status, task.Error = domain.ImportTaskRunning, ""
	if task.StartedAt.IsZero() {
		task.StartedAt = time.Now().UTC()
	}
	if err := m.importTasks.SaveImportTask(ctx, task); err != nil {
		return
	}
	m.publish(ImportTaskEvent{Type: "snapshot", TaskID: taskID, Task: taskSnapshot(task)})

	items, err := m.importTasks.ListPendingImportTaskItems(ctx, taskID)
	if err != nil {
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		current, err := m.importTasks.GetImportTask(ctx, taskID)
		if err != nil || current.Status == domain.ImportTaskPaused || current.Status == domain.ImportTaskCanceled {
			break
		}
		item.State, item.Stage, item.Error = domain.ImportItemRunning, "scan", ""
		if err := m.importTasks.SaveImportTaskItem(ctx, item); err != nil {
			break
		}
		task.CurrentPath = item.Path
		if err := m.importTasks.SaveImportTask(ctx, task); err != nil {
			break
		}
		m.publish(ImportTaskEvent{Type: "item", TaskID: taskID, Task: taskSnapshot(task), Item: itemSnapshot(item)})

		item = m.processImportItem(ctx, taskID, item)
		if err := m.importTasks.SaveImportTaskItem(ctx, item); err != nil {
			break
		}
		if errors.Is(ctx.Err(), context.Canceled) || item.State == domain.ImportItemCanceled {
			break
		}
		if err := m.refreshTaskCounts(ctx, &task); err != nil {
			break
		}
		task.CurrentPath = ""
		if err := m.importTasks.SaveImportTask(ctx, task); err != nil {
			break
		}
		m.publish(ImportTaskEvent{Type: "item", TaskID: taskID, Task: taskSnapshot(task), Item: itemSnapshot(item)})
	}

	final, err := m.importTasks.GetImportTask(ctx, taskID)
	if err != nil {
		return
	}
	switch final.Status {
	case domain.ImportTaskCanceled, domain.ImportTaskPaused:
	default:
		if err := m.refreshTaskCounts(ctx, &final); err != nil {
			return
		}
		final.Status = m.finishStatus(final)
		final.CurrentPath = ""
		final.FinishedAt = time.Now().UTC()
		if err := m.importTasks.SaveImportTask(ctx, final); err != nil {
			return
		}
		if final.Success > 0 {
			_, _ = m.reclusterFaces(ctx)
		}
	}
	m.publish(ImportTaskEvent{Type: "terminal", TaskID: taskID, Task: taskSnapshot(final)})
}

// prepareOrigin 在加工前把临时来源复制到持久原件目录。
func (m *ImportService) prepareOrigin(path string) (string, error) {
	if m.photos == nil {
		return path, nil
	}
	return m.photos.PrepareOrigin(path)
}

func (m *ImportService) processImportItem(ctx context.Context, taskID string, item ImportTaskItem) ImportTaskItem {
	source, prepareErr := m.prepareOrigin(item.Path)
	if prepareErr == nil && source != item.Path {
		// 后续失败重试和任务明细展示都使用复制后的稳定原件路径。
		item.Path = source
	}
	var seen bool
	var err error
	if prepareErr == nil {
		seen, err = m.photoStore.HasPhotoOriginPath(ctx, source)
	}
	switch {
	case prepareErr != nil:
		item.State, item.Error = domain.ImportItemFailed, prepareErr.Error()
	case err != nil:
		item.State, item.Error = domain.ImportItemFailed, err.Error()
	case seen:
		item.State, item.Stage, item.Error = domain.ImportItemSkipped, "store", ""
	case ctx.Err() != nil:
		item.State, item.Stage = domain.ImportItemCanceled, ""
	default:
		result, err := pipeline.ProcessPhoto(ctx, m.photoStore, m.client, pipeline.Photo{
			Path: source, TaskID: taskID, ImportItemID: item.ID,
		})
		switch {
		case err == nil:
			item.State, item.Stage = domain.ImportItemSucceeded, "store"
			item.PhotoID, item.Error = result.ID, ""
		case errors.Is(err, sidecar.ErrUnavailable):
			item.State, item.Error = domain.ImportItemFailed, err.Error()
			task, taskErr := m.importTasks.GetImportTask(ctx, taskID)
			if taskErr == nil {
				task.Error = err.Error()
				_ = m.importTasks.SaveImportTask(ctx, task)
			}
			_ = m.importTasks.CancelPendingImportItems(ctx, taskID)
			return item
		case ctx.Err() != nil:
			item.State, item.Stage = domain.ImportItemCanceled, ""
		default:
			item.State, item.Error = domain.ImportItemFailed, err.Error()
		}
	}
	return item
}

func (m *ImportService) refreshTaskCounts(ctx context.Context, task *ImportTask) error {
	items, err := m.importTasks.ListImportTaskItems(ctx, task.ID)
	if err != nil {
		return err
	}
	task.Total, task.Done, task.Success, task.Failed, task.Skipped = len(items), 0, 0, 0, 0
	for _, item := range items {
		switch item.State {
		case domain.ImportItemSucceeded:
			task.Success++
			task.Done++
		case domain.ImportItemFailed:
			task.Failed++
			task.Done++
		case domain.ImportItemSkipped:
			task.Skipped++
			task.Done++
		}
	}
	return nil
}

func (m *ImportService) finishStatus(task ImportTask) string {
	if task.Failed == 0 {
		return domain.ImportTaskSucceeded
	}
	if task.Success == 0 && task.Skipped == 0 {
		return domain.ImportTaskFailed
	}
	return domain.ImportTaskPartial
}

func (m *ImportService) reclusterFaces(ctx context.Context) (domain.ReclusterResult, error) {
	// 一批任务只做一次全库聚类。
	if m.photos == nil {
		return domain.ReclusterResult{}, nil
	}
	return m.photos.ReclusterFaces(ctx)
}
