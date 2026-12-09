package gui

import (
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

// importShell 创建接入了真实服务层的外壳：记忆库在内存里，本地模型服务用替身。
func importShell(t *testing.T, fake *sidecartest.Fake) (*Shell, *ui.Tester) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sh := New(app.NewService(st, fake.Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	t.Cleanup(tt.Close)
	return sh, tt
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
// 导入在协程里进行，与界面的时钟无关，所以不能用 Advance 等它。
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

// waitIdle 等这一批导入结束：先等它开始，再等它停下。
func waitIdle(t *testing.T, sh *Shell, tt *ui.Tester) {
	t.Helper()
	waitUntil(t, tt, func() bool { return sh.Importing.Peek() })
	waitUntil(t, tt, func() bool { return !sh.Importing.Peek() })
}

func TestImportPhotos(t *testing.T) {
	started := make(chan string, 8)
	release := make(chan struct{})
	checked := make(chan struct{}, 8)
	sh, tt := importShell(t, &sidecartest.Fake{Caption: "海边日落", Started: started, Release: release, Checked: checked})
	sh.PickPhotos = func() ([]string, error) { return []string{"/photos/a.jpg", "/photos/b.jpg", "/photos/a.jpg"}, nil }
	tt.Frame()
	if !tt.HasText("本地服务未启动") {
		t.Fatal("还没有探测本地服务时，侧栏底部应显示“本地服务未启动”")
	}
	openImportPage(t, sh, tt, checked, true)
	if !sh.Sidecar.Peek() || tt.HasText("本地模型服务没有运行") {
		t.Fatal("本地服务在运行时不应再显示没有运行的提示")
	}

	if err := tt.Click("添加照片…"); err != nil {
		t.Fatal(err)
	}
	// 选好照片后，开始导入的请求由协程投递回主线程，取帧时才执行。
	waitUntil(t, tt, func() bool { return sh.Importing.Peek() })
	if got := <-started; got != "/photos/a.jpg" {
		t.Fatalf("应先处理第一张照片，实际开始处理 %s", got)
	}
	tt.Frame()
	// 处理是逐张进行的：第一张在处理，第二张在等待；重复选中的照片只算一次。
	if n := len(sh.Imports.Peek()); n != 2 {
		t.Fatalf("列表里应有 2 张照片（重复的路径只算一次），实际 %d 张", n)
	}
	if !sh.Importing.Peek() || !tt.HasText("正在处理 0 / 2：a.jpg") || !tt.HasText("正在处理……") || !tt.HasText("等待处理") {
		t.Error("导入进行时应显示当前处理的文件、进度，以及等待中的照片")
	}
	if !tt.HasText("处理中 0 / 2") {
		t.Error("侧栏底部应显示处理进度")
	}
	checkClean(t, tt)

	close(release) // 放行，替身会把两张照片都处理完
	waitIdle(t, sh, tt)
	for i, it := range sh.Imports.Peek() {
		if it.State != app.ImportDone || it.Detail != "海边日落" {
			t.Errorf("第 %d 张照片应导入成功并显示描述，实际 %+v", i, it)
		}
	}
	if !tt.HasText("海边日落") || !tt.HasText("记忆库共 2 条记忆") || !tt.HasText("已导入 2 张") {
		t.Error("导入完成后应显示照片的描述、记忆条数与结果小结")
	}
	if sh.Memories.Peek() != 2 || !tt.HasText("已就绪") || tt.HasText("重试没有完成的") {
		t.Errorf("导入完成后：记忆条数 %d；不应再显示重试按钮", sh.Memories.Peek())
	}
	checkClean(t, tt)

	// 再选一次同样的照片：列表里还是原来那两行，它们已经入库，这次全部跳过。
	if err := tt.Click("添加照片…"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, sh, tt)
	if n := len(sh.Imports.Peek()); n != 2 {
		t.Fatalf("再次选择同样的照片时不应追加新行，列表里应仍有 2 行，实际 %d 行", n)
	}
	for _, it := range sh.Imports.Peek() {
		if it.State != app.ImportSkipped {
			t.Errorf("已导入过的照片应跳过，实际 %+v", it)
		}
	}
	if !tt.HasText("之前已经导入过") || !tt.HasText("跳过 2 张") || sh.Memories.Peek() != 2 {
		t.Errorf("再次导入应提示跳过，记忆条数保持 2，实际 %d", sh.Memories.Peek())
	}
	checkClean(t, tt)
}

func TestImportShowsFailuresAndRetries(t *testing.T) {
	checked := make(chan struct{}, 8)
	fake := &sidecartest.Fake{PhotoStatus: 422, Checked: checked}
	sh, tt := importShell(t, fake)
	sh.PickPhotos = func() ([]string, error) { return []string{"/photos/broken.heic"}, nil }
	tt.Frame()
	openImportPage(t, sh, tt, checked, true)

	if err := tt.Click("添加照片…"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, sh, tt)
	// 失败原因去掉包名前缀后直接显示；没有处理完的照片可以重试。
	if !tt.HasText("导入失败：说明") || !tt.HasText("没有完成 1 张") || !tt.HasText("重试没有完成的") {
		t.Error("有照片导入失败时应显示原因、数量与重试按钮")
	}
	if sh.Memories.Peek() != 0 {
		t.Errorf("导入失败的照片不应入库，实际有 %d 条记忆", sh.Memories.Peek())
	}

	if err := tt.Click("重试没有完成的"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, sh, tt)
	if n := len(sh.Imports.Peek()); n != 1 {
		t.Errorf("重试不应往列表里追加新的行，实际 %d 行", n)
	}
	if sh.Imports.Peek()[0].State != app.ImportFailed {
		t.Errorf("重试后仍失败（替身总是拒绝），实际 %+v", sh.Imports.Peek()[0])
	}
	checkClean(t, tt)
}

func TestImportPageNeedsRunningSidecar(t *testing.T) {
	checked := make(chan struct{}, 8)
	sh, tt := importShell(t, &sidecartest.Fake{Checked: checked, HealthStatus: 503})
	tt.Frame()
	openImportPage(t, sh, tt, checked, false)
	if sh.Sidecar.Peek() || !tt.HasText("本地模型服务没有运行") || !tt.HasText("本地服务未启动") {
		t.Error("本地服务没有运行时，导入页与侧栏都应提示出来")
	}
	checkClean(t, tt)
}

// TestImportSnapshot 把导入页的两种状态各画一帧，存成图片，供人工查看。
func TestImportSnapshot(t *testing.T) {
	release := make(chan struct{})
	checked := make(chan struct{}, 8)
	sh, tt := importShell(t, &sidecartest.Fake{Caption: "海边日落，两人并肩坐在礁石上，远处有帆船", Started: make(chan string, 8), Release: release, Checked: checked})
	tt.Frame()
	openImportPage(t, sh, tt, checked, true)
	save(t, tt.Image(), "import-empty")

	sh.PickPhotos = func() ([]string, error) {
		return []string{"/Users/me/Pictures/IMG_2041.jpg", "/Users/me/Pictures/IMG_2042.jpg", "/Users/me/Pictures/IMG_2043.jpg"}, nil
	}
	if err := tt.Click("添加照片…"); err != nil {
		t.Fatal(err)
	}
	waitStarted := func() { waitUntil(t, tt, func() bool { return len(sh.Imports.Peek()) > 0 }) }
	waitStarted()
	// 让第一张处理完，第二张停在处理中，第三张等待。
	release <- struct{}{}
	waitUntil(t, tt, func() bool { return sh.Imports.Peek()[0].State == app.ImportDone })
	save(t, tt.Image(), "import-running")
	checkClean(t, tt)
	close(release)
	waitIdle(t, sh, tt)
	save(t, tt.Image(), "import-done")
}
