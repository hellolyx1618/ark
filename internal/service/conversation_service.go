package service

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"

	"google.golang.org/adk/v2/session"

	"ark/internal/model"
	"ark/internal/store"
)

// ConversationService 负责对话会话与消息的查询、改名和删除。
// ADK session.Service 是它管理的会话存储，由对话运行器使用。
type ConversationService struct {
	sessions   *store.SessionStore
	workspaces *store.WorkspaceStore
	files      *store.SessionFileStore
	adk        session.Service
}

// NewConversationService 创建会话服务。
func NewConversationService(st *store.Store) *ConversationService {
	return &ConversationService{
		sessions:   st.Sessions,
		workspaces: st.Workspaces,
		files:      st.SessionFiles,
		adk:        NewSessionService(st),
	}
}

// SessionService 返回 ADK session.Service，供对话运行器读写事件。
func (s *ConversationService) SessionService() session.Service {
	return s.adk
}

// ListConversations 返回本机保存的对话列表。
func (s *ConversationService) ListConversations(ctx context.Context) ([]model.Conversation, error) {
	return s.sessions.ListConversations(ctx)
}

// SessionFiles 返回当前会话的 Agent 生成物索引；Missing 表示磁盘上文件已不存在。
// 不扫描目录、不补入用户自己创建的文件。
func (s *ConversationService) SessionFiles(ctx context.Context, sessionID string) ([]model.SessionFile, error) {
	if s == nil || s.files == nil || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	files, err := s.files.SessionFiles(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	for i := range files {
		if _, err := os.Stat(files[i].Path); err != nil {
			files[i].Missing = true
		}
	}
	return files, nil
}

// RecentMessages 返回某个会话最近的消息。
func (s *ConversationService) RecentMessages(ctx context.Context, convID string, limit int) ([]model.Message, error) {
	return s.sessions.RecentMessages(ctx, convID, limit)
}

// DeleteConversation 删除会话及其事件，并清理该会话的工作目录；草稿会话没有落库，无需删除。
func (s *ConversationService) DeleteConversation(ctx context.Context, convID string) error {
	if convID == "" {
		return nil
	}
	if err := s.adk.Delete(ctx, &session.DeleteRequest{
		AppName:   model.AgentAppName,
		UserID:    model.AgentUserID,
		SessionID: convID,
	}); err != nil {
		return err
	}
	if s.files != nil {
		if err := s.files.DeleteSessionFiles(ctx, convID); err != nil {
			return err
		}
	}
	return s.workspaces.DeleteSessionWorkspace(ctx, convID)
}

// SessionEvents 返回会话里的全部 ADK 事件，按时间升序。
func (s *ConversationService) SessionEvents(ctx context.Context, sessionID string) ([]*session.Event, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	snap, err := s.adk.Get(ctx, &session.GetRequest{
		AppName:   model.AgentAppName,
		UserID:    model.AgentUserID,
		SessionID: sessionID,
	})
	if err != nil {
		return nil, err
	}
	return slices.Collect(snap.Session.Events().All()), nil
}

// RenameConversation 更新会话标题；草稿会话只改内存，不落库。
func (s *ConversationService) RenameConversation(ctx context.Context, convID, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return errors.New("ark: 会话标题不能为空")
	}
	if convID == "" {
		return nil
	}
	return s.sessions.SetConversationTitle(ctx, convID, title)
}
