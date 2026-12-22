package tools

import (
	"errors"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
)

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
	got, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "西安"})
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

	// 带行政后缀和去掉后缀都行。
	if _, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "西安市"}); err != nil {
		t.Errorf("西安市应能查询，实际 %v", err)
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
	if one, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "西安", Limit: 1}); err != nil || len(one) != 1 || one[0].Caption != "西安 2024" {
		t.Fatalf("limit=1 应只返回最新的西安照片：%+v %v", one, err)
	}
	between, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{
		Place: "西安", Start: "2020-01-01T00:00:00Z", End: "2024-12-31T23:59:59Z",
	})
	if err != nil || len(between) != 2 || between[0].Caption != "西安 2024" || between[1].Caption != "西安 2020" {
		t.Fatalf("时间范围 + 地名结果不对：%+v %v", between, err)
	}

	// people 可以和地点、时间一起用：先过滤所有条件，再 limit。
	mumOnly, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "西安", People: []string{"妈妈"}})
	if err != nil || len(mumOnly) != 2 || mumOnly[0].Caption != "西安 2024" || mumOnly[1].Caption != "西安 2020" {
		t.Fatalf("西安 + 妈妈应返回 2024、2020：%+v %v", mumOnly, err)
	}
	anyParent, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{
		Place: "西安", People: []string{"妈妈", "爸爸"}, PeopleMatch: "any",
	})
	if err != nil || len(anyParent) != 3 {
		t.Fatalf("any（出现任一人）应返回 3 张：%+v %v", anyParent, err)
	}
	together, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{
		Place: "西安", People: []string{"妈妈", "爸爸"}, PeopleMatch: "all",
	})
	if err != nil || len(together) != 1 || together[0].Caption != "西安 2024" {
		t.Fatalf("all（同框）应只返回 2024 那张：%+v %v", together, err)
	}
	octoberWithMum, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{
		Place: "西安", Start: "2020-01-01T00:00:00Z", End: "2024-12-31T23:59:59Z",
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
	if _, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "朝阳"}); !errors.Is(err, media.ErrPlaceAmbiguous) {
		t.Errorf("朝阳应保留离线区划的歧义错误：%v", err)
	}
	if _, err := tools.QueryPhotosByPlace(ctx, QueryPhotosByPlaceArgs{Place: "不存在的地名"}); !errors.Is(err, media.ErrPlaceNotFound) {
		t.Errorf("未知地名应保留离线区划的未找到错误：%v", err)
	}
	for _, args := range []QueryPhotosByPlaceArgs{
		{Place: "西安", Limit: -1},
		{Place: "西安", Limit: maxPhotosByPlaceLimit + 1},
		{Place: "西安", Start: "wrong"},
		{Place: "西安", Start: "2024-01-01T00:00:00Z", End: "2023-01-01T00:00:00Z"},
		{Place: "西安", PeopleMatch: "some"},
		{Place: "西安", People: []string{""}},
	} {
		if _, err := tools.QueryPhotosByPlace(ctx, args); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("入参 %+v 应报 ErrInvalidArgs，实际 %v", args, err)
		}
	}
}

func TestQueryPhotosByPlaceMissingService(t *testing.T) {
	if _, err := (*Tools)(nil).QueryPhotosByPlace(newTestToolContext(""), QueryPhotosByPlaceArgs{Place: "西安"}); err == nil {
		t.Fatal("没有照片服务时应返回错误")
	}
}
