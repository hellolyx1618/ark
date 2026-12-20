package media

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PeopleMatch 决定多选人物时照片需要满足哪一个条件。
type PeopleMatch int

const (
	// PeopleMatchAny 是照片里出现任意一位选中的人物。
	PeopleMatchAny PeopleMatch = iota
	// PeopleMatchAll 是照片里同时出现所有选中的人物（「同框」）。
	PeopleMatchAll
)

// FilterSet 是媒体库当前的全部结构化筛选条件。空字符串表示不限。
type FilterSet struct {
	Year        string
	Place       string
	People      []string
	PeopleMatch PeopleMatch

	// PhotoIDs 是点击地图某个地点簇的「查看」时带上的照片集合。普通的地点
	// 筛选只设 Place，不设这里；两者同时存在时按交集处理。
	PhotoIDs []int64
}

// Active 报告是否设置了至少一个结构化筛选条件。
func (f FilterSet) Active() bool {
	return f.Year != "" || f.Place != "" || len(f.People) > 0 || len(f.PhotoIDs) > 0
}

func sameFilterSet(a, b FilterSet) bool {
	return a.Year == b.Year && a.Place == b.Place && a.PeopleMatch == b.PeopleMatch &&
		slices.Equal(a.People, b.People) && slices.Equal(a.PhotoIDs, b.PhotoIDs)
}

// matches 报告一条记录是否满足全部筛选条件。条件之间是 AND。
func (f FilterSet) matches(item Item) bool {
	if f.Year != "" {
		if item.TsStart == nil || strconv.Itoa(item.TsStart.Local().Year()) != f.Year {
			return false
		}
	}
	if f.Place != "" && item.PlaceName != f.Place {
		return false
	}
	if len(f.PhotoIDs) > 0 && !slices.Contains(f.PhotoIDs, item.ID) {
		return false
	}
	if len(f.People) > 0 {
		if f.PeopleMatch == PeopleMatchAll {
			for _, name := range f.People {
				if !slices.Contains(item.People, name) {
					return false
				}
			}
		} else {
			found := false
			for _, name := range f.People {
				if slices.Contains(item.People, name) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	return true
}

// filterItems 按结构化条件和搜索词过滤记录。搜索词在这一批里仍是
// caption 包含匹配，真正的语义检索在后续批次接入。
func filterItems(items []Item, f FilterSet, query string) []Item {
	query = strings.ToLower(strings.TrimSpace(query))
	out := make([]Item, 0, len(items))
	for _, item := range items {
		if !f.matches(item) {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(item.Caption), query) {
			continue
		}
		out = append(out, item)
	}
	return out
}

type dayGroup struct {
	Date  time.Time
	Items []Item
}

type yearGroup struct {
	Key   string
	Label string
	Days  []dayGroup
}

// groupTimeline 把过滤结果按年 → 日分组：日期从新到旧，同一天内按拍摄时间
// 从早到晚；没有拍摄时间的记录归到「时间未知」放最后。
func groupTimeline(items []Item) []yearGroup {
	ordered := append([]Item(nil), items...)
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if a.TsStart == nil || b.TsStart == nil {
			if a.TsStart == nil && b.TsStart == nil {
				return a.ID < b.ID
			}
			return b.TsStart == nil // 有时间的排在时间未知前
		}
		al, bl := a.TsStart.Local(), b.TsStart.Local()
		ad, bd := al.Format("2006-01-02"), bl.Format("2006-01-02")
		if ad != bd {
			return ad > bd
		}
		if !al.Equal(bl) {
			return al.Before(bl)
		}
		return a.ID < b.ID
	})

	groups := make([]yearGroup, 0)
	for _, item := range ordered {
		label := "时间未知"
		key := ""
		day := time.Time{}
		if item.TsStart != nil {
			local := item.TsStart.Local()
			key = strconv.Itoa(local.Year())
			label = key + " 年"
			day = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
		}
		if len(groups) == 0 || groups[len(groups)-1].Key != key {
			groups = append(groups, yearGroup{Key: key, Label: label})
		}
		year := &groups[len(groups)-1]
		if len(year.Days) == 0 || !year.Days[len(year.Days)-1].Date.Equal(day) {
			year.Days = append(year.Days, dayGroup{Date: day})
		}
		last := &year.Days[len(year.Days)-1]
		last.Items = append(last.Items, item)
	}
	return groups
}

// facetOption 是筛选面板里的一个选项及它在全库中的照片数。
type facetOption struct {
	Value string
	Count int
}

func yearFacets(items []Item) []facetOption {
	counts := map[string]int{}
	for _, item := range items {
		if item.TsStart == nil {
			continue
		}
		counts[strconv.Itoa(item.TsStart.Local().Year())]++
	}
	values := make([]string, 0, len(counts))
	for value := range counts {
		values = append(values, value)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(values)))
	out := make([]facetOption, 0, len(values))
	for _, value := range values {
		out = append(out, facetOption{Value: value, Count: counts[value]})
	}
	return out
}

func placeFacets(items []Item) []facetOption {
	counts := map[string]int{}
	for _, item := range items {
		if item.PlaceName != "" {
			counts[item.PlaceName]++
		}
	}
	out := make([]facetOption, 0, len(counts))
	for value, count := range counts {
		out = append(out, facetOption{Value: value, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	return out
}

func peopleFacets(items []Item) []facetOption {
	counts := map[string]int{}
	for _, item := range items {
		seen := map[string]bool{}
		for _, name := range item.People {
			if seen[name] {
				continue
			}
			seen[name] = true
			counts[name]++
		}
	}
	out := make([]facetOption, 0, len(counts))
	for value, count := range counts {
		out = append(out, facetOption{Value: value, Count: count})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out
}

func uniquePlaces(items []Item) []string {
	seen := map[string]bool{}
	var places []string
	for _, item := range items {
		if item.PlaceName != "" && !seen[item.PlaceName] {
			seen[item.PlaceName] = true
			places = append(places, item.PlaceName)
		}
	}
	return places
}

func uniquePeople(items []Item) []string {
	seen := map[string]bool{}
	var people []string
	for _, item := range items {
		for _, name := range item.People {
			if !seen[name] {
				seen[name] = true
				people = append(people, name)
			}
		}
	}
	return people
}

// timeRangeText 返回一组照片的拍摄时间范围（本地时间，HH:MM）。
func timeRangeText(items []Item) string {
	first, last := "", ""
	for _, item := range items {
		if item.TsStart == nil {
			continue
		}
		value := item.TsStart.Local().Format("15:04")
		if first == "" || value < first {
			first = value
		}
		if last == "" || value > last {
			last = value
		}
	}
	if first == "" {
		return ""
	}
	if first == last {
		return first
	}
	return first + " – " + last
}
