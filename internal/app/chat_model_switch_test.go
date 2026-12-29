package app

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestChatComposerSwitchesModel(t *testing.T) {
	ctx := context.Background()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := newTestService(t, st, (&sidecartest.Fake{}).Start(t))
	connections := []llm.Connection{
		{
			ID: "deepseek", Name: "DeepSeek", Provider: llm.DeepSeek,
			Model: "deepseek-flash", BaseURL: "https://api.deepseek.com", APIKey: "sk-deepseek",
		},
		{
			ID: "volcengine", Name: "火山方舟", Provider: llm.Volcengine,
			Model: "deepseek-v4-1-flash-261214", BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
			APIKey: "sk-volcengine",
		},
	}
	if err := llm.SaveConnections(ctx, svc.SettingsService, connections, "deepseek"); err != nil {
		t.Fatal(err)
	}
	if err := llm.SaveActiveSettings(ctx, svc.SettingsService, connections[0]); err != nil {
		t.Fatal(err)
	}

	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.Find("切换模型"); !ok {
		t.Fatal("输入框应提供切换模型按钮")
	}
	// 输入区在上、模型切换与发送按钮在底部一行并靠右。
	composer, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	input, ok := tt.Find("问点什么")
	if !ok {
		t.Fatal("找不到输入区")
	}
	selector, ok := tt.Find("切换模型")
	if !ok {
		t.Fatal("找不到模型切换按钮")
	}
	send, ok := tt.Find("发送")
	if !ok {
		t.Fatal("找不到发送按钮")
	}
	if selector.Y < input.Y+input.H {
		t.Errorf("模型切换应位于输入区下方的一行：输入区 %v，模型切换 %v", input, selector)
	}
	if selector.X < composer.X+composer.W/2 {
		t.Errorf("模型切换应靠输入框右下角：输入框 %v，模型切换 %v", composer, selector)
	}
	if send.X <= selector.X {
		t.Errorf("发送按钮应位于模型切换右侧：切换 %v，发送 %v", selector, send)
	}
	if selector.Y+selector.H > composer.Y+composer.H || send.Y+send.H > composer.Y+composer.H {
		t.Error("模型切换与发送按钮应在输入框内")
	}
	if !tt.HasText("DeepSeek") {
		t.Errorf("输入框的模型切换应显示当前连接，当前文本：%v", tt.Texts())
	}

	if err := tt.Click("切换模型"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("火山方舟") {
		t.Error("模型菜单应列出已保存的连接")
	}
	if err := tt.Click("火山方舟"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return a.Settings.ActiveConnection.Peek() == "volcengine"
	})
	tt.Frame()

	if got := a.Chat.ModelSwitcher.ActiveModelLabel().Peek(); got != "deepseek-v4-1-flash-261214" {
		t.Errorf("切换后对话模块的模型 = %q", got)
	}
	if got := a.Chat.ModelSwitcher.ActiveProviderLabel().Peek(); got != "volcengine" {
		t.Errorf("切换后对话模块的供应商 = %q", got)
	}
	for key, want := range map[string]string{
		llm.SettingProvider: "volcengine",
		llm.SettingModel:    "deepseek-v4-1-flash-261214",
		llm.SettingBaseURL:  "https://ark.cn-beijing.volces.com/api/v3",
		llm.SettingAPIKey:   "sk-volcengine",
	} {
		if got, _ := svc.SettingsService.GetSetting(ctx, key); got != want {
			t.Errorf("切换后镜像 %s = %q，期望 %q", key, got, want)
		}
	}
	if !tt.HasText("火山方舟") {
		t.Error("输入框的模型切换应显示新连接")
	}

	// 再从输入框切回原来的连接。
	if err := tt.Click("切换模型"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("DeepSeek"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return a.Settings.ActiveConnection.Peek() == "deepseek"
	})
	tt.Frame()
	if got, _ := svc.SettingsService.GetSetting(ctx, llm.SettingProvider); got != "deepseek" {
		t.Errorf("切回后镜像供应商 = %q", got)
	}
	if got := a.Chat.ModelSwitcher.ActiveModelLabel().Peek(); got != "deepseek-flash" {
		t.Errorf("切回后对话模块的模型 = %q", got)
	}
	uitest.CheckClean(t, tt)
}
