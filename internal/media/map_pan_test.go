package media

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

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
