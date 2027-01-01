package approval

import (
	"fmt"
	"time"
)

// Action 用户或策略的动作结果
type Action string

const (
	ActionAllow Action = "allow"
	ActionDeny  Action = "deny"
)

// Scope 授权或拒绝的作用域
type Scope string

const (
	ScopeOnce    Scope = "once"
	ScopeSession Scope = "session"
	ScopeAlways  Scope = "always"
)

// Decision Guard 评估后的三态执行决策
type Decision string

const (
	DecisionAllow Decision = "allow"
	DecisionDeny  Decision = "deny"
	DecisionAsk   Decision = "ask"
)

const CurrentSchemaVersion = 1

// AllowlistFile 对应本地持久化文件 allowlist.json 的结构。
// Rules 是工具级/参数级授权规则；TrustedRoots 是用户人工维护的路径可信根，
// 保存后随文件监听热加载。
type AllowlistFile struct {
	Version      int      `json:"version"`
	Rules        []Rule   `json:"rules"`
	TrustedRoots []string `json:"trusted_roots,omitempty"`
}

// Rule 定义一条白名单或黑名单规则
type Rule struct {
	Effect      Action       `json:"effect"` // "allow" | "deny"
	ToolName    string       `json:"tool_name"`
	GrantedAt   time.Time    `json:"granted_at,omitempty"`
	Constraints *Constraints `json:"constraints,omitempty"`
}

// Constraints 可选的参数级匹配约束（用于细粒度目录放行或高危参数拦截）
type Constraints struct {
	// ArgPrefix 要求指定参数（字符串）必须以给定前缀开头，例如 {"path": "/Users/dev/project"}
	ArgPrefix map[string]string `json:"arg_prefix,omitempty"`
	// ArgExact 要求指定参数必须与给定值完全一致
	ArgExact map[string]any `json:"arg_exact,omitempty"`
	// ArgContains 任意字符串参数包含列表中的任一子串即命中（常用于 deny 规则拦截高危命令）
	ArgContains []string `json:"arg_contains,omitempty"`
}

// RuleScope 描述用户决策产生的持久化规则覆盖的参数范围。
// Constraints 非空时只放行/拒绝满足该约束的调用；为 nil 时必须显式设置
// Unconstrained，才允许落成整工具规则（例如 MCP 工具的工具级授权）。
type RuleScope struct {
	Constraints   *Constraints
	Unconstrained bool
}

// normalizeScope 补全默认 Scope（空值按最安全的 once 处理）并校验取值。
func normalizeScope(scope Scope) (Scope, error) {
	switch scope {
	case "":
		return ScopeOnce, nil
	case ScopeOnce, ScopeSession, ScopeAlways:
		return scope, nil
	default:
		return "", fmt.Errorf("invalid scope: %q", scope)
	}
}
