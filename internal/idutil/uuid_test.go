package idutil

import (
	"testing"

	"github.com/google/uuid"
)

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
