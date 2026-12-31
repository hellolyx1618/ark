package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

import (
	"github.com/egoist/mygo/ui"
	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/mcp"
)

func testGuard(t *testing.T) *approval.Guard {
	t.Helper()
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	return guard
}

func TestParseMCPFormHelpers(t *testing.T) {
	args := parseMCPArgs("-y\n@modelcontextprotocol/server-everything\n\n")
	if len(args) != 2 || args[0] != "-y" || args[1] != "@modelcontextprotocol/server-everything" {
		t.Fatalf("args = %#v", args)
	}
	env, err := parseMCPKeyValues("A=1\n# comment\nB=x=y\n", "=", "环境变量")
	if err != nil {
		t.Fatal(err)
	}
	if env["A"] != "1" || env["B"] != "x=y" || len(env) != 2 {
		t.Fatalf("env = %#v", env)
	}
	headers, err := parseMCPKeyValues("Authorization: Bearer abc\nX-Test: 1\n", ":", "请求头")
	if err != nil {
		t.Fatal(err)
	}
	if headers["Authorization"] != "Bearer abc" || headers["X-Test"] != "1" {
		t.Fatalf("headers = %#v", headers)
	}
	if _, err := parseMCPKeyValues("no separator", "=", "环境变量"); err == nil {
		t.Fatal("invalid line should fail")
	}
	if _, err := parseMCPKeyValues("A=1\nA=2", "=", "环境变量"); err == nil {
		t.Fatal("duplicate key should fail")
	}
}

func TestFormatMCPFormKeyValues(t *testing.T) {
	got := formatKeyValues(map[string]string{"B": "2", "A": "1"}, ": ")
	if got != "A: 1\nB: 2" {
		t.Fatalf("format = %q", got)
	}
}

func TestSaveMCPFormFromDialog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	m := NewModel(Deps{MCP: mcp.NewManager(path, testGuard(t)), Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(1)
	m.MCPDialogOpen.Set(true)
	m.MCPFormID.Set("echo")
	m.MCPFormCommand.Set("/bin/echo")
	m.MCPFormEnabled.Set(false)
	tt := ui.NewTester(func() { View(m) }, 1100, 760)
	if err := tt.Click("保存 MCP 服务"); err != nil {
		t.Fatal(err)
	}
	cfg, err := mcp.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := cfg.Servers["echo"]
	if !ok || spec.Command != "/bin/echo" || spec.IsEnabled() {
		t.Fatalf("server = %+v, ok=%v", spec, ok)
	}
}

func TestSaveMCPFormPreregisteredOAuth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	m := NewModel(Deps{MCP: mcp.NewManager(path, testGuard(t)), Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(1)
	m.MCPDialogOpen.Set(true)
	m.MCPFormID.Set("github")
	m.MCPFormTransport.Set(1)
	m.MCPFormURL.Set("https://api.githubcopilot.com/mcp/")
	m.MCPFormOAuth.Set(true)
	m.MCPFormClientID.Set("Ov23li-test")
	m.MCPFormClientSecret.Set("secret-test")
	m.MCPFormRedirectURI.Set("http://127.0.0.1:39271/callback")

	tt := ui.NewTester(func() { View(m) }, 1100, 760)
	if err := tt.Click("保存 MCP 服务"); err != nil {
		t.Fatal(err)
	}
	cfg, err := mcp.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	auth := cfg.Servers["github"].Auth
	if auth == nil || !auth.IsPreregistered() || auth.ClientID != "Ov23li-test" ||
		auth.ClientSecret != "secret-test" || auth.RedirectURI != "http://127.0.0.1:39271/callback" {
		t.Fatalf("saved auth = %+v", auth)
	}

	m.OpenEditMCPDialog("github")
	if !m.MCPFormOAuth.Get() || m.MCPFormClientID.Get() != "Ov23li-test" ||
		m.MCPFormClientSecret.Get() != "secret-test" || m.MCPFormRedirectURI.Get() != "http://127.0.0.1:39271/callback" {
		t.Fatalf("form not backfilled: oauth=%v id=%q secret=%q redirect=%q",
			m.MCPFormOAuth.Get(), m.MCPFormClientID.Get(), m.MCPFormClientSecret.Get(), m.MCPFormRedirectURI.Get())
	}
}

func TestMCPFileEditorSavesValidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"servers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel(Deps{MCPPath: path, Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(1)
	m.OpenMCPFile()
	m.MCPFileText.Set(`{"version":1,"servers":{"x":{"transport":"http","url":"https://example.com/mcp"}},"future":1}`)
	tt := ui.NewTester(func() { View(m) }, 1100, 760)
	if err := tt.Click("保存并重载 mcp.json"); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"x"`) || !strings.Contains(string(body), `"future":1`) {
		t.Fatalf("saved file = %s", body)
	}
	if m.MCPFileErr.Get() != "" {
		t.Fatalf("save error = %q", m.MCPFileErr.Get())
	}
}

func TestMCPFileEditorRejectsInvalidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	original := `{"version":1,"servers":{}}`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel(Deps{MCPPath: path, Sidecar: ui.NewSignal(false)})
	m.Tab.Set(4)
	m.ExtTab.Set(1)
	m.OpenMCPFile()
	m.MCPFileText.Set(`{"version":1,"servers":{"bad-id":{"transport":"stdio","command":"x"}}}`)
	tt := ui.NewTester(func() { View(m) }, 1100, 760)
	if err := tt.Click("保存并重载 mcp.json"); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != original {
		t.Fatalf("invalid config should not be written: %s", body)
	}
	if m.MCPFileErr.Get() == "" {
		t.Fatal("expected validation error")
	}
}
