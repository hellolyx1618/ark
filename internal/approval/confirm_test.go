package approval

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/hellolyx1618/ark/internal/config"
)

type testContext struct {
	adkagent.StrictContextMock
	sessionID    string
	confirmation *toolconfirmation.ToolConfirmation
	hint         string
	payload      any
	requests     int
}

func newTestContext() *testContext {
	return &testContext{
		StrictContextMock: adkagent.NewStrictContextMock(context.Background()),
		sessionID:         "session-1",
	}
}

func (c *testContext) SessionID() string { return c.sessionID }
func (c *testContext) ToolConfirmation() *toolconfirmation.ToolConfirmation {
	return c.confirmation
}
func (c *testContext) RequestConfirmation(hint string, payload any) error {
	c.requests++
	c.hint = hint
	c.payload = payload
	return nil
}

func TestCheckApprovalDefaultPayload(t *testing.T) {
	guard, err := NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestContext()
	args := map[string]any{"q": "cat"}
	err = CheckApproval(ctx, guard, "photos_search", args)
	if !errors.Is(err, adktool.ErrConfirmationRequired) {
		t.Fatalf("CheckApproval error = %v, want ErrConfirmationRequired", err)
	}
	if ctx.requests != 1 {
		t.Fatalf("confirmation requests = %d, want 1", ctx.requests)
	}
	payload, ok := ctx.payload.(map[string]any)
	if !ok {
		t.Fatalf("payload = %#v", ctx.payload)
	}
	if payload["kind"] != "tool" || payload["tool_name"] != "photos_search" {
		t.Fatalf("payload = %#v", payload)
	}
	if payload["args"] == nil || payload["options"] == nil {
		t.Fatalf("payload missing args/options: %#v", payload)
	}
	if ctx.hint == "" {
		t.Fatal("hint should not be empty")
	}
}

func TestCheckApprovalCustomHintPayloadAndScopes(t *testing.T) {
	guard, err := NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestContext()
	custom := map[string]any{
		"kind": "file_diff",
		"path": "/tmp/report.md",
		"diff": map[string]any{"lines": 3},
	}
	err = CheckApproval(ctx, guard, "edit_file", map[string]any{"path": "/tmp/report.md"},
		WithHint("编辑会话目录外的文件：/tmp/report.md"),
		WithPayload(custom),
		WithScopes(ScopeOnce, ScopeAlways),
	)
	if !errors.Is(err, adktool.ErrConfirmationRequired) {
		t.Fatalf("CheckApproval error = %v, want ErrConfirmationRequired", err)
	}
	if ctx.hint != "编辑会话目录外的文件：/tmp/report.md" {
		t.Fatalf("hint = %q", ctx.hint)
	}
	payload, ok := ctx.payload.(map[string]any)
	if !ok {
		t.Fatalf("payload = %#v", ctx.payload)
	}
	if payload["kind"] != "file_diff" || payload["path"] != "/tmp/report.md" {
		t.Fatalf("payload = %#v", payload)
	}
	if payload["tool_name"] != "edit_file" {
		t.Fatalf("payload tool_name = %#v", payload["tool_name"])
	}
	scopes, ok := payload["options"].([]Scope)
	if !ok || len(scopes) != 2 || scopes[0] != ScopeOnce || scopes[1] != ScopeAlways {
		t.Fatalf("payload options = %#v", payload["options"])
	}
	if _, ok := custom["options"]; ok {
		t.Fatal("caller payload map should not be mutated")
	}
	if _, ok := custom["tool_name"]; ok {
		t.Fatal("caller payload map should not be mutated")
	}
}

func TestCheckApprovalResumeRecordsSessionScope(t *testing.T) {
	guard, err := NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestContext()
	ctx.confirmation = &toolconfirmation.ToolConfirmation{
		Confirmed: true,
		Payload:   map[string]any{"scope": string(ScopeSession)},
	}
	if err := CheckApproval(ctx, guard, "photos_search", nil, WithUnconstrained()); err != nil {
		t.Fatalf("CheckApproval error = %v", err)
	}
	if ctx.requests != 0 {
		t.Fatalf("confirmation requests = %d, want 0 after resume", ctx.requests)
	}
	if got := guard.Evaluate("session-1", "photos_search", nil); got != DecisionAllow {
		t.Fatalf("Evaluate = %v, want allow", got)
	}
	if got := guard.Evaluate("session-2", "photos_search", nil); got != DecisionAsk {
		t.Fatalf("other session Evaluate = %v, want ask", got)
	}
}

func TestCheckApprovalResumeRecordsConstrainedScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	guard, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	constraints := &Constraints{ArgExact: map[string]any{"path": "/tmp/a.md"}}
	ctx := newTestContext()
	err = CheckApproval(ctx, guard, "write_file", map[string]any{"path": "/tmp/a.md"},
		WithConstraints(constraints))
	if !errors.Is(err, adktool.ErrConfirmationRequired) {
		t.Fatalf("CheckApproval error = %v, want ErrConfirmationRequired", err)
	}
	payload, ok := ctx.payload.(map[string]any)
	if !ok || payload["constraints"] != constraints {
		t.Fatalf("payload 应携带约束：%#v", ctx.payload)
	}
	if options, ok := payload["options"].([]Scope); !ok || len(options) != 3 {
		t.Fatalf("payload 应携带 once/session/always：%#v", payload)
	}

	resume := newTestContext()
	resume.confirmation = &toolconfirmation.ToolConfirmation{
		Confirmed: true,
		Payload:   map[string]any{"scope": string(ScopeAlways)},
	}
	if err := CheckApproval(resume, guard, "write_file", map[string]any{"path": "/tmp/a.md"},
		WithConstraints(constraints)); err != nil {
		t.Fatalf("resume error = %v", err)
	}

	reloaded, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Evaluate("s2", "write_file", map[string]any{"path": "/tmp/a.md"}); got != DecisionAllow {
		t.Fatalf("同路径 Evaluate = %v, want allow", got)
	}
	if got := reloaded.Evaluate("s2", "write_file", map[string]any{"path": "/tmp/b.md"}); got != DecisionAsk {
		t.Fatalf("其他路径 Evaluate = %v, want ask", got)
	}
}

func TestCheckApprovalPersistentScopeRequiresConstraints(t *testing.T) {
	guard, err := NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestContext()
	ctx.confirmation = &toolconfirmation.ToolConfirmation{
		Confirmed: true,
		Payload:   map[string]any{"scope": string(ScopeAlways)},
	}
	if err := CheckApproval(ctx, guard, "write_file", nil); err == nil {
		t.Fatal("未声明约束时持久化决策应失败")
	}
	if got := guard.Evaluate("session-1", "write_file", nil); got != DecisionAsk {
		t.Fatalf("失败后不应写入规则：%v", got)
	}
}

func TestRecordDecisionUpsertByConstraintScope(t *testing.T) {
	guard, err := NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	ruleA := RuleScope{Constraints: &Constraints{ArgExact: map[string]any{"path": "/tmp/a.md"}}}
	ruleB := RuleScope{Constraints: &Constraints{ArgExact: map[string]any{"path": "/tmp/b.md"}}}
	if err := guard.RecordDecision(ActionAllow, ScopeAlways, "s1", "write_file", ruleA); err != nil {
		t.Fatal(err)
	}
	if err := guard.RecordDecision(ActionAllow, ScopeAlways, "s1", "write_file", ruleB); err != nil {
		t.Fatal(err)
	}
	// 同范围重复授权应幂等，不产生重复规则。
	if err := guard.RecordDecision(ActionAllow, ScopeAlways, "s1", "write_file", ruleA); err != nil {
		t.Fatal(err)
	}
	rules := guard.ListAlwaysRules()
	if len(rules) != 2 {
		t.Fatalf("规则数 = %d, want 2: %#v", len(rules), rules)
	}
	if got := guard.Evaluate("s2", "write_file", map[string]any{"path": "/tmp/a.md"}); got != DecisionAllow {
		t.Fatalf("/tmp/a.md Evaluate = %v, want allow", got)
	}
	if got := guard.Evaluate("s2", "write_file", map[string]any{"path": "/tmp/b.md"}); got != DecisionAllow {
		t.Fatalf("/tmp/b.md Evaluate = %v, want allow", got)
	}
}

func TestRecordDecisionRejectsDeny(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	guard, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	scope := RuleScope{Constraints: &Constraints{ArgExact: map[string]any{"path": "/tmp/a.md"}}}
	for _, s := range []Scope{ScopeSession, ScopeAlways} {
		if err := guard.RecordDecision(ActionDeny, s, "s1", "write_file", scope); err == nil {
			t.Errorf("scope=%s 的 deny 决策不应落盘", s)
		}
	}
	if len(guard.ListAlwaysRules()) != 0 {
		t.Fatalf("不应写入任何规则：%#v", guard.ListAlwaysRules())
	}
	ctx := newTestContext()
	ctx.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: false}
	if err := CheckApproval(ctx, guard, "write_file", map[string]any{"path": "/tmp/a.md"}, WithConstraints(scope.Constraints)); !errors.Is(err, adktool.ErrConfirmationRejected) {
		t.Fatalf("拒绝应返回 ErrConfirmationRejected，实际 %v", err)
	}
	if len(guard.ListAlwaysRules()) != 0 {
		t.Fatalf("审批拒绝不应写入 deny 规则：%#v", guard.ListAlwaysRules())
	}
}

func TestArgPrefixRespectsPathBoundary(t *testing.T) {
	guard, err := NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.AddAlwaysRule(Rule{
		Effect:      ActionAllow,
		ToolName:    "write_file",
		Constraints: &Constraints{ArgPrefix: map[string]string{"path": "/tmp/a"}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		want Decision
	}{
		{"/tmp/a", DecisionAllow},
		{"/tmp/a/file.md", DecisionAllow},
		{"/tmp/ab", DecisionAsk},
		{"/tmp/ab/file.md", DecisionAsk},
	} {
		if got := guard.Evaluate("s1", "write_file", map[string]any{"path": tc.path}); got != tc.want {
			t.Errorf("path=%q Evaluate = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestEvaluateRulePrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	guard, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.AddAlwaysRule(Rule{
		Effect:      ActionAllow,
		ToolName:    "run_command",
		Constraints: &Constraints{ArgExact: map[string]any{"command": "pwd"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := guard.AddAlwaysRule(Rule{
		Effect:      ActionDeny,
		ToolName:    "run_command",
		Constraints: &Constraints{ArgExact: map[string]any{"command": "rm -rf /"}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		command string
		want    Decision
	}{
		{"rm -rf /", DecisionDeny},
		{"pwd", DecisionAllow},
		{"ls", DecisionAsk},
	} {
		if got := guard.Evaluate("s1", "run_command", map[string]any{"command": tc.command}); got != tc.want {
			t.Errorf("command=%q Evaluate = %v, want %v", tc.command, got, tc.want)
		}
	}

	// 用户点「始终允许」后同范围免审，落盘重载仍然生效。
	ruleScope := RuleScope{Constraints: &Constraints{ArgExact: map[string]any{"command": "ls"}}}
	if err := guard.RecordDecision(ActionAllow, ScopeAlways, "s1", "run_command", ruleScope); err != nil {
		t.Fatal(err)
	}
	if got := guard.Evaluate("s2", "run_command", map[string]any{"command": "ls"}); got != DecisionAllow {
		t.Fatalf("始终允许后 Evaluate = %v, want allow", got)
	}
	reloaded, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Evaluate("s2", "run_command", map[string]any{"command": "ls"}); got != DecisionAllow {
		t.Fatalf("重载后 Evaluate = %v, want allow", got)
	}
}

func TestProtectedPolicyPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	guard, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	for _, raw := range []string{
		path,
		filepath.Join(dir, ".", "allowlist.json"),
	} {
		if !guard.IsProtectedPath(raw) {
			t.Errorf("IsProtectedPath(%q) = false, want true", raw)
		}
	}
	if guard.IsProtectedPath(filepath.Join(dir, "policy.json")) {
		t.Fatal("未配置控制面清单时，同目录其他文件不应被判为策略文件")
	}
	if !guard.CheckProtectedArgs(map[string]any{"path": path}) {
		t.Fatal("CheckProtectedArgs 应命中直接路径")
	}
	if !guard.CheckProtectedArgs(map[string]any{"command": "echo x > " + path}) {
		t.Fatal("CheckProtectedArgs 应命中命令中的路径")
	}
	if !guard.CheckProtectedArgs(map[string]any{"paths": []any{path}}) {
		t.Fatal("CheckProtectedArgs 应递归检查数组")
	}
	if guard.CheckProtectedArgs(map[string]any{"path": filepath.Join(dir, "policy.json")}) {
		t.Fatal("未配置控制面清单时不应误命中其他文件")
	}
	if !guard.CheckProtectedCommand("echo '{}' > allowlist.json", dir) {
		t.Fatal("策略文件所在目录下的相对文件名也应命中")
	}
	if !guard.CheckProtectedCommand("echo '{}' > allowlist.json", t.TempDir()) {
		t.Fatal("其他工作目录下的相对文件名不应命中")
	}
}

func TestProtectedControlPlanePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	paths := config.Paths{RootDir: filepath.Join(home, ".myark")}
	guard, err := NewGuard(paths.AllowlistFile(), WithProtectedPaths(paths.ControlFiles()...))
	if err != nil {
		t.Fatal(err)
	}

	protected := make(map[string]bool)
	for _, p := range guard.ProtectedPaths() {
		protected[p] = true
	}
	for _, name := range []string{
		"allowlist.json", "policy.json", "mcp.json", "mcp-oauth.json",
		"langfuse.json", "ark.db", "ark.db-wal", "ark.db-shm", "ark.db-journal",
	} {
		full := filepath.Join(paths.RootDir, name)
		if !protected[canonicalControlPath(full)] {
			t.Errorf("ProtectedPaths 缺少 %s", name)
		}
		for _, raw := range []string{
			full,
			"~/.myark/" + name,
			".myark/" + name,
			name,
		} {
			if !guard.IsProtectedPath(raw) {
				t.Errorf("IsProtectedPath(%q) = false，期望 true", raw)
			}
		}
		if !guard.CheckProtectedArgs(map[string]any{"path": full}) {
			t.Errorf("CheckProtectedArgs 应命中 %s", name)
		}
		if !guard.CheckProtectedArgs(map[string]any{"command": "echo x > " + full}) {
			t.Errorf("CheckProtectedArgs 应命中命令中的 %s", name)
		}
		if !guard.CheckProtectedCommand("echo x > "+full, t.TempDir()) {
			t.Errorf("CheckProtectedCommand 应命中 %s", name)
		}
	}

	for _, command := range []string{
		"echo '{}' > policy.json",
		"cd ~/.myark && rm policy.json",
		"rm -rf ~/.myark",
		"pwd",
	} {
		cwd := t.TempDir()
		if command == "pwd" {
			cwd = paths.RootDir
		}
		if !guard.CheckProtectedCommand(command, cwd) {
			t.Errorf("CheckProtectedCommand(%q, %q) = false，期望 true", command, cwd)
		}
	}

	notes := filepath.Join(paths.RootDir, "notes.md")
	if guard.IsProtectedPath(notes) || guard.CheckProtectedArgs(map[string]any{"path": notes}) {
		t.Fatal("控制面目录中的普通文件不应被判为受保护文件")
	}
	if !guard.CheckProtectedCommand("cat "+notes, t.TempDir()) {
		t.Fatal("shell 命令提及控制面目录时也应保守拒绝")
	}
	homeNote := filepath.Join(home, "notes.md")
	if guard.CheckProtectedCommand("cat "+homeNote, t.TempDir()) {
		t.Fatal("普通文件命令不应被控制面规则拦截")
	}
	other := filepath.Join(home, "MyArk", "policy.json")
	if guard.IsProtectedPath(other) || guard.CheckProtectedArgs(map[string]any{"path": other}) {
		t.Fatal("用户工作区里的同名文件不应被误拦")
	}
	if guard.CheckProtectedArgs(map[string]any{"content": "请说明 policy.json 的用途"}) {
		t.Fatal("普通文本中出现控制面文件名不应被误拦")
	}
}

func TestCheckDenyOnlyMatchesDenyRules(t *testing.T) {
	guard, err := NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.AddAlwaysRule(Rule{
		Effect:      ActionAllow,
		ToolName:    "write_file",
		Constraints: &Constraints{ArgPrefix: map[string]string{"path": "/tmp/private"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := guard.AddAlwaysRule(Rule{
		Effect:      ActionDeny,
		ToolName:    "write_file",
		Constraints: &Constraints{ArgExact: map[string]any{"path": "/tmp/private/secret.md"}},
	}); err != nil {
		t.Fatal(err)
	}
	if guard.CheckDeny("s1", "write_file", map[string]any{"path": "/tmp/private/note.md"}) {
		t.Fatal("CheckDeny 不应命中 allow 规则")
	}
	if got := guard.Evaluate("s1", "write_file", map[string]any{"path": "/tmp/private/note.md"}); got != DecisionAllow {
		t.Fatalf("Evaluate = %v, want allow", got)
	}
	if !guard.CheckDeny("s1", "write_file", map[string]any{"path": "/tmp/private/secret.md"}) {
		t.Fatal("CheckDeny 应命中 deny 规则")
	}
	if got := guard.Evaluate("s1", "write_file", map[string]any{"path": "/tmp/private/secret.md"}); got != DecisionDeny {
		t.Fatalf("deny 应压过 allow：%v", got)
	}
}

func TestClearSessionRemovesOnlySessionRules(t *testing.T) {
	guard, err := NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	scope := RuleScope{Constraints: &Constraints{ArgExact: map[string]any{"path": "/tmp/a.md"}}}
	for _, sid := range []string{"s1", "s2"} {
		if err := guard.RecordDecision(ActionAllow, ScopeSession, sid, "write_file", scope); err != nil {
			t.Fatal(err)
		}
	}
	if err := guard.RecordDecision(ActionAllow, ScopeAlways, "s3", "read_file", scope); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"path": "/tmp/a.md"}
	if got := guard.Evaluate("s1", "write_file", args); got != DecisionAllow {
		t.Fatalf("清理前 s1 = %v, want allow", got)
	}

	guard.ClearSession("s1")
	if got := guard.Evaluate("s1", "write_file", args); got != DecisionAsk {
		t.Fatalf("清理后 s1 = %v, want ask", got)
	}
	// 会话 ID 复用时不应沿用旧授权。
	if err := guard.RecordDecision(ActionAllow, ScopeSession, "s1", "read_file", scope); err != nil {
		t.Fatal(err)
	}
	if got := guard.Evaluate("s1", "write_file", args); got != DecisionAsk {
		t.Fatalf("ID 复用后旧授权不应生效：%v", got)
	}
	if got := guard.Evaluate("s2", "write_file", args); got != DecisionAllow {
		t.Fatalf("其他会话规则不应被清理：%v", got)
	}
	if got := guard.Evaluate("s3", "read_file", args); got != DecisionAllow {
		t.Fatalf("持久化规则不应被清理：%v", got)
	}
	if len(guard.sessionRules) != 2 {
		t.Fatalf("sessionRules 长度 = %d, want 2（s2 与复用后的 s1）", len(guard.sessionRules))
	}
	guard.ClearSession("")
	if got := guard.Evaluate("s2", "write_file", args); got != DecisionAllow {
		t.Fatalf("空 sessionID 清理不应影响已有规则：%v", got)
	}
}
