package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/timeutil"
)

// SessionFileStore 是 Agent 生成物索引表的数据访问层。
type SessionFileStore struct {
	db *sql.DB
}

// UpsertSessionFile 记录一个 Agent 生成/编辑过的会话文件。同一会话同一路径只保留
// 一行：首次插入保留 id 与 created_at，后续编辑更新元数据与 updated_at。
func (s *SessionFileStore) UpsertSessionFile(ctx context.Context, record model.SessionFile) (model.SessionFile, error) {
	if strings.TrimSpace(record.SessionID) == "" || strings.TrimSpace(record.Path) == "" || strings.TrimSpace(record.ID) == "" {
		return model.SessionFile{}, errors.New("ark/store: 会话文件索引缺少必要字段")
	}
	now := timeutil.NowMillis()
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO agent_session_files (id, session_id, path, name, mime_type, size, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, path) DO UPDATE SET
			name = excluded.name,
			mime_type = excluded.mime_type,
			size = excluded.size,
			updated_at = excluded.updated_at
	`, record.ID, record.SessionID, record.Path, record.Name, record.MimeType, record.Size, now, now); err != nil {
		return model.SessionFile{}, fmt.Errorf("ark/store: 写入会话文件索引：%w", err)
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT id, session_id, path, name, mime_type, size, created_at, updated_at
		FROM agent_session_files WHERE session_id=? AND path=?
	`, record.SessionID, record.Path)
	return scanSessionFile(row)
}

// SessionFiles 返回某个会话的 Agent 生成物索引，按首次生成时间升序。
func (s *SessionFileStore) SessionFiles(ctx context.Context, sessionID string) ([]model.SessionFile, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, session_id, path, name, mime_type, size, created_at, updated_at
		FROM agent_session_files WHERE session_id=? ORDER BY created_at, id
	`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.SessionFile, 0)
	for rows.Next() {
		file, err := scanSessionFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, file)
	}
	return out, rows.Err()
}

// DeleteSessionFiles 删除某个会话的生成物索引，随会话删除一起执行。
func (s *SessionFileStore) DeleteSessionFiles(ctx context.Context, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM agent_session_files WHERE session_id=?`, sessionID)
	return err
}

func scanSessionFile(row interface{ Scan(...any) error }) (model.SessionFile, error) {
	var file model.SessionFile
	var createdAt, updatedAt int64
	if err := row.Scan(&file.ID, &file.SessionID, &file.Path, &file.Name, &file.MimeType, &file.Size, &createdAt, &updatedAt); err != nil {
		return model.SessionFile{}, err
	}
	file.CreatedAt, file.UpdatedAt = timeutil.FromMillis(createdAt), timeutil.FromMillis(updatedAt)
	return file, nil
}
