package tools

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/hellolyx1618/ark/internal/service"
)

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
