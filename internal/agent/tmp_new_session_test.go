package agent

import (
	"context"
	"testing"

	"ark/internal/store"
)

func TestTmpEmptySessionRunPersists(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	r := newTestRunnerWithModel(t, st, fakeEmbedder{}, &streamingModel{chunks: []string{"你好"}})
	if _, err := runRunner(t, r, ctx, "", "你好"); err != nil {
		t.Fatalf("run: %v", err)
	}
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM agent_sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	t.Logf("sessions=%d", n)
	if n != 1 {
		t.Fatalf("expected 1 session, got %d", n)
	}
}
