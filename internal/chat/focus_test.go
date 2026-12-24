package chat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uitest"
)

// 输入提问并发送后，键盘焦点应落到对话正文上，输入框不再持有焦点。
func TestSendFocusesChatBody(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("你好")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	uitest.WaitUntil(t, tt, func() bool { return tt.Focused("回答正文") })
	if tt.Focused("问点什么") {
		t.Error("发送后输入框不应继续保持焦点")
	}
	uitest.CheckClean(t, tt)
}

// 聚焦到回答正文时不能把列表从最新内容处拽走；长回答的结尾仍应在输入框上方可见。
func TestFocusingProcessingBodyKeepsAnswerVisible(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	sess := m.Current()
	turn := NewTurn("live", "hi")
	var body strings.Builder
	for i := range 60 {
		fmt.Fprintf(&body, "正文第 %d 行。\n\n", i)
	}
	body.WriteString("正文结束标记")
	turn.Final.Set(body.String())
	turn.Status.Set(TurnCompleted)
	sess.Turns.Set([]*Turn{turn})
	m.pendingFocusBody = turn

	tt := ui.NewTesterWith(mountChat(m), 900, 500, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	if !tt.Focused("回答正文") {
		t.Fatal("发送后焦点应落在这一轮的回答正文区")
	}
	composer, ok := tt.Find("聊天输入框")
	if !ok {
		t.Fatal("找不到聊天输入框")
	}
	footer, ok := tt.Find("回答操作栏")
	if !ok {
		t.Fatal("长回答完成后应显示回答操作栏")
	}
	if footer.Y+footer.H > composer.Y || footer.Y < 0 {
		t.Fatalf("聚焦后列表应停在最新内容处，不能把回答压到输入框后面：操作栏 %v，输入框 %v", footer, composer)
	}
	uitest.CheckClean(t, tt)
}

// 正文获得焦点后，方向键和翻页键可以直接滚动阅读。
func TestFocusedChatBodyScrollsWithKeys(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	sess := m.Current()
	turns := make([]*Turn, 0, 12)
	for i := range 12 {
		turn := NewTurn(fmt.Sprintf("t%d", i), fmt.Sprintf("问题 %d", i))
		turn.Final.Set(fmt.Sprintf("回答 %d：%s", i, strings.Repeat("这是一段用来撑高对话的内容。", 8)))
		turn.Status.Set(TurnCompleted)
		turns = append(turns, turn)
	}
	sess.Turns.Set(turns)

	tt := ui.NewTesterWith(mountChat(m), 900, 600, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if _, ok := tt.Find("问题 0"); ok {
		t.Fatal("测试前置：长对话初始应停在底部，最上面的问题不在视野内")
	}
	if err := tt.Focus("回答正文"); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		tt.Key(0, ui.KeyPageUp)
		tt.Frame()
	}
	if _, ok := tt.Find("问题 0"); !ok {
		t.Fatalf("聚焦正文后按 PageUp 应能滚到最早的内容：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}
