package chat

import (
	"fmt"
	"image/color"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uikit"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// 轮次列表应限制在输入框上方并在其中滚动，不能把标题栏顶掉、把输入框挤出窗口。
func TestChatFeedFitsWindowAndScrollsToOlderTurns(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	sess := m.Current()
	var turns []*Turn
	for i := 0; i < 6; i++ {
		turn := NewTurn(fmt.Sprintf("t%d", i), fmt.Sprintf("问题 %d", i))
		turn.Final.Set(fmt.Sprintf("回答 %d：这是一段比较长的内容，用来撑高消息，检查列表是否会在固定窗口内滚动。", i))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	sess.Turns.Set(turns)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	composer, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	if composer.Y < 0 || composer.Y+composer.H > 700 {
		t.Fatalf("聊天输入框应在窗口内，实际 %+v", composer)
	}
	lastReply := "回答 5：这是一段比较长的内容，用来撑高消息，检查列表是否会在固定窗口内滚动。"
	last, ok := tt.Find(lastReply)
	if !ok || last.Y < 0 || last.Y+last.H > composer.Y {
		t.Fatalf("最后一条回答应显示在输入框上方，实际 %+v（找到=%v）", last, ok)
	}

	tt.Scroll(ui.Point{X: 450, Y: 300}, 0, -5000)
	tt.Frame()
	first, ok := tt.Find("问题 0")
	if !ok {
		t.Fatalf("向上滚动后应显示第一条提问，当前文本：%v", tt.Texts())
	}
	title, ok := tt.Find("新对话")
	if !ok {
		t.Fatal("找不到会话标题")
	}
	if first.Y < title.Y+title.H {
		t.Fatalf("第一条提问不应与标题栏重叠：标题 %+v，提问 %+v", title, first)
	}
	if first.Y+first.H > composer.Y {
		t.Fatalf("第一条提问应在输入框上方：提问 %+v，输入框 %+v", first, composer)
	}
	uitest.CheckClean(t, tt)
}

// 对话列与输入框共用中间栏，左右边缘对齐并随中间栏伸展；窄窗口下也要保持一致。
func TestChatColumnAlignsWithComposer(t *testing.T) {
	for _, width := range []float32{1200, 600} {
		t.Run(fmt.Sprintf("width-%d", int(width)), func(t *testing.T) {
			m := NewModel(Deps{Paths: testPaths(t)})
			sess := m.Current()
			turn := NewTurn("t0", "问题 0")
			turn.Final.Set("回答 0")
			turn.Status.Set(TurnCompleted)
			sess.Turns.Set([]*Turn{turn})

			tt := ui.NewTesterWith(mountChat(m), width, 700, ui.TesterOptions{})
			defer tt.Close()
			tt.Frame()

			composer, ok := tt.Find("聊天输入框")
			if !ok {
				t.Fatal("找不到聊天输入框")
			}
			turnBox, ok := tt.Find("对话轮次")
			if !ok {
				t.Fatal("找不到对话轮次")
			}
			if diff := turnBox.X - composer.X; diff > 0.5 || diff < -0.5 {
				t.Fatalf("对话列与输入框左边缘未对齐：轮次 %+v，输入框 %+v", turnBox, composer)
			}
			turnRight, composerRight := turnBox.X+turnBox.W, composer.X+composer.W
			if diff := turnRight - composerRight; diff > 0.5 || diff < -0.5 {
				t.Fatalf("对话列与输入框右边缘未对齐：轮次右 %v，输入框右 %v", turnRight, composerRight)
			}
			if width == 1200 {
				if composer.X > chatColumnGutter+0.5 {
					t.Fatalf("输入框左侧应只留 %.0f 像素，实际 x=%v", chatColumnGutter, composer.X)
				}
				if gap := width - (composer.X + composer.W); gap < chatColumnGutter-0.5 || gap > chatColumnGutter+0.5 {
					t.Fatalf("输入框右侧应只留 %.0f 像素，实际 %.1f", chatColumnGutter, gap)
				}
			}
			uitest.CheckClean(t, tt)
		})
	}
}

// 一轮内的提问和回答保持紧凑；相邻两轮之间则要有明显更大的空白。
func TestChatTurnSpacingSeparatesTurns(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	sess := m.Current()
	prompts := []string{"第一轮的提问", "第二轮的提问"}
	turns := make([]*Turn, 0, len(prompts))
	for i, prompt := range prompts {
		turn := NewTurn(fmt.Sprintf("spacing-%d", i), prompt)
		turn.Started = time.Date(2026, 12, 20, 15, 58, 0, 0, time.Local)
		turn.Final.Set(fmt.Sprintf("第%d轮的回答", i+1))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	sess.Turns.Set(turns)

	tt := ui.NewTesterWith(mountChat(m), 1000, 800, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	promptBar, ok := tt.Find("提问操作栏")
	if !ok {
		t.Fatal("找不到第一轮的提问操作栏")
	}
	avatar, ok := tt.Find("Ark 头像")
	if !ok {
		t.Fatal("找不到第一轮的 Ark 头像")
	}
	answerBar, ok := tt.Find("回答操作栏")
	if !ok {
		t.Fatal("找不到第一轮的回答操作栏")
	}
	nextPrompt, ok := tt.Find(prompts[1])
	if !ok {
		t.Fatal("找不到第二轮的提问")
	}

	withinTurn := avatar.Y - (promptBar.Y + promptBar.H)
	betweenTurns := nextPrompt.Y - (answerBar.Y + answerBar.H)
	if math.Abs(float64(withinTurn-turnInnerGap)) > 0.5 {
		t.Fatalf("同一轮提问与回答的间距应为 %.1f，实际 %.1f", turnInnerGap, withinTurn)
	}
	if math.Abs(float64(betweenTurns-turnGap)) > 0.5 {
		t.Fatalf("两轮问答之间的间距应为 %.1f，实际 %.1f", turnGap, betweenTurns)
	}
	if betweenTurns < withinTurn*3 {
		t.Fatalf("轮次间距应明显大于轮内间距：轮内 %.1f，轮间 %.1f", withinTurn, betweenTurns)
	}
	uitest.CheckClean(t, tt)
}

// 空草稿时发送按钮禁用，点击不会产生空消息；输入内容后按钮恢复可用。
func TestSendDisabledWhileDraftEmpty(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	_ = tt.Click("发送")
	if turns := m.Current().Turns.Peek(); len(turns) != 0 {
		t.Fatalf("空草稿时点击发送不应新增轮次：%v", turns)
	}

	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("你好")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("输入内容后应能发送：%v", err)
	}
	if turns := m.Current().Turns.Peek(); len(turns) != 1 {
		t.Fatalf("发送后应新增一轮对话，实际 %d 轮", len(turns))
	}
	uitest.CheckClean(t, tt)
}

// 空白新会话的欢迎区和输入框应收窄居中，输入框比已有对话时更高。
func TestEmptyChatComposerIsCenteredAndTaller(t *testing.T) {
	const windowWidth, windowHeight float32 = 1400, 800
	m := NewModel(Deps{Paths: testPaths(t)})
	tt := ui.NewTesterWith(mountChat(m), windowWidth, windowHeight, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	composer, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	if composer.W != emptyChatColumnWidth {
		t.Fatalf("新对话输入框宽度应为 %v，实际 %v", emptyChatColumnWidth, composer.W)
	}
	if center := composer.X + composer.W/2; center < windowWidth/2-0.5 || center > windowWidth/2+0.5 {
		t.Fatalf("新对话输入框应水平居中：中心 %.1f，窗口中心 %.1f", center, windowWidth/2)
	}
	if composer.H < emptyChatComposerMinHeight {
		t.Fatalf("新对话输入框高度应至少为 %v，实际 %v", emptyChatComposerMinHeight, composer.H)
	}
	uitest.CheckClean(t, tt)
}

// 输入框底部工具行应贴在输入框下缘，默认高度多出的空间留给输入区。
func TestComposerToolbarSticksToBottom(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	composer, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	attach, ok := tt.Find("添加照片")
	if !ok {
		t.Fatal("找不到添加照片按钮")
	}
	area, ok := tt.Find("问点什么")
	if !ok {
		t.Fatal("找不到输入区")
	}
	// 工具行底部与输入框下缘只差外层下边距 10。
	if gap := (composer.Y + composer.H) - (attach.Y + attach.H); gap < 8 || gap > 14 {
		t.Fatalf("工具行应贴近输入框底部：下缘距离 %.1f，输入框 %+v，按钮 %+v", gap, composer, attach)
	}
	if area.Y+area.H > attach.Y+1 {
		t.Fatalf("输入区应占据工具行上方的剩余空间：输入区 %+v，按钮 %+v", area, attach)
	}
	uitest.CheckClean(t, tt)
}

// 输入框上边缘可上下拖动调整高度，双击恢复自动伸缩；拖动受最小高度约束。
func TestComposerResizeHandleAdjustsHeight(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	turn := NewTurn("resize-1", "问题 0")
	turn.Final.Set("回答 0")
	turn.Status.Set(TurnCompleted)
	m.Current().Turns.Set([]*Turn{turn})
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	composer, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	area, ok := tt.Find("问点什么")
	if !ok {
		t.Fatal("找不到输入区")
	}
	handle, ok := tt.Find("调整输入框高度")
	if !ok {
		t.Fatal("找不到输入框高度拖动条")
	}
	from := ui.Point{X: handle.X + handle.W/2, Y: handle.Y + handle.H/2}
	tt.Drag(from, ui.Point{X: from.X, Y: from.Y - 80})
	tt.Frame()

	grown, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("拖动后找不到聊天输入框")
	}
	if grown.H < composer.H+70 {
		t.Fatalf("向上拖动后输入框应变高：拖动前 %.1f，拖动后 %.1f", composer.H, grown.H)
	}
	if math.Abs(float64((grown.Y+grown.H)-(composer.Y+composer.H))) > 1 {
		t.Fatalf("输入框底边应保持贴底：拖动前 %v，拖动后 %v", composer.Y+composer.H, grown.Y+grown.H)
	}
	grownArea, ok := tt.Find("问点什么")
	if !ok {
		t.Fatal("拖动后找不到输入区")
	}
	if grownArea.H < area.H+50 {
		t.Fatalf("拖动变高后输入区应跟着变高：拖动前 %.1f，拖动后 %.1f", area.H, grownArea.H)
	}

	// 双击上边缘恢复按内容自动伸缩。
	handle, ok = tt.Find("调整输入框高度")
	if !ok {
		t.Fatal("拖动后找不到输入框高度拖动条")
	}
	p := ui.Point{X: handle.X + handle.W/2, Y: handle.Y + handle.H/2}
	tt.PressButton(p, 0, 2)
	tt.ReleaseButton(p, 0)
	tt.Frame()
	reset, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("双击后找不到聊天输入框")
	}
	if math.Abs(float64(reset.H-composer.H)) > 1 {
		t.Fatalf("双击应恢复默认高度：期望 %.1f，实际 %.1f", composer.H, reset.H)
	}

	// 向下拖到低于最小高度时停在下限。
	handle, ok = tt.Find("调整输入框高度")
	if !ok {
		t.Fatal("恢复后找不到输入框高度拖动条")
	}
	from = ui.Point{X: handle.X + handle.W/2, Y: handle.Y + handle.H/2}
	tt.Drag(from, ui.Point{X: from.X, Y: from.Y + 400})
	tt.Frame()
	shrunk, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("拖动后找不到聊天输入框")
	}
	if math.Abs(float64(shrunk.H-minComposerHeight)) > 1 {
		t.Fatalf("输入框高度应限制在下限 %.0f，实际 %.1f", minComposerHeight, shrunk.H)
	}
	uitest.CheckClean(t, tt)
}

// 用户提问气泡用浅琥珀底 + 正文色文字，不用实心强调色，避免长对话里出现大面积色块。
func TestUserBubbleUsesSoftAccentAndTextColor(t *testing.T) {
	prompt := "这是一条用户提问"
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			m := NewModel(Deps{Paths: testPaths(t)})
			turn := NewTurn("bubble-1", prompt)
			turn.Final.Set("回答")
			turn.Status.Set(TurnCompleted)
			m.Current().Turns.Set([]*Turn{turn})

			tt := ui.NewTesterWith(mountChat(m), 1000, 800, ui.TesterOptions{Dark: dark})
			defer tt.Close()
			tt.Frame()

			bubble, ok := tt.Find(prompt)
			if !ok {
				t.Fatal("找不到用户提问气泡")
			}
			img := tt.Image()
			wantBg := uitest.RGBOf(uikit.SoftBg, dark)
			wantText := uitest.RGBOf(uikit.Theme(dark).Text, dark)
			gotBg := uitest.ColorAt(img, int(bubble.X+20), int(bubble.Y+4))
			if !nearChatRGB(gotBg, wantBg) {
				t.Fatalf("提问气泡底色应为 %v，实际 %v", wantBg, gotBg)
			}
			// 气泡内应能取到正文色文字像素，而不是实心琥珀底上的反白文字。
			foundText := false
			for y := int(bubble.Y) + 8; y < int(bubble.Y+bubble.H)-8 && !foundText; y++ {
				for x := int(bubble.X) + 12; x < int(bubble.X+bubble.W)-12; x++ {
					if nearChatRGB(uitest.ColorAt(img, x, y), wantText) {
						foundText = true
						break
					}
				}
			}
			if !foundText {
				t.Fatalf("提问气泡内应使用正文色文字 %v", wantText)
			}
			uitest.CheckClean(t, tt)
		})
	}
}

func nearChatRGB(got, want color.RGBA) bool {
	d := func(a, b uint8) int {
		v := int(a) - int(b)
		if v < 0 {
			return -v
		}
		return v
	}
	return got.A == want.A && d(got.R, want.R) <= 2 && d(got.G, want.G) <= 2 && d(got.B, want.B) <= 2
}
