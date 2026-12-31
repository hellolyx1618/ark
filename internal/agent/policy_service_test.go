package agent

import (
	"os"
	"path/filepath"
	"reflect"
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
	if got := svc.Snapshot(); !reflect.DeepEqual(got, defaults) {
		t.Fatalf("文件不存在时应使用默认值：%+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("文件不存在时应创建默认策略文件：%v", err)
	}
	if got, err := parseRunPolicy(data, defaults); err != nil || !reflect.DeepEqual(got, defaults) {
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

func TestRunPolicyResolveTimeout(t *testing.T) {
	policy := RunPolicy{
		ToolTimeout: 30 * time.Second,
		ToolTimeouts: map[string]time.Duration{
			"read_file":   5 * time.Second,
			"run_command": 0,
		},
	}
	cases := []struct {
		name        string
		codeDefault time.Duration
		want        time.Duration
	}{
		{"read_file", time.Minute, 5 * time.Second}, // 按名覆盖优先
		{"run_command", time.Minute, 0},             // 按名覆盖 0 = 不限时
		{"unknown", time.Minute, 30 * time.Second},  // 未列出 → tool_timeout
	}
	for _, tc := range cases {
		if got := policy.ResolveTimeout(tc.name, tc.codeDefault); got != tc.want {
			t.Errorf("ResolveTimeout(%q) = %v，期望 %v", tc.name, got, tc.want)
		}
	}
	// 未设 tool_timeout 且未命中按名覆盖 → 回退代码默认。
	empty := RunPolicy{}
	if got := empty.ResolveTimeout("read_file", 7*time.Second); got != 7*time.Second {
		t.Errorf("无策略时应回退代码默认，实际 %v", got)
	}
}

func TestParseRunPolicyToolTimeouts(t *testing.T) {
	defaults := defaultRunPolicy()
	policy, err := parseRunPolicy([]byte(`{"tool_timeout":"45s","tool_timeouts":{"read_file":"5s","grep":"0s"}}`), defaults)
	if err != nil {
		t.Fatal(err)
	}
	if policy.ToolTimeout != 45*time.Second {
		t.Fatalf("tool_timeout = %v，期望 45s", policy.ToolTimeout)
	}
	if policy.ToolTimeouts["read_file"] != 5*time.Second || policy.ToolTimeouts["grep"] != 0 {
		t.Fatalf("tool_timeouts = %+v", policy.ToolTimeouts)
	}
	if _, ok := policy.ToolTimeouts["memory"]; ok {
		t.Fatal("文件给出 tool_timeouts 时应以其为准，不混入默认表的其它项")
	}
	for _, bad := range []string{
		`{"tool_timeout":"abc"}`,
		`{"tool_timeout":"-1s"}`,
		`{"tool_timeouts":{"read_file":"bad"}}`,
		`{"tool_timeouts":{"":"5s"}}`,
	} {
		if _, err := parseRunPolicy([]byte(bad), defaults); err == nil {
			t.Errorf("非法配置应报错：%s", bad)
		}
	}
}
