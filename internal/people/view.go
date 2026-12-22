package people

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
	"github.com/hellolyx1618/ark/internal/uikit"
)

// View 画人物页：页头与搜索、筛选标签、人物头像网格、合并 / 重新聚类弹窗。
func View(m *Model) {
	var searchEl ui.Element
	topMenuOpen := ui.NewSignal(false)
	helpOpen := ui.NewSignal(false)

	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		pageHeader(m, &searchEl)
		ui.Dynamic(func() {
			_ = m.Items.Get()
			_ = m.Ignored.Get()
			_ = m.MeID.Get()
			_ = m.Tab.Get()
			_ = m.Merging.Get()
			peopleTabs(m, topMenuOpen, helpOpen)
		})
		ui.Dynamic(func() {
			_ = m.Merging.Get()
			_ = m.Selected.Get()
			_ = m.Query.Get()
			_ = m.Tab.Get()
			_ = m.Items.Get()
			_ = m.Ignored.Get()
			_ = m.MeID.Get()
			_ = m.Sort.Get()
			peopleContext(m)
		})
		ui.Show(func() bool { return m.Error.Get() != "" }, func() {
			ui.Text(func() string { return m.Error.Get() }).Style(s.Padding(s.Pad(0, 20, 8)), s.FontSize(12), s.TextColor(s.Palette.Danger))
		})
		ui.Show(func() bool { return m.Notice.Get() != "" }, func() {
			ui.Text(func() string { return m.Notice.Get() }).Style(s.Padding(s.Pad(0, 20, 8)), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(s.Pad(0, 20, 20))).Children(func() {
			ui.Dynamic(func() {
				_ = m.thumbs.Version.Get()
				_ = m.Items.Get()
				_ = m.Ignored.Get()
				_ = m.MeID.Get()
				_ = m.Query.Get()
				_ = m.Tab.Get()
				_ = m.Sort.Get()
				_ = m.Selected.Get()
				_ = m.Editing.Get()
				_ = m.Merging.Get()
				peopleGallery(m)
			})
		})
		mergeDialog(m)
		reclusterDialog(m)
		helpDialog(helpOpen)
	})

	focusSearch := func() { searchEl.Focus() }
	ui.Shortcut(ui.Super, ui.KeyK, focusSearch)
	ui.Shortcut(ui.Ctrl, ui.KeyK, focusSearch)
	ui.Shortcut(0, ui.KeyEscape, func() {
		if m.Editing.Peek() != 0 {
			m.cancelRename()
			return
		}
		if m.Merging.Peek() && !m.MergeOpen.Peek() && !m.Recluster.Peek() && !helpOpen.Peek() {
			m.cancelMerge()
		}
	})

	// 进入行内改名后，把焦点放进新出现的输入框。
	ui.Effect(func() {
		if m.Editing.Get() != 0 && m.renameInput.Valid() {
			m.renameInput.Focus()
		}
	})
}

func pageHeader(m *Model, searchEl *ui.Element) {
	var el ui.Element
	ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(20, 20, 14, 20)), s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Text("人物").Label("页面标题").Style(s.FontSize(20), s.FontWeight(s.Medium))
		ui.Text(func() string {
			items := m.Items.Get()
			if pending := pendingCount(items, m.MeID.Get()); pending > 0 {
				return fmt.Sprintf("%d 位人物 · %d 位待命名", len(items), pending)
			}
			return fmt.Sprintf("%d 位人物", len(items))
		}).Label("人物统计").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Padding(s.Pad(2, 8)), s.Radius(999),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Palette.Surface)).Children(func() {
			ui.Icon(icons.ShieldCheck()).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text("本机识别").Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
		})
		ui.Spacer().Style(s.Grow(1))
		el = ui.TextInput(m.Query).Placeholder("搜索人物名字").Label("搜索人物").Key("people-search").
			Style(uikit.FilterInputStyle, s.Width(260))
		ui.Text("⌘ K").Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.Padding(s.Pad(2, 5)),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(5), s.Background(s.Palette.Surface), s.NoShrink(true))
	})
	*searchEl = el
}

func peopleTabs(m *Model, topMenuOpen, helpOpen *ui.Signal[bool]) {
	items := m.Items.Peek()
	meID := m.MeID.Peek()
	meCount := 0
	for _, p := range items {
		if p.ID == meID {
			meCount++
			break
		}
	}
	tabs := []struct {
		ID, Label string
		Count     int
	}{
		{TabAll, "全部", len(items)},
		{TabPending, "待命名", pendingCount(items, meID)},
		{TabMe, "我", meCount},
		{TabIgnored, "已忽略", len(m.Ignored.Peek())},
	}

	ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 20, 10, 20)), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Row().Style(peopleTabContainerStyle).Children(func() {
			for _, tab := range tabs {
				tab := tab
				ui.Button("").Label("人物筛选：" + tab.Label).Key("people-tab-" + tab.ID).
					Style(peopleTabAttrs(m.Tab.Peek() == tab.ID)...).
					OnClick(func() { m.selectTab(tab.ID) }).Children(func() {
					ui.Text(tab.Label)
					ui.Text(strconv.Itoa(tab.Count)).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
				})
			}
		})
		ui.Spacer().Style(s.Grow(1))

		ui.Text("排序").Style(peopleMutedText)
		ui.SelectNamed(m.Sort, []string{SortRecent, SortCount}, func(v string) string {
			if v == SortCount {
				return "照片数最多"
			}
			return "最近出现"
		}).Label("人物排序").Key("people-sort").Style(s.Width(122), s.Padding(s.Pad(4, 8)), s.Radius(8),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(12))

		if !m.Merging.Peek() {
			ui.Button("").Label("合并人物").Key("people-merge-toggle").Style(peopleGhostButtonStyle).
				OnClick(func() { m.startMerge() }).Children(func() {
				ui.Icon(icons.Merge()).Style(s.Width(13), s.Height(13), s.NoShrink(true))
				ui.Text("合并人物")
			})
		}

		buildTopMenu(m, topMenuOpen, helpOpen)
	})
}

func buildTopMenu(m *Model, open *ui.Signal[bool], helpOpen *ui.Signal[bool]) {
	menu := ui.MenuBase(open)
	menu.Trigger.Label("更多人物操作").Style(peopleIconButtonStyle).Children(func() {
		ui.Icon(icons.Ellipsis()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
	})
	menu.Popup(func(panel ui.Element) {
		panel.Style(peopleMenuPanelStyle, s.Width(250))

		addMenuItem(menu, icons.RefreshCw(), "重新聚类人物", "重新聚类人物…", "重新分析本机照片中的人脸", false,
			func() { m.startRecluster() })
		menu.Separator().Style(s.Height(1), s.Background(s.Palette.Border), s.Margin(s.Pad(5, 3)))
		addMenuItem(menu, icons.Info(), "人物识别说明", "人物识别说明", "本机处理，不上传照片或人脸", false,
			func() { helpOpen.Set(true) })
	})
}

func addMenuItem(menu *ui.MenuParts, ico *ui.SVG, label, title, desc string, danger bool, on func()) {
	attrs := []s.Attr{peopleMenuItemStyle, s.Width(s.Fill)}
	titleAttrs := []s.Attr{s.FontSize(12)}
	if danger {
		attrs = append(attrs, s.TextColor(peopleDanger))
		titleAttrs = append(titleAttrs, s.TextColor(peopleDanger))
	}
	menu.Item().Style(attrs...).Label(label).OnClick(on).Children(func() {
		ui.Icon(ico).Style(s.Width(15), s.Height(15), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		ui.Column().Style(s.Gap(1), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(title).Style(titleAttrs...)
			ui.Text(desc).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
		})
	})
}

func peopleContext(m *Model) {
	if m.Merging.Peek() {
		n := len(m.Selected.Peek())
		copyText := "再选 1 位或更多，就可以把 TA 们合并成一位。"
		if n >= 2 {
			copyText = "选择保留哪一位，其他人物会并入 TA。"
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 20, 12, 20))).Children(func() {
			ui.Row().Style(peopleSelectionBarStyle).Children(func() {
				ui.Text(fmt.Sprintf("已选 %d 位人物", n)).Style(peopleSelectionTitleStyle)
				ui.Text(copyText).Style(peopleSelectionCopyStyle)
				ui.Spacer().Style(s.Grow(1))
				ui.Button("取消").Label("取消合并").Style(peopleSelectionButtonStyle).OnClick(func() { m.cancelMerge() })
				ui.Button("合并人物").Label("合并人物").Style(peoplePrimaryButtonStyle).Disabled(n < 2).
					OnClick(func() { m.askMerge() })
			})
		})
		return
	}
	if q := strings.TrimSpace(m.Query.Peek()); q != "" {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 20, 12, 20)), s.Gap(7), s.Align(s.Center)).Children(func() {
			ui.Text(fmt.Sprintf("搜索“%s” · %d 位人物", q, len(m.visible()))).Style(peopleMutedText)
			ui.Button("清除搜索").Label("清除搜索").Style(peopleLinkButtonStyle).OnClick(func() { m.clearQuery() })
		})
		return
	}
	if m.Tab.Peek() == TabAll {
		if pending := pendingCount(m.Items.Peek(), m.MeID.Peek()); pending > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 20, 14, 20))).Children(func() {
				ui.Row().Style(peopleTipStyle).Children(func() {
					ui.Box().Style(s.Width(28), s.Height(28), s.Radius(9), s.Background(peopleAccentLine), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Icon(icons.Sparkles()).Style(s.Width(15), s.Height(15), s.TextColor(peopleAccentInk))
					})
					ui.Column().Style(s.Gap(1), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Text(fmt.Sprintf("有 %d 位人物还没有名字", pending)).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
						ui.Text("点卡片上的铅笔给 TA 起个名字；之后就能在媒体库里按人物筛选。").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					})
					ui.Button("").Label("只看待命名").Style(peopleLinkButtonStyle).OnClick(func() { m.selectTab(TabPending) }).Children(func() {
						ui.Text("只看待命名")
						ui.Icon(icons.ArrowRight()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
					})
				})
			})
		}
	}
}

func peopleGallery(m *Model) {
	m.thumbs.Version.Peek()
	items := m.visible()
	if len(items) == 0 {
		peopleEmptyState(m)
		return
	}
	ui.Box().Style(s.Width(s.Fill), s.Columns(s.RepeatAutoFill(s.Fr(1).Min(230))), s.Gap(16)).Children(func() {
		for _, p := range items {
			p := p
			ui.Box().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() { personCard(m, p) })
		}
	})
}

func peopleEmptyState(m *Model) {
	title, copy := "还没有人物", "导入照片后会自动识别人物，相似的脸会聚到一起。"
	action := ""
	q := strings.TrimSpace(m.Query.Peek())
	switch {
	case q != "":
		title = fmt.Sprintf("没有找到叫“%s”的人", q)
		copy = "试试别的名字，或清除搜索看全部人物。"
		action = "clear-search"
	case m.Tab.Peek() == TabPending:
		title = "没有待命名的人物"
		copy = "所有人物都有名字了。"
	case m.Tab.Peek() == TabMe:
		title = "还没有设置“我”"
		copy = "在任意人物卡片的「⋯」菜单里选择「设为我」。"
	case m.Tab.Peek() == TabIgnored:
		title = "没有被忽略的人物"
		copy = "被忽略的人物会留在这里，可以随时恢复。"
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(60, 0)), s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Box().Style(s.Width(44), s.Height(44), s.Radius(14), s.Background(s.Palette.SurfaceHover), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Icon(icons.Users()).Style(s.Width(20), s.Height(20), s.TextColor(s.Palette.TextMuted))
		})
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(s.Medium))
		ui.Text(copy).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		if action == "clear-search" {
			ui.Button("清除搜索").Label("清除搜索").Style(peopleGhostButtonStyle).OnClick(func() { m.clearQuery() })
		}
	})
}

func personCard(m *Model, p Item) {
	ignored := p.Ignored
	selected := containsID(m.Selected.Peek(), p.ID)
	editing := m.Editing.Peek() == p.ID
	merging := m.Merging.Peek()
	meID := m.MeID.Peek()
	isMe := p.ID == meID
	pending := !ignored && !isMe && IsPlaceholderName(p.Name)

	cardAttrs := []s.Attr{peopleCardStyle}
	if isMe {
		cardAttrs = append(cardAttrs, s.BorderColor(peopleAccentLine))
	}
	if selected {
		cardAttrs = append(cardAttrs, s.BorderColor(s.Palette.Accent), s.BorderWidth(2))
	}

	ui.Box().Style(cardAttrs...).Children(func() {
		// 方形头像。有检测框时把取景中心对到脸上，比整张横幅更容易分清是谁。
		photo := ui.Box().Style(s.Width(s.Fill), s.AspectRatio(1), s.Position(s.Relative), s.Radius(12),
			s.Overflow(s.Clip), s.Background(uikit.NavOn))
		photo.OnClick(func() {
			if m.Merging.Peek() {
				m.toggleSelected(p.ID)
				return
			}
			m.openPerson(p.Name)
		})
		photo.Children(func() {
			bitmap := m.thumbs.Photo(p.RepresentativePath, p.RepresentativePhotoID)
			img := ui.Image(bitmap).Fit(ui.Cover)
			if ignored {
				img.Grayscale(true)
			}
			if !ignored && p.RepresentativeFaceBox[2] > 0 && p.RepresentativeFaceBox[3] > 0 && m.thumbs.Has(p.RepresentativePath) {
				if w, h := ui.ImageSize(bitmap); w > 0 && h > 0 {
					img.ObjectPosition(
						clamp01((float32(p.RepresentativeFaceBox[0])+float32(p.RepresentativeFaceBox[2])/2)/float32(w)),
						clamp01((float32(p.RepresentativeFaceBox[1])+float32(p.RepresentativeFaceBox[3])/2)/float32(h)),
					)
				}
			} else {
				img.ObjectPosition(0.5, 0.5)
			}
			img.Style(s.Width(s.Fill), s.Height(s.Fill)).Label("照片：" + p.Name)

			if merging && !ignored {
				label := "选择人物：" + p.Name
				if selected {
					label = "取消选择：" + p.Name
				}
				ui.Button("").Label(label).Key("person-select-" + strconv.FormatInt(p.ID, 10)).
					Style(peopleCheckAttrs(selected)...).OnClick(func() { m.toggleSelected(p.ID) }).Children(func() {
					if selected {
						ui.Icon(icons.Check()).Style(s.Width(14), s.Height(14), s.NoShrink(true))
					}
				})
			}

			badge, kind := "", ""
			switch {
			case ignored:
				badge, kind = "已忽略", "ignored"
			case isMe:
				badge, kind = "我", "me"
			case pending:
				badge, kind = "待命名", "pending"
			}
			if badge != "" {
				ui.Text(badge).Style(append([]s.Attr{s.Position(s.Absolute), s.Left(10), s.Bottom(10)}, peopleBadgeStyle(kind)...)...)
			}
		})

		ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(10, 4, 0, 4)), s.Gap(4)).Children(func() {
			switch {
			case editing && !ignored:
				ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
					ui.TextInput(m.Draft).Placeholder("输入新名字").OnSubmit(func() { m.commitRename(p.ID) }).
						Label("新名字").Key("person-rename-input-"+strconv.FormatInt(p.ID, 10)).
						Style(s.Grow(1), s.MinWidth(0), s.Padding(s.Pad(4, 7)), s.Radius(8), s.FontSize(13),
							s.BorderWidth(1), s.BorderColor(s.Palette.Accent), s.Background(s.Palette.Surface)).
						Ref(&m.renameInput)
					ui.Button("保存").Key("person-rename-save-" + strconv.FormatInt(p.ID, 10)).Label("保存").
						Style(peopleSmallButtonStyle).OnClick(func() { m.commitRename(p.ID) })
					ui.Button("取消").Key("person-rename-cancel-" + strconv.FormatInt(p.ID, 10)).Label("取消").
						Style(peopleSmallButtonStyle).OnClick(func() { m.cancelRename() })
				})
			case ignored:
				ui.Text(p.Name).Style(s.FontSize(15.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
			default:
				ui.Row().Style(s.Width(s.Fill), s.Gap(2), s.Align(s.Center)).Children(func() {
					ui.Button(p.Name).Style(peopleNameButtonStyle, s.Grow(1), s.MinWidth(0), s.Justify(s.Start)).
						OnClick(func() {
							if m.Merging.Peek() {
								m.toggleSelected(p.ID)
								return
							}
							m.openPerson(p.Name)
						})
					ui.Button("").Label("给" + p.Name + "改名").Key("person-rename-" + strconv.FormatInt(p.ID, 10)).
						Style(peopleEditAttrs(pending)...).OnClick(func() { m.beginRename(p.ID, p.Name) }).Children(func() {
						ui.Icon(icons.Pencil()).Style(s.Width(13), s.Height(13), s.NoShrink(true))
					})
				})
			}

			ui.Text(peopleMetaText(p)).Style(peopleMetaStyle)
			if !ignored && p.TogetherName != "" && p.TogetherCount > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.Users()).Style(s.Width(11), s.Height(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					ui.Text(fmt.Sprintf("与 %s 同框 %d 张", p.TogetherName, p.TogetherCount)).
						Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted))
				})
			}

			if ignored {
				ui.Button("").Label("恢复人物：" + p.Name).Key("person-restore-" + strconv.FormatInt(p.ID, 10)).
					Style(peopleRestoreButtonStyle).OnClick(func() { m.restore(p.ID) }).Children(func() {
					ui.Icon(icons.RotateCcw()).Style(s.Width(12), s.Height(12), s.NoShrink(true))
					ui.Text("恢复人物")
				})
				return
			}

			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
				ui.Button("").Label(fmt.Sprintf("查看%s的%d张照片", p.Name, p.Count)).
					Key("person-view-"+strconv.FormatInt(p.ID, 10)).Style(peopleViewButtonStyle, s.Grow(1)).
					OnClick(func() {
						if m.Merging.Peek() {
							m.toggleSelected(p.ID)
							return
						}
						m.openPerson(p.Name)
					}).Children(func() {
					ui.Text(fmt.Sprintf("查看 %d 张照片", p.Count))
					ui.Icon(icons.ArrowRight()).Style(s.Width(11), s.Height(11), s.NoShrink(true))
				})
				buildCardMenu(m, p, isMe)
			})
		})
	})
}

func buildCardMenu(m *Model, p Item, isMe bool) {
	open := ui.NewSignal(false)
	menu := ui.MenuBase(open)
	menu.Trigger.Label("更多操作：" + p.Name).Key("person-more-" + strconv.FormatInt(p.ID, 10)).
		Style(peopleIconButtonStyle).Children(func() {
		ui.Icon(icons.Ellipsis()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
	})
	menu.Popup(func(panel ui.Element) {
		panel.Style(peopleMenuPanelStyle, s.Width(260))
		if !isMe {
			addMenuItem(menu, icons.Merge(), "与其他人合并："+p.Name, "与其他人合并…", "先选中 TA，再选另一位", false,
				func() { m.startMergeWith(p.ID) })
		}
		if isMe {
			addMenuItem(menu, icons.User(), "取消我："+p.Name, "取消“我”的标记", "以后仍然可以重新指定", false,
				func() { m.clearOwner(p.Name) })
		} else {
			addMenuItem(menu, icons.User(), "设为我："+p.Name, "设为我", "让 Ark 知道这是你", false,
				func() { m.setOwner(p.ID, p.Name) })
		}
		menu.Separator().Style(s.Height(1), s.Background(s.Palette.Border), s.Margin(s.Pad(5, 3)))
		addMenuItem(menu, icons.EyeOff(), "忽略人物："+p.Name, "忽略人物", "从列表里收起，可在“已忽略”恢复", true,
			func() { m.ignore(p.ID) })
	})
}

func peopleMetaText(p Item) string {
	meta := fmt.Sprintf("%d 张照片", p.Count)
	if p.LastPhotoAt != nil {
		meta += " · 最近 " + formatPeopleDay(p.LastPhotoAt.Local())
	}
	return meta
}

func formatPeopleDay(t time.Time) string {
	if t.Year() == time.Now().Local().Year() {
		return t.Format("1 月 2 日")
	}
	return t.Format("2006 年 1 月 2 日")
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func peopleCheckAttrs(selected bool) []s.Attr {
	attrs := []s.Attr{
		s.Position(s.Absolute), s.Left(10), s.Top(10), s.Width(25), s.Height(25), s.Padding(0), s.Radius(999),
		s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1), s.BorderColor(s.Palette.Surface),
		s.Background(s.RGBA(20, 24, 30, 0.46)), s.TextColor(s.Palette.Surface), s.Cursor(s.CursorPointer),
	}
	if selected {
		attrs = append(attrs, s.Background(s.Palette.Accent), s.BorderColor(s.Palette.Accent),
			s.TextColor(s.Palette.AccentText))
	}
	return attrs
}

var _ = fmt.Sprintf
