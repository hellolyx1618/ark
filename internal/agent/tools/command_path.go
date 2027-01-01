package tools

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/domain"
)

// maxCommandPathReasons 限制审批提示里列出的路径原因数量，避免一条长命令
// 把审批说明撑得不可读。
const maxCommandPathReasons = 4

// commandApprovalReasons 汇总 run_command 需要审批的原因。cwd 在会话目录与
// 可信根之外、命令包含高风险操作、命令涉及会话目录与可信根之外或敏感路径都会
// 产生原因；可信根只消除位置类原因，敏感路径与高风险操作仍然独立判定，会话
// 目录内的普通命令返回空。
func (t *commandTools) commandApprovalReasons(command, cwd, sessionDir string, inSession bool) []string {
	var reasons []string
	trustedCwd := inSession || t.guard.IsTrustedPath(cwd)
	if !trustedCwd {
		reasons = append(reasons, "cwd 在当前会话目录之外："+cwd)
	}
	if reason := domain.CommandApprovalReason(command); reason != "" {
		reasons = append(reasons, reason)
	}
	reasons = append(reasons, commandPathApprovalReasons(command, cwd, sessionDir, t.paths.RootDir, !trustedCwd, t.guard.TrustedRoots())...)
	return dedupeStrings(reasons)
}

func dedupeStrings(items []string) []string {
	if len(items) < 2 {
		return items
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

// commandApprovalConstraints 生成持久化审批约束：按命令精确绑定，命令效果与
// 目录有关时再绑定规范化后的 cwd。
func commandApprovalConstraints(command, cwd string, cwdMatters bool) *approval.Constraints {
	constraints := &approval.Constraints{ArgExact: map[string]any{"command": command}}
	if cwdMatters {
		constraints.ArgExact["cwd"] = cwd
	}
	return constraints
}

// commandApprovalHint 生成命令审批说明：命令、触发原因、可选的工作目录与超时。
// 审批原因在命令与工作目录之间单独成段，便于界面解析和用户快速判断原因。
func commandApprovalHint(command, cwd string, cwdMatters bool, reasons []string, timeout time.Duration) string {
	var b strings.Builder
	b.WriteString("运行本地命令（以当前用户身份在本机执行，不受沙箱限制）：\n\n")
	b.WriteString(command)
	if len(reasons) > 0 {
		b.WriteString("\n\n审批原因：")
		for _, reason := range reasons {
			b.WriteString("\n- ")
			b.WriteString(reason)
		}
	}
	if cwdMatters {
		b.WriteString("\n\n工作目录：")
		b.WriteString(cwd)
	}
	b.WriteString("\n超时：")
	b.WriteString(strconv.Itoa(int(timeout / time.Second)))
	b.WriteString(" 秒")
	return b.String()
}

// commandPathApprovalReasons 保守扫描命令里静态可识别的路径引用：绝对路径、
// 波浪号/ $HOME 路径、带目录的相对路径、通配符前缀、cd/pushd 目标以及重定向
// 目标。命中会话目录与可信根之外或敏感路径时返回原因；无法静态解析的路径变量
// 与 cd - 也保守要求审批。敏感路径即使位于会话目录或可信根内也会命中。这是
// 防误用的静态检查，不能替代沙箱。
func commandPathApprovalReasons(command, cwd, sessionDir, dataRoot string, skipWithinCwd bool, trustedRoots []string) []string {
	segments, ok := domain.SplitCommandSegments(command)
	if !ok {
		return nil
	}
	home, _ := os.UserHomeDir()
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	sessionRoot := canonicalCommandPath(sessionDir)
	currentDir := canonicalCommandPath(cwd)
	cwdRoot := currentDir
	var reasons []string
	seen := make(map[string]struct{}, 4)
	add := func(reason string) {
		if len(reasons) >= maxCommandPathReasons {
			return
		}
		if _, exists := seen[reason]; exists {
			return
		}
		seen[reason] = struct{}{}
		reasons = append(reasons, reason)
	}
	classify := func(resolved string) {
		resolved = canonicalCommandPath(resolved)
		if resolved == "/dev/null" {
			return
		}
		if isSensitiveReadPath(resolved, dataRoot) {
			add("命令涉及敏感路径：" + resolved)
			return
		}
		if pathWithin(sessionRoot, resolved) {
			return
		}
		for _, root := range trustedRoots {
			if pathWithin(root, resolved) {
				return
			}
		}
		if skipWithinCwd && pathWithin(cwdRoot, resolved) {
			return
		}
		add("命令涉及会话目录之外的路径：" + resolved)
	}
	for _, words := range segments {
		i := domain.CommandWordIndex(words)
		if i >= len(words) {
			continue
		}
		name := filepath.Base(words[i])
		isCd := name == "cd" || name == "pushd"
		cdTargetSeen := false
		for j := i + 1; j < len(words); j++ {
			redirect, token := splitCommandRedirect(words[j])
			if token == "" {
				continue
			}
			if isCd && !redirect && token == "-" {
				add("命令切换到无法静态解析的目录（" + name + " -）")
				cdTargetSeen = true
				continue
			}
			if strings.HasPrefix(token, "-") {
				eq := strings.Index(token, "=")
				if eq < 0 || eq == len(token)-1 {
					continue
				}
				token = token[eq+1:]
			}
			if !commandPathCandidate(token) {
				continue
			}
			resolved, ok := resolveCommandPathToken(token, currentDir, home)
			if !ok {
				add("命令涉及无法静态解析的路径：" + token)
				continue
			}
			classify(resolved)
			if isCd && !redirect && !cdTargetSeen {
				cdTargetSeen = true
				currentDir = canonicalCommandPath(resolved)
			}
		}
		if isCd && !cdTargetSeen {
			// cd / pushd 不带目标时回到用户主目录。
			resolved := canonicalCommandPath(home)
			classify(resolved)
			currentDir = resolved
		}
	}
	return reasons
}

// splitCommandRedirect 拆出 token 前缀里的重定向操作符（如 >、>>、2>、&>）。
func splitCommandRedirect(raw string) (redirect bool, token string) {
	i := 0
	for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
		i++
	}
	if i >= len(raw) {
		return false, raw
	}
	switch raw[i] {
	case '>', '<':
		j := i + 1
		for j < len(raw) && (raw[j] == '>' || raw[j] == '<' || raw[j] == '|' || raw[j] == '&') {
			j++
		}
		return true, raw[j:]
	case '&':
		if i+1 < len(raw) && (raw[i+1] == '>' || raw[i+1] == '<') {
			j := i + 2
			for j < len(raw) && (raw[j] == '>' || raw[j] == '<') {
				j++
			}
			return true, raw[j:]
		}
	}
	return false, raw
}

// commandPathCandidate 判断词是否可能是路径引用。选项与空白字符串不作为路径；
// 带空白的词只有以绝对路径、~、./、../ 或 $HOME/ 开头时才检查。
func commandPathCandidate(token string) bool {
	if token == "" || token == "-" {
		return false
	}
	switch {
	case token == "." || token == ".." || token == "~",
		strings.HasPrefix(token, "/"), strings.HasPrefix(token, "~/"),
		strings.HasPrefix(token, "./"), strings.HasPrefix(token, "../"),
		strings.HasPrefix(token, "$HOME/"), strings.HasPrefix(token, "${HOME}/"):
		return true
	case strings.HasPrefix(token, "$"):
		return strings.Contains(token, "/")
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return false
	}
	if strings.ContainsAny(token, "`") {
		return false
	}
	return true
}

// resolveCommandPathToken 展开 ~ / $HOME 并把相对路径解析到 currentDir。
// 返回 false 表示路径含无法静态解析的变量、其他用户主目录或当前目录未知。
func resolveCommandPathToken(token, currentDir, home string) (string, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	switch {
	case token == "~" || token == "$HOME" || token == "${HOME}":
		if home == "" {
			return "", false
		}
		token = home
	case strings.HasPrefix(token, "~/"):
		if home == "" {
			return "", false
		}
		token = filepath.Join(home, token[2:])
	case strings.HasPrefix(token, "$HOME/"):
		if home == "" {
			return "", false
		}
		token = filepath.Join(home, token[len("$HOME/"):])
	case strings.HasPrefix(token, "${HOME}/"):
		if home == "" {
			return "", false
		}
		token = filepath.Join(home, token[len("${HOME}/"):])
	case strings.HasPrefix(token, "~"):
		return "", false
	}
	if strings.ContainsAny(token, "$`") {
		return "", false
	}
	if idx := strings.IndexAny(token, "*?["); idx >= 0 {
		prefix := token[:idx]
		if prefix == "" {
			prefix = "."
		}
		if !filepath.IsAbs(prefix) {
			if currentDir == "" {
				return "", false
			}
			prefix = filepath.Join(currentDir, prefix)
		}
		return filepath.Clean(prefix), true
	}
	if filepath.IsAbs(token) {
		return filepath.Clean(token), true
	}
	if currentDir == "" {
		return "", false
	}
	return filepath.Clean(filepath.Join(currentDir, token)), true
}

// canonicalCommandPath 尽量解析已存在路径或父目录的符号链接，用于边界比较。
func canonicalCommandPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	p = filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Join(resolvedDir, filepath.Base(p))
	}
	return p
}
