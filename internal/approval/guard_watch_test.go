package approval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeAllowlist(t *testing.T, path string, rules []Rule) {
	t.Helper()
	data, err := os.CreateTemp(filepath.Dir(path), "allowlist-*.json")
	if err != nil {
		t.Fatal(err)
	}
	tmp := data.Name()
	defer os.Remove(tmp)

	payload := AllowlistFile{Version: CurrentSchemaVersion, Rules: rules}
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := data.Write(encoded); err != nil {
		t.Fatal(err)
	}
	if err := data.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func waitForDecision(t *testing.T, guard *Guard, sessionID, toolName string, want Decision) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := guard.Evaluate(sessionID, toolName, map[string]any{})
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Evaluate(%q, %q) = %s, want %s", sessionID, toolName, got, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestGuardWatchReloadsAllowlist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	allowRule := Rule{Effect: ActionAllow, ToolName: "photos_search"}
	writeAllowlist(t, path, []Rule{allowRule})

	guard, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.Watch(); err != nil {
		t.Fatal(err)
	}
	defer guard.Close()

	// 旧会话里存在会话级 allow 规则，它不由 allowlist.json 管理。
	if err := guard.RecordDecision(ActionAllow, ScopeSession, "old-session", "photos_search", RuleScope{Unconstrained: true}); err != nil {
		t.Fatal(err)
	}

	waitForDecision(t, guard, "new-session", "photos_search", DecisionAllow)

	// 删除文件里的 allow 规则后，旧会话的全局规则和新会话都应重新需要确认；
	// 旧会话自己的 session 规则仍然生效。
	writeAllowlist(t, path, nil)
	waitForDecision(t, guard, "new-session", "photos_search", DecisionAsk)
	waitForDecision(t, guard, "old-session", "photos_search", DecisionAllow)
}

func TestGuardWatchIgnoresInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	allowRule := Rule{Effect: ActionAllow, ToolName: "photos_search"}
	writeAllowlist(t, path, []Rule{allowRule})

	guard, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.Watch(); err != nil {
		t.Fatal(err)
	}
	defer guard.Close()

	if err := os.WriteFile(path, []byte("{invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 等待一轮防抖和重载后，旧规则仍然有效。
	time.Sleep(300 * time.Millisecond)
	if got := guard.Evaluate("s1", "photos_search", map[string]any{}); got != DecisionAllow {
		t.Fatalf("写入损坏文件后 Evaluate = %s, want allow（应保留旧规则）", got)
	}

	writeAllowlist(t, path, nil)
	waitForDecision(t, guard, "s1", "photos_search", DecisionAsk)
}

func TestGuardWatchClearsRulesWhenFileRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	writeAllowlist(t, path, []Rule{{Effect: ActionAllow, ToolName: "photos_search"}})

	guard, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.Watch(); err != nil {
		t.Fatal(err)
	}
	defer guard.Close()

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	waitForDecision(t, guard, "s1", "photos_search", DecisionAsk)
}
