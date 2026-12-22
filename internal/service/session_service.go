package service

import (
	"context"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/adk/v2/platform"
	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/idutil"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/timeutil"
)

// NewSessionService 返回基于当前 SQLite 连接的 ADK session.Service。
// 事件、状态和会话元数据都落在 agent_* 表里，不再引入 GORM 或第二套数据库。
// 数据访问全部交给 SessionStore，对话运行器可以直接依赖返回的 ADKSessionService。
func NewSessionService(st *store.Store) *ADKSessionService {
	return &ADKSessionService{sessions: st.Sessions}
}

// ADKSessionService 是基于 SessionStore 的 ADK session.Service 实现。
type ADKSessionService struct {
	sessions *store.SessionStore
}

var _ session.Service = (*ADKSessionService)(nil)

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
func (s *ADKSessionService) Create(ctx context.Context, req *session.CreateRequest) (*session.CreateResponse, error) {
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
	state, err := s.sessions.CreateSession(ctx, req.AppName, req.UserID, id, req.State, now)
	if err != nil {
		return nil, err
	}
	return &session.CreateResponse{Session: &adkSession{
		appName:   req.AppName,
		userID:    req.UserID,
		id:        id,
		state:     state.Merged(),
		updatedAt: now,
	}}, nil
}

// Get 读取会话、状态和按时间过滤后的事件。
func (s *ADKSessionService) Get(ctx context.Context, req *session.GetRequest) (*session.GetResponse, error) {
	if req == nil || req.AppName == "" || req.UserID == "" || req.SessionID == "" {
		return nil, fmt.Errorf("app_name、user_id、session_id 不能为空")
	}
	record, err := s.sessions.GetSession(ctx, req.AppName, req.UserID, req.SessionID)
	if err != nil {
		return nil, err
	}
	var events []*session.Event
	if !req.ExcludeEvents {
		events, err = s.sessions.ListSessionEvents(ctx, req.AppName, req.UserID, req.SessionID, req.After, req.NumRecentEvents)
		if err != nil {
			return nil, err
		}
	}
	return &session.GetResponse{Session: &adkSession{
		appName:   req.AppName,
		userID:    req.UserID,
		id:        req.SessionID,
		state:     record.State.Merged(),
		events:    events,
		updatedAt: record.UpdatedAt,
	}}, nil
}

// List 按最近更新时间升序列出会话，与 ADK 的约定一致。
func (s *ADKSessionService) List(ctx context.Context, req *session.ListRequest) (*session.ListResponse, error) {
	if req == nil || req.AppName == "" {
		return nil, fmt.Errorf("app_name 不能为空")
	}
	records, err := s.sessions.ListSessions(ctx, req.AppName, req.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]session.Session, 0, len(records))
	for i := range records {
		record := &records[i]
		out = append(out, &adkSession{
			appName:   record.AppName,
			userID:    record.UserID,
			id:        record.ID,
			state:     record.State.Merged(),
			updatedAt: record.UpdatedAt,
		})
	}
	return &session.ListResponse{Sessions: out}, nil
}

// Delete 删除会话及其事件；不存在的会话按 ADK 约定视为成功。
func (s *ADKSessionService) Delete(ctx context.Context, req *session.DeleteRequest) error {
	if req == nil || req.AppName == "" || req.UserID == "" || req.SessionID == "" {
		return fmt.Errorf("app_name、user_id、session_id 不能为空")
	}
	return s.sessions.DeleteSession(ctx, req.AppName, req.UserID, req.SessionID)
}

// AppendEvent 持久化一个完整事件，并应用它的状态增量。
func (s *ADKSessionService) AppendEvent(ctx context.Context, curSession session.Session, event *session.Event) error {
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
	delta, err := s.sessions.AppendSessionEvent(ctx, sess.appName, sess.userID, sess.id, stored, sess.LastUpdateTime())
	if err != nil {
		return err
	}

	sess.mu.Lock()
	for key, value := range delta.App {
		sess.state[session.KeyPrefixApp+key] = value
	}
	for key, value := range delta.User {
		sess.state[session.KeyPrefixUser+key] = value
	}
	maps.Copy(sess.state, delta.Session)
	sess.events = append(sess.events, stored)
	sess.updatedAt = event.Timestamp
	sess.mu.Unlock()
	return nil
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
