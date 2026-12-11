package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/artifact"
	"google.golang.org/genai"
)

func newArtifactStore(t *testing.T) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	st, err := OpenWithWorkspaceRoot(filepath.Join(t.TempDir(), "ark.db"), root)
	if err != nil {
		t.Fatalf("打开测试库：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, root
}

func textPart(s string) *genai.Part { return &genai.Part{Text: s} }

func TestAgentArtifactsSchema(t *testing.T) {
	st, _ := newArtifactStore(t)
	ctx := context.Background()

	_, err := st.ArtifactService().Save(ctx, &artifact.SaveRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1",
		FileName: "a.md", Part: textPart("hello"),
	})
	if err != nil {
		t.Fatal(err)
	}

	var id string
	if err := st.db.QueryRow(`SELECT id FROM agent_artifacts WHERE session_id='s1' AND file_name='a.md'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.Version() != 7 {
		t.Fatalf("生成物主键应为 UUIDv7：%q / %v", id, err)
	}

	rows, err := st.db.Query(`PRAGMA table_info(agent_artifacts)`)
	if err != nil {
		t.Fatal(err)
	}
	var columns []string
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		columns = append(columns, name)
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
	}
	rows.Close()
	want := []string{
		"id", "session_id", "app_name", "user_id", "file_name", "version",
		"storage_path", "kind", "mime_type", "size", "sha256", "custom_metadata", "create_time",
	}
	if len(columns) != len(want) {
		t.Fatalf("生成物表字段数不正确：%v", columns)
	}
	for i := range want {
		if columns[i] != want[i] {
			t.Fatalf("生成物表字段顺序不正确：%v", columns)
		}
	}

	indexRows, err := st.db.Query(`PRAGMA index_list(agent_artifacts)`)
	if err != nil {
		t.Fatal(err)
	}
	var uniqueIndex string
	for indexRows.Next() {
		var seq int
		var name, origin string
		var unique, partial int
		if err := indexRows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			indexRows.Close()
			t.Fatal(err)
		}
		if origin == "u" {
			uniqueIndex = name
		}
	}
	indexRows.Close()

	var uniqueColumns string
	err = st.db.QueryRow(`
		SELECT group_concat(name, ',')
		FROM pragma_index_info(?) ORDER BY seqno
	`, uniqueIndex).Scan(&uniqueColumns)
	if err != nil || uniqueColumns != "session_id,file_name" {
		t.Fatalf("唯一约束应只覆盖 session_id/file_name：%q / %v", uniqueColumns, err)
	}
	var legacyIndex int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_agent_artifacts_lookup'`).Scan(&legacyIndex); err != nil {
		t.Fatal(err)
	}
	if legacyIndex != 0 {
		t.Fatal("旧 idx_agent_artifacts_lookup 索引应删除")
	}
}

func TestArtifactSaveLoadListVersions(t *testing.T) {
	st, root := newArtifactStore(t)
	svc := st.ArtifactService()
	ctx := context.Background()

	req := &artifact.SaveRequest{
		AppName:        AgentAppName,
		UserID:         AgentUserID,
		SessionID:      "s1",
		FileName:       "a.md",
		Part:           textPart("hello"),
		CustomMetadata: map[string]any{"author": "ark"},
	}
	resp, err := svc.Save(ctx, req)
	if err != nil {
		t.Fatalf("首次保存：%v", err)
	}
	if resp.Version != 0 {
		t.Fatalf("首版应为 0，得到 %d", resp.Version)
	}
	dir, err := st.WorkspaceDir("s1")
	if err != nil {
		t.Fatalf("工作区目录：%v", err)
	}
	if !strings.HasPrefix(dir, filepath.Join(root, "20")) {
		t.Fatalf("会话目录应在 MyArk 根下：%s", dir)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "a.md")); err != nil || string(got) != "hello" {
		t.Fatalf("真实文件内容不正确：%q / %v", got, err)
	}

	loaded, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1", FileName: "a.md",
	})
	if err != nil || loaded.Part == nil || loaded.Part.Text != "hello" {
		t.Fatalf("读回文本失败：%+v / %v", loaded, err)
	}

	metaResp, err := svc.GetArtifactVersion(ctx, &artifact.GetArtifactVersionRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1", FileName: "a.md",
	})
	if err != nil {
		t.Fatalf("读取元数据：%v", err)
	}
	if metaResp.ArtifactVersion.MimeType != "text/plain" || metaResp.ArtifactVersion.CustomMetadata["author"] != "ark" {
		t.Fatalf("元数据不正确：%+v", metaResp.ArtifactVersion)
	}
	if !strings.HasPrefix(metaResp.ArtifactVersion.CanonicalURI, "ark://apps/ark/users/local/sessions/s1/artifacts/a.md/versions/") {
		t.Fatalf("CanonicalURI 不正确：%s", metaResp.ArtifactVersion.CanonicalURI)
	}

	versions, err := svc.Versions(ctx, &artifact.VersionsRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1", FileName: "a.md",
	})
	if err != nil || len(versions.Versions) != 1 || versions.Versions[0] != 0 {
		t.Fatalf("版本列表不正确：%+v / %v", versions, err)
	}
	list, err := svc.List(ctx, &artifact.ListRequest{AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1"})
	if err != nil || len(list.FileNames) != 1 || list.FileNames[0] != "a.md" {
		t.Fatalf("文件列表不正确：%+v / %v", list, err)
	}

	req.Part = textPart("world")
	resp, err = svc.Save(ctx, req)
	if err != nil || resp.Version != 1 {
		t.Fatalf("覆盖保存应递增版本：%+v / %v", resp, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.md")); string(got) != "world" {
		t.Fatalf("覆盖后内容不正确：%q", got)
	}
	var count int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM agent_artifacts WHERE session_id='s1' AND file_name='a.md'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("每个文件只保留最新版本，得到 %d 行", count)
	}
	versions, err = svc.Versions(ctx, &artifact.VersionsRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1", FileName: "a.md",
	})
	if err != nil || len(versions.Versions) != 1 || versions.Versions[0] != 1 {
		t.Fatalf("覆盖后版本列表不正确：%+v / %v", versions, err)
	}
}

func TestArtifactBlobRoundTrip(t *testing.T) {
	st, _ := newArtifactStore(t)
	svc := st.ArtifactService()
	ctx := context.Background()
	data := []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}
	_, err := svc.Save(ctx, &artifact.SaveRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1",
		FileName: "pic.png", Part: genai.NewPartFromBytes(data, "image/png"),
	})
	if err != nil {
		t.Fatalf("保存 blob：%v", err)
	}
	loaded, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1", FileName: "pic.png",
	})
	if err != nil || loaded.Part.InlineData == nil {
		t.Fatalf("读回 blob 失败：%+v / %v", loaded, err)
	}
	if string(loaded.Part.InlineData.Data) != string(data) || loaded.Part.InlineData.MIMEType != "image/png" {
		t.Fatalf("blob 内容不正确：%+v", loaded.Part.InlineData)
	}
}

func TestArtifactMissingFileAndDelete(t *testing.T) {
	st, _ := newArtifactStore(t)
	svc := st.ArtifactService()
	ctx := context.Background()
	base := &artifact.SaveRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1",
		FileName: "note.md", Part: textPart("note"),
	}
	if _, err := svc.Save(ctx, base); err != nil {
		t.Fatal(err)
	}
	dir, _ := st.WorkspaceDir("s1")
	path := filepath.Join(dir, "note.md")
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1", FileName: "note.md",
	})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("文件丢失应返回 fs.ErrNotExist，得到 %v", err)
	}
	meta, err := st.ArtifactMeta(ctx, "s1", "note.md", 0)
	if err != nil || !meta.Missing || meta.FileName != "note.md" {
		t.Fatalf("元数据缺失状态不正确：%+v / %v", meta, err)
	}

	if err := svc.Delete(ctx, &artifact.DeleteRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1", FileName: "note.md",
	}); err != nil {
		t.Fatalf("删除丢失文件应成功：%v", err)
	}
	list, err := svc.List(ctx, &artifact.ListRequest{AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1"})
	if err != nil || len(list.FileNames) != 0 {
		t.Fatalf("删除后索引应为空：%+v / %v", list, err)
	}
}

func TestArtifactRejectsUnsafeNamesAndSymlink(t *testing.T) {
	st, _ := newArtifactStore(t)
	svc := st.ArtifactService()
	ctx := context.Background()
	for _, name := range []string{"../escape.md", "nested/a.md", "user:", ".."} {
		if _, err := svc.Save(ctx, &artifact.SaveRequest{
			AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1",
			FileName: name, Part: textPart("x"),
		}); err == nil {
			t.Fatalf("非法文件名 %q 应被拒绝", name)
		}
	}

	dir, _ := st.WorkspaceDir("s1")
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Save(ctx, &artifact.SaveRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1",
		FileName: "link.md", Part: textPart("overwrite"),
	}); err == nil {
		t.Fatal("符号链接目标应被拒绝")
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "secret" {
		t.Fatalf("外部文件被改动：%q / %v", got, err)
	}
}

func TestDeleteSessionWorkspaceRemovesDirectoryAndIndex(t *testing.T) {
	st, root := newArtifactStore(t)
	ctx := context.Background()
	svc := st.ArtifactService()
	if _, err := svc.Save(ctx, &artifact.SaveRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1",
		FileName: "a.md", Part: textPart("a"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Save(ctx, &artifact.SaveRequest{
		AppName: AgentAppName, UserID: AgentUserID, SessionID: "s1",
		FileName: "user:shared.txt", Part: textPart("shared"),
	}); err != nil {
		t.Fatal(err)
	}
	dir, _ := st.WorkspaceDir("s1")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("会话目录应存在：%v", err)
	}

	if err := st.DeleteSessionWorkspace(ctx, "s1"); err != nil {
		t.Fatalf("删除会话工作区：%v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("会话目录应被删除：%v", err)
	}
	var artifacts, workspaces int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM agent_artifacts WHERE session_id='s1'`).Scan(&artifacts); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM agent_workspaces WHERE session_id='s1'`).Scan(&workspaces); err != nil {
		t.Fatal(err)
	}
	if artifacts != 0 || workspaces != 0 {
		t.Fatalf("索引应清空：artifacts=%d workspaces=%d", artifacts, workspaces)
	}
	shared := filepath.Join(root, "user", "shared.txt")
	if _, err := os.Stat(shared); err != nil {
		t.Fatalf("user 共享目录不应随会话删除：%v", err)
	}
}
