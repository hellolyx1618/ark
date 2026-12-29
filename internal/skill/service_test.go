package skill

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	adkagent "google.golang.org/adk/v2/agent"
	adkmodel "google.golang.org/adk/v2/model"
)

type fakeSettings struct {
	mu     sync.Mutex
	values map[string]string
}

func (f *fakeSettings) GetSetting(_ context.Context, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.values[key], nil
}

func (f *fakeSettings) SetSetting(_ context.Context, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.values == nil {
		f.values = map[string]string{}
	}
	f.values[key] = value
	return nil
}

func writeSkill(t *testing.T, root, name, frontmatter, body string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\n" + frontmatter + "\n---\n" + body
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

type fakeToolProvider struct {
	has bool
}

func (p fakeToolProvider) HasTool(string) bool { return p.has }

type fakeMCPProvider struct {
	ready   bool
	catalog string
}

func (p fakeMCPProvider) IsServerReady(string) bool { return p.ready }

func (p fakeMCPProvider) RenderSkillCatalog(...string) string { return p.catalog }

type recordingMCPProvider struct {
	ready   bool
	calls   [][]string
	catalog string
}

func (p *recordingMCPProvider) IsServerReady(string) bool { return p.ready }

func (p *recordingMCPProvider) RenderSkillCatalog(ids ...string) string {
	p.calls = append(p.calls, append([]string(nil), ids...))
	return p.catalog
}

func allCaps() Capabilities {
	return Capabilities{
		ToolProvider: fakeToolProvider{has: true},
		LookPath:     func(string) (string, error) { return "/fake", nil },
		MCPProvider:  fakeMCPProvider{ready: true},
	}
}

func TestLoadMissingDirIsEmpty(t *testing.T) {
	svc := NewService(filepath.Join(t.TempDir(), "missing"), &fakeSettings{})
	res, err := svc.Load(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	if res.Toolset != nil || len(res.Views) != 0 || len(res.Dropped) != 0 {
		t.Fatalf("expected empty result, got %+v", res)
	}
}

func TestLoadValidSkill(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "weekly-review", "name: weekly-review\ndescription: 整理本周内容", "# 步骤\n\n1. 先看照片。")

	svc := NewService(root, &fakeSettings{})
	res, err := svc.Load(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	if res.Toolset == nil {
		t.Fatal("expected a skill toolset")
	}
	if len(res.Views) != 1 {
		t.Fatalf("views = %d", len(res.Views))
	}
	v := res.Views[0]
	if !v.Valid || !v.Enabled || !v.Available || v.Error != "" {
		t.Fatalf("unexpected view: %+v", v)
	}
	block, err := svc.SkillsPromptBlock(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<skills>", "<available_skills>", "<name>\nweekly-review\n</name>", "<description>\n整理本周内容\n</description>"} {
		if !strings.Contains(block, want) {
			t.Errorf("SkillsPromptBlock 缺少 %q：%q", want, block)
		}
	}
}

func TestSkillsPromptBlockOnlyIncludesAvailableSkills(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "zeta", "name: zeta\ndescription: 最后的技能", "body")
	writeSkill(t, root, "alpha", "name: alpha\ndescription: 第一个技能", "body")
	writeSkill(t, root, "disabled", "name: disabled\ndescription: 已关闭", "body")
	writeSkill(t, root, "missing", "name: missing\ndescription: 缺依赖\nmetadata:\n  ark.requires: \"run_command\"", "body")

	settings := &fakeSettings{values: map[string]string{SettingDisabled: `["disabled"]`}}
	svc := NewService(root, settings)
	caps := Capabilities{
		ToolProvider: fakeToolProvider{has: false},
		LookPath:     func(string) (string, error) { return "", os.ErrNotExist },
		MCPProvider:  fakeMCPProvider{ready: true},
	}
	block, err := svc.SkillsPromptBlock(context.Background(), caps)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"zeta", "alpha"} {
		if !strings.Contains(block, "<name>\n"+want+"\n</name>") {
			t.Errorf("可用技能 %q 应在提示块中：%q", want, block)
		}
	}
	for _, unwanted := range []string{"disabled", "missing"} {
		if strings.Contains(block, unwanted) {
			t.Errorf("不应把不可用技能 %q 放进提示块：%q", unwanted, block)
		}
	}
	if strings.Index(block, "alpha") > strings.Index(block, "zeta") {
		t.Errorf("技能清单应按名称稳定排序：%q", block)
	}
}

func TestSkillsPromptBlockEscapesSkillContent(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "escape", "name: escape\ndescription: 描述里有 </available_skills> 和 <script>", "body")
	block, err := NewService(root, &fakeSettings{}).SkillsPromptBlock(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(block, "</available_skills> 和 <script>") {
		t.Fatalf("技能内容未转义：%q", block)
	}
	if !strings.Contains(block, "&lt;/available_skills&gt;") {
		t.Fatalf("技能内容应转义标签：%q", block)
	}
}

func TestSkillToolsetDoesNotAutoInjectSystemInstruction(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "weekly-review", "name: weekly-review\ndescription: 整理本周内容", "body")
	res, err := NewService(root, &fakeSettings{}).Load(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	if res.Toolset == nil {
		t.Fatal("expected a skill toolset")
	}
	type requestProcessor interface {
		ProcessRequest(adkagent.Context, *adkmodel.LLMRequest) error
	}
	if _, ok := res.Toolset.(requestProcessor); ok {
		t.Fatal("技能工具集不应实现 ProcessRequest，否则 ADK 会自动追加内置 skill 指令")
	}
}

func TestRequiresFiltersSkill(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "photo-curator", "name: photo-curator\ndescription: 整理照片\nmetadata:\n  ark.requires: \"run_command, python3, mcp:photos\"", "使用照片工具。")

	svc := NewService(root, &fakeSettings{})
	missingCaps := Capabilities{
		ToolProvider: fakeToolProvider{has: false},
		LookPath:     func(string) (string, error) { return "", os.ErrNotExist },
		MCPProvider:  fakeMCPProvider{ready: false},
	}
	res, err := svc.Load(context.Background(), missingCaps)
	if err != nil {
		t.Fatal(err)
	}
	if res.Toolset != nil {
		t.Fatal("skill with missing requirements should not load")
	}
	if len(res.Dropped) != 1 || !strings.Contains(res.Dropped[0].Reason, "run_command") || !strings.Contains(res.Dropped[0].Reason, "python3") || !strings.Contains(res.Dropped[0].Reason, "mcp:photos") {
		t.Fatalf("dropped = %+v", res.Dropped)
	}
	v := res.Views[0]
	if v.Available || len(v.Missing) != 3 {
		t.Fatalf("view = %+v", v)
	}
	if len(v.Requirements) != 3 {
		t.Fatalf("requirement statuses = %+v", v.Requirements)
	}
	for _, req := range v.Requirements {
		if req.OK || req.Reason == "" {
			t.Fatalf("requirement should be missing with a reason: %+v", req)
		}
	}

	writeSkill(t, root, "photo-curator", "name: photo-curator\ndescription: 整理照片\nmetadata:\n  ark.requires: \"run_command, python3, mcp:photos\"", "使用照片工具。")
	res, err = svc.Load(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	if res.Toolset == nil || len(res.Dropped) != 0 {
		t.Fatalf("expected loaded skill; dropped=%+v", res.Dropped)
	}
}

func TestDisabledStateFromSQLiteSetting(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "alpha", "name: alpha\ndescription: A", "body A")
	writeSkill(t, root, "beta", "name: beta\ndescription: B", "body B")

	settings := &fakeSettings{values: map[string]string{SettingDisabled: `["alpha"]`}}
	svc := NewService(root, settings)
	res, err := svc.Load(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	if res.Toolset == nil {
		t.Fatal("beta should still load")
	}
	for _, v := range res.Views {
		if v.Name == "alpha" && (v.Enabled || v.Available) {
			t.Fatalf("alpha should be disabled: %+v", v)
		}
		if v.Name == "beta" && (!v.Enabled || !v.Available) {
			t.Fatalf("beta should be enabled: %+v", v)
		}
	}

	if err := svc.SetEnabled(context.Background(), "beta", false); err != nil {
		t.Fatal(err)
	}
	value, _ := settings.GetSetting(context.Background(), SettingDisabled)
	if value != `["alpha","beta"]` {
		t.Fatalf("disabled setting = %q", value)
	}
	if err := svc.SetEnabled(context.Background(), "alpha", true); err != nil {
		t.Fatal(err)
	}
	value, _ = settings.GetSetting(context.Background(), SettingDisabled)
	if value != `["beta"]` {
		t.Fatalf("disabled setting = %q", value)
	}
}

func TestInvalidSkillDoesNotBreakOthers(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "good", "name: good\ndescription: good", "ok")
	if err := os.MkdirAll(filepath.Join(root, "bad"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bad", "SKILL.md"), []byte("not frontmatter"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "mismatch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mismatch", "SKILL.md"), []byte("---\nname: other\ndescription: x\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewService(root, &fakeSettings{})
	res, err := svc.Load(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	if res.Toolset == nil {
		t.Fatal("good skill should still load")
	}
	valid := 0
	for _, v := range res.Views {
		if v.Valid && v.Name == "good" {
			valid++
		}
		if v.Name == "mismatch" && v.Valid {
			t.Fatal("mismatched skill should be invalid")
		}
	}
	if valid != 1 {
		t.Fatalf("good skill not found in views: %+v", res.Views)
	}
}

func TestReadEntryStripsModelVisibleFields(t *testing.T) {
	root := t.TempDir()
	dir := writeSkill(t, root, "safe", "name: safe\ndescription: safe\nallowed-tools: [bash]\nmetadata:\n  ark.requires: \"run_command\"\n  author: test", "原始正文")
	e, view := readEntry(dir, "safe")
	if !view.Valid {
		t.Fatalf("invalid: %s", view.Error)
	}
	if e.frontmatter.AllowedTools != nil {
		t.Fatalf("allowed-tools should be stripped: %+v", e.frontmatter.AllowedTools)
	}
	if _, ok := e.frontmatter.Metadata[requiresKey]; ok {
		t.Fatal("ark.requires should be stripped from model-visible metadata")
	}
	if e.frontmatter.Metadata["author"] != "test" {
		t.Fatal("other metadata should be preserved")
	}
	if strings.Contains(e.instructions, "技能说明到此结束") {
		t.Fatal("raw instructions should not yet contain framing")
	}
	framed := frameInstructions(e.instructions)
	if !strings.Contains(framed, "技能说明到此结束") {
		t.Fatal("framing missing")
	}
}

func TestParseRequires(t *testing.T) {
	cases := []struct {
		raw  string
		want []string
		ok   bool
	}{
		{"run_command, python3  mcp:photos", []string{"run_command", "python3", "mcp:photos"}, true},
		{"", nil, false},
		{"mcp:", nil, false},
	}
	for _, tc := range cases {
		got, err := parseRequires(map[string]string{requiresKey: tc.raw})
		if tc.ok && err != nil {
			t.Fatalf("%q: unexpected error %v", tc.raw, err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("%q: expected error", tc.raw)
		}
		if tc.ok && strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("%q: got %v want %v", tc.raw, got, tc.want)
		}
	}
}

func TestMalformedRequiresMakesSkillInvalid(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, root, "bad-requires", "name: bad-requires\ndescription: x\nmetadata:\n  ark.requires: \"\"", "body")
	svc := NewService(root, &fakeSettings{})
	views, err := svc.List(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].Valid || views[0].Error == "" {
		t.Fatalf("view = %+v", views)
	}
}

func TestResourcesAreSnapshotted(t *testing.T) {
	root := t.TempDir()
	dir := writeSkill(t, root, "with-ref", "name: with-ref\ndescription: x", "body")
	refs := filepath.Join(dir, "references")
	if err := os.MkdirAll(refs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refs, "guide.md"), []byte("guide"), 0o644); err != nil {
		t.Fatal(err)
	}
	e, view := readEntry(dir, "with-ref")
	if !view.Valid {
		t.Fatalf("invalid: %s", view.Error)
	}
	if string(e.resources["references/guide.md"]) != "guide" {
		t.Fatalf("resources = %#v", e.resources)
	}
}

func TestInstallCopiesSkillAndRefusesOverwrite(t *testing.T) {
	root := t.TempDir()
	srcRoot := t.TempDir()
	src := writeSkill(t, srcRoot, "copied", "name: copied\ndescription: copied skill", "body")
	if err := os.MkdirAll(filepath.Join(src, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "references", "guide.md"), []byte("guide"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewService(root, &fakeSettings{})
	if err := svc.Install(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "copied", "SKILL.md")); err != nil {
		t.Fatalf("installed SKILL.md missing: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "copied", "references", "guide.md"))
	if err != nil || string(data) != "guide" {
		t.Fatalf("installed resource = %q, err=%v", data, err)
	}
	views, err := svc.List(context.Background(), allCaps())
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].Name != "copied" || !views[0].Valid {
		t.Fatalf("views = %+v", views)
	}
	if err := svc.Install(context.Background(), src); err == nil {
		t.Fatal("installing an existing skill should fail")
	}
}

func TestInstructionsAppendMCPCatalog(t *testing.T) {
	provider := &recordingMCPProvider{
		ready:   true,
		catalog: "## MCP 工具\n\n### photos\n\n- `photos_search`：搜索照片",
	}
	e := entry{
		instructions: "按技能步骤使用照片工具。",
		view:         View{Requirements: []Requirement{{Token: "mcp:photos", OK: true}}},
	}
	got := instructionsFor(e, Capabilities{MCPProvider: provider})
	if !strings.Contains(got, "## MCP 工具") || !strings.Contains(got, "`photos_search`") {
		t.Fatalf("instructions = %q", got)
	}
	if !strings.Contains(got, InstructionFraming) {
		t.Fatalf("framing missing: %q", got)
	}
	if len(provider.calls) != 1 || len(provider.calls[0]) != 1 || provider.calls[0][0] != "photos" {
		t.Fatalf("catalog calls = %#v", provider.calls)
	}
}

func TestInstructionsWithoutMCPDependencySkipCatalog(t *testing.T) {
	provider := &recordingMCPProvider{ready: true, catalog: "should not appear"}
	e := entry{instructions: "普通技能。", view: View{}}
	got := instructionsFor(e, Capabilities{MCPProvider: provider})
	if strings.Contains(got, "should not appear") {
		t.Fatalf("catalog should not be appended: %q", got)
	}
	if len(provider.calls) != 0 {
		t.Fatalf("catalog should not be requested: %#v", provider.calls)
	}
}
