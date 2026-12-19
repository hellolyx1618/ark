package media

import (
	"slices"
	"testing"
)

func TestVisibleItemsSearchScope(t *testing.T) {
	m := NewModel(nil, nil)
	m.Items.Set([]Item{
		{ID: 1, Caption: "和妈妈的海边合影", People: []string{"妈妈"}},
		{ID: 2, Caption: "一个人的湖边", People: []string{"爸爸"}},
		{ID: 3, Caption: "和妈妈的湖边", People: []string{"妈妈"}},
	})
	m.Query.Set("海边")

	// 查询词的搜索结果还没回来时，不能把尚未匹配的照片当结果。
	m.Search.Set(SearchState{Query: "海边", Status: SearchLoading})
	if got := m.visibleItems(); len(got) != 0 {
		t.Fatalf("加载中不应有结果：%+v", got)
	}
	m.Search.Set(SearchState{Query: "海边", Status: SearchReady, IDs: []int64{3, 1, 2, 999}})
	if got := ids(m.visibleItems()); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Fatalf("语义命中应只保留库里存在的 ID，得到 %v", got)
	}
	m.Filters.Set(FilterSet{People: []string{"妈妈"}})
	if got := ids(m.visibleItems()); !slices.Equal(got, []int64{1, 3}) {
		t.Fatalf("人物筛选应在语义命中上再取交集，得到 %v", got)
	}

	// 旧查询词的结果不能拿来显示新查询词。
	m.Search.Set(SearchState{Query: "旧词", Status: SearchReady, IDs: []int64{1, 3}})
	if got := m.visibleItems(); len(got) != 0 {
		t.Fatalf("过期的搜索状态不应显示，得到 %+v", got)
	}

	// 清空查询词后回到正常筛选，不使用残留的搜索 ID。
	m.Query.Set("")
	m.Search.Set(SearchState{})
	m.Filters.Set(FilterSet{})
	if got := ids(m.visibleItems()); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Fatalf("空查询应显示全部，得到 %v", got)
	}
}

func TestFallbackSearchIDs(t *testing.T) {
	items := []Item{
		{ID: 1, Caption: "海边的合影"},
		{ID: 2, Caption: "湖边的散步", Tags: []string{"秋天"}},
		{ID: 3, Caption: "街景", PlaceName: "青岛"},
		{ID: 4, Caption: "一张票据", OCRText: "发票号码"},
		{ID: 5, Caption: "合影", People: []string{"妈妈"}},
	}
	check := func(query string, want []int64) {
		t.Helper()
		if got := fallbackSearchIDs(items, query); !slices.Equal(got, want) {
			t.Errorf("fallback %q = %v，想要 %v", query, got, want)
		}
	}
	check("海边", []int64{1})
	check("秋天", []int64{2})
	check("青岛", []int64{3})
	check("发票", []int64{4})
	check("妈妈", []int64{5})
	check("不存在", nil)
	if got := fallbackSearchIDs(items, " "); got != nil {
		t.Errorf("空查询的降级结果应为空：%v", got)
	}
}

func ids(items []Item) []int64 {
	out := make([]int64, len(items))
	for i, item := range items {
		out[i] = item.ID
	}
	return out
}
