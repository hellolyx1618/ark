package media

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/uikit"
)

var (
	searchPanelStyle = s.Of(
		s.Width(540), s.Padding(s.Pad(14, 16)), s.Radius(14),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	searchExampleStyle = s.Of(
		s.Padding(s.Pad(6, 10)), s.Radius(8), s.Background(mediaSubtle), s.FontSize(12),
		s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(mediaSubtleHover), s.TextColor(mediaAccentInk)),
	)
	searchHitStyle = s.Of(
		s.Width(s.Fill), s.Padding(s.Pad(5, 6)), s.Gap(10), s.Align(s.Center), s.Radius(9),
		s.Background(s.Transparent), s.Cursor(s.CursorPointer), s.Hover(s.Background(mediaSubtle)),
	)
)

var searchExamples = []string{
	"穿红裙子的婚礼",
	"和朋友吃火锅",
	"西湖的秋天",
	"外滩夜景",
	"胡同里的红灯笼",
}

func searchPanel(panel ui.Element, m *Model) {
	panel.Style(searchPanelStyle).KeepFocus()
	ui.Dynamic(func() { searchPanelBody(m) })
}

func searchPanelBody(m *Model) {
	q := strings.TrimSpace(m.Query.Get())
	if q == "" {
		searchSuggestions(m)
		return
	}
	st := m.Search.Get()
	if st.Query != q || st.Status == SearchLoading {
		searchPanelLoading()
		return
	}
	if st.Status == SearchFailed {
		searchPanelFailed(m, st)
		return
	}
	searchPanelResults(m, q, st)
}

func searchPanelHeading(note string) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Icon(icons.Sparkles()).Style(s.Width(14), s.Height(14), s.TextColor(mediaAccentInk), s.NoShrink(true))
		ui.Text("语义搜索").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(mediaAccentInk))
		ui.Spacer().Style(s.Grow(1))
		ui.Text(note).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	})
}

func searchSuggestions(m *Model) {
	searchPanelHeading("可搜人物、地点、画面内容")
	ui.Text("试试这样搜").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
		for _, example := range searchExamples {
			example := example
			ui.Button(example).Label("搜索示例：" + example).Style(searchExampleStyle).OnClick(func() {
				m.Query.Set(example)
				m.SearchOpen.Set(false)
			})
		}
	})

	all := m.Items.Get()
	people := peopleFacets(all)
	places := placeFacets(all)
	if len(people) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Text("按人物").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			for i, opt := range people {
				if i == 3 {
					break
				}
				opt := opt
				ui.Button("").Label("搜索面板人物：" + opt.Value).Style(mediaPersonStyle).OnClick(func() {
					m.filterByPerson(opt.Value)
					m.SearchOpen.Set(false)
				}).Children(func() {
					ui.Icon(icons.Users()).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					ui.Text(opt.Value).Style(s.FontSize(12))
				})
			}
		})
	}
	if len(places) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Text("按地点").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			for i, opt := range places {
				if i == 2 {
					break
				}
				opt := opt
				ui.Button("").Label("搜索面板地点：" + opt.Value).Style(mediaPlaceStyle).OnClick(func() {
					m.pickPlace(opt.Value)
					m.SearchOpen.Set(false)
				}).Children(func() {
					ui.Icon(icons.MapPin()).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					ui.Text(opt.Value).Style(s.FontSize(12))
				})
			}
		})
	}
	ui.Text("也可以直接输入一句话，例如“穿红裙子的婚礼”。").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
}

func searchPanelLoading() {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Padding(s.Pad(6, 4))).Children(func() {
		ui.Spinner().Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.Accent), s.NoShrink(true))
		ui.Text("正在搜索…").Style(s.FontSize(13), s.FontWeight(s.Medium))
	})
	ui.Text("正在用本地语义检索匹配画面描述").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
}

func searchPanelFailed(m *Model, st SearchState) {
	searchPanelHeading("搜索失败")
	ui.Text("没能完成这次搜索").Style(s.FontSize(13), s.FontWeight(s.Medium))
	ui.Text(uikit.Truncate(st.Error, 120)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Button("重试").Label("重试搜索").Style(mediaLinkStyle).OnClick(func() { m.retrySearch(ui.Current()) })
		ui.Button("清除搜索").Label("清除搜索").Style(mediaLinkStyle).OnClick(func() { m.Query.Set("") })
	})
}

// searchHits 按语义相关度的顺序挑出当前筛选条件下的照片。
func searchHits(m *Model, st SearchState) []Item {
	items := m.Items.Get()
	f := m.Filters.Get()
	byID := make(map[int64]Item, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	hits := make([]Item, 0, len(st.IDs))
	for _, id := range st.IDs {
		item, ok := byID[id]
		if ok && f.matches(item) {
			hits = append(hits, item)
		}
	}
	return hits
}

func searchPanelResults(m *Model, q string, st SearchState) {
	hits := searchHits(m, st)
	searchPanelHeading("按相关度")
	ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text("找到").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
		ui.Text(strconv.Itoa(len(hits))).Style(s.FontSize(15), s.FontWeight(s.Semibold))
		ui.Text("张相关照片").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
	})
	if st.Status == SearchFallback {
		ui.Text("本地语义检索暂不可用，已按文字匹配").Style(s.FontSize(11), s.TextColor(mediaAccentInk))
	}
	if len(hits) == 0 {
		ui.Text("没有找到相关照片").Style(s.FontSize(13), s.FontWeight(s.Medium))
		ui.Text("换一种说法，或者清除搜索与筛选条件再试试。").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Button("清除搜索").Label("清除搜索").Style(mediaLinkStyle).OnClick(func() { m.Query.Set("") })
			ui.Button("清空搜索与筛选").Label("清空搜索与筛选").Style(mediaLinkStyle).OnClick(func() { m.clearAll() })
		})
		return
	}
	for i, item := range hits {
		if i == 3 {
			break
		}
		item := item
		ui.Button("").Label("搜索结果：照片 " + strconv.FormatInt(item.ID, 10)).Style(searchHitStyle).
			OnClick(func() { m.openDetail(item.ID) }).Children(func() {
			ui.Image(m.thumbs.Photo(item.OriginPath, item.ID)).Fit(ui.Cover).
				Style(s.Width(52), s.Height(40), s.Radius(5), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(uikit.Truncate(item.Caption, 42)).Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.MaxLines(1))
				ui.Text(searchHitMeta(item)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.MaxLines(1))
			})
		})
	}
	if tags := relatedSearchTags(hits[0]); len(tags) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Text("相关搜索").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			for _, tag := range tags {
				tag := tag
				ui.Button(tag).Label("相关搜索：" + tag).Style(searchExampleStyle).OnClick(func() { m.Query.Set(tag) })
			}
		})
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
		ui.Text(fmt.Sprintf("按相关度返回 · 最多 %d 张", service.MaxSearchLimit)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		ui.Spacer().Style(s.Grow(1))
		ui.Text("Enter 收起 · Esc 关闭").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	})
}

func relatedSearchTags(item Item) []string {
	tags := make([]string, 0, 3)
	for _, tag := range item.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || len([]rune(tag)) > 8 {
			continue
		}
		tags = append(tags, tag)
		if len(tags) == 3 {
			break
		}
	}
	return tags
}

func searchHitMeta(item Item) string {
	parts := make([]string, 0, 3)
	if item.TsStart != nil {
		local := item.TsStart.Local()
		parts = append(parts, fmt.Sprintf("%d 月 %d 日", int(local.Month()), local.Day()))
	}
	if item.PlaceName != "" {
		parts = append(parts, item.PlaceName)
	}
	if len(item.People) > 0 {
		parts = append(parts, strings.Join(item.People, "、"))
	}
	return strings.Join(parts, " · ")
}
