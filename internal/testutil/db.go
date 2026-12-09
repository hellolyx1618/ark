// Package testutil 提供跨包测试公用的辅助函数。
package testutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// DBPath 返回当前测试文件所在包目录下的 ark.db 路径。
// 路径固定在项目内，方便运行后检查；文件在测试前清理，测试结束后由 t.Cleanup 清理。
func DBPath(t testing.TB) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(1)
	if !ok {
		t.Fatal("无法确定测试文件位置")
	}
	path := filepath.Join(filepath.Dir(file), "ark.db")
	removeDB(path)
	t.Cleanup(func() { removeDB(path) })
	return path
}

func removeDB(path string) {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(path + suffix)
	}
}
