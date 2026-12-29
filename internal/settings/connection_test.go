package settings

import (
	"strings"
	"testing"
	"time"
)

func TestMaskSecret(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"short", "•••••"},
		{"sk-1234567890abcd", "sk-…abcd"},
		{"  sk-1234567890abcd  ", "sk-…abcd"},
		{"12345678901", "•••••••••••"},
	}
	for _, tc := range cases {
		if got := maskSecret(tc.in); got != tc.want {
			t.Errorf("maskSecret(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestConnectionKeyIgnoresOuterWhitespace(t *testing.T) {
	a := connectionKey("deepseek", "deepseek-flash", "https://api.deepseek.com", "sk-one")
	b := connectionKey(" deepseek ", "deepseek-flash ", "https://api.deepseek.com", " sk-one ")
	if a != b {
		t.Error("首尾空白不应改变配置指纹")
	}
	c := connectionKey("deepseek", "deepseek-flash", "https://api.deepseek.com", "sk-two")
	if a == c {
		t.Error("API Key 不同时配置指纹应不同")
	}
}

func TestDescribeConnectionStates(t *testing.T) {
	const key = "draft-key"
	success := ConnectionCheck{Phase: CheckOK, ConfigKey: key, Latency: 120 * time.Millisecond}

	saved := describeConnection(key, key, success, true)
	if saved.Badge != "当前生效 · 已连接" {
		t.Errorf("已保存且测试通过时徽标 = %q", saved.Badge)
	}
	if !strings.Contains(saved.Detail, "120 ms") || saved.Saved != true || !saved.Fresh {
		t.Errorf("已连接状态 = %+v", saved)
	}

	unsaved := describeConnection(key, "other-key", success, true)
	if unsaved.Badge != "测试通过 · 未保存" || unsaved.Saved {
		t.Errorf("未保存的测试通过状态 = %+v", unsaved)
	}
	if !strings.Contains(unsaved.Detail, "保存后生效") {
		t.Errorf("未保存提示 = %q", unsaved.Detail)
	}

	checking := describeConnection(key, key, ConnectionCheck{Phase: CheckChecking, ConfigKey: key}, true)
	if checking.Badge != "测试中…" || !checking.Fresh || checking.Phase != CheckChecking {
		t.Errorf("测试中状态 = %+v", checking)
	}

	failed := describeConnection(key, key, ConnectionCheck{Phase: CheckFailed, ConfigKey: key, Message: "API Key 无效"}, true)
	if failed.Badge != "连接失败" || failed.Detail != "API Key 无效" || failed.Phase != CheckFailed {
		t.Errorf("失败状态 = %+v", failed)
	}

	stale := describeConnection(key, key, ConnectionCheck{Phase: CheckOK, ConfigKey: "old-key", Latency: 5 * time.Millisecond}, true)
	if stale.Badge != "未验证" || stale.Fresh {
		t.Errorf("草稿改动后的旧结果应回到未验证：%+v", stale)
	}

	idle := describeConnection(key, key, ConnectionCheck{}, true)
	if idle.Badge != "未验证" || idle.Phase != CheckIdle {
		t.Errorf("初始状态 = %+v", idle)
	}

	inactive := describeConnection(key, key, success, false)
	if inactive.Badge != "测试通过 · 未设为当前" {
		t.Errorf("已保存但未生效的测试通过状态 = %q", inactive.Badge)
	}
	if !strings.Contains(inactive.Detail, "保存并使用") {
		t.Errorf("未生效提示 = %q", inactive.Detail)
	}
}

func TestParseContextWindow(t *testing.T) {
	cases := []struct {
		in      string
		want    int
		wantErr bool
	}{
		{"", 0, false},
		{"   ", 0, false},
		{"128000", 128000, false},
		{"128,000", 128000, false},
		{"128 000", 128000, false},
		{"999", 0, true},
		{"abc", 0, true},
		{"10000001", 0, true},
		{"-1000", 0, true},
	}
	for _, tc := range cases {
		got, err := parseContextWindow(tc.in)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("parseContextWindow(%q) = %d, %v，期望 %d, err=%v", tc.in, got, err, tc.want, tc.wantErr)
		}
	}
	if got := contextWindowDraftText(" 128,000 "); got != "128000" {
		t.Errorf("contextWindowDraftText() = %q，期望 128000", got)
	}
	if got := contextWindowDraftText("oops"); got != "oops" {
		t.Errorf("非法窗口应保留原文以便显示未保存，实际 %q", got)
	}
}

func TestSaveStatusText(t *testing.T) {
	cases := []struct {
		name   string
		saving bool
		status string
		dirty  bool
		want   string
	}{
		{"saving wins", true, "已保存到本机设置", true, "正在保存…"},
		{"save failure shows", false, "保存失败：磁盘已满", true, "保存失败：磁盘已满"},
		{"not connected shows", false, "未接入服务，设置未保存", false, "未接入服务，设置未保存"},
		{"dirty overrides saved text", false, "已保存到本机设置", true, "有未保存的更改"},
		{"saved text without changes", false, "已保存到本机设置", false, "已保存到本机设置"},
		{"empty initial", false, "", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := saveStatusText(tc.saving, tc.status, tc.dirty); got != tc.want {
				t.Errorf("saveStatusText() = %q, want %q", got, tc.want)
			}
		})
	}
}
