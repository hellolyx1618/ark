package gui

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

func openMemoryPage(t *testing.T, sh *Shell, tt *ui.Tester) {
	t.Helper()
	if err := tt.Click("记忆"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, func() bool { return tt.HasText("还没有符合条件的记忆") || tt.HasText("2023 年") })
}

func TestMemoryTimelineGroupsByDay(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	moment := time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		item := store.Item{
			SourceType: "photo",
			OriginPath: fmt.Sprintf("/photos/beach-%02d.jpg", i),
			Caption:    fmt.Sprintf("海边日落，两人并肩坐在礁石上，第 %d 张", i),
			TsStart:    &moment,
		}
		if i < 2 {
			item.PlaceName = "青岛"
			item.People = []string{"妈妈"}
		}
		if _, err := st.AddItem(ctx, item, sidecartest.Vector(3)); err != nil {
			t.Fatal(err)
		}
	}
	sh := New(app.NewService(st, (&sidecartest.Fake{}).Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMemoryPage(t, sh, tt)

	for _, want := range []string{"2023 年", "7 月 14 日 · 周五", "青岛", "妈妈", "共 10 张", "+2", "海边日落"} {
		if !tt.HasText(want) {
			t.Errorf("时间轴缺少 %q", want)
		}
	}
	checkClean(t, tt)
}

func TestMemoryTimelineEmptyState(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sh := New(app.NewService(st, (&sidecartest.Fake{}).Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMemoryPage(t, sh, tt)
	if !tt.HasText("还没有符合条件的记忆") {
		t.Error("空库时应显示空状态")
	}
	checkClean(t, tt)
}

func TestMemoryTimelineLoadsRealThumbnail(t *testing.T) {
	photoPath := filepath.Join(t.TempDir(), "photo.jpg")
	file, err := os.Create(photoPath)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 16), G: uint8(y * 16), B: 128, A: 255})
		}
	}
	if err := jpeg.Encode(file, img, nil); err != nil {
		t.Fatal(err)
	}
	file.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	moment := time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)
	if _, err := st.AddItem(context.Background(), store.Item{
		SourceType: "photo", OriginPath: photoPath, Caption: "真实照片", TsStart: &moment,
	}, sidecartest.Vector(3)); err != nil {
		t.Fatal(err)
	}
	sh := New(app.NewService(st, (&sidecartest.Fake{}).Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMemoryPage(t, sh, tt)
	waitUntil(t, tt, func() bool { return sh.ThumbVersion.Peek() > 0 })
	if sh.photoThumbs[photoPath] == nil {
		t.Error("真实照片应被解码并缓存为缩略图")
	}
	checkClean(t, tt)
}

func TestMemoryTimelineLoadsHEICThumbnail(t *testing.T) {
	photoPath := filepath.Join("..", "..", "sidecar", "tests", "fixtures", "sample.heic")
	if _, err := os.Stat(photoPath); err != nil {
		t.Fatalf("缺少 HEIC 测试素材：%v", err)
	}

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	moment := time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)
	if _, err := st.AddItem(context.Background(), store.Item{
		SourceType: "photo", OriginPath: photoPath, Caption: "HEIC 照片", TsStart: &moment,
	}, sidecartest.Vector(3)); err != nil {
		t.Fatal(err)
	}
	thumbDone := make(chan struct{}, 1)
	fake := &sidecartest.Fake{ThumbChecked: thumbDone}
	sh := New(app.NewService(st, fake.Start(t)))
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	openMemoryPage(t, sh, tt)
	select {
	case <-thumbDone:
	case <-time.After(5 * time.Second):
		t.Fatal("等待 sidecar 生成 HEIC 缩略图超时")
	}
	waitUntil(t, tt, func() bool { return sh.ThumbVersion.Peek() > 0 })
	if sh.photoThumbs[photoPath] == nil {
		t.Error("HEIC 照片应通过 sidecar 转码后缓存为缩略图")
	}
	checkClean(t, tt)
}
