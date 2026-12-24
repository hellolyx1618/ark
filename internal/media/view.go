package media

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/uikit"
)

var weekdayCN = []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// 媒体库页面的局部颜色：都走 LightDark，深浅主题各自成立。
var (
	mediaAccentSoft  = s.LightDark(s.Hex("#fdf3e5"), s.Hex("#3a2a0c"))
	mediaAccentLine  = s.LightDark(s.Hex("#ecd2b0"), s.Hex("#6b4a24"))
	mediaAccentInk   = s.LightDark(s.Hex("#7a3c0b"), s.Hex("#f6c98e"))
	mediaSubtle      = s.LightDark(s.Hex("#f3f5f7"), s.Hex("#232832"))
	mediaSubtleHover = s.LightDark(s.Hex("#eef0f4"), s.Hex("#2b303a"))
)

var (
	mediaCardStyle = s.Of(
		s.Width(s.Fill), s.Padding(s.Pad(16, 18)), s.Radius(16), s.Gap(16),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Align(s.Start),
	)
	mediaChipStyle = s.Of(
		s.Height(28), s.Padding(s.Pad(3, 9)), s.Gap(5), s.Align(s.Center),
		s.Radius(999), s.Background(mediaAccentSoft), s.BorderWidth(1), s.BorderColor(mediaAccentLine),
		s.FontSize(12), s.TextColor(mediaAccentInk), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(mediaAccentSoft), s.BorderColor(s.Palette.Accent.Alpha(0.55))),
	)
	mediaAddFilterStyle = s.Of(
		s.Height(28), s.Padding(s.Pad(3, 10)), s.Gap(4), s.Align(s.Center),
		s.Radius(999), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(mediaSubtle), s.TextColor(s.Palette.Text)),
	)
	mediaLinkStyle = s.Of(
		s.Padding(s.Pad(2, 4)), s.Radius(6), s.FontSize(12), s.TextColor(s.Palette.Accent),
		s.Cursor(s.CursorPointer), s.Hover(s.TextColor(s.Palette.AccentHover)),
	)
	mediaIconButtonStyle = s.Of(
		s.Width(28), s.Height(28), s.Padding(0), s.Radius(999), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(mediaSubtle), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	mediaPrimaryStyle = s.Of(
		s.Padding(s.Pad(6, 12)), s.Radius(8), s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText),
		s.FontSize(12), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.AccentHover)),
		s.Pressed(s.Background(s.Palette.AccentPressed)),
	)
	mediaPlaceStyle = s.Of(
		s.Padding(s.Pad(3, 7)), s.Gap(4), s.Align(s.Center), s.Radius(7),
		s.FontSize(12), s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(mediaSubtle), s.TextColor(mediaAccentInk)),
	)
	mediaPersonStyle = s.Of(
		s.Padding(s.Pad(2, 8)), s.Gap(4), s.Align(s.Center), s.Radius(999),
		s.Background(mediaSubtle), s.FontSize(12), s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(mediaAccentSoft), s.TextColor(mediaAccentInk)),
	)
	mediaOptionBase = s.Of(
		s.Padding(s.Pad(5, 10)), s.Radius(8), s.Background(mediaSubtle), s.BorderWidth(1),
		s.BorderColor(mediaSubtle), s.FontSize(12), s.TextColor(s.Palette.Text),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(mediaSubtleHover)),
	)
)

var (
	mediaHoverButton = s.Of(
		s.Width(28), s.Height(28), s.Padding(0), s.Radius(999), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 4, Color: s.RGBA(0, 0, 0, 0.22)}),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
)

func photoPickStyle(selected bool) []s.Attr {
	attrs := []s.Attr{
		s.Width(28), s.Height(28), s.Padding(0), s.Radius(999), s.Align(s.Center), s.Justify(s.Center),
		s.BorderWidth(1), s.Cursor(s.CursorPointer),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 4, Color: s.RGBA(0, 0, 0, 0.22)}),
	}
	if selected {
		return append(attrs, s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText), s.BorderColor(s.Palette.Accent),
			s.Hover(s.Background(s.Palette.AccentHover), s.TextColor(s.Palette.AccentText), s.BorderColor(s.Palette.AccentHover)))
	}
	return append(attrs, s.Background(s.RGBA(0, 0, 0, 0.34)), s.TextColor(s.RGBA(255, 255, 255, 0.94)),
		s.BorderColor(s.RGBA(255, 255, 255, 0.9)), s.Hover(s.Background(s.RGBA(0, 0, 0, 0.5))))
}

func filterOptionSelected() []s.Attr {
	return []s.Attr{s.Background(mediaAccentSoft), s.BorderColor(mediaAccentLine), s.TextColor(mediaAccentInk)}
}

// View 画媒体库页：标题与搜索、视图切换、筛选条与时间轴。
func View(m *Model) {
	ui.OnCleanup(m.stopSearch)
	ui.Watch(m.Query.Get, func(q, _ string) { m.onQueryChanged(ui.Current(), q) })
	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		pageHeader(m)
		filterBar(m)
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(s.Pad(0, 20, 20))).Children(func() {
			ui.Dynamic(func() {
				if m.Loading.Get() && len(m.Items.Get()) == 0 {
					mediaLoadingState()
					return
				}
				if m.Tab.Get() == "map" {
					mapView(m)
					return
				}
				q := strings.TrimSpace(m.Query.Get())
				st := m.Search.Get()
				timeline(m, q, st)
			})
		})
		batchBar(m)
		photoDetail(m)
		deleteConfirmDialog(m)
		trashDialog(m)
	})
}

func pageHeader(m *Model) {
	var searchEl ui.Element
	ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20, 10, 20)), s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Text("媒体库").Style(s.FontSize(22), s.FontWeight(s.Semibold))
		ui.Text(func() string {
			items := m.Items.Get()
			return fmt.Sprintf("%d 张照片 · %d 张有位置", len(items), countLocated(items))
		}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Label("媒体库统计")
		viewTabs(m)
		ui.Spacer().Style(s.Grow(1))
		searchEl = ui.TextInput(m.Query).Placeholder("搜索人物、地点、画面内容…").
			OnSubmit(func() { m.SearchOpen.Set(false) }).
			Label("搜索媒体库").Key("media-search").Style(uikit.FilterInputStyle, s.Width(280)).
			OnFocus(func(on bool) {
				if on {
					m.FilterOpen.Set(false)
					m.SearchOpen.Set(true)
				}
			}).OnClick(func() {
			m.FilterOpen.Set(false)
			m.SearchOpen.Set(true)
		})
		ui.Text("⌘ K").Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.Padding(s.Pad(2, 5)),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(5), s.Background(s.Palette.Surface), s.NoShrink(true))
	})
	ui.Popover(searchEl, m.SearchOpen, func(panel ui.Element) { searchPanel(panel, m) },
		ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 8})
	focusSearch := func() {
		m.FilterOpen.Set(false)
		m.SearchOpen.Set(true)
		searchEl.Focus()
	}
	ui.Shortcut(ui.Super, ui.KeyK, focusSearch)
	ui.Shortcut(ui.Ctrl, ui.KeyK, focusSearch)
}

func viewTabs(m *Model) {
	ui.Row().Style(s.Gap(2), s.Padding(3), s.Radius(9), s.Background(uikit.NavOn)).Children(func() {
		for _, tab := range []struct{ ID, Label string }{{"timeline", "时间轴"}, {"map", "地图"}} {
			tab := tab
			ui.Button(tab.Label).Key("media-tab-"+tab.ID).Style(
				s.Padding(s.Pad(4, 10)), s.Radius(7), s.FontSize(12), s.Cursor(s.CursorPointer),
				s.Background(func() s.Color {
					if m.Tab.Get() == tab.ID {
						return s.Palette.Surface
					}
					return s.Transparent
				}),
				s.TextColor(func() s.Color {
					if m.Tab.Get() == tab.ID {
						return s.Palette.Text
					}
					return s.Palette.TextMuted
				}),
				s.FontWeight(func() s.Weight {
					if m.Tab.Get() == tab.ID {
						return s.Semibold
					}
					return s.Regular
				}),
			).OnClick(func() {
				if tab.ID == "map" {
					m.resetMapView()
				}
				m.Tab.Set(tab.ID)
			})
		}
	})
}

func filterBar(m *Model) {
	var anchor ui.Element
	ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 20, 10, 20)), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Dynamic(func() { filterChips(m) })
		anchor = ui.Button("").Label("添加筛选").Key("media-add-filter").Style(mediaAddFilterStyle).
			OnClick(func() {
				m.SearchOpen.Set(false)
				m.FilterOpen.Set(!m.FilterOpen.Peek())
			}).Children(func() {
			ui.Icon(icons.Plus()).Style(s.Width(13), s.Height(13), s.NoShrink(true))
			ui.Text("添加筛选")
		})
		ui.Spacer().Style(s.Grow(1))
		ui.Dynamic(func() { filterSummary(m) })
	})
	ui.Popover(anchor, m.FilterOpen, func(panel ui.Element) {
		panel.Style(s.Width(580), s.Padding(s.Pad(14, 16)), s.Radius(14),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
		ui.Dynamic(func() { filterPanelBody(m) })
	}, ui.Placement{Side: ui.SideBottom, Offset: 8})
}

func filterChips(m *Model) {
	f := m.Filters.Get()
	query := strings.TrimSpace(m.Query.Get())
	if query != "" {
		ui.Button("").Label("清除搜索").Style(mediaChipStyle).OnClick(func() { m.Query.Set("") }).Children(func() {
			ui.Icon(icons.Search()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
			ui.Text("“" + query + "”").Style(s.MaxLines(1))
			ui.Icon(icons.X()).Style(s.Width(11), s.Height(11), s.NoShrink(true))
		})
	}
	if f.Year != "" {
		year := f.Year
		ui.Button("").Label("移除年份：" + year + " 年").Style(mediaChipStyle).OnClick(func() { m.pickYear("") }).Children(func() {
			ui.Icon(icons.Calendar()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
			ui.Text(year + " 年")
			ui.Icon(icons.X()).Style(s.Width(11), s.Height(11), s.NoShrink(true))
		})
	}
	for _, name := range f.People {
		name := name
		ui.Button("").Label("移除人物：" + name).Style(mediaChipStyle).OnClick(func() { m.togglePersonFilter(name) }).Children(func() {
			ui.Icon(icons.Users()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
			ui.Text(name).Style(s.MaxLines(1))
			ui.Icon(icons.X()).Style(s.Width(11), s.Height(11), s.NoShrink(true))
		})
	}
	if f.Place != "" {
		place := f.Place
		ui.Button("").Label("移除地点：" + place).Style(mediaChipStyle).OnClick(func() { m.pickPlace("") }).Children(func() {
			ui.Icon(icons.MapPin()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
			ui.Text(place).Style(s.MaxLines(1))
			ui.Icon(icons.X()).Style(s.Width(11), s.Height(11), s.NoShrink(true))
		})
	}
	if len(f.PhotoIDs) > 0 && f.Place == "" {
		count := len(f.PhotoIDs)
		ui.Button("").Label("移除照片范围：" + strconv.Itoa(count) + " 张").Style(mediaChipStyle).
			OnClick(func() { m.setFilters(func(f *FilterSet) { f.PhotoIDs = nil }) }).Children(func() {
			ui.Icon(icons.MapPinOff()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
			ui.Text("照片范围 " + strconv.Itoa(count) + " 张").Style(s.MaxLines(1))
			ui.Icon(icons.X()).Style(s.Width(11), s.Height(11), s.NoShrink(true))
		})
	}
	if len(f.People) > 1 {
		modeLabel := "任一人"
		if f.PeopleMatch == PeopleMatchAll {
			modeLabel = "同框"
		}
		ui.Button("").Label("切换人物匹配方式，当前：" + modeLabel).Style(mediaChipStyle).OnClick(func() {
			if m.Filters.Peek().PeopleMatch == PeopleMatchAll {
				m.setPeopleMatch(PeopleMatchAny)
			} else {
				m.setPeopleMatch(PeopleMatchAll)
			}
		}).Children(func() {
			ui.Icon(icons.Users()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
			ui.Text(modeLabel)
		})
	}
}

func filterSummary(m *Model) {
	total := len(m.Items.Get())
	q := strings.TrimSpace(m.Query.Get())
	if q != "" {
		st := m.Search.Get()
		if st.Query != q || st.Status == SearchLoading {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Spinner().Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.Accent), s.NoShrink(true))
				ui.Text("正在搜索…").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				ui.Button("清空筛选").Label("清空筛选").Style(mediaLinkStyle).OnClick(func() { m.clearAll() })
			})
			return
		}
	}
	shown := len(m.visibleItems())
	active := m.Filters.Get().Active() || strings.TrimSpace(m.Query.Get()) != ""
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		if active {
			ui.Text(fmt.Sprintf("当前 %d 张 / 共 %d 张", shown, total)).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.Button("清空筛选").Label("清空筛选").Style(mediaLinkStyle).OnClick(func() { m.clearAll() })
		} else {
			ui.Text(fmt.Sprintf("共 %d 张", total)).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}
	})
}

func filterPanelBody(m *Model) {
	all := m.Items.Get()
	f := m.Filters.Get()

	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text("筛选").Style(s.FontSize(15), s.FontWeight(s.Semibold))
			ui.Text("可多选，条件会叠加").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			ui.Spacer().Style(s.Grow(1))
			ui.Button("").Label("关闭筛选").Style(mediaIconButtonStyle).OnClick(func() { m.FilterOpen.Set(false) }).Children(func() {
				ui.Icon(icons.X()).Style(s.Width(15), s.Height(15))
			})
		})
		filterDivider()

		filterSectionLabel("年份", "")
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
			ui.Button("不限").Label("筛选年份：不限").Style(optionStyle(f.Year == "")...).OnClick(func() { m.pickYear("") })
			for _, opt := range yearFacets(all) {
				opt := opt
				ui.Button(opt.Value + " 年 · " + strconv.Itoa(opt.Count)).Label("筛选年份：" + opt.Value + " 年").
					Style(optionStyle(f.Year == opt.Value)...).OnClick(func() { m.pickYear(opt.Value) })
			}
		})

		filterSectionLabel("人物", "可多选")
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
			for _, opt := range peopleFacets(all) {
				opt := opt
				active := false
				for _, picked := range f.People {
					if picked == opt.Value {
						active = true
						break
					}
				}
				ui.Button(opt.Value + " · " + strconv.Itoa(opt.Count) + " 张").Label("筛选面板人物：" + opt.Value).
					Style(optionStyle(active)...).OnClick(func() { m.togglePersonFilter(opt.Value) })
			}
			if len(peopleFacets(all)) == 0 {
				ui.Text("还没有识别到人物").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text("匹配方式").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			disabled := len(f.People) < 2
			ui.Button("任一人").Label("人物匹配：任一人").Disabled(disabled).
				Style(optionStyle(f.PeopleMatch == PeopleMatchAny)...).
				OnClick(func() { m.setPeopleMatch(PeopleMatchAny) })
			ui.Button("同框").Label("人物匹配：同框").Disabled(disabled).
				Style(optionStyle(f.PeopleMatch == PeopleMatchAll)...).
				OnClick(func() { m.setPeopleMatch(PeopleMatchAll) })
			help := "选择两位及以上人物后可切换"
			if !disabled {
				help = "出现所选人物中的任意一位"
				if f.PeopleMatch == PeopleMatchAll {
					help = "照片中需要同时出现所选人物"
				}
			}
			ui.Text(help).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		})

		filterSectionLabel("地点", "离线区划：直辖市到区县，其他到城市")
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
			ui.Button("不限").Label("筛选地点：不限").Style(optionStyle(f.Place == "")...).OnClick(func() { m.pickPlace("") })
			for _, opt := range placeFacets(all) {
				opt := opt
				ui.Button(opt.Value + " · " + strconv.Itoa(opt.Count)).Label("筛选面板地点：" + opt.Value).
					Style(optionStyle(f.Place == opt.Value)...).OnClick(func() { m.pickPlace(opt.Value) })
			}
		})

		filterDivider()
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(fmt.Sprintf("符合条件 %d 张", len(m.visibleItems()))).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.Spacer().Style(s.Grow(1))
			ui.Button("重置").Label("重置筛选").Style(mediaLinkStyle).OnClick(func() { m.clearFilters() })
			ui.Button("查看 " + strconv.Itoa(len(m.visibleItems())) + " 张结果").Label("查看筛选结果").Style(mediaPrimaryStyle).
				OnClick(func() { m.FilterOpen.Set(false) })
		})
		filterDivider()
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Button("最近删除").Label("打开最近删除").Style(mediaLinkStyle).
				OnClick(func() { m.openTrash(ui.Current()) })
			ui.Spacer().Style(s.Grow(1))
			ui.Text("只改媒体库标记，不删除原文件").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		})
	})
}

func optionStyle(selected bool) []s.Attr {
	if selected {
		return append([]s.Attr{mediaOptionBase}, filterOptionSelected()...)
	}
	return []s.Attr{mediaOptionBase}
}

func filterSectionLabel(label, hint string) {
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		if hint != "" {
			ui.Text(hint).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		}
	})
}

func filterDivider() {
	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Border))
}

func timeline(m *Model, q string, st SearchState) {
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
	groups := groupTimeline(m.visibleItems())
	expanded := m.Expanded.Get()
	selected := m.Selected.Get()
	if len(groups) == 0 {
		if q != "" {
			searchEmptyState(m)
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.MinHeight(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
			ui.Text("还没有符合条件的照片和视频").Style(s.FontSize(16), s.FontWeight(s.Medium))
			ui.Text("先在“导入”页添加照片或视频，或者调整搜索和筛选条件。").Style(s.TextColor(s.Palette.TextMuted), s.FontSize(12))
			if m.Filters.Peek().Active() || strings.TrimSpace(m.Query.Peek()) != "" {
				ui.Button("清空筛选").Label("清空筛选").Style(mediaLinkStyle).OnClick(func() { m.clearAll() })
			}
		})
		return
	}
	if q != "" && st.Status == SearchFallback {
		searchFallbackBanner(m)
	}
	for _, year := range groups {
		year := year
		count := 0
		for _, day := range year.Days {
			count += len(day.Items)
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 0, 6, 0)), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(year.Label).Style(s.FontSize(18), s.FontWeight(s.Semibold))
			ui.Text(strconv.Itoa(count)+" 张照片").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		for _, day := range year.Days {
			day := day
			dayCard(m, day, expanded, selected)
		}
	}
}

func searchLoadingState() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(70, 0)), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Spinner().Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.Accent))
		ui.Text("正在搜索…").Style(s.FontSize(16), s.FontWeight(s.Medium))
		ui.Text("正在用本地语义检索查找相关照片").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
}

func mediaLoadingState() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(70, 0)), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Spinner().Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.Accent)).Label("正在读取媒体库")
		ui.Text("正在读取媒体库…").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	})
}

func searchFailedState(m *Model, st SearchState) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(64, 0)), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text("搜索失败").Style(s.FontSize(16), s.FontWeight(s.Medium))
		ui.Text(uikit.Truncate(st.Error, 110)).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Button("重试").Label("重试语义搜索").Style(mediaLinkStyle).OnClick(func() { m.retrySearch(ui.Current()) })
			ui.Button("清除搜索").Label("清除搜索").Style(mediaLinkStyle).OnClick(func() { m.Query.Set("") })
		})
	})
}

func searchEmptyState(m *Model) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(64, 0)), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Text("没有找到相关照片").Style(s.FontSize(16), s.FontWeight(s.Medium))
		ui.Text("换一种说法，或者清除搜索与筛选条件再试试。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Button("清除搜索").Label("清除搜索").Style(mediaLinkStyle).OnClick(func() { m.Query.Set("") })
			ui.Button("清空搜索与筛选").Label("清空搜索与筛选").Style(mediaLinkStyle).OnClick(func() { m.clearAll() })
		})
	})
}

// regionDataBanner 在离线行政区划数据缺失、下载中或失败时，在地图页顶部显示
// 下载进度与重试 / 导入入口。数据就绪后横幅不占位置。
func regionDataBanner(m *Model) {
	ui.Show(func() bool { return m.RegionData.Get().Status != regionStatusReady }, func() {
		ui.Dynamic(func() { regionDataBannerBody(m) })
	})
}

func regionDataBannerBody(m *Model) {
	state := m.RegionData.Get()
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(s.Pad(8, 11)), s.Radius(9),
		s.Background(mediaAccentSoft), s.BorderWidth(1), s.BorderColor(mediaAccentLine), s.MarginBottom(2)).Children(func() {
		ui.Icon(icons.Map()).Style(s.Width(14), s.Height(14), s.TextColor(mediaAccentInk), s.NoShrink(true))
		switch state.Status {
		case regionStatusDownloading:
			text := "正在下载离线行政区划数据（全国区县）"
			if state.Total > 0 {
				text = fmt.Sprintf("正在下载离线行政区划数据（全国区县）：%d / %d", state.Done, state.Total)
			}
			ui.Text(text).Style(s.FontSize(12), s.TextColor(mediaAccentInk))
			ui.Spacer().Style(s.Grow(1))
			ui.Button("取消").Label("取消下载离线行政区划数据").Style(mediaLinkStyle).OnClick(func() { m.CancelRegionDownload() })
		case regionStatusFailed:
			text := "离线行政区划数据下载失败"
			if state.Error != "" {
				text += "：" + state.Error
			}
			ui.Text(text).Style(s.FontSize(12), s.TextColor(mediaAccentInk), s.MaxLines(2))
			ui.Spacer().Style(s.Grow(1))
			ui.Button("重试").Label("重试下载离线行政区划数据").Style(mediaLinkStyle).OnClick(func() { m.DownloadRegions(ui.Current()) })
			ui.Button("导入本地文件").Label("导入本地行政区划数据").Style(mediaLinkStyle).OnClick(func() { m.ImportRegionFile(ui.Current()) })
		default:
			ui.Text("地图边界与地名需要离线行政区划数据（全国区县，约 20–30 MB，来自阿里云 DataV GeoAtlas，仅供学习交流）").
				Style(s.FontSize(12), s.TextColor(mediaAccentInk))
			ui.Spacer().Style(s.Grow(1))
			ui.Button("下载").Label("下载离线行政区划数据").Style(mediaLinkStyle).OnClick(func() { m.DownloadRegions(ui.Current()) })
			ui.Button("导入本地文件").Label("导入本地行政区划数据").Style(mediaLinkStyle).OnClick(func() { m.ImportRegionFile(ui.Current()) })
		}
	})
}

func searchFallbackBanner(m *Model) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(s.Pad(8, 11)), s.Radius(9),
		s.Background(mediaAccentSoft), s.BorderWidth(1), s.BorderColor(mediaAccentLine), s.MarginBottom(2)).Children(func() {
		ui.Icon(icons.Sparkles()).Style(s.Width(14), s.Height(14), s.TextColor(mediaAccentInk), s.NoShrink(true))
		ui.Text("本地语义检索暂不可用，已按文字匹配显示结果").Style(s.FontSize(12), s.TextColor(mediaAccentInk))
		ui.Spacer().Style(s.Grow(1))
		ui.Button("重试").Label("重试语义搜索").Style(mediaLinkStyle).OnClick(func() { m.retrySearch(ui.Current()) })
	})
}

func dayCard(m *Model, d dayGroup, expanded map[int64]bool, selected map[int64]bool) {
	ui.Row().Style(mediaCardStyle).Children(func() {
		dateColumn(d)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(9)).Children(func() {
			momentHeader(m, d)
			photoGrid(m, d.Items, expanded, selected)
		})
	})
}

func dateColumn(d dayGroup) {
	if d.Date.IsZero() {
		ui.Column().Style(s.Width(108), s.MinWidth(108), s.Padding(s.Pad(0, 12, 0, 0)), s.BorderWidth(0, 1, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("时间未知").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
		})
		return
	}
	ui.Column().Style(s.Width(108), s.MinWidth(108), s.Padding(s.Pad(0, 12, 0, 0)), s.BorderWidth(0, 1, 0, 0), s.BorderColor(s.Palette.Border), s.Gap(4)).
		Label(dayLabel(d.Date)).Children(func() {
		ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
			ui.Text(strconv.Itoa(d.Date.Day())).Style(s.FontSize(36), s.FontWeight(s.Semibold), s.LineHeight(1.0))
			ui.Column().Style(s.Gap(1)).Children(func() {
				ui.Text(strconv.Itoa(int(d.Date.Month()))+" 月").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
				ui.Text(weekdayCN[int(d.Date.Weekday())]).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			})
		})
		if span := timeRangeText(d.Items); span != "" {
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Icon(icons.Clock()).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(span).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.MaxLines(1))
			})
		}
	})
}

func momentHeader(m *Model, d dayGroup) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		for _, place := range uniquePlaces(d.Items) {
			place := place
			ui.Button("").Label("筛选地点：" + place).Style(mediaPlaceStyle).OnClick(func() { m.pickPlace(place) }).Children(func() {
				ui.Icon(icons.MapPin()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(place).Style(s.FontSize(12))
			})
		}
		for _, person := range uniquePeople(d.Items) {
			person := person
			ui.Button("").Label("筛选人物：" + person).Style(mediaPersonStyle).OnClick(func() { m.filterByPerson(person) }).Children(func() {
				ui.Icon(icons.Users()).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(person).Style(s.FontSize(12))
			})
		}
		ui.Spacer().Style(s.Grow(1))
		ui.Text(strconv.Itoa(len(d.Items))+" 张").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
}

func photoGrid(m *Model, items []Item, expanded map[int64]bool, selected map[int64]bool) {
	if len(items) == 1 {
		photoCard(m, items[0], true, expanded[items[0].ID], selected[items[0].ID])
		return
	}
	for i := 0; i < len(items); i += 2 {
		i := i
		ui.Row().Style(s.Width(s.Fill), s.Gap(14), s.Align(s.Start)).Children(func() {
			photoCard(m, items[i], false, expanded[items[i].ID], selected[items[i].ID])
			if i+1 < len(items) {
				photoCard(m, items[i+1], false, expanded[items[i+1].ID], selected[items[i+1].ID])
			} else {
				ui.Spacer().Style(s.Grow(1), s.Basis(0))
			}
		})
	}
}

func photoCard(m *Model, item Item, wide bool, expanded, selected bool) {
	style := []s.Attr{s.Grow(1), s.Basis(0), s.MinWidth(0)}
	if wide {
		style = []s.Attr{s.Width(s.Fill), s.MinWidth(0)}
	}
	hovered := ui.NewSignal(false)
	clickPhoto := func() { m.photoClicked(item.ID) }
	ui.Column().Style(style...).OnClick(clickPhoto).OnHover(hovered.Set).Children(func() {
		ratio := float32(4) / 3
		if wide {
			ratio = float32(16) / 9
		}
		ui.Box().Style(s.Width(s.Fill), s.AspectRatio(ratio), s.Position(s.Relative), s.Radius(12), s.Overflow(s.Clip)).Children(func() {
			thumbImage(m, item.OriginPath, item.ID, ui.Cover, s.Width(s.Fill), s.Height(s.Fill)).
				Label(fmt.Sprintf("照片 %d", item.ID))
			ui.Show(func() bool { return hovered.Get() || selected || item.Favorite }, func() {
				photoHoverControls(m, item, selected)
			})
		})

		caption := strings.TrimSpace(item.Caption)
		needsToggle := caption != "" && len([]rune(caption)) > 44
		if caption == "" {
			ui.Text("暂无描述").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Label(fmt.Sprintf("照片 %d 暂无描述", item.ID))
		} else {
			textStyle := []s.Attr{s.Grow(1), s.MinWidth(0), s.FontSize(12), s.LineHeight(1.55), s.TextColor(s.Palette.TextMuted)}
			if !expanded {
				textStyle = append(textStyle, s.MaxLines(2))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Start)).Children(func() {
				ui.Icon(icons.Sparkles()).Style(s.Width(13), s.Height(13), s.TextColor(mediaAccentLine), s.NoShrink(true), s.MarginTop(2))
				ui.Text(caption).Style(textStyle...).Label(fmt.Sprintf("照片 %d 的描述", item.ID))
			})
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
			if item.TsStart != nil {
				ui.Text(item.TsStart.Local().Format("15:04")).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				ui.Text("·").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			}
			ui.Text(filepath.Base(item.OriginPath)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.MaxLines(1), s.MinWidth(0), s.Grow(1))
			if needsToggle {
				action := "展开"
				if expanded {
					action = "收起"
				}
				ui.Button(action).Label(action + fmt.Sprintf("照片 %d 的描述", item.ID)).Style(mediaLinkStyle).
					OnClick(func() { m.toggleExpanded(item.ID) })
			}
		})
	})
}

// photoHoverControls 是悬停 / 选中 / 已收藏时盖在照片上的入口。整块浮层的空白处
// 让指针穿过去，落回照片主体；里面的按钮仍然各自接自己的点击。
func photoHoverControls(m *Model, item Item, selected bool) {
	ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill),
		s.Padding(s.Pad(10)), s.Background(s.RGBA(0, 0, 0, 0.18)), s.Align(s.Start)).
		PassThrough(true).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
			ui.Button("").Label(fmt.Sprintf("选择照片 %d", item.ID)).Style(photoPickStyle(selected)...).
				OnClick(func() { m.toggleSelected(item.ID) }).Children(func() {
				ui.Icon(icons.Check()).Style(s.Width(14), s.Height(14), s.NoShrink(true))
			})
			ui.Spacer().Style(s.Grow(1))
			favLabel := fmt.Sprintf("收藏照片 %d", item.ID)
			favStyle := []s.Attr{mediaHoverButton}
			if item.Favorite {
				favLabel = fmt.Sprintf("取消收藏照片 %d", item.ID)
				favStyle = append(favStyle, s.TextColor(s.Palette.Accent))
			}
			ui.Button("").Label(favLabel).Style(favStyle...).
				OnClick(func() { m.toggleFavorite(ui.Current(), item.ID) }).Children(func() {
				ui.Icon(icons.Heart()).Style(s.Width(15), s.Height(15), s.NoShrink(true))
			})
			ui.Button("").Label(fmt.Sprintf("查看照片 %d 的详情", item.ID)).Style(mediaHoverButton).
				OnClick(func() { m.openDetail(item.ID) }).Children(func() {
				ui.Icon(icons.ArrowUpRight()).Style(s.Width(15), s.Height(15), s.NoShrink(true))
			})
		})
	})
}

func dayLabel(day time.Time) string {
	if day.IsZero() {
		return "时间未知"
	}
	return fmt.Sprintf("%d 月 %d 日 · %s", int(day.Month()), day.Day(), weekdayCN[int(day.Weekday())])
}
