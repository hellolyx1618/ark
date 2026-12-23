package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uikit"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// importShell 创建接入了真实服务层的外壳：媒体库在内存里，本地模型服务用替身。
func importShell(t *testing.T, fake *sidecartest.Fake) (*App, *ui.Tester, []string) {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := newTestService(t, st, fake.Start(t))
	t.Cleanup(svc.Close)
	a := newTestApp(svc, nil)

	dir := t.TempDir()
	paths := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		path := filepath.Join(dir, fmt.Sprintf("photo-%d.jpg", i))
		if err := os.WriteFile(path, []byte("fake jpeg"), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	a.Importer.PickPhotos = func() ([]string, error) { return paths[:2], nil }
	a.Importer.PickFolders = func() ([]string, error) { return []string{dir}, nil }
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	t.Cleanup(tt.Close)
	return a, tt, paths
}

// openImportPage 进入导入页，等本地服务的探测结果（ready）显示到界面上。
func openImportPage(t *testing.T, a *App, tt *ui.Tester, checked <-chan struct{}, ready bool) {
	t.Helper()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	<-checked
	uitest.WaitUntil(t, tt, func() bool { return a.Sidecar.Peek() == ready })
}

func activeTaskStatus(a *App) string {
	t := a.Importer.ActiveTask()
	if t == nil {
		return ""
	}
	return t.Status
}

func waitTaskStatus(t *testing.T, a *App, tt *ui.Tester, status string) {
	t.Helper()
	for i := 0; activeTaskStatus(a) != status && i < 10000; i++ {
		tt.Frame()
		runtime.Gosched()
	}
	tt.Frame()
	if activeTaskStatus(a) != status {
		states := []string{}
		for _, task := range a.Importer.Tasks.Peek() {
			states = append(states, fmt.Sprintf("%s:%s", task.ID, task.Status))
		}
		t.Fatalf("等待任务进入 %s 超时，当前 %v，错误 %q", status, states, a.Importer.Error.Peek())
	}
}

func chooseImportSource(t *testing.T, tt *ui.Tester, item string) {
	t.Helper()
	if err := tt.Click("选择照片或文件夹"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(item); err != nil {
		t.Fatal(err)
	}
}

func createTaskFromPicker(t *testing.T, a *App, tt *ui.Tester) {
	t.Helper()
	chooseImportSource(t, tt, "文件夹（可多选）")
	uitest.WaitUntil(t, tt, func() bool { return len(a.Importer.SelectedPaths.Peek()) == 1 })
	if err := tt.Click("创建任务"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.Importer.Tasks.Peek()) == 1 })
}

func TestImportTaskPage(t *testing.T) {
	started, release, checked := make(chan string, 8), make(chan struct{}), make(chan struct{}, 8)
	a, tt, _ := importShell(t, &sidecartest.Fake{
		Caption: "海边日落", Started: started, Release: release, Checked: checked,
	})
	tt.Frame()
	if !tt.HasText("本地模型未启用") {
		t.Fatal("还没有探测本地服务时，侧栏底部应显示常规状态“本地模型未启用”")
	}
	openImportPage(t, a, tt, checked, true)
	if !tt.HasText("新建导入任务") || !tt.HasText("进行中") || !tt.HasText("已完成") {
		t.Fatal("导入页应显示新建任务表单和两个任务 tab")
	}

	createTaskFromPicker(t, a, tt)
	task := a.Importer.Tasks.Peek()[0]
	if task.Status != service.StoreTaskQueued && task.Status != service.StoreTaskRunning {
		t.Fatalf("新任务应在队列中，实际 %s", task.Status)
	}
	if got := <-started; got == "" {
		t.Fatal("worker 没有开始处理文件")
	}
	waitTaskStatus(t, a, tt, service.StoreTaskRunning)
	if !tt.HasText("处理中") || !tt.HasText("导入进度") || !tt.HasText("照片明细") || !tt.HasText("· 全部") {
		t.Error("运行中任务应显示侧栏进度、任务进度和照片明细")
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("读取画面描述") })
	if tt.HasExactText("scan") {
		t.Error("运行中照片明细不应显示内部英文 stage：scan")
	}
	if tt.HasText("查看全部") {
		t.Error("3 张照片已全部显示时不应再出现“查看全部”")
	}
	uitest.CheckClean(t, tt)

	close(release)
	waitTaskStatus(t, a, tt, service.StoreTaskSucceeded)
	done := a.Importer.ActiveTask()
	if done == nil || done.Total != 3 || done.Done != 3 || done.Success != 3 {
		t.Fatalf("任务应全部成功：%+v", done)
	}
	if !tt.HasText("已完成") || a.Importer.MediaCount.Peek() != 3 {
		t.Errorf("完成后应能在 tab 与记忆条数里看到结果：记忆 %d", a.Importer.MediaCount.Peek())
	}
	if a.Importer.Tab.Peek() != "done" {
		t.Errorf("最后一个进行中任务完成后，应自动停在已完成 tab：%q", a.Importer.Tab.Peek())
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("已导入 3 张照片") })
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("写入媒体库") })
	if tt.HasExactText("store") {
		t.Error("已完成照片明细不应显示内部英文 stage：store")
	}
	if _, ok := tt.Find("查看这次导入的照片"); !ok {
		t.Fatal("完成后应提供查看这次导入照片的入口")
	}
	if err := tt.Click("查看这次导入的照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Page.Peek() != "media" || a.Media.Tab.Peek() != "timeline" {
		t.Fatalf("查看导入照片应跳到媒体库时间轴：page=%q tab=%q", a.Page.Peek(), a.Media.Tab.Peek())
	}
	if f := a.Media.Filters.Peek(); len(f.PhotoIDs) != 3 {
		t.Fatalf("媒体库应只筛到这次导入的 3 张照片：%+v", f)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.Media.Items.Peek()) == 3 && tt.HasText("当前 3 张 / 共 3 张") })
	uitest.CheckClean(t, tt)
}

// TestImportPageTitleMatchesPeople 保证导入页标题与人物页标题使用同一字号。
func TestImportPageTitleMatchesPeople(t *testing.T) {
	a := newTestApp(nil, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	importRect, ok := tt.Find("页面标题")
	if !ok {
		t.Fatal("找不到导入页标题")
	}
	if !tt.HasExactText("导入") {
		t.Error("导入页标题应为“导入”")
	}

	if err := tt.Click("人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	peopleRect, ok := tt.Find("页面标题")
	if !ok {
		t.Fatal("找不到人物页标题")
	}
	if !tt.HasExactText("人物") {
		t.Error("人物页标题应为“人物”")
	}

	if diff := importRect.H - peopleRect.H; diff > 1 || diff < -1 {
		t.Errorf("导入与人物页标题字号应一致：导入 %.1f，人物 %.1f", importRect.H, peopleRect.H)
	}
	uitest.CheckClean(t, tt)
}

// TestImportNewTaskSectionLayout 保证新建任务区只保留简洁的两层说明。
func TestImportNewTaskSectionLayout(t *testing.T) {
	a := newTestApp(nil, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	card, ok := tt.Find("新建任务卡片")
	if !ok {
		t.Fatal("找不到新建任务卡片")
	}
	title, ok := tt.Find("页面标题")
	if !ok {
		t.Fatal("找不到页面标题")
	}
	if gap := card.Y - (title.Y + title.H); gap < 16 || gap > 28 {
		t.Errorf("导入标题与新建任务卡片之间应留出明显间距：当前 %.1f DIP", gap)
	}
	detail, ok := tt.Find("任务详情面板")
	if !ok {
		t.Fatal("找不到任务详情面板")
	}
	cardRight, detailRight := card.X+card.W, detail.X+detail.W
	if diff := cardRight - detailRight; diff > 1 || diff < -1 {
		t.Errorf("新建任务卡片右边缘应与任务详情面板对齐：卡片 %.1f，详情 %.1f DIP", cardRight, detailRight)
	}
	list, ok := tt.Find("任务列表栏")
	if !ok {
		t.Fatal("找不到任务列表栏")
	}
	if list.W < 359 {
		t.Errorf("任务列表栏应加宽以容纳完整任务ID：宽 %.1f DIP", list.W)
	}

	for _, text := range []string{"新建导入任务", "照片或文件夹可多选，按顺序执行。", "照片和 EXIF 只在本机处理，不上传。"} {
		if !tt.HasExactText(text) {
			t.Errorf("新建任务区应显示简洁说明 %q", text)
		}
	}
	for _, text := range []string{
		"照片和文件夹可以一起加入同一任务；任务串行执行，排队任务会在当前任务结束后自动开始。",
		"还没有选择照片或文件夹。",
	} {
		if tt.HasText(text) {
			t.Errorf("新建任务区不应再显示冗余说明 %q", text)
		}
	}
	create, ok := tt.Find("创建任务")
	if !ok {
		t.Fatal("找不到创建任务按钮")
	}
	pick, ok := tt.Find("选择照片或文件夹")
	if !ok {
		t.Fatal("找不到选择按钮")
	}
	if pick.W < 111 {
		t.Errorf("选择按钮应加宽到 112 DIP：当前 %.1f DIP", pick.W)
	}
	if diff := create.Y - pick.Y; diff > 2 || diff < -2 {
		t.Errorf("创建任务按钮应与选择按钮在同一行：Y 差 %.1f", diff)
	}
	if create.X <= pick.X {
		t.Errorf("创建任务按钮应排在选择区之后：选择 X %.1f，创建 X %.1f", pick.X, create.X)
	}
	if gap := (card.X + card.W - 16) - (create.X + create.W); gap > 2 || gap < -2 {
		t.Errorf("创建任务按钮应靠新建任务卡片右边缘：右间距 %.1f DIP", gap)
	}
	uitest.CheckClean(t, tt)
}

func TestImportTaskCardsSameWidthAcrossTabs(t *testing.T) {
	activeID, doneID := "width-active", "width-done"
	a := newTestApp(nil, nil)
	a.Importer.Tasks.Set([]service.ImportTask{
		{ID: activeID, Title: activeID, SourceKind: "manual", Status: service.StoreTaskRunning, Total: 1},
		{ID: doneID, Title: doneID, SourceKind: "manual", Status: service.StoreTaskSucceeded, Total: 1, Done: 1, Success: 1},
	})
	a.Importer.Tab.Set("active")
	a.Importer.ActiveTaskID.Set(activeID)

	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	activeCard, ok := tt.Find(activeID)
	if !ok {
		t.Fatal("找不到进行中任务卡")
	}
	if !tt.HasText("0 / 1") {
		t.Error("进行中任务卡应显示计数行")
	}

	if err := tt.Click("已完成"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.Importer.ActiveTaskID.Peek(); got != doneID {
		t.Fatalf("切到已完成 tab 后应改选已完成任务，实际 %q", got)
	}
	doneCard, ok := tt.Find(doneID)
	if !ok {
		t.Fatal("找不到已完成任务卡")
	}
	if tt.HasText("1 / 1") {
		t.Error("已完成任务卡不应再重复显示 1 / 1 计数")
	}
	if _, ok := tt.Find("task-status-" + doneID); ok {
		t.Error("已完成 tab 里成功任务不必重复显示已完成状态胶囊")
	}
	if diff := doneCard.W - activeCard.W; diff > 1 || diff < -1 {
		t.Errorf("已完成与进行中的任务卡宽度应一致：进行中 %.1f，已完成 %.1f DIP", activeCard.W, doneCard.W)
	}
	if diff := doneCard.X - activeCard.X; diff > 1 || diff < -1 {
		t.Errorf("已完成与进行中的任务卡左边距应一致：进行中 %.1f，已完成 %.1f DIP", activeCard.X, doneCard.X)
	}
	uitest.CheckClean(t, tt)
}

func TestImportTaskPagePicksPhotosAndFolders(t *testing.T) {
	checked := make(chan struct{}, 8)
	a, tt, paths := importShell(t, &sidecartest.Fake{Caption: "测试图片", Checked: checked})
	tt.Frame()
	openImportPage(t, a, tt, checked, true)

	a.Importer.PickPhotos = func() ([]string, error) { return paths[:2], nil }
	chooseImportSource(t, tt, "照片（可多选）")
	uitest.WaitUntil(t, tt, func() bool { return len(a.Importer.SelectedPaths.Peek()) == 2 })
	if !tt.HasText("已选 2 张照片") {
		t.Error("选择照片后应显示已选照片数")
	}
	chooseImportSource(t, tt, "照片（可多选）")
	uitest.WaitUntil(t, tt, func() bool { return !a.Importer.Picking() })
	if got := len(a.Importer.SelectedPaths.Peek()); got != 2 {
		t.Fatalf("重复选择同一批照片不应重复加入，实际 %d 项", got)
	}

	extraDir := filepath.Join(t.TempDir(), "more-photos")
	if err := os.MkdirAll(extraDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extraDir, "extra.jpg"), []byte("fake jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.Importer.PickFolders = func() ([]string, error) { return []string{extraDir}, nil }
	chooseImportSource(t, tt, "文件夹（可多选）")
	uitest.WaitUntil(t, tt, func() bool { return len(a.Importer.SelectedPaths.Peek()) == 3 })
	if !tt.HasText("已选 2 张照片 + 1 个文件夹") {
		t.Error("照片和文件夹应合并成一行已选摘要")
	}
	if got := a.Importer.SelectedPaths.Peek(); got[2] != extraDir {
		t.Fatalf("文件夹选择结果应合并到照片后面，实际 %v", got)
	}
	if !tt.HasText(filepath.Base(paths[0])) || !tt.HasText(filepath.Base(extraDir)) {
		t.Fatal("已选列表应同时显示照片和文件夹")
	}

	if err := tt.Click("创建任务"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.Importer.Tasks.Peek()) == 1 })
	task := a.Importer.Tasks.Peek()[0]
	if task.Total != 3 {
		t.Fatalf("两张照片加一个文件夹应创建 3 个文件任务，实际 %d", task.Total)
	}
	// 等后台任务结束，避免测试临时目录在其他 goroutine 还复制原件时被清理。
	waitTaskStatus(t, a, tt, service.StoreTaskSucceeded)
	uitest.CheckClean(t, tt)
}

func TestImportTaskPageShowsFailuresAndRetries(t *testing.T) {
	checked := make(chan struct{}, 8)
	fake := &sidecartest.Fake{PhotoStatus: 422, Checked: checked}
	a, tt, _ := importShell(t, fake)
	tt.Frame()
	openImportPage(t, a, tt, checked, true)

	createTaskFromPicker(t, a, tt)
	waitTaskStatus(t, a, tt, service.StoreTaskFailed)
	if !tt.HasText("失败") || !tt.HasText("重试 3 项") || !tt.HasText("忽略失败项") {
		t.Error("失败任务应显示失败状态、重试和忽略失败项")
	}
	if _, ok := tt.Find("更多任务操作"); !ok {
		t.Error("失败任务也应能从更多菜单移除")
	}
	if _, ok := tt.Find("任务导入进度"); ok || tt.HasText("导入进度") {
		t.Error("失败任务不应显示 100% 进度条")
	}
	uitest.Save(t, tt.Image(), "import-task-failed")
	retry, ok := tt.Find("重试失败项")
	if !ok {
		t.Fatal("找不到重试按钮")
	}
	ignore, ok := tt.Find("忽略失败项")
	if !ok {
		t.Fatal("找不到忽略失败项按钮")
	}
	if diff := retry.H - ignore.H; diff > 2 || diff < -2 {
		t.Errorf("重试按钮应使用与忽略失败项相同的按钮样式：高度 %.1f vs %.1f DIP", retry.H, ignore.H)
	}
	if a.Importer.MediaCount.Peek() != 0 {
		t.Errorf("失败的照片不应入库，实际 %d", a.Importer.MediaCount.Peek())
	}

	fake.PhotoStatus, fake.Caption = 0, "海边日落"
	retryErr := tt.Click("重试失败项")
	if retryErr != nil {
		t.Fatal(retryErr)
	}
	waitTaskStatus(t, a, tt, service.StoreTaskSucceeded)
	if a.Importer.MediaCount.Peek() != 3 {
		t.Errorf("重试成功后应入库 3 条，实际 %d", a.Importer.MediaCount.Peek())
	}
	uitest.CheckClean(t, tt)
}

func TestImportTaskPagePauseResumeAndCancel(t *testing.T) {
	checked := make(chan struct{}, 8)
	started, release := make(chan string, 8), make(chan struct{})
	a, tt, _ := importShell(t, &sidecartest.Fake{
		Caption: "海边日落", Started: started, Release: release, Checked: checked,
	})
	tt.Frame()
	openImportPage(t, a, tt, checked, true)

	createTaskFromPicker(t, a, tt)
	<-started
	waitTaskStatus(t, a, tt, service.StoreTaskRunning)
	pauseErr := tt.Click("暂停")
	if pauseErr != nil {
		t.Fatal(pauseErr)
	}
	waitTaskStatus(t, a, tt, service.StoreTaskPaused)
	close(release)
	resumeErr := tt.Click("继续")
	if resumeErr != nil {
		t.Fatal(resumeErr)
	}
	waitTaskStatus(t, a, tt, service.StoreTaskSucceeded)
	uitest.CheckClean(t, tt)
}

func TestImportTaskPageNeedsRunningSidecar(t *testing.T) {
	checked := make(chan struct{}, 8)
	a, tt, _ := importShell(t, &sidecartest.Fake{Checked: checked, HealthStatus: 503})
	tt.Frame()
	openImportPage(t, a, tt, checked, false)
	if a.Sidecar.Peek() || !tt.HasText("本地模型未启用") {
		t.Error("本地模型服务没有运行时，侧栏应显示常规的未启用状态")
	}
	if err := tt.Click("创建任务"); err != nil {
		t.Fatal(err)
	}
	if len(a.Importer.Tasks.Peek()) != 0 {
		t.Error("没有选择照片或文件夹时不应创建任务")
	}
	uitest.CheckClean(t, tt)
}

// TestImportTaskCreateButtonReadable 保证选中路径后“创建任务”是可读的强调色按钮，
// 不会被画成淡灰的禁用态。
func TestImportTaskCreateButtonReadable(t *testing.T) {
	checked := make(chan struct{}, 8)
	a, tt, _ := importShell(t, &sidecartest.Fake{Checked: checked})
	tt.Frame()
	openImportPage(t, a, tt, checked, true)

	chooseImportSource(t, tt, "文件夹（可多选）")
	uitest.WaitUntil(t, tt, func() bool { return len(a.Importer.SelectedPaths.Peek()) == 1 })

	rect, ok := tt.Find("创建任务")
	if !ok {
		t.Fatal("找不到“创建任务”按钮")
	}
	img := tt.Image()
	got := img.RGBAAt(int(rect.X+3), int(rect.Y+rect.H/2))
	want := s.Hex("#b45309")
	if got.R != want.R || got.G != want.G || got.B != want.B {
		t.Errorf("选中文件夹后按钮应为强调色 %v，实际 %v", want, got)
	}

	if err := tt.Hover("创建任务"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	img = tt.Image()
	got = img.RGBAAt(int(rect.X+3), int(rect.Y+rect.H/2))
	want = s.Hex("#c2610f")
	if got.R != want.R || got.G != want.G || got.B != want.B {
		t.Errorf("悬停“创建任务”时按钮应保持强调色 %v，实际 %v", want, got)
	}
	uitest.CheckClean(t, tt)
}

// TestImportTaskCardHasNoProgress 保证任务卡只显示来源和状态，进度只在详情展示。
func TestImportTaskCardHasNoProgress(t *testing.T) {
	a := newTestApp(nil, nil)
	taskID := "progress-done"
	a.Importer.Tasks.Set([]service.ImportTask{{
		ID: taskID, Title: "photos", SourceKind: "manual", Paths: []string{"/Users/example/Downloads/photos"},
		Status: service.StoreTaskRunning, Total: 83, Done: 83, Success: 83,
	}})
	a.Importer.Tab.Set("active")
	a.Importer.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if _, ok := tt.Find("task-progress-track-" + taskID); ok {
		t.Error("任务卡片不应再显示进度轨道")
	}
	if _, ok := tt.Find("task-progress-fill-" + taskID); ok {
		t.Error("任务卡片不应再显示进度条")
	}
	if _, ok := tt.Find("任务导入进度"); !ok {
		t.Error("详情面板应保留导入进度")
	}
	uitest.CheckClean(t, tt)
}

// TestImportTaskDetailMetadata 保证详情头部只显示来源、任务ID 和状态，不再重复任务路径。
func TestImportTaskDetailMetadata(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	taskID := "detail-meta"
	fullPath := filepath.Join(home, "Pictures", "detail-path-hidden.jpg")
	a := newTestApp(nil, nil)
	a.Importer.Tasks.Set([]service.ImportTask{{
		ID: taskID, Title: "相册", SourceKind: "manual", Paths: []string{fullPath},
		Status: service.StoreTaskRunning, Total: 2, Done: 1,
	}})
	a.Importer.Tab.Set("active")
	a.Importer.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if tt.HasText("每个导入都是可追踪的任务") {
		t.Error("导入标题下不应再显示说明小字")
	}
	if tt.HasText(fullPath) {
		t.Error("任务详情不应显示任务路径，路径只在照片明细里查看")
	}
	if !tt.HasExactText("相册") {
		t.Errorf("详情标题应优先用任务可读标题：%q", taskID)
	}
	if !tt.HasText("任务 ID：" + taskID) {
		t.Errorf("详情应保留任务ID：%q", taskID)
	}
	if !tt.HasExactText("来源：手动创建") {
		t.Error("详情应显示任务来源")
	}
	titleRect, ok := tt.Find("任务详情标题")
	if !ok {
		t.Fatal("找不到详情标题")
	}
	idRect, ok := tt.Find("任务详情任务ID")
	if !ok {
		t.Fatal("找不到详情任务ID")
	}
	statusRect, ok := tt.Find("任务详情状态")
	if !ok {
		t.Fatal("找不到详情任务状态")
	}
	sourceRect, ok := tt.Find("任务详情来源")
	if !ok {
		t.Fatal("找不到详情来源")
	}
	if diff := statusRect.Y + statusRect.H/2 - (titleRect.Y + titleRect.H/2); diff > 2 || diff < -2 {
		t.Errorf("标题与状态应同一行：中心 Y 差 %.1f", diff)
	}
	if diff := idRect.Y + idRect.H/2 - (sourceRect.Y + sourceRect.H/2); diff > 2 || diff < -2 {
		t.Errorf("来源与任务ID应同一行：中心 Y 差 %.1f", diff)
	}
	if sourceRect.Y <= titleRect.Y {
		t.Error("来源与任务ID应在标题下方，避免长标题被挤到省略")
	}
	if statusRect.X <= titleRect.X || idRect.X <= sourceRect.X {
		t.Errorf("标题、状态、来源、任务ID的顺序不对：标题 %.1f，状态 %.1f，来源 %.1f，ID %.1f",
			titleRect.X, statusRect.X, sourceRect.X, idRect.X)
	}
	uitest.CheckClean(t, tt)
}

// TestImportTaskCompletedDetailIsClean 保证完成态详情不重复来源信息、不展示空明细，并用一行汇总统计。
func TestImportTaskCompletedDetailIsClean(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	taskID := "done-clean"
	sourceRef := "conv-clean-source"
	path := filepath.Join(home, "Downloads", "IMG_20230311_111402.jpg")
	a := newTestApp(nil, nil)
	a.Importer.Tasks.Set([]service.ImportTask{{
		ID: taskID, Title: "IMG_20230311_111402.jpg", SourceKind: "agent", SourceRef: sourceRef,
		Paths: []string{path}, Status: service.StoreTaskSucceeded, Total: 1, Done: 1, Success: 1,
	}})
	a.Importer.Tab.Set("done")
	a.Importer.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasExactText("IMG_20230311_111402.jpg") {
		t.Error("详情标题应使用任务的可读标题")
	}
	if !tt.HasText("任务 ID：" + taskID) {
		t.Errorf("详情应保留任务ID：%q", taskID)
	}
	if !tt.HasExactText("来源：Agent 创建") {
		t.Error("详情应显示任务来源")
	}
	if tt.HasExactText("🤖 Agent 创建") || tt.HasText(sourceRef) {
		t.Error("完成态详情不应重复展示 Agent 来源块")
	}
	if !tt.HasExactText("查看来源") {
		t.Error("Agent 任务仍应保留查看来源入口")
	}
	if tt.HasExactText("移除") {
		t.Error("完成态任务不应把移除直接放在标题行")
	}
	more, ok := tt.Find("更多任务操作")
	if !ok {
		t.Fatal("找不到更多任务操作按钮")
	}
	if more.H > 30 {
		t.Errorf("更多任务操作应是紧凑的图标按钮：高 %.1f DIP", more.H)
	}
	if err := tt.Click("更多任务操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("从列表移除"); err != nil {
		t.Fatalf("更多任务操作菜单里应有从列表移除：%v", err)
	}
	if !tt.HasExactText("已导入 1 张照片") {
		t.Error("完成态应显示照片为中心的摘要：已导入 1 张照片")
	}
	if tt.HasText("照片明细") || tt.HasText("还没有照片明细") {
		t.Error("没有照片明细时不应显示明细区块和空态文字")
	}
	if _, ok := tt.Find("任务导入进度"); ok {
		t.Error("完成态不应再显示 100% 进度块")
	}
	if _, ok := tt.Find("task-progress-track-" + taskID); ok {
		t.Error("完成态任务卡不应再显示进度条")
	}
	if tt.HasText(uikit.ShortPath(path)) {
		t.Error("任务卡不应再显示路径摘要")
	}
	uitest.CheckClean(t, tt)
}

func TestImportTaskIDShownInFull(t *testing.T) {
	taskID := "t_dniyoi4t280_8c794d68724f61e7"
	a := newTestApp(nil, nil)
	a.Importer.Tasks.Set([]service.ImportTask{{
		ID: taskID, Title: taskID, SourceKind: "manual",
		Status: service.StoreTaskSucceeded, Total: 1, Done: 1,
	}})
	a.Importer.Tab.Set("done")
	a.Importer.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(taskID) {
		t.Fatalf("任务卡片应完整显示任务ID %q", taskID)
	}
	list, ok := tt.Find("任务列表栏")
	if !ok {
		t.Fatal("找不到任务列表栏")
	}
	if list.W < 359 {
		t.Errorf("任务列表栏应加宽以容纳完整任务ID：宽 %.1f DIP", list.W)
	}
}

func TestImportPageTextIsCopyable(t *testing.T) {
	taskID := "copyable"
	path := "/Users/example/Downloads/IMG_20230311_110425.jpg"
	rawError := `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务暂不可用：Post "http://127.0.0.1:8970/process/photo": dial tcp 127.0.0.1:8970: connect: connection refused`
	a := newTestApp(nil, nil)
	a.Importer.Tasks.Set([]service.ImportTask{{
		ID: taskID, Title: "photos", SourceKind: "manual", Paths: []string{path},
		Status: service.StoreTaskFailed, Total: 1, Done: 1, Failed: 1,
	}})
	items := []service.ImportTaskItem{{
		ID: 1, TaskID: taskID, Path: path, State: service.StoreItemFailed, Error: rawError,
	}}
	for i := 2; i <= 5; i++ {
		items = append(items, service.ImportTaskItem{
			ID: int64(i), TaskID: taskID, Path: fmt.Sprintf("/Users/example/Downloads/IMG_%d.jpg", i),
			State: service.StoreItemSucceeded,
		})
	}
	a.Importer.Items.Set(items)
	a.Importer.Tab.Set("active")
	a.Importer.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("照片明细"); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboard("")
	if !tt.Command("selectAll") || !tt.Command("copy") {
		t.Fatal("导入页文字应支持全选和复制")
	}
	copied := tt.Clipboard()
	for _, want := range []string{
		taskID,
		"来源：手动创建",
		"共 1 张照片 · 已处理 1 · 失败 1",
		filepath.Base(path),
		"本地服务未启动，请在“设置 → 本地模型”启动后重试。",
	} {
		if !strings.Contains(copied, want) {
			t.Errorf("复制内容缺少 %q：%q", want, copied)
		}
	}
	if err := tt.Click("查看全部"); err != nil {
		t.Fatal(err)
	}
	if !a.Importer.ShowAll.Peek() {
		t.Error("文字可选中后，“查看全部”按钮仍应可用")
	}
	uitest.CheckClean(t, tt)
}

// TestImportTaskSnapshot 把任务页的空态、运行中和完成态各画一帧，供人工查看。
func TestImportTaskSnapshot(t *testing.T) {
	started, release, checked := make(chan string, 8), make(chan struct{}), make(chan struct{}, 8)
	a, tt, _ := importShell(t, &sidecartest.Fake{
		Caption: "海边日落，两人并肩坐在礁石上", Started: started, Release: release, Checked: checked,
	})
	tt.Frame()
	openImportPage(t, a, tt, checked, true)
	uitest.Save(t, tt.Image(), "import-task-empty")

	createTaskFromPicker(t, a, tt)
	<-started
	waitTaskStatus(t, a, tt, service.StoreTaskRunning)
	uitest.Save(t, tt.Image(), "import-task-running")
	close(release)
	waitTaskStatus(t, a, tt, service.StoreTaskSucceeded)
	uitest.Save(t, tt.Image(), "import-task-done")
	uitest.CheckClean(t, tt)
}
