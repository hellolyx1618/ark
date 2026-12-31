package chat

import (
	"math"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uikit"
)

const (
	// 刻度栏占满正文左留白并居中，最长刻度两侧仍各留 16 像素呼吸空间。
	turnRailWidth      float32 = chatColumnGutter
	turnRailTickWidth  float32 = 16
	turnRailTickShort  float32 = 10
	turnRailTickHeight float32 = 3
	// 每条刻度占一行连续可点的高度，行间不留缝隙；
	// 3 像素短线在行内居中，视觉间距与行高一致。
	turnRailRowHeight float32 = 17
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
// 整条刻度栏是一个连续的指针交互区，按点击的纵坐标落到最近一轮，
// 避免一排细小按钮之间出现「点了没反应」的死区。
func turnRail(m *Model, feed *chatFeed) {
	c := ui.Current()
	hovered := ui.NewSignal(-1)
	// 点击选中的轮次：对话内容全部放得下、没有滚动空间时，
	// 仍要让刻度明确落到所点的一轮；用户手动滚动后交回滚动位置驱动。
	selected := ui.NewSignal(-1)
	var jumpedAt time.Time
	if feed != nil && feed.scroll != nil {
		ui.Watch(func() float32 { return feed.scroll.Y() }, func(_, _ float32) {
			if s := selected.Peek(); s >= 0 &&
				c.Now().Sub(jumpedAt) > 150*time.Millisecond &&
				railActiveIndex(m, feed) != s {
				selected.Set(-1)
			}
		})
	}
	var rail ui.Element
	rail = ui.Box().Label("对话轮次刻度").Style(
		s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0),
		s.Width(turnRailWidth), s.Cursor(s.CursorPointer),
	).OnPointer(func(ev ui.PointerEvent) {
		idx := railNearestIndex(m.Current().Turns.Get(), ev.Y, rail.Bounds().H)
		switch ev.Kind {
		case ui.PointerMove:
			hovered.Set(idx)
		case ui.PointerPress:
			hovered.Set(idx)
			// 按下即刻跳转，不被后续拖动、手势或抬起事件拦截；
			// 与滚动条轨道一样，手按下就有反馈。
			if ev.Button == 0 && idx >= 0 {
				jumpedAt = c.Now()
				selected.Set(idx)
				feedScrollToTurn(feed, idx)
			}
		case ui.PointerRelease, ui.PointerCancel:
			hovered.Set(-1)
		}
	}).OnHover(func(on bool) {
		if !on {
			hovered.Set(-1)
		}
	}).Children(func() {
		ui.Show(func() bool {
			c := m.Current()
			return c != nil && len(c.Turns.Get()) > 0
		}, func() {
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Justify(s.Center),
				s.Align(s.Center)).Children(func() {
				ui.For(func() []railItem { return turnRailItems(m.Current().Turns.Get()) },
					func(item railItem) string { return item.ID }, func(item railItem) {
						turnRailTick(m, feed, item, hovered, selected)
					})
			})
		})
	})
}

func turnRailItems(turns []*Turn) []railItem {
	out := make([]railItem, len(turns))
	for i, t := range turns {
		prompt := t.Prompt
		if strings.TrimSpace(prompt) == "" && len(t.Attachments.Peek()) > 0 {
			prompt = "[图片]"
		}
		out[i] = railItem{
			ID:     t.ID,
			Index:  i,
			Total:  len(turns),
			Prompt: prompt,
		}
	}
	return out
}

func turnRailTick(m *Model, feed *chatFeed, item railItem, hovered, selected *ui.Signal[int]) {
	active := func() bool {
		if s := selected.Get(); s >= 0 {
			return s == item.Index
		}
		return railActiveIndex(m, feed) == item.Index
	}
	emphasized := func() bool {
		return active() || hovered.Get() == item.Index
	}
	ui.Box().Label("轮次 "+strconv.Itoa(item.Index+1)+"："+uikit.Truncate(item.Prompt, 16)).
		Tooltip(func() string { return uikit.Truncate(item.Prompt, 40) }).
		Style(s.Width(turnRailWidth), s.Height(turnRailRowHeight), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
		ui.Box().Label("轮次刻度线").Style(
			s.Width(func() float32 {
				if emphasized() {
					return turnRailTickWidth
				}
				return turnRailTickShort
			}), s.Height(turnRailTickHeight), s.Radius(999),
			s.Background(func() s.Color {
				if active() {
					return s.Palette.Text
				}
				if hovered.Get() == item.Index {
					return s.Palette.TextMuted.Alpha(0.9)
				}
				return s.Palette.TextMuted.Alpha(0.45)
			}),
		)
	})
}

// railNearestIndex 把刻度栏内的纵坐标映射到最近的一轮；
// 点在刻度组上方或下方时落到第一轮或最后一轮，整条竖栏都能接住点击。
func railNearestIndex(turns []*Turn, y, railHeight float32) int {
	n := len(turns)
	if n == 0 {
		return -1
	}
	top := (railHeight - float32(n)*turnRailRowHeight) / 2
	idx := int(math.Floor(float64(y-top) / float64(turnRailRowHeight)))
	return min(max(idx, 0), n-1)
}

func feedScrollToTurn(feed *chatFeed, index int) {
	if feed != nil && feed.list != nil {
		// 主动跳转后暂停末尾跟随，避免正在增长的最后一条把视图拽回底部。
		feed.list.HoldPlace()
		feed.list.ScrollTo(index, s.Start)
	}
}

// railActiveIndex 返回刻度高亮轮次（0 为最早一轮，n-1 为最新一轮）。
// 直接取消息列表首个可见轮次：各轮高度不均时，按滚动比例线性估算会偏到相邻刻度。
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
	// 读取滚动位置建立绑定，使滚动时刻度高亮随之更新。
	y, maxY := feed.scroll.Y(), feed.scroll.MaxY()
	// 停在末尾时高亮最新一轮；其余位置以首个可见轮次为准。
	if maxY <= 1 || y >= maxY-1 || feed.list == nil || !feed.list.Valid() {
		return n - 1
	}
	first, _ := feed.list.Visible()
	if first < 0 || first >= n {
		return n - 1
	}
	return first
}
