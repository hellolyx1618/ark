package approval

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuardTrustedRootsPersistAndMatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "allowlist.json")
	guard, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "work")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := guard.AddTrustedRoot(root); err != nil {
		t.Fatalf("AddTrustedRoot: %v", err)
	}
	if err := guard.AddTrustedRoot(root); err != nil {
		t.Fatalf("重复 AddTrustedRoot 应幂等：%v", err)
	}
	if roots := guard.TrustedRoots(); len(roots) != 1 {
		t.Fatalf("TrustedRoots = %v，期望去重后 1 项", roots)
	}
	if !guard.IsTrustedPath(root) || !guard.IsTrustedPath(filepath.Join(root, "sub", "a.txt")) {
		t.Fatal("可信根及其子路径应命中")
	}
	if guard.IsTrustedPath(root + "-other") {
		t.Fatal("同前缀但不是目录层级的路径不应命中")
	}
	if guard.IsTrustedPath(dir) {
		t.Fatal("可信根的父目录不应命中")
	}

	reloaded, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.IsTrustedPath(filepath.Join(root, "a.txt")) {
		t.Fatal("重新加载后可信根应保留")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"trusted_roots"`) {
		t.Fatalf("allowlist.json 应持久化 trusted_roots：%s", data)
	}

	if err := reloaded.RemoveTrustedRoot(root); err != nil {
		t.Fatal(err)
	}
	if reloaded.IsTrustedPath(root) {
		t.Fatal("移除后不应再命中可信根")
	}
	again, err := NewGuard(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.IsTrustedPath(root) || len(again.TrustedRoots()) != 0 {
		t.Fatal("移除后的可信根不应重新加载")
	}

	if err := guard.AddTrustedRoot("relative/dir"); err == nil {
		t.Fatal("相对路径不能作为可信根")
	}
	if err := guard.AddTrustedRoot(string(filepath.Separator)); err == nil {
		t.Fatal("文件系统根目录不能作为可信根")
	}
}

func TestGuardTrustedRootExpandsTilde(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	guard, err := NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := guard.AddTrustedRoot("~/project"); err != nil {
		t.Fatalf("AddTrustedRoot(~/project): %v", err)
	}
	if !guard.IsTrustedPath(root) || !guard.IsTrustedPath(filepath.Join(root, "a.txt")) {
		t.Fatalf("~/ 路径应展开为主目录后参与匹配：%v", guard.TrustedRoots())
	}
}

func TestGuardLoadsTrustedRootsFromJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	root := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"version":1,"rules":[],"trusted_roots":[%q]}`, root)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	guard, err := NewGuard(path)
	if err != nil {
		t.Fatalf("NewGuard: %v", err)
	}
	if !guard.IsTrustedPath(filepath.Join(root, "a.go")) {
		t.Fatal("应从 allowlist.json 加载 trusted_roots")
	}
}

func TestGuardRejectsInvalidTrustedRootInAllowlistFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "allowlist.json")
	body := `{"version":1,"rules":[],"trusted_roots":["relative/dir"]}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewGuard(path); err == nil {
		t.Fatal("非法可信根应导致加载失败")
	}
}
