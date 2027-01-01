package chat

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/uikit"
)

const (
	defaultSidebarWidth float32 = 320
	minSidebarWidth     float32 = 240
	maxSidebarWidth     float32 = 520
	minChatPaneWidth    float32 = 360
)

var fileToggleStyle = s.Of(
	s.Width(28), s.Height(28), s.Padding(s.Pad(5)), s.Radius(7), s.BorderWidth(0),
	s.Background(s.Transparent), s.Cursor(s.CursorPointer),
	s.Hover(s.Background(s.Palette.SurfaceHover)),
	s.Pressed(s.Background(s.Palette.SurfacePressed)),
)

// sidebarPanel 画右侧内容侧栏。生成物和照片结果是两种页签，
// 但共用同一个页签栏、宽度和内容区。
func sidebarPanel(m *Model) {
	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0),
		s.Background(s.Palette.Surface),
	).Children(func() {
		sidebarTabs(m)
		ui.Dynamic(func() {
			if !m.sidebarHasContent() {
				sidebarEmptyState()
				return
			}
			if m.sidebarActiveTab() == sidebarTabPhotos {
				photoSidebarPreview(m)
			} else {
				fileSidebarPreview(m)
			}
		})
	})
}

func sidebarTabs(m *Model) {
	ui.Row().Label("侧栏页签栏").Style(
		s.Width(s.Fill), s.Height(chatHeaderHeight), s.Padding(s.Pad(0, 46, 0, 10)), s.Gap(4), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
	).Children(func() {
		overflow := func() bool { return m.fileTabsScroll.MaxX() > 0.5 }
		ui.Show(overflow, func() {
			sidebarTabScrollButton(m, -1)
		})
		ui.Box().TrackScroll(m.fileTabsScroll).Scrollbars(false).
			Style(s.Grow(1), s.MinWidth(0), s.Overflow(s.ScrollX)).Children(func() {
			ui.Row().Style(s.Gap(2), s.Align(s.Center)).Children(func() {
				ui.For(func() []*GeneratedFile { return m.visibleSidebarFiles() },
					func(f *GeneratedFile) string { return f.ID }, func(f *GeneratedFile) {
						fileSidebarTab(m, f)
					})
				ui.Show(func() bool { return m.hasPhotoResults() }, func() {
					photoSidebarTab(m)
				})
				ui.Show(func() bool { return !m.sidebarHasContent() }, func() {
					ui.Text("侧栏").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)).Label("侧栏标题")
				})
			})
		})
		ui.Show(overflow, func() {
			sidebarTabScrollButton(m, 1)
		})
	})
}

// sidebarTabScrollButton 在页签溢出时滚动页签条。页签条自己隐藏滚动条，
// 用左右箭头取代它。
func sidebarTabScrollButton(m *Model, dir float32) {
	label := "向左滚动页签"
	icon := icons.ChevronLeft()
	if dir > 0 {
		label = "向右滚动页签"
		icon = icons.ChevronRight()
	}
	disabled := func() bool {
		if dir < 0 {
			return m.fileTabsScroll.X() <= 0.5
		}
		return m.fileTabsScroll.X() >= m.fileTabsScroll.MaxX()-0.5
	}
	ui.ButtonBase().Label(label).Style(sidebarTabScrollStyle).Disabled(disabled).OnClick(func() {
		x := m.fileTabsScroll.X() + dir*140
		if x < 0 {
			x = 0
		}
		if max := m.fileTabsScroll.MaxX(); x > max {
			x = max
		}
		m.fileTabsScroll.ScrollTo(x, 0)
	}).Children(func() {
		ui.Icon(icon).Label(label+"图标").
			Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(func() s.Color {
				if disabled() {
					return s.Palette.TextMuted.Alpha(0.4)
				}
				return s.Palette.TextMuted
			}))
	})
}

func sidebarEmptyState() {
	ui.Column().Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center),
		s.Padding(s.Pad(20)), s.Gap(6),
	).Children(func() {
		ui.Icon(icons.PanelRight()).Label("空侧栏图标").
			Style(s.Width(26), s.Height(26), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		ui.Text("暂无打开的页签").Style(s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text))
		ui.Text("从对话中的交付文件或照片结果重新打开").Style(
			s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.TextAlign(s.Center),
		).Label("空侧栏说明")
	})
}

// visibleSidebarFiles 是用户没有关闭的生成物页签。文件数据仍在会话里，
// 关闭页签只影响右侧栏的显示；再次点击生成物卡片或文件链接会重新打开。
func (m *Model) visibleSidebarFiles() []*GeneratedFile {
	files := m.activeFiles.Get()
	if len(files) == 0 {
		return nil
	}
	closed := m.closedFileTabs.Get()
	if len(closed) == 0 {
		return files
	}
	out := make([]*GeneratedFile, 0, len(files))
	for _, f := range files {
		if f == nil {
			continue
		}
		hidden := false
		for _, id := range closed {
			if id == f.ID {
				hidden = true
				break
			}
		}
		if !hidden {
			out = append(out, f)
		}
	}
	return out
}

func (m *Model) sidebarHasContent() bool {
	return len(m.visibleSidebarFiles()) > 0 || m.hasPhotoResults()
}

func (m *Model) sidebarVisible() bool {
	return m.sidebarOpen.Get()
}

// sidebarActiveTab 在当前页签无内容时退回到另一个有内容的页签，
// 避免内容刚好被清空时整栏显示空白。
func (m *Model) sidebarActiveTab() sidebarTab {
	tab := m.sidebarTab.Get()
	if tab == sidebarTabPhotos && m.hasPhotoResults() {
		return sidebarTabPhotos
	}
	if tab == sidebarTabFiles && len(m.visibleSidebarFiles()) > 0 {
		return sidebarTabFiles
	}
	if len(m.visibleSidebarFiles()) > 0 {
		return sidebarTabFiles
	}
	return sidebarTabPhotos
}

func (m *Model) openSidebar(tab sidebarTab) {
	m.sidebarTab.Set(tab)
	m.sidebarOpen.Set(true)
}

// reopenFileSidebarTab 把用关闭按钮收起的生成物页签重新加入侧栏。
func (m *Model) reopenFileSidebarTab(id string) {
	if id == "" {
		return
	}
	closed := m.closedFileTabs.Peek()
	kept := make([]string, 0, len(closed))
	found := false
	for _, value := range closed {
		if value == id {
			found = true
			continue
		}
		kept = append(kept, value)
	}
	if found {
		m.closedFileTabs.Set(kept)
	}
}

func (m *Model) closeFileSidebarTab(id string) {
	if id == "" {
		return
	}
	activeTab := m.sidebarActiveTab()
	closed := m.closedFileTabs.Peek()
	found := false
	for _, value := range closed {
		if value == id {
			found = true
			break
		}
	}
	if !found {
		m.closedFileTabs.Set(append(append([]string{}, closed...), id))
	}
	if m.fileSelectedID.Peek() == id {
		var nextID string
		for _, f := range m.visibleSidebarFiles() {
			if f != nil {
				nextID = f.ID
				break
			}
		}
		m.fileSelectedID.Set(nextID)
	}
	if activeTab == sidebarTabFiles && len(m.visibleSidebarFiles()) == 0 {
		if m.hasPhotoResults() {
			m.sidebarTab.Set(sidebarTabPhotos)
		} else {
			m.sidebarOpen.Set(false)
		}
	}
}

func (m *Model) toggleSidebar() {
	if m.sidebarVisible() {
		m.sidebarOpen.Set(false)
		return
	}
	m.sidebarTab.Set(m.sidebarActiveTab())
	m.sidebarOpen.Set(true)
}

func sidebarTabStyle(selected func() bool) []s.Attr {
	unselected := func() bool { return !selected() }
	return []s.Attr{
		s.Height(34), s.Radius(8), s.NoShrink(true), s.Align(s.Center),
		s.BorderWidth(0), s.Cursor(s.CursorPointer),
		s.When(selected, s.Background(uikit.NavOn)),
		// 悬浮只给未选中页签很轻的反馈，不与选中态的灰底混淆。
		s.When(unselected, s.Hover(s.Background(s.Palette.SurfaceHover.Alpha(0.6)))),
		s.When(unselected, s.Pressed(s.Background(s.Palette.SurfacePressed))),
	}
}

func sidebarTabIconStyle(selected func() bool) []s.Attr {
	return []s.Attr{
		s.Width(14), s.Height(14), s.NoShrink(true),
		s.TextColor(func() s.Color {
			if selected() {
				return s.Palette.Accent
			}
			return s.Palette.Accent.Alpha(0.55)
		}),
		s.GroupHover(s.TextColor(s.Palette.Accent)),
	}
}

func sidebarTabTextStyle(selected func() bool, maxWidth float32) []s.Attr {
	return []s.Attr{
		s.FontSize(13), s.SingleLine(true), s.MinWidth(0), s.MaxWidth(maxWidth),
		s.FontWeight(func() s.Weight {
			if selected() {
				return s.Semibold
			}
			return s.Regular
		}),
		s.TextColor(func() s.Color {
			if selected() {
				return s.Palette.Text
			}
			return s.Palette.TextMuted
		}),
		s.GroupHover(s.TextColor(s.Palette.Text)),
	}
}

var sidebarTabSelectStyle = s.Of(
	s.Padding(s.Pad(5, 8, 5, 8)), s.BorderWidth(0), s.Background(s.Transparent),
	s.Cursor(s.CursorPointer), s.Gap(0),
)

var sidebarTabScrollStyle = s.Of(
	s.Width(24), s.Height(28), s.Padding(0), s.BorderWidth(0), s.Radius(7),
	s.Background(s.Transparent), s.Cursor(s.CursorPointer), s.Align(s.Center), s.Justify(s.Center),
	s.Hover(s.Background(s.Palette.SurfaceHover)),
	s.Pressed(s.Background(s.Palette.SurfacePressed)),
	s.Disabled(s.Background(s.Transparent)),
)

// 关闭按钮平时透明占位，悬浮或聚焦到所在页签时才显现；保留占位避免
// 悬浮时页签宽度跳动。悬停不再画底色方块，只把图标颜色加深。
var sidebarTabCloseStyle = s.Of(
	s.Width(22), s.Height(22), s.Padding(0), s.BorderWidth(0), s.Radius(6),
	s.Background(s.Transparent), s.Cursor(s.CursorPointer), s.Align(s.Center), s.Justify(s.Center),
	s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)),
)

func sidebarTabChrome(
	label func() string,
	key string,
	closeLabel string,
	selected func() bool,
	onSelect func(),
	onClose func(),
	content func(),
) {
	ui.Row().Group().Style(sidebarTabStyle(selected)...).Children(func() {
		ui.ButtonBase().Label(label).Key(key).Style(sidebarTabSelectStyle).OnClick(onSelect).Children(content)
		ui.ButtonBase().Label(closeLabel).Key("close-" + key).Style(sidebarTabCloseStyle).Group().OnClick(onClose).Children(func() {
			ui.Icon(icons.X()).Label("关闭页签图标").
				Style(s.Width(12), s.Height(12), s.NoShrink(true),
					s.TextColor(s.Palette.TextMuted), s.GroupHover(s.TextColor(s.Palette.Text)))
		})
	})
}

func fileSidebarTab(m *Model, f *GeneratedFile) {
	selected := func() bool {
		if m.sidebarActiveTab() != sidebarTabFiles {
			return false
		}
		cur := m.activeFile.Get()
		return cur != nil && cur.ID == f.ID
	}
	sidebarTabChrome(
		func() string { return "交付文件：" + f.Name },
		"file-tab-"+f.ID,
		"关闭文件页签："+f.Name,
		selected,
		func() {
			m.fileSelectedID.Set(f.ID)
			m.openSidebar(sidebarTabFiles)
		},
		func() { m.closeFileSidebarTab(f.ID) },
		func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Icon(func() *ui.SVG { return fileCardIcon(f.Kind.Get()) }).Label("交付文件页签图标").
					Style(sidebarTabIconStyle(selected)...)
				ui.Text(f.Name).Style(sidebarTabTextStyle(selected, 110)...).
					Label("交付文件页签").TooltipTruncated()
			})
		},
	)
}

func fileSidebarPreview(m *Model) {
	ui.Dynamic(func() {
		f := m.activeFile.Get()
		if f == nil {
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("暂无交付文件").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			return
		}
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			// 预览头不再重复页签里的文件名，改为显示完整路径，信息量更大。
			path := strings.TrimSpace(f.Path)
			if path == "" {
				path = f.Name
			}
			ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(10, 14, 10)), s.Gap(8), s.Align(s.Center),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Text(path).Style(
					s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1),
				).Label("交付文件路径").TooltipTruncated()
			})
			fileSidebarBody(m, f)
		})
	})
}

// filePathCopyButton 是交付文件卡里的路径图标：卡片悬浮或聚焦时显现，
// 悬浮显示完整路径，点击把路径写入剪贴板并短暂显示对勾。它嵌在可点击的
// 文件卡里，点击由最内层按钮处理，不会顺带打开文件。
func filePathCopyButton(path, key, iconLabel string) {
	copied := ui.NewSignal(false)
	ui.ButtonBase().Key(key).Label("复制文件路径").Tooltip(path).Style(
		s.Width(22), s.Height(22), s.Padding(s.Pad(3)), s.Radius(6),
		s.BorderWidth(0), s.Background(s.Transparent), s.NoShrink(true),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfacePressed)),
		s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)),
		s.When(copied, s.Opacity(1)),
	).OnClick(func() {
		c := ui.Current()
		c.WriteClipboard(path)
		copied.Set(true)
		c.After(2*time.Second, func() { copied.Set(false) })
	}).Children(func() {
		ui.Icon(func() *ui.SVG {
			if copied.Get() {
				return icons.Check()
			}
			return icons.Copy()
		}).Label(iconLabel).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(func() s.Color {
			if copied.Get() {
				return s.Palette.Success
			}
			return s.Palette.TextMuted
		}))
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
			fileTextPreview(m, f)
		}
	})
}

func fileTextPreview(m *Model, f *GeneratedFile) {
	if !isTextFileMime(f.MimeType.Get()) {
		filePreviewNotice("暂不支持预览此类型文件")
		return
	}
	if content := f.Content.Get(); content != "" {
		if isMarkdownMime(f.MimeType.Get()) {
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(s.Pad(4, 14, 14))).Children(func() {
				markdown.View(f.Content, &m.md).Style(s.FontSize(13), s.LineHeight(1.55)).Label("交付文件内容")
			})
			return
		}
		// 能按文件名或 shebang 识别出语言的文本走只读代码编辑器（语法高亮、
		// 行号、软换行、折叠）；识别不出的保持普通文本预览。
		if lang := editor.LanguageForText(f.Name, content); lang != nil {
			fileCodePreview(f, content, lang)
			return
		}
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(s.Pad(4, 14, 14))).Children(func() {
			ui.Text(content).Style(s.FontSize(13), s.LineHeight(1.5)).Label("交付文件内容").Selectable()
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

// fileCodePreview 用只读代码编辑器展示代码文件。状态挂在文件对象上，
// 切回页签时保留滚动位置与折叠；文件内容重新读取后也只替换文本。
func fileCodePreview(f *GeneratedFile, content string, lang *editor.Language) {
	st := f.codeEditor
	if st == nil {
		st = &editor.State{
			Buffer:   editor.NewBuffer(content),
			ReadOnly: true,
			SoftWrap: true,
			Label:    "交付文件内容",
		}
		st.Buffer.SetLanguage(lang)
		f.codeEditor = st
	} else if st.Buffer.String() != content {
		st.Buffer.Reset(content)
	}
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		editor.View(st).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	})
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
			ui.Image(bitmap).Fit(ui.Contain).Label("交付文件图片预览").
				Style(s.Width(s.Fill), s.Height(240), s.Radius(8))
		})
	})
}

func filePreviewNotice(text string) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(s.Pad(20, 20))).Children(func() {
		ui.Text(text).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.TextAlign(s.Center))
	})
}
