package chat

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"ark/internal/uitest"
)

// 轮次列表应限制在输入框上方并在其中滚动，不能把标题栏顶掉、把输入框挤出窗口。
func TestChatFeedFitsWindowAndScrollsToOlderTurns(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, nil)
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
