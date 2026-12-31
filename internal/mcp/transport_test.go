package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestResolveSpecExpandsEnvironment(t *testing.T) {
	t.Setenv("ARK_TEST_BIN", "/opt/mcp/server")
	t.Setenv("ARK_TEST_TOKEN", "secret-token")
	t.Setenv("ARK_TEST_HOST", "mcp.example.com")
	spec := ServerSpec{
		Transport: "stdio",
		Command:   "${env:ARK_TEST_BIN}",
		Args:      []string{"--token", "${env:ARK_TEST_TOKEN}"},
		Env:       map[string]string{"API_KEY": "${env:ARK_TEST_TOKEN}"},
		URL:       "https://${env:ARK_TEST_HOST}/mcp",
		Headers:   map[string]string{"Authorization": "Bearer ${env:ARK_TEST_TOKEN}"},
	}
	got := resolveSpec(spec)
	if got.Command != "/opt/mcp/server" {
		t.Fatalf("command = %q", got.Command)
	}
	if !slices.Equal(got.Args, []string{"--token", "secret-token"}) {
		t.Fatalf("args = %#v", got.Args)
	}
	if got.Env["API_KEY"] != "secret-token" {
		t.Fatalf("env = %#v", got.Env)
	}
	if got.URL != "https://mcp.example.com/mcp" {
		t.Fatalf("url = %q", got.URL)
	}
	if got.Headers["Authorization"] != "Bearer secret-token" {
		t.Fatalf("headers = %#v", got.Headers)
	}
}

func TestResolveSpecMissingEnvironmentBecomesEmpty(t *testing.T) {
	t.Setenv("ARK_TEST_MISSING", "")
	spec := ServerSpec{Transport: "http", URL: "https://example.com/${env:ARK_TEST_MISSING}"}
	if got := resolveSpec(spec).URL; got != "https://example.com/" {
		t.Fatalf("url = %q", got)
	}
}

func TestBuildTransportInjectsHeaders(t *testing.T) {
	t.Setenv("ARK_TEST_PAT", "pat-from-env")
	cases := []struct {
		name   string
		header string
		want   string
	}{
		{name: "bearer token from env", header: "Authorization", want: "Bearer pat-from-env"},
		{name: "plaintext x-api-key", header: "X-Api-Key", want: "ghp_plain"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = r.Header.Get(tc.header)
				http.Error(w, "stop", http.StatusForbidden)
			}))
			defer srv.Close()

			spec := ServerSpec{Transport: "http", URL: srv.URL + "/mcp", Headers: map[string]string{
				"Authorization": "Bearer ${env:ARK_TEST_PAT}",
				"x-api-key":     "ghp_plain",
			}}
			tr, err := buildTransport("remote", spec, nil)
			if err != nil {
				t.Fatal(err)
			}
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "ark-test", Version: "1"}, nil)
			_, _ = client.Connect(context.Background(), tr, nil)
			if seen != tc.want {
				t.Fatalf("header %s = %q, want %q", tc.header, seen, tc.want)
			}
		})
	}
}

func TestManagerConnectsWithHeaderToken(t *testing.T) {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "key-test", Version: "1"}, nil)
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "search", Description: "search"}, func(_ context.Context, _ *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, any, error) {
		return &mcpsdk.CallToolResult{}, nil, nil
	})
	mcpHandler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return server }, nil)
	var gotKey string
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("X-Api-Key")
		if gotKey != "plain-secret" {
			http.Error(w, "invalid key", http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	}))
	defer httpServer.Close()

	cfgPath := filepath.Join(t.TempDir(), "mcp.json")
	cfg := &Config{Version: 1, Servers: map[string]ServerSpec{
		"remote": {
			Transport: "http",
			URL:       httpServer.URL + "/mcp",
			Headers:   map[string]string{"x-api-key": "plain-secret"},
		},
	}}
	if err := SaveConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	m := NewManager(cfgPath, testGuard(t))
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	deadline := time.Now().Add(5 * time.Second)
	for {
		v := m.Snapshot().byID["remote"]
		if v.Status == StatusConnected {
			if len(v.Tools) != 1 || v.Tools[0].RawName != "search" {
				t.Fatalf("view = %+v", v)
			}
			break
		}
		if v.Status == StatusError || time.Now().After(deadline) {
			t.Fatalf("server status = %q, err = %s", v.Status, v.Err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if gotKey != "plain-secret" {
		t.Fatalf("server received key %q", gotKey)
	}
}
