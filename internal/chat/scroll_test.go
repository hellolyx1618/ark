package chat

import (
	"context"
	"fmt"
	"image"
	"iter"
	"slices"
	"strings"
	"testing"
)

import (
	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"
	"github.com/hellolyx1618/ark/internal/agent"
	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// pausingChatRunner 在 first 之后停住，等测试操作完滚动再放行 rest。
type pausingChatRunner struct {
	first   []aguiev.Event
	rest    []aguiev.Event
	release chan struct{}
}

func (r *pausingChatRunner) Run(ctx context.Context, _ agent.RunInput) iter.Seq2[aguiev.Event, error] {
	return func(yield func(aguiev.Event, error) bool) {
		for _, ev := range r.first {
			if !yield(ev, nil) {
				return
			}
		}
		select {
		case <-r.release:
		case <-ctx.Done():
			return
		}
		for _, ev := range r.rest {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

// 流式增长时用户向上翻看历史，后续内容不能把视图重新拽回底部。
func TestStreamingDoesNotYankScrolledUpView(t *testing.T) {
	var first strings.Builder
	for i := range 40 {
		fmt.Fprintf(&first, "第一段第 %d 行，用来把对话撑高。\n\n", i)
	}
	first.WriteString("第一段结束")
	var rest strings.Builder
	for i := range 10 {
		fmt.Fprintf(&rest, "尾段第 %d 行。\n\n", i)
	}
	rest.WriteString("尾段结束")

	release := make(chan struct{})
	runner := &pausingChatRunner{
		release: release,
		first: []aguiev.Event{
			agentagui.NewSessionMetaEvent(agentagui.SessionMeta{SessionID: "session-1", Title: "流式滚动"}),
			aguiev.NewRunStartedEvent("session-1", "run-1"),
			aguiev.NewTextMessageStartEvent("msg-1", aguiev.WithRole("assistant")),
			aguiev.NewTextMessageContentEvent("msg-1", first.String()),
		},
		rest: []aguiev.Event{
			aguiev.NewTextMessageContentEvent("msg-1", rest.String()),
			aguiev.NewTextMessageEndEvent("msg-1"),
			aguiev.NewRunFinishedEventWithOptions("session-1", "run-1", aguiev.WithSuccessOutcome()),
		},
	}

	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})
	sess := m.Current()
	turns := make([]*Turn, 0, 6)
	for i := range 6 {
		turn := NewTurn(fmt.Sprintf("old-%d", i), fmt.Sprintf("问题 %d", i))
		turn.Final.Set(fmt.Sprintf("回答 %d：这是一段比较长的旧内容，用来让列表可以滚动。", i))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	sess.Turns.Set(turns)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("流式输出测试")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	lastTurn := func() *Turn {
		list := sess.Turns.Peek()
		if len(list) == 0 {
			return nil
		}
		return list[len(list)-1]
	}
	uitest.WaitUntil(t, tt, func() bool {
		turn := lastTurn()
		return turn != nil && strings.Contains(turn.Final.Peek(), "第一段结束")
	})
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("第一段结束") })

	// 向上翻到最早的一轮，模拟用户在流式输出期间查看历史。
	tt.Scroll(ui.Point{X: 450, Y: 300}, 0, -100000)
	tt.Frame()
	before, ok := tt.Find("问题 0")
	if !ok {
		t.Fatalf("向上滚动后应看到最早一轮，当前文本：%v", tt.Texts())
	}

	close(release)
	uitest.WaitUntil(t, tt, func() bool {
		turn := lastTurn()
		return turn != nil && turn.Status.Peek() == TurnCompleted
	})

	after, ok := tt.Find("问题 0")
	if !ok {
		t.Fatalf("后续内容到达后视图被拽回底部，最早一轮已不可见")
	}
	if after.Y != before.Y {
		t.Fatalf("后续内容到达后历史位置移动：%v -> %v", before.Y, after.Y)
	}
	uitest.CheckClean(t, tt)
}

func scrollbarTestModel(t *testing.T, turns int) *Model {
	m := NewModel(Deps{Paths: testPaths(t)})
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
			if gap := right - 1 - b.maxX; gap < 1 || gap > 4 {
				t.Fatalf("滚动条应贴近窗口右缘，只留约 2 像素，实际 %d", gap)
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
			if barHeight < 0.28*viewHeight {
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

	// 指针进入铺满中间栏的列表时应显示滚动条。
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

// 输入框内容超出可见行数出现滚动条时，滑块应贴着输入框右缘，
// 而不是停在正文列右侧留白里，离边框还有十几像素。
func TestComposerScrollbarHugsComposerEdge(t *testing.T) {
	for _, empty := range []bool{false, true} {
		name := "chat"
		if empty {
			name = "empty"
		}
		t.Run(name, func(t *testing.T) {
			m := NewModel(Deps{Paths: testPaths(t)})
			if !empty {
				turn := NewTurn("t0", "问题 0")
				turn.Final.Set("回答 0")
				turn.Status.Set(TurnCompleted)
				m.Current().Turns.Set([]*Turn{turn})
			}
			m.Draft.Set(strings.Repeat("输入框里的一段多行文本，用来撑高内容并显示滚动条。\n", 12))

			tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
			defer tt.Close()
			tt.Frame()
			tt.Frame()

			composer, ok := tt.Find("聊天输入框")
			if !ok {
				t.Fatal("找不到聊天输入框")
			}
			area, ok := tt.Find("问点什么")
			if !ok {
				t.Fatal("找不到输入区文本")
			}
			img := tt.Image()
			right := int(composer.X + composer.W)
			surface := img.RGBAAt(int(composer.X+composer.W/2), int(composer.Y+4))
			b := scrollbarBounds{minX: right, minY: int(area.Y + area.H)}
			for y := int(area.Y); y < int(area.Y+area.H); y++ {
				for x := right - 12; x < right-1; x++ {
					c := img.RGBAAt(x, y)
					diff := max(absDiff(int(c.R), int(surface.R)), max(absDiff(int(c.G), int(surface.G)), absDiff(int(c.B), int(surface.B))))
					if diff <= 2 {
						continue
					}
					b.count++
					b.minX, b.minY = min(b.minX, x), min(b.minY, y)
					b.maxX, b.maxY = max(b.maxX, x), max(b.maxY, y)
				}
			}
			if b.count == 0 {
				t.Fatal("输入框内容溢出时应显示滚动条")
			}
			if barWidth := b.maxX - b.minX + 1; barWidth < 5 || barWidth > 8 {
				t.Fatalf("输入框滚动条视觉宽度应保持 6 左右，实际 %d", barWidth)
			}
			if gap := right - 1 - b.maxX; gap < 1 || gap > 4 {
				t.Fatalf("输入框滚动条应贴近输入框右缘，实际间隙 %d", gap)
			}
			uitest.CheckClean(t, tt)
		})
	}
}

// 右上角的侧栏入口固定在整页右上角，中间栏变窄或侧栏展开时都不移动。
func TestSidebarToggleStaysFixedAtTopRight(t *testing.T) {
	const windowWidth, windowHeight float32 = 1200, 700
	m := scrollbarTestModel(t, 6)
	m.Current().Files.Set([]*GeneratedFile{
		fileSidebarTestFile("file-a", "a.txt", "/tmp/a.txt", "文件内容"),
	})
	tt := ui.NewTesterWith(mountChat(m), windowWidth, windowHeight, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	find := func(label string) ui.Rect {
		t.Helper()
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("找不到「%s」按钮", label)
		}
		if rect.W != 28 || rect.H != 28 {
			t.Fatalf("侧栏入口应为 28×28 的方形按钮，实际 %v×%v", rect.W, rect.H)
		}
		if inset := windowWidth - rect.X - rect.W; inset != 10 {
			t.Fatalf("侧栏入口右侧应留 10 像素，实际 %v", inset)
		}
		if rect.Y != (chatHeaderHeight-28)/2 {
			t.Fatalf("侧栏入口应在标题栏垂直居中，实际 y=%v", rect.Y)
		}
		return rect
	}

	before := find("打开侧栏")
	if err := tt.Click("打开侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	after := find("收起侧栏")
	if before.X != after.X || before.Y != after.Y {
		t.Fatalf("打开侧栏后入口不应随中间栏移动：%+v -> %+v", before, after)
	}
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	find("打开侧栏")
	uitest.CheckClean(t, tt)
}

// 已落库的会话发送新消息时，列表要滚到新的一轮；不能只滚到发送前的最后
// 一条旧消息，否则新提问和回答会停在输入框下面，必须手动下拉。
func TestSendInExistingSessionShowsNewTurn(t *testing.T) {
	runner := &fakeChatRunner{batches: [][]aguiev.Event{{
		agentagui.NewSessionMetaEvent(agentagui.SessionMeta{SessionID: "session-1", Title: "测试会话"}),
		runStartedWithInvocation("session-1", "run-1", "inv-1"),
		aguiev.NewTextMessageStartEvent("msg-1", aguiev.WithRole("assistant")),
		aguiev.NewTextMessageContentEvent("msg-1", "最新回答内容"),
		aguiev.NewTextMessageEndEvent("msg-1"),
		aguiev.NewRunFinishedEventWithOptions("session-1", "run-1", aguiev.WithSuccessOutcome()),
	}}}
	m := NewModel(Deps{Runner: runner, Paths: testPaths(t)})

	// 新会话才会在首问时换 ID；这里直接以已有会话为当前会话，
	// 这样发送不会重建整个对话视图，能覆盖真实使用中的滚动路径。
	sess := NewSession("session-1", "测试会话")
	m.sessionsByID = map[string]*Session{sess.ID: sess}
	m.sessionRt = map[string]*sessionRuntime{sess.ID: newSessionRuntime(sess)}
	m.Sessions.Set([]*Session{sess})
	m.ActiveID.Set(sess.ID)

	turns := make([]*Turn, 0, 20)
	for i := range 20 {
		turn := NewTurn(fmt.Sprintf("old-%d", i), fmt.Sprintf("旧问题 %d", i))
		turn.Final.Set(strings.Repeat(fmt.Sprintf("回答 %d：这是一段比较长的旧内容，用来让列表可以滚动。\n\n", i), 3))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	sess.Turns.Set(slices.Clone(turns))

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("hi8")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		ts := m.Current().Turns.Peek()
		return len(ts) == 21 && ts[20].Status.Peek() == TurnCompleted
	})
	for range 5 {
		tt.Frame()
	}

	composer, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	for _, text := range []string{"hi8", "最新回答内容"} {
		box, ok := tt.Find(text)
		if !ok {
			t.Fatalf("发送完成后应出现 %q，当前文本：%v", text, tt.Texts())
		}
		if box.Y < 0 || box.Y+box.H > composer.Y {
			t.Fatalf("发送完成后 %q 应停在输入框上方可见：文本 %v，输入框 %v", text, box, composer)
		}
	}
	uitest.CheckClean(t, tt)
}
