package chat

import (
	"math"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uikit"
)

const (
	// 刻度栏占满正文左留白并居中，短线收窄后在左右两侧各留出约 19 像素呼吸空间。
	turnRailWidth      float32 = chatColumnGutter
	turnRailTickWidth  float32 = 10
	turnRailTickShort  float32 = 6
	turnRailTickHeight float32 = 3
	turnRailTickGap    float32 = 4
)

// railItem 是刻度行的一项，顺序与会话轮次一致：最早一轮在上，最新一轮在下。
type railItem struct {
	ID     string
	Index  int
	Total  int
	Prompt string
}

// turnRail 在左侧会话栏右缘画一条窄的轮次刻度：每轮一条短线，
// 当前滚动位置对应的轮次为深色长线，其余为浅灰短线。
// 刻度组在标题栏与输入框之间的消息区垂直居中，绝对定位在正文左留白里。
func turnRail(m *Model, feed *chatFeed) {
	ui.Box().Label("对话轮次刻度").Style(
		s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0),
		s.Width(turnRailWidth),
	).Children(func() {
		ui.Show(func() bool {
			c := m.Current()
			return c != nil && len(c.Turns.Get()) > 0
		}, func() {
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center),
				s.Align(s.Center), s.Gap(turnRailTickGap)).Children(func() {
				ui.For(func() []railItem { return turnRailItems(m.Current().Turns.Get()) },
					func(item railItem) string { return item.ID }, func(item railItem) {
						turnRailTick(m, feed, item)
					})
			})
		})
	})
}

func turnRailItems(turns []*Turn) []railItem {
	out := make([]railItem, len(turns))
	for i, t := range turns {
		out[i] = railItem{
			ID:     t.ID,
			Index:  i,
			Total:  len(turns),
			Prompt: t.Prompt,
		}
	}
	return out
}

func turnRailTick(m *Model, feed *chatFeed, item railItem) {
	active := func() bool {
		return railActiveIndex(m, feed) == item.Index
	}
	ui.ButtonBase().Label("轮次 "+strconv.Itoa(item.Index+1)+"："+uikit.Truncate(item.Prompt, 16)).
		Tooltip(func() string { return uikit.Truncate(item.Prompt, 40) }).
		Style(s.Width(turnRailWidth), s.Height(turnRailTickHeight+10), s.Padding(0), s.BorderWidth(0),
			s.Background(s.Transparent), s.Align(s.Center), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover))).
		OnClick(func() {
			if feed != nil && feed.list != nil {
				feed.list.ScrollTo(item.Index, s.Start)
			}
		}).Children(func() {
		ui.Box().Label("轮次刻度线").Style(
			s.Width(func() float32 {
				if active() {
					return turnRailTickWidth
				}
				return turnRailTickShort
			}), s.Height(turnRailTickHeight), s.Radius(999),
			s.Background(func() s.Color {
				if active() {
					return s.Palette.Text
				}
				return s.Palette.TextMuted.Alpha(0.45)
			}),
		)
	})
}

// railActiveIndex 把滚动位置映射到刻度序号（0 为最早一轮，n-1 为最新一轮）。
// 内容全部放得下时高亮最新一轮，与消息列停在末尾的状态一致。
func railActiveIndex(m *Model, feed *chatFeed) int {
	c := m.Current()
	if c == nil {
		return 0
	}
	n := len(c.Turns.Get())
	if n == 0 {
		return 0
	}
	if feed == nil || feed.scroll == nil {
		return n - 1
	}
	maxY := feed.scroll.MaxY()
	if maxY <= 1 {
		return n - 1
	}
	ratio := min(max(feed.scroll.Y()/maxY, 0), 1)
	return int(math.Round(float64(ratio) * float64(n-1)))
}
