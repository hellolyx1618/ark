package chat

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uikit"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// 轮次刻度与对话同序（最早在上、最新在下），垂直居中，当前轮深色；
// 滚动到底部时高亮落在最下方的刻度，点击刻度可跳到对应轮次。
func TestTurnRailJumpsToTurnAndMarksActive(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			m := NewModel(nil, nil, nil, nil, testPaths(t))
			var turns []*Turn
			for i := 0; i < 6; i++ {
				turn := NewTurn(fmt.Sprintf("t%d", i), fmt.Sprintf("第%d轮提问", i+1))
				turn.Final.Set(strings.Repeat("这是一段回答内容，用来把对话撑高以便滚动。", 12) + fmt.Sprintf("第%d轮结束", i+1))
				turn.Status.Set(TurnCompleted)
				turns = append(turns, turn)
			}
			m.Current().Turns.Set(turns)

			tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{Dark: dark})
			defer tt.Close()
			tt.Frame()

			// 只能有一套刻度，避免新旧两套叠加出现重影。
			railCount := 0
			for _, node := range tt.AccessAll() {
				if node.Name == "对话轮次刻度" {
					railCount++
				}
			}
			if railCount != 1 {
				t.Fatalf("对话轮次刻度应只有一套，实际 %d 套", railCount)
			}
			rail, ok := tt.Find("对话轮次刻度")
			if !ok {
				t.Fatal("找不到对话轮次刻度")
			}
			if rail.X != 0 || rail.W != turnRailWidth {
				t.Fatalf("轮次刻度栏宽度应为 %v：%v", turnRailWidth, rail)
			}
			if gap := (turnRailWidth - turnRailTickWidth) / 2; gap < 16 {
				t.Fatalf("刻度与左侧的间距应至少为 16，实际 %.1f", gap)
			}
			if gap := chatColumnGutter - (turnRailWidth+turnRailTickWidth)/2; gap < 16 {
				t.Fatalf("刻度与正文之间应留出至少 16 像素，实际 %.1f", gap)
			}
			newest, ok := tt.Find("轮次 6：第6轮提问")
			if !ok {
				t.Fatal("找不到最新一轮的刻度")
			}
			oldest, ok := tt.Find("轮次 1：第1轮提问")
			if !ok {
				t.Fatal("找不到最早一轮的刻度")
			}
			if oldest.Y >= newest.Y {
				t.Fatalf("刻度应与对话同序：最早一轮应在上方，最早 y=%.1f，最新 y=%.1f", oldest.Y, newest.Y)
			}
			if step := (newest.Y - oldest.Y) / 5; step < 14 || step > 22 {
				t.Fatalf("刻度间距应紧凑，实际每条 %.1f 像素", step)
			}
			composer, ok := tt.Find("聊天输入框")
			if !ok {
				t.Fatal("找不到聊天输入框")
			}
			if math.Abs(float64(rail.Y-chatHeaderHeight)) > 0.5 || rail.Y+rail.H > composer.Y+0.5 {
				t.Fatalf("刻度栏应位于标题栏与输入框之间：%v，输入框 y=%.1f", rail, composer.Y)
			}
			groupCenter := (oldest.Y + newest.Y + newest.H) / 2
			railCenter := rail.Y + rail.H/2
			if math.Abs(float64(groupCenter-railCenter)) > 12 {
				t.Fatalf("刻度组应垂直居中：刻度中心 %.1f，刻度栏中心 %.1f", groupCenter, railCenter)
			}

			wantActive := uitest.RGBOf(uikit.Theme(dark).Text, dark)
			assertTick := func(what string, r ui.Rect, wantDark bool) {
				t.Helper()
				got := uitest.ColorAt(tt.Image(), int(r.X+r.W/2), int(r.Y+r.H/2))
				if wantDark && !nearChatRGB(got, wantActive) {
					t.Fatalf("%s 应为深色 %v，实际 %v", what, wantActive, got)
				}
				if !wantDark && nearChatRGB(got, wantActive) {
					t.Fatalf("%s 不应为深色：%v", what, got)
				}
			}
			assertTick("滚动到底部时的最新一轮刻度", newest, true)
			assertTick("滚动到底部时的最早一轮刻度", oldest, false)

			clickRailTurn(t, tt, 6, 0, 0)
			tt.Frame()
			if y := m.feed.scroll.Y(); y > 2 {
				t.Fatalf("点击最早一轮刻度后应滚到顶部，实际 y=%.1f", y)
			}
			assertTick("滚动到顶部时的最早一轮刻度", oldest, true)
			assertTick("滚动到顶部时的最新一轮刻度", newest, false)

			clickRailTurn(t, tt, 6, 5, 0)
			tt.Frame()
			if maxY := m.feed.scroll.MaxY(); m.feed.scroll.Y() < maxY-2 {
				t.Fatalf("点击最新一轮刻度后应滚到底部，实际 y=%.1f / %.1f", m.feed.scroll.Y(), maxY)
			}
			assertTick("再次滚动到底部时的最新一轮刻度", newest, true)
			uitest.CheckClean(t, tt)
		})
	}
}

// 刻度线只有 3 像素高，用户点击时很容易偏离线的中心；
// 整条刻度栏在纵向不应有「点了没反应」的死区，轻微偏离也应落到最近的轮次。
func TestTurnRailClickTolerance(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	var turns []*Turn
	for i := 0; i < 6; i++ {
		turn := NewTurn(fmt.Sprintf("t%d", i), fmt.Sprintf("第%d轮提问", i+1))
		turn.Final.Set(strings.Repeat("这是一段回答内容，用来把对话撑高以便滚动。", 12) + fmt.Sprintf("第%d轮结束", i+1))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	m.Current().Turns.Set(turns)

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	oldest, ok := tt.Find("轮次 1：第1轮提问")
	if !ok {
		t.Fatal("找不到最早一轮的刻度")
	}
	second, ok := tt.Find("轮次 2：第2轮提问")
	if !ok {
		t.Fatal("找不到第二轮刻度")
	}
	if oldest.H < 16 || oldest.Y+oldest.H != second.Y {
		t.Fatalf("刻度点击行应至少 16 像素且首尾相接，无点击死区：第 1 行 %v，第 2 行 %v", oldest, second)
	}

	maxY := m.feed.scroll.MaxY()
	if maxY <= 2 {
		t.Fatalf("对话应可滚动，实际 maxY=%.1f", maxY)
	}

	// 先滚到底部，再点在刻度组上方或偏离线中心的位置：都应落到第一轮。
	for _, dy := range []float32{-60, -8, 8} {
		clickRailTurn(t, tt, 6, 5, 0)
		tt.Frame()
		clickRailTurn(t, tt, 6, 0, dy)
		tt.Frame()
		if got := m.feed.scroll.Y(); got > 2 {
			t.Fatalf("偏离第一轮刻度 %v 像素点击后未跳到顶部：y=%.1f", dy, got)
		}
	}

	// 点在两行交界下方一点，应落到第二轮，而不是毫无反应。
	clickRailTurn(t, tt, 6, 5, 0)
	tt.Frame()
	clickRailTurn(t, tt, 6, 1, -turnRailRowHeight/2+2)
	tt.Frame()
	if got := m.feed.scroll.Y(); got >= maxY-2 || got <= 2 {
		t.Fatalf("点击第二轮刻度交界处未跳转：y=%.1f / %.1f", got, maxY)
	}

	// 按下后指针轻微移动再抬起，仍应触发最近一轮的跳转。
	clickRailTurn(t, tt, 6, 5, 0)
	tt.Frame()
	rail, _ := tt.Find("对话轮次刻度")
	start := ui.Point{X: rail.X + rail.W/2, Y: oldest.Y + oldest.H/2 - 4}
	end := ui.Point{X: rail.X + rail.W/2, Y: oldest.Y + oldest.H/2 + 4}
	tt.PressButton(start, 0, 1)
	tt.MoveTo(end)
	tt.ReleaseButton(end, 0)
	tt.Frame()
	if got := m.feed.scroll.Y(); got > 2 {
		t.Fatalf("按下后轻微移动抬起未跳转：y=%.1f", got)
	}

	// 按下瞬间就应跳转，即使随后的抬起事件被手势吞掉也不受影响。
	clickRailTurn(t, tt, 6, 5, 0)
	tt.Frame()
	tt.PressButton(ui.Point{X: start.X, Y: oldest.Y + oldest.H/2}, 0, 1)
	tt.Frame()
	if got := m.feed.scroll.Y(); got > 2 {
		t.Fatalf("按下时未立即跳转：y=%.1f", got)
	}
	tt.ReleaseButton(ui.Point{X: start.X, Y: oldest.Y + oldest.H/2}, 0)
	tt.Frame()
	uitest.CheckClean(t, tt)
}

// 只有两个刻度且对话内容全部放得下时没有滚动空间，
// 点击第一条也应把高亮移到点击的刻度上。
func TestTurnRailTwoShortTurns(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	turns := []*Turn{NewTurn("t0", "第1轮提问"), NewTurn("t1", "第2轮提问")}
	turns[0].Final.Set("短回答一")
	turns[0].Status.Set(TurnCompleted)
	turns[1].Final.Set("短回答二")
	turns[1].Status.Set(TurnCompleted)
	m.Current().Turns.Set(turns)

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if maxY := m.feed.scroll.MaxY(); maxY > 1 {
		t.Fatalf("此场景应无滚动空间，实际 maxY=%.1f", maxY)
	}

	first, ok := tt.Find("轮次 1：第1轮提问")
	if !ok {
		t.Fatal("找不到第一条刻度")
	}
	second, ok := tt.Find("轮次 2：第2轮提问")
	if !ok {
		t.Fatal("找不到第二条刻度")
	}
	wantDark := uitest.RGBOf(uikit.Theme(false).Text, false)
	assertLine := func(what string, r ui.Rect, dark bool) {
		t.Helper()
		got := uitest.ColorAt(tt.Image(), int(r.X+r.W/2), int(r.Y+r.H/2))
		if dark && !nearChatRGB(got, wantDark) {
			t.Fatalf("%s 应为深色 %v，实际 %v", what, wantDark, got)
		}
		if !dark && nearChatRGB(got, wantDark) {
			t.Fatalf("%s 不应为深色：%v", what, got)
		}
	}

	assertLine("初始第二条刻度", second, true)
	clickRailTurn(t, tt, 2, 0, 0)
	tt.Frame()
	assertLine("点击第一条刻度后第一条", first, true)
	assertLine("点击第一条刻度后第二条", second, false)

	clickRailTurn(t, tt, 2, 1, 0)
	tt.Frame()
	assertLine("点击第二条刻度后第一条", first, false)
	assertLine("点击第二条刻度后第二条", second, true)
	uitest.CheckClean(t, tt)
}

// 各轮高度差别很大时，高亮应跟着点击/滚动到的实际轮次走，
// 而不是按滚动比例估算落到相邻刻度。
func TestTurnRailActiveMatchesUnevenTurns(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	var turns []*Turn
	for i := 0; i < 6; i++ {
		turn := NewTurn(fmt.Sprintf("t%d", i), fmt.Sprintf("第%d轮提问", i+1))
		count := 2
		if i < 4 {
			count = 12
		}
		turn.Final.Set(strings.Repeat("这是一段回答内容，用来把对话撑高以便滚动。", count))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	m.Current().Turns.Set(turns)

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	for i := 0; i < 4; i++ {
		clickRailTurn(t, tt, 6, i, 0)
		tt.Frame()
		first, _ := m.feed.list.Visible()
		if first != i {
			t.Fatalf("点击第 %d 个刻度后首个可见轮次应为 %d，实际 %d", i, i, first)
		}
		if active := railActiveIndex(m, m.feed); active != i {
			t.Fatalf("点击第 %d 个刻度后高亮应为 %d，实际 %d", i, i, active)
		}
	}
	uitest.CheckClean(t, tt)
}

// 滚到底部后点击倒数第二个刻度：即使最后一轮很长且随后继续增长，
// 也应跳到倒数第二轮并停在那里，不被末尾跟随拉回底部。
func TestTurnRailSecondLastTickStaysPut(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	var turns []*Turn
	for i := 0; i < 6; i++ {
		turn := NewTurn(fmt.Sprintf("t%d", i), fmt.Sprintf("第%d轮提问", i+1))
		count := 6
		if i == 5 {
			count = 30
		}
		turn.Final.Set(strings.Repeat("这是一段回答内容，用来把对话撑高以便滚动。", count))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	m.Current().Turns.Set(turns)

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	maxY := m.feed.scroll.MaxY()
	if got := m.feed.scroll.Y(); got < maxY-2 {
		t.Fatalf("对话应初始停在底部：y=%.1f / %.1f", got, maxY)
	}

	// 先悬停倒数第二个刻度，再略微偏离中心按下、移动、抬起。
	rail, ok := tt.Find("对话轮次刻度")
	if !ok {
		t.Fatal("找不到对话轮次刻度")
	}
	y := (rail.H-6*turnRailRowHeight)/2 + 4*turnRailRowHeight + turnRailRowHeight/2
	at := ui.Point{X: rail.X + rail.W/2, Y: rail.Y + y}
	tt.MoveTo(at)
	tt.Frame()
	tt.PressButton(ui.Point{X: at.X, Y: at.Y - 4}, 0, 1)
	tt.MoveTo(ui.Point{X: at.X, Y: at.Y + 4})
	tt.ReleaseButton(ui.Point{X: at.X, Y: at.Y + 4}, 0)
	tt.Frame()

	got := m.feed.scroll.Y()
	if got > maxY-100 {
		t.Fatalf("点击倒数第二个刻度后未向上跳转：y=%.1f / %.1f", got, maxY)
	}
	if active := railActiveIndex(m, m.feed); active != 4 {
		t.Fatalf("跳转后应高亮倒数第二轮，实际 %d", active)
	}

	// 最后一条继续增长时，视图应留在当前位置而不是被拉回底部。
	turns[5].Final.Set(turns[5].Final.Get() + strings.Repeat("更多回答内容。", 40))
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if y, max := m.feed.scroll.Y(), m.feed.scroll.MaxY(); y > max-100 {
		t.Fatalf("末尾内容增长后不应被拉回底部：%.1f -> %.1f（maxY=%.1f）", got, y, max)
	}
	uitest.CheckClean(t, tt)
}

// clickRailTurn 在刻度栏中第 index 轮的中心点击，dy 为纵向偏移。
func clickRailTurn(t *testing.T, tt *ui.Tester, count, index int, dy float32) {
	t.Helper()
	rail, ok := tt.Find("对话轮次刻度")
	if !ok {
		t.Fatal("找不到对话轮次刻度")
	}
	y := (rail.H-float32(count)*turnRailRowHeight)/2 +
		float32(index)*turnRailRowHeight + turnRailRowHeight/2 + dy
	tt.ClickAt(ui.Point{X: rail.X + rail.W/2, Y: rail.Y + y})
}
