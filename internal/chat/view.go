package chat

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"ark/internal/agent"
	"ark/internal/thumbs"
	"ark/internal/uikit"
)

// ---------- 图标 ----------

var (
	chevronDownIcon  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="m4 6 4 4 4-4" fill="none" stroke="#000" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
	chevronRightIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="m6 4 4 4-4 4" fill="none" stroke="#000" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
)

var stepIcons = map[string]*ui.SVG{
	"search": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="7" cy="7" r="4.2" fill="none" stroke="#000" stroke-width="1.3"/><path d="m10.2 10.2 3.3 3.3" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round"/></svg>`)),
	"write":  ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M11.4 2.6 13.4 4.6 6 12l-3 .8.8-3z" fill="none" stroke="#000" stroke-width="1.3" stroke-linejoin="round"/><path d="M10.2 3.8 12.2 5.8" fill="none" stroke="#000" stroke-width="1.3"/></svg>`)),
	"file":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M4 2.5h5l3 3v8H4z" fill="none" stroke="#000" stroke-width="1.3" stroke-linejoin="round"/><path d="M9 2.5v3h3M6 9h4M6 11.5h4" fill="none" stroke="#000" stroke-width="1.3"/></svg>`)),
	"task":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M5.5 2.5h5v1.3h-5zM4 3.8h8v10H4zM6 7h4M6 9.5h4M6 12h2.5" fill="none" stroke="#000" stroke-width="1.3" stroke-linejoin="round"/></svg>`)),
	"check":  ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="m3.5 8.5 3 3 6-7" fill="none" stroke="#000" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`)),
	"error":  ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="m4 4 8 8M12 4l-8 8" fill="none" stroke="#000" stroke-width="1.5" stroke-linecap="round"/></svg>`)),
	"stop":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="4" y="4" width="8" height="8" rx="1.5" fill="none" stroke="#000" stroke-width="1.5"/></svg>`)),
}

var replyIcons = map[string]*ui.SVG{
	"copy": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="5.5" y="5.5" width="8" height="8" rx="1.5" fill="none" stroke="#000" stroke-width="1.3"/><path d="M10.5 3.5h-7a1 1 0 0 0-1 1v7" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round"/></svg>`)),
}

var evidenceIcons = map[string]*ui.SVG{
	"photo": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="2.2" y="3" width="11.6" height="10" rx="2" fill="none" stroke="#000" stroke-width="1.2"/><circle cx="6" cy="6.4" r="1.1" fill="none" stroke="#000" stroke-width="1.1"/><path d="m3.2 11.4 3-3 2.2 2.2 2-1.8 2.4 2.6" fill="none" stroke="#000" stroke-width="1.2" stroke-linecap="round" stroke-linejoin="round"/></svg>`)),
}

// ---------- 页面 ----------

// View 画对话页：标题栏、消息流与输入框。
func View(m *Model) {
	feed := &chatFeed{}
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text(func() string {
				if c := m.Current(); c != nil {
					return c.Title
				}
				return "新对话"
			}).Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.Show(func() bool {
			c := m.Current()
			return c != nil && len(c.Msgs.Get()) > 0
		}, func() {
			// 有消息时消息列表占满剩余空间，列表自己滚动并跟随底部；输入框固定在底部。
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				ui.Dynamic(func() { chatView(m, feed) })
			})
			composer(m, feed)
		}, func() {
			// 空的新会话里，欢迎语、建议问题和输入框一起居中。
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(s.Pad(20, 24))).Children(func() {
				emptyChatWelcome(m, feed)
				composer(m, feed)
			})
		})
	})
}

// SidebarNewChat 画侧栏顶部的「新对话」按钮；路由由模块自己交给 app。
func SidebarNewChat(m *Model) {
	ui.ButtonBase().Label("新对话").Key("new-chat").Style(sideBtn).OnClick(func() {
		m.startNewChat()
		m.navigate()
	}).Children(func() {
		ui.Text("＋ 新对话")
	})
}

// SidebarThreads 画侧栏里的会话列表与折叠开关；路由由模块自己交给 app。
func SidebarThreads(m *Model) {
	ui.Text("最近").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Padding(s.Pad(8, 10, 2)))
	ui.For(m.VisibleThreads, func(t Thread) string { return t.ID }, func(t Thread) {
		ui.Row().Key("thread-row-"+t.ID).Label("会话行："+t.Title).
			Style(threadItem, s.Background(func() s.Color {
				if m.onChatPage() && m.Thread.Get() == t.ID {
					return uikit.NavOn
				}
				return s.Transparent
			}), s.BorderColor(func() s.Color {
				if m.onChatPage() && m.Thread.Get() == t.ID {
					return s.Palette.Accent
				}
				return s.Transparent
			})).OnClick(func() {
			m.OpenThread(t.ID)
			m.navigate()
		}).Children(func() {
			ui.Show(func() bool { return t.ID == draftThreadID || m.RenamingThreadID.Get() != t.ID }, func() {
				ui.ButtonBase().Label(t.Title).Key("thread-"+t.ID).Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Start), s.Background(s.Transparent), s.BorderWidth(0)).OnClick(func() {
					m.OpenThread(t.ID)
					m.navigate()
				}).Children(func() {
					ui.Text(t.Title).Style(s.SingleLine(true), s.MinWidth(0), s.TextAlign(s.Start))
				})
			})
			ui.Show(func() bool { return t.ID != draftThreadID && m.RenamingThreadID.Get() == t.ID }, func() {
				input := ui.TextInput(m.RenameDraft)
				input.Label("重命名会话").Key("rename-" + t.ID)
				input.OnSubmit(func() { m.commitThreadRename(t.ID) }).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape {
							m.cancelThreadRename()
							return true
						}
						return false
					}).
					Style(s.Grow(1), s.MinWidth(0), s.Padding(s.Pad(4, 6)), s.Radius(6), s.Background(s.Palette.Surface), s.FontSize(14)).
					AutoFocus()
				ui.Button("✓").Key("rename-save-"+t.ID).Label("保存重命名").
					Style(s.Width(22), s.Height(22), s.NoShrink(true), s.Padding(0), s.FontSize(12), s.Background(s.Transparent), s.TextColor(s.Palette.Success)).
					OnClick(func() { m.commitThreadRename(t.ID) })
				ui.Button("×").Key("rename-cancel-"+t.ID).Label("取消重命名").
					Style(s.Width(22), s.Height(22), s.NoShrink(true), s.Padding(0), s.FontSize(12), s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted)).
					OnClick(func() { m.cancelThreadRename() })
			})
			menuOpen := ui.NewSignal(false)
			menu := ui.MenuBase(menuOpen)
			menu.Trigger.Label("会话操作："+t.Title).Key("thread-menu-"+t.ID).
				Style(s.Width(24), s.Height(24), s.NoShrink(true), s.Padding(0), s.FontSize(14),
					s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text))).
				Children(func() { ui.Text("⋯") })
			menu.Popup(func(panel ui.Element) {
				panel.Style(s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
					s.Radius(10), s.Padding(s.Pad(4)), s.Width(160), s.Gap(2))
				if t.ID != draftThreadID {
					menu.Item().Label("重命名").OnClick(func() { m.beginThreadRename(t.ID, t.Title) }).
						Style(s.Padding(s.Pad(8, 10)), s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover))).
						Children(func() { ui.Text("重命名") })
					menu.Separator().Style(s.Height(1), s.Background(s.Palette.Border), s.Margin(s.Pad(4, 0)))
				}
				menu.Item().Label("删除").OnClick(func() { m.deleteThread(t.ID) }).
					Style(s.Padding(s.Pad(8, 10)), s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover))).
					Children(func() { ui.Text("删除").Style(s.TextColor(s.Palette.Danger)) })
			})
		})
	})
	ui.Show(func() bool { return len(m.Threads.Get()) > collapsedThreadLimit }, func() {
		ui.ButtonBase().Label("切换会话列表").Key("toggle-thread-list").
			Style(s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Gap(6),
				s.Padding(s.Pad(7, 10)), s.Margin(s.Pad(4, 0, 2)), s.Radius(6),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text))).
			OnClick(func() { m.ShowAllThreads.Set(!m.ShowAllThreads.Peek()) }).Children(func() {
			ui.Text(func() string {
				if m.ShowAllThreads.Get() {
					return "收起"
				}
				return "查看更多 (" + strconv.Itoa(len(m.Threads.Get())-collapsedThreadLimit) + ")"
			}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string {
				if m.ShowAllThreads.Get() {
					return "⌃"
				}
				return "⌄"
			}).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
		})
	})
}

var (
	sideBtn = s.Of(
		s.Width(s.Fill), s.Justify(s.Start), s.Gap(8),
		s.Padding(s.Pad(8, 10)), s.Radius(8),
		s.Background(uikit.NavHover), s.TextColor(s.Palette.Text), s.FontWeight(s.Medium),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.LightDark(s.Hex("#d7dce4"), s.Hex("#303641")))),
		s.Pressed(s.Background(s.LightDark(s.Hex("#ccd2dc"), s.Hex("#383f4a")))),
	)
	threadItem = s.Of(
		s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start),
		s.Padding(s.Pad(5, 10, 5, 7)), s.Radius(8), s.BorderWidth(0, 0, 0, 3),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(uikit.NavHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
)

// emptyChatWelcome 画空的新会话欢迎语和建议问题。
func emptyChatWelcome(m *Model, feed *chatFeed) {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
		ui.Text("Ark").Style(s.FontSize(26), s.FontWeight(s.Bold))
		ui.Text("你的个人记忆助手").Style(s.TextColor(s.Palette.TextMuted))
		ui.Spacer().Style(s.Height(18))
		for i, q := range []string{"我都去过哪些地方？", "2023 年我做了什么？", "找找和妈妈的合照"} {
			ui.Button(q).Key("suggest-"+strconv.Itoa(i)).Style(s.Width(300), s.Margin(s.Pad(0, 0, 8))).OnClick(func() { m.Draft.Set(q); m.Send(feed) })
		}
	})
}

// chatFeed 指向当前消息列表。切换会话时 Dynamic 会重建列表，滚动操作每次取最新列表。
type chatFeed struct {
	list *ui.ListElement[Message, string]
}

// scrollToEnd 滚到最新消息；列表已销毁（例如回到空会话）时什么都不做。
func (f *chatFeed) scrollToEnd() {
	if f == nil || f.list == nil || !f.list.Valid() {
		return
	}
	f.list.ScrollToEnd()
}

// chatView 画已有消息的消息流：只创建可见行的纵向列表，并跟随底部。
//
// 列表绑定当前会话的 Msgs 信号，消息增删只更新行，不重建整个对话区。
func chatView(m *Model, feed *chatFeed) {
	c := m.Current()
	if c == nil {
		if feed != nil {
			feed.list = nil
		}
		return
	}
	list := ui.List(c.Msgs, func(msg Message) string { return msg.ID }, func(msg Message, _ ui.ListRow) {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(640), s.Align(s.Stretch), s.Margin(s.Pad(10, s.AutoMargin))).Children(func() {
			messageView(m, msg)
		})
	}).FollowEnd()
	list.Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(s.Pad(10, 24)))
	if feed != nil {
		feed.list = list
	}
}

// messageView 画一条消息：按 User 分用户气泡与助手回复两路。
func messageView(m *Model, msg Message) {
	if msg.User {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.End), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				ui.Text(msg.Prompt).Style(s.FontSize(16), s.LineHeight(1.5), s.MaxWidth(s.Percent(78)), s.Padding(s.Pad(8, 12)),
					s.Radius(14, 14, 4, 14), s.Background(s.Palette.Accent), s.TextColor(uikit.UserText), s.SelectionColor(s.LightDark(s.Hex("#ffffff66"), s.Hex("#00000055")))).Selectable()
			})
			userFooter(msg)
		})
		return
	}
	assistantView(m, msg)
}

// assistantView 画助手回复：头像行 + part 列表 + 回复信息栏。
func assistantView(m *Model, msg Message) {
	ui.Column().Style(s.Gap(6)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("A").Style(s.Width(24), s.Height(24), s.TextAlign(s.Center), s.LineHeight(24.0/12.0), s.FontSize(12), s.FontWeight(s.Bold),
				s.Radius(7), s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText)).Label("Ark 头像")
			ui.Text("Ark").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)).Label("回复作者 Ark")
		})
		bodyParts(m, msg)
		replyFooter(m, msg)
	})
}

// bodyParts 按 part 顺序渲染一轮内容；所有助手消息都走这一条路径。
//
// 段顺序就是事件顺序：预叙文本在工具卡片之前、最终回答在工具卡片之后。
func bodyParts(m *Model, msg Message) {
	if msg.Parts == nil {
		return
	}
	ui.For(msg.Parts, func(p Part) string { return p.ID }, func(p Part) {
		switch p.Kind {
		case PartTools:
			toolPanel(m, msg, p)
		case PartReasoning:
			reasoningPanel(m, msg, p)
		case PartArtifacts:
			artifactPanel(m, msg, p)
		case PartErrMsg:
			errMsgLine(msg, p)
		default:
			partText(m, msg, p)
		}
	})
}

// partText 渲染一段正文：流式原地增长，不重建行。
//
// 正文信号用 Get 而不是 Peek：markdown.Stream 在自己的 watch 里读 src，
// Peek 不登记依赖，正文增长时那一行不会重渲染，文字就永远停在空的那一版（§7.3）。
func partText(m *Model, msg Message, p Part) {
	if p.Text == nil {
		return
	}
	ui.Show(func() bool { return msg.Found.Get() }, func() {
		markdown.Stream(func() string { return p.Text.Get() }, func() bool {
			return msg.Done.Get() || msg.partSealed(p)
		}, &m.md).Style(s.FontSize(16))
	}, func() {
		ui.Text("正在查找相关记忆……").Style(s.FontSize(16), s.TextColor(s.Palette.TextMuted))
	})
}

// partSealed 判断这一段是否已经封段：后面还有别的段就是封段了。
//
// 用 Get：封段与否要随 part 列表的变化重新判断，Peek 不会唤醒这一段。
func (msg Message) partSealed(p Part) bool {
	if msg.Parts == nil {
		return false
	}
	parts := msg.Parts.Get()
	for i := range parts {
		if parts[i].ID == p.ID {
			return i < len(parts)-1
		}
	}
	return false
}

// toolPanel 渲染工具段：折叠面板里是这一段的工具卡。
//
// 面板标题只看这一段自己的卡与耗时，不掺整轮的用时。
func toolPanel(m *Model, msg Message, p Part) {
	if p.Tools == nil {
		return
	}
	cards := func() []ToolCard { return p.Tools.Get() }
	ui.Show(func() bool { return len(cards()) > 0 }, func() {
		open := ui.NewSignal(false)
		co := ui.CollapsibleBase(open)
		co.Trigger.Label("执行过程").Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center), s.Padding(s.Pad(2, 0)),
			s.Radius(7), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() {
			ui.Text(func() string { return toolPanelTitle(cards(), msg.Complete.Get(), elapsedOf(msg)) }).Label("完成状态文案").
				Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
			ui.Icon(func() *ui.SVG {
				if open.Get() {
					return chevronDownIcon
				}
				return chevronRightIcon
			}).Label("展开图标").Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		})
		co.Panel(func(panel ui.Element) {
			panel.Style(s.Gap(8), s.Padding(s.Pad(4, 0, 2, 0)), s.Margin(s.Pad(4, 0, 0, 0)))
			ui.For(cards, func(c ToolCard) string { return c.ID }, func(c ToolCard) {
				toolRow(m, c)
			})
		})
	})
}

// toolPanelTitle 是工具面板的标题：用这一段自己的卡，耗时取整轮用时。
//
// elapsed 是整轮用时（Message.Elapsed）：面板标题说的是「这一轮做了多久」，
// 不是「这些工具跑了多久」——工具卡自己的耗时长在展开态里逐卡显示。
func toolPanelTitle(cards []ToolCard, complete bool, elapsed time.Duration) string {
	if len(cards) == 0 {
		if complete {
			return "已完成" + elapsedSuffix(elapsed) + " · 0 步"
		}
		return "执行过程"
	}
	running := 0
	runningTitle := ""
	for _, c := range cards {
		if c.Status == "running" {
			running++
			if runningTitle == "" {
				runningTitle = c.Title
			}
		}
	}
	if running == 1 {
		title := "正在" + runningTitle + "…"
		if done := cardDoneCount(cards); done > 0 {
			title += " · 已完成 " + itoa(done) + " 步"
		}
		return title
	}
	if running > 1 {
		return "正在同时执行 " + itoa(running) + " 个步骤…"
	}
	if complete {
		return "已完成" + elapsedSuffix(elapsed) + " · " + itoa(len(cards)) + " 步"
	}
	title := "执行过程 · " + itoa(len(cards)) + " 步"
	if d := cardsDuration(cards); d > 0 {
		title += " · 用时 " + formatStepDuration(d)
	}
	return title
}

// elapsedSuffix 把用时写成标题里的后缀；没有用时就留空。
func elapsedSuffix(elapsed time.Duration) string {
	if elapsed <= 0 {
		return ""
	}
	return " " + formatStepDuration(elapsed)
}

// elapsedOf 取这一轮的用时；没有用时信号时返回 0。
func elapsedOf(msg Message) time.Duration {
	if msg.Elapsed == nil {
		return 0
	}
	return msg.Elapsed.Get()
}

// cardDoneCount 数已经完成的工具卡。
func cardDoneCount(cards []ToolCard) int {
	done := 0
	for _, c := range cards {
		if c.Status == "ok" {
			done++
		}
	}
	return done
}

// cardsDuration 汇总工具卡的耗时。
func cardsDuration(cards []ToolCard) time.Duration {
	var total time.Duration
	for _, c := range cards {
		total += c.Duration
	}
	return total
}

// toolRow 渲染一张工具卡：折叠态是一行分段摘要，展开后是详情。
//
// 摘要分三段，各有各的截断规则：方法名不截断（NoShrink），参数与结果各自截断
// 并悬浮看全文（§7.4）。
func toolRow(m *Model, card ToolCard) {
	icon, iconLabel := toolIcon(card)
	color := s.Palette.TextMuted
	if card.Status == "error" {
		color = s.Palette.Danger
	}
	open := ui.NewSignal(false)
	co := ui.CollapsibleBase(open)
	co.Trigger.Label("工具卡").Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Start), s.Padding(s.Pad(2, 0, 2, 0))).Children(func() {
		ui.Row().Style(s.Width(24), s.Height(24), s.NoShrink(true), s.Radius(7), s.Background(s.Palette.SurfaceHover),
			s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			if card.Status == "running" {
				ui.Spinner().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.Accent)).Label("步骤进行中")
			} else {
				ui.Icon(icon).Label(iconLabel).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(color))
			}
		})
		ui.Text(card.Line.Title).Style(s.FontSize(12), s.FontWeight(s.Medium), s.NoShrink(true)).Label("方法名")
		if card.Line.Args != "" {
			ui.Text(card.Line.Args).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted),
				s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Label("工具参数").TooltipTruncated()
		} else {
			ui.Spacer().Style(s.Grow(1))
		}
		if card.Line.Result != "" {
			ui.Text("· "+card.Line.Result).Style(s.FontSize(12), s.TextColor(color),
				s.NoShrink(true), s.SingleLine(true)).Label("工具结果").TooltipTruncated()
		}
	})
	co.Panel(func(panel ui.Element) {
		panel.Style(s.Gap(4), s.Padding(s.Pad(4, 0, 2, 18)))
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Text(toolStatusText(card.Status)).Style(s.FontSize(12), s.TextColor(color)).Label("工具状态")
			if card.Duration > 0 {
				ui.Text(formatStepDuration(card.Duration)).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Label("工具耗时")
			}
		})
		if card.ArgsText != "" {
			ui.Text(card.ArgsText).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).Label("工具参数全文")
		}
		if card.ResultText != "" {
			ui.Text(card.ResultText).Style(s.FontSize(12), s.TextColor(color), s.SingleLine(true)).Label("工具结果全文")
		}
		evidenceCards(m, card.Evidence)
	})
}

// toolStatusText 把工具卡状态翻成中文。
func toolStatusText(status string) string {
	switch status {
	case "running":
		return "进行中"
	case "ok":
		return "已完成"
	case "error":
		return "失败"
	case "interrupted":
		return "已中断"
	case "pending":
		return "等待回答"
	}
	return status
}

// evidenceCards 把工具卡带回来的照片命中放在结果行下面；没有命中时不占位。
func evidenceCards(m *Model, hits []agent.PhotoHit) {
	items := dedupePhotoHits(hits)
	if len(items) == 0 {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Margin(s.Pad(6, 0, 0, 0)),
		s.BorderWidth(0, 0, 0, 2), s.BorderColor(s.Palette.Border), s.Padding(s.Pad(0, 0, 0, 9))).
		Label("步骤记忆卡片").Children(func() {
		for _, item := range items {
			e := item
			evidenceCard(m, e)
		}
	})
}

// dedupePhotoHits 按照片 ID 去重，保留首次出现顺序。
//
// PhotoHit 里有 People 切片，类型不可比较，去重只能按 ID。
func dedupePhotoHits(hits []agent.PhotoHit) []agent.PhotoHit {
	if len(hits) == 0 {
		return nil
	}
	out := make([]agent.PhotoHit, 0, len(hits))
	seen := make(map[int64]bool, len(hits))
	for _, hit := range hits {
		if seen[hit.ID] {
			continue
		}
		seen[hit.ID] = true
		out = append(out, hit)
	}
	return out
}

// evidenceCard 画一张照片命中的缩略图卡片。
func evidenceCard(m *Model, e agent.PhotoHit) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Padding(s.Pad(7, 9, 7, 9)), s.Radius(9),
		s.Background(s.Palette.SurfaceHover), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Align(s.Center)).Children(func() {
		ui.Dynamic(func() {
			// 缩略图异步解码完成后版本递增，这里让证据卡片换成真实照片。
			m.thumbs.Version.Get()
			ui.Image(m.thumbs.Photo(e.OriginPath, e.ID)).Fit(ui.Cover).
				Label("证据缩略图").Key("evidence-thumb-"+strconv.FormatInt(e.ID, 10)).
				Style(s.Width(56), s.Height(56), s.Radius(7), s.NoShrink(true))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			ui.Icon(evidenceIcons["photo"]).Label("记忆图标").
				Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string {
				if strings.TrimSpace(e.Caption) != "" {
					return e.Caption
				}
				return "照片 " + strconv.FormatInt(e.ID, 10)
			}).Style(s.FontSize(13), s.LineHeight(1.4), s.Grow(1), s.MinWidth(0), s.MaxLines(2)).
				Label("证据描述").TooltipTruncated()
		})
	})
}

// toolIcon 按工具卡给的图标类别选图标；失败与中断不用工具图标，避免把错误状态藏起来。
func toolIcon(card ToolCard) (*ui.SVG, string) {
	switch card.Status {
	case "error":
		return stepIcons["error"], "步骤失败图标"
	case "interrupted":
		return stepIcons["stop"], "步骤中断图标"
	}
	switch card.Icon {
	case "search":
		return stepIcons["search"], "检索图标"
	case "write":
		return stepIcons["write"], "写文件图标"
	case "file":
		return stepIcons["file"], "文件图标"
	case "task":
		return stepIcons["task"], "任务图标"
	}
	return stepIcons["check"], "步骤完成图标"
}

// reasoningPanel 渲染思考段：默认收起的「思考过程」块，展开后可见思考文本。
//
// 标题字数与展开内容都跟随 Text 信号流式增长：条件用 Get，内容交给 markdown.Stream，
// 与正文一样只在原行里更新，不重建段。
func reasoningPanel(m *Model, msg Message, p Part) {
	if p.Text == nil {
		return
	}
	ui.Show(func() bool { return strings.TrimSpace(p.Text.Get()) != "" }, func() {
		open := ui.NewSignal(false)
		co := ui.CollapsibleBase(open)
		co.Trigger.Label("思考过程").Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center), s.Padding(s.Pad(2, 0)),
			s.Radius(7), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() {
			ui.Text(func() string {
				return "思考过程 · " + strconv.Itoa(utf8.RuneCountInString(p.Text.Get())) + " 字"
			}).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)).Label("思考过程标题")
			ui.Icon(func() *ui.SVG {
				if open.Get() {
					return chevronDownIcon
				}
				return chevronRightIcon
			}).Label("展开图标").Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		})
		co.Panel(func(panel ui.Element) {
			panel.Style(s.Padding(s.Pad(4, 0, 2, 0)), s.Margin(s.Pad(4, 0, 0, 0)))
			markdown.Stream(func() string { return p.Text.Get() }, func() bool {
				return msg.Done.Get() || msg.partSealed(p)
			}, &m.md).Style(s.FontSize(15))
		})
	})
}

// errMsgLine 渲染一段错误/中断提示。
func errMsgLine(msg Message, p Part) {
	if p.ErrMsg == nil {
		return
	}
	color := s.Palette.Danger
	switch p.ErrMsg.Peek().ErrCode {
	case "user_stop", "incomplete":
		color = s.Palette.TextMuted
	}
	ui.Text(func() string { return p.ErrMsg.Peek().ErrMsg }).
		Style(s.FontSize(13), s.TextColor(color)).Label("提示")
}

// artifactPanel 渲染生成物段：卡片只展示元数据，不提供导出或打开按钮。
func artifactPanel(m *Model, msg Message, p Part) {
	if p.Artifacts == nil {
		return
	}
	ui.Show(func() bool { return len(p.Artifacts.Peek()) > 0 }, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Margin(s.Pad(4, 0, 0))).Children(func() {
			ui.Text("生成物").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.For(p.Artifacts, func(a Artifact) string { return artifactCardKey(a) }, func(a Artifact) {
				artifactCard(m, msg, a)
			})
		})
	})
}

// artifactCardKey 给生成物卡片一个稳定 key：同名不同版本是两张卡片。
func artifactCardKey(a Artifact) string {
	return a.FileName + "@" + strconv.FormatInt(a.Version, 10)
}

// artifactCard 画一张生成物卡片。
func artifactCard(m *Model, msg Message, a Artifact) {
	zoom := ui.NewSignal(false)
	key := thumbs.ArtifactKey(msg.ThreadID, a.FileName, a.Version)
	ui.Row().Label("生成物卡片："+a.FileName).Style(s.Width(s.Fill), s.Gap(10), s.Padding(8), s.Radius(10),
		s.Background(s.Palette.Surface), s.Align(s.Center)).Children(func() {
		ui.Dynamic(func() {
			m.thumbs.ArtifactVersion.Get()
			bitmap := m.thumbs.Artifact(key)
			if a.Missing {
				ui.Text("文件已丢失").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(96))
				return
			}
			if bitmap == nil {
				// 文本等非图片生成物没有缩略图：直接显示文件图标，避免“预览加载中”永久停留。
				ui.Row().Label("生成物文件图标："+a.FileName).Style(
					s.Width(96), s.Height(64), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Icon(stepIcons["file"]).Style(s.Width(28), s.Height(28), s.TextColor(s.Palette.TextMuted))
				})
				return
			}
			ui.Image(bitmap).Fit(ui.Cover).Label("生成物缩略图").Style(
				s.Width(func() s.Length {
					if zoom.Get() {
						return 480
					}
					return 96
				}),
				s.Height(func() s.Length {
					if zoom.Get() {
						return 320
					}
					return 64
				}),
				s.Radius(6), s.NoShrink(true), s.Cursor(s.CursorPointer),
			).OnClick(func() { zoom.Set(!zoom.Peek()) })
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(a.FileName).Style(s.FontSize(13), s.FontWeight(s.Medium))
			full := uikit.ShortPath(a.Path)
			ui.Text(uikit.Truncate(full, 40)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).
				Label("生成物路径：" + a.FileName).Tooltip(full)
		})
	})
}

// userFooter 在提问气泡下显示发送时间与复制按钮。
func userFooter(msg Message) {
	ui.Show(func() bool { return !msg.CreatedAt.IsZero() }, func() {
		copied := ui.NewSignal(false)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(msg.CreatedAt.Format("15:04")).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.ButtonBase().Label("复制提问").Style(s.Gap(4), s.Padding(0), s.BorderWidth(0),
				s.Background(s.Transparent), s.Radius(6), s.Cursor(s.CursorPointer)).OnClick(func() {
				c := ui.Current()
				c.WriteClipboard(msg.Prompt)
				copied.Set(true)
				c.After(2*time.Second, func() { copied.Set(false) })
			}).Children(func() {
				ui.Icon(replyIcons["copy"]).Label("复制提问图标").Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if copied.Get() {
						return "已复制"
					}
					return ""
				}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
		})
	})
}

// replyFooter 在一轮回答完成后显示复制、token、模型与时间；示例回答没有真实完成时隐藏。
func replyFooter(m *Model, msg Message) {
	ui.Show(func() bool {
		return msg.Complete.Get() && (!msg.FinishedAt.Get().IsZero() || usageTotal(msg.Usage.Get()) > 0)
	}, func() {
		copied := ui.NewSignal(false)
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center), s.Margin(s.Pad(4, 0, 0))).Children(func() {
			ui.ButtonBase().Label("复制回答").Style(s.Gap(4), s.Padding(0), s.BorderWidth(0),
				s.Background(s.Transparent), s.Radius(6), s.Cursor(s.CursorPointer)).OnClick(func() {
				c := ui.Current()
				c.WriteClipboard(messageText(msg))
				copied.Set(true)
				c.After(2*time.Second, func() { copied.Set(false) })
			}).Children(func() {
				ui.Icon(replyIcons["copy"]).Label("复制图标").Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if copied.Get() {
						return "已复制"
					}
					return "复制"
				}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			ui.Text(func() string { return "共消耗 " + formatTokenCount(usageTotal(msg.Usage.Get())) + " tokens" }).
				Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string {
				if model := usageModel(msg.Usage.Get()); model != "" {
					return model
				}
				if m.ModelLabel != nil {
					if model := m.ModelLabel.Get(); model != "" {
						return model
					}
				}
				return "未知模型"
			}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string {
				if t := msg.FinishedAt.Get(); !t.IsZero() {
					return t.Format("15:04")
				}
				return "--:--"
			}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
	})
}

// formatTokenCount 把 token 数写成带千分位的短文本。
func formatTokenCount(n int64) string {
	if n <= 0 {
		return "—"
	}
	digits := strconv.FormatInt(n, 10)
	if len(digits) <= 3 {
		return digits
	}
	var out strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(c)
	}
	return out.String()
}

// formatStepDuration 把工具卡耗时写成秒数。
func formatStepDuration(d time.Duration) string {
	if d < 10*time.Second {
		return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "s"
	}
	return formatElapsed(d)
}

func itoa(n int) string { return strconv.Itoa(n) }

// formatElapsed 把回复用时写成 WorkBuddy 那种简短的秒数。
func formatElapsed(d time.Duration) string {
	if d < time.Second {
		return "<1s"
	}
	secs := int(d.Seconds())
	if secs < 60 {
		return strconv.Itoa(secs) + "s"
	}
	return strconv.Itoa(secs/60) + "m" + strconv.Itoa(secs%60) + "s"
}

// finishAnswer 在回复完成时记下实际用时；停止生成的消息不写，避免出现“已完成”。
func finishAnswer(msg Message) {
	if msg.StartedAt.IsZero() || msg.Elapsed == nil || msg.Elapsed.Peek() > 0 {
		return
	}
	msg.Elapsed.Set(time.Since(msg.StartedAt))
}

// appendPartText 往助手消息的正文段追加内容；没有正文段就新开一段。
func appendPartText(msg Message, text string) {
	if text == "" || msg.Parts == nil {
		return
	}
	for _, p := range msg.Parts.Peek() {
		if p.Kind != PartText || p.Text == nil {
			continue
		}
		p.Text.Update(func(s string) string { return s + text })
		return
	}
	appendPart(msg.Parts, newTextPart("sample-text"))
	for _, p := range msg.Parts.Peek() {
		if p.Kind == PartText && p.Text != nil {
			p.Text.Set(text)
			return
		}
	}
}

// ---------- 输入区 ----------

func composer(m *Model, feed *chatFeed) {
	ui.Row().Label("聊天输入框").Style(s.Width(s.Fill), s.MaxWidth(720), s.Margin(16, s.AutoMargin, 40, s.AutoMargin), s.Gap(10), s.Align(s.Center),
		s.Padding(s.Pad(14, 16, 14, 18)), s.MinHeight(56), s.Radius(14), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.TextArea(m.Draft).Placeholder("问点什么……").Lines(1, 6).Label("问点什么").Key("draft").
			OnKey(func(e ui.KeyEvent) bool {
				// Enter 发送，Shift+Enter 换行。输入法组字时的按键先交给输入法，不会走到这里。
				if e.Key == ui.KeyEnter && e.Mods&ui.Shift == 0 {
					m.Send(feed)
					return true
				}
				return false
			}).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Padding(s.Pad(4, 0)), s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(17))
		ui.Show(m.Streaming, func() {
			ui.Button("■").Key("stop").Label("停止生成").Style(composerBtn, s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text),
				s.Hover(s.Background(s.Palette.SurfaceHover))).OnClick(func() { m.Stop() })
		}, func() {
			ui.PrimaryButton("↵").Key("send").Label("发送").Style(composerBtn).
				OnClick(func() { m.Send(feed) })
		})
	})
}

var (
	// composerBtn 只用于对话输入区；背景与交互色由 ui.PrimaryButton / 停止按钮自己提供，
	// 避免悬停时被基础按钮样式改成灰色。
	composerBtn = s.Of(s.Width(40), s.Height(40), s.NoShrink(true), s.Radius(10), s.Padding(s.Pad(0)), s.FontSize(18), s.FontWeight(s.Bold))
)

// Send 发送输入框里的文字。接入了服务时用真实检索；否则保留示例的模拟回答。
func (m *Model) Send(feed *chatFeed) {
	q := strings.TrimSpace(m.Draft.Peek())
	if q == "" || m.Streaming.Peek() {
		return
	}
	c := ui.Current()
	real := m.svc != nil
	a := answer{}
	if !real {
		a = answerFor(q)
	}
	m.Draft.Set("")
	if m.Current() == nil {
		nv := m.newDraftThread(q)
		// Set 一份新的切片，不在原切片上原地修改。
		m.Threads.Set(append([]Thread{nv}, m.Threads.Peek()...))
		m.Thread.Set(nv.ID)
	}
	thread := m.Current()
	// 接入 Runner 的新会话要等摘要/兜底标题定稿后由 adoptThread 一次性写入，
	// 中间不闪现原始问句；降级路径没有这一步，仍立刻用原句作标题。
	deferTitle := real && m.runner != nil && thread.ID == draftThreadID
	if thread.Title == "新对话" && !deferTitle {
		m.renameThread(thread.ID, q)
	}
	ask := newUserMessage(thread.ID, q)
	// 真实回复的内容由 AG-UI 事件流折叠进 Parts；示例回复在这里就摆好样例段落。
	reply := newAssistantMessage(thread.ID, real)
	if !real {
		reply.Parts.Set(sampleParts(a))
	}
	thread.Msgs.Update(func(ms []Message) []Message { return append(slices.Clone(ms), ask, reply) })
	m.Streaming.Set(true)
	if real {
		m.realAnswer(c, reply, q, feed, thread.ID)
	} else {
		m.answer(c, reply, a, feed)
	}
}

// Stop 结束正在生成的回答。
func (m *Model) Stop() {
	if m.searchCancel != nil {
		m.searchCancel()
		m.searchCancel = nil
	}
	for _, th := range m.Threads.Peek() {
		for _, msg := range th.Msgs.Peek() {
			if !msg.User && !msg.Done.Peek() {
				msg.Found.Set(true)
				msg.Done.Set(true)
			}
		}
	}
	m.Streaming.Set(false)
}

// answer 模拟 Agent 的回答：先检索，再逐字输出。真实实现里这些更新来自 Agent 的流式事件。
//
// 用窗口的定时器（Context.After）推进，而不是 goroutine 加 time.Sleep：回调在主线程运行，
// 可以直接写信号；窗口关闭后定时器随之取消；测试里可以用 Tester.Advance 推进时间。
func (m *Model) answer(c *ui.Context, msg Message, a answer, feed *chatFeed) {
	step := func(d time.Duration, fn func()) {
		c.After(d, func() {
			fn()
			feed.scrollToEnd() // 滚到底部，显示最新的内容
		})
	}
	runes := []rune(a.Text)
	var next func(i int)
	next = func(i int) {
		if msg.Done.Peek() {
			return
		}
		if i == len(runes) {
			msg.Done.Set(true)
			msg.Complete.Set(true)
			if msg.FinishedAt != nil {
				msg.FinishedAt.Set(time.Now())
			}
			finishAnswer(msg)
			m.Streaming.Set(false)
			return
		}
		r := runes[i]
		appendPartText(msg, string(r))
		step(24*time.Millisecond, func() { next(i + 1) })
	}
	step(900*time.Millisecond, func() { msg.Found.Set(true) })
	step(924*time.Millisecond, func() { next(0) })
}
