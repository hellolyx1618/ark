package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/timeutil"
)

// ListSessionEvents 按时间升序返回会话事件。
// after 非零时只返回不早于它的事件；limit 大于 0 时先按时间倒序取最近 limit 条。
func (s *SessionStore) ListSessionEvents(ctx context.Context, appName, userID, sessionID string, after time.Time, limit int) ([]*session.Event, error) {
	query := `SELECT id, invocation_id, author, actions,
		long_running_tool_ids_json, routes_json, output_json, node_info_json, requested_input_json,
		branch, isolation_scope, timestamp, content, grounding_metadata, custom_metadata,
		usage_metadata, citation_metadata, input_transcription, output_transcription, cache_metadata,
		partial, turn_complete, error_code, error_message, interrupted
		FROM agent_events WHERE app_name=? AND user_id=? AND session_id=?`
	args := []any{appName, userID, sessionID}
	if !after.IsZero() {
		query += ` AND timestamp >= ?`
		args = append(args, timeutil.ToMillis(after))
	}
	query += ` ORDER BY timestamp DESC, id DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	stored := make([]*session.Event, 0)
	for rows.Next() {
		var c eventColumns
		if err := rows.Scan(
			&c.ID, &c.InvocationID, &c.Author, &c.Actions,
			&c.LongRunning, &c.Routes, &c.Output, &c.NodeInfo, &c.RequestedInput,
			&c.Branch, &c.IsolationScope, &c.Timestamp, &c.Content, &c.Grounding,
			&c.Custom, &c.Usage, &c.Citation, &c.InputTranscription, &c.OutputTranscription, &c.Cache,
			&c.Partial, &c.TurnComplete, &c.ErrorCode, &c.ErrorMessage, &c.Interrupted,
		); err != nil {
			rows.Close()
			return nil, err
		}
		event, err := eventFromColumns(c)
		if err != nil {
			rows.Close()
			return nil, err
		}
		stored = append(stored, event)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	events := make([]*session.Event, 0, len(stored))
	for i := len(stored) - 1; i >= 0; i-- {
		events = append(events, stored[i])
	}
	return events, nil
}

// eventColumns 保存从 agent_events 标准列读出的原始字段。
type eventColumns struct {
	ID, InvocationID, Author string
	Actions                  []byte
	LongRunning              sql.NullString
	Routes                   sql.NullString
	Output                   sql.NullString
	NodeInfo                 sql.NullString
	RequestedInput           sql.NullString
	Branch                   sql.NullString
	IsolationScope           sql.NullString
	Timestamp                int64
	Content                  sql.NullString
	Grounding                sql.NullString
	Custom                   sql.NullString
	Usage                    sql.NullString
	Citation                 sql.NullString
	InputTranscription       sql.NullString
	OutputTranscription      sql.NullString
	Cache                    sql.NullString
	Partial                  sql.NullInt64
	TurnComplete             sql.NullInt64
	ErrorCode                sql.NullString
	ErrorMessage             sql.NullString
	Interrupted              sql.NullInt64
}

func decodeEventJSON[T any](column sql.NullString) (*T, error) {
	if !column.Valid || column.String == "" {
		return nil, nil
	}
	var value T
	if err := json.Unmarshal([]byte(column.String), &value); err != nil {
		return nil, fmt.Errorf("解码事件标准列失败：%w", err)
	}
	return &value, nil
}

func eventString(column sql.NullString) string {
	if column.Valid {
		return column.String
	}
	return ""
}

func eventBool(column sql.NullInt64) bool {
	return column.Valid && column.Int64 != 0
}

// eventFromColumns 从标准列重建 ADK 事件，不再依赖整条事件的 JSON 副本。
func eventFromColumns(c eventColumns) (*session.Event, error) {
	var actions session.EventActions
	if len(c.Actions) > 0 {
		if err := json.Unmarshal(c.Actions, &actions); err != nil {
			return nil, fmt.Errorf("解码事件 actions 失败：%w", err)
		}
	}
	content, err := decodeEventJSON[genai.Content](c.Content)
	if err != nil {
		return nil, err
	}
	grounding, err := decodeEventJSON[genai.GroundingMetadata](c.Grounding)
	if err != nil {
		return nil, err
	}
	custom, err := decodeEventJSON[map[string]any](c.Custom)
	if err != nil {
		return nil, err
	}
	usage, err := decodeEventJSON[genai.GenerateContentResponseUsageMetadata](c.Usage)
	if err != nil {
		return nil, err
	}
	citation, err := decodeEventJSON[genai.CitationMetadata](c.Citation)
	if err != nil {
		return nil, err
	}
	inputTranscription, err := decodeEventJSON[genai.Transcription](c.InputTranscription)
	if err != nil {
		return nil, err
	}
	outputTranscription, err := decodeEventJSON[genai.Transcription](c.OutputTranscription)
	if err != nil {
		return nil, err
	}
	cache, err := decodeEventJSON[adkmodel.CacheMetadata](c.Cache)
	if err != nil {
		return nil, err
	}
	output, err := decodeEventJSON[any](c.Output)
	if err != nil {
		return nil, err
	}
	nodeInfo, err := decodeEventJSON[session.NodeInfo](c.NodeInfo)
	if err != nil {
		return nil, err
	}
	requestedInput, err := decodeEventJSON[session.RequestInput](c.RequestedInput)
	if err != nil {
		return nil, err
	}
	longRunning, err := decodeEventJSON[[]string](c.LongRunning)
	if err != nil {
		return nil, err
	}
	routes, err := decodeEventJSON[[]string](c.Routes)
	if err != nil {
		return nil, err
	}

	event := &session.Event{
		ID:             c.ID,
		InvocationID:   c.InvocationID,
		Author:         c.Author,
		Timestamp:      timeutil.FromMillis(c.Timestamp),
		Actions:        actions,
		Branch:         eventString(c.Branch),
		IsolationScope: eventString(c.IsolationScope),
		LLMResponse: adkmodel.LLMResponse{
			Content:             content,
			GroundingMetadata:   grounding,
			CustomMetadata:      derefMap(custom),
			UsageMetadata:       usage,
			CitationMetadata:    citation,
			InputTranscription:  inputTranscription,
			OutputTranscription: outputTranscription,
			CacheMetadata:       cache,
			Partial:             eventBool(c.Partial),
			TurnComplete:        eventBool(c.TurnComplete),
			ErrorCode:           eventString(c.ErrorCode),
			ErrorMessage:        eventString(c.ErrorMessage),
			Interrupted:         eventBool(c.Interrupted),
		},
		NodeInfo:       nodeInfo,
		RequestedInput: requestedInput,
	}
	if longRunning != nil {
		event.LongRunningToolIDs = *longRunning
	}
	if routes != nil {
		event.Routes = *routes
	}
	if output != nil {
		event.Output = *output
	}
	return event, nil
}

func derefMap(m *map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	return *m
}

// eventInsertSQL 的列顺序与 eventInsertArgs 一致。
// 标准列对齐本地 adk-go 的 storageEvent，content_text 是 Ark 的消息正文投影。
const eventInsertSQL = `INSERT INTO agent_events(
	app_name, user_id, session_id, id, invocation_id, author, actions,
	long_running_tool_ids_json, routes_json, output_json, node_info_json, requested_input_json,
	branch, isolation_scope, timestamp, content, grounding_metadata, custom_metadata,
	usage_metadata, citation_metadata, input_transcription, output_transcription, cache_metadata,
	partial, turn_complete, error_code, error_message, interrupted, content_text
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

// fallbackInsertSQL 与 eventInsertSQL 同列同序，只是主键冲突时覆盖：
// fallback 行的事件 ID 是派生的（"fallback-"+runID），重跑同一轮不会撞主键。
const fallbackInsertSQL = `INSERT OR REPLACE INTO agent_events(
	app_name, user_id, session_id, id, invocation_id, author, actions,
	long_running_tool_ids_json, routes_json, output_json, node_info_json, requested_input_json,
	branch, isolation_scope, timestamp, content, grounding_metadata, custom_metadata,
	usage_metadata, citation_metadata, input_transcription, output_transcription, cache_metadata,
	partial, turn_complete, error_code, error_message, interrupted, content_text
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

func eventInsertArgs(appName, userID, sessionID string, event *session.Event) ([]any, error) {
	actions, err := json.Marshal(event.Actions)
	if err != nil {
		return nil, fmt.Errorf("编码事件 actions 失败：%w", err)
	}
	longRunning, err := jsonColumn(event.LongRunningToolIDs, len(event.LongRunningToolIDs) > 0)
	if err != nil {
		return nil, err
	}
	routes, err := jsonColumn(event.Routes, len(event.Routes) > 0)
	if err != nil {
		return nil, err
	}
	output, err := jsonColumn(event.Output, event.Output != nil)
	if err != nil {
		return nil, err
	}
	nodeInfo, err := jsonColumn(event.NodeInfo, event.NodeInfo != nil)
	if err != nil {
		return nil, err
	}
	requestedInput, err := jsonColumn(event.RequestedInput, event.RequestedInput != nil)
	if err != nil {
		return nil, err
	}
	content, err := jsonColumn(event.Content, event.Content != nil)
	if err != nil {
		return nil, err
	}
	grounding, err := jsonColumn(event.GroundingMetadata, event.GroundingMetadata != nil)
	if err != nil {
		return nil, err
	}
	custom, err := jsonColumn(event.CustomMetadata, len(event.CustomMetadata) > 0)
	if err != nil {
		return nil, err
	}
	usage, err := jsonColumn(event.UsageMetadata, event.UsageMetadata != nil)
	if err != nil {
		return nil, err
	}
	citation, err := jsonColumn(event.CitationMetadata, event.CitationMetadata != nil)
	if err != nil {
		return nil, err
	}
	inputTranscription, err := jsonColumn(event.InputTranscription, event.InputTranscription != nil)
	if err != nil {
		return nil, err
	}
	outputTranscription, err := jsonColumn(event.OutputTranscription, event.OutputTranscription != nil)
	if err != nil {
		return nil, err
	}
	cacheMetadata, err := jsonColumn(event.CacheMetadata, event.CacheMetadata != nil)
	if err != nil {
		return nil, err
	}
	return []any{
		appName, userID, sessionID, event.ID, event.InvocationID, event.Author, actions,
		longRunning, routes, output, nodeInfo, requestedInput,
		nullableColumn(event.Branch), nullableColumn(event.IsolationScope), timeutil.ToMillis(event.Timestamp),
		content, grounding, custom, usage, citation, inputTranscription, outputTranscription,
		cacheMetadata, boolColumn(event.Partial), boolColumn(event.TurnComplete),
		nullableColumn(event.ErrorCode), nullableColumn(event.ErrorMessage),
		boolColumn(event.Interrupted), eventText(event),
	}, nil
}

func jsonColumn(value any, present bool) (any, error) {
	if !present || value == nil {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("编码事件字段失败：%w", err)
	}
	return string(raw), nil
}

func nullableColumn(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func boolColumn(value bool) int {
	if value {
		return 1
	}
	return 0
}

func eventText(event *session.Event) string {
	if event.Content == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range event.Content.Parts {
		if part != nil && !part.Thought {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}
