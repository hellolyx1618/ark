package tools

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
)

func newReadPolicyTestEnv(t *testing.T) (*testServices, string, *contextfiles.Store) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("ARK_ROOT_DIR", filepath.Join(root, ".myark"))
	st, err := store.InitWithWorkspaceRoot(filepath.Join(root, "ark.db"), filepath.Join(root, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := newTestService(t, st, nil)
	ps := newTestPersonalAt(t, filepath.Join(root, ".myark"))
	return svc, root, ps
}

func writeReadPolicyFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadFilePolicy(t *testing.T) {
	svc, root, ps := newReadPolicyTestEnv(t)
	tools := NewTools(ToolDeps{WorkspaceFiles: svc.WorkspaceFileService, ContextFiles: ps, Paths: testPaths(t)})
	ctx := newTestToolContext("s1")

	homeFile := filepath.Join(root, "notes", "readme.txt")
	writeReadPolicyFile(t, homeFile, "主目录内的普通文件")
	got, err := tools.ReadFile(ctx, ReadFileArgs{Path: homeFile})
	if err != nil || got.Content != "主目录内的普通文件" {
		t.Fatalf("主目录内的非敏感文件应直接可读：%+v / %v", got, err)
	}

	for _, path := range []string{
		filepath.Join(root, ".ssh", "id_rsa"),
		filepath.Join(root, ".env"),
		filepath.Join(root, ".myark", "langfuse.json"),
		filepath.Join(root, "notes", "secret.pem"),
	} {
		writeReadPolicyFile(t, path, "secret")
		if _, err := tools.ReadFile(ctx, ReadFileArgs{Path: path}); !errors.Is(err, errSensitiveRead) {
			t.Errorf("%s 应被敏感路径策略拒绝，实际 %v", path, err)
		}
	}

	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeReadPolicyFile(t, outside, "outside")
	if _, err := tools.ReadFile(ctx, ReadFileArgs{Path: outside}); err == nil {
		t.Fatal("主目录外的文件应被拒绝")
	}

	if err := ps.Write(contextfiles.User, "- 性别：男\n"); err != nil {
		t.Fatal(err)
	}
	personalPath := ps.Path(contextfiles.User)
	got, err = tools.ReadFile(ctx, ReadFileArgs{Path: personalPath})
	if err != nil || got.Content != "- 性别：男\n" {
		t.Fatalf("个人上下文文件应直接可读：%+v / %v", got, err)
	}
}

func TestReadFileWindowPaginatesUTF8(t *testing.T) {
	svc, root, ps := newReadPolicyTestEnv(t)
	tools := NewTools(ToolDeps{WorkspaceFiles: svc.WorkspaceFileService, ContextFiles: ps, Paths: testPaths(t)})
	ctx := newTestToolContext("s1")
	content := strings.Repeat("记a忆b", 3000)
	path := filepath.Join(root, "large.txt")
	writeReadPolicyFile(t, path, content)

	var got strings.Builder
	offset := int64(0)
	for pages := 0; ; pages++ {
		res, err := tools.ReadFile(ctx, ReadFileArgs{
			Path: path, Offset: offset, MaxBytes: 64,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !utf8.ValidString(res.Content) {
			t.Fatalf("分页截断不应切坏 UTF-8：%q", res.Content)
		}
		if res.TotalSize != int64(len(content)) {
			t.Fatalf("total_size = %d，期望 %d", res.TotalSize, len(content))
		}
		if pages == 0 && (!res.Truncated || res.NextOffset <= 0) {
			t.Fatalf("小窗口读取应标记截断并给出 next_offset：%+v", res)
		}
		got.WriteString(res.Content)
		if res.NextOffset == 0 {
			break
		}
		if res.NextOffset <= offset || pages > 1000 {
			t.Fatalf("next_offset 未前进：offset=%d next=%d", offset, res.NextOffset)
		}
		offset = res.NextOffset
	}
	if got.String() != content {
		t.Fatalf("分页读取内容不完整：got %d bytes, want %d", got.Len(), len(content))
	}

	binaryPath := filepath.Join(root, "binary.dat")
	writeReadPolicyFile(t, binaryPath, "abc\x00def")
	if _, err := tools.ReadFile(ctx, ReadFileArgs{Path: binaryPath}); err == nil {
		t.Fatal("包含 NUL 的二进制文件应被拒绝")
	}
}

func TestEditStillReadsFullFileBeyondReadWindow(t *testing.T) {
	svc, _, ps := newReadPolicyTestEnv(t)
	tools := NewTools(ToolDeps{WorkspaceFiles: svc.WorkspaceFileService, ContextFiles: ps, Paths: testPaths(t)})
	ctx := newTestToolContext("s1")
	dir, err := svc.WorkspaceFileService.SessionDir("s1")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "big.txt")
	content := strings.Repeat("x", 40000) + "END"
	writeReadPolicyFile(t, path, content)

	if _, err := tools.EditFile(ctx, EditFileArgs{
		Path:  path,
		Edits: []FileEdit{{Old: "END", New: "END!"}},
	}); err != nil {
		t.Fatalf("编辑大文件不应被 read_file 的 32KB 窗口截断：%v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content+"!" {
		t.Fatalf("编辑后文件不完整：got %d bytes", len(data))
	}
}

func TestReadFileClampsMaxBytesAndPaginates(t *testing.T) {
	svc, root, ps := newReadPolicyTestEnv(t)
	tools := NewTools(ToolDeps{WorkspaceFiles: svc.WorkspaceFileService, ContextFiles: ps, Paths: testPaths(t)})
	ctx := newTestToolContext("s1")
	content := strings.Repeat("a", 100+service.DefaultReadBytes+100)
	path := filepath.Join(root, "large.txt")
	writeReadPolicyFile(t, path, content)

	got, err := tools.ReadFile(ctx, ReadFileArgs{
		Path: path, Offset: 100, MaxBytes: service.MaxReadBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Content) != service.DefaultReadBytes {
		t.Fatalf("单次读取长度 = %d，期望被限制为 %d", len(got.Content), service.DefaultReadBytes)
	}
	if got.Size != int64(service.DefaultReadBytes) || got.TotalSize != int64(len(content)) {
		t.Fatalf("size/total_size 不正确：%+v", got)
	}
	if !got.Truncated || got.NextOffset != 100+int64(service.DefaultReadBytes) {
		t.Fatalf("截断标记或 next_offset 不正确：%+v", got)
	}
}

func TestReadFileClampKeepsUTF8(t *testing.T) {
	svc, root, ps := newReadPolicyTestEnv(t)
	tools := NewTools(ToolDeps{WorkspaceFiles: svc.WorkspaceFileService, ContextFiles: ps, Paths: testPaths(t)})
	ctx := newTestToolContext("s1")
	path := filepath.Join(root, "large.txt")
	writeReadPolicyFile(t, path, strings.Repeat("界", service.DefaultReadBytes))

	got, err := tools.ReadFile(ctx, ReadFileArgs{Path: path, MaxBytes: service.MaxReadBytes})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Content) > service.DefaultReadBytes || !got.Truncated {
		t.Fatalf("截断结果不正确：len=%d truncated=%v", len(got.Content), got.Truncated)
	}
	if len(got.Content) == 0 || !strings.HasPrefix(strings.Repeat("界", service.DefaultReadBytes), got.Content) {
		t.Fatal("截断结果破坏 UTF-8 或不是原内容前缀")
	}
}
