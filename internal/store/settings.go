package store

import (
	"context"
	"database/sql"
	"errors"
)

// SettingsStore 负责本机设置表的读写。
type SettingsStore struct {
	db *sql.DB
}

// GetSetting 读取本机设置；没有保存过返回空串，不报错。
func (s *SettingsStore) GetSetting(ctx context.Context, key string) (string, error) {
	var value sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value.String, err
}

// SetSetting 写入本机设置。
func (s *SettingsStore) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key, value) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
