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

	"github.com/hellolyx1618/ark/internal/timeutil"
)

var errNoArtifactRoot = errors.New("ark/store: 未配置生成物版本目录")

const artifactColumns = `id, session_id, app_name, user_id, file_name, version,
	path, kind, mime_type, size, sha256, custom_metadata, create_time`

// ArtifactRecord 是 agents_artifacts 表的一行：生成物版本元数据，不含内容。
type ArtifactRecord struct {
	ID             string
	SessionID      string
	AppName        string
	UserID         string
	FileName       string
	Version        int64
	Path           string
	Kind           string
	MimeType       string
	Size           int64
	SHA256         string
	CustomMetadata string
	CreateTime     time.Time
}

// ArtifactStore 负责生成物版本索引与磁盘快照路径。
type ArtifactStore struct {
	db           *sql.DB
	artifactRoot string
}

// SaveArtifactRecord 写入一条生成物版本记录并分配下一个版本号。
// 版本号从 1 开始：首次保存为 1，之后每次加 1。
func (s *ArtifactStore) SaveArtifactRecord(ctx context.Context, record ArtifactRecord) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var version int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), 0) + 1 FROM agents_artifacts
		 WHERE app_name=? AND user_id=? AND session_id=? AND file_name=?`,
		record.AppName, record.UserID, record.SessionID, record.FileName,
	).Scan(&version); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO agents_artifacts
		  (id, session_id, app_name, user_id, file_name, version, path, kind,
		   mime_type, size, sha256, custom_metadata, create_time)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.ID, record.SessionID, record.AppName, record.UserID, record.FileName, version,
		record.Path, record.Kind, record.MimeType, record.Size, record.SHA256,
		record.CustomMetadata, timeutil.NowMillis(),
	); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return version, nil
}

// ArtifactRow 返回指定版本；version 为 nil 时返回最新版本。
func (s *ArtifactStore) ArtifactRow(ctx context.Context, appName, userID, sessionID, fileName string, version *int64) (ArtifactRecord, error) {
	query := `SELECT ` + artifactColumns + ` FROM agents_artifacts
		WHERE app_name=? AND user_id=? AND session_id=? AND file_name=?`
	args := []any{appName, userID, sessionID, fileName}
	if version != nil {
		query += ` AND version=?`
		args = append(args, *version)
	} else {
		query += ` ORDER BY version DESC LIMIT 1`
	}
	result, err := scanArtifactRow(s.db.QueryRowContext(ctx, query, args...))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ArtifactRecord{}, fmt.Errorf("ark/store: 生成物不存在：%s: %w", fileName, fs.ErrNotExist)
		}
		return ArtifactRecord{}, err
	}
	return result, nil
}

// ArtifactRowsForFile 返回某个生成物的全部版本记录，按版本升序。
func (s *ArtifactStore) ArtifactRowsForFile(ctx context.Context, appName, userID, sessionID, fileName string) ([]ArtifactRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+artifactColumns+` FROM agents_artifacts
		WHERE app_name=? AND user_id=? AND session_id=? AND file_name=? ORDER BY version`,
		appName, userID, sessionID, fileName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArtifactRecord
	for rows.Next() {
		row, err := scanArtifactRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// DeleteArtifactRecord 删除一条生成物索引记录。
func (s *ArtifactStore) DeleteArtifactRecord(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM agents_artifacts WHERE id=?`, id)
	return err
}

// ArtifactFileNames 返回会话内全部生成物文件名，按名称升序。
func (s *ArtifactStore) ArtifactFileNames(ctx context.Context, appName, userID, sessionID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT file_name FROM agents_artifacts
		 WHERE app_name=? AND user_id=? AND session_id=? ORDER BY file_name`,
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
		`SELECT version FROM agents_artifacts
		 WHERE app_name=? AND user_id=? AND session_id=? AND file_name=? ORDER BY version`,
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

// ArtifactSnapshotPath 返回某个会话中某个版本快照的路径：
// <artifactRoot>/<sessionID>/artifacts/<id>。
func (s *ArtifactStore) ArtifactSnapshotPath(sessionID, id string, create bool) (string, error) {
	if s == nil || s.artifactRoot == "" {
		return "", errNoArtifactRoot
	}
	if err := validateArtifactSessionID(sessionID); err != nil {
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

// ArtifactFilePath 校验索引里的路径位于 artifactRoot 内并返回绝对路径。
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
	rel, err := filepath.Rel(rootAbs, pathAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("ark/store: 生成物路径越界：%s", storagePath)
	}
	return pathAbs, nil
}

// DeleteSessionArtifacts 删除一个会话的全部生成物记录和磁盘快照。
func (s *ArtifactStore) DeleteSessionArtifacts(ctx context.Context, sessionID string) error {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT path FROM agents_artifacts WHERE session_id=?`, sessionID)
	if err != nil {
		return err
	}
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return err
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM agents_artifacts WHERE session_id=?`, sessionID); err != nil {
		return err
	}
	for _, storagePath := range paths {
		path, err := s.ArtifactFilePath(storagePath)
		if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("ark/store: 删除生成物快照：%w", err)
		}
	}
	if s.artifactRoot != "" {
		if err := validateArtifactSessionID(sessionID); err == nil {
			dir := filepath.Join(s.artifactRoot, sessionID, "artifacts")
			_ = os.RemoveAll(dir)
			_ = os.Remove(filepath.Dir(dir))
		}
	}
	return nil
}

func scanArtifactRow(scanner interface{ Scan(...any) error }) (ArtifactRecord, error) {
	var row ArtifactRecord
	var createdAt int64
	err := scanner.Scan(
		&row.ID, &row.SessionID, &row.AppName, &row.UserID, &row.FileName, &row.Version,
		&row.Path, &row.Kind, &row.MimeType, &row.Size, &row.SHA256,
		&row.CustomMetadata, &createdAt,
	)
	if err != nil {
		return ArtifactRecord{}, err
	}
	row.CreateTime = timeutil.FromMillis(createdAt)
	return row, nil
}

func validateArtifactSessionID(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" || len(sessionID) > 255 || sessionID == "." || sessionID == ".." || strings.ContainsAny(sessionID, "\x00/\\") {
		return fmt.Errorf("ark/store: 非法会话 ID：%q", sessionID)
	}
	return nil
}

func validateArtifactID(id string) error {
	if id == "" || id == "." || id == ".." || len(id) > 255 || strings.ContainsAny(id, "\x00/\\") {
		return fmt.Errorf("ark/store: 非法生成物 ID：%q", id)
	}
	return nil
}
