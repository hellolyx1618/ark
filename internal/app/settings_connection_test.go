package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/imagegen"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/settings"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// openSettingsTester 造一个与正式窗口等尺寸的设置页测试器，并打开设置页。
func openSettingsTester(t *testing.T) (*App, *testServices, *ui.Tester, *store.Store) {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	svc := newTestService(t, st, (&sidecartest.Fake{}).Start(t))
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return a, svc, tt, st
}

// openDefaultConnectionEditor 打开默认 DeepSeek 连接的编辑区。
func openDefaultConnectionEditor(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if err := tt.Click("编辑 DeepSeek · deepseek-flash"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

func TestSettingsConversationConnectionCheckAndSave(t *testing.T) {
	const apiKey = "sk-test-1234567890"
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		if gotAuth != "Bearer "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"message":"invalid key"}}`)
			return
		}
		io.WriteString(w, `{"object":"list","data":[{"id":"deepseek-flash"}]}`)
	}))
	defer srv.Close()

	a, svc, tt, st := openSettingsTester(t)
	defer st.Close()
	defer tt.Close()
	openDefaultConnectionEditor(t, tt)
	a.Settings.BaseURL.Set(srv.URL)
	a.Settings.APIKey.Set(apiKey)
	tt.Frame()

	if !tt.HasText("未验证") {
		t.Error("测试前连接状态应为未验证")
	}
	if !tt.HasText("已填写 sk-…7890") {
		t.Error("填写密钥后应展示脱敏预览")
	}
	if err := tt.Click("测试连接"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.ConvCheck.Peek().Phase == settings.CheckOK })
	tt.Frame()
	if gotAuth != "Bearer "+apiKey {
		t.Errorf("测试请求的 Authorization = %q", gotAuth)
	}
	if !tt.HasText("测试通过 · 未保存") {
		t.Error("测试成功后、保存前应显示「测试通过 · 未保存」")
	}
	if !tt.HasText("网络、API Key 与模型均可用") || !tt.HasText("保存后生效") {
		t.Error("测试成功应说明验证了哪三项，以及尚未保存")
	}
	if !tt.HasText("有未保存的更改") {
		t.Error("测试不保存设置，应提示有未保存的更改")
	}
	if tt.HasText("当前生效 · 已连接") {
		t.Error("未保存的草稿不应显示当前生效")
	}

	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return !a.Settings.ConvSaving.Peek() && strings.Contains(a.Settings.Status.Peek(), "已保存")
	})
	tt.Frame()
	if !tt.HasText("当前使用") {
		t.Error("保存后编辑区应关闭，连接列表中当前连接应显示「当前使用」")
	}
	if !tt.HasText("已保存到本机设置") {
		t.Error("保存后应显示保存成功状态")
	}
	active, err := llm.ActiveConnection(context.Background(), svc.SettingsService)
	if err != nil || active.APIKey != apiKey {
		t.Errorf("保存的 API Key = %q / %v", active.APIKey, err)
	}

	// 改一个字段后，旧的测试结果不再对应这份草稿，不能继续显示已连接。
	openDefaultConnectionEditor(t, tt)
	a.Settings.Model.Set("deepseek-v4")
	tt.Frame()
	if !tt.HasText("未验证") {
		t.Error("修改草稿后应回到未验证")
	}
	if tt.HasText("当前生效 · 已连接") {
		t.Error("修改草稿后不应继续显示旧的已连接状态")
	}
	if !tt.HasText("有未保存的更改") {
		t.Error("修改草稿后应提示未保存")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsContextWindowProbeAndSave(t *testing.T) {
	const apiKey = "sk-test-1234567890"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"object":"list","data":[{"id":"deepseek-flash","context_length":65536}]}`)
	}))
	defer srv.Close()

	a, svc, tt, st := openSettingsTester(t)
	defer st.Close()
	defer tt.Close()
	tt.Resize(1180, 1100)
	tt.Frame()
	openDefaultConnectionEditor(t, tt)
	if err := tt.Click("高级设置 · 接口地址与上下文窗口"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("上下文窗口（tokens）") {
		t.Error("高级设置应展示上下文窗口输入框")
	}

	a.Settings.BaseURL.Set(srv.URL)
	a.Settings.APIKey.Set(apiKey)
	tt.Frame()
	if err := tt.Click("测试连接"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.ConvCheck.Peek().Phase == settings.CheckOK })
	tt.Frame()
	if got := a.Settings.ContextWindow.Peek(); got != "65536" {
		t.Errorf("测试成功后自动回填的上下文窗口 = %q，期望 65536", got)
	}
	if !tt.HasText("已探测上下文窗口 65536 tokens") {
		t.Error("连接状态应说明探测到的上下文窗口")
	}
	if !tt.HasText("测试通过 · 未保存") {
		t.Error("自动回填窗口后仍应保持测试通过状态")
	}

	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return !a.Settings.ConvSaving.Peek() && strings.Contains(a.Settings.Status.Peek(), "已保存")
	})
	tt.Frame()
	active, err := llm.ActiveConnection(context.Background(), svc.SettingsService)
	if err != nil || active.ContextWindow != 65536 {
		t.Errorf("保存的上下文窗口 = %+v / %v，期望 65536", active, err)
	}

	// 非法窗口应阻止保存并给出提示。
	openDefaultConnectionEditor(t, tt)
	a.Settings.ContextWindow.Set("abc")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("保存失败：上下文窗口请填写") {
		t.Error("非法上下文窗口应阻止保存并提示原因")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsSaveProbesContextWindowWhenBlank(t *testing.T) {
	const apiKey = "sk-test-1234567890"
	var modelsCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" && r.URL.Path != "/models/deepseek-flash" {
			http.NotFound(w, r)
			return
		}
		modelsCalls.Add(1)
		io.WriteString(w, `{"object":"list","data":[{"id":"deepseek-flash","context_length":65536}]}`)
	}))
	defer srv.Close()

	a, svc, tt, st := openSettingsTester(t)
	defer st.Close()
	defer tt.Close()
	tt.Resize(1180, 1100)
	tt.Frame()
	openDefaultConnectionEditor(t, tt)
	if err := tt.Click("高级设置 · 接口地址与上下文窗口"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.Settings.BaseURL.Set(srv.URL)
	a.Settings.APIKey.Set(apiKey)
	tt.Frame()
	// 不点「测试连接」，直接保存：仍应后台探测并回填窗口，供下一轮压缩使用。
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return !a.Settings.ConvSaving.Peek() && modelsCalls.Load() > 0
	})
	uitest.WaitUntil(t, tt, func() bool {
		active, err := llm.ActiveConnection(context.Background(), svc.SettingsService)
		return err == nil && active.ContextWindow == 65536
	})
	tt.Frame()
	found := false
	for _, c := range a.Settings.Connections.Peek() {
		if c.ID == "default" && c.ContextWindow == 65536 {
			found = true
		}
	}
	if !found {
		t.Errorf("探测结果未同步到连接列表：%+v", a.Settings.Connections.Peek())
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsConnectionCheckFailureExplainsReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"Authentication Fails"}}`)
	}))
	defer srv.Close()

	a, _, tt, st := openSettingsTester(t)
	defer st.Close()
	defer tt.Close()
	openDefaultConnectionEditor(t, tt)
	a.Settings.BaseURL.Set(srv.URL)
	a.Settings.APIKey.Set("sk-bad-key-000000")
	tt.Frame()
	if err := tt.Click("测试连接"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.ConvCheck.Peek().Phase == settings.CheckFailed })
	tt.Frame()
	if !tt.HasText("连接失败") {
		t.Error("401 后应显示连接失败")
	}
	if !tt.HasText("API Key 无效或没有权限") {
		t.Error("失败原因应指出是 API Key 的问题")
	}
	if tt.HasText("当前生效 · 已连接") || tt.HasText("测试通过") {
		t.Error("失败时不应同时出现成功状态")
	}

	a.Settings.APIKey.Set("sk-bad-key-000001")
	tt.Frame()
	if !tt.HasText("未验证") {
		t.Error("修改字段后旧的失败结果应失效")
	}
	if tt.HasText("API Key 无效或没有权限") {
		t.Error("修改字段后不应继续展示旧配置的失败原因")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsAPIKeyMaskingActions(t *testing.T) {
	a, _, tt, st := openSettingsTester(t)
	defer st.Close()
	defer tt.Close()
	openDefaultConnectionEditor(t, tt)

	if _, ok := tt.Find("替换 API Key"); ok {
		t.Error("未填写 API Key 时不应显示替换操作")
	}
	a.Settings.APIKey.Set("sk-old-key-123456")
	tt.Frame()
	if !tt.HasText("已填写 sk-…3456") {
		t.Error("应显示脱敏后的密钥预览")
	}
	if err := tt.Click("替换 API Key"); err != nil {
		t.Fatal(err)
	}
	tt.Type("sk-new-key-abcdef")
	tt.Frame()
	if got := a.Settings.APIKey.Peek(); got != "sk-new-key-abcdef" {
		t.Fatalf("替换时输入的新密钥 = %q，期望直接替换旧值而不是追加", got)
	}
	if !tt.HasText("已填写 sk-…cdef") {
		t.Error("替换后的脱敏预览应更新")
	}
	if err := tt.Click("清除 API Key"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.Settings.APIKey.Peek(); got != "" {
		t.Errorf("清除后 API Key = %q", got)
	}
	if tt.HasText("已填写 sk-") {
		t.Error("清除后不应继续展示密钥预览")
	}
	if _, ok := tt.Find("替换 API Key"); ok {
		t.Error("清除后不应继续显示替换操作")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsProviderSelectFillsDefaults(t *testing.T) {
	a, _, tt, st := openSettingsTester(t)
	defer st.Close()
	defer tt.Close()
	openDefaultConnectionEditor(t, tt)

	if err := tt.Click("供应商选择"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Ollama（本地）"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.Settings.Provider.Peek(); got != "ollama" {
		t.Fatalf("选择供应商后 Provider = %q", got)
	}
	if got := a.Settings.BaseURL.Peek(); got != "http://localhost:11434/v1" {
		t.Errorf("切换 Ollama 后接口地址 = %q", got)
	}
	if got := a.Settings.Model.Peek(); got != "" {
		t.Errorf("切换 Ollama 后应清空上一家供应商的模型名，实际 %q", got)
	}

	a.Settings.Model.Set("qwen3:8b")
	tt.Frame()
	if err := tt.Click("供应商选择"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("DeepSeek"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.Settings.Provider.Peek(); got != "deepseek" {
		t.Fatalf("切回后 Provider = %q", got)
	}
	if got := a.Settings.Model.Peek(); got != "deepseek-flash" {
		t.Errorf("切回 DeepSeek 后模型 = %q", got)
	}
	if got := a.Settings.BaseURL.Peek(); got != "https://api.deepseek.com" {
		t.Errorf("切回 DeepSeek 后接口地址 = %q", got)
	}

	// 新增的内置供应商都出现在选择器里，选中后带出自己的预设。
	if err := tt.Click("供应商选择"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{"火山方舟", "通义千问（百炼）", "Kimi（Moonshot）", "智谱 GLM", "硅基流动", "OpenRouter"} {
		if !tt.HasText(label) {
			t.Errorf("供应商选择器缺少 %q", label)
		}
	}
	if err := tt.Click("火山方舟"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.Settings.Provider.Peek(); got != "volcengine" {
		t.Errorf("选择火山方舟后 Provider = %q", got)
	}
	if got := a.Settings.Model.Peek(); got != "deepseek-v4-1-flash-261214" {
		t.Errorf("选择火山方舟后模型 = %q", got)
	}
	if got := a.Settings.BaseURL.Peek(); got != "https://ark.cn-beijing.volces.com/api/v3" {
		t.Errorf("选择火山方舟后接口地址 = %q", got)
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsImageConnectionCheckAndSave(t *testing.T) {
	if !imagegen.Enabled {
		t.Skip("图像生成入口当前关闭")
	}
	const apiKey = "sk-image-123456"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"message":"invalid key"}}`)
			return
		}
		io.WriteString(w, `{"data":[{"id":"gpt-image-1"}]}`)
	}))
	defer srv.Close()

	a, svc, tt, st := openSettingsTester(t)
	defer st.Close()
	defer tt.Close()
	a.Settings.ImageBaseURL.Set(srv.URL + "/v1")
	a.Settings.ImageAPIKey.Set(apiKey)
	tt.Frame()
	if err := tt.Click("图像生成"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("测试连接"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.ImageCheck.Peek().Phase == settings.CheckOK })
	tt.Frame()
	if !tt.HasText("测试通过 · 未保存") {
		t.Error("图像配置测试通过后应显示测试通过")
	}
	if err := tt.Click("保存图像设置"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return !a.Settings.ImageSaving.Peek() && strings.Contains(a.Settings.ImageStatus.Peek(), "已保存")
	})
	tt.Frame()
	if !tt.HasText("当前生效 · 已连接") {
		t.Error("图像配置保存后应显示当前生效 · 已连接")
	}
	if got, _ := svc.SettingsService.GetSetting(context.Background(), imagegen.SettingAPIKey); got != apiKey {
		t.Errorf("保存的图像 API Key = %q", got)
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsMultipleConnectionsSaveSwitchAndDelete(t *testing.T) {
	a, svc, tt, st := openSettingsTester(t)
	defer st.Close()
	defer tt.Close()
	// 列表 + 展开的编辑表单需要更高的窗口，编辑区底部的按钮才在可视范围内。
	tt.Resize(1180, 1100)
	tt.Frame()

	if got := len(a.Settings.Connections.Peek()); got != 1 {
		t.Fatalf("初始连接数 = %d，期望 1", got)
	}
	if !tt.HasText("当前使用") || !tt.HasText("DeepSeek · deepseek-flash") {
		t.Error("列表应显示默认连接与当前状态")
	}

	// 添加一套指向第三方网关的连接。
	if err := tt.Click("添加模型提供商"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("供应商选择"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("OpenAI"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.Settings.Name.Set("火山方舟")
	a.Settings.Model.Set("deepseek-v4-1-flash-261214")
	a.Settings.BaseURL.Set("https://ark.cn-beijing.volces.com/api/v3/")
	a.Settings.APIKey.Set("sk-ark-1234567890")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return !a.Settings.ConvSaving.Peek() && strings.Contains(a.Settings.Status.Peek(), "已保存")
	})
	tt.Frame()

	list := a.Settings.Connections.Peek()
	if len(list) != 2 {
		t.Fatalf("保存后连接数 = %d，期望 2", len(list))
	}
	if got := a.Settings.ActiveConnection.Peek(); got != llm.DefaultConnectionID {
		t.Errorf("添加新连接不应改变当前使用连接，实际 %q", got)
	}
	var added llm.Connection
	for _, conn := range list {
		if conn.Name == "火山方舟" {
			added = conn
		}
	}
	if added.ID == "" || added.Provider != llm.OpenAI ||
		added.Model != "deepseek-v4-1-flash-261214" ||
		added.BaseURL != "https://ark.cn-beijing.volces.com/api/v3/" ||
		added.APIKey != "sk-ark-1234567890" {
		t.Fatalf("保存的新连接 = %+v", added)
	}
	// 添加新连接不应改变当前生效的 DeepSeek。
	if active, err := llm.ActiveConnection(context.Background(), svc.SettingsService); err != nil || active.Provider != llm.DeepSeek {
		t.Errorf("添加后当前连接 = %+v / %v，不应被新连接改写", active, err)
	}
	if got := a.Chat.ModelSwitcher().ActiveModelLabel().Peek(); got != "deepseek-flash" {
		t.Errorf("对话用量卡片的模型 = %q，期望仍是当前连接", got)
	}
	if _, ok := tt.Find("设为当前 火山方舟"); !ok {
		t.Error("新添加的非当前连接应提供「设为当前」")
	}

	// 切换当前连接。
	if err := tt.Click("设为当前 火山方舟"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return !a.Settings.ConvSaving.Peek() && a.Settings.ActiveConnection.Peek() == added.ID
	})
	tt.Frame()
	active, err := llm.ActiveConnection(context.Background(), svc.SettingsService)
	if err != nil {
		t.Fatal(err)
	}
	if active.ID != added.ID || active.Provider != llm.OpenAI ||
		active.Model != "deepseek-v4-1-flash-261214" ||
		active.BaseURL != "https://ark.cn-beijing.volces.com/api/v3/" ||
		active.APIKey != "sk-ark-1234567890" {
		t.Errorf("切换后当前连接 = %+v，期望 %+v", active, added)
	}
	if got := a.Chat.ModelSwitcher().ActiveModelLabel().Peek(); got != "deepseek-v4-1-flash-261214" {
		t.Errorf("切换后对话用量卡片的模型 = %q", got)
	}
	if got := a.Chat.ModelSwitcher().ActiveProviderLabel().Peek(); got != "openai" {
		t.Errorf("切换后对话用量卡片的供应商 = %q", got)
	}
	if !tt.HasText("当前使用") {
		t.Error("列表中应显示当前连接")
	}

	// 行内编辑：取消会丢弃草稿，再次编辑改名并保存后列表随之更新。
	if err := tt.Click("编辑 火山方舟"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.Settings.Name.Set("临时名字")
	tt.Frame()
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("临时名字") {
		t.Error("取消编辑后不应保留未保存的名称")
	}
	if err := tt.Click("编辑 火山方舟"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.Settings.Name.Set("火山方舟主力")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return !a.Settings.ConvSaving.Peek() && strings.Contains(a.Settings.Status.Peek(), "已保存")
	})
	tt.Frame()
	if !tt.HasText("火山方舟主力") {
		t.Error("保存后列表应显示新名称")
	}
	if _, ok := tt.Find("设为当前 火山方舟主力"); ok {
		t.Error("当前生效的连接不应再显示「设为当前」")
	}

	// 删除当前生效的连接，应回退到剩下的连接。
	if err := tt.Click("删除 火山方舟主力"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return !a.Settings.ConvSaving.Peek() && strings.Contains(a.Settings.Status.Peek(), "已删除")
	})
	tt.Frame()
	if got := len(a.Settings.Connections.Peek()); got != 1 {
		t.Errorf("删除后连接数 = %d，期望 1", got)
	}
	if got := a.Settings.ActiveConnection.Peek(); got != llm.DefaultConnectionID {
		t.Errorf("删除当前连接后应回退到默认连接，实际 %q", got)
	}
	active, err = llm.ActiveConnection(context.Background(), svc.SettingsService)
	if err != nil || active.Provider != llm.DeepSeek || active.Model != "deepseek-flash" {
		t.Errorf("删除当前连接后当前连接 = %+v / %v", active, err)
	}
	if got := a.Chat.ModelSwitcher().ActiveModelLabel().Peek(); got != "deepseek-flash" {
		t.Errorf("删除后对话用量卡片的模型 = %q", got)
	}
	uitest.CheckClean(t, tt)
}
