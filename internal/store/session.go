package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ark/internal/idutil"
	"ark/internal/model"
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
		if err := rows.Scan(&c.ID, &c.Title, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// EnsureConversation 确保给定 ID 的会话已落库，并把空标题替换为首问。
// 新会话由 Runner.CreateSession 显式创建；这里供已有会话 ID 的补齐场景使用。
func (s *SessionStore) EnsureConversation(ctx context.Context, id, title string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("ark/store: 会话 ID 不能为空")
	}
	now := time.Now()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO agent_sessions(app_name,user_id,id,title,state,create_time,update_time)
		 VALUES(?,?,?,?,?,?,?)
		 ON CONFLICT(id) DO UPDATE SET
		   title = CASE
		     WHEN agent_sessions.title = '' OR agent_sessions.title = '新对话' THEN excluded.title
		     ELSE agent_sessions.title END,
		   update_time = excluded.update_time`,
		model.AgentAppName, model.AgentUserID, id, title, `{}`, now, now)
	return err
}

// AppendMessage 向会话追加一条消息，返回 ADK 事件 ID。
func (s *SessionStore) AppendMessage(ctx context.Context, convID, role, content, toolCalls string) (string, error) {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return "", errors.New("ark/store: 会话 ID 不能为空")
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	eventID, err := idutil.NewUUIDv7()
	if err != nil {
		return "", err
	}
	payloadRole := "user"
	if role != "user" {
		payloadRole = "model"
	}
	eventContent := storeEventContent{Role: payloadRole}
	if content != "" {
		eventContent.Parts = append(eventContent.Parts, storeEventPart{Text: content})
	}
	names, err := parseToolCalls(toolCalls)
	if err != nil {
		return "", err
	}
	for i, name := range names {
		eventContent.Parts = append(eventContent.Parts, storeEventPart{
			FunctionCall: &storeEventFunctionCall{
				ID:   eventID + "-" + strconv.Itoa(i),
				Name: name,
				Args: map[string]any{},
			},
		})
	}
	contentJSON, err := json.Marshal(eventContent)
	if err != nil {
		return "", err
	}
	if _, err := s.db.ExecContext(ctx, storeMessageEventInsertSQL,
		model.AgentAppName, model.AgentUserID, convID, eventID, "store", role, "{}",
		nil, nil, nil, nil, nil, nil, nil, now, string(contentJSON),
		nil, nil, nil, nil, nil, nil, nil, 0, 0, nil, nil, 0, content,
	); err != nil {
		return "", err
	}
	return eventID, nil
}

// storeEventContent 是写入 agent_events.content 的最小 genai.Content 兼容结构。
type storeEventContent struct {
	Parts []storeEventPart `json:"parts,omitempty"`
	Role  string           `json:"role,omitempty"`
}

type storeEventPart struct {
	Text             string                  `json:"text,omitempty"`
	FunctionCall     *storeEventFunctionCall `json:"functionCall,omitempty"`
	FunctionResponse *storeEventFunctionCall `json:"functionResponse,omitempty"`
}

type storeEventFunctionCall struct {
	ID   string         `json:"id,omitempty"`
	Args map[string]any `json:"args,omitempty"`
	Name string         `json:"name,omitempty"`
}

const storeMessageEventInsertSQL = `INSERT INTO agent_events(
	app_name, user_id, session_id, id, invocation_id, author, actions,
	long_running_tool_ids_json, routes_json, output_json, node_info_json, requested_input_json,
	branch, isolation_scope, timestamp, content, grounding_metadata, custom_metadata,
	usage_metadata, citation_metadata, input_transcription, output_transcription, cache_metadata,
	partial, turn_complete, error_code, error_message, interrupted, content_text
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

// parseToolCalls 把旧调用方传入的工具名转换为 FunctionCall 部件名。
func parseToolCalls(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return nil, fmt.Errorf("ark/store: 工具名不是 JSON 数组：%w", err)
	}
	cleaned := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		cleaned = append(cleaned, name)
	}
	return cleaned, nil
}

// RecentMessages 返回会话最近 limit 条消息，按时间从早到晚排列。
//
// 一个 invocation 可能留下多条有正文的事件：模型先说一句再调工具时，中间文本与
// 最终答案是两条事件。它们同属一轮回答，这里归并成一条消息。
func (s *SessionStore) RecentMessages(ctx context.Context, convID string, limit int) ([]model.Message, error) {
	convID = strings.TrimSpace(convID)
	if convID == "" || limit <= 0 {
		return nil, nil
	}
	// 归并在 Go 里做：limit 作用在归并后的消息数上，所以先按时间正序取全部事件。
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, invocation_id, author, content, content_text, timestamp FROM agent_events
		 WHERE app_name=? AND user_id=? AND session_id=? AND content_text <> ''
		 ORDER BY timestamp ASC, id ASC`,
		model.AgentAppName, model.AgentUserID, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Message, 0, limit)
	for rows.Next() {
		var m model.Message
		var invocationID, author string
		var content sql.NullString
		if err := rows.Scan(&m.ID, &invocationID, &author, &content, &m.Content, &m.CreatedAt); err != nil {
			return nil, err
		}
		m.ConvID = convID
		m.Role = roleFromAuthor(author)
		m.ToolCalls = toolCallsFromContent(content.String)
		m.InvocationID = invocationID
		out = appendMessage(out, m, invocationID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// appendMessage 把一条事件并进消息列表。
//
// 归并键是 invocation_id，但有例外：用户消息与该轮 assistant 的 invocation 相同
// （adk-go: runner/runner.go:1384-1387），并进去会把提问和回答合成一条；Ark 自己
// 写入的消息用 "store" 作 invocation_id，多轮兜底消息也不该被合并。
func appendMessage(out []model.Message, m model.Message, invocationID string) []model.Message {
	if len(out) == 0 || invocationID == "" || invocationID == "store" || m.Role == "user" {
		return append(out, m)
	}
	prev := &out[len(out)-1]
	if prev.Role == "user" || prev.InvocationID != invocationID {
		return append(out, m)
	}
	// 正文按时间顺序拼接；ToolCalls 取组内第一个非空；ID 取组内第一个事件。
	prev.Content += m.Content
	if prev.ToolCalls == "" {
		prev.ToolCalls = m.ToolCalls
	}
	// CreatedAt 取组内最后一个事件时间，让会话列表按最近活动排序。
	prev.CreatedAt = m.CreatedAt
	return out
}

func roleFromAuthor(author string) string {
	if author == "user" {
		return "user"
	}
	return "assistant"
}

func toolCallsFromContent(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var content storeEventContent
	if err := json.Unmarshal([]byte(raw), &content); err != nil {
		return ""
	}
	names := make([]string, 0)
	for _, part := range content.Parts {
		if part.FunctionCall != nil && strings.TrimSpace(part.FunctionCall.Name) != "" {
			names = append(names, part.FunctionCall.Name)
		}
		if part.FunctionResponse != nil && strings.TrimSpace(part.FunctionResponse.Name) != "" {
			names = append(names, part.FunctionResponse.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	b, err := json.Marshal(names)
	if err != nil {
		return ""
	}
	return string(b)
}
