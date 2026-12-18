package chat

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"ark/internal/uitest"
)

func fileSidebarTestFile(id, name, path, content string) *GeneratedFile {
	f := NewGeneratedFile(id, path, name, "text/plain", int64(len([]byte(content))), false)
	f.Content.Set(content)
	return f
}

func TestFileSidebarShowsCurrentFileAndLoadsContent(t *testing.T) {
	m := NewModel(nil, nil, nil, nil)
	s := NewSession("s1", "测试")
	a := fileSidebarTestFile("file-a", "a.txt", "/Users/flyme/MyArk/session/a.txt", "当前内容")
	b := fileSidebarTestFile("file-b", "b.txt", "/Users/flyme/MyArk/session/b.txt", "b内容")
	s.Files.Set([]*GeneratedFile{a, b})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if !tt.HasText("a.txt") || !tt.HasText("当前内容") || !tt.HasText("/Users/flyme/MyArk/session/a.txt") {
		t.Fatal("侧栏应展示当前会话索引中的真实文件、内容和路径")
	}
	if tt.HasText("a.txt · v") {
		t.Fatal("方案 A 的生成物不应显示版本号")
	}
	titleBar, ok := tt.Find("对话标题栏")
	if !ok {
		t.Fatal("找不到对话标题栏")
	}
	tabBar, ok := tt.Find("生成物页签栏")
	if !ok {
		t.Fatal("找不到生成物页签栏")
	}
	if tabBar.Y != titleBar.Y {
		t.Fatalf("右侧栏应从页面顶部开始，标题栏 y=%v，页签栏 y=%v", titleBar.Y, tabBar.Y)
	}

	if err := tt.Click("生成物：b.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("b内容") {
		t.Fatal("点击侧栏文件应切换到对应文件内容")
	}

	if err := tt.Click("收起生成物侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("b内容") {
		t.Fatal("收起侧栏后不应继续展示生成物内容")
	}
	if _, ok := tt.Find("生成物侧栏图标"); !ok {
		t.Fatal("收起侧栏后右上角应显示打开侧栏的方块图标")
	}
	if err := tt.Click("打开生成物侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("b内容") {
		t.Fatal("点击右上角图标后应重新打开侧栏并保留选中文件")
	}
	uitest.CheckClean(t, tt)
}

func TestFileCardOpensSidebarAndSelectsFile(t *testing.T) {
	m := NewModel(nil, nil, nil, nil)
	s := NewSession("s1", "测试")
	a := fileSidebarTestFile("file-a", "a.txt", "/Users/flyme/MyArk/session/a.txt", "a内容")
	b := fileSidebarTestFile("file-b", "b.txt", "/Users/flyme/MyArk/session/b.txt", "b内容")
	s.Files.Set([]*GeneratedFile{a, b})
	turn := NewTurn("t1", "写文件")
	turn.FileIDs.Set([]string{b.ID})
	s.Turns.Set([]*Turn{turn})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)
	m.filePanelOpen.Set(false)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if tt.HasText("b内容") {
		t.Fatal("侧栏关闭时不应显示文件内容")
	}
	if err := tt.Click("生成物卡片：b.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.fileSelectedID.Peek() != b.ID || !m.filePanelOpen.Peek() {
		t.Fatalf("点击生成物卡片应打开侧栏并选中文件：file=%q open=%v", m.fileSelectedID.Peek(), m.filePanelOpen.Peek())
	}
	if !tt.HasText("b内容") {
		t.Fatal("点击生成物卡片后侧栏应显示对应文件内容")
	}
	uitest.CheckClean(t, tt)
}
