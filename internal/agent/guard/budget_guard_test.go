package guard

import (
	"errors"
	"testing"
)

import (
	"google.golang.org/genai"
)

func TestTokenBudgetGuardAccumulatesAndStopsWhenExceeded(t *testing.T) {
	g := NewTokenBudgetGuard(100)
	if got := g.UsedTokens(); got != 0 {
		t.Fatalf("初始用量 = %d，期望 0", got)
	}
	if _, err := g.BeforeModel(nil, nil); err != nil {
		t.Fatalf("未超预算不应拦截模型调用：%v", err)
	}
	if _, err := g.BeforeTool(nil, nil, nil); err != nil {
		t.Fatalf("未超预算不应拦截工具调用：%v", err)
	}

	// 兼容不填 TotalTokenCount 的 OpenAI 兼容接口。
	g.AddUsage(&genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount:        40,
		CandidatesTokenCount:    10,
		ThoughtsTokenCount:      5,
		ToolUsePromptTokenCount: 5,
	})
	if got := g.UsedTokens(); got != 60 {
		t.Fatalf("用量 = %d，期望 60", got)
	}
	if _, err := g.BeforeModel(nil, nil); err != nil {
		t.Fatalf("未达上限不应拦截：%v", err)
	}

	g.AddUsage(&genai.GenerateContentResponseUsageMetadata{TotalTokenCount: 40})
	if got := g.UsedTokens(); got != 100 {
		t.Fatalf("用量 = %d，期望 100", got)
	}
	for _, check := range []struct {
		name string
		call func() error
	}{
		{"BeforeModel", func() error { _, err := g.BeforeModel(nil, nil); return err }},
		{"BeforeTool", func() error { _, err := g.BeforeTool(nil, nil, nil); return err }},
	} {
		if err := check.call(); !errors.Is(err, ErrTokenBudgetExceeded) {
			t.Errorf("%s 应返回 ErrTokenBudgetExceeded，实际：%v", check.name, err)
		}
	}
	// 触发后继续累加用量不会改写已锁定的停止原因。
	g.AddUsage(&genai.GenerateContentResponseUsageMetadata{TotalTokenCount: 50})
	if got := g.UsedTokens(); got != 150 {
		t.Fatalf("用量 = %d，期望 150", got)
	}
}

func TestTokenBudgetGuardSeedCoversPriorRun(t *testing.T) {
	g := NewTokenBudgetGuard(100)
	g.Seed(100)
	if got := g.UsedTokens(); got != 100 {
		t.Fatalf("播种后用量 = %d，期望 100", got)
	}
	if _, err := g.BeforeModel(nil, nil); !errors.Is(err, ErrTokenBudgetExceeded) {
		t.Fatalf("前置用量已达上限应直接拦截模型调用：%v", err)
	}
	if _, err := g.BeforeTool(nil, nil, nil); !errors.Is(err, ErrTokenBudgetExceeded) {
		t.Fatalf("前置用量已达上限应直接拦截工具执行：%v", err)
	}
}

func TestTokenBudgetGuardDisabled(t *testing.T) {
	for _, max := range []int{0, -1} {
		g := NewTokenBudgetGuard(max)
		g.AddUsage(&genai.GenerateContentResponseUsageMetadata{TotalTokenCount: 100_000})
		if _, err := g.BeforeModel(nil, nil); err != nil {
			t.Fatalf("预算关闭时不应拦截：%v", err)
		}
		if _, err := g.BeforeTool(nil, nil, nil); err != nil {
			t.Fatalf("预算关闭时不应拦截工具：%v", err)
		}
		if got := g.UsedTokens(); got != 0 {
			t.Fatalf("预算关闭时不应计数，实际 %d", got)
		}
	}
}

func TestCallKeyIgnoresMapOrderAndSeparatesToolNames(t *testing.T) {
	a := callKey("read_file", map[string]any{"path": "/tmp/a", "opts": map[string]any{"x": 1, "y": 2}})
	b := callKey("read_file", map[string]any{"opts": map[string]any{"y": 2, "x": 1}, "path": "/tmp/a"})
	if a != b {
		t.Fatal("相同工具和参数的调用指纹应一致（不受 map 键顺序影响）")
	}
	if c := callKey("read_file", map[string]any{"path": "/tmp/b", "opts": map[string]any{"x": 1, "y": 2}}); a == c {
		t.Fatal("参数不同的调用指纹应不同")
	}
	if d := callKey("write_file", map[string]any{"path": "/tmp/a", "opts": map[string]any{"x": 1, "y": 2}}); a == d {
		t.Fatal("工具名不同的调用指纹应不同")
	}
}
