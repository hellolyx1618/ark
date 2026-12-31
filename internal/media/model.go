// Package media 是媒体库模块：按时间轴展示照片与视频，支持年份、地点、人物与关键词筛选。
//
// 模块自包含「模型 + 视图」：Model 持有自己的信号与后台读取入口，View 只读 Model。
// 它不持有其它模块的引用：缩略图缓存由组装方注入，跨模块跳转通过 Model 的回调交给 app。
package media

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/thumbs"
)

// Item 是媒体库里的一条记录。
type Item = domain.Photo

// Model 是媒体库模块的状态。app 持有它并把 View 接到路由上。
type Model struct {
	photos *service.PhotoService
	thumbs *thumbs.Cache

	Items      *ui.Signal[[]Item]
	Tab        *ui.Signal[string] // timeline | map
	Filters    *ui.Signal[FilterSet]
	Query      *ui.Signal[string]
	Search     *ui.Signal[SearchState]
	SearchOpen *ui.Signal[bool]
	FilterOpen *ui.Signal[bool]
	Expanded   *ui.Signal[map[int64]bool]
	Selected   *ui.Signal[map[int64]bool]
	DetailOpen *ui.Signal[bool]
	DetailID   *ui.Signal[int64]

	// 地图：聚类结果由 Items 的经纬度派生，不落库；筛选只从中挑可见的簇。
	// MapPan 是相对自动视野的平移偏移，单位是 900×600 画布上的像素，零值表示
	// 自动适配全部地点；筛选、搜索、数据刷新和重置视角都会把它归零。
	MapPlaces   *ui.Signal[[]MapPlace]
	MapSelected *ui.Signal[string]
	MapPan      *ui.Signal[ui.Point]
	MapPanning  *ui.Signal[bool]
	// MapZoom 是相对自动适配视野的缩放倍率，1 表示自动适配全部地点。
	MapZoom *ui.Signal[float32]

	// 离线行政区划数据：仓库不再内嵌，首次使用时下载到本机；缺失时地图仍可
	// 展示地点簇，只是没有区县边界和地名。PickRegionFile 允许测试替换文件选择框。
	RegionData     *ui.Signal[RegionDataState]
	PickRegionFile func() (string, error)

	regionCancel      context.CancelFunc
	regionDownloading bool
	regionPicking     bool
	regionAutoStarted bool

	// 以下是主线程上的地图拖动状态：按下位置、上一次位置和按下时的偏移。
	mapDragActive bool
	mapDragMoved  bool
	mapDragStart  ui.Point
	mapDragLast   ui.Point
	mapPanStart   ui.Point
	// mapDragClickSuppress 表示这次按下已经变成拖动，松手时的气泡点击要忽略。
	mapDragClickSuppress bool

	// 批量写入（第 4 批）：删除确认、最近删除列表。
	DeleteConfirmOpen *ui.Signal[bool]
	DeleteIDs         *ui.Signal[[]int64]
	TrashOpen         *ui.Signal[bool]
	TrashItems        *ui.Signal[[]Item]
	TrashLoading      *ui.Signal[bool]
	// Loading 表示后台正在读取整个媒体库；第一次进入页面时据此显示加载态，
	// 避免在数据回来之前闪一下空状态。
	Loading *ui.Signal[bool]

	// 以下字段只在主线程读写，用来取消防抖、在途请求并丢弃过期结果。
	searchSeq         int
	searchTimerCancel func()
	searchReqCancel   context.CancelFunc
}

// NewModel 创建媒体库模块。photos 可以为 nil：此时没有可读的媒体库，页面显示空态。
func NewModel(photos *service.PhotoService, cache *thumbs.Cache) *Model {
	regionState := RegionDataState{Status: regionStatusMissing}
	if regions.RegionDataFileExists() {
		regionState.Status = regionStatusReady
	}
	return &Model{
		photos:            photos,
		thumbs:            cache,
		Items:             ui.NewSignalFunc([]Item(nil), sameItems),
		Tab:               ui.NewSignal("timeline"),
		Filters:           ui.NewSignalFunc(FilterSet{}, sameFilterSet),
		Query:             ui.NewSignal(""),
		Search:            ui.NewSignalFunc(SearchState{}, sameSearchState),
		SearchOpen:        ui.NewSignal(false),
		FilterOpen:        ui.NewSignal(false),
		Expanded:          ui.NewSignalFunc(map[int64]bool{}, sameIDSet),
		Selected:          ui.NewSignalFunc(map[int64]bool{}, sameIDSet),
		DetailOpen:        ui.NewSignal(false),
		DetailID:          ui.NewSignal(int64(0)),
		MapPlaces:         ui.NewSignalFunc([]MapPlace(nil), sameMapPlaces),
		MapSelected:       ui.NewSignal(""),
		MapPan:            ui.NewSignal(ui.Point{}),
		MapPanning:        ui.NewSignal(false),
		MapZoom:           ui.NewSignal(float32(1)),
		RegionData:        ui.NewSignal(regionState),
		PickRegionFile:    pickRegionFile,
		DeleteConfirmOpen: ui.NewSignal(false),
		DeleteIDs:         ui.NewSignalFunc([]int64(nil), sameIDs),
		TrashOpen:         ui.NewSignal(false),
		TrashItems:        ui.NewSignalFunc([]Item(nil), sameItems),
		TrashLoading:      ui.NewSignal(false),
		Loading:           ui.NewSignal(false),
	}
}

// Refresh 在后台读取媒体库，并通过 c.Post 把结果送回主线程。必须在主线程调用。
func (m *Model) Refresh() {
	if m.photos == nil {
		return
	}
	m.Loading.Set(true)
	c := ui.Current()
	go func() {
		items, err := m.photos.ListPhotos(context.Background())
		if err != nil {
			c.Post(func() { m.Loading.Set(false) })
			return
		}
		enriched := append([]Item(nil), items...)
		// 先把照片列表交回主线程：地图的区划数据（约 24MB 离线 JSON）
		// 只影响地图，不该拖慢时间轴和缩略图加载。
		c.Post(func() {
			m.Items.Set(items)
			m.Loading.Set(false)
		})
		// 只在内存里补上离线粗地名，不写库；已有 PlaceName 的记录保持原样。
		AnnotateRegionLabels(enriched)
		places := buildMapPlaces(enriched)
		c.Post(func() {
			m.Items.Set(enriched)
			m.MapPlaces.Set(places)
			m.resetMapView()
		})
	}()
}

// ShowPerson 只留下人物筛选：人物页点开某个人物时由 app 调用。
func (m *Model) ShowPerson(name string) {
	m.clearSelection()
	m.Filters.Set(FilterSet{People: []string{name}})
	m.Query.Set("")
}

// ShowPhotoIDs 只留下指定的一批照片（导入完成后“查看这 N 张照片”走这里），
// 并切回时间轴。筛选会带一个可移除的“照片范围”条件。
func (m *Model) ShowPhotoIDs(ids []int64) {
	if len(ids) == 0 {
		return
	}
	m.clearSelection()
	m.Filters.Set(FilterSet{PhotoIDs: slices.Clone(ids)})
	m.Query.Set("")
	m.resetMapView()
	m.Tab.Set("timeline")
	m.FilterOpen.Set(false)
	m.SearchOpen.Set(false)
}

// sameIDSet 比较两个「ID → 是否」集合；map 不可比较，需要逐个键看。
func sameIDs(a, b []int64) bool { return slices.Equal(a, b) }

func sameIDSet(a, b map[int64]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for id, on := range a {
		if b[id] != on {
			return false
		}
	}
	return true
}

// setFilters 复制一份 FilterSet 后修改，避免就地改切片。
func (m *Model) setFilters(fn func(*FilterSet)) {
	m.Filters.Update(func(f FilterSet) FilterSet {
		f.People = append([]string(nil), f.People...)
		f.PhotoIDs = append([]int64(nil), f.PhotoIDs...)
		fn(&f)
		if len(f.People) < 2 {
			f.PeopleMatch = PeopleMatchAny
		}
		return f
	})
	m.clearSelection()
	m.resetMapView()
}

func (m *Model) pickYear(year string) {
	m.setFilters(func(f *FilterSet) { f.Year = year })
}

func (m *Model) pickPlace(place string) {
	m.setFilters(func(f *FilterSet) {
		f.Place = place
		f.PhotoIDs = nil // 普通地点筛选；不要被上次地图簇的条件继续收窄
	})
}

func (m *Model) togglePersonFilter(name string) {
	m.setFilters(func(f *FilterSet) {
		for i, existing := range f.People {
			if existing == name {
				f.People = append(f.People[:i], f.People[i+1:]...)
				return
			}
		}
		f.People = append(f.People, name)
	})
}

func (m *Model) setPeopleMatch(match PeopleMatch) {
	m.setFilters(func(f *FilterSet) {
		if len(f.People) >= 2 {
			f.PeopleMatch = match
		}
	})
}

// selectMapPlace 选中地图上的一个地点簇；点圆点或右侧地点行都走这里。
func (m *Model) selectMapPlace(key string) { m.MapSelected.Set(key) }

// filterByPerson 是点时间轴里人物名字的入口：加到人物筛选里，已有就不重复加。
func (m *Model) filterByPerson(name string) {
	m.setFilters(func(f *FilterSet) {
		if !slices.Contains(f.People, name) {
			f.People = append(f.People, name)
		}
	})
}

func (m *Model) clearFilters() {
	m.clearSelection()
	m.Filters.Set(FilterSet{})
	m.resetMapView()
}

func (m *Model) clearAll() {
	m.clearSelection()
	m.Filters.Set(FilterSet{})
	m.Query.Set("")
	m.resetMapView()
}

func (m *Model) toggleExpanded(id int64) {
	m.Expanded.Update(func(expanded map[int64]bool) map[int64]bool {
		next := make(map[int64]bool, len(expanded)+1)
		for key, value := range expanded {
			next[key] = value
		}
		if next[id] {
			delete(next, id)
		} else {
			next[id] = true
		}
		return next
	})
}

// sameItems 比较时间轴需要感知的字段；条目没有就地修改，ID 和字段一致即可认为没变。
func sameItems(a, b []Item) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Caption != b[i].Caption || a[i].PlaceName != b[i].PlaceName ||
			a[i].OCRText != b[i].OCRText || a[i].Favorite != b[i].Favorite ||
			!slices.Equal(a[i].People, b[i].People) || !slices.Equal(a[i].Tags, b[i].Tags) ||
			!sameTime(a[i].TsStart, b[i].TsStart) || !sameTime(a[i].DeletedAt, b[i].DeletedAt) {
			return false
		}
	}
	return true
}

// visibleItems 是经过当前筛选和搜索后的记录；必须在绑定 / 事件处理器里调用，
// 这样它读到的信号才会被追踪。
func (m *Model) visibleItems() []Item {
	items := m.Items.Get()
	f := m.Filters.Get()
	q := strings.TrimSpace(m.Query.Get())
	if q == "" {
		return filterItems(items, f, "")
	}
	st := m.Search.Get()
	if st.Query != q || (st.Status != SearchReady && st.Status != SearchFallback) {
		return nil
	}
	allowed := make(map[int64]bool, len(st.IDs))
	for _, id := range st.IDs {
		allowed[id] = true
	}
	base := filterItems(items, f, "")
	out := make([]Item, 0, len(base))
	for _, item := range base {
		if allowed[item.ID] {
			out = append(out, item)
		}
	}
	return out
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}
