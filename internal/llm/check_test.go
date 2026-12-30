package llm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func modelsServer(t *testing.T, ids ...string) *httptest.Server {
	t.Helper()
	items := make([]string, 0, len(ids))
	for _, id := range ids {
		items = append(items, `{"id":"`+id+`"}`)
	}
	body := `{"object":"list","data":[` + strings.Join(items, ",") + `]}`
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" && r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"message":"invalid key"}}`)
			return
		}
		io.WriteString(w, body)
	}))
}

func TestTestConnectionSuccess(t *testing.T) {
	srv := modelsServer(t, "deepseek-flash", "deepseek-reasoner")
	defer srv.Close()
	if err := NewRegistry().TestConnection(context.Background(), DeepSeek, "sk-test-key", srv.URL, "deepseek-flash"); err != nil {
		t.Fatalf("TestConnection() = %v", err)
	}
}

func TestTestConnectionUpgradesLegacyDefaultModel(t *testing.T) {
	srv := modelsServer(t, "deepseek-flash", "deepseek-v4-pro")
	defer srv.Close()
	// 旧版本保存下来的默认名已不出现在 /models 列表里，但接口仍接受；
	// 测试连接应先升级为正式名，而不是把上一版默认值误报成“模型不存在”。
	if err := NewRegistry().TestConnection(context.Background(), DeepSeek, "sk-test-key", srv.URL, "deepseek-v4-flash"); err != nil {
		t.Fatalf("旧默认名应升级为 deepseek-flash 并通过：%v", err)
	}
}

func TestTestConnectionAcceptsFullChatCompletionsURL(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		io.WriteString(w, `{"data":[{"id":"m"}]}`)
	}))
	defer srv.Close()
	if err := NewRegistry().TestConnection(context.Background(), DeepSeek, "sk-test-key", srv.URL+"/v1/chat/completions", "m"); err != nil {
		t.Fatalf("TestConnection() = %v", err)
	}
	if gotPath != "/v1/models" {
		t.Errorf("请求路径 = %q，期望 /v1/models", gotPath)
	}
}

func TestTestConnectionMissingModel(t *testing.T) {
	srv := modelsServer(t, "m")
	defer srv.Close()
	err := NewRegistry().TestConnection(context.Background(), DeepSeek, "sk-test-key", srv.URL, "not-listed")
	if err == nil || StageOf(err) != StageModel {
		t.Fatalf("未列出的模型应报模型阶段错误，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "not-listed") {
		t.Errorf("错误应指出模型名：%v", err)
	}
}

func TestTestConnectionInputErrors(t *testing.T) {
	r := NewRegistry()
	cases := []struct {
		name     string
		id       ProviderID
		key      string
		baseURL  string
		model    string
		contains string
	}{
		{"unknown provider", ProviderID("nope"), "key", "https://example.invalid", "m", "未知的供应商"},
		{"missing key", DeepSeek, "", "", "", "请先填写 API Key"},
		{"missing model", OpenAI, "key", "https://example.invalid", "", "请先填写模型名称"},
		{"invalid base URL", DeepSeek, "key", "api.deepseek.com", "", "http:// 或 https://"},
		{"key with newline", DeepSeek, "sk-\nbad", "https://api.deepseek.com", "", "API Key 格式不正确"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := r.TestConnection(context.Background(), tc.id, tc.key, tc.baseURL, tc.model)
			if err == nil {
				t.Fatal("TestConnection() 应返回错误")
			}
			if got := StageOf(err); got != StageInput {
				t.Errorf("阶段 = %q，期望输入阶段（%v）", got, err)
			}
			if !strings.Contains(err.Error(), tc.contains) {
				t.Errorf("错误 = %q，应包含 %q", err, tc.contains)
			}
		})
	}
}

func TestTestConnectionRequiresBaseURLWithoutPreset(t *testing.T) {
	r := NewRegistry()
	r.providers["custom"] = Provider{ID: "custom", Label: "Custom"}
	err := r.TestConnection(context.Background(), "custom", "key", "", "m")
	if err == nil || !strings.Contains(err.Error(), "需要填写接口地址") {
		t.Fatalf("没有预设地址时应提示填写接口地址，实际 %v", err)
	}
}

func TestTestConnectionBuiltinProvidersRequireAPIKey(t *testing.T) {
	r := NewRegistry()
	for _, id := range []ProviderID{Volcengine, Qwen, Moonshot, GLM, SiliconFlow, OpenRouter} {
		err := r.TestConnection(context.Background(), id, "", "", "test-model")
		if err == nil || !strings.Contains(err.Error(), "请先填写 API Key") {
			t.Errorf("供应商 %q 缺少 Key 时应提示填写 API Key，实际 %v", id, err)
		}
	}
}

func TestTestConnectionLocalOllamaWithoutKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer ollama" {
			t.Errorf("本机 Ollama 的占位密钥 = %q", got)
		}
		io.WriteString(w, `{"data":[{"id":"qwen3:8b"}]}`)
	}))
	defer srv.Close()
	if !strings.HasPrefix(srv.URL, "http://127.0.0.1") {
		t.Skip("测试服务器不在本机回环地址上")
	}
	if err := NewRegistry().TestConnection(context.Background(), Ollama, "", srv.URL, "qwen3:8b"); err != nil {
		t.Fatalf("本机 Ollama 无密钥时也应可测试：%v", err)
	}
}

func TestChatModelsEndpointDefaults(t *testing.T) {
	cases := []struct {
		base string
		want string
	}{
		{"https://api.deepseek.com", "https://api.deepseek.com/models"},
		{"https://api.deepseek.com/v1/", "https://api.deepseek.com/v1/models"},
		{"https://api.openai.com/v1/chat/completions", "https://api.openai.com/v1/models"},
		{"http://localhost:11434/v1", "http://localhost:11434/v1/models"},
	}
	for _, tc := range cases {
		got, err := chatModelsEndpoint(tc.base)
		if err != nil || got != tc.want {
			t.Errorf("chatModelsEndpoint(%q) = %q, %v，期望 %q", tc.base, got, err, tc.want)
		}
	}
}

func TestProbeContextWindowFromModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"data":[
			{"id":"other-model","context_length":4096},
			{"id":"demo-model","top_provider":{"context_length":131072}}
		]}`)
	}))
	defer srv.Close()
	got := NewRegistry().ProbeContextWindow(context.Background(), DeepSeek, "sk-test-key", srv.URL+"/v1", "demo-model")
	if got != 131072 {
		t.Fatalf("ProbeContextWindow() = %d，期望 131072", got)
	}
}

func TestProbeContextWindowFromOllama(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/show" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"parameters":"num_ctx 32768\n","model_info":{"llama.context_length":8192}}`)
	}))
	defer srv.Close()
	if !strings.HasPrefix(srv.URL, "http://127.0.0.1") {
		t.Skip("测试服务器不在本机回环地址上")
	}
	got := NewRegistry().ProbeContextWindow(context.Background(), Ollama, "", srv.URL+"/v1", "qwen3:8b")
	if got != 32768 {
		t.Fatalf("ProbeContextWindow(Ollama) = %d，期望 32768", got)
	}
}

func TestProbeContextWindowFailureReturnsZero(t *testing.T) {
	srv := modelsServer(t, "demo-model")
	defer srv.Close()
	// /models 存在但不提供窗口字段，以及接口不可达，都不应报错或给出假值。
	if got := NewRegistry().ProbeContextWindow(context.Background(), DeepSeek, "sk-test-key", srv.URL, "demo-model"); got != 0 {
		t.Errorf("无窗口字段时应返回 0，实际 %d", got)
	}
	if got := NewRegistry().ProbeContextWindow(context.Background(), DeepSeek, "sk-test-key", "http://127.0.0.1:1", "demo-model"); got != 0 {
		t.Errorf("探测失败时应返回 0，实际 %d", got)
	}
}

func TestWindowFromModelsBodyFields(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"context_length", `{"data":[{"id":"m","context_length":65536}]}`, 65536},
		{"top_provider", `{"data":[{"id":"m","top_provider":{"context_length":131072}}]}`, 131072},
		{"max_model_len", `{"data":[{"id":"m","max_model_len":32768}]}`, 32768},
		{"max_input_tokens", `{"data":[{"id":"m","max_input_tokens":200000}]}`, 200000},
		{"context_window", `{"data":[{"id":"m","context_window":128000}]}`, 128000},
		{"max_context_length", `{"data":[{"id":"m","max_context_length":96000}]}`, 96000},
		{"max_context_tokens", `{"data":[{"id":"m","max_context_tokens":48000}]}`, 48000},
		// max_tokens 可能表示单次输出上限，不能当作上下文窗口。
		{"ignore_max_tokens", `{"data":[{"id":"m","max_tokens":8192}]}`, 0},
		{"other_model", `{"data":[{"id":"other","context_length":4096}]}`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := windowFromModelsBody([]byte(tc.body), "m"); got != tc.want {
				t.Errorf("windowFromModelsBody() = %d，期望 %d", got, tc.want)
			}
		})
	}
}

func TestCheckConnectionReusesSingleModelsRequest(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		calls++
		io.WriteString(w, `{"data":[{"id":"demo-model","max_input_tokens":131072}]}`)
	}))
	defer srv.Close()
	window, err := NewRegistry().CheckConnection(context.Background(), DeepSeek, "sk-test-key", srv.URL+"/v1", "demo-model")
	if err != nil || window != 131072 {
		t.Fatalf("CheckConnection() = %d, %v，期望 131072, nil", window, err)
	}
	if calls != 1 {
		t.Errorf("连接测试与窗口探测应复用同一次 /models 请求，实际请求 %d 次", calls)
	}
}

func TestProbeContextWindowFromModelDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"org/demo-model"}]}`)
		case "/v1/models/org/demo-model":
			io.WriteString(w, `{"id":"org/demo-model","max_model_len":163840}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	got := NewRegistry().ProbeContextWindow(context.Background(), DeepSeek, "sk-test-key", srv.URL+"/v1", "org/demo-model")
	if got != 163840 {
		t.Fatalf("ProbeContextWindow() = %d，期望 163840", got)
	}
}

func TestCheckConnectionOllamaFallsBackToShow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"qwen3:8b"}]}`)
		case "/api/show":
			io.WriteString(w, `{"parameters":"num_ctx 32768\n"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	if !strings.HasPrefix(srv.URL, "http://127.0.0.1") {
		t.Skip("测试服务器不在本机回环地址上")
	}
	window, err := NewRegistry().CheckConnection(context.Background(), Ollama, "", srv.URL+"/v1", "qwen3:8b")
	if err != nil || window != 32768 {
		t.Fatalf("CheckConnection(Ollama) = %d, %v，期望 32768, nil", window, err)
	}
}
