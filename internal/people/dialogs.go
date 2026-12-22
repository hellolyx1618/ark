package people

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
)

func mergeDialog(m *Model) {
	ui.Dialog(m.MergeOpen, func(panel ui.Element) {
		panel.Style(peopleDialogStyle)
		ui.Dynamic(func() {
			_ = m.Selected.Get()
			_ = m.Items.Get()
			_ = m.MergeKeep.Get()
			_ = m.thumbs.Version.Get()
			mergeDialogBody(m)
		})
	})
}

func mergeDialogBody(m *Model) {
	selected := m.Selected.Peek()
	items := m.Items.Peek()
	chosen := make([]Item, 0, len(selected))
	for _, id := range selected {
		for _, p := range items {
			if p.ID == id {
				chosen = append(chosen, p)
				break
			}
		}
	}
	if len(chosen) < 2 {
		ui.Text("请选择至少两位人物。").Style(peopleDialogLeadStyle)
		return
	}
	keepID := m.MergeKeep.Peek()
	var keep Item
	for _, p := range chosen {
		if p.ID == keepID {
			keep = p
		}
	}
	if keep.ID == 0 {
		keep = chosen[0]
	}
	total := int64(0)
	for _, p := range chosen {
		total += p.Count
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
				ui.Text("人物整理").Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Accent))
				ui.Text("合并人物").Label("合并人物标题").Style(peopleDialogTitleStyle)
				ui.Text("合并后，这些照片会一起显示。选择一位保留名字，其他人物不再单独出现。").Style(peopleDialogLeadStyle)
			})
			ui.Button("").Label("关闭合并窗口").Style(peopleIconButtonStyle).OnClick(func() { m.closeMerge() }).Children(func() {
				ui.Icon(icons.X()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			for _, p := range chosen {
				p := p
				selected := p.ID == keep.ID
				label := "合并到：" + p.Name
				if selected {
					label = "保留：" + p.Name
				}
				ui.Button("").Label(label).Style(mergeRowAttrs(selected)...).OnClick(func() { m.setMergeKeep(p.ID) }).Children(func() {
					ui.Box().Style(s.Width(17), s.Height(17), s.Radius(999), s.BorderWidth(1),
						s.BorderColor(mergeRadioColor(selected)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						if selected {
							ui.Box().Style(s.Width(9), s.Height(9), s.Radius(999), s.Background(s.Palette.Accent))
						}
					})
					ui.Image(m.thumbs.Photo(p.RepresentativePath, p.RepresentativePhotoID)).Fit(ui.Cover).
						Style(s.Width(42), s.Height(42), s.Radius(999), s.NoShrink(true))
					ui.Column().Style(s.Gap(1), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Text(p.Name).Style(s.FontSize(12.5), s.FontWeight(s.Semibold))
						ui.Text(fmt.Sprintf("%d 张照片", p.Count)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
					})
					ui.Text(pickLabel(selected)).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pickColor(selected)))
				})
			}
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Start), s.Padding(s.Pad(8, 10)), s.Radius(10),
			s.Background(s.Palette.SurfaceHover)).Children(func() {
			ui.Icon(icons.Info()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(fmt.Sprintf("合并为「%s」，共 %d 张照片。", keep.Name, total)).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.End)).Children(func() {
			ui.Button("取消").Label("关闭合并确认").Style(peopleGhostButtonStyle).OnClick(func() { m.closeMerge() })
			ui.Button(fmt.Sprintf("合并为「%s」", keep.Name)).Label(fmt.Sprintf("合并为「%s」", keep.Name)).
				Style(peoplePrimaryButtonStyle).OnClick(func() { m.confirmMerge() })
		})
	})
}

func mergeRowAttrs(selected bool) []s.Attr {
	attrs := []s.Attr{
		s.Width(s.Fill), s.Padding(s.Pad(6, 8)), s.Radius(11), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Background(s.Palette.Surface), s.Align(s.Center), s.Gap(8),
		s.Justify(s.Start), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
	}
	if selected {
		attrs = append(attrs, s.BorderColor(peopleAccentLine), s.Background(peopleAccentSoft),
			s.Hover(s.Background(peopleAccentSoft)))
	}
	return attrs
}

func mergeRadioColor(selected bool) s.Color {
	if selected {
		return s.Palette.Accent
	}
	return s.Palette.Border
}

func pickColor(selected bool) s.Color {
	if selected {
		return peopleAccentInk
	}
	return s.Palette.TextMuted
}

func pickLabel(selected bool) string {
	if selected {
		return "保留这个名字"
	}
	return "合并到这位"
}

func reclusterDialog(m *Model) {
	ui.Dialog(m.Recluster, func(panel ui.Element) {
		panel.Style(peopleDialogStyle)
		ui.Dynamic(func() {
			_ = m.Clustering.Get()
			_ = m.ClusterEnd.Get()
			_ = m.Error.Get()
			_ = m.Notice.Get()
			_ = m.Items.Get()
			reclusterDialogBody(m)
		})
	})
}

func reclusterDialogBody(m *Model) {
	clustering := m.Clustering.Peek()
	done := m.ClusterEnd.Peek()
	errText := m.Error.Peek()
	notice := m.Notice.Peek()

	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
				ui.Text("人物设置").Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Accent))
				ui.Text("重新聚类人物").Label("重新聚类标题").Style(peopleDialogTitleStyle)
				ui.Text("会重新分析本机的照片，把相似的人脸归到一起。已经有名字的人物会保留名字，照片和人脸数据不会上传。").Style(peopleDialogLeadStyle)
			})
			ui.Button("").Label("关闭重新聚类窗口").Style(peopleIconButtonStyle).OnClick(func() { m.closeRecluster() }).Children(func() {
				ui.Icon(icons.X()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Padding(s.Pad(8, 10)), s.Radius(10),
			s.Background(s.Palette.SurfaceHover)).Children(func() {
			ui.Icon(icons.ShieldCheck()).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(fmt.Sprintf("当前有 %d 位人物。本机处理，不会上传照片或人脸。", len(m.Items.Peek()))).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
		})

		if clustering {
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Padding(s.Pad(10)), s.Radius(11),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Spinner().Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.Accent), s.NoShrink(true))
				ui.Column().Style(s.Gap(1)).Children(func() {
					ui.Text("正在重新聚类…").Style(s.FontSize(12), s.FontWeight(s.Medium))
					ui.Text("正在分析本机的人脸，不会上传照片。").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				})
			})
		} else if done {
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Padding(s.Pad(10)), s.Radius(11),
				s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.Icon(icons.CircleCheck()).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.Success), s.NoShrink(true))
				ui.Column().Style(s.Gap(1), s.Grow(1)).Children(func() {
					ui.Text("聚类完成").Style(s.FontSize(12), s.FontWeight(s.Medium))
					ui.Text(notice).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				})
			})
		}
		if errText != "" {
			ui.Text(errText).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.End)).Children(func() {
			if clustering {
				ui.Button("正在重新聚类…").Label("正在重新聚类").Disabled(true).Style(peoplePrimaryButtonStyle)
			} else if done {
				ui.Button("完成").Label("完成重新聚类").Style(peoplePrimaryButtonStyle).OnClick(func() { m.closeRecluster() })
			} else {
				ui.Button("取消").Label("取消重新聚类").Style(peopleGhostButtonStyle).OnClick(func() { m.closeRecluster() })
				ui.Button("开始重新聚类").Label("开始重新聚类").Style(peoplePrimaryButtonStyle).OnClick(func() { m.recluster() })
			}
		})
	})
}

func helpDialog(open *ui.Signal[bool]) {
	ui.Dialog(open, func(panel ui.Element) {
		panel.Style(peopleDialogStyle)
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
				ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
					ui.Text("本机识别").Style(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Accent))
					ui.Text("人物是怎么识别出来的？").Style(peopleDialogTitleStyle)
				})
				ui.Button("").Label("关闭识别说明").Style(peopleIconButtonStyle).OnClick(func() { open.Set(false) }).Children(func() {
					ui.Icon(icons.X()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
				})
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				helpRow(icons.Sparkles(), "先对人脸分组", "Ark 在本机检测照片里的人脸，把相似的脸自动聚成一个人物。")
				helpRow(icons.Pencil(), "名字由你决定", "自动生成的名字只是占位。改名、设为“我”或合并，都只保存在本机媒体库里。")
				helpRow(icons.ShieldCheck(), "不会上传", "照片、人脸和人物信息都不会离开这台电脑。")
			})
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				ui.Button("知道了").Label("知道了").Style(peoplePrimaryButtonStyle).OnClick(func() { open.Set(false) })
			})
		})
	})
}

func helpRow(ico *ui.SVG, title, body string) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Start)).Children(func() {
		ui.Box().Style(s.Width(28), s.Height(28), s.Radius(9), s.Background(s.Palette.SurfaceHover),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(ico).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
		})
		ui.Column().Style(s.Gap(1), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Medium))
			ui.Text(body).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
		})
	})
}
