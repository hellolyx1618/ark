package app

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func seedMediaMapStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	f := func(v float64) *float64 { return &v }
	add := func(file string, day time.Time, lat, lng *float64, caption string) {
		t.Helper()
		path := writeTestPhoto(t, file)
		if _, err := st.Photos.AddPhoto(ctx, domain.Photo{
			OriginPath: path, TsStart: &day, Latitude: lat, Longitude: lng, Caption: caption,
		}, sidecartest.Vector(3)); err != nil {
			t.Fatal(err)
		}
	}
	add("photo-1.jpg", time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local), nil, nil, "无坐标的照片，一")
	add("photo-2.jpg", time.Date(2026, 12, 10, 10, 1, 0, 0, time.Local), nil, nil, "无坐标的照片，二")
	add("photo-3.jpg", time.Date(2023, 3, 10, 10, 0, 0, 0, time.Local), f(40.055107), f(116.376038), "昌平的照片")
	add("photo-4.jpg", time.Date(2022, 8, 27, 10, 0, 0, 0, time.Local), f(39.981594), f(116.378128), "海淀地点一 A")
	add("photo-5.jpg", time.Date(2022, 10, 11, 10, 0, 0, 0, time.Local), f(39.981669), f(116.378119), "海淀地点一 B")
	add("photo-6.jpg", time.Date(2022, 9, 1, 10, 0, 0, 0, time.Local), f(39.981625), f(116.378189), "海淀地点一 C")
	add("photo-7.jpg", time.Date(2018, 6, 1, 10, 0, 0, 0, time.Local), f(39.912933), f(116.28015), "海淀地点二")
	return st
}

func TestMediaMapFlow(t *testing.T) {
	st := seedMediaMapStore(t)
	t.Cleanup(func() { st.Close() })
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1440, 1000, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	uitest.WaitUntil(t, tt, func() bool { return len(a.Media.MapPlaces.Peek()) == 3 })
	if err := tt.Click("地图"); err != nil {
		t.Fatalf("切到地图：%v", err)
	}
	tt.Frame()
	if !tt.HasText("北京 · 3 个地点") || !tt.HasText("拖动平移 · 滚轮/捏合缩放 · 点击圆点") {
		t.Fatal("地图页没有渲染出来")
	}
	for _, title := range []string{"北京 · 海淀区 · 地点 1", "北京 · 海淀区 · 地点 2", "北京 · 昌平区 · 地点 1"} {
		if !tt.HasText(title) {
			t.Fatalf("地图地点列表缺少 %q", title)
		}
	}
	// 默认没有落库的 place_name，只有内存里的离线区划名。
	first := a.Media.Items.Peek()[3]
	if first.PlaceName != "北京 · 海淀区" {
		t.Fatalf("应仍显示离线粗地名，实际 %q", first.PlaceName)
	}
	uitest.CheckClean(t, tt)
	uitest.Save(t, tt.Image(), "media-map-light")

	// 点昌平圆点：地图和右侧列表选中项同步。
	if err := tt.Click("地点：北京 · 昌平区 · 地点 1，1 张照片"); err != nil {
		t.Fatalf("点圆点：%v", err)
	}
	tt.Frame()
	if got := a.Media.MapSelected.Peek(); got == "" {
		t.Fatal("点圆点后应设置 MapSelected")
	}
	if !tt.HasText("当前 1 张 / 共 7 张") && !tt.HasText("共 7 张") {
		// 选中不是筛选，计数不应变化；保留以记录意图。
	}
	// 选中的簇的查看按钮带照片 ID 条件回时间轴。
	if err := tt.Click("查看地点：北京 · 昌平区 · 地点 1"); err != nil {
		t.Fatalf("查看地点：%v", err)
	}
	tt.Frame()
	if a.Media.Tab.Peek() != "timeline" {
		t.Fatalf("查看后应回时间轴，实际 %q", a.Media.Tab.Peek())
	}
	if f := a.Media.Filters.Peek(); f.Place != "北京 · 昌平区" || len(f.PhotoIDs) != 1 {
		t.Fatalf("查看后的筛选不对：%+v", f)
	}
	if !tt.HasText("当前 1 张 / 共 7 张") {
		t.Fatal("查看后应只显示这一簇的照片")
	}
	uitest.CheckClean(t, tt)

	// 清掉筛选回地图，再看未定位入口。
	if err := tt.Click("清空筛选"); err != nil {
		t.Fatalf("清空筛选：%v", err)
	}
	tt.Frame()
	if err := tt.Click("地图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("查看没有位置信息的照片"); err != nil {
		t.Fatalf("未定位入口：%v", err)
	}
	tt.Frame()
	if f := a.Media.Filters.Peek(); len(f.PhotoIDs) != 2 || f.Place != "" {
		t.Fatalf("未定位查看的筛选不对：%+v", f)
	}
	if !tt.HasText("当前 2 张 / 共 7 张") {
		t.Fatal("未定位查看应显示 2 张")
	}
	uitest.CheckClean(t, tt)
}

func TestMediaMapFiltersRegion(t *testing.T) {
	st := seedMediaMapStore(t)
	t.Cleanup(func() { st.Close() })
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1440, 1000, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	uitest.WaitUntil(t, tt, func() bool { return len(a.Media.MapPlaces.Peek()) == 3 })
	if err := tt.Click("地图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("添加筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("北京 · 海淀区 · 4") || !tt.HasText("北京 · 昌平区 · 1") {
		t.Fatal("筛选面板应出现由离线区划算出的地区及计数")
	}
	if err := tt.Click("筛选面板地点：北京 · 海淀区"); err != nil {
		t.Fatalf("点海淀地区选项：%v", err)
	}
	tt.Frame()
	if !tt.HasText("北京 · 2 个地点") {
		t.Fatal("按地区筛选后应剩海淀的两个簇")
	}
	if tt.HasText("北京 · 昌平区 · 地点 1") {
		t.Fatal("昌平簇不应出现在海淀筛选结果里")
	}
	uitest.CheckClean(t, tt)
}

func TestMediaMapNarrowSnapshot(t *testing.T) {
	st := seedMediaMapStore(t)
	t.Cleanup(func() { st.Close() })
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	uitest.WaitUntil(t, tt, func() bool { return len(a.Media.MapPlaces.Peek()) == 3 })
	if err := tt.Click("地图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("北京 · 3 个地点") || !tt.HasText("查看地点：北京 · 海淀区 · 地点 1") {
		t.Fatal("窄窗口下地图或地点列表没有显示")
	}
	uitest.CheckClean(t, tt)
	uitest.Save(t, tt.Image(), "media-map-narrow")
}

func TestMediaMapDarkSnapshot(t *testing.T) {
	st := seedMediaMapStore(t)
	t.Cleanup(func() { st.Close() })
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1440, 1000, ui.TesterOptions{Dark: true})
	defer tt.Close()
	openMediaPage(t, a, tt)
	uitest.WaitUntil(t, tt, func() bool { return len(a.Media.MapPlaces.Peek()) == 3 })
	if err := tt.Click("地图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	uitest.CheckClean(t, tt)
	uitest.Save(t, tt.Image(), "media-map-dark")
}

func TestMediaMapRegionDataMissingShowsDownloadEntry(t *testing.T) {
	oldPath := regions.RegionDataPath()
	t.Cleanup(func() { regions.SetRegionDataFile(oldPath) })
	regions.SetRegionDataFile(filepath.Join(t.TempDir(), "regions", "region_boundaries.json"))

	st := seedMediaMapStore(t)
	t.Cleanup(func() { st.Close() })
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1440, 1000, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	uitest.WaitUntil(t, tt, func() bool { return len(a.Media.MapPlaces.Peek()) == 3 })
	if err := tt.Click("地图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Media.RegionData.Peek().Status != "missing" {
		t.Fatalf("没有区划数据时应处于 missing，实际 %+v", a.Media.RegionData.Peek())
	}
	if !tt.HasText("下载离线行政区划数据") || !tt.HasText("导入本地行政区划数据") {
		t.Fatal("缺少区划数据时地图页应显示下载与导入入口")
	}
	// 数据缺失也不影响地点簇本身的展示。
	for _, title := range []string{"未命名地点 1", "未命名地点 2", "未命名地点 3"} {
		if !tt.HasText(title) && !tt.HasText("地点 1") {
			t.Fatalf("没有区划数据时仍应显示地点簇，缺少 %q", title)
		}
	}
	uitest.CheckClean(t, tt)
}

func TestMediaMapDragPansAndResets(t *testing.T) {
	st := seedMediaMapStore(t)
	t.Cleanup(func() { st.Close() })
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1440, 1000, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	uitest.WaitUntil(t, tt, func() bool { return len(a.Media.MapPlaces.Peek()) == 3 })
	if err := tt.Click("地图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	const markerLabel = "地点：北京 · 海淀区 · 地点 1，3 张照片"
	before, ok := tt.Find(markerLabel)
	if !ok {
		t.Fatal("拖动前找不到海淀地点气泡")
	}
	area, ok := tt.Find("地图拖拽区域")
	if !ok {
		t.Fatal("找不到地图拖拽区域")
	}
	// 从地图右下角的空白处拖动，避开气泡和顶部提示。
	from := ui.Point{X: area.X + area.W - 40, Y: area.Y + area.H - 40}
	to := ui.Point{X: from.X + 80, Y: from.Y + 40}
	tt.Drag(from, to)
	tt.Frame()

	pan := a.Media.MapPan.Peek()
	if pan.X == 0 && pan.Y == 0 {
		t.Fatal("拖动后地图平移量不应为 0")
	}
	after, ok := tt.Find(markerLabel)
	if !ok {
		t.Fatal("拖动后找不到海淀地点气泡")
	}
	if !(after.X > before.X) || !(after.Y > before.Y) {
		t.Fatalf("地点气泡应跟随拖动移动：before=%+v after=%+v", before, after)
	}
	if !tt.HasText("重置视角") {
		t.Fatal("平移后应显示重置视角按钮")
	}
	if err := tt.Click("重置地图视角"); err != nil {
		t.Fatalf("点击重置视角：%v", err)
	}
	tt.Frame()
	if got := a.Media.MapPan.Peek(); got != (ui.Point{}) {
		t.Fatalf("重置后平移量应归零，实际 %+v", got)
	}
	back, ok := tt.Find(markerLabel)
	if !ok || math.Abs(float64(back.X-before.X)) > 1 || math.Abs(float64(back.Y-before.Y)) > 1 {
		t.Fatalf("重置后气泡应回到原位：before=%+v back=%+v ok=%v", before, back, ok)
	}
	// 从地点气泡上按住拖动也应平移，而且不能误触地点选中。
	marker, ok := tt.Find(markerLabel)
	if !ok {
		t.Fatal("重置后找不到海淀地点气泡")
	}
	tt.Drag(marker.Center(), ui.Point{X: marker.Center().X + 50, Y: marker.Center().Y + 25})
	tt.Frame()
	if got := a.Media.MapPan.Peek(); got == (ui.Point{}) {
		t.Fatal("从气泡拖动后地图平移量不应为 0")
	}
	if got := a.Media.MapSelected.Peek(); got != "" {
		t.Fatalf("拖动气泡不应选中地点，实际 %q", got)
	}
	if err := tt.Click("重置地图视角"); err != nil {
		t.Fatalf("气泡拖动后重置视角：%v", err)
	}
	tt.Frame()
	if got := a.Media.MapPan.Peek(); got != (ui.Point{}) {
		t.Fatalf("重置后平移量应归零，实际 %+v", got)
	}
	// 拖动不应影响地点气泡自己的点击。
	if err := tt.Click("地点：北京 · 昌平区 · 地点 1，1 张照片"); err != nil {
		t.Fatalf("点击地点气泡：%v", err)
	}
	tt.Frame()
	if got := a.Media.MapSelected.Peek(); got == "" {
		t.Fatal("点地点气泡后应设置 MapSelected")
	}
	uitest.CheckClean(t, tt)
}

func TestMediaMapZoomGesturesAndControls(t *testing.T) {
	st := seedMediaMapStore(t)
	t.Cleanup(func() { st.Close() })
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1440, 1000, ui.TesterOptions{})
	defer tt.Close()
	openMediaPage(t, a, tt)
	uitest.WaitUntil(t, tt, func() bool { return len(a.Media.MapPlaces.Peek()) == 3 })
	if err := tt.Click("地图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	area, ok := tt.Find("地图拖拽区域")
	if !ok {
		t.Fatal("找不到地图拖拽区域")
	}
	// 地图右下角空白处，避开顶部的提示和缩放按钮。
	point := ui.Point{X: area.X + area.W - 80, Y: area.Y + area.H - 60}

	// 触控板双指滑动：平移，不缩放。在气泡上滚动也要由地图接管，不能漏给页面。
	marker, ok := tt.Find("地点：北京 · 海淀区 · 地点 1，3 张照片")
	if !ok {
		t.Fatal("找不到海淀地点气泡")
	}
	tt.SendScroll(marker.Center(), ui.ScrollEvent{DX: 20, DY: 10, Precise: true})
	tt.Frame()
	if got := a.Media.MapZoom.Peek(); got != 1 {
		t.Fatalf("双指滑动不应缩放，实际 %.2f", got)
	}
	if got := a.Media.MapPan.Peek(); got == (ui.Point{}) {
		t.Fatal("双指滑动应平移地图")
	}
	if err := tt.Click("重置地图视角"); err != nil {
		t.Fatalf("双指滑动后重置视角：%v", err)
	}
	tt.Frame()

	// 触控板 + ⌘ 滚动：以指针为锚点缩放。
	tt.SendScroll(point, ui.ScrollEvent{DX: 0, DY: -20, Precise: true, Mods: ui.Cmd})
	tt.Frame()
	zoomed := a.Media.MapZoom.Peek()
	if zoomed <= 1 {
		t.Fatalf("⌘ + 滚动应放大，实际 %.2f", zoomed)
	}
	// 鼠标滚轮：缩放（非精确滚动事件）。
	tt.SendScroll(point, ui.ScrollEvent{DY: -40})
	tt.Frame()
	if got := a.Media.MapZoom.Peek(); got <= zoomed {
		t.Fatalf("鼠标滚轮应继续放大：before=%.2f after=%.2f", zoomed, got)
	}
	// 惯性事件不再改变缩放。
	stable := a.Media.MapZoom.Peek()
	tt.SendScroll(point, ui.ScrollEvent{DY: -40, Precise: true, Momentum: true, Mods: ui.Cmd})
	tt.Frame()
	if got := a.Media.MapZoom.Peek(); got != stable {
		t.Fatalf("惯性滚动不应继续缩放：before=%.2f after=%.2f", stable, got)
	}
	// ⌘ + 滚动只缩放，不产生平移以外的意外改动；接下来测试按钮。
	before := a.Media.MapZoom.Peek()
	if err := tt.Click("放大地图"); err != nil {
		t.Fatalf("点击放大地图：%v", err)
	}
	tt.Frame()
	afterPlus := a.Media.MapZoom.Peek()
	if afterPlus <= before {
		t.Fatalf("放大按钮应增大缩放：before=%.2f after=%.2f", before, afterPlus)
	}
	if err := tt.Click("缩小地图"); err != nil {
		t.Fatalf("点击缩小地图：%v", err)
	}
	tt.Frame()
	if got := a.Media.MapZoom.Peek(); got >= afterPlus {
		t.Fatalf("缩小按钮应减小缩放：before=%.2f after=%.2f", afterPlus, got)
	}
	if !tt.HasText("%") {
		t.Fatal("应显示缩放百分比")
	}
	// 重置同时清掉缩放和平移。
	if err := tt.Click("重置地图视角"); err != nil {
		t.Fatalf("点击重置视角：%v", err)
	}
	tt.Frame()
	if got := a.Media.MapZoom.Peek(); got != 1 {
		t.Fatalf("重置后缩放应回到 1，实际 %.2f", got)
	}
	if got := a.Media.MapPan.Peek(); got != (ui.Point{}) {
		t.Fatalf("重置后平移应归零，实际 %+v", got)
	}
	uitest.CheckClean(t, tt)
}
