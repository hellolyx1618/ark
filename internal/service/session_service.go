package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/platform"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/idutil"
	"ark/internal/store"
	"ark/internal/timeutil"
)

// NewSessionService 返回基于当前 SQLite 连接的 ADK session.Service。
// 事件、状态和会话元数据都落在 agent_* 表里，不再引入 GORM 或第二套数据库。
// 对外由 service 层持有并暴露给对话运行器，Store 只提供底层实现。
func NewSessionService(st *store.Store) session.Service {
	return &adkSessionService{db: st.DB()}
}

type adkSessionService struct {
	db *sql.DB
}

// adkSession 是 session.Session 的 SQLite 实现。
type adkSession struct {
	appName   string
	userID    string
	id        string
	state     map[string]any
	events    []*session.Event
	updatedAt time.Time
	mu        sync.RWMutex
}

func (s *adkSession) ID() string      { return s.id }
func (s *adkSession) AppName() string { return s.appName }
func (s *adkSession) UserID() string  { return s.userID }

func (s *adkSession) State() session.State { return &adkSessionState{sess: s} }

func (s *adkSession) Events() session.Events {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return adkSessionEvents(slices.Clone(s.events))
}

func (s *adkSession) LastUpdateTime() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.updatedAt
}

type adkSessionState struct{ sess *adkSession }

func (st *adkSessionState) Get(key string) (any, error) {
	st.sess.mu.RLock()
	defer st.sess.mu.RUnlock()
	v, ok := st.sess.state[key]
	if !ok {
		return nil, session.ErrStateKeyNotExist
	}
	return v, nil
}

func (st *adkSessionState) Set(key string, value any) error {
	st.sess.mu.Lock()
	defer st.sess.mu.Unlock()
	st.sess.state[key] = value
	return nil
}

func (st *adkSessionState) All() iter.Seq2[string, any] {
	st.sess.mu.RLock()
	copied := maps.Clone(st.sess.state)
	st.sess.mu.RUnlock()
	return func(yield func(string, any) bool) {
		for k, v := range copied {
			if !yield(k, v) {
				return
			}
		}
	}
}

type adkSessionEvents []*session.Event

func (e adkSessionEvents) All() iter.Seq[*session.Event] {
	return func(yield func(*session.Event) bool) {
		for _, event := range e {
			if !yield(event) {
				return
			}
		}
	}
}

func (e adkSessionEvents) Len() int { return len(e) }

func (e adkSessionEvents) At(i int) *session.Event {
	if i < 0 || i >= len(e) {
		return nil
	}
	return e[i]
}

// Create 新建会话。SessionID 为空时生成 UUIDv7；显式传入的 ID 保持原样。
func (s *adkSessionService) Create(ctx context.Context, req *session.CreateRequest) (*session.CreateResponse, error) {
	if req == nil || req.AppName == "" || req.UserID == "" {
		return nil, fmt.Errorf("app_name 与 user_id 不能为空")
	}
	id := req.SessionID
	if id == "" {
		var err error
		id, err = idutil.NewUUIDv7()
		if err != nil {
			return nil, err
		}
	}
	now := timeutil.Truncate(platform.Now(ctx))
	appDelta, userDelta, sessionState := splitState(req.State)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		req.AppName, req.UserID, id,
	).Scan(&count); err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, fmt.Errorf("session %s already exists", id)
	}

	appState, err := saveState(ctx, tx, "agent_app_states", req.AppName, "", appDelta, now)
	if err != nil {
		return nil, err
	}
	userState, err := saveState(ctx, tx, "agent_user_states", req.AppName, req.UserID, userDelta, now)
	if err != nil {
		return nil, err
	}
	stateJSON, err := encodeState(sessionState)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO agent_sessions(app_name,user_id,id,title,state,create_time,update_time) VALUES(?,?,?,?,?,?,?)`,
		req.AppName, req.UserID, id, "", stateJSON, now.UnixMilli(), now.UnixMilli(),
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return &session.CreateResponse{Session: &adkSession{
		appName:   req.AppName,
		userID:    req.UserID,
		id:        id,
		state:     mergeState(appState, userState, sessionState),
		updatedAt: now,
	}}, nil
}

// Get 读取会话、状态和按时间过滤后的事件。
func (s *adkSessionService) Get(ctx context.Context, req *session.GetRequest) (*session.GetResponse, error) {
	if req == nil || req.AppName == "" || req.UserID == "" || req.SessionID == "" {
		return nil, fmt.Errorf("app_name、user_id、session_id 不能为空")
	}
	var stateJSON string
	var updatedMS int64
	err := s.db.QueryRowContext(ctx,
		`SELECT state, update_time FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		req.AppName, req.UserID, req.SessionID,
	).Scan(&stateJSON, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %q", session.ErrNotFound, req.SessionID)
	}
	if err != nil {
		return nil, err
	}
	updated := timeutil.FromMillis(updatedMS)
	sessionState, err := decodeState(stateJSON)
	if err != nil {
		return nil, err
	}
	appState, err := loadState(ctx, s.db, "agent_app_states", req.AppName, "")
	if err != nil {
		return nil, err
	}
	userState, err := loadState(ctx, s.db, "agent_user_states", req.AppName, req.UserID)
	if err != nil {
		return nil, err
	}

	var events []*session.Event
	if !req.ExcludeEvents {
		query := `SELECT id, invocation_id, author, actions,
			long_running_tool_ids_json, routes_json, output_json, node_info_json, requested_input_json,
			branch, isolation_scope, timestamp, content, grounding_metadata, custom_metadata,
			usage_metadata, citation_metadata, input_transcription, output_transcription, cache_metadata,
			partial, turn_complete, error_code, error_message, interrupted
			FROM agent_events WHERE app_name=? AND user_id=? AND session_id=?`
		args := []any{req.AppName, req.UserID, req.SessionID}
		if !req.After.IsZero() {
			query += ` AND timestamp >= ?`
			args = append(args, timeutil.ToMillis(req.After))
		}
		query += ` ORDER BY timestamp DESC, id DESC`
		if req.NumRecentEvents > 0 {
			query += ` LIMIT ?`
			args = append(args, req.NumRecentEvents)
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
		events = make([]*session.Event, 0, len(stored))
		for i := len(stored) - 1; i >= 0; i-- {
			events = append(events, stored[i])
		}
	}

	return &session.GetResponse{Session: &adkSession{
		appName:   req.AppName,
		userID:    req.UserID,
		id:        req.SessionID,
		state:     mergeState(appState, userState, sessionState),
		events:    events,
		updatedAt: updated,
	}}, nil
}

// List 按最近更新时间升序列出会话，与 ADK 的约定一致。
func (s *adkSessionService) List(ctx context.Context, req *session.ListRequest) (*session.ListResponse, error) {
	if req == nil || req.AppName == "" {
		return nil, fmt.Errorf("app_name 不能为空")
	}
	query := `SELECT user_id, id, state, update_time FROM agent_sessions WHERE app_name=?`
	args := []any{req.AppName}
	if req.UserID != "" {
		query += ` AND user_id=?`
		args = append(args, req.UserID)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	type row struct {
		userID, id, stateJSON string
		updated               time.Time
	}
	var found []row
	for rows.Next() {
		var r row
		var updatedMS int64
		if err := rows.Scan(&r.userID, &r.id, &r.stateJSON, &updatedMS); err != nil {
			rows.Close()
			return nil, err
		}
		r.updated = timeutil.FromMillis(updatedMS)
		found = append(found, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	slices.SortStableFunc(found, func(a, b row) int {
		if c := a.updated.Compare(b.updated); c != 0 {
			return c
		}
		if c := strings.Compare(a.userID, b.userID); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})

	appState, err := loadState(ctx, s.db, "agent_app_states", req.AppName, "")
	if err != nil {
		return nil, err
	}
	out := make([]session.Session, 0, len(found))
	for _, r := range found {
		sessionState, err := decodeState(r.stateJSON)
		if err != nil {
			return nil, err
		}
		userState, err := loadState(ctx, s.db, "agent_user_states", req.AppName, r.userID)
		if err != nil {
			return nil, err
		}
		out = append(out, &adkSession{
			appName:   req.AppName,
			userID:    r.userID,
			id:        r.id,
			state:     mergeState(appState, userState, sessionState),
			updatedAt: r.updated,
		})
	}
	return &session.ListResponse{Sessions: out}, nil
}

// Delete 删除会话及其事件；不存在的会话按 ADK 约定视为成功。
func (s *adkSessionService) Delete(ctx context.Context, req *session.DeleteRequest) error {
	if req == nil || req.AppName == "" || req.UserID == "" || req.SessionID == "" {
		return fmt.Errorf("app_name、user_id、session_id 不能为空")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM agent_events WHERE app_name=? AND user_id=? AND session_id=?`,
		req.AppName, req.UserID, req.SessionID,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		req.AppName, req.UserID, req.SessionID,
	); err != nil {
		return err
	}
	return tx.Commit()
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

// AppendEvent 持久化一个完整事件，并应用它的状态增量。
func (s *adkSessionService) AppendEvent(ctx context.Context, curSession session.Session, event *session.Event) error {
	if curSession == nil {
		return fmt.Errorf("session is nil")
	}
	if event == nil {
		return fmt.Errorf("event is nil")
	}
	if event.Partial {
		return nil
	}
	sess, ok := curSession.(*adkSession)
	if !ok {
		return fmt.Errorf("unexpected session type %T", curSession)
	}
	// 事件表用 id 做全局主键。沿用框架给的 ID：adk-go 官方的 session service
	// 同样保留调用方的 ID（只在为空时补 UUID），而框架内 partial 事件与完成
	// 它的那次响应共享同一 ID——改写会破坏这个配对关系。
	if event.ID == "" {
		eventID, err := idutil.NewUUIDv7()
		if err != nil {
			return err
		}
		event.ID = eventID
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = platform.Now(ctx)
	}
	event.Timestamp = timeutil.Truncate(event.Timestamp)

	// temp: 键只在当前会话内可见，不写入数据库，也不随事件持久化。
	sess.mu.Lock()
	for key, value := range event.Actions.StateDelta {
		if strings.HasPrefix(key, session.KeyPrefixTemp) {
			sess.state[key] = value
		}
	}
	sess.mu.Unlock()

	stored := trimTempState(event)
	values, err := eventInsertArgs(sess.appName, sess.userID, sess.id, stored)
	if err != nil {
		return err
	}
	appDelta, userDelta, sessionDelta := splitState(stored.Actions.StateDelta)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var stateJSON string
	var updatedMS int64
	if err := tx.QueryRowContext(ctx,
		`SELECT state, update_time FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		sess.appName, sess.userID, sess.id,
	).Scan(&stateJSON, &updatedMS); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %q, cannot apply event", session.ErrNotFound, sess.id)
		}
		return err
	}
	updated := timeutil.FromMillis(updatedMS)
	if storedUpdate := updated.UnixMilli(); storedUpdate > sess.LastUpdateTime().UnixMilli() {
		return fmt.Errorf("stale session: request %s older than database %s",
			sess.LastUpdateTime(), updated)
	}
	if _, err := saveState(ctx, tx, "agent_app_states", sess.appName, "", appDelta, event.Timestamp); err != nil {
		return err
	}
	if _, err := saveState(ctx, tx, "agent_user_states", sess.appName, sess.userID, userDelta, event.Timestamp); err != nil {
		return err
	}
	currentState, err := decodeState(stateJSON)
	if err != nil {
		return err
	}
	maps.Copy(currentState, sessionDelta)
	stateJSON, err = encodeState(currentState)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, eventInsertSQL, values...); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE agent_sessions SET state=?, update_time=? WHERE app_name=? AND user_id=? AND id=?`,
		stateJSON, timeutil.ToMillis(event.Timestamp), sess.appName, sess.userID, sess.id,
	); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	sess.mu.Lock()
	for key, value := range appDelta {
		sess.state[session.KeyPrefixApp+key] = value
	}
	for key, value := range userDelta {
		sess.state[session.KeyPrefixUser+key] = value
	}
	maps.Copy(sess.state, sessionDelta)
	sess.events = append(sess.events, stored)
	sess.updatedAt = event.Timestamp
	sess.mu.Unlock()
	return nil
}

func loadState(ctx context.Context, db *sql.DB, table, appName, userID string) (map[string]any, error) {
	query := `SELECT state FROM ` + table + ` WHERE app_name=?`
	args := []any{appName}
	if userID != "" {
		query += ` AND user_id=?`
		args = append(args, userID)
	}
	var raw string
	err := db.QueryRowContext(ctx, query, args...).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeState(raw)
}

func loadStateTx(ctx context.Context, tx *sql.Tx, table, appName, userID string) (map[string]any, error) {
	query := `SELECT state FROM ` + table + ` WHERE app_name=?`
	args := []any{appName}
	if userID != "" {
		query += ` AND user_id=?`
		args = append(args, userID)
	}
	var raw string
	err := tx.QueryRowContext(ctx, query, args...).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeState(raw)
}

func saveState(ctx context.Context, tx *sql.Tx, table, appName, userID string, delta map[string]any, now time.Time) (map[string]any, error) {
	current, err := loadStateTx(ctx, tx, table, appName, userID)
	if err != nil {
		return nil, err
	}
	if len(delta) == 0 {
		return current, nil
	}
	maps.Copy(current, delta)
	encoded, err := encodeState(current)
	if err != nil {
		return nil, err
	}
	if userID == "" {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO agent_app_states(app_name,state,update_time) VALUES(?,?,?)
			 ON CONFLICT(app_name) DO UPDATE SET state=excluded.state, update_time=excluded.update_time`,
			appName, encoded, timeutil.ToMillis(now),
		)
	} else {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO agent_user_states(app_name,user_id,state,update_time) VALUES(?,?,?,?)
			 ON CONFLICT(app_name,user_id) DO UPDATE SET state=excluded.state, update_time=excluded.update_time`,
			appName, userID, encoded, timeutil.ToMillis(now),
		)
	}
	return current, err
}

func encodeState(state map[string]any) (string, error) {
	if state == nil {
		state = map[string]any{}
	}
	b, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeState(raw string) (map[string]any, error) {
	out := map[string]any{}
	if raw == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// splitState 与 ADK 的状态前缀约定一致：app:/user: 分别写入共享表，temp: 不持久化。
func splitState(delta map[string]any) (app, user, sess map[string]any) {
	app, user, sess = map[string]any{}, map[string]any{}, map[string]any{}
	for key, value := range delta {
		switch {
		case strings.HasPrefix(key, session.KeyPrefixApp):
			app[strings.TrimPrefix(key, session.KeyPrefixApp)] = value
		case strings.HasPrefix(key, session.KeyPrefixUser):
			user[strings.TrimPrefix(key, session.KeyPrefixUser)] = value
		case strings.HasPrefix(key, session.KeyPrefixTemp):
		default:
			sess[key] = value
		}
	}
	return app, user, sess
}

func mergeState(app, user, sess map[string]any) map[string]any {
	out := make(map[string]any, len(app)+len(user)+len(sess))
	maps.Copy(out, sess)
	for key, value := range app {
		out[session.KeyPrefixApp+key] = value
	}
	for key, value := range user {
		out[session.KeyPrefixUser+key] = value
	}
	return out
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

func trimTempState(event *session.Event) *session.Event {
	copied := *event
	delta := make(map[string]any, len(event.Actions.StateDelta))
	for key, value := range event.Actions.StateDelta {
		if !strings.HasPrefix(key, session.KeyPrefixTemp) {
			delta[key] = value
		}
	}
	copied.Actions = event.Actions
	copied.Actions.StateDelta = delta
	copied.Actions.RequestedToolConfirmations = maps.Clone(event.Actions.RequestedToolConfirmations)
	copied.Actions.RequestedAuthConfigs = maps.Clone(event.Actions.RequestedAuthConfigs)
	return &copied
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
