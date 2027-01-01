package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"

	"github.com/hellolyx1618/ark/internal/domain"
)

func newReadPolicyTestEnv(t *testing.T) (*testServices, string, *contextfiles.Store) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("ARK_ROOT_DIR", filepath.Join(root, ".myark"))
	st, err := store.InitWithWorkspaceRoot(filepath.Join(root, "ark.db"), filepath.Join(root, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := newTestService(t, st, nil)
	ps := newTestPersonalAt(t, filepath.Join(root, ".myark"))
	return svc, root, ps
}

func writeReadPolicyFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadFilePolicy(t *testing.T) {
	svc, root, ps := newReadPolicyTestEnv(t)
	tools := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: newTestGuard(t)}
	ctx := newTestToolContext("s1")

	homeFile := filepath.Join(root, "notes", "readme.txt")
	writeReadPolicyFile(t, homeFile, "主目录内的普通文件")
	got, err := tools.ReadFile(ctx, ReadFileArgs{Path: homeFile})
	if err != nil || got.Content != "主目录内的普通文件" {
		t.Fatalf("主目录内的非敏感文件应直接可读：%+v / %v", got, err)
	}

	// 会话目录内读无需审批。
	sessionDir, err := svc.WorkspaceFileService.SessionDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	sessionFile := filepath.Join(sessionDir, "notes.txt")
	writeReadPolicyFile(t, sessionFile, "会话内")
	got, err = tools.ReadFile(ctx, ReadFileArgs{Path: sessionFile})
	if err != nil || got.Content != "会话内" || len(ctx.hints) != 0 {
		t.Fatalf("会话目录内读取应免审批：%+v / %v / %v", got, err, ctx.hints)
	}

	// 主目录外普通路径直接读取，无需审批。
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeReadPolicyFile(t, outside, "outside")
	got, err = tools.ReadFile(ctx, ReadFileArgs{Path: outside})
	if err != nil || got.Content != "outside" || len(ctx.hints) != 0 {
		t.Fatalf("主目录外普通文件应免审批读取：%+v / %v / %v", got, err, ctx.hints)
	}

	// 主目录内的敏感目录/文件以及主目录外的敏感文件需先审批。
	sensitiveFile := filepath.Join(root, ".myark", "langfuse.json")
	writeReadPolicyFile(t, sensitiveFile, "{}")
	pendingCtx := newTestToolContext("s1")
	pending, err := tools.ReadFile(pendingCtx, ReadFileArgs{Path: sensitiveFile})
	if err != nil {
		t.Fatalf("敏感读取应先进入审批：%v", err)
	}
	if pending.Content != "" || pending.Path == "" || len(pendingCtx.hints) != 1 {
		t.Fatalf("敏感读取应返回待审批结果：%+v / %v", pending, pendingCtx.hints)
	}
	approved := newTestToolContext("s1")
	approved.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: true}
	if read, err := tools.ReadFile(approved, ReadFileArgs{Path: sensitiveFile}); err != nil || read.Content != "{}" {
		t.Fatalf("批准后应可读取敏感文件：%+v / %v", read, err)
	}
	for _, path := range []string{
		filepath.Join(root, ".env"),
		filepath.Join(root, ".ssh", "id_rsa"),
		filepath.Join(root, "notes", "secret.pem"),
		filepath.Join(t.TempDir(), "outside.pem"),
	} {
		pendingCtx := newTestToolContext("s1")
		pending, err := tools.ReadFile(pendingCtx, ReadFileArgs{Path: path})
		if err != nil {
			t.Fatalf("%s 敏感读取应先进入审批：%v", path, err)
		}
		if pending.Content != "" || pending.Path == "" || len(pendingCtx.hints) != 1 {
			t.Fatalf("%s 敏感读取应返回待审批结果：%+v / %v", path, pending, pendingCtx.hints)
		}
	}

	if err := ps.Write(contextfiles.User, "- 性别：男\n"); err != nil {
		t.Fatal(err)
	}
	personalPath := ps.Path(contextfiles.User)
	got, err = tools.ReadFile(ctx, ReadFileArgs{Path: personalPath})
	if err != nil || got.Content != "- 性别：男\n" {
		t.Fatalf("个人上下文文件应直接可读：%+v / %v", got, err)
	}
}

func TestReadFileWindowPaginatesUTF8(t *testing.T) {
	svc, root, ps := newReadPolicyTestEnv(t)
	tools := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: newTestGuard(t)}
	ctx := newTestToolContext("s1")
	lines := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		lines = append(lines, fmt.Sprintf("第%d行：记忆abc\n", i+1))
	}
	content := strings.Join(lines, "")
	path := filepath.Join(root, "large.txt")
	writeReadPolicyFile(t, path, content)

	var got strings.Builder
	startLine := 1
	for pages := 0; ; pages++ {
		res, err := tools.ReadFile(ctx, ReadFileArgs{
			Path: path, StartLine: startLine, Limit: 3,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !utf8.ValidString(res.Content) {
			t.Fatalf("分批读取不应切坏 UTF-8：%q", res.Content)
		}
		if res.TotalLines != len(lines) || res.TotalSize != int64(len(content)) {
			t.Fatalf("total_lines/total_size 不正确：%+v", res)
		}
		if res.StartLine != startLine || res.EndLine != min(startLine+2, len(lines)) {
			t.Fatalf("行号范围不正确：start_line=%d，结果 %+v", startLine, res)
		}
		if pages == 0 && (!res.Truncated || res.NextStartLine != 4) {
			t.Fatalf("首批读取应标记截断并给出下一批起始行：%+v", res)
		}
		got.WriteString(res.Content)
		if res.NextStartLine == 0 {
			break
		}
		if res.NextStartLine <= startLine || pages > 1000 {
			t.Fatalf("next_start_line 未前进：start_line=%d next=%d", startLine, res.NextStartLine)
		}
		startLine = res.NextStartLine
	}
	if got.String() != content {
		t.Fatalf("分批读取内容不完整：got %d bytes, want %d", got.Len(), len(content))
	}

	if _, err := tools.ReadFile(ctx, ReadFileArgs{Path: path, StartLine: len(lines) + 1}); !errors.Is(err, ErrInvalidArgs) ||
		!strings.Contains(err.Error(), fmt.Sprintf("共 %d 行", len(lines))) {
		t.Fatalf("start_line 超出总行数应提示总行数，实际 %v", err)
	}

	emptyPath := filepath.Join(root, "empty.txt")
	writeReadPolicyFile(t, emptyPath, "")
	if res, err := tools.ReadFile(ctx, ReadFileArgs{Path: emptyPath}); err != nil || res.Content != "" || res.TotalLines != 0 {
		t.Fatalf("空文件应返回空内容：%+v / %v", res, err)
	}

	binaryPath := filepath.Join(root, "binary.dat")
	writeReadPolicyFile(t, binaryPath, "abc\x00def")
	if _, err := tools.ReadFile(ctx, ReadFileArgs{Path: binaryPath}); err == nil {
		t.Fatal("包含 NUL 的二进制文件应被拒绝")
	}

	if err := ps.Write(contextfiles.User, "一\n二\n三\n四\n五\n"); err != nil {
		t.Fatal(err)
	}
	personal, err := tools.ReadFile(ctx, ReadFileArgs{Path: ps.Path(contextfiles.User), StartLine: 2, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if personal.Content != "二\n三\n" || personal.StartLine != 2 || personal.EndLine != 3 ||
		personal.TotalLines != 5 || personal.NextStartLine != 4 || !personal.Truncated {
		t.Fatalf("个人文件按行分批结果不正确：%+v", personal)
	}
}

func TestEditStillReadsFullFileBeyondReadWindow(t *testing.T) {
	svc, _, ps := newReadPolicyTestEnv(t)
	tools := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: newTestGuard(t)}
	ctx := newTestToolContext("s1")
	dir, err := svc.WorkspaceFileService.SessionDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "big.txt")
	content := strings.Repeat("x", 40000) + "END"
	writeReadPolicyFile(t, path, content)

	if _, err := tools.EditFile(ctx, EditFileArgs{
		Path:  path,
		Edits: []FileEdit{{Old: "END", New: "END!"}},
	}); err != nil {
		t.Fatalf("编辑大文件不应被 read_file 的 32KB 窗口截断：%v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content+"!" {
		t.Fatalf("编辑后文件不完整：got %d bytes", len(data))
	}
}

func TestReadFileClampsLimitAndByteWindow(t *testing.T) {
	svc, root, ps := newReadPolicyTestEnv(t)
	tools := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: newTestGuard(t)}
	ctx := newTestToolContext("s1")

	lineCount := service.MaxReadLines + 100
	path := filepath.Join(root, "many-lines.txt")
	writeReadPolicyFile(t, path, strings.Repeat("a\n", lineCount))
	got, err := tools.ReadFile(ctx, ReadFileArgs{
		Path: path, Limit: service.MaxReadLines + 500,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.StartLine != 1 || got.EndLine != service.MaxReadLines || got.NextStartLine != service.MaxReadLines+1 {
		t.Fatalf("limit 应被限制为 %d 行：%+v", service.MaxReadLines, got)
	}
	if got.TotalLines != lineCount || got.Size != int64(got.EndLine*2) || !got.Truncated {
		t.Fatalf("行数上限结果不正确：%+v", got)
	}
	if got.Content != strings.Repeat("a\n", service.MaxReadLines) {
		t.Fatalf("内容不是完整的 %d 行", service.MaxReadLines)
	}

	byteLine := strings.Repeat("界", 100) + "\n"
	bytePath := filepath.Join(root, "byte-limit.txt")
	writeReadPolicyFile(t, bytePath, strings.Repeat(byteLine, 500))
	got, err = tools.ReadFile(ctx, ReadFileArgs{Path: bytePath})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Content) > service.DefaultReadBytes {
		t.Fatalf("单批内容超过 %d 字节：%d", service.DefaultReadBytes, len(got.Content))
	}
	if got.Content != strings.Repeat(byteLine, got.EndLine) || got.NextStartLine != got.EndLine+1 {
		t.Fatalf("字节上限应在完整行之间截断：%+v", got)
	}
	if got.StartLine != 1 || got.EndLine <= 0 || !got.Truncated || got.TotalLines != 500 {
		t.Fatalf("字节上限结果不正确：%+v", got)
	}
}

func TestReadFileClipsLongLineAndKeepsUTF8(t *testing.T) {
	svc, root, ps := newReadPolicyTestEnv(t)
	tools := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: newTestGuard(t)}
	ctx := newTestToolContext("s1")
	line := strings.Repeat("界", service.MaxReadLineRunes+50) + "\n"
	path := filepath.Join(root, "long-line.txt")
	writeReadPolicyFile(t, path, line+"第二行\n")

	got, err := tools.ReadFile(ctx, ReadFileArgs{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(got.Content) {
		t.Fatal("截断超长行破坏 UTF-8")
	}
	if got.StartLine != 1 || got.EndLine != 2 || got.TotalLines != 2 || got.NextStartLine != 0 || !got.Truncated {
		t.Fatalf("超长行截断结果不正确：%+v", got)
	}
	prefix := strings.Repeat("界", service.MaxReadLineRunes)
	if !strings.HasPrefix(got.Content, prefix) || !strings.HasSuffix(got.Content, "\n第二行\n") {
		t.Fatalf("超长行截断内容不正确：%q", got.Content)
	}
	if !strings.Contains(got.Content, "本行过长") {
		t.Fatalf("超长行应带截断标注：%q", got.Content)
	}
}

func newPersonaFileTools(t *testing.T) (*fileTools, *contextfiles.Store) {
	t.Helper()
	svc, _, ps := newReadPolicyTestEnv(t)
	tools := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: newTestGuard(t)}
	return tools, ps
}

func TestWriteIdentityShowsDiffAndRequiresApproval(t *testing.T) {
	tools, ps := newPersonaFileTools(t)
	before := "# 助手身份\n\n- **Name:** Ark\n"
	if err := ps.Write(contextfiles.Identity, before); err != nil {
		t.Fatal(err)
	}
	path := ps.Path(contextfiles.Identity)
	after := "# 助手身份\n\n- **Name:** Nova\n"
	args := WriteFileArgs{Path: path, Content: after, Overwrite: true}

	ctx := newTestToolContext("s1")
	res, err := tools.WriteFile(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != path {
		t.Fatalf("待审批结果应只带路径：%+v", res)
	}
	if len(ctx.hints) != 1 {
		t.Fatalf("写入 IDENTITY.md 应先请求用户批准：%v", ctx.hints)
	}
	if len(ctx.payloads) != 1 || ctx.payloads[0]["kind"] != domain.ApprovalKindFileDiff {
		t.Fatalf("审批 payload 应携带结构化 diff：%#v", ctx.payloads)
	}
	if payloadDiff, ok := ctx.payloads[0]["diff"].(*domain.FileDiff); !ok || payloadDiff == nil || payloadDiff.Path != path {
		t.Fatalf("审批 payload 的 diff 不正确：%#v", ctx.payloads[0]["diff"])
	}
	hint := ctx.hints[0]
	for _, want := range []string{"IDENTITY.md", "--- 修改前", "+++ 修改后", "- - **Name:** Ark", "+ - **Name:** Nova"} {
		if !strings.Contains(hint, want) {
			t.Errorf("审批文案应包含 %q：%q", want, hint)
		}
	}
	if got, err := ps.Read(contextfiles.Identity); err != nil || got != before {
		t.Fatalf("用户批准前不应修改 IDENTITY.md：%q / %v", got, err)
	}

	approved := newTestToolContext("s1")
	approved.callID = "call-write-1"
	approved.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: true}
	if _, err := tools.WriteFile(approved, args); err != nil {
		t.Fatal(err)
	}
	if len(approved.hints) != 0 {
		t.Errorf("已批准的重放不应再次请求批准：%v", approved.hints)
	}
	if got, err := ps.Read(contextfiles.Identity); err != nil || got != after {
		t.Fatalf("批准后应写入新内容：%q / %v", got, err)
	}
	if got, ok := approved.actions.StateDelta[domain.FileDiffStateKey].(*domain.FileDiff); !ok || got.CallID != "call-write-1" || got.Added != 1 {
		t.Fatalf("成功写入后应通过 StateDelta 送出文件 diff：%#v", approved.actions.StateDelta)
	}

	same := newTestToolContext("s1")
	if _, err := tools.WriteFile(same, WriteFileArgs{Path: path, Content: after, Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if len(same.hints) != 0 {
		t.Errorf("内容没有变化时不应请求批准：%v", same.hints)
	}
}

func TestEditSoulShowsDiffAndRequiresApproval(t *testing.T) {
	tools, ps := newPersonaFileTools(t)
	before := "# 表达风格\n\n- 回答先给结论。\n- 不用 emoji。\n"
	if err := ps.Write(contextfiles.Soul, before); err != nil {
		t.Fatal(err)
	}
	path := ps.Path(contextfiles.Soul)
	args := EditFileArgs{Path: path, Edits: []FileEdit{{Old: "不用 emoji。", New: "偶尔用 emoji。"}}}

	ctx := newTestToolContext("s1")
	res, err := tools.EditFile(ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != path || len(ctx.hints) != 1 {
		t.Fatalf("编辑 SOUL.md 应先请求用户批准：%+v / %v", res, ctx.hints)
	}
	if len(ctx.payloads) != 1 || ctx.payloads[0]["kind"] != domain.ApprovalKindFileDiff {
		t.Fatalf("审批 payload 应携带结构化 diff：%#v", ctx.payloads)
	}
	hint := ctx.hints[0]
	for _, want := range []string{"SOUL.md", "--- 修改前", "+++ 修改后", "- - 不用 emoji。", "+ - 偶尔用 emoji。"} {
		if !strings.Contains(hint, want) {
			t.Errorf("审批文案应包含 %q：%q", want, hint)
		}
	}
	if got, err := ps.Read(contextfiles.Soul); err != nil || got != before {
		t.Fatalf("用户批准前不应修改 SOUL.md：%q / %v", got, err)
	}

	approved := newTestToolContext("s1")
	approved.callID = "call-edit-1"
	approved.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: true}
	res, err = tools.EditFile(approved, args)
	if err != nil {
		t.Fatal(err)
	}
	if res.Replacements != 1 || len(approved.hints) != 0 {
		t.Fatalf("批准后应应用修改且不再请求批准：%+v / %v", res, approved.hints)
	}
	want := "# 表达风格\n\n- 回答先给结论。\n- 偶尔用 emoji。\n"
	if got, err := ps.Read(contextfiles.Soul); err != nil || got != want {
		t.Fatalf("批准后的 SOUL.md 不正确：%q / %v", got, err)
	}
	if got, ok := approved.actions.StateDelta[domain.FileDiffStateKey].(*domain.FileDiff); !ok || got.CallID != "call-edit-1" || got.Deleted != 1 || got.Added != 1 {
		t.Fatalf("成功编辑后应通过 StateDelta 送出文件 diff：%#v", approved.actions.StateDelta)
	}
}

func TestFileToolsRejectUserAndMemoryWrites(t *testing.T) {
	tools, ps := newPersonaFileTools(t)
	for _, file := range []contextfiles.File{contextfiles.User, contextfiles.Memory} {
		before := "- 旧内容\n"
		if err := ps.Write(file, before); err != nil {
			t.Fatal(err)
		}
		path := ps.Path(file)
		ctx := newTestToolContext("s1")
		if _, err := tools.WriteFile(ctx, WriteFileArgs{Path: path, Content: "- 新内容\n", Overwrite: true}); err == nil || !strings.Contains(err.Error(), "memory 工具") {
			t.Errorf("%s 的 write_file 应被拒绝并提示 memory 工具，实际 %v", file, err)
		}
		if _, err := tools.EditFile(ctx, EditFileArgs{Path: path, Edits: []FileEdit{{Old: "旧内容", New: "新内容"}}}); err == nil || !strings.Contains(err.Error(), "memory 工具") {
			t.Errorf("%s 的 edit_file 应被拒绝并提示 memory 工具，实际 %v", file, err)
		}
		if len(ctx.hints) != 0 {
			t.Errorf("%s 的 write/edit 不应请求批准，而是直接拒绝：%v", file, ctx.hints)
		}
		if got, err := ps.Read(file); err != nil || got != before {
			t.Errorf("%s 被拒绝后内容不应改变：%q / %v", file, got, err)
		}
	}
}

func TestWriteAndEditGeneratedFileRecordFileDiff(t *testing.T) {
	svc, _, ps := newReadPolicyTestEnv(t)
	tools := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: newTestGuard(t)}
	dir, err := svc.WorkspaceFileService.SessionDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "note.md")

	writeCtx := newTestToolContext("s1")
	writeCtx.callID = "call-write"
	if _, err := tools.WriteFile(writeCtx, WriteFileArgs{Path: path, Content: "one\ntwo\n"}); err != nil {
		t.Fatal(err)
	}
	got, ok := writeCtx.actions.StateDelta[domain.FileDiffStateKey].(*domain.FileDiff)
	if !ok || got == nil {
		t.Fatalf("新建文件后应通过 StateDelta 送出 diff：%#v", writeCtx.actions.StateDelta)
	}
	if got.CallID != "call-write" || got.Added != 2 || got.Deleted != 0 {
		t.Fatalf("新建文件的 diff 统计不正确：%#v", got)
	}

	editCtx := newTestToolContext("s1")
	editCtx.callID = "call-edit"
	if _, err := tools.EditFile(editCtx, EditFileArgs{Path: path, Edits: []FileEdit{{Old: "two", New: "TWO"}}}); err != nil {
		t.Fatal(err)
	}
	got, ok = editCtx.actions.StateDelta[domain.FileDiffStateKey].(*domain.FileDiff)
	if !ok || got == nil {
		t.Fatalf("编辑文件后应通过 StateDelta 送出 diff：%#v", editCtx.actions.StateDelta)
	}
	if got.CallID != "call-edit" || got.Added != 1 || got.Deleted != 1 {
		t.Fatalf("编辑文件的 diff 统计不正确：%#v", got)
	}

	rewriteCtx := newTestToolContext("s1")
	rewriteCtx.callID = "call-rewrite"
	if _, err := tools.WriteFile(rewriteCtx, WriteFileArgs{Path: path, Content: "one\nthree\n", Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	got, ok = rewriteCtx.actions.StateDelta[domain.FileDiffStateKey].(*domain.FileDiff)
	if !ok || got == nil || got.Added != 1 || got.Deleted != 1 {
		t.Fatalf("覆盖已有文件也应展示前后差异：%#v", rewriteCtx.actions.StateDelta)
	}
}

func TestEditFileApprovalScopeAlwaysPersists(t *testing.T) {
	svc, _, ps := newReadPolicyTestEnv(t)
	allowlistPath := filepath.Join(t.TempDir(), "allowlist.json")
	guard, err := approval.NewGuard(allowlistPath)
	if err != nil {
		t.Fatal(err)
	}
	tools := &fileTools{
		files:    svc.WorkspaceFileService,
		personal: ps,
		paths:    testPaths(t),
		guard:    guard,
	}
	before := "# 表达风格\n\n- 回答先给结论。\n- 不用 emoji。\n"
	if err := ps.Write(contextfiles.Soul, before); err != nil {
		t.Fatal(err)
	}
	path := ps.Path(contextfiles.Soul)
	args := EditFileArgs{Path: path, Edits: []FileEdit{{Old: "不用 emoji。", New: "偶尔用 emoji。"}}}

	pendingCtx := newTestToolContext("s1")
	if _, err := tools.EditFile(pendingCtx, args); err != nil {
		t.Fatal(err)
	}
	if len(pendingCtx.hints) != 1 {
		t.Fatalf("编辑 SOUL.md 应先请求用户批准：%v", pendingCtx.hints)
	}
	if len(pendingCtx.payloads) != 1 {
		t.Fatalf("审批 payload 数量 = %d", len(pendingCtx.payloads))
	}
	if pendingCtx.payloads[0]["tool_name"] != domain.ToolEditFile {
		t.Fatalf("审批 payload 缺少 tool_name：%#v", pendingCtx.payloads[0])
	}
	options, ok := pendingCtx.payloads[0]["options"].([]approval.Scope)
	if !ok || len(options) != 3 {
		t.Fatalf("审批 payload 应带 once/session/always：%#v", pendingCtx.payloads[0]["options"])
	}
	constraints, ok := pendingCtx.payloads[0]["constraints"].(*approval.Constraints)
	if !ok || constraints.ArgExact["path"] != path {
		t.Fatalf("审批 payload 应带路径约束：%#v", pendingCtx.payloads[0])
	}
	if got, err := ps.Read(contextfiles.Soul); err != nil || got != before {
		t.Fatalf("批准前不应修改 SOUL.md：%q / %v", got, err)
	}

	approvedCtx := newTestToolContext("s1")
	approvedCtx.confirmation = &toolconfirmation.ToolConfirmation{
		Confirmed: true,
		Payload:   map[string]any{"scope": string(approval.ScopeAlways)},
	}
	res, err := tools.EditFile(approvedCtx, args)
	if err != nil {
		t.Fatal(err)
	}
	if res.Replacements != 1 {
		t.Fatalf("批准后替换次数 = %d，期望 1", res.Replacements)
	}
	if len(approvedCtx.hints) != 0 {
		t.Fatalf("恢复调用不应再次请求批准：%v", approvedCtx.hints)
	}

	nextArgs := EditFileArgs{Path: path, Edits: []FileEdit{{Old: "偶尔用 emoji。", New: "回答简洁。"}}}
	autoCtx := newTestToolContext("s2")
	if _, err := tools.EditFile(autoCtx, nextArgs); err != nil {
		t.Fatal(err)
	}
	if len(autoCtx.hints) != 0 {
		t.Fatalf("always allow 后不应再次请求批准：%v", autoCtx.hints)
	}

	reloaded, err := approval.NewGuard(allowlistPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Evaluate("s3", domain.ToolEditFile, map[string]any{"path": path}); got != approval.DecisionAllow {
		t.Fatalf("重新加载 allowlist 后同路径 Evaluate = %v，期望 allow", got)
	}
	if got := reloaded.Evaluate("s3", domain.ToolEditFile, map[string]any{"path": "/tmp/other.md"}); got != approval.DecisionAsk {
		t.Fatalf("重新加载 allowlist 后其他路径 Evaluate = %v，期望 ask", got)
	}
	if got := reloaded.Evaluate("s3", domain.ToolEditFile, map[string]any{}); got != approval.DecisionAsk {
		t.Fatalf("重新加载 allowlist 后无路径参数 Evaluate = %v，期望 ask", got)
	}
}
