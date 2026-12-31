package service_test

import (
	"strings"
	"testing"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/session/sessiontestsuite"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
)

func TestSessionServiceConformance(t *testing.T) {
	sessiontestsuite.RunServiceTests(t, sessiontestsuite.SuiteOptions{
		SupportsUserProvidedSessionID: true,
		ProvidesServerAssignedEventID: true,
	}, func(t *testing.T) session.Service {
		st, err := store.InitAt(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return service.NewSessionService(st)
	})
}

func tableColumns(t *testing.T, st *store.Store, table string) map[string]bool {
	t.Helper()
	rows, err := st.DB().Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			t.Fatal(err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return columns
}

func tablePrimaryKeys(t *testing.T, st *store.Store, table string) []string {
	t.Helper()
	rows, err := st.DB().Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			t.Fatal(err)
		}
		if pk > 0 {
			keys = append(keys, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return keys
}

type indexColumn struct {
	name string
	desc int
}

func indexColumns(t *testing.T, st *store.Store, index string) []indexColumn {
	t.Helper()
	rows, err := st.DB().Query(`SELECT name, "desc" FROM pragma_index_xinfo(?) WHERE key = 1 ORDER BY seqno`, index)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var columns []indexColumn
	for rows.Next() {
		var column indexColumn
		if err := rows.Scan(&column.name, &column.desc); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return columns
}

func assertAgentIndexes(t *testing.T, st *store.Store) {
	t.Helper()

	var count int
	if err := st.DB().QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, "idx_agent_sessions_update",
	).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Error("本地单用户助手不应保留 idx_agent_sessions_update")
	}

	got := indexColumns(t, st, "idx_agent_events_lookup")
	want := []indexColumn{
		{name: "session_id", desc: 0},
		{name: "timestamp", desc: 1},
		{name: "id", desc: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("idx_agent_events_lookup 列数错误：got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("idx_agent_events_lookup 第 %d 列错误：got %v, want %v", i+1, got[i], want[i])
		}
	}
}

func TestAgentIndexes(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	assertAgentIndexes(t, st)
}

func TestADKSessionTablesAlignWithADK(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// schema 中的四张表：sessions / events / app_states / user_states。
	cases := []struct {
		table string
		want  []string
	}{
		{
			"agent_sessions",
			[]string{"app_name", "user_id", "id", "state", "create_time", "update_time"},
		},
		{
			"agent_app_states",
			[]string{"app_name", "state", "update_time"},
		},
		{
			"agent_user_states",
			[]string{"app_name", "user_id", "state", "update_time"},
		},
		{
			"agent_events",
			[]string{
				"app_name", "user_id", "session_id", "id", "invocation_id", "author", "actions",
				"long_running_tool_ids_json", "routes_json", "output_json", "node_info_json",
				"requested_input_json", "branch", "isolation_scope", "timestamp", "content",
				"grounding_metadata", "custom_metadata", "usage_metadata", "citation_metadata",
				"input_transcription", "output_transcription", "cache_metadata", "partial",
				"turn_complete", "error_code", "error_message", "interrupted",
			},
		},
	}
	for _, tc := range cases {
		columns := tableColumns(t, st, tc.table)
		for _, name := range tc.want {
			if !columns[name] {
				t.Errorf("%s 缺少 ADK 标准列 %q", tc.table, name)
			}
		}
	}

	for _, table := range []string{"agent_sessions", "agent_events"} {
		keys := tablePrimaryKeys(t, st, table)
		if len(keys) != 1 || keys[0] != "id" {
			t.Errorf("%s 主键应只有 id，实际 %v", table, keys)
		}
	}

	fkRows, err := st.DB().Query(`PRAGMA foreign_key_list(agent_events)`)
	if err != nil {
		t.Fatal(err)
	}
	if fkRows.Next() {
		t.Error("agent_events 不应有数据库外键，级联删除由代码处理")
	}
	fkRows.Close()

	// Ark 只保留 content_text 作为消息列表的正文投影。
	events := tableColumns(t, st, "agent_events")
	if !events["content_text"] {
		t.Error("agent_events 缺少 Ark 扩展列 content_text")
	}
	for _, name := range []string{"seq", "role", "tool_calls", "payload"} {
		if events[name] {
			t.Errorf("agent_events 不应保留冗余列 %q", name)
		}
	}
	sessions := tableColumns(t, st, "agent_sessions")
	if !sessions["title"] {
		t.Error("agent_sessions 缺少 Ark 扩展列 title")
	}
}

func TestAgentEventsCascadeDelete(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()

	created, err := service.NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: domain.AgentAppName,
		UserID:  domain.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewSessionService(st)
	if err := svc.AppendEvent(ctx, created.Session, &session.Event{
		ID:           "ev-cascade",
		Timestamp:    time.Now().UTC(),
		Author:       "user",
		InvocationID: "inv-cascade",
		LLMResponse: adkmodel.LLMResponse{
			Content: genai.NewContentFromText("你好", genai.RoleModel),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, &session.DeleteRequest{
		AppName:   domain.AgentAppName,
		UserID:    domain.AgentUserID,
		SessionID: created.Session.ID(),
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_events WHERE session_id=?`, created.Session.ID()).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("删除会话后事件应被清理，实际还有 %d 条", count)
	}
}

func TestAppendEventKeepsCallerIDAndFillsMissingOne(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()

	created, err := service.NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: domain.AgentAppName,
		UserID:  domain.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 框架内 partial 事件与完成它的那次响应共享同一个 ID；保留它，配对才成立。
	// partial 不落库，所以库里只会留下 final 那一条，主键不会冲突。
	shared := "shared-event-id"
	partial := &session.Event{
		ID:           shared,
		Timestamp:    time.Now().UTC(),
		InvocationID: "inv-shared",
		Author:       "ark_agent",
		LLMResponse: adkmodel.LLMResponse{
			Content: genai.NewContentFromText("增量", genai.RoleModel),
			Partial: true,
		},
	}
	if err := service.NewSessionService(st).AppendEvent(ctx, created.Session, partial); err != nil {
		t.Fatal(err)
	}
	final := &session.Event{
		ID:           shared,
		Timestamp:    time.Now().UTC(),
		InvocationID: "inv-shared",
		Author:       "ark_agent",
		LLMResponse: adkmodel.LLMResponse{
			Content: genai.NewContentFromText("共享 ID 的事件", genai.RoleModel),
		},
	}
	if err := service.NewSessionService(st).AppendEvent(ctx, created.Session, final); err != nil {
		t.Fatal(err)
	}
	if final.ID != shared {
		t.Fatalf("事件 ID 应原样保留，实际 %q", final.ID)
	}
	var sharedCount int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_events WHERE id=?`, shared).Scan(&sharedCount); err != nil {
		t.Fatal(err)
	}
	if sharedCount != 1 {
		t.Fatalf("partial 不应落库，同一 ID 应只留一行，实际 %d 行", sharedCount)
	}

	// 事件没有 ID 时才补一个 UUIDv7。
	empty := &session.Event{
		Timestamp:    time.Now().UTC(),
		InvocationID: "inv-empty",
		Author:       "ark_agent",
		LLMResponse: adkmodel.LLMResponse{
			Content: genai.NewContentFromText("没有 ID 的事件", genai.RoleModel),
		},
	}
	if err := service.NewSessionService(st).AppendEvent(ctx, created.Session, empty); err != nil {
		t.Fatal(err)
	}
	if empty.ID == "" {
		t.Fatal("没有 ID 的事件应补一个 ID")
	}
	assertUUIDv7(t, empty.ID)
}

func TestAppendEventFillsADKColumns(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()

	created, err := service.NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: domain.AgentAppName,
		UserID:  domain.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	event := &session.Event{
		ID:                 "event-standard-columns",
		Timestamp:          time.Date(2026, 12, 11, 10, 30, 0, 123456000, time.UTC),
		InvocationID:       "inv-1",
		Author:             "ark_memory_agent",
		Branch:             "agent_1",
		IsolationScope:     "scope-1",
		LongRunningToolIDs: []string{"tool-1"},
		Routes:             []string{"route-1"},
		Output:             map[string]any{"ok": true},
		NodeInfo:           &session.NodeInfo{Path: "root@run-1", MessageAsOutput: true, OutputFor: []string{"root"}},
		Actions: session.EventActions{StateDelta: map[string]any{
			"app:key":  "keep",
			"temp:key": "drop",
		}},
		LLMResponse: adkmodel.LLMResponse{
			Content:        genai.NewContentFromText("标准列测试", genai.RoleModel),
			CustomMetadata: map[string]any{"source": "test"},
			Partial:        false,
			TurnComplete:   true,
			Interrupted:    true,
			ErrorCode:      "E1",
			ErrorMessage:   "boom",
		},
	}
	if err := service.NewSessionService(st).AppendEvent(ctx, created.Session, event); err != nil {
		t.Fatal(err)
	}
	// 沿用框架给的 ID：adk-go 官方的 session service 同样保留调用方的 ID，
	// 而框架内 partial 与完成它的那次响应共享同一 ID，改写会破坏配对。
	if event.ID != "event-standard-columns" {
		t.Fatalf("事件 ID 应保留调用方给的值，实际 %q", event.ID)
	}

	var invocationID, author, branch, isolationScope string
	var actions []byte
	var longRunning, routes, output, nodeInfo, content, custom string
	var partial, turnComplete, interrupted int
	var errorCode, errorMessage, contentText string
	if err := st.DB().QueryRow(`SELECT
		invocation_id, author, branch, isolation_scope, actions,
		long_running_tool_ids_json, routes_json, output_json, node_info_json,
		content, custom_metadata, partial, turn_complete, error_code, error_message, interrupted,
		content_text
		FROM agent_events WHERE id=?`, event.ID).Scan(
		&invocationID, &author, &branch, &isolationScope, &actions,
		&longRunning, &routes, &output, &nodeInfo,
		&content, &custom, &partial, &turnComplete, &errorCode, &errorMessage, &interrupted,
		&contentText,
	); err != nil {
		t.Fatal(err)
	}
	if invocationID != "inv-1" || author != "ark_memory_agent" || branch != "agent_1" || isolationScope != "scope-1" {
		t.Errorf("身份与分支字段没有落库：%q %q %q %q", invocationID, author, branch, isolationScope)
	}
	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{"longRunning", longRunning, `["tool-1"]`},
		{"routes", routes, `["route-1"]`},
		{"output", output, `{"ok":true}`},
		{"custom", custom, `{"source":"test"}`},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q，期望 %q", tc.name, tc.got, tc.want)
		}
	}
	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{"actions", string(actions), `"app:key"`},
		{"nodeInfo", nodeInfo, `root@run-1`},
		{"content", content, "标准列测试"},
	} {
		if !strings.Contains(tc.got, tc.want) {
			t.Errorf("%s 没有包含 %q：%s", tc.name, tc.want, tc.got)
		}
	}
	if strings.Contains(string(actions), "temp:key") {
		t.Error("temp: 状态不应落库")
	}
	if partial != 0 || turnComplete != 1 || interrupted != 1 || errorCode != "E1" || errorMessage != "boom" {
		t.Errorf("结束状态字段没有落库：partial=%d turnComplete=%d interrupted=%d error=%q/%q",
			partial, turnComplete, interrupted, errorCode, errorMessage)
	}
	if contentText != "标准列测试" {
		t.Errorf("content_text 不正确：%q", contentText)
	}

	snap, err := service.NewSessionService(st).Get(ctx, &session.GetRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: created.Session.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	events := snap.Session.Events()
	if events.Len() != 1 {
		t.Fatalf("应从标准列恢复 1 个事件，实际 %d", events.Len())
	}
	got := events.At(0)
	if got.ID != event.ID || got.InvocationID != "inv-1" || got.Author != "ark_memory_agent" ||
		got.Branch != "agent_1" || got.IsolationScope != "scope-1" {
		t.Errorf("事件身份字段恢复不正确：%+v", got)
	}
	if got.LLMResponse.Content == nil || len(got.LLMResponse.Content.Parts) == 0 ||
		got.LLMResponse.Content.Parts[0].Text != "标准列测试" {
		t.Errorf("事件正文恢复不正确：%+v", got.LLMResponse.Content)
	}
	if len(got.LongRunningToolIDs) != 1 || got.LongRunningToolIDs[0] != "tool-1" ||
		len(got.Routes) != 1 || got.Routes[0] != "route-1" {
		t.Errorf("工具与路由字段恢复不正确：%+v", got)
	}
	if !got.TurnComplete || !got.Interrupted || got.ErrorCode != "E1" || got.ErrorMessage != "boom" {
		t.Errorf("结束状态字段恢复不正确：%+v", got.LLMResponse)
	}
}

func TestAgentEventsOrderByTimestampThenID(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()
	created, err := service.NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: domain.AgentAppName,
		UserID:  domain.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}

	ts := time.Date(2026, 12, 11, 10, 30, 0, 123456000, time.UTC)
	for _, author := range []string{"first", "second"} {
		event := &session.Event{
			Timestamp:    ts,
			Author:       author,
			InvocationID: "inv-order",
			LLMResponse: adkmodel.LLMResponse{
				Content: genai.NewContentFromText(author, genai.RoleModel),
			},
		}
		if err := service.NewSessionService(st).AppendEvent(ctx, created.Session, event); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := service.NewSessionService(st).Get(ctx, &session.GetRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: created.Session.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	events := snap.Session.Events()
	if events.Len() != 2 {
		t.Fatalf("应有 2 个事件，实际 %d", events.Len())
	}
	if events.At(0).ID >= events.At(1).ID {
		t.Errorf("同一时间戳下应按 id 升序恢复：%q, %q", events.At(0).ID, events.At(1).ID)
	}
}

// TestAgentEventTimestampsAreUTCMillis 锁定事件时间列存整数毫秒：
// 带 +08 时区的时间写入后是同一绝对时刻，回读为 UTC；按时间的 >= 过滤走整数比较。
func TestAgentEventTimestampsAreUTCMillis(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()
	svc := service.NewSessionService(st)
	created, err := svc.Create(ctx, &session.CreateRequest{
		AppName: domain.AgentAppName,
		UserID:  domain.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}

	zone := time.FixedZone("UTC+8", 8*3600)
	base := time.Now().UTC().Truncate(time.Second).Add(time.Minute + 123*time.Millisecond)
	ts1, ts2 := base.In(zone), base.Add(time.Second).In(zone)
	for i, ts := range []time.Time{ts1, ts2} {
		event := &session.Event{
			ID:           []string{"ev-time-0", "ev-time-1"}[i],
			Timestamp:    ts,
			Author:       "ark_agent",
			InvocationID: "inv-time",
			LLMResponse: adkmodel.LLMResponse{
				Content: genai.NewContentFromText("时间测试", genai.RoleModel),
			},
		}
		if err := svc.AppendEvent(ctx, created.Session, event); err != nil {
			t.Fatal(err)
		}
	}

	var storedType string
	var stored int64
	if err := st.DB().QueryRow(`SELECT typeof(timestamp), timestamp FROM agent_events WHERE id=?`, "ev-time-0").Scan(&storedType, &stored); err != nil {
		t.Fatal(err)
	}
	if storedType != "integer" || stored != ts1.UnixMilli() {
		t.Fatalf("timestamp 应存为整数 %d，实际 %q %d", ts1.UnixMilli(), storedType, stored)
	}

	all, err := svc.Get(ctx, &session.GetRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: created.Session.ID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	events := all.Session.Events()
	if events.Len() != 2 || !events.At(0).Timestamp.Equal(ts1) || !events.At(0).Timestamp.Equal(base) {
		t.Fatalf("回读时间应等于写入的绝对时刻 %v，实际 %v", ts1, events.At(0).Timestamp)
	}
	if events.At(0).Timestamp.Location() != time.UTC {
		t.Errorf("回读时间应位于 UTC，实际 %v", events.At(0).Timestamp.Location())
	}

	// After 为带时区的 ts2，库里存的是 UTC 毫秒整数：只有 >= ts2 的事件应被返回。
	after, err := svc.Get(ctx, &session.GetRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: created.Session.ID(),
		After: ts2,
	})
	if err != nil {
		t.Fatal(err)
	}
	filtered := after.Session.Events()
	if filtered.Len() != 1 || filtered.At(0).ID != "ev-time-1" {
		t.Fatalf("After 过滤应只返回 ev-time-1，实际 %d 条", filtered.Len())
	}
}
