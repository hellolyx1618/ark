package tool

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/approval"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/toolconfirmation"
	"google.golang.org/genai"
)

type testContext struct {
	agent.StrictContextMock
	base         context.Context
	sessionID    string
	confirmation *toolconfirmation.ToolConfirmation
	requests     []string
	payloads     []any
}

func newTestContext(ctx context.Context) *testContext {
	return &testContext{
		StrictContextMock: agent.NewStrictContextMock(ctx),
		base:              ctx,
		sessionID:         "session-1",
	}
}

func (c *testContext) SessionID() string { return c.sessionID }
func (c *testContext) ToolConfirmation() *toolconfirmation.ToolConfirmation {
	return c.confirmation
}
func (c *testContext) RequestConfirmation(hint string, payload any) error {
	c.requests = append(c.requests, hint)
	c.payloads = append(c.payloads, payload)
	return nil
}
func (c *testContext) WithAgentTimeout(timeout time.Duration) (agent.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(c.base, timeout)
	cp := *c
	cp.base = ctx
	cp.StrictContextMock = agent.NewStrictContextMock(ctx)
	return &cp, cancel
}

type testTool struct {
	name  string
	decl  *genai.FunctionDeclaration
	calls int
	run   func(agent.Context, any) (map[string]any, error)
}

func (t *testTool) Name() string        { return t.name }
func (t *testTool) Description() string { return "test tool" }
func (t *testTool) IsLongRunning() bool { return false }
func (t *testTool) Declaration() *genai.FunctionDeclaration {
	if t.decl != nil {
		return t.decl
	}
	return &genai.FunctionDeclaration{Name: t.name}
}
func (t *testTool) Run(ctx agent.Context, args any) (map[string]any, error) {
	t.calls++
	if t.run != nil {
		return t.run(ctx, args)
	}
	return map[string]any{"ok": true}, nil
}

type displayArgTestTool struct {
	*testTool
	sanitize func(any) any
}

func (t *displayArgTestTool) SanitizeDisplayArgs(args any) any {
	return t.sanitize(args)
}

func TestManagedToolStripsDisplayArgsBeforeApproval(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	var seen any
	inner := &displayArgTestTool{
		testTool: &testTool{
			name: "mcp_github_get_me",
			run: func(_ agent.Context, args any) (map[string]any, error) {
				seen = args
				return map[string]any{"ok": true}, nil
			},
		},
		sanitize: func(args any) any {
			m := args.(map[string]any)
			delete(m, DisplayArgName)
			return m
		},
	}
	wrapped := Wrap(inner, guard, nil, nil)
	ctx := newTestContext(context.Background())
	ctx.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: true}

	if _, err := wrapped.Run(ctx, map[string]any{"include": "email", DisplayArgName: "查看个人信息", "description": "真实业务参数"}); err != nil {
		t.Fatal(err)
	}
	got := seen.(map[string]any)
	if _, exists := got[DisplayArgName]; exists {
		t.Fatalf("展示字段不应进入底层执行：%#v", got)
	}
	if got["description"] != "真实业务参数" {
		t.Fatalf("不应误删远端自身的 description 参数：%#v", got)
	}
}

type displayAliasArgs struct {
	Command     string `json:"command"`
	Description string `json:"_description,omitempty"`
}

type displayAliasResult struct {
	OK bool `json:"ok"`
}

// 模型把展示用途写成 description 时，内置工具的入参校验不应因此失败：
// ManagedTool 在进入 functiontool 校验前把它归一为 _description。
func TestManagedToolNormalizesDescriptionAliasForBuiltin(t *testing.T) {
	var got displayAliasArgs
	tl, err := NewFunctionTool(functiontool.Config{Name: "run_command"}, func(_ agent.Context, args displayAliasArgs) (displayAliasResult, error) {
		got = args
		return displayAliasResult{OK: true}, nil
	}, ToolMeta{Timeout: time.Second}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestContext(context.Background())
	if _, err := tl.Run(ctx, map[string]any{"command": "ls", "description": "检查文件"}); err != nil {
		t.Fatalf("description 别名不应导致调用失败：%v", err)
	}
	if got.Command != "ls" || got.Description != "检查文件" {
		t.Fatalf("description 应归一为 _description：%+v", got)
	}

	// 已有 _description 时保留原值，只丢掉多余的 description。
	got = displayAliasArgs{}
	if _, err := tl.Run(ctx, map[string]any{"command": "ls", DisplayArgName: "原有用途", "description": "别名"}); err != nil {
		t.Fatalf("同时提供两者时应正常调用：%v", err)
	}
	if got.Description != "原有用途" {
		t.Fatalf("已有 _description 应保留，实际 %+v", got)
	}
}

// 工具自身声明了 description 业务参数时，不能把它当成展示字段别名处理。
func TestManagedToolKeepsDescribedSchemaProperty(t *testing.T) {
	var seen map[string]any
	inner := &testTool{
		name: "mcp_issue_edit",
		decl: &genai.FunctionDeclaration{
			Name: "mcp_issue_edit",
			ParametersJsonSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					DisplayArgName: map[string]any{"type": "string"},
					"description":  map[string]any{"type": "string"},
				},
			},
		},
		run: func(_ agent.Context, args any) (map[string]any, error) {
			seen = args.(map[string]any)
			return map[string]any{"ok": true}, nil
		},
	}
	wrapped := Wrap(inner, nil, nil, nil)
	ctx := newTestContext(context.Background())
	if _, err := wrapped.Run(ctx, map[string]any{"description": "issue 正文", DisplayArgName: "编辑说明"}); err != nil {
		t.Fatal(err)
	}
	if seen["description"] != "issue 正文" {
		t.Fatalf("不应改写工具自身的 description 参数：%#v", seen)
	}
	if seen[DisplayArgName] != "编辑说明" {
		t.Fatalf("展示字段应保留：%#v", seen)
	}
}

func TestManagedToolBlocksProtectedPolicyPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	guard, err := approval.NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	inner := &testTool{name: "mcp_files_write"}
	wrapped := Wrap(inner, guard, nil, nil)
	ctx := newTestContext(context.Background())

	if _, err := wrapped.Run(ctx, map[string]any{"path": path, "content": "{}"}); !errors.Is(err, adktool.ErrConfirmationRejected) {
		t.Fatalf("Run error = %v, want ErrConfirmationRejected", err)
	}
	if inner.calls != 0 || len(ctx.requests) != 0 {
		t.Fatalf("策略文件访问应直接拒绝：calls=%d, requests=%v", inner.calls, ctx.requests)
	}
}

func TestManagedToolRequestsApprovalBeforeRun(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	inner := &testTool{name: "mcp_photos_search"}
	wrapped := Wrap(inner, guard, nil, nil)
	ctx := newTestContext(context.Background())

	_, err = wrapped.Run(ctx, map[string]any{"q": "cat"})
	if !errors.Is(err, adktool.ErrConfirmationRequired) {
		t.Fatalf("Run error = %v, want ErrConfirmationRequired", err)
	}
	if inner.calls != 0 {
		t.Fatalf("inner calls = %d, want 0", inner.calls)
	}
	if len(ctx.requests) != 1 {
		t.Fatalf("confirmation requests = %d, want 1", len(ctx.requests))
	}
}

func TestManagedToolRejectedDoesNotRun(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	inner := &testTool{name: "mcp_photos_delete"}
	wrapped := Wrap(inner, guard, nil, nil)
	ctx := newTestContext(context.Background())
	ctx.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: false}

	_, err = wrapped.Run(ctx, nil)
	if !errors.Is(err, adktool.ErrConfirmationRejected) {
		t.Fatalf("Run error = %v, want ErrConfirmationRejected", err)
	}
	if inner.calls != 0 {
		t.Fatalf("inner calls = %d, want 0", inner.calls)
	}
}

func TestManagedToolApprovedRunsOnce(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	inner := &testTool{name: "mcp_photos_search"}
	wrapped := Wrap(inner, guard, nil, nil)
	ctx := newTestContext(context.Background())
	ctx.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: true}

	result, err := wrapped.Run(ctx, nil)
	if err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if result["ok"] != true {
		t.Fatalf("result = %#v", result)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1", inner.calls)
	}
}

func TestManagedToolAllowRuleSkipsConfirmation(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.AddAlwaysRule(approval.Rule{
		Effect:   approval.ActionAllow,
		ToolName: "mcp_photos_search",
	}); err != nil {
		t.Fatal(err)
	}
	inner := &testTool{name: "mcp_photos_search"}
	meta := ToolMeta{Timeout: time.Second}
	wrapped := Wrap(inner, guard, &meta, nil)
	ctx := newTestContext(context.Background())

	if _, err := wrapped.Run(ctx, nil); err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1", inner.calls)
	}
	if len(ctx.requests) != 0 {
		t.Fatalf("confirmation requests = %d, want 0", len(ctx.requests))
	}
}

func TestManagedToolReadOnlyDoesNotSkipApproval(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	inner := &testTool{name: "mcp_photos_search"}
	wrapped := Wrap(inner, guard, &ToolMeta{ReadOnly: true, Timeout: time.Second}, nil)
	ctx := newTestContext(context.Background())

	if _, err := wrapped.Run(ctx, nil); !errors.Is(err, adktool.ErrConfirmationRequired) {
		t.Fatalf("Run error = %v, want ErrConfirmationRequired", err)
	}
	if inner.calls != 0 || len(ctx.requests) != 1 {
		t.Fatalf("审批只认规则，只读元数据不应免审：calls=%d, requests=%d", inner.calls, len(ctx.requests))
	}
}

func TestManagedToolProcessRequestPacksWrapper(t *testing.T) {
	inner := &testTool{name: "mcp_photos_search"}
	wrapped := Wrap(inner, nil, nil, nil)
	req := &model.LLMRequest{}
	if err := wrapped.ProcessRequest(nil, req); err != nil {
		t.Fatalf("ProcessRequest error = %v", err)
	}
	packed, ok := req.Tools[wrapped.Name()]
	if !ok {
		t.Fatalf("wrapper not packed; tools = %#v", req.Tools)
	}
	if _, ok := packed.(*ManagedTool); !ok {
		t.Fatalf("packed tool type = %T, want *ManagedTool", packed)
	}
	if len(req.Config.Tools) != 1 || len(req.Config.Tools[0].FunctionDeclarations) != 1 {
		t.Fatalf("declarations not packed: %#v", req.Config.Tools)
	}
}

func TestManagedToolTimeout(t *testing.T) {
	inner := &testTool{
		name: "slow",
		run: func(ctx agent.Context, _ any) (map[string]any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	meta := ToolMeta{Timeout: 20 * time.Millisecond}
	wrapped := Wrap(inner, nil, &meta, nil)
	ctx := newTestContext(context.Background())

	_, err := wrapped.Run(ctx, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run error = %v, want DeadlineExceeded", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1", inner.calls)
	}
}

func TestManagedToolRetriesReadOnly(t *testing.T) {
	inner := &testTool{name: "flaky"}
	inner.run = func(ctx agent.Context, _ any) (map[string]any, error) {
		if inner.calls < 3 {
			return nil, errors.New("temporary failure")
		}
		return map[string]any{"ok": true}, nil
	}
	meta := ToolMeta{
		ReadOnly: true,
		Timeout:  time.Second,
		Retry: RetryPolicy{
			MaxAttempts: 3,
			Backoff:     time.Millisecond,
		},
	}
	wrapped := Wrap(inner, nil, &meta, nil)
	ctx := newTestContext(context.Background())

	result, err := wrapped.Run(ctx, nil)
	if err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if result["ok"] != true || inner.calls != 3 {
		t.Fatalf("result=%#v calls=%d, want success after 3 attempts", result, inner.calls)
	}
}

type testToolset struct {
	name   string
	tools  []adktool.Tool
	closed bool
}

func (s *testToolset) Name() string { return s.name }
func (s *testToolset) Tools(agent.ReadonlyContext) ([]adktool.Tool, error) {
	return s.tools, nil
}
func (s *testToolset) Close() error {
	s.closed = true
	return nil
}

func TestManagedToolsetWrapsToolsAndCloses(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	inner := &testTool{name: "search"}
	ts := &testToolset{name: "mcp_photos", tools: []adktool.Tool{inner}}
	wrapped := WrapToolset(ts, guard, WithMetaResolver(func(t adktool.Tool) ToolMeta {
		return ToolMeta{ReadOnly: t.Name() == "search", Timeout: time.Second}
	}))
	tools, err := wrapped.Tools(newTestContext(context.Background()))
	if err != nil {
		t.Fatalf("Tools error = %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("tools = %d, want 1", len(tools))
	}
	managed, ok := tools[0].(*ManagedTool)
	if !ok {
		t.Fatalf("tool type = %T, want *ManagedTool", tools[0])
	}
	if !managed.Meta().ReadOnly {
		t.Fatalf("meta = %#v, want ReadOnly", managed.Meta())
	}
	if err := wrapped.Close(); err != nil {
		t.Fatalf("Close error = %v", err)
	}
	if !ts.closed {
		t.Fatal("inner toolset was not closed")
	}
}

func TestManagedToolApprovalScopeAlwaysPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	guard, err := approval.NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	inner := &testTool{name: "mcp_photos_search"}
	wrapped := Wrap(inner, guard, &ToolMeta{Timeout: time.Second}, nil)
	ctx := newTestContext(context.Background())
	ctx.confirmation = &toolconfirmation.ToolConfirmation{
		Confirmed: true,
		Payload:   map[string]any{"scope": string(approval.ScopeAlways)},
	}
	if _, err := wrapped.Run(ctx, nil); err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if inner.calls != 1 {
		t.Fatalf("inner calls = %d, want 1", inner.calls)
	}

	// 下一次调用不需要再次弹审批。
	next := newTestContext(context.Background())
	next.sessionID = "another-session"
	if _, err := wrapped.Run(next, nil); err != nil {
		t.Fatalf("second Run error = %v", err)
	}
	if inner.calls != 2 {
		t.Fatalf("inner calls = %d, want 2", inner.calls)
	}
	if len(next.requests) != 0 {
		t.Fatalf("always allow 后不应再次请求确认，实际 %d 次", len(next.requests))
	}

	// 规则已经持久化，重新加载 allowlist.json 后依然生效。
	reloaded, err := approval.NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Evaluate("another-session", "mcp_photos_search", nil); got != approval.DecisionAllow {
		t.Fatalf("reloaded Evaluate = %v, want allow", got)
	}
}

type nonDeclaredTool struct {
	name         string
	processed    bool
	processCalls int
}

func (t *nonDeclaredTool) Name() string        { return t.name }
func (t *nonDeclaredTool) Description() string { return "non-declared test tool" }
func (t *nonDeclaredTool) IsLongRunning() bool { return false }
func (t *nonDeclaredTool) ProcessRequest(_ agent.Context, req *model.LLMRequest) error {
	t.processed = true
	t.processCalls++
	if req.Config == nil {
		req.Config = &genai.GenerateContentConfig{}
	}
	req.Config.Tools = append(req.Config.Tools, &genai.Tool{GoogleSearch: &genai.GoogleSearch{}})
	return nil
}

func TestManagedToolProcessRequestPassesThroughWithoutDeclaration(t *testing.T) {
	inner := &nonDeclaredTool{name: "google_search"}
	wrapped := Wrap(inner, nil, nil, nil)
	req := &model.LLMRequest{}
	if err := wrapped.ProcessRequest(nil, req); err != nil {
		t.Fatalf("ProcessRequest error = %v", err)
	}
	if !inner.processed || inner.processCalls != 1 {
		t.Fatalf("inner ProcessRequest calls = %d, want 1", inner.processCalls)
	}
	if len(req.Config.Tools) != 1 || req.Config.Tools[0].GoogleSearch == nil {
		t.Fatalf("server tool config not injected: %#v", req.Config.Tools)
	}
	if _, ok := req.Tools[inner.name]; ok {
		t.Fatalf("non-declared tool should not be packed into req.Tools: %#v", req.Tools)
	}
}

func TestManagedToolDenyOnlyPrecheck(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.AddAlwaysRule(approval.Rule{
		Effect:      approval.ActionDeny,
		ToolName:    "run_command",
		Constraints: &approval.Constraints{ArgContains: []string{"rm -rf"}},
	}); err != nil {
		t.Fatal(err)
	}
	inner := &testTool{name: "run_command"}
	wrapped := Wrap(inner, guard, &ToolMeta{Approval: ApprovalDenyOnly}, nil)

	denied := newTestContext(context.Background())
	if _, err := wrapped.Run(denied, map[string]any{"command": "rm -rf /tmp/x"}); !errors.Is(err, adktool.ErrConfirmationRejected) {
		t.Fatalf("Run error = %v, want ErrConfirmationRejected", err)
	}
	if inner.calls != 0 || len(denied.requests) != 0 {
		t.Fatalf("拒绝后不应执行或弹窗：calls=%d, requests=%v", inner.calls, denied.requests)
	}

	allowed := newTestContext(context.Background())
	if _, err := wrapped.Run(allowed, map[string]any{"command": "pwd"}); err != nil {
		t.Fatalf("Run error = %v", err)
	}
	if inner.calls != 1 || len(allowed.requests) != 0 {
		t.Fatalf("DenyOnly 未命中 Deny 时只做前置检查：calls=%d, requests=%v", inner.calls, allowed.requests)
	}
}
