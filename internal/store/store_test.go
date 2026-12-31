package store

import (
	"context"
	"database/sql"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

import (
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/llm"
)

func TestInitWithRootPaths(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARK_ROOT_DIR", dir)
	paths, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	st, err := InitWithWorkspaceRoot(paths.DBFile(), paths.WorkspaceDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := os.Stat(filepath.Join(dir, "ark.db")); err != nil {
		t.Fatalf("Init 应在数据目录下创建 ark.db：%v", err)
	}
}

// TestDBFilePermissions 确认数据库及其 WAL/SHM 只对当前用户可读写。
func TestDBFilePermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ark.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := InitAt(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB().Exec(`INSERT INTO settings(key, value) VALUES ('llm.apiKey', 'test')`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(name)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Errorf("%s 权限 = %o，期望 600", filepath.Base(name), got)
		}
	}

	// 新建的库也应按 0600 创建。
	newPath := filepath.Join(dir, "new.db")
	ns, err := InitAt(newPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close()
	fi, err := os.Stat(newPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("新建库权限 = %o，期望 600", got)
	}
}

// TestSchemaAppliesWithVec0 实证锁定的基础设施选择：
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

	insert, err := db.Prepare("INSERT INTO source_photo_vec(photo_id, embedding) VALUES (?, ?)")
	if err != nil {
		t.Fatalf("prepare insert: %v", err)
	}
	defer insert.Close()
	vec := func(fill float64) string {
		parts := make([]string, domain.EmbeddingDim)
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
		"SELECT photo_id FROM source_photo_vec WHERE embedding MATCH ? AND k = 2 ORDER BY distance", vec(0.9))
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

// TestAddPhotoAndSearchPhotos 覆盖 M1 需要的存储链路：写入照片与向量，再按查询向量检索。
func TestAddPhotoAndSearchPhotos(t *testing.T) {
	st, err := InitAt(filepath.Join(t.TempDir(), "ark.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	axis := func(i int) []float32 {
		v := make([]float32, domain.EmbeddingDim)
		v[i] = 1
		return v
	}
	add := func(i int, caption string) int64 {
		t.Helper()
		when := time.Date(2023, 7, 14, 18, 30, 0, 0, time.FixedZone("CST", 8*3600))
		lat, lng := 36.06, 120.32
		id, err := st.Photos.AddPhoto(ctx, domain.Photo{
			OriginPath: "/photos/a.jpg", TsStart: &when,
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

	if _, err := st.db.Exec(`INSERT INTO people(id, name, face_count) VALUES (1, '妈妈', 1),
		(2, NULL, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO source_people(photo_id, person_id) VALUES (?, 1), (?, 2)`, second, second); err != nil {
		t.Fatal(err)
	}

	query := make([]float32, domain.EmbeddingDim)
	// 最接近第二张照片，其次是第一张，最后是第三张。
	query[1], query[0] = 0.5, 0.25
	got, err := st.Photos.SearchPhotos(ctx, query, 10)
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
	case top.OriginPath != "/photos/a.jpg":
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

	limited, err := st.Photos.SearchPhotos(ctx, query, 2)
	if err != nil || len(limited) != 2 {
		t.Fatalf("limit = 2 时应返回 2 条： %+v %v", idsOf(limited), err)
	}

	if _, err := st.Photos.AddPhoto(ctx, domain.Photo{}, make([]float32, 8)); err != ErrBadVector {
		t.Errorf("维度不符的向量应报 ErrBadVector，实际 %v", err)
	}
	if _, err := st.Photos.SearchPhotos(ctx, make([]float32, 8), 5); err != ErrBadVector {
		t.Errorf("查询向量维度不符应报 ErrBadVector，实际 %v", err)
	}
	nan := axis(0)
	nan[3] = float32(math.NaN())
	if _, err := st.Photos.AddPhoto(ctx, domain.Photo{}, nan); err == nil {
		t.Error("含 NaN 的向量应被拒绝")
	}
}

func TestSearchPhotosRelevantFiltersWeakMatches(t *testing.T) {
	st, err := InitAt(filepath.Join(t.TempDir(), "ark.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	axis := func(i int) []float32 {
		v := make([]float32, domain.EmbeddingDim)
		v[i] = 1
		return v
	}
	if _, err := st.Photos.AddPhoto(ctx, domain.Photo{Caption: "相关内容"}, axis(0)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Photos.AddPhoto(ctx, domain.Photo{Caption: "无关内容"}, axis(10)); err != nil {
		t.Fatal(err)
	}
	all, err := st.Photos.SearchPhotos(ctx, axis(0), 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("基础查询应返回两条，实际 %+v %v", all, err)
	}
	relevant, err := st.Photos.SearchPhotosRelevant(ctx, axis(0), 10)
	if err != nil || len(relevant) != 1 || relevant[0].Caption != "相关内容" {
		t.Fatalf("相关查询应只返回近邻，实际 %+v %v", relevant, err)
	}
}

func TestListPhotosOrdersByShootingTime(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	vector := func() []float32 {
		v := make([]float32, domain.EmbeddingDim)
		v[0] = 1
		return v
	}
	newer := time.Date(2024, 1, 2, 9, 0, 0, 0, time.UTC)
	older := time.Date(2023, 7, 14, 18, 30, 0, 0, time.UTC)
	for _, item := range []domain.Photo{
		{Caption: "没有时间", OriginPath: "/photos/none.jpg"},
		{Caption: "较早", TsStart: &older},
		{Caption: "较新", TsStart: &newer},
	} {
		if _, err := st.Photos.AddPhoto(ctx, item, vector()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Photos.ListPhotos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Caption != "较新" || got[1].Caption != "较早" || got[2].Caption != "没有时间" {
		t.Fatalf("列表应按时间倒序、无时间排最后，实际 %+v", got)
	}
}

func TestCountPhotosAndHasOriginPath(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	axis := func() []float32 {
		v := make([]float32, domain.EmbeddingDim)
		v[0] = 1
		return v
	}
	if n, err := st.Photos.CountPhotos(ctx); err != nil || n != 0 {
		t.Fatalf("空库的条目数应为 0，实际 %d, %v", n, err)
	}
	if has, err := st.Photos.HasPhotoOriginPath(ctx, "/photos/a.jpg"); err != nil || has {
		t.Fatalf("空库里不应有 /photos/a.jpg，实际 %v, %v", has, err)
	}

	if _, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: "/photos/a.jpg"}, axis()); err != nil {
		t.Fatal(err)
	}
	if n, err := st.Photos.CountPhotos(ctx); err != nil || n != 1 {
		t.Errorf("条目数应为 1，实际 %d, %v", n, err)
	}
	if has, err := st.Photos.HasPhotoOriginPath(ctx, "/photos/a.jpg"); err != nil || !has {
		t.Errorf("/photos/a.jpg 已入库，HasPhotoOriginPath = %v, %v", has, err)
	}
	if has, err := st.Photos.HasPhotoOriginPath(ctx, "/photos/b.jpg"); err != nil || has {
		t.Errorf("/photos/b.jpg 没有入库，HasPhotoOriginPath = %v, %v", has, err)
	}
}

func TestPeopleManagement(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	axis := func() []float32 {
		v := make([]float32, domain.EmbeddingDim)
		v[0] = 1
		return v
	}
	add := func(path string, people ...string) int64 {
		t.Helper()
		id, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: path, People: people}, axis())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	older := add("/photos/a.jpg", "妈妈")
	newer := add("/photos/b.jpg", "妈妈", "爸爸")
	third := add("/photos/c.jpg")

	people, err := st.Photos.ListPeople(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(people) != 2 || people[0].Name != "妈妈" || people[0].Count != 2 ||
		people[0].RepresentativePhotoID != newer || people[0].RepresentativePath != "/photos/b.jpg" ||
		people[1].Name != "爸爸" || people[1].Count != 1 {
		t.Fatalf("人物列表不符：%+v", people)
	}
	mom, dad := people[0].ID, people[1].ID

	got, err := st.Photos.QueryPhotosByPerson(ctx, "妈妈")
	if err != nil || !slices.Equal(idsOf(got), []int64{newer, older}) {
		t.Fatalf("按人物查询不符：%v, %v", idsOf(got), err)
	}

	if err := st.Photos.RenamePerson(ctx, mom, "母亲"); err != nil {
		t.Fatal(err)
	}
	got, err = st.Photos.QueryPhotosByPerson(ctx, "母亲")
	if err != nil || len(got) != 2 {
		t.Fatalf("改名后查询不符：%v, %v", idsOf(got), err)
	}
	got, err = st.Photos.QueryPhotosByPerson(ctx, "妈妈")
	if err != nil || len(got) != 0 {
		t.Fatalf("旧名字不应再命中：%v, %v", idsOf(got), err)
	}

	passerby, err := st.Photos.AddPerson(ctx, "路人")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Photos.IgnorePerson(ctx, passerby, true); err != nil {
		t.Fatal(err)
	}
	if err := st.Photos.SetPhotoPeople(ctx, third, []string{"路人", "母亲", "母亲"}); err != nil {
		t.Fatal(err)
	}
	people, err = st.Photos.ListPeople(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(people) != 2 {
		t.Fatalf("被忽略的人物不应出现在列表，实际 %+v", people)
	}
	items, err := st.Photos.photosByIDs(ctx, []int64{third})
	if err != nil || len(items) != 1 || len(items[0].People) != 1 || items[0].People[0] != "母亲" {
		t.Fatalf("忽略的人物不应回填，实际 %+v, %v", items, err)
	}

	if err := st.Photos.MergePeople(ctx, []int64{dad}, mom); err != nil {
		t.Fatal(err)
	}
	people, err = st.Photos.ListPeople(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(people) != 1 || people[0].ID != mom || people[0].Count != 3 {
		t.Fatalf("合并后的人物列表不符：%+v", people)
	}
	got, err = st.Photos.QueryPhotosByPerson(ctx, "母亲")
	if err != nil || len(got) != 3 {
		t.Fatalf("合并后应按新名字查到 3 条，实际 %v, %v", idsOf(got), err)
	}
}

func TestQueryTimelineOrdersByTimeAndHydratesPeople(t *testing.T) {
	st, ctx := newClusterStore(t)
	at := func(year int, month time.Month, day, hour int) *time.Time {
		ts := time.Date(year, month, day, hour, 0, 0, 0, time.UTC)
		return &ts
	}
	add := func(ts *time.Time, caption string, people ...string) int64 {
		t.Helper()
		id, err := st.Photos.AddPhoto(ctx, domain.Photo{
			Caption: caption, TsStart: ts, People: people,
		}, testPhotoVector())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	start, end := at(2026, time.March, 1, 9), at(2026, time.March, 1, 18)
	later := add(end, "傍晚")
	earlier := add(start, "早晨", "妈妈")
	before := add(at(2026, time.February, 28, 23), "范围外之前")
	after := add(at(2026, time.March, 2, 0), "范围外之后")
	noTime := add(nil, "无时间")

	got, err := st.Photos.QueryPhotoTimeline(ctx, *start, *end)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(idsOf(got), []int64{earlier, later}) {
		t.Fatalf("应按时间升序返回闭区间内的两张照片，实际 %v", idsOf(got))
	}
	if len(got[0].People) != 1 || got[0].People[0] != "妈妈" {
		t.Fatalf("人物关联应随条目回填，实际 %+v", got[0].People)
	}
	if slices.Contains(idsOf(got), before) || slices.Contains(idsOf(got), after) || slices.Contains(idsOf(got), noTime) {
		t.Fatalf("范围外和无时间的记忆不应命中：%v", idsOf(got))
	}
}

func TestFaceVectorsClusterIntoPeople(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	memoryVector := func() []float32 {
		v := make([]float32, domain.EmbeddingDim)
		v[0] = 1
		return v
	}
	faceVector := func(first float32) []float32 {
		v := make([]float32, domain.FaceEmbeddingDim)
		v[0], v[1] = first, 1-first
		return v
	}
	add := func(path string, first float32) int64 {
		t.Helper()
		id, err := st.Photos.AddPhotoWithFaces(ctx, domain.Photo{OriginPath: path},
			memoryVector(), []domain.Face{{Embedding: faceVector(first), Box: [4]int{1, 2, 3, 4}, ModelVersion: domain.FaceEmbeddingModelVersion}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second, third := add("/photos/a.jpg", 1), add("/photos/b.jpg", 0.95), add("/photos/c.jpg", -1)

	faces, err := st.Photos.ListFaceEmbeddings(ctx)
	if err != nil || len(faces) != 3 {
		t.Fatalf("应读出 3 张脸，实际 %+v, %v", faces, err)
	}
	if len(faces[0].Embedding) != domain.FaceEmbeddingDim || faces[0].PhotoID != first ||
		faces[0].ModelVersion != domain.FaceEmbeddingModelVersion {
		t.Fatalf("人脸向量、条目 ID 或版本不符：%+v", faces[0])
	}
	assignments := []domain.FaceAssignment{
		{FaceID: faces[0].ID, ClusterID: 0},
		{FaceID: faces[1].ID, ClusterID: 0},
		{FaceID: faces[2].ID, ClusterID: 1},
	}
	if _, err := st.Photos.ApplyFaceClusters(ctx, assignments); err != nil {
		t.Fatal(err)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 2 {
		t.Fatalf("应生成两个人，实际 %+v, %v", people, err)
	}
	if people[0].Count != 2 || people[1].Count != 1 {
		t.Fatalf("人物照片数不符：%+v", people)
	}
	items, err := st.Photos.photosByIDs(ctx, []int64{first, second, third})
	if err != nil || len(items) != 3 || len(items[0].People) != 1 || len(items[2].People) != 1 ||
		items[0].People[0] != items[1].People[0] || items[0].People[0] == items[2].People[0] {
		t.Fatalf("人脸关联回填不符：%+v, %v", items, err)
	}

	// 改名后重新聚类仍复用同一人物，不会出现一个重复的新人物。
	mom := people[0].ID
	if err := st.Photos.RenamePerson(ctx, mom, "妈妈"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Photos.ApplyFaceClusters(ctx, assignments); err != nil {
		t.Fatal(err)
	}
	people, err = st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 2 {
		t.Fatalf("重新聚类不应重复建人物：%+v, %v", people, err)
	}
	got, err := st.Photos.QueryPhotosByPerson(ctx, "妈妈")
	if err != nil || len(got) != 2 {
		t.Fatalf("改名后的簇应仍关联两张照片：%+v, %v", got, err)
	}
}

func idsOf(items []domain.Photo) []int64 {
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids
}

func newClusterStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, context.Background()
}

func testPhotoVector() []float32 {
	v := make([]float32, domain.EmbeddingDim)
	v[0] = 1
	return v
}

func addTestFace(t *testing.T, st *Store, ctx context.Context, name, version string) domain.FaceEmbedding {
	t.Helper()
	embedding := make([]float32, domain.FaceEmbeddingDim)
	embedding[0] = 1
	item := domain.Photo{OriginPath: "/photos/" + name + ".jpg"}
	if _, err := st.Photos.AddPhotoWithFaces(ctx, item, testPhotoVector(),
		[]domain.Face{{Embedding: embedding, Box: [4]int{1, 2, 3, 4}, ModelVersion: version}}); err != nil {
		t.Fatal(err)
	}
	faces, err := st.Photos.ListFaceEmbeddings(ctx)
	if err != nil || len(faces) == 0 {
		t.Fatalf("写入人脸后应能读出：%+v, %v", faces, err)
	}
	return faces[len(faces)-1]
}

func facePersonID(t *testing.T, st *Store, ctx context.Context, faceID int64) sql.NullInt64 {
	t.Helper()
	faces, err := st.Photos.ListFaceEmbeddings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, face := range faces {
		if face.ID == faceID {
			return face.PersonID
		}
	}
	t.Fatalf("找不到人脸 %d", faceID)
	return sql.NullInt64{}
}

func personNamed(t *testing.T, st *Store, ctx context.Context, name string) domain.Person {
	t.Helper()
	people, err := st.Photos.ListPeople(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, person := range people {
		if person.Name == name {
			return person
		}
	}
	t.Fatalf("找不到人物 %q：%+v", name, people)
	return domain.Person{}
}

func TestApplyFaceClustersCreateNewPersonForUnknownCluster(t *testing.T) {
	st, ctx := newClusterStore(t)
	face := addTestFace(t, st, ctx, "new", domain.FaceEmbeddingModelVersion)

	result, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{{FaceID: face.ID, ClusterID: 0}})
	if err != nil {
		t.Fatal(err)
	}
	if result.ClusterCount != 1 || result.ConflictCount != 0 {
		t.Fatalf("全新簇应只创建一个分组且无冲突：%+v", result)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 1 || people[0].Name != "人物 A" || people[0].Count != 1 {
		t.Fatalf("全新簇应创建一个新人物：%+v, %v", people, err)
	}
}

func TestApplyFaceClustersInheritSinglePerson(t *testing.T) {
	st, ctx := newClusterStore(t)
	first := addTestFace(t, st, ctx, "a", domain.FaceEmbeddingModelVersion)
	second := addTestFace(t, st, ctx, "b", domain.FaceEmbeddingModelVersion)
	if _, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 0},
		{FaceID: second.ID, ClusterID: 1},
	}); err != nil {
		t.Fatal(err)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 2 {
		t.Fatalf("初始化应有两个人物：%+v, %v", people, err)
	}
	momID := facePersonID(t, st, ctx, first.ID).Int64
	if err := st.Photos.RenamePerson(ctx, momID, "妈妈"); err != nil {
		t.Fatal(err)
	}
	newFace := addTestFace(t, st, ctx, "c", domain.FaceEmbeddingModelVersion)

	result, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 7},
		{FaceID: second.ID, ClusterID: 8},
		{FaceID: newFace.ID, ClusterID: 7},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ConflictCount != 0 {
		t.Fatalf("单人物簇不应冲突：%+v", result)
	}
	people, err = st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 2 {
		t.Fatalf("继承不应新建人物：%+v, %v", people, err)
	}
	mom := personNamed(t, st, ctx, "妈妈")
	if mom.ID != momID || mom.Count != 2 {
		t.Fatalf("妈妈应继承原人物并新增一张脸：%+v", mom)
	}
	if got := facePersonID(t, st, ctx, newFace.ID); !got.Valid || got.Int64 != momID {
		t.Fatalf("新脸应继承妈妈，实际 %+v", got)
	}
}

func TestApplyFaceClustersConflictKeepsExistingAssignments(t *testing.T) {
	st, ctx := newClusterStore(t)
	first := addTestFace(t, st, ctx, "a", domain.FaceEmbeddingModelVersion)
	second := addTestFace(t, st, ctx, "b", domain.FaceEmbeddingModelVersion)
	third := addTestFace(t, st, ctx, "c", domain.FaceEmbeddingModelVersion)
	if _, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 0},
		{FaceID: second.ID, ClusterID: 1},
		{FaceID: third.ID, ClusterID: 2},
	}); err != nil {
		t.Fatal(err)
	}
	before := []sql.NullInt64{
		facePersonID(t, st, ctx, first.ID),
		facePersonID(t, st, ctx, second.ID),
		facePersonID(t, st, ctx, third.ID),
	}
	unassigned := addTestFace(t, st, ctx, "d", domain.FaceEmbeddingModelVersion)

	result, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 5},
		{FaceID: second.ID, ClusterID: 5},
		{FaceID: third.ID, ClusterID: 5},
		{FaceID: unassigned.ID, ClusterID: 5},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.ConflictCount != 1 || !slices.Equal(result.ConflictFaceIDs,
		[]int64{first.ID, second.ID, third.ID, unassigned.ID}) {
		t.Fatalf("应报告一个冲突簇及全部冲突人脸：%+v", result)
	}
	after := []domain.FaceEmbedding{first, second, third}
	for i, face := range after {
		if got := facePersonID(t, st, ctx, face.ID); got != before[i] {
			t.Fatalf("冲突簇的旧脸 %d 不应被改写：%+v -> %+v", face.ID, before[i], got)
		}
	}
	if got := facePersonID(t, st, ctx, unassigned.ID); got.Valid {
		t.Fatalf("冲突簇里的新脸应保持 NULL，实际 %+v", got)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 3 {
		t.Fatalf("冲突不应创建新人物：%+v, %v", people, err)
	}
}

func TestApplyFaceClustersSplitKeepsSamePerson(t *testing.T) {
	st, ctx := newClusterStore(t)
	first := addTestFace(t, st, ctx, "a", domain.FaceEmbeddingModelVersion)
	second := addTestFace(t, st, ctx, "b", domain.FaceEmbeddingModelVersion)
	if _, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 0},
		{FaceID: second.ID, ClusterID: 0},
	}); err != nil {
		t.Fatal(err)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 1 {
		t.Fatalf("初始化应有一个人：%+v, %v", people, err)
	}
	personID := people[0].ID

	if _, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 3},
		{FaceID: second.ID, ClusterID: 4},
	}); err != nil {
		t.Fatal(err)
	}
	people, err = st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 1 || people[0].ID != personID || people[0].Count != 2 {
		t.Fatalf("一个人物被拆成多个簇后仍应只有原人物：%+v, %v", people, err)
	}
}

func TestApplyFaceClustersIgnoreClusterLabelChange(t *testing.T) {
	st, ctx := newClusterStore(t)
	first := addTestFace(t, st, ctx, "a", domain.FaceEmbeddingModelVersion)
	second := addTestFace(t, st, ctx, "b", domain.FaceEmbeddingModelVersion)
	if _, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 10},
		{FaceID: second.ID, ClusterID: 10},
	}); err != nil {
		t.Fatal(err)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 1 {
		t.Fatalf("初始化应有一个人：%+v, %v", people, err)
	}
	personID := people[0].ID
	if err := st.Photos.RenamePerson(ctx, personID, "妈妈"); err != nil {
		t.Fatal(err)
	}

	if _, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 99},
		{FaceID: second.ID, ClusterID: 99},
	}); err != nil {
		t.Fatal(err)
	}
	mom := personNamed(t, st, ctx, "妈妈")
	if mom.ID != personID || mom.Count != 2 {
		t.Fatalf("簇编号变化不应换人物：%+v", mom)
	}
}

func TestEmbeddingModelVersionWrittenOnInsert(t *testing.T) {
	st, ctx := newClusterStore(t)
	face := addTestFace(t, st, ctx, "a", "custom-version")
	if face.ModelVersion != "custom-version" {
		t.Fatalf("应原样读回写入的模型版本，实际 %q", face.ModelVersion)
	}
}

func TestInsertFacesRejectsEmptyModelVersion(t *testing.T) {
	st, ctx := newClusterStore(t)
	embedding := make([]float32, domain.FaceEmbeddingDim)
	embedding[0] = 1
	_, err := st.Photos.AddPhotoWithFaces(ctx, domain.Photo{OriginPath: "/photos/a.jpg"},
		testPhotoVector(), []domain.Face{{Embedding: embedding, Box: [4]int{1, 2, 3, 4}}})
	if err == nil || !strings.Contains(err.Error(), "版本") {
		t.Fatalf("空模型版本应报错，实际 %v", err)
	}
	faces, err := st.Photos.ListFaceEmbeddings(ctx)
	if err != nil || len(faces) != 0 {
		t.Fatalf("空版本不应落库：%+v, %v", faces, err)
	}
}

func TestMergePeopleWithoutClusterTable(t *testing.T) {
	st, ctx := newClusterStore(t)
	first := addTestFace(t, st, ctx, "a", domain.FaceEmbeddingModelVersion)
	second := addTestFace(t, st, ctx, "b", domain.FaceEmbeddingModelVersion)
	if _, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 0},
		{FaceID: second.ID, ClusterID: 1},
	}); err != nil {
		t.Fatal(err)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 2 {
		t.Fatalf("初始化应有两个人：%+v, %v", people, err)
	}
	targetID := facePersonID(t, st, ctx, first.ID).Int64
	fromID := facePersonID(t, st, ctx, second.ID).Int64
	if err := st.Photos.MergePeople(ctx, []int64{fromID}, targetID); err != nil {
		t.Fatal(err)
	}
	people, err = st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 1 || people[0].ID != targetID || people[0].Count != 2 {
		t.Fatalf("合并后应只剩一个人并有两张脸：%+v, %v", people, err)
	}
	var count int
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='person_clusters'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("person_clusters 表不应存在")
	}
}

// TestReopenKeepsExistingData 确认重新打开同一个数据库不会清空已有数据：
// 启动时只会幂等地执行 CREATE TABLE IF NOT EXISTS，不做任何重建或清表。
func TestReopenKeepsExistingData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ark.db")
	ctx := context.Background()
	st, err := InitAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Settings.SetSetting(ctx, "llm.provider", "deepseek"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Photos.AddPerson(ctx, "妈妈"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err = InitAt(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got, err := st.Settings.GetSetting(ctx, "llm.provider"); err != nil || got != "deepseek" {
		t.Fatalf("重新打开后设置丢失：%q, %v", got, err)
	}
	var people int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM people`).Scan(&people); err != nil || people != 1 {
		t.Fatalf("重新打开后人物数据丢失：%d, %v", people, err)
	}
}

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

// TestSchemaTimeColumnsAreIntegerMillis 锁定时间存储约定：库里所有时间列都是
// INTEGER（UTC 毫秒时间戳），不再有带/不带时区的 TIMESTAMP 文本。
func TestSchemaTimeColumnsAreIntegerMillis(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	rows, err := st.db.Query(`SELECT m.name, p.name, p.type
		FROM sqlite_master m JOIN pragma_table_info(m.name) p
		WHERE m.type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	timeColumns := map[string]bool{
		"created_at": true, "updated_at": true, "create_time": true, "update_time": true,
		"started_at": true, "finished_at": true, "ts_start": true, "timestamp": true,
	}
	seen := map[string]bool{}
	for rows.Next() {
		var table, column, columnType string
		if err := rows.Scan(&table, &column, &columnType); err != nil {
			t.Fatal(err)
		}
		if !timeColumns[column] {
			continue
		}
		seen[column] = true
		if columnType != "INTEGER" {
			t.Errorf("%s.%s 应为 INTEGER 毫秒时间戳，实际声明为 %q", table, column, columnType)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for name := range timeColumns {
		if !seen[name] {
			t.Errorf("schema 中没有找到时间列 %s", name)
		}
	}
}

// TestSchemaTimeDefaultIsMillis 默认值也必须是毫秒整数：不能退回
// CURRENT_TIMESTAMP 的 UTC 文本。
func TestSchemaTimeDefaultIsMillis(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	before := time.Now().UnixMilli()
	if _, err := st.db.Exec(`INSERT INTO source_videos(origin_path) VALUES ('/v.mp4')`); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UnixMilli()

	var created int64
	if err := st.db.QueryRow(`SELECT created_at FROM source_videos`).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if created < before || created > after {
		t.Fatalf("默认 created_at 应为当前 UTC 毫秒时间戳（%d..%d），实际 %d", before, after, created)
	}
}

// TestPhotoTsStartRoundTripsAsUTCMillis 带时区的拍摄时间写入后应存成同一时刻的
// UTC 毫秒整数，回读仍等于原时刻，且不依赖写入方所在的时区。
func TestPhotoTsStartRoundTripsAsUTCMillis(t *testing.T) {
	st, err := InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	zone := time.FixedZone("UTC+8", 8*3600)
	when := time.Date(2024, 3, 5, 18, 30, 0, 123000000, zone)
	vector := make([]float32, domain.EmbeddingDim)
	vector[0] = 1
	id, err := st.Photos.AddPhoto(ctx, domain.Photo{OriginPath: "/photos/time.jpg", TsStart: &when}, vector)
	if err != nil {
		t.Fatal(err)
	}

	var tsType string
	var stored int64
	if err := st.db.QueryRow(`SELECT typeof(ts_start), ts_start FROM source_photos WHERE id=?`, id).Scan(&tsType, &stored); err != nil {
		t.Fatal(err)
	}
	if tsType != "integer" || stored != when.UnixMilli() {
		t.Fatalf("ts_start 应存为整数 %d，实际 %q %d", when.UnixMilli(), tsType, stored)
	}

	got, err := st.Photos.QueryPhotoTimeline(ctx, when.Add(-time.Hour), when.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].TsStart == nil || !got[0].TsStart.Equal(when) {
		t.Fatalf("回读的拍摄时间应为 %v，实际 %+v", when, got)
	}
	if got[0].TsStart.Location() != time.UTC {
		t.Errorf("回读时间应位于 UTC，实际 %v", got[0].TsStart.Location())
	}
}
