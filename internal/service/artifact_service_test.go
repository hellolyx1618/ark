package service_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/artifact"
	"google.golang.org/genai"

	"ark/internal/model"
	"ark/internal/service"
	"ark/internal/store"
)

func newArtifactStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	root := t.TempDir()
	st, err := store.InitWithWorkspaceRoot(filepath.Join(t.TempDir(), "ark.db"), root)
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

	_, err := service.NewArtifactService(st).Save(ctx, &artifact.SaveRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1",
		FileName: "a.md", Part: textPart("hello"),
	})
	if err != nil {
		t.Fatal(err)
	}

	var id string
	if err := st.DB().QueryRow(`SELECT id FROM agent_artifacts WHERE session_id='s1' AND file_name='a.md'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.Version() != 7 {
		t.Fatalf("生成物主键应为 UUIDv7：%q / %v", id, err)
	}

	rows, err := st.DB().Query(`PRAGMA table_info(agent_artifacts)`)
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

	indexRows, err := st.DB().Query(`PRAGMA index_list(agent_artifacts)`)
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
	err = st.DB().QueryRow(`
		SELECT group_concat(name, ',')
		FROM pragma_index_info(?) ORDER BY seqno
	`, uniqueIndex).Scan(&uniqueColumns)
	if err != nil || uniqueColumns != "session_id,file_name,version" {
		t.Fatalf("唯一约束应覆盖 session_id/file_name/version：%q / %v", uniqueColumns, err)
	}
	var legacyIndex int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_agent_artifacts_lookup'`).Scan(&legacyIndex); err != nil {
		t.Fatal(err)
	}
	if legacyIndex != 0 {
		t.Fatal("旧 idx_agent_artifacts_lookup 索引应删除")
	}
}

func TestArtifactSaveLoadListVersions(t *testing.T) {
	st, _ := newArtifactStore(t)
	svc := service.NewArtifactService(st)
	ctx := context.Background()

	req := &artifact.SaveRequest{
		AppName:        model.AgentAppName,
		UserID:         model.AgentUserID,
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
	meta0, err := st.Artifacts.ArtifactMeta(ctx, "s1", "a.md", 0)
	if err != nil || meta0.Missing || meta0.Path == "" {
		t.Fatalf("版本 0 快照应存在：%+v / %v", meta0, err)
	}
	if got, err := os.ReadFile(meta0.Path); err != nil || string(got) != "hello" {
		t.Fatalf("版本 0 快照内容不正确：%q / %v", got, err)
	}

	loaded, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "a.md",
	})
	if err != nil || loaded.Part == nil || loaded.Part.Text != "hello" {
		t.Fatalf("读回文本失败：%+v / %v", loaded, err)
	}

	metaResp, err := svc.GetArtifactVersion(ctx, &artifact.GetArtifactVersionRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "a.md",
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
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "a.md",
	})
	if err != nil || len(versions.Versions) != 1 || versions.Versions[0] != 0 {
		t.Fatalf("版本列表不正确：%+v / %v", versions, err)
	}
	list, err := svc.List(ctx, &artifact.ListRequest{AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1"})
	if err != nil || len(list.FileNames) != 1 || list.FileNames[0] != "a.md" {
		t.Fatalf("文件列表不正确：%+v / %v", list, err)
	}

	req.Part = textPart("world")
	resp, err = svc.Save(ctx, req)
	if err != nil || resp.Version != 1 {
		t.Fatalf("覆盖保存应递增版本：%+v / %v", resp, err)
	}
	meta1, err := st.Artifacts.ArtifactMeta(ctx, "s1", "a.md", 1)
	if err != nil || meta1.Missing || meta1.Path == "" || meta1.Path == meta0.Path {
		t.Fatalf("版本 1 应有独立快照：%+v / %v", meta1, err)
	}
	if got, err := os.ReadFile(meta0.Path); err != nil || string(got) != "hello" {
		t.Fatalf("新版本不应覆盖旧版本快照：%q / %v", got, err)
	}
	if got, err := os.ReadFile(meta1.Path); err != nil || string(got) != "world" {
		t.Fatalf("版本 1 快照内容不正确：%q / %v", got, err)
	}
	var count int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_artifacts WHERE session_id='s1' AND file_name='a.md'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("每个版本都应保留一行，得到 %d 行", count)
	}
	versions, err = svc.Versions(ctx, &artifact.VersionsRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "a.md",
	})
	if err != nil || len(versions.Versions) != 2 || versions.Versions[0] != 0 || versions.Versions[1] != 1 {
		t.Fatalf("覆盖后版本列表不正确：%+v / %v", versions, err)
	}
	v0 := int64(0)
	loaded, err = svc.Load(ctx, &artifact.LoadRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "a.md", Version: &v0,
	})
	if err != nil || loaded.Part == nil || loaded.Part.Text != "hello" {
		t.Fatalf("指定旧版本读取失败：%+v / %v", loaded, err)
	}

	if err := svc.Delete(ctx, &artifact.DeleteRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "a.md", Version: &v0,
	}); err != nil {
		t.Fatalf("删除旧版本：%v", err)
	}
	if _, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "a.md", Version: &v0,
	}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("删除后的版本应不可读，得到 %v", err)
	}
	versions, err = svc.Versions(ctx, &artifact.VersionsRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "a.md",
	})
	if err != nil || len(versions.Versions) != 1 || versions.Versions[0] != 1 {
		t.Fatalf("删除旧版本后列表不正确：%+v / %v", versions, err)
	}
}

func TestArtifactBlobRoundTrip(t *testing.T) {
	st, _ := newArtifactStore(t)
	svc := service.NewArtifactService(st)
	ctx := context.Background()
	data := []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}
	_, err := svc.Save(ctx, &artifact.SaveRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1",
		FileName: "pic.png", Part: genai.NewPartFromBytes(data, "image/png"),
	})
	if err != nil {
		t.Fatalf("保存 blob：%v", err)
	}
	loaded, err := svc.Load(ctx, &artifact.LoadRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "pic.png",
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
	svc := service.NewArtifactService(st)
	ctx := context.Background()
	base := &artifact.SaveRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1",
		FileName: "note.md", Part: textPart("note"),
	}
	if _, err := svc.Save(ctx, base); err != nil {
		t.Fatal(err)
	}
	meta0, err := st.Artifacts.ArtifactMeta(ctx, "s1", "note.md", 0)
	if err != nil || meta0.Missing || meta0.Path == "" {
		t.Fatalf("快照应存在：%+v / %v", meta0, err)
	}
	if err := os.Rename(meta0.Path, meta0.Path+".bak"); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Load(ctx, &artifact.LoadRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "note.md",
	})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("文件丢失应返回 fs.ErrNotExist，得到 %v", err)
	}
	meta, err := st.Artifacts.ArtifactMeta(ctx, "s1", "note.md", 0)
	if err != nil || !meta.Missing || meta.FileName != "note.md" {
		t.Fatalf("元数据缺失状态不正确：%+v / %v", meta, err)
	}

	if err := svc.Delete(ctx, &artifact.DeleteRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "note.md",
	}); err != nil {
		t.Fatalf("删除丢失文件应成功：%v", err)
	}
	list, err := svc.List(ctx, &artifact.ListRequest{AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1"})
	if err != nil || len(list.FileNames) != 0 {
		t.Fatalf("删除后索引应为空：%+v / %v", list, err)
	}
}

func TestArtifactRejectsUnsafeNames(t *testing.T) {
	st, _ := newArtifactStore(t)
	svc := service.NewArtifactService(st)
	ctx := context.Background()
	for _, name := range []string{"../escape.md", "nested/a.md", "user:", ".."} {
		if _, err := svc.Save(ctx, &artifact.SaveRequest{
			AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1",
			FileName: name, Part: textPart("x"),
		}); err == nil {
			t.Fatalf("非法文件名 %q 应被拒绝", name)
		}
	}
}

func TestDeleteSessionWorkspaceRemovesDirectoryAndIndex(t *testing.T) {
	st, root := newArtifactStore(t)
	ctx := context.Background()
	svc := service.NewArtifactService(st)
	if _, err := svc.Save(ctx, &artifact.SaveRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1",
		FileName: "a.md", Part: textPart("a"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Save(ctx, &artifact.SaveRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1",
		FileName: "user:shared.txt", Part: textPart("shared"),
	}); err != nil {
		t.Fatal(err)
	}
	metaA, err := st.Artifacts.ArtifactMeta(ctx, "s1", "a.md", 0)
	if err != nil || metaA.Missing || metaA.Path == "" {
		t.Fatalf("a.md 快照应存在：%+v / %v", metaA, err)
	}
	metaShared, err := st.Artifacts.ArtifactMeta(ctx, "s1", "user:shared.txt", 0)
	if err != nil || metaShared.Missing || metaShared.Path == "" {
		t.Fatalf("user 生成物快照应存在：%+v / %v", metaShared, err)
	}
	dir, _ := st.Workspaces.WorkspaceDir("s1")
	sharedDir := filepath.Join(root, "user")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(sharedDir, "shared.txt")
	if err := os.WriteFile(shared, []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := st.Workspaces.DeleteSessionWorkspace(ctx, "s1"); err != nil {
		t.Fatalf("删除会话工作区：%v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("会话目录应被删除：%v", err)
	}
	var artifacts, workspaces int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_artifacts WHERE session_id='s1'`).Scan(&artifacts); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_workspaces WHERE session_id='s1'`).Scan(&workspaces); err != nil {
		t.Fatal(err)
	}
	if artifacts != 0 || workspaces != 0 {
		t.Fatalf("索引应清空：artifacts=%d workspaces=%d", artifacts, workspaces)
	}
	for _, path := range []string{metaA.Path, metaShared.Path} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("生成物快照应删除：%s / %v", path, err)
		}
	}
	if _, err := os.Stat(shared); err != nil {
		t.Fatalf("user 共享目录不应随会话删除：%v", err)
	}
}

func TestArtifactSchemaMigrationKeepsLatestFile(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "ark.db")
	legacy, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`CREATE TABLE agent_artifacts (
		id TEXT PRIMARY KEY,
		session_id TEXT NOT NULL,
		app_name TEXT NOT NULL,
		user_id TEXT NOT NULL,
		file_name TEXT NOT NULL,
		version INTEGER NOT NULL,
		storage_path TEXT NOT NULL,
		kind TEXT NOT NULL,
		mime_type TEXT NOT NULL,
		size INTEGER NOT NULL,
		sha256 TEXT NOT NULL DEFAULT '',
		custom_metadata TEXT NOT NULL DEFAULT '{}',
		create_time TIMESTAMP NOT NULL,
		UNIQUE (session_id, file_name)
	)`); err != nil {
		t.Fatal(err)
	}
	dirName := "2026-01-01-00-00-00"
	dir := filepath.Join(root, dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.md"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	storagePath := filepath.Join(dirName, "note.md")
	if _, err := legacy.Exec(`INSERT INTO agent_artifacts
		(id, session_id, app_name, user_id, file_name, version, storage_path, kind, mime_type, size, sha256, custom_metadata, create_time)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"old-id", "s1", model.AgentAppName, model.AgentUserID, "note.md", 0, storagePath,
		"text", "text/plain", 3, "", "{}", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := store.InitWithWorkspaceRoot(dbPath, root)
	if err != nil {
		t.Fatalf("打开并迁移旧库：%v", err)
	}
	defer st.Close()

	artifactRoot := filepath.Join(filepath.Dir(dbPath), "artifacts")
	snapshot := filepath.Join(artifactRoot, "versions", "old-id")
	if got, err := os.ReadFile(snapshot); err != nil || string(got) != "old" {
		t.Fatalf("旧真实文件应复制成版本快照：%q / %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "note.md")); err != nil {
		t.Fatalf("旧真实文件应保持不变：%v", err)
	}
	loaded, err := service.NewArtifactService(st).Load(context.Background(), &artifact.LoadRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "note.md",
	})
	if err != nil || loaded.Part == nil || loaded.Part.Text != "old" {
		t.Fatalf("迁移后应能读回旧版本：%+v / %v", loaded, err)
	}
	if _, err := service.NewArtifactService(st).Save(context.Background(), &artifact.SaveRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1",
		FileName: "note.md", Part: textPart("new"),
	}); err != nil {
		t.Fatalf("迁移后继续保存新版本：%v", err)
	}
	versions, err := service.NewArtifactService(st).Versions(context.Background(), &artifact.VersionsRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: "s1", FileName: "note.md",
	})
	if err != nil || len(versions.Versions) != 2 || versions.Versions[0] != 0 || versions.Versions[1] != 1 {
		t.Fatalf("迁移后应形成版本历史：%+v / %v", versions, err)
	}
}
