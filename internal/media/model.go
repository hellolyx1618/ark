// Package media 是媒体库模块：按时间轴展示照片与视频，支持年份、地点、人物与关键词筛选。
//
// 模块自包含「模型 + 视图」：Model 持有自己的信号与后台读取入口，View 只读 Model。
// 它不持有其它模块的引用：缩略图缓存由组装方注入，跨模块跳转通过 Model 的回调交给 app。
package media

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"

	"ark/internal/model"
	"ark/internal/service"
	"ark/internal/thumbs"
)

// Item 是媒体库里的一条记录。
type Item = model.Photo

// Model 是媒体库模块的状态。app 持有它并把 View 接到路由上。
type Model struct {
	photos *service.PhotoService
	thumbs *thumbs.Cache

	Items  *ui.Signal[[]Item]
	Tab    *ui.Signal[string] // timeline | map
	Year   *ui.Signal[string]
	Place  *ui.Signal[string]
	Person *ui.Signal[string]
	Query  *ui.Signal[string]
}

// NewModel 创建媒体库模块。photos 可以为 nil：此时没有可读的媒体库，页面显示空态。
func NewModel(photos *service.PhotoService, cache *thumbs.Cache) *Model {
	return &Model{
		photos: photos,
		thumbs: cache,
		Items:  ui.NewSignalFunc([]Item(nil), sameItems),
		Tab:    ui.NewSignal("timeline"),
		Year:   ui.NewSignal("全部"),
		Place:  ui.NewSignal("全部"),
		Person: ui.NewSignal("全部"),
		Query:  ui.NewSignal(""),
	}
}

// Refresh 在后台读取媒体库，并通过 c.Post 把结果送回主线程。必须在主线程调用。
func (m *Model) Refresh() {
	if m.photos == nil {
		return
	}
	c := ui.Current()
	go func() {
		items, err := m.photos.ListPhotos(context.Background())
		c.Post(func() {
			if err == nil {
				m.Items.Set(items)
				m.loadThumbs()
			}
		})
	}()
}

// loadThumbs 在后台读取并解码时间轴里的照片。
func (m *Model) loadThumbs() {
	for _, item := range m.Items.Peek() {
		m.thumbs.Load(item.OriginPath)
	}
}

// ShowPerson 只留下人物筛选：人物页点开某个人物时由 app 调用。
func (m *Model) ShowPerson(name string) {
	m.Person.Set(name)
	m.Year.Set("全部")
	m.Place.Set("全部")
	m.Query.Set("")
}

// sameItems 比较时间轴需要感知的字段；条目没有就地修改，ID 和字段一致即可认为没变。
func sameItems(a, b []Item) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Caption != b[i].Caption || a[i].PlaceName != b[i].PlaceName ||
			!sameTime(a[i].TsStart, b[i].TsStart) {
			return false
		}
	}
	return true
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}
