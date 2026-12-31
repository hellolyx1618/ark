package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestOAuthConfigValidation(t *testing.T) {
	cases := []struct {
		name string
		spec ServerSpec
		ok   bool
	}{
		{
			name: "stdio forbids oauth",
			spec: ServerSpec{Transport: "stdio", Command: "x", Auth: &AuthSpec{}},
		},
		{
			name: "oauth requires https or loopback",
			spec: ServerSpec{Transport: "http", URL: "http://example.com/mcp", Auth: &AuthSpec{}},
		},
		{
			name: "oauth forbids static Authorization header",
			spec: ServerSpec{Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{},
				Headers: map[string]string{"authorization": "Bearer static"}},
		},
		{
			name: "https with oauth",
			spec: ServerSpec{Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{}},
			ok:   true,
		},
		{
			name: "loopback http with oauth",
			spec: ServerSpec{Transport: "http", URL: "http://127.0.0.1:8080/mcp", Auth: &AuthSpec{}},
			ok:   true,
		},
		{
			name: "oauth disabled explicitly",
			spec: ServerSpec{Transport: "http", URL: "http://example.com/mcp", Auth: &AuthSpec{Enabled: boolPtr(false)}},
			ok:   true,
		},
		{
			name: "preregistered oauth with default callback",
			spec: ServerSpec{Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{
				ClientID: "pre-client", ClientSecret: "pre-secret",
			}},
			ok: true,
		},
		{
			name: "preregistered oauth with custom loopback callback",
			spec: ServerSpec{Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{
				ClientID: "pre-client", RedirectURI: "http://127.0.0.1:40001/github/callback",
			}},
			ok: true,
		},
		{
			name: "client secret without client id",
			spec: ServerSpec{Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{ClientSecret: "pre-secret"}},
		},
		{
			name: "redirect uri without client id",
			spec: ServerSpec{Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{
				RedirectURI: "http://127.0.0.1:40001/callback",
			}},
		},
		{
			name: "preregistered callback must be loopback http with port and path",
			spec: ServerSpec{Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{
				ClientID: "pre-client", RedirectURI: "https://example.com/callback",
			}},
		},
		{
			name: "preregistered callback with query is rejected",
			spec: ServerSpec{Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{
				ClientID: "pre-client", RedirectURI: "http://127.0.0.1:39271/callback?x=1",
			}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.spec.Validate("remote")
			if tc.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("expected validation error")
			}
		})
	}

	// auth: {} 即启用 OAuth，保存/读取往返中不丢失，也不进入 extra。
	path := filepath.Join(t.TempDir(), "mcp.json")
	cfg := &Config{Version: 1, Servers: map[string]ServerSpec{
		"remote": {Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{}},
	}}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"auth": {}`) || strings.Contains(string(raw), `"oauth"`) {
		t.Fatalf("unexpected auth shape: %s", raw)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Servers["remote"].IsOAuthEnabled() {
		t.Fatalf("auth lost on round trip: %+v", got.Servers["remote"])
	}
	if len(got.Servers["remote"].extra) != 0 {
		t.Fatalf("auth leaked into extra: %+v", got.Servers["remote"].extra)
	}
	pre := &Config{Version: 1, Servers: map[string]ServerSpec{
		"remote": {Transport: "http", URL: "https://example.com/mcp", Auth: &AuthSpec{
			ClientID: "pre-client", ClientSecret: "pre-secret", RedirectURI: "http://127.0.0.1:39271/callback",
		}},
	}}
	if err := SaveConfig(path, pre); err != nil {
		t.Fatal(err)
	}
	got, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if auth := got.Servers["remote"].Auth; auth == nil || auth.ClientID != "pre-client" ||
		auth.ClientSecret != "pre-secret" || auth.RedirectURI != "http://127.0.0.1:39271/callback" {
		t.Fatalf("preregistered auth lost on round trip: %+v", auth)
	}
	disabled := &Config{Version: 1, Servers: map[string]ServerSpec{
		"remote": {Transport: "http", URL: "http://example.com/mcp", Auth: &AuthSpec{Enabled: boolPtr(false)}},
	}}
	if err := SaveConfig(path, disabled); err != nil {
		t.Fatal(err)
	}
	got, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Servers["remote"].IsOAuthEnabled() {
		t.Fatalf("auth.enabled=false should disable oauth: %+v", got.Servers["remote"].Auth)
	}
}

func TestHeaderTransportAuthorizationPriority(t *testing.T) {
	var seen string
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seen = req.Header.Get("Authorization")
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	headers := map[string]string{"Authorization": "Bearer static", "X-Custom": "keep"}

	// 普通 HTTP server：静态 Authorization 仍生效。
	req, _ := http.NewRequest(http.MethodPost, "https://example.com/mcp", nil)
	if _, err := (headerTransport{base: base, headers: headers}).RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if seen != "Bearer static" {
		t.Fatalf("static Authorization = %q", seen)
	}

	// OAuth server：Bearer 由 SDK 注入，静态 Authorization 不得覆盖。
	req, _ = http.NewRequest(http.MethodPost, "https://example.com/mcp", nil)
	req.Header.Set("Authorization", "Bearer oauth")
	if _, err := (headerTransport{base: base, headers: headers, skipAuthorization: true}).RoundTrip(req); err != nil {
		t.Fatal(err)
	}
	if seen != "Bearer oauth" || req.Header.Get("X-Custom") != "" {
		t.Fatalf("Authorization = %q, X-Custom = %q", seen, req.Header.Get("X-Custom"))
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestOAuthStorePersistsAndMerges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp-oauth.json")
	store, err := loadOAuthStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := store.get("remote"); ok {
		t.Fatal("empty store should have no records")
	}
	rec := oauthRecord{
		AccessToken:  "access-1",
		RefreshToken: "refresh-1",
		TokenURL:     "https://auth.example.com/token",
		ClientID:     "client-1",
	}
	if err := store.put("remote", rec); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode = %o, want 600", info.Mode().Perm())
	}
	reloaded, err := loadOAuthStore(path)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reloaded.get("remote")
	if !ok || got.AccessToken != "access-1" || got.ClientID != "client-1" || got.RefreshToken != "refresh-1" {
		t.Fatalf("record = %+v", got)
	}
	// 模拟 refresh 响应未带新 refresh_token：旧值应保留。
	if err := reloaded.put("remote", oauthRecord{AccessToken: "access-2"}); err != nil {
		t.Fatal(err)
	}
	got, _ = reloaded.get("remote")
	if got.AccessToken != "access-2" || got.RefreshToken != "refresh-1" || got.ClientID != "client-1" || got.TokenURL != "https://auth.example.com/token" {
		t.Fatalf("merged record = %+v", got)
	}
	if err := reloaded.delete("remote"); err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.get("remote"); ok {
		t.Fatal("record should be deleted")
	}
}

func TestOAuthBrokerCallbackAndGating(t *testing.T) {
	opened := make(chan string, 1)
	broker, err := NewOAuthBroker(filepath.Join(t.TempDir(), "mcp-oauth.json"), func(raw string) error {
		opened <- raw
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	redirectURL, err := broker.redirectURI()
	if err != nil {
		t.Fatal(err)
	}
	fetch := broker.fetcherFor("remote")

	// 非交互状态下绝不打开浏览器或等待回调。
	if _, err := fetch(context.Background(), fakeAuthArgs("https://auth.example.com/authorize")); !isAuthRequired(err) {
		t.Fatalf("expected errAuthRequired, got %v", err)
	}

	end := broker.beginInteractive("remote", context.Background())
	defer end()
	go func() {
		<-opened
		resp, err := http.Get(redirectURL + "?code=abc&state=xyz&iss=https%3A%2F%2Fauth.example.com")
		if err == nil {
			resp.Body.Close()
		}
	}()
	res, err := fetch(context.Background(), fakeAuthArgs("https://auth.example.com/authorize"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Code != "abc" || res.State != "xyz" || res.Iss != "https://auth.example.com" {
		t.Fatalf("callback result = %+v", res)
	}
}

func fakeAuthArgs(url string) *auth.AuthorizationArgs {
	return &auth.AuthorizationArgs{URL: url}
}

func isAuthRequired(err error) bool {
	return err != nil && strings.Contains(err.Error(), errAuthRequired.Error())
}

// freeLoopbackCallback 在测试里挑一个尚未占用的 loopback 端口作为固定回调地址。
func freeLoopbackCallback(t *testing.T, path string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return "http://" + addr + path
}

// newFakeOAuthEnv 起一个最小但完整的 MCP OAuth 2.1 环境（PRM + AS + 401 + MCP 工具）。
// preregistered 为 true 时 AS 不发布 DCR 端点，并要求预注册的 client_id/client_secret 与固定回调。
func newFakeOAuthEnv(t *testing.T, preregistered bool) (mcpURL, tokensPath, callbackURL string) {
	t.Helper()
	if preregistered {
		callbackURL = freeLoopbackCallback(t, "/callback")
	}

	var asURL string
	as := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			meta := map[string]any{
				"issuer":                                asURL,
				"authorization_endpoint":                asURL + "/authorize",
				"token_endpoint":                        asURL + "/token",
				"code_challenge_methods_supported":      []string{"S256"},
				"response_types_supported":              []string{"code"},
				"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
				"token_endpoint_auth_methods_supported": []string{"none"},
				"scopes_supported":                      []string{"read"},
			}
			if preregistered {
				meta["token_endpoint_auth_methods_supported"] = []string{"client_secret_basic", "client_secret_post"}
			} else {
				meta["registration_endpoint"] = asURL + "/register"
			}
			_ = json.NewEncoder(w).Encode(meta)
		case "/register":
			var meta map[string]any
			_ = json.NewDecoder(r.Body).Decode(&meta)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client_id":                  "ark-test-client",
				"token_endpoint_auth_method": "none",
				"grant_types":                []string{"authorization_code", "refresh_token"},
				"redirect_uris":              meta["redirect_uris"],
			})
		case "/authorize":
			q := r.URL.Query()
			if preregistered && (q.Get("client_id") != "pre-client" || q.Get("redirect_uri") != callbackURL) {
				http.Error(w, "invalid client or redirect", http.StatusBadRequest)
				return
			}
			target := q.Get("redirect_uri") + "?code=test-code&state=" + q.Get("state")
			http.Redirect(w, r, target, http.StatusFound)
		case "/token":
			if preregistered {
				cid, secret, ok := r.BasicAuth()
				if !ok {
					_ = r.ParseForm()
					cid, secret = r.Form.Get("client_id"), r.Form.Get("client_secret")
				}
				if cid != "pre-client" || secret != "pre-secret" {
					http.Error(w, "invalid client credentials", http.StatusUnauthorized)
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "access-1",
				"refresh_token": "refresh-1",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(as.Close)
	asURL = as.URL

	mcpServer := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "oauth-test", Version: "1"}, nil)
	mcpsdk.AddTool(mcpServer, &mcpsdk.Tool{Name: "search", Description: "search"}, func(_ context.Context, _ *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, any, error) {
		return &mcpsdk.CallToolResult{}, nil, nil
	})
	mcpHandler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return mcpServer }, nil)

	var mcpURLValue, metadataURL string
	resource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-protected-resource" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource":              mcpURLValue,
				"authorization_servers": []string{asURL},
				"scopes_supported":      []string{"read"},
			})
			return
		}
		if r.Header.Get("Authorization") != "Bearer access-1" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s", scope="read"`, metadataURL))
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(resource.Close)
	mcpURLValue = resource.URL + "/mcp"
	metadataURL = resource.URL + "/.well-known/oauth-protected-resource"

	return mcpURLValue, filepath.Join(t.TempDir(), "mcp-oauth.json"), callbackURL
}

func waitForStatus(t *testing.T, m *Manager, id string, want Status) ServerView {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v := m.Snapshot().byID[id]
		if v.Status == want {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("server %q status = %q, want %q (err=%s)", id, v.Status, want, v.Err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestManagerOAuthInteractiveAndPersistedToken(t *testing.T) {
	mcpURL, tokenPath, _ := newFakeOAuthEnv(t, false)
	var opened atomic.Int32
	cfgPath := filepath.Join(t.TempDir(), "mcp.json")
	spec := ServerSpec{Transport: "http", URL: mcpURL, Auth: &AuthSpec{}}
	if err := SaveConfig(cfgPath, &Config{Version: 1, Servers: map[string]ServerSpec{"remote": spec}}); err != nil {
		t.Fatal(err)
	}
	broker, err := NewOAuthBroker(tokenPath, func(raw string) error {
		opened.Add(1)
		resp, err := http.Get(raw)
		if err == nil {
			resp.Body.Close()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	m := NewManager(cfgPath, testGuard(t), WithOAuthBroker(broker))
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 启动阶段必须停在 StatusNeedsAuth，且绝不打开浏览器。
	v := waitForStatus(t, m, "remote", StatusNeedsAuth)
	if !v.NeedsAuth || !v.OAuth {
		t.Fatalf("expected NeedsAuth view: %+v", v)
	}
	if opened.Load() != 0 {
		t.Fatalf("startup must not open browser: %d", opened.Load())
	}
	if ok, reason := m.Snapshot().ServerAvailable("remote"); ok || !strings.Contains(reason, "需要先授权") {
		t.Fatalf("ServerAvailable = %v, %q", ok, reason)
	}

	// 用户主动授权：打开浏览器 → 回调 → 换取并持久化 token → 连接成功。
	if err := m.Authorize(context.Background(), "remote"); err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if opened.Load() != 1 {
		t.Fatalf("browser opened %d times, want 1", opened.Load())
	}
	v = waitForStatus(t, m, "remote", StatusConnected)
	if len(v.Tools) != 1 || v.Tools[0].RawName != "search" {
		t.Fatalf("tools = %+v", v.Tools)
	}
	if ok, _ := m.Snapshot().ServerAvailable("remote"); !ok {
		t.Fatal("server should be available after authorization")
	}
	rec, ok := broker.store.get("remote")
	if !ok || rec.AccessToken != "access-1" || rec.RefreshToken != "refresh-1" || rec.ClientID != "ark-test-client" {
		t.Fatalf("persisted record = %+v", rec)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	// 重启后凭已存 token 静默连接，不再弹窗。
	broker2, err := NewOAuthBroker(tokenPath, func(raw string) error {
		opened.Add(1)
		return fmt.Errorf("unexpected browser open: %s", raw)
	})
	if err != nil {
		t.Fatal(err)
	}
	m2 := NewManager(cfgPath, testGuard(t), WithOAuthBroker(broker2))
	if err := m2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	waitForStatus(t, m2, "remote", StatusConnected)
	if opened.Load() != 1 {
		t.Fatalf("restart opened browser %d times, want 0 additional", opened.Load()-1)
	}
}

func TestManagerPreregisteredOAuth(t *testing.T) {
	mcpURL, tokenPath, callbackURL := newFakeOAuthEnv(t, true)
	var opened atomic.Int32
	cfgPath := filepath.Join(t.TempDir(), "mcp.json")
	spec := ServerSpec{
		Transport: "http",
		URL:       mcpURL,
		Auth: &AuthSpec{
			ClientID:     "pre-client",
			ClientSecret: "pre-secret",
			RedirectURI:  callbackURL,
		},
	}
	if err := SaveConfig(cfgPath, &Config{Version: 1, Servers: map[string]ServerSpec{"remote": spec}}); err != nil {
		t.Fatal(err)
	}
	broker, err := NewOAuthBroker(tokenPath, func(raw string) error {
		opened.Add(1)
		resp, err := http.Get(raw)
		if err == nil {
			resp.Body.Close()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	m := NewManager(cfgPath, testGuard(t), WithOAuthBroker(broker))
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	v := waitForStatus(t, m, "remote", StatusNeedsAuth)
	if !v.NeedsAuth || !v.OAuth {
		t.Fatalf("expected NeedsAuth view: %+v", v)
	}
	if opened.Load() != 0 {
		t.Fatalf("startup must not open browser: %d", opened.Load())
	}
	if err := m.Authorize(context.Background(), "remote"); err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	waitForStatus(t, m, "remote", StatusConnected)
	if opened.Load() != 1 {
		t.Fatalf("browser opened %d times, want 1", opened.Load())
	}
	broker.mu.Lock()
	_, hasFixed := broker.fixed[callbackURL]
	broker.mu.Unlock()
	if !hasFixed {
		t.Fatalf("fixed callback listener not started for %s", callbackURL)
	}
	rec, ok := broker.store.get("remote")
	if !ok || rec.ClientID != "pre-client" || rec.ClientSecret != "pre-secret" || rec.AccessToken != "access-1" {
		t.Fatalf("persisted preregistered record = %+v", rec)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	broker2, err := NewOAuthBroker(tokenPath, func(raw string) error {
		opened.Add(1)
		return fmt.Errorf("unexpected browser open: %s", raw)
	})
	if err != nil {
		t.Fatal(err)
	}
	m2 := NewManager(cfgPath, testGuard(t), WithOAuthBroker(broker2))
	if err := m2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	waitForStatus(t, m2, "remote", StatusConnected)
	if opened.Load() != 1 {
		t.Fatalf("restart opened browser again: %d", opened.Load())
	}
}
