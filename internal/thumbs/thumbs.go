// Package thumbs 是照片与生成物缩略图的共享缓存。
//
// 媒体库、人物、对话三个模块都要显示照片缩略图，缓存与解码并发限制只有一份：
// 由 main 创建一份 Cache 注入各模块，模块之间不互相持有引用。
package thumbs

import (
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/service"
)

// Cache 缓存已解码的缩略图；解码在后台 goroutine 里做，结果通过 c.Post 回主线程写入。
//
// 缓存本身只在主线程读写（视图与事件处理器里），后台 goroutine 只负责解码，
// 因此不需要加锁。Version / ArtifactVersion 在有新图写入时递增，触发依赖它们的视图重画。
type Cache struct {
	photos    *service.PhotoService
	artifacts *service.ArtifactService

	Version         *ui.Signal[int] // 照片缩略图写入后递增
	ArtifactVersion *ui.Signal[int] // 生成物缩略图写入后递增

	photoThumbs     map[string]*ui.Bitmap
	thumbLoading    map[string]bool
	artifactThumbs  map[string]*ui.Bitmap
	artifactLoading map[string]bool
	sem             chan struct{} // 限制同时解码的图片数
}

// New 创建缓存。photos 或 artifacts 可以为 nil：对应的 HEIC 转码或生成物读取不可用。
func New(photos *service.PhotoService, artifacts *service.ArtifactService) *Cache {
	return &Cache{
		photos:          photos,
		artifacts:       artifacts,
		Version:         ui.NewSignal(0),
		ArtifactVersion: ui.NewSignal(0),
		photoThumbs:     map[string]*ui.Bitmap{},
		thumbLoading:    map[string]bool{},
		artifactThumbs:  map[string]*ui.Bitmap{},
		artifactLoading: map[string]bool{},
		sem:             make(chan struct{}, 4),
	}
}

// ArtifactKey 把生成物缩略图缓存限定在当前会话与当前版本内。
func ArtifactKey(threadID, fileName string, version int64) string {
	return threadID + "\x00" + fileName + "\x00" + strconv.FormatInt(version, 10)
}

// Load 在后台读取并解码一张照片；解码结果通过 c.Post 回主线程缓存。
// 已在缓存、正在加载或没有路径时直接返回。必须在主线程调用（内部要取 ui.Current）。
func (c *Cache) Load(path string) {
	if path == "" || c.photoThumbs[path] != nil || c.thumbLoading[path] {
		return
	}
	c.thumbLoading[path] = true
	ctx := ui.Current()
	go func() {
		c.sem <- struct{}{}
		data, err := os.ReadFile(path)
		var bitmap *ui.Bitmap
		if err == nil {
			bitmap, err = ui.DecodeBitmap(data)
			if err != nil && c.photos != nil {
				ext := strings.ToLower(filepath.Ext(path))
				if ext == ".heic" || ext == ".heif" {
					converted, thumbErr := c.photos.PhotoThumb(context.Background(), path, 512)
					if thumbErr == nil {
						bitmap, err = ui.DecodeBitmap(converted)
					}
				}
			}
		}
		<-c.sem
		ctx.Post(func() {
			delete(c.thumbLoading, path)
			if err == nil && bitmap != nil {
				c.photoThumbs[path] = bitmap
				c.Version.Update(func(v int) int { return v + 1 })
			}
		})
	}()
}

// LoadArtifact 在后台从 artifact.Service 读回图片并解码；缓存通过 c.Post 回主线程写入。
// 必须在主线程调用（内部要取 ui.Current）。
func (c *Cache) LoadArtifact(threadID, name string, version int64) {
	if c.artifacts == nil || threadID == "" || name == "" {
		return
	}
	key := ArtifactKey(threadID, name, version)
	if c.artifactThumbs[key] != nil || c.artifactLoading[key] {
		return
	}
	c.artifactLoading[key] = true
	ctx := ui.Current()
	go func() {
		c.sem <- struct{}{}
		data, err := c.artifacts.LoadArtifact(context.Background(), threadID, name, &version)
		var bitmap *ui.Bitmap
		if err == nil {
			bitmap, err = ui.DecodeBitmap(data.Data)
		}
		<-c.sem
		ctx.Post(func() {
			delete(c.artifactLoading, key)
			if err == nil && bitmap != nil {
				c.artifactThumbs[key] = bitmap
				c.ArtifactVersion.Update(func(v int) int { return v + 1 })
			}
		})
	}()
}

// Photo 返回已加载的真实缩略图；没有路径、还没加载完或读取失败时用色块占位。
// id 只用于挑占位色块，保证同一张图在加载完成前后占位稳定。
func (c *Cache) Photo(path string, id int64) *ui.Bitmap {
	if path != "" {
		if bitmap := c.photoThumbs[path]; bitmap != nil {
			return bitmap
		}
	}
	return placeholder(int(id) % len(placeholders))
}

// Artifact 返回已加载的生成物缩略图；没有就是 nil，由调用方决定占位。
func (c *Cache) Artifact(key string) *ui.Bitmap { return c.artifactThumbs[key] }

// Has 报告某张照片的缩略图是否已经解码进缓存。
func (c *Cache) Has(path string) bool { return c.photoThumbs[path] != nil }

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
