package tools

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/hellolyx1618/ark/internal/service"

	"github.com/hellolyx1618/ark/internal/domain"
)

func newFileSearchTestEnv(t *testing.T) (*fileTools, string, string) {
	t.Helper()
	svc, home, ps := newReadPolicyTestEnv(t)
	rawSession, err := svc.SessionDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	ts := &fileTools{
		files:    svc.WorkspaceFileService,
		personal: ps,
		paths:    testPaths(t),
		guard:    newTestGuard(t),
	}
	return ts, canonicalReadPath(rawSession), canonicalReadPath(home)
}

func writeSearchTestFile(t *testing.T, p, content string) {
	t.Helper()
	writeReadPolicyFile(t, p, content)
}

func TestFileSearchToolsRegisteredReadOnly(t *testing.T) {
	svc, _, ps := newReadPolicyTestEnv(t)
	catalog := mustCatalog(t, FileTools(FileDeps{
		Files:    svc.WorkspaceFileService,
		Personal: ps,
		Paths:    testPaths(t),
		Approval: newTestGuard(t),
	}))
	for _, name := range []string{domain.ToolListDirectory, domain.ToolGlob, domain.ToolGrep} {
		meta := toolMetaByName(t, catalog, name)
		if !meta.ReadOnly {
			t.Errorf("%s 应注册为只读工具", name)
		}
	}
}

func TestListDirectoryPolicyAndOrder(t *testing.T) {
	ts, session, home := newFileSearchTestEnv(t)
	ctx := newTestToolContext("s1")
	writeSearchTestFile(t, filepath.Join(session, "b.txt"), "b")
	writeSearchTestFile(t, filepath.Join(session, "a.md"), "a")
	writeSearchTestFile(t, filepath.Join(session, "sub", "c.md"), "c")
	writeSearchTestFile(t, filepath.Join(session, ".hidden.txt"), "hidden")
	writeSearchTestFile(t, filepath.Join(session, ".hidden_dir", "d.txt"), "hidden dir")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeSearchTestFile(t, outside, "outside")
	if err := os.Symlink(outside, filepath.Join(session, "link.txt")); err != nil {
		t.Fatal(err)
	}

	got, err := ts.ListDirectory(ctx, ListDirectoryArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != session {
		t.Fatalf("默认根目录 = %q，期望会话目录 %q", got.Path, session)
	}
	wantNames := []string{"sub", "a.md", "b.txt"}
	names := make([]string, 0, len(got.Entries))
	for _, entry := range got.Entries {
		names = append(names, entry.Name)
	}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("目录项 = %v，期望 %v（目录在前且排除隐藏/敏感/符号链接）", names, wantNames)
	}
	if got.Count != len(wantNames) || got.Truncated {
		t.Fatalf("Count/Truncated 不正确：%+v", got)
	}

	withHidden, err := ts.ListDirectory(ctx, ListDirectoryArgs{IncludeHidden: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range withHidden.Entries {
		if entry.Name == "link.txt" {
			t.Errorf("include_hidden 仍应排除符号链接：%q", entry.Name)
		}
	}
	if !slices.Contains(entryNames(withHidden), ".hidden_dir") {
		t.Fatalf("include_hidden 应包含隐藏目录，实际 %v", entryNames(withHidden))
	}

	// 显式路径指向主目录内的普通目录。
	homeNotes := filepath.Join(home, "notes")
	writeSearchTestFile(t, filepath.Join(homeNotes, "note.md"), "note")
	explicit, err := ts.ListDirectory(ctx, ListDirectoryArgs{Path: homeNotes})
	if err != nil || explicit.Path != homeNotes || explicit.Count != 1 {
		t.Fatalf("主目录内显式路径应可列出：%+v / %v", explicit, err)
	}

	// 主目录本身也属于允许访问的范围。
	homeRoot, err := ts.ListDirectory(ctx, ListDirectoryArgs{Path: home})
	if err != nil || homeRoot.Path != home {
		t.Fatalf("主目录本身应可列出：%+v / %v", homeRoot, err)
	}

	for _, tc := range []struct {
		name, path string
		want       error
	}{
		{"relative", "relative/dir", ErrInvalidArgs},
		{"file as dir", filepath.Join(session, "a.md"), ErrInvalidArgs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ts.ListDirectory(ctx, ListDirectoryArgs{Path: tc.path})
			if tc.want != nil {
				if !errors.Is(err, tc.want) {
					t.Fatalf("err = %v，期望 %v", err, tc.want)
				}
			} else if err == nil {
				t.Fatal("应拒绝越界路径")
			}
		})
	}

	// 主目录外普通目录免审批直接列出。
	outsideDir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(outsideDir); err == nil {
		outsideDir = resolved
	}
	writeSearchTestFile(t, filepath.Join(outsideDir, "outside.md"), "outside")
	listed, err := ts.ListDirectory(ctx, ListDirectoryArgs{Path: outsideDir})
	if err != nil || listed.Path != outsideDir || listed.Count != 1 || len(ctx.hints) != 0 {
		t.Fatalf("主目录外目录应免审批列出：%+v / %v / %v", listed, err, ctx.hints)
	}

	// 主目录内的敏感目录需先审批。
	sensitiveDir := filepath.Join(home, ".myark")
	writeSearchTestFile(t, filepath.Join(sensitiveDir, "notes.md"), "key")
	pendingCtx := newTestToolContext("s1")
	pending, err := ts.ListDirectory(pendingCtx, ListDirectoryArgs{Path: sensitiveDir})
	if err != nil {
		t.Fatalf("敏感目录应先进入审批：%v", err)
	}
	if pending.Path != sensitiveDir || len(pending.Entries) != 0 || len(pendingCtx.hints) != 1 {
		t.Fatalf("敏感目录应返回待审批结果：%+v / %v", pending, pendingCtx.hints)
	}
	approved := newTestToolContext("s1")
	approved.confirmation = &toolconfirmation.ToolConfirmation{Confirmed: true}
	listedSensitive, err := ts.ListDirectory(approved, ListDirectoryArgs{Path: sensitiveDir})
	if err != nil || listedSensitive.Path != sensitiveDir || len(approved.hints) != 0 {
		t.Fatalf("批准后应可列出敏感目录：%+v / %v / %v", listedSensitive, err, approved.hints)
	}
}

func entryNames(r ListDirectoryResult) []string {
	out := make([]string, 0, len(r.Entries))
	for _, entry := range r.Entries {
		out = append(out, entry.Name)
	}
	return out
}

func TestGlobFilesPatternsAndLimits(t *testing.T) {
	ts, session, _ := newFileSearchTestEnv(t)
	ctx := newTestToolContext("s1")
	files := []string{
		"a.md",
		"notes/b.md",
		"notes/deep/c.go",
		".hidden/d.md",
	}
	for _, rel := range files {
		writeSearchTestFile(t, filepath.Join(session, rel), "content")
	}
	outside := filepath.Join(t.TempDir(), "outside.go")
	writeSearchTestFile(t, outside, "outside")
	if err := os.Symlink(outside, filepath.Join(session, "link.go")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name          string
		pattern       string
		includeHidden bool
		maxResults    int
		want          []string
		truncated     bool
	}{
		{"base name", "*.md", false, 0, []string{"a.md", "notes/b.md"}, false},
		{"doublestar", "**/*.go", false, 0, []string{"notes/deep/c.go"}, false},
		{"relative path", "notes/*.md", false, 0, []string{"notes/b.md"}, false},
		{"hidden allowed", "*.md", true, 0, []string{".hidden/d.md", "a.md", "notes/b.md"}, false},
		{"limited", "*.md", false, 1, []string{"a.md"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ts.GlobFiles(ctx, GlobFilesArgs{
				Pattern: tc.pattern, IncludeHidden: tc.includeHidden, MaxResults: tc.maxResults,
			})
			if err != nil {
				t.Fatal(err)
			}
			want := make([]string, 0, len(tc.want))
			for _, rel := range tc.want {
				want = append(want, filepath.Join(session, rel))
			}
			if !slices.Equal(got.Paths, want) || got.Count != len(want) || got.Truncated != tc.truncated {
				t.Fatalf("got = %+v，期望 paths=%v truncated=%v", got, want, tc.truncated)
			}
		})
	}

	for _, args := range []GlobFilesArgs{
		{Pattern: ""},
		{Pattern: "["},
		{Pattern: "*.md", MaxResults: -1},
	} {
		if _, err := ts.GlobFiles(ctx, args); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("参数 %+v 应返回 ErrInvalidArgs，实际 %v", args, err)
		}
	}
}

func TestGrepFilesRegexLiteralCaseAndGlob(t *testing.T) {
	ts, session, _ := newFileSearchTestEnv(t)
	ctx := newTestToolContext("s1")
	writeSearchTestFile(t, filepath.Join(session, "a.go"), "TODO: fix\nfoo TODO\nno match\n")
	writeSearchTestFile(t, filepath.Join(session, "notes", "b.md"), "todo in notes\n")
	writeSearchTestFile(t, filepath.Join(session, "notes", "c.md"), "literal a.b\nregex axb\n")
	writeSearchTestFile(t, filepath.Join(session, "bin.dat"), "TODO\x00binary")
	writeSearchTestFile(t, filepath.Join(session, ".hidden", "d.md"), "TODO hidden")

	got, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "TODO"})
	if err != nil {
		t.Fatal(err)
	}
	want := []GrepMatch{
		{Path: filepath.Join(session, "a.go"), Line: 1, Text: "TODO: fix"},
		{Path: filepath.Join(session, "a.go"), Line: 2, Text: "foo TODO"},
	}
	if !slices.Equal(got.Matches, want) || got.Count != 2 || got.Truncated {
		t.Fatalf("默认正则匹配 = %+v，期望 %+v", got, want)
	}
	if got.FilesSearched != 3 {
		t.Fatalf("FilesSearched = %d，期望 3（跳过二进制与隐藏目录）", got.FilesSearched)
	}

	ci, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "todo", IgnoreCase: true})
	if err != nil || ci.Count != 3 {
		t.Fatalf("忽略大小写应命中 3 处：%+v / %v", ci, err)
	}
	globs, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "todo", IgnoreCase: true, Glob: "*.md"})
	if err != nil || globs.Count != 1 || globs.Matches[0].Path != filepath.Join(session, "notes", "b.md") {
		t.Fatalf("glob 过滤应只命中 notes/b.md：%+v / %v", globs, err)
	}
	literal, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "a.b", Literal: true})
	if err != nil || literal.Count != 1 || literal.Matches[0].Text != "literal a.b" {
		t.Fatalf("字面量匹配不应把点当正则：%+v / %v", literal, err)
	}
	hidden, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "TODO", IncludeHidden: true})
	if err != nil || hidden.Count != 3 {
		t.Fatalf("include_hidden 应包含隐藏目录：%+v / %v", hidden, err)
	}
	limited, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "todo", IgnoreCase: true, MaxResults: 2})
	if err != nil || limited.Count != 2 || !limited.Truncated {
		t.Fatalf("结果上限应标记截断：%+v / %v", limited, err)
	}

	for _, args := range []GrepFilesArgs{
		{Pattern: ""},
		{Pattern: "["},
		{Pattern: "TODO", Glob: "["},
		{Pattern: "TODO", MaxResults: -1},
	} {
		if _, err := ts.GrepFiles(ctx, args); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("参数 %+v 应返回 ErrInvalidArgs，实际 %v", args, err)
		}
	}
}

func TestGrepFilesSkipsOversizedFileAndClipsLongLine(t *testing.T) {
	ts, session, _ := newFileSearchTestEnv(t)
	ctx := newTestToolContext("s1")
	writeSearchTestFile(t, filepath.Join(session, "huge.txt"), strings.Repeat("a", maxSearchFileBytes+1))
	writeSearchTestFile(t, filepath.Join(session, "long.txt"), "HEADER"+strings.Repeat("中", maxSearchLineRunes+10)+"FOOTER")

	got, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "HEADER|FOOTER"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || got.FilesSearched != 1 || got.Count != 1 {
		t.Fatalf("超大文件应跳过并标记截断：%+v", got)
	}
	if !strings.HasSuffix(got.Matches[0].Text, "…") || len([]rune(got.Matches[0].Text)) != maxSearchLineRunes+1 {
		t.Fatalf("长行应截断到 %d 字符并加省略号，实际 %d 字符", maxSearchLineRunes, len([]rune(got.Matches[0].Text)))
	}
}

func TestFileSearchSymlinkDirectoryIsNotFollowed(t *testing.T) {
	ts, session, _ := newFileSearchTestEnv(t)
	ctx := newTestToolContext("s1")
	outside := t.TempDir()
	writeSearchTestFile(t, filepath.Join(outside, "secret.md"), "TODO outside")
	if err := os.Symlink(outside, filepath.Join(session, "outside_link")); err != nil {
		t.Fatal(err)
	}
	glob, err := ts.GlobFiles(ctx, GlobFilesArgs{Pattern: "*.md"})
	if err != nil || glob.Count != 0 {
		t.Fatalf("符号链接目录不应被遍历：%+v / %v", glob, err)
	}
	grep, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "TODO"})
	if err != nil || grep.Count != 0 {
		t.Fatalf("符号链接目录不应被检索：%+v / %v", grep, err)
	}
}

func TestFileSearchSkipsDependencyDirsAndSupportsSingleFileGrep(t *testing.T) {
	ts, session, _ := newFileSearchTestEnv(t)
	ctx := newTestToolContext("s1")
	writeSearchTestFile(t, filepath.Join(session, "app.go"), "TODO app\n")
	writeSearchTestFile(t, filepath.Join(session, "node_modules", "dep.js"), "TODO dep\n")
	writeSearchTestFile(t, filepath.Join(session, "vendor", "lib.go"), "TODO vendor\n")
	writeSearchTestFile(t, filepath.Join(session, ".git", "config"), "TODO git\n")

	glob, err := ts.GlobFiles(ctx, GlobFilesArgs{Pattern: "*", IncludeHidden: true})
	if err != nil || glob.Count != 1 || glob.Paths[0] != filepath.Join(session, "app.go") {
		t.Fatalf("依赖与仓库元数据目录应始终跳过：%+v / %v", glob, err)
	}
	grep, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "TODO", IncludeHidden: true})
	if err != nil || grep.Count != 1 || grep.Matches[0].Path != filepath.Join(session, "app.go") {
		t.Fatalf("grep 不应检索依赖与仓库元数据目录：%+v / %v", grep, err)
	}
	single, err := ts.GrepFiles(ctx, GrepFilesArgs{Path: filepath.Join(session, "app.go"), Pattern: "TODO"})
	if err != nil || single.Count != 1 || single.FilesSearched != 1 {
		t.Fatalf("单文件模式应只检索指定文件：%+v / %v", single, err)
	}
}

func TestSearchEntryAllowedSkipsSensitiveDataRoot(t *testing.T) {
	ts, _, home := newFileSearchTestEnv(t)
	if !ts.searchEntryAllowed("notes.md", filepath.Join(home, ".myark", "notes.md"), false, true) {
		t.Fatal("数据根目录内的文件即使 include_hidden=true 也应跳过")
	}
	if !ts.searchEntryAllowed("node_modules", filepath.Join(home, "node_modules"), true, true) {
		t.Fatal("依赖目录即使 include_hidden=true 也应跳过")
	}
	if !ts.searchEntryAllowed(".hidden", filepath.Join(home, ".hidden"), true, false) {
		t.Fatal("默认应跳过隐藏目录")
	}
	if ts.searchEntryAllowed(".hidden", filepath.Join(home, ".hidden"), true, true) {
		t.Fatal("include_hidden=true 应允许普通隐藏目录")
	}
}

func TestFileSearchRequiresWorkspaceService(t *testing.T) {
	ts := &fileTools{personal: newTestPersonal(t), guard: newTestGuard(t)}
	ctx := newTestToolContext("s1")
	if _, err := ts.ListDirectory(ctx, ListDirectoryArgs{}); !errors.Is(err, service.ErrNotImplemented) {
		t.Fatalf("缺少文件服务时应返回 ErrNotImplemented，实际 %v", err)
	}
	if _, err := ts.GlobFiles(ctx, GlobFilesArgs{Pattern: "*.md"}); !errors.Is(err, service.ErrNotImplemented) {
		t.Fatalf("缺少文件服务时应返回 ErrNotImplemented，实际 %v", err)
	}
	if _, err := ts.GrepFiles(ctx, GrepFilesArgs{Pattern: "TODO"}); !errors.Is(err, service.ErrNotImplemented) {
		t.Fatalf("缺少文件服务时应返回 ErrNotImplemented，实际 %v", err)
	}
}
