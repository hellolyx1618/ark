package main

import (
	"testing"

	"github.com/hellolyx1618/ark/internal/eval"
)

func TestRepeatCases(t *testing.T) {
	cases := []eval.Case{{ID: "a"}, {ID: "b"}}
	if got := repeatCases(cases, 1); len(got) != 2 || got[0].ID != "a" {
		t.Fatalf("repeat=1 不应改 ID：%+v", got)
	}
	got := repeatCases(cases, 2)
	if len(got) != 4 || got[0].ID != "a#1" || got[1].ID != "a#2" || got[3].ID != "b#2" {
		t.Fatalf("repeat 展开不正确：%+v", got)
	}
	if got[0].BaseID != "a" || got[1].BaseID != "a" || got[3].BaseID != "b" {
		t.Fatalf("repeat 展开应记录原始用例 ID：%+v", got)
	}
}
