package chat

import (
	"fmt"
	"image"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uitest"
)

func scrollbarTestModel(t *testing.T, turns int) *Model {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	sess := m.Current()
	list := make([]*Turn, 0, turns)
	for i := 0; i < turns; i++ {
		turn := NewTurn(fmt.Sprintf("s%d", i), fmt.Sprintf("问题 %d：帮我看一下这些照片是在哪里拍的。", i))
		turn.Final.Set("回答：这是一段比较长的内容，用来撑高消息，检查滚动条的位置、长度和颜色是否安静。")
		turn.Status.Set(TurnCompleted)
		list = append(list, turn)
	}
	sess.Turns.Set(list)
	return m
}

type scrollbarBounds struct {
	minX, minY, maxX, maxY int
	count                  int
}

// visibleScrollbarBounds 在 right 左侧的画面留白里找滚动条像素。那里只有滚动条，
// 所以与同侧留白底色不同的像素就是它的可见部分。
func visibleScrollbarBounds(img *image.RGBA, right, top, bottom int) scrollbarBounds {
	b := scrollbarBounds{minX: right, minY: bottom}
	const band = 28
	h := img.Bounds().Dy()
	for y := top; y < bottom && y < h; y++ {
		bg := img.RGBAAt(right-band, y)
		for x := right - band; x < right; x++ {
			c := img.RGBAAt(x, y)
			diff := max(absDiff(int(c.R), int(bg.R)), max(absDiff(int(c.G), int(bg.G)), absDiff(int(c.B), int(bg.B))))
			if diff <= 2 {
				continue
			}
			b.count++
			b.minX, b.minY = min(b.minX, x), min(b.minY, y)
			b.maxX, b.maxY = max(b.maxX, x), max(b.maxY, y)
		}
	}
	return b
}

func absDiff(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}

// 滚动条应贴住主面板右缘，视觉宽度保持 6，且即便内容只超出一点，
// 滑块也不超过可视高度的 45% 左右，免得又变成长长的分隔线。
func TestChatScrollbarPinnedToPaneEdgeAndCapped(t *testing.T) {
	for _, width := range []float32{1200, 600} {
		t.Run(fmt.Sprintf("width-%d", int(width)), func(t *testing.T) {
			tt := ui.NewTesterWith(mountChat(scrollbarTestModel(t, 6)), width, 700, ui.TesterOptions{
				Preferences: ui.Preferences{AlwaysShowScrollbars: true},
			})
			defer tt.Close()
			tt.Frame()

			composer, ok := tt.Find("聊天输入框")
			if !ok {
				t.Fatal("找不到聊天输入框")
			}
			img := tt.Image()
			right := img.Bounds().Dx()
			b := visibleScrollbarBounds(img, right, int(chatHeaderHeight)+12, int(composer.Y))
			if b.count == 0 {
				t.Fatal("内容溢出时应显示滚动条")
			}
			if barWidth := b.maxX - b.minX + 1; barWidth < 5 || barWidth > 8 {
				t.Fatalf("滚动条视觉宽度应保持 6 左右，实际 %d", barWidth)
			}
			if gap := right - 1 - b.maxX; gap < 12 || gap > 18 {
				t.Fatalf("滚动条应与窗口右缘留出 12–18 像素，实际 %d", gap)
			}
			contentRight := composer.X + composer.W
			if float32(b.minX) < contentRight+8 {
				t.Fatalf("滚动条应脱离正文列，移到主面板右缘：滚动条左缘 %d，正文列右缘 %v", b.minX, contentRight)
			}
			viewHeight := composer.Y - chatHeaderHeight
			barHeight := float32(b.maxY - b.minY + 1)
			if barHeight > 0.47*viewHeight {
				t.Fatalf("滑块过长，仍像分隔线：%v / 可视高度 %v", barHeight, viewHeight)
			}
			if barHeight < 0.30*viewHeight {
				t.Fatalf("滑块过短，不再像可拖动的抓手：%v / 可视高度 %v", barHeight, viewHeight)
			}
			uitest.CheckClean(t, tt)
		})
	}
}

// 默认外观下，滚动条静止时隐藏，指针进入列表任何位置（包括右侧留白）才出现，
// 离开列表后再次隐藏。这样不用加可见轨道，滚动条也不会常驻抢视线。
func TestChatScrollbarFollowsPointerAcrossFullPane(t *testing.T) {
	tt := ui.NewTesterWith(mountChat(scrollbarTestModel(t, 6)), 1200, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	composer, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	scanTop := int(chatHeaderHeight) + 12
	right := tt.Image().Bounds().Dx()
	if b := visibleScrollbarBounds(tt.Image(), right, scanTop, int(composer.Y)); b.count != 0 {
		t.Fatal("没有悬停或滚动时不应显示滚动条")
	}

	// 500 在正文列（1200 宽窗口中居中，左右各到 1000）之外；
	// 列表铺满主面板后，移到这段留白也应能让滚动条出现。
	tt.MoveTo(ui.Point{X: 1100, Y: 300})
	tt.Frame()
	if b := visibleScrollbarBounds(tt.Image(), right, scanTop, int(composer.Y)); b.count == 0 {
		t.Fatal("指针位于主面板右侧留白时，应显示列表的滚动条")
	}

	tt.MoveTo(ui.Point{X: 600, Y: 20})
	tt.Frame()
	if b := visibleScrollbarBounds(tt.Image(), right, scanTop, int(composer.Y)); b.count != 0 {
		t.Fatal("指针离开列表后，滚动条应隐藏")
	}
	uitest.CheckClean(t, tt)
}

// 右上角的侧栏入口应是 28 像素见方的按钮，其图标中心与下方滚动条的中心
// 在同一条垂直轴线上；侧栏展开、主面板变窄后也要保持对齐。
func TestSidebarToggleAlignsWithChatScrollbar(t *testing.T) {
	m := scrollbarTestModel(t, 6)
	m.Current().Files.Set([]*GeneratedFile{
		fileSidebarTestFile("file-a", "a.txt", "/tmp/a.txt", "文件内容"),
	})
	tt := ui.NewTesterWith(mountChat(m), 1200, 700, ui.TesterOptions{
		Preferences: ui.Preferences{AlwaysShowScrollbars: true},
	})
	defer tt.Close()
	tt.Frame()

	check := func(toggleLabel string) {
		t.Helper()
		header, ok := tt.Find("对话标题栏")
		if !ok {
			t.Fatal("找不到对话标题栏")
		}
		toggle, ok := tt.Find(toggleLabel)
		if !ok {
			t.Fatalf("找不到「%s」按钮", toggleLabel)
		}
		if toggle.W != 28 || toggle.H != 28 {
			t.Fatalf("侧栏入口应为 28×28 的方形按钮，实际 %v×%v", toggle.W, toggle.H)
		}
		if inset := header.X + header.W - toggle.X - toggle.W; inset != 4 {
			t.Fatalf("侧栏入口右侧应留 4 像素，实际 %v", inset)
		}
		composer, ok := tt.Find("聊天输入框")
		if !ok {
			t.Fatal("找不到聊天输入框")
		}
		right := int(header.X + header.W)
		b := visibleScrollbarBounds(tt.Image(), right, int(chatHeaderHeight)+12, int(composer.Y))
		if b.count == 0 {
			t.Fatal("内容溢出时应显示滚动条")
		}
		toggleCenter := toggle.X + toggle.W/2
		barCenter := (float32(b.minX) + float32(b.maxX+1)) / 2
		if diff := barCenter - toggleCenter; diff < -1 || diff > 1 {
			t.Fatalf("侧栏入口与滚动条没有对齐：按钮中心 %.1f，滚动条中心 %.1f", toggleCenter, barCenter)
		}
	}

	check("打开侧栏")
	if err := tt.Click("打开侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	check("收起侧栏")
	uitest.CheckClean(t, tt)
}
