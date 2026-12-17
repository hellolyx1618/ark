package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/chat"
	"ark/internal/importer"
	"ark/internal/media"
	"ark/internal/people"
	"ark/internal/settings"
	"ark/internal/uikit"
)

const (
	defaultSidebarWidth float32 = 220
	minSidebarWidth     float32 = 180
	maxSidebarWidth     float32 = 360
	minContentWidth     float32 = 420
)

// nav 是侧栏的导航项，顺序即展示顺序。
var nav = []struct{ ID, Label string }{
	{"chat", "对话"}, {"media", "媒体库"}, {"people", "人物"}, {"import", "导入"}, {"settings", "设置"},
}

var navIcons = map[string]*ui.SVG{
	"chat":     ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M2.5 3.5h11v7h-6L4 13v-2.5H2.5z" fill="none" stroke="#000" stroke-width="1.3" stroke-linejoin="round"/></svg>`)),
	"media":    ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M2.5 2.5h5v5h-5zM8.5 2.5h5v5h-5zM2.5 8.5h5v5h-5zM8.5 8.5h5v5h-5z" fill="none" stroke="#000" stroke-width="1.3" stroke-linejoin="round"/></svg>`)),
	"people":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M8 2.2a2.3 2.3 0 1 1 0 4.6 2.3 2.3 0 0 1 0-4.6ZM3 13.5c0-2.4 2.2-3.8 5-3.8s5 1.4 5 3.8" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"/></svg>`)),
	"import":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M8 2v8M4.8 6.8 8 10l3.2-3.2M3 12.5h10" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"/></svg>`)),
	"settings": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M3 4h10M3 8h10M3 12h10M6 2.5v3M10 6.5v3M5.5 10.5v3" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round"/></svg>`)),
}

var navItem = s.Of(
	s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Gap(8),
	s.Padding(s.Pad(6, 10, 6, 7)), s.Radius(8), s.BorderWidth(0, 0, 0, 3),
	s.Cursor(s.CursorPointer), s.Hover(s.Background(uikit.NavHover)),
	s.Pressed(s.Background(s.Palette.SurfacePressed)),
)

// root 画整个窗口：标题栏 + 侧栏与内容区的分隔布局。
func root(a *App) {
	a.Importer.StartEvents()
	startProcessRefresh(a)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		windowTitleBar(a)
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
		ui.Text("Ark").Style(s.FontSize(17), s.FontWeight(s.Bold), s.Padding(s.Pad(0, 10)), s.Margin(s.Pad(0, 0, 12)))
		chat.SidebarNewChat(a.Chat)
		ui.Spacer().Style(s.Height(10))
		for _, n := range nav {
			n := n
			selected := func() bool { return a.Page.Get() == n.ID }
			ui.ButtonBase().Label(n.Label).Key("nav-"+n.ID).Style(navItem, s.Background(func() s.Color {
				if selected() {
					return uikit.NavOn
				}
				return s.Transparent
			}), s.BorderColor(func() s.Color {
				if selected() {
					return s.Palette.Accent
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
				ui.Icon(navIcons[n.ID]).Style(s.Width(16), s.Height(16))
				ui.Text(n.Label).Style(s.SingleLine(true), s.MinWidth(0))
			})
		}
		ui.Spacer().Style(s.Height(12))
		chat.SidebarThreads(a.Chat)
		ui.Spacer().Style(s.Grow(1))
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
				return s.Palette.Danger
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
