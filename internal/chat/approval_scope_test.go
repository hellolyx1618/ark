package chat

import (
	"encoding/json"
	"testing"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"

	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/domain"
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
						"constraints": &approval.Constraints{
							ArgExact: map[string]any{"path": "/tmp/a.md", "overwrite": false},
						},
					},
				},
			}
			first := []aguiev.Event{
				meta,
				runStartedWithInvocation("session-"+tc.name, "run-1", "inv-1"),
				aguiev.NewToolCallStartEvent("call-1", "photos_search"),
				aguiev.NewToolCallArgsEvent("call-1", `{"q":"cat"}`),
				aguiev.NewToolCallEndEvent("call-1"),
				aguiev.NewRunFinishedEventWithOptions("session-"+tc.name, "run-1",
					aguiev.WithInterruptOutcome([]types.Interrupt{interrupt})),
			}
			second := []aguiev.Event{
				runStartedWithInvocation("session-"+tc.name, "run-2", "inv-1"),
				aguiev.NewToolCallResultEvent("tool-msg-1", "call-1", `{"ok":true}`),
				aguiev.NewTextMessageStartEvent("msg-1", aguiev.WithRole("assistant")),
				aguiev.NewTextMessageContentEvent("msg-1", "完成"),
				aguiev.NewTextMessageEndEvent("msg-1"),
				aguiev.NewRunFinishedEventWithOptions("session-"+tc.name, "run-2", aguiev.WithSuccessOutcome()),
			}
			runner := &fakeChatRunner{batches: [][]aguiev.Event{first, second}}
			m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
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
			if !tt.HasText("授权范围") || !tt.HasText("仅路径「/tmp/a.md」且不覆盖；其他路径仍需确认") {
				t.Fatalf("审批卡片缺少授权范围说明：%v", tt.Texts())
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

// 历史加载后轮次还没有运行期索引，批准待审批轮次仍应正常恢复执行。
func TestApproveRestoredPendingTurnResumes(t *testing.T) {
	runner := &fakeChatRunner{events: []aguiev.Event{
		runStartedWithInvocation("session-restore", "run-2", "inv-1"),
		aguiev.NewRunFinishedEventWithOptions("session-restore", "run-2", aguiev.WithSuccessOutcome()),
	}}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
	s := m.Current()
	turn := NewTurn("t1", "问题")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, aguiev.NewRunFinishedEventWithOptions("session-restore", "run-1",
		aguiev.WithInterruptOutcome([]types.Interrupt{{
			ID:         "approval-1",
			Reason:     agentagui.InterruptReasonToolCall,
			ToolCallID: "call-1",
			Message:    "运行命令",
			Metadata:   types.Metadata{"toolName": domain.ToolRunCommand},
		}})))
	s.Turns.Set([]*Turn{turn})
	m.sessionRt[s.ID] = newSessionRuntime(s)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("批准"); err != nil {
		t.Fatalf("点击批准：%v", err)
	}
	uitest.WaitUntil(t, tt, func() bool { return turn.Status.Peek() == TurnCompleted })
	in, ok := runner.inputAt(0)
	if !ok || len(in.Resume) != 1 {
		t.Fatalf("批准恢复后的待审批轮次应发出恢复请求：%+v", in)
	}
	uitest.CheckClean(t, tt)
}

func TestApprovalConfirmLine(t *testing.T) {
	cases := []struct {
		name   string
		action string
		detail string
		want   string
	}{
		{
			name:   "command_only",
			action: domain.ToolRunCommand,
			detail: "运行本地命令（以当前用户身份在本机执行，不受沙箱限制）：\n\nrm -f /tmp/a.md\n\n工作目录：/tmp\n超时：120 秒",
			want:   "rm -f /tmp/a.md",
		},
		{
			name:   "single_line_note_kept",
			action: "edit_file",
			detail: "将编辑 Agent 设定文件 SOUL.md（/Users/example/.myark/persona/SOUL.md）。这会改变 Agent 之后会话中的行为。",
			want:   "将编辑 Agent 设定文件 SOUL.md（/Users/example/.myark/persona/SOUL.md）。这会改变 Agent 之后会话中的行为。",
		},
		{
			name:   "empty",
			action: "write_file",
			detail: "  \n ",
			want:   "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			act := NewActivity("approval-1", tc.action)
			act.Detail.Set(tc.detail)
			if got := approvalConfirmLine(act); got != tc.want {
				t.Fatalf("approvalConfirmLine = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestApprovalConstraintsFromMetadata(t *testing.T) {
	want := &approval.Constraints{ArgExact: map[string]any{"path": "/tmp/a.md", "overwrite": false}}
	meta := types.Metadata{
		"payload": map[string]any{"constraints": want},
	}
	got := approvalConstraintsFromMetadata(meta)
	if got == nil || got.ArgExact["path"] != "/tmp/a.md" || got.ArgExact["overwrite"] != false {
		t.Fatalf("内存态指针解析不正确：%#v", got)
	}

	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	var roundtrip types.Metadata
	if err := json.Unmarshal(raw, &roundtrip); err != nil {
		t.Fatal(err)
	}
	got = approvalConstraintsFromMetadata(roundtrip)
	if got == nil || got.ArgExact["path"] != "/tmp/a.md" || got.ArgExact["overwrite"] != false {
		t.Fatalf("JSON 往返后解析不正确：%#v", got)
	}
	if got := approvalConstraintsFromMetadata(types.Metadata{}); got != nil {
		t.Fatalf("无 payload 时应返回 nil：%#v", got)
	}
}

func TestApprovalScopeDescription(t *testing.T) {
	cases := []struct {
		name        string
		constraints *approval.Constraints
		want        string
	}{
		{
			name:        "mcp_tool_wide",
			constraints: nil,
			want:        "该工具的全部调用（工具级授权）",
		},
		{
			name: "run_command",
			constraints: &approval.Constraints{ArgExact: map[string]any{
				"command": "pwd -P", "cwd": "/private/var/out",
			}},
			want: "仅命令「pwd -P」且工作目录「/private/var/out」；其他命令或工作目录仍需确认",
		},
		{
			name: "run_command_absolute_target",
			constraints: &approval.Constraints{ArgExact: map[string]any{
				"command": `rm -f "/Users/flyme/笔记10.md"`,
			}},
			want: "仅命令「rm -f \"/Users/flyme/笔记10.md\"」；其他命令仍需确认",
		},
		{
			name: "write_file_outside_session",
			constraints: &approval.Constraints{ArgExact: map[string]any{
				"path": "/tmp/out.txt", "overwrite": false,
			}},
			want: "仅路径「/tmp/out.txt」且不覆盖；其他路径仍需确认",
		},
		{
			name: "write_file_overwrite",
			constraints: &approval.Constraints{ArgExact: map[string]any{
				"path": "/tmp/out.txt", "overwrite": true,
			}},
			want: "仅路径「/tmp/out.txt」且允许覆盖；其他路径仍需确认",
		},
		{
			name: "edit_file_persona",
			constraints: &approval.Constraints{ArgExact: map[string]any{
				"path": "/root/.myark/SOUL.md",
			}},
			want: "仅路径「/root/.myark/SOUL.md」；其他路径仍需确认",
		},
		{
			name: "memory",
			constraints: &approval.Constraints{ArgExact: map[string]any{
				"target": "memory", "action": "add",
			}},
			want: "仅目标「长期记忆」且操作「新增」；其他调用仍需确认",
		},
		{
			name: "arg_prefix_path",
			constraints: &approval.Constraints{ArgPrefix: map[string]string{
				"path": "/tmp/project",
			}},
			want: "仅路径位于「/tmp/project」目录内；其他路径仍需确认",
		},
		{
			name: "arg_contains",
			constraints: &approval.Constraints{
				ArgContains: []string{"rm -rf"},
			},
			want: "仅参数包含「rm -rf」；其他调用仍需确认",
		},
		{
			name:        "empty_constraints",
			constraints: &approval.Constraints{},
			want:        "该工具的全部调用（工具级授权）",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := approvalScopeDescription(tc.constraints); got != tc.want {
				t.Fatalf("approvalScopeDescription = %q, want %q", got, tc.want)
			}
		})
	}
}
