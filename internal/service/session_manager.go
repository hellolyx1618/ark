package service

import "context"

// SessionScoped 是会话级内存状态的清理能力。会话删除成功后调用 ClearSession，
// 释放该会话的内存状态，既避免泄漏，也防止会话 ID 复用时沿用旧状态。
type SessionScoped interface {
	ClearSession(sessionID string)
}

// SessionManager 统一处理会话删除：先删除持久化数据，再清理各内存作用域。
type SessionManager struct {
	conversations *ConversationService
	scoped        []SessionScoped
}

// NewSessionManager 创建会话管理器。scoped 依次在持久化数据删除成功后清理。
func NewSessionManager(conversations *ConversationService, scoped ...SessionScoped) *SessionManager {
	return &SessionManager{conversations: conversations, scoped: scoped}
}

// Delete 删除会话的持久化数据，再依次清理会话级内存状态。
func (m *SessionManager) Delete(ctx context.Context, sessionID string) error {
	if m == nil || m.conversations == nil {
		return nil
	}
	if err := m.conversations.DeleteConversation(ctx, sessionID); err != nil {
		return err
	}
	for _, s := range m.scoped {
		if s != nil {
			s.ClearSession(sessionID)
		}
	}
	return nil
}
