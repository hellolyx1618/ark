package chat

import (
	"fmt"
	"math"
	"strings"
	"testing"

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
			for _, node := range tt.Access().Nodes {
				if node.Label == "对话轮次刻度" {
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

			if err := tt.Click("轮次 1：第1轮提问"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if y := m.feed.scroll.Y(); y > 2 {
				t.Fatalf("点击最早一轮刻度后应滚到顶部，实际 y=%.1f", y)
			}
			assertTick("滚动到顶部时的最早一轮刻度", oldest, true)
			assertTick("滚动到顶部时的最新一轮刻度", newest, false)

			if err := tt.Click("轮次 6：第6轮提问"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if maxY := m.feed.scroll.MaxY(); m.feed.scroll.Y() < maxY-2 {
				t.Fatalf("点击最新一轮刻度后应滚到底部，实际 y=%.1f / %.1f", m.feed.scroll.Y(), maxY)
			}
			assertTick("再次滚动到底部时的最新一轮刻度", newest, true)
			uitest.CheckClean(t, tt)
		})
	}
}
