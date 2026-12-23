//go:build darwin

package thumbs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uitest"
)

func heicFixture(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join("..", "..", "sidecar", "tests", "fixtures", "sample.heic")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 HEIC 测试素材：%v", err)
	}
	return data
}

func TestDecodePlatformImageReadsHEIC(t *testing.T) {
	data := heicFixture(t)
	png, err := decodePlatformImage(data, 512)
	if err != nil {
		t.Fatalf("系统图片解码器应能读 HEIC：%v", err)
	}
	bitmap, err := ui.DecodeBitmap(png)
	if err != nil {
		t.Fatalf("解码系统图片解码器返回的 PNG：%v", err)
	}
	if w, h := bitmap.Size(); w != 64 || h != 64 {
		t.Fatalf("HEIC 缩略图尺寸 = %dx%d，期望 64x64", w, h)
	}

	png, err = decodePlatformImage(data, 32)
	if err != nil {
		t.Fatalf("生成更小的缩略图：%v", err)
	}
	bitmap, err = ui.DecodeBitmap(png)
	if err != nil {
		t.Fatalf("解码小尺寸缩略图：%v", err)
	}
	if w, h := bitmap.Size(); w > 32 || h > 32 || w == 0 || h == 0 {
		t.Fatalf("缩略图尺寸 = %dx%d，期望不超过 32x32", w, h)
	}
}

// 没有本地模型 sidecar 时，HEIC 也应能靠系统解码器显示缩略图。
func TestCacheLoadsHEICWithoutSidecar(t *testing.T) {
	path := filepath.Join("..", "..", "sidecar", "tests", "fixtures", "sample.heic")
	cache := New(nil)
	tt := ui.NewTester(func() {
		ui.Column().Children(func() { cache.Load(path) })
	}, 100, 100)
	defer tt.Close()
	uitest.WaitUntil(t, tt, func() bool { return cache.Has(path) })
	uitest.CheckClean(t, tt)
}
