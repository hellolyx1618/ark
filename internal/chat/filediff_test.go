package chat

import (
	"strings"
	"testing"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"github.com/egoist/mygo/ui"

	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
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
	diff := &agentagui.FileDiff{
		Path:    "/Users/example/.myark/persona/SOUL.md",
		Added:   1,
		Deleted: 1,
		Lines: []agentagui.FileDiffLine{
			{Op: agentagui.DiffOpDeleted, Text: "- 语气自然。", OldLine: 2},
			{Op: agentagui.DiffOpAdded, Text: "- 语气轻快。", NewLine: 2},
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
				"kind": agentagui.ApprovalKindFileDiff,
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
	if len(got.Lines) != 2 || got.Lines[0].Op != agentagui.DiffOpDeleted {
		t.Fatalf("diff 行不正确：%#v", got.Lines)
	}
	if gotDetail := act.Detail.Peek(); gotDetail != note {
		t.Errorf("结构化审批的 Detail 应为说明文字，不包含重复的文本 diff：%q", gotDetail)
	}
}

func TestToolResultMetadataUsesStructuredFileDiff(t *testing.T) {
	turn := NewTurn("t1", "改日记")
	rt := newTurnRuntime(turn)
	applyTurnEvent(turn, rt, aguiev.NewToolCallStartEvent("call-1", "edit_file"))
	result := aguiev.NewToolCallResultEvent("tool-msg-1", "call-1", `{"path":"/tmp/note.md","replacements":1}`)
	result.Metadata = types.Metadata{
		agentagui.FileDiffMetadataKey: &agentagui.FileDiff{
			Path:    "/tmp/note.md",
			CallID:  "call-1",
			Added:   1,
			Deleted: 1,
			Lines: []agentagui.FileDiffLine{
				{Op: agentagui.DiffOpAdded, Text: "新的一行", NewLine: 1},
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
	act := NewActivity("call-1", agentagui.ToolEditFile)
	act.Name = "编辑文件"
	act.Args.Set(`{"path":"/tmp/note.md"}`)
	act.Result.Set(`{"path":"/tmp/note.md","replacements":1,"size":8}`)
	act.Status.Set(ActivityCompleted)
	act.FileDiff.Set(&agentagui.FileDiff{Path: "/tmp/note.md", Added: 1, Deleted: 3})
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
	applyTurnEvent(turn, rt, aguiev.NewToolCallStartEvent("call-1", "read_file"))
	applyTurnEvent(turn, rt, aguiev.NewToolCallResultEvent("tool-msg-1", "call-1", `{"path":"/tmp/note.md","content":"x"}`))
	if got := rt.actByID["call-1"].FileDiff.Peek(); got != nil {
		t.Fatalf("没有 diff 元数据时不应凭空生成 diff：%#v", got)
	}
}

func TestFileDiffViewRenders(t *testing.T) {
	diff := &agentagui.FileDiff{
		Path:    "/tmp/note.md",
		Added:   1,
		Deleted: 1,
		Lines: []agentagui.FileDiffLine{
			{Op: agentagui.DiffOpContext, Text: "# 标题", OldLine: 1, NewLine: 1},
			{Op: agentagui.DiffOpDeleted, Text: "旧内容", OldLine: 2},
			{Op: agentagui.DiffOpAdded, Text: "新内容", NewLine: 2},
			{Op: agentagui.DiffOpGap, Text: "⋯ 3 行未修改"},
			{Op: agentagui.DiffOpContext, Text: "末行", OldLine: 6, NewLine: 6},
		},
	}
	act := NewActivity("diff-1", agentagui.ToolEditFile)
	tt := ui.NewTesterWith(func() { fileDiffView(act, diff) }, 640, 360, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if tt.HasText("note.md") || tt.HasText("/tmp/note.md") {
		t.Fatalf("diff 详情不应再显示文件名或完整路径：%v", tt.Texts())
	}
	if !tt.HasText("+1 −1") {
		t.Fatalf("diff 顶部应显示增删统计：%v", tt.Texts())
	}
	if !accessHasLine(tt, ui.RoleInsertion, "新内容") {
		t.Fatalf("新增行应由差分视图以插入行读出：%v", tt.AccessAll())
	}
	if !accessHasLine(tt, ui.RoleDeletion, "旧内容") {
		t.Fatalf("删除行应由差分视图以删除行读出：%v", tt.AccessAll())
	}
	if !accessHasLine(tt, ui.RoleText, "末行") {
		t.Fatalf("省略行之后的上下文行应继续展示：%v", tt.AccessAll())
	}
	uitest.Save(t, tt.Image(), "file-diff-view")
}

func accessHasLine(tt *ui.Tester, role ui.AccessRole, text string) bool {
	for _, info := range tt.AccessAll() {
		if info.Role == role && info.Name == text {
			return true
		}
	}
	return false
}

func TestFileDiffPatchBuildsHunks(t *testing.T) {
	diff := &agentagui.FileDiff{
		Path: "/tmp/note.md",
		Lines: []agentagui.FileDiffLine{
			{Op: agentagui.DiffOpContext, Text: "第一行", OldLine: 1, NewLine: 1},
			{Op: agentagui.DiffOpAdded, Text: "新增", NewLine: 2},
			{Op: agentagui.DiffOpGap, Text: "⋯ 3 行未修改"},
			{Op: agentagui.DiffOpContext, Text: "第五行", OldLine: 5, NewLine: 5},
			{Op: agentagui.DiffOpDeleted, Text: "删掉", OldLine: 6},
		},
	}
	patch := fileDiffPatch(diff)
	if patch.NewName != "/tmp/note.md" || len(patch.Hunks) != 2 {
		t.Fatalf("省略行应拆成两个 hunk：%#v", patch)
	}
	first := patch.Hunks[0]
	if first.OldStart != 1 || first.OldLines != 1 || first.NewStart != 1 || first.NewLines != 2 {
		t.Fatalf("第一个 hunk 的范围不正确：%#v", first)
	}
	if strings.Join(first.Lines, "|") != " 第一行|+新增" {
		t.Fatalf("第一个 hunk 的行不正确：%#v", first.Lines)
	}
	second := patch.Hunks[1]
	if second.OldStart != 5 || second.OldLines != 2 || second.NewStart != 5 || second.NewLines != 1 {
		t.Fatalf("第二个 hunk 的范围不正确：%#v", second)
	}
	if strings.Join(second.Lines, "|") != " 第五行|-删掉" {
		t.Fatalf("第二个 hunk 的行不正确：%#v", second.Lines)
	}

	added := fileDiffPatch(&agentagui.FileDiff{
		Path: "/tmp/new.go",
		Lines: []agentagui.FileDiffLine{
			{Op: agentagui.DiffOpAdded, Text: "package main", NewLine: 1},
			{Op: agentagui.DiffOpAdded, Text: "", NewLine: 2},
		},
	})
	if len(added.Hunks) != 1 {
		t.Fatalf("新文件应只有一个 hunk：%#v", added.Hunks)
	}
	if h := added.Hunks[0]; h.OldStart != 0 || h.OldLines != 0 || h.NewStart != 1 || h.NewLines != 2 {
		t.Fatalf("新文件 hunk 的范围不正确：%#v", h)
	}
}
