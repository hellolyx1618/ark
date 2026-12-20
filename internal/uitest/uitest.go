// Package uitest 放各模块测试共用的界面测试辅助：断言取帧、快照与测试素材。
//
// 模块之间不互相引用；测试里要共用的东西放在这里，避免每个包各抄一份。
package uitest

import (
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
)

// CheckClean 报告 MyGo 测试工具发现的两种问题：只在构建时读取一次、之后不再更新的信号，
// 以及没有读取任何信号、因此不会再运行的效果。
func CheckClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("有信号在绑定之外读取，之后不会更新：\n%s", u)
	}
	if e := tt.StaticEffects(); len(e) > 0 {
		t.Errorf("有不依赖任何信号的效果：\n%s", e)
	}
}

// WaitUntil 反复取帧（每次取帧都会执行协程投递回来的更新），直到条件成立。
func WaitUntil(t *testing.T, tt *ui.Tester, cond func() bool) {
	t.Helper()
	for i := 0; !cond(); i++ {
		// race 插桩下图片解码和界面绑定会慢很多，等待上限要留得足够宽。
		if i > 100000 {
			t.Fatal("等待的条件一直没有成立")
		}
		tt.Frame()
		runtime.Gosched()
	}
	tt.Frame()
}

// WriteJPEG 生成一张真实照片文件，供缩略图解码测试使用。
func WriteJPEG(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "photo.jpg")
	file, err := os.Create(path)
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
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// Save 把一帧画面存成 PNG，供人工查看。
func Save(t *testing.T, img *image.RGBA, name string) {
	t.Helper()
	path := filepath.Join(os.TempDir(), "ark-gui-"+name+".png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	t.Logf("snapshot: %s", path)
}
