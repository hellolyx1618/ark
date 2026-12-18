package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ark/internal/model"
)

var (
	errNoWorkspaceRoot = errors.New("ark/store: 未配置 agent 工作区根目录")
	errNoArtifactRoot  = errors.New("ark/store: 未配置生成物版本目录")
)

const artifactColumns = `id, session_id, app_name, user_id, file_name, version,
  storage_path, kind, mime_type, size, sha256, custom_metadata, create_time`

// ArtifactStore 负责生成物索引表与版本快照路径的数据访问。
type ArtifactStore struct {
	db           *sql.DB
	artifactRoot string
}

// WorkspaceStore 负责会话工作目录映射与删除。
type WorkspaceStore struct {
	db            *sql.DB
	workspaceRoot string
	artifacts     *ArtifactStore
}

// SaveArtifactRecord 写入一条生成物索引记录，分配下一个版本号并返回。
func (s *ArtifactStore) SaveArtifactRecord(ctx context.Context, record model.ArtifactRecord) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var version int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), -1) + 1 FROM agent_artifacts
		 WHERE app_name=? AND user_id=? AND session_id=? AND file_name=?`,
		record.AppName, record.UserID, record.SessionID, record.FileName,
	).Scan(&version); err != nil {
		return 0, err
	}
	created := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO agent_artifacts
		  (id, session_id, app_name, user_id, file_name, version, storage_path, kind,
		   mime_type, size, sha256, custom_metadata, create_time)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.ID, record.SessionID, record.AppName, record.UserID, record.FileName, version,
		record.StoragePath, record.Kind, record.MimeType, record.Size, record.SHA256,
		record.CustomMetadata, created,
	); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return version, nil
}

// ArtifactRow 返回某个生成物的指定版本；version 为 nil 时取最新版本。
func (s *ArtifactStore) ArtifactRow(ctx context.Context, appName, userID, sessionID, fileName string, version *int64) (model.ArtifactRecord, error) {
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
			return model.ArtifactRecord{}, fmt.Errorf("ark/store: 生成物不存在：%s: %w", fileName, fs.ErrNotExist)
		}
		return model.ArtifactRecord{}, err
	}
	return result, nil
}

// ArtifactRowsForFile 返回某个生成物的全部版本记录，按版本升序。
func (s *ArtifactStore) ArtifactRowsForFile(ctx context.Context, appName, userID, sessionID, fileName string) ([]model.ArtifactRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+artifactColumns+` FROM agent_artifacts
		WHERE app_name=? AND user_id=? AND session_id=? AND file_name=? ORDER BY version`,
		appName, userID, sessionID, fileName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.ArtifactRecord, 0)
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

// DeleteArtifactRecord 删除一条生成物索引记录。
func (s *ArtifactStore) DeleteArtifactRecord(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM agent_artifacts WHERE id=?`, id)
	return err
}

// ArtifactFileNames 返回会话内全部生成物文件名，按名称升序。
func (s *ArtifactStore) ArtifactFileNames(ctx context.Context, appName, userID, sessionID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT file_name FROM agent_artifacts WHERE app_name=? AND user_id=? AND session_id=? ORDER BY file_name`,
		appName, userID, sessionID,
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
	return names, rows.Err()
}

// ArtifactVersions 返回某个生成物保留的全部版本号，按版本升序。
func (s *ArtifactStore) ArtifactVersions(ctx context.Context, appName, userID, sessionID, fileName string) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT version FROM agent_artifacts WHERE app_name=? AND user_id=? AND session_id=? AND file_name=? ORDER BY version`,
		appName, userID, sessionID, fileName,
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
	return versions, rows.Err()
}

// ArtifactMeta 返回生成物版本元数据并 Stat 该版本快照；快照缺失时 Missing=true，不返回错误。
func (s *ArtifactStore) ArtifactMeta(ctx context.Context, sessionID, fileName string, version int64) (model.ArtifactMeta, error) {
	meta := model.ArtifactMeta{FileName: fileName, Version: version, Missing: true}
	row, err := s.ArtifactRow(ctx, model.AgentAppName, model.AgentUserID, sessionID, fileName, &version)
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
	path, err := s.ArtifactFilePath(row.StoragePath)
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

func (s *WorkspaceStore) ensureWorkspaceDir(ctx context.Context, sessionID string) (string, error) {
	return s.workspaceDir(ctx, sessionID, true)
}

// WorkspaceDir 返回并创建 sessionID 对应的会话目录。
func (s *WorkspaceStore) WorkspaceDir(sessionID string) (string, error) {
	return s.ensureWorkspaceDir(context.Background(), sessionID)
}

// DeleteSessionWorkspace 删除会话目录映射、生成物索引和整个会话目录。
// 未配置工作区根目录的内存库没有可删除的目录，直接返回 nil。
func (s *WorkspaceStore) DeleteSessionWorkspace(ctx context.Context, sessionID string) error {
	if s == nil || s.workspaceRoot == "" {
		return nil
	}
	return s.deleteSessionWorkspace(ctx, sessionID)
}

func (s *WorkspaceStore) workspaceDir(ctx context.Context, sessionID string, create bool) (string, error) {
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

func (s *WorkspaceStore) deleteSessionWorkspace(ctx context.Context, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	root, err := s.requireWorkspaceRoot()
	if err != nil {
		return err
	}
	paths, err := s.artifacts.artifactStoragePaths(ctx, sessionID)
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
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_session_files WHERE session_id=?`, sessionID); err != nil {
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
		path, err := s.artifacts.ArtifactFilePath(storagePath)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("ark/store: 删除生成物快照：%w", err)
		}
	}
	if dir, err := s.artifacts.ArtifactSessionDir(sessionID); err == nil {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("ark/store: 删除会话生成物目录：%w", err)
		}
	}
	return nil
}

func (s *ArtifactStore) artifactStoragePaths(ctx context.Context, sessionID string) ([]string, error) {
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

// ArtifactSnapshotPath 返回某个会话中某个生成物版本的内部快照路径。
// 布局为 <artifactRoot>/<sessionID>/artifacts/<uuid>。
func (s *ArtifactStore) ArtifactSnapshotPath(sessionID, id string, create bool) (string, error) {
	if s == nil || s.artifactRoot == "" {
		return "", errNoArtifactRoot
	}
	if err := validateSessionDirName(sessionID); err != nil {
		return "", err
	}
	if err := validateArtifactID(id); err != nil {
		return "", err
	}
	dir := filepath.Join(s.artifactRoot, sessionID, "artifacts")
	if create {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("ark/store: 创建生成物版本目录：%w", err)
		}
	}
	return filepath.Join(dir, id), nil
}

// ArtifactSessionDir 返回某个会话存放生成物版本的目录。
func (s *ArtifactStore) ArtifactSessionDir(sessionID string) (string, error) {
	if s == nil || s.artifactRoot == "" {
		return "", errNoArtifactRoot
	}
	if err := validateSessionDirName(sessionID); err != nil {
		return "", err
	}
	return filepath.Join(s.artifactRoot, sessionID, "artifacts"), nil
}

// ArtifactFilePath 校验索引里的路径位于 artifactRoot 内并返回绝对路径。
// 索引通常保存完整路径；相对路径仍按 artifactRoot 解析。
func (s *ArtifactStore) ArtifactFilePath(storagePath string) (string, error) {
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

func (s *WorkspaceStore) requireWorkspaceRoot() (string, error) {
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

func validateArtifactID(id string) error {
	if id == "" || id == "." || id == ".." || len(id) > 255 || strings.ContainsAny(id, "\x00/\\") {
		return fmt.Errorf("ark/store: 非法生成物 ID：%q", id)
	}
	return nil
}

func validateSessionDirName(name string) error {
	if strings.TrimSpace(name) == "" || len(name) > 255 || name == "." || name == ".." || strings.ContainsAny(name, "\x00/\\") {
		return fmt.Errorf("ark/store: 非法会话 ID：%q", name)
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

type sqlScanner interface {
	Scan(dest ...any) error
}

func scanArtifactRow(scanner sqlScanner) (model.ArtifactRecord, error) {
	var row model.ArtifactRecord
	err := scanner.Scan(
		&row.ID, &row.SessionID, &row.AppName, &row.UserID, &row.FileName, &row.Version,
		&row.StoragePath, &row.Kind, &row.MimeType, &row.Size, &row.SHA256,
		&row.CustomMetadata, &row.CreateTime,
	)
	return row, err
}
