package chat

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestLinkGeneratedFilePaths(t *testing.T) {
	path := "/tmp/MyArk/2026-12-19-15-22-55/note.md"
	file := NewGeneratedFile("file-1", path, "note.md", "text/markdown", 10, false)
	link := "[note.md](" + generatedFileLinkPrefix + "file-1)"
	codeLink := "[`note.md`](" + generatedFileLinkPrefix + "file-1)"
	src := "笔记已写好，保存在 " + path + "。\n\n" +
		"```\n" + path + "\n```\n\n" +
		"行内代码 `" + path + "` 和 [已有链接](" + path + ")。\n\n" +
		"重复引用 " + path + "。\n"
	want := "笔记已写好，保存在 " + link + "。\n\n" +
		"```\n" + path + "\n```\n\n" +
		"行内代码 " + codeLink + " 和 [已有链接](" + path + ")。\n\n" +
		"重复引用 " + link + "。\n"
	if got := linkGeneratedFilePaths(src, []*GeneratedFile{file}, ""); got != want {
		t.Fatalf("生成文件路径链接不正确：\n得到：%s\n期望：%s", got, want)
	}
}

func TestLinkGeneratedFilePathsRequiresPathBoundary(t *testing.T) {
	path := "/tmp/MyArk/2026-12-19-15-22-55/note.md"
	file := NewGeneratedFile("file-1", path, "note.md", "text/markdown", 10, false)
	src := "备份在 " + path + ".bak，原文件在 " + path + "。"
	got := linkGeneratedFilePaths(src, []*GeneratedFile{file}, "")
	if got != "备份在 "+path+".bak，原文件在 [note.md]("+generatedFileLinkPrefix+"file-1)。" {
		t.Fatalf("不应链接更长路径的前缀：%s", got)
	}
}

func TestLinkGeneratedFilePathsAllowsTrailingSentencePeriod(t *testing.T) {
	path := "/tmp/MyArk/2026-12-19-15-22-55/note.md"
	file := NewGeneratedFile("file-1", path, "note.md", "text/markdown", 10, false)
	src := "Saved to " + path + ". Done."
	got := linkGeneratedFilePaths(src, []*GeneratedFile{file}, "")
	if got != "Saved to [note.md]("+generatedFileLinkPrefix+"file-1). Done." {
		t.Fatalf("英文句号前的路径应生成链接：%s", got)
	}
}

func TestLinkGeneratedFilePathsSupportsSpacesAndCJK(t *testing.T) {
	path := "/tmp/My Ark/2026-12-19-15-22-55/我的_笔记.md"
	file := NewGeneratedFile("file-1", path, "我的_笔记.md", "text/markdown", 10, false)
	got := linkGeneratedFilePaths("保存在 "+path+"。", []*GeneratedFile{file}, "")
	if want := "保存在 [我的_笔记.md](" + generatedFileLinkPrefix + "file-1)。"; got != want {
		t.Fatalf("含空格和中文的路径没有生成文件名链接：\n得到：%s\n期望：%s", got, want)
	}
}

func TestLinkGeneratedFilePathsSupportsShortHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("当前环境没有用户主目录")
	}
	path := filepath.Join(home, "MyArk", "2026-12-19-15-22-55", "note.md")
	short := "~/MyArk/2026-12-19-15-22-55/note.md"
	file := NewGeneratedFile("file-1", path, "note.md", "text/markdown", 10, false)
	got := linkGeneratedFilePaths("保存在 "+short+"。", []*GeneratedFile{file}, "")
	if want := "保存在 [note.md](" + generatedFileLinkPrefix + "file-1)。"; got != want {
		t.Fatalf("~/ 路径没有生成文件名链接：\n得到：%s\n期望：%s", got, want)
	}
}

func TestLinkExistingWorkspaceFilePaths(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "MyArk")
	dir := filepath.Join(workspace, "2026-12-23-15-30-06")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "command-test.txt")
	if err := os.WriteFile(path, []byte("run_command works"), 0o600); err != nil {
		t.Fatal(err)
	}
	spacePath := filepath.Join(dir, "another note.txt")
	if err := os.WriteFile(spacePath, []byte("note"), 0o600); err != nil {
		t.Fatal(err)
	}

	src := "写入位置：`" + path + "`（就是当前会话目录）\n\n也可以看 " + path + "。\n\n带空格的在 `" + spacePath + "`。\n"
	got := linkGeneratedFilePaths(src, nil, workspace)
	dest := filePathHref(path)
	want := "写入位置：[`command-test.txt`](" + dest + ")（就是当前会话目录）\n\n" +
		"也可以看 [command-test.txt](" + dest + ")。\n\n" +
		"带空格的在 [`another note.txt`](" + filePathHref(spacePath) + ")。\n"
	if got != want {
		t.Fatalf("工作区已有文件路径应显示为文件名链接：\n得到：%s\n期望：%s", got, want)
	}

	// 围栏代码块里的路径保持原样。
	block := "```\n" + path + "\n```\n"
	if got := linkGeneratedFilePaths(block, nil, workspace); got != block {
		t.Fatalf("围栏代码块中的路径不应变成链接：%s", got)
	}

	// 工作区外的文件即使存在也不能从正文链接打开。
	outside := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"外部 " + outside, "不存在 " + filepath.Join(dir, "missing.txt")} {
		if got := linkGeneratedFilePaths(text, nil, workspace); got != text {
			t.Fatalf("不应链接工作区外或不存在的路径：%s", got)
		}
	}

	// 软链接指向工作区外时同样拒绝。
	linkPath := filepath.Join(dir, "escape.txt")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Fatal(err)
	}
	if got := linkGeneratedFilePaths("链接 "+linkPath, nil, workspace); got != "链接 "+linkPath {
		t.Fatalf("指向工作区外的软链接不应被链接化：%s", got)
	}
}

func TestExplicitFilePathLinkOpensSidebar(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("当前环境没有用户主目录")
	}
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	sess := m.Current()
	path := filepath.Join(home, "MyArk", "2026-12-19-15-22-55", "note.md")
	file := NewGeneratedFile("file-1", path, "note.md", "text/markdown", 10, false)
	sess.Files.Set([]*GeneratedFile{file})
	m.sidebarOpen.Set(false)

	m.followLink("~/MyArk/2026-12-19-15-22-55/note.md")
	if m.fileSelectedID.Peek() != "file-1" || !m.sidebarOpen.Peek() || m.sidebarTab.Peek() != sidebarTabFiles {
		t.Fatalf("显式文件链接应打开侧栏文件页签：file=%q open=%v tab=%v",
			m.fileSelectedID.Peek(), m.sidebarOpen.Peek(), m.sidebarTab.Peek())
	}
}

// TestGeneratedFilePathLinkOpensSidebar 通过实际渲染后的可访问链接点击，
// 确认正文里的文件地址会选中文件并展开右侧生成物栏。
func TestGeneratedFilePathLinkOpensSidebar(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	sess := m.Current()
	path := "/tmp/My Ark/2026-12-19-15-22-55/我的_笔记.md"
	file := NewGeneratedFile("file-1", path, "我的_笔记.md", "text/markdown", 10, false)
	sess.Files.Set([]*GeneratedFile{file})
	turn := NewTurn("t1", "问题")
	turn.Final.Set("笔记已写好，保存在 " + path + "。")
	sess.Turns.Set([]*Turn{turn})
	m.sidebarOpen.Set(false)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Advance(time.Second)

	if _, ok := tt.AccessByRole(ui.RoleLink, "我的_笔记.md"); ok {
		t.Fatal("生成中的正文不应提前把路径变成链接")
	}
	turn.Status.Set(TurnCompleted)
	tt.Frame()
	tt.Advance(time.Second)

	link, ok := tt.AccessByRole(ui.RoleLink, "我的_笔记.md")
	if !ok {
		t.Fatalf("正文中没有以文件名显示的可访问文件链接，文本：%v", tt.Texts())
	}
	tt.ClickAt(link.Bounds.Center())
	tt.Frame()
	if m.fileSelectedID.Peek() != "file-1" || !m.sidebarOpen.Peek() || m.sidebarTab.Peek() != sidebarTabFiles {
		t.Fatalf("点击文件链接应选中并打开侧栏文件页签：file=%q open=%v tab=%v",
			m.fileSelectedID.Peek(), m.sidebarOpen.Peek(), m.sidebarTab.Peek())
	}
	if len(tt.OpenedURLs()) != 0 {
		t.Fatalf("文件链接不应交给系统打开：%v", tt.OpenedURLs())
	}
	uitest.CheckClean(t, tt)
}

func TestGeneratedFileCodePathLinkOpensSidebar(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	sess := m.Current()
	path := "/tmp/MyArk/2026-12-19-15-22-55/note.md"
	file := NewGeneratedFile("file-1", path, "note.md", "text/markdown", 10, false)
	sess.Files.Set([]*GeneratedFile{file})
	turn := NewTurn("t1", "问题")
	turn.Final.Set("这次写到 `" + path + "`。")
	turn.Status.Set(TurnCompleted)
	sess.Turns.Set([]*Turn{turn})
	m.sidebarOpen.Set(false)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Advance(time.Second)

	link, ok := tt.AccessByRole(ui.RoleLink, "note.md")
	if !ok {
		t.Fatalf("行内代码中的路径没有变成文件名链接，文本：%v", tt.Texts())
	}
	tt.ClickAt(link.Bounds.Center())
	tt.Frame()
	if m.fileSelectedID.Peek() != "file-1" || !m.sidebarOpen.Peek() || m.sidebarTab.Peek() != sidebarTabFiles {
		t.Fatalf("点击行内代码路径应打开侧栏文件页签：file=%q open=%v tab=%v",
			m.fileSelectedID.Peek(), m.sidebarOpen.Peek(), m.sidebarTab.Peek())
	}
	uitest.CheckClean(t, tt)
}

// TestExistingWorkspaceFileLinkOpensSidebar 覆盖 run_command 创建、没有进入
// agent_session_files 索引的文件：点击正文文件名应打开侧栏并预览内容。
func TestExistingWorkspaceFileLinkOpensSidebar(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "MyArk")
	dir := filepath.Join(workspace, "2026-12-23-15-30-06")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "command-test.txt")
	if err := os.WriteFile(path, []byte("run_command works"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel(nil, nil, nil, nil, config.Paths{
		RootDir:      filepath.Join(root, ".myark"),
		WorkspaceDir: workspace,
	})
	sess := m.Current()
	turn := NewTurn("t1", "问题")
	turn.Final.Set("写入位置：`" + path + "`（就是当前会话目录）")
	turn.Status.Set(TurnCompleted)
	sess.Turns.Set([]*Turn{turn})
	m.sidebarOpen.Set(false)

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	tt.Advance(time.Second)

	link, ok := tt.AccessByRole(ui.RoleLink, "command-test.txt")
	if !ok {
		t.Fatalf("正文中没有 command-test.txt 链接，文本：%v", tt.Texts())
	}
	if tt.HasText(path) {
		t.Fatalf("正文链接应只显示文件名，不应继续铺完整路径：%v", tt.Texts())
	}
	tt.ClickAt(link.Bounds.Center())
	tt.Frame()
	if !m.sidebarOpen.Peek() || m.sidebarTab.Peek() != sidebarTabFiles {
		t.Fatalf("点击文件链接应打开侧栏文件页签：open=%v tab=%v", m.sidebarOpen.Peek(), m.sidebarTab.Peek())
	}
	f := m.activeFile.Peek()
	if f == nil || f.Name != "command-test.txt" || f.Content.Peek() != "run_command works" {
		t.Fatalf("侧栏应选中磁盘上的文件并显示内容：%+v", f)
	}
	if !tt.HasText("run_command works") {
		t.Fatalf("侧栏没有显示文件内容：%v", tt.Texts())
	}
	if len(tt.OpenedURLs()) != 0 {
		t.Fatalf("文件链接不应交给系统打开：%v", tt.OpenedURLs())
	}
	uitest.CheckClean(t, tt)
}

func TestExistingWorkspaceFileWithSpacesLinkOpensSidebar(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "My Ark")
	dir := filepath.Join(workspace, "2026-12-23-15-30-06")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "命令 结果.txt")
	if err := os.WriteFile(path, []byte("空格路径内容"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel(nil, nil, nil, nil, config.Paths{RootDir: filepath.Join(root, ".myark"), WorkspaceDir: workspace})
	sess := m.Current()
	turn := NewTurn("t1", "问题")
	turn.Final.Set("结果在 `" + path + "`。")
	turn.Status.Set(TurnCompleted)
	sess.Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	tt.Advance(time.Second)

	link, ok := tt.AccessByRole(ui.RoleLink, "命令 结果.txt")
	if !ok {
		t.Fatalf("含空格和中文的路径没有变成文件名链接，文本：%v", tt.Texts())
	}
	tt.ClickAt(link.Bounds.Center())
	tt.Frame()
	f := m.activeFile.Peek()
	if f == nil || f.Name != "命令 结果.txt" || f.Content.Peek() != "空格路径内容" {
		t.Fatalf("含空格的文件链接应在侧栏打开：%+v", f)
	}
	uitest.CheckClean(t, tt)
}

func TestExternalMarkdownLinkStillOpens(t *testing.T) {
	m := NewModel(nil, nil, nil, nil, testPaths(t))
	sess := m.Current()
	turn := NewTurn("t1", "问题")
	turn.Final.Set("参考 [文档](https://example.com/guide)。")
	turn.Status.Set(TurnCompleted)
	sess.Turns.Set([]*Turn{turn})

	tt := ui.NewTesterWith(mountChat(m), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Advance(time.Second)
	link, ok := tt.AccessByRole(ui.RoleLink, "文档")
	if !ok {
		t.Fatal("外部链接不在可访问树中")
	}
	tt.ClickAt(link.Bounds.Center())
	if urls := tt.OpenedURLs(); len(urls) != 1 || urls[0] != "https://example.com/guide" {
		t.Fatalf("外部链接应交给系统打开：%v", urls)
	}
	uitest.CheckClean(t, tt)
}
