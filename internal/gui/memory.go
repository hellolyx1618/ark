package gui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/store"
)

// memoryItem 让 Shell 的状态声明不必在 gui.go 里再引入一次 store 包。
type memoryItem = store.Item

type memoryDayGroup struct {
	Date  time.Time
	Items []memoryItem
}

type memoryYearGroup struct {
	Key   string
	Label string
	Days  []memoryDayGroup
}

var weekdayCN = []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// sameMemoryItems 比较时间轴需要感知的字段；条目没有就地修改，ID 和字段一致即可认为没变。
func sameMemoryItems(a, b []memoryItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Caption != b[i].Caption || a[i].PlaceName != b[i].PlaceName ||
			a[i].SourceType != b[i].SourceType || !sameTime(a[i].TsStart, b[i].TsStart) {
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

// refreshMemories 在后台读取记忆库，并通过 c.Post 把结果送回主线程。
func (sh *Shell) refreshMemories() {
	if sh.Svc == nil {
		return
	}
	c := ui.Current()
	go func() {
		items, err := sh.Svc.ListMemories(context.Background())
		c.Post(func() {
			if err == nil {
				sh.MemoryItems.Set(items)
				sh.loadMemoryThumbs()
			}
		})
	}()
}

// loadMemoryThumbs 在后台读取并解码时间轴里的照片。
func (sh *Shell) loadMemoryThumbs() {
	for _, item := range sh.MemoryItems.Peek() {
		sh.loadThumb(item.OriginPath)
	}
}

// loadThumb 在后台读取并解码一张照片；解码结果通过 c.Post 回主线程缓存。
// 已在缓存、正在加载或没有路径时直接返回。
func (sh *Shell) loadThumb(path string) {
	if path == "" || sh.photoThumbs[path] != nil || sh.thumbLoading[path] {
		return
	}
	sh.thumbLoading[path] = true
	c := ui.Current()
	go func() {
		sh.thumbSem <- struct{}{}
		data, err := os.ReadFile(path)
		var bitmap *ui.Bitmap
		if err == nil {
			bitmap, err = ui.DecodeBitmap(data)
			if err != nil && sh.Svc != nil {
				ext := strings.ToLower(filepath.Ext(path))
				if ext == ".heic" || ext == ".heif" {
					converted, thumbErr := sh.Svc.PhotoThumb(context.Background(), path, 512)
					if thumbErr == nil {
						bitmap, err = ui.DecodeBitmap(converted)
					}
				}
			}
		}
		<-sh.thumbSem
		c.Post(func() {
			delete(sh.thumbLoading, path)
			if err == nil && bitmap != nil {
				sh.photoThumbs[path] = bitmap
				sh.ThumbVersion.Update(func(v int) int { return v + 1 })
			}
		})
	}()
}

// artifactKey 把生成物缩略图缓存限定在当前会话与当前版本内。
func artifactKey(convID string, a app.AgentArtifact) string {
	return convID + "\x00" + a.FileName + "\x00" + strconv.FormatInt(a.Version, 10)
}

// loadArtifact 在后台从 artifact.Service 读回图片并解码；缓存通过 c.Post 回主线程写入。
func (sh *Shell) loadArtifact(convID, name string, version int64) {
	if sh.Svc == nil || convID == "" || name == "" {
		return
	}
	key := convID + "\x00" + name + "\x00" + strconv.FormatInt(version, 10)
	if sh.artifactThumbs[key] != nil || sh.artifactLoading[key] {
		return
	}
	sh.artifactLoading[key] = true
	c := ui.Current()
	go func() {
		sh.thumbSem <- struct{}{}
		data, err := sh.Svc.LoadArtifact(context.Background(), convID, name, &version)
		var bitmap *ui.Bitmap
		if err == nil {
			bitmap, err = ui.DecodeBitmap(data.Data)
		}
		<-sh.thumbSem
		c.Post(func() {
			delete(sh.artifactLoading, key)
			if err == nil && bitmap != nil {
				sh.artifactThumbs[key] = bitmap
				sh.ArtifactVersion.Update(func(v int) int { return v + 1 })
			}
		})
	}()
}

// memoryThumb 返回已加载的真实缩略图；没有路径、还没加载完或读取失败时用色块占位。
func memoryThumb(sh *Shell, item memoryItem) *ui.Bitmap {
	if item.OriginPath != "" {
		if bitmap := sh.photoThumbs[item.OriginPath]; bitmap != nil {
			return bitmap
		}
	}
	return thumbs[int(item.ID)%len(thumbs)]
}

func memoryPage(sh *Shell) {
	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("记忆").Style(s.Grow(1), s.FontSize(20), s.FontWeight(s.Medium))
			ui.TextInput(sh.MemoryQuery).Placeholder("搜索记忆").Key("memory-search").Style(filterInputStyle)
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(10, 20, 0)), s.Gap(6)).Children(func() {
			for _, tab := range []struct{ ID, Label string }{{"timeline", "时间轴"}, {"map", "地图"}} {
				tab := tab
				ui.Button(tab.Label).Key("memory-tab-"+tab.ID).Style(s.Padding(s.Pad(5, 12)), s.Radius(999), s.FontSize(12), s.Background(func() s.Color {
					if sh.MemoryView.Get() == tab.ID {
						return navOn
					}
					return s.Transparent
				}), s.FontWeight(func() s.Weight {
					if sh.MemoryView.Get() == tab.ID {
						return s.Semibold
					}
					return s.Regular
				})).OnClick(func() { sh.MemoryView.Set(tab.ID) })
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(8, 20, 12)), s.Gap(8)).Children(func() {
			filter := func(label, key string, sig *ui.Signal[string], options func() []string) {
				ui.Text(label).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Align(s.Center))
				ui.Select(sig, options).Key("memory-filter-" + key).Label(label).Style(filterStyle)
			}
			filter("年份", "year", sh.MemoryYear, func() []string { return memoryOptions(sh, "year") })
			filter("地点", "place", sh.MemoryPlace, func() []string { return memoryOptions(sh, "place") })
			filter("人物", "person", sh.MemoryPerson, func() []string { return memoryOptions(sh, "person") })
			filter("类型", "type", sh.MemoryType, func() []string { return memoryOptions(sh, "type") })
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(s.Pad(0, 20, 20))).Children(func() {
			ui.Dynamic(func() {
				// 缩略图异步加载完成后只递增这个版本，由这里触发重画。
				sh.ThumbVersion.Get()
				if sh.MemoryView.Get() == "map" {
					ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(40, 0)), s.Align(s.Center)).Children(func() {
						ui.Text("地图视图尚未实现").Style(s.FontSize(16), s.TextColor(s.Palette.TextMuted))
					})
					return
				}
				timeline(sh)
			})
		})
	})
}

var (
	filterStyle      = s.Of(s.Padding(s.Pad(5, 10)), s.Radius(999), s.Background(navOn), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	filterInputStyle = s.Of(s.Width(240), s.Padding(s.Pad(6, 12)), s.Radius(999), s.Background(navOn),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	dayCardStyle = s.Of(s.Width(s.Fill), s.Padding(s.Pad(14, 16)), s.Radius(12), s.Gap(10),
		s.Background(navOn), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Margin(s.Pad(0, 0, 12)))
)

func timeline(sh *Shell) {
	groups := visibleGroups(sh)
	if len(groups) == 0 {
		ui.Column().Style(s.Width(s.Fill), s.MinHeight(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
			ui.Text("还没有符合条件的记忆").Style(s.FontSize(16), s.FontWeight(s.Medium))
			ui.Text("先在“导入”页添加照片，或者调整搜索和筛选条件。").Style(s.TextColor(s.Palette.TextMuted), s.FontSize(12))
		})
		return
	}
	for _, year := range groups {
		y := year
		ui.Text(y.Label).Style(s.FontSize(18), s.FontWeight(s.Semibold), s.Padding(s.Pad(4, 0, 8)))
		ui.For(y.Days, func(d memoryDayGroup) string { return d.Date.Format("2006-01-02") }, func(d memoryDayGroup) {
			dayCard(sh, d)
		})
	}
}

func dayCard(sh *Shell, d memoryDayGroup) {
	ui.Column().Style(dayCardStyle).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(dayLabel(d.Date)).Style(s.FontWeight(s.Semibold))
			if place := joinedPlaces(d.Items); place != "" {
				ui.Text(place).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			}
			if people := joinedPeople(d.Items); people != "" {
				ui.Text("● "+people).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
			}
			ui.Text(dayCount(d.Items)).Style(s.Grow(1), s.Align(s.End), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			for i, item := range d.Items {
				if i == 8 {
					rest := len(d.Items) - 8
					ui.Text("+"+strconv.Itoa(rest)).Key("memory-more").Style(s.Width(56), s.Height(56), s.Radius(6),
						s.Background(s.Palette.Border), s.Align(s.Center), s.FontSize(13), s.TextColor(s.Palette.TextMuted))
					break
				}
				ui.Image(memoryThumb(sh, item)).Fit(ui.Cover).Key("memory-thumb-"+strconv.FormatInt(item.ID, 10)).
					Style(s.Width(56), s.Height(56), s.Radius(6))
			}
		})
		if summary := d.Items[0].Caption; strings.TrimSpace(summary) != "" {
			ui.Text(truncate(summary, 60)).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		}
	})
}

func visibleGroups(sh *Shell) []memoryYearGroup {
	year, place, person, kind := sh.MemoryYear.Get(), sh.MemoryPlace.Get(), sh.MemoryPerson.Get(), sh.MemoryType.Get()
	query := strings.ToLower(strings.TrimSpace(sh.MemoryQuery.Get()))
	byYear := map[int]*memoryYearGroup{}
	var order []int
	for _, item := range sh.MemoryItems.Get() {
		if year != "全部" && (item.TsStart == nil || strconv.Itoa(item.TsStart.Year()) != year) {
			continue
		}
		if place != "全部" && item.PlaceName != place {
			continue
		}
		if person != "全部" && !contains(item.People, person) {
			continue
		}
		if kind != "全部" && sourceLabel(item.SourceType) != kind {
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
			g = &memoryYearGroup{Key: label, Label: label}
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
			g.Days = append(g.Days, memoryDayGroup{Date: day, Items: []memoryItem{item}})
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
	groups := make([]memoryYearGroup, 0, len(order))
	for _, y := range order {
		groups = append(groups, *byYear[y])
	}
	return groups
}

func memoryOptions(sh *Shell, kind string) []string {
	seen := map[string]bool{"全部": true}
	for _, item := range sh.MemoryItems.Peek() {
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
		case "type":
			seen[sourceLabel(item.SourceType)] = true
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

func sourceLabel(source string) string {
	switch source {
	case "photo":
		return "照片"
	case "video":
		return "视频"
	case "diary":
		return "日记"
	default:
		if source == "" {
			return "其他"
		}
		return source
	}
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func joinedPlaces(items []memoryItem) string {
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

func joinedPeople(items []memoryItem) string {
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
	return strings.Join(people, " ● ")
}

func dayCount(items []memoryItem) string {
	photos := 0
	for _, item := range items {
		if item.SourceType == "photo" {
			photos++
		}
	}
	if photos == len(items) {
		return fmt.Sprintf("共 %d 张", len(items))
	}
	return fmt.Sprintf("共 %d 条", len(items))
}

func dayLabel(day time.Time) string {
	if day.IsZero() {
		return "时间未知"
	}
	return fmt.Sprintf("%d 月 %d 日 · %s", int(day.Month()), day.Day(), weekdayCN[int(day.Weekday())])
}

func truncate(text string, limit int) string {
	runes := []rune(strings.TrimSpace(strings.ReplaceAll(text, "\n", " ")))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "……"
}
