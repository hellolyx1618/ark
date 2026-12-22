package media

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/icons"
)

var (
	mediaBarBg     = s.LightDark(s.Hex("#191c22"), s.Hex("#f3f4f6"))
	mediaBarFg     = s.LightDark(s.Hex("#f3f4f6"), s.Hex("#16181d"))
	mediaBarMuted  = s.LightDark(s.Hex("#a9b0bc"), s.Hex("#5d6573"))
	mediaBarHover  = s.LightDark(s.Hex("#2a2f38"), s.Hex("#e4e7ec"))
	mediaBarDanger = s.LightDark(s.Hex("#ffb0a7"), s.Hex("#b84b3d"))

	mediaBarStyle = s.Of(
		s.Padding(s.Pad(8, 10)), s.Radius(14), s.Background(mediaBarBg), s.Align(s.Center), s.Gap(4),
		s.Shadow(s.BoxShadow{Y: 18, Blur: 50, Color: s.RGBA(0, 0, 0, 0.28)}),
	)
	mediaBarButton = s.Of(
		s.Padding(s.Pad(6, 10)), s.Radius(8), s.BorderWidth(0), s.Background(s.Transparent),
		s.FontSize(12), s.TextColor(mediaBarFg),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(mediaBarHover)),
	)
	mediaBarDangerButton = s.Of(mediaBarButton, s.TextColor(mediaBarDanger))
	detailNavStyle       = s.Of(
		s.Padding(s.Pad(5, 10)), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Background(s.Palette.Surface), s.FontSize(12), s.TextColor(s.Palette.Text),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Disabled(s.TextColor(s.Palette.TextMuted)),
	)
)

// batchBar 是多选后浮在窗口底部的批量条。第 4 批再接真实写入动作（收藏 / 删除）。
func batchBar(m *Model) {
	ui.Show(func() bool { return len(m.Selected.Get()) > 0 }, func() {
		ui.Overlay(func() {
			ui.Dynamic(func() { batchBarBody(m) })
		})
	})
}

func batchBarBody(m *Model) {
	n := len(m.Selected.Get())
	if n == 0 {
		return
	}
	items := m.visibleItems()
	all := len(items) > 0
	for _, item := range items {
		if !m.Selected.Peek()[item.ID] {
			all = false
			break
		}
	}
	ui.Row().Style(s.Position(s.Absolute), s.Left(0), s.Bottom(22), s.Width(s.Fill), s.Justify(s.Center)).
		PassThrough(true).Children(func() {
		ui.Row().Style(mediaBarStyle).Children(func() {
			ui.Text(fmt.Sprintf("已选 %d 张", n)).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(mediaBarFg))
			ui.Box().Style(s.Width(1), s.Height(16), s.Background(mediaBarMuted), s.Margin(s.Pad(0, 6)))
			ui.Button("").Label("收藏所选照片").Style(mediaBarButton).OnClick(func() { m.favoriteSelected(ui.Current()) }).Children(func() {
				ui.Icon(icons.Heart()).Style(s.Width(14), s.Height(14), s.NoShrink(true))
				ui.Text("收藏").Style(s.FontSize(12), s.TextColor(mediaBarFg))
			})
			ui.Button("").Label("删除所选照片").Style(mediaBarDangerButton).OnClick(func() { m.askTrashSelected() }).Children(func() {
				ui.Icon(icons.Trash2()).Style(s.Width(14), s.Height(14), s.NoShrink(true))
				ui.Text("删除").Style(s.FontSize(12), s.TextColor(mediaBarDanger))
			})
			ui.Box().Style(s.Width(1), s.Height(16), s.Background(mediaBarMuted), s.Margin(s.Pad(0, 6)))
			if !all {
				ui.Button(fmt.Sprintf("全选当前 %d 张", len(items))).Label("全选当前结果").
					Style(mediaBarButton).OnClick(func() { m.selectAllVisible() })
			}
			ui.Button("取消选择").Label("取消选择").Style(mediaBarButton).
				OnClick(func() { m.clearSelection() })
		})
	})
}

// photoDetail 是点照片后的大图详情。用 ui.Dialog 保持模态键盘语义：
// 点遮罩 / Esc 收起，左右方向键在当前可见结果里翻页。
func photoDetail(m *Model) {
	ui.Dialog(m.DetailOpen, func(panel ui.Element) {
		panel.Style(s.Width(900), s.MaxWidth(900), s.Padding(s.Pad(16)), s.Radius(16),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
		ui.Shortcut(0, ui.KeyLeft, func() {
			if m.DetailOpen.Peek() {
				m.stepDetail(-1)
			}
		})
		ui.Shortcut(0, ui.KeyRight, func() {
			if m.DetailOpen.Peek() {
				m.stepDetail(1)
			}
		})
		ui.Dynamic(func() { detailBody(m) })
	})
}

func detailBody(m *Model) {
	id := m.DetailID.Get()
	if id == 0 {
		return
	}
	items := m.Items.Get()
	var item Item
	found := false
	for _, candidate := range items {
		if candidate.ID == id {
			item = candidate
			found = true
			break
		}
	}
	if !found {
		ui.Text("这张照片已不在媒体库里").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
		return
	}
	order := m.detailOrder()
	index := -1
	for i, candidate := range order {
		if candidate.ID == id {
			index = i
			break
		}
	}
	total := len(order)

	ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Start)).Children(func() {
		ui.Box().Style(s.Width(500), s.Height(500), s.NoShrink(true), s.Background(s.Palette.Background),
			s.Radius(12), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip)).Children(func() {
			ui.Image(m.thumbs.Photo(item.OriginPath, item.ID)).Fit(ui.Contain).
				Style(s.Width(s.Fill), s.Height(s.Fill)).Label("详情大图")
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text("照片 · 来自本机媒体库").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				ui.Spacer().Style(s.Grow(1))
				heartLabel := fmt.Sprintf("收藏照片 %d", item.ID)
				heartStyle := []s.Attr{mediaIconButtonStyle}
				if item.Favorite {
					heartLabel = fmt.Sprintf("取消收藏照片 %d", item.ID)
					heartStyle = append(heartStyle, s.Background(mediaAccentSoft), s.TextColor(s.Palette.Accent),
						s.Hover(s.Background(mediaAccentSoft), s.TextColor(s.Palette.Accent)))
				}
				ui.Button("").Label(heartLabel).Style(heartStyle...).
					OnClick(func() { m.toggleFavorite(ui.Current(), item.ID) }).Children(func() {
					ui.Icon(icons.Heart()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
				})
				ui.Button("").Label("关闭照片详情").Style(mediaIconButtonStyle).
					OnClick(func() { m.closeDetail() }).Children(func() {
					ui.Icon(icons.X()).Style(s.Width(16), s.Height(16), s.NoShrink(true))
				})
			})
			detailDate := "时间未知"
			if item.TsStart != nil {
				detailDate = dayLabel(item.TsStart.Local())
			}
			ui.Text(detailDate).Style(s.FontSize(20), s.FontWeight(s.Semibold))
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
				if item.TsStart != nil {
					ui.Text(item.TsStart.Local().Format("15:04")).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				}
				if item.PlaceName != "" {
					ui.Button("").Label("详情地点：" + item.PlaceName).Style(mediaPlaceStyle).
						OnClick(func() {
							m.closeDetail()
							m.pickPlace(item.PlaceName)
						}).Children(func() {
						ui.Icon(icons.MapPin()).Style(s.Width(13), s.Height(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
						ui.Text(item.PlaceName).Style(s.FontSize(12))
					})
				}
			})
			if len(item.People) > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
					for _, person := range item.People {
						person := person
						ui.Button("").Label("详情人物：" + person).Style(mediaPersonStyle).
							OnClick(func() {
								m.closeDetail()
								m.filterByPerson(person)
							}).Children(func() {
							ui.Icon(icons.Users()).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							ui.Text(person).Style(s.FontSize(12))
						})
					}
				})
			}
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Border))
			ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
				ui.Icon(icons.Sparkles()).Style(s.Width(14), s.Height(14), s.TextColor(mediaAccentInk), s.NoShrink(true))
				ui.Text("这张照片的画面描述").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(mediaAccentInk))
			})
			caption := strings.TrimSpace(item.Caption)
			if caption == "" {
				caption = "这张照片还没有画面描述。"
			}
			ui.Text(caption).Style(s.FontSize(13), s.LineHeight(1.65), s.TextColor(s.Palette.Text))
			ui.Text("由本机视觉模型生成，仅保存在这台电脑。这段描述只对应这一张照片。").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			if len(item.Tags) > 0 {
				ui.Text("标签："+strings.Join(item.Tags, " · ")).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			}
			ui.Text("文件："+filepath.Base(item.OriginPath)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
			ui.Spacer().Style(s.Grow(1))
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Button("上一张").Label("上一张").Style(detailNavStyle).Disabled(total < 2).
					OnClick(func() { m.stepDetail(-1) })
				ui.Button("下一张").Label("下一张").Style(detailNavStyle).Disabled(total < 2).
					OnClick(func() { m.stepDetail(1) })
				ui.Spacer().Style(s.Grow(1))
				if index >= 0 {
					ui.Text(fmt.Sprintf("第 %d / %d 张", index+1, total)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				}
				ui.Button("移到最近删除").Label("移到最近删除").Style(detailNavStyle, s.TextColor(s.Palette.Danger)).
					OnClick(func() { m.askTrashOne(item.ID) })
			})
		})
	})
}
