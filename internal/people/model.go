// Package people 是人物模块：展示聚类出的人物，支持改名、合并、忽略、设为本人与重新聚类。
//
// 模块自包含「模型 + 视图」：Model 持有自己的信号与后台动作入口，View 只读 Model。
// 它不持有其它模块的引用：缩略图缓存由组装方注入，点开人物后的跨模块跳转通过回调交给 app。
package people

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"ark/internal/model"
	"ark/internal/personal"
	"ark/internal/service"
	"ark/internal/thumbs"
)

// Item 是一个人物。
type Item = model.Person

// Model 是人物模块的状态。app 持有它并把 View 接到路由上。
type Model struct {
	photos   *service.PhotoService
	personal *personal.Store
	thumbs   *thumbs.Cache

	Items      *ui.Signal[[]Item]
	Query      *ui.Signal[string]
	Editing    *ui.Signal[int64] // 正在改名的人物 ID，0 表示没有
	Draft      *ui.Signal[string]
	Merging    *ui.Signal[bool]
	Selected   *ui.Signal[[]int64]
	Clustering *ui.Signal[bool]
	Error      *ui.Signal[string]
	Notice     *ui.Signal[string]

	// OpenMedia 由 app 注入：点开某个人物时进入媒体库并加上人物筛选。
	// 为 nil 时模块只改自己的状态，不做路由。
	OpenMedia func(name string)
}

// NewModel 创建人物模块。photos 与 ps 都可以为 nil：没有照片服务时不能聚类，没有个人目录时不能设本人。
func NewModel(photos *service.PhotoService, ps *personal.Store, cache *thumbs.Cache) *Model {
	return &Model{
		photos:     photos,
		personal:   ps,
		thumbs:     cache,
		Items:      ui.NewSignalFunc([]Item(nil), sameItems),
		Query:      ui.NewSignal(""),
		Editing:    ui.NewSignal(int64(0)),
		Draft:      ui.NewSignal(""),
		Merging:    ui.NewSignal(false),
		Selected:   ui.NewSignalFunc([]int64(nil), sameIDs),
		Clustering: ui.NewSignal(false),
		Error:      ui.NewSignal(""),
		Notice:     ui.NewSignal(""),
	}
}

// Refresh 在后台读取人物，并通过 c.Post 把结果送回主线程。必须在主线程调用。
func (m *Model) Refresh() {
	if m.photos == nil {
		return
	}
	c := ui.Current()
	go func() {
		people, err := m.photos.ListPeople(context.Background())
		c.Post(func() {
			if err != nil {
				m.Error.Set(err.Error())
				return
			}
			m.Error.Set("")
			m.Items.Set(people)
			m.loadThumbs()
		})
	}()
}

// loadThumbs 只加载人物卡片用到的代表照片，与媒体库共用同一份缩略图缓存。
func (m *Model) loadThumbs() {
	for _, p := range m.Items.Peek() {
		m.thumbs.Load(p.RepresentativePath)
	}
}

func (m *Model) visible() []Item {
	query := strings.ToLower(strings.TrimSpace(m.Query.Get()))
	if query == "" {
		return m.Items.Get()
	}
	out := make([]Item, 0, len(m.Items.Get()))
	for _, p := range m.Items.Get() {
		if strings.Contains(strings.ToLower(p.Name), query) {
			out = append(out, p)
		}
	}
	return out
}

func (m *Model) openPerson(name string) {
	if m.OpenMedia != nil {
		m.OpenMedia(name)
	}
}

func (m *Model) setOwner(id int64, name string) {
	if m.personal == nil {
		m.Notice.Set("个人记忆目录未接入，无法设置本人")
		return
	}
	c := ui.Current()
	go func() {
		content, err := m.personal.Read(personal.User)
		if err == nil {
			err = m.personal.Write(personal.User, personal.SetOwner(content, id, name))
		}
		c.Post(func() {
			if err != nil {
				m.Notice.Set("设置本人失败：" + err.Error())
				return
			}
			m.Notice.Set("已将“" + name + "”设为本人")
		})
	}()
}

func (m *Model) add() {
	name := nextName(m.Items.Peek())
	m.runAction(func() error {
		_, err := m.photos.AddPerson(context.Background(), name)
		return err
	})
}

func (m *Model) commitRename(id int64) {
	name := strings.TrimSpace(m.Draft.Peek())
	if name == "" {
		m.Error.Set("人物名称不能为空")
		return
	}
	m.Editing.Set(0)
	m.Draft.Set("")
	m.runAction(func() error {
		return m.photos.RenamePerson(context.Background(), id, name)
	})
}

func (m *Model) toggleSelected(id int64) {
	selected := append([]int64(nil), m.Selected.Peek()...)
	if containsID(selected, id) {
		out := selected[:0]
		for _, v := range selected {
			if v != id {
				out = append(out, v)
			}
		}
		selected = out
	} else {
		selected = append(selected, id)
	}
	m.Selected.Set(selected)
}

func (m *Model) mergeSelected() {
	selected := append([]int64(nil), m.Selected.Peek()...)
	if len(selected) < 2 {
		return
	}
	target, from := selected[0], selected[1:]
	m.Merging.Set(false)
	m.Selected.Set(nil)
	m.runAction(func() error {
		return m.photos.MergePeople(context.Background(), from, target)
	})
}

func (m *Model) ignore(id int64) {
	m.Selected.Set(nil)
	m.runAction(func() error {
		return m.photos.IgnorePerson(context.Background(), id, true)
	})
}

// recluster 在后台对全库人脸重新聚类，完成后回到主线程刷新人物。
func (m *Model) recluster() {
	if m.photos == nil || m.Clustering.Peek() {
		return
	}
	m.Clustering.Set(true)
	m.Error.Set("")
	m.Notice.Set("")
	c := ui.Current()
	go func() {
		result, err := m.photos.ReclusterFaces(context.Background())
		c.Post(func() {
			m.Clustering.Set(false)
			if err != nil {
				m.Error.Set(err.Error())
				return
			}
			m.Error.Set("")
			if result.ConflictCount > 0 {
				m.Notice.Set(fmt.Sprintf("已完成聚类：%d 个簇，%d 个冲突；冲突人脸保持原归属",
					result.ClusterCount, result.ConflictCount))
			}
			m.Refresh()
		})
	}()
}

// runAction 在后台执行人物管理动作，并把错误或刷新结果送回主线程。
func (m *Model) runAction(fn func() error) {
	if m.photos == nil {
		return
	}
	c := ui.Current()
	go func() {
		err := fn()
		c.Post(func() {
			if err != nil {
				m.Error.Set(err.Error())
				return
			}
			m.Error.Set("")
			m.Refresh()
		})
	}()
}

func nextName(people []Item) string {
	used := map[string]bool{}
	for _, p := range people {
		used[p.Name] = true
	}
	for _, c := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		name := "人物 " + string(c)
		if !used[name] {
			return name
		}
	}
	for i := 1; ; i++ {
		name := "人物 " + strconv.Itoa(i)
		if !used[name] {
			return name
		}
	}
}

func containsID(ids []int64, want int64) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func sameItems(a, b []Item) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
