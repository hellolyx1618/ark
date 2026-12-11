package app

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

	"ark/internal/store"
)

func newArtifactAppService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	root := t.TempDir()
	st, err := store.OpenWithWorkspaceRoot(filepath.Join(t.TempDir(), "ark.db"), root)
	if err != nil {
		t.Fatalf("打开测试库：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return NewService(st, nil), st
}

func TestWriteUserFileSessionBoundaryAndOverwrite(t *testing.T) {
	svc, st := newArtifactAppService(t)
	ctx := context.Background()
	dir, err := st.WorkspaceDir("s1")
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
	dir, _ := st.WorkspaceDir("s1")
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
	_, err := st.ArtifactService().Save(ctx, &artifact.SaveRequest{
		AppName: store.AgentAppName, UserID: store.AgentUserID, SessionID: "s1",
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
	if err := st.EnsureConversation(ctx, sessionID, "会话"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendMessage(ctx, sessionID, "assistant", "你好", ""); err != nil {
		t.Fatal(err)
	}
	events, err := svc.SessionEvents(ctx, sessionID)
	if err != nil || len(events) != 1 {
		t.Fatalf("SessionEvents 不正确：%d / %v", len(events), err)
	}

	if _, err := svc.WriteUserFile(ctx, sessionID, "a.txt", strings.NewReader("a"), false); err != nil {
		t.Fatal(err)
	}
	dir, _ := st.WorkspaceDir(sessionID)
	if err := svc.DeleteConversation(ctx, sessionID); err != nil {
		t.Fatalf("删除会话：%v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("删除会话后工作目录应消失：%v", err)
	}
}
