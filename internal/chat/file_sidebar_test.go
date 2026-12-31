package chat

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uitest"
)

func fileSidebarTestFile(id, name, path, content string) *GeneratedFile {
	f := NewGeneratedFile(id, path, name, "text/plain", int64(len([]byte(content))), false)
	f.Content.Set(content)
	return f
}

func TestFileSidebarShowsCurrentFileAndLoadsContent(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	m.sidebarOpen.Set(true) // 本用例只看打开后的展示；默认关闭由点击文件的用例覆盖
	s := NewSession("s1", "测试")
	a := fileSidebarTestFile("file-a", "a.txt", "/Users/example/MyArk/session/a.txt", "当前内容")
	b := fileSidebarTestFile("file-b", "b.txt", "/Users/example/MyArk/session/b.txt", "b内容")
	s.Files.Set([]*GeneratedFile{a, b})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if !tt.HasText("a.txt") || !tt.HasText("当前内容") {
		t.Fatal("侧栏应展示当前会话索引中的真实文件和内容")
	}
	if tt.HasText("text/plain") {
		t.Fatal("文件名下方不应显示文件类型")
	}
	if tt.HasText("/Users/example/MyArk/session/a.txt") {
		t.Fatal("文件路径不应作为独立正文显示，只应放在悬浮提示里")
	}
	if _, ok := tt.Find("文件路径图标"); !ok {
		t.Fatal("文件名右侧应显示文件路径图标")
	}
	if tt.HasText("a.txt · v") {
		t.Fatal("方案 A 的生成物不应显示版本号")
	}
	if err := tt.Hover("文件路径图标"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("/Users/example/MyArk/session/a.txt") {
		t.Fatal("悬浮文件路径图标应显示完整路径")
	}
	titleBar, ok := tt.Find("对话标题栏")
	if !ok {
		t.Fatal("找不到对话标题栏")
	}
	tabBar, ok := tt.Find("侧栏页签栏")
	if !ok {
		t.Fatal("找不到侧栏页签栏")
	}
	if tabBar.Y != titleBar.Y || tabBar.H != titleBar.H {
		t.Fatalf("标题栏与页签栏的分隔线应对齐：标题栏 y=%v h=%v，页签栏 y=%v h=%v", titleBar.Y, titleBar.H, tabBar.Y, tabBar.H)
	}

	if err := tt.Click("交付文件：b.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("b内容") {
		t.Fatal("点击侧栏文件应切换到对应文件内容")
	}

	if err := tt.Click("收起侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("b内容") {
		t.Fatal("收起侧栏后不应继续展示生成物内容")
	}
	if _, ok := tt.Find("侧栏图标"); !ok {
		t.Fatal("收起侧栏后右上角应显示打开侧栏的方块图标")
	}
	if err := tt.Click("打开侧栏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("b内容") {
		t.Fatal("点击右上角图标后应重新打开侧栏并保留选中文件")
	}
	uitest.CheckClean(t, tt)
}

func TestFileCardOpensSidebarAndSelectsFile(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	s := NewSession("s1", "测试")
	a := fileSidebarTestFile("file-a", "a.txt", "/Users/example/MyArk/session/a.txt", "a内容")
	b := fileSidebarTestFile("file-b", "b.txt", "/Users/example/MyArk/session/b.txt", "b内容")
	s.Files.Set([]*GeneratedFile{a, b})
	turn := NewTurn("t1", "写文件")
	turn.FileIDs.Set([]string{b.ID})
	turn.Status.Set(TurnCompleted)
	s.Turns.Set([]*Turn{turn})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if m.sidebarOpen.Peek() {
		t.Fatal("生成物侧栏默认应关闭，不能有文件就自动打开")
	}
	if tt.HasText("b内容") {
		t.Fatal("侧栏关闭时不应显示文件内容")
	}
	if _, ok := tt.Find("交付文件分割线"); !ok {
		t.Fatal("交付文件区域上方应有分割线")
	}
	if err := tt.Click("交付文件卡片：b.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.fileSelectedID.Peek() != b.ID || !m.sidebarOpen.Peek() || m.sidebarTab.Peek() != sidebarTabFiles {
		t.Fatalf("点击生成物卡片应打开侧栏并选中文件：file=%q open=%v tab=%v",
			m.fileSelectedID.Peek(), m.sidebarOpen.Peek(), m.sidebarTab.Peek())
	}
	if !tt.HasText("b内容") {
		t.Fatal("点击生成物卡片后侧栏应显示对应文件内容")
	}
	if tt.HasText("text/plain") {
		t.Fatal("生成物卡片不应显示文件类型")
	}
	if _, ok := tt.Find("交付文件路径图标"); !ok {
		t.Fatal("生成物卡片文件名右侧应显示路径图标")
	}
	uitest.CheckClean(t, tt)
}

func TestFileCardCopiesPathWithoutOpeningSidebar(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	s := NewSession("s1", "测试")
	b := fileSidebarTestFile("file-b", "b.txt", "/Users/example/MyArk/session/b.txt", "b内容")
	s.Files.Set([]*GeneratedFile{b})
	turn := NewTurn("t1", "写文件")
	turn.FileIDs.Set([]string{b.ID})
	turn.Status.Set(TurnCompleted)
	s.Turns.Set([]*Turn{turn})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	// 悬浮时提示里仍会给出完整路径。
	if err := tt.Hover("交付文件路径图标"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(b.Path) {
		t.Fatal("悬浮路径图标应显示完整路径")
	}
	tt.SetClipboard("")
	if err := tt.Click("复制文件路径"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != b.Path {
		t.Fatalf("点击路径图标应复制完整文件路径：got %q, want %q", got, b.Path)
	}
	if m.sidebarOpen.Peek() {
		t.Fatal("点击路径图标复制路径时不应打开侧栏")
	}
	uitest.CheckClean(t, tt)
}

func TestSidebarHeaderCopiesFilePath(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	m.sidebarOpen.Set(true)
	s := NewSession("s1", "测试")
	a := fileSidebarTestFile("file-a", "a.txt", "/Users/example/MyArk/session/a.txt", "当前内容")
	s.Files.Set([]*GeneratedFile{a})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	tt.SetClipboard("")
	if err := tt.Click("复制文件路径"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != a.Path {
		t.Fatalf("点击侧栏路径图标应复制完整文件路径：got %q, want %q", got, a.Path)
	}
	uitest.CheckClean(t, tt)
}

func TestDeliverablesAppearAfterTurnCompletes(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	s := NewSession("s1", "测试")
	f := fileSidebarTestFile("file-a", "note-4.md", "/Users/example/MyArk/session/note-4.md", "内容")
	s.Files.Set([]*GeneratedFile{f})
	turn := NewTurn("t1", "写文件")
	turn.FileIDs.Set([]string{f.ID})
	s.Turns.Set([]*Turn{turn})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.Find("交付文件卡片：note-4.md"); ok {
		t.Fatal("生成中不应提前显示交付文件")
	}
	if _, ok := tt.Find("交付文件分割线"); ok {
		t.Fatal("生成中不应显示交付文件分割线")
	}

	// 正文已经出现但这一轮还在运行（可能还有后续步骤），交付文件仍不展示。
	turn.Final.Set("写好了。")
	tt.Frame()
	if _, ok := tt.Find("交付文件卡片：note-4.md"); ok {
		t.Fatal("正文流式输出期间不应显示交付文件")
	}

	turn.Status.Set(TurnCompleted)
	tt.Frame()
	card, ok := tt.Find("交付文件卡片：note-4.md")
	if !ok {
		t.Fatal("这一轮结束后应显示交付文件")
	}
	divider, ok := tt.Find("交付文件分割线")
	if !ok {
		t.Fatal("这一轮结束后应显示交付文件分割线")
	}
	if card.Y < divider.Y+divider.H {
		t.Errorf("交付文件应在分割线下面：分割线 %v，卡片 %v", divider, card)
	}
	if tt.HasExactText("交付文件") {
		t.Error("交付文件区域不应再显示标题")
	}
	uitest.CheckClean(t, tt)
}

func TestFileSidebarDividerDrag(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	m.sidebarOpen.Set(true)
	s := NewSession("s1", "测试")
	f := fileSidebarTestFile("file-a", "a.txt", "/Users/example/MyArk/session/a.txt", "a内容")
	s.Files.Set([]*GeneratedFile{f})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	const windowWidth float32 = 1000
	tt := ui.NewTesterWith(mountChat(m), windowWidth, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	drag := func(toX float32) {
		from := ui.Point{X: windowWidth - m.sidebarWidth.Peek() - 0.5, Y: 350}
		tt.Drag(from, ui.Point{X: toX, Y: 350})
	}

	before := m.sidebarWidth.Peek()
	drag(windowWidth - before - 0.5 - 80)
	if got := m.sidebarWidth.Peek(); got < before+60 || got > before+100 {
		t.Fatalf("拖拽后生成物侧栏宽度 = %v，期望约 %v", got, before+80)
	}
	drag(0)
	if got := m.sidebarWidth.Peek(); got != maxSidebarWidth {
		t.Errorf("向左拖到底侧栏宽度 = %v，期望 %v", got, maxSidebarWidth)
	}
	drag(windowWidth)
	if got := m.sidebarWidth.Peek(); got != minSidebarWidth {
		t.Errorf("向右拖到底侧栏宽度 = %v，期望 %v", got, minSidebarWidth)
	}
	uitest.CheckClean(t, tt)
}

func TestFileSidebarPreviewsCodeFileWithEditor(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	m.sidebarOpen.Set(true)
	s := NewSession("s1", "测试")
	content := "package tb\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"
	code := fileSidebarTestFile("file-go", "limiter.go", "/Users/example/MyArk/session/limiter.go", content)
	plain := fileSidebarTestFile("file-txt", "原文.txt", "/Users/example/MyArk/session/原文.txt", "纯文本内容")
	s.Files.Set([]*GeneratedFile{code, plain})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if code.codeEditor == nil || !code.codeEditor.ReadOnly {
		t.Fatal("代码文件预览应创建只读编辑器")
	}
	if got := code.codeEditor.Buffer.String(); got != content {
		t.Fatalf("编辑器应载入文件内容：got %q", got)
	}
	if lang := code.codeEditor.Buffer.Language(); lang == nil || lang.Name != "Go" {
		t.Fatalf("编辑器应按扩展名识别 Go 语言：got %v", lang)
	}
	info, ok := tt.AccessNamed("交付文件内容")
	if !ok {
		t.Fatal("代码文件预览应以代码编辑器呈现")
	}
	if !strings.Contains(info.Value, "func Add(a, b int) int") {
		t.Fatalf("代码编辑器应向无障碍接口暴露代码内容，got %q", info.Value)
	}

	if err := tt.Click("交付文件：原文.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("纯文本内容") {
		t.Fatal("无法识别语言的文本仍应按纯文本预览")
	}
	if plain.codeEditor != nil {
		t.Fatal("普通文本不应创建代码编辑器")
	}
	editorState := code.codeEditor

	if err := tt.Click("交付文件：limiter.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if code.codeEditor != editorState {
		t.Fatal("切回代码页签应复用同一份编辑器状态")
	}
	// 磁盘文件更新后重新读取，编辑器只替换文本，不新建状态。
	updated := "package tb\n\nfunc Sub(a, b int) int { return a - b }\n"
	code.Content.Set("")
	tt.Frame()
	code.Content.Set(updated)
	tt.Frame()
	if code.codeEditor != editorState {
		t.Fatal("内容重新读取后应保留编辑器状态")
	}
	if got := code.codeEditor.Buffer.String(); got != updated {
		t.Fatalf("编辑器文本应跟随文件内容更新：got %q", got)
	}
	uitest.CheckClean(t, tt)
}

func TestFileSidebarRendersMarkdownPreview(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	m.sidebarOpen.Set(true)
	s := NewSession("s1", "测试")
	content := "# 结婚照拍摄日记\n\n**日期：2026-12-10**\n\n第一段。\n\n---\n\n- 第一项\n- 第二项\n"
	f := NewGeneratedFile("file-md", "/Users/example/MyArk/session/日记.md", "日记.md",
		"text/markdown; charset=utf-8", int64(len(content)), false)
	f.Content.Set(content)
	s.Files.Set([]*GeneratedFile{f})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	// Markdown 预览要按文档排版，不能把源码里的 #、** 和 --- 直接露出来。
	for _, source := range []string{"# 结婚照拍摄日记", "**日期：2026-12-10**", "---"} {
		if tt.HasText(source) {
			t.Fatalf("Markdown 预览不应原样显示源码 %q，当前文本：%v", source, tt.Texts())
		}
	}
	for _, want := range []string{"结婚照拍摄日记", "日期：2026-12-10", "第一段。", "第一项", "第二项"} {
		if !tt.HasText(want) {
			t.Fatalf("Markdown 预览应显示排版后的文本 %q，当前文本：%v", want, tt.Texts())
		}
	}
	uitest.CheckClean(t, tt)
}

func TestFileSidebarKeepsPlainTextPreviewVerbatim(t *testing.T) {
	m := NewModel(Deps{Paths: testPaths(t)})
	m.sidebarOpen.Set(true)
	s := NewSession("s1", "测试")
	content := "# 不是标题\n\n---\n"
	f := fileSidebarTestFile("file-txt", "原文.txt", "/Users/example/MyArk/session/原文.txt", content)
	s.Files.Set([]*GeneratedFile{f})
	m.sessionsByID[s.ID] = s
	m.sessionRt[s.ID] = newSessionRuntime(s)
	m.Sessions.Set([]*Session{s})
	m.ActiveID.Set(s.ID)

	tt := ui.NewTesterWith(mountChat(m), 1000, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !tt.HasText("# 不是标题") || !tt.HasText("---") {
		t.Fatalf("普通文本预览应保留原始内容，当前文本：%v", tt.Texts())
	}
	uitest.CheckClean(t, tt)
}

func TestIsMarkdownMime(t *testing.T) {
	for _, test := range []struct {
		mime string
		want bool
	}{
		{"text/markdown", true},
		{"text/markdown; charset=utf-8", true},
		{"text/x-markdown", true},
		{"TEXT/MARKDOWN", true},
		{"text/plain", false},
		{"application/json", false},
		{"text/markdown-extra", false},
		{"", false},
	} {
		if got := isMarkdownMime(test.mime); got != test.want {
			t.Errorf("isMarkdownMime(%q) = %v，期望 %v", test.mime, got, test.want)
		}
	}
}
