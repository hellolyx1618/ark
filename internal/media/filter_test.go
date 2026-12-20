package media

import (
	"testing"
	"time"
)

func localTime(year int, month time.Month, day, hour, minute int) *time.Time {
	t := time.Date(year, month, day, hour, minute, 0, 0, time.Local)
	return &t
}

func TestFilterSetMatches(t *testing.T) {
	items := []Item{
		{ID: 1, PlaceName: "青岛", People: []string{"妈妈"}, TsStart: localTime(2023, 7, 14, 10, 30)},
		{ID: 2, PlaceName: "青岛", People: []string{"妈妈", "爸爸"}, TsStart: localTime(2023, 7, 14, 11, 30)},
		{ID: 3, PlaceName: "杭州", People: []string{"爸爸"}, TsStart: localTime(2022, 7, 14, 10, 30)},
		{ID: 4, PlaceName: "", People: nil, TsStart: nil},
	}
	ids := func(list []Item) []int64 {
		out := make([]int64, len(list))
		for i, item := range list {
			out[i] = item.ID
		}
		return out
	}
	cases := []struct {
		name string
		f    FilterSet
		want []int64
	}{
		{"空筛选", FilterSet{}, []int64{1, 2, 3, 4}},
		{"年份", FilterSet{Year: "2023"}, []int64{1, 2}},
		{"地点", FilterSet{Place: "青岛"}, []int64{1, 2}},
		{"单人", FilterSet{People: []string{"妈妈"}}, []int64{1, 2}},
		{"多选任一人", FilterSet{People: []string{"妈妈", "爸爸"}}, []int64{1, 2, 3}},
		{"多选同框", FilterSet{People: []string{"妈妈", "爸爸"}, PeopleMatch: PeopleMatchAll}, []int64{2}},
		{"多条件 AND", FilterSet{Year: "2023", Place: "青岛", People: []string{"爸爸"}}, []int64{2}},
		{"没有匹配", FilterSet{Year: "2023", Place: "杭州"}, []int64{}},
		{"地点簇照片", FilterSet{PhotoIDs: []int64{2, 4}}, []int64{2, 4}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ids(filterItems(items, tc.f, ""))
			if len(got) != len(tc.want) {
				t.Fatalf("结果 = %v，想要 %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("结果 = %v，想要 %v", got, tc.want)
				}
			}
		})
	}
}

func TestFilterItemsByCaption(t *testing.T) {
	items := []Item{
		{ID: 1, Caption: "海边日落，两个人并肩坐在礁石上"},
		{ID: 2, Caption: "山顶的云海"},
	}
	got := filterItems(items, FilterSet{}, "  日落 ")
	if len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("按描述过滤得到 %+v", got)
	}
	if got := filterItems(items, FilterSet{}, "不存在"); len(got) != 0 {
		t.Fatalf("不相干的搜索词应该没有结果，得到 %+v", got)
	}
}

func TestGroupTimelineOrder(t *testing.T) {
	items := []Item{
		{ID: 1, TsStart: localTime(2023, 7, 14, 11, 30)},
		{ID: 2, TsStart: localTime(2023, 7, 14, 9, 10)},
		{ID: 3, TsStart: localTime(2024, 1, 2, 8, 0)},
		{ID: 4, TsStart: nil},
		{ID: 5, TsStart: localTime(2023, 7, 13, 23, 59)},
	}
	groups := groupTimeline(items)
	if len(groups) != 3 {
		t.Fatalf("年分组数量 = %d，想要 3", len(groups))
	}
	if groups[0].Label != "2024 年" || groups[1].Label != "2023 年" || groups[2].Label != "时间未知" {
		t.Fatalf("年分组顺序 = %q, %q, %q", groups[0].Label, groups[1].Label, groups[2].Label)
	}
	if len(groups[1].Days) != 2 {
		t.Fatalf("2023 年应有 2 天，得到 %d", len(groups[1].Days))
	}
	if got := groups[1].Days[0].Date.Format("2006-01-02"); got != "2023-07-14" {
		t.Fatalf("第一天 = %s", got)
	}
	// 同一天内从早到晚。
	day := groups[1].Days[0]
	if len(day.Items) != 2 || day.Items[0].ID != 2 || day.Items[1].ID != 1 {
		t.Fatalf("同日顺序 = %+v", day.Items)
	}
	if got := groups[1].Days[1].Date.Format("2006-01-02"); got != "2023-07-13" {
		t.Fatalf("第二天 = %s", got)
	}
}

func TestFacets(t *testing.T) {
	items := []Item{
		{ID: 1, PlaceName: "青岛", People: []string{"妈妈", "妈妈"}, TsStart: localTime(2023, 7, 14, 1, 0)},
		{ID: 2, PlaceName: "青岛", People: []string{"妈妈", "爸爸"}, TsStart: localTime(2023, 7, 15, 1, 0)},
		{ID: 3, PlaceName: "杭州", People: []string{"爸爸"}, TsStart: localTime(2022, 1, 1, 1, 0)},
		{ID: 4, PlaceName: "", People: nil, TsStart: nil},
	}
	years := yearFacets(items)
	if len(years) != 2 || years[0].Value != "2023" || years[0].Count != 2 || years[1].Value != "2022" {
		t.Fatalf("年份计数 = %+v", years)
	}
	places := placeFacets(items)
	if len(places) != 2 || places[0].Value != "青岛" || places[0].Count != 2 {
		t.Fatalf("地点计数 = %+v", places)
	}
	people := peopleFacets(items)
	if len(people) != 2 || people[0].Value != "妈妈" || people[0].Count != 2 || people[1].Count != 2 {
		t.Fatalf("人物计数 = %+v", people)
	}
}

func TestDayHelpers(t *testing.T) {
	items := []Item{
		{ID: 1, TsStart: localTime(2023, 7, 14, 11, 25)},
		{ID: 2, TsStart: localTime(2023, 7, 14, 9, 40)},
		{ID: 3, TsStart: nil},
	}
	if got := timeRangeText(items); got != "09:40 – 11:25" {
		t.Fatalf("时间范围 = %q", got)
	}
	if got := timeRangeText(items[1:2]); got != "09:40" {
		t.Fatalf("单张照片时间 = %q", got)
	}
	if got := timeRangeText(items[2:]); got != "" {
		t.Fatalf("无时间应为空，得到 %q", got)
	}
	if got := uniquePeople(items); len(got) != 0 {
		t.Fatalf("没有人物时得到 %v", got)
	}
}
