package store

import (
	"context"
	"testing"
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

func TestListConversations(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if err := st.EnsureConversation(ctx, 1, "第一句提问"); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureConversation(ctx, 2, "第二句提问"); err != nil {
		t.Fatal(err)
	}
	convs, err := st.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(convs) != 2 || convs[0].ID != 2 || convs[1].ID != 1 {
		t.Fatalf("会话列表应按最近活动排序：%+v", convs)
	}
}

func TestConversationMessagesRoundTrip(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if err := st.EnsureConversation(ctx, 42, "测试对话"); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureConversation(ctx, 42, "不应覆盖"); err != nil {
		t.Fatal(err)
	}
	userID, err := st.AppendMessage(ctx, 42, "user", "你好", "")
	if err != nil {
		t.Fatal(err)
	}
	assistantID, err := st.AppendMessage(ctx, 42, "assistant", "你好呀", `["search_memory"]`)
	if err != nil {
		t.Fatal(err)
	}
	if userID == 0 || assistantID <= userID {
		t.Fatalf("消息 ID 应递增：%d, %d", userID, assistantID)
	}
	msgs, err := st.RecentMessages(ctx, 42, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Content != "你好" || msgs[1].Content != "你好呀" {
		t.Fatalf("消息顺序或内容错误：%+v", msgs)
	}
	if msgs[1].ToolCalls != `["search_memory"]` {
		t.Fatalf("工具调用没有落库：%q", msgs[1].ToolCalls)
	}
}
