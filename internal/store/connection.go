package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/hellolyx1618/ark/internal/llm"
)

// ConnectionStore 负责对话模型连接的按条读写。
// 当前连接 ID 存在 settings 表的 llm.activeConnection 键里，与删除操作共用一个事务。
type ConnectionStore struct {
	db *sql.DB
}

// List 按保存顺序返回全部连接。
func (s *ConnectionStore) List(ctx context.Context) ([]llm.Connection, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, provider, model, base_url, api_key, context_window
		FROM llm_connections ORDER BY sort_order ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("ark/store: 读取对话模型连接：%w", err)
	}
	defer rows.Close()
	var out []llm.Connection
	for rows.Next() {
		var conn llm.Connection
		if err := rows.Scan(&conn.ID, &conn.Name, &conn.Provider, &conn.Model,
			&conn.BaseURL, &conn.APIKey, &conn.ContextWindow); err != nil {
			return nil, fmt.Errorf("ark/store: 解码对话模型连接：%w", err)
		}
		out = append(out, conn)
	}
	return out, rows.Err()
}

// Get 按 ID 读取一条连接；不存在时 ok 为 false。
func (s *ConnectionStore) Get(ctx context.Context, id string) (llm.Connection, bool, error) {
	var conn llm.Connection
	err := s.db.QueryRowContext(ctx, `SELECT id, name, provider, model, base_url, api_key, context_window
		FROM llm_connections WHERE id = ?`, id).
		Scan(&conn.ID, &conn.Name, &conn.Provider, &conn.Model,
			&conn.BaseURL, &conn.APIKey, &conn.ContextWindow)
	if err == sql.ErrNoRows {
		return llm.Connection{}, false, nil
	}
	if err != nil {
		return llm.Connection{}, false, fmt.Errorf("ark/store: 读取对话模型连接 %s：%w", id, err)
	}
	return conn, true, nil
}

// Upsert 新增或更新一条连接；新增时排到末尾。
func (s *ConnectionStore) Upsert(ctx context.Context, conn llm.Connection) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO llm_connections(
		id, name, provider, model, base_url, api_key, context_window, sort_order
	) VALUES (?, ?, ?, ?, ?, ?, ?, COALESCE((SELECT MAX(sort_order) + 1 FROM llm_connections), 0))
	ON CONFLICT(id) DO UPDATE SET
		name = excluded.name,
		provider = excluded.provider,
		model = excluded.model,
		base_url = excluded.base_url,
		api_key = excluded.api_key,
		context_window = excluded.context_window`,
		conn.ID, conn.Name, string(conn.Provider), conn.Model,
		conn.BaseURL, conn.APIKey, conn.ContextWindow)
	if err != nil {
		return fmt.Errorf("ark/store: 保存对话模型连接 %s：%w", conn.ID, err)
	}
	return nil
}

// Delete 删除一条连接。
func (s *ConnectionStore) Delete(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM llm_connections WHERE id = ?`, id); err != nil {
		return fmt.Errorf("ark/store: 删除对话模型连接 %s：%w", id, err)
	}
	return nil
}

// ActiveID 读取当前生效的连接 ID；未保存过返回空串。
func (s *ConnectionStore) ActiveID(ctx context.Context) (string, error) {
	var value sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, llm.SettingActiveConnection).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("ark/store: 读取当前对话模型连接：%w", err)
	}
	return value.String, nil
}

// SetActiveID 设置当前生效的连接 ID。
func (s *ConnectionStore) SetActiveID(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, llm.SettingActiveConnection, id)
	if err != nil {
		return fmt.Errorf("ark/store: 设置当前对话模型连接：%w", err)
	}
	return nil
}

// DeleteAndActivate 在一个事务里删除一条连接并把另一条设为当前，避免两步之间出现竞态。
func (s *ConnectionStore) DeleteAndActivate(ctx context.Context, deleteID, activeID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("ark/store: 开始删除连接事务：%w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM llm_connections WHERE id = ?`, deleteID); err != nil {
		return fmt.Errorf("ark/store: 删除对话模型连接 %s：%w", deleteID, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, llm.SettingActiveConnection, activeID); err != nil {
		return fmt.Errorf("ark/store: 设置当前对话模型连接：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("ark/store: 提交删除连接事务：%w", err)
	}
	return nil
}
