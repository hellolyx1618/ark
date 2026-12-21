package tools

import (
	"os"
	"path/filepath"
	"strings"

	"ark/internal/config"
)

// sensitiveReadDirs 是主目录内默认拒绝读取的目录（相对主目录、大小写不敏感）。
// 这是凭据与浏览器/系统隐私数据的最小集合；新增敏感目录时在这里扩展。
var sensitiveReadDirs = [][]string{
	{".ssh"},
	{".gnupg"},
	{".aws"},
	{".azure"},
	{".kube"},
	{".docker"},
	{".myark"},
	{".password-store"},
	{".config", "gcloud"},
	{".config", "gh"},
	{".config", "op"},
	{".config", "1password"},
	{".local", "share", "keyrings"},
	{"library", "keychains"},
	{"library", "cookies"},
	{"library", "safari"},
	{"library", "mail"},
	{"library", "messages"},
	{"library", "application support", "google", "chrome"},
	{"library", "application support", "brave software"},
	{"library", "application support", "firefox"},
	{"library", "application support", "microsoft edge"},
	{"library", "application support", "arc"},
	{"library", "application support", "1password"},
	{"library", "application support", "bitwarden"},
}

var sensitiveReadNames = map[string]struct{}{
	".netrc":             {},
	".npmrc":             {},
	".pypirc":            {},
	".git-credentials":   {},
	".zsh_history":       {},
	".bash_history":      {},
	".history":           {},
	".python_history":    {},
	".node_repl_history": {},
	".psql_history":      {},
	".mysql_history":     {},
	".htpasswd":          {},
	"id_rsa":             {},
	"id_dsa":             {},
	"id_ecdsa":           {},
	"id_ed25519":         {},
}

var sensitiveReadSuffixes = []string{
	".pem",
	".key",
	".p12",
	".pfx",
	".jks",
	".kdbx",
	".keystore",
	".ppk",
	".gpg",
}

// isSensitiveReadPath 判断解析后的路径是否属于默认拒绝读取的敏感位置。
// 只用于主目录内的普通文件；contextFiles 的四个文件在调用本函数前已经单独放行。
func isSensitiveReadPath(path string) bool {
	clean := filepath.Clean(path)

	if paths, err := config.Load(); err == nil && strings.TrimSpace(paths.RootDir) != "" {
		if pathWithin(canonicalReadPath(paths.RootDir), clean) {
			return true
		}
	}

	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false
	}
	home = canonicalReadPath(home)
	rel, err := filepath.Rel(home, clean)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	parts := strings.Split(strings.ToLower(rel), string(filepath.Separator))
	for _, dir := range sensitiveReadDirs {
		if hasPathPrefix(parts, dir) {
			return true
		}
	}

	base := strings.ToLower(filepath.Base(clean))
	if _, ok := sensitiveReadNames[base]; ok {
		return true
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	for _, suffix := range sensitiveReadSuffixes {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

func canonicalReadPath(path string) string {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

func pathWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func hasPathPrefix(parts, prefix []string) bool {
	if len(parts) < len(prefix) {
		return false
	}
	for i := range prefix {
		if parts[i] != prefix[i] {
			return false
		}
	}
	return true
}
