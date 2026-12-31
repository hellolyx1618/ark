package chat

import (
	"fmt"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/uikit"
)

const attachmentThumbCacheLimit = 64

var (
	attachmentThumbMu    sync.Mutex
	attachmentThumbs     = map[string]*ui.Bitmap{}
	attachmentThumbOrder []string
)

// attachmentBitmap 按需解码缩略图并做有界缓存，避免每帧重复解码原图。
func attachmentBitmap(att ImageAttachment) *ui.Bitmap {
	key := att.ID
	if key == "" {
		key = fmt.Sprintf("%s-%d", att.Name, att.Size)
	}
	attachmentThumbMu.Lock()
	if bm := attachmentThumbs[key]; bm != nil {
		attachmentThumbMu.Unlock()
		return bm
	}
	attachmentThumbMu.Unlock()

	bm, err := ui.DecodeBitmapScaled(att.Data, 256)
	if err != nil || bm == nil {
		return nil
	}
	attachmentThumbMu.Lock()
	defer attachmentThumbMu.Unlock()
	if _, exists := attachmentThumbs[key]; exists {
		return attachmentThumbs[key]
	}
	if len(attachmentThumbOrder) >= attachmentThumbCacheLimit {
		delete(attachmentThumbs, attachmentThumbOrder[0])
		attachmentThumbOrder = attachmentThumbOrder[1:]
	}
	attachmentThumbs[key] = bm
	attachmentThumbOrder = append(attachmentThumbOrder, key)
	return bm
}

// pickChatImages 弹出系统图片选择框；取消时返回空切片。
func pickChatImages() ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择图片",
		Message:     "选择要发送到对话的图片（可多选）",
		ButtonLabel: "添加",
		Filters: []mygo.FileFilter{{
			Name:       "图片",
			Extensions: []string{"jpg", "jpeg", "png", "webp", "gif", "heic", "heif"},
		}},
		Multiple: true,
	})
}

// attachmentChips 在输入框里显示待发送的图片与删除按钮。
func attachmentChips(m *Model, rightPad float32) {
	ui.Show(func() bool { return len(m.Attachments.Get()) > 0 }, func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, rightPad, 0, 0)), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.For(m.Attachments, func(att ImageAttachment) string { return att.ID }, func(att ImageAttachment) {
				ui.Row().Style(s.Gap(6), s.Padding(s.Pad(4, 6, 4, 4)), s.Radius(10), s.NoShrink(true),
					s.Background(s.Palette.SurfaceHover), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
					if bm := attachmentBitmap(att); bm != nil {
						ui.Image(bm).Fit(ui.Cover).Style(s.Width(36), s.Height(36), s.Radius(6), s.NoShrink(true)).
							Label("待发送图片缩略图")
					}
					ui.Text(uikit.Truncate(att.Name, 14)).Style(s.FontSize(12), s.TextColor(s.Palette.Text),
						s.MaxWidth(110), s.SingleLine(true))
					ui.Button("").Label("移除图片 "+att.Name).Style(composerAttachRemoveBtn).OnClick(func() {
						m.Attachments.Update(func(items []ImageAttachment) []ImageAttachment {
							out := make([]ImageAttachment, 0, len(items)-1)
							for _, item := range items {
								if item.ID != att.ID {
									out = append(out, item)
								}
							}
							return out
						})
					}).Children(func() {
						ui.Icon(icons.X()).Style(s.Width(12), s.Height(12))
					})
				})
			})
		})
	})
}

// attachmentGallery 在用户气泡下方显示本轮已发送的图片。
func attachmentGallery(attachments *ui.Signal[[]ImageAttachment]) {
	ui.Show(func() bool { return len(attachments.Get()) > 0 }, func() {
		ui.Row().Style(s.Gap(6), s.Justify(s.End)).Children(func() {
			ui.For(attachments, func(att ImageAttachment) string { return att.ID }, func(att ImageAttachment) {
				ui.Box().Label("用户图片 "+att.Name).Style(
					s.Width(72), s.Height(72), s.NoShrink(true), s.Radius(10), s.Overflow(s.Clip),
					s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Palette.SurfaceHover),
				).Children(func() {
					if bm := attachmentBitmap(att); bm != nil {
						ui.Image(bm).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill)).Label("用户图片缩略图")
					}
				})
			})
		})
	})
}
