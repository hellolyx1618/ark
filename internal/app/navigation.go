package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/chat"
	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/importer"
	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/people"
	"github.com/hellolyx1618/ark/internal/settings"
	"github.com/hellolyx1618/ark/internal/uikit"
)

const (
	defaultSidebarWidth float32 = 220
	minSidebarWidth     float32 = 180
	maxSidebarWidth     float32 = 360
	minContentWidth     float32 = 420
)

// nav 是侧栏的导航项，顺序即展示顺序。图标函数放在这里而不是全局注册表里，
// 这样没用到的 Lucide 图标不会进入程序。
var nav = []struct {
	ID, Label string
	Icon      func() *ui.SVG
}{
	{"chat", "对话", icons.MessageSquare},
	{"media", "媒体库", icons.Images},
	{"people", "人物", icons.Users},
	{"import", "导入", icons.Upload},
	{"settings", "设置", icons.SlidersHorizontal},
}

var navItem = s.Of(
	s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Gap(8),
	s.Padding(s.Pad(6, 10, 6, 10)), s.Radius(8),
	s.Cursor(s.CursorPointer), s.Hover(s.Background(uikit.NavHover)),
	s.Pressed(s.Background(s.Palette.SurfacePressed)),
)

// toastViewport 把 Toast 放在标题栏下方居中，改用与 Ark 卡片一致的浅色底座。
// 覆盖层不占页面高度，不会把内容挤动；上边距跟随标题栏实际高度。
func toastViewport(bar ui.Reader[ui.TitleBar]) {
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Center), s.Dynamic(func() s.Attr {
			return s.Margin(titleBarHeight(bar.Get())+toastTitleBarGap, 0, 0, 0)
		}))
	}, func(t ui.ToastParts) {
		errorLook := s.When(t.Type == "error", s.Of(
			s.Background(uikit.BadBg), s.TextColor(uikit.BadFg), s.BorderColor(uikit.BadBorder),
		))
		t.Root.Style(
			s.Radius(10), s.Padding(s.Pad(9, 14)), s.MaxWidth(480),
			s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			s.Shadow(s.BoxShadow{Y: 4, Blur: 16, Color: s.RGBA(0, 0, 0, 0.12)}),
			errorLook,
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
					ui.Text(t.Title).Style(s.FontSize(13), s.FontWeight(s.Medium))
					if t.Description != "" {
						ui.Text(t.Description).Style(s.FontSize(12), s.Opacity(0.75))
					}
				})
				if t.Action != "" {
					t.ActionButton().Style(
						s.Radius(6), s.Padding(s.Pad(4, 9)),
						s.Background(uikit.SoftBg), s.TextColor(s.Palette.Accent),
						s.BorderWidth(1), s.BorderColor(uikit.SoftHover),
						s.FontSize(12), s.FontWeight(s.Medium),
					).Children(func() { ui.Text(t.Action) })
				}
			})
		})
	})
}

// root 画整个窗口：标题栏 + 侧栏与内容区的分隔布局。
func root(a *App) {
	bar := ui.Current().TitleBar()
	toastViewport(bar)
	a.Importer.StartEvents()
	startProcessRefresh(a)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		windowTitleBar(a, bar)
		split := ui.Split(a.SidebarWidth,
			func() { sidebar(a) },
			func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(s.Fill), s.Background(uikit.PageBG)).Children(func() {
					ui.Dynamic(func() {
						switch a.Page.Get() {
						case "chat":
							chat.View(a.Chat)
						case "import":
							importer.View(a.Importer)
						case "media":
							media.View(a.Media)
						case "people":
							people.View(a.People)
						case "settings":
							settings.View(a.Settings)
						default:
							placeholder(a)
						}
					})
				})
			}).
			Limits(ui.SplitLimits{
				FirstMin:  minSidebarWidth,
				FirstMax:  maxSidebarWidth,
				SecondMin: minContentWidth,
			}).
			Reset(defaultSidebarWidth)
		split.Style(s.Width(s.Fill), s.Height(s.Fill))
	})
	// 启动进入的活动会话也算“打开会话”：只恢复这一个会话的历史，不为全部会话拉事件。
	a.Chat.RestoreInitialThread()
}

// sidebar 画侧栏：导航、会话列表（由对话模块自己画）与底部的运行状态。
func sidebar(a *App) {
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(s.Fill), s.Padding(s.Pad(14, 10, 10)), s.Gap(2)).Children(func() {
		// 根列 Gap(2) 会在相邻子项间各加 2 像素：10+2、8+2+2、8+2+2 均为 12 像素组间距。
		ui.Text("Ark").Style(s.FontSize(17), s.FontWeight(s.Bold), s.Padding(s.Pad(0, 10)), s.Margin(s.Pad(0, 0, 10)))
		chat.SidebarNewChat(a.Chat)
		ui.Spacer().Style(s.Height(8))
		for _, n := range nav {
			n := n
			selected := func() bool { return a.Page.Get() == n.ID }
			ui.ButtonBase().Label(n.Label).Key("nav-"+n.ID).Style(navItem, s.Background(func() s.Color {
				if selected() {
					return uikit.NavOn
				}
				return s.Transparent
			}), s.FontWeight(func() s.Weight {
				if selected() {
					return s.Semibold
				}
				return s.Regular
			})).OnClick(func() {
				a.show(n.ID)
			}).Children(func() {
				ui.Icon(n.Icon()).Style(s.Width(16), s.Height(16))
				ui.Text(n.Label).Style(s.SingleLine(true), s.MinWidth(0))
			})
		}
		ui.Spacer().Style(s.Height(8))
		chat.SidebarThreads(a.Chat)
		// 状态点与文字从运行中的导入任务派生；没有任务时才显示本地服务状态。
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10, 2)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border), s.Gap(7)).Children(func() {
			ui.Box().Style(s.Width(8), s.Height(8), s.Radius(999), s.Background(func() s.Color {
				switch {
				case a.Importer.RunningTask() != nil:
					return s.Palette.Accent
				case a.Importer.HasQueued():
					return s.Palette.Warning
				case a.Sidecar.Get():
					return s.Palette.Success
				}
				// 本地模型服务是可选项；未启用按常规状态显示，不用红色警告。
				return s.Palette.TextMuted
			}))
			ui.Text(a.Importer.StatusText).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0))
		})
	})
}

// show 切到某一页，并在进入时按需刷新那一页的数据。
func (a *App) show(id string) {
	a.Page.Set(id)
	switch id {
	case "import":
		// 进入导入页时重新读任务与本地服务状态。
		a.Importer.RefreshTasks()
		a.Importer.CheckSidecar()
	case "media":
		// 每次进入媒体页都重新读库，导入后回到这里也能看到最新内容。
		a.Media.Refresh()
	case "people":
		// 人物可能被改名、合并或忽略，进入时重新读库。
		a.People.Refresh()
	}
}

// placeholder 是还没有实现的页面。
func placeholder(a *App) {
	label := ""
	for _, n := range nav {
		if n.ID == a.Page.Get() {
			label = n.Label
		}
	}
	ui.Column().Style(s.Grow(1)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text(label).Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(20), s.FontWeight(s.Medium))
			ui.Text("界面待实现").Style(s.TextColor(s.Palette.TextMuted))
		})
	})
}
