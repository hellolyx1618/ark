package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// openMemoryTester 造一个带给定个人文件目录的外壳，并打开设置的“记忆”分页。
func openMemoryTester(t *testing.T, ps *contextfiles.Store) (*App, *ui.Tester) {
	t.Helper()
	a := newTestApp(nil, ps)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	t.Cleanup(tt.Close)
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("记忆"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return a, tt
}

func scrollMemoryIntoView(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	for i := 0; i < 20; i++ {
		r, ok := tt.Find(label)
		if ok && r.Y+r.H/2 > 140 && r.Y+r.H/2 < 720 {
			return
		}
		tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 400)
		tt.Frame()
	}
	t.Fatalf("滚动后仍看不到 %q", label)
}

func TestMemoryPageEditsMarkdownAndClears(t *testing.T) {
	ps := newTestPersonal(t)
	if err := ps.Write(contextfiles.Memory, "# 长期记忆\n\n- 用户喜欢周末去爬山\n"); err != nil {
		t.Fatal(err)
	}
	if err := ps.Write(contextfiles.User, "# 关于你\n\n- 称呼：老李\n"); err != nil {
		t.Fatal(err)
	}
	a, tt := openMemoryTester(t, ps)
	uitest.WaitUntil(t, tt, func() bool {
		return strings.Contains(a.Settings.Memory.Memory.Peek(), "周末去爬山") &&
			strings.Contains(a.Settings.Memory.User.Peek(), "称呼：老李")
	})
	if !tt.HasText("长期记忆") || !tt.HasText("关于你") || !tt.HasText("MEMORY.md") || !tt.HasText("USER.md") {
		t.Fatal("记忆页应显示长期记忆与用户档案两个 Markdown 编辑器")
	}
	if !tt.HasText("长期记忆 Markdown 输入") || !tt.HasText("用户档案 Markdown 输入") {
		t.Fatal("两份文件都应使用 Markdown 编辑器")
	}

	scrollMemoryIntoView(t, tt, "长期记忆 Markdown 输入")
	if err := tt.Click("长期记忆 Markdown 输入"); err != nil {
		t.Fatal(err)
	}
	tt.Type("- 用户不吃香菜")
	if !strings.Contains(a.Settings.Memory.Memory.Peek(), "- 用户不吃香菜") {
		t.Fatalf("长期记忆编辑器 = %q", a.Settings.Memory.Memory.Peek())
	}
	if err := tt.Click("保存长期记忆"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		content, err := ps.Read(contextfiles.Memory)
		return err == nil && strings.Contains(content, "- 用户不吃香菜") &&
			strings.Contains(a.Settings.Memory.MemoryMsg.Peek(), "长期记忆已保存")
	})

	// 超限时拒绝保存，不截断，也不改动磁盘上的原文。
	before, err := ps.Read(contextfiles.Memory)
	if err != nil {
		t.Fatal(err)
	}
	a.Settings.Memory.Memory.Set(strings.Repeat("字", contextfiles.MemoryLimit+1))
	tt.Frame()
	if !tt.HasText("2201 / 2200") {
		t.Error("超出上限时字符计数应显示 2201 / 2200")
	}
	if err := tt.Click("保存长期记忆"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return strings.Contains(a.Settings.Memory.MemoryMsg.Peek(), "最多 2200 字符") })
	if got, _ := ps.Read(contextfiles.Memory); got != before {
		t.Error("超限保存失败不应改动 MEMORY.md")
	}

	// 回到合法内容，再走清空确认。
	a.Settings.Memory.Memory.Set("# 长期记忆\n")
	tt.Frame()
	if err := tt.Click("保存长期记忆"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return a.Settings.Memory.MemoryMsg.Peek() == "长期记忆已保存；新对话开始时生效"
	})
	scrollMemoryIntoView(t, tt, "清空长期记忆")
	if err := tt.Click("清空长期记忆"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("清空长期记忆？") {
		t.Fatal("清空长期记忆应弹出确认")
	}
	if err := tt.Click("确认清空长期记忆"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		content, err := ps.Read(contextfiles.Memory)
		return err == nil && content == "" && a.Settings.Memory.Memory.Peek() == ""
	})
	if got, _ := ps.Read(contextfiles.User); !strings.Contains(got, "老李") {
		t.Error("清空长期记忆不应影响 USER.md")
	}
	uitest.CheckClean(t, tt)
}

func TestMemoryPageEditsUserProfile(t *testing.T) {
	ps := newTestPersonal(t)
	a, tt := openMemoryTester(t, ps)
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.Memory.User.Peek() == "" })
	scrollMemoryIntoView(t, tt, "用户档案 Markdown 输入")
	if err := tt.Click("用户档案 Markdown 输入"); err != nil {
		t.Fatal(err)
	}
	tt.Type("# 关于你\n\n- 称呼：老李")
	if a.Settings.Memory.User.Peek() != "# 关于你\n\n- 称呼：老李" {
		t.Fatalf("用户档案输入 = %q", a.Settings.Memory.User.Peek())
	}
	if err := tt.Click("保存用户档案"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		content, err := ps.Read(contextfiles.User)
		return err == nil && content == "# 关于你\n\n- 称呼：老李" &&
			strings.Contains(a.Settings.Memory.UserMsg.Peek(), "用户档案已保存")
	})
	if got, _ := ps.Read(contextfiles.Memory); got != "" {
		t.Error("保存用户档案不应影响 MEMORY.md")
	}
	uitest.CheckClean(t, tt)
}

func TestMemoryPageExplainsEntryBoundaryAndCounts(t *testing.T) {
	ps := newTestPersonal(t)
	content := "# 长期记忆\n\n- 第一条记忆\n  - 子项属于第一条\n\n- 第二条记忆\n\n普通段落不算条目\n"
	if err := ps.Write(contextfiles.Memory, content); err != nil {
		t.Fatal(err)
	}
	a, tt := openMemoryTester(t, ps)
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.Memory.Memory.Peek() == content })
	if !tt.HasText("每条记忆是一个顶格") || !tt.HasText("空行不算新条目") {
		t.Fatal("记忆编辑器应说明顶层列表项就是一条记忆")
	}
	if !tt.HasText("2 条记忆") {
		t.Fatalf("条目数应为 2，界面文本：%v", tt.Texts())
	}
}
