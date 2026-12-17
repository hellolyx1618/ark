package chat

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/thumbs"
	"ark/internal/uikit"
)

const artifactSidebarWidth float32 = 320

var artifactToggleStyle = s.Of(
	s.Padding(s.Pad(5, 10)), s.Radius(7), s.BorderWidth(0),
	s.Background(s.Transparent), s.Cursor(s.CursorPointer),
	s.Hover(s.Background(s.Palette.SurfaceHover)),
	s.Pressed(s.Background(s.Palette.SurfacePressed)),
)

// artifactSidebar 展示当前会话的最新生成物，并加载选中项的版本内容。
// 列表使用 State.activeArtifacts（按名称取最新）；选中按名称记录，版本切换由后续迭代处理。
func artifactSidebar(m *Model) {
	ui.Column().Style(
		s.Width(artifactSidebarWidth), s.NoShrink(true), s.Height(s.Fill), s.MinHeight(0),
		s.Background(s.Palette.Surface), s.BorderWidth(0, 0, 0, 1), s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 14)), s.Gap(6), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("生成物").Style(s.FontSize(14), s.FontWeight(s.Medium))
			ui.Text(func() string {
				return strconv.Itoa(len(m.activeArtifacts.Get()))
			}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
		})
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(220), s.Padding(s.Pad(0, 6, 8))).Children(func() {
			ui.For(m.activeArtifacts, func(a *Artifact) string { return a.ID }, func(a *Artifact) {
				artifactSidebarRow(m, a)
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Border))
		artifactSidebarPreview(m)
	})
}

func artifactSidebarRow(m *Model, a *Artifact) {
	selected := func() bool {
		cur := m.activeArtifact.Get()
		return cur != nil && cur.Name == a.Name
	}
	ui.ButtonBase().Label("生成物："+a.Name).Key("artifact-sidebar-"+a.ID).
		Style(
			s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Gap(8),
			s.Padding(s.Pad(6, 10)), s.Radius(7), s.BorderWidth(0, 0, 0, 3),
			s.Cursor(s.CursorPointer),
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
		m.artifactSelectedName.Set(a.Name)
	}).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(a.Name).Style(s.FontSize(13), s.SingleLine(true), s.MinWidth(0))
			ui.Text("v"+strconv.FormatInt(a.Version, 10)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
	})
}

func artifactSidebarPreview(m *Model) {
	ui.Dynamic(func() {
		a := m.activeArtifact.Get()
		if a == nil {
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text("暂无生成物").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			return
		}
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 14, 8)), s.Gap(3)).Children(func() {
				ui.Text(func() string {
					return a.Name + " · v" + strconv.FormatInt(a.Version, 10)
				}).Style(s.FontSize(14), s.FontWeight(s.Medium), s.SingleLine(true), s.MinWidth(0))
				ui.Show(func() bool { return strings.TrimSpace(a.MimeType.Get()) != "" }, func() {
					ui.Text(a.MimeType).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
			})
			artifactSidebarBody(m, a)
		})
	})
}

func artifactSidebarBody(m *Model, a *Artifact) {
	ui.Dynamic(func() {
		if a.Kind.Get() == ArtifactUnknown {
			if a.Status.Get() == ArtifactFailed {
				artifactPreviewNotice("文件已丢失")
				return
			}
			artifactPreviewNotice("正在确认文件信息…")
			return
		}
		switch a.Kind.Get() {
		case ArtifactImage:
			artifactImagePreview(m, m.ActiveID.Get(), a)
		default:
			artifactTextPreview(a)
		}
	})
}

func artifactTextPreview(a *Artifact) {
	if a.Status.Get() == ArtifactFailed {
		artifactPreviewNotice("文件内容不可用")
		return
	}
	if !isTextArtifactMime(a.MimeType.Get()) {
		artifactPreviewNotice("暂不支持预览此类型文件")
		return
	}
	if content := a.Content.Get(); content != "" {
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(s.Pad(4, 14, 14))).Children(func() {
			ui.Text(content).Style(s.FontSize(13), s.LineHeight(1.5)).Label("生成物内容").Selectable()
		})
		return
	}
	switch {
	case a.Size.Get() > maxArtifactPreviewBytes:
		artifactPreviewNotice("文件较大，暂不加载预览")
	case a.Size.Get() > 0:
		artifactPreviewNotice("正在加载内容…")
	default:
		artifactPreviewNotice("（空文件）")
	}
}

func artifactImagePreview(m *Model, sessionID string, a *Artifact) {
	if m.thumbs == nil {
		artifactPreviewNotice("图片预览不可用")
		return
	}
	ui.Dynamic(func() {
		m.thumbs.ArtifactVersion.Get()
		bitmap := m.thumbs.Artifact(thumbs.ArtifactKey(sessionID, a.Name, a.Version))
		if bitmap == nil {
			artifactPreviewNotice("正在加载图片…")
			return
		}
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(s.Pad(8, 14))).Children(func() {
			ui.Image(bitmap).Fit(ui.Contain).Label("生成物图片预览").
				Style(s.Width(s.Fill), s.Height(240), s.Radius(8))
		})
	})
}

func artifactPreviewNotice(text string) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(s.Pad(20, 20))).Children(func() {
		ui.Text(text).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.TextAlign(s.Center))
	})
}
