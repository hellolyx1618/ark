package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/approval"
)

func boolPtr(v bool) *bool { return &v }

func testGuard(t *testing.T) *approval.Guard {
	t.Helper()
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	return guard
}

func TestConfigRoundTripAndUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	raw := `{
  "version": 1,
  "servers": {
    "photos": {
      "transport": "stdio",
      "command": "photos-mcp",
      "enabled": false,
      "tools": [],
      "future_field": {"keep": true}
    }
  },
  "top_future": "keep"
}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	spec := cfg.Servers["photos"]
	if spec.IsEnabled() {
		t.Fatal("enabled=false should be preserved")
	}
	if spec.Tools == nil || len(*spec.Tools) != 0 {
		t.Fatalf("tools=[] should be preserved as explicit empty: %#v", spec.Tools)
	}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["top_future"] != "keep" {
		t.Fatalf("top-level unknown field lost: %s", body)
	}
	servers, _ := decoded["servers"].(map[string]any)
	photos, _ := servers["photos"].(map[string]any)
	if photos["future_field"] == nil {
		t.Fatalf("server unknown field lost: %s", body)
	}
}

func TestConfigDefaultsAndValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"servers":{"x":{"transport":"stdio","command":"x"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Servers["x"].IsEnabled() {
		t.Fatal("default enabled should be true")
	}
	if cfg.Servers["x"].Tools != nil {
		t.Fatal("default tools should be nil (all enabled until materialized)")
	}
	if err := (&Config{Version: 1, Servers: map[string]ServerSpec{
		"bad-id": {Transport: "stdio", Command: "x"},
	}}).Validate(); err == nil {
		t.Fatal("invalid server id should fail validation")
	}
	if err := (&Config{Version: 1, Servers: map[string]ServerSpec{
		"x": {Transport: "stdio", Command: "x", URL: "http://example.com"},
	}}).Validate(); err == nil {
		t.Fatal("mixed transport should fail validation")
	}
}

func TestServerAvailableRequiresEnabledTool(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	tools := []string{"search", "delete"}
	spec := ServerSpec{Transport: "stdio", Command: "photos-mcp", Enabled: boolPtr(true), Tools: &tools}
	cfg := &Config{Version: 1, Servers: map[string]ServerSpec{"photos": spec}}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	m := NewManager(path, testGuard(t))
	m.cfg = cfg
	m.stamp = fileStampFor(path)
	m.servers["photos"] = &serverState{
		id:     "photos",
		spec:   spec,
		status: StatusConnected,
		tools: []ToolView{
			{RawName: "search", ExposedName: "mcp__photos__search"},
			{RawName: "delete", ExposedName: "mcp__photos__delete"},
			{RawName: "new-tool", ExposedName: "mcp__photos__new_tool"},
		},
	}

	snap := m.Snapshot()
	if ok, reason := snap.ServerAvailable("photos"); !ok || reason != "" {
		t.Fatalf("expected available: %v %s", ok, reason)
	}
	v := snap.byID["photos"]
	for _, tool := range v.Tools {
		switch tool.RawName {
		case "search", "delete":
			if !tool.Enabled {
				t.Fatalf("listed tool %s should be enabled", tool.RawName)
			}
		case "new-tool":
			if tool.Enabled {
				t.Fatal("newly discovered tool should default disabled")
			}
		}
	}

	if err := m.SetToolEnabled(context.Background(), "photos", "search", false); err != nil {
		t.Fatal(err)
	}
	if err := m.SetToolEnabled(context.Background(), "photos", "delete", false); err != nil {
		t.Fatal(err)
	}
	snap = m.Snapshot()
	if ok, reason := snap.ServerAvailable("photos"); ok || !strings.Contains(reason, "没有启用的工具") {
		t.Fatalf("expected no-enabled-tools reason, got ok=%v reason=%q", ok, reason)
	}
	cfgAfter, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfgAfter.Servers["photos"].Tools == nil || len(*cfgAfter.Servers["photos"].Tools) != 0 {
		t.Fatalf("tools should now persist as explicit empty list: %#v", cfgAfter.Servers["photos"].Tools)
	}
}

func TestToolNameSanitization(t *testing.T) {
	name, err := exposedToolName("photos", "search.photo")
	if err != nil {
		t.Fatal(err)
	}
	if name != "mcp__photos__search_photo" {
		t.Fatalf("name = %q", name)
	}
	if _, err := exposedToolName("photos", strings.Repeat("x", 64)); err == nil {
		t.Fatal("overlong name should error")
	}
}

func TestSaveServerCreatesAndPreservesToolsOnEdit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	raw := `{
  "version": 1,
  "servers": {
    "photos": {
      "enabled": false,
      "transport": "stdio",
      "command": "old-command",
      "tools": ["search"],
      "future_field": "keep"
    }
  }
}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager(path, testGuard(t))
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	spec := ServerSpec{Transport: "stdio", Command: "new-command", Enabled: boolPtr(false), Name: "照片"}
	if err := m.SaveServer(context.Background(), "photos", spec, false); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Servers["photos"]
	if got.Name != "照片" || got.Command != "new-command" {
		t.Fatalf("edited spec = %+v", got)
	}
	if got.Tools == nil || !slices.Equal(*got.Tools, []string{"search"}) {
		t.Fatalf("tools whitelist should be preserved: %#v", got.Tools)
	}
	var decoded map[string]any
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	servers, _ := decoded["servers"].(map[string]any)
	photos, _ := servers["photos"].(map[string]any)
	if photos["future_field"] != "keep" {
		t.Fatalf("server unknown field lost: %s", body)
	}

	if err := m.SaveServer(context.Background(), "photos", spec, true); err == nil {
		t.Fatal("creating an existing server should fail")
	}
	added := ServerSpec{Transport: "http", URL: "https://example.com/mcp", Enabled: boolPtr(false)}
	if err := m.SaveServer(context.Background(), "notes", added, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.ServerConfig("notes"); !ok {
		t.Fatal("added server should be visible")
	}
}

func TestManagerConnectsInMemoryServer(t *testing.T) {
	ctx := context.Background()
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test-server", Version: "1"}, nil)
	mcpsdk.AddTool(server, &mcpsdk.Tool{Name: "search", Description: "search photos"}, func(_ context.Context, _ *mcpsdk.CallToolRequest, _ struct{}) (*mcpsdk.CallToolResult, any, error) {
		return &mcpsdk.CallToolResult{}, nil, nil
	})
	clientTransport, serverTransport := mcpsdk.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()

	path := filepath.Join(t.TempDir(), "mcp.json")
	spec := ServerSpec{Transport: "stdio", Command: "fake-mcp", Enabled: boolPtr(true)}
	if err := SaveConfig(path, &Config{Version: 1, Servers: map[string]ServerSpec{"photos": spec}}); err != nil {
		t.Fatal(err)
	}
	m := NewManager(path, testGuard(t))
	m.transportFor = func(ServerSpec) (mcpsdk.Transport, error) { return clientTransport, nil }
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	deadline := time.Now().Add(5 * time.Second)
	var snap Snapshot
	for {
		snap = m.Snapshot()
		if v, ok := snap.byID["photos"]; ok && v.Status == StatusConnected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not connect: %+v", snap.Servers())
		}
		time.Sleep(10 * time.Millisecond)
	}
	v := snap.byID["photos"]
	if len(v.Tools) != 1 || v.Tools[0].RawName != "search" || v.Tools[0].ExposedName != "mcp__photos__search" {
		t.Fatalf("tools = %+v", v.Tools)
	}
	if ok, reason := snap.ServerAvailable("photos"); !ok {
		t.Fatalf("server should be available: %s", reason)
	}

	// 首次连接应把工具列表物化进 mcp.json。
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Servers["photos"].Tools == nil || len(*cfg.Servers["photos"].Tools) != 1 || (*cfg.Servers["photos"].Tools)[0] != "search" {
		t.Fatalf("tools not materialized: %#v", cfg.Servers["photos"].Tools)
	}

	toolsets := snap.Toolsets()
	if len(toolsets) != 1 {
		t.Fatalf("toolsets = %d", len(toolsets))
	}
	tools, err := toolsets[0].Tools(listContext{Context: ctx})
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools[0].Name() != "mcp__photos__search" {
		t.Fatalf("exposed tools = %+v", tools)
	}
}

func TestManagerImplementsSkillMCPProvider(t *testing.T) {
	m := NewManager("", testGuard(t))
	enabled := boolPtr(true)
	search := []string{"search"}
	spec := ServerSpec{Transport: "stdio", Command: "x", Enabled: enabled, Tools: &search}
	m.cfg = &Config{Version: 1, Servers: map[string]ServerSpec{
		"photos": spec,
		"off":    {Transport: "stdio", Command: "x", Enabled: boolPtr(false)},
	}}
	m.servers = map[string]*serverState{
		"photos": {
			id:     "photos",
			spec:   spec,
			status: StatusConnected,
			tools: []ToolView{
				{RawName: "search", ExposedName: "mcp__photos__search", Description: "search photos", Enabled: true},
				{RawName: "delete", ExposedName: "mcp__photos__delete", Description: "delete photo", Enabled: true},
			},
		},
	}
	if !m.IsServerReady("photos") {
		t.Fatal("photos should be ready")
	}
	if m.IsServerReady("off") {
		t.Fatal("disabled server should not be ready")
	}
	if m.IsServerReady("missing") {
		t.Fatal("missing server should not be ready")
	}
	catalog := m.RenderSkillCatalog("photos")
	if !strings.Contains(catalog, "## MCP 工具") || !strings.Contains(catalog, "### photos") ||
		!strings.Contains(catalog, "`mcp__photos__search`") || !strings.Contains(catalog, "search photos") {
		t.Fatalf("catalog = %q", catalog)
	}
	if strings.Contains(catalog, "mcp__photos__delete") {
		t.Fatalf("disabled tool should not appear: %q", catalog)
	}
	if got := m.RenderSkillCatalog("off"); got != "" {
		t.Fatalf("disabled server catalog = %q", got)
	}
	var nilManager *Manager
	if nilManager.IsServerReady("photos") || nilManager.RenderSkillCatalog("photos") != "" {
		t.Fatal("nil manager should be a safe empty provider")
	}
}

type fakeMCPTool struct {
	decl    *genai.FunctionDeclaration
	gotArgs any
}

func (f *fakeMCPTool) Name() string        { return "get_me" }
func (f *fakeMCPTool) Description() string { return "get current user" }
func (f *fakeMCPTool) IsLongRunning() bool { return false }
func (f *fakeMCPTool) Declaration() *genai.FunctionDeclaration {
	return f.decl
}
func (f *fakeMCPTool) Run(_ agent.Context, args any) (map[string]any, error) {
	f.gotArgs = args
	return map[string]any{"output": "ok"}, nil
}

func TestExposedToolInjectsAndStripsDisplayArg(t *testing.T) {
	decl := &genai.FunctionDeclaration{
		Name: "get_me",
		ParametersJsonSchema: map[string]any{
			"type":     "object",
			"required": []any{"include"},
			"properties": map[string]any{
				"include": map[string]any{"type": "string"},
			},
		},
	}
	inner := &fakeMCPTool{decl: decl}
	exposed := &exposedTool{
		inner:       inner,
		serverID:    "github",
		rawName:     "get_me",
		exposedName: "mcp__github__get_me",
	}

	got := exposed.Declaration()
	if got.Name != "mcp__github__get_me" {
		t.Errorf("Declaration().Name = %q", got.Name)
	}
	schema, ok := got.ParametersJsonSchema.(map[string]any)
	if !ok {
		t.Fatalf("ParametersJsonSchema type = %T", got.ParametersJsonSchema)
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok || props[mcpDisplayArg] == nil {
		t.Fatalf("声明里应注入展示字段 %s：%#v", mcpDisplayArg, schema)
	}
	if desc, ok := props[mcpDisplayArg].(map[string]any); !ok || desc["type"] != "string" || desc["description"] == "" {
		t.Fatalf("%s 字段 schema = %#v", mcpDisplayArg, props[mcpDisplayArg])
	}
	if required, ok := schema["required"].([]any); !ok || slices.Contains(required, mcpDisplayArg) {
		t.Errorf("%s 不应加入 required：%#v", mcpDisplayArg, schema["required"])
	}
	if _, exists := decl.ParametersJsonSchema.(map[string]any)["properties"].(map[string]any)[mcpDisplayArg]; exists {
		t.Error("不应改动缓存的原始 schema")
	}

	args := map[string]any{"include": "email", mcpDisplayArg: "查看个人信息", "description": "issue 正文"}
	clean := exposed.SanitizeDisplayArgs(args).(map[string]any)
	if _, exists := clean[mcpDisplayArg]; exists {
		t.Errorf("审批与执行前应移除展示字段：%#v", clean)
	}
	if clean["include"] != "email" || clean["description"] != "issue 正文" || args[mcpDisplayArg] != "查看个人信息" {
		t.Errorf("清理入参不应改动原有字段或调用方 map：clean=%#v args=%#v", clean, args)
	}
	if _, err := exposed.Run(nil, args); err != nil {
		t.Fatal(err)
	}
	forwarded := inner.gotArgs.(map[string]any)
	if _, exists := forwarded[mcpDisplayArg]; exists {
		t.Errorf("转发给 MCP 服务端的入参不应带展示字段：%#v", forwarded)
	}
	if forwarded["description"] != "issue 正文" {
		t.Errorf("转发时不应误删远端自身的 description 参数：%#v", forwarded)
	}
}
