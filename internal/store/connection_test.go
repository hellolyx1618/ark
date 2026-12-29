package store

import (
	"context"
	"testing"

	"github.com/hellolyx1618/ark/internal/llm"
)

func TestConnectionStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	conns := []llm.Connection{
		{ID: "a", Name: "DeepSeek", Provider: llm.DeepSeek, Model: "deepseek-flash",
			BaseURL: "https://api.deepseek.com", APIKey: "sk-a", ContextWindow: 65536},
		{ID: "b", Name: "方舟", Provider: llm.OpenAI, Model: "deepseek-v4-1-flash",
			BaseURL: "https://ark.example/api/v3", APIKey: "sk-b"},
	}
	for _, conn := range conns {
		if err := st.Connections.Upsert(ctx, conn); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Connections.SetActiveID(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	got, err := st.Connections.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != conns[0] || got[1] != conns[1] {
		t.Fatalf("读回的连接 = %+v，期望 %+v", got, conns)
	}
	active, err := st.Connections.ActiveID(ctx)
	if err != nil || active != "b" {
		t.Fatalf("当前连接 = %q / %v", active, err)
	}
	one, ok, err := st.Connections.Get(ctx, "a")
	if err != nil || !ok || one != conns[0] {
		t.Fatalf("单条读取 = %+v / %v / %v", one, ok, err)
	}
	conns[0].ContextWindow = 131072
	if err := st.Connections.Upsert(ctx, conns[0]); err != nil {
		t.Fatal(err)
	}
	one, _, err = st.Connections.Get(ctx, "a")
	if err != nil || one.ContextWindow != 131072 {
		t.Fatalf("更新单条窗口失败：%+v / %v", one, err)
	}
	if err := st.Connections.DeleteAndActivate(ctx, "b", "a"); err != nil {
		t.Fatal(err)
	}
	got, err = st.Connections.List(ctx)
	if err != nil || len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("删除后连接 = %+v / %v", got, err)
	}
	active, err = st.Connections.ActiveID(ctx)
	if err != nil || active != "a" {
		t.Fatalf("删除后当前连接 = %q / %v", active, err)
	}
}
