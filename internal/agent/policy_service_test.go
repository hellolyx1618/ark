package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writePolicyFile(t *testing.T, path, content string) {
	t.Helper()
	tmp, err := os.CreateTemp(filepath.Dir(path), "policy-*.json")
	if err != nil {
		t.Fatal(err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		t.Fatal(err)
	}
	if err := tmp.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(name, path); err != nil {
		t.Fatal(err)
	}
}

func waitForPolicy(t *testing.T, svc *PolicyService, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if got := svc.Snapshot().MaxLLMCalls; got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("热重载后 MaxLLMCalls = %d，期望 %d", svc.Snapshot().MaxLLMCalls, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPolicyServiceCreatesDefaultAndReloads(t *testing.T) {
	defaults := defaultRunPolicy()
	path := filepath.Join(t.TempDir(), "policy.json")
	svc := NewPolicyService(path, defaults)
	if got := svc.Snapshot(); got != defaults {
		t.Fatalf("文件不存在时应使用默认值：%+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("文件不存在时应创建默认策略文件：%v", err)
	}
	if got, err := parseRunPolicy(data, defaults); err != nil || got != defaults {
		t.Fatalf("默认策略文件内容不正确：%+v / %v", got, err)
	}

	writePolicyFile(t, path, `{"max_llm_calls":5}`)
	if err := svc.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := svc.Snapshot(); got.MaxLLMCalls != 5 || got.WallClock != defaults.WallClock {
		t.Fatalf("重载结果不正确：%+v", got)
	}

	// 解析失败时保留旧策略，不把预算悄悄重置。
	writePolicyFile(t, path, `{"max_llm_calls":-1}`)
	if err := svc.Reload(); err == nil {
		t.Fatal("非法策略应返回错误")
	}
	if got := svc.Snapshot().MaxLLMCalls; got != 5 {
		t.Fatalf("解析失败后应保留旧策略，实际 MaxLLMCalls = %d", got)
	}
}

func TestPolicyServiceWatchHotReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	svc := NewPolicyService(path, defaultRunPolicy())
	if err := svc.Watch(); err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if err := svc.Watch(); err != nil {
		t.Fatalf("重复 Watch 应幂等：%v", err)
	}

	writePolicyFile(t, path, `{"max_llm_calls":7}`)
	waitForPolicy(t, svc, 7)

	// 写坏文件不应把已经生效的策略清掉。
	writePolicyFile(t, path, `{broken`)
	time.Sleep(150 * time.Millisecond)
	if got := svc.Snapshot().MaxLLMCalls; got != 7 {
		t.Fatalf("坏文件不应覆盖已生效策略，实际 MaxLLMCalls = %d", got)
	}
	writePolicyFile(t, path, `{"max_llm_calls":9}`)
	waitForPolicy(t, svc, 9)

	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("重复 Close 应幂等：%v", err)
	}
}

func TestPolicyServiceMigratesLegacyGroupedFile(t *testing.T) {
	defaults := defaultRunPolicy()
	path := filepath.Join(t.TempDir(), "policy.json")
	legacy := `{
		"run": {"wall_clock": "2m", "max_llm_calls": 5},
		"tool": {"max_calls": 10, "max_output_bytes": 4096}
	}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := NewPolicyService(path, defaults)
	got := svc.Snapshot()
	if got.WallClock != 2*time.Minute || got.MaxLLMCalls != 5 ||
		got.ToolBudget.MaxToolCalls != 10 || got.ToolBudget.MaxOutputBytes != 4096 ||
		got.CompactionThresholdRatio != defaults.CompactionThresholdRatio {
		t.Fatalf("旧分组格式迁移后策略不正确：%+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"run"`) || !strings.Contains(string(data), `"tool_max_calls": 10`) {
		t.Fatalf("旧格式应自动回写为平铺格式，实际内容：%s", data)
	}
	if _, err := parseRunPolicy(data, defaults); err != nil {
		t.Fatalf("迁移后的文件应能按平铺格式解析：%v", err)
	}
}
