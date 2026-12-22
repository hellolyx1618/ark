package guard

import (
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
)

func TestOutputGuardsComposeInOrder(t *testing.T) {
	var calls []string
	first := func(_ adkagent.Context, _ adktool.Tool, _, result map[string]any) (map[string]any, bool) {
		calls = append(calls, "first")
		return map[string]any{"stage": "first", "n": result["n"]}, true
	}
	second := func(_ adkagent.Context, _ adktool.Tool, _, result map[string]any) (map[string]any, bool) {
		calls = append(calls, "second")
		if result["stage"] != "first" || result["n"] != 1 {
			t.Fatalf("第二个护栏应看到第一个护栏的结果：%#v", result)
		}
		return map[string]any{"stage": "second"}, true
	}

	got, err := ToolOutputGuards{nil, first, second}.AfterTool(
		nil, nil, map[string]any{}, map[string]any{"n": 1}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0] != "first" || calls[1] != "second" {
		t.Fatalf("护栏执行顺序不正确：%v", calls)
	}
	if got["stage"] != "second" {
		t.Fatalf("应返回最后一个替换结果：%#v", got)
	}
}

type outputTestTool string

func (t outputTestTool) Name() string      { return string(t) }
func (outputTestTool) Description() string { return "" }
func (outputTestTool) IsLongRunning() bool { return false }

func TestLimitToolOutputCountsCumulativeSerializedBytes(t *testing.T) {
	result := map[string]any{"content": strings.Repeat("x", 100)}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	check := NewToolOutputBudget(2 * len(raw))
	tool := outputTestTool("read_file")

	if out, changed := check.Guard(nil, tool, nil, result); changed || out != nil {
		t.Fatalf("预算内的结果不应被替换：%#v", out)
	}
	if out, changed := check.Guard(nil, tool, nil, result); changed || out != nil {
		t.Fatalf("累计刚好达到预算时不应被替换：%#v", out)
	}

	out, changed := check.Guard(nil, tool, nil, result)
	if !changed {
		t.Fatal("超出累计预算的结果应被替换")
	}
	if out["reason"] != "tool_output_budget_exceeded" || out["truncated"] != true {
		t.Fatalf("预算耗尽后的替换结果不正确：%#v", out)
	}
	if out["tool"] != "read_file" || out["original_bytes"] != len(raw) {
		t.Fatalf("预算耗尽后的元数据不正确：%#v", out)
	}
	if out["used_bytes"] != 2*len(raw) {
		t.Fatalf("used_bytes = %v，期望 %d", out["used_bytes"], 2*len(raw))
	}
	if hint, _ := out["hint"].(string); hint == "" {
		t.Fatal("预算耗尽后的结果应带 hint")
	}
}

func TestLimitToolOutputDisabledWhenMaxBytesZero(t *testing.T) {
	check := NewToolOutputBudget(0)
	if out, changed := check.Guard(nil, nil, nil, map[string]any{"x": 1}); changed || out != nil {
		t.Fatalf("maxBytes 为 0 时应直接放行：%#v", out)
	}
}

func TestLimitToolOutputIsSafeForConcurrentToolCalls(t *testing.T) {
	result := map[string]any{"content": "0123456789"}
	raw, _ := json.Marshal(result)
	check := NewToolOutputBudget(10 * len(raw))
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, changed := check.Guard(nil, nil, nil, result); !changed {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if allowed.Load() != 10 {
		t.Fatalf("并发调用时恰好应有 10 个结果通过预算，实际 %d", allowed.Load())
	}
}

func TestOutputGuardsLeaveResultUnchangedWhenNoGuardChanges(t *testing.T) {
	gs := ToolOutputGuards{
		func(adkagent.Context, adktool.Tool, map[string]any, map[string]any) (map[string]any, bool) {
			return nil, false
		},
	}
	got, err := gs.AfterTool(nil, nil, map[string]any{}, map[string]any{"ok": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("没有护栏修改结果时应返回 nil：%#v", got)
	}
}
