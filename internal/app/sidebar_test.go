package app

import (
	"context"
	"fmt"
	"image/color"
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uikit"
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
			AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: id,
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

// 导航选中用灰底+字重、会话选中只留细橙条、新对话用浅琥珀底描边：
// 三种语义不再共用同一套灰底+橙条，避免侧栏看起来同时有两个选中项。
func TestSidebarSelectionVisualStates(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			st, err := store.InitAt(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			ctx := context.Background()
			svc := service.NewSessionService(st)
			for _, title := range []string{"会话 A", "会话 B"} {
				created, err := svc.Create(ctx, &session.CreateRequest{
					AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: title,
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := st.Sessions.SetConversationTitle(ctx, created.Session.ID(), title); err != nil {
					t.Fatal(err)
				}
			}

			fake := &sidecartest.Fake{}
			a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
			tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{Dark: dark})
			defer tt.Close()
			tt.Frame()

			if err := tt.Click("会话 A"); err != nil {
				t.Fatal(err)
			}
			// 移开指针，避免悬停底色盖住选中行的透明底色。
			tt.MoveTo(ui.Point{X: 600, Y: 400})
			tt.Frame()
			img := tt.Image()
			theme := uikit.Theme(dark)
			wantNavOn := uitest.RGBOf(uikit.NavOn, dark)
			wantSoft := uitest.RGBOf(uikit.SoftBg, dark)
			wantAccent := uitest.RGBOf(theme.Accent, dark)
			wantSidebar := uitest.RGBOf(theme.Background, dark)

			assertSidebarPixel := func(what string, x, y int, want color.RGBA) {
				t.Helper()
				got := uitest.ColorAt(img, x, y)
				if nearRGB(got, want) {
					return
				}
				t.Errorf("%s 的颜色应为 %v，实际 %v", what, want, got)
			}

			nav, ok := tt.Find("对话")
			if !ok {
				t.Fatal("找不到对话导航项")
			}
			assertSidebarPixel("导航选中底色", int(nav.X+nav.W/2), int(nav.Y+4), wantNavOn)
			assertSidebarPixel("导航选中左缘不应有橙条", int(nav.X+1), int(nav.Y+nav.H/2), wantNavOn)

			newChat, ok := tt.Find("新对话")
			if !ok {
				t.Fatal("找不到新对话按钮")
			}
			assertSidebarPixel("新对话底色", int(newChat.X+newChat.W/2), int(newChat.Y+4), wantSoft)

			row, ok := tt.Find("会话行：会话 A")
			if !ok {
				t.Fatal("找不到选中的会话行")
			}
			assertSidebarPixel("会话选中底色应保持透明", int(row.X+row.W/2), int(row.Y+row.H/2), wantSidebar)
			assertSidebarPixel("会话选中细橙条", int(row.X+1), int(row.Y+row.H/2), wantAccent)
			uitest.CheckClean(t, tt)
		})
	}
}

// 侧栏各分组之间统一 12 像素，「最近」标签与会话列表之间留 4 像素。
func TestSidebarGroupSpacing(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	svc := service.NewSessionService(st)
	created, err := svc.Create(ctx, &session.CreateRequest{
		AppName: domain.AgentAppName, UserID: domain.AgentUserID, SessionID: "s1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Sessions.SetConversationTitle(ctx, created.Session.ID(), "会话 A"); err != nil {
		t.Fatal(err)
	}

	fake := &sidecartest.Fake{}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	mustFind := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("找不到 %q", label)
		}
		return r
	}
	ark := mustFind("Ark")
	newChat := mustFind("新对话")
	firstNav := mustFind("对话")
	lastNav := mustFind("设置")
	recent := mustFind("最近")
	row := mustFind("会话行：会话 A")

	assertGap := func(what string, got, want float32) {
		t.Helper()
		if math.Abs(float64(got-want)) > 1.5 {
			t.Errorf("%s 间距应为 %.0f，实际 %.1f", what, want, got)
		}
	}
	assertGap("Ark → 新对话", newChat.Y-(ark.Y+ark.H), 12)
	assertGap("新对话 → 导航", firstNav.Y-(newChat.Y+newChat.H), 12)
	assertGap("导航 → 最近", recent.Y-(lastNav.Y+lastNav.H), 12)
	// 「最近」的 4 像素下内边距已包含在标签框内，会话行紧贴标签框下缘。
	assertGap("最近 → 会话行", row.Y-(recent.Y+recent.H), 0)
	uitest.CheckClean(t, tt)
}

func nearRGB(got, want color.RGBA) bool {
	return got.A == want.A &&
		abs8(got.R, want.R) <= 2 && abs8(got.G, want.G) <= 2 && abs8(got.B, want.B) <= 2
}

func abs8(a, b uint8) int {
	d := int(a) - int(b)
	if d < 0 {
		return -d
	}
	return d
}
