package chat

import (
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"

	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestApprovalScopeButtons(t *testing.T) {
	cases := []struct {
		name  string
		label string
		scope approval.Scope
	}{
		{name: "session", label: "本会话允许", scope: approval.ScopeSession},
		{name: "always", label: "始终允许", scope: approval.ScopeAlways},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			t.Setenv("ARK_ROOT_DIR", dataDir)

			meta := agentagui.NewSessionMetaEvent(agentagui.SessionMeta{SessionID: "session-" + tc.name, Title: "审批范围测试"})
			interrupt := types.Interrupt{
				ID:         "intr-" + tc.name,
				Reason:     "tool_call",
				Message:    "允许调用工具 photos_search？",
				ToolCallID: "call-1",
				Metadata: types.Metadata{
					"toolName": "photos_search",
					"payload": map[string]any{
						"kind": "tool",
						"options": []approval.Scope{
							approval.ScopeOnce,
							approval.ScopeSession,
							approval.ScopeAlways,
						},
					},
				},
			}
			first := []events.Event{
				meta,
				runStartedWithInvocation("session-"+tc.name, "run-1", "inv-1"),
				events.NewToolCallStartEvent("call-1", "photos_search"),
				events.NewToolCallArgsEvent("call-1", `{"q":"cat"}`),
				events.NewToolCallEndEvent("call-1"),
				events.NewRunFinishedEventWithOptions("session-"+tc.name, "run-1",
					events.WithInterruptOutcome([]types.Interrupt{interrupt})),
			}
			second := []events.Event{
				runStartedWithInvocation("session-"+tc.name, "run-2", "inv-1"),
				events.NewToolCallResultEvent("tool-msg-1", "call-1", `{"ok":true}`),
				events.NewTextMessageStartEvent("msg-1", events.WithRole("assistant")),
				events.NewTextMessageContentEvent("msg-1", "完成"),
				events.NewTextMessageEndEvent("msg-1"),
				events.NewRunFinishedEventWithOptions("session-"+tc.name, "run-2", events.WithSuccessOutcome()),
			}
			runner := &fakeChatRunner{batches: [][]events.Event{first, second}}
			m := NewModel(nil, nil, runner, nil, testPaths(t))
			tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
			defer tt.Close()
			tt.Frame()

			if err := tt.Focus("问点什么"); err != nil {
				t.Fatal(err)
			}
			tt.Type("查猫照片")
			tt.Frame()
			if err := tt.Click("发送"); err != nil {
				t.Fatal(err)
			}
			uitest.WaitUntil(t, tt, func() bool {
				s := m.Current()
				if s == nil {
					return false
				}
				turns := s.Turns.Peek()
				return len(turns) == 1 && turns[0].Status.Peek() == TurnWaitingApproval
			})
			if !tt.HasText("批准") || !tt.HasText("本会话允许") || !tt.HasText("始终允许") || !tt.HasText("拒绝") {
				t.Fatalf("审批卡片缺少操作按钮：%v", tt.Texts())
			}
			if err := tt.Click(tc.label); err != nil {
				t.Fatalf("点击 %q 失败：%v", tc.label, err)
			}
			uitest.WaitUntil(t, tt, func() bool {
				s := m.Current()
				if s == nil {
					return false
				}
				turns := s.Turns.Peek()
				return len(turns) == 1 && turns[0].Status.Peek() == TurnCompleted
			})

			in, ok := runner.inputAt(1)
			if !ok {
				t.Fatal("没有发出恢复请求")
			}
			if len(in.Resume) != 1 {
				t.Fatalf("恢复条目数量 = %d，期望 1", len(in.Resume))
			}
			entry := in.Resume[0]
			payload, ok := entry.Payload.(map[string]any)
			if !ok || payload["confirmed"] != true {
				t.Fatalf("恢复载荷不正确：%#v", entry.Payload)
			}
			nested, ok := payload["payload"].(map[string]any)
			if !ok || nested["scope"] != string(tc.scope) {
				t.Fatalf("恢复载荷缺少 scope=%q：%#v", tc.scope, entry.Payload)
			}
			uitest.CheckClean(t, tt)
		})
	}
}
