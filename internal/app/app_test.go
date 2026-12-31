package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uikit"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// TestSnapshot 把外壳在浅色和深色外观下各画一帧，存成图片，供人工查看。
func TestSnapshot(t *testing.T) {
	for _, c := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		a := newTestApp(nil, nil)
		tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{Dark: c.dark})
		defer tt.Close()
		tt.Frame()
		uitest.Save(t, tt.Image(), c.name)
		uitest.CheckClean(t, tt)
	}
}

// TestNavigation 点击侧栏的五项导航，页面随之切换。
func TestNavigation(t *testing.T) {
	a := newTestApp(nil, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	shown := tt.Texts()
	for _, n := range nav {
		count := 0
		for _, s := range shown {
			if s == n.Label {
				count++
			}
		}
		if count != 1 {
			t.Errorf("导航“%s”显示了 %d 次，文本：%v", n.Label, count, shown)
		}
	}
	for _, n := range nav {
		if err := tt.Click(n.Label); err != nil {
			t.Fatalf("点击“%s”：%v", n.Label, err)
		}
		tt.Frame()
		if got := a.Page.Peek(); got != n.ID {
			t.Errorf("点击“%s”后页面是 %q", n.Label, got)
		}
	}
	uitest.CheckClean(t, tt)
}

func TestWindowTitleBarProcessUsageIndicator(t *testing.T) {
	a := newTestApp(nil, nil)
	a.ProcessUsage.Set(processUsage{RSSBytes: 128 * 1024 * 1024, CPUPercent: 12.3})
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	want := "内存 128 MB · CPU 12.3%"
	if !tt.HasExactText(want) {
		t.Errorf("标题栏应显示进程资源指标：%q", want)
	}
	indicator, ok := tt.Find("进程资源指标")
	if !ok {
		t.Fatal("找不到进程资源指标")
	}
	if indicator.Y > 48 || indicator.X < 900 {
		t.Errorf("进程资源指标应位于标题栏右上角：%v", indicator)
	}
	uitest.CheckClean(t, tt)
}

// TestToastFollowsTitleBarHeight 验证 Toast 与标题栏共用同一份高度，
// 窗口控制按钮占位变化时两者一起移动。
func TestToastFollowsTitleBarHeight(t *testing.T) {
	a := newTestApp(nil, nil)
	const msg = "标题栏高度测试"
	var c *ui.Context
	tt := ui.NewTesterWith(func() {
		c = ui.Current()
		c.SetThemes(uikit.Theme(false), uikit.Theme(true))
		root(a)
		c.Toast(msg)
	}, 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	bar := ui.TitleBar{Height: 44, Left: 78, Bottom: 50}
	tt.SetTitleBar(bar)
	tt.Frame()

	r, ok := tt.Find(msg)
	if !ok {
		t.Fatalf("找不到 Toast：%q", msg)
	}
	if want := titleBarHeight(bar) + toastTitleBarGap; r.Y < want {
		t.Errorf("Toast 应在标题栏下方：Y = %v，期望不小于 %v", r.Y, want)
	}
	indicator, ok := tt.Find("进程资源指标")
	if !ok {
		t.Fatal("找不到进程资源指标")
	}
	if center := indicator.Y + indicator.H/2; center < 26 || center > 30 {
		t.Errorf("进程资源指标应在标题栏内垂直居中：%v，中心 %v", indicator, center)
	}
	uitest.CheckClean(t, tt)
}

// TestMountDoesNotWaitForProcessStats 验证标题栏的进程资源采样在后台进行：
// sidecar 的 /stats 卡住时，窗口依然能立即画出首帧。
func TestMountDoesNotWaitForProcessStats(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"ok","role":"all","embedding_loaded":true}`))
		case "/stats":
			select {
			case <-release:
			case <-r.Context().Done():
			}
			_, _ = w.Write([]byte(`{"rss_bytes":0,"peak_bytes":0,"cpu_seconds":0}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer close(release)

	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := newTestService(t, st, sidecar.NewClientWithURL(srv.URL, srv.Client()))
	a := newTestApp(svc, nil)

	mounted := make(chan *ui.Tester, 1)
	go func() {
		mounted <- ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	}()
	select {
	case tt := <-mounted:
		tt.Close()
	case <-time.After(time.Second):
		t.Fatal("进程资源采样阻塞了界面挂载")
	}
}

// TestToastAppearsBelowTitleBar 验证 Toast 在标题栏下方居中弹出，使用卡片浅色背景，
// 并且不会占页面高度、到时自动消失。
func TestToastAppearsBelowTitleBar(t *testing.T) {
	a := newTestApp(nil, nil)
	const msg = "正在打开浏览器授权 demo"
	const errMsg = "授权失败：boom"
	var c *ui.Context
	tt := ui.NewTesterWith(func() {
		c = ui.Current()
		c.SetThemes(uikit.Theme(false), uikit.Theme(true))
		root(a)
		c.Toast(msg)
	}, 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	r, ok := tt.Find(msg)
	if !ok {
		t.Fatalf("找不到 Toast：%q", msg)
	}
	if r.Y < 44 || r.Y > 90 {
		t.Errorf("Toast 应在标题栏下方：%v", r)
	}
	if center := r.X + r.W/2; center < 560 || center > 620 {
		t.Errorf("Toast 应水平居中：%v", r)
	}
	want := uitest.RGBOf(uikit.Theme(false).Surface, false)
	if got := uitest.ColorAt(tt.Image(), int(r.X+6), int(r.Y+6)); got != want {
		t.Errorf("Toast 背景应为卡片底色 %v，得到 %v", want, got)
	}

	c.Post(func() { c.AddToast(ui.Toast{Title: errMsg, Type: "error"}) })
	tt.Frame()
	if er, ok := tt.Find(errMsg); ok {
		wantErr := uitest.RGBOf(uikit.BadBg, false)
		if got := uitest.ColorAt(tt.Image(), int(er.X+6), int(er.Y+6)); got != wantErr {
			t.Errorf("错误 Toast 背景应为 %v，得到 %v", wantErr, got)
		}
	} else {
		t.Errorf("找不到错误 Toast：%q", errMsg)
	}

	tt.Advance(5 * time.Second)
	if tt.HasText(msg) || tt.HasText(errMsg) {
		t.Error("Toast 到时后仍然显示")
	}
	uitest.CheckClean(t, tt)
}

func TestSidebarDividerDrag(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	drag := func(toX float32) {
		from := ui.Point{X: a.SidebarWidth.Peek() - 0.5, Y: 350}
		tt.Drag(from, ui.Point{X: toX, Y: 350})
	}

	drag(a.SidebarWidth.Peek() + 60)
	if got := a.SidebarWidth.Peek(); got < 270 || got > 290 {
		t.Errorf("拖拽后侧栏宽度 = %v，期望约 280", got)
	}

	drag(1000)
	if got := a.SidebarWidth.Peek(); got != maxSidebarWidth {
		t.Errorf("向右拖到底侧栏宽度 = %v，期望 %v", got, maxSidebarWidth)
	}

	drag(0)
	if got := a.SidebarWidth.Peek(); got != minSidebarWidth {
		t.Errorf("向左拖到底侧栏宽度 = %v，期望 %v", got, minSidebarWidth)
	}
	uitest.CheckClean(t, tt)
}
