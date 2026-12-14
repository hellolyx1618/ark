package gui

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/personal"
	"ark/internal/store"
)

// personItem 让 Shell 的状态声明不必在 gui.go 里再引入一次 store 包。
type personItem = store.Person

func samePeople(a, b []personItem) bool {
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

// refreshPeople 在后台读取人物，并通过 c.Post 把结果送回主线程。
func (sh *Shell) refreshPeople() {
	if sh.Svc == nil {
		return
	}
	c := ui.Current()
	go func() {
		people, err := sh.Svc.ListPeople(context.Background())
		c.Post(func() {
			if err != nil {
				sh.PeopleError.Set(err.Error())
				return
			}
			sh.PeopleError.Set("")
			sh.People.Set(people)
			sh.loadPersonThumbs()
		})
	}()
}

// loadPersonThumbs 只加载人物卡片用到的代表照片，复用记忆页的缩略图缓存。
func (sh *Shell) loadPersonThumbs() {
	for _, p := range sh.People.Peek() {
		sh.loadThumb(p.RepresentativePath)
	}
}

func visiblePeople(sh *Shell) []personItem {
	query := strings.ToLower(strings.TrimSpace(sh.PeopleQuery.Get()))
	if query == "" {
		return sh.People.Get()
	}
	out := make([]personItem, 0, len(sh.People.Get()))
	for _, p := range sh.People.Get() {
		if strings.Contains(strings.ToLower(p.Name), query) {
			out = append(out, p)
		}
	}
	return out
}

func peoplePage(sh *Shell) {
	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("人物").Label("页面标题").Style(s.Grow(1), s.FontSize(20), s.FontWeight(s.Medium))
			ui.TextInput(sh.PeopleQuery).Placeholder("搜索人物").Key("people-search").Style(filterInputStyle)
			ui.Button("＋ 手动添加").Key("people-add").Style(addBtn).OnClick(func() { sh.addPerson() })
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(10, 20, 0)), s.Gap(8)).Children(func() {
			ui.Button("合并所选").Key("people-merge").Disabled(func() bool {
				return !sh.PeopleMerging.Get() || len(sh.PeopleSelected.Get()) < 2
			}).Style(s.Padding(s.Pad(5, 12)), s.Radius(999), s.FontSize(12)).OnClick(func() { sh.mergeSelected() })
			ui.Button(func() string {
				if sh.PeopleMerging.Get() {
					return "取消合并"
				}
				return "合并人物"
			}).Key("people-merge-toggle").Style(s.Padding(s.Pad(5, 12)), s.Radius(999), s.FontSize(12)).OnClick(func() {
				sh.PeopleMerging.Set(!sh.PeopleMerging.Get())
				sh.PeopleSelected.Set(nil)
			})
			ui.Button(func() string {
				if sh.PeopleClustering.Get() {
					return "聚类中…"
				}
				return "重新聚类"
			}).Key("people-recluster").Disabled(func() bool {
				return sh.PeopleClustering.Get() || sh.Svc == nil
			}).Style(s.Padding(s.Pad(5, 12)), s.Radius(999), s.FontSize(12)).OnClick(func() { sh.reclusterPeople() })
		})
		ui.Show(func() bool { return sh.PeopleError.Get() != "" }, func() {
			ui.Text(func() string { return sh.PeopleError.Get() }).Style(s.Padding(s.Pad(0, 20, 8)),
				s.FontSize(12), s.TextColor(s.Palette.Danger))
		})
		ui.Show(func() bool { return sh.PeopleNotice.Get() != "" }, func() {
			ui.Text(func() string { return sh.PeopleNotice.Get() }).Style(s.Padding(s.Pad(0, 20, 8)),
				s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(s.Pad(8, 20, 20))).Children(func() {
			ui.Dynamic(func() {
				// 缩略图异步加载完成后只递增这个版本，由这里触发重画。
				sh.ThumbVersion.Get()
				people := visiblePeople(sh)
				if len(people) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.MinHeight(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
						ui.Text("还没有人物").Style(s.FontSize(16), s.FontWeight(s.Medium))
						ui.Text("导入照片后会自动识别；也可以点“手动添加”先建一个人物。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					})
					return
				}
				ui.For(people, func(p personItem) string {
					return strconv.FormatInt(p.ID, 10)
				}, func(p personItem) {
					personCard(sh, p)
				})
			})
		})
	})
}

func personCard(sh *Shell, p personItem) {
	ui.Column().Style(dayCardStyle, s.Width(320), s.Gap(8)).Children(func() {
		ui.Image(memoryThumb(sh, memoryItem{ID: p.RepresentativePhotoID, OriginPath: p.RepresentativePath})).
			Fit(ui.Cover).Key("person-thumb-"+strconv.FormatInt(p.ID, 10)).
			Style(s.Width(s.Fill), s.Height(120), s.Radius(8))
		ui.Show(func() bool { return sh.PeopleEditing.Get() == p.ID }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.TextInput(sh.PeopleDraft).Placeholder("输入新名字").Key("person-rename-input")
				ui.Button("保存").Key("person-rename-save").OnClick(func() { sh.commitRename(p.ID) })
				ui.Button("取消").Key("person-rename-cancel").OnClick(func() {
					sh.PeopleEditing.Set(0)
					sh.PeopleDraft.Set("")
				})
			})
		}, func() {
			ui.Button(p.Name).Key("person-open-"+strconv.FormatInt(p.ID, 10)).
				Style(s.FontWeight(s.Semibold), s.Cursor(s.CursorPointer)).OnClick(func() { sh.openPerson(p.Name) })
		})
		ui.Text(strconv.FormatInt(p.Count, 10)+" 张").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Button("改名").Key("person-rename-" + strconv.FormatInt(p.ID, 10)).OnClick(func() {
				sh.PeopleEditing.Set(p.ID)
				sh.PeopleDraft.Set(p.Name)
			})
			ui.Button("设为我").Key("person-owner-" + strconv.FormatInt(p.ID, 10)).
				Label("设为我：" + p.Name).OnClick(func() { sh.setOwnerPerson(p.ID, p.Name) })
			ui.Button("忽略").Key("person-ignore-" + strconv.FormatInt(p.ID, 10)).OnClick(func() { sh.ignorePerson(p.ID) })
			ui.Show(sh.PeopleMerging, func() {
				ui.Button(func() string {
					if containsID(sh.PeopleSelected.Get(), p.ID) {
						return "已选"
					}
					return "选择"
				}).Key("person-select-" + strconv.FormatInt(p.ID, 10)).OnClick(func() { sh.toggleSelected(p.ID) })
			})
		})
	})
}

func (sh *Shell) setOwnerPerson(id int64, name string) {
	if sh.Personal == nil {
		sh.PeopleNotice.Set("个人记忆目录未接入，无法设置本人")
		return
	}
	c := ui.Current()
	go func() {
		content, err := sh.Personal.Read(personal.User)
		if err == nil {
			err = sh.Personal.Write(personal.User, personal.SetOwner(content, id, name))
		}
		c.Post(func() {
			if err != nil {
				sh.PeopleNotice.Set("设置本人失败：" + err.Error())
				return
			}
			sh.PeopleNotice.Set("已将“" + name + "”设为本人")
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

// openPerson 进入记忆页并加上人物筛选。
func (sh *Shell) openPerson(name string) {
	sh.MemoryPerson.Set(name)
	sh.MemoryYear.Set("全部")
	sh.MemoryPlace.Set("全部")
	sh.MemoryQuery.Set("")
	sh.Page.Set("memories")
	sh.refreshMemories()
}

func (sh *Shell) addPerson() {
	name := nextPersonName(sh.People.Peek())
	sh.runPersonAction(func() error {
		_, err := sh.Svc.AddPerson(context.Background(), name)
		return err
	})
}

func nextPersonName(people []personItem) string {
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

func (sh *Shell) commitRename(id int64) {
	name := strings.TrimSpace(sh.PeopleDraft.Peek())
	if name == "" {
		sh.PeopleError.Set("人物名称不能为空")
		return
	}
	sh.PeopleEditing.Set(0)
	sh.PeopleDraft.Set("")
	sh.runPersonAction(func() error {
		return sh.Svc.RenamePerson(context.Background(), id, name)
	})
}

func (sh *Shell) toggleSelected(id int64) {
	selected := append([]int64(nil), sh.PeopleSelected.Peek()...)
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
	sh.PeopleSelected.Set(selected)
}

func (sh *Shell) mergeSelected() {
	selected := append([]int64(nil), sh.PeopleSelected.Peek()...)
	if len(selected) < 2 {
		return
	}
	target, from := selected[0], selected[1:]
	sh.PeopleMerging.Set(false)
	sh.PeopleSelected.Set(nil)
	sh.runPersonAction(func() error {
		return sh.Svc.MergePeople(context.Background(), from, target)
	})
}

func (sh *Shell) ignorePerson(id int64) {
	sh.PeopleSelected.Set(nil)
	sh.runPersonAction(func() error {
		return sh.Svc.IgnorePerson(context.Background(), id, true)
	})
}

// reclusterPeople 在后台对全库人脸重新聚类，完成后回到主线程刷新人物。
func (sh *Shell) reclusterPeople() {
	if sh.Svc == nil || sh.PeopleClustering.Peek() {
		return
	}
	sh.PeopleClustering.Set(true)
	sh.PeopleError.Set("")
	sh.PeopleNotice.Set("")
	c := ui.Current()
	go func() {
		result, err := sh.Svc.ReclusterFaces(context.Background())
		c.Post(func() {
			sh.PeopleClustering.Set(false)
			if err != nil {
				sh.PeopleError.Set(err.Error())
				return
			}
			sh.PeopleError.Set("")
			if result.ConflictCount > 0 {
				sh.PeopleNotice.Set(fmt.Sprintf("已完成聚类：%d 个簇，%d 个冲突；冲突人脸保持原归属",
					result.ClusterCount, result.ConflictCount))
			}
			sh.refreshPeople()
		})
	}()
}

// runPersonAction 在后台执行人物管理动作，并把错误或刷新结果送回主线程。
func (sh *Shell) runPersonAction(fn func() error) {
	if sh.Svc == nil {
		return
	}
	c := ui.Current()
	go func() {
		err := fn()
		c.Post(func() {
			if err != nil {
				sh.PeopleError.Set(err.Error())
				return
			}
			sh.PeopleError.Set("")
			sh.refreshPeople()
		})
	}()
}
