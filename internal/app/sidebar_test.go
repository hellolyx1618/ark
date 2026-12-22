package app

import (
	"context"
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// 会话多到超出侧栏高度时，展开后应能滚动到最早的会话，而不是把它放在窗口外。
func TestSidebarSessionListScrollsWhenExpanded(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	svc := service.NewSessionService(st)
	for i := 0; i < 24; i++ {
		id := fmt.Sprintf("session-%02d", i)
		created, err := svc.Create(ctx, &session.CreateRequest{
			AppName: model.AgentAppName, UserID: model.AgentUserID, SessionID: id,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Sessions.SetConversationTitle(ctx, created.Session.ID(), fmt.Sprintf("会话 %02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	convs, err := st.Sessions.ListConversations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oldest := convs[len(convs)-1].Title

	fake := &sidecartest.Fake{}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.Find(oldest); ok {
		t.Fatalf("折叠时不应显示最早会话 %q", oldest)
	}
	if err := tt.Click("切换会话列表"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	tt.Scroll(ui.Point{X: 100, Y: 430}, 0, 5000)
	tt.Frame()
	r, ok := tt.Find(oldest)
	if !ok {
		t.Fatalf("展开后滚动应显示最早会话 %q，当前文本：%v", oldest, tt.Texts())
	}
	if r.Y < 0 || r.Y > 760 {
		t.Fatalf("最早会话 %q 应在窗口内可见，实际位置 y=%v", oldest, r.Y)
	}
	if !tt.HasExactText("收起") {
		t.Error("展开列表后“收起”开关应始终可见")
	}
	if err := tt.Click(oldest); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got, want := a.Chat.ActiveID.Peek(), convs[len(convs)-1].ID; got != want {
		t.Fatalf("点击滚动出的最早会话后应切换过去：实际 %q，期望 %q", got, want)
	}
	uitest.CheckClean(t, tt)
}
