package guard

import (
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
