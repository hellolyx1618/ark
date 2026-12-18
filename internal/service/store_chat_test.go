package service_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/session"

	"ark/internal/model"
	"ark/internal/service"
	"ark/internal/store"
)

func TestSettingsRoundTrip(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if v, err := st.Settings.GetSetting(ctx, "llm.provider"); err != nil || v != "" {
		t.Fatalf("未保存的设置应返回空串：%q, %v", v, err)
	}
	if err := st.Settings.SetSetting(ctx, "llm.provider", "deepseek"); err != nil {
		t.Fatal(err)
	}
	if err := st.Settings.SetSetting(ctx, "llm.provider", "ollama"); err != nil {
		t.Fatal(err)
	}
	v, err := st.Settings.GetSetting(ctx, "llm.provider")
	if err != nil || v != "ollama" {
		t.Fatalf("设置未更新：%q, %v", v, err)
	}
}

// testUUIDContext 返回普通上下文；生成的会话 ID 由 store 统一分配 UUIDv7。
func testUUIDContext() context.Context {
	return context.Background()
}

func assertUUIDv7(t *testing.T, id string) {
	t.Helper()
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.Version() != 7 {
		t.Fatalf("ID 应为 UUIDv7：%q, %v", id, err)
	}
}

func newSession(t *testing.T, st *store.Store, ctx context.Context, title string) string {
	t.Helper()
	resp, err := service.NewSessionService(st).Create(ctx, &session.CreateRequest{
		AppName: model.AgentAppName,
		UserID:  model.AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := resp.Session.ID()
	if err := st.Sessions.SetConversationTitle(ctx, id, title); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestListConversations(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()

	firstID := newSession(t, st, ctx, "第一句提问")
	secondID := newSession(t, st, ctx, "第二句提问")
	assertUUIDv7(t, firstID)
	assertUUIDv7(t, secondID)
	if firstID == secondID {
		t.Fatalf("两个会话 ID 不应相同：%q", firstID)
	}
	convs, err := st.Sessions.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 2 || convs[0].ID != secondID || convs[1].ID != firstID {
		t.Fatalf("会话列表应按最近活动排序：%+v", convs)
	}
}

func TestConversationMessagesRoundTrip(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()

	id := newSession(t, st, ctx, "测试对话")
	assertUUIDv7(t, id)
	if err := st.Sessions.EnsureConversation(ctx, id, "不应覆盖"); err != nil {
		t.Fatal(err)
	}
	userID, err := st.Sessions.AppendMessage(ctx, id, "user", "你好", "")
	if err != nil {
		t.Fatal(err)
	}
	assistantID, err := st.Sessions.AppendMessage(ctx, id, "assistant", "你好呀", `["search_photos"]`)
	if err != nil {
		t.Fatal(err)
	}
	assertUUIDv7(t, userID)
	assertUUIDv7(t, assistantID)
	if userID == assistantID {
		t.Fatalf("两条消息应有不同的事件 ID：%q, %q", userID, assistantID)
	}
	msgs, err := st.Sessions.RecentMessages(ctx, id, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Content != "你好" || msgs[1].Content != "你好呀" {
		t.Fatalf("消息顺序或内容错误：%+v", msgs)
	}
	if msgs[0].ConvID != id || msgs[1].ConvID != id {
		t.Fatalf("消息没有关联到 ADK 会话 ID：%+v", msgs)
	}
	if msgs[1].ToolCalls != `["search_photos"]` {
		t.Fatalf("工具调用没有落库：%q", msgs[1].ToolCalls)
	}
	convs, err := st.Sessions.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 1 || convs[0].Title != "测试对话" {
		t.Fatalf("EnsureConversation 不应覆盖已有标题：%+v", convs)
	}
}
