package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"ark/internal/sidecar"
	"ark/internal/store"
	"ark/internal/testutil"
)

// keywordEmbedder 是不依赖模型的替身：问句里出现哪个关键词，就返回哪个方向的单位向量。
type keywordEmbedder map[string][]float32

func (k keywordEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for _, text := range texts {
		matched := false
		for keyword, vector := range k {
			if strings.Contains(text, keyword) {
				out, matched = append(out, vector), true
				break
			}
		}
		if !matched {
			return nil, errors.New("替身不认识这段文本")
		}
	}
	return out, nil
}

// axis 返回只有第 i 维为 1 的单位向量。
func axis(i int) []float32 {
	v := make([]float32, store.EmbeddingDim)
	v[i] = 1
	return v
}

// newTestTools 建一个临时的记忆库，写入 items（描述 → 向量），并返回检索工具。
func newTestTools(t *testing.T, emb Embedder, items map[string][]float32) *Tools {
	t.Helper()
	st, err := store.Open(testutil.DBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for caption, vector := range items {
		_, err := st.AddItem(context.Background(), store.Item{SourceType: "photo", Caption: caption}, vector)
		if err != nil {
			t.Fatal(err)
		}
	}
	return NewTools(st, emb)
}

var memories = map[string][]float32{
	"海边日落，两人并肩坐在礁石上": axis(0),
	"青岛栈桥上和妈妈的合影":    axis(1),
	"深夜在办公室加班改方案":    axis(2),
}

func TestSearchMemoryFindsClosestMemory(t *testing.T) {
	tools := newTestTools(t, keywordEmbedder{"合照": axis(1)}, memories)

	got, err := tools.SearchMemory(context.Background(), json.RawMessage(`{"query": "找找和妈妈的合照"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Caption != "青岛栈桥上和妈妈的合影" {
		t.Fatalf("弱相关结果应被阈值过滤，实际 %+v", got)
	}

	limited, err := tools.SearchMemory(context.Background(), json.RawMessage(`{"query": "合照", "limit": 1}`))
	if err != nil || len(limited) != 1 {
		t.Fatalf("limit = 1 时应只返回 1 条：%+v %v", limited, err)
	}
}

func TestSearchMemoryRejectsBadArguments(t *testing.T) {
	tools := newTestTools(t, keywordEmbedder{}, nil)
	for _, raw := range []string{`{}`, `{"query": ""}`, `not json`, `{"query": "a", "limit": -1}`, `{"query": "a", "limit": 999}`} {
		if _, err := tools.SearchMemory(context.Background(), json.RawMessage(raw)); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("入参 %s 应报 ErrInvalidArgs，实际 %v", raw, err)
		}
	}
}

type failingEmbedder struct{}

func (failingEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, sidecar.ErrUnavailable
}

func TestSearchMemoryReportsEmbeddingProblems(t *testing.T) {
	tools := newTestTools(t, failingEmbedder{}, nil)
	_, err := tools.SearchMemory(context.Background(), json.RawMessage(`{"query": "海边"}`))
	if !errors.Is(err, sidecar.ErrUnavailable) {
		t.Errorf("嵌入服务不可用时应保留 ErrUnavailable，实际 %v", err)
	}

	tools = newTestTools(t, keywordEmbedder{"海边": make([]float32, 8)}, nil)
	if _, err := tools.SearchMemory(context.Background(), json.RawMessage(`{"query": "海边"}`)); err == nil {
		t.Error("向量维度不符时应出错")
	}
}

func TestQueryEmbedderUsesQueryPriority(t *testing.T) {
	var got struct {
		Texts    []string              `json:"texts"`
		Priority sidecar.EmbedPriority `json:"priority"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"vectors":[[0.25]]}`))
	}))
	defer srv.Close()

	client := sidecar.NewClientWithURL(srv.URL, srv.Client())
	var _ Embedder = QueryEmbedder{Client: client} // 适配后满足 Embedder 接口
	vectors, err := (QueryEmbedder{Client: client}).Embed(context.Background(), []string{"我去过哪些海边？"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != sidecar.PriorityQuery || !slices.Equal(got.Texts, []string{"我去过哪些海边？"}) {
		t.Errorf("请求体 = %+v", got)
	}
	if len(vectors) != 1 || len(vectors[0]) != 1 || vectors[0][0] != 0.25 {
		t.Errorf("Embed = %v", vectors)
	}
}

func TestQueryPeopleFindsNamedMemories(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	for _, item := range []store.Item{
		{SourceType: "photo", Caption: "和妈妈的合影", People: []string{"妈妈"}},
		{SourceType: "photo", Caption: "和爸爸的合影", People: []string{"爸爸"}},
	} {
		if _, err := st.AddItem(ctx, item, axis(0)); err != nil {
			t.Fatal(err)
		}
	}
	tools := NewTools(st, keywordEmbedder{})
	got, err := tools.QueryPeople(ctx, json.RawMessage(`{"name":"妈妈"}`))
	if err != nil || len(got) != 1 || got[0].Caption != "和妈妈的合影" {
		t.Fatalf("query_people 结果不符：%+v, %v", got, err)
	}
	if _, err := tools.QueryPeople(ctx, json.RawMessage(`{"name":""}`)); !errors.Is(err, ErrInvalidArgs) {
		t.Errorf("空名字应报 ErrInvalidArgs，实际 %v", err)
	}
}

func TestQueryTimelineFindsTimeRangeAndRejectsBadArguments(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	at := func(hour int) *time.Time {
		ts := time.Date(2026, time.March, 1, hour, 0, 0, 0, time.UTC)
		return &ts
	}
	for _, item := range []store.Item{
		{SourceType: "photo", Caption: "早晨", TsStart: at(9)},
		{SourceType: "photo", Caption: "中午", TsStart: at(12)},
		{SourceType: "photo", Caption: "傍晚", TsStart: at(18)},
	} {
		if _, err := st.AddItem(ctx, item, axis(0)); err != nil {
			t.Fatal(err)
		}
	}

	tools := NewTools(st, keywordEmbedder{})
	got, err := tools.QueryTimeline(ctx, json.RawMessage(`{"start":"2026-03-01T09:00:00Z","end":"2026-03-01T12:00:00Z"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Caption != "早晨" || got[1].Caption != "中午" {
		t.Fatalf("时间范围结果不符：%+v", got)
	}
	for _, raw := range []string{
		`{}`,
		`not json`,
		`{"start":"wrong","end":"2026-03-01T12:00:00Z"}`,
		`{"start":"2026-03-01T09:00:00Z","end":"wrong"}`,
		`{"start":"2026-03-01T12:00:00Z","end":"2026-03-01T09:00:00Z"}`,
	} {
		if _, err := tools.QueryTimeline(ctx, json.RawMessage(raw)); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("入参 %s 应报 ErrInvalidArgs，实际 %v", raw, err)
		}
	}
}
