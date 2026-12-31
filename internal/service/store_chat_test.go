package service_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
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
		AppName: domain.AgentAppName,
		UserID:  domain.AgentUserID,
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
	for _, c := range convs {
		if c.UpdatedAt.IsZero() {
			t.Fatalf("会话应带回最近活动时间：%+v", c)
		}
	}
}
