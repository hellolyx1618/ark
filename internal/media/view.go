package media

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/icons"
	"ark/internal/uikit"
)

type dayGroup struct {
	Date  time.Time
	Items []Item
}

type yearGroup struct {
	Key   string
	Label string
	Days  []dayGroup
}

var weekdayCN = []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// View 画媒体库页：标题与搜索、视图切换、筛选条与时间轴。
func View(m *Model) {
	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("媒体库").Style(s.Grow(1), s.FontSize(20), s.FontWeight(s.Medium))
			ui.TextInput(m.Query).Placeholder("搜索媒体库").Key("media-search").Style(uikit.FilterInputStyle)
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(10, 20, 0)), s.Gap(6)).Children(func() {
			for _, tab := range []struct{ ID, Label string }{{"timeline", "时间轴"}, {"map", "地图"}} {
				tab := tab
				ui.Button(tab.Label).Key("media-tab-"+tab.ID).Style(s.Padding(s.Pad(5, 12)), s.Radius(999), s.FontSize(12), s.Background(func() s.Color {
					if m.Tab.Get() == tab.ID {
						return uikit.NavOn
					}
					return s.Transparent
				}), s.FontWeight(func() s.Weight {
					if m.Tab.Get() == tab.ID {
						return s.Semibold
					}
					return s.Regular
				})).OnClick(func() { m.Tab.Set(tab.ID) })
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(8, 20, 12)), s.Gap(8)).Children(func() {
			filter := func(label, key string, sig *ui.Signal[string], options func() []string) {
				ui.Text(label).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Align(s.Center))
				ui.Select(sig, options).Key("media-filter-" + key).Label(label).Style(uikit.FilterStyle)
			}
			filter("年份", "year", m.Year, func() []string { return m.options("year") })
			filter("地点", "place", m.Place, func() []string { return m.options("place") })
			filter("人物", "person", m.Person, func() []string { return m.options("person") })
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(s.Pad(0, 20, 20))).Children(func() {
			ui.Dynamic(func() {
				// 缩略图异步加载完成后只递增这个版本，由这里触发重画。
				m.thumbs.Version.Get()
				if m.Tab.Get() == "map" {
					ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(40, 0)), s.Align(s.Center)).Children(func() {
						ui.Text("地图视图尚未实现").Style(s.FontSize(16), s.TextColor(s.Palette.TextMuted))
					})
					return
				}
				timeline(m)
			})
		})
	})
}

func timeline(m *Model) {
	groups := m.visibleGroups()
	if len(groups) == 0 {
		ui.Column().Style(s.Width(s.Fill), s.MinHeight(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
			ui.Text("还没有符合条件的照片和视频").Style(s.FontSize(16), s.FontWeight(s.Medium))
			ui.Text("先在“导入”页添加照片或视频，或者调整搜索和筛选条件。").Style(s.TextColor(s.Palette.TextMuted), s.FontSize(12))
		})
		return
	}
	for _, year := range groups {
		y := year
		ui.Text(y.Label).Style(s.FontSize(18), s.FontWeight(s.Semibold), s.Padding(s.Pad(4, 0, 8)))
		ui.For(y.Days, func(d dayGroup) string { return d.Date.Format("2006-01-02") }, func(d dayGroup) {
			dayCard(m, d)
		})
	}
}

func dayCard(m *Model, d dayGroup) {
	ui.Column().Style(uikit.DayCardStyle).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(dayLabel(d.Date)).Style(s.FontWeight(s.Semibold))
			if place := joinedPlaces(d.Items); place != "" {
				ui.Text(place).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			}
			if people := joinedPeople(d.Items); people != "" {
				ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.Users()).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.Accent))
					ui.Text(people).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
				})
			}
			ui.Text(dayCount(d.Items)).Style(s.Grow(1), s.Align(s.End), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			for i, item := range d.Items {
				if i == 8 {
					rest := len(d.Items) - 8
					ui.Text("+"+strconv.Itoa(rest)).Key("media-more").Style(s.Width(56), s.Height(56), s.Radius(6),
						s.Background(s.Palette.Border), s.Align(s.Center), s.FontSize(13), s.TextColor(s.Palette.TextMuted))
					break
				}
				ui.Image(m.thumbs.Photo(item.OriginPath, item.ID)).Fit(ui.Cover).Key("media-thumb-"+strconv.FormatInt(item.ID, 10)).
					Style(s.Width(56), s.Height(56), s.Radius(6))
			}
		})
		if summary := d.Items[0].Caption; strings.TrimSpace(summary) != "" {
			ui.Text(uikit.Truncate(summary, 60)).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}
	})
}

func (m *Model) visibleGroups() []yearGroup {
	year, place, person := m.Year.Get(), m.Place.Get(), m.Person.Get()
	query := strings.ToLower(strings.TrimSpace(m.Query.Get()))
	byYear := map[int]*yearGroup{}
	var order []int
	for _, item := range m.Items.Get() {
		if year != "全部" && (item.TsStart == nil || strconv.Itoa(item.TsStart.Year()) != year) {
			continue
		}
		if place != "全部" && item.PlaceName != place {
			continue
		}
		if person != "全部" && !contains(item.People, person) {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(item.Caption), query) {
			continue
		}
		y := 0
		if item.TsStart != nil {
			y = item.TsStart.Year()
		}
		g, ok := byYear[y]
		if !ok {
			label := "时间未知"
			if y != 0 {
				label = strconv.Itoa(y) + " 年"
			}
			g = &yearGroup{Key: label, Label: label}
			byYear[y] = g
			order = append(order, y)
		}
		day := time.Time{}
		key := "unknown"
		if item.TsStart != nil {
			local := item.TsStart.Local()
			day = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
			key = day.Format("2006-01-02")
		}
		if len(g.Days) == 0 || key != g.Days[len(g.Days)-1].Date.Format("2006-01-02") {
			g.Days = append(g.Days, dayGroup{Date: day, Items: []Item{item}})
		} else {
			g.Days[len(g.Days)-1].Items = append(g.Days[len(g.Days)-1].Items, item)
		}
	}
	// 时间未知的分组排到最后。
	sort.SliceStable(order, func(i, j int) bool {
		if order[i] == 0 {
			return false
		}
		if order[j] == 0 {
			return true
		}
		return order[i] > order[j]
	})
	groups := make([]yearGroup, 0, len(order))
	for _, y := range order {
		groups = append(groups, *byYear[y])
	}
	return groups
}

func (m *Model) options(kind string) []string {
	seen := map[string]bool{"全部": true}
	for _, item := range m.Items.Peek() {
		switch kind {
		case "year":
			if item.TsStart != nil {
				seen[strconv.Itoa(item.TsStart.Year())] = true
			}
		case "place":
			if item.PlaceName != "" {
				seen[item.PlaceName] = true
			}
		case "person":
			for _, p := range item.People {
				seen[p] = true
			}
		}
	}
	values := make([]string, 0, len(seen))
	for v := range seen {
		if v != "全部" {
			values = append(values, v)
		}
	}
	sort.Strings(values)
	return append([]string{"全部"}, values...)
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func joinedPlaces(items []Item) string {
	seen := map[string]bool{}
	var places []string
	for _, item := range items {
		if item.PlaceName != "" && !seen[item.PlaceName] {
			seen[item.PlaceName] = true
			places = append(places, item.PlaceName)
		}
	}
	return strings.Join(places, " · ")
}

func joinedPeople(items []Item) string {
	seen := map[string]bool{}
	var people []string
	for _, item := range items {
		for _, p := range item.People {
			if !seen[p] {
				seen[p] = true
				people = append(people, p)
			}
		}
	}
	return strings.Join(people, " · ")
}

func dayCount(items []Item) string {
	return fmt.Sprintf("共 %d 张", len(items))
}

func dayLabel(day time.Time) string {
	if day.IsZero() {
		return "时间未知"
	}
	return fmt.Sprintf("%d 月 %d 日 · %s", int(day.Month()), day.Day(), weekdayCN[int(day.Weekday())])
}
