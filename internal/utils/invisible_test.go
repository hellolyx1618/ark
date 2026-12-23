package utils

import "testing"

func TestCleanInvisibleText(t *testing.T) {
	items := "a\u200Bb\u200Dc\u200Ed\u061Ce\u202Af\u2066g\u2069h\uFEFFi\u00ADj\u2060k"
	if got, want := CleanInvisibleText(items), "abcdefghijk"; got != want {
		t.Fatalf("不可见字符应被清除：got %q, want %q", got, want)
	}
	if got := CleanInvisibleText("a\x00\x1bb"); got != "ab" {
		t.Fatalf("C0 控制字符应被清除：%q", got)
	}
	if got := CleanInvisibleText("a\r\nb\rc\u2028d\u2029e\t"); got != "a\nb\nc\nd\ne\t" {
		t.Fatalf("换行应统一，制表符保留：%q", got)
	}
	for _, s := range []string{"普通中文和 English", "❤️", "e\u0301", "第一行\n\t缩进"} {
		if got := CleanInvisibleText(s); got != s {
			t.Errorf("正常文本不应改变：got %q, want %q", got, s)
		}
	}
}
