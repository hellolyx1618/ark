package media

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// thumbImage 创建一张按需加载的缩略图：只有接近视口才开始解码，避免打开时间轴
// 就把整个照片库的缩略图一次性读进来。缩略图加载或淘汰时只重画这张图，不会重建
// 整条时间轴。
func thumbImage(m *Model, path string, id int64, fit ui.Fit, attrs ...s.Attr) *ui.ImageElement {
	image := ui.Image(m.thumbs.Source(path, id)).Fit(fit)
	if len(attrs) > 0 {
		_ = image.Style(attrs...)
	}
	if path != "" {
		shown := image.InView(ui.InViewOptions{Margin: s.Pad(300)})
		ui.Effect(func() {
			if shown.Get() && !m.thumbs.Ready(path) {
				m.thumbs.Load(path)
			}
		})
	}
	return image
}
