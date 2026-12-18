package service

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/adk/v2/artifact"
	"google.golang.org/genai"

	"ark/internal/model"
	"ark/internal/store"
)

type artifactTestServices struct {
	*FileService
	*ArtifactService
	*ConversationService
}

func newArtifactAppService(t *testing.T) (*artifactTestServices, *store.Store) {
	t.Helper()
	root := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(t.TempDir(), "ark.db"), root)
	if err != nil {
		t.Fatalf("打开测试库：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &artifactTestServices{
		FileService:         NewFileService(st),
		ArtifactService:     NewArtifactService(st),
		ConversationService: NewConversationService(st),
	}, st
}

func TestWriteUserFileSessionBoundaryAndOverwrite(t *testing.T) {
	svc, st := newArtifactAppService(t)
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
	svc, _ := newArtifactAppService(t)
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

func TestEnsureUserPathInHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := EnsureUserPathInHome(filepath.Join(home, "nested", "a.md")); err != nil {
		t.Fatalf("主目录内绝对路径应通过：%v", err)
	}
	if err := EnsureUserPathInHome("~/a.md"); err != nil {
		t.Fatalf("~/ 路径应通过：%v", err)
	}
	if err := EnsureUserPathInHome(t.TempDir() + "/a.md"); err == nil {
		t.Fatal("主目录外绝对路径应拒绝")
	}
}

func TestCopyUserFile(t *testing.T) {
	svc, st := newArtifactAppService(t)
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

func TestLoadArtifactAndSessionEvents(t *testing.T) {
	svc, st := newArtifactAppService(t)
	ctx := context.Background()
	_, err := NewArtifactService(st).Save(ctx, &artifact.SaveRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1",
		FileName: "report.md", Part: &genai.Part{Text: "report"},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := svc.LoadArtifact(ctx, "s1", "report.md", nil)
	if err != nil || string(data.Data) != "report" || data.MimeType != "text/plain" {
		t.Fatalf("读取生成物失败：%+v / %v", data, err)
	}

	sessionID := "session-1"
	if err := st.Sessions.EnsureConversation(ctx, sessionID, "会话"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Sessions.AppendMessage(ctx, sessionID, "assistant", "你好", ""); err != nil {
		t.Fatal(err)
	}
	events, err := svc.SessionEvents(ctx, sessionID)
	if err != nil || len(events) != 1 {
		t.Fatalf("SessionEvents 不正确：%d / %v", len(events), err)
	}

	if _, err := svc.WriteUserFile(ctx, sessionID, "a.txt", strings.NewReader("a"), false); err != nil {
		t.Fatal(err)
	}
	dir, _ := st.Workspaces.WorkspaceDir(sessionID)
	if err := svc.DeleteConversation(ctx, sessionID); err != nil {
		t.Fatalf("删除会话：%v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("删除会话后工作目录应消失：%v", err)
	}
}

func TestReadUserFileSessionBoundaryAndAnywhere(t *testing.T) {
	svc, st := newArtifactAppService(t)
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
