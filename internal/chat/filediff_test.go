package chat

import (
	"testing"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"

	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func approvalActivityFromTurn(t *testing.T, turn *Turn) *ActivityState {
	t.Helper()
	for _, step := range turn.Steps.Peek() {
		if step.Kind != StepApproval {
			continue
		}
		for _, act := range step.Activities.Peek() {
			return act
		}
	}
	t.Fatal("没有找到审批活动")
	return nil
}

func TestApprovalInterruptUsesStructuredFileDiff(t *testing.T) {
	turn := NewTurn("t1", "改一下说话风格")
	rt := newTurnRuntime(turn)
	diff := &agenttools.FileDiff{
		Path:    "/Users/example/.myark/persona/SOUL.md",
		Added:   1,
		Deleted: 1,
		Lines: []agenttools.FileDiffLine{
			{Op: agenttools.DiffOpDeleted, Text: "- 语气自然。", OldLine: 2},
			{Op: agenttools.DiffOpAdded, Text: "- 语气轻快。", NewLine: 2},
		},
	}
	note := "将编辑 Agent 设定文件 SOUL.md。\n这会改变 Agent 之后会话中的行为。"
	applyApprovalInterrupts(turn, rt, []types.Interrupt{{
		ID:         "approval-1",
		Reason:     agentagui.InterruptReasonToolCall,
		Message:    note + "\n\n--- 修改前\n+++ 修改后\n- - 语气自然。\n+ - 语气轻快。\n",
		ToolCallID: "call-1",
		Metadata: types.Metadata{
			"toolName": "edit_file",
			"payload": map[string]any{
				"kind": agenttools.ApprovalKindFileDiff,
				"note": note,
				"diff": diff,
			},
		},
	}})

	act := approvalActivityFromTurn(t, turn)
	got := act.FileDiff.Peek()
	if got == nil || got.Path != diff.Path || got.Added != 1 || got.Deleted != 1 {
		t.Fatalf("审批活动应带结构化 diff：%#v", got)
	}
	if act.ToolCallID != "call-1" {
		t.Fatalf("审批活动应记录对应的工具调用 ID，实际 %q", act.ToolCallID)
	}
	if len(got.Lines) != 2 || got.Lines[0].Op != agenttools.DiffOpDeleted {
		t.Fatalf("diff 行不正确：%#v", got.Lines)
	}
	if gotDetail := act.Detail.Peek(); gotDetail != note {
		t.Errorf("结构化审批的 Detail 应为说明文字，不包含重复的文本 diff：%q", gotDetail)
	}
}

func TestToolResultMetadataUsesStructuredFileDiff(t *testing.T) {
	turn := NewTurn("t1", "改日记")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, events.NewToolCallStartEvent("call-1", "edit_file"))
	result := events.NewToolCallResultEvent("tool-msg-1", "call-1", `{"path":"/tmp/note.md","replacements":1}`)
	result.Metadata = types.Metadata{
		agentagui.FileDiffMetadataKey: &agenttools.FileDiff{
			Path:    "/tmp/note.md",
			CallID:  "call-1",
			Added:   1,
			Deleted: 1,
			Lines: []agenttools.FileDiffLine{
				{Op: agenttools.DiffOpAdded, Text: "新的一行", NewLine: 1},
			},
		},
	}
	applyTurnEvent(turn, rt, result)

	act := rt.actByID["call-1"]
	if act == nil {
		t.Fatal("工具活动不存在")
	}
	got := act.FileDiff.Peek()
	if got == nil || got.Path != "/tmp/note.md" || got.Added != 1 {
		t.Fatalf("工具结果元数据应设置结构化 diff：%#v", got)
	}
	if got := presentToolRow(act.Action, act.Args.Peek(), act.Result.Peek()).Outcome; got != "已编辑 1 处" {
		t.Fatalf("工具结果的普通摘要应保留，实际 %q", got)
	}
}

func TestEditActivityRowUsesDiffStatsOutcome(t *testing.T) {
	turn := NewTurn("t1", "改一下")
	turn.Final.Set("改好了")
	step := NewStep("tools-1", StepTools, "执行过程")
	act := NewActivity("call-1", agenttools.ToolEditFile)
	act.Name = "编辑文件"
	act.Args.Set(`{"path":"/tmp/note.md"}`)
	act.Result.Set(`{"path":"/tmp/note.md","replacements":1,"size":8}`)
	act.Status.Set(ActivityCompleted)
	act.FileDiff.Set(&agenttools.FileDiff{Path: "/tmp/note.md", Added: 1, Deleted: 3})
	step.Activities.Set([]*ActivityState{act})
	turn.Steps.Set([]*StepState{step})
	turn.Status.Set(TurnCompleted)

	tt, closeTester := showToolDetails(t, turn)
	defer closeTester()
	if tt.HasText("已编辑 1 处") {
		t.Fatalf("有 diff 时工具行应改用增删统计：%v", tt.Texts())
	}
	if !tt.HasText("+1 −3") {
		t.Fatalf("工具行应显示 +N −M：%v", tt.Texts())
	}
}

func TestToolResultWithoutDiffKeepsJSONDetail(t *testing.T) {
	turn := NewTurn("t1", "读文件")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, events.NewToolCallStartEvent("call-1", "read_file"))
	applyTurnEvent(turn, rt, events.NewToolCallResultEvent("tool-msg-1", "call-1", `{"path":"/tmp/note.md","content":"x"}`))
	if got := rt.actByID["call-1"].FileDiff.Peek(); got != nil {
		t.Fatalf("没有 diff 元数据时不应凭空生成 diff：%#v", got)
	}
}

func TestFileDiffViewRenders(t *testing.T) {
	diff := &agenttools.FileDiff{
		Path:    "/tmp/note.md",
		Added:   1,
		Deleted: 1,
		Lines: []agenttools.FileDiffLine{
			{Op: agenttools.DiffOpContext, Text: "# 标题", OldLine: 1, NewLine: 1},
			{Op: agenttools.DiffOpDeleted, Text: "- 旧内容", OldLine: 2},
			{Op: agenttools.DiffOpAdded, Text: "- 新内容", NewLine: 2},
			{Op: agenttools.DiffOpGap, Text: "⋯ 3 行未修改"},
		},
	}
	tt := ui.NewTesterWith(func() { fileDiffView(diff) }, 640, 360, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if tt.HasText("note.md") || tt.HasText("/tmp/note.md") {
		t.Fatalf("diff 详情不应再显示文件名或完整路径：%v", tt.Texts())
	}
	uitest.Save(t, tt.Image(), "file-diff-view")
}
