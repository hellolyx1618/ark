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

var errNoWorkspaceRoot = errors.New("ark/store: 未配置 agent 工作区根目录")

type diskArtifactService struct {
	store *Store
}

// ArtifactMeta 是生成物索引与磁盘状态的组合视图。
type ArtifactMeta struct {
	FileName    string
	Version     int64
	StoragePath string
	Path        string // 生成物真实文件在磁盘上的绝对路径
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

// Save 把 Part 写入当前会话目录里的真实文件，并只保留最新版本索引。
func (s *diskArtifactService) Save(ctx context.Context, req *artifact.SaveRequest) (*artifact.SaveResponse, error) {
	if req == nil {
		return nil, errors.New("ark/store: SaveRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	data, kind, mimeType, err := partPayload(req.Part)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxArtifactSize {
		return nil, fmt.Errorf("ark/store: 生成物超过 %d 字节上限", MaxArtifactSize)
	}

	path, err := s.store.resolveArtifactPath(ctx, req.SessionID, req.FileName, true)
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
		return nil, err
	}
	storagePath, err := filepath.Rel(s.store.workspaceRoot, path)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 计算生成物相对路径：%w", err)
	}
	version, err := s.store.saveArtifactRecord(ctx, req, storagePath, kind, mimeType, int64(len(data)), hex.EncodeToString(sum[:]), custom)
	if err != nil {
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
	path, err := s.store.resolveArtifactPath(ctx, req.SessionID, req.FileName, false)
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

// Delete 删除生成物真实文件与索引行；文件不存在也算成功。
func (s *diskArtifactService) Delete(ctx context.Context, req *artifact.DeleteRequest) error {
	if req == nil {
		return errors.New("ark/store: DeleteRequest 不能为空")
	}
	if err := req.Validate(); err != nil {
		return err
	}
	row, err := s.store.artifactRow(ctx, req.AppName, req.UserID, req.SessionID, req.FileName, req.Version)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	path, err := s.store.resolveArtifactPath(ctx, req.SessionID, req.FileName, false)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("ark/store: 删除生成物文件：%w", err)
	}
	_, err = s.store.db.ExecContext(ctx,
		`DELETE FROM agent_artifacts WHERE app_name=? AND user_id=? AND session_id=? AND file_name=? AND version=?`,
		row.AppName, row.UserID, row.SessionID, row.FileName, row.Version,
	)
	return err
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

// Versions 返回某个生成物保留的版本；本方案每个文件名只保留最新版本。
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

func (s *Store) saveArtifactRecord(ctx context.Context, req *artifact.SaveRequest, storagePath, kind, mimeType string, size int64, sum, custom string) (int64, error) {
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
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM agent_artifacts WHERE app_name=? AND user_id=? AND session_id=? AND file_name=?`,
		req.AppName, req.UserID, req.SessionID, req.FileName,
	); err != nil {
		return 0, err
	}
	created := time.Now().UTC()
	id, err := idutil.NewUUIDv7()
	if err != nil {
		return 0, err
	}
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

// ArtifactMeta 返回生成物元数据并 Stat 真实文件；文件缺失时 Missing=true，不返回错误。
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
	path, err := s.resolveArtifactPath(ctx, sessionID, fileName, false)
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
	if !found {
		return nil
	}
	if err := validateDirName(dirName); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(root, dirName)); err != nil {
		return fmt.Errorf("ark/store: 删除会话目录：%w", err)
	}
	return nil
}

func (s *Store) resolveArtifactPath(ctx context.Context, sessionID, fileName string, create bool) (string, error) {
	if err := validateArtifactFileName(fileName); err != nil {
		return "", err
	}
	root, err := s.requireWorkspaceRoot()
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(fileName, "user:") {
		dir := filepath.Join(root, "user")
		if create {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return "", fmt.Errorf("ark/store: 创建 user 工作区：%w", err)
			}
		}
		return securePath(dir, strings.TrimPrefix(fileName, "user:"))
	}
	dir, err := s.workspaceDir(ctx, sessionID, create)
	if err != nil {
		return "", err
	}
	return securePath(dir, fileName)
}

func (s *Store) requireWorkspaceRoot() (string, error) {
	if s == nil || strings.TrimSpace(s.workspaceRoot) == "" {
		return "", errNoWorkspaceRoot
	}
	return s.workspaceRoot, nil
}

func securePath(base, name string) (string, error) {
	if err := validateDiskName(name); err != nil {
		return "", err
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	target := filepath.Join(baseAbs, name)
	if !withinBase(baseAbs, target) {
		return "", fmt.Errorf("ark/store: 生成物路径越界：%s", name)
	}
	resolvedBase, err := filepath.EvalSymlinks(baseAbs)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		resolvedBase = baseAbs
	}
	parent := filepath.Dir(target)
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		resolvedParent = parent
	}
	if !withinBase(resolvedBase, resolvedParent) {
		return "", fmt.Errorf("ark/store: 生成物路径经符号链接越界：%s", name)
	}
	target = filepath.Join(resolvedParent, filepath.Base(target))
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("ark/store: 生成物是符号链接：%s", name)
	}
	return target, nil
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
