package media

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/uikit"
)

var (
	confirmDangerStyle = s.Of(
		s.Padding(s.Pad(6, 12)), s.Radius(8), s.Background(s.Palette.Danger), s.TextColor(s.Hex("#ffffff")),
		s.FontSize(12), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.Danger.Alpha(0.86))),
	)
)

func deleteConfirmDialog(m *Model) {
	ui.Dialog(m.DeleteConfirmOpen, func(panel ui.Element) {
		panel.Style(s.Width(400), s.MaxWidth(400), s.Padding(s.Pad(18)), s.Radius(16),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
		ui.Dynamic(func() { deleteConfirmBody(m) })
	})
}

func deleteConfirmBody(m *Model) {
	n := len(m.DeleteIDs.Get())
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Icon(icons.Trash2()).Style(s.Width(17), s.Height(17), s.TextColor(s.Palette.Danger), s.NoShrink(true))
			ui.Text("移入最近删除？").Style(s.FontSize(16), s.FontWeight(s.Semibold))
		})
		ui.Text(fmt.Sprintf("已选 %d 张照片会移入「最近删除」。原文件不会被删除，随时可以恢复。", n)).
			Style(s.FontSize(12), s.LineHeight(1.6), s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.End)).Children(func() {
			ui.Button("取消").Label("取消删除").Style(detailNavStyle).OnClick(func() { m.cancelTrash() })
			ui.Button("移入最近删除").Label("确认移入最近删除").Style(confirmDangerStyle).
				OnClick(func() { m.confirmTrash(ui.Current()) })
		})
	})
}

func trashDialog(m *Model) {
	ui.Dialog(m.TrashOpen, func(panel ui.Element) {
		panel.Style(s.Width(620), s.MaxWidth(620), s.Padding(s.Pad(16)), s.Radius(16),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
		ui.Dynamic(func() {
			trashDialogBody(m, m.TrashLoading.Get(), m.TrashItems.Get())
		})
	})
}

func trashDialogBody(m *Model, loading bool, items []Item) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("最近删除").Style(s.FontSize(17), s.FontWeight(s.Semibold))
			ui.Spacer().Style(s.Grow(1))
			ui.Button("").Label("关闭最近删除").Style(mediaIconButtonStyle).
				OnClick(func() { m.TrashOpen.Set(false) }).Children(func() {
				ui.Icon(icons.X()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
			})
		})
		ui.Text("从媒体库删除的照片会留在这里，原文件不会被删除，随时可以恢复。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		if loading {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(s.Pad(14, 4))).Children(func() {
				ui.Spinner().Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.Accent), s.NoShrink(true))
				ui.Text("正在读取最近删除…").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			return
		}
		if len(items) == 0 {
			ui.Text("最近删除是空的").Style(s.FontSize(13), s.FontWeight(s.Medium), s.Padding(s.Pad(20, 0)))
			return
		}
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(400)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				for _, item := range items {
					item := item
					ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Padding(s.Pad(6))).Children(func() {
						ui.Image(m.thumbs.Photo(item.OriginPath, item.ID)).Fit(ui.Cover).
							Style(s.Width(52), s.Height(40), s.Radius(5), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							title := uikit.Truncate(strings.TrimSpace(item.Caption), 30)
							if strings.TrimSpace(item.Caption) == "" {
								title = filepath.Base(item.OriginPath)
							}
							ui.Text(title).Style(s.FontSize(12), s.TextColor(s.Palette.Text), s.MaxLines(1))
							if item.DeletedAt != nil {
								ui.Text("移入最近删除："+item.DeletedAt.Local().Format("1 月 2 日 15:04")).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
							}
						})
						ui.Button("恢复").Label("恢复照片 " + fmt.Sprintf("%d", item.ID)).Style(detailNavStyle).
							OnClick(func() { m.restoreTrash(ui.Current(), item.ID) })
					})
				}
			})
		})
	})
}
