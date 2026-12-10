package store

import (
	"context"
	"fmt"
	"testing"

	"google.golang.org/adk/v2/platform"
	"google.golang.org/adk/v2/session"
)

func TestSettingsRoundTrip(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if v, err := st.GetSetting(ctx, "llm.provider"); err != nil || v != "" {
		t.Fatalf("未保存的设置应返回空串：%q, %v", v, err)
	}
	if err := st.SetSetting(ctx, "llm.provider", "deepseek"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, "llm.provider", "ollama"); err != nil {
		t.Fatal(err)
	}
	v, err := st.GetSetting(ctx, "llm.provider")
	if err != nil || v != "ollama" {
		t.Fatalf("设置未更新：%q, %v", v, err)
	}
}

// testUUIDContext 用 ADK 的 provider 生成可预期的 ID，验证会话 ID 确实来自 ADK。
func testUUIDContext() context.Context {
	n := 0
	return platform.WithUUIDProvider(context.Background(), func() string {
		n++
		return fmt.Sprintf("adk-uuid-%d", n)
	})
}

func newSession(t *testing.T, st *Store, ctx context.Context, title string) string {
	t.Helper()
	resp, err := st.SessionService().Create(ctx, &session.CreateRequest{
		AppName: AgentAppName,
		UserID:  AgentUserID,
	})
	if err != nil {
		t.Fatal(err)
	}
	id := resp.Session.ID()
	if err := st.SetConversationTitle(ctx, id, title); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestListConversations(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()

	firstID := newSession(t, st, ctx, "第一句提问")
	secondID := newSession(t, st, ctx, "第二句提问")
	if firstID != "adk-uuid-1" || secondID != "adk-uuid-2" {
		t.Fatalf("会话 ID 应来自 ADK：%q, %q", firstID, secondID)
	}
	convs, err := st.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 2 || convs[0].ID != secondID || convs[1].ID != firstID {
		t.Fatalf("会话列表应按最近活动排序：%+v", convs)
	}
}

func TestConversationMessagesRoundTrip(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := testUUIDContext()

	id := newSession(t, st, ctx, "测试对话")
	if id != "adk-uuid-1" {
		t.Fatalf("会话 ID 应来自 ADK：%q", id)
	}
	if err := st.EnsureConversation(ctx, id, "不应覆盖"); err != nil {
		t.Fatal(err)
	}
	userID, err := st.AppendMessage(ctx, id, "user", "你好", "")
	if err != nil {
		t.Fatal(err)
	}
	assistantID, err := st.AppendMessage(ctx, id, "assistant", "你好呀", `["search_memory"]`)
	if err != nil {
		t.Fatal(err)
	}
	if userID == 0 || assistantID <= userID {
		t.Fatalf("消息 ID 应递增：%d, %d", userID, assistantID)
	}
	msgs, err := st.RecentMessages(ctx, id, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Content != "你好" || msgs[1].Content != "你好呀" {
		t.Fatalf("消息顺序或内容错误：%+v", msgs)
	}
	if msgs[0].ConvID != id || msgs[1].ConvID != id {
		t.Fatalf("消息没有关联到 ADK 会话 ID：%+v", msgs)
	}
	if msgs[1].ToolCalls != `["search_memory"]` {
		t.Fatalf("工具调用没有落库：%q", msgs[1].ToolCalls)
	}
	convs, err := st.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 1 || convs[0].Title != "测试对话" {
		t.Fatalf("EnsureConversation 不应覆盖已有标题：%+v", convs)
	}
}
