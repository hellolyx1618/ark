package service_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
)

func newService(t *testing.T, fake *sidecartest.Fake) (*testServices, *store.Store) {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return mustService(t, st, fake.Start(t)), st
}

func TestNewServiceRejectsInvalidStoredHFEndpoint(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Settings.SetSetting(context.Background(), service.SettingHFEndpoint, "not-a-url"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.NewSettingsService(st, nil); err == nil {
		t.Fatal("已保存的本地模型端点无效时，构建设置服务应返回错误")
	}
}

// testServices 只用于测试：把各具体服务组合在一起，方便测试同时验证多个用例。
type testServices struct {
	*service.PhotoService
	*service.ConversationService
	*service.WorkspaceFileService
	*service.ImportService
	*service.SettingsService
	*service.LocalModelService
}

func (s *testServices) Close() { s.ImportService.Close() }

func mustServices(t *testing.T, st *store.Store, client *sidecar.Client, manager service.LocalServiceManager) *testServices {
	t.Helper()
	paths, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	photos := service.NewPhotoService(st.Photos, client, nil)
	photos.SetOriginalsDir(filepath.Join(t.TempDir(), "originals"))
	settings, err := service.NewSettingsService(st, manager)
	if err != nil {
		t.Fatal(err)
	}
	imports, err := service.NewImportService(st.ImportTasks, st.Photos, client, photos)
	if err != nil {
		t.Fatal(err)
	}
	return &testServices{
		PhotoService:         photos,
		ConversationService:  service.NewConversationService(st),
		WorkspaceFileService: service.NewWorkspaceFileService(st),
		ImportService:        imports,
		SettingsService:      settings,
		LocalModelService:    service.NewLocalModelService(client, manager, paths),
	}
}

func mustService(t *testing.T, st *store.Store, client *sidecar.Client) *testServices {
	return mustServices(t, st, client, nil)
}

func mustServiceWithManager(t *testing.T, st *store.Store, client *sidecar.Client, manager service.LocalServiceManager) *testServices {
	return mustServices(t, st, client, manager)
}

func TestImportPathsStoresEachPhotoOnce(t *testing.T) {
	svc, _ := newService(t, &sidecartest.Fake{Caption: "海边日落"})
	var got []service.ImportProgressPayload
	report := func(p service.ImportProgressPayload) { got = append(got, p) }

	if err := svc.ImportPaths(context.Background(), []string{"/photos/a.jpg", "/photos/b.jpg"}, report); err != nil {
		t.Fatalf("ImportPaths: %v", err)
	}
	if len(got) != 2 || got[0].State != service.ImportDone || got[1].State != service.ImportDone ||
		got[0].ItemID == 0 || got[1].ItemID == got[0].ItemID || got[0].Caption != "海边日落" {
		t.Fatalf("两张照片都应导入成功并各有 ID 与描述，实际 %+v", got)
	}
	if n := svc.PhotoCount(); n != 2 {
		t.Errorf("导入后应有 2 张照片，实际 %d", n)
	}

	// 再导入一次同样的文件：跳过，媒体库不会出现重复的条目。
	got = nil
	if err := svc.ImportPaths(context.Background(), []string{"/photos/a.jpg", "/photos/c.jpg"}, report); err != nil {
		t.Fatalf("ImportPaths: %v", err)
	}
	if len(got) != 2 || got[0].State != service.ImportSkipped || got[1].State != service.ImportDone {
		t.Errorf("已导入的应跳过、新的应导入，实际 %+v", got)
	}
	if n := svc.PhotoCount(); n != 3 {
		t.Errorf("再次导入后应有 3 张照片，实际 %d", n)
	}
}

func TestImportPathsClustersFacesAfterBatch(t *testing.T) {
	face := sidecar.Face{Box: [4]int{1, 2, 3, 4}, Embedding: sidecartest.FaceVector(1)}
	fake := &sidecartest.Fake{Caption: "合影", Faces: []sidecar.Face{face}, Clusters: []int{0, 0}}
	svc, st := newService(t, fake)
	if err := svc.ImportPaths(context.Background(), []string{"/photos/a.jpg", "/photos/b.jpg"}, nil); err != nil {
		t.Fatalf("ImportPaths: %v", err)
	}
	people, err := st.Photos.ListPeople(context.Background())
	if err != nil || len(people) != 1 || people[0].Count != 2 {
		t.Fatalf("两张照片的人脸应聚成一个人物：%+v, %v", people, err)
	}
	calls := fake.ClusterCalls()
	if len(calls) != 1 || len(calls[0]) != 2 {
		t.Fatalf("导入一批后应聚类一次，实际 %d 次：%+v", len(calls), calls)
	}
}

func TestImportPathsReportsWhyAFileFailed(t *testing.T) {
	// 一张照片失败不影响后面的照片；失败原因原样交给调用方显示。
	svc, _ := newService(t, &sidecartest.Fake{PhotoStatus: http.StatusUnprocessableEntity})
	var got []service.ImportProgressPayload
	err := svc.ImportPaths(context.Background(), []string{"/photos/a.jpg", "/photos/b.jpg"},
		func(p service.ImportProgressPayload) { got = append(got, p) })
	if err != nil {
		t.Fatalf("单个文件失败不应中断导入：%v", err)
	}
	for _, p := range got {
		if p.State != service.ImportFailed || !strings.Contains(p.Error, "说明") || p.ItemID != 0 {
			t.Errorf("应报告失败及原因，实际 %+v", p)
		}
	}
	if n := svc.PhotoCount(); n != 0 {
		t.Errorf("失败的文件不应入库，实际有 %d 张照片", n)
	}
}

func TestImportPathsNeedsRunningSidecar(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// 指向一个已经关闭的地址，模拟本地服务没有启动。
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	svc := mustService(t, st, sidecar.NewClientWithURL(url, srv.Client()))

	if err := svc.ImportPaths(context.Background(), []string{"/photos/a.jpg"}, nil); !errors.Is(err, service.ErrSidecarUnavailable) {
		t.Errorf("本地服务没有运行时应为 ErrSidecarUnavailable，实际 %v", err)
	}
	if svc.SidecarReady() {
		t.Error("本地服务没有运行时 SidecarReady 应为 false")
	}
}

func TestImportPathsStopsWhenSidecarQuitsMidway(t *testing.T) {
	// 第一张照片加工到一半时本地服务不可用：这一批立即停止，不再报告任何文件。
	svc, _ := newService(t, &sidecartest.Fake{Caption: "海边日落", EmbedStatus: http.StatusServiceUnavailable})
	var got []service.ImportProgressPayload
	err := svc.ImportPaths(context.Background(), []string{"/photos/a.jpg", "/photos/b.jpg"},
		func(p service.ImportProgressPayload) { got = append(got, p) })
	if !errors.Is(err, service.ErrSidecarUnavailable) {
		t.Errorf("中途失联时应为 ErrSidecarUnavailable，实际 %v", err)
	}
	if len(got) != 0 {
		t.Errorf("中途失联时不应再报告文件，实际 %+v", got)
	}
}

func TestImportPathsRejectsASecondBatchWhileRunning(t *testing.T) {
	started := make(chan string, 1)
	release := make(chan struct{})
	svc, _ := newService(t, &sidecartest.Fake{Caption: "海边日落", Started: started, Release: release})

	done := make(chan error, 1)
	go func() { done <- svc.ImportPaths(context.Background(), []string{"/photos/a.jpg"}, nil) }()
	<-started // 第一批正在加工
	err := svc.ImportPaths(context.Background(), []string{"/photos/b.jpg"}, nil)
	close(release)
	if !errors.Is(err, service.ErrImportRunning) {
		t.Errorf("导入进行中再次导入应为 ErrImportRunning，实际 %v", err)
	}
	if err := <-done; err != nil {
		t.Errorf("第一批导入：%v", err)
	}
	// 第一批结束后可以再次导入。
	if err := svc.ImportPaths(context.Background(), []string{"/photos/b.jpg"}, nil); err != nil {
		t.Errorf("第一批结束后应能再次导入：%v", err)
	}
}

func TestSearchUsesQueryPriorityAndReturnsMemories(t *testing.T) {
	fake := &sidecartest.Fake{Caption: "unused"}
	svc, st := newService(t, fake)
	ctx := context.Background()
	for _, caption := range []string{"海边日落，两人并肩坐在礁石上", "深夜在办公室加班"} {
		if _, err := st.Photos.AddPhoto(ctx, domain.Photo{Caption: caption}, sidecartest.Vector(3)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.Search(ctx, "找找海边的照片", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("应检索到两张照片，实际 %+v", got)
	}
	captions := map[string]bool{}
	for _, item := range got {
		captions[item.Caption] = true
	}
	if !captions["海边日落，两人并肩坐在礁石上"] || !captions["深夜在办公室加班"] {
		t.Errorf("返回的记忆不符：%+v", got)
	}
	// 替身对所有文本返回同一个向量，所以这里只核对问句确实按查询优先级处理；
	// 真正的语义排序由 pipeline 的端到端测试（真实模型）验证。
	calls := fake.Calls()
	if len(calls) != 1 || calls[0].Priority != sidecar.PriorityQuery || len(calls[0].Texts) != 1 || calls[0].Texts[0] != "找找海边的照片" {
		t.Errorf("问句应按查询优先级向量化，实际 %+v", calls)
	}
}

func TestSearchFiltersWeakMatches(t *testing.T) {
	fake := &sidecartest.Fake{EmbedVector: sidecartest.Vector(9)}
	svc, st := newService(t, fake)
	ctx := context.Background()
	if _, err := st.Photos.AddPhoto(ctx, domain.Photo{Caption: "婚纱照"}, sidecartest.Vector(3)); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Search(ctx, "hi", 5)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("无关问句应被过滤，实际 %+v", got)
	}
}

func TestSearchNeedsRunningSidecar(t *testing.T) {
	svc, _ := newService(t, &sidecartest.Fake{HealthStatus: http.StatusServiceUnavailable})
	if _, err := svc.Search(context.Background(), "找找照片", 5); !errors.Is(err, service.ErrSidecarUnavailable) {
		t.Errorf("本地服务不可用时 Search 应报 ErrSidecarUnavailable，实际 %v", err)
	}
}

func TestStatusCountsMemories(t *testing.T) {
	svc, _ := newService(t, &sidecartest.Fake{Caption: "海边日落"})
	if n := svc.PhotoCount(); n != 0 {
		t.Errorf("空库照片数应为 0，实际 %d", n)
	}
	if !svc.SidecarReady() {
		t.Error("本地服务在运行时 SidecarReady 应为 true")
	}
}

func addFaceForService(t *testing.T, st *store.Store, path, version string) domain.FaceEmbedding {
	t.Helper()
	ctx := context.Background()
	if _, err := st.Photos.AddPhotoWithFaces(ctx, domain.Photo{OriginPath: path},
		sidecartest.Vector(3), []domain.Face{{
			Embedding: sidecartest.FaceVector(1), Box: [4]int{1, 2, 3, 4}, ModelVersion: version,
		}}); err != nil {
		t.Fatal(err)
	}
	faces, err := st.Photos.ListFaceEmbeddings(ctx)
	if err != nil || len(faces) == 0 {
		t.Fatalf("写入人脸后应能读出：%+v, %v", faces, err)
	}
	return faces[len(faces)-1]
}

func TestReclusterFacesRejectsMixedModelVersions(t *testing.T) {
	fake := &sidecartest.Fake{Clusters: []int{0, 0}}
	svc, st := newService(t, fake)
	ctx := context.Background()
	addFaceForService(t, st, "/photos/a.jpg", domain.FaceEmbeddingModelVersion)
	addFaceForService(t, st, "/photos/b.jpg", "other-version")

	_, err := svc.ReclusterFaces(ctx)
	if err == nil || !strings.Contains(err.Error(), "暂不支持跨版本聚类") {
		t.Fatalf("混用版本应直接报错，实际 %v", err)
	}
	if calls := fake.ClusterCalls(); len(calls) != 0 {
		t.Fatalf("版本混用时不应调用 sidecar 聚类，实际 %d 次", len(calls))
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 0 {
		t.Fatalf("报错前不应创建人物：%+v, %v", people, err)
	}
}

func TestReclusterFacesReportsConflicts(t *testing.T) {
	fake := &sidecartest.Fake{Clusters: []int{0, 0, 0}}
	svc, st := newService(t, fake)
	ctx := context.Background()
	first := addFaceForService(t, st, "/photos/a.jpg", domain.FaceEmbeddingModelVersion)
	second := addFaceForService(t, st, "/photos/b.jpg", domain.FaceEmbeddingModelVersion)
	third := addFaceForService(t, st, "/photos/c.jpg", domain.FaceEmbeddingModelVersion)
	if _, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: first.ID, ClusterID: 0},
		{FaceID: second.ID, ClusterID: 1},
		{FaceID: third.ID, ClusterID: 2},
	}); err != nil {
		t.Fatal(err)
	}

	result, err := svc.ReclusterFaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if result.ClusterCount != 1 || result.ConflictCount != 1 || len(result.ConflictFaceIDs) != 3 {
		t.Fatalf("应报告 1 个簇和 1 个冲突簇：%+v", result)
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 3 {
		t.Fatalf("冲突不应合并或删除人物：%+v, %v", people, err)
	}
}
