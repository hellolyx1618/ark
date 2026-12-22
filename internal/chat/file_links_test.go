package chat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/uitest"
)

func TestLinkGeneratedFilePaths(t *testing.T) {
	path := "/tmp/MyArk/2026-12-19-15-22-55/note.md"
	file := NewGeneratedFile("file-1", path, "note.md", "text/markdown", 10, false)
	link := "[" + path + "](" + generatedFileLinkPrefix + "file-1)"
	src := "笔记已写好，保存在 " + path + "。\n\n" +
		"```\n" + path + "\n```\n\n" +
		"行内代码 `" + path + "` 和 [已有链接](" + path + ")。\n\n" +
		"重复引用 " + path + "。\n"
	want := "笔记已写好，保存在 " + link + "。\n\n" +
		"```\n" + path + "\n```\n\n" +
		"行内代码 [`" + path + "`](" + generatedFileLinkPrefix + "file-1) 和 [已有链接](" + path + ")。\n\n" +
		"重复引用 " + link + "。\n"
	if got := linkGeneratedFilePaths(src, []*GeneratedFile{file}); got != want {
		t.Fatalf("生成文件路径链接不正确：\n得到：%s\n期望：%s", got, want)
	}
}

func TestLinkGeneratedFilePathsRequiresPathBoundary(t *testing.T) {
	path := "/tmp/MyArk/2026-12-19-15-22-55/note.md"
	file := NewGeneratedFile("file-1", path, "note.md", "text/markdown", 10, false)
	src := "备份在 " + path + ".bak，原文件在 " + path + "。"
	got := linkGeneratedFilePaths(src, []*GeneratedFile{file})
	if got != "备份在 "+path+".bak，原文件在 ["+path+"]("+generatedFileLinkPrefix+"file-1)。" {
		t.Fatalf("不应链接更长路径的前缀：%s", got)
	}
}

func TestLinkGeneratedFilePathsAllowsTrailingSentencePeriod(t *testing.T) {
	path := "/tmp/MyArk/2026-12-19-15-22-55/note.md"
	file := NewGeneratedFile("file-1", path, "note.md", "text/markdown", 10, false)
	src := "Saved to " + path + ". Done."
	got := linkGeneratedFilePaths(src, []*GeneratedFile{file})
	if got != "Saved to ["+path+"]("+generatedFileLinkPrefix+"file-1). Done." {
		t.Fatalf("英文句号前的路径应生成链接：%s", got)
	}
}

func TestLinkGeneratedFilePathsSupportsSpacesAndCJK(t *testing.T) {
	path := "/tmp/My Ark/2026-12-19-15-22-55/我的_笔记.md"
	file := NewGeneratedFile("file-1", path, "我的_笔记.md", "text/markdown", 10, false)
	got := linkGeneratedFilePaths("保存在 "+path+"。", []*GeneratedFile{file})
	if !strings.Contains(got, "](ark-file:file-1)") {
		t.Fatalf("含空格和中文的路径没有生成链接：%s", got)
	}
	if !strings.Contains(got, `[`+escapeMarkdownLinkText(path)+`]`) {
		t.Fatalf("链接文字应转义：%s", got)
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
	got := linkGeneratedFilePaths("保存在 "+short+"。", []*GeneratedFile{file})
	if !strings.Contains(got, "["+short+"]("+generatedFileLinkPrefix+"file-1)") {
		t.Fatalf("~/ 路径没有生成链接：%s", got)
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

	if _, ok := tt.AccessByRole(ui.RoleLink, path); ok {
		t.Fatal("生成中的正文不应提前把路径变成链接")
	}
	turn.Status.Set(TurnCompleted)
	tt.Frame()
	tt.Advance(time.Second)

	link, ok := tt.AccessByRole(ui.RoleLink, path)
	if !ok {
		t.Fatalf("正文中没有可访问的文件链接，文本：%v", tt.Texts())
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

	link, ok := tt.AccessByRole(ui.RoleLink, path)
	if !ok {
		t.Fatalf("行内代码中的路径没有变成链接，文本：%v", tt.Texts())
	}
	tt.ClickAt(link.Bounds.Center())
	tt.Frame()
	if m.fileSelectedID.Peek() != "file-1" || !m.sidebarOpen.Peek() || m.sidebarTab.Peek() != sidebarTabFiles {
		t.Fatalf("点击行内代码路径应打开侧栏文件页签：file=%q open=%v tab=%v",
			m.fileSelectedID.Peek(), m.sidebarOpen.Peek(), m.sidebarTab.Peek())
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
