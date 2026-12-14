package gui

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/personal"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

func openPeoplePage(t *testing.T, sh *Shell, tt *ui.Tester) {
	t.Helper()
	if err := tt.Click("人物"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool { return len(sh.People.Peek()) > 0 })
}

func seedPeopleStore(t *testing.T) (*store.Store, int64) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, item := range []store.Photo{
		{OriginPath: "/photos/a.jpg", Caption: "和妈妈的合影", People: []string{"妈妈"}},
		{OriginPath: "/photos/b.jpg", Caption: "和爸爸的合影", People: []string{"爸爸"}},
	} {
		if _, err := st.AddPhoto(ctx, item, sidecartest.Vector(3)); err != nil {
			t.Fatal(err)
		}
	}
	people, err := st.ListPeople(ctx)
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
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	memoryVector := sidecartest.Vector(3)
	for _, path := range []string{"/photos/a.jpg", "/photos/b.jpg"} {
		face := store.Face{Embedding: sidecartest.FaceVector(1), Box: [4]int{1, 2, 3, 4}, ModelVersion: store.FaceEmbeddingModelVersion}
		if _, err := st.AddPhotoWithFaces(ctx, store.Photo{OriginPath: path},
			memoryVector, []store.Face{face}); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func TestPeoplePageClustersFaces(t *testing.T) {
	st := seedFaceStore(t)
	defer st.Close()
	fake := &sidecartest.Fake{Clusters: []int{0, 0}}
	sh := New(app.NewService(st, fake.Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	if err := tt.Click("人物"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("重新聚类") {
		t.Fatal("人物页缺少重新聚类入口")
	}
	if err := tt.Click("重新聚类"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool { return len(sh.People.Peek()) == 1 })
	if !tt.HasText("人物 A") || !tt.HasText("2 张") {
		t.Errorf("聚类后应显示新人物及照片数：%+v", sh.People.Peek())
	}
	checkClean(t, tt)
}

func TestPeoplePageListsAndOpensTimeline(t *testing.T) {
	st, _ := seedPeopleStore(t)
	defer st.Close()
	sh := New(app.NewService(st, (&sidecartest.Fake{}).Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, sh, tt)

	for _, want := range []string{"妈妈", "爸爸", "1 张", "手动添加"} {
		if !tt.HasText(want) {
			t.Errorf("人物页缺少 %q", want)
		}
	}

	if err := tt.Click("妈妈"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool {
		return sh.Page.Peek() == "memories" && sh.MemoryPerson.Peek() == "妈妈" && tt.HasText("和妈妈的合影")
	})
	checkClean(t, tt)
}

func TestPeoplePageRenamesPerson(t *testing.T) {
	st, momID := seedPeopleStore(t)
	defer st.Close()
	sh := New(app.NewService(st, (&sidecartest.Fake{}).Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, sh, tt)

	sh.PeopleEditing.Set(momID)
	sh.PeopleDraft.Set("母亲")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool {
		for _, p := range sh.People.Peek() {
			if p.Name == "母亲" {
				return true
			}
		}
		return false
	})
	for _, p := range sh.People.Peek() {
		if p.Name == "妈妈" {
			t.Error("旧名字不应再出现在人物列表")
		}
	}
	checkClean(t, tt)
}

func TestPeoplePageShowsConflictNotice(t *testing.T) {
	st := seedFaceStore(t)
	defer st.Close()
	ctx := context.Background()
	faces, err := st.ListFaceEmbeddings(ctx)
	if err != nil || len(faces) != 2 {
		t.Fatalf("应有两个人脸：%+v, %v", faces, err)
	}
	if _, err := st.ApplyFaceClusters(ctx, []store.FaceAssignment{
		{FaceID: faces[0].ID, ClusterID: 0},
		{FaceID: faces[1].ID, ClusterID: 1},
	}); err != nil {
		t.Fatal(err)
	}
	sh := New(app.NewService(st, (&sidecartest.Fake{Clusters: []int{0, 0}}).Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	if err := tt.Click("人物"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("重新聚类"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool { return sh.PeopleNotice.Peek() != "" })
	notice := sh.PeopleNotice.Peek()
	if !strings.Contains(notice, "1 个冲突") {
		t.Fatalf("应提示冲突数量，实际 %q", notice)
	}
	if !tt.HasText(notice) {
		t.Fatalf("冲突提示应显示在人物页：%q", notice)
	}
	checkClean(t, tt)
}

func TestPeoplePageSetsOwner(t *testing.T) {
	st, momID := seedPeopleStore(t)
	defer st.Close()
	ps := personal.New(t.TempDir())
	sh := NewWithPersonal(app.NewService(st, (&sidecartest.Fake{}).Start(t)), ps)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openPeoplePage(t, sh, tt)

	if err := tt.Click("设为我：妈妈"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool {
		id, ok := ps.OwnerPersonID()
		return ok && id == momID && strings.Contains(sh.PeopleNotice.Peek(), "设为本人")
	})
	if !strings.Contains(sh.PeopleNotice.Peek(), "设为本人") {
		t.Fatalf("设置本人后的提示不正确：%q", sh.PeopleNotice.Peek())
	}
	checkClean(t, tt)
}
