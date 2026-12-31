package utils

import (
	"testing"
)

import (
	"github.com/google/uuid"
)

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

func TestNewUUIDv7(t *testing.T) {
	first, err := NewUUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewUUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("两次生成不应相同：%q", first)
	}
	parsed, err := uuid.Parse(first)
	if err != nil || parsed.Version() != 7 {
		t.Fatalf("生成的 ID 应为 UUIDv7：%q, %v", first, err)
	}
}

// TestUUIDv7ProviderGeneratesOrderedIDs 锁定 provider 的关键性质：
// 生成的 ID 是 UUIDv7，且字典序严格递增——库内 ORDER BY timestamp, id 在时间戳
// 并列时靠它保住同一轮事件的先后顺序。
func TestUUIDv7ProviderGeneratesOrderedIDs(t *testing.T) {
	provider := UUIDv7Provider()
	const n = 500
	prev := ""
	for i := 0; i < n; i++ {
		id := provider()
		parsed, err := uuid.Parse(id)
		if err != nil || parsed.Version() != 7 {
			t.Fatalf("provider 应生成 UUIDv7：%q, %v", id, err)
		}
		if prev != "" && id <= prev {
			t.Fatalf("provider 的 ID 字典序应严格递增：%q 之后是 %q", prev, id)
		}
		prev = id
	}
}
