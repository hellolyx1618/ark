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
	ask(t, sh1, tt1, titleQuery)
	waitUntil(t, tt1, func() bool {
		return sh1.Convs.Peek()[0].Title == "LLM 摘要标题"
	})
	first := sh1.Convs.Peek()[0]
	if !first.Msgs.Peek()[0].User {
		t.Fatal("第一条消息应是用户提问")
	}
	if first.ID == "" {
		t.Fatal("首问后会话应拿到 ADK 生成的 ID")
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
	if convs[0].Title != "LLM 摘要标题" {
		t.Fatalf("会话标题应是 LLM 摘要，实际 %q", convs[0].Title)
	}
	if convs[0].ID != first.ID {
		t.Fatalf("重启后应保留 ADK 会话 ID：得到 %q，应为 %q", convs[0].ID, first.ID)
	}
	msgs := convs[0].Msgs.Peek()
	if len(msgs) != 2 || !msgs[0].User || msgs[1].User {
		t.Fatalf("重启后应恢复一问一答：%+v", msgs)
	}
	if msgs[0].Text.Peek() != titleQuery || msgs[1].Text.Peek() != "你好" {
		t.Fatalf("恢复的消息内容不对：%q / %q", msgs[0].Text.Peek(), msgs[1].Text.Peek())
	}
	if !tt2.HasText(titleQuery) {
		t.Error("重启后侧栏或消息流应显示恢复的会话")
	}
	checkClean(t, tt2)
}

func TestDisplayNameFromQuery(t *testing.T) {
	if got := displayNameFromQuery("  你好  "); got != "你好" {
		t.Fatalf("短问句应直接用原句作为标题，实际 %q", got)
	}
	want := string([]rune(titleQuery)[:17]) + "..."
	if got := displayNameFromQuery(titleQuery); got != want {
		t.Fatalf("长问句兜底标题应为 %q，实际 %q", want, got)
	}
}
