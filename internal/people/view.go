package people

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/icons"
	"ark/internal/uikit"
)

// View 画人物页：标题与搜索、合并与聚类操作、人物卡片列表。
func View(m *Model) {
	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("人物").Label("页面标题").Style(s.Grow(1), s.FontSize(20), s.FontWeight(s.Medium))
			ui.TextInput(m.Query).Placeholder("搜索人物").Key("people-search").Style(uikit.FilterInputStyle)
			ui.Button("").Label("手动添加").Key("people-add").Style(uikit.AddBtn).OnClick(func() { m.add() }).Children(func() {
				ui.Icon(icons.Plus()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
				ui.Text("手动添加")
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(10, 20, 0)), s.Gap(8)).Children(func() {
			ui.Button("合并所选").Key("people-merge").Disabled(func() bool {
				return !m.Merging.Get() || len(m.Selected.Get()) < 2
			}).Style(s.Padding(s.Pad(5, 12)), s.Radius(999), s.FontSize(12)).OnClick(func() { m.mergeSelected() })
			ui.Button(func() string {
				if m.Merging.Get() {
					return "取消合并"
				}
				return "合并人物"
			}).Key("people-merge-toggle").Style(s.Padding(s.Pad(5, 12)), s.Radius(999), s.FontSize(12)).OnClick(func() {
				m.Merging.Set(!m.Merging.Get())
				m.Selected.Set(nil)
			})
			ui.Button(func() string {
				if m.Clustering.Get() {
					return "聚类中…"
				}
				return "重新聚类"
			}).Key("people-recluster").Disabled(func() bool {
				return m.Clustering.Get() || m.photos == nil
			}).Style(s.Padding(s.Pad(5, 12)), s.Radius(999), s.FontSize(12)).OnClick(func() { m.recluster() })
		})
		ui.Show(func() bool { return m.Error.Get() != "" }, func() {
			ui.Text(func() string { return m.Error.Get() }).Style(s.Padding(s.Pad(0, 20, 8)),
				s.FontSize(12), s.TextColor(s.Palette.Danger))
		})
		ui.Show(func() bool { return m.Notice.Get() != "" }, func() {
			ui.Text(func() string { return m.Notice.Get() }).Style(s.Padding(s.Pad(0, 20, 8)),
				s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(s.Pad(8, 20, 20))).Children(func() {
			ui.Dynamic(func() {
				// 缩略图异步加载完成后只递增这个版本，由这里触发重画。
				m.thumbs.Version.Get()
				people := m.visible()
				if len(people) == 0 {
					ui.Column().Style(s.Width(s.Fill), s.MinHeight(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
						ui.Text("还没有人物").Style(s.FontSize(16), s.FontWeight(s.Medium))
						ui.Text("导入照片后会自动识别；也可以点“手动添加”先建一个人物。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					})
					return
				}
				ui.For(people, func(p Item) string {
					return strconv.FormatInt(p.ID, 10)
				}, func(p Item) {
					personCard(m, p)
				})
			})
		})
	})
}

func personCard(m *Model, p Item) {
	ui.Column().Style(uikit.DayCardStyle, s.Width(320), s.Gap(8)).Children(func() {
		ui.Image(m.thumbs.Photo(p.RepresentativePath, p.RepresentativePhotoID)).
			Fit(ui.Cover).Key("person-thumb-"+strconv.FormatInt(p.ID, 10)).
			Style(s.Width(s.Fill), s.Height(120), s.Radius(8))
		ui.Show(func() bool { return m.Editing.Get() == p.ID }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.TextInput(m.Draft).Placeholder("输入新名字").Key("person-rename-input")
				ui.Button("保存").Key("person-rename-save").OnClick(func() { m.commitRename(p.ID) })
				ui.Button("取消").Key("person-rename-cancel").OnClick(func() {
					m.Editing.Set(0)
					m.Draft.Set("")
				})
			})
		}, func() {
			ui.Button(p.Name).Key("person-open-"+strconv.FormatInt(p.ID, 10)).
				Style(s.FontWeight(s.Semibold), s.Cursor(s.CursorPointer)).OnClick(func() { m.openPerson(p.Name) })
		})
		ui.Text(strconv.FormatInt(p.Count, 10)+" 张").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Button("改名").Key("person-rename-" + strconv.FormatInt(p.ID, 10)).OnClick(func() {
				m.Editing.Set(p.ID)
				m.Draft.Set(p.Name)
			})
			ui.Button("设为我").Key("person-owner-" + strconv.FormatInt(p.ID, 10)).
				Label("设为我：" + p.Name).OnClick(func() { m.setOwner(p.ID, p.Name) })
			ui.Button("忽略").Key("person-ignore-" + strconv.FormatInt(p.ID, 10)).OnClick(func() { m.ignore(p.ID) })
			ui.Show(m.Merging, func() {
				ui.Button(func() string {
					if containsID(m.Selected.Get(), p.ID) {
						return "已选"
					}
					return "选择"
				}).Key("person-select-" + strconv.FormatInt(p.ID, 10)).OnClick(func() { m.toggleSelected(p.ID) })
			})
		})
	})
}
