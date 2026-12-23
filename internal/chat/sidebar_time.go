package chat

import (
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
)

// sidebarClock 每 30 秒刷新一次相对时间。会话更新时间来自真实数据库，
// 这里用真实墙钟，不用测试工具的假时钟，避免所有时间都变成未来。
func sidebarClock() *ui.Signal[time.Time] {
	c := ui.Current()
	now := ui.NewSignal(time.Now())
	var cancel func()
	var tick func()
	tick = func() {
		now.Set(time.Now())
		cancel = c.After(30*time.Second, tick)
	}
	cancel = c.After(30*time.Second, tick)
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	return now
}

// formatRelativeTime 把会话最近活动时间写成侧栏用的相对时间。
// 超过一个月后按“N 个月前 / 年前”显示，避免日期文字挤占标题宽度。
func formatRelativeTime(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t, now = t.Local(), now.Local()
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " 分钟前"
	}

	days := localDayDiff(t, now)
	switch {
	case days <= 0:
		return strconv.Itoa(int(d/time.Hour)) + " 小时前"
	case days == 1:
		return "昨天"
	case days < 30:
		return strconv.Itoa(days) + " 天前"
	case days < 365:
		return strconv.Itoa(days/30) + " 个月前"
	default:
		return strconv.Itoa(days/365) + " 年前"
	}
}

// localDayDiff 按本地日历日计算 now 比 t 晚几天，跨夏令时也保持日期差准确。
func localDayDiff(t, now time.Time) int {
	ty, tm, td := t.Local().Date()
	ny, nm, nd := now.Local().Date()
	start := time.Date(ty, tm, td, 0, 0, 0, 0, time.UTC)
	end := time.Date(ny, nm, nd, 0, 0, 0, 0, time.UTC)
	return int(end.Sub(start) / (24 * time.Hour))
}
