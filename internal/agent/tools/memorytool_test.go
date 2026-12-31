package tools

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/hellolyx1618/ark/internal/contextfiles"

	"github.com/hellolyx1618/ark/internal/domain"
)

func newApprovedMemoryContext(sessionID string) *testToolContext {
	ctx := newTestToolContext(sessionID)
	ctx.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: true}
	return ctx
}

func TestMemoryToolAddReplaceRemove(t *testing.T) {
	ps := newTestPersonal(t)
	tools := &memoryTools{personal: ps, guard: newTestGuard(t)}
	ctx := newApprovedMemoryContext("s1")

	if _, err := tools.Memory(ctx, MemoryArgs{Action: "add", Content: "- 用户喜欢爬山"}); err != nil {
		t.Fatal(err)
	}
	res, err := tools.Memory(ctx, MemoryArgs{Action: "add", Content: "- 用户不吃香菜"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Target != "memory" || res.Limit != contextfiles.MemoryLimit || res.Used != len([]rune("- 用户喜欢爬山\n\n- 用户不吃香菜\n")) {
		t.Errorf("add 结果 = %+v", res)
	}
	if _, err := tools.Memory(ctx, MemoryArgs{Action: "add", Content: "- 用户不吃香菜"}); err == nil {
		t.Error("重复 add 应被拒绝")
	}

	if _, err := tools.Memory(ctx, MemoryArgs{
		Action: "replace", OldText: "喜欢爬山", Content: "- 用户喜欢周末去爬山",
	}); err != nil {
		t.Fatal(err)
	}
	content, _ := ps.Read(contextfiles.Memory)
	if !strings.Contains(content, "用户喜欢周末去爬山") || strings.Contains(content, "用户喜欢爬山") {
		t.Fatalf("replace 后 = %q", content)
	}
	if _, err := tools.Memory(ctx, MemoryArgs{Action: "remove", OldText: "不吃香菜"}); err != nil {
		t.Fatal(err)
	}
	content, _ = ps.Read(contextfiles.Memory)
	if strings.Contains(content, "香菜") || !strings.Contains(content, "周末去爬山") {
		t.Fatalf("remove 后 = %q", content)
	}
}

func TestMemoryToolRequiresUniqueOldText(t *testing.T) {
	ps := newTestPersonal(t)
	if err := ps.Write(contextfiles.Memory, "- Go\n- Go\n"); err != nil {
		t.Fatal(err)
	}
	tools := &memoryTools{personal: ps, guard: newTestGuard(t)}
	ctx := newApprovedMemoryContext("s1")
	for _, args := range []MemoryArgs{
		{Action: "replace", OldText: "Go", Content: "- Rust"},
		{Action: "remove", OldText: "缺失"},
		{Action: "remove", OldText: ""},
		{Action: "add", Content: "   "},
		{Action: "unknown", OldText: "Go"},
	} {
		if _, err := tools.Memory(ctx, args); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("Memory(%+v) 应返回 ErrInvalidArgs，实际 %v", args, err)
		}
	}
	content, _ := ps.Read(contextfiles.Memory)
	if content != "- Go\n- Go\n" {
		t.Fatalf("非法操作不应改动文件：%q", content)
	}
}

func TestMemoryApprovalShowsDiffAndBlocksWrite(t *testing.T) {
	ps := newTestPersonal(t)
	before := "- 用户喜欢爬山\n"
	if err := ps.Write(contextfiles.Memory, before); err != nil {
		t.Fatal(err)
	}
	tools := &memoryTools{personal: ps, guard: newTestGuard(t)}
	args := MemoryArgs{Action: "add", Content: "- 用户不吃香菜"}

	ctx := newTestToolContext("s1")
	ctx.callID = "call-memory"
	if _, err := tools.Memory(ctx, args); err != nil {
		t.Fatal(err)
	}
	if len(ctx.hints) != 1 {
		t.Fatalf("memory 写入应先请求用户批准：%v", ctx.hints)
	}
	if !strings.Contains(ctx.hints[0], "新增一条长期记忆") || !strings.Contains(ctx.hints[0], "+ - 用户不吃香菜") {
		t.Fatalf("审批文案应说明操作并带 diff：%q", ctx.hints[0])
	}
	if len(ctx.payloads) != 1 || ctx.payloads[0]["kind"] != domain.ApprovalKindFileDiff {
		t.Fatalf("memory 审批 payload 应带结构化 diff：%#v", ctx.payloads)
	}
	if diff, ok := ctx.payloads[0]["diff"].(*domain.FileDiff); !ok || diff == nil || diff.Added != 2 || diff.Deleted != 0 {
		t.Fatalf("memory 审批 payload 的 diff 不正确：%#v", ctx.payloads[0]["diff"])
	}
	if got, _ := ps.Read(contextfiles.Memory); got != before {
		t.Fatalf("批准前不应写入长期记忆：%q", got)
	}

	approved := newApprovedMemoryContext("s1")
	approved.callID = "call-memory"
	if _, err := tools.Memory(approved, args); err != nil {
		t.Fatal(err)
	}
	if got, _ := ps.Read(contextfiles.Memory); !strings.Contains(got, "不吃香菜") {
		t.Fatalf("批准后应写入长期记忆：%q", got)
	}
	if diff, ok := approved.actions.StateDelta[domain.FileDiffStateKey].(*domain.FileDiff); !ok ||
		diff == nil || diff.CallID != "call-memory" || diff.Added != 2 {
		t.Fatalf("批准后的 memory 写入应送出 diff：%#v", approved.actions.StateDelta)
	}
}

func TestMemoryToolBudgetAndUserTarget(t *testing.T) {
	ps := newTestPersonal(t)
	if err := ps.Write(contextfiles.Memory, strings.Repeat("字", contextfiles.MemoryLimit)); err != nil {
		t.Fatal(err)
	}
	tools := &memoryTools{personal: ps, guard: newTestGuard(t)}
	ctx := newApprovedMemoryContext("s1")
	_, err := tools.Memory(ctx, MemoryArgs{Action: "add", Content: "- 再多一条"})
	if !errors.Is(err, contextfiles.ErrTooLong) {
		t.Fatalf("写满后 add 应返回 ErrTooLong，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "2200 / 2200") {
		t.Errorf("超限错误应说明当前用量：%v", err)
	}
	if got, _ := ps.Read(contextfiles.Memory); len([]rune(got)) != contextfiles.MemoryLimit {
		t.Error("超限失败不应截断原文件")
	}

	if _, err := tools.Memory(ctx, MemoryArgs{
		Target: "user", Action: "add", Content: "- 称呼：老李",
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := ps.Read(contextfiles.User); !strings.Contains(got, "称呼：老李") {
		t.Errorf("target=user 应写 USER.md，实际 %q", got)
	}
	if got, _ := ps.Read(contextfiles.Identity); strings.Contains(got, "称呼：老李") {
		t.Error("target=user 不应改到 IDENTITY.md")
	}
}

func TestGenericFileToolsRejectMemoryFiles(t *testing.T) {
	ps := newTestPersonal(t)
	if err := ps.Write(contextfiles.Memory, "- 旧记忆\n"); err != nil {
		t.Fatal(err)
	}
	files := &fileTools{personal: ps, paths: testPaths(t), guard: newTestGuard(t)}
	ctx := newApprovedMemoryContext("s1")
	path := ps.Path(contextfiles.Memory)
	if _, err := files.WriteFile(ctx, WriteFileArgs{Path: path, Content: "- 新记忆", Overwrite: true}); err == nil || !strings.Contains(err.Error(), "memory 工具") {
		t.Errorf("write_file 不应直接覆盖 MEMORY.md：%v", err)
	}
	if _, err := files.EditFile(ctx, EditFileArgs{Path: path, Edits: []FileEdit{{Old: "旧", New: "新"}}}); err == nil || !strings.Contains(err.Error(), "memory 工具") {
		t.Errorf("edit_file 不应直接编辑 MEMORY.md：%v", err)
	}
	if got, _ := ps.Read(contextfiles.Memory); got != "- 旧记忆\n" {
		t.Errorf("被拒绝的写入不应改动文件：%q", got)
	}
}

func TestMemoryToolReplacesWholeTopLevelEntry(t *testing.T) {
	ps := newTestPersonal(t)
	original := "# 长期记忆\n\n- 用户喜欢爬山\n  - 周末常去西湖\n\n- 用户不吃香菜\n"
	if err := ps.Write(contextfiles.Memory, original); err != nil {
		t.Fatal(err)
	}
	tools := &memoryTools{personal: ps, guard: newTestGuard(t)}
	ctx := newApprovedMemoryContext("s1")
	if _, err := tools.Memory(ctx, MemoryArgs{
		Action: "replace", OldText: "喜欢爬山", Content: "- 用户喜欢周末去爬山\n  - 天气好时去",
	}); err != nil {
		t.Fatal(err)
	}
	content, _ := ps.Read(contextfiles.Memory)
	want := "# 长期记忆\n\n- 用户喜欢周末去爬山\n  - 天气好时去\n\n- 用户不吃香菜\n"
	if content != want {
		t.Fatalf("replace 应只换整条及其子项：\n得到：%q\n期望：%q", content, want)
	}
	if _, err := tools.Memory(ctx, MemoryArgs{Action: "remove", OldText: "不吃香菜"}); err != nil {
		t.Fatal(err)
	}
	content, _ = ps.Read(contextfiles.Memory)
	want = "# 长期记忆\n\n- 用户喜欢周末去爬山\n  - 天气好时去\n"
	if content != want {
		t.Fatalf("remove 应删掉整条：\n得到：%q\n期望：%q", content, want)
	}
}

func TestMemoryToolRequiresListEntryForContentAndOldText(t *testing.T) {
	ps := newTestPersonal(t)
	if err := ps.Write(contextfiles.Memory, "# 爬山\n\n- 用户喜欢徒步\n\n普通段落，提到爬山。\n"); err != nil {
		t.Fatal(err)
	}
	tools := &memoryTools{personal: ps, guard: newTestGuard(t)}
	ctx := newApprovedMemoryContext("s1")
	for _, args := range []MemoryArgs{
		// old_text 唯一，但其中一次出现在标题/段落里，不在列表条目内。
		{Action: "replace", OldText: "爬山", Content: "- 用户喜欢徒步"},
		{Action: "remove", OldText: "普通段落"},
		// content 不是顶层列表项，或一次给了多条。
		{Action: "replace", OldText: "徒步", Content: "用户喜欢爬山"},
		{Action: "replace", OldText: "徒步", Content: "- 一条\n- 两条"},
		{Action: "add", Content: "普通一段"},
	} {
		if _, err := tools.Memory(ctx, args); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("Memory(%+v) 应返回 ErrInvalidArgs，实际 %v", args, err)
		}
	}
	if got, _ := ps.Read(contextfiles.Memory); got != "# 爬山\n\n- 用户喜欢徒步\n\n普通段落，提到爬山。\n" {
		t.Fatalf("被拒绝的操作不应改动文件：%q", got)
	}
}
