package domain

import (
	"path/filepath"
	"strings"
)

// ApprovalKindCommand 是 run_command 审批 payload 的 kind 值。审批文案本身
// 已经可直接阅读，payload 同时保留结构化字段，方便日后展示或审计。
const ApprovalKindCommand = "command"

// CommandNeedsApproval 报告命令是否包含高风险操作（删除、覆盖、动态脚本执行或
// 无法可靠解析的 shell 结构）。即使 cwd 位于会话目录内，这类命令也必须经 Guard
// 审批；审批仍走统一的 checkApproval，复用 once/session/always 与参数级约束。
func CommandNeedsApproval(command string) bool {
	return CommandApprovalReason(command) != ""
}

// CommandApprovalReason 返回命令需要审批的高风险原因；无需审批时返回空串。
// 这里做轻量 shell 分词而非子串匹配：操作符按引号与转义状态识别，因此
// echo "rm -f x" 不会误报；遇到引号未闭合、命令替换等无法可靠解析的结构时
// 保守返回原因（fail-closed）。
func CommandApprovalReason(command string) string {
	segments, ok := splitShellSegments(command)
	if !ok {
		return "命令结构无法可靠解析"
	}
	for _, words := range segments {
		if reason := segmentApprovalReason(words); reason != "" {
			return reason
		}
	}
	return ""
}

func segmentApprovalReason(words []string) string {
	i := commandWordIndex(words)
	if i >= len(words) {
		return ""
	}
	name := filepath.Base(words[i])
	rest := words[i+1:]
	switch {
	case isDestructiveCommandName(name) && name != "truncate":
		return "命令包含高危删除操作（" + name + "）"
	case isDestructiveCommandName(name) && name == "truncate":
		return "命令包含文件截断操作（truncate）"
	case name == "eval":
		return "命令包含动态脚本执行（eval）"
	case name == "sh" || name == "bash" || name == "zsh" || name == "dash" || name == "ksh" || name == "fish":
		for _, arg := range rest {
			if arg == "-c" {
				return "命令包含动态脚本执行（" + name + " -c）"
			}
		}
	case name == "xargs":
		for _, arg := range rest {
			if isDestructiveCommandName(filepath.Base(arg)) {
				return "命令通过 xargs 执行删除操作"
			}
		}
	case name == "find":
		for j, arg := range rest {
			if arg == "-delete" {
				return "命令包含 find 删除操作"
			}
			if (arg == "-exec" || arg == "-execdir" || arg == "-ok" || arg == "-okdir") && j+1 < len(rest) {
				if isDestructiveCommandName(filepath.Base(rest[j+1])) {
					return "命令包含 find 删除操作"
				}
			}
		}
	case name == "git":
		for j, arg := range rest {
			if arg == "clean" || arg == "rm" {
				return "命令包含高危 git 操作（git " + arg + "）"
			}
			if arg == "reset" {
				for _, opt := range rest[j+1:] {
					if opt == "--hard" {
						return "命令包含高危 git 操作（git reset --hard）"
					}
				}
			}
		}
	}
	return ""
}

// SplitCommandSegments 按 shell 逻辑分隔符拆分命令并返回词列表，供工具层做保守
// 路径检查；第二返回值为 false 表示存在无法静态解析的 shell 结构。
func SplitCommandSegments(command string) ([][]string, bool) {
	return splitShellSegments(command)
}

// CommandWordIndex 跳过前置变量赋值与执行包装词，返回真正命令词的下标。
func CommandWordIndex(words []string) int {
	return commandWordIndex(words)
}

// CommandCwdIsIrrelevant 报告命令的执行效果是否完全由命令字符串决定、与工作目录无关。
// 仅在每段都是高危删除命令且所有目标参数都是显式绝对路径时返回 true；出现相对路径、
// 变量、通配符或无法静态解析的 shell 结构时保守返回 false，让 cwd 继续参与授权约束。
// GUI 也用它决定命令卡片是否需要展示工作目录。
func CommandCwdIsIrrelevant(command string) bool {
	segments, ok := splitShellSegments(command)
	if !ok || len(segments) == 0 {
		return false
	}
	for _, words := range segments {
		i := commandWordIndex(words)
		if i >= len(words) {
			continue
		}
		if !isDestructiveCommandName(filepath.Base(words[i])) {
			return false
		}
		hasAbsTarget := false
		for _, arg := range words[i+1:] {
			if strings.HasPrefix(arg, "-") {
				continue
			}
			if strings.ContainsAny(arg, "$*?[") || !filepath.IsAbs(arg) {
				return false
			}
			hasAbsTarget = true
		}
		if !hasAbsTarget {
			return false
		}
	}
	return true
}

// splitShellSegments 按 shell 逻辑分隔符拆分命令，并按空白切出每条简单命令的词。
// 第二返回值为 false 表示存在无法静态解析的结构。
func splitShellSegments(command string) ([][]string, bool) {
	var segments [][]string
	var words []string
	var word strings.Builder
	hasWord := false
	var quote byte
	escaped := false

	flushWord := func() {
		if hasWord {
			words = append(words, word.String())
			word.Reset()
			hasWord = false
		}
	}
	flushSegment := func() {
		flushWord()
		if len(words) > 0 {
			segments = append(segments, words)
			words = nil
		}
	}

	for i := 0; i < len(command); i++ {
		ch := command[i]
		if escaped {
			word.WriteByte(ch)
			hasWord = true
			escaped = false
			continue
		}
		if ch == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				word.WriteByte(ch)
				hasWord = true
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			hasWord = true
		case '\n', ';', '&', '|':
			flushSegment()
			if i+1 < len(command) && command[i+1] == ch {
				i++
			}
		case '$':
			if i+1 < len(command) && command[i+1] == '(' {
				return nil, false
			}
			word.WriteByte(ch)
			hasWord = true
		case '`':
			return nil, false
		default:
			if ch == ' ' || ch == '\t' || ch == '\r' {
				flushWord()
			} else {
				word.WriteByte(ch)
				hasWord = true
			}
		}
	}
	if quote != 0 || escaped {
		return nil, false
	}
	flushSegment()
	return segments, true
}

// commandWordIndex 跳过前置变量赋值与执行包装词，返回真正命令词的下标。
func commandWordIndex(words []string) int {
	i := 0
	for i < len(words) {
		w := words[i]
		if name, _, ok := strings.Cut(w, "="); ok && isShellAssignmentName(name) {
			i++
			continue
		}
		switch w {
		case "!", "time", "nohup", "command", "builtin", "sudo", "env":
			i++
			continue
		}
		break
	}
	return i
}

func isDestructiveCommandName(name string) bool {
	switch name {
	case "rm", "rmdir", "unlink", "shred", "srm", "truncate":
		return true
	}
	return false
}

func isShellAssignmentName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
		digit := r >= '0' && r <= '9'
		if i == 0 {
			if !letter {
				return false
			}
		} else if !letter && !digit {
			return false
		}
	}
	return true
}
