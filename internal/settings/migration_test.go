package settings

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
)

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
	if err := svc.SetSetting(ctx, llm.SettingProvider, string(llm.DeepSeek)); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetSetting(ctx, llm.SettingModel, "deepseek-v4-flash"); err != nil {
		t.Fatal(err)
	}

	m := NewModel(svc, nil, nil, ui.NewSignal(false))
	if got := m.Model.Peek(); got != "deepseek-flash" {
		t.Errorf("旧默认模型应显示为 deepseek-flash，实际 %q", got)
	}
	got, err := svc.GetSetting(ctx, llm.SettingModel)
	if err != nil || got != "deepseek-flash" {
		t.Errorf("旧默认模型应写回本机设置：%q / %v", got, err)
	}
	// 已升级的配置在旧界面逻辑里不应被标成“有未保存的更改”。
	if m.conversationDraftKey() != m.ConvSaved.Get() {
		t.Error("升级后不应把配置标成有未保存的更改")
	}
}

func TestNewModelKeepsCustomModelName(t *testing.T) {
	ctx := context.Background()
	svc := newSettingsServiceForTest(t)
	if err := svc.SetSetting(ctx, llm.SettingProvider, string(llm.DeepSeek)); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetSetting(ctx, llm.SettingModel, "deepseek-v4-pro"); err != nil {
		t.Fatal(err)
	}
	m := NewModel(svc, nil, nil, ui.NewSignal(false))
	if got := m.Model.Peek(); got != "deepseek-v4-pro" {
		t.Errorf("用户选定的模型不应被改写，实际 %q", got)
	}
	got, _ := svc.GetSetting(ctx, llm.SettingModel)
	if got != "deepseek-v4-pro" {
		t.Errorf("保存的模型名 = %q", got)
	}
}
