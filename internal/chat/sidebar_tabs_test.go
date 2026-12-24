package chat

import (
	"fmt"
	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestCloseFileTabsAndReopenFromFile(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	a := fileSidebarTestFile("file-a", "a.txt", "/tmp/a.txt", "a内容")
	b := fileSidebarTestFile("file-b", "b.txt", "/tmp/b.txt", "b内容")
	s.Files.Set([]*GeneratedFile{a, b})
	m.Sessions.Set([]*Session{s})
	m.sidebarOpen.Set(true)
	m.fileSelectedID.Set(a.ID)

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if !tt.HasText("a内容") {
		t.Fatal("测试前置：应显示选中的 a.txt")
	}

	if err := tt.Click("关闭文件页签：a.txt"); err != nil {
		t.Fatalf("关闭 a.txt 页签：%v", err)
	}
	tt.Frame()
	if m.sidebarTab.Peek() != sidebarTabFiles || !m.sidebarOpen.Peek() {
		t.Fatalf("关闭文件页签后侧栏应保持打开在文件页签：open=%v tab=%v",
			m.sidebarOpen.Peek(), m.sidebarTab.Peek())
	}
	if m.fileSelectedID.Peek() != b.ID {
		t.Fatalf("关闭当前文件页签后应选中下一个文件：selected=%q", m.fileSelectedID.Peek())
	}
	if _, ok := tt.Find("交付文件：a.txt"); ok || tt.HasExactText("a.txt") {
		t.Fatal("已关闭的 a.txt 页签不应继续出现")
	}
	if !tt.HasText("b内容") {
		t.Fatal("关闭 a.txt 页签后应显示 b.txt 的内容")
	}

	// 关闭非当前页签，不应改变选中的文件。
	m.selectGeneratedFile(a)
	tt.Frame()
	if err := tt.Click("关闭文件页签：b.txt"); err != nil {
		t.Fatalf("关闭 b.txt 页签：%v", err)
	}
	tt.Frame()
	if m.fileSelectedID.Peek() != a.ID || !tt.HasText("a内容") {
		t.Fatal("关闭非当前文件页签不应改变当前文件")
	}

	if err := tt.Click("关闭文件页签：a.txt"); err != nil {
		t.Fatalf("关闭最后一个文件页签：%v", err)
	}
	tt.Frame()
	if m.sidebarOpen.Peek() || m.sidebarHasContent() {
		t.Fatalf("关闭最后一个页签后侧栏应收起：open=%v hasContent=%v",
			m.sidebarOpen.Peek(), m.sidebarHasContent())
	}
	if _, ok := tt.Find("侧栏页签栏"); ok {
		t.Fatal("关闭最后一个页签后侧栏不应继续显示")
	}
	if _, ok := tt.Find("打开侧栏"); !ok {
		t.Fatal("关闭最后一个页签后，顶栏的侧栏入口仍应保留")
	}
	// 顶栏入口只控制侧栏显隐，不应把已经关闭的页签重新打开。
	if err := tt.Click("打开侧栏"); err != nil {
		t.Fatalf("重新打开侧栏：%v", err)
	}
	tt.Frame()
	if !m.sidebarOpen.Peek() || m.sidebarHasContent() {
		t.Fatalf("点顶栏入口应展开空侧栏而不是恢复页签：open=%v hasContent=%v",
			m.sidebarOpen.Peek(), m.sidebarHasContent())
	}
	if !tt.HasText("暂无打开的页签") {
		t.Fatalf("空侧栏应提示没有打开的页签：%v", tt.Texts())
	}
	if _, ok := tt.Find("交付文件：a.txt"); ok {
		t.Fatal("点顶栏入口不应自动恢复已经关闭的 a.txt 页签")
	}
	// 文件内容仍在，从对话里重新选择文件会把对应页签打开。
	m.selectGeneratedFile(a)
	tt.Frame()
	if _, ok := tt.Find("交付文件：a.txt"); !ok {
		t.Fatal("重新选择文件后 a.txt 页签应重新出现")
	}
	if !tt.HasText("a内容") {
		t.Fatal("重新打开 a.txt 页签后应显示其内容")
	}
	uitest.CheckClean(t, tt)
}

func TestSidebarTabsShowFileIconsAndScrollByArrows(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	m.sidebarOpen.Set(true)
	s := NewSession("s1", "测试")
	files := make([]*GeneratedFile, 0, 6)
	for i := range 6 {
		f := fileSidebarTestFile(
			fmt.Sprintf("file-%d", i),
			fmt.Sprintf("note-%d.md", i),
			fmt.Sprintf("/Users/example/MyArk/session/note-%d.md", i),
			fmt.Sprintf("内容 %d", i),
		)
		if i == 1 {
			f.Kind.Set(FileImage)
		}
		files = append(files, f)
	}
	s.Files.Set(files)
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)
	m.fileSelectedID.Set(files[0].ID)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.Find("交付文件页签图标"); !ok {
		t.Fatal("文件页签应显示文件类型图标")
	}
	if _, ok := tt.Find("向右滚动页签"); !ok {
		t.Fatalf("页签超出宽度时应显示向右滚动按钮，当前文本：%v", tt.Texts())
	}

	before := m.fileTabsScroll.X()
	if err := tt.Click("向右滚动页签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.fileTabsScroll.X() <= before {
		t.Fatalf("点击向右滚动后应移动页签位置：%v -> %v", before, m.fileTabsScroll.X())
	}

	// 一直向右滚到最后一个页签，再把它打开。
	for range 20 {
		if _, ok := tt.Find("向右滚动页签"); !ok {
			break
		}
		if err := tt.Click("向右滚动页签"); err != nil {
			break
		}
		tt.Frame()
	}
	if err := tt.Click("交付文件：note-5.md"); err != nil {
		t.Fatalf("滚动到末尾后应能打开最后一个页签：%v", err)
	}
	tt.Frame()
	if got := m.activeFile.Peek(); got == nil || got.Name != "note-5.md" {
		t.Fatalf("打开最后一个页签后的文件 = %+v", got)
	}
	if m.fileTabsScroll.X() > m.fileTabsScroll.MaxX()+0.5 {
		t.Errorf("页签滚动位置超出内容范围：%v > %v", m.fileTabsScroll.X(), m.fileTabsScroll.MaxX())
	}
	uitest.CheckClean(t, tt)
}

func TestClosePhotoTabAndReopenFromResults(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	turn := NewTurn("t1", "找照片")
	addPhotoResultActivity(t, turn, "call-1", []agenttools.PhotoHit{{ID: 7, Caption: "海边日落"}})
	turn.Status.Set(TurnCompleted)
	s.Turns.Set([]*Turn{turn})
	s.Files.Set([]*GeneratedFile{fileSidebarTestFile("file-a", "a.txt", "/tmp/a.txt", "文件内容")})
	m.Sessions.Set([]*Session{s})

	tt := ui.NewTesterWith(mountChat(m), 1100, 800, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("查看全部照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !photoSidebarIsOpen(m) {
		t.Fatal("测试前置：照片页签应已打开")
	}

	if err := tt.Click("关闭照片结果页签"); err != nil {
		t.Fatalf("关闭照片结果页签：%v", err)
	}
	tt.Frame()
	if m.sidebarTab.Peek() != sidebarTabFiles || !m.sidebarOpen.Peek() {
		t.Fatalf("关闭照片页签后应切到文件页签：open=%v tab=%v",
			m.sidebarOpen.Peek(), m.sidebarTab.Peek())
	}
	if _, ok := tt.Find("照片结果：1 张"); ok {
		t.Fatal("关闭后照片结果页签不应继续出现")
	}
	if !tt.HasText("文件内容") {
		t.Fatal("关闭照片页签后应显示文件页签内容")
	}
	if !tt.HasText("找到的照片") {
		t.Fatal("关闭侧栏页签不应删除主对话中的照片结果")
	}

	if err := tt.Click("查看全部照片"); err != nil {
		t.Fatalf("从主对话重新打开照片结果：%v", err)
	}
	tt.Frame()
	if !photoSidebarIsOpen(m) || m.photoSelectedID.Peek() != 0 {
		t.Fatalf("查看全部应重新打开照片页签列表：open=%v tab=%v selected=%d",
			m.sidebarOpen.Peek(), m.sidebarTab.Peek(), m.photoSelectedID.Peek())
	}
	if _, ok := tt.Find("照片结果：1 张"); !ok {
		t.Fatal("重新打开后照片结果页签应重新出现")
	}
	uitest.CheckClean(t, tt)
}

func TestClosingOnlyPhotoTabHidesSidebar(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	s := m.Current()
	turn := NewTurn("t1", "找照片")
	addPhotoResultActivity(t, turn, "call-1", []agenttools.PhotoHit{{ID: 7, Caption: "海边日落"}})
	turn.Status.Set(TurnCompleted)
	s.Turns.Set([]*Turn{turn})
	m.Sessions.Set([]*Session{s})

	tt := ui.NewTesterWith(mountChat(m), 1100, 800, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("查看全部照片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !photoSidebarIsOpen(m) {
		t.Fatal("测试前置：照片页签应已打开")
	}
	if err := tt.Click("关闭照片结果页签"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.sidebarOpen.Peek() || m.sidebarHasContent() {
		t.Fatalf("关闭唯一页签后侧栏应收起：open=%v hasContent=%v",
			m.sidebarOpen.Peek(), m.sidebarHasContent())
	}
	if _, ok := tt.Find("打开侧栏"); !ok {
		t.Fatal("关闭唯一页签后，顶栏的侧栏入口仍应保留")
	}
	if err := tt.Click("打开侧栏"); err != nil {
		t.Fatalf("重新打开侧栏：%v", err)
	}
	tt.Frame()
	if !m.sidebarOpen.Peek() || m.sidebarHasContent() {
		t.Fatalf("点顶栏入口应展开空侧栏而不是恢复照片页签：open=%v hasContent=%v",
			m.sidebarOpen.Peek(), m.sidebarHasContent())
	}
	if !tt.HasText("暂无打开的页签") {
		t.Fatal("空侧栏应提示没有打开的页签")
	}
	if _, ok := tt.Find("照片结果：1 张"); ok {
		t.Fatal("点顶栏入口不应自动恢复已经关闭的照片页签")
	}
	if err := tt.Click("查看全部照片"); err != nil {
		t.Fatalf("从主对话结果重新打开照片页签：%v", err)
	}
	tt.Frame()
	if !photoSidebarIsOpen(m) {
		t.Fatal("查看全部照片应重新打开照片结果页签")
	}
	if _, ok := tt.Find("照片结果：1 张"); !ok {
		t.Fatal("重新打开后照片结果页签应恢复")
	}
}

// 右上角的侧栏入口始终显示；没有可打开的页签时也能展开空侧栏并再次收起。
func TestSidebarToggleAlwaysVisibleAndOpensEmptyPanel(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.Find("打开侧栏"); !ok {
		t.Fatal("右上角应始终显示侧栏入口")
	}
	if _, ok := tt.Find("侧栏页签栏"); ok {
		t.Fatal("默认应保持两栏，不显示侧栏页签栏")
	}
	if err := tt.Click("打开侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !m.sidebarOpen.Peek() {
		t.Fatal("点击右上角入口应能展开空侧栏")
	}
	if _, ok := tt.Find("侧栏页签栏"); !ok {
		t.Fatal("展开后应显示侧栏页签栏")
	}
	if !tt.HasText("暂无打开的页签") {
		t.Fatalf("空侧栏应显示占位说明：%v", tt.Texts())
	}
	if _, ok := tt.Find("收起侧栏"); !ok {
		t.Fatal("展开后入口应变为收起侧栏")
	}
	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.sidebarOpen.Peek() {
		t.Fatal("再次点击右上角入口应收起侧栏")
	}
	if _, ok := tt.Find("侧栏页签栏"); ok {
		t.Fatal("收起后不应显示侧栏页签栏")
	}
	uitest.CheckClean(t, tt)
}

// 开始新对话时回到默认两栏布局，不保留上一个会话打开的右侧栏。
func TestStartNewChatClosesRightSidebar(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	m.sidebarOpen.Set(true)
	m.startNewChat()
	if m.sidebarOpen.Peek() {
		t.Fatal("新对话应默认收起右侧栏")
	}
}
