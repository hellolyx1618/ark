// Package importer 是照片导入模块：创建导入任务、跟踪进度、查看照片明细与失败重试。
//
// 模块自包含「模型 + 视图」：Model 持有自己的信号与后台动作入口，View 只读 Model。
// 它不持有其它模块的引用：本地服务就绪信号由 app 注入，查看任务来源会话的跳转通过回调交给 app。
package importer

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/service"
)

// Model 是导入模块的状态。app 持有它并把 View 接到路由上。
type Model struct {
	imports *service.ImportService
	photos  *service.PhotoService
	local   *service.LocalModelService

	// Sidecar 是本地服务是否就绪的共享信号：设置页也会写它，由组装方创建后注入。
	Sidecar *ui.Signal[bool]

	MediaCount    *ui.Signal[int64]
	Tasks         *ui.Signal[[]service.ImportTask]
	VisibleTasks  *ui.Memo[[]service.ImportTask]
	Items         *ui.Signal[[]service.ImportTaskItem]
	VisibleItems  *ui.Memo[[]service.ImportTaskItem]
	ActiveTaskID  *ui.Signal[string]
	Tab           *ui.Signal[string] // active | done
	ShowAll       *ui.Signal[bool]
	SelectedPaths *ui.Signal[[]string]
	Error         *ui.Signal[string]
	PickPhotos    func() ([]string, error) // 弹出照片文件多选框；测试里替换成直接返回路径的函数
	PickFolders   func() ([]string, error) // 弹出文件夹多选框；测试里替换成直接返回路径的函数

	// viewSourceFn 在构造时由装配层注入：查看 Agent 创建的任务来源时打开对应会话。
	// 为 nil 时按钮只收起，不做路由。
	viewSourceFn func(threadID string)
	// viewPhotosFn 在构造时由装配层注入：把刚导入成功的照片带进媒体库的时间轴。
	// 为 nil 时“查看已导入的照片”入口不显示。
	viewPhotosFn func(ids []int64)

	// 以下字段只在主线程读写，不需要信号。
	subscribed bool // 已经订阅 Service 的任务事件
	checking   bool // 正在后台探测本地服务
	picking    bool // 文件选择框已经打开，还没有返回
}

// Deps 是导入模块的依赖。Imports 为 nil 时不能创建任务，页面只显示空态。
// Sidecar 是 app 持有的共享就绪信号。
type Deps struct {
	Imports    *service.ImportService
	Photos     *service.PhotoService
	Local      *service.LocalModelService
	Sidecar    *ui.Signal[bool]
	ViewSource func(threadID string)
	ViewPhotos func(ids []int64)
}

// NewModel 创建导入模块。
func NewModel(deps Deps) *Model {
	imports, photos, local := deps.Imports, deps.Photos, deps.Local
	sidecar := deps.Sidecar
	ctx := context.Background()
	var photoCount int64
	var tasks []service.ImportTask
	if photos != nil {
		photoCount = photos.PhotoCount()
	}
	if imports != nil {
		tasks, _ = imports.ListImportTasks(ctx, 0)
	}
	activeTaskID := ""
	if len(tasks) > 0 {
		activeTaskID = tasks[0].ID
	}
	initialTab := "active"
	if len(tasks) > 0 && !tasksHaveActive(tasks) {
		initialTab = "done"
	}
	m := &Model{
		imports:       imports,
		photos:        photos,
		local:         local,
		Sidecar:       sidecar,
		viewSourceFn:  deps.ViewSource,
		viewPhotosFn:  deps.ViewPhotos,
		MediaCount:    ui.NewSignal(photoCount),
		Tasks:         ui.NewSignalFunc(tasks, sameTasks),
		Items:         ui.NewSignalFunc([]service.ImportTaskItem(nil), sameItems),
		ActiveTaskID:  ui.NewSignal(activeTaskID),
		Tab:           ui.NewSignal(initialTab),
		ShowAll:       ui.NewSignal(false),
		SelectedPaths: ui.NewSignalFunc([]string(nil), nil),
		Error:         ui.NewSignal(""),
		PickPhotos:    pickPhotos,
		PickFolders:   pickFolders,
	}
	m.VisibleTasks = ui.NewMemoFunc(func() []service.ImportTask {
		tab := m.Tab.Get()
		out := make([]service.ImportTask, 0)
		for _, task := range m.Tasks.Get() {
			if (tab == "active") == taskInActiveTab(task) {
				out = append(out, task)
			}
		}
		return out
	}, sameTasks)
	m.VisibleItems = ui.NewMemoFunc(func() []service.ImportTaskItem {
		items := m.Items.Get()
		if m.ShowAll.Get() || len(items) <= 4 {
			return items
		}
		return slices.Clone(items[:4])
	}, sameItems)
	return m
}

func tasksHaveActive(tasks []service.ImportTask) bool {
	for _, t := range tasks {
		if taskInActiveTab(t) {
			return true
		}
	}
	return false
}

// taskInActiveTab 报告任务是否归入「进行中」页签：排队、运行、暂停的任务
// 仍在推进，失败与部分失败的任务保留在该页签便于重试，其余归入「已完成」。
func taskInActiveTab(t service.ImportTask) bool {
	switch t.Status {
	case service.StoreTaskQueued, service.StoreTaskRunning, service.StoreTaskPaused,
		service.StoreTaskPartial, service.StoreTaskFailed:
		return true
	}
	return false
}

// switchTab 切换任务 tab；当前选中的任务不在新 tab 里时，改选新 tab 的第一条
// 或清空详情，避免列表看的是「进行中 0」、右边还停着另一条已完成任务。
func (m *Model) switchTab(tab string) {
	if m.Tab.Get() == tab {
		return
	}
	m.Tab.Set(tab)
	m.ShowAll.Set(false)
	visible := m.VisibleTasks.Peek()
	for _, t := range visible {
		if t.ID == m.ActiveTaskID.Get() {
			return
		}
	}
	if len(visible) == 0 {
		m.ActiveTaskID.Set("")
		m.Items.Set(nil)
		return
	}
	m.selectTask(visible[0].ID)
}

// StartEvents 订阅导入任务事件；重复调用只订阅一次。必须在主线程调用。
func (m *Model) StartEvents() {
	if m.subscribed || m.imports == nil {
		return
	}
	m.subscribed = true
	c := ui.Current()
	ctx, cancel := context.WithCancel(context.Background())
	events, unsubscribe, err := m.imports.SubscribeImportTask(ctx, "")
	if err != nil {
		m.subscribed = false
		cancel()
		return
	}
	ui.OnCleanup(func() {
		cancel()
		unsubscribe()
		m.subscribed = false
	})
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				c.Post(func() { m.applyEvent(ev) })
			}
		}
	}()
}

func (m *Model) applyEvent(ev service.ImportTaskEvent) {
	if ev.Task != nil {
		tasks := slices.Clone(m.Tasks.Get())
		found := false
		for i := range tasks {
			if tasks[i].ID == ev.TaskID {
				tasks[i] = *ev.Task
				found = true
				break
			}
		}
		if !found {
			tasks = append([]service.ImportTask{*ev.Task}, tasks...)
		}
		m.setTasks(tasks)
	}
	if ev.TaskID == m.ActiveTaskID.Get() || ev.Item != nil {
		m.refreshActiveItems()
	}
	if m.photos != nil {
		m.MediaCount.Set(m.photos.PhotoCount())
	}
}

// CheckSidecar 在后台探测本地模型服务是否在运行，并把结果写到共享的 Sidecar 信号。
func (m *Model) CheckSidecar() {
	if m.local == nil || m.checking {
		return
	}
	m.checking = true
	c := ui.Current()
	go func() {
		ready := m.local.SidecarReady()
		c.Post(func() {
			m.checking = false
			m.Sidecar.Set(ready)
		})
	}()
}

// RefreshTasks 在后台重新读取任务列表。必须在主线程调用。
func (m *Model) RefreshTasks() {
	if m.imports == nil {
		return
	}
	c := ui.Current()
	go func() {
		tasks, err := m.imports.ListImportTasks(context.Background(), 0)
		if err != nil {
			return
		}
		c.Post(func() { m.setTasks(tasks) })
	}()
}

func (m *Model) setTasks(tasks []service.ImportTask) {
	// 事件来自后台 goroutine，可能乱序到达；旧快照不能覆盖较新的状态。
	current := m.Tasks.Get()
	for i := range tasks {
		for _, old := range current {
			if old.ID == tasks[i].ID && !tasks[i].UpdatedAt.IsZero() && old.UpdatedAt.After(tasks[i].UpdatedAt) {
				tasks[i] = old
				break
			}
		}
	}
	m.Tasks.Set(slices.Clone(tasks))
	if len(tasks) == 0 {
		m.ActiveTaskID.Set("")
		m.Items.Set(nil)
		return
	}
	// 最后一个进行中任务结束时，自动把它展示在「已完成」，而不是把所有
	// 已完成任务留在右边、左边却写着「没有进行中的任务」。
	if m.Tab.Get() == "active" && !tasksHaveActive(tasks) {
		m.Tab.Set("done")
	}
	visible := m.VisibleTasks.Peek()
	active := m.ActiveTaskID.Get()
	for _, t := range visible {
		if t.ID == active {
			return
		}
	}
	if len(visible) == 0 {
		m.ActiveTaskID.Set("")
		m.Items.Set(nil)
		return
	}
	m.selectTask(visible[0].ID)
}

func (m *Model) selectTask(id string) {
	m.ActiveTaskID.Set(id)
	m.ShowAll.Set(false)
	m.refreshActiveItems()
}

func (m *Model) refreshActiveItems() {
	if m.imports == nil {
		return
	}
	id := m.ActiveTaskID.Get()
	if id == "" {
		m.Items.Set(nil)
		return
	}
	c := ui.Current()
	go func() {
		_, items, err := m.imports.GetImportTask(context.Background(), id)
		if err != nil {
			return
		}
		c.Post(func() { m.Items.Set(items) })
	}()
}

func (m *Model) runAction(fn func(context.Context) error) {
	if m.imports == nil {
		return
	}
	m.Error.Set("")
	c := ui.Current()
	go func() {
		if err := fn(context.Background()); err != nil {
			c.Post(func() { m.Error.Set(err.Error()) })
		}
		tasks, err := m.imports.ListImportTasks(context.Background(), 0)
		if err == nil {
			c.Post(func() {
				m.setTasks(tasks)
				m.refreshActiveItems()
			})
		}
	}()
}

func (m *Model) pick(kind string) {
	pick := m.PickPhotos
	label := "照片"
	if kind == "folders" {
		pick = m.PickFolders
		label = "文件夹"
	}
	if m.imports == nil || m.picking || pick == nil {
		return
	}
	m.picking = true
	c := ui.Current()
	go func() {
		paths, err := pick()
		c.Post(func() {
			m.picking = false
			switch {
			case err != nil:
				m.Error.Set("没能打开" + label + "选择框（" + err.Error() + "）")
			case len(paths) > 0:
				seen := map[string]bool{}
				selected := slices.Clone(m.SelectedPaths.Get())
				for _, p := range selected {
					seen[p] = true
				}
				for _, p := range paths {
					if !seen[p] {
						seen[p] = true
						selected = append(selected, p)
					}
				}
				m.SelectedPaths.Set(selected)
			}
		})
	}()
}

func (m *Model) createTask() {
	paths := slices.Clone(m.SelectedPaths.Get())
	if m.imports == nil || len(paths) == 0 {
		return
	}
	m.SelectedPaths.Set(nil)
	// 新的任务总在进行中；如果用户正在看“已完成”，切回进行中，创建完成后
	// setTasks 会选中正在运行的新任务。
	m.Tab.Set("active")
	m.ActiveTaskID.Set("")
	m.Items.Set(nil)
	m.runAction(func(ctx context.Context) error {
		_, err := m.imports.CreateImportTask(ctx, paths, service.ImportSource{Kind: "manual"}, service.ImportOptions{})
		return err
	})
}

func (m *Model) viewSource() {
	t := m.activeTask()
	if t == nil || t.SourceRef == "" || m.viewSourceFn == nil {
		return
	}
	m.viewSourceFn(strings.SplitN(t.SourceRef, ":", 2)[0])
}

// ---------- 侧栏读数 ----------

func (m *Model) tabCount(tab string) int {
	n := 0
	for _, t := range m.Tasks.Get() {
		if (tab == "active") == taskInActiveTab(t) {
			n++
		}
	}
	return n
}

// ActiveTask 返回当前选中的任务；没有选中就返回 nil。
func (m *Model) ActiveTask() *service.ImportTask { return m.activeTask() }

// Picking 报告文件选择框是否还开着。
func (m *Model) Picking() bool { return m.picking }

func (m *Model) activeTask() *service.ImportTask {
	id := m.ActiveTaskID.Get()
	if id == "" {
		return nil
	}
	tasks := m.Tasks.Get()
	for i := range tasks {
		if tasks[i].ID == id {
			return &tasks[i]
		}
	}
	return nil
}

// RunningTask 返回正在处理的任务；没有就返回 nil。侧栏的状态点靠它变色。
func (m *Model) RunningTask() *service.ImportTask {
	tasks := m.Tasks.Get()
	for i := range tasks {
		if tasks[i].Status == service.StoreTaskRunning {
			return &tasks[i]
		}
	}
	return nil
}

// HasQueued 报告有没有排队中或已暂停的任务。
func (m *Model) HasQueued() bool {
	for _, t := range m.Tasks.Get() {
		if t.Status == service.StoreTaskQueued || t.Status == service.StoreTaskPaused {
			return true
		}
	}
	return false
}

// StatusText 是侧栏底部的一行状态文字：有任务时说任务，没有任务时说本地模型服务。
// 本地服务是可选的，未启动只作为一种普通状态，不再用警告语气。
func (m *Model) StatusText() string {
	if t := m.RunningTask(); t != nil {
		return "处理中 " + strconv.Itoa(int(t.Percent()*100)) + "%"
	}
	n := 0
	for _, t := range m.Tasks.Get() {
		if t.Status == service.StoreTaskQueued || t.Status == service.StoreTaskPaused {
			n++
		}
	}
	switch {
	case n > 0:
		return strconv.Itoa(n) + " 个任务排队中"
	case m.Sidecar.Get():
		return "已就绪"
	default:
		return "本地模型未启用"
	}
}

// pickPhotos 弹出系统照片选择框；取消时返回空切片。
func pickPhotos() ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择照片",
		Message:     "选择要导入的照片（可多选）",
		ButtonLabel: "选择",
		Filters: []mygo.FileFilter{{
			Name:       "照片",
			Extensions: []string{"jpg", "jpeg", "png", "heic", "heif", "webp", "gif", "bmp", "tif", "tiff"},
		}},
		Multiple: true,
	})
}

// pickFolders 弹出系统文件夹选择框；取消时返回空切片。
func pickFolders() ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择文件夹",
		Message:     "选择要导入照片的文件夹（可多选）",
		ButtonLabel: "选择",
		Multiple:    true,
		Directory:   true,
	})
}

func sameTasks(a, b []service.ImportTask) bool {
	return slices.EqualFunc(a, b, func(x, y service.ImportTask) bool {
		return x.ID == y.ID && x.Title == y.Title && x.Status == y.Status &&
			x.Total == y.Total && x.Done == y.Done && x.Success == y.Success &&
			x.Failed == y.Failed && x.Skipped == y.Skipped &&
			x.CurrentPath == y.CurrentPath && x.Error == y.Error && x.Hidden == y.Hidden
	})
}

func sameItems(a, b []service.ImportTaskItem) bool {
	return slices.EqualFunc(a, b, func(x, y service.ImportTaskItem) bool {
		return x.ID == y.ID && x.State == y.State && x.Stage == y.Stage &&
			x.Error == y.Error && x.RetryCount == y.RetryCount
	})
}
