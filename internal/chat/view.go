package chat

import (
	"github.com/hellolyx1618/ark/internal/agent/agui"
	"slices"
	"strconv"
	"strings"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/uikit"
)

// ---------- 页面 ----------

// chatHeaderHeight 让对话标题栏与右侧生成物页签栏的分隔线对齐。
const chatHeaderHeight float32 = 56

// 对话正文与输入框共用中间栏：不再限制为 800 像素居中列，而是随中间栏伸缩，
// 两侧只留 chatColumnGutter。列表仍铺满主面板，滚动条落在主面板右缘。
const chatColumnGutter float32 = 48

// 空白新会话的欢迎区和输入框单独收窄居中，并比已有对话的输入框更高。
const (
	emptyChatColumnWidth       float32 = 800
	emptyChatComposerMinHeight float32 = 140
	chatComposerMinHeight      float32 = 124
	// 输入框拖拽调整高度的上下限；双击上边缘恢复按内容自动伸缩。
	minComposerHeight float32 = 112
	maxComposerHeight float32 = 320
)

// 一轮问答内部尽量紧凑，完整轮次之间留出明显更大的空白，便于扫读对话结构。
const (
	turnGap      float32 = 36
	turnInnerGap float32 = 8
)

// sessionTimeSlotWidth 是侧栏会话行右侧固定槽位宽度，时间右对齐和悬浮三个点共用。
const sessionTimeSlotWidth float32 = 60

// View 画对话页：标题栏、轮次流、可收起的右侧内容栏与输入框。
// 右侧栏与主内容并排、从页面顶部开始，左侧分割线延伸到页面顶端。
func View(m *Model) {
	feed := &chatFeed{scroll: ui.NewScrollState()}
	m.feed = feed
	if m.modelSwitcher != nil && m.modelPick != nil {
		if current := m.modelSwitcher.CurrentConnection(); current != nil {
			// 设置页或输入框切换成功后，选择器跟随真正生效的连接。
			ui.Watch(current.Get, func(id, prev string) {
				if m.modelPick.Peek() != id {
					m.modelPick.Set(id)
				}
			})
		}
	}
	mainPanel := func() {
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Width(s.Fill), s.Height(s.Fill), s.Position(s.Relative)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				// 右上角留给固定在整页右上角的侧栏开关，标题过长时截断并保留完整提示。
				ui.Row().Label("对话标题栏").Style(s.Width(s.Fill), s.Height(chatHeaderHeight), s.Padding(s.Pad(0, 48, 0, 20)), s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(s.Palette.Border), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(func() string {
						if c := m.Current(); c != nil {
							return c.Title.Get()
						}
						return "新对话"
					}).TooltipTruncated().Style(s.FontSize(20), s.FontWeight(s.Medium), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
				})
				ui.Show(func() bool {
					c := m.Current()
					return c != nil && len(c.Turns.Get()) > 0
				}, func() {
					// 消息区单独套一层相对定位盒子，让轮次刻度只在标题栏与输入框之间居中。
					ui.Box().Style(s.Position(s.Relative), s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Width(s.Fill)).Children(func() {
						ui.Dynamic(func() { chatView(m, feed) })
						turnRail(m, feed)
					})
					generatingStatus(m)
					composerSlot(m, feed, false)
				}, func() {
					ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
						s.Justify(s.Center), s.Padding(s.Pad(20, 0))).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.MaxWidth(emptyChatColumnWidth+2*chatColumnGutter),
							s.Margin(s.Pad(0, s.AutoMargin))).Children(func() {
							emptyChatWelcome()
							composerSlot(m, feed, true)
						})
					})
				})
			})
		})
	}
	ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Position(s.Relative)).Children(func() {
		// 用 Collapsed 收起/展开侧栏，而不是在 Show 分支里重建主面板：
		// 重建会新建对话列表并重新 FollowEnd 滚到底部，把正在查看的链接拽走。
		ui.Split(m.sidebarWidth, mainPanel, func() { sidebarPanel(m) }).
			Second().
			Collapsed(func() bool { return !m.sidebarVisible() }).
			Limits(ui.SplitLimits{
				FirstMin:  minChatPaneWidth,
				SecondMin: minSidebarWidth,
				SecondMax: maxSidebarWidth,
			}).
			Reset(defaultSidebarWidth).
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill))
		// 侧栏开关始终挂在整页右上角，中间栏伸缩或右侧栏展开时都不会跟着移动。
		ui.Box().Style(s.Position(s.Absolute), s.Top((chatHeaderHeight-28)/2), s.Right(10)).Children(func() {
			sidebarToggle(m)
		})
	})
}

// sidebarToggle 是固定在对话页右上角的右侧栏开关。
func sidebarToggle(m *Model) {
	ui.ButtonBase().Label(func() string {
		if m.sidebarVisible() {
			return "收起侧栏"
		}
		return "打开侧栏"
	}).Key("open-sidebar").
		Style(fileToggleStyle, s.Background(func() s.Color {
			if m.sidebarVisible() {
				return s.Palette.SurfaceHover
			}
			return s.Transparent
		})).OnClick(m.toggleSidebar).Children(func() {
		ui.Icon(icons.PanelRight()).Label("侧栏图标").
			Style(s.Width(18), s.Height(18), s.NoShrink(true), s.TextColor(s.Palette.Text))
	})
}

// SidebarNewChat 画侧栏顶部的「新对话」按钮；路由由模块自己交给 app。
func SidebarNewChat(m *Model) {
	ui.ButtonBase().Label("新对话").Key("new-chat").Style(sideBtn).OnClick(func() {
		m.startNewChat()
		m.navigate()
	}).Children(func() {
		ui.Icon(icons.Plus()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
		ui.Text("新对话")
	})
}

// SidebarThreads 画侧栏里的会话列表与折叠开关。
func SidebarThreads(m *Model) {
	now := sidebarClock()
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Text("最近").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Padding(s.Pad(8, 10, 4)))
		list := ui.List(m.visible, func(sess *Session) string { return sess.ID }, func(sess *Session, _ ui.ListRow) {
			ui.Row().Group().Key("session-row-"+sess.ID).Label(func() string { return "会话行：" + sess.Title.Get() }).
				Style(sessionItem, s.BorderColor(func() s.Color {
					if m.onChatPage() && m.ActiveID.Get() == sess.ID {
						return s.Palette.Accent
					}
					return s.Transparent
				})).OnClick(func() {
				m.OpenThread(sess.ID)
				m.navigate()
			}).Children(func() {
				ui.Show(func() bool { return sess.ID == draftSessionID || m.renamingID.Get() != sess.ID }, func() {
					ui.ButtonBase().Label(func() string { return sess.Title.Get() }).Key("session-"+sess.ID).
						Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Start), s.Background(s.Transparent), s.BorderWidth(0)).OnClick(func() {
						m.OpenThread(sess.ID)
						m.navigate()
					}).Children(func() {
						ui.Text(sess.Title).TooltipTruncated().Style(s.SingleLine(true), s.MinWidth(0), s.TextAlign(s.Start))
					})
				})
				ui.Show(func() bool { return sess.ID != draftSessionID && m.renamingID.Get() == sess.ID }, func() {
					input := ui.TextInput(m.renameDraft)
					input.Label("重命名会话").Key("rename-" + sess.ID)
					input.OnSubmit(func() { m.commitSessionRename(sess.ID) }).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEscape {
								m.cancelSessionRename()
								return true
							}
							return false
						}).
						Style(s.Grow(1), s.MinWidth(0), s.Padding(s.Pad(4, 6)), s.Radius(6), s.Background(s.Palette.Surface), s.FontSize(14)).
						AutoFocus()
					ui.Button("").Key("rename-save-"+sess.ID).Label("保存重命名").
						Style(s.Width(22), s.Height(22), s.NoShrink(true), s.Padding(0), s.Background(s.Transparent), s.TextColor(s.Palette.Success)).
						OnClick(func() { m.commitSessionRename(sess.ID) }).Children(func() {
						ui.Icon(icons.Check()).Style(s.Width(14), s.Height(14))
					})
					ui.Button("").Key("rename-cancel-"+sess.ID).Label("取消重命名").
						Style(s.Width(22), s.Height(22), s.NoShrink(true), s.Padding(0), s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted)).
						OnClick(func() { m.cancelSessionRename() }).Children(func() {
						ui.Icon(icons.X()).Style(s.Width(14), s.Height(14))
					})
				})
				menuOpen := ui.NewSignal(false)
				// 时间和三个点共用右侧固定槽位：平时时间贴右对齐，悬停或聚焦时由三个点覆盖。
				ui.Column().Style(s.Width(sessionTimeSlotWidth), s.Height(24), s.NoShrink(true), s.AlignSelf(s.Center),
					s.Justify(s.Center), s.Align(s.End), s.Position(s.Relative), s.Margin(s.Pad(0, 0, 0, 4))).Children(func() {
					ui.Show(func() bool {
						return m.renamingID.Get() != sess.ID && !sess.UpdatedAt.Get().IsZero()
					}, func() {
						ui.Text(func() string { return formatRelativeTime(sess.UpdatedAt.Get(), now.Get()) }).
							Label("会话时间").
							Tooltip(func() string { return formatMessageDateTime(sess.UpdatedAt.Get()) }).
							Style(sessionTimeStyle, s.When(menuOpen, s.Opacity(0)))
					})
					menu := ui.MenuBase(menuOpen)
					menu.Trigger.Label(func() string { return "会话操作：" + sess.Title.Get() }).Key("session-menu-"+sess.ID).
						Style(sessionMenuStyle, s.Position(s.Absolute), s.Right(0), s.Top(0), s.When(menuOpen, s.Opacity(1))).
						Children(func() {
							ui.Icon(icons.Ellipsis()).Style(s.Width(16), s.Height(16))
						})
					menu.Popup(func(panel ui.Element) {
						panel.Style(s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
							s.Radius(10), s.Padding(s.Pad(4)), s.Width(160), s.Gap(2))
						if sess.ID != draftSessionID {
							menu.Item().Label("重命名").OnClick(func() {
								m.beginSessionRename(sess.ID, sess.Title.Peek())
							}).Style(s.Padding(s.Pad(8, 10)), s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover))).
								Children(func() { ui.Text("重命名") })
							menu.Separator().Style(s.Height(1), s.Background(s.Palette.Border), s.Margin(s.Pad(4, 0)))
						}
						menu.Item().Label("删除").OnClick(func() { m.deleteSession(sess.ID) }).
							Style(s.Padding(s.Pad(8, 10)), s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover))).
							Children(func() { ui.Text("删除").Style(s.TextColor(s.Palette.Danger)) })
					})
				})
			})
		})
		list.Style(s.Width(s.Fill), s.MinHeight(0), s.Grow(func() float32 {
			if m.showAll.Get() {
				return 1
			}
			return 0
		})).Scrollbars(false)
		ui.Show(func() bool { return len(m.Sessions.Get()) > collapsedSessionLimit }, func() {
			ui.ButtonBase().Label("切换会话列表").Key("toggle-session-list").
				Style(s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Gap(6),
					s.Padding(s.Pad(7, 10)), s.Margin(s.Pad(4, 0, 2)), s.Radius(6),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text))).
				OnClick(func() { m.showAll.Set(!m.showAll.Peek()) }).Children(func() {
				ui.Text(func() string {
					if m.showAll.Get() {
						return "收起"
					}
					return "查看更多 (" + strconv.Itoa(len(m.Sessions.Get())-collapsedSessionLimit) + ")"
				}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				ui.Icon(func() *ui.SVG {
					if m.showAll.Get() {
						return icons.ChevronUp()
					}
					return icons.ChevronDown()
				}).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
			})
		})
	})
}

var (
	// 新对话用浅琥珀底和描边，与导航选中的灰底、会话选中的细橙条区分开。
	sideBtn = s.Of(
		s.Width(s.Fill), s.Justify(s.Start), s.Gap(8),
		s.Padding(s.Pad(8, 10)), s.Radius(8),
		s.Background(uikit.SoftBg), s.BorderWidth(1), s.BorderColor(uikit.WarnBorder),
		s.TextColor(s.Palette.Accent), s.FontWeight(s.Medium),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(uikit.SoftHover)),
		s.Pressed(s.Background(uikit.SoftPressed)),
	)
	sessionItem = s.Of(
		s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start),
		s.Padding(s.Pad(5, 10, 5, 8)), s.Radius(8), s.BorderWidth(0, 0, 0, 2),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(uikit.NavHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	// 三个点覆盖在时间槽位上，只在悬停或聚焦到会话行时出现，平时靠时间文字识别。
	sessionMenuStyle = s.Of(
		s.Width(24), s.Height(24), s.NoShrink(true), s.Padding(0),
		s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted), s.Opacity(0),
		s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)),
		s.Hover(s.Background(s.Transparent), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Transparent)),
	)
	sessionTimeStyle = s.Of(
		s.Width(s.Fill), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.TextAlign(s.End),
		s.Opacity(1), s.GroupHover(s.Opacity(0)), s.GroupFocusWithin(s.Opacity(0)),
	)
)

// emptyChatWelcome 画空的新会话欢迎语。
func emptyChatWelcome() {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
		ui.Text("Ark").Style(s.FontSize(26), s.FontWeight(s.Bold))
		ui.Text("你的私人助理").Style(s.TextColor(s.Palette.TextMuted))
	})
}

// chatFeed 指向当前轮次列表。
type chatFeed struct {
	list   *ui.ListElement[*Turn, string]
	scroll *ui.ScrollState
}

func (f *chatFeed) scrollToEnd() {
	if f == nil || f.list == nil || !f.list.Valid() {
		return
	}
	f.list.ScrollToEnd()
}

func (f *chatFeed) holdPlace() {
	if f == nil || f.list == nil || !f.list.Valid() {
		return
	}
	f.list.HoldPlace()
}

// chatView 画当前会话的轮次列表。
func chatView(m *Model, feed *chatFeed) {
	c := m.Current()
	if c == nil {
		if feed != nil {
			feed.list = nil
		}
		return
	}
	list := ui.List(c.Turns, func(t *Turn) string { return t.ID }, func(t *Turn, _ ui.ListRow) {
		ui.Column().Label("对话轮次").Style(s.Width(s.Fill), s.Align(s.Stretch), s.Gap(turnInnerGap),
			s.Margin(s.Pad(turnGap/2, 0))).Children(func() {
			turnView(m, c, t)
		})
	}).FollowEnd().FollowAnimation(ui.Smooth)
	// 列表铺满中间栏，每行和输入框共用同样的左右留白；
	// 滚动条因此贴住主面板右缘，而不是停在正文列边上。
	list.Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(s.Pad(10, chatColumnGutter)))
	// 对话列表单独用更窄的滚动条轨道，让 6 像素滑块尽量贴近中间栏右缘；
	// 内容自身的 32 像素留白不受影响。
	list.ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10}).
		ScrollbarInsets(s.Pad(10, 0, 10, 0))
	if feed != nil && feed.scroll != nil {
		list.TrackScroll(feed.scroll)
	}
	// 正文区可以获得焦点；发送后焦点会落到这里，键盘可以滚动阅读。
	list.Label("对话正文").Focusable()
	list.OnKey(func(k ui.KeyEvent) bool {
		if k.Mods != 0 {
			return false
		}
		page := list.Bounds().H * 0.85
		switch k.Key {
		case ui.KeyDown:
			return list.ScrollBy(48)
		case ui.KeyUp:
			return list.ScrollBy(-48)
		case ui.KeyPageDown:
			return list.ScrollBy(page)
		case ui.KeyPageUp:
			return list.ScrollBy(-page)
		case ui.KeyEnd:
			list.ScrollToEnd()
			return true
		}
		return false
	})
	if feed != nil {
		feed.list = list
	}
}

// turnView 画一轮：用户提问 + 助手过程/最终回答。
func turnView(m *Model, sess *Session, turn *Turn) {
	ui.Show(func() bool {
		return strings.TrimSpace(turn.Prompt) != "" || len(turn.Attachments.Get()) > 0
	}, func() {
		promptView(turn)
	})
	ui.Show(func() bool { return hasAssistantContent(turn) }, func() {
		assistantTurnView(m, sess, turn)
	})
}

func hasAssistantContent(turn *Turn) bool {
	err := turn.Error.Get()
	st := turn.Status.Get()
	return strings.TrimSpace(turn.Final.Get()) != "" ||
		strings.TrimSpace(err.Message) != "" ||
		strings.TrimSpace(err.Code) != "" ||
		st == TurnCancelled || st == TurnWaitingApproval || st == TurnRunning ||
		turn.Compaction.Get() ||
		len(turn.Steps.Get()) > 0 ||
		len(turn.FileIDs.Get()) > 0 ||
		len(turn.Usage.Get()) > 0
}

func promptView(turn *Turn) {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.End), s.Gap(4)).Children(func() {
		ui.Show(func() bool { return strings.TrimSpace(turn.Prompt) != "" }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				ui.Text(turn.Prompt).Style(s.FontSize(14), s.LineHeight(1.5), s.MaxWidth(s.Percent(78)), s.Padding(s.Pad(8, 12)),
					s.Radius(14, 14, 4, 14), s.Background(uikit.SoftBg), s.BorderWidth(1), s.BorderColor(uikit.WarnBorder),
					s.TextColor(s.Palette.Text)).Selectable()
			})
		})
		attachmentGallery(turn.Attachments)
		ui.Show(func() bool { return !turn.Started.IsZero() }, func() {
			copied := ui.NewSignal(false)
			ui.Row().Label("提问操作栏").Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text(formatMessageTime(turn.Started)).Label("提问时间").
					Tooltip(func() string { return formatMessageDateTime(turn.Started) }).
					Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
				copyButton(copied, "copy-prompt-"+turn.ID, "复制提问", "复制提问图标", turn.Prompt)
			})
		})
	})
}

// formatMessageTime 把轮次时间换算到本地时区，只显示时分。
// 库里的事件时间是 UTC，直接 Format 会比实际时间少 8 小时。
func formatMessageTime(t time.Time) string {
	if t.IsZero() {
		return "--:--"
	}
	return t.Local().Format("15:04")
}

// formatMessageDateTime 是时间文字的悬停提示，补上日期，避免认不出是哪天。
func formatMessageDateTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

// copyButton 是提问和回答共用的复制按钮：相同的点击热区、图标和成功反馈。
func copyButton(copied *ui.Signal[bool], key, label, iconLabel, text string) ui.Element {
	button := ui.ButtonBase().Key(key).Label(label).Tooltip(func() string {
		if copied.Get() {
			return "已复制"
		}
		return "复制"
	}).Style(messageActionStyle).OnClick(func() {
		c := ui.Current()
		c.WriteClipboard(text)
		copied.Set(true)
		c.After(2*time.Second, func() { copied.Set(false) })
	})
	button.Children(func() {
		ui.Icon(func() *ui.SVG {
			if copied.Get() {
				return icons.CopyCheck()
			}
			return icons.Copy()
		}).Label(iconLabel).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(func() s.Color {
			if copied.Get() {
				return s.Palette.Success
			}
			return s.Palette.TextMuted
		}))
	})
	return button
}

func assistantTurnView(m *Model, sess *Session, turn *Turn) {
	column := ui.Column().Style(s.Gap(6)).Label("回答正文").Focusable()
	m.turnBodies[turn] = column
	ui.OnCleanup(func() { delete(m.turnBodies, turn) })
	column.OnFocus(func(on bool) {
		if on {
			m.focusedTurn = turn
		}
	})
	if m.pendingRestoreFocus == turn {
		m.pendingRestoreFocus = nil
		column.AutoFocus(ui.FocusOptions{NoRing: true, PreventScroll: true})
	}
	if m.pendingFocusBody == turn {
		// 发送后焦点落到这一轮的回答正文区，而不是整段对话列表。
		m.pendingFocusBody = nil
		column.AutoFocus(ui.FocusOptions{NoRing: true, PreventScroll: true})
	}
	width := column.Size()
	column.Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			// Ark 用中性徽标承托琥珀色字母：保留品牌色，又不和用户气泡的整块橙色抢层级。
			ui.Column().Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center),
				s.Radius(7), s.Background(s.Palette.SurfaceHover),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Label("Ark 头像").Children(func() {
				ui.Text("A").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Accent))
			})
			ui.Text("Ark").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)).Label("回复作者 Ark")
		})
		ui.Show(func() bool { return len(turn.Steps.Get()) > 0 }, func() {
			processView(m, sess, turn)
		})
		bodyDivider(turn)
		finalView(m, turn)
		errorView(m, sess, turn)
		statusNotice(turn)
		// 照片区在正文之后展示，随后是交付文件分割线和文件区。
		turnPhotoResultsDivider(turn)
		turnPhotoResultsView(m, turn, width)
		turnFilesView(m, sess, turn)
		replyFooter(m, turn)
	})
}

// bodyDivider 在处理过程与正文之间画一条分割线。运行中即使正文还没有
// 开始输出，分割线也已经把处理过程和下面的处理状态分开。
// 本轮发生压缩时，这条线顺带标注「正在压缩 / 上下文已压缩」，不额外画第二条线；
// 压缩摘要正文不展示。
func bodyDivider(turn *Turn) {
	ui.Show(func() bool {
		st := turn.Status.Get()
		// 用户停止的轮次正文处显示「用户已停止」，无论有没有处理过程都用分割线
		// 把它与标题/处理过程区分开。
		if st == TurnCancelled {
			return true
		}
		if len(turn.Steps.Get()) == 0 {
			return false
		}
		return st == TurnRunning || strings.TrimSpace(turn.Final.Get()) != ""
	}, func() {
		ui.Show(func() bool { return !turn.Compaction.Get() }, func() {
			ui.Box().Label("正文分割线").Style(s.Width(s.Fill), s.Height(1),
				s.Background(s.Palette.Border))
		})
		ui.Show(func() bool { return turn.Compaction.Get() }, func() {
			ui.Row().Label("压缩分割线").Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Grow(1), s.Height(1), s.Background(s.Palette.Border))
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Show(func() bool { return turn.Status.Get() == TurnRunning }, func() {
						ui.Spinner().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.Accent)).
							Label("压缩进行中")
					})
					ui.Text(func() string {
						if turn.Status.Get() == TurnRunning {
							return "正在压缩"
						}
						return "上下文已压缩"
					}).Style(s.FontSize(11), s.TextColor(func() s.Color {
						if turn.Status.Get() == TurnRunning {
							return s.Palette.Accent
						}
						return s.Palette.TextMuted
					}), s.NoShrink(true)).Label("压缩提示")
				})
				ui.Box().Style(s.Grow(1), s.Height(1), s.Background(s.Palette.Border))
			})
		})
	})
}

// generatingStatus 把当前会话运行中轮次的处理状态行固定在消息区与输入框
// 之间；它不随消息列表滚动，长流式输出时也始终贴在输入框上方，不会被覆盖。
func generatingStatus(m *Model) {
	ui.DynamicOn(func() *Session { return m.Current() }, func(sess *Session) {
		if sess == nil {
			return
		}
		ui.For(sess.Turns, func(t *Turn) string { return t.ID }, func(t *Turn) {
			generatingNotice(t)
		})
	})
}

// generatingNotice 在助手仍在运行、正文还没出现时显示状态行：
// 「正在处理中，已用时 X …」。用时每秒刷新；正文开始后这一行自动消失。
func generatingNotice(turn *Turn) {
	ui.Show(func() bool {
		return turn.Status.Get() == TurnRunning && strings.TrimSpace(turn.Final.Get()) == ""
	}, func() {
		now := processClock(turn, nil)
		ui.Row().Label("处理状态").Style(s.Gap(6), s.Align(s.Center),
			s.Padding(s.Pad(2, chatColumnGutter+4))).Children(func() {
			ui.Spinner().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.Accent)).
				Label("正在处理")
			ui.Text(func() string {
				return "正在处理中，已用时 " + formatElapsed(turnElapsed(turn, now.Get())) + " …"
			}).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.Accent))
		})
	})
}

// processView 把一轮的思考、工具和过程说明收进同一个折叠容器。
//
// 生成中默认展开，已完成的步骤始终可见；一轮结束后，除非用户主动切换过，
// 否则收起为一行摘要，把注意力让给最终回答。
func processView(m *Model, sess *Session, turn *Turn) {
	const (
		processDefault = iota
		processOpen
		processClosed
	)
	choice := ui.NewSignal(processDefault)
	var summary ui.Element
	// 计时每秒都会改摘要文字，而改字会丢掉正在拖选的选区；有选区时
	// 先停住摘要刷新，复制完选区被点开后计时再跟上。
	now := processClock(turn, func() bool {
		return summary.FocusWithin() && len(summary.SelectedTexts()) > 0
	})
	isOpen := func() bool {
		if turn.Status.Get() == TurnWaitingApproval {
			return true
		}
		switch choice.Get() {
		case processOpen:
			return true
		case processClosed:
			return false
		}
		return !terminalStatus(turn.Status.Get())
	}
	// 过程里的文字都要能选中复制；每个可折叠入口自己也是一个选区，
	// 这样点击可以继续切换展开，拖选不会把它误当成点击。
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Selectable().Children(func() {
		toggle := func() {
			if isOpen() {
				choice.Set(processClosed)
			} else {
				choice.Set(processOpen)
			}
		}
		summary = ui.ButtonBase().Label("处理过程").Key("process-"+turn.ID).
			Style(s.Width(s.Fill), s.Justify(s.Start), s.Gap(6),
				s.Padding(s.Pad(3, 4)), s.Radius(7), s.Background(s.Transparent), s.BorderWidth(0),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).
			OnClick(func() {
				if len(summary.SelectedTexts()) > 0 {
					return // 拖选文字后松手仍会触发点击；有选区时不切换。
				}
				toggle()
			}).Children(func() {
			ui.Show(func() bool { return turn.Status.Get() == TurnRunning }, func() {
				ui.Spinner().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.Accent)).
					Label("处理进行中")
			})
			ui.Icon(func() *ui.SVG {
				if isOpen() {
					return icons.ChevronDown()
				}
				return icons.ChevronRight()
			}).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string { return processSummary(turn, now.Get()) }).
				Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Label("处理过程摘要")
		})
		summary.Selectable()
		summary.OnKey(textToggleKey(toggle))
		ui.Show(isOpen, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(s.Pad(2, 0, 2, 12)),
				s.BorderWidth(0, 0, 0, 1), s.BorderColor(s.Palette.Border)).
				Children(func() {
					ui.For(turn.Steps, func(step *StepState) string { return step.ID }, func(step *StepState) {
						processStepView(m, sess, turn, step)
					})
				})
		})
	})
}

// textToggleKey 让文字可选中后仍能用键盘切换：按下文字时焦点落在文字上，
// 按钮自己的回车/空格激活不会作用到入口容器，由这里接回切换。
func textToggleKey(toggle func()) func(ui.KeyEvent) bool {
	return func(k ui.KeyEvent) bool {
		if k.Mods == 0 && (k.Key == ui.KeyEnter || k.Key == ui.KeySpace) {
			toggle()
			return true
		}
		return false
	}
}

func processStepView(m *Model, sess *Session, turn *Turn, step *StepState) {
	switch step.Kind {
	case StepThink:
		thinkStepView(m, turn, step)
	case StepTools:
		ui.Show(func() bool { return len(step.Activities.Get()) > 0 }, func() {
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.For(step.Activities, func(act *ActivityState) string { return act.ID }, func(act *ActivityState) {
					activityRow(m, turn, act)
				})
			})
		})
	case StepApproval:
		approvalStepView(m, sess, turn, step)
	case StepMessage:
		stepMessageView(m, step)
	}
}

func approvalStepView(m *Model, sess *Session, turn *Turn, step *StepState) {
	ui.Show(func() bool { return approvalStepHasVisibleCard(step) }, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.For(step.Activities, func(act *ActivityState) string { return act.ID }, func(act *ActivityState) {
				ui.Show(func() bool {
					return act.Decision == nil || act.Decision.Get() == ApprovalPending
				}, func() {
					approvalCard(m, sess, turn, act)
				})
			})
		})
	})
}

func approvalStepHasVisibleCard(step *StepState) bool {
	if step == nil {
		return false
	}
	for _, act := range step.Activities.Get() {
		if act != nil && (act.Decision == nil || act.Decision.Get() == ApprovalPending) {
			return true
		}
	}
	return false
}

func approvalCard(m *Model, sess *Session, turn *Turn, act *ActivityState) {
	// 三层信息：需要你确认 → 一行确认内容（可选 file diff）→ 操作按钮。
	ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(12), s.Radius(12),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Text("需要你确认").Style(s.FontSize(12), s.FontWeight(s.Semibold),
			s.TextColor(s.Palette.Accent)).Label("审批提示")
		ui.Dynamic(func() {
			if line := approvalConfirmLine(act); line != "" {
				lineStyle := []s.Attr{s.Grow(1), s.MinWidth(0), s.FontSize(13), s.LineHeight(1.5),
					s.BreakAll(true), s.TextColor(s.Palette.Text)}
				if act.Action == agui.ToolRunCommand {
					lineStyle = append(lineStyle, s.Font("monospace"))
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(line).Style(lineStyle...).Label("审批确认内容").Selectable()
					ui.Show(func() bool { return act.Decision.Get() == ApprovalRejected }, func() {
						ui.Text("已拒绝").Style(s.FontSize(11), s.FontWeight(s.Medium),
							s.TextColor(s.Palette.Danger), s.Background(s.Palette.Danger.Alpha(0.12)),
							s.Padding(s.Pad(1, 6)), s.Radius(999), s.NoShrink(true)).Label("审批拒绝状态")
					})
				})
				if reasonLine := commandApprovalReasonLine(act); reasonLine != "" {
					ui.Text(reasonLine).Style(s.FontSize(11), s.LineHeight(1.5), s.BreakAll(true),
						s.TextColor(s.Palette.TextMuted)).Label("审批原因").Selectable()
				}
			}
			ui.Show(func() bool { return act.FileDiff != nil && act.FileDiff.Get() != nil }, func() {
				ui.Dynamic(func() { fileDiffView(act, act.FileDiff.Get()) })
			})
			// 授权范围作为确认内容的浅色附注，不单独占一层；
			// 明确「本会话允许 / 始终允许」落盘多大范围，避免误以为整工具放行。
			ui.Show(func() bool { return len(act.ApprovalScopes) > 0 }, func() {
				ui.Text(func() string { return "授权范围：" + approvalScopeDescription(act.ApprovalConstraints) }).
					Style(s.FontSize(11), s.LineHeight(1.5), s.BreakAll(true),
						s.TextColor(s.Palette.TextMuted)).Label("授权范围说明").Selectable()
			})
		})
		ui.Show(func() bool {
			return act.Decision.Get() == ApprovalPending && turn.Status.Get() == TurnWaitingApproval
		}, func() {
			ui.Column().Style(s.Gap(10), s.Padding(s.Pad(10, 0, 0, 0)),
				s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.PrimaryButton("批准").Key("approval-approve-"+act.ID).Label("批准").
						Style(uikit.PrimaryButton, s.Padding(s.Pad(7, 14))).
						OnClick(func() { m.decideApprovalWithScope(sess, turn, act, true, approval.ScopeOnce) })
					ui.Show(func() bool { return activitySupportsApprovalScope(act, approval.ScopeSession) }, func() {
						ui.Button("本会话允许").Key("approval-session-"+act.ID).Label("本会话允许").
							Style(uikit.OutlineButton, s.Padding(s.Pad(7, 14))).
							OnClick(func() { m.decideApprovalWithScope(sess, turn, act, true, approval.ScopeSession) })
					})
					ui.Show(func() bool { return activitySupportsApprovalScope(act, approval.ScopeAlways) }, func() {
						ui.Button("始终允许").Key("approval-always-"+act.ID).Label("始终允许").
							Style(uikit.OutlineButton, s.Padding(s.Pad(7, 14))).
							OnClick(func() { m.decideApprovalWithScope(sess, turn, act, true, approval.ScopeAlways) })
					})
					ui.Button("拒绝").Key("approval-reject-"+act.ID).Label("拒绝").
						Style(uikit.OutlineButton, s.Padding(s.Pad(7, 14))).
						OnClick(func() { m.decideApprovalWithScope(sess, turn, act, false, approval.ScopeOnce) })
				})
			})
		})
	})
}

func stepMessageView(m *Model, step *StepState) {
	if step.Message == nil {
		return
	}
	ui.Show(func() bool { return strings.TrimSpace(step.Message.Get()) != "" }, func() {
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.Show(func() bool { return strings.TrimSpace(step.Title.Get()) != "" }, func() {
				ui.Text(step.Title).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)).Label("提示标题")
			})
			// 中间说明属于模型给用户看的答复，与处理过程内容同字号，
			// 用正文色与弱化的「思考」行区分开。
			markdown.View(step.Message, &m.md).Style(s.FontSize(13), s.LineHeight(1.55), s.TextColor(s.Palette.Text))
		})
	})
}

func thinkStepView(m *Model, turn *Turn, step *StepState) {
	ui.Show(func() bool { return len(step.Activities.Get()) > 0 }, func() {
		// 思考行默认折叠；用户点开后，正在流式输出的内容会随信号更新。
		open := ui.NewSignal(false)
		hovered := ui.NewSignal(false)
		co := ui.CollapsibleBase(open)
		title := func() string {
			text := strings.TrimSpace(step.Title.Get())
			if text == "" {
				return "思考"
			}
			return text
		}
		co.Trigger.Label(title).OnHover(hovered.Set).
			Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center), s.Padding(s.Pad(3, 0)),
				s.Radius(7), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() {
			ui.Dynamic(func() {
				switch {
				case open.Get():
					ui.Icon(icons.ChevronDown()).Label("收起思考图标").Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
				case hovered.Get():
					ui.Icon(icons.ChevronRight()).Label("展开思考图标").Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
				case hasRunningActivity(step):
					ui.Spinner().Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.Accent)).Label("思考进行中")
				default:
					ui.Icon(icons.Sparkles()).Label("思考图标").Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
				}
			})
			ui.Text(title).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		toggle := func() { open.Set(!open.Peek()) }
		co.Trigger.Selectable()
		co.Trigger.OnClick(func() {
			if len(co.Trigger.SelectedTexts()) > 0 {
				return // 拖选“思考”后松手仍会触发点击；有选区时不切换。
			}
			toggle()
		})
		co.Trigger.OnKey(textToggleKey(toggle))
		co.Panel(func(panel ui.Element) {
			panel.Style(s.Padding(s.Pad(2, 0, 2, 18)), s.Margin(s.Pad(2, 0, 0, 0)), s.Gap(7))
			ui.For(step.Activities, func(act *ActivityState) string { return act.ID }, func(act *ActivityState) {
				if act.Detail == nil {
					return
				}
				ui.Show(func() bool { return strings.TrimSpace(act.Detail.Get()) != "" }, func() {
					// 思考内容是模型的原始推演，按纯文本显示，不解析 Markdown；
					// 否则标题、加粗等格式会和最终回答抢层级，也让过程显得冗长。
					ui.Text(func() string { return act.Detail.Get() }).
						Style(s.FontSize(13), s.LineHeight(1.55), s.TextColor(s.Palette.TextMuted)).
						Label("思考内容").Selectable()
				})
			})
		})
	})
}

func hasRunningActivity(step *StepState) bool {
	for _, act := range step.Activities.Get() {
		if act != nil && act.Status.Get() == ActivityRunning {
			return true
		}
	}
	return false
}

func processClock(turn *Turn, paused func() bool) *ui.Signal[time.Time] {
	c := ui.Current()
	now := ui.NewSignal(c.Now())
	if terminalStatus(turn.Status.Peek()) || turn.Started.IsZero() {
		return now
	}
	var cancel func()
	var tick func()
	tick = func() {
		if paused == nil || !paused() {
			now.Set(c.Now())
		}
		if !terminalStatus(turn.Status.Peek()) {
			cancel = c.After(time.Second, tick)
		}
	}
	cancel = c.After(time.Second, tick)
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	return now
}

func processSummary(turn *Turn, now time.Time) string {
	thoughts, tools, notes, approvals := 0, 0, 0, 0
	for _, step := range turn.Steps.Get() {
		if step == nil {
			continue
		}
		switch step.Kind {
		case StepThink:
			thoughts += len(step.Activities.Get())
		case StepTools:
			tools += len(step.Activities.Get())
		case StepMessage:
			notes++
		case StepApproval:
			approvals += len(step.Activities.Get())
		}
	}
	parts := []string{"处理过程"}
	switch turn.Status.Get() {
	case TurnRunning:
		parts = append(parts, "进行中")
	case TurnWaitingApproval:
		parts = append(parts, "等待处理")
	}
	if thoughts > 0 {
		parts = append(parts, "思考 "+strconv.Itoa(thoughts)+" 次")
	}
	if tools > 0 {
		parts = append(parts, "工具 "+strconv.Itoa(tools)+" 步")
	}
	if approvals > 0 {
		parts = append(parts, "审批 "+strconv.Itoa(approvals)+" 项")
	}
	if thoughts == 0 && tools == 0 && approvals == 0 && notes > 0 {
		parts = append(parts, "说明 "+strconv.Itoa(notes)+" 段")
	}
	if turn.Started.IsZero() {
		return strings.Join(parts, " · ")
	}
	elapsed := turnElapsed(turn, now)
	if terminalStatus(turn.Status.Get()) {
		parts = append(parts, "用时 "+formatElapsed(elapsed))
	} else {
		parts = append(parts, "已用 "+formatElapsed(elapsed))
	}
	return strings.Join(parts, " · ")
}

// turnElapsed 返回这一轮已经用掉的时间；结束后停在 Ended。
func turnElapsed(turn *Turn, now time.Time) time.Duration {
	if turn.Started.IsZero() {
		return 0
	}
	end := now
	if terminalStatus(turn.Status.Get()) && !turn.Ended.IsZero() {
		end = turn.Ended
	}
	elapsed := end.Sub(turn.Started)
	if elapsed < 0 {
		elapsed = 0
	}
	return elapsed
}

func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Second {
		return "<1 秒"
	}
	seconds := int64(d / time.Second)
	if seconds < 60 {
		return strconv.FormatInt(seconds, 10) + " 秒"
	}
	minutes := seconds / 60
	rest := seconds % 60
	if minutes < 60 {
		sec := strconv.FormatInt(rest, 10)
		if rest < 10 {
			sec = "0" + sec
		}
		return strconv.FormatInt(minutes, 10) + " 分 " + sec + " 秒"
	}
	hours := minutes / 60
	minutes %= 60
	return strconv.FormatInt(hours, 10) + " 小时 " + strconv.FormatInt(minutes, 10) + " 分"
}

func activityRow(m *Model, turn *Turn, act *ActivityState) {
	open := ui.NewSignal(false)
	hovered := ui.NewSignal(false)
	co := ui.CollapsibleBase(open)

	row := func() toolRow {
		argsRaw, resultRaw := "", ""
		if act.Args != nil {
			argsRaw = act.Args.Get()
		}
		if act.Result != nil {
			resultRaw = act.Result.Get()
		}
		return presentToolRow(act.Action, argsRaw, resultRaw)
	}
	mainArg := func() string { return row().Arg }
	outcome := func() string {
		if act.FileDiff != nil {
			if diff := act.FileDiff.Get(); diff != nil {
				return fileDiffStatsText(diff)
			}
		}
		return row().Outcome
	}
	filePath := func() string { return row().File }
	fileName := func() string { return fileArgName(filePath()) }
	detail := func() []string {
		parts := make([]string, 0, 2)
		if arg := mainArg(); arg != "" && arg != fileName() {
			parts = append(parts, arg)
		}
		if name := fileName(); name != "" {
			parts = append(parts, name)
		}
		return parts
	}
	line := func() string {
		parts := detail()
		if rest := outcome(); rest != "" {
			parts = append(parts, rest)
		}
		return strings.Join(parts, " · ")
	}
	// rowText 输出用途描述、可点击文件名、量化结果；非文件工具保持单个文本元素。
	rowText := func(label string, withOutcome bool) {
		if withOutcome && filePath() == "" {
			ui.Text(line()).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted),
				s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Label(label).TooltipTruncated()
			return
		}
		parts := detail()
		if withOutcome {
			if rest := outcome(); rest != "" {
				parts = append(parts, rest)
			}
		}
		for i, part := range parts {
			if i > 0 {
				ui.Text("·").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			}
			path := filePath()
			switch {
			case part == fileName() && path != "":
				ui.Text(part).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.MinWidth(0),
					s.SingleLine(true), s.Cursor(s.CursorPointer), s.Hover(s.TextColor(s.Palette.Accent))).
					Label(label).TooltipTruncated().OnClick(func() { m.openFileFromActivity(path) })
			case withOutcome && i == len(parts)-1:
				ui.Text(part).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted),
					s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Label(label).TooltipTruncated()
			default:
				ui.Text(part).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.MinWidth(0), s.SingleLine(true)).
					Label(label).TooltipTruncated()
			}
		}
	}

	co.Trigger.OnHover(hovered.Set).
		Style(s.Width(s.Fill), s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center),
			s.Padding(s.Pad(3, 0)), s.Radius(7), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() {
		ui.Dynamic(func() {
			st := act.Status.Get()
			switch {
			case open.Get():
				ui.Icon(icons.ChevronDown()).Label("收起工具详情图标").Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
			case hovered.Get():
				ui.Icon(icons.ChevronRight()).Label("展开工具详情图标").Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
			case st == ActivityRunning && !terminalStatus(turn.Status.Get()):
				ui.Spinner().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.Accent)).Label("步骤进行中")
			case st == ActivityRunning || st == ActivityTimeout:
				ui.Icon(icons.Square()).Label("步骤中断图标").Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
			default:
				icon, label := activityIcon(st, act.Action)
				ui.Icon(icon).Label(label).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
			}
		})
		ui.Text(func() string {
			if act.Name != "" {
				return act.Name
			}
			return act.Action
		}).Style(s.FontSize(12), s.FontWeight(s.Medium), s.NoShrink(true)).Label("动作")
		ui.Show(func() bool { return act.Status.Get() == ActivityFailed }, func() {
			ui.Show(func() bool { return len(detail()) > 0 }, func() {
				ui.Text("·").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Dynamic(func() { rowText("主要参数", false) })
			})
			ui.Text("·").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(func() string {
				if activityApprovalRejected(turn, act) {
					return "已拒绝"
				}
				return "出错了"
			}).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.Danger),
				s.Background(s.Palette.Danger.Alpha(0.12)), s.Padding(s.Pad(1, 6)), s.Radius(999), s.NoShrink(true)).Label("出错状态")
		})
		ui.Show(func() bool { return act.Status.Get() != ActivityFailed && line() != "" }, func() {
			ui.Text("·").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Dynamic(func() { rowText("活动详情", true) })
		})
	})

	toggle := func() { open.Set(!open.Peek()) }
	co.Trigger.Selectable()
	co.Trigger.OnClick(func() {
		if len(co.Trigger.SelectedTexts()) > 0 {
			return // 拖选行内文字后松手仍会触发点击；有选区时不切换。
		}
		toggle()
	})
	co.Trigger.OnKey(textToggleKey(toggle))
	co.Panel(func(panel ui.Element) {
		panel.Style(s.Width(s.Fill), s.Padding(s.Pad(2, 0, 2, 20)), s.Margin(s.Pad(2, 0, 0, 0)))
		toolDetailPanel(turn, act)
	})
}

// activityApprovalRejected 报告工具活动对应的审批是否被用户拒绝。被拒后工具调用
// 也会收到一个 permission_denied 错误结果，但行内应显示“已拒绝”而不是“出错了”。
func activityApprovalRejected(turn *Turn, act *ActivityState) bool {
	return rejectedApprovalForActivity(turn, act) != nil
}

// rejectedApprovalForActivity 返回与工具活动对应的已拒绝审批活动；没有时返回 nil。
func rejectedApprovalForActivity(turn *Turn, act *ActivityState) *ActivityState {
	if turn == nil || act == nil {
		return nil
	}
	for _, step := range turn.Steps.Get() {
		if step == nil || step.Kind != StepApproval {
			continue
		}
		for _, approval := range step.Activities.Get() {
			if approval == nil || approval.Decision == nil || approval.Decision.Get() != ApprovalRejected {
				continue
			}
			if approval.ToolCallID != "" && toolKey(approval.ToolCallID) == act.ID {
				return approval
			}
		}
	}
	return nil
}

// toolDetailPanel 是工具调用展开后的面板。run_command 使用像终端一样的
// 命令卡；其它工具沿用输入 / 输出 JSON 的通用详情。
func toolDetailPanel(turn *Turn, act *ActivityState) {
	if act == nil {
		return
	}
	switch act.Action {
	case agui.ToolRunCommand:
		ui.Show(func() bool { return rejectedApprovalForActivity(turn, act) == nil }, func() {
			commandToolDetailPanel(turn, act)
		}, func() {
			genericToolDetailPanel(turn, act)
		})
	case agui.ToolListSkills:
		ui.Dynamic(func() {
			if skills, ok := parseSkillsXML([]byte(toolResultText(act))); ok {
				skillsDetailPanel(skills)
			} else {
				genericToolDetailPanel(turn, act)
			}
		})
	default:
		genericToolDetailPanel(turn, act)
	}
}

func toolResultText(act *ActivityState) string {
	if act == nil || act.Result == nil {
		return ""
	}
	return stripToolProvenance(strings.TrimSpace(act.Result.Get()))
}

// skillsDetailPanel 把 list_skills 的 XML 清单渲染成技能名与说明，
// 不让标签和转义后的换行占满详情面板。
func skillsDetailPanel(skills []skillListItem) {
	ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.SurfaceHover), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Radius(10)).Children(func() {
		ui.ScrollView().Label("工具调用详情").Style(s.Width(s.Fill), s.MaxHeight(320), s.Padding(s.Pad(8, 12))).
			Selectable().Children(func() {
			if len(skills) == 0 {
				ui.Text("没有可用技能").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).
					Label("技能列表").Selectable()
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				for _, skill := range skills {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						ui.Text(skill.Name).Style(s.FontSize(12), s.FontWeight(s.Medium)).
							Label("技能名称").Selectable()
						if skill.Description != "" {
							ui.Text(skill.Description).Style(s.FontSize(12), s.LineHeight(1.5),
								s.TextColor(s.Palette.TextMuted)).Label("技能说明").Selectable()
						}
					})
				}
			})
		})
	})
}

// genericToolDetailPanel 是通用工具详情：输入和输出都显示成缩进 JSON，
// 高度由滚动区域封顶，不会把整段长结果铺满对话。被拒绝的审批会折叠这里，
// 显示当时的审批说明而不是错误 JSON。
func genericToolDetailPanel(turn *Turn, act *ActivityState) {
	input := func() string {
		if act.Args == nil {
			return "{}"
		}
		return formatToolJSON(stripToolDisplayArg(act.Args.Get()))
	}
	output := func() string {
		raw := ""
		if act.Result != nil {
			raw = strings.TrimSpace(act.Result.Get())
		}
		if raw == "" {
			if act.Status.Get() == ActivityRunning && !terminalStatus(turn.Status.Get()) {
				return "等待结果…"
			}
			return "{}"
		}
		return formatToolJSON(stripToolProvenance(raw))
	}
	section := func(label string, text func() string, name string) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
			ui.Text(label).Style(s.FontSize(12), s.LineHeight(1.55), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(text).Style(s.Grow(1), s.MinWidth(0), s.Font("monospace"), s.FontSize(12),
				s.LineHeight(1.55), s.BreakAll(true)).Label(name)
		})
	}
	ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.SurfaceHover), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Radius(10)).Children(func() {
		ui.ScrollView().Label("工具调用详情").Style(s.Width(s.Fill), s.MaxHeight(320), s.Padding(s.Pad(8, 12))).
			Selectable().Children(func() {
			ui.Dynamic(func() {
				if approval := rejectedApprovalForActivity(turn, act); approval != nil {
					rejectedApprovalDetailView(approval)
					return
				}
				if result, ok := readFileDetailResult(act); ok {
					readFileDetailView(act, result)
					return
				}
				ui.Show(func() bool { return act.FileDiff != nil && act.FileDiff.Get() != nil }, func() {
					ui.Dynamic(func() {
						if diff := act.FileDiff.Get(); diff != nil {
							fileDiffView(act, diff)
						}
					})
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						section("输入", input, "工具输入")
						ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Border))
						section("输出", output, "工具输出")
					})
				})
			})
		})
	})
}

// rejectedApprovalDetailView 是在已拒绝工具行里展开后看到的内容：沿用审批
// 卡片里的说明和 diff，但不再单独显示一张审批卡片。
func rejectedApprovalDetailView(approval *ActivityState) {
	if approval == nil {
		return
	}
	ui.Dynamic(func() {
		detail := strings.TrimSpace(approval.Detail.Get())
		if detail == "" {
			return
		}
		if approval.Action == agui.ToolRunCommand {
			if info, ok := parseCommandApprovalDetail(detail); ok {
				commandApprovalDetailView(info, true)
				return
			}
		}
		ui.Text(detail).Style(s.FontSize(13), s.LineHeight(1.5)).
			Label("审批说明").Selectable()
	})
	ui.Show(func() bool { return approval.FileDiff != nil && approval.FileDiff.Get() != nil }, func() {
		ui.Dynamic(func() { fileDiffView(approval, approval.FileDiff.Get()) })
	})
}

func activityIcon(st ActivityStatus, action string) (*ui.SVG, string) {
	if st == ActivityTimeout {
		return icons.Square(), "步骤中断图标"
	}
	switch action {
	case agui.ToolQueryPhotosByContent:
		return icons.Images(), "照片检索图标"
	case agui.ToolQueryPhotosByTime:
		return icons.CalendarSearch(), "按时间查照片图标"
	case agui.ToolQueryPhotosByPeople:
		return icons.UserSearch(), "按人物找照片图标"
	case agui.ToolQueryPhotosByPlace:
		return icons.MapPinSearch(), "按地点找照片图标"
	case agui.ToolReadFile:
		return icons.FileText(), "读文件图标"
	case agui.ToolEditFile:
		return icons.SquarePen(), "编辑文件图标"
	case agui.ToolWriteFile:
		return icons.FilePen(), "写文件图标"
	case agui.ToolListDirectory:
		return icons.FolderTree(), "目录图标"
	case agui.ToolGlob:
		return icons.FolderSearch(), "文件检索图标"
	case agui.ToolGrep:
		return icons.SearchCode(), "内容检索图标"
	case agui.ToolGenerateImage:
		return icons.Image(), "生成图片图标"
	case agui.ToolCreateImportTask:
		return icons.FolderInput(), "创建导入任务图标"
	case agui.ToolGetImportTask:
		return icons.ListChecks(), "查询导入任务图标"
	case agui.ToolListImportTasks:
		return icons.ListTodo(), "导入任务列表图标"
	case agui.ToolCancelImportTask:
		return icons.CircleX(), "取消导入任务图标"
	case agui.ToolRetryImportTask:
		return icons.RotateCcw(), "重试导入任务图标"
	case agui.ToolRunCommand, "bash", "shell":
		return icons.Terminal(), "命令图标"
	default:
		return icons.Wrench(), "工具图标"
	}
}

// statusNotice 在回答末尾提示轮次状态：用户停止时按正文样式提示「用户已停止」，
// 等待人工处理沿用灰色小字。
func statusNotice(turn *Turn) {
	ui.Show(func() bool { return turn.Status.Get() == TurnCancelled }, func() {
		// 正文分割线后留出与下方文件区分割线一致的上间距，避免文字贴着分割线。
		ui.Text("用户已停止").Style(s.FontSize(14), s.TextColor(s.Palette.Text), s.Margin(s.Pad(6, 0, 0))).Label("用户停止提示")
	})
	ui.Show(func() bool { return turn.Status.Get() == TurnWaitingApproval }, func() {
		ui.Text("等待人工处理").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Label("轮次状态提示")
	})
}

func errorView(m *Model, sess *Session, turn *Turn) {
	ui.Show(func() bool { return isBudgetStopCode(turn.Error.Get().Code) }, func() {
		stoppedTurnCard(m, sess, turn)
	})
	ui.Show(func() bool {
		err := turn.Error.Get()
		if isBudgetStopCode(err.Code) {
			return false
		}
		return strings.TrimSpace(err.Message) != "" || strings.TrimSpace(err.Code) != ""
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(s.Pad(10, 12)), s.Radius(10),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Danger)).Children(func() {
			ui.Show(func() bool { return strings.TrimSpace(turn.Error.Get().Message) != "" }, func() {
				ui.Text(func() string { return turn.Error.Get().Message }).Style(s.FontSize(14), s.TextColor(s.Palette.Danger)).Label("错误信息").Selectable()
			})
			ui.Show(func() bool { return strings.TrimSpace(turn.Error.Get().Code) != "" }, func() {
				ui.Text(func() string { return "错误码：" + turn.Error.Get().Code }).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Label("错误码").Selectable()
			})
		})
	})
}

func finalView(m *Model, turn *Turn) {
	ui.Show(func() bool { return strings.TrimSpace(turn.Final.Get()) != "" }, func() {
		markdown.Stream(func() string {
			text := turn.Final.Get()
			if turn.Status.Get() == TurnRunning || m.activeFiles == nil {
				return text
			}
			return linkGeneratedFilePaths(text, m.activeFiles.Get(), m.paths.WorkspaceDir)
		}, func() bool { return turn.Status.Get() != TurnRunning }, &m.md).Style(s.FontSize(14))
	})
}

// turnFiles 返回这一轮引用的生成物文件，从当前会话的 agent_session_files 索引解析。
func turnFiles(s *Session, turn *Turn) []*GeneratedFile {
	if s == nil || turn == nil || turn.FileIDs == nil {
		return nil
	}
	ids := turn.FileIDs.Get()
	if len(ids) == 0 {
		return nil
	}
	files := s.Files.Get()
	byID := make(map[string]*GeneratedFile, len(files))
	for _, f := range files {
		if f != nil {
			byID[f.ID] = f
		}
	}
	out := make([]*GeneratedFile, 0, len(ids))
	for _, id := range ids {
		if f := byID[id]; f != nil {
			out = append(out, f)
		}
	}
	return out
}

var fileCardStyle = s.Of(
	s.Width(s.Fill), s.MinWidth(0), s.Gap(12), s.Padding(s.Pad(10, 12)), s.Radius(12),
	s.Background(s.Palette.Accent.Alpha(0.08)), s.Align(s.Center),
	s.BorderWidth(1), s.BorderColor(s.Palette.Accent.Alpha(0.22)),
	s.Cursor(s.CursorPointer), s.TextColor(s.Palette.Text),
	s.Hover(s.Background(s.Palette.Accent.Alpha(0.13)), s.BorderColor(s.Palette.Accent.Alpha(0.36))),
	s.Pressed(s.Background(s.Palette.Accent.Alpha(0.18))),
)

func turnFilesView(m *Model, sess *Session, turn *Turn) {
	ui.Show(func() bool {
		// 正文输出、这一轮结束之后再展示交付文件，避免边生成边跳动。
		return terminalStatus(turn.Status.Get()) && len(turnFiles(sess, turn)) > 0
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Margin(s.Pad(8, 0, 0))).Children(func() {
			ui.Box().Label("交付文件分割线").Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Border))
			ui.For(func() []*GeneratedFile { return turnFiles(sess, turn) }, func(f *GeneratedFile) string { return f.ID }, func(f *GeneratedFile) {
				fileCard(m, f)
			})
		})
	})
}

func fileCard(m *Model, f *GeneratedFile) {
	ui.ButtonBase().Group().Label(func() string { return "交付文件卡片：" + f.Name }).Key("file-card-" + f.ID).
		Style(fileCardStyle).OnClick(func() {
		m.selectGeneratedFile(f)
	}).Children(func() {
		ui.Box().Style(s.Width(36), s.Height(36), s.Radius(10), s.NoShrink(true),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Accent.Alpha(0.16)),
			s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Icon(func() *ui.SVG { return fileCardIcon(f.Kind.Get()) }).Label("交付文件类型图标").
				Style(s.Width(18), s.Height(18), s.NoShrink(true), s.TextColor(s.Palette.Accent))
		})
		ui.Text(f.Name).TooltipTruncated().
			Style(s.FontSize(14), s.FontWeight(s.Medium), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Label("交付文件名称")
		ui.Show(func() bool { return strings.TrimSpace(f.Path) != "" }, func() {
			filePathCopyButton(f.Path, "copy-card-path-"+f.ID, "交付文件路径图标")
		})
		ui.Icon(icons.ChevronRight()).Label("打开交付文件图标").
			Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
	})
}

// fileCardIcon 按文件类型给交付文件卡片选图标；未知类型按普通文档展示。
func fileCardIcon(kind FileKind) *ui.SVG {
	switch kind {
	case FileImage:
		return icons.FileImage()
	case FileCode:
		return icons.FileCode()
	case FileDiff:
		return icons.FileDiff()
	case FileLink:
		return icons.Link()
	default:
		return icons.FileText()
	}
}

// turnReplyTime 是回答的完成时刻；旧数据没有 Ended 时退回开始时刻。
func turnReplyTime(turn *Turn) time.Time {
	if !turn.Ended.IsZero() {
		return turn.Ended
	}
	return turn.Started
}

func replyFooter(m *Model, turn *Turn) {
	ui.Show(func() bool {
		st := turn.Status.Get()
		// 失败轮次也可能已经消耗了 token，操作栏与正常完成的一轮保持一致；
		// 用户停止的轮次即使没有正文与用量也保留操作栏（复制、点赞、时间）。
		return terminalStatus(st) &&
			(strings.TrimSpace(turn.Final.Get()) != "" || len(turn.Usage.Get()) > 0 || st == TurnCancelled)
	}, func() {
		copied := ui.NewSignal(false)
		liked := func() bool { return turn.Feedback.Get() == ReplyFeedbackUp }
		disliked := func() bool { return turn.Feedback.Get() == ReplyFeedbackDown }
		ui.Row().Label("回答操作栏").Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center), s.Margin(s.Pad(4, 0, 0))).Children(func() {
			copyButton(copied, "copy-reply-"+turn.ID, "复制回答", "复制图标", turnText(turn))

			ui.ButtonBase().Key("like-reply-" + turn.ID).Label("回答有帮助").Role(ui.RoleToggleButton).Checked(liked).
				Tooltip(func() string {
					if liked() {
						return "取消点赞"
					}
					return "有帮助"
				}).Style(messageActionStyle).OnClick(func() {
				if liked() {
					turn.Feedback.Set(ReplyFeedbackNone)
				} else {
					turn.Feedback.Set(ReplyFeedbackUp)
				}
			}).Children(func() {
				ui.Icon(icons.ThumbsUp()).Label("点赞图标").Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(func() s.Color {
					if liked() {
						return s.Palette.Accent
					}
					return s.Palette.TextMuted
				}))
			})

			ui.ButtonBase().Key("dislike-reply-" + turn.ID).Label("回答没有帮助").Role(ui.RoleToggleButton).Checked(disliked).
				Tooltip(func() string {
					if disliked() {
						return "取消点踩"
					}
					return "没有帮助"
				}).Style(messageActionStyle).OnClick(func() {
				if disliked() {
					turn.Feedback.Set(ReplyFeedbackNone)
				} else {
					turn.Feedback.Set(ReplyFeedbackDown)
				}
			}).Children(func() {
				ui.Icon(icons.ThumbsDown()).Label("点踩图标").Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(func() s.Color {
					if disliked() {
						return s.Palette.Accent
					}
					return s.Palette.TextMuted
				}))
			})

			ui.Show(func() bool { return usageTotal(turn.Usage.Get()) > 0 }, func() {
				usageTriggerView(m, turn)
			})
			ui.Text(func() string { return formatMessageTime(turnReplyTime(turn)) }).
				Label("回答时间").
				Tooltip(func() string { return formatMessageDateTime(turnReplyTime(turn)) }).
				Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.Margin(s.Pad(0, 0, 0, 12)))
		})
	})
}

// usageTriggerView 是回答操作栏里的「用量」入口。悬停或点击后弹出本轮
// 用量明细卡片；卡片按当前 turn.Usage 现算，不另存一份统计值。
func usageTriggerView(m *Model, turn *Turn) {
	open := ui.NewSignal(false)
	trigger := ui.ButtonBase().Key("usage-reply-" + turn.ID).Label("本轮用量明细").
		Style(s.Of(
			s.Height(30), s.Padding(s.Pad(0, 6)), s.Radius(8), s.NoShrink(true),
			s.Background(s.Transparent), s.BorderWidth(0), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Pressed(s.Background(s.Palette.SurfacePressed)),
			s.Gap(5), s.Align(s.Center), s.Margin(s.Pad(0, 0, 0, 8)),
		)).
		OnClick(func() { open.Set(!open.Peek()) })
	trigger.Children(func() {
		ui.Icon(icons.Database()).Label("用量图标").Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		ui.Text(func() string {
			return "用量 " + formatTokenCount(usageTotal(turn.Usage.Get())) + " tok"
		}).Label("回答用量").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
	})
	ui.PreviewCard(trigger, func(panel ui.Element) {
		usageDetailCard(panel, m, turn)
	}, ui.PreviewCardOptions{
		Open:      open,
		Placement: ui.Placement{Side: ui.SideTop},
	})
}

// usageDetailCard 是「本轮用量」悬浮卡片：总数、提供方/模型以及缓存的
// 分项。没有上报的字段显示 —，不把「不知道」写成 0。
func usageDetailCard(panel ui.Element, m *Model, turn *Turn) {
	usage := turn.Usage.Peek()
	b := usageBreakdownOf(usage)
	panel.Style(s.Width(320), s.Padding(s.Pad(14, 16)), s.Gap(9))

	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Icon(icons.Database()).Label("本轮用量图标").Style(s.Width(18), s.Height(18), s.NoShrink(true), s.TextColor(s.Palette.Text))
		ui.Text("本轮用量").Style(s.FontSize(15), s.FontWeight(s.Medium)).Label("本轮用量标题")
		ui.Spacer().Style(s.Grow(1))
		ui.Text(formatTokenCountExact(b.Total)+" tok").Style(s.FontSize(15), s.FontWeight(s.Medium)).Label("本轮用量总数")
	})
	ui.Divider()

	if model := usageProviderModel(m, usage); model != "" {
		usageDetailRow("提供方 / 模型", s.Palette.TextMuted, model)
	}
	usageDetailRow("缓存命中", s.Palette.Success, usageHitRateText(b))
	usageDetailRow("未缓存输入", s.Palette.Warning, usageTokenText(b.uncachedInput(), b.HasInput))
	usageDetailRow("缓存读取", s.Palette.Accent, usageTokenText(b.CachedInput, b.HasCachedInput))
	usageDetailRow("缓存写入", s.Palette.Accent, usageTokenText(b.CacheWriteInput, b.HasCacheWriteInput))
	usageDetailRow("输出", s.Palette.Success, usageTokenText(b.Output, b.HasOutput))
}

// usageDetailRow 是一行「色块 + 左标签 + 右数值」的用量明细。
func usageDetailRow(label string, color s.Color, value string) {
	detailSwatchRow(label, color, value, "用量明细-", "用量数值-")
}

// detailSwatchRow 是用量与上下文悬浮卡片共用的明细行：10×10 圆角色块配合
// 左侧标签和右侧数值，色块让不同分项一眼可辨。
func detailSwatchRow(label string, color s.Color, value, labelPrefix, valuePrefix string) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(10), s.Height(10), s.Radius(3), s.NoShrink(true), s.Background(color))
		ui.Text(label).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).Label(labelPrefix + label)
		// 数值单行右对齐；放不下时末尾省略，悬浮显示完整内容。
		ui.Text(value).TooltipTruncated().Style(s.FontSize(13), s.TextColor(s.Palette.Text),
			s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextAlign(s.End)).Label(valuePrefix + label)
	})
}

func usageTokenText(n int64, present bool) string {
	if !present {
		return "—"
	}
	return formatTokenCountExact(n) + " tok"
}

func usageHitRateText(b usageBreakdown) string {
	rate, ok := b.cacheHitRate()
	if !ok {
		return "—"
	}
	return strconv.FormatFloat(rate, 'f', 1, 64) + "%"
}

// usageProviderModel 优先用 usage 自带的标签；真实链路的历史事件没有持久化
// 这两个字段，退回当前设置页的提供方和模型。不同模型混在一轮时按出现顺序
// 列出。
func usageProviderModel(m *Model, usage []aguiev.TokenUsage) string {
	var providers, models []string
	for _, u := range usage {
		if u.Provider != "" && !slices.Contains(providers, u.Provider) {
			providers = append(providers, u.Provider)
		}
		if u.Model != "" && !slices.Contains(models, u.Model) {
			models = append(models, u.Model)
		}
	}
	if m != nil && m.modelSwitcher != nil {
		if len(providers) == 0 {
			if sig := m.modelSwitcher.ActiveProviderLabel(); sig != nil {
				if v := strings.TrimSpace(sig.Peek()); v != "" {
					providers = []string{v}
				}
			}
		}
		if len(models) == 0 {
			if sig := m.modelSwitcher.ActiveModelLabel(); sig != nil {
				if v := strings.TrimSpace(sig.Peek()); v != "" {
					models = []string{v}
				}
			}
		}
	}
	provider := strings.Join(providers, " / ")
	model := strings.Join(models, " / ")
	switch {
	case provider != "" && model != "":
		return provider + " / " + model
	case model != "":
		return model
	default:
		return provider
	}
}

// turnText 拼出可复制的助手正文：中间消息与最终回答，不含思考与工具详情。
func turnText(turn *Turn) string {
	var b strings.Builder
	for _, step := range turn.Steps.Peek() {
		if step.Kind != StepMessage || step.Message == nil {
			continue
		}
		if strings.TrimSpace(step.Title.Peek()) != "" {
			continue
		}
		b.WriteString(step.Message.Peek())
	}
	b.WriteString(turn.Final.Peek())
	return b.String()
}

// contextUsageBadge 是输入框底部的上下文占用入口：环形进度显示当前上下文
// 占窗口的比例（最近实测输入 + 未测尾部估算），悬停或点击展开三部分构成。
func contextUsageBadge(m *Model) {
	if m.ContextUsed == nil || m.ContextBreakdown == nil || m.contextWindow == nil {
		return
	}
	metrics := func() contextUsageMetrics {
		return contextUsageMetricsOf(m.ContextUsed.Get(), int64(m.contextWindow.Get()), m.ContextBreakdown.Get(), m.ContextEstimated.Get())
	}
	// 卡片每次打开时重建，取一次快照即可，避免在绑定之外读取信号。
	metricsPeek := func() contextUsageMetrics {
		return contextUsageMetricsOf(m.ContextUsed.Peek(), int64(m.contextWindow.Peek()), m.ContextBreakdown.Peek(), m.ContextEstimated.Peek())
	}
	open := ui.NewSignal(false)
	ui.Show(func() bool { return metrics().HasRatio }, func() {
		trigger := ui.ButtonBase().Key("context-usage").Label("上下文占用").
			Style(s.Of(
				s.Height(30), s.Padding(s.Pad(0, 8, 0, 6)), s.Gap(5), s.Radius(8), s.NoShrink(true),
				s.Background(s.Transparent), s.BorderWidth(0), s.Cursor(s.CursorPointer),
				s.Align(s.Center), s.TextColor(s.Palette.TextMuted),
				s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
				s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
			)).
			OnClick(func() { open.Set(!open.Peek()) })
		trigger.Children(func() {
			ui.Box().Label("上下文占用环").Style(s.Width(16), s.Height(16), s.NoShrink(true)).
				Draw(func(p *ui.Painter, r ui.Rect) {
					ratio := metrics().Ratio
					cx, cy := r.X+r.W/2, r.Y+r.H/2
					rad := min(r.W, r.H)/2 - 2
					p.StrokePath(contextRingPath(cx, cy, rad), 2, s.Palette.Border)
					// 占比很小时弧段只剩一个孤点，交给百分比文字表达，不画强调色。
					if ratio >= 0.05 {
						p.StrokePath(contextRingPath(cx, cy, rad).Trim(0, float32(min(ratio, 1))), 2, s.Palette.Accent)
					}
				})
			ui.Text(func() string { return contextUsagePercent(metrics()) }).
				Label("上下文占用百分比").Style(s.FontSize(12))
		})
		ui.PreviewCard(trigger, func(panel ui.Element) {
			contextUsageDetailCard(panel, metricsPeek())
		}, ui.PreviewCardOptions{
			Open:      open,
			Placement: ui.Placement{Side: ui.SideTop, Align: s.End},
		})
	})
}

// contextRingPath 从 12 点方向顺时针画一整圈，供环形进度 Trim 使用。
func contextRingPath(cx, cy, r float32) *ui.Path {
	const k = 0.5522847498
	var p ui.Path
	p.MoveTo(cx, cy-r)
	p.CubeTo(cx+r*k, cy-r, cx+r, cy-r*k, cx+r, cy)
	p.CubeTo(cx+r, cy+r*k, cx+r*k, cy+r, cx, cy+r)
	p.CubeTo(cx-r*k, cy+r, cx-r, cy+r*k, cx-r, cy)
	p.CubeTo(cx-r, cy-r*k, cx-r*k, cy-r, cx, cy-r)
	p.Close()
	return &p
}

// contextUsageDetailCard 是上下文占用卡片：最近一次请求占窗口的比例与
// 系统提示词 / 工具定义 / 对话消息三项估算。旧会话没有分项时三项显示 —。
func contextUsageDetailCard(panel ui.Element, m contextUsageMetrics) {
	panel.Style(s.Width(300), s.Padding(s.Pad(14, 16)), s.Gap(9))

	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text("上下文已用 "+contextUsagePercent(m)).Style(s.FontSize(15), s.FontWeight(s.Medium)).Label("上下文占用标题")
		ui.Spacer().Style(s.Grow(1))
		ui.Text("~"+formatTokenCount(m.Used)+" / "+formatTokenCount(m.Window)).
			Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)).Label("上下文占用与窗口")
	})
	ui.ProgressBar(m.Ratio).Style(s.Width(s.Fill), s.Height(6), s.TextColor(s.Palette.Accent))
	ui.Divider()

	bd := m.Breakdown
	system, tools, messages := "—", "—", "—"
	if bd != nil {
		system = contextUsageApproxText(bd.System, true)
		tools = contextUsageApproxText(bd.Tools, true)
		messages = contextUsageApproxText(bd.Messages, true)
	}
	contextUsageRow("系统提示词", s.Palette.TextMuted, system)
	contextUsageRow("工具定义", s.Palette.Warning, tools)
	contextUsageRow("对话消息", s.Palette.Accent, messages)
}

func contextUsageRow(label string, color s.Color, value string) {
	detailSwatchRow(label, color, value, "上下文分项-", "上下文分项值-")
}

// ---------- 输入区 ----------

// composerSlot 给输入框套上与正文相同的左右留白，保证两者左右边缘对齐。
func composerSlot(m *Model, feed *chatFeed, empty bool) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(0, chatColumnGutter))).Children(func() {
		composer(m, feed, empty)
	})
}

func composer(m *Model, feed *chatFeed, empty bool) {
	dragOver := ui.NewSignal(false)
	// 右侧留白交给各子项自己处理：输入框本身要铺到输入框右缘，
	// 它自带的滚动条才会贴边，而不是停在整数列右侧的留白里。
	outerPad := s.Pad(12, 0, 10, 16)
	contentRight := float32(14)
	if empty {
		outerPad = s.Pad(20, 0, 10, 18)
		contentRight = 16
	}
	defaultMin := chatComposerMinHeight
	if empty {
		defaultMin = emptyChatComposerMinHeight
	}
	height := func() float32 {
		if m.ComposerHeight == nil {
			return 0
		}
		return m.ComposerHeight.Get()
	}
	styleAttrs := []s.Attr{
		s.Width(s.Fill), s.Margin(s.Pad(16, 0, 40, 0)), s.Gap(6), s.Align(s.Stretch),
		s.Padding(outerPad), s.Radius(14), s.Position(s.Relative),
		s.MinHeight(func() float32 {
			if h := height(); h > 0 {
				return h
			}
			return defaultMin
		}),
		s.MaxHeight(func() float32 {
			if h := height(); h > 0 {
				return h
			}
			return 1e6
		}),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.When(dragOver, s.BorderColor(s.Palette.Accent), s.Background(s.Palette.Accent.Alpha(0.06))),
	}
	var composerEl ui.Element
	ui.Column().Label("聊天输入框").Ref(&composerEl).Style(styleAttrs...).
		OnFileDragOver(func(over bool) { dragOver.Set(over) }).
		OnFileDrop(func(files []string) {
			dragOver.Set(false)
			m.addAttachments(files)
		}).Children(func() {
		attachmentChips(m, contentRight)
		ui.TextArea(m.Draft).Placeholder("问点什么……").Lines(1, 6).Label("问点什么").Key("draft").
			OnKey(func(e ui.KeyEvent) bool {
				if e.Key == ui.KeyEnter && e.Mods&ui.Shift == 0 {
					m.Send(feed)
					return true
				}
				return false
			}).Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Padding(s.Pad(4, contentRight, 4, 0)),
			s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(17),
			s.Grow(1))
		// 底部工具行：左端是图片附件入口，右端依次是上下文占用、模型切换和发送（或停止）按钮。
		// 中间几项默认透明、悬停才出底色；与动作按钮之间拉开间距，形成分组。
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, contentRight, 0, 0)), s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Button("").Key("attach-image").Label("添加照片").Tooltip("添加照片").Style(composerAttachBtn).
				OnClick(func() {
					files, err := pickChatImages()
					if err != nil || len(files) == 0 {
						return
					}
					m.addAttachments(files)
				}).Children(func() {
				ui.Icon(icons.Plus()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
			})
			thinkingToggle(m)
			ui.Spacer().Style(s.Grow(1))
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				contextUsageBadge(m)
				modelSelector(m)
			})
			ui.Show(func() bool {
				sess := m.Current()
				return sess != nil && sess.Running.Get()
			}, func() {
				ui.Button("").Key("stop").Label("停止生成").Style(composerSendBtn, s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text),
					s.Hover(s.Background(s.Palette.SurfaceHover))).OnClick(func() { m.Stop() }).Children(func() {
					ui.Icon(icons.Square()).Style(s.Width(12), s.Height(12))
				})
			}, func() {
				ui.PrimaryButton("").Key("send").Label("发送").
					Disabled(func() bool { return strings.TrimSpace(m.Draft.Get()) == "" && len(m.Attachments.Get()) == 0 }).
					DimDisabled(false).
					Style(composerSendBtn, s.Disabled(s.Background(s.Palette.Accent.Alpha(0.3)), s.TextColor(s.Palette.Accent))).
					OnClick(func() { m.Send(feed) }).Children(func() {
					ui.Icon(icons.ArrowUp()).Label("发送图标").Style(s.Width(16), s.Height(16), s.NoShrink(true))
				})
			})
		})
		composerResizeHandle(m, &composerEl)
	})
}

// composerResizeHandle 是输入框上边缘的拖动条：按住上下拖动调整输入框高度，
// 双击恢复按内容自动伸缩。拖动上限同时受窗口高度约束，避免盖住标题栏。
func composerResizeHandle(m *Model, composerEl *ui.Element) {
	if m.ComposerHeight == nil {
		return
	}
	c := ui.Current()
	dragging := ui.NewSignal(false)
	var startY, startH float32
	ui.Box().Label("调整输入框高度").Tooltip("上下拖动调整输入框高度，双击恢复默认").
		Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(8),
			s.Cursor(s.CursorResizeRow), s.Background(s.Transparent),
		).OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			if ev.Clicks >= 2 {
				dragging.Set(false)
				m.ComposerHeight.Set(0)
				return
			}
			startY = ev.Window.Y
			startH = m.ComposerHeight.Peek()
			if startH <= 0 {
				startH = composerEl.Bounds().H
			}
			dragging.Set(true)
		case ui.PointerMove:
			if !dragging.Peek() {
				return
			}
			maxH := min(maxComposerHeight, c.Size().Peek().Height-160)
			if maxH < minComposerHeight {
				maxH = minComposerHeight
			}
			h := startH - (ev.Window.Y - startY)
			m.ComposerHeight.Set(min(max(h, minComposerHeight), maxH))
		case ui.PointerRelease, ui.PointerCancel:
			dragging.Set(false)
		}
	})
}

// thinkingToggle 是输入框底部、添加照片按钮旁的思考模式开关。默认开启，
// 与模型默认行为一致；关闭后本轮请求会带上供应商的关闭思考参数。
// 开关本身不显示文字，悬浮时展示下一步操作提示。状态只影响之后发送的
// 轮次，已在运行或等待审批的轮次沿用发送时的设置。
func thinkingToggle(m *Model) {
	if m.Thinking == nil {
		return
	}
	ui.ToggleBase(m.Thinking).Key("toggle-thinking").Label("思考模式开关").
		Tooltip(func() string {
			if m.Thinking.Get() {
				return "关闭思考模式"
			}
			return "开启思考模式"
		}).
		Style(composerThinkingTrack,
			s.Justify(func() s.Alignment {
				if m.Thinking.Get() {
					return s.End
				}
				return s.Start
			}),
			s.Background(func() s.Color {
				if m.Thinking.Get() {
					return s.Palette.Accent.Alpha(0.45)
				}
				return uikit.SwitchOff
			}),
		).Children(func() {
		ui.Box().Style(composerThinkingThumb)
	})
}

// modelSelector 是输入框底部的模型切换。它列出设置里保存的连接，选择后
// 复用「设为当前」的逻辑；真正生效的连接由 ModelSwitcher 的当前连接信号驱动。
func modelSelector(m *Model) {
	sw := m.modelSwitcher
	if sw == nil || m.modelPick == nil {
		return
	}
	connections := sw.ConnectionList()
	current := sw.CurrentConnection()
	if connections == nil || current == nil {
		return
	}
	saving := sw.ConnectionSaving()
	ui.Show(func() bool { return len(connections.Get()) > 0 }, func() {
		sel := ui.SelectBase(m.modelPick)
		sel.Trigger.Label("切换模型").Style(composerModelBtn).
			Disabled(func() bool { return saving != nil && saving.Get() }).
			Children(func() {
				ui.Text(func() string {
					if conn, ok := m.activeModelConnection(); ok {
						return conn.Title()
					}
					return "选择模型"
				}).Style(s.SingleLine(true), s.MaxWidth(200))
				ui.Icon(icons.ChevronDown()).Style(s.Width(10), s.Height(10), s.NoShrink(true))
			})
		sel.Popup(func(panel ui.Element) {
			panel.Style(composerModelMenu)
			for _, conn := range connections.Peek() {
				conn := conn
				sel.Item(conn.ID).Label(conn.Title()).Style(composerModelItem).
					OnClick(func() {
						// 选择器内部先写入了选中值；先恢复为当前生效的连接，
						// 等设置保存成功后由当前连接信号的监听更新。
						m.modelPick.Set(current.Peek())
						if conn.ID != current.Peek() {
							sw.SetActiveConnection(conn.ID)
						}
					}).
					Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text(conn.Title()).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true),
									s.FontSize(13), s.FontWeight(s.Medium))
								ui.Show(func() bool { return current.Get() == conn.ID }, func() {
									ui.Icon(icons.Check()).Style(s.Width(14), s.Height(14), s.NoShrink(true),
										s.TextColor(s.Palette.Accent))
								})
							})
							ui.Text(conn.Summary()).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted),
								s.SingleLine(true))
						})
					})
			}
		})
	})
}

// activeModelConnection 返回当前生效的连接；选择器的触发按钮用它显示名称。
func (m *Model) activeModelConnection() (llm.Connection, bool) {
	if m.modelSwitcher == nil {
		return llm.Connection{}, false
	}
	connections := m.modelSwitcher.ConnectionList()
	current := m.modelSwitcher.CurrentConnection()
	if connections == nil || current == nil {
		return llm.Connection{}, false
	}
	id := current.Get()
	for _, conn := range connections.Get() {
		if conn.ID == id {
			return conn, true
		}
	}
	return llm.Connection{}, false
}

var (
	composerSendBtn   = s.Of(s.Width(34), s.Height(34), s.NoShrink(true), s.Radius(999), s.Padding(s.Pad(0)), s.FontSize(16), s.FontWeight(s.Bold))
	composerAttachBtn = s.Of(
		s.Width(30), s.Height(30), s.NoShrink(true), s.Padding(s.Pad(0)), s.Radius(999),
		s.Background(s.Transparent), s.BorderWidth(0), s.Cursor(s.CursorPointer),
		s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	composerAttachRemoveBtn = s.Of(
		s.Width(20), s.Height(20), s.NoShrink(true), s.Padding(s.Pad(0)), s.Radius(6),
		s.Background(s.Transparent), s.BorderWidth(0), s.Cursor(s.CursorPointer),
		s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
	)
	composerThinkingTrack = s.Of(
		s.Width(32), s.Height(18), s.Radius(999), s.Padding(2),
		s.Direction(s.Horizontal), s.Align(s.Center), s.BorderWidth(0),
		s.Cursor(s.CursorPointer), s.Disabled(s.Opacity(0.45)),
	)
	composerThinkingThumb = s.Of(s.Width(14), s.Height(14), s.Radius(999), s.Background(uikit.White), s.NoShrink(true))
	composerModelBtn      = s.Of(
		s.Height(30), s.MaxWidth(240), s.Padding(s.Pad(0, 8)), s.Gap(3), s.Radius(8),
		s.Background(s.Transparent), s.BorderWidth(0),
		s.TextColor(s.Palette.TextMuted), s.FontSize(12), s.FontWeight(s.Medium),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.Disabled(s.TextColor(s.Palette.TextMuted)),
	)
	composerModelMenu = s.Of(
		s.MinWidth(256), s.MaxWidth(416), s.Padding(8), s.Gap(8),
		s.Background(s.Palette.Surface), s.Radius(10),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	composerModelItem = s.Of(
		s.Width(s.Fill), s.Padding(s.Pad(8, 12)), s.Radius(8),
		s.Background(s.Transparent), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Focused(s.Background(s.Palette.SurfaceHover)),
		s.Checked(s.Background(s.Palette.SurfaceHover)),
	)
	messageActionStyle = s.Of(
		s.Width(30), s.Height(30), s.NoShrink(true), s.Padding(s.Pad(0)),
		s.Radius(8), s.Background(s.Transparent), s.BorderWidth(0),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
)
