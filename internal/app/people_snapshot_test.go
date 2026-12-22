package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// seedPeopleSnapshotStore 在媒体库快照的两位人物之外再补六位，让页面像真实
// 人物页一样铺满网格；人像是原型目录里的占位素材。
func seedPeopleSnapshotStore(t *testing.T) (*store.Store, *contextfiles.Store) {
	t.Helper()
	st := seedMediaSnapshotStore(t)
	ps := newTestPersonal(t)
	ctx := context.Background()
	add := func(name, file string, day time.Time) {
		t.Helper()
		path := "../../docs/mockups/people-redesign/assets/" + file
		if _, err := st.Photos.AddPhoto(ctx, model.Photo{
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
