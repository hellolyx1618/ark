package chat

import (
	"context"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"ark/internal/agent"
	"ark/internal/service"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
	"ark/internal/thumbs"
	"ark/internal/uikit"
	"ark/internal/uitest"
)

// newTestModel 造一个对话模块；svc 与 runner 都可以为 nil。
func newTestModel(svc *app.Service, runner Runner) *Model {
	return NewModel(svc, runner, thumbs.New(svc))
}

// mount 画对话模块：左边是侧栏里的对话区，右边是对话页，布局与外壳里一致。
func mount(m *Model) func() {
	return func() {
		c := ui.Current()
		c.SetThemes(uikit.Theme(false), uikit.Theme(true))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(220), s.NoShrink(true), s.Height(s.Fill), s.Padding(s.Pad(14, 10, 10)), s.Gap(2)).Children(func() {
				SidebarNewChat(m)
				SidebarThreads(m)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(uikit.PageBG)).Children(func() {
				View(m)
			})
		})
		// 与外壳一致：启动进入的活动会话也要恢复一次历史。
		m.RestoreInitialThread()
	}
}

// stepEvidenceAll 汇总一条消息所有工具卡的依据。界面渲染的依据就是这份数据，
// 断言也应当看它，而不是另存一份整轮汇总。
func stepEvidenceAll(msg Message) []agent.PhotoHit {
	if msg.Parts == nil {
		return nil
	}
	var out []agent.PhotoHit
	for _, p := range msg.Parts.Peek() {
		if p.Kind != PartTools || p.Tools == nil {
			continue
		}
		for _, card := range p.Tools.Peek() {
			out = append(out, card.Evidence...)
		}
	}
	return out
}

// ask 在对话框里输入问题并点发送，等这条回复结束。
func ask(t *testing.T, m *Model, tt *ui.Tester, question string) Message {
	t.Helper()
	before := len(m.Current().Msgs.Peek())
	if err := tt.Focus("问点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type(question)
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		conv := m.Current()
		return conv != nil && len(conv.Msgs.Peek()) == before+2 && conv.Msgs.Peek()[before+1].Done.Peek()
	})
	tt.Frame()
	return m.Current().Msgs.Peek()[before+1]
}

// openThreadMenu 点开会话行上的操作菜单。
func openThreadMenu(t *testing.T, tt *ui.Tester, title string) {
	t.Helper()
	if err := tt.Click("会话操作：" + title); err != nil {
		t.Fatal(err)
	}
}

// searchModel 创建接入真实服务层的对话模块，并往媒体库里放入几张照片。
func searchModel(t *testing.T, fake *sidecartest.Fake, captions ...string) (*Model, *ui.Tester) {
	return searchModelWithPaths(t, fake, nil, captions...)
}

// searchModelWithPaths 允许给命中项指定真实照片路径，便于验证缩略图加载。
func searchModelWithPaths(t *testing.T, fake *sidecartest.Fake, paths []string, captions ...string) (*Model, *ui.Tester) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for i, caption := range captions {
		originPath := "/photos/photo" + string(rune('a'+i)) + ".jpg"
		if i < len(paths) && paths[i] != "" {
			originPath = paths[i]
		}
		vector := sidecartest.Vector(3)
		vector[10+i] = 0.1 // 轻微区分，仍在相关性阈值内，避免结果顺序依赖实现细节
		if _, err := st.AddPhoto(context.Background(), store.Photo{
			OriginPath: originPath, Caption: caption,
		}, vector); err != nil {
			t.Fatal(err)
		}
	}
	m := newTestModel(app.NewService(st, fake.Start(t)), nil)
	tt := ui.NewTesterWith(mount(m), 1180, 760, ui.TesterOptions{})
	t.Cleanup(tt.Close)
	return m, tt
}
