package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"ark/internal/agent"
	"ark/internal/app"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
)

func TestChatHistorySurvivesRestart(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	svc := app.NewService(st, fake.Start(t))

	sh1 := New(svc)
	sh1.Runner = agent.NewRunnerWithModel(st, runnerEmbedder{}, &runnerModel{}, nil)
	tt1 := ui.NewTesterWith(mount(sh1), 1180, 760, ui.TesterOptions{})
	ask(t, sh1, tt1, "你好")
	if !sh1.Convs.Peek()[0].Msgs.Peek()[0].User {
		t.Fatal("第一条消息应是用户提问")
	}
	tt1.Close()

	sh2 := New(svc)
	tt2 := ui.NewTesterWith(mount(sh2), 1180, 760, ui.TesterOptions{})
	defer tt2.Close()
	tt2.Frame()

	convs := sh2.Convs.Peek()
	if len(convs) != 1 {
		t.Fatalf("重启后应恢复 1 个会话，实际 %d", len(convs))
	}
	if convs[0].Title != "你好" {
		t.Fatalf("会话标题应由首问生成，实际 %q", convs[0].Title)
	}
	msgs := convs[0].Msgs.Peek()
	if len(msgs) != 2 || !msgs[0].User || msgs[1].User {
		t.Fatalf("重启后应恢复一问一答：%+v", msgs)
	}
	if msgs[0].Text.Peek() != "你好" || msgs[1].Text.Peek() != "你好" {
		t.Fatalf("恢复的消息内容不对：%q / %q", msgs[0].Text.Peek(), msgs[1].Text.Peek())
	}
	if !tt2.HasText("你好") {
		t.Error("重启后侧栏或消息流应显示恢复的会话")
	}
	checkClean(t, tt2)
}
