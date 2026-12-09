package store

import (
	"context"
	"database/sql"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"ark/internal/testutil"
)

// TestSchemaAppliesWithVec0 实证锁定的基础设施选择（docs/design.md §4）：
// 纯 Go 驱动 modernc.org/sqlite + 空导入的 modernc.org/sqlite/vec，
// 无需 cgo、无需手动加载扩展，即可建出 vec0 虚表并做 KNN 查询。
func TestSchemaAppliesWithVec0(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	schema, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatalf("apply schema: %v", err)
	}

	var version string
	if err := db.QueryRow("SELECT vec_version()").Scan(&version); err != nil {
		t.Fatalf("vec_version (sqlite-vec 未注册?): %v", err)
	}
	t.Logf("sqlite-vec %s", version)

	insert, err := db.Prepare("INSERT INTO memory_vec(item_id, embedding) VALUES (?, ?)")
	if err != nil {
		t.Fatalf("prepare insert: %v", err)
	}
	defer insert.Close()
	vec := func(fill float64) string {
		parts := make([]string, EmbeddingDim)
		for i := range parts {
			parts[i] = "0.1"
		}
		parts[0] = strconv.FormatFloat(fill, 'f', -1, 64)
		return "[" + strings.Join(parts, ",") + "]"
	}
	for id, fill := range map[int64]float64{1: 0.1, 2: 0.9} {
		if _, err := insert.Exec(id, vec(fill)); err != nil {
			t.Fatalf("insert item %d: %v", id, err)
		}
	}

	rows, err := db.QueryContext(context.Background(),
		"SELECT item_id FROM memory_vec WHERE embedding MATCH ? AND k = 2 ORDER BY distance", vec(0.9))
	if err != nil {
		t.Fatalf("knn query: %v", err)
	}
	defer rows.Close()
	var got []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got = append(got, id)
	}
	if len(got) != 2 || got[0] != 2 {
		t.Fatalf("KNN 最近邻应为 item 2，实际 %v", got)
	}
}

// TestAddItemAndSearchMemory 覆盖 M1 需要的存储链路：写入记忆与向量，再按查询向量检索。
func TestAddItemAndSearchMemory(t *testing.T) {
	st, err := Open(testutil.DBPath(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	axis := func(i int) []float32 {
		v := make([]float32, EmbeddingDim)
		v[i] = 1
		return v
	}
	add := func(i int, caption string) int64 {
		t.Helper()
		when := time.Date(2023, 7, 14, 18, 30, 0, 0, time.FixedZone("CST", 8*3600))
		lat, lng := 36.06, 120.32
		id, err := st.AddItem(ctx, Item{
			SourceType: "photo", OriginPath: "/photos/a.jpg", TsStart: &when,
			Latitude: &lat, Longitude: &lng, PlaceName: "青岛栈桥",
			Caption: caption, OCRText: "栈桥", Tags: []string{"海边", "日落"},
			CaptionModel: "Qwen3-VL-4B-Instruct-4bit",
		}, axis(i))
		if err != nil {
			t.Fatalf("add %q: %v", caption, err)
		}
		return id
	}
	first := add(0, "海边日落，两人并肩坐在礁石上")
	second := add(1, "青岛栈桥上和妈妈的合影")
	add(2, "深夜在办公室加班改方案")

	if _, err := st.db.Exec(`INSERT INTO persons(id, name, face_count) VALUES (1, '妈妈', 1),
		(2, NULL, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO memory_item_people(item_id, person_id) VALUES (?, 1), (?, 2)`, second, second); err != nil {
		t.Fatal(err)
	}

	query := make([]float32, EmbeddingDim)
	// 最接近第二条记忆，其次是第一条，最后是第三条。
	query[1], query[0] = 0.5, 0.25
	got, err := st.SearchMemory(ctx, query, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(got) != 3 || got[0].ID != second {
		t.Fatalf("检索应返回 3 条且最近的是 %d，实际 %+v", second, idsOf(got))
	}
	top := got[0]
	switch {
	case top.Caption != "青岛栈桥上和妈妈的合影":
		t.Errorf("caption = %q", top.Caption)
	case top.SourceType != "photo" || top.OriginPath != "/photos/a.jpg":
		t.Errorf("来源字段不符：%+v", top)
	case top.TsStart == nil || !top.TsStart.Equal(time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)):
		// 写入的是东八区 18:30，读回应是同一时刻（UTC 10:30）。
		t.Errorf("ts_start 应为 2023-07-14 10:30 UTC，实际 %v", top.TsStart)
	case top.Latitude == nil || *top.Latitude != 36.06 || top.Longitude == nil || *top.Longitude != 120.32:
		t.Errorf("经纬度不符：%v %v", top.Latitude, top.Longitude)
	case top.PlaceName != "青岛栈桥" || top.OCRText != "栈桥":
		t.Errorf("地点或 OCR 不符：%+v", top)
	case len(top.Tags) != 2 || top.Tags[0] != "海边" || top.Tags[1] != "日落":
		t.Errorf("tags 不符：%v", top.Tags)
	case top.CaptionModel != "Qwen3-VL-4B-Instruct-4bit":
		t.Errorf("caption_model 不符：%q", top.CaptionModel)
	}
	// 没有名称的人物（尚未改名）不列出。
	if len(top.People) != 1 || top.People[0] != "妈妈" {
		t.Errorf("people 不符：%v", top.People)
	}
	if got[1].ID != first {
		t.Errorf("相似度第二的应是 %d，实际 %d", first, got[1].ID)
	}

	limited, err := st.SearchMemory(ctx, query, 2)
	if err != nil || len(limited) != 2 {
		t.Fatalf("limit = 2 时应返回 2 条： %+v %v", idsOf(limited), err)
	}

	if _, err := st.AddItem(ctx, Item{SourceType: "photo"}, make([]float32, 8)); err != ErrBadVector {
		t.Errorf("维度不符的向量应报 ErrBadVector，实际 %v", err)
	}
	if _, err := st.SearchMemory(ctx, make([]float32, 8), 5); err != ErrBadVector {
		t.Errorf("查询向量维度不符应报 ErrBadVector，实际 %v", err)
	}
	nan := axis(0)
	nan[3] = float32(math.NaN())
	if _, err := st.AddItem(ctx, Item{SourceType: "photo"}, nan); err == nil {
		t.Error("含 NaN 的向量应被拒绝")
	}
}

func TestSearchMemoryRelevantFiltersWeakMatches(t *testing.T) {
	st, err := Open(testutil.DBPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	axis := func(i int) []float32 {
		v := make([]float32, EmbeddingDim)
		v[i] = 1
		return v
	}
	if _, err := st.AddItem(ctx, Item{SourceType: "photo", Caption: "相关内容"}, axis(0)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddItem(ctx, Item{SourceType: "photo", Caption: "无关内容"}, axis(10)); err != nil {
		t.Fatal(err)
	}
	all, err := st.SearchMemory(ctx, axis(0), 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("基础查询应返回两条，实际 %+v %v", all, err)
	}
	relevant, err := st.SearchMemoryRelevant(ctx, axis(0), 10)
	if err != nil || len(relevant) != 1 || relevant[0].Caption != "相关内容" {
		t.Fatalf("相关查询应只返回近邻，实际 %+v %v", relevant, err)
	}
}

func TestListItemsOrdersByShootingTime(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	vector := func() []float32 {
		v := make([]float32, EmbeddingDim)
		v[0] = 1
		return v
	}
	newer := time.Date(2024, 1, 2, 9, 0, 0, 0, time.UTC)
	older := time.Date(2023, 7, 14, 18, 30, 0, 0, time.UTC)
	for _, item := range []Item{
		{SourceType: "photo", Caption: "没有时间", OriginPath: "/photos/none.jpg"},
		{SourceType: "photo", Caption: "较早", TsStart: &older},
		{SourceType: "photo", Caption: "较新", TsStart: &newer},
	} {
		if _, err := st.AddItem(ctx, item, vector()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.ListItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Caption != "较新" || got[1].Caption != "较早" || got[2].Caption != "没有时间" {
		t.Fatalf("列表应按时间倒序、无时间排最后，实际 %+v", got)
	}
}

func TestCountAndHasOriginPath(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	axis := func() []float32 {
		v := make([]float32, EmbeddingDim)
		v[0] = 1
		return v
	}
	if n, err := st.Count(ctx); err != nil || n != 0 {
		t.Fatalf("空库的条目数应为 0，实际 %d, %v", n, err)
	}
	if has, err := st.HasOriginPath(ctx, "/photos/a.jpg"); err != nil || has {
		t.Fatalf("空库里不应有 /photos/a.jpg，实际 %v, %v", has, err)
	}

	if _, err := st.AddItem(ctx, Item{SourceType: "photo", OriginPath: "/photos/a.jpg"}, axis()); err != nil {
		t.Fatal(err)
	}
	if n, err := st.Count(ctx); err != nil || n != 1 {
		t.Errorf("条目数应为 1，实际 %d, %v", n, err)
	}
	if has, err := st.HasOriginPath(ctx, "/photos/a.jpg"); err != nil || !has {
		t.Errorf("/photos/a.jpg 已入库，HasOriginPath = %v, %v", has, err)
	}
	if has, err := st.HasOriginPath(ctx, "/photos/b.jpg"); err != nil || has {
		t.Errorf("/photos/b.jpg 没有入库，HasOriginPath = %v, %v", has, err)
	}
}

func idsOf(items []Item) []int64 {
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids
}
