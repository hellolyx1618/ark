package approval

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// TrustedRoots 返回当前配置的路径可信根副本（规范化后的绝对路径）。
func (g *Guard) TrustedRoots() []string {
	if g == nil {
		return nil
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return slices.Clone(g.trustedRoots)
}

// IsTrustedPath 报告路径是否位于任意一个可信根内（含根目录本身）。
// 可信根只消除“会话目录之外”这类位置审批原因：敏感路径、控制面保护文件与
// 高风险命令仍按各自规则判定。路径在比较前会展开 ~ 并解析符号链接。
func (g *Guard) IsTrustedPath(raw string) bool {
	if g == nil {
		return false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	target := canonicalPolicyPath(raw)
	if target == "" {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, root := range g.trustedRoots {
		if pathWithinRoot(root, target) {
			return true
		}
	}
	return false
}

// AddTrustedRoot 添加一个路径可信根并立即落盘。可信根必须是绝对路径或 ~/ 路径，
// 不能是文件系统根目录；重复添加幂等。
func (g *Guard) AddTrustedRoot(raw string) error {
	normalized, err := normalizeTrustedRoot(raw)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !slices.Contains(g.trustedRoots, normalized) {
		g.trustedRoots = append(g.trustedRoots, normalized)
	}
	return g.saveLocked()
}

// RemoveTrustedRoot 移除指定可信根并立即落盘；不存在时幂等返回 nil。
func (g *Guard) RemoveTrustedRoot(raw string) error {
	normalized, err := normalizeTrustedRoot(raw)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.trustedRoots = slices.DeleteFunc(g.trustedRoots, func(root string) bool {
		return root == normalized
	})
	return g.saveLocked()
}

func normalizeTrustedRoot(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return "", errors.New("可信根不能为空或包含 NUL")
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("展开 ~ 失败：%w", err)
		}
		if raw == "~" {
			raw = home
		} else {
			raw = filepath.Join(home, strings.TrimPrefix(raw, "~/"))
		}
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("可信根必须是绝对路径或 ~/ 路径：%s", raw)
	}
	canonical := canonicalPolicyPath(raw)
	if canonical == "" {
		return "", fmt.Errorf("可信根无效：%s", raw)
	}
	if filepath.Dir(canonical) == canonical {
		return "", fmt.Errorf("不能把文件系统根目录设为可信根：%s", raw)
	}
	return canonical, nil
}

// pathWithinRoot 判断 target 是否位于 root 之内（含 root 本身），按路径层级比较。
func pathWithinRoot(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	if target == root {
		return true
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// canonicalPolicyPath 展开 ~，并解析路径中已存在部分的符号链接，再拼回尚不存在
// 的尾段。用于可信根比较：即使目标文件或目录还没创建，也能与可信根落在同一
// 真实路径下（例如 /var 与 /private/var 的别名）。
func canonicalPolicyPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return ""
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		if raw == "~" {
			raw = home
		} else {
			raw = filepath.Join(home, strings.TrimPrefix(raw, "~/"))
		}
	}
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		abs = filepath.Clean(raw)
	}
	current := abs
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}
