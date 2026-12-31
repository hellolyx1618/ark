package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/utils"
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
		title, domain.AgentAppName, domain.AgentUserID, id)
	return err
}

// ListConversations 按最近活动顺序返回会话。
func (s *SessionStore) ListConversations(ctx context.Context) ([]domain.Conversation, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, title, create_time, update_time FROM agent_sessions
		 WHERE app_name=? AND user_id=? ORDER BY update_time DESC, id DESC`,
		domain.AgentAppName, domain.AgentUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Conversation
	for rows.Next() {
		var c domain.Conversation
		var createdAt, updatedAt int64
		if err := rows.Scan(&c.ID, &c.Title, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		c.CreatedAt = utils.FromMillis(createdAt)
		c.UpdatedAt = utils.FromMillis(updatedAt)
		out = append(out, c)
	}
	return out, rows.Err()
}

// SessionState 是 ADK 约定下的 app / user / session 三级状态，键都不带前缀。
type SessionState struct {
	App     map[string]any
	User    map[string]any
	Session map[string]any
}

// Merged 返回 session.State 使用的扁平视图：会话级键保持原样，app/user 级键带前缀。
func (s SessionState) Merged() map[string]any {
	out := make(map[string]any, len(s.App)+len(s.User)+len(s.Session))
	maps.Copy(out, s.Session)
	for key, value := range s.App {
		out[session.KeyPrefixApp+key] = value
	}
	for key, value := range s.User {
		out[session.KeyPrefixUser+key] = value
	}
	return out
}

// SessionStateDelta 是一次事件带来的 app / user / session 三级状态增量，键都不带前缀。
type SessionStateDelta struct {
	App     map[string]any
	User    map[string]any
	Session map[string]any
}

// SessionRecord 是一条已落库的会话：元数据、三级状态与最近更新时间。
type SessionRecord struct {
	AppName   string
	UserID    string
	ID        string
	State     SessionState
	UpdatedAt time.Time
}

// CreateSession 新建会话。stateDelta 使用 ADK 的扁平键约定：app:/user: 前缀分别
// 写入共享状态表，temp: 不落库。返回值是合并后的三级状态。
func (s *SessionStore) CreateSession(ctx context.Context, appName, userID, sessionID string, stateDelta map[string]any, now time.Time) (SessionState, error) {
	appDelta, userDelta, sessionState := splitSessionState(stateDelta)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SessionState{}, err
	}
	defer tx.Rollback()

	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		appName, userID, sessionID,
	).Scan(&count); err != nil {
		return SessionState{}, err
	}
	if count > 0 {
		return SessionState{}, fmt.Errorf("session %s already exists", sessionID)
	}

	appState, err := saveState(ctx, tx, "agent_app_states", appName, "", appDelta, now)
	if err != nil {
		return SessionState{}, err
	}
	userState, err := saveState(ctx, tx, "agent_user_states", appName, userID, userDelta, now)
	if err != nil {
		return SessionState{}, err
	}
	stateJSON, err := encodeState(sessionState)
	if err != nil {
		return SessionState{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO agent_sessions(app_name,user_id,id,title,state,create_time,update_time) VALUES(?,?,?,?,?,?,?)`,
		appName, userID, sessionID, "", stateJSON, now.UnixMilli(), now.UnixMilli(),
	); err != nil {
		return SessionState{}, err
	}
	if err := tx.Commit(); err != nil {
		return SessionState{}, err
	}
	return SessionState{App: appState, User: userState, Session: sessionState}, nil
}

// GetSession 读取会话元数据与三级状态；缺失时返回包裹 session.ErrNotFound 的错误。
func (s *SessionStore) GetSession(ctx context.Context, appName, userID, sessionID string) (*SessionRecord, error) {
	var stateJSON string
	var updatedMS int64
	err := s.db.QueryRowContext(ctx,
		`SELECT state, update_time FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		appName, userID, sessionID,
	).Scan(&stateJSON, &updatedMS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %q", session.ErrNotFound, sessionID)
	}
	if err != nil {
		return nil, err
	}
	sessionState, err := decodeState(stateJSON)
	if err != nil {
		return nil, err
	}
	appState, err := loadState(ctx, s.db, "agent_app_states", appName, "")
	if err != nil {
		return nil, err
	}
	userState, err := loadState(ctx, s.db, "agent_user_states", appName, userID)
	if err != nil {
		return nil, err
	}
	return &SessionRecord{
		AppName:   appName,
		UserID:    userID,
		ID:        sessionID,
		State:     SessionState{App: appState, User: userState, Session: sessionState},
		UpdatedAt: utils.FromMillis(updatedMS),
	}, nil
}

// ListSessions 按最近更新时间升序列出会话，同时间按 user_id、id 排序，与 ADK 约定一致。
func (s *SessionStore) ListSessions(ctx context.Context, appName, userID string) ([]SessionRecord, error) {
	query := `SELECT user_id, id, state, update_time FROM agent_sessions WHERE app_name=?`
	args := []any{appName}
	if userID != "" {
		query += ` AND user_id=?`
		args = append(args, userID)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var found []SessionRecord
	for rows.Next() {
		var r SessionRecord
		var stateJSON string
		var updatedMS int64
		if err := rows.Scan(&r.UserID, &r.ID, &stateJSON, &updatedMS); err != nil {
			rows.Close()
			return nil, err
		}
		sessionState, err := decodeState(stateJSON)
		if err != nil {
			rows.Close()
			return nil, err
		}
		r.AppName = appName
		r.State.Session = sessionState
		r.UpdatedAt = utils.FromMillis(updatedMS)
		found = append(found, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	slices.SortStableFunc(found, func(a, b SessionRecord) int {
		if c := a.UpdatedAt.Compare(b.UpdatedAt); c != 0 {
			return c
		}
		if c := strings.Compare(a.UserID, b.UserID); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	appState, err := loadState(ctx, s.db, "agent_app_states", appName, "")
	if err != nil {
		return nil, err
	}
	for i := range found {
		userState, err := loadState(ctx, s.db, "agent_user_states", appName, found[i].UserID)
		if err != nil {
			return nil, err
		}
		found[i].State.App = appState
		found[i].State.User = userState
	}
	return found, nil
}

// DeleteSession 删除会话及其事件；不存在的会话视为成功。
func (s *SessionStore) DeleteSession(ctx context.Context, appName, userID, sessionID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM agent_events WHERE app_name=? AND user_id=? AND session_id=?`,
		appName, userID, sessionID,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		appName, userID, sessionID,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// AppendSessionEvent 在一个事务里持久化事件、合并状态增量并推进会话更新时间。
// event 的 temp: 状态键由调用方先行剔除；before 是调用方持有的会话更新时间，
// 数据库里的时间更晚时拒绝写入，避免迟到事件覆盖新状态。返回值是本次事件携带的
// 三级状态增量，调用方用它同步内存中的 session 状态。
func (s *SessionStore) AppendSessionEvent(ctx context.Context, appName, userID, sessionID string, event *session.Event, before time.Time) (SessionStateDelta, error) {
	values, err := eventInsertArgs(appName, userID, sessionID, event)
	if err != nil {
		return SessionStateDelta{}, err
	}
	appDelta, userDelta, sessionDelta := splitSessionState(event.Actions.StateDelta)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SessionStateDelta{}, err
	}
	defer tx.Rollback()
	var stateJSON string
	var updatedMS int64
	if err := tx.QueryRowContext(ctx,
		`SELECT state, update_time FROM agent_sessions WHERE app_name=? AND user_id=? AND id=?`,
		appName, userID, sessionID,
	).Scan(&stateJSON, &updatedMS); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SessionStateDelta{}, fmt.Errorf("%w: %q, cannot apply event", session.ErrNotFound, sessionID)
		}
		return SessionStateDelta{}, err
	}
	updated := utils.FromMillis(updatedMS)
	if storedUpdate := updated.UnixMilli(); storedUpdate > before.UnixMilli() {
		return SessionStateDelta{}, fmt.Errorf("stale session: request %s older than database %s", before, updated)
	}
	if _, err := saveState(ctx, tx, "agent_app_states", appName, "", appDelta, event.Timestamp); err != nil {
		return SessionStateDelta{}, err
	}
	if _, err := saveState(ctx, tx, "agent_user_states", appName, userID, userDelta, event.Timestamp); err != nil {
		return SessionStateDelta{}, err
	}
	currentState, err := decodeState(stateJSON)
	if err != nil {
		return SessionStateDelta{}, err
	}
	maps.Copy(currentState, sessionDelta)
	stateJSON, err = encodeState(currentState)
	if err != nil {
		return SessionStateDelta{}, err
	}
	if _, err := tx.ExecContext(ctx, eventInsertSQL, values...); err != nil {
		return SessionStateDelta{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE agent_sessions SET state=?, update_time=? WHERE app_name=? AND user_id=? AND id=?`,
		stateJSON, utils.ToMillis(event.Timestamp), appName, userID, sessionID,
	); err != nil {
		return SessionStateDelta{}, err
	}
	if err := tx.Commit(); err != nil {
		return SessionStateDelta{}, err
	}
	return SessionStateDelta{App: appDelta, User: userDelta, Session: sessionDelta}, nil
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
			appName, encoded, utils.ToMillis(now),
		)
	} else {
		_, err = tx.ExecContext(ctx,
			`INSERT INTO agent_user_states(app_name,user_id,state,update_time) VALUES(?,?,?,?)
			 ON CONFLICT(app_name,user_id) DO UPDATE SET state=excluded.state, update_time=excluded.update_time`,
			appName, userID, encoded, utils.ToMillis(now),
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

// splitSessionState 与 ADK 的状态前缀约定一致：app:/user: 分别写入共享表，temp: 不持久化。
func splitSessionState(delta map[string]any) (app, user, sess map[string]any) {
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
