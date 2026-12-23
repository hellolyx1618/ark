package chat

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uikit"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestFormatRelativeTime(t *testing.T) {
	now := time.Date(2026, 12, 23, 18, 50, 0, 0, time.Local)
	cases := []struct {
		name string
		at   time.Time
		want string
	}{
		{"zero", time.Time{}, ""},
		{"future", now.Add(time.Minute), "刚刚"},
		{"just now", now.Add(-30 * time.Second), "刚刚"},
		{"minutes", now.Add(-12 * time.Minute), "12 分钟前"},
		{"same day hours", now.Add(-2 * time.Hour), "2 小时前"},
		{"yesterday", time.Date(2026, 12, 22, 19, 0, 0, 0, time.Local), "昨天"},
		{"yesterday at midnight", time.Date(2026, 12, 22, 23, 30, 0, 0, time.Local), "昨天"},
		{"days", time.Date(2026, 12, 21, 18, 50, 0, 0, time.Local), "2 天前"},
		{"weeks", time.Date(2026, 12, 1, 18, 50, 0, 0, time.Local), "22 天前"},
		{"month", time.Date(2026, 11, 20, 18, 50, 0, 0, time.Local), "1 个月前"},
		{"year", time.Date(2025, 12, 23, 18, 50, 0, 0, time.Local), "1 年前"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatRelativeTime(tc.at, now); got != tc.want {
				t.Fatalf("formatRelativeTime(%v) = %q，期望 %q", tc.at, got, tc.want)
			}
		})
	}
}

func TestFormatRelativeTimeYesterdayJustAfterMidnight(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 10, 0, 0, time.Local)
	at := time.Date(2026, 12, 23, 23, 30, 0, 0, time.Local)
	if got, want := formatRelativeTime(at, now), "40 分钟前"; got != want {
		t.Fatalf("formatRelativeTime = %q，期望 %q", got, want)
	}
}

func TestTouchSessionUpdatesTimeAndOrder(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	first := NewSession("s1", "第一")
	second := NewSession("s2", "第二")
	third := NewSession("s3", "第三")
	m.Sessions.Set([]*Session{first, second, third})

	before := time.Now()
	m.touchSession(third)

	sessions := m.Sessions.Peek()
	if len(sessions) != 3 || sessions[0] != third || sessions[1] != first || sessions[2] != second {
		t.Fatalf("最近活动的会话应移到顶部，实际顺序：%v", sessionTitles(sessions))
	}
	if third.UpdatedAt.Peek().Before(before) {
		t.Fatalf("会话活动时间应更新到当前时间：%v", third.UpdatedAt.Peek())
	}
}

func sessionTitles(sessions []*Session) []string {
	titles := make([]string, 0, len(sessions))
	for _, s := range sessions {
		titles = append(titles, s.Title.Peek())
	}
	return titles
}

func TestSidebarShowsRelativeActivityTime(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	now := time.Now()
	recent := NewSession("recent", "你好")
	recent.UpdatedAt.Set(now.Add(-10 * time.Second))
	older := NewSession("older", "你好")
	older.UpdatedAt.Set(now.Add(-2*time.Hour - 5*time.Minute))
	m.Sessions.Set([]*Session{recent, older})

	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		c.SetThemes(uikit.Theme(false), uikit.Theme(true))
		SidebarThreads(m)
	}, 300, 300, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasExactText("刚刚") {
		t.Fatalf("最近会话应显示“刚刚”，当前文本：%v", tt.Texts())
	}
	if !tt.HasExactText("2 小时前") {
		t.Fatalf("较早会话应显示相对时间“2 小时前”，当前文本：%v", tt.Texts())
	}
	if _, ok := tt.Find("会话时间"); !ok {
		t.Fatal("会话行应带有时间文字")
	}
	uitest.CheckClean(t, tt)
}
