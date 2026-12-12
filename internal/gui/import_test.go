package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

// importShell 创建接入了真实服务层的外壳：记忆库在内存里，本地模型服务用替身。
func importShell(t *testing.T, fake *sidecartest.Fake) (*Shell, *ui.Tester, []string) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := app.NewService(st, fake.Start(t))
	t.Cleanup(svc.Close)
	sh := New(svc)

	dir := t.TempDir()
	paths := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		path := filepath.Join(dir, fmt.Sprintf("photo-%d.jpg", i))
		if err := os.WriteFile(path, []byte("fake jpeg"), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	sh.PickPhotos = func() ([]string, error) { return paths[:2], nil }
	sh.PickFolders = func() ([]string, error) { return []string{dir}, nil }
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	t.Cleanup(tt.Close)
	return sh, tt, paths
}

// openImportPage 进入导入页，等本地服务的探测结果（ready）显示到界面上。
func openImportPage(t *testing.T, sh *Shell, tt *ui.Tester, checked <-chan struct{}, ready bool) {
	t.Helper()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	<-checked
	waitUntil(t, tt, func() bool { return sh.Sidecar.Peek() == ready })
}

// waitUntil 反复取帧（每次取帧都会执行协程投递回来的更新），直到条件成立。
func waitUntil(t *testing.T, tt *ui.Tester, cond func() bool) {
	t.Helper()
	for i := 0; !cond(); i++ {
		if i > 10000 {
			t.Fatal("等待的条件一直没有成立")
		}
		tt.Frame()
		runtime.Gosched()
	}
	tt.Frame()
}

func activeTaskStatus(sh *Shell) string {
	t := sh.activeTask()
	if t == nil {
		return ""
	}
	return t.Status
}

func waitTaskStatus(t *testing.T, sh *Shell, tt *ui.Tester, status string) {
	t.Helper()
	for i := 0; activeTaskStatus(sh) != status && i < 10000; i++ {
		tt.Frame()
		runtime.Gosched()
	}
	tt.Frame()
	if activeTaskStatus(sh) != status {
		states := []string{}
		for _, task := range sh.ImportTasks.Peek() {
			states = append(states, fmt.Sprintf("%s:%s", task.ID, task.Status))
		}
		t.Fatalf("等待任务进入 %s 超时，当前 %v，错误 %q", status, states, sh.ImportError.Peek())
	}
}

func chooseImportSource(t *testing.T, tt *ui.Tester, item string) {
	t.Helper()
	if err := tt.Click("＋ 选择"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(item); err != nil {
		t.Fatal(err)
	}
}

func createTaskFromPicker(t *testing.T, sh *Shell, tt *ui.Tester) {
	t.Helper()
	chooseImportSource(t, tt, "文件夹（可多选）")
	waitUntil(t, tt, func() bool { return len(sh.SelectedPaths.Peek()) == 1 })
	if err := tt.Click("创建任务"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool { return len(sh.ImportTasks.Peek()) == 1 })
}

func TestImportTaskPage(t *testing.T) {
	started, release, checked := make(chan string, 8), make(chan struct{}), make(chan struct{}, 8)
	sh, tt, _ := importShell(t, &sidecartest.Fake{
		Caption: "海边日落", Started: started, Release: release, Checked: checked,
	})
	tt.Frame()
	if !tt.HasText("本地服务未启动") {
		t.Fatal("还没有探测本地服务时，侧栏底部应显示“本地服务未启动”")
	}
	openImportPage(t, sh, tt, checked, true)
	if !tt.HasText("新建导入任务") || !tt.HasText("进行中") || !tt.HasText("已完成") {
		t.Fatal("导入页应显示新建任务表单和两个任务 tab")
	}

	createTaskFromPicker(t, sh, tt)
	task := sh.ImportTasks.Peek()[0]
	if task.Status != app.StoreTaskQueued && task.Status != app.StoreTaskRunning {
		t.Fatalf("新任务应在队列中，实际 %s", task.Status)
	}
	if got := <-started; got == "" {
		t.Fatal("worker 没有开始处理文件")
	}
	waitTaskStatus(t, sh, tt, app.StoreTaskRunning)
	if !tt.HasText("处理中") || !tt.HasText("导入进度") || !tt.HasText("文件明细") || !tt.HasText("· 最近 4 项") {
		t.Error("运行中任务应显示侧栏进度、任务进度和文件明细")
	}
	checkClean(t, tt)

	close(release)
	waitTaskStatus(t, sh, tt, app.StoreTaskSucceeded)
	done := sh.activeTask()
	if done == nil || done.Total != 3 || done.Done != 3 || done.Success != 3 {
		t.Fatalf("任务应全部成功：%+v", done)
	}
	if !tt.HasText("已完成") || sh.Memories.Peek() != 3 {
		t.Errorf("完成后应能在 tab 与记忆条数里看到结果：记忆 %d", sh.Memories.Peek())
	}
	checkClean(t, tt)
}

// TestImportPageTitleMatchesPeople 保证导入页标题与人物页标题使用同一字号。
func TestImportPageTitleMatchesPeople(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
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
	checkClean(t, tt)
}

// TestImportNewTaskSectionLayout 保证新建任务区只保留简洁的两层说明。
func TestImportNewTaskSectionLayout(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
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

	for _, text := range []string{"新建导入任务", "照片或文件夹可多选，按顺序执行。"} {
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
	pick, ok := tt.Find("＋ 选择")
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
	checkClean(t, tt)
}

func TestImportTaskCardsSameWidthAcrossTabs(t *testing.T) {
	activeID, doneID := "width-active", "width-done"
	sh := New(nil)
	sh.ImportTasks.Set([]app.ImportTask{
		{ID: activeID, Title: activeID, SourceKind: "manual", Status: app.StoreTaskRunning, Total: 1},
		{ID: doneID, Title: doneID, SourceKind: "manual", Status: app.StoreTaskSucceeded, Total: 1, Done: 1, Success: 1},
	})
	sh.ImportTab.Set("active")
	sh.ActiveTaskID.Set(activeID)

	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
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
	doneCard, ok := tt.Find(doneID)
	if !ok {
		t.Fatal("找不到已完成任务卡")
	}
	if !tt.HasText("1 / 1") {
		t.Error("已完成任务卡应和进行中一样显示来源与计数行")
	}
	if diff := doneCard.W - activeCard.W; diff > 1 || diff < -1 {
		t.Errorf("已完成与进行中的任务卡宽度应一致：进行中 %.1f，已完成 %.1f DIP", activeCard.W, doneCard.W)
	}
	if diff := doneCard.X - activeCard.X; diff > 1 || diff < -1 {
		t.Errorf("已完成与进行中的任务卡左边距应一致：进行中 %.1f，已完成 %.1f DIP", activeCard.X, doneCard.X)
	}
	checkClean(t, tt)
}

func TestImportTaskPagePicksPhotosAndFolders(t *testing.T) {
	checked := make(chan struct{}, 8)
	sh, tt, paths := importShell(t, &sidecartest.Fake{Checked: checked})
	tt.Frame()
	openImportPage(t, sh, tt, checked, true)

	sh.PickPhotos = func() ([]string, error) { return paths[:2], nil }
	chooseImportSource(t, tt, "照片（可多选）")
	waitUntil(t, tt, func() bool { return len(sh.SelectedPaths.Peek()) == 2 })
	chooseImportSource(t, tt, "照片（可多选）")
	waitUntil(t, tt, func() bool { return !sh.picking })
	if got := len(sh.SelectedPaths.Peek()); got != 2 {
		t.Fatalf("重复选择同一批照片不应重复加入，实际 %d 项", got)
	}

	extraDir := filepath.Join(t.TempDir(), "more-photos")
	if err := os.MkdirAll(extraDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extraDir, "extra.jpg"), []byte("fake jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh.PickFolders = func() ([]string, error) { return []string{extraDir}, nil }
	chooseImportSource(t, tt, "文件夹（可多选）")
	waitUntil(t, tt, func() bool { return len(sh.SelectedPaths.Peek()) == 3 })
	if got := sh.SelectedPaths.Peek(); got[2] != extraDir {
		t.Fatalf("文件夹选择结果应合并到照片后面，实际 %v", got)
	}
	if !tt.HasText(filepath.Base(paths[0])) || !tt.HasText(filepath.Base(extraDir)) {
		t.Fatal("已选列表应同时显示照片和文件夹")
	}

	if err := tt.Click("创建任务"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool { return len(sh.ImportTasks.Peek()) == 1 })
	task := sh.ImportTasks.Peek()[0]
	if task.Total != 3 {
		t.Fatalf("两张照片加一个文件夹应创建 3 个文件任务，实际 %d", task.Total)
	}
	checkClean(t, tt)
}

func TestImportTaskPageShowsFailuresAndRetries(t *testing.T) {
	checked := make(chan struct{}, 8)
	fake := &sidecartest.Fake{PhotoStatus: 422, Checked: checked}
	sh, tt, _ := importShell(t, fake)
	tt.Frame()
	openImportPage(t, sh, tt, checked, true)

	createTaskFromPicker(t, sh, tt)
	waitTaskStatus(t, sh, tt, app.StoreTaskFailed)
	if !tt.HasText("失败") || !tt.HasText("重试 3 项") || !tt.HasText("忽略失败项") {
		t.Error("失败任务应显示失败状态、重试和忽略失败项")
	}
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
	if sh.Memories.Peek() != 0 {
		t.Errorf("失败的照片不应入库，实际 %d", sh.Memories.Peek())
	}

	fake.PhotoStatus, fake.Caption = 0, "海边日落"
	retryErr := tt.Click("重试失败项")
	if retryErr != nil {
		t.Fatal(retryErr)
	}
	waitTaskStatus(t, sh, tt, app.StoreTaskSucceeded)
	if sh.Memories.Peek() != 3 {
		t.Errorf("重试成功后应入库 3 条，实际 %d", sh.Memories.Peek())
	}
	checkClean(t, tt)
}

func TestImportTaskPagePauseResumeAndCancel(t *testing.T) {
	checked := make(chan struct{}, 8)
	started, release := make(chan string, 8), make(chan struct{})
	sh, tt, _ := importShell(t, &sidecartest.Fake{
		Caption: "海边日落", Started: started, Release: release, Checked: checked,
	})
	tt.Frame()
	openImportPage(t, sh, tt, checked, true)

	createTaskFromPicker(t, sh, tt)
	<-started
	waitTaskStatus(t, sh, tt, app.StoreTaskRunning)
	pauseErr := tt.Click("暂停")
	if pauseErr != nil {
		t.Fatal(pauseErr)
	}
	waitTaskStatus(t, sh, tt, app.StoreTaskPaused)
	close(release)
	resumeErr := tt.Click("继续")
	if resumeErr != nil {
		t.Fatal(resumeErr)
	}
	waitTaskStatus(t, sh, tt, app.StoreTaskSucceeded)
	checkClean(t, tt)
}

func TestImportTaskPageNeedsRunningSidecar(t *testing.T) {
	checked := make(chan struct{}, 8)
	sh, tt, _ := importShell(t, &sidecartest.Fake{Checked: checked, HealthStatus: 503})
	tt.Frame()
	openImportPage(t, sh, tt, checked, false)
	if sh.Sidecar.Peek() || !tt.HasText("本地服务未启动") {
		t.Error("本地服务没有运行时，侧栏应提示出来")
	}
	if err := tt.Click("创建任务"); err != nil {
		t.Fatal(err)
	}
	if len(sh.ImportTasks.Peek()) != 0 {
		t.Error("没有选择照片或文件夹时不应创建任务")
	}
	checkClean(t, tt)
}

// TestImportTaskCreateButtonReadable 保证选中路径后“创建任务”是可读的强调色按钮，
// 不会被画成淡灰的禁用态。
func TestImportTaskCreateButtonReadable(t *testing.T) {
	checked := make(chan struct{}, 8)
	sh, tt, _ := importShell(t, &sidecartest.Fake{Checked: checked})
	tt.Frame()
	openImportPage(t, sh, tt, checked, true)

	chooseImportSource(t, tt, "文件夹（可多选）")
	waitUntil(t, tt, func() bool { return len(sh.SelectedPaths.Peek()) == 1 })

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
	checkClean(t, tt)
}

// TestImportTaskCardHasNoProgress 保证任务卡只显示来源和状态，进度只在详情展示。
func TestImportTaskCardHasNoProgress(t *testing.T) {
	sh := New(nil)
	taskID := "progress-done"
	sh.ImportTasks.Set([]app.ImportTask{{
		ID: taskID, Title: "photos", SourceKind: "manual", Paths: []string{"/Users/flyme/Downloads/photos"},
		Status: app.StoreTaskRunning, Total: 83, Done: 83, Success: 83,
	}})
	sh.ImportTab.Set("active")
	sh.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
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
	checkClean(t, tt)
}

// TestImportTaskDetailMetadata 保证详情头部只显示来源、任务ID 和状态，不再重复任务路径。
func TestImportTaskDetailMetadata(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	taskID := "detail-meta"
	fullPath := filepath.Join(home, "Pictures", "detail-path-hidden.jpg")
	sh := New(nil)
	sh.ImportTasks.Set([]app.ImportTask{{
		ID: taskID, Title: "相册", SourceKind: "manual", Paths: []string{fullPath},
		Status: app.StoreTaskRunning, Total: 2, Done: 1,
	}})
	sh.ImportTab.Set("active")
	sh.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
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
		t.Error("任务详情不应显示任务路径，路径只在文件明细里查看")
	}
	if !tt.HasExactText(taskID) {
		t.Errorf("详情标题应为任务ID：%q", taskID)
	}
	if !tt.HasExactText("来源：手动创建") {
		t.Error("详情应显示任务来源")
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
	idCenter := idRect.Y + idRect.H/2
	statusCenter := statusRect.Y + statusRect.H/2
	sourceCenter := sourceRect.Y + sourceRect.H/2
	if diff := idCenter - statusCenter; diff > 2 || diff < -2 {
		t.Errorf("任务ID、状态与来源应在同一行：中心 Y 差 %.1f", diff)
	}
	if diff := statusCenter - sourceCenter; diff > 2 || diff < -2 {
		t.Errorf("任务ID、状态与来源应在同一行：中心 Y 差 %.1f", diff)
	}
	if statusRect.X <= idRect.X || sourceRect.X <= statusRect.X {
		t.Errorf("状态应在任务ID后、来源应在状态后：ID %.1f，状态 %.1f，来源 %.1f",
			idRect.X, statusRect.X, sourceRect.X)
	}
	checkClean(t, tt)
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
	sh := New(nil)
	sh.ImportTasks.Set([]app.ImportTask{{
		ID: taskID, Title: "IMG_20230311_111402.jpg", SourceKind: "agent", SourceRef: sourceRef,
		Paths: []string{path}, Status: app.StoreTaskSucceeded, Total: 1, Done: 1, Success: 1,
	}})
	sh.ImportTab.Set("done")
	sh.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasExactText(taskID) {
		t.Errorf("详情标题应为任务ID：%q", taskID)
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
	if !tt.HasExactText("移除") {
		t.Error("完成态任务应在详情顶部提供移除入口")
	}
	viewSource, ok := tt.Find("查看来源")
	if !ok {
		t.Fatal("找不到查看来源按钮")
	}
	remove, ok := tt.Find("从列表移除")
	if !ok {
		t.Fatal("找不到移除按钮")
	}
	if diff := remove.H - viewSource.H; diff > 2 || diff < -2 {
		t.Errorf("标题行查看来源与移除应使用一致的低调按钮样式：高度 %.1f vs %.1f DIP", viewSource.H, remove.H)
	}
	wantStats := "共 1 个文件 · 已处理 1 · 已入库 1 · 失败 0 · 跳过 0"
	if !tt.HasExactText(wantStats) {
		t.Errorf("统计应收敛为一行：%q", wantStats)
	}
	if tt.HasText("文件明细") || tt.HasText("还没有文件明细") {
		t.Error("没有文件明细时不应显示明细区块和空态文字")
	}
	if _, ok := tt.Find("task-progress-track-" + taskID); ok {
		t.Error("完成态任务卡不应再显示进度条")
	}
	if tt.HasText(shortPath(path)) {
		t.Error("任务卡不应再显示路径摘要")
	}
	checkClean(t, tt)
}

func TestFriendlyImportError(t *testing.T) {
	path := "/Users/flyme/Downloads/IMG_20230311_110425.jpg"
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "连接被拒绝",
			in:   `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务暂不可用：Post "http://127.0.0.1:8970/process/photo": dial tcp 127.0.0.1:8970: connect: connection refused`,
			want: "本地服务未启动，请在“设置 → 本地模型”启动后重试。",
		},
		{
			name: "模型未下载",
			in:   `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务暂不可用：看图模型尚未下载：权重缺失`,
			want: "本地服务缺少所需模型，请在“设置 → 本地模型”下载后重试。",
		},
		{
			name: "模型未就绪",
			in:   `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务暂不可用：嵌入模型尚未就绪`,
			want: "本地服务还在准备模型，请稍后重试。",
		},
		{
			name: "请求被拒绝",
			in:   `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务拒绝了请求：照片不存在`,
			want: "照片不存在",
		},
		{
			name: "其他错误",
			in:   `ark/pipeline: 加工照片 ` + path + `：本地服务没有返回画面描述`,
			want: "本地服务没有返回画面描述",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := friendly(tc.in, path); got != tc.want {
				t.Errorf("friendly() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestImportTaskIDShownInFull(t *testing.T) {
	taskID := "t_dniyoi4t280_8c794d68724f61e7"
	sh := New(nil)
	sh.ImportTasks.Set([]app.ImportTask{{
		ID: taskID, Title: taskID, SourceKind: "manual",
		Status: app.StoreTaskSucceeded, Total: 1, Done: 1,
	}})
	sh.ImportTab.Set("done")
	sh.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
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
	path := "/Users/flyme/Downloads/IMG_20230311_110425.jpg"
	rawError := `ark/pipeline: 加工照片 ` + path + `：ark/sidecar: 本地服务暂不可用：Post "http://127.0.0.1:8970/process/photo": dial tcp 127.0.0.1:8970: connect: connection refused`
	sh := New(nil)
	sh.ImportTasks.Set([]app.ImportTask{{
		ID: taskID, Title: "photos", SourceKind: "manual", Paths: []string{path},
		Status: app.StoreTaskFailed, Total: 1, Done: 1, Failed: 1,
	}})
	sh.ImportItems.Set([]app.ImportTaskItem{{
		ID: 1, TaskID: taskID, Path: path, State: app.StoreItemFailed, Error: rawError,
	}})
	sh.ImportTab.Set("active")
	sh.ActiveTaskID.Set(taskID)

	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("导入"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("导入进度"); err != nil {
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
		"共 1 个文件 · 已处理 1 · 已入库 0 · 失败 1 · 跳过 0",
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
	if !sh.ImportShowAll.Peek() {
		t.Error("文字可选中后，“查看全部”按钮仍应可用")
	}
	checkClean(t, tt)
}

// TestImportTaskSnapshot 把任务页的空态、运行中和完成态各画一帧，供人工查看。
func TestImportTaskSnapshot(t *testing.T) {
	started, release, checked := make(chan string, 8), make(chan struct{}), make(chan struct{}, 8)
	sh, tt, _ := importShell(t, &sidecartest.Fake{
		Caption: "海边日落，两人并肩坐在礁石上", Started: started, Release: release, Checked: checked,
	})
	tt.Frame()
	openImportPage(t, sh, tt, checked, true)
	save(t, tt.Image(), "import-task-empty")

	createTaskFromPicker(t, sh, tt)
	<-started
	waitTaskStatus(t, sh, tt, app.StoreTaskRunning)
	save(t, tt.Image(), "import-task-running")
	close(release)
	waitTaskStatus(t, sh, tt, app.StoreTaskSucceeded)
	save(t, tt.Image(), "import-task-done")
	checkClean(t, tt)
}
