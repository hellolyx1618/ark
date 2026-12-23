// Package originals 把来自临时目录或 Apple Photos 提供器的照片复制到
// Ark 自己的持久目录，原文件路径随后写入媒体库。
package originals

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// IsEphemeral 报告路径是否位于系统临时目录，或来自 macOS Photos 的临时提供器。
// 这类路径随时可能被系统清理，不适合直接写进媒体库。
func IsEphemeral(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	cleaned := filepath.Clean(path)
	slash := filepath.ToSlash(cleaned)
	if strings.Contains(slash, "/TemporaryItems/") || strings.Contains(slash, "com.apple.Photos.NSItemProvider") {
		return true
	}
	for _, root := range tempRoots() {
		if Within(cleaned, root) {
			return true
		}
	}
	return false
}

func tempRoots() []string {
	candidates := []string{os.TempDir(), "/tmp", "/var/tmp", "/private/tmp", "/private/var/tmp"}
	seen := make(map[string]bool)
	var roots []string
	add := func(root string) {
		if strings.TrimSpace(root) == "" {
			return
		}
		root = filepath.Clean(root)
		if seen[root] {
			return
		}
		seen[root] = true
		roots = append(roots, root)
	}
	for _, root := range candidates {
		add(root)
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			add(resolved)
		}
	}
	return roots
}

// Within 报告 path 是否在 dir 之下（不含 dir 本身）。
func Within(path, dir string) bool {
	path, dir = filepath.Clean(path), filepath.Clean(dir)
	if path == "" || dir == "" || path == "." || dir == "." {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Stash 把 src 复制到 dir，并返回复制后的稳定路径。
// 优先保留原文件名；同名但内容不同时追加内容哈希。重复复制同一内容会复用已有文件。
func Stash(src, dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("ark/originals: 目标目录为空")
	}
	info, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("ark/originals: 不是普通文件：%s", src)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}

	tmp, err := os.CreateTemp(dir, ".ark-copy-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	in, err := os.Open(src)
	if err != nil {
		_ = tmp.Close()
		return "", err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(tmp, h), in)
	closeInErr := in.Close()
	closeOutErr := tmp.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeInErr != nil {
		return "", closeInErr
	}
	if closeOutErr != nil {
		return "", closeOutErr
	}
	_ = os.Chtimes(tmpPath, info.ModTime(), info.ModTime())
	sum := hex.EncodeToString(h.Sum(nil))

	base := filepath.Base(src)
	if base == "" || base == "." || base == string(filepath.Separator) {
		base = "photo"
	}
	target, same, err := chooseTarget(dir, base, sum)
	if err != nil {
		return "", err
	}
	if same {
		return target, nil
	}
	// 用硬链接原子地占住目标名，避免并发导入时覆盖已有文件。
	if err := os.Link(tmpPath, target); err != nil {
		if _, statErr := os.Stat(target); statErr == nil {
			return "", fmt.Errorf("ark/originals: 目标文件已存在：%s", target)
		}
		if err := os.Rename(tmpPath, target); err != nil {
			return "", err
		}
		removeTmp = false
		return target, nil
	}
	removeTmp = false
	_ = os.Remove(tmpPath)
	return target, nil
}

func chooseTarget(dir, base, sum string) (path string, same bool, err error) {
	if base == "" || base == "." || base == ".." {
		base = "photo"
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem = "photo"
	}
	candidates := []string{base}
	for n := 8; n <= len(sum); n += 8 {
		candidates = append(candidates, stem+"-"+sum[:n]+ext)
	}
	for _, name := range candidates {
		target := filepath.Join(dir, name)
		info, statErr := os.Stat(target)
		if errors.Is(statErr, os.ErrNotExist) {
			return target, false, nil
		}
		if statErr != nil {
			return "", false, statErr
		}
		if info.Mode().IsRegular() && fileMatches(target, sum) {
			return target, true, nil
		}
	}
	return "", false, fmt.Errorf("ark/originals: 找不到可用的目标文件名：%s", base)
}

func fileMatches(path, sum string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == sum
}
