package media

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
)

const (
	mapCanvasW = 900
	mapCanvasH = 600
	// mapPanThreshold 是指针移动多少 DIP 后才开始平移，低于它视为点击时的手抖。
	mapPanThreshold = 4
	// mapZoomMin / mapZoomMax / mapZoomStep 是缩放范围与 ± 按钮的步长。
	mapZoomMin  = 1.0
	mapZoomMax  = 12.0
	mapZoomStep = 1.25
)

// mapGroup 是当前筛选结果里的一个地点簇：簇的范围来自全库聚类，照片和计数
// 只来自当前可见的照片。
type mapGroup struct {
	Place MapPlace
	Items []Item
}

type mapViewport struct {
	minLng, maxLng float64
	minLat, maxLat float64
}

func mapGroupsFrom(places []MapPlace, visible []Item) []mapGroup {
	byID := make(map[int64]Item, len(visible))
	for _, item := range visible {
		byID[item.ID] = item
	}
	groups := make([]mapGroup, 0, len(places))
	for _, place := range places {
		g := mapGroup{Place: place}
		for _, id := range place.PhotoIDs {
			if item, ok := byID[id]; ok {
				g.Items = append(g.Items, item)
			}
		}
		if len(g.Items) > 0 {
			groups = append(groups, g)
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if len(groups[i].Items) != len(groups[j].Items) {
			return len(groups[i].Items) > len(groups[j].Items)
		}
		a, b := mapLatest(groups[i].Items), mapLatest(groups[j].Items)
		if !sameTime(a.TsStart, b.TsStart) {
			return mapTimeAfter(a.TsStart, b.TsStart)
		}
		return groups[i].Place.Key < groups[j].Place.Key
	})
	return groups
}

func mapLatest(items []Item) Item {
	best := Item{ID: -1}
	for _, item := range items {
		if best.ID < 0 || mapTimeAfter(item.TsStart, best.TsStart) ||
			(sameTime(item.TsStart, best.TsStart) && item.ID > best.ID) {
			best = item
		}
	}
	return best
}

func mapTimeAfter(a, b *time.Time) bool {
	if a == nil {
		return false
	}
	if b == nil {
		return true
	}
	return a.After(*b)
}

// fitMapViewport 按当前显示的簇自动算一个固定视野。经度按纬度余弦修正，
// 900×600 的两轴比例一致；至少留出一点余量，单簇时不会无限放大。
func fitMapViewport(groups []mapGroup) mapViewport {
	if len(groups) == 0 {
		return mapViewport{}
	}
	minLat, maxLat := groups[0].Place.CenterLat, groups[0].Place.CenterLat
	minLng, maxLng := groups[0].Place.CenterLng, groups[0].Place.CenterLng
	for _, g := range groups[1:] {
		minLat = math.Min(minLat, g.Place.CenterLat)
		maxLat = math.Max(maxLat, g.Place.CenterLat)
		minLng = math.Min(minLng, g.Place.CenterLng)
		maxLng = math.Max(maxLng, g.Place.CenterLng)
	}
	midLat := (minLat + maxLat) / 2
	midLng := (minLng + maxLng) / 2
	cosLat := math.Max(math.Cos(midLat*math.Pi/180), 0.2)
	latSpan := maxLat - minLat
	lonAsLat := (maxLng - minLng) * cosLat / (float64(mapCanvasW) / float64(mapCanvasH))
	if lonAsLat > latSpan {
		latSpan = lonAsLat
	}
	latSpan *= 1.35
	if latSpan < 0.05 {
		latSpan = 0.05
	}
	lngSpan := latSpan * float64(mapCanvasW) / float64(mapCanvasH) / cosLat
	return mapViewport{
		minLat: midLat - latSpan/2, maxLat: midLat + latSpan/2,
		minLng: midLng - lngSpan/2, maxLng: midLng + lngSpan/2,
	}
}

func mapProject(vp mapViewport, lat, lng float64) (float32, float32) {
	x := (lng - vp.minLng) / (vp.maxLng - vp.minLng) * mapCanvasW
	y := (vp.maxLat - lat) / (vp.maxLat - vp.minLat) * mapCanvasH
	return float32(x), float32(y)
}

func mapPercent(vp mapViewport, lat, lng float64) (float32, float32) {
	x, y := mapProject(vp, lat, lng)
	return x / mapCanvasW * 100, y / mapCanvasH * 100
}

// mapViewportFor 在自动适配的视野上叠加缩放倍率和用户拖动产生的偏移。pan 的
// 单位是 900×600 画布像素：向右拖时视野向西移动，向下拖时视野向北移动，地点
// 跟随指针；缩放以自动视野的中心为基准，再通过调整 pan 实现指针锚点缩放。
func mapViewportFor(vp mapViewport, pan ui.Point, zoom float32) mapViewport {
	if vp.maxLng <= vp.minLng || vp.maxLat <= vp.minLat {
		return vp
	}
	if zoom < mapZoomMin {
		zoom = mapZoomMin
	}
	if zoom > mapZoomMax {
		zoom = mapZoomMax
	}
	lngSpan := (vp.maxLng - vp.minLng) / float64(zoom)
	latSpan := (vp.maxLat - vp.minLat) / float64(zoom)
	midLng := (vp.minLng + vp.maxLng) / 2
	midLat := (vp.minLat + vp.maxLat) / 2
	lngShift := float64(pan.X) / mapCanvasW * lngSpan
	latShift := float64(pan.Y) / mapCanvasH * latSpan
	return mapViewport{
		minLng: midLng - lngSpan/2 - lngShift, maxLng: midLng + lngSpan/2 - lngShift,
		minLat: midLat - latSpan/2 + latShift, maxLat: midLat + latSpan/2 + latShift,
	}
}

// mapViewportWithPan 是未缩放时的视野换算，保留给只需要平移的调用方和测试。
func mapViewportWithPan(vp mapViewport, pan ui.Point) mapViewport {
	return mapViewportFor(vp, pan, 1)
}

func mapPanIsZero(pan ui.Point) bool { return pan.X == 0 && pan.Y == 0 }

func clampMapZoom(zoom float32) float32 {
	if zoom < mapZoomMin {
		return mapZoomMin
	}
	if zoom > mapZoomMax {
		return mapZoomMax
	}
	return zoom
}

func mapCanvasPoint(x, y float32, bounds ui.Rect) (float32, float32) {
	if bounds.W <= 0 || bounds.H <= 0 {
		return 0, 0
	}
	return x / bounds.W * mapCanvasW, y / bounds.H * mapCanvasH
}

// mapWheelZoomFactor 把滚动量换算成缩放倍率：向上（dy 为负）放大，向下缩小。
func mapWheelZoomFactor(dy float32) float32 {
	return float32(math.Exp(-float64(dy) * 0.003))
}

// panMapByScroll 用触控板双指滑动平移地图，方向和平台的自然滚动设置一致：
// 向上的滑动让地图内容向上走。惯性滚动也按同样方向平移。
func (m *Model) panMapByScroll(dx, dy float32, bounds ui.Rect) {
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	m.MapPan.Update(func(pan ui.Point) ui.Point {
		return ui.Point{
			X: pan.X - dx*mapCanvasW/bounds.W,
			Y: pan.Y - dy*mapCanvasH/bounds.H,
		}
	})
}

// zoomMapAt 以画布坐标 (canvasX, canvasY) 处的经纬度为锚点缩放。缩放前后锚点
// 在屏幕上的位置不变：先更新倍率，再按倍率差修正平移偏移。
func (m *Model) zoomMapAt(canvasX, canvasY, factor float32) {
	if factor <= 0 || math.IsNaN(float64(factor)) || math.IsInf(float64(factor), 0) {
		return
	}
	old := m.MapZoom.Peek()
	if old < mapZoomMin {
		old = mapZoomMin
	}
	next := clampMapZoom(old * factor)
	if next == old {
		return
	}
	k := next/old - 1
	pan := m.MapPan.Peek()
	m.MapZoom.Set(next)
	m.MapPan.Set(ui.Point{
		X: pan.X - (canvasX-mapCanvasW/2-pan.X)*k,
		Y: pan.Y - (canvasY-mapCanvasH/2-pan.Y)*k,
	})
}

// mapViewIsDefault 报告地图是否处于自动适配全部地点的初始视野（没有平移或缩放）。
func (m *Model) mapViewIsDefault() bool {
	zoom := m.MapZoom.Get()
	return mapPanIsZero(m.MapPan.Get()) && zoom <= mapZoomMin
}

// resetMapView 回到自动适配全部地点的视野：平移、缩放和进行中的拖动状态都清零。
func (m *Model) resetMapView() {
	if !mapPanIsZero(m.MapPan.Peek()) {
		m.MapPan.Set(ui.Point{})
	}
	if m.MapZoom.Peek() > mapZoomMin {
		m.MapZoom.Set(1)
	}
	if m.MapPanning.Peek() {
		m.MapPanning.Set(false)
	}
	m.mapDragActive = false
	m.mapDragMoved = false
	m.mapDragClickSuppress = false
}

// onMapPointer 处理地图上的指针拖动，可以从空白处或地点气泡上开始。指针按下后
// 先超过一个小阈值才算拖动，避免轻微抖动被当成平移；按住期间由系统把指针捕获到
// 被按下的元素，移出地图也继续。坐标一律用窗口坐标，避免指针捕获的元素自己跟着
// 平移时坐标基准一起移动。bounds 是地图画布的位置和大小。
func (m *Model) onMapPointer(ev ui.PointerEvent, bounds ui.Rect) {
	switch ev.Kind {
	case ui.PointerPress:
		if ev.Button != 0 {
			return
		}
		m.mapDragActive = true
		m.mapDragMoved = false
		m.mapDragClickSuppress = false
		m.mapDragStart = ev.Window
		m.mapDragLast = ev.Window
		m.mapPanStart = m.MapPan.Peek()
	case ui.PointerMove:
		if !m.mapDragActive || ev.Button != 0 {
			return
		}
		pos := ev.Window
		if !m.mapDragMoved {
			dx, dy := pos.X-m.mapDragStart.X, pos.Y-m.mapDragStart.Y
			if dx*dx+dy*dy < mapPanThreshold*mapPanThreshold {
				return
			}
			m.mapDragMoved = true
			m.mapDragClickSuppress = true
			m.MapPanning.Set(true)
		}
		dx, dy := pos.X-m.mapDragLast.X, pos.Y-m.mapDragLast.Y
		m.mapDragLast = pos
		if bounds.W <= 0 || bounds.H <= 0 {
			return
		}
		m.MapPan.Update(func(pan ui.Point) ui.Point {
			return ui.Point{
				X: pan.X + dx*mapCanvasW/bounds.W,
				Y: pan.Y + dy*mapCanvasH/bounds.H,
			}
		})
	case ui.PointerRelease:
		m.mapDragActive = false
		m.mapDragMoved = false
		if m.MapPanning.Peek() {
			m.MapPanning.Set(false)
		}
	case ui.PointerCancel:
		if m.mapDragActive {
			m.MapPan.Set(m.mapPanStart)
		}
		m.mapDragActive = false
		m.mapDragMoved = false
		if m.MapPanning.Peek() {
			m.MapPanning.Set(false)
		}
	}
}

func countLocated(items []Item) int {
	n := 0
	for _, item := range items {
		if item.Latitude != nil && item.Longitude != nil {
			n++
		}
	}
	return n
}

func countUnlocated(items []Item) int {
	n := 0
	for _, item := range items {
		if item.Latitude == nil || item.Longitude == nil {
			n++
		}
	}
	return n
}

func mapMonthRange(items []Item) string {
	first, last := "", ""
	for _, item := range items {
		if item.TsStart == nil {
			continue
		}
		v := item.TsStart.Local().Format("2006.01")
		if first == "" || v < first {
			first = v
		}
		if last == "" || v > last {
			last = v
		}
	}
	if first == "" {
		return "时间未知"
	}
	if first == last {
		return first
	}
	return first + " — " + last
}

func mapScopeLabel(groups []mapGroup) string {
	seen := map[string]bool{}
	scope := ""
	for _, g := range groups {
		province := strings.SplitN(g.Place.Region, " · ", 2)[0]
		if province == "" || seen[province] {
			continue
		}
		seen[province] = true
		if scope == "" {
			scope = province
		}
	}
	if len(seen) != 1 {
		scope = "离线区划"
	}
	return fmt.Sprintf("%s · %d 个地点", scope, len(groups))
}

// ---------- 视图 ----------

func mapView(m *Model) {
	q := strings.TrimSpace(m.Query.Get())
	st := m.Search.Get()
	if q != "" {
		if st.Query != q || st.Status == SearchLoading {
			searchLoadingState()
			return
		}
		if st.Status == SearchFailed {
			searchFailedState(m, st)
			return
		}
	}

	regionDataBanner(m)

	visible := m.visibleItems()
	groups := mapGroupsFrom(m.MapPlaces.Get(), visible)
	if len(groups) == 0 {
		mapEmptyState(m, visible)
		return
	}
	if q != "" && st.Status == SearchFallback {
		searchFallbackBanner(m)
	}

	selected := m.MapSelected.Get()
	if !mapGroupExists(groups, selected) {
		selected = groups[0].Place.Key
	}
	vp := fitMapViewport(groups)

	ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Start)).Children(func() {
			mapCard(m, groups, selected, vp)
			mapSidePanel(m, groups, selected)
		})
	})
}

func mapGroupExists(groups []mapGroup, key string) bool {
	for _, g := range groups {
		if g.Place.Key == key {
			return true
		}
	}
	return false
}

func mapEmptyState(m *Model, visible []Item) {
	active := m.Filters.Peek().Active() || strings.TrimSpace(m.Query.Peek()) != ""
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(70, 0)), s.Align(s.Center), s.Gap(8)).Children(func() {
		if len(visible) == 0 {
			ui.Text("没有找到相关照片").Style(s.FontSize(16), s.FontWeight(s.Medium))
			ui.Text("换一种说法，或者清空搜索与筛选条件再试试。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		} else {
			ui.Text("当前结果里没有带位置的照片").Style(s.FontSize(16), s.FontWeight(s.Medium))
			ui.Text(fmt.Sprintf("这 %d 张照片没有经纬度，不会出现在地图上。", len(visible))).
				Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}
		if active {
			ui.Button("清空筛选").Label("清空筛选").Style(mediaLinkStyle).OnClick(func() { m.clearAll() })
		}
	})
}

func mapCard(m *Model, groups []mapGroup, selected string, vp mapViewport) {
	selectedRegion := ""
	for _, g := range groups {
		if g.Place.Key == selected {
			selectedRegion = g.Place.Region
			break
		}
	}
	var mapBox ui.Element
	ui.Column().Style(
		s.Grow(1), s.Basis(0), s.MinWidth(0), s.Background(mapPaper),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(16), s.Overflow(s.Clip),
	).Children(func() {
		ui.Box().Ref(&mapBox).Style(
			s.Width(s.Fill), s.AspectRatio(float32(mapCanvasW)/float32(mapCanvasH)),
			s.Position(s.Relative), s.Overflow(s.Clip), s.Background(mapPaper),
		).OnPinch(func(pn ui.Pinch) {
			// Mac 触控板捏合：Scale 是相对上一个事件的增量倍率。
			bounds := mapBox.Bounds()
			x, y := mapCanvasPoint(pn.X, pn.Y, bounds)
			m.zoomMapAt(x, y, pn.Scale)
			mapBox.Repaint()
		}).OnScroll(func(ev ui.ScrollEvent) bool {
			// 地图在媒体库的 ScrollView 里：这里必须消费滚动，否则页面会跟着滚。
			// 惯性事件不再缩放或平移，避免松手后视图还在变。
			if ev.Momentum {
				return true
			}
			bounds := mapBox.Bounds()
			if bounds.W <= 0 || bounds.H <= 0 {
				return true
			}
			dx, dy := ev.Distance()
			switch {
			case ev.Mods&(ui.Cmd|ui.Ctrl) != 0 || !ev.Precise:
				// 鼠标滚轮，或触控板按住 ⌘ / Ctrl：以指针为锚点缩放。
				x, y := mapCanvasPoint(ev.X, ev.Y, bounds)
				m.zoomMapAt(x, y, mapWheelZoomFactor(dy))
			default:
				// 触控板双指滑动：平移地图。
				m.panMapByScroll(dx, dy, bounds)
			}
			mapBox.Repaint()
			return true
		}).Draw(func(p *ui.Painter, r ui.Rect) {
			// Draw 不订阅信号：平移、缩放后由事件处理器和按钮显式 Repaint。
			pan, zoom := m.MapPan.Peek(), m.MapZoom.Peek()
			painted := mapViewportFor(vp, pan, zoom)
			p.Clip(r, 0, func() {
				p.Transform(ui.Translation(r.X, r.Y).Then(ui.Scaling(r.W/mapCanvasW, r.H/mapCanvasH)), func() {
					paintMapBackground(p, vp, painted, pan, zoom, selectedRegion)
				})
			})
		}).Children(func() {
			// 位于地点气泡下方的拖拽层：只有没点到气泡或按钮的空白处才接收拖动。
			ui.Box().Label("地图拖拽区域").Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Cursor(func() s.CursorShape {
					if m.MapPanning.Get() {
						return s.CursorGrabbing
					}
					return s.CursorGrab
				}),
			).OnPointer(func(ev ui.PointerEvent) {
				m.onMapPointer(ev, mapBox.Bounds())
				mapBox.Repaint()
			})
			ui.Row().Style(
				s.Position(s.Absolute), s.Left(12), s.Top(12), s.Padding(s.Pad(4, 9)),
				s.Radius(999), s.Background(s.Palette.Surface), s.BorderWidth(1),
				s.BorderColor(s.Palette.Border), s.Gap(4), s.Align(s.Center),
			).IgnoreInput(true).Children(func() {
				ui.Icon(icons.MapPin()).Style(s.Width(13), s.Height(13), s.TextColor(mediaAccentInk), s.NoShrink(true))
				ui.Text(mapScopeLabel(groups)).Style(s.FontSize(11), s.FontWeight(s.Medium))
			})
			ui.Row().Style(
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(12),
				s.Padding(s.Pad(0, 12)), s.Justify(s.End), s.Gap(6), s.Align(s.Center),
			).PassThrough(true).Children(func() {
				ui.Text("拖动平移 · 滚轮/捏合缩放 · 点击圆点").Style(
					s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.Background(s.Palette.Surface),
					s.Padding(s.Pad(3, 8)), s.Radius(999), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
				).IgnoreInput(true)
				ui.Row().Style(mapZoomPillStyle).Children(func() {
					ui.Button("−").Label("缩小地图").Style(mapZoomButtonStyle).OnClick(func() {
						m.zoomMapAt(mapCanvasW/2, mapCanvasH/2, 1/mapZoomStep)
						mapBox.Repaint()
					})
					ui.Text(func() string {
						z := m.MapZoom.Get()
						if z < mapZoomMin {
							z = mapZoomMin
						}
						return fmt.Sprintf("%d%%", int(math.Round(float64(z*100))))
					}).Label("地图缩放比例").Style(s.MinWidth(34), s.Align(s.Center), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
					ui.Button("+").Label("放大地图").Style(mapZoomButtonStyle).OnClick(func() {
						m.zoomMapAt(mapCanvasW/2, mapCanvasH/2, mapZoomStep)
						mapBox.Repaint()
					})
				})
				ui.Show(func() bool { return !m.mapViewIsDefault() }, func() {
					ui.Button("重置视角").Label("重置地图视角").Style(mapResetStyle).OnClick(func() {
						m.resetMapView()
						mapBox.Repaint()
					})
				})
			})
			for _, g := range groups {
				mapMarker(m, g, vp, g.Place.Key == selected, &mapBox)
			}
		})
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(s.Pad(8, 12)), s.Gap(7), s.Align(s.Center),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Icon(icons.Info()).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text("圆点数字 = 照片数 · 区县/城市名来自离线行政区划边界，不是详细地址 · 可拖动平移、滚轮/捏合缩放").
				Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
		})
	})
}

var mapResetStyle = s.Of(
	s.Padding(s.Pad(3, 8)), s.Radius(999), s.Background(s.Palette.Surface),
	s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(10.5),
	s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
	s.Hover(s.Background(mediaSubtle)),
)

var mapZoomPillStyle = s.Of(
	s.Padding(s.Pad(2, 4)), s.Radius(999), s.Background(s.Palette.Surface),
	s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Gap(2), s.Align(s.Center),
)

var mapZoomButtonStyle = s.Of(
	s.Width(22), s.Height(22), s.Padding(0), s.Radius(999), s.Align(s.Center), s.Justify(s.Center),
	s.Background(s.Transparent), s.BorderWidth(0), s.FontSize(13), s.TextColor(s.Palette.Text),
	s.Cursor(s.CursorPointer), s.Hover(s.Background(mediaSubtle)),
)

func mapMarker(m *Model, g mapGroup, vp mapViewport, selected bool, mapBox *ui.Element) {
	lat, lng := g.Place.CenterLat, g.Place.CenterLng
	d := float32(32)
	if len(g.Items) > 1 {
		d = 42
	}
	if selected {
		d += 6
	}
	ui.Column().Style(
		s.Position(s.Absolute),
		s.Left(func() s.Length {
			x, _ := mapPercent(mapViewportFor(vp, m.MapPan.Get(), m.MapZoom.Get()), lat, lng)
			return s.Percent(x)
		}),
		s.Top(func() s.Length {
			_, y := mapPercent(mapViewportFor(vp, m.MapPan.Get(), m.MapZoom.Get()), lat, lng)
			return s.Percent(y)
		}),
		s.TranslatePercent(-50, -50), s.Align(s.Center), s.Gap(4), s.NoShrink(true),
		s.Cursor(func() s.CursorShape {
			if m.MapPanning.Get() {
				return s.CursorGrabbing
			}
			return s.CursorPointer
		}),
	).Label(fmt.Sprintf("地点：%s，%d 张照片", g.Place.Title, len(g.Items))).
		OnPointer(func(ev ui.PointerEvent) {
			m.onMapPointer(ev, mapBox.Bounds())
			mapBox.Repaint()
		}).
		OnClick(func() {
			if m.mapDragClickSuppress {
				m.mapDragClickSuppress = false
				return
			}
			m.selectMapPlace(g.Place.Key)
		}).Children(func() {
		ui.Box().Style(
			s.Width(d), s.Height(d), s.Radius(999), s.Align(s.Center), s.Justify(s.Center),
			s.Background(selectedBubble(selected)), s.BorderWidth(2),
			s.BorderColor(mapBubbleBorder(selected)),
			s.Shadow(s.BoxShadow{Y: 2, Blur: 6, Color: s.RGBA(80, 50, 20, 0.22)}),
		).Children(func() {
			ui.Text(strconv.Itoa(len(g.Items))).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(mapBubbleText(selected)))
		})
		ui.Text(g.Place.Title).Style(
			s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(mapLabelText(selected)),
			s.Background(mapLabelBackground(selected)), s.BorderWidth(1), s.BorderColor(mapLabelBorder(selected)),
			s.Padding(s.Pad(2, 6)), s.Radius(6), s.MaxLines(1),
		)
	})
}

func mapSidePanel(m *Model, groups []mapGroup, selected string) {
	ui.Column().Style(
		s.Width(304), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Radius(16), s.Padding(s.Pad(12)), s.Gap(9),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
			ui.Text("地点").Style(s.FontSize(16), s.FontWeight(s.Semibold))
			ui.Text(fmt.Sprintf("%d 个", len(groups))).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			ui.Spacer().Style(s.Grow(1))
			ui.Text("离线区划").Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
		})
		for _, g := range groups {
			mapPlaceRow(m, g, g.Place.Key == selected)
		}
		ui.Spacer().Style(s.Grow(1), s.MinHeight(20))
		if n := countUnlocated(m.visibleItems()); n > 0 {
			ids := make([]int64, 0, n)
			for _, item := range m.visibleItems() {
				if item.Latitude == nil || item.Longitude == nil {
					ids = append(ids, item.ID)
				}
			}
			ui.Button("").Label("查看没有位置信息的照片").Style(
				s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Gap(8), s.Align(s.Center),
				s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
				s.Background(s.Palette.Surface), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(mediaSubtle)),
			).OnClick(func() { m.viewMapPhotosOnTimeline(ids, "") }).Children(func() {
				ui.Icon(icons.MapPinOff()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1), s.Align(s.Start)).Children(func() {
					ui.Text(fmt.Sprintf("%d 张照片没有位置信息", n)).Style(s.FontSize(11), s.FontWeight(s.Medium))
					ui.Text("没有经纬度，不会出现在地图上").Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
				})
				ui.Icon(icons.ChevronRight()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted))
			})
		}
		ui.Text("地点按经纬度聚簇；区县/城市名来自离线区划。").
			Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
	})
}

func mapPlaceRow(m *Model, g mapGroup, selected bool) {
	latest := mapLatest(g.Items)
	title := g.Place.Title
	rowStyle := []s.Attr{
		s.Width(s.Fill), s.Padding(s.Pad(5, 5)), s.Gap(3), s.Radius(10), s.Align(s.Center),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Palette.Surface),
	}
	if selected {
		rowStyle = []s.Attr{
			s.Width(s.Fill), s.Padding(s.Pad(5, 5)), s.Gap(3), s.Radius(10), s.Align(s.Center),
			s.BorderWidth(1), s.BorderColor(mediaAccentLine), s.Background(mediaAccentSoft),
		}
	}
	ui.Row().Style(rowStyle...).Children(func() {
		ui.Button("").Label("选择地点："+title).Style(
			s.Grow(1), s.MinWidth(0), s.Padding(0), s.Gap(8), s.Align(s.Center),
			s.Background(s.Transparent), s.BorderWidth(0), s.Cursor(s.CursorPointer),
		).OnClick(func() { m.selectMapPlace(g.Place.Key) }).Children(func() {
			ui.Box().Style(s.Width(46), s.Height(46), s.Radius(8), s.Overflow(s.Clip), s.NoShrink(true)).Children(func() {
				ui.Image(m.thumbs.Photo(latest.OriginPath, latest.ID)).Fit(ui.Cover).
					Style(s.Width(s.Fill), s.Height(s.Fill))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2), s.Align(s.Start)).Children(func() {
				ui.Text(title).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.MaxLines(1)).
					Label(title)
				ui.Text(fmt.Sprintf("%d 张 · %s", len(g.Items), mapMonthRange(g.Items))).
					Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.MaxLines(1))
			})
		})
		ui.Button("查看").Label("查看地点："+title).Style(
			s.Padding(s.Pad(5, 6)), s.Radius(6), s.FontSize(10.5), s.FontWeight(s.Medium),
			s.TextColor(mediaAccentInk), s.Background(s.Transparent), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(mediaAccentSoft)),
		).OnClick(func() { m.viewMapPhotosOnTimeline(g.Place.PhotoIDs, g.Place.Region) })
	})
}

// viewMapPhotosOnTimeline 把当前地图里的照片集合带进时间轴。region 为空的
// 入口是“没有位置信息”的照片：只保留照片范围，不假装它们有地点。
func (m *Model) viewMapPhotosOnTimeline(ids []int64, region string) {
	m.setFilters(func(f *FilterSet) {
		f.PhotoIDs = append([]int64(nil), ids...)
		f.Place = region
	})
	m.Tab.Set("timeline")
}

// ---------- 底图绘制 ----------

var (
	mapPaper        = s.Hex("#f7f3e9")
	mapLand         = s.Hex("#fffcf4")
	mapLandSelected = s.Hex("#f7e7d0")
	mapBorder       = s.Hex("#d9cfbd")
	mapBorderActive = s.Hex("#bf8f5c")
)

func paintMapBackground(cp *ui.Painter, base, vp mapViewport, pan ui.Point, zoom float32, selectedRegion string) {
	cp.Fill(ui.Rect{W: mapCanvasW, H: mapCanvasH}, mapPaper, 0)
	// 路径按基础视野缓存，平移/缩放只做一次整体变换；否则每次重画都要为全国
	// 三千多个区县重建上百个顶点，拖动时每帧会分配几十 MB。
	drawData := mapRegionDrawData(base)
	zoom = clampMapZoom(zoom)
	cx, cy := float32(mapCanvasW)/2, float32(mapCanvasH)/2
	view := ui.Translation(-cx, -cy).Then(ui.Scaling(zoom, zoom)).Then(ui.Translation(cx+pan.X, cy+pan.Y))
	cp.Transform(view, func() {
		for i := range drawData.features {
			entry := &drawData.features[i]
			f := entry.feature
			if f.BBox[2] < vp.minLng || f.BBox[0] > vp.maxLng || f.BBox[3] < vp.minLat || f.BBox[1] > vp.maxLat {
				continue
			}
			// 数据同时包含地级市和区县边界：只画最细一级，避免同一块地面被画两遍。
			if f.Level == "city" && f.Adcode%100 == 0 && drawData.withDistricts[f.Adcode/100] {
				continue
			}
			fill, stroke := mapLand, mapBorder
			if f.Province+" · "+f.Name == selectedRegion {
				fill, stroke = mapLandSelected, mapBorderActive
			}
			cp.FillPath(&entry.path, fill)
			cp.StrokePath(&entry.path, 1/zoom, stroke)
		}
	})

	lngSpan, latSpan := vp.maxLng-vp.minLng, vp.maxLat-vp.minLat
	if lngSpan <= 0 || latSpan <= 0 {
		return
	}
	for i := range drawData.features {
		entry := &drawData.features[i]
		f := entry.feature
		if f.BBox[2] < vp.minLng || f.BBox[0] > vp.maxLng || f.BBox[3] < vp.minLat || f.BBox[1] > vp.maxLat {
			continue
		}
		labelFits := true
		if f.Level == "district" {
			width := (f.BBox[2] - f.BBox[0]) / lngSpan * mapCanvasW
			height := (f.BBox[3] - f.BBox[1]) / latSpan * mapCanvasH
			labelFits = width >= 32 || height >= 32
		}
		if !labelFits {
			continue
		}
		if f.Center[0] != 0 || f.Center[1] != 0 {
			lx, ly := mapProject(vp, f.Center[1], f.Center[0])
			if lx > 24 && lx < mapCanvasW-24 && ly > 24 && ly < mapCanvasH-24 {
				label := cp.ShapeText(f.Name, s.FontSize(12), 0)
				color := s.Hex("#a79b86")
				if f.Province+" · "+f.Name == selectedRegion {
					color = s.Hex("#8a4a18")
				}
				cp.Text(label, lx-label.Width/2, ly-label.Height/2, color)
			}
		}
	}
}

func selectedBubble(selected bool) s.Color {
	if selected {
		return s.Hex("#a34d0a")
	}
	return s.Hex("#b96c2e")
}

func mapBubbleBorder(selected bool) s.Color {
	if selected {
		return s.Hex("#fff9ee")
	}
	return s.Hex("#fff9ee")
}

func mapBubbleText(selected bool) s.Color { return s.Hex("#fffdf8") }

func mapLabelText(selected bool) s.Color {
	if selected {
		return s.Hex("#78380b")
	}
	return s.Hex("#5c5141")
}

func mapLabelBackground(selected bool) s.Color {
	if selected {
		return s.Hex("#fff5e5")
	}
	return s.Hex("#fffdf7")
}

func mapLabelBorder(selected bool) s.Color { return mapBorder }
