package tools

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

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/testutil"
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
	v := make([]float32, model.EmbeddingDim)
	v[i] = 1
	return v
}

// newTestTools 建一个临时的媒体库，写入 items（描述 → 向量），并返回检索工具。
func newTestTools(t *testing.T, emb service.Embedder, items map[string][]float32) *Tools {
	t.Helper()
	st, err := store.InitAt(testutil.DBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for caption, vector := range items {
		_, err := st.Photos.AddPhoto(context.Background(), model.Photo{Caption: caption}, vector)
		if err != nil {
			t.Fatal(err)
		}
	}
	return NewTools(ToolDeps{Photos: service.NewPhotoService(st.Photos, nil, emb)})
}

var memories = map[string][]float32{
	"海边日落，两人并肩坐在礁石上": axis(0),
	"青岛栈桥上和妈妈的合影":    axis(1),
	"深夜在办公室加班改方案":    axis(2),
}

func TestSearchPhotosFindsClosestPhoto(t *testing.T) {
	tools := newTestTools(t, keywordEmbedder{"合照": axis(1)}, memories)

	got, err := tools.SearchPhotos(newTestToolContext(""), SearchPhotosArgs{Query: "找找和妈妈的合照"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Caption != "青岛栈桥上和妈妈的合影" {
		t.Fatalf("弱相关结果应被阈值过滤，实际 %+v", got)
	}

	limited, err := tools.SearchPhotos(newTestToolContext(""), SearchPhotosArgs{Query: "合照", Limit: 1})
	if err != nil || len(limited) != 1 {
		t.Fatalf("limit = 1 时应只返回 1 条：%+v %v", limited, err)
	}
}

func TestSearchPhotosRejectsBadArguments(t *testing.T) {
	tools := newTestTools(t, keywordEmbedder{}, nil)
	for _, args := range []SearchPhotosArgs{
		{},
		{Query: ""},
		{Query: "a", Limit: -1},
		{Query: "a", Limit: 999},
	} {
		if _, err := tools.SearchPhotos(newTestToolContext(""), args); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("入参 %+v 应报 ErrInvalidArgs，实际 %v", args, err)
		}
	}
}

type failingEmbedder struct{}

func (failingEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, sidecar.ErrUnavailable
}

func TestSearchPhotosReportsEmbeddingProblems(t *testing.T) {
	tools := newTestTools(t, failingEmbedder{}, nil)
	_, err := tools.SearchPhotos(newTestToolContext(""), SearchPhotosArgs{Query: "海边"})
	if !errors.Is(err, sidecar.ErrUnavailable) {
		t.Errorf("嵌入服务不可用时应保留 ErrUnavailable，实际 %v", err)
	}

	tools = newTestTools(t, keywordEmbedder{"海边": make([]float32, 8)}, nil)
	if _, err := tools.SearchPhotos(newTestToolContext(""), SearchPhotosArgs{Query: "海边"}); err == nil {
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
	var _ service.Embedder = service.QueryEmbedder{Client: client} // 适配后满足 Embedder 接口
	vectors, err := (service.QueryEmbedder{Client: client}).Embed(context.Background(), []string{"我去过哪些海边？"})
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
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := newTestToolContext("")
	for _, item := range []model.Photo{
		{Caption: "和妈妈的合影", People: []string{"妈妈"}},
		{Caption: "和爸爸的合影", People: []string{"爸爸"}},
	} {
		if _, err := st.Photos.AddPhoto(ctx, item, axis(0)); err != nil {
			t.Fatal(err)
		}
	}
	tools := NewTools(ToolDeps{Photos: service.NewPhotoService(st.Photos, nil, keywordEmbedder{})})
	got, err := tools.QueryPhotosByPerson(ctx, QueryPeopleArgs{Name: "妈妈"})
	if err != nil || len(got) != 1 || got[0].Caption != "和妈妈的合影" {
		t.Fatalf("query_photos_by_people 结果不符：%+v, %v", got, err)
	}
	if _, err := tools.QueryPhotosByPerson(ctx, QueryPeopleArgs{Name: ""}); !errors.Is(err, ErrInvalidArgs) {
		t.Errorf("空名字应报 ErrInvalidArgs，实际 %v", err)
	}
}

func TestQueryTimelineFindsTimeRangeAndRejectsBadArguments(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := newTestToolContext("")
	at := func(hour int) *time.Time {
		ts := time.Date(2026, time.March, 1, hour, 0, 0, 0, time.UTC)
		return &ts
	}
	for _, item := range []model.Photo{
		{Caption: "早晨", TsStart: at(9)},
		{Caption: "中午", TsStart: at(12)},
		{Caption: "傍晚", TsStart: at(18)},
	} {
		if _, err := st.Photos.AddPhoto(ctx, item, axis(0)); err != nil {
			t.Fatal(err)
		}
	}

	tools := NewTools(ToolDeps{Photos: service.NewPhotoService(st.Photos, nil, keywordEmbedder{})})
	got, err := tools.QueryPhotoTimeline(ctx, QueryTimelineArgs{Start: "2026-03-01T09:00:00Z", End: "2026-03-01T12:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Caption != "早晨" || got[1].Caption != "中午" {
		t.Fatalf("时间范围结果不符：%+v", got)
	}
	for _, args := range []QueryTimelineArgs{
		{},
		{Start: "wrong", End: "2026-03-01T12:00:00Z"},
		{Start: "2026-03-01T09:00:00Z", End: "wrong"},
		{Start: "2026-03-01T12:00:00Z", End: "2026-03-01T09:00:00Z"},
	} {
		if _, err := tools.QueryPhotoTimeline(ctx, args); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("入参 %+v 应报 ErrInvalidArgs，实际 %v", args, err)
		}
	}
}

func TestQueryPhotosByPersonResolvesMeFromPersonalFile(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := newTestToolContext("")
	if _, err := st.Photos.AddPhoto(ctx, model.Photo{Caption: "和妈妈的合影", People: []string{"妈妈"}}, make([]float32, model.EmbeddingDim)); err != nil {
		t.Fatal(err)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 1 {
		t.Fatalf("初始化人物失败：%+v, %v", people, err)
	}
	ownerID := people[0].ID

	ps := newTestPersonal(t)
	if err := ps.Write(contextfiles.User, contextfiles.SetOwner("", ownerID, "妈妈")); err != nil {
		t.Fatal(err)
	}
	tools := NewTools(ToolDeps{Photos: service.NewPhotoService(st.Photos, nil, keywordEmbedder{}), ContextFiles: ps})
	got, err := tools.QueryPhotosByPerson(ctx, QueryPeopleArgs{Name: "我"})
	if err != nil || len(got) != 1 || got[0].Caption != "和妈妈的合影" {
		t.Fatalf("“我”应解析成本人关联照片：%+v, %v", got, err)
	}

	if err := ps.Write(contextfiles.User, contextfiles.SetOwner("", ownerID+999, "已失效")); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.QueryPhotosByPerson(ctx, QueryPeopleArgs{Name: "我"}); err == nil || !strings.Contains(err.Error(), "已失效") {
		t.Fatalf("失效的本人绑定应给出提示，实际 %v", err)
	}

	noPersonal := NewTools(ToolDeps{Photos: service.NewPhotoService(st.Photos, nil, keywordEmbedder{})})
	if _, err := noPersonal.QueryPhotosByPerson(ctx, QueryPeopleArgs{Name: "我"}); err == nil || !strings.Contains(err.Error(), "尚未配置") {
		t.Fatalf("未注入 contextFiles 时应给出提示，实际 %v", err)
	}
}

func TestBuildToolsOnlyExposesAvailableCapabilities(t *testing.T) {
	empty, err := NewTools(ToolDeps{}).Build()
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatalf("没有依赖时不应暴露工具：%v", empty)
	}

	onlyPhotos, err := NewTools(ToolDeps{Photos: new(service.PhotoService)}).Build()
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(onlyPhotos))
	for _, tl := range onlyPhotos {
		names = append(names, tl.Name())
	}
	want := []string{
		ToolQueryPhotosByContent, ToolQueryPhotosByTime,
		ToolQueryPhotosByPeople, ToolQueryPhotosByPlace,
	}
	if !slices.Equal(names, want) {
		t.Fatalf("只有照片服务时应只暴露照片工具：got %v, want %v", names, want)
	}
}
