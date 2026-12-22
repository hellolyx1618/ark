package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// seedMediaSnapshotStore 用原型里的示例内容造一个小的媒体库，供布局快照和回归测试。
func seedMediaSnapshotStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	add := func(file string, day time.Time, place string, people []string, caption string) {
		t.Helper()
		path := "../../docs/mockups/media-library-redesign/assets/" + file
		if _, err := st.Photos.AddPhoto(ctx, model.Photo{
			OriginPath: path, TsStart: &day, PlaceName: place, People: people, Caption: caption,
		}, sidecartest.Vector(3)); err != nil {
			t.Fatal(err)
		}
	}
	add("wedding-1.jpg", time.Date(2026, 12, 10, 9, 40, 0, 0, time.Local), "北京 · 故宫", []string{"人物 A", "人物 B"},
		"一对男女站在一座传统中式宫殿前，女子身穿红色长裙，裙摆飘扬，手捧花束，男子身着深蓝色西装，两人手牵手面向彼此。背景是红墙金瓦的古典建筑，配有石阶、石栏和修剪整齐的绿植，天空阴沉。这是一张婚纱照。")
	add("wedding-2.jpg", time.Date(2026, 12, 10, 11, 25, 0, 0, time.Local), "北京 · 故宫", []string{"人物 A", "人物 B"},
		"一对新人站在中式庭院的石阶上，女子身着红色长裙，红色绸带在风中飘扬，男子站在她身后微笑。背景是传统中式建筑群，有飞檐、石雕和香炉，天空阴沉。这是一张婚纱照。")
	add("ginkgo-1.jpg", time.Date(2026, 11, 2, 16, 12, 0, 0, time.Local), "北京 · 东城", []string{"人物 A"},
		"傍晚的银杏树下，两个人并肩走过落满黄叶的小路。阳光从树梢间漏下来，把整条路染成金色。")
	add("ginkgo-2.jpg", time.Date(2026, 11, 2, 16, 30, 0, 0, time.Local), "北京 · 东城", []string{"人物 A"},
		"深秋的街道旁，一排银杏树变得金黄。蓝天、路灯和驶过的车，是下班路上遇见的秋天。")
	return st
}

// TestMediaSnapshots 把改版后的媒体库时间轴在浅色 / 深色和筛选面板展开时各画一帧，
// 存成 PNG 供人工查看（与 TestSnapshot 的做法一致，不做像素级断言）。
func TestMediaSnapshots(t *testing.T) {
	for _, c := range []struct {
		name string
		dark bool
	}{
		{"media-batch1-light", false},
		{"media-batch1-dark", true},
	} {
		st := seedMediaSnapshotStore(t)
		a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), nil)
		tt := ui.NewTesterWith(mount(a), 1440, 1000, ui.TesterOptions{Dark: c.dark})
		openMediaPage(t, a, tt)
		uitest.WaitUntil(t, tt, func() bool { return a.thumbs.Version.Peek() >= 4 })
		tt.Frame()
		uitest.Save(t, tt.Image(), c.name)
		if !c.dark {
			if err := tt.Hover("照片 1"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch3-hover")
			if err := tt.Click("选择照片 1"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch3-selected")
			if err := tt.Click("取消选择"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click("照片 1"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch3-detail")
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if err := tt.Click("添加筛选"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch1-filter")
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if err := tt.Focus("搜索媒体库"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch2-search-suggestions")
			tt.Type("穿红裙子的婚礼")
			tt.Frame()
			tt.Advance(350 * time.Millisecond)
			uitest.WaitUntil(t, tt, func() bool { return a.Media.Search.Peek().Status == media.SearchReady })
			tt.Frame()
			uitest.Save(t, tt.Image(), "media-batch2-search-results")
		}
		uitest.CheckClean(t, tt)
		tt.Close()
		st.Close()
	}
}
