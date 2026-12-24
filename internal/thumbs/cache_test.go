package thumbs

import (
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestCacheStoresScaledThumbnail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.jpg")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 1600, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1600; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	if err := jpeg.Encode(file, img, nil); err != nil {
		file.Close()
		t.Fatal(err)
	}
	file.Close()

	cache := New(nil)
	tt := ui.NewTester(func() {
		ui.Column().Children(func() { cache.Load(path) })
	}, 100, 100)
	defer tt.Close()
	uitest.WaitUntil(t, tt, func() bool { return cache.Has(path) })

	entry := cache.entries[path]
	if entry == nil {
		t.Fatal("缩略图应进入缓存")
	}
	if w, h := entry.bitmap.Size(); w != 512 || h != 384 {
		t.Fatalf("大图应缩成 512 长边的缩略图，实际 %dx%d", w, h)
	}
	if entry.bytes != 512*384*4 {
		t.Fatalf("缓存占用应按解码后的像素计算，实际 %d", entry.bytes)
	}
}

func TestCacheEvictsLeastRecentlyUsed(t *testing.T) {
	cache := New(nil)
	cache.budget = 40 // 每张 2x2 RGBA 图 16 字节
	bitmap := func() *ui.Bitmap {
		return ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 2)))
	}
	cache.put("a", bitmap())
	cache.put("b", bitmap())
	if !cache.Has("a") || !cache.Has("b") || cache.usedBytes != 32 {
		t.Fatalf("两张缩略图应在预算内：used=%d", cache.usedBytes)
	}
	// 读取 a 使其成为最近使用，再放入 c 时应淘汰 b。
	cache.Photo("a", 1)
	cache.put("c", bitmap())
	if !cache.Has("a") || cache.Has("b") || !cache.Has("c") {
		t.Fatalf("应淘汰最久未使用的 b：a=%v b=%v c=%v", cache.Has("a"), cache.Has("b"), cache.Has("c"))
	}
	if cache.usedBytes != 32 {
		t.Fatalf("淘汰后占用应回到预算内：%d", cache.usedBytes)
	}
}
