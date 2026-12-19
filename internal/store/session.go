package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"ark/internal/model"
	"ark/internal/timeutil"
)

// SessionStore 负责会话、会话内消息与事件投影的数据访问。
type SessionStore struct {
	db *sql.DB
}

// SetConversationTitle 写入或更新会话标题。
// 不更新 update_time：标题变化不应影响会话列表的最近活动排序。
func (s *SessionStore) SetConversationTitle(ctx context.Context, id, title string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("ark/store: 会话 ID 不能为空")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "新对话"
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE agent_sessions SET title=? WHERE app_name=? AND user_id=? AND id=?`,
		title, model.AgentAppName, model.AgentUserID, id)
	return err
}

// ListConversations 按最近活动顺序返回会话。
func (s *SessionStore) ListConversations(ctx context.Context) ([]model.Conversation, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, title, create_time FROM agent_sessions
		 WHERE app_name=? AND user_id=? ORDER BY update_time DESC, id DESC`,
		model.AgentAppName, model.AgentUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Conversation
	for rows.Next() {
		var c model.Conversation
		var createdAt int64
		if err := rows.Scan(&c.ID, &c.Title, &createdAt); err != nil {
			return nil, err
		}
		c.CreatedAt = timeutil.FromMillis(createdAt)
		out = append(out, c)
	}
	return out, rows.Err()
}
