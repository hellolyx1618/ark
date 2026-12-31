package service

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"google.golang.org/adk/v2/artifact"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/store"
)

func newArtifactTestService(t *testing.T) (*store.Store, *ArtifactService) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(dir, "ark.db"), filepath.Join(dir, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, NewArtifactService(st)
}

func saveTextArtifact(t *testing.T, svc *ArtifactService, sessionID, name, text string) int64 {
	t.Helper()
	resp, err := svc.Save(context.Background(), &artifact.SaveRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
		FileName: name, Part: genai.NewPartFromText(text),
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp.Version
}

func TestArtifactServiceVersionsAndMetadata(t *testing.T) {
	st, svc := newArtifactTestService(t)
	ctx := context.Background()
	const sessionID = "s-artifacts"

	if got := saveTextArtifact(t, svc, sessionID, "notes.txt", "first"); got != 1 {
		t.Fatalf("首版 version = %d，期望 1", got)
	}
	// 第二版带自定义 metadata。
	resp, err := svc.Save(ctx, &artifact.SaveRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
		FileName: "notes.txt", Part: genai.NewPartFromText("second"),
		CustomMetadata: map[string]any{"source": "read_file", "line": 7},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Version != 2 {
		t.Fatalf("第二版 version = %d，期望 2", resp.Version)
	}

	list, err := svc.List(ctx, &artifact.ListRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
	})
	if err != nil || len(list.FileNames) != 1 || list.FileNames[0] != "notes.txt" {
		t.Fatalf("List = %+v / %v", list, err)
	}
	versions, err := svc.Versions(ctx, &artifact.VersionsRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID, FileName: "notes.txt",
	})
	if err != nil || len(versions.Versions) != 2 || versions.Versions[0] != 1 || versions.Versions[1] != 2 {
		t.Fatalf("Versions = %+v / %v", versions, err)
	}

	latest, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID, FileName: "notes.txt",
	})
	if err != nil || latest.Part == nil || latest.Part.Text != "second" {
		t.Fatalf("Load latest = %+v / %v", latest, err)
	}
	v1 := int64(1)
	old, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
		FileName: "notes.txt", Version: &v1,
	})
	if err != nil || old.Part.Text != "first" {
		t.Fatalf("Load version 1 = %+v / %v", old, err)
	}

	meta, err := svc.GetArtifactVersion(ctx, &artifact.GetArtifactVersionRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID, FileName: "notes.txt",
	})
	if err != nil || meta.ArtifactVersion == nil {
		t.Fatalf("GetArtifactVersion = %+v / %v", meta, err)
	}
	av := meta.ArtifactVersion
	if av.Version != 2 || av.MimeType != "text/plain" || av.CreateTime.IsZero() ||
		av.CustomMetadata["source"] != "read_file" || av.CustomMetadata["line"] != "7" {
		t.Fatalf("ArtifactVersion = %+v", av)
	}

	var rows int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agents_artifacts WHERE session_id=?`, sessionID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("agents_artifacts 行数 = %d，期望 2", rows)
	}
}

func TestArtifactServiceImageAndDelete(t *testing.T) {
	_, svc := newArtifactTestService(t)
	ctx := context.Background()
	const sessionID = "s-images"

	if _, err := svc.Save(ctx, &artifact.SaveRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
		FileName: "shot.png", Part: genai.NewPartFromBytes([]byte("PIXELS"), "image/png"),
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID, FileName: "shot.png",
	})
	if err != nil || loaded.Part == nil || loaded.Part.InlineData == nil ||
		string(loaded.Part.InlineData.Data) != "PIXELS" || loaded.Part.InlineData.MIMEType != "image/png" {
		t.Fatalf("图片 artifact Load = %+v / %v", loaded, err)
	}

	saveTextArtifact(t, svc, sessionID, "a.txt", "a0")
	saveTextArtifact(t, svc, sessionID, "a.txt", "a1")
	v1 := int64(1)
	if err := svc.Delete(ctx, &artifact.DeleteRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
		FileName: "a.txt", Version: &v1,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
		FileName: "a.txt", Version: &v1,
	}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("删除后 Load version 1 应返回 fs.ErrNotExist，实际 %v", err)
	}
	versions, err := svc.Versions(ctx, &artifact.VersionsRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID, FileName: "a.txt",
	})
	if err != nil || len(versions.Versions) != 1 || versions.Versions[0] != 2 {
		t.Fatalf("删除一个版本后的 Versions = %+v / %v", versions, err)
	}
	if err := svc.Delete(ctx, &artifact.DeleteRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID, FileName: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
	names, err := svc.List(ctx, &artifact.ListRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: sessionID,
	})
	if err != nil || len(names.FileNames) != 1 || names.FileNames[0] != "shot.png" {
		t.Fatalf("删除 a.txt 后 List = %+v / %v", names, err)
	}
}

func TestDeleteConversationRemovesArtifacts(t *testing.T) {
	st, svc := newArtifactTestService(t)
	ctx := context.Background()
	created, err := NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := created.Session.ID()
	saveTextArtifact(t, svc, sessionID, "notes.txt", "hello")

	if err := NewConversationService(st).DeleteConversation(ctx, sessionID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agents_artifacts WHERE session_id=?`, sessionID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("删除会话后 agents_artifacts 应清空，剩余 %d 行", count)
	}
}
