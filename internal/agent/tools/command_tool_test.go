package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/hellolyx1618/ark/internal/approval"

	"github.com/hellolyx1618/ark/internal/domain"
)

func commandTestTools(t *testing.T) (*commandTools, *testServices, string) {
	t.Helper()
	svc, _, _ := newReadPolicyTestEnv(t)
	tools := &commandTools{files: svc.WorkspaceFileService, paths: testPaths(t), guard: newTestGuard(t)}
	dir, err := svc.WorkspaceFileService.SessionDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	return tools, svc, dir
}

func approvedCommandContext(sessionID string) *testToolContext {
	ctx := newTestToolContext(sessionID)
	ctx.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: true}
	return ctx
}

func TestRunCommandRegisteredAsWriteToolWithTimeout(t *testing.T) {
	_, svc, _ := commandTestTools(t)
	catalog := mustCatalog(t, CommandTools(CommandDeps{
		Files: svc.WorkspaceFileService, Approval: newTestGuard(t),
	}))
	built := catalog.All()
	found := false
	description := ""
	for _, tool := range built {
		if tool.Name() == domain.ToolRunCommand {
			found = true
			description = tool.Description()
		}
	}
	if !found {
		t.Fatal("有工作区文件服务时应注册 run_command")
	}
	meta := toolMetaByName(t, catalog, domain.ToolRunCommand)
	if meta.ReadOnly {
		t.Error("run_command 会修改本机状态，不能登记为只读工具")
	}
	if meta.Retry.MaxAttempts > 1 {
		t.Error("run_command 不能自动重试，避免重复执行有副作用的命令")
	}
	if meta.Timeout < MaxCommandTimeout+commandWaitDelay {
		t.Errorf("run_command 的超时应覆盖命令时限和回收等待：%v", meta.Timeout)
	}
	for _, want := range []string{"shell", "不需要审批", "先请求用户批准", "cwd", "timeout_seconds", "最大 600", "exit_code", "stdout", "stderr", "16KB", "stdout_truncated", "不要用 run_command 绕过"} {
		if !strings.Contains(description, want) {
			t.Errorf("run_command 描述缺少 %q：%q", want, description)
		}
	}
}

func TestRunCommandRunsInSessionDirWithoutApproval(t *testing.T) {
	tools, _, dir := commandTestTools(t)
	proof := filepath.Join(dir, "approval-proof.txt")
	args := RunCommandArgs{Command: "printf 'approved\\n' > approval-proof.txt"}

	ctx := newTestToolContext("s1")
	result, err := tools.RunCommand(ctx, args)
	if err != nil {
		t.Fatalf("会话目录内应直接执行命令：%v", err)
	}
	if result.Cwd != dir || result.ExitCode != 0 || result.TimedOut {
		t.Fatalf("会话目录内的命令执行结果不正确：%+v", result)
	}
	if len(ctx.hints) != 0 || len(ctx.payloads) != 0 {
		t.Fatalf("在会话目录内执行不应请求用户批准：%v / %#v", ctx.hints, ctx.payloads)
	}
	if data, err := os.ReadFile(proof); err != nil || string(data) != "approved\n" {
		t.Fatalf("命令应在当前会话目录下运行并写入文件：%q / %v", data, err)
	}
}

func TestRunCommandOutsideHomeNeedsApprovalAndRunsAfterApproval(t *testing.T) {
	tools, _, _ := commandTestTools(t)
	outside := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(outside); err == nil {
		outside = resolved
	}
	args := RunCommandArgs{Command: "printf 'outside\\n' > proof.txt", Cwd: outside}
	proof := filepath.Join(outside, "proof.txt")

	ctx := newTestToolContext("s1")
	pending, err := tools.RunCommand(ctx, args)
	if err != nil {
		t.Fatalf("主目录外 cwd 应先进入审批：%v", err)
	}
	if pending.Cwd != outside || pending.DurationMS != 0 || len(ctx.hints) != 1 {
		t.Fatalf("主目录外 cwd 应返回待审批结果：%+v / %v", pending, ctx.hints)
	}
	if _, err := os.Stat(proof); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("批准前不应执行命令：%v", err)
	}

	approved := approvedCommandContext("s1")
	result, err := tools.RunCommand(approved, args)
	if err != nil || result.ExitCode != 0 || result.Cwd != outside {
		t.Fatalf("批准后应可执行主目录外 cwd 的命令：%+v / %v", result, err)
	}
	if data, err := os.ReadFile(proof); err != nil || string(data) != "outside\n" {
		t.Fatalf("命令应在指定主目录外目录执行：%q / %v", data, err)
	}
}

func TestRunCommandOutsideSessionNeedsApproval(t *testing.T) {
	tools, svc, _ := commandTestTools(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "outside-command-cwd")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	resolved, err := svc.WorkspaceFileService.ResolveUserFilePath("s1", outside)
	if err != nil {
		t.Fatal(err)
	}
	args := RunCommandArgs{Command: "printf 'outside\\n' > approval-proof.txt", Cwd: outside}
	proof := filepath.Join(outside, "approval-proof.txt")

	ctx := newTestToolContext("s1")
	pending, err := tools.RunCommand(ctx, args)
	if err != nil {
		t.Fatalf("会话目录外首次调用应登记审批而不是报错：%v", err)
	}
	if pending.Cwd != resolved.Path || pending.DurationMS != 0 {
		t.Fatalf("待审批结果不应执行命令：%+v", pending)
	}
	if len(ctx.hints) != 1 {
		t.Fatalf("会话目录外执行前应请求用户批准：%v", ctx.hints)
	}
	hint := ctx.hints[0]
	for _, want := range []string{args.Command, resolved.Path, "超时：120 秒", "本机执行"} {
		if !strings.Contains(hint, want) {
			t.Errorf("审批文案应包含 %q：%q", want, hint)
		}
	}
	if len(ctx.payloads) != 1 {
		t.Fatalf("应登记一条结构化审批 payload：%#v", ctx.payloads)
	}
	payload := ctx.payloads[0]
	if payload["kind"] != domain.ApprovalKindCommand || payload["command"] != args.Command ||
		payload["cwd"] != resolved.Path || payload["timeout_seconds"] != 120 {
		t.Fatalf("审批 payload 不正确：%#v", payload)
	}
	if _, err := os.Stat(proof); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("用户批准前不应执行命令：%v", err)
	}

	approved := approvedCommandContext("s1")
	result, err := tools.RunCommand(approved, args)
	if err != nil {
		t.Fatalf("批准后应执行命令：%v", err)
	}
	if result.ExitCode != 0 || result.TimedOut {
		t.Fatalf("命令执行结果不正确：%+v", result)
	}
	if len(approved.hints) != 0 {
		t.Errorf("已批准的重放不应再次请求批准：%v", approved.hints)
	}
	if data, err := os.ReadFile(proof); err != nil || string(data) != "outside\n" {
		t.Fatalf("批准后命令应在指定目录运行并写入文件：%q / %v", data, err)
	}
}

func TestRunCommandCapturesStdoutStderrAndExitCode(t *testing.T) {
	tools, _, dir := commandTestTools(t)
	ctx := approvedCommandContext("s1")
	result, err := tools.RunCommand(ctx, RunCommandArgs{
		Command: "printf 'out'; printf 'err' >&2; exit 7",
		Cwd:     dir,
	})
	if err != nil {
		t.Fatalf("非零退出码应作为结果返回，而不是工具错误：%v", err)
	}
	if result.ExitCode != 7 {
		t.Fatalf("exit_code = %d，期望 7", result.ExitCode)
	}
	if result.Stdout != "out" || result.Stderr != "err" {
		t.Fatalf("stdout/stderr 捕获不正确：%+v", result)
	}
	if result.StdoutBytes != 3 || result.StderrBytes != 3 {
		t.Fatalf("输出字节数不正确：%+v", result)
	}
	if result.TimedOut || result.StdoutTruncated || result.StderrTruncated {
		t.Fatalf("正常退出不应带截断或超时标记：%+v", result)
	}
	if result.DurationMS < 0 {
		t.Fatalf("duration_ms 不能为负：%d", result.DurationMS)
	}
}

func TestRunCommandCwdResolvesAndRejectsInvalidDirectories(t *testing.T) {
	tools, _, dir := commandTestTools(t)
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	wantSub, err := filepath.EvalSymlinks(sub)
	if err != nil {
		t.Fatal(err)
	}
	ctx := newTestToolContext("s1")
	result, err := tools.RunCommand(ctx, RunCommandArgs{Command: "pwd -P", Cwd: wantSub})
	if err != nil {
		t.Fatalf("会话目录内的绝对 cwd 应可用：%v", err)
	}
	if len(ctx.hints) != 0 {
		t.Fatalf("会话目录内的 cwd 不应请求批准：%v", ctx.hints)
	}
	if got := strings.TrimSpace(result.Stdout); got != wantSub {
		t.Fatalf("命令应在 cwd 指定的目录运行：got %q, want %q", got, wantSub)
	}

	blankCtx := newTestToolContext("s1")
	blank, err := tools.RunCommand(blankCtx, RunCommandArgs{Command: "pwd -P", Cwd: "   "})
	wantDir, resolveErr := filepath.EvalSymlinks(dir)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	if err != nil || len(blankCtx.hints) != 0 || strings.TrimSpace(blank.Stdout) != wantDir {
		t.Fatalf("空白 cwd 应回退到当前会话目录：%+v / %v / %v", blank, err, blankCtx.hints)
	}

	ctx = newTestToolContext("s1")
	if _, err := tools.RunCommand(ctx, RunCommandArgs{Command: "pwd", Cwd: "sub"}); !errors.Is(err, ErrInvalidArgs) {
		t.Errorf("相对 cwd 应返回 ErrInvalidArgs，实际 %v", err)
	}
	if len(ctx.hints) != 0 {
		t.Errorf("相对 cwd 不应请求批准：%v", ctx.hints)
	}

	file := filepath.Join(dir, "not-a-dir.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{"missing", file} {
		ctx := newTestToolContext("s1")
		_, err := tools.RunCommand(ctx, RunCommandArgs{Command: "pwd", Cwd: cwd})
		if !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("无效 cwd %q 应返回 ErrInvalidArgs，实际 %v", cwd, err)
		}
		if len(ctx.hints) != 0 {
			t.Errorf("无效 cwd %q 不应先请求用户批准：%v", cwd, ctx.hints)
		}
	}
}

func TestRunCommandRejectsInvalidArgsBeforeApproval(t *testing.T) {
	tools, _, dir := commandTestTools(t)
	cases := []struct {
		name string
		args RunCommandArgs
	}{
		{"empty command", RunCommandArgs{Command: "  \n ", Cwd: dir}},
		{"nul", RunCommandArgs{Command: "echo a\x00b", Cwd: dir}},
		{"too long", RunCommandArgs{Command: strings.Repeat("x", maxCommandLength+1), Cwd: dir}},
		{"negative timeout", RunCommandArgs{Command: "true", Cwd: dir, TimeoutSeconds: -1}},
		{"timeout over max", RunCommandArgs{Command: "true", Cwd: dir, TimeoutSeconds: int(MaxCommandTimeout/time.Second) + 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newTestToolContext("s1")
			if _, err := tools.RunCommand(ctx, tc.args); !errors.Is(err, ErrInvalidArgs) {
				t.Fatalf("应返回 ErrInvalidArgs，实际 %v", err)
			}
			if len(ctx.hints) != 0 {
				t.Fatalf("参数非法时不应请求用户批准：%v", ctx.hints)
			}
		})
	}
}

func TestRunCommandTimeoutKillsProcessGroup(t *testing.T) {
	tools, _, dir := commandTestTools(t)
	args := RunCommandArgs{
		Command:        "( sleep 2; touch late.txt ) & wait",
		Cwd:            dir,
		TimeoutSeconds: 1,
	}
	started := time.Now()
	result, err := tools.RunCommand(approvedCommandContext("s1"), args)
	if err != nil {
		t.Fatalf("超时应以结果返回：%v", err)
	}
	if !result.TimedOut || result.ExitCode != -1 {
		t.Fatalf("超时结果标记不正确：%+v", result)
	}
	if time.Since(started) > 4*time.Second {
		t.Fatalf("命令超时后应立即终止并返回，实际用了 %s", time.Since(started))
	}

	// 若只杀了 shell，后台子 shell 会在 2 秒后写入 late.txt。
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "late.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("超时应终止整个进程组，后台子进程仍继续运行：%v", err)
	}
}

func TestRunCommandParentCancelStopsCommand(t *testing.T) {
	tools, _, dir := commandTestTools(t)
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := newTestToolContext("s1")
	ctx.base = base
	ctx.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: true}
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()

	started := time.Now()
	_, err := tools.RunCommand(ctx, RunCommandArgs{Command: "sleep 30", Cwd: dir, TimeoutSeconds: 60})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("用户停止应返回 context.Canceled，实际 %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("取消后应尽快终止命令，实际用了 %s", elapsed)
	}
}

func TestRunCommandTruncatesLargeOutput(t *testing.T) {
	tools, _, dir := commandTestTools(t)
	ctx := approvedCommandContext("s1")
	result, err := tools.RunCommand(ctx, RunCommandArgs{
		Command: `awk 'BEGIN { for (i=0; i<20000; i++) printf "0123456789"; printf "TAIL" }'`,
		Cwd:     dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 0 || result.TimedOut {
		t.Fatalf("命令执行结果不正确：%+v", result)
	}
	if result.StdoutBytes != 200004 {
		t.Fatalf("stdout_bytes = %d，期望 200004", result.StdoutBytes)
	}
	if !result.StdoutTruncated {
		t.Fatal("超过上限的输出应标记 stdout_truncated")
	}
	if len(result.Stdout) >= result.StdoutBytes {
		t.Fatalf("截断后的 stdout 不应再和原始输出一样长：%d", len(result.Stdout))
	}
	if !strings.HasPrefix(result.Stdout, "0123456789") || !strings.HasSuffix(result.Stdout, "TAIL") {
		t.Fatalf("截断后应保留开头和结尾：%q ... %q", result.Stdout[:20], result.Stdout[len(result.Stdout)-20:])
	}
	if !strings.Contains(result.Stdout, "省略") || !utf8.ValidString(result.Stdout) {
		t.Fatal("截断结果应带省略标记且仍是有效 UTF-8")
	}
}

func TestCommandOutputBufferHeadTailAndUTF8Boundary(t *testing.T) {
	buf := newCommandOutputBuffer(64)
	content := strings.Repeat("界", 100) // 300 字节的合法 UTF-8
	n, err := buf.Write([]byte(content))
	if err != nil || n != len(content) {
		t.Fatalf("Write = %d, %v，期望接受全部 %d 字节", n, err, len(content))
	}
	got, truncated, total := buf.result()
	if !truncated || total != len(content) {
		t.Fatalf("truncated/total 不正确：%v / %d", truncated, total)
	}
	if !utf8.ValidString(got) {
		t.Fatal("在 UTF-8 字符边界截断后仍应有效")
	}
	if !strings.HasPrefix(got, strings.Repeat("界", 3)) || !strings.HasSuffix(got, strings.Repeat("界", 3)) {
		t.Fatalf("应保留开头和结尾：%q", got)
	}
	if !strings.Contains(got, "省略") {
		t.Fatalf("应有省略标记：%q", got)
	}

	small := newCommandOutputBuffer(64)
	if n, err := small.Write([]byte("hello 世界")); err != nil || n != len("hello 世界") {
		t.Fatalf("小输出 Write 失败：%d / %v", n, err)
	}
	got, truncated, total = small.result()
	if truncated || total != len("hello 世界") || got != "hello 世界" {
		t.Fatalf("未超限的输出应原样返回：%q / %v / %d", got, truncated, total)
	}

	// 分多次写入并超出容量时，环形尾部缓冲必须保持最后内容的顺序。
	chunks := newCommandOutputBuffer(10) // 头 5 字节，尾 5 字节
	for _, part := range []string{"012", "345", "678", "9ab", "cdef"} {
		if _, err := chunks.Write([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	got, truncated, total = chunks.result()
	if !truncated || total != 16 || !strings.HasPrefix(got, "01234") || !strings.HasSuffix(got, "bcdef") {
		t.Fatalf("多次写入的截断结果不正确：%q / %v / %d", got, truncated, total)
	}
	if !strings.Contains(got, "省略 6 字节") {
		t.Fatalf("省略字节数不正确：%q", got)
	}
}

func TestRunCommandDestructiveInSessionNeedsApproval(t *testing.T) {
	tools, _, dir := commandTestTools(t)
	target := filepath.Join(dir, "today.md")
	if err := os.WriteFile(target, []byte("note"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf("rm -f %q", target)

	ctx := newTestToolContext("s1")
	if _, err := tools.RunCommand(ctx, RunCommandArgs{Command: command, Cwd: dir}); err != nil {
		t.Fatalf("会话目录内的高危命令应登记审批：%v", err)
	}
	assertApprovalRequest(t, ctx, domain.ToolRunCommand)
	if !strings.Contains(ctx.hints[0], "审批原因") || !strings.Contains(ctx.hints[0], "高危删除") {
		t.Fatalf("审批提示应说明高危原因：%q", ctx.hints[0])
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("批准前不应删除文件：%v", err)
	}
	if _, err := tools.RunCommand(approvedCommandContext("s1"), RunCommandArgs{Command: command, Cwd: dir}); err != nil {
		t.Fatalf("批准后应执行删除：%v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("批准后目标文件应已删除：%v", err)
	}
}

func TestRunCommandAlwaysScopeIsCommandSpecific(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	svc, _, _ := newReadPolicyTestEnv(t)
	tools := &commandTools{files: svc.WorkspaceFileService, paths: testPaths(t), guard: guard}
	outside := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(outside); err == nil {
		outside = resolved
	}
	resolved, err := svc.WorkspaceFileService.ResolveUserFilePath("s1", outside)
	if err != nil {
		t.Fatal(err)
	}
	command := "rm -f a.md"
	if _, err := tools.RunCommand(alwaysApproveContext("s1"), RunCommandArgs{Command: command, Cwd: outside}); err != nil {
		t.Fatalf("始终允许后应执行删除：%v", err)
	}
	same := map[string]any{"command": command, "cwd": resolved.Path, "timeout_seconds": 120}
	if got := guard.Evaluate("s2", domain.ToolRunCommand, same); got != approval.DecisionAllow {
		t.Fatalf("同命令同目录 Evaluate = %v，期望 allow", got)
	}
	other := map[string]any{"command": "rm -f b.md", "cwd": resolved.Path, "timeout_seconds": 120}
	if got := guard.Evaluate("s2", domain.ToolRunCommand, other); got != approval.DecisionAsk {
		t.Fatalf("其他删除命令 Evaluate = %v，期望 ask", got)
	}
	next := newTestToolContext("s1")
	if _, err := tools.RunCommand(next, RunCommandArgs{Command: command, Cwd: outside}); err != nil {
		t.Fatalf("始终允许的同命令不应再弹窗：%v", err)
	}
	if len(next.hints) != 0 {
		t.Fatalf("始终允许的同命令不应再请求批准：%v", next.hints)
	}
}

func TestRunCommandAbsoluteTargetApprovalOmitsCwd(t *testing.T) {
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	svc, _, _ := newReadPolicyTestEnv(t)
	tools := &commandTools{files: svc.WorkspaceFileService, paths: testPaths(t), guard: guard}
	outside := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(outside); err == nil {
		outside = resolved
	}
	resolvedCwd, err := svc.WorkspaceFileService.ResolveUserFilePath("s1", outside)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "today.md")
	if err := os.WriteFile(target, []byte("note"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf("rm -f %q", target)
	args := RunCommandArgs{Command: command, Cwd: outside}

	ctx := newTestToolContext("s1")
	if _, err := tools.RunCommand(ctx, args); err != nil {
		t.Fatalf("会话目录外命令应登记审批：%v", err)
	}
	assertApprovalRequest(t, ctx, domain.ToolRunCommand)
	hint := ctx.hints[0]
	if !strings.Contains(hint, command) || !strings.Contains(hint, "超时：120 秒") {
		t.Fatalf("审批文案缺少命令或超时：%q", hint)
	}
	if strings.Contains(hint, "工作目录") {
		t.Fatalf("绝对路径删除不应提示工作目录：%q", hint)
	}
	if payload := ctx.payloads[0]; payload["cwd"] != resolvedCwd.Path {
		t.Fatalf("结构化 payload 仍应保留 cwd：%#v", payload)
	}

	if _, err := tools.RunCommand(alwaysApproveContext("s1"), args); err != nil {
		t.Fatalf("始终允许后应执行删除：%v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("批准后目标文件应已删除：%v", err)
	}
	sameCommandOtherCwd := map[string]any{"command": command, "cwd": "/tmp/other", "timeout_seconds": 120}
	if got := guard.Evaluate("s2", domain.ToolRunCommand, sameCommandOtherCwd); got != approval.DecisionAllow {
		t.Fatalf("绝对路径命令换工作目录 Evaluate = %v，期望 allow", got)
	}
	other := map[string]any{"command": "rm -f other.md", "cwd": resolvedCwd.Path, "timeout_seconds": 120}
	if got := guard.Evaluate("s2", domain.ToolRunCommand, other); got != approval.DecisionAsk {
		t.Fatalf("其他删除命令 Evaluate = %v，期望 ask", got)
	}
}

func TestRunCommandApprovalReasonsCoverRiskAndPaths(t *testing.T) {
	tools, _, dir := commandTestTools(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(outside); err == nil {
		outside = resolved
	}

	for _, tc := range []struct {
		name    string
		command string
		want    string
	}{
		{"destructive in session", `rm -f "inside.txt"`, "高危删除"},
		{"unparseable command", "echo $(rm -f a)", "无法可靠解析"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newTestToolContext("s1")
			if _, err := tools.RunCommand(ctx, RunCommandArgs{Command: tc.command, Cwd: dir}); err != nil {
				t.Fatalf("应先登记审批而不是报错：%v", err)
			}
			if len(ctx.hints) != 1 || len(ctx.payloads) != 1 {
				t.Fatalf("应发出一次审批：%v / %#v", ctx.hints, ctx.payloads)
			}
			if !strings.Contains(ctx.hints[0], "审批原因") || !strings.Contains(ctx.hints[0], tc.want) {
				t.Fatalf("审批提示应包含原因 %q：%q", tc.want, ctx.hints[0])
			}
			if reasons, ok := ctx.payloads[0]["reasons"].([]string); !ok || len(reasons) == 0 {
				t.Fatalf("payload 应携带结构化审批原因：%#v", ctx.payloads[0])
			}
		})
	}

	outsideCtx := newTestToolContext("s1")
	pending, err := tools.RunCommand(outsideCtx, RunCommandArgs{Command: "pwd", Cwd: outside})
	if err != nil || pending.DurationMS != 0 || len(outsideCtx.hints) != 1 ||
		!strings.Contains(outsideCtx.hints[0], "cwd 在当前会话目录之外："+outside) {
		t.Fatalf("会话目录外 cwd 应说明审批原因：%+v / %v / %v", pending, err, outsideCtx.hints)
	}

	// 命令字符串里的路径不再静态扫描：普通命令即使带外部/敏感/变量路径也直接执行。
	for _, command := range []string{
		fmt.Sprintf("cat %q", filepath.Join(outside, "missing.txt")),
		fmt.Sprintf("cat %q", filepath.Join(home, ".ssh", "ark-test-missing")),
		"cat $HOME/.env_ark_test_missing",
		fmt.Sprintf("cd %q && ls", outside),
		"cd ../.. && ls",
		fmt.Sprintf("printf ok > %q", filepath.Join(outside, "out.txt")),
		"cat $SECRET/file",
	} {
		ctx := newTestToolContext("s1")
		if _, err := tools.RunCommand(ctx, RunCommandArgs{Command: command, Cwd: dir}); err != nil {
			t.Fatalf("普通命令应直接执行（%q）：%v", command, err)
		}
		if len(ctx.hints) != 0 {
			t.Fatalf("普通命令不应因路径参数请求审批（%q）：%v", command, ctx.hints)
		}
	}

	for _, command := range []string{
		"printf ok > inside.txt",
		"cat inside.txt 2>/dev/null",
		`echo "rm -f /tmp/a"`,
		"cd . && pwd",
	} {
		ctx := newTestToolContext("s1")
		if _, err := tools.RunCommand(ctx, RunCommandArgs{Command: command, Cwd: dir}); err != nil {
			t.Fatalf("普通命令应直接执行（%q）：%v", command, err)
		}
		if len(ctx.hints) != 0 {
			t.Fatalf("普通命令不应请求审批（%q）：%v", command, ctx.hints)
		}
	}
}

func TestCommandCwdIsIrrelevant(t *testing.T) {
	cases := []struct {
		command string
		want    bool
	}{
		{command: `rm -f "/Users/flyme/笔记10.md"`, want: true},
		{command: "rm -f -- /tmp/a.md /tmp/b.md", want: true},
		{command: "rm -f a.md", want: false},
		{command: `rm -f "/Users/flyme/笔记10.md" && rm -f other.md`, want: false},
		{command: `rm -f "$HOME/a.md"`, want: false},
		{command: "rm -f /tmp/*.md", want: false},
		{command: "git clean -fd", want: false},
		{command: "rm -f /tmp/a.md $(echo hi)", want: false},
	}
	for _, tc := range cases {
		if got := domain.CommandCwdIsIrrelevant(tc.command); got != tc.want {
			t.Errorf("domain.CommandCwdIsIrrelevant(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

func TestCommandToolNotRegisteredWithoutWorkspaceFiles(t *testing.T) {
	catalog := mustCatalog(t, CommandTools(CommandDeps{Approval: newTestGuard(t)}))
	built := catalog.All()
	for _, tool := range built {
		if tool.Name() == domain.ToolRunCommand {
			t.Fatal("没有工作区文件服务时不应暴露 run_command")
		}
	}
}
