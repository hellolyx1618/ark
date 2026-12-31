package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

import (
	"github.com/egoist/mygo/ui"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func openPeoplePage(t *testing.T, a *App, tt *ui.Tester) {
	t.Helper()
	if err := tt.Click("人物"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.People.Items.Peek()) > 0 })
}

func seedPeopleStore(t *testing.T) (*store.Store, int64) {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, item := range []domain.Photo{
		{OriginPath: "/photos/a.jpg", Caption: "和妈妈的合影", People: []string{"妈妈"}},
		{OriginPath: "/photos/b.jpg", Caption: "和爸爸的合影", People: []string{"爸爸"}},
	} {
		if _, err := st.Photos.AddPhoto(ctx, item, sidecartest.Vector(3)); err != nil {
			t.Fatal(err)
		}
	}
	people, err := st.Photos.ListPeople(ctx)
	if err != nil || len(people) != 2 {
		t.Fatalf("初始化人物失败：%+v, %v", people, err)
	}
	for _, p := range people {
		if p.Name == "妈妈" {
			return st, p.ID
		}
	}
	t.Fatal("没有找到妈妈人物")
	return nil, 0
}

func seedFaceStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	memoryVector := sidecartest.Vector(3)
	for _, path := range []string{"/photos/a.jpg", "/photos/b.jpg"} {
		face := domain.Face{Embedding: sidecartest.FaceVector(1), Box: [4]int{1, 2, 3, 4}, ModelVersion: domain.FaceEmbeddingModelVersion}
		if _, err := st.Photos.AddPhotoWithFaces(ctx, domain.Photo{OriginPath: path},
			memoryVector, []domain.Face{face}); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func TestPeoplePageClustersFaces(t *testing.T) {
	st := seedFaceStore(t)
	defer st.Close()
	fake := &sidecartest.Fake{Clusters: []int{0, 0}}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	if err := tt.Click("人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("更多人物操作") {
		t.Fatal("人物页缺少更多人物操作入口")
	}
	if err := tt.Click("更多人物操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("重新聚类人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("开始重新聚类"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.People.Items.Peek()) == 1 })
	if !tt.HasText("人物 A") || !tt.HasText("2 张照片") {
		t.Errorf("聚类后应显示新人物及照片数：%+v", a.People.Items.Peek())
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageListsAndOpensTimeline(t *testing.T) {
	st, _ := seedPeopleStore(t)
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	for _, want := range []string{"妈妈", "爸爸", "1 张照片", "全部", "待命名", "我", "已忽略"} {
		if !tt.HasText(want) {
			t.Errorf("人物页缺少 %q", want)
		}
	}
	if tt.HasText("手动添加") {
		t.Fatal("人物页不应再有手动添加入口")
	}

	if err := tt.Click("妈妈"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return a.Page.Peek() == "media" && slices.Contains(a.Media.Filters.Peek().People, "妈妈") && tt.HasText("和妈妈的合影")
	})
	uitest.CheckClean(t, tt)
}

func TestPeoplePageRenamesPerson(t *testing.T) {
	st, momID := seedPeopleStore(t)
	defer st.Close()
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	a.People.Editing.Set(momID)
	a.People.Draft.Set("母亲")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		for _, p := range a.People.Items.Peek() {
			if p.Name == "母亲" {
				return true
			}
		}
		return false
	})
	for _, p := range a.People.Items.Peek() {
		if p.Name == "妈妈" {
			t.Error("旧名字不应再出现在人物列表")
		}
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageShowsConflictNotice(t *testing.T) {
	st := seedFaceStore(t)
	defer st.Close()
	ctx := context.Background()
	faces, err := st.Photos.ListFaceEmbeddings(ctx)
	if err != nil || len(faces) != 2 {
		t.Fatalf("应有两个人脸：%+v, %v", faces, err)
	}
	if _, err := st.Photos.ApplyFaceClusters(ctx, []domain.FaceAssignment{
		{FaceID: faces[0].ID, ClusterID: 0},
		{FaceID: faces[1].ID, ClusterID: 1},
	}); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{Clusters: []int{0, 0}}).Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)
	if err := tt.Click("更多人物操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("重新聚类人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("开始重新聚类"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.People.Notice.Peek() != "" })
	notice := a.People.Notice.Peek()
	if !strings.Contains(notice, "1 个冲突") {
		t.Fatalf("应提示冲突数量，实际 %q", notice)
	}
	if !tt.HasText(notice) {
		t.Fatalf("冲突提示应显示在人物页：%q", notice)
	}
	uitest.CheckClean(t, tt)
}

func TestPeoplePageSetsOwner(t *testing.T) {
	st, momID := seedPeopleStore(t)
	defer st.Close()
	ps := newTestPersonal(t)
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), ps)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, a, tt)

	if err := tt.Click("更多操作：妈妈"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("设为我：妈妈"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		id, ok := ps.OwnerPersonID()
		return ok && id == momID && strings.Contains(a.People.Notice.Peek(), "设为本人")
	})
	if !strings.Contains(a.People.Notice.Peek(), "设为本人") {
		t.Fatalf("设置本人后的提示不正确：%q", a.People.Notice.Peek())
	}
	uitest.CheckClean(t, tt)
}

// seedPeopleSnapshotStore 在媒体库快照的两位人物之外再补六位，让页面像真实
// 人物页一样铺满网格；人像是原型目录里的占位素材。
func seedPeopleSnapshotStore(t *testing.T) (*store.Store, *contextfiles.Store) {
	t.Helper()
	st := seedMediaSnapshotStore(t)
	ps := newTestPersonal(t)
	ctx := context.Background()
	add := func(name, file string, day time.Time) {
		t.Helper()
		path := writeTestPhoto(t, file)
		if _, err := st.Photos.AddPhoto(ctx, domain.Photo{
			OriginPath: path, TsStart: &day, People: []string{name},
		}, sidecartest.Vector(3)); err != nil {
			t.Fatal(err)
		}
	}
	add("小林", "face-e.jpg", time.Date(2026, 11, 25, 12, 0, 0, 0, time.Local))
	add("妈妈", "face-f.jpg", time.Date(2026, 11, 28, 12, 0, 0, 0, time.Local))
	add("人物 C", "face-c.jpg", time.Date(2026, 11, 18, 12, 0, 0, 0, time.Local))
	add("人物 D", "face-d.jpg", time.Date(2026, 10, 3, 12, 0, 0, 0, time.Local))
	add("人物 E", "face-h.jpg", time.Date(2026, 9, 20, 12, 0, 0, 0, time.Local))
	add("人物 F", "face-g.jpg", time.Date(2026, 8, 2, 12, 0, 0, 0, time.Local))

	people, err := st.Photos.ListPeople(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range people {
		if p.Name == "小林" {
			if err := ps.Write(contextfiles.User, contextfiles.SetOwner("", p.ID, p.Name)); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	return st, ps
}

func TestPeopleSnapshots(t *testing.T) {
	for _, c := range []struct {
		name string
		dark bool
	}{
		{"people-redesign-light", false},
		{"people-redesign-dark", true},
	} {
		st, ps := seedPeopleSnapshotStore(t)
		a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), ps)
		tt := ui.NewTesterWith(mount(a), 1440, 1000, ui.TesterOptions{Dark: c.dark})
		openPeoplePage(t, a, tt)
		uitest.WaitUntil(t, tt, func() bool { return a.thumbs.Version.Peek() >= 7 })
		tt.Frame()
		uitest.Save(t, tt.Image(), c.name)
		uitest.CheckClean(t, tt)
		tt.Close()
	}
}
