package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseRunPolicy(t *testing.T) {
	defaults := defaultRunPolicy()
	data := []byte(`{
		"run": {
			"wall_clock": "2m30s",
			"max_llm_calls": 12
		},
		"tool": {
			"max_calls": 20,
			"max_same_call": 2,
			"max_error_streak": 4,
			"max_output_bytes": 65536
		}
	}`)
	got, err := parseRunPolicy(data, defaults)
	if err != nil {
		t.Fatal(err)
	}
	if got.WallClock != 2*time.Minute+30*time.Second || got.MaxLLMCalls != 12 ||
		got.ToolBudget.MaxToolCalls != 20 || got.ToolBudget.MaxSameToolCall != 2 ||
		got.ToolBudget.MaxToolErrorStreak != 4 || got.MaxToolOutputBytes != 65536 {
		t.Fatalf("解析结果不正确：%+v", got)
	}
}

func TestParseRunPolicyZeroDisablesLimit(t *testing.T) {
	defaults := defaultRunPolicy()
	got, err := parseRunPolicy([]byte(`{"run":{"max_llm_calls":0},"tool":{"max_calls":0,"max_output_bytes":0}}`), defaults)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxLLMCalls != 0 || got.ToolBudget.MaxToolCalls != 0 || got.MaxToolOutputBytes != 0 {
		t.Fatalf("显式配置的 0 应覆盖默认值：%+v", got)
	}
	if got.ToolBudget.MaxSameToolCall != defaults.ToolBudget.MaxSameToolCall {
		t.Fatal("未配置的字段应保持默认值")
	}
}

func TestParseRunPolicyRejectsInvalidValues(t *testing.T) {
	for _, data := range []string{
		`{"run":{"wall_clock":"bad"}}`,
		`{"run":{"wall_clock":"-1s"}}`,
		`{"tool":{"max_calls":-1}}`,
		`{"tool":{"max_output_bytes":-1}}`,
		`{"unknown_field":1}`,
		`{"run":{"max_llm_calls":1}}{"run":{"max_llm_calls":2}}`,
	} {
		if _, err := parseRunPolicy([]byte(data), defaultRunPolicy()); err == nil {
			t.Errorf("非法配置应返回错误：%s", data)
		}
	}
}

func TestLoadRunPolicyFallsBackToDefaults(t *testing.T) {
	defaults := defaultRunPolicy()
	path := filepath.Join(t.TempDir(), "policy.json")
	if got := loadRunPolicy(path, defaults); got != defaults {
		t.Fatalf("文件不存在时应使用默认值：%+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("文件不存在时应创建默认策略文件：%v", err)
	}
	if got, err := parseRunPolicy(data, defaults); err != nil || got != defaults {
		t.Fatalf("默认策略文件内容不正确：%+v / %v", got, err)
	}
	if err := os.WriteFile(path, []byte(`{"run":{"max_llm_calls":5}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadRunPolicy(path, defaults); got.MaxLLMCalls != 5 {
		t.Fatalf("文件中的值没有生效：%+v", got)
	}
}
