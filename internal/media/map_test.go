package media

import (
	"math"
	"path/filepath"
	"slices"
	"testing"
)

import (
	"github.com/egoist/mygo/ui"
	"github.com/hellolyx1618/ark/internal/regions"
)

func floatPtr(v float64) *float64 { return &v }

func TestBuildMapPlacesClustersByDistance(t *testing.T) {
	items := []Item{
		{ID: 3, Latitude: floatPtr(40.055107116666662), Longitude: floatPtr(116.37603759749999)},
		{ID: 4, Latitude: floatPtr(39.981594444444447), Longitude: floatPtr(116.37812777777778)},
		{ID: 5, Latitude: floatPtr(39.981669444444449), Longitude: floatPtr(116.37811944444444)},
		{ID: 6, Latitude: floatPtr(39.981625), Longitude: floatPtr(116.37818888888889)},
		{ID: 7, Latitude: floatPtr(39.912933333333335), Longitude: floatPtr(116.28015)},
	}
	places := buildMapPlaces(items)
	if len(places) != 3 {
		t.Fatalf("5 个坐标应聚成 3 个地点簇，得到 %d：%+v", len(places), places)
	}
	var sizes []int
	for _, p := range places {
		sizes = append(sizes, len(p.PhotoIDs))
	}
	slices.Sort(sizes)
	if !slices.Equal(sizes, []int{1, 1, 3}) {
		t.Fatalf("簇大小应为 1,1,3：%v", sizes)
	}
	for _, p := range places {
		if p.Region == "" {
			t.Fatalf("簇 %+v 应能命中离线区县", p)
		}
		if len(p.PhotoIDs) == 3 && (p.Region != "北京 · 海淀区" || p.RegionLevel != "district") {
			t.Fatalf("三张照片的簇应落在北京 · 海淀区：%+v", p)
		}
	}
	// 有名字的区县下面有两个簇，用地点 1/2 区分。
	titles := map[string]bool{}
	for _, p := range places {
		titles[p.Title] = true
	}
	for _, want := range []string{"北京 · 海淀区 · 地点 1", "北京 · 海淀区 · 地点 2", "北京 · 昌平区 · 地点 1"} {
		if !titles[want] {
			t.Errorf("缺少地点标题 %q：%v", want, titles)
		}
	}
}

func TestAnnotateRegionLabels(t *testing.T) {
	items := []Item{
		{ID: 1, Latitude: floatPtr(39.9816), Longitude: floatPtr(116.3781)},
		{ID: 2, Latitude: floatPtr(34.26316), Longitude: floatPtr(108.94802)},
		{ID: 3, Latitude: floatPtr(0), Longitude: floatPtr(0)},
		{ID: 4, PlaceName: "青岛"},
		{ID: 5},
	}
	AnnotateRegionLabels(items)
	if items[0].PlaceName != "北京 · 海淀区" || items[1].PlaceName != "陕西 · 新城区" {
		t.Fatalf("离线粗地名不对：%q, %q", items[0].PlaceName, items[1].PlaceName)
	}
	if items[2].PlaceName != "" || items[3].PlaceName != "青岛" || items[4].PlaceName != "" {
		t.Fatalf("找不到 / 已有 / 无坐标记录不应被覆盖：%q %q %q", items[2].PlaceName, items[3].PlaceName, items[4].PlaceName)
	}
}

func TestAnnotateRegionLabelsWithoutRegionData(t *testing.T) {
	oldPath := regions.RegionDataPath()
	t.Cleanup(func() { regions.SetRegionDataFile(oldPath) })
	regions.SetRegionDataFile(filepath.Join(t.TempDir(), "missing.json"))

	items := []Item{{ID: 1, Latitude: floatPtr(39.9816), Longitude: floatPtr(116.3781)}}
	AnnotateRegionLabels(items)
	if items[0].PlaceName != "" {
		t.Fatalf("没有区划数据时不应编造地名：%q", items[0].PlaceName)
	}
}

func TestBuildMapPlacesNoCoords(t *testing.T) {
	if got := buildMapPlaces([]Item{{ID: 1}}); len(got) != 0 {
		t.Fatalf("没有坐标时不应生成簇：%+v", got)
	}
}

func TestMapRegionDrawDataReusesPathsForSameViewport(t *testing.T) {
	base := mapViewport{minLng: 100, maxLng: 110, minLat: 30, maxLat: 40}
	first := mapRegionDrawData(base)
	if len(first.features) == 0 {
		t.Fatal("合成区划数据应生成绘制路径")
	}
	second := mapRegionDrawData(base)
	if &first.features[0] != &second.features[0] {
		t.Fatal("同一区划版本和基础视野应复用已缓存的路径")
	}

	other := mapRegionDrawData(mapViewport{minLng: 100, maxLng: 120, minLat: 25, maxLat: 45})
	if &other.features[0] == &first.features[0] {
		t.Fatal("基础视野变化后应重建路径")
	}
}

func TestMapViewportWithPanMovesPointsByCanvasPixels(t *testing.T) {
	base := mapViewport{minLng: 100, maxLng: 110, minLat: 30, maxLat: 40}
	const lat, lng = 35.0, 105.0
	x0, y0 := mapProject(base, lat, lng)

	moved := mapViewportWithPan(base, ui.Point{X: 90, Y: -60})
	if got := moved.maxLng - moved.minLng; math.Abs(got-(base.maxLng-base.minLng)) > 1e-9 {
		t.Errorf("平移不应改变经度跨度：%v", got)
	}
	if got := moved.maxLat - moved.minLat; math.Abs(got-(base.maxLat-base.minLat)) > 1e-9 {
		t.Errorf("平移不应改变纬度跨度：%v", got)
	}
	x1, y1 := mapProject(moved, lat, lng)
	if math.Abs(float64(x1-x0-90)) > 1e-3 || math.Abs(float64(y1-y0+60)) > 1e-3 {
		t.Errorf("drag (90,-60) 后点应在画布上移动同样距离：before=(%v,%v) after=(%v,%v)", x0, y0, x1, y1)
	}
	if got := mapViewportWithPan(base, ui.Point{}); got != base {
		t.Errorf("零平移应保持原视野：%+v", got)
	}
}

func TestZoomMapAtKeepsAnchorAndClamps(t *testing.T) {
	m := &Model{
		MapPan:  ui.NewSignal(ui.Point{X: 15, Y: -20}),
		MapZoom: ui.NewSignal(float32(1)),
	}
	base := mapViewport{minLng: 100, maxLng: 110, minLat: 30, maxLat: 40}
	const anchorX, anchorY = 300.0, 200.0
	before := mapViewportFor(base, m.MapPan.Peek(), m.MapZoom.Peek())
	lng := before.minLng + anchorX/mapCanvasW*(before.maxLng-before.minLng)
	lat := before.maxLat - anchorY/mapCanvasH*(before.maxLat-before.minLat)

	m.zoomMapAt(anchorX, anchorY, 2)
	if got := m.MapZoom.Peek(); got != 2 {
		t.Fatalf("缩放后倍率应为 2，实际 %v", got)
	}
	after := mapViewportFor(base, m.MapPan.Peek(), m.MapZoom.Peek())
	x, y := mapProject(after, lat, lng)
	if math.Abs(float64(x-anchorX)) > 0.01 || math.Abs(float64(y-anchorY)) > 0.01 {
		t.Errorf("锚点缩放后指针下的经纬度应保持不动：before=(%v,%v) after=(%v,%v)", anchorX, anchorY, x, y)
	}

	m.zoomMapAt(anchorX, anchorY, 1000)
	if got := m.MapZoom.Peek(); got != mapZoomMax {
		t.Errorf("缩放上限应为 %v，实际 %v", mapZoomMax, got)
	}
	m.zoomMapAt(anchorX, anchorY, 0.00001)
	if got := m.MapZoom.Peek(); got != mapZoomMin {
		t.Errorf("缩放下限应为 %v，实际 %v", mapZoomMin, got)
	}
}

func TestMapViewportForZoomsAroundCenter(t *testing.T) {
	base := mapViewport{minLng: 100, maxLng: 110, minLat: 30, maxLat: 40}
	zoom := mapViewportFor(base, ui.Point{}, 2)
	if got := zoom.maxLng - zoom.minLng; math.Abs(got-5) > 1e-9 {
		t.Errorf("2 倍缩放后经度跨度应为 5，实际 %v", got)
	}
	if got := zoom.maxLat - zoom.minLat; math.Abs(got-5) > 1e-9 {
		t.Errorf("2 倍缩放后纬度跨度应为 5，实际 %v", got)
	}
	if got := (zoom.minLng + zoom.maxLng) / 2; got != 105 {
		t.Errorf("缩放不应改变中心经度：%v", got)
	}
	if got := (zoom.minLat + zoom.maxLat) / 2; got != 35 {
		t.Errorf("缩放不应改变中心纬度：%v", got)
	}
}
