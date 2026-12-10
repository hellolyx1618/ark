package store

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

	"google.golang.org/adk/v2/platform"
	"google.golang.org/adk/v2/session"
)

// AgentAppName 与 AgentUserID 是本机桌面应用传给 ADK session.Service 的固定标识。
const (
	AgentAppName = "ark"
	AgentUserID  = "local"
)

// SessionService 返回基于当前 SQLite 连接的 ADK session.Service。
// 事件、状态和会话元数据都落在 agent_* 表里，不再引入 GORM 或第二套数据库。
func (s *Store) SessionService() session.Service {
	return &adkSessionService{db: s.db}
}

type adkSessionService struct {
	db *sql.DB
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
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

// Create 新建会话。SessionID 为空时交由 ADK 的 platform 生成。
func (s *adkSessionService) Create(ctx context.Context, req *session.CreateRequest) (*session.CreateResponse, error) {
	if req == nil || req.AppName == "" || req.UserID == "" {
		return nil, fmt.Errorf("app_name 与 user_id 不能为空")
	}
	id := req.SessionID
	if id == "" {
		id = platform.NewUUID(ctx)
	}
	now := platform.Now(ctx).UTC().Truncate(time.Microsecond)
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
		req.AppName, req.UserID, id, "", stateJSON, now, now,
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
	var updated time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT state, update_time FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		req.AppName, req.UserID, req.SessionID,
	).Scan(&stateJSON, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %q", session.ErrNotFound, req.SessionID)
	}
	if err != nil {
		return nil, err
	}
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
		query := `SELECT payload FROM agent_events WHERE app_name=? AND user_id=? AND session_id=?`
		args := []any{req.AppName, req.UserID, req.SessionID}
		if !req.After.IsZero() {
			query += ` AND timestamp >= ?`
			args = append(args, req.After)
		}
		query += ` ORDER BY timestamp DESC, seq DESC`
		if req.NumRecentEvents > 0 {
			query += ` LIMIT ?`
			args = append(args, req.NumRecentEvents)
		}
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		var payloads []string
		for rows.Next() {
			var payload string
			if err := rows.Scan(&payload); err != nil {
				rows.Close()
				return nil, err
			}
			payloads = append(payloads, payload)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		events = make([]*session.Event, 0, len(payloads))
		for i := len(payloads) - 1; i >= 0; i-- {
			var event session.Event
			if err := json.Unmarshal([]byte(payloads[i]), &event); err != nil {
				return nil, fmt.Errorf("解码会话事件失败：%w", err)
			}
			events = append(events, &event)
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
		if err := rows.Scan(&r.userID, &r.id, &r.stateJSON, &r.updated); err != nil {
			rows.Close()
			return nil, err
		}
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
	if event.ID == "" {
		event.ID = platform.NewUUID(ctx)
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = platform.Now(ctx)
	}
	event.Timestamp = event.Timestamp.UTC().Truncate(time.Microsecond)

	// temp: 键只在当前会话内可见，不写入数据库，也不随事件持久化。
	sess.mu.Lock()
	for key, value := range event.Actions.StateDelta {
		if strings.HasPrefix(key, session.KeyPrefixTemp) {
			sess.state[key] = value
		}
	}
	sess.mu.Unlock()

	stored := trimTempState(event)
	payload, err := json.Marshal(stored)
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
	var updated time.Time
	if err := tx.QueryRowContext(ctx,
		`SELECT state, update_time FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		sess.appName, sess.userID, sess.id,
	).Scan(&stateJSON, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %q, cannot apply event", session.ErrNotFound, sess.id)
		}
		return err
	}
	if storedUpdate := updated.UnixMicro(); storedUpdate > sess.LastUpdateTime().UnixMicro() {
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
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO agent_events(app_name,user_id,session_id,event_id,role,content,tool_calls,timestamp,payload)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		sess.appName, sess.userID, sess.id, stored.ID,
		eventRole(stored), eventText(stored), eventToolCalls(stored), event.Timestamp, string(payload),
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE agent_sessions SET state=?, update_time=? WHERE app_name=? AND user_id=? AND id=?`,
		stateJSON, event.Timestamp, sess.appName, sess.userID, sess.id,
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

func loadState(ctx context.Context, q queryer, table, appName, userID string) (map[string]any, error) {
	query := `SELECT state FROM ` + table + ` WHERE app_name=?`
	args := []any{appName}
	if userID != "" {
		query += ` AND user_id=?`
		args = append(args, userID)
	}
	var raw string
	err := q.QueryRowContext(ctx, query, args...).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeState(raw)
}

func saveState(ctx context.Context, tx *sql.Tx, table, appName, userID string, delta map[string]any, now time.Time) (map[string]any, error) {
	current, err := loadState(ctx, tx, table, appName, userID)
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
			appName, encoded, now,
		)
	} else {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO agent_user_states(app_name,user_id,state,update_time) VALUES(?,?,?,?)
			 ON CONFLICT(app_name,user_id) DO UPDATE SET state=excluded.state, update_time=excluded.update_time`,
			appName, userID, encoded, now,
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
	copied.Actions.ArtifactDelta = maps.Clone(event.Actions.ArtifactDelta)
	copied.Actions.RequestedToolConfirmations = maps.Clone(event.Actions.RequestedToolConfirmations)
	copied.Actions.RequestedAuthConfigs = maps.Clone(event.Actions.RequestedAuthConfigs)
	return &copied
}

func eventRole(event *session.Event) string {
	if event.Author == "user" {
		return "user"
	}
	return "assistant"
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

func eventToolCalls(event *session.Event) string {
	var names []string
	if event.Content != nil {
		for _, part := range event.Content.Parts {
			if part == nil {
				continue
			}
			if part.FunctionCall != nil {
				names = append(names, part.FunctionCall.Name)
			}
			if part.FunctionResponse != nil {
				names = append(names, part.FunctionResponse.Name)
			}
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
