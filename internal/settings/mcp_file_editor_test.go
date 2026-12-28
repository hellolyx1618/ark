package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestMCPFileEditorSavesValidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"servers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel(nil, nil, nil, ui.NewSignal(false))
	m.SetExtensionPaths(path, "")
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
	m := NewModel(nil, nil, nil, ui.NewSignal(false))
	m.SetExtensionPaths(path, "")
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
