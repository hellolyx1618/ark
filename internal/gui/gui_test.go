package gui

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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
	if tt.HasText("依据 · 6 条记忆") {
		t.Fatal("回答完成之前不应显示依据")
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
	if !tt.HasText("查了 2 次：人物、类型") || !tt.HasText("依据 · 6 条记忆") {
		t.Error("回答完成后没有显示检索过程或依据")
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
	if !m.Done.Peek() || m.Complete.Peek() || tt.HasText("依据 ·") || tt.HasText("查了 ") {
		t.Errorf("被停止的回答不应再输出文字，也不应显示检索过程或依据：done=%v complete=%v 依据=%v 检索过程=%v",
			m.Done.Peek(), m.Complete.Peek(), tt.HasText("依据 ·"), tt.HasText("查了 "))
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
