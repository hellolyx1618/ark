package service_test

import (
	"context"
	"testing"
	"time"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/model"
	"ark/internal/service"
	"ark/internal/store"
)

// appendEvent 往会话里写一条事件，ID 由调用方给（模拟框架给事件 ID）。
func appendEvent(t *testing.T, st *store.Store, ctx context.Context, sessionID, id, invocationID, author, text string, ts time.Time) {
	t.Helper()
	event := &session.Event{
		ID:           id,
		Timestamp:    ts,
		InvocationID: invocationID,
		Author:       author,
		LLMResponse: adkmodel.LLMResponse{
			Content: genai.NewContentFromText(text, genai.RoleModel),
		},
	}
	if err := service.NewSessionService(st).AppendEvent(ctx, mustSession(t, st, ctx, sessionID), event); err != nil {
		t.Fatal(err)
	}
}

func mustSession(t *testing.T, st *store.Store, ctx context.Context, sessionID string) session.Session {
	t.Helper()
	resp, err := service.NewSessionService(st).Get(ctx, &session.GetRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: sessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return resp.Session
}

// TestRecentMessagesMergesOneInvocationIntoOneMessage 锁定 C2 归并：
// 模型先说一句再调工具时，中间文本与最终回答是两条事件，但同属一轮回答，
// 消息列表里必须是一条 assistant 消息，正文是两者按时间拼起来的。
func TestRecentMessagesMergesOneInvocationIntoOneMessage(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()
	created, err := service.NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := created.Session.ID()
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	// 用户提问：与下面两条 assistant 事件同属一个 invocation，但独立成条。
	appendEvent(t, st, ctx, sessionID, "ev-user", "inv-1", "user", "查一下相册", base)
	// 中间文本 + 工具调用。
	appendEvent(t, st, ctx, sessionID, "ev-mixed", "inv-1", "ark_agent", "我先查一下相册", base.Add(time.Second))
	// 最终回答。
	appendEvent(t, st, ctx, sessionID, "ev-final", "inv-1", "ark_agent", "查到了", base.Add(2*time.Second))

	msgs, err := st.Sessions.RecentMessages(ctx, sessionID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("一轮回答应归并成 1 条 assistant 消息，实际 %d 条：%+v", len(msgs), msgs)
	}
	if msgs[0].Role != "user" || msgs[0].Content != "查一下相册" {
		t.Fatalf("用户提问应独立成条：%+v", msgs[0])
	}
	got := msgs[1]
	if got.Role != "assistant" {
		t.Fatalf("第二条应是 assistant：%+v", got)
	}
	if got.Content != "我先查一下相册查到了" {
		t.Fatalf("归并后的正文应是中间文本加最终回答，实际 %q", got.Content)
	}
	// ID 取组内第一个事件：它就是 MsgID 免回查要用的锚点。
	if got.ID != "ev-mixed" {
		t.Fatalf("归并消息的 ID 应取组内第一个事件，实际 %q", got.ID)
	}
	// 时间戳取组内最后一个事件，会话列表才按最近活动排序。
	if !got.CreatedAt.Equal(base.Add(2 * time.Second)) {
		t.Fatalf("归并消息的时间应取组内最后一个事件，实际 %v", got.CreatedAt)
	}
}

// TestRecentMessagesKeepsSeparateInvocationsApart 锁定归并的边界：
// 不同 invocation 的 assistant 事件不能被合成一条。
func TestRecentMessagesKeepsSeparateInvocationsApart(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()
	created, err := service.NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := created.Session.ID()
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	appendEvent(t, st, ctx, sessionID, "ev-a1", "inv-1", "ark_agent", "第一轮", base)
	appendEvent(t, st, ctx, sessionID, "ev-a2", "inv-1", "ark_agent", "第一轮补充", base.Add(time.Second))
	appendEvent(t, st, ctx, sessionID, "ev-b1", "inv-2", "ark_agent", "第二轮", base.Add(2*time.Second))

	msgs, err := st.Sessions.RecentMessages(ctx, sessionID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("两轮回答应是 2 条消息，实际 %d 条：%+v", len(msgs), msgs)
	}
	if msgs[0].Content != "第一轮第一轮补充" || msgs[0].ID != "ev-a1" {
		t.Fatalf("第一轮归并错误：%+v", msgs[0])
	}
	if msgs[1].Content != "第二轮" || msgs[1].ID != "ev-b1" {
		t.Fatalf("第二轮应独立成条：%+v", msgs[1])
	}
}

// TestRecentMessagesKeepsToolCallsFromFirstEvent 锁定工具轨迹的归属：
// 归并后的消息带上工具调用名，供界面渲染工具卡片。
func TestRecentMessagesKeepsToolCallsFromFirstEvent(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()
	created, err := service.NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: model.AgentAppName, UserID: model.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessionID := created.Session.ID()
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	// 中间事件带工具调用。
	mixed := &session.Event{
		ID:           "ev-mixed",
		Timestamp:    base,
		InvocationID: "inv-1",
		Author:       "ark_agent",
		LLMResponse: adkmodel.LLMResponse{
			Content: genai.NewContentFromText("我先查一下", genai.RoleModel),
		},
	}
	mixed.Content.Parts = append(mixed.Content.Parts, &genai.Part{
		FunctionCall: &genai.FunctionCall{ID: "call-1", Name: "search_photos", Args: map[string]any{}},
	})
	if err := service.NewSessionService(st).AppendEvent(ctx, created.Session, mixed); err != nil {
		t.Fatal(err)
	}
	appendEvent(t, st, ctx, sessionID, "ev-final", "inv-1", "ark_agent", "查到了", base.Add(time.Second))

	msgs, err := st.Sessions.RecentMessages(ctx, sessionID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("应归并成 1 条消息，实际 %d 条：%+v", len(msgs), msgs)
	}
	if msgs[0].ToolCalls != `["search_photos"]` {
		t.Fatalf("归并消息应带上工具调用，实际 %q", msgs[0].ToolCalls)
	}
	if msgs[0].Content != "我先查一下查到了" {
		t.Fatalf("归并正文错误：%q", msgs[0].Content)
	}
}
