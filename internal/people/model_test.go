package people

import (
	"testing"
	"time"
)

func TestIsPlaceholderName(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"人物 A", true},
		{"人物 Z", true},
		{"人物 1", true},
		{"人物 23", true},
		{"人物 a", false},
		{"人物 AB", false},
		{"人物 ", false},
		{"妈妈", false},
		{"", false},
	} {
		if got := IsPlaceholderName(tc.name); got != tc.want {
			t.Errorf("IsPlaceholderName(%q) = %v，期望 %v", tc.name, got, tc.want)
		}
	}
}

func ptrDay(d int) *time.Time {
	t := time.Date(2026, 11, d, 8, 0, 0, 0, time.UTC)
	return &t
}

func TestVisibleRespectsTabsSearchAndSort(t *testing.T) {
	m := NewModel(nil, nil, nil)
	m.Items.Set([]Item{
		{ID: 1, Name: "小林", Count: 9, LastPhotoAt: ptrDay(20)},
		{ID: 2, Name: "人物 A", Count: 3, LastPhotoAt: ptrDay(10)},
		{ID: 3, Name: "人物 B", Count: 2, LastPhotoAt: ptrDay(15)},
		{ID: 4, Name: "妈妈", Count: 23, LastPhotoAt: ptrDay(1)},
	})
	m.Ignored.Set([]Item{{ID: 5, Name: "人物 G", Count: 1, Ignored: true}})
	m.MeID.Set(1)

	ids := func(items []Item) []int64 {
		out := make([]int64, len(items))
		for i, p := range items {
			out[i] = p.ID
		}
		return out
	}

	if got := ids(m.visible()); !equalIDs(got, []int64{1, 3, 2, 4}) {
		t.Fatalf("全部 / 最近出现：%v", got)
	}
	m.Tab.Set(TabPending)
	if got := ids(m.visible()); !equalIDs(got, []int64{3, 2}) {
		t.Fatalf("待命名：%v", got)
	}
	m.Query.Set("人物 B")
	if got := ids(m.visible()); !equalIDs(got, []int64{3}) {
		t.Fatalf("待命名 + 搜索：%v", got)
	}
	m.Query.Set("")
	m.Tab.Set(TabMe)
	if got := ids(m.visible()); !equalIDs(got, []int64{1}) {
		t.Fatalf("我：%v", got)
	}
	m.Tab.Set(TabIgnored)
	if got := ids(m.visible()); !equalIDs(got, []int64{5}) {
		t.Fatalf("已忽略：%v", got)
	}
	m.Tab.Set(TabAll)
	m.Sort.Set(SortCount)
	if got := ids(m.visible()); !equalIDs(got, []int64{1, 4, 2, 3}) {
		t.Fatalf("全部 / 照片数最多：%v", got)
	}
}

func equalIDs(a, b []int64) bool {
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
