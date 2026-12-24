// Package thumbs 是照片缩略图的共享缓存。
//
// 媒体库、人物、对话三个模块都要显示照片缩略图，缓存与解码并发限制只有一份：
// 由 main 创建一份 Cache 注入各模块，模块之间不互相持有引用。
package thumbs

import (
	"bytes"
	"context"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/service"
)

const (
	// thumbMaxSide 是缩略图长边上限。时间轴卡片与详情预览都在几百 DIP 左右，
	// 按原始分辨率缓存整张照片会让内存随照片数量迅速上涨。
	thumbMaxSide = 512
	// thumbCacheBudget 限制缓存里已解码缩略图的 CPU 像素总量（RGBA 4 字节/像素），
	// 超出后按最近最少使用淘汰；可见的缩略图由界面按需重新加载。
	thumbCacheBudget = 64 << 20
	// thumbDecodeConcurrency 限制同时解码的缩略图数，避免滚动时多张大图同时
	// 解码产生过高的瞬时内存。
	thumbDecodeConcurrency = 2
)

type thumbEntry struct {
	bitmap *ui.Bitmap
	bytes  int64
	used   uint64
}

// Cache 缓存已解码的缩略图；解码在后台 goroutine 里做，结果通过 c.Post 回主线程写入。
//
// 缓存本身只在主线程读写（视图与事件处理器里），后台 goroutine 只负责解码，
// 因此不需要加锁。Version 在有新图写入或淘汰时递增，触发依赖它的视图重画；
// 媒体库通过 Source 让每张图只跟着自己的路径更新。
type Cache struct {
	photos *service.PhotoService

	Version *ui.Signal[int] // 照片缩略图写入或淘汰后递增

	entries      map[string]*thumbEntry
	signals      map[string]*ui.Signal[int] // 每条路径的缩略图变化通知
	thumbLoading map[string]bool
	usedBytes    int64
	budget       int64
	clock        uint64
	sem          chan struct{} // 限制同时解码的图片数
}

// New 创建缓存。photos 可以为 nil：HEIC 转码不可用。
func New(photos *service.PhotoService) *Cache {
	return &Cache{
		photos:       photos,
		Version:      ui.NewSignal(0),
		entries:      map[string]*thumbEntry{},
		signals:      map[string]*ui.Signal[int]{},
		thumbLoading: map[string]bool{},
		budget:       thumbCacheBudget,
		sem:          make(chan struct{}, thumbDecodeConcurrency),
	}
}

// Load 在后台读取并解码一张照片；解码结果通过 c.Post 回主线程缓存。
// 已在缓存、正在加载或没有路径时直接返回。必须在主线程调用（内部要取 ui.Current）。
func (c *Cache) Load(path string) {
	if path == "" || c.thumbLoading[path] {
		return
	}
	if entry := c.entries[path]; entry != nil {
		c.touch(entry)
		return
	}
	c.thumbLoading[path] = true
	ctx := ui.Current()
	go func() {
		c.sem <- struct{}{}
		data, err := os.ReadFile(path)
		var bitmap *ui.Bitmap
		if err == nil {
			bitmap, err = c.decodeThumb(path, data)
		}
		<-c.sem
		ctx.Post(func() {
			delete(c.thumbLoading, path)
			if err == nil && bitmap != nil {
				c.put(path, bitmap)
			}
		})
	}()
}

// decodeThumb 把图片数据解码成长边不超过 thumbMaxSide 的缩略图。macOS 上优先
// 用 ImageIO 的缩略图 API 直接按目标尺寸解码，避免先把整张原图解码成像素再缩小。
// HEIC 仍优先交给能生成缩略图的 sidecar，保留已有转码行为。
func (c *Cache) decodeThumb(path string, data []byte) (*ui.Bitmap, error) {
	ext := strings.ToLower(filepath.Ext(path))
	heic := ext == ".heic" || ext == ".heif"
	if !heic {
		if converted, err := decodePlatformImage(data, thumbMaxSide); err == nil {
			if bitmap, err := ui.DecodeBitmapScaled(converted, thumbMaxSide); err == nil {
				return bitmap, nil
			}
		}
	}
	bitmap, err := ui.DecodeBitmapScaled(data, thumbMaxSide)
	if err == nil {
		return bitmap, nil
	}
	if heic {
		if c.photos != nil {
			if converted, thumbErr := c.photos.PhotoThumb(context.Background(), path, thumbMaxSide); thumbErr == nil {
				if bitmap, err := ui.DecodeBitmapScaled(converted, thumbMaxSide); err == nil {
					return bitmap, nil
				}
			}
		}
		// sidecar 不可用或没有生成缩略图时，退回系统图片解码器；
		// macOS 的 ImageIO 能直接读 HEIC 等 Go 标准库不支持的格式。
		if converted, platformErr := decodePlatformImage(data, thumbMaxSide); platformErr == nil {
			if bitmap, err := ui.DecodeBitmapScaled(converted, thumbMaxSide); err == nil {
				return bitmap, nil
			}
		}
	}
	return nil, err
}

// restoreThumbImage 在淘汰的缩略图仍被某个界面引用时，重新生成同尺寸的像素。
func restoreThumbImage(path string) func() (image.Image, error) {
	return func() (image.Image, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if converted, err := decodePlatformImage(data, thumbMaxSide); err == nil {
			if img, _, err := image.Decode(bytes.NewReader(converted)); err == nil {
				return img, nil
			}
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return img, nil
	}
}

func (c *Cache) touch(entry *thumbEntry) {
	c.clock++
	entry.used = c.clock
}

func (c *Cache) signalFor(path string) *ui.Signal[int] {
	if signal := c.signals[path]; signal != nil {
		return signal
	}
	signal := ui.NewSignal(0)
	c.signals[path] = signal
	return signal
}

func (c *Cache) notify(path string) {
	c.signalFor(path).Update(func(v int) int { return v + 1 })
	c.Version.Update(func(v int) int { return v + 1 })
}

func (c *Cache) put(path string, bitmap *ui.Bitmap) {
	width, height := bitmap.Size()
	bytes := int64(width) * int64(height) * 4
	entry := c.entries[path]
	if entry == nil {
		entry = &thumbEntry{}
		c.entries[path] = entry
	} else {
		c.usedBytes -= entry.bytes
	}
	entry.bitmap = bitmap
	entry.bytes = bytes
	c.touch(entry)
	c.usedBytes += bytes
	c.notify(path)
	c.evict()
}

// evict 在超出预算时按最近最少使用淘汰缩略图。至少保留一张，避免连刚加载的
// 大图都立刻被丢弃。
func (c *Cache) evict() {
	for c.usedBytes > c.budget && len(c.entries) > 1 {
		var oldestPath string
		var oldest *thumbEntry
		for path, entry := range c.entries {
			if oldest == nil || entry.used < oldest.used {
				oldest, oldestPath = entry, path
			}
		}
		if oldest == nil {
			return
		}
		delete(c.entries, oldestPath)
		c.usedBytes -= oldest.bytes
		c.notify(oldestPath)
		if oldest.bitmap != nil {
			// 显式释放被淘汰缩略图的像素，别等 GC 或 GPU 纹理缓存自然回收；
			// 如果仍有界面引用它，MyGo 会按需调用 restore 重新生成。
			oldest.bitmap.ReleasePixelsWith(restoreThumbImage(oldestPath))
		}
	}
}

// Photo 返回已加载的真实缩略图；没有路径、还没加载完或读取失败时用色块占位。
// id 只用于挑占位色块，保证同一张图在加载完成前后占位稳定。
func (c *Cache) Photo(path string, id int64) *ui.Bitmap {
	if path != "" {
		if entry := c.entries[path]; entry != nil {
			c.touch(entry)
			return entry.bitmap
		}
	}
	return placeholder(int(id) % len(placeholders))
}

// Source 返回给 ui.Image 的响应式来源：这张图的缩略图加载或淘汰时只重画它
// 自己，不会触发整条时间轴重建。
func (c *Cache) Source(path string, id int64) func() ui.ImageSource {
	if path == "" {
		return func() ui.ImageSource { return placeholder(int(id) % len(placeholders)) }
	}
	signal := c.signalFor(path)
	return func() ui.ImageSource {
		signal.Get()
		return c.Photo(path, id)
	}
}

// Ready 报告某条路径的缩略图是否在缓存里，并订阅这条路径的变化。界面在元素
// 进入视口或缩略图被淘汰后重新调用 Load 时使用。
func (c *Cache) Ready(path string) bool {
	if path == "" {
		return false
	}
	c.signalFor(path).Get()
	return c.entries[path] != nil
}

// Has 报告某张照片的缩略图是否已经解码进缓存。
func (c *Cache) Has(path string) bool { return c.entries[path] != nil }

// ---------- 占位色块 ----------
// 缩略图还没解码出来时用渐变色块代替；按 id 取模保证同一张图的占位稳定。

var placeholders []*ui.Bitmap

func init() {
	pairs := [][2]string{{"#f6c177", "#e8734a"}, {"#9fd3e6", "#3f8fbf"}, {"#c8e6a0", "#5f9e52"}, {"#e9e2d0", "#a99b7f"}, {"#d9c2f0", "#7f63b8"}, {"#f7d6d0", "#c96f6a"}, {"#f3e6b8", "#b89a3c"}, {"#cfe8e3", "#4f9a8c"}}
	for _, p := range pairs {
		img := image.NewRGBA(image.Rect(0, 0, 112, 112))
		for y := 0; y < 112; y++ {
			for x := 0; x < 112; x++ {
				t := float64(x+y) / 223
				img.Set(x, y, mix(s.Hex(p[0]), s.Hex(p[1]), t))
			}
		}
		placeholders = append(placeholders, ui.NewBitmap(img))
	}
}

func placeholder(i int) *ui.Bitmap { return placeholders[i] }

func mix(a, b s.Color, t float64) color.RGBA {
	return color.RGBA{
		uint8(float64(a.R)*(1-t) + float64(b.R)*t),
		uint8(float64(a.G)*(1-t) + float64(b.G)*t),
		uint8(float64(a.B)*(1-t) + float64(b.B)*t),
		255,
	}
}
