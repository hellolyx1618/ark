package approval

import (
	"context"
	"errors"
	"testing"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolconfirmation"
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
	err = CheckApproval(ctx, guard, "photos_search", args, false)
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
	err = CheckApproval(ctx, guard, "edit_file", map[string]any{"path": "/tmp/report.md"}, false,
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
	if err := CheckApproval(ctx, guard, "photos_search", nil, false); err != nil {
		t.Fatalf("CheckApproval error = %v", err)
	}
	if ctx.requests != 0 {
		t.Fatalf("confirmation requests = %d, want 0 after resume", ctx.requests)
	}
	if got := guard.Evaluate("session-1", "photos_search", nil, false); got != DecisionAllow {
		t.Fatalf("Evaluate = %v, want allow", got)
	}
	if got := guard.Evaluate("session-2", "photos_search", nil, false); got != DecisionAsk {
		t.Fatalf("other session Evaluate = %v, want ask", got)
	}
}
