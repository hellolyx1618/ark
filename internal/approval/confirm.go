package approval

import (
	"encoding/json"
	"errors"
	"fmt"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"
)

// ConfirmPayload 是审批弹窗回传的结果。Approve 由 ADK 的
// ToolConfirmation.Confirmed 给出；需要“本会话允许/始终允许”时，前端可以
// 在响应 payload 中额外带上 scope。
type ConfirmPayload struct {
	Approved bool   `json:"approved,omitempty"`
	Scope    string `json:"scope,omitempty"` // "once" | "session" | "always"
}

// Normalize 补全并校验 Scope。
func (p *ConfirmPayload) Normalize() error {
	scope, err := normalizeScope(Scope(p.Scope))
	if err != nil {
		return err
	}
	p.Scope = string(scope)
	return nil
}

// CheckOption 定制一次审批请求的展示文案、附加 payload 与可选的授权范围。
type CheckOption func(*checkOptions)

type checkOptions struct {
	Hint          string
	Payload       map[string]any
	Scopes        []Scope
	Constraints   *Constraints
	Unconstrained bool
}

// WithHint 使用调用方提供的确认提示文案，例如内置工具的文件 diff 说明。
func WithHint(hint string) CheckOption {
	return func(o *checkOptions) {
		o.Hint = hint
	}
}

// WithPayload 使用调用方提供的确认 payload（如 kind=file_diff、path、diff）。
// CheckApproval 会在副本上补齐 tool_name 与 options，不修改调用方传入的 map。
func WithPayload(payload map[string]any) CheckOption {
	return func(o *checkOptions) {
		o.Payload = payload
	}
}

// WithScopes 设置本次审批允许选择的授权范围；未设置时默认 once/session/always。
func WithScopes(scopes ...Scope) CheckOption {
	return func(o *checkOptions) {
		o.Scopes = scopes
	}
}

// WithConstraints 绑定本次决策落盘时要覆盖的参数范围。
// 未设置（或传入 nil 且未显式 WithUnconstrained）时，session/always 决策
// 不会落成规则，避免把一次条件授权意外扩大为整工具放行。
func WithConstraints(constraints *Constraints) CheckOption {
	return func(o *checkOptions) {
		o.Constraints = constraints
		o.Unconstrained = false
	}
}

// WithUnconstrained 显式允许把决策落成整工具规则，仅适用于 MCP 等
// 以“每次调用都审批”为前提的工具；内置工具不应使用。
func WithUnconstrained() CheckOption {
	return func(o *checkOptions) {
		o.Constraints = nil
		o.Unconstrained = true
	}
}

// CheckApproval 在工具真正执行前完成审批。返回 nil 表示允许执行；返回
// adktool.ErrConfirmationRequired 表示已经发出审批请求、本次调用应立刻返回等待用户
// 决定；返回 adktool.ErrConfirmationRejected 表示用户或策略拒绝。
//
// adk-go v2 人工审批（HITL）的原理：
// 审批不是工具内阻塞等待回调，而是由「挂起 + 重放」两段调用协作完成。
// 工具通过 adkagent.Context 拿到与当前 functionCallID 绑定的审批态：
//   - ToolConfirmation() 返回本次调用的用户决定（*toolconfirmation.ToolConfirmation，
//     含 Confirmed 与 Payload）；首次执行时为 nil。
//   - RequestConfirmation(hint, payload) 把待确认项写入当前 EventActions 的
//     RequestedToolConfirmations[functionCallID]，并设置 SkipSummarization=true
//     让 agent 循环停在工具响应之后。
//
// 工作过程：
//  1. 首次执行（ToolConfirmation() == nil）：按自身规则评估；放行则直接执行，
//     需人工确认则调用 RequestConfirmation(hint, payload) 并返回
//     adktool.ErrConfirmationRequired。ADK 的 base_flow 将其视为正常控制流而非
//     工具失败，先产出工具响应事件，再生成一条 adk_request_confirmation
//     FunctionCall 事件（Args 含 originalFunctionCall 与 toolConfirmation），
//     前端据此展示审批卡片并等待用户决定。
//  2. 用户决定：前端发回同名、同 ID 的 FunctionResponse，携带 {"confirmed": bool}
//     及可选 payload（如本实现的 scope）。ADK 的 requestConfirmationProcessor
//     从会话事件中解析决定，取出 originalFunctionCall，按请求顺序重放该工具调用，
//     并通过 agent.NewToolContext(..., confirmation) 把决定注入工具上下文。
//  3. 重放执行（ToolConfirmation() != nil）：工具再次进入 CheckApproval，此时
//     必须优先处理审批态、不能再发一次请求；拒绝则返回
//     adktool.ErrConfirmationRejected 且不落盘规则，批准则记录 allow 规则后
//     返回 nil，由工具继续执行真正的副作用。
//
// 由此带来的实现约束：发出审批请求后本次调用必须立刻返回，绝不提前执行副作用；
// 重放时工具会用相同参数重新进入，决定只能从 ctx.ToolConfirmation 读取，不能
// 依赖第一次调用的局部状态；payload 随确认事件透传给前端并随用户决定回传，
// 因此可携带 options、constraints、file diff 等界面所需的结构化信息。
//
// 不传 option 时使用通用提示和 kind=tool 的 payload；内置工具可以通过
// WithHint / WithPayload 保留自己的审批文案与结构化信息（例如文件 diff）。
func CheckApproval(
	ctx adkagent.Context,
	guard *Guard,
	toolName string,
	args any,
	options ...CheckOption,
) error {
	if guard == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("approval: nil tool context")
	}

	opts := checkOptions{}
	for _, option := range options {
		if option != nil {
			option(&opts)
		}
	}

	// 1. 恢复阶段：ADK 用同样的参数重新调用工具，并带上用户决定。
	if conf := ctx.ToolConfirmation(); conf != nil {
		return applyConfirmation(ctx, guard, toolName, opts, conf.Confirmed, conf.Payload)
	}

	// 2. 正常评估阶段（Allow / Deny / Ask）
	argsMap := ToArgsMap(args)
	switch guard.Evaluate(ctx.SessionID(), toolName, argsMap) {
	case DecisionAllow:
		return nil
	case DecisionDeny:
		return fmt.Errorf("tool %q execution denied by security policy: %w", toolName, adktool.ErrConfirmationRejected)
	case DecisionAsk:
		hint := opts.Hint
		if hint == "" {
			hint = approvalHint(toolName, args)
		}
		payload := approvalPayload(toolName, args, opts)
		if err := ctx.RequestConfirmation(hint, payload); err != nil {
			return err
		}
		// 请求已发出，本次调用必须立刻结束，等待 ADK 在用户决定后再次调用。
		return fmt.Errorf("%w: %s", adktool.ErrConfirmationRequired, toolName)
	default:
		return fmt.Errorf("unknown approval decision for tool %q", toolName)
	}
}

func applyConfirmation(
	ctx adkagent.Context,
	guard *Guard,
	toolName string,
	opts checkOptions,
	confirmed bool,
	rawPayload any,
) error {
	scope := ScopeOnce
	// ADK 回传的 payload 通常是审批请求的原始 payload，不一定包含决定字段；
	// 只有显式带 scope 时才采用，避免误解普通工具参数。
	if rawPayload != nil {
		if p, err := parseConfirmPayload(rawPayload); err == nil {
			if p.Scope != "" {
				normalized, err := normalizeScope(Scope(p.Scope))
				if err != nil {
					return err
				}
				scope = normalized
			}
		}
	}

	if !confirmed {
		// 拒绝不落盘为 deny 规则，只影响当前这次调用。
		return fmt.Errorf("tool %q execution rejected by user: %w", toolName, adktool.ErrConfirmationRejected)
	}
	ruleScope := RuleScope{Constraints: opts.Constraints, Unconstrained: opts.Unconstrained}
	if err := guard.RecordDecision(ActionAllow, scope, ctx.SessionID(), toolName, ruleScope); err != nil {
		return fmt.Errorf("failed to persist approval decision: %w", err)
	}
	return nil
}

func parseConfirmPayload(raw any) (ConfirmPayload, error) {
	var p ConfirmPayload
	if raw == nil {
		return p, errors.New("empty confirmation payload")
	}
	// 兼容 map[string]any、[]byte / json.RawMessage 以及 ConfirmPayload 结构体。
	bytes, err := json.Marshal(raw)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(bytes, &p); err != nil {
		return p, err
	}
	// 兼容 ADK 风格的 {"confirmed": true}。
	var generic map[string]any
	if err := json.Unmarshal(bytes, &generic); err == nil {
		if _, ok := generic["approved"]; !ok {
			if value, ok := generic["confirmed"].(bool); ok {
				p.Approved = value
			}
		}
	}
	return p, nil
}

func parsePayload(raw any, out *ConfirmPayload) error {
	if out == nil {
		return errors.New("nil confirmation payload destination")
	}
	p, err := parseConfirmPayload(raw)
	if err != nil {
		return err
	}
	*out = p
	return nil
}

func approvalHint(toolName string, args any) string {
	if detail := summarizeArgs(args); detail != "" && detail != "{}" {
		return fmt.Sprintf("允许调用工具 %s？\n\n参数：%s", toolName, detail)
	}
	return fmt.Sprintf("允许调用工具 %s？", toolName)
}

func summarizeArgs(args any) string {
	if args == nil {
		return ""
	}
	body, err := json.Marshal(args)
	if err != nil {
		return fmt.Sprint(args)
	}
	const max = 500
	if len(body) > max {
		body = append(body[:max], []byte("...")...)
	}
	return string(body)
}

func approvalPayload(toolName string, args any, opts checkOptions) map[string]any {
	var payload map[string]any
	if opts.Payload != nil {
		payload = make(map[string]any, len(opts.Payload)+2)
		for key, value := range opts.Payload {
			payload[key] = value
		}
	} else {
		payload = map[string]any{
			"kind": "tool",
			"args": args,
		}
	}
	if _, ok := payload["tool_name"]; !ok {
		payload["tool_name"] = toolName
	}
	if _, ok := payload["options"]; !ok {
		payload["options"] = approvalScopes(opts.Scopes)
	}
	if opts.Constraints != nil {
		if _, ok := payload["constraints"]; !ok {
			payload["constraints"] = opts.Constraints
		}
	}
	return payload
}

func approvalScopes(configured []Scope) []Scope {
	if len(configured) == 0 {
		return []Scope{ScopeOnce, ScopeSession, ScopeAlways}
	}
	seen := make(map[Scope]bool, len(configured))
	scopes := make([]Scope, 0, len(configured))
	for _, raw := range configured {
		scope, err := normalizeScope(raw)
		if err != nil || seen[scope] {
			continue
		}
		seen[scope] = true
		scopes = append(scopes, scope)
	}
	if len(scopes) == 0 {
		return []Scope{ScopeOnce, ScopeSession, ScopeAlways}
	}
	return scopes
}
