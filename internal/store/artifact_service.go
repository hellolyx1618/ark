package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/artifact"
	"google.golang.org/genai"

	"ark/internal/idutil"
)

// MaxArtifactSize 是单个生成物的软上限。
const MaxArtifactSize = 200 << 20

var (
	errNoWorkspaceRoot = errors.New("ark/store: 未配置 agent 工作区根目录")
	errNoArtifactRoot  = errors.New("ark/store: 未配置生成物版本目录")
)

type diskArtifactService struct {
	store *Store
}

// ArtifactMeta 是生成物索引与版本快照状态的组合视图。
type ArtifactMeta struct {
	FileName    string
	Version     int64
	StoragePath string
	Path        string // 该版本快照在磁盘上的绝对路径
	MimeType    string
	Size        int64
	CreateTime  time.Time
	Missing     bool
}

type artifactRow struct {
	ID             string
	SessionID      string
	AppName        string
	UserID         string
	FileName       string
	Version        int64
	StoragePath    string
	Kind           string
	MimeType       string
	Size           int64
	SHA256         string
	CustomMetadata string
	CreateTime     time.Time
}

const artifactColumns = `id, session_id, app_name, user_id, file_name, version,
  storage_path, kind, mime_type, size, sha256, custom_metadata, create_time`

// Save 把每个版本写成独立的不可变快照。用户可见的交付文件由文件工具负责，
// 这里只负责生成物版本存储，不再覆盖会话目录里的真实文件。
func (s *diskArtifactService) Save(ctx context.Context, req *artifact.SaveRequest) (*artifact.SaveResponse, error) {
	if req == nil {
		return nil, errors.New("ark/store: SaveRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	if err := validateArtifactFileName(req.FileName); err != nil {
		return nil, err
	}
	data, kind, mimeType, err := partPayload(req.Part)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxArtifactSize {
		return nil, fmt.Errorf("ark/store: 生成物超过 %d 字节上限", MaxArtifactSize)
	}
	id, err := idutil.NewUUIDv7()
	if err != nil {
		return nil, fmt.Errorf("ark/store: 生成生成物 ID：%w", err)
	}
	path, err := s.store.artifactSnapshotPath(id, true)
	if err != nil {
		return nil, err
	}
	tmpPath := filepath.Join(filepath.Dir(path), ".tmp-"+uuid.NewString())
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return nil, fmt.Errorf("ark/store: 写临时文件：%w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("ark/store: 写入生成物：%w", err)
	}

	sum := sha256.Sum256(data)
	custom, err := encodeCustomMetadata(req.CustomMetadata)
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	storagePath := artifactVersionStoragePath(id)
	version, err := s.store.saveArtifactRecord(ctx, req, id, storagePath, kind, mimeType, int64(len(data)), hex.EncodeToString(sum[:]), custom)
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	return &artifact.SaveResponse{Version: version}, nil
}

// Load 从真实文件读回生成物；文件被用户改名或删除时返回 fs.ErrNotExist。
func (s *diskArtifactService) Load(ctx context.Context, req *artifact.LoadRequest) (*artifact.LoadResponse, error) {
	if req == nil {
		return nil, errors.New("ark/store: LoadRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	row, err := s.store.artifactRow(ctx, req.AppName, req.UserID, req.SessionID, req.FileName, req.Version)
	if err != nil {
		return nil, err
	}
	path, err := s.store.artifactFilePath(row.StoragePath)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 生成物文件已丢失：%w", err)
	}
	part, err := row.part(data)
	if err != nil {
		return nil, err
	}
	return &artifact.LoadResponse{Part: part}, nil
}

// Delete 删除指定版本；Version 为 nil 时删除该文件的全部版本。
func (s *diskArtifactService) Delete(ctx context.Context, req *artifact.DeleteRequest) error {
	if req == nil {
		return errors.New("ark/store: DeleteRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return err
	}
	var rows []artifactRow
	if req.Version != nil {
		row, err := s.store.artifactRow(ctx, req.AppName, req.UserID, req.SessionID, req.FileName, req.Version)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rows = []artifactRow{row}
	} else {
		var err error
		rows, err = s.store.artifactRowsForFile(ctx, req.AppName, req.UserID, req.SessionID, req.FileName)
		if err != nil {
			return err
		}
	}
	for _, row := range rows {
		path, err := s.store.artifactFilePath(row.StoragePath)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("ark/store: 删除生成物文件：%w", err)
		}
		if _, err := s.store.db.ExecContext(ctx, `DELETE FROM agent_artifacts WHERE id=?`, row.ID); err != nil {
			return err
		}
	}
	return nil
}

// List 返回会话内全部生成物文件名。
func (s *diskArtifactService) List(ctx context.Context, req *artifact.ListRequest) (*artifact.ListResponse, error) {
	if req == nil {
		return nil, errors.New("ark/store: ListRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.store.db.QueryContext(ctx,
		`SELECT DISTINCT file_name FROM agent_artifacts WHERE app_name=? AND user_id=? AND session_id=? ORDER BY file_name`,
		req.AppName, req.UserID, req.SessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &artifact.ListResponse{FileNames: names}, nil
}

// Versions 返回某个生成物保留的全部版本。
func (s *diskArtifactService) Versions(ctx context.Context, req *artifact.VersionsRequest) (*artifact.VersionsResponse, error) {
	if req == nil {
		return nil, errors.New("ark/store: VersionsRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	rows, err := s.store.db.QueryContext(ctx,
		`SELECT version FROM agent_artifacts WHERE app_name=? AND user_id=? AND session_id=? AND file_name=? ORDER BY version`,
		req.AppName, req.UserID, req.SessionID, req.FileName,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make([]int64, 0)
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			return nil, err
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("ark/store: 生成物不存在：%s: %w", req.FileName, fs.ErrNotExist)
	}
	return &artifact.VersionsResponse{Versions: versions}, nil
}

// GetArtifactVersion 返回生成物元数据，不读真实文件字节。
func (s *diskArtifactService) GetArtifactVersion(ctx context.Context, req *artifact.GetArtifactVersionRequest) (*artifact.GetArtifactVersionResponse, error) {
	if req == nil {
		return nil, errors.New("ark/store: GetArtifactVersionRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	row, err := s.store.artifactRow(ctx, req.AppName, req.UserID, req.SessionID, req.FileName, req.Version)
	if err != nil {
		return nil, err
	}
	return &artifact.GetArtifactVersionResponse{ArtifactVersion: row.version()}, nil
}

func (s *Store) saveArtifactRecord(ctx context.Context, req *artifact.SaveRequest, id, storagePath, kind, mimeType string, size int64, sum, custom string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var version int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), -1) + 1 FROM agent_artifacts
		 WHERE app_name=? AND user_id=? AND session_id=? AND file_name=?`,
		req.AppName, req.UserID, req.SessionID, req.FileName,
	).Scan(&version); err != nil {
		return 0, err
	}
	created := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO agent_artifacts
		  (id, session_id, app_name, user_id, file_name, version, storage_path, kind,
		   mime_type, size, sha256, custom_metadata, create_time)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, req.SessionID, req.AppName, req.UserID, req.FileName, version, storagePath,
		kind, mimeType, size, sum, custom, created,
	); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return version, nil
}

func (s *Store) artifactRow(ctx context.Context, appName, userID, sessionID, fileName string, version *int64) (artifactRow, error) {
	query := `SELECT ` + artifactColumns + ` FROM agent_artifacts
		WHERE app_name=? AND user_id=? AND session_id=? AND file_name=?`
	args := []any{appName, userID, sessionID, fileName}
	if version != nil {
		query += ` AND version=?`
		args = append(args, *version)
	} else {
		query += ` ORDER BY version DESC LIMIT 1`
	}
	row := s.db.QueryRowContext(ctx, query, args...)
	result, err := scanArtifactRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return artifactRow{}, fmt.Errorf("ark/store: 生成物不存在：%s: %w", fileName, fs.ErrNotExist)
		}
		return artifactRow{}, err
	}
	return result, nil
}

func (s *Store) artifactRowsForFile(ctx context.Context, appName, userID, sessionID, fileName string) ([]artifactRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+artifactColumns+` FROM agent_artifacts
		WHERE app_name=? AND user_id=? AND session_id=? AND file_name=? ORDER BY version`,
		appName, userID, sessionID, fileName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]artifactRow, 0)
	for rows.Next() {
		row, err := scanArtifactRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ArtifactMeta 返回生成物版本元数据并 Stat 该版本快照；快照缺失时 Missing=true，不返回错误。
func (s *Store) ArtifactMeta(ctx context.Context, sessionID, fileName string, version int64) (ArtifactMeta, error) {
	meta := ArtifactMeta{FileName: fileName, Version: version, Missing: true}
	row, err := s.artifactRow(ctx, AgentAppName, AgentUserID, sessionID, fileName, &version)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return meta, nil
		}
		return meta, err
	}
	meta.Version = row.Version
	meta.StoragePath = row.StoragePath
	meta.MimeType = row.MimeType
	meta.Size = row.Size
	meta.CreateTime = row.CreateTime
	path, err := s.artifactFilePath(row.StoragePath)
	if err != nil {
		return meta, nil
	}
	meta.Path = path
	if _, err := os.Stat(path); err != nil {
		return meta, nil
	}
	meta.Missing = false
	return meta, nil
}

func (s *Store) ensureWorkspaceDir(ctx context.Context, sessionID string) (string, error) {
	return s.workspaceDir(ctx, sessionID, true)
}

func (s *Store) workspaceDir(ctx context.Context, sessionID string, create bool) (string, error) {
	root, err := s.requireWorkspaceRoot()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("ark/store: 创建工作区根目录：%w", err)
	}
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("ark/store: sessionID 不能为空")
	}

	var dirName string
	err = s.db.QueryRowContext(ctx, `SELECT dir_name FROM agent_workspaces WHERE session_id=?`, sessionID).Scan(&dirName)
	if err == nil {
		if err := validateDirName(dirName); err != nil {
			return "", err
		}
		path := filepath.Join(root, dirName)
		if create {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return "", fmt.Errorf("ark/store: 创建会话目录：%w", err)
			}
		}
		return path, nil
	}
	if !errors.Is(err, sql.ErrNoRows) || !create {
		return "", fmt.Errorf("ark/store: 查询会话目录：%w", err)
	}

	base := time.Now().Format("2006-01-02-15-04-05")
	for i := 1; ; i++ {
		candidate := base
		if i > 1 {
			candidate = fmt.Sprintf("%s-%d", base, i)
		}
		path := filepath.Join(root, candidate)
		err := os.Mkdir(path, 0o755)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("ark/store: 创建会话目录：%w", err)
		}
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO agent_workspaces(session_id, dir_name, created_at) VALUES (?, ?, ?)`,
			sessionID, candidate, time.Now().UTC(),
		)
		if err == nil {
			return path, nil
		}
		_ = os.Remove(path)
		if isUniqueConflict(err) {
			continue
		}
		return "", fmt.Errorf("ark/store: 保存会话目录映射：%w", err)
	}
}

func (s *Store) deleteSessionWorkspace(ctx context.Context, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	root, err := s.requireWorkspaceRoot()
	if err != nil {
		return err
	}
	paths, err := s.artifactStoragePaths(ctx, sessionID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var dirName string
	err = tx.QueryRowContext(ctx, `SELECT dir_name FROM agent_workspaces WHERE session_id=?`, sessionID).Scan(&dirName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	found := err == nil
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_artifacts WHERE session_id=?`, sessionID); err != nil {
		return err
	}
	if found {
		if _, err := tx.ExecContext(ctx, `DELETE FROM agent_workspaces WHERE session_id=?`, sessionID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if found {
		if err := validateDirName(dirName); err != nil {
			return err
		}
		if err := os.RemoveAll(filepath.Join(root, dirName)); err != nil {
			return fmt.Errorf("ark/store: 删除会话目录：%w", err)
		}
	}
	for _, storagePath := range paths {
		path, err := s.artifactFilePath(storagePath)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("ark/store: 删除生成物快照：%w", err)
		}
	}
	return nil
}

func (s *Store) artifactStoragePaths(ctx context.Context, sessionID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT storage_path FROM agent_artifacts WHERE session_id=?`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	paths := make([]string, 0)
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return paths, nil
}

// artifactSnapshotPath 返回某个生成物版本的内部快照路径。
func (s *Store) artifactSnapshotPath(id string, create bool) (string, error) {
	if s == nil || s.artifactRoot == "" {
		return "", errNoArtifactRoot
	}
	dir := filepath.Join(s.artifactRoot, "versions")
	if create {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("ark/store: 创建生成物版本目录：%w", err)
		}
	}
	return filepath.Join(dir, id), nil
}

func artifactVersionStoragePath(id string) string { return filepath.Join("versions", id) }

func (s *Store) artifactFilePath(storagePath string) (string, error) {
	if s == nil || s.artifactRoot == "" {
		return "", errNoArtifactRoot
	}
	path := storagePath
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.artifactRoot, path)
	}
	rootAbs, err := filepath.Abs(s.artifactRoot)
	if err != nil {
		return "", err
	}
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if !withinBase(rootAbs, pathAbs) {
		return "", fmt.Errorf("ark/store: 生成物路径越界：%s", storagePath)
	}
	return pathAbs, nil
}

func (s *Store) requireWorkspaceRoot() (string, error) {
	if s == nil || strings.TrimSpace(s.workspaceRoot) == "" {
		return "", errNoWorkspaceRoot
	}
	return s.workspaceRoot, nil
}

func withinBase(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validateArtifactFileName(name string) error {
	if strings.HasPrefix(name, "user:") {
		trimmed := strings.TrimPrefix(name, "user:")
		if trimmed == "" {
			return errors.New("ark/store: user: 生成物缺少文件名")
		}
		return validateDiskName(trimmed)
	}
	return validateDiskName(name)
}

func validateDiskName(name string) error {
	if strings.TrimSpace(name) == "" || name == "." || name == ".." {
		return fmt.Errorf("ark/store: 非法生成物文件名：%q", name)
	}
	if len(name) > 255 || strings.ContainsAny(name, "\x00/\\") {
		return fmt.Errorf("ark/store: 非法生成物文件名：%q", name)
	}
	for _, r := range name {
		if r < 0x20 {
			return fmt.Errorf("ark/store: 非法生成物文件名：%q", name)
		}
	}
	return nil
}

func validateDirName(name string) error {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return fmt.Errorf("ark/store: 非法会话目录名：%q", name)
	}
	return nil
}

func isUniqueConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "constraint")
}

func partPayload(part *genai.Part) ([]byte, string, string, error) {
	if part == nil {
		return nil, "", "", errors.New("ark/store: Part 不能为空")
	}
	if part.InlineData != nil {
		mime := part.InlineData.MIMEType
		if mime == "" {
			mime = "application/octet-stream"
		}
		return part.InlineData.Data, "blob", mime, nil
	}
	if part.Text != "" {
		return []byte(part.Text), "text", "text/plain", nil
	}
	return nil, "", "", errors.New("ark/store: Part 必须是文本或 InlineData")
}

func (r artifactRow) part(data []byte) (*genai.Part, error) {
	if r.Kind == "blob" {
		mime := r.MimeType
		if mime == "" {
			mime = "application/octet-stream"
		}
		return genai.NewPartFromBytes(data, mime), nil
	}
	if r.Kind == "text" {
		return &genai.Part{Text: string(data)}, nil
	}
	return nil, fmt.Errorf("ark/store: 未知生成物类型：%s", r.Kind)
}

func (r artifactRow) version() *artifact.ArtifactVersion {
	return &artifact.ArtifactVersion{
		Version:        r.Version,
		CanonicalURI:   canonicalURI(r),
		CustomMetadata: decodeCustomMetadata(r.CustomMetadata),
		CreateTime:     r.CreateTime,
		MimeType:       r.MimeType,
	}
}

func canonicalURI(r artifactRow) string {
	escape := url.PathEscape
	return fmt.Sprintf("ark://apps/%s/users/%s/sessions/%s/artifacts/%s/versions/%d",
		escape(r.AppName), escape(r.UserID), escape(r.SessionID), escape(r.FileName), r.Version)
}

func encodeCustomMetadata(metadata map[string]any) (string, error) {
	out := make(map[string]string, len(metadata))
	for key, value := range metadata {
		out[key] = fmt.Sprint(value)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("ark/store: 编码生成物元数据：%w", err)
	}
	return string(raw), nil
}

func decodeCustomMetadata(raw string) map[string]any {
	out := make(map[string]any)
	if raw == "" {
		return out
	}
	var values map[string]any
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return out
	}
	for key, value := range values {
		out[key] = fmt.Sprint(value)
	}
	return out
}

type sqlScanner interface {
	Scan(dest ...any) error
}

func scanArtifactRow(scanner sqlScanner) (artifactRow, error) {
	var row artifactRow
	err := scanner.Scan(
		&row.ID, &row.SessionID, &row.AppName, &row.UserID, &row.FileName, &row.Version,
		&row.StoragePath, &row.Kind, &row.MimeType, &row.Size, &row.SHA256,
		&row.CustomMetadata, &row.CreateTime,
	)
	return row, err
}

func sortedNames(values map[string]int64) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
