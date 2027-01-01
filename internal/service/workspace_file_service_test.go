package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/store"
)

type fileTestServices struct {
	*WorkspaceFileService
}

func newFileTestService(t *testing.T) (*fileTestServices, *store.Store) {
	t.Helper()
	root := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(t.TempDir(), "ark.db"), root)
	if err != nil {
		t.Fatalf("打开测试库：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &fileTestServices{WorkspaceFileService: NewWorkspaceFileService(st)}, st
}

func TestWriteUserFileSessionBoundaryAndOverwrite(t *testing.T) {
	svc, st := newFileTestService(t)
	ctx := context.Background()
	dir, err := st.Workspaces.WorkspaceDir("s1")
	if err != nil {
		t.Fatal(err)
	}

	res, err := svc.WriteUserFile(ctx, "s1", "notes/a.md", strings.NewReader("hello"), false)
	if err != nil {
		t.Fatalf("写入相对路径：%v", err)
	}
	if res.Size != 5 || len(res.SHA256) != 64 {
		t.Fatalf("写入结果不正确：%+v", res)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "notes", "a.md")); err != nil || string(got) != "hello" {
		t.Fatalf("文件内容不正确：%q / %v", got, err)
	}

	if _, err := svc.WriteUserFile(ctx, "s1", "notes/a.md", strings.NewReader("again"), false); err == nil {
		t.Fatal("默认不应覆盖已有文件")
	}
	if _, err := svc.WriteUserFile(ctx, "s1", "notes/a.md", strings.NewReader("again"), true); err != nil {
		t.Fatalf("允许覆盖时失败：%v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "notes", "a.md")); string(got) != "again" {
		t.Fatalf("覆盖后内容不正确：%q", got)
	}

	if _, err := svc.WriteUserFile(ctx, "s1", filepath.Join(dir, "absolute.md"), strings.NewReader("abs"), false); err != nil {
		t.Fatalf("会话目录内绝对路径应允许：%v", err)
	}
	if _, err := svc.WriteUserFile(ctx, "s1", "../escape.md", strings.NewReader("bad"), false); err == nil {
		t.Fatal("越界相对路径应拒绝")
	}
	if _, err := svc.WriteUserFile(ctx, "s1", filepath.Join(filepath.Dir(dir), "outside.md"), strings.NewReader("bad"), false); err == nil {
		t.Fatal("其他会话目录应拒绝")
	}

	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.WriteUserFile(ctx, "s1", "link.md", strings.NewReader("bad"), true); err == nil {
		t.Fatal("符号链接目标应拒绝")
	}
	if got, _ := os.ReadFile(outside); string(got) != "secret" {
		t.Fatalf("外部文件被改动：%q", got)
	}
}

func TestWriteUserFileInHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	svc, _ := newFileTestService(t)
	ctx := context.Background()
	target := filepath.Join(home, "nested", "note.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	target = filepath.Join(resolvedDir, filepath.Base(target))

	res, err := svc.WriteUserFileInHome(ctx, target, strings.NewReader("hello"), false)
	if err != nil {
		t.Fatalf("写入绝对路径：%v", err)
	}
	if res.Path != target || res.Size != 5 || len(res.SHA256) != 64 {
		t.Fatalf("写入结果不正确：%+v", res)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "hello" {
		t.Fatalf("文件内容不正确：%q / %v", got, err)
	}

	if _, err := svc.WriteUserFileInHome(ctx, target, strings.NewReader("again"), false); err == nil {
		t.Fatal("默认不应覆盖已有文件")
	}
	if _, err := svc.WriteUserFileInHome(ctx, target, strings.NewReader("again"), true); err != nil {
		t.Fatalf("允许覆盖时失败：%v", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "again" {
		t.Fatalf("覆盖后内容不正确：%q", got)
	}

	link := filepath.Join(home, "link.md")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.WriteUserFileInHome(ctx, link, strings.NewReader("bad"), true); err == nil {
		t.Fatal("符号链接目标应拒绝")
	}
	if got, _ := os.ReadFile(target); string(got) != "again" {
		t.Fatalf("符号链接目标被改动：%q", got)
	}

	outside := t.TempDir()
	if _, err := svc.WriteUserFileInHome(ctx, filepath.Join(outside, "x.md"), strings.NewReader("bad"), false); err == nil {
		t.Fatal("主目录之外的绝对路径应拒绝")
	}
	escaped := filepath.Join(home, "escape")
	if err := os.Symlink(outside, escaped); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.WriteUserFileInHome(ctx, filepath.Join(escaped, "x.md"), strings.NewReader("bad"), false); err == nil {
		t.Fatal("主目录内符号链接指向主目录外应拒绝")
	}
}

func TestResolveUserFilePathClassifiesHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	svc, _ := newFileTestService(t)

	homeFile := filepath.Join(home, "note.md")
	resolved, err := svc.ResolveUserFilePath("s1", homeFile)
	if err != nil || resolved.InSession || !resolved.InHome {
		t.Fatalf("主目录内路径应标记 InHome：%+v / %v", resolved, err)
	}

	outsideDir := t.TempDir()
	if canonical, err := filepath.EvalSymlinks(outsideDir); err == nil {
		outsideDir = canonical
	}
	outsideFile := filepath.Join(outsideDir, "note.md")
	resolved, err = svc.ResolveUserFilePath("s1", outsideFile)
	if err != nil || resolved.Path != outsideFile || resolved.InSession || resolved.InHome {
		t.Fatalf("主目录外路径应允许解析但标记为需审批：%+v / %v", resolved, err)
	}
}

func TestEnsureUserPathInHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := EnsureUserPathInHome(filepath.Join(home, "nested", "a.md")); err != nil {
		t.Fatalf("主目录内绝对路径应通过：%v", err)
	}
	if err := EnsureUserPathInHome("~/a.md"); err != nil {
		t.Fatalf("~/ 路径应通过：%v", err)
	}
	if err := EnsureUserPathInHome(home); err != nil {
		t.Fatalf("主目录本身应通过：%v", err)
	}
	if err := EnsureUserPathInHome(t.TempDir() + "/a.md"); err == nil {
		t.Fatal("主目录外绝对路径应拒绝")
	}
}

func TestCopyUserFile(t *testing.T) {
	svc, st := newFileTestService(t)
	ctx := context.Background()
	if _, err := svc.WriteUserFile(ctx, "s1", "src.txt", strings.NewReader("source"), false); err != nil {
		t.Fatal(err)
	}
	res, err := svc.CopyUserFile(ctx, "s1", "src.txt", "copy.txt", false)
	if err != nil || res.Size != 6 {
		t.Fatalf("复制失败：%+v / %v", res, err)
	}
	dir, _ := st.Workspaces.WorkspaceDir("s1")
	if got, err := os.ReadFile(filepath.Join(dir, "copy.txt")); err != nil || string(got) != "source" {
		t.Fatalf("复制内容不正确：%q / %v", got, err)
	}
	if _, err := svc.CopyUserFile(ctx, "s1", "src.txt", "src.txt", true); err == nil {
		t.Fatal("源与目标相同应拒绝")
	}
	if _, err := svc.CopyUserFile(ctx, "s1", "missing.txt", "x.txt", false); err == nil {
		t.Fatal("缺失源文件应拒绝")
	}
}

func TestReadUserFileSessionBoundaryAndAnywhere(t *testing.T) {
	svc, st := newFileTestService(t)
	ctx := context.Background()
	if _, err := svc.WriteUserFile(ctx, "s1", "notes/a.md", strings.NewReader("hello"), false); err != nil {
		t.Fatal(err)
	}
	got, err := svc.ReadUserFile(ctx, "s1", "notes/a.md")
	if err != nil || got.Content != "hello" || got.Size != 5 {
		t.Fatalf("读取会话文件失败：%+v / %v", got, err)
	}
	if _, err := svc.ReadUserFile(ctx, "s1", "missing.md"); err == nil {
		t.Error("缺失文件应报错")
	}
	if _, err := svc.ReadUserFile(ctx, "s1", "../outside.md"); err == nil {
		t.Error("会话目录外的相对路径应拒绝")
	}

	dir, _ := st.Workspaces.WorkspaceDir("s1")
	outsideDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(outsideDir, "outside.md")
	if err := os.WriteFile(outside, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	any, err := svc.ReadUserFileAnywhere(ctx, outside)
	if err != nil || any.Content != "external" || any.Path != outside {
		t.Fatalf("读取绝对路径失败：%+v / %v", any, err)
	}
	link := filepath.Join(dir, "link.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("当前环境不支持符号链接：%v", err)
	}
	if _, err := svc.ReadUserFile(ctx, "s1", "link.md"); err == nil {
		t.Error("符号链接文件不应被读取")
	}
}

func TestReadTextWindowLines(t *testing.T) {
	content := "第一行\r\n第二行\n\n第四行"
	got, err := ReadTextWindow(content, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "第一行\r\n第二行\n" || got.StartLine != 1 || got.EndLine != 2 || got.NextStartLine != 3 {
		t.Fatalf("前两行窗口不正确：%+v", got)
	}
	if got.TotalLines != 4 || got.TotalSize != int64(len(content)) || got.Size != int64(len(got.Content)) || !got.Truncated {
		t.Fatalf("窗口元信息不正确：%+v", got)
	}

	last, err := ReadTextWindow(content, 3, 10)
	if err != nil {
		t.Fatal(err)
	}
	if last.Content != "\n第四行" || last.StartLine != 3 || last.EndLine != 4 || last.NextStartLine != 0 {
		t.Fatalf("末段窗口不正确：%+v", last)
	}

	if _, err := ReadTextWindow(content, 5, 0); !errors.Is(err, ErrReadStartLineOutOfRange) {
		t.Fatalf("start_line 越界应返回 ErrReadStartLineOutOfRange，实际 %v", err)
	}
	if empty, err := ReadTextWindow("", 1, 0); err != nil || empty.Content != "" || empty.TotalLines != 0 {
		t.Fatalf("空文件应返回空窗口：%+v / %v", empty, err)
	}
	if _, err := ReadTextWindow("a\x00b", 1, 0); !errors.Is(err, ErrReadBinaryFile) {
		t.Fatalf("含 NUL 的内容应返回 ErrReadBinaryFile，实际 %v", err)
	}
	if _, err := ReadTextWindow("ok\xff", 1, 0); !errors.Is(err, ErrReadInvalidUTF8) {
		t.Fatalf("非法 UTF-8 应返回 ErrReadInvalidUTF8，实际 %v", err)
	}

	svc, st := newFileTestService(t)
	dir, err := st.Workspaces.WorkspaceDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "lines.txt")
	if err := os.WriteFile(path, []byte("a\nb\nc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, err := svc.ResolveUserFilePath("s1", path)
	if err != nil {
		t.Fatal(err)
	}
	window, err := svc.ReadUserFilePath(resolved, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if window.Path != resolved.Path || window.Content != "b\n" || window.StartLine != 2 || window.EndLine != 2 ||
		window.TotalLines != 3 || window.NextStartLine != 3 || !window.Truncated {
		t.Fatalf("文件按行窗口不正确：%+v", window)
	}
}

// TestDeleteConversationRemovesWorkspaceAndFiles 覆盖删除会话对工作目录和
// agent_session_files 索引的清理。
func TestDeleteConversationRemovesWorkspaceAndFiles(t *testing.T) {
	svc, st := newFileTestService(t)
	ctx := context.Background()
	created, err := NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := created.Session.ID()
	dir, err := st.Workspaces.WorkspaceDir(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.WriteUserFile(ctx, sessionID, "notes/a.md", strings.NewReader("hello"), false); err != nil {
		t.Fatal(err)
	}
	var files int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_session_files WHERE session_id=?`, sessionID).Scan(&files); err != nil {
		t.Fatal(err)
	}
	if files != 1 {
		t.Fatalf("写入文件后应有一条会话文件索引，实际 %d", files)
	}

	if err := NewConversationService(st).DeleteConversation(ctx, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("删除会话后工作目录应消失：%v", err)
	}
	var sessionFiles, workspaces, sessions int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_session_files WHERE session_id=?`, sessionID).Scan(&sessionFiles); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_workspaces WHERE session_id=?`, sessionID).Scan(&workspaces); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_sessions WHERE id=?`, sessionID).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessionFiles != 0 || workspaces != 0 || sessions != 0 {
		t.Fatalf("会话相关索引应清空：files=%d workspaces=%d sessions=%d", sessionFiles, workspaces, sessions)
	}
}
