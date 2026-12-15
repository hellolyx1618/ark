package gui

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/app"
)

func mount(sh *Shell) func() {
	return func() {
		c := ui.Current()
		c.SetThemes(Theme(false), Theme(true))
		root(sh)
	}
}

// checkClean 报告 MyGo 测试工具发现的两种问题：只在构建时读取一次、之后不再更新的信号，
// 以及没有读取任何信号、因此不会再运行的效果。
func checkClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("有信号在绑定之外读取，之后不会更新：\n%s", u)
	}
	if e := tt.StaticEffects(); len(e) > 0 {
		t.Errorf("有不依赖任何信号的效果：\n%s", e)
	}
}

// stepEvidenceAll 汇总一条消息所有步骤的依据。界面渲染的依据就是这份数据，
// 断言也应当看它，而不是另存一份整轮汇总。
func stepEvidenceAll(m Msg) []app.AgentEvidence {
	if m.StepEvidence == nil {
		return nil
	}
	var out []app.AgentEvidence
	for _, group := range m.StepEvidence.Peek() {
		out = append(out, group.Items...)
	}
	return out
}

func TestFormatElapsed(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{500 * time.Millisecond, "<1s"},
		{5 * time.Second, "5s"},
		{65 * time.Second, "1m5s"},
	}
	for _, tc := range cases {
		if got := formatElapsed(tc.in); got != tc.want {
			t.Errorf("formatElapsed(%v) = %q，期望 %q", tc.in, got, tc.want)
		}
	}
}

// TestComposerSize 保证对话输入框比旧版更宽、更高，发送按钮也足够大。
func TestComposerSize(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	box, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	if box.W < 700 || box.H < 56 {
		t.Errorf("聊天输入框偏小：%.1f×%.1f DIP", box.W, box.H)
	}
	send, ok := tt.Find("发送")
	if !ok {
		t.Fatal("找不到发送按钮")
	}
	if send.W < 40 || send.H < 40 {
		t.Errorf("发送按钮偏小：%.1f×%.1f DIP", send.W, send.H)
	}
	if diff := (send.Y + send.H/2) - (box.Y + box.H/2); diff > 1 || diff < -1 {
		t.Errorf("发送按钮未垂直居中：按钮中心 %.1f，输入框中心 %.1f", send.Y+send.H/2, box.Y+box.H/2)
	}
	if bottomGap := 760 - (box.Y + box.H); bottomGap < 40 {
		t.Errorf("输入框离底部太近：%.1f DIP", bottomGap)
	}

	if err := tt.Hover("发送"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	img := tt.Image()
	got := img.RGBAAt(int(send.X+3), int(send.Y+send.H/2))
	want := s.Hex("#c2610f")
	if got.R != want.R || got.G != want.G || got.B != want.B {
		t.Errorf("悬停发送按钮时应保持强调色 %v，实际 %v", want, got)
	}
	checkClean(t, tt)
}

// TestComposerPosition 根据会话是否有消息调整输入框位置：
// 有消息时固定在底部，空的新会话时放在中部。
func TestComposerPosition(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("＋ 新对话"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("你好")
	tt.Key(0, ui.KeyEnter)
	tt.Advance(10 * time.Second)
	tt.Frame()
	if len(current(sh).Msgs.Peek()) != 2 {
		t.Fatalf("应有一条问答，实际 %d 条", len(current(sh).Msgs.Peek()))
	}
	withMessages, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到有消息时的输入框")
	}
	if gap := 760 - (withMessages.Y + withMessages.H); gap > 120 {
		t.Errorf("有消息时输入框应固定在底部，实际底部留白 %.1f DIP", gap)
	}

	if err := tt.Click("＋ 新对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	empty, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到空会话的输入框")
	}
	center := empty.Y + empty.H/2
	if center < 250 || center > 540 {
		t.Errorf("空的新会话输入框应在中部，实际中心 Y %.1f", center)
	}
	checkClean(t, tt)
}

// TestSnapshot 把外壳在浅色和深色外观下各画一帧，存成图片，供人工查看。
func TestSnapshot(t *testing.T) {
	for _, c := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		sh := New(nil)
		tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{Dark: c.dark})
		defer tt.Close()
		tt.Frame()
		save(t, tt.Image(), c.name)
		checkClean(t, tt)
	}
}

// TestEmptyChatSnapshot 把空的新会话画一帧，供人工查看居中布局。
func TestEmptyChatSnapshot(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("＋ 新对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	save(t, tt.Image(), "chat-empty")
	checkClean(t, tt)
}

func save(t *testing.T, img *image.RGBA, name string) {
	t.Helper()
	path := filepath.Join(os.TempDir(), "ark-gui-"+name+".png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	t.Logf("snapshot: %s", path)
}

// TestNavigation 点击侧栏的五项导航，页面随之切换。
func TestNavigation(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	shown := tt.Texts()
	for _, n := range nav {
		count := 0
		for _, s := range shown {
			if s == n.Label {
				count++
			}
		}
		if count != 1 {
			t.Errorf("导航“%s”显示了 %d 次，文本：%v", n.Label, count, shown)
		}
	}
	for _, n := range nav {
		if err := tt.Click(n.Label); err != nil {
			t.Fatalf("点击“%s”：%v", n.Label, err)
		}
		tt.Frame()
		if got := sh.Page.Peek(); got != n.ID {
			t.Errorf("点击“%s”后页面是 %q", n.Label, got)
		}
	}
	checkClean(t, tt)
}

// TestNewChatAnswer 新建对话，点击建议问题，等模拟的回答完成，检查检索过程与依据。
func TestNewChatAnswer(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("＋ 新对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if c := current(sh); sh.Conv.Peek() != draftConvID || c == nil || len(c.Msgs.Peek()) != 0 {
		t.Fatalf("点击“新对话”后应进入空的新对话，当前会话 ID 为 %q", sh.Conv.Peek())
	}
	if err := tt.Click("找找和妈妈的合照"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(1200 * time.Millisecond) // 检索完成，开始输出
	tt.Frame()
	if !sh.Streaming.Peek() {
		t.Fatal("点击建议问题后没有开始回答")
	}
	if _, ok := tt.Find("步骤记忆卡片"); ok {
		t.Fatal("回答完成之前不应显示记忆卡片")
	}
	tt.Advance(10 * time.Second)
	tt.Frame()
	msgs := current(sh).Msgs.Peek()
	if len(msgs) != 2 || !msgs[1].Done.Peek() {
		t.Fatalf("回答没有完成：消息数 %d", len(msgs))
	}
	want := answerFor("找找和妈妈的合照")
	if got := msgs[1].Text.Peek(); got != want.Text {
		t.Errorf("回答全文不符：\n得到 %q\n应为 %q", got, want.Text)
	}
	if sh.Streaming.Peek() {
		t.Error("回答完成后仍处于生成状态")
	}
	wantProcess := "已完成 " + formatStepDuration(msgs[1].Elapsed.Peek()) + " · 2 步"
	if !tt.HasText(wantProcess) {
		t.Error("回答完成后没有显示完成状态行")
	}
	if _, ok := tt.Find("步骤记忆卡片"); ok {
		t.Error("示例回答不应再显示正文之后的记忆卡片")
	}
	if c := sh.Convs.Peek()[0]; c.Title != "找找和妈妈的合照" || sh.Conv.Peek() != c.ID {
		t.Errorf("新会话没有出现在列表顶部并成为当前会话：%+v", c)
	}
	checkClean(t, tt)
}

// TestStop 在回答输出途中停止生成。
func TestStop(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("＋ 新对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("我都去过哪些地方？"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if err := tt.Click("停止生成"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	m := current(sh).Msgs.Peek()[1]
	if !m.Done.Peek() || sh.Streaming.Peek() {
		t.Fatal("停止后回答没有结束")
	}
	full := []rune(answerFor("我都去过哪些地方？").Text)
	if n := len([]rune(m.Text.Peek())); n == 0 || n >= len(full) {
		t.Errorf("停止后应保留一部分文字：实际 %d 个字，全文 %d 个字", n, len(full))
	}
	tt.Advance(10 * time.Second)
	tt.Frame()
	_, hasCards := tt.Find("步骤记忆卡片")
	if !m.Done.Peek() || m.Complete.Peek() || hasCards {
		t.Errorf("被停止的回答不应再输出文字，也不应显示记忆卡片：done=%v complete=%v 记忆卡片=%v",
			m.Done.Peek(), m.Complete.Peek(), hasCards)
	}
	checkClean(t, tt)
}

// TestComposeEnter 检查输入法组字：组字时的回车不会把消息发出去。
func TestComposeEnter(t *testing.T) {
	sh := New(nil)
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Compose("nihao", 5)
	tt.Frame()
	tt.Compose("你好", 2)
	tt.Frame()
	tt.Key(0, ui.KeyEnter) // 组字期间的按键交给输入法，不会发送
	tt.Frame()
	if n := len(current(sh).Msgs.Peek()); n != 4 {
		t.Fatalf("组字时的回车不应发送：消息数为 %d，草稿为 %q", n, sh.Draft.Peek())
	}
	tt.Type("你好") // 输入法确认组字后提交的文字
	tt.Frame()
	if sh.Draft.Peek() != "你好" {
		t.Fatalf("输入法提交后草稿应为“你好”，实际是 %q", sh.Draft.Peek())
	}
	tt.Key(0, ui.KeyEnter) // 发送
	tt.Frame()
	if !sh.Streaming.Peek() {
		t.Fatal("回车没有发送消息")
	}
	checkClean(t, tt)
}

// TestReplyFooterCopiesAndShowsUsage 检查完成后的信息栏：复制按钮、token、模型与完成时间。
func TestReplyFooterCopiesAndShowsUsage(t *testing.T) {
	sh := New(nil)
	finished := time.Date(2026, 12, 11, 23, 24, 0, 0, time.Local)
	m := Msg{
		ID: "m-footer", Text: ui.NewSignal("回答正文"), Found: ui.NewSignal(true),
		Done: ui.NewSignal(true), Complete: ui.NewSignal(true), Real: true,
		Steps:        ui.NewSignalFunc([]app.AgentStep(nil), sameSteps),
		StepEvidence: ui.NewSignalFunc([]stepEvidenceGroup(nil), sameStepEvidence),
		Artifacts:    ui.NewSignalFunc([]app.AgentArtifact(nil), sameArtifacts),
		Elapsed:      ui.NewSignal(2 * time.Second),
		Usage:        ui.NewSignal(app.TokenUsage{Prompt: 1200, Candidates: 34, Total: 1234, Model: "deepseek-test"}),
		FinishedAt:   ui.NewSignal(finished),
	}
	current(sh).Msgs.Set([]Msg{m})
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	for _, want := range []string{"共消耗 1,234 tokens", "deepseek-test", "23:24"} {
		if !tt.HasText(want) {
			t.Errorf("回复信息栏缺少 %q", want)
		}
	}
	if _, ok := tt.Find("模型图标"); ok {
		t.Error("回复信息栏不应再显示模型图标")
	}
	if err := tt.Click("复制回答"); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != "回答正文" {
		t.Errorf("复制按钮没有复制回答正文：%q", got)
	}
	if !tt.HasText("已复制") {
		t.Error("点击复制后应显示“已复制”")
	}
	checkClean(t, tt)
}

// TestUserFooterCopiesAndShowsTime 检查提问气泡下的发送时间与复制按钮。
func TestUserFooterCopiesAndShowsTime(t *testing.T) {
	sh := New(nil)
	sent := time.Date(2026, 12, 11, 16, 35, 0, 0, time.Local)
	m := Msg{ID: "u-footer", User: true, Text: ui.NewSignal("google uuid v7"), CreatedAt: sent}
	current(sh).Msgs.Set([]Msg{m})
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("16:35") {
		t.Error("提问下方没有显示发送时间")
	}
	if err := tt.Click("复制提问"); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != "google uuid v7" {
		t.Errorf("复制按钮没有复制提问：%q", got)
	}
	if !tt.HasText("已复制") {
		t.Error("点击复制后应显示“已复制”")
	}
	checkClean(t, tt)
}

func TestWindowTitleBarProcessUsageIndicator(t *testing.T) {
	sh := New(nil)
	sh.ProcessUsage.Set(processUsage{RSSBytes: 128 * 1024 * 1024, CPUPercent: 12.3})
	tt := ui.NewTesterWith(mount(sh), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	want := "内存 128 MB · CPU 12.3%"
	if !tt.HasExactText(want) {
		t.Errorf("标题栏应显示进程资源指标：%q", want)
	}
	indicator, ok := tt.Find("进程资源指标")
	if !ok {
		t.Fatal("找不到进程资源指标")
	}
	if indicator.Y > 48 || indicator.X < 900 {
		t.Errorf("进程资源指标应位于标题栏右上角：%v", indicator)
	}
	checkClean(t, tt)
}
