package settings

import (
	"context"
	"strings"
	"testing"
	"time"
)

import (
	"github.com/egoist/mygo/ui"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
)

func TestNewModelLoadsMultipleConnections(t *testing.T) {
	ctx := context.Background()
	svc := newSettingsServiceForTest(t)
	list := []llm.Connection{
		{
			ID: "a", Name: "DeepSeek", Provider: llm.DeepSeek,
			Model: "deepseek-flash", BaseURL: "https://api.deepseek.com", APIKey: "sk-a",
		},
		{
			ID: "b", Name: "方舟", Provider: llm.OpenAI,
			Model: "deepseek-v4-1-flash", BaseURL: "https://ark.example/api/v3", APIKey: "sk-b",
		},
	}
	for _, conn := range list {
		if err := llm.SaveConnection(ctx, svc, conn); err != nil {
			t.Fatal(err)
		}
	}
	if err := llm.SetActiveConnection(ctx, svc, "b"); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Deps{Settings: svc, Sidecar: ui.NewSignal(false)})
	if got := len(m.Connections.Peek()); got != 2 {
		t.Fatalf("连接数 = %d，期望 2", got)
	}
	if m.EditingConnection.Peek() != "" || m.ActiveConnection.Peek() != "b" {
		t.Errorf("初始应显示连接列表（无编辑区），当前连接 = %q，编辑区 = %q",
			m.ActiveConnection.Peek(), m.EditingConnection.Peek())
	}
	if m.Name.Peek() != "方舟" || m.Provider.Peek() != "openai" ||
		m.Model.Peek() != "deepseek-v4-1-flash" || m.BaseURL.Peek() != "https://ark.example/api/v3" ||
		m.APIKey.Peek() != "sk-b" {
		t.Errorf("载入的表单 = %q / %q / %q / %q / %q",
			m.Name.Peek(), m.Provider.Peek(), m.Model.Peek(), m.BaseURL.Peek(), m.APIKey.Peek())
	}
	if m.ActiveProvider.Peek() != "openai" || m.ActiveModel.Peek() != "deepseek-v4-1-flash" {
		t.Errorf("生效连接 = %q / %q", m.ActiveProvider.Peek(), m.ActiveModel.Peek())
	}
	if m.conversationDraftKey() != m.ConvSaved.Get() {
		t.Error("刚载入的连接不应被标成有未保存的更改")
	}

	// 编辑另一条连接只载入编辑区，不改变当前生效的配置。
	m.editConnection("a")
	if m.EditingConnection.Peek() != "a" {
		t.Errorf("编辑连接 = %q，期望 a", m.EditingConnection.Peek())
	}
	if m.Provider.Peek() != "deepseek" || m.Model.Peek() != "deepseek-flash" || m.APIKey.Peek() != "sk-a" {
		t.Errorf("选择连接后表单 = %q / %q / %q", m.Provider.Peek(), m.Model.Peek(), m.APIKey.Peek())
	}
	if m.ActiveConnection.Peek() != "b" || m.ActiveProvider.Peek() != "openai" {
		t.Error("只选择连接不应改变当前生效配置")
	}
	if m.conversationDraftKey() != m.ConvSaved.Get() {
		t.Error("载入已保存连接后不应有未保存的更改")
	}

	// 连接行展示名称与供应商、模型、接口域名。
	if got := m.connectionName(list[1]); got != "方舟" {
		t.Errorf("连接名称 = %q", got)
	}
	if got := m.connectionSummary(list[1]); got != "OpenAI · deepseek-v4-1-flash · ark.example" {
		t.Errorf("连接摘要 = %q", got)
	}
}

func TestNewModelLoadsSingleConnectionWithoutActiveID(t *testing.T) {
	ctx := context.Background()
	svc := newSettingsServiceForTest(t)
	if err := llm.SaveConnection(ctx, svc, llm.Connection{
		ID: llm.DefaultConnectionID, Provider: llm.OpenAI,
		Model: "gpt-test", BaseURL: "https://api.openai.com/v1", APIKey: "sk-old",
	}); err != nil {
		t.Fatal(err)
	}
	m := NewModel(Deps{Settings: svc, Sidecar: ui.NewSignal(false)})
	if got := len(m.Connections.Peek()); got != 1 {
		t.Fatalf("已保存的连接应被载入，实际 %d 条", got)
	}
	conn := m.Connections.Peek()[0]
	if conn.ID != llm.DefaultConnectionID || conn.Provider != llm.OpenAI || conn.Model != "gpt-test" || conn.APIKey != "sk-old" {
		t.Errorf("载入的连接 = %+v", conn)
	}
	if m.ActiveConnection.Peek() != llm.DefaultConnectionID {
		t.Errorf("当前连接 = %q", m.ActiveConnection.Peek())
	}
}

func TestStartNewConnectionUsesPresetAndIsUnsaved(t *testing.T) {
	svc := newSettingsServiceForTest(t)
	m := NewModel(Deps{Settings: svc, Sidecar: ui.NewSignal(false)})
	m.startNewConnection()
	if m.EditingConnection.Peek() != newConnectionID {
		t.Errorf("新建草稿的编辑 ID = %q", m.EditingConnection.Peek())
	}
	if m.Provider.Peek() != string(llm.DeepSeek) || m.Model.Peek() != "deepseek-flash" ||
		m.BaseURL.Peek() != "https://api.deepseek.com" || m.APIKey.Peek() != "" || m.Name.Peek() != "" {
		t.Errorf("新建草稿应填入默认供应商的预设：%q / %q / %q / %q / %q",
			m.Name.Peek(), m.Provider.Peek(), m.Model.Peek(), m.BaseURL.Peek(), m.APIKey.Peek())
	}
	if m.conversationDraftKey() == m.ConvSaved.Get() {
		t.Error("新建草稿没有已保存版本，应提示未保存")
	}
	if m.ActiveConnection.Peek() != llm.DefaultConnectionID {
		t.Errorf("新建草稿不应改变当前连接，实际 %q", m.ActiveConnection.Peek())
	}
}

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

func newSettingsServiceForTest(t *testing.T) *service.SettingsService {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc, err := service.NewSettingsService(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestNewModelUpgradesSavedLegacyDeepSeekDefault(t *testing.T) {
	ctx := context.Background()
	svc := newSettingsServiceForTest(t)
	if err := llm.SaveConnection(ctx, svc, llm.Connection{
		ID: llm.DefaultConnectionID, Provider: llm.DeepSeek, Model: "deepseek-v4-flash",
	}); err != nil {
		t.Fatal(err)
	}
	if err := llm.SetActiveConnection(ctx, svc, llm.DefaultConnectionID); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Deps{Settings: svc, Sidecar: ui.NewSignal(false)})
	if got := m.Model.Peek(); got != "deepseek-flash" {
		t.Errorf("旧默认模型应显示为 deepseek-flash，实际 %q", got)
	}
	conn, ok, err := svc.GetConnection(ctx, llm.DefaultConnectionID)
	if err != nil || !ok || conn.Model != "deepseek-flash" {
		t.Errorf("旧默认模型应写回连接表：%+v / %v / %v", conn, ok, err)
	}
	// 已升级的配置在旧界面逻辑里不应被标成“有未保存的更改”。
	if m.conversationDraftKey() != m.ConvSaved.Get() {
		t.Error("升级后不应把配置标成有未保存的更改")
	}
}

func TestNewModelKeepsCustomModelName(t *testing.T) {
	ctx := context.Background()
	svc := newSettingsServiceForTest(t)
	if err := llm.SaveConnection(ctx, svc, llm.Connection{
		ID: llm.DefaultConnectionID, Provider: llm.DeepSeek, Model: "deepseek-v4-pro",
	}); err != nil {
		t.Fatal(err)
	}
	if err := llm.SetActiveConnection(ctx, svc, llm.DefaultConnectionID); err != nil {
		t.Fatal(err)
	}
	m := NewModel(Deps{Settings: svc, Sidecar: ui.NewSignal(false)})
	if got := m.Model.Peek(); got != "deepseek-v4-pro" {
		t.Errorf("用户选定的模型不应被改写，实际 %q", got)
	}
	conn, _, _ := svc.GetConnection(ctx, llm.DefaultConnectionID)
	if conn.Model != "deepseek-v4-pro" {
		t.Errorf("保存的模型名 = %q", conn.Model)
	}
}
