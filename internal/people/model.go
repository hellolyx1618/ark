// Package people 是人物模块：展示聚类出的人物，支持改名、合并、忽略、设为本人与重新聚类。
//
// 模块自包含「模型 + 视图」：Model 持有自己的信号与后台动作入口，View 只读 Model。
// 它不持有其它模块的引用：缩略图缓存由组装方注入，点开人物后的跨模块跳转通过回调交给 app。
package people

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/thumbs"
)

// Item 是一个人物。
type Item = domain.Person

// 人物页的筛选标签与排序方式。
const (
	TabAll     = "all"
	TabPending = "pending"
	TabMe      = "me"
	TabIgnored = "ignored"

	SortRecent = "recent"
	SortCount  = "count"
)

// Model 是人物模块的状态。app 持有它并把 View 接到路由上。
type Model struct {
	photos       *service.PhotoService
	contextFiles *contextfiles.Store
	thumbs       *thumbs.Cache

	Items      *ui.Signal[[]Item]
	Ignored    *ui.Signal[[]Item]
	MeID       *ui.Signal[int64]
	Query      *ui.Signal[string]
	Tab        *ui.Signal[string]
	Sort       *ui.Signal[string]
	Editing    *ui.Signal[int64] // 正在改名的人物 ID，0 表示没有
	Draft      *ui.Signal[string]
	Merging    *ui.Signal[bool]
	Selected   *ui.Signal[[]int64]
	MergeOpen  *ui.Signal[bool]
	MergeKeep  *ui.Signal[int64]
	Clustering *ui.Signal[bool]
	Recluster  *ui.Signal[bool] // 重新聚类弹窗是否打开
	ClusterEnd *ui.Signal[bool] // 弹窗里那次重新聚类是否已完成
	Error      *ui.Signal[string]
	Notice     *ui.Signal[string]

	// renameInput 是当前行内改名的输入框，View 里用来在改名模式打开后聚焦它。
	renameInput ui.Element

	// openMedia 在构造时由装配层注入：点开某个人物时进入媒体库并加上人物筛选。
	// 为 nil 时模块只改自己的状态，不做路由。
	openMedia func(name string)
}

// Deps 是人物模块的依赖。Photos 与 Personal 都可以为 nil：
// 没有照片服务时不能聚类，没有个人目录时不能设本人。
type Deps struct {
	Photos    *service.PhotoService
	Personal  *contextfiles.Store
	Thumbs    *thumbs.Cache
	OpenMedia func(name string)
}

// NewModel 创建人物模块。
func NewModel(deps Deps) *Model {
	photos, ps, cache := deps.Photos, deps.Personal, deps.Thumbs
	return &Model{
		photos:       photos,
		contextFiles: ps,
		thumbs:       cache,
		openMedia:    deps.OpenMedia,
		Items:        ui.NewSignalFunc([]Item(nil), sameItems),
		Ignored:      ui.NewSignalFunc([]Item(nil), sameItems),
		MeID:         ui.NewSignal(int64(0)),
		Query:        ui.NewSignal(""),
		Tab:          ui.NewSignal(TabAll),
		Sort:         ui.NewSignal(SortRecent),
		Editing:      ui.NewSignal(int64(0)),
		Draft:        ui.NewSignal(""),
		Merging:      ui.NewSignal(false),
		Selected:     ui.NewSignalFunc([]int64(nil), sameIDs),
		MergeOpen:    ui.NewSignal(false),
		MergeKeep:    ui.NewSignal(int64(0)),
		Clustering:   ui.NewSignal(false),
		Recluster:    ui.NewSignal(false),
		ClusterEnd:   ui.NewSignal(false),
		Error:        ui.NewSignal(""),
		Notice:       ui.NewSignal(""),
	}
}

// Refresh 在后台读取可见与已忽略人物，并通过 c.Post 把结果送回主线程。必须在主线程调用。
func (m *Model) Refresh() {
	if m.photos == nil {
		return
	}
	c := ui.Current()
	go func() {
		people, err := m.photos.ListPeople(context.Background())
		var ignored []Item
		if err == nil {
			ignored, err = m.photos.ListIgnoredPeople(context.Background())
		}
		c.Post(func() {
			if err != nil {
				m.Error.Set(err.Error())
				return
			}
			m.Error.Set("")
			m.Items.Set(people)
			m.Ignored.Set(ignored)
			m.refreshMe()
			m.loadThumbs()
		})
	}()
}

// refreshMe 从个人目录读本人绑定。只在主线程调用。
func (m *Model) refreshMe() {
	if m.contextFiles == nil {
		m.MeID.Set(0)
		return
	}
	if id, ok := m.contextFiles.OwnerPersonID(); ok {
		m.MeID.Set(id)
	} else {
		m.MeID.Set(0)
	}
}

// loadThumbs 只加载人物卡片用到的代表照片，与媒体库共用同一份缩略图缓存。
func (m *Model) loadThumbs() {
	for _, p := range m.Items.Peek() {
		m.thumbs.Load(p.RepresentativePath)
	}
	for _, p := range m.Ignored.Peek() {
		m.thumbs.Load(p.RepresentativePath)
	}
}

// IsPlaceholderName 报告名字是不是聚类自动给的占位名（人物 A、人物 1…）。
func IsPlaceholderName(name string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(name), "人物 ")
	if !ok || rest == "" {
		return false
	}
	if len(rest) == 1 && rest[0] >= 'A' && rest[0] <= 'Z' {
		return true
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return rest != ""
}

// pendingCount 返回可见人物中还没有名字的人数（「我」不算待命名）。
func pendingCount(people []Item, meID int64) int {
	n := 0
	for _, p := range people {
		if p.ID != meID && IsPlaceholderName(p.Name) {
			n++
		}
	}
	return n
}

// visible 返回当前 tab、搜索词和排序下的人物。只在视图的 Dynamic 里调用。
func (m *Model) visible() []Item {
	tab := m.Tab.Peek()
	var base []Item
	if tab == TabIgnored {
		base = m.Ignored.Peek()
	} else {
		base = m.Items.Peek()
	}
	query := strings.ToLower(strings.TrimSpace(m.Query.Peek()))
	meID := m.MeID.Peek()
	out := make([]Item, 0, len(base))
	for _, p := range base {
		switch tab {
		case TabPending:
			if p.ID == meID || !IsPlaceholderName(p.Name) {
				continue
			}
		case TabMe:
			if p.ID != meID {
				continue
			}
		}
		if query != "" && !strings.Contains(strings.ToLower(p.Name), query) {
			continue
		}
		out = append(out, p)
	}
	sortMode := m.Sort.Peek()
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if tab != TabIgnored {
			// 「我」始终在列表前面。
			am, bm := a.ID == meID, b.ID == meID
			if am != bm {
				return am
			}
		}
		if sortMode == SortCount {
			if a.Count != b.Count {
				return a.Count > b.Count
			}
			return a.ID < b.ID
		}
		switch {
		case a.LastPhotoAt != nil && b.LastPhotoAt != nil:
			if !a.LastPhotoAt.Equal(*b.LastPhotoAt) {
				return a.LastPhotoAt.After(*b.LastPhotoAt)
			}
		case a.LastPhotoAt != nil:
			return true
		case b.LastPhotoAt != nil:
			return false
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.ID < b.ID
	})
	return out
}

func (m *Model) selectTab(tab string) {
	m.Tab.Set(tab)
	m.Merging.Set(false)
	m.Selected.Set(nil)
	m.Editing.Set(0)
	m.Draft.Set("")
	m.MergeOpen.Set(false)
	m.MergeKeep.Set(0)
}

func (m *Model) setSort(mode string) {
	if mode != SortCount {
		mode = SortRecent
	}
	m.Sort.Set(mode)
}

func (m *Model) clearQuery() {
	m.Query.Set("")
	m.Editing.Set(0)
	m.Merging.Set(false)
	m.Selected.Set(nil)
}

func (m *Model) openPerson(name string) {
	if m.openMedia != nil {
		m.openMedia(name)
	}
}

func (m *Model) setOwner(id int64, name string) {
	if m.contextFiles == nil {
		m.Notice.Set("个人记忆目录未接入，无法设置本人")
		return
	}
	c := ui.Current()
	go func() {
		content, err := m.contextFiles.Read(contextfiles.User)
		if err == nil {
			err = m.contextFiles.Write(contextfiles.User, contextfiles.SetOwner(content, id, name))
		}
		c.Post(func() {
			if err != nil {
				m.Notice.Set("设置本人失败：" + err.Error())
				return
			}
			m.MeID.Set(id)
			m.Notice.Set("已将“" + name + "”设为本人")
		})
	}()
}

func (m *Model) clearOwner(name string) {
	if m.contextFiles == nil {
		m.Notice.Set("个人记忆目录未接入，无法取消本人")
		return
	}
	c := ui.Current()
	go func() {
		content, err := m.contextFiles.Read(contextfiles.User)
		if err == nil {
			// 写入 0 会让 OwnerPersonID 返回 false；USER.md 里的正文不会受影响。
			err = m.contextFiles.Write(contextfiles.User, contextfiles.SetOwner(content, 0, ""))
		}
		c.Post(func() {
			if err != nil {
				m.Notice.Set("取消本人失败：" + err.Error())
				return
			}
			m.MeID.Set(0)
			m.Notice.Set("已取消“" + name + "”的本人标记")
		})
	}()
}

func (m *Model) beginRename(id int64, name string) {
	m.Editing.Set(id)
	m.Draft.Set(name)
}

func (m *Model) cancelRename() {
	m.Editing.Set(0)
	m.Draft.Set("")
}

func (m *Model) commitRename(id int64) {
	name := strings.TrimSpace(m.Draft.Get())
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
	if id == m.MeID.Get() {
		m.Notice.Set("“我”不参与合并，请先取消“我”标记")
		return
	}
	selected := append([]int64(nil), m.Selected.Get()...)
	for i, v := range selected {
		if v == id {
			m.Selected.Set(append(selected[:i], selected[i+1:]...))
			return
		}
	}
	m.Selected.Set(append(selected, id))
}

func (m *Model) startMerge() {
	m.Merging.Set(true)
	m.Selected.Set(nil)
	m.Editing.Set(0)
	m.Draft.Set("")
}

// startMergeWith 进入选择态，并把某一位人物先勾上（卡片菜单里的合并入口）。
func (m *Model) startMergeWith(id int64) {
	m.Merging.Set(true)
	m.Selected.Set([]int64{id})
	m.Editing.Set(0)
	m.Draft.Set("")
	m.MergeOpen.Set(false)
}

func (m *Model) cancelMerge() {
	m.Merging.Set(false)
	m.Selected.Set(nil)
	m.MergeOpen.Set(false)
	m.MergeKeep.Set(0)
}

// askMerge 打开合并确认框；默认保留所选人物中照片数最多的一位。
func (m *Model) askMerge() {
	ids := append([]int64(nil), m.Selected.Get()...)
	if len(ids) < 2 {
		return
	}
	keep := ids[0]
	best := int64(-1)
	for _, p := range m.Items.Get() {
		if !containsID(ids, p.ID) {
			continue
		}
		if p.Count > best {
			best = p.Count
			keep = p.ID
		}
	}
	m.MergeKeep.Set(keep)
	m.MergeOpen.Set(true)
}

func (m *Model) closeMerge() {
	m.MergeOpen.Set(false)
	m.MergeKeep.Set(0)
}

func (m *Model) setMergeKeep(id int64) {
	if containsID(m.Selected.Get(), id) {
		m.MergeKeep.Set(id)
	}
}

// confirmMerge 把已选的其它人物合并到保留名字的那一位。只在确认弹窗里调用。
func (m *Model) confirmMerge() {
	ids := append([]int64(nil), m.Selected.Get()...)
	keep := m.MergeKeep.Get()
	if len(ids) < 2 || !containsID(ids, keep) {
		return
	}
	from := make([]int64, 0, len(ids)-1)
	for _, id := range ids {
		if id != keep {
			from = append(from, id)
		}
	}
	m.MergeOpen.Set(false)
	m.MergeKeep.Set(0)
	if m.photos == nil {
		m.Error.Set("媒体库服务不可用")
		return
	}
	c := ui.Current()
	go func() {
		undo, err := m.photos.MergePeopleWithUndo(context.Background(), from, keep)
		c.Post(func() {
			if err != nil {
				m.Error.Set(err.Error())
				return
			}
			m.Error.Set("")
			m.Merging.Set(false)
			m.Selected.Set(nil)
			m.Notice.Set("已合并人物")
			m.Refresh()
			c.ToastAction("已合并人物", "撤销", func() { m.undoMerge(c, undo) })
		})
	}()
}

// undoMerge 把刚从合并提示里点“撤销”的合并还原。
func (m *Model) undoMerge(c *ui.Context, undo *domain.PeopleMergeUndo) {
	if undo == nil || m.photos == nil {
		return
	}
	go func() {
		err := m.photos.UndoPeopleMerge(context.Background(), undo)
		c.Post(func() {
			if err != nil {
				m.Error.Set("撤销合并失败：" + err.Error())
				return
			}
			m.Error.Set("")
			m.Notice.Set("已撤销合并")
			m.Refresh()
		})
	}()
}

func (m *Model) ignore(id int64) {
	name := m.personName(id)
	m.Selected.Set(nil)
	m.Merging.Set(false)
	if m.photos == nil {
		return
	}
	c := ui.Current()
	go func() {
		err := m.photos.IgnorePerson(context.Background(), id, true)
		c.Post(func() {
			if err != nil {
				m.Error.Set(err.Error())
				return
			}
			m.Error.Set("")
			m.Refresh()
			c.ToastAction("已忽略「"+name+"」", "撤销", func() { m.restore(id) })
		})
	}()
}

func (m *Model) personName(id int64) string {
	for _, p := range m.Items.Peek() {
		if p.ID == id {
			return p.Name
		}
	}
	for _, p := range m.Ignored.Peek() {
		if p.ID == id {
			return p.Name
		}
	}
	return "人物"
}

func (m *Model) restore(id int64) {
	m.runAction(func() error {
		return m.photos.IgnorePerson(context.Background(), id, false)
	})
}

// startRecluster 打开重新聚类确认框。
func (m *Model) startRecluster() {
	m.Recluster.Set(true)
	m.ClusterEnd.Set(false)
	m.Error.Set("")
	m.Notice.Set("")
}

func (m *Model) closeRecluster() {
	if m.Clustering.Get() {
		return
	}
	m.Recluster.Set(false)
	m.ClusterEnd.Set(false)
}

// recluster 在后台对全库人脸重新聚类，完成后回到主线程刷新人物。
func (m *Model) recluster() {
	if m.photos == nil || m.Clustering.Get() {
		return
	}
	m.Clustering.Set(true)
	m.ClusterEnd.Set(false)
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
			m.ClusterEnd.Set(true)
			if result.ConflictCount > 0 {
				m.Notice.Set(fmt.Sprintf("已完成聚类：%d 个簇，%d 个冲突；冲突人脸保持原归属",
					result.ClusterCount, result.ConflictCount))
			} else {
				m.Notice.Set(fmt.Sprintf("已完成聚类：%d 个簇", result.ClusterCount))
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
