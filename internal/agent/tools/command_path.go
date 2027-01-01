package tools

import (
	"strconv"
	"strings"
	"time"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/domain"
)

// commandApprovalReasons 汇总 run_command 需要审批的原因：cwd 在会话目录与
// 可信根之外，或命令包含高风险操作。命令字符串里的路径不做静态扫描：shell
// 写法太多，按词猜路径既漏又误报；路径约束由真实 cwd 与高危命令规则承担。
func (t *commandTools) commandApprovalReasons(command, cwd string, inSession bool) []string {
	var reasons []string
	trustedCwd := inSession || t.guard.IsTrustedPath(cwd)
	if !trustedCwd {
		reasons = append(reasons, "cwd 在当前会话目录之外："+cwd)
	}
	if reason := domain.CommandApprovalReason(command); reason != "" {
		reasons = append(reasons, reason)
	}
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
