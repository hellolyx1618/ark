package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustedRootSkipsPositionApprovalForWriteEditAndCommand(t *testing.T) {
	svc, root, ps := newReadPolicyTestEnv(t)
	trusted := filepath.Join(root, "trusted-project")
	if err := os.MkdirAll(trusted, 0o755); err != nil {
		t.Fatal(err)
	}
	untrusted := filepath.Join(root, "untrusted-dir")
	if err := os.MkdirAll(untrusted, 0o755); err != nil {
		t.Fatal(err)
	}
	guard := newTestGuard(t)
	if err := guard.AddTrustedRoot(trusted); err != nil {
		t.Fatal(err)
	}
	files := &fileTools{files: svc.WorkspaceFileService, personal: ps, paths: testPaths(t), guard: guard}

	// 可信根内的写/编辑免审批。
	path := filepath.Join(trusted, "note.txt")
	writeCtx := newTestToolContext("s1")
	if _, err := files.WriteFile(writeCtx, WriteFileArgs{Path: path, Content: "hi"}); err != nil {
		t.Fatalf("可信根内写入应成功：%v", err)
	}
	if len(writeCtx.hints) != 0 {
		t.Fatalf("可信根内写入不应审批：%v", writeCtx.hints)
	}
	editCtx := newTestToolContext("s1")
	if _, err := files.EditFile(editCtx, EditFileArgs{Path: path, Edits: []FileEdit{{Old: "hi", New: "bye"}}}); err != nil {
		t.Fatalf("可信根内编辑应成功：%v", err)
	}
	if len(editCtx.hints) != 0 {
		t.Fatalf("可信根内编辑不应审批：%v", editCtx.hints)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "bye" {
		t.Fatalf("可信根内文件内容不正确：%q / %v", data, err)
	}

	// 可信根外的写入仍需审批。
	untrustedCtx := newTestToolContext("s1")
	untrustedPath := filepath.Join(untrusted, "note.txt")
	if _, err := files.WriteFile(untrustedCtx, WriteFileArgs{Path: untrustedPath, Content: "hi"}); err != nil {
		t.Fatalf("可信根外写入应先登记审批：%v", err)
	}
	if len(untrustedCtx.hints) != 1 {
		t.Fatalf("可信根外写入应审批：%v", untrustedCtx.hints)
	}

	// 可信根内的敏感路径仍要审批（读与写都是）。不实际创建 .env，避免受
	// 本机沙箱对这个文件名的写限制；审批在读写前就会发出。
	sensitive := filepath.Join(trusted, ".env")
	sensitiveWriteCtx := newTestToolContext("s1")
	if _, err := files.WriteFile(sensitiveWriteCtx, WriteFileArgs{Path: sensitive, Content: "SECRET=2", Overwrite: true}); err != nil {
		t.Fatalf("可信根内敏感写入应先登记审批：%v", err)
	}
	if len(sensitiveWriteCtx.hints) != 1 {
		t.Fatalf("可信根内敏感写入应审批：%v", sensitiveWriteCtx.hints)
	}
	if _, err := os.Stat(sensitive); !os.IsNotExist(err) {
		t.Fatalf("审批前不应创建敏感文件：%v", err)
	}
	sensitiveReadCtx := newTestToolContext("s1")
	if _, err := files.ReadFile(sensitiveReadCtx, ReadFileArgs{Path: sensitive}); err != nil {
		t.Fatalf("可信根内敏感读取应先登记审批：%v", err)
	}
	if len(sensitiveReadCtx.hints) != 1 {
		t.Fatalf("可信根内敏感读取应审批：%v", sensitiveReadCtx.hints)
	}

	// 命令的 cwd 与路径位于可信根内时免审批；可信根外仍审批；可信根内敏感路径
	// 与高危命令仍审批。
	commands := &commandTools{files: svc.WorkspaceFileService, paths: testPaths(t), guard: guard}
	sessionDir, err := svc.WorkspaceFileService.SessionDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	cmdCtx := newTestToolContext("s1")
	if _, err := commands.RunCommand(cmdCtx, RunCommandArgs{Command: "printf 'ok' > made.txt", Cwd: trusted}); err != nil {
		t.Fatalf("可信根 cwd 应直接执行：%v", err)
	}
	if len(cmdCtx.hints) != 0 {
		t.Fatalf("可信根 cwd 不应审批：%v", cmdCtx.hints)
	}
	if data, err := os.ReadFile(filepath.Join(trusted, "made.txt")); err != nil || string(data) != "ok" {
		t.Fatalf("可信根 cwd 命令应写出文件：%q / %v", data, err)
	}
	absCtx := newTestToolContext("s1")
	absOut := filepath.Join(trusted, "abs.txt")
	if _, err := commands.RunCommand(absCtx, RunCommandArgs{Command: fmt.Sprintf("printf 'x' > %q", absOut), Cwd: sessionDir}); err != nil {
		t.Fatalf("引用可信根路径应直接执行：%v", err)
	}
	if len(absCtx.hints) != 0 {
		t.Fatalf("可信根内路径不应审批：%v", absCtx.hints)
	}
	if _, err := os.Stat(absOut); err != nil {
		t.Fatalf("应写出可信根内文件：%v", err)
	}
	cdCtx := newTestToolContext("s1")
	if _, err := commands.RunCommand(cdCtx, RunCommandArgs{Command: fmt.Sprintf("cd %q && printf 'y' > cd.txt", trusted), Cwd: sessionDir}); err != nil {
		t.Fatalf("cd 到可信根应直接执行：%v", err)
	}
	if len(cdCtx.hints) != 0 {
		t.Fatalf("cd 到可信根不应审批：%v", cdCtx.hints)
	}
	outCtx := newTestToolContext("s1")
	if _, err := commands.RunCommand(outCtx, RunCommandArgs{Command: "pwd", Cwd: untrusted}); err != nil {
		t.Fatalf("可信根外 cwd 应进入审批：%v", err)
	}
	if len(outCtx.hints) != 1 || !strings.Contains(outCtx.hints[0], "cwd 在当前会话目录之外") {
		t.Fatalf("可信根外 cwd 应审批并说明原因：%v", outCtx.hints)
	}
	secretCtx := newTestToolContext("s1")
	if _, err := commands.RunCommand(secretCtx, RunCommandArgs{Command: "cat .env", Cwd: trusted}); err != nil {
		t.Fatalf("可信根内敏感路径应进入审批：%v", err)
	}
	if len(secretCtx.hints) != 1 || !strings.Contains(secretCtx.hints[0], "敏感路径") {
		t.Fatalf("可信根内敏感路径应审批并说明原因：%v", secretCtx.hints)
	}
	riskCtx := newTestToolContext("s1")
	if _, err := commands.RunCommand(riskCtx, RunCommandArgs{Command: "rm -f -r .", Cwd: trusted}); err != nil {
		t.Fatalf("可信根内高危命令应进入审批：%v", err)
	}
	if len(riskCtx.hints) != 1 || !strings.Contains(riskCtx.hints[0], "高危删除") {
		t.Fatalf("可信根内高危命令应审批并说明原因：%v", riskCtx.hints)
	}
}
