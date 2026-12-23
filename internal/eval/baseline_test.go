package eval

import (
	"testing"
)

func TestCompareReports(t *testing.T) {
	previous := Report{Cases: []CaseResult{
		{ID: "a", Pass: true}, {ID: "b", Pass: false}, {ID: "c", Pass: true},
	}}
	current := Report{Cases: []CaseResult{
		{ID: "a", Pass: false}, {ID: "b", Pass: true}, {ID: "d", Pass: true},
	}}
	got := CompareReports(previous, current)
	if len(got.Regressions) != 1 || got.Regressions[0].ID != "a" {
		t.Fatalf("回归识别不正确：%+v", got.Regressions)
	}
	if len(got.Improvements) != 1 || got.Improvements[0].ID != "b" {
		t.Fatalf("改善识别不正确：%+v", got.Improvements)
	}
	if len(got.New) != 1 || got.New[0].ID != "d" {
		t.Fatalf("新增识别不正确：%+v", got.New)
	}
	if len(got.Removed) != 1 || got.Removed[0].ID != "c" {
		t.Fatalf("移除识别不正确：%+v", got.Removed)
	}
}
