package chat

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/icons"
)

var (
	photoResultsSectionStyle = s.Of(
		s.Width(s.Fill), s.Padding(s.Pad(6, 8)), s.Gap(4), s.Radius(10),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	photoResultCardStyle = s.Of(
		s.Width(s.Fill), s.Direction(s.Vertical), s.Align(s.Start), s.Justify(s.Start),
		s.Gap(3), s.Padding(s.Pad(4)), s.Radius(8), s.BorderWidth(0),
		s.Background(s.Transparent), s.Cursor(s.CursorPointer), s.TextColor(s.Palette.Text),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	photoResultLinkStyle = s.Of(
		s.Padding(s.Pad(4, 6)), s.Radius(7), s.BorderWidth(0),
		s.Background(s.Transparent), s.Cursor(s.CursorPointer), s.Gap(2),
		s.FontSize(12), s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)
)

const (
	photoResultCardMaxWidth  float32 = 140
	photoResultCardGap       float32 = 5
	photoResultsSectionInset float32 = 8
	// photoResultsHeaderMinWidth 是标题行（图标 + 找到的照片 + N 张 + 查看全部）
	// 不被挤压成竖排的最小宽度；单张卡片时卡片宽度不足以容纳这一行。
	photoResultsHeaderMinWidth float32 = 220
)

// photoResultsSectionMaxWidth 让照片区域只占展示卡片所需的宽度，
// 避免卡片缩小后在整行白色底板右侧留下大片空白。
func photoResultsSectionMaxWidth(cards int) float32 {
	if cards <= 0 {
		return 0
	}
	return 2*photoResultsSectionInset +
		float32(cards)*photoResultCardMaxWidth +
		float32(cards-1)*photoResultCardGap
}

// photoResultVisibleCount 按可用宽度算出一行最多展示几张照片卡片，
// 至少展示一张；可用宽度还没量出来时也先占一张。
func photoResultVisibleCount(available float32, total int) int {
	if total <= 0 {
		return 0
	}
	usable := available - 2*photoResultsSectionInset + photoResultCardGap
	fit := int(usable / (photoResultCardMaxWidth + photoResultCardGap))
	if fit < 1 {
		fit = 1
	}
	if fit > total {
		fit = total
	}
	return fit
}

func clonePhotoHits(in []agenttools.PhotoHit) []agenttools.PhotoHit {
	if len(in) == 0 {
		return nil
	}
	out := make([]agenttools.PhotoHit, len(in))
	for i := range in {
		out[i] = in[i]
		out[i].People = append([]string(nil), in[i].People...)
	}
	return out
}

func photoHitKey(hit agenttools.PhotoHit) string {
	if hit.ID != 0 {
		return "id:" + strconv.FormatInt(hit.ID, 10)
	}
	if hit.OriginPath != "" {
		return "path:" + hit.OriginPath
	}
	return "caption:" + hit.Caption + "\x00" + hit.TsStart
}

// turnPhotoHits 汇总一轮内所有照片检索命中的照片，并按照片去重。
// 多次工具调用可能返回同一张照片，主对话和侧栏都以这份结果为准。
func turnPhotoHits(turn *Turn) []agenttools.PhotoHit {
	if turn == nil || turn.Steps == nil {
		return nil
	}
	var out []agenttools.PhotoHit
	seen := make(map[string]bool)
	for _, step := range turn.Steps.Get() {
		if step == nil || step.Activities == nil {
			continue
		}
		for _, act := range step.Activities.Get() {
			if act == nil || act.Photos == nil || !isPhotoToolName(act.Action) {
				continue
			}
			for _, hit := range act.Photos.Get() {
				key := photoHitKey(hit)
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, hit)
			}
		}
	}
	return out
}

func latestPhotoTurn(sess *Session) *Turn {
	if sess == nil || sess.Turns == nil {
		return nil
	}
	turns := sess.Turns.Get()
	for i := len(turns) - 1; i >= 0; i-- {
		if len(turnPhotoHits(turns[i])) > 0 {
			return turns[i]
		}
	}
	return nil
}

// photoSidebarTurn 是照片页签当前对应的那一轮结果。没有明确选中轮次时
// 取当前会话最近一次有命中的检索。
func (m *Model) photoSidebarTurn() *Turn {
	sess := m.sessionsByID[m.ActiveID.Get()]
	if sess == nil {
		return nil
	}
	turnID := m.photoTurnID.Get()
	var chosen *Turn
	if turnID != "" {
		for _, turn := range sess.Turns.Get() {
			if turn != nil && turn.ID == turnID {
				chosen = turn
				break
			}
		}
	}
	if chosen == nil {
		chosen = latestPhotoTurn(sess)
	}
	return chosen
}

// photoSidebarSelection 返回照片页签展示的那一轮结果，以及选中的照片。
// 选中照片只在它仍属于这一轮时有效。
func (m *Model) photoSidebarSelection() ([]agenttools.PhotoHit, agenttools.PhotoHit, bool) {
	chosen := m.photoSidebarTurn()
	if chosen == nil {
		return nil, agenttools.PhotoHit{}, false
	}
	hits := turnPhotoHits(chosen)
	if len(hits) == 0 {
		return nil, agenttools.PhotoHit{}, false
	}
	selectedID := m.photoSelectedID.Get()
	if selectedID != 0 {
		for _, hit := range hits {
			if hit.ID == selectedID {
				return hits, hit, true
			}
		}
	}
	return hits, agenttools.PhotoHit{}, false
}

func (m *Model) hasPhotoResults() bool {
	turn := m.photoSidebarTurn()
	return turn != nil && turn.ID != m.closedPhotoTurn.Get()
}

func (m *Model) openPhotoResults(turnID string) {
	if turnID == "" {
		return
	}
	m.photoTurnID.Set(turnID)
	m.photoSelectedID.Set(0)
	m.reopenPhotoSidebarTab(turnID)
	m.openSidebar(sidebarTabPhotos)
}

func (m *Model) openPhotoDetail(turnID string, photoID int64) {
	if turnID == "" || photoID == 0 {
		return
	}
	m.photoTurnID.Set(turnID)
	m.photoSelectedID.Set(photoID)
	m.reopenPhotoSidebarTab(turnID)
	m.openSidebar(sidebarTabPhotos)
}

func (m *Model) reopenPhotoSidebarTab(turnID string) {
	if turnID != "" && m.closedPhotoTurn.Peek() == turnID {
		m.closedPhotoTurn.Set("")
	}
}

func (m *Model) closePhotoSidebarTab() {
	turn := m.photoSidebarTurn()
	if turn == nil {
		return
	}
	activeTab := m.sidebarActiveTab()
	m.closedPhotoTurn.Set(turn.ID)
	if activeTab == sidebarTabPhotos {
		if len(m.visibleSidebarFiles()) > 0 {
			m.sidebarTab.Set(sidebarTabFiles)
		} else {
			m.sidebarOpen.Set(false)
		}
	}
}

// resetPhotoSidebarForSessionChange 清掉上一会话的照片选择；如果当前
// 页签是照片，则回到文件页签或关闭侧栏，避免把旧照片带到另一会话。
func (m *Model) resetPhotoSidebarForSessionChange() {
	m.photoTurnID.Set("")
	m.photoSelectedID.Set(0)
	if m.sidebarTab.Peek() == sidebarTabPhotos {
		m.sidebarTab.Set(sidebarTabFiles)
		m.sidebarOpen.Set(false)
	}
}

func photoHitTitle(hit agenttools.PhotoHit) string {
	if caption := strings.TrimSpace(hit.Caption); caption != "" {
		return caption
	}
	if hit.ID != 0 {
		return "照片 #" + strconv.FormatInt(hit.ID, 10)
	}
	return "未命名照片"
}

func photoHitCardTitle(hit agenttools.PhotoHit) string {
	return briefText(photoHitTitle(hit), 56)
}

func photoHitMeta(hit agenttools.PhotoHit) string {
	parts := make([]string, 0, 2)
	if ts := strings.TrimSpace(hit.TsStart); ts != "" {
		parts = append(parts, ts)
	}
	if place := strings.TrimSpace(hit.PlaceName); place != "" {
		parts = append(parts, place)
	}
	return strings.Join(parts, " · ")
}

func photoHitGridMeta(hit agenttools.PhotoHit) string {
	if ts := strings.TrimSpace(hit.TsStart); ts != "" {
		return ts
	}
	return strings.TrimSpace(hit.PlaceName)
}

func (m *Model) loadPhotoThumb(hit agenttools.PhotoHit) {
	if m.thumbs == nil || hit.OriginPath == "" {
		return
	}
	m.thumbs.Load(hit.OriginPath)
}

func photoThumbnail(m *Model, hit agenttools.PhotoHit, fit ui.Fit, label string) {
	ui.Box().Label(label).Style(
		s.Width(s.Fill), s.AspectRatio(float32(4)/3), s.Radius(8), s.Overflow(s.Clip),
		s.Background(s.Palette.SurfaceHover), s.NoShrink(true),
	).Children(func() {
		if m.thumbs == nil {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.SurfaceHover))
			return
		}
		ui.Image(m.thumbs.Photo(hit.OriginPath, hit.ID)).Fit(fit).
			Style(s.Width(s.Fill), s.Height(s.Fill)).Label("照片缩略图")
	})
}

func photoResultCard(m *Model, hit agenttools.PhotoHit, label string, compactMeta bool, onClick func()) {
	caption := strings.TrimSpace(hit.Caption)
	ui.ButtonBase().Label(label).Style(photoResultCardStyle).OnClick(onClick).Children(func() {
		photoThumbnail(m, hit, ui.Cover, fmt.Sprintf("照片 %d 的缩略图", hit.ID))
		if caption == "" {
			ui.Text("暂无画面描述").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).
				Label(fmt.Sprintf("照片 %d 暂无描述", hit.ID))
		} else {
			ui.Text(caption).Style(
				s.Width(s.Fill), s.FontSize(11), s.LineHeight(1.4), s.MaxLines(2),
			).Label(fmt.Sprintf("照片 %d 的描述", hit.ID))
		}
		meta := photoHitMeta(hit)
		if compactMeta {
			meta = photoHitGridMeta(hit)
		}
		if meta != "" {
			ui.Text(meta).Style(s.Width(s.Fill), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).
				Label(fmt.Sprintf("照片 %d 的时间地点", hit.ID)).TooltipTruncated()
		}
	})
}

// turnPhotoResultsView 把照片工具命中放在处理过程之外。这样一轮结束后
// 处理过程默认收起，用户仍然能看到找到过哪些照片，并从这里打开侧栏。
func turnPhotoResultsVisible(turn *Turn) bool {
	return terminalStatus(turn.Status.Get()) && len(turnPhotoHits(turn)) > 0
}

// turnPhotoResultsDivider 在正文和照片区之间画一条分割线，和正文分割线同款。
func turnPhotoResultsDivider(turn *Turn) {
	ui.Show(func() bool { return turnPhotoResultsVisible(turn) }, func() {
		ui.Box().Label("照片分割线").Style(s.Width(s.Fill), s.Height(1),
			s.Background(s.Palette.Border), s.Margin(s.Pad(4, 0, 0, 0)))
	})
}

func turnPhotoResultsView(m *Model, turn *Turn, width ui.Reader[ui.Size]) {
	ui.Show(func() bool { return turnPhotoResultsVisible(turn) }, func() {
		ui.Dynamic(func() {
			if m.thumbs != nil {
				m.thumbs.Version.Get()
			}
			hits := turnPhotoHits(turn)
			if len(hits) == 0 {
				return
			}
			shown := hits[:photoResultVisibleCount(width.Get().Width, len(hits))]
			for _, hit := range shown {
				m.loadPhotoThumb(hit)
			}
			maxWidth := photoResultsSectionMaxWidth(len(shown))
			if maxWidth < photoResultsHeaderMinWidth {
				maxWidth = photoResultsHeaderMinWidth
			}
			ui.Column().Style(photoResultsSectionStyle, s.MaxWidth(maxWidth)).
				Label("找到的照片").Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.Images()).Label("找到的照片图标").
						Style(s.Width(15), s.Height(15), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
					ui.Text("找到的照片").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text),
						s.SingleLine(true), s.NoShrink(true)).Label("照片结果标题")
					ui.Text(fmt.Sprintf("%d 张", len(hits))).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted),
						s.SingleLine(true), s.NoShrink(true)).Label("照片结果数量")
					ui.Spacer().Style(s.Grow(1))
					ui.ButtonBase().Label("查看全部照片").Style(photoResultLinkStyle, s.NoShrink(true)).
						OnClick(func() { m.openPhotoResults(turn.ID) }).Children(func() {
						ui.Text(func() string {
							if len(hits) > len(shown) {
								return fmt.Sprintf("查看全部 %d 张", len(hits))
							}
							return "查看全部"
						}).Style(s.FontSize(12))
						ui.Icon(icons.ChevronRight()).Label("打开侧栏图标").
							Style(s.Width(13), s.Height(13), s.NoShrink(true))
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(photoResultCardGap), s.Align(s.Start)).Children(func() {
					for _, hit := range shown {
						hit := hit
						ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.MaxWidth(photoResultCardMaxWidth)).Children(func() {
							photoResultCard(m, hit, "主对话照片："+photoHitCardTitle(hit), false, func() {
								m.openPhotoDetail(turn.ID, hit.ID)
							})
						})
					}
				})
			})
		})
	})
}

func photoSidebarTab(m *Model) {
	photoCount := func() int {
		hits, _, _ := m.photoSidebarSelection()
		return len(hits)
	}
	selected := func() bool { return m.sidebarActiveTab() == sidebarTabPhotos }
	sidebarTabChrome(
		func() string { return fmt.Sprintf("照片结果：%d 张", photoCount()) },
		"photo-tab",
		"关闭照片结果页签",
		selected,
		func() { m.openSidebar(sidebarTabPhotos) },
		m.closePhotoSidebarTab,
		func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Icon(icons.Images()).Label("照片结果页签图标").
					Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.Accent))
				ui.Text(func() string { return fmt.Sprintf("照片结果 · %d 张", photoCount()) }).
					Style(s.FontSize(13), s.SingleLine(true), s.MinWidth(0), s.MaxWidth(150)).
					Label("照片结果页签").TooltipTruncated()
			})
		},
	)
}

func photoSidebarPreview(m *Model) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Padding(s.Pad(12, 14, 8)), s.Gap(8), s.Align(s.Center),
		).Children(func() {
			ui.Text("找到的照片").Style(
				s.FontSize(14), s.FontWeight(s.Medium), s.SingleLine(true), s.MinWidth(0), s.Grow(1),
			).Label("照片结果名称")
			ui.Text(func() string {
				hits, _, _ := m.photoSidebarSelection()
				if len(hits) == 0 {
					return ""
				}
				return fmt.Sprintf("%d 张", len(hits))
			}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).
				Label("照片结果侧栏数量")
		})
		ui.Dynamic(func() { photoSidebarBody(m) })
	})
}

func photoSidebarBody(m *Model) {
	if m.thumbs != nil {
		m.thumbs.Version.Get()
	}
	hits, selected, hasSelection := m.photoSidebarSelection()
	if len(hits) == 0 {
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).
			Children(func() {
				ui.Text("这一轮没有可展示的照片").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
		return
	}
	if hasSelection {
		m.loadPhotoThumb(selected)
		photoSidebarDetail(m, hits, selected)
		return
	}
	for _, hit := range hits {
		m.loadPhotoThumb(hit)
	}
	columns := 2
	if m.sidebarWidth.Get() < 280 {
		columns = 1
	}
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 12, 16)), s.Gap(8)).Children(func() {
			for start := 0; start < len(hits); start += columns {
				end := start + columns
				if end > len(hits) {
					end = len(hits)
				}
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
					for _, hit := range hits[start:end] {
						hit := hit
						ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0)).Children(func() {
							photoResultCard(m, hit, "侧栏照片："+photoHitCardTitle(hit), true, func() {
								m.photoSelectedID.Set(hit.ID)
							})
						})
					}
					for i := end; i < start+columns; i++ {
						ui.Spacer().Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
					}
				})
			}
		})
	})
}

func photoSidebarDetail(m *Model, hits []agenttools.PhotoHit, hit agenttools.PhotoHit) {
	index := 0
	for i := range hits {
		if photoHitKey(hits[i]) == photoHitKey(hit) {
			index = i
			break
		}
	}
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(s.Pad(10, 12, 16)), s.Gap(12)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.ButtonBase().Label("返回照片结果").Style(photoResultLinkStyle).
					OnClick(func() { m.photoSelectedID.Set(0) }).Children(func() {
					ui.Icon(icons.ArrowLeft()).Label("返回照片结果图标").
						Style(s.Width(14), s.Height(14), s.NoShrink(true))
					ui.Text("全部结果").Style(s.FontSize(12))
				})
				ui.Spacer().Style(s.Grow(1))
				ui.Text(fmt.Sprintf("第 %d / %d 张", index+1, len(hits))).
					Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)).Label("照片序号")
			})
			photoThumbnail(m, hit, ui.Contain, "照片详情大图")
			caption := strings.TrimSpace(hit.Caption)
			if caption == "" {
				caption = "暂无画面描述"
			}
			ui.Text(caption).Style(s.Width(s.Fill), s.FontSize(13), s.LineHeight(1.55), s.TextColor(s.Palette.Text)).
				Label("照片详情描述").Selectable()
			photoDetailField("时间", hit.TsStart)
			photoDetailField("地点", hit.PlaceName)
			photoDetailField("人物", strings.Join(hit.People, "、"))
		})
	})
}

func photoDetailField(label, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
		ui.Text(label).Style(s.Width(34), s.NoShrink(true), s.FontSize(12), s.TextColor(s.Palette.TextMuted)).
			Label("照片详情字段名")
		ui.Text(value).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.LineHeight(1.5)).
			Label("照片详情字段值").Selectable()
	})
}
