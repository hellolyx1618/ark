package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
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
	st, err := store.InitAt(filepath.Join(t.TempDir(), "ark.db"))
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

func TestQueryPhotosByPlaceUsesCoordinatesAndOfflineBoundary(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := newTestToolContext("")
	coordinate := func(v float64) *float64 { return &v }
	at := func(year int, month time.Month, day int) *time.Time {
		tm := time.Date(year, month, day, 10, 0, 0, 0, time.UTC)
		return &tm
	}
	add := func(caption string, ts *time.Time, lat, lng *float64, placeName string, people ...string) {
		t.Helper()
		if _, err := st.Photos.AddPhoto(ctx, model.Photo{
			Caption: caption, TsStart: ts, Latitude: lat, Longitude: lng, PlaceName: placeName, People: people,
		}, axis(0)); err != nil {
			t.Fatal(err)
		}
	}
	// 西安：两条有具体旧地名和一条没有时间；海淀、昌平各一条。另外故意放两条
	// PlaceName 写着西安、但坐标并不在西安的照片，确认查询按经纬度而不是字符串。
	add("西安 2024", at(2024, 8, 10), coordinate(34.26316), coordinate(108.94802), "", "妈妈", "爸爸")
	add("西安 2020", at(2020, 1, 5), coordinate(34.26316), coordinate(108.94802), "回民街", "妈妈")
	add("西安 2018", at(2018, 6, 1), coordinate(34.26316), coordinate(108.94802), "", "爸爸")
	add("西安 无时间", nil, coordinate(34.26), coordinate(108.95), "")
	add("北京 海淀", at(2024, 5, 1), coordinate(39.98163), coordinate(116.37815), "", "妈妈")
	add("北京 昌平", at(2023, 3, 1), coordinate(40.0551), coordinate(116.37604), "", "爸爸")
	add("杭州但旧地点叫西安", at(2025, 1, 1), coordinate(30.2741), coordinate(120.1551), "西安", "爸爸")
	add("没有坐标但旧地点叫西安", at(2025, 2, 1), nil, nil, "西安", "妈妈")

	tools := NewTools(ToolDeps{Photos: service.NewPhotoService(st.Photos, nil, nil)})
	got, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "西安市"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"西安 2024", "西安 2020", "西安 2018", "西安 无时间"}
	if len(got) != len(want) {
		t.Fatalf("西安应为 %d 张（按坐标，不按旧地点名或空坐标）：%+v", len(want), got)
	}
	for i, caption := range want {
		if got[i].Caption != caption {
			t.Errorf("结果[%d] = %q，想要 %q（应按拍摄时间倒序）", i, got[i].Caption, caption)
		}
	}
	if got[0].PlaceName != "陕西 · 西安市" {
		t.Errorf("空地名应由离线行政区划补上：%q", got[0].PlaceName)
	}
	if got[1].PlaceName != "回民街" {
		t.Errorf("已有更具体的地点名不应被覆盖：%q", got[1].PlaceName)
	}

	// 带行政后缀的城市名和去掉后缀的区县名都能查询；「西安」和吉林的西安区重名，应报歧义。
	if _, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "西安市"}); err != nil {
		t.Errorf("西安市应能查询，实际 %v", err)
	}
	if _, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "新城区"}); err != nil {
		t.Errorf("去掉后缀的区县名应能查询，实际 %v", err)
	}
	if _, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "西安"}); !errors.Is(err, regions.ErrPlaceAmbiguous) {
		t.Errorf("西安应提示歧义，实际 %v", err)
	}
	beijing, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "北京"})
	if err != nil || len(beijing) != 2 || beijing[0].Caption != "北京 海淀" {
		t.Fatalf("北京应为海淀 + 昌平两页：%+v %v", beijing, err)
	}
	if beijing[0].PlaceName != "北京 · 海淀区" {
		t.Errorf("海淀照片的离线粗地名不对：%q", beijing[0].PlaceName)
	}
	if haidian, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "海淀区"}); err != nil || len(haidian) != 1 || haidian[0].Caption != "北京 海淀" {
		t.Fatalf("海淀区结果不对：%+v %v", haidian, err)
	}

	// 两种范围：limit 和可选的 RFC3339 时间。
	if one, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "西安市", Limit: 1}); err != nil || len(one) != 1 || one[0].Caption != "西安 2024" {
		t.Fatalf("limit=1 应只返回最新的西安照片：%+v %v", one, err)
	}
	between, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{
		Place: "西安市", Start: "2020-01-01T00:00:00Z", End: "2024-12-31T23:59:59Z",
	})
	if err != nil || len(between) != 2 || between[0].Caption != "西安 2024" || between[1].Caption != "西安 2020" {
		t.Fatalf("时间范围 + 地名结果不对：%+v %v", between, err)
	}

	// people 可以和地点、时间一起用：先过滤所有条件，再 limit。
	mumOnly, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "西安市", People: []string{"妈妈"}})
	if err != nil || len(mumOnly) != 2 || mumOnly[0].Caption != "西安 2024" || mumOnly[1].Caption != "西安 2020" {
		t.Fatalf("西安 + 妈妈应返回 2024、2020：%+v %v", mumOnly, err)
	}
	anyParent, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{
		Place: "西安市", People: []string{"妈妈", "爸爸"}, PeopleMatch: "any",
	})
	if err != nil || len(anyParent) != 3 {
		t.Fatalf("any（出现任一人）应返回 3 张：%+v %v", anyParent, err)
	}
	together, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{
		Place: "西安市", People: []string{"妈妈", "爸爸"}, PeopleMatch: "all",
	})
	if err != nil || len(together) != 1 || together[0].Caption != "西安 2024" {
		t.Fatalf("all（同框）应只返回 2024 那张：%+v %v", together, err)
	}
	octoberWithMum, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{
		Place: "西安市", Start: "2020-01-01T00:00:00Z", End: "2024-12-31T23:59:59Z",
		People: []string{"妈妈"}, Limit: 1,
	})
	if err != nil || len(octoberWithMum) != 1 || octoberWithMum[0].Caption != "西安 2024" {
		t.Fatalf("地点 + 时间 + 人物组合并能 limit：%+v %v", octoberWithMum, err)
	}
	beijingWithMum, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "北京", People: []string{"妈妈"}})
	if err != nil || len(beijingWithMum) != 1 || beijingWithMum[0].Caption != "北京 海淀" {
		t.Fatalf("北京 + 妈妈应只有海淀那张：%+v %v", beijingWithMum, err)
	}

	// 「我」按 USER.md 的本人绑定解析成人物名。
	peopleList, err := st.Photos.ListPeople(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ownerID int64
	for _, person := range peopleList {
		if person.Name == "妈妈" {
			ownerID = person.ID
		}
	}
	if ownerID == 0 {
		t.Fatal("测试人物列表里应有妈妈")
	}
	ps := newTestPersonal(t)
	if err := ps.Write(contextfiles.User, contextfiles.SetOwner("", ownerID, "妈妈")); err != nil {
		t.Fatal(err)
	}
	withOwner := NewTools(ToolDeps{Photos: service.NewPhotoService(st.Photos, nil, nil), ContextFiles: ps})
	mine, err := withOwner.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "北京", People: []string{"我"}})
	if err != nil || len(mine) != 1 || mine[0].Caption != "北京 海淀" {
		t.Fatalf("北京 + 我 应解析为本人妈妈并命中海淀：%+v %v", mine, err)
	}

	// 有效的地区但没有照片应是空结果，不是错误。
	if none, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "海南"}); err != nil || len(none) != 0 || none == nil {
		t.Fatalf("有效地区无照片应返回空切片：%+v %v", none, err)
	}

	// 同名地区和未知地名不能擅自猜。
	for _, place := range []string{"", "不存在的地名", "朝阳"} {
		if _, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: place}); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("地名 %q 应报 ErrInvalidArgs，实际 %v", place, err)
		}
	}
	if _, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "朝阳"}); !errors.Is(err, regions.ErrPlaceAmbiguous) {
		t.Errorf("朝阳应保留离线区划的歧义错误：%v", err)
	}
	if _, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "不存在的地名"}); !errors.Is(err, regions.ErrPlaceNotFound) {
		t.Errorf("未知地名应保留离线区划的未找到错误：%v", err)
	}
	for _, args := range []QueryPhotosByPlaceArgs{
		{Place: "西安市", Limit: -1},
		{Place: "西安市", Limit: maxPhotosByPlaceLimit + 1},
		{Place: "西安市", Start: "wrong"},
		{Place: "西安市", Start: "2024-01-01T00:00:00Z", End: "2023-01-01T00:00:00Z"},
		{Place: "西安市", PeopleMatch: "some"},
		{Place: "西安市", People: []string{""}},
	} {
		if _, err := tools.QueryPhotosByPlace(ctx, args); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("入参 %+v 应报 ErrInvalidArgs，实际 %v", args, err)
		}
	}
}

func TestQueryPhotosByPlaceMissingService(t *testing.T) {
	if _, err := (*Tools)(nil).QueryPhotosByPlace(newTestToolContext(""), QueryPhotosByPlaceArgs{Place: "西安市"}); err == nil {
		t.Fatal("没有照片服务时应返回错误")
	}
}

// TestSearchPhotosWithRealSidecar 把 Go 侧与真实的 Python 服务连起来：
// 照片描述经 /embed 向量化后入库，用户的问句再经 /embed 变成查询向量做检索。
//
// 需要先安装依赖、下载模型并启动服务，再设置 ARK_E2E_SIDECAR=1 运行：
//
//	cd sidecar && ARK_MODELS_DIR=../models uv run ark-sidecar
//	ARK_E2E_SIDECAR=1 go test ./internal/agent/tools -run TestSearchPhotosWithRealSidecar
func TestSearchPhotosWithRealSidecar(t *testing.T) {
	if os.Getenv("ARK_E2E_SIDECAR") == "" {
		t.Skip("未设置 ARK_E2E_SIDECAR，跳过需要真实服务的测试")
	}
	client := sidecar.NewClient(sidecar.DefaultPort)
	ctx := newTestToolContext("")
	health, err := client.Health(ctx)
	if err != nil {
		t.Fatalf("本地服务不可用（是否已启动？）：%v", err)
	}
	if !health.EmbeddingLoaded {
		t.Fatal("本地服务已启动，但嵌入模型没有加载（是否已下载？）")
	}

	st, err := store.InitAt(filepath.Join(t.TempDir(), "ark.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	captions := []string{
		"海边日落，两人并肩坐在礁石上，远处有帆船",
		"青岛栈桥上和妈妈的合影，一共二十四张",
		"深夜在办公室加班改方案，桌上放着咖啡",
		"本季度的财务报告已经归档",
	}
	vectors, err := client.Embed(ctx, captions, sidecar.PriorityIndex)
	if err != nil {
		t.Fatalf("记忆描述向量化失败：%v", err)
	}
	for i, caption := range captions {
		if _, err := st.Photos.AddPhoto(ctx, model.Photo{Caption: caption}, vectors[i]); err != nil {
			t.Fatalf("写入第 %d 条照片：%v", i, err)
		}
	}

	tools := NewTools(ToolDeps{Photos: service.NewPhotoService(st.Photos, client, nil)})
	for query, want := range map[string]string{
		"找找和妈妈的合照":   "青岛栈桥上和妈妈的合影，一共二十四张",
		"我在办公室熬夜的经历": "深夜在办公室加班改方案，桌上放着咖啡",
	} {
		got, err := tools.SearchPhotos(ctx, SearchPhotosArgs{Query: query})
		if err != nil {
			t.Fatalf("检索 %q：%v", query, err)
		}
		if len(got) == 0 {
			t.Fatalf("检索 %q 没有结果", query)
		}
		if got[0].Caption != want {
			t.Errorf("检索 %q：最相近的是 %q，期望 %q", query, got[0].Caption, want)
		}
	}

	got, err := tools.SearchPhotos(ctx, SearchPhotosArgs{Query: "hi"})
	if err != nil {
		t.Fatalf("检索弱相关问句：%v", err)
	}
	if len(got) != 0 {
		t.Errorf("问候语不应命中任何记忆，实际 %+v", got)
	}
}
