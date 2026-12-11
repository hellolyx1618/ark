package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	if !tt.HasText("处理中") || !tt.HasText("导入进度") || !tt.HasText("文件明细 · 最近 4 项") {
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
	close(release)
	if pauseErr != nil {
		t.Fatal(pauseErr)
	}
	waitTaskStatus(t, sh, tt, app.StoreTaskPaused)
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

// TestImportTaskCardProgressFills 保证任务卡片进度条按轨道宽度绘制，
// 100% 时填满，而不是固定画成 100 DIP。
func TestImportTaskCardProgressFills(t *testing.T) {
	sh := New(nil)
	taskID := "progress-done"
	sh.ImportTasks.Set([]app.ImportTask{{
		ID: taskID, Title: "photos", SourceKind: "manual", Paths: []string{"/Users/flyme/Downloads/photos"},
		Status: app.StoreTaskSucceeded, Total: 83, Done: 83, Success: 83,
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

	track, ok := tt.Find("task-progress-track-" + taskID)
	if !ok {
		t.Fatal("找不到任务卡片进度轨道")
	}
	fill, ok := tt.Find("task-progress-fill-" + taskID)
	if !ok {
		t.Fatal("找不到任务卡片进度条")
	}
	if diff := track.W - fill.W; diff > 1 || diff < -1 {
		t.Errorf("100%% 进度条应填满轨道：轨道 %.1f DIP，填充 %.1f DIP", track.W, fill.W)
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
