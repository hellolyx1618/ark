package settings

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/llm"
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
