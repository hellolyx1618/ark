package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/uikit"
)

const fileSidebarWidth float32 = 320

var fileToggleStyle = s.Of(
	s.Padding(s.Pad(5, 10)), s.Radius(7), s.BorderWidth(0),
	s.Background(s.Transparent), s.Cursor(s.CursorPointer),
	s.Hover(s.Background(s.Palette.SurfaceHover)),
	s.Pressed(s.Background(s.Palette.SurfacePressed)),
)

// fileSidebar 展示当前会话由 agent_session_files 索引的生成物，每个真实文件一个页签。
// 内容预览直接读取用户文件，不使用 artifact 快照或版本。
func fileSidebar(m *Model) {
	ui.Column().Style(
		s.Width(fileSidebarWidth), s.NoShrink(true), s.Height(s.Fill), s.MinHeight(0),
		s.Background(s.Palette.Surface), s.BorderWidth(0, 0, 0, 1), s.BorderColor(s.Palette.Border),
	).Children(func() {
		fileSidebarTabs(m)
		fileSidebarPreview(m)
	})
}

func fileSidebarTabs(m *Model) {
	ui.Row().Label("生成物页签栏").Style(
		s.Width(s.Fill), s.Padding(s.Pad(12, 10)), s.Gap(4), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Overflow(s.ScrollX)).Children(func() {
			ui.Row().Style(s.Gap(2), s.Align(s.Center)).Children(func() {
				ui.For(m.activeFiles, func(f *GeneratedFile) string { return f.ID }, func(f *GeneratedFile) {
					fileSidebarTab(m, f)
				})
			})
		})
	})
}

func fileSidebarTab(m *Model, f *GeneratedFile) {
	selected := func() bool {
		cur := m.activeFile.Get()
		return cur != nil && cur.ID == f.ID
	}
	ui.ButtonBase().Label("生成物："+f.Name).Key("file-tab-"+f.ID).
		Style(
			s.Padding(s.Pad(5, 10)), s.Radius(7, 7, 0, 0), s.NoShrink(true),
			s.BorderWidth(0, 0, 2, 0), s.Cursor(s.CursorPointer),
			s.Background(func() s.Color {
				if selected() {
					return uikit.NavOn
				}
				return s.Transparent
			}),
			s.BorderColor(func() s.Color {
				if selected() {
					return s.Palette.Accent
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).OnClick(func() {
		m.fileSelectedID.Set(f.ID)
	}).Children(func() {
		ui.Text(f.Name).Style(
			s.FontSize(13), s.SingleLine(true), s.MinWidth(0), s.MaxWidth(128),
		).Label("生成物页签").TooltipTruncated()
	})
}

func fileSidebarPreview(m *Model) {
	ui.Dynamic(func() {
		f := m.activeFile.Get()
		if f == nil {
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("暂无生成物").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			return
		}
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 14, 8)), s.Gap(3)).Children(func() {
				ui.Text(f.Name).Style(s.FontSize(14), s.FontWeight(s.Medium), s.SingleLine(true), s.MinWidth(0))
				ui.Show(func() bool { return strings.TrimSpace(f.MimeType.Get()) != "" }, func() {
					ui.Text(f.MimeType).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
				ui.Show(func() bool { return strings.TrimSpace(f.Path) != "" }, func() {
					ui.Text(f.Path).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0)).
						Label("生成物路径").TooltipTruncated()
				})
			})
			fileSidebarBody(m, f)
		})
	})
}

func fileSidebarBody(m *Model, f *GeneratedFile) {
	ui.Dynamic(func() {
		if f.Status.Get() == FileFailed {
			filePreviewNotice("文件已丢失或不可读取")
			return
		}
		switch f.Kind.Get() {
		case FileImage:
			fileImagePreview(m, f)
		default:
			fileTextPreview(f)
		}
	})
}

func fileTextPreview(f *GeneratedFile) {
	if !isTextFileMime(f.MimeType.Get()) {
		filePreviewNotice("暂不支持预览此类型文件")
		return
	}
	if content := f.Content.Get(); content != "" {
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(s.Pad(4, 14, 14))).Children(func() {
			ui.Text(content).Style(s.FontSize(13), s.LineHeight(1.5)).Label("生成物内容").Selectable()
		})
		return
	}
	switch {
	case f.Size.Get() > maxFilePreviewBytes:
		filePreviewNotice("文件较大，暂不加载预览")
	case f.Size.Get() > 0:
		filePreviewNotice("正在加载内容…")
	default:
		filePreviewNotice("（空文件）")
	}
}

func fileImagePreview(m *Model, f *GeneratedFile) {
	if m.thumbs == nil {
		filePreviewNotice("图片预览不可用")
		return
	}
	path := f.Path
	m.thumbs.Load(path)
	ui.Dynamic(func() {
		m.thumbs.Version.Get()
		if !m.thumbs.Has(path) {
			filePreviewNotice("正在加载图片…")
			return
		}
		bitmap := m.thumbs.Photo(path, 0)
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(s.Pad(8, 14))).Children(func() {
			ui.Image(bitmap).Fit(ui.Contain).Label("生成物图片预览").
				Style(s.Width(s.Fill), s.Height(240), s.Radius(8))
		})
	})
}

func filePreviewNotice(text string) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(s.Pad(20, 20))).Children(func() {
		ui.Text(text).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.TextAlign(s.Center))
	})
}
