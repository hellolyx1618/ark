package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
	if !tt.HasText("当前生效 · 已连接") {
		t.Error("保存后应显示「当前生效 · 已连接」")
	}
	if !tt.HasText("已保存到本机设置") {
		t.Error("保存后应显示保存成功状态")
	}
	if got, _ := svc.SettingsService.GetSetting(context.Background(), llm.SettingAPIKey); got != apiKey {
		t.Errorf("保存的 API Key = %q", got)
	}

	// 改一个字段后，旧的测试结果不再对应这份草稿，不能继续显示已连接。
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

func TestSettingsConnectionCheckFailureExplainsReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":{"message":"Authentication Fails"}}`)
	}))
	defer srv.Close()

	a, _, tt, st := openSettingsTester(t)
	defer st.Close()
	defer tt.Close()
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
