// Package tool 为 ADK 工具（尤其是 MCP 工具）补齐审批、超时与重试治理。
//
// ManagedTool 是 ADK 工具的统一装饰器：
//  1. 元数据（ToolMeta）：只读标记、超时、重试策略；
//  2. 审批（Guard）：执行前经过审批白名单/人工确认；
//  3. 执行（ExecWithRetry）：审批通过后才进入带超时和重试的执行引擎。
//
// ManagedTool 会正确转发 Declaration，并把包装后的自身放进 LLM 请求，
// 避免 ADK 绕过包装直接执行内层工具。
package tool

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/hellolyx1618/ark/internal/approval"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"
)

// DisplayArgName 是宿主给所有工具（内置与 MCP）约定的展示用入参名。
// 用 purpose 而不是 description 避免与常见业务参数撞名；不带下划线前缀，
// 避免模型误以为其他参数也要加下划线。
const DisplayArgName = "purpose"

// DisplayArgDescription 是展示字段的 schema 说明，内置工具、手写 schema 与
// MCP 注入共用同一段引导。
const DisplayArgDescription = "可选；一句简短中文用途，仅界面展示。"

// DisplayArgAliases 是模型可能沿用的习惯写法。工具 schema 未声明这些字段时，
// ManagedTool 在入参校验前把它们归一为 DisplayArgName，界面读取工具行用途时
// 也兼容这些写法。
var DisplayArgAliases = []string{"description"}

// normalizeDisplayAlias 兼容模型把展示用途写成 description 的情况：
// 工具声明了 purpose 而未声明 description 时，把 description 归一为 purpose，
// 避免被函数入参 JSON Schema 判成未知字段，让整次调用失败；已有 purpose 时保留
// 原值，只丢掉别名。自身声明了 description 参数的工具（如部分 MCP 工具）保持原样。
func normalizeDisplayAlias(decl *genai.FunctionDeclaration, args any) any {
	m, ok := args.(map[string]any)
	if !ok || decl == nil || !schemaHasField(decl, DisplayArgName) {
		return args
	}
	var clone map[string]any
	for _, alias := range DisplayArgAliases {
		if schemaHasField(decl, alias) {
			continue
		}
		raw, exists := m[alias]
		if !exists {
			continue
		}
		if clone == nil {
			clone = make(map[string]any, len(m))
			for k, v := range m {
				clone[k] = v
			}
		}
		delete(clone, alias)
		if _, exists := clone[DisplayArgName]; exists {
			continue
		}
		if text, ok := raw.(string); ok && strings.TrimSpace(text) != "" {
			clone[DisplayArgName] = text
		}
	}
	if clone == nil {
		return args
	}
	return clone
}

// schemaHasField 判断工具声明是否包含指定入参字段，兼容 functiontool 的
// *jsonschema.Schema、MCP 的 map 以及手写工具的 genai.Schema。
func schemaHasField(decl *genai.FunctionDeclaration, field string) bool {
	switch schema := decl.ParametersJsonSchema.(type) {
	case *jsonschema.Schema:
		if schema != nil {
			_, ok := schema.Properties[field]
			return ok
		}
	case map[string]any:
		props, _ := schema["properties"].(map[string]any)
		_, ok := props[field]
		return ok
	}
	if decl.Parameters != nil {
		_, ok := decl.Parameters.Properties[field]
		return ok
	}
	return false
}

// DefaultTimeout 是未显式配置超时的工具的默认执行时限。
const DefaultTimeout = 30 * time.Second

// ErrorClassifier 判断错误是否适合自动重试。nil 表示使用默认分类器。
type ErrorClassifier func(err error) bool

// RetryPolicy 定义工具执行失败时的重试策略。
type RetryPolicy struct {
	MaxAttempts int           // 最大尝试次数（<=1 表示不重试）
	Backoff     time.Duration // 每次重试前的固定退避时间
	// Retryable 可选的错误过滤函数；为 nil 时默认仅只读工具允许自动重试
	Retryable ErrorClassifier
}

// ApprovalMode 定义 ManagedTool 承担审批职责的范围。
type ApprovalMode int

const (
	// ApprovalFull 由 ManagedTool 全权执行 Guard 审批（评估 + 请求确认 + 记录决策），
	// 适用于 MCP 等“每次调用都需审批”的工具。零值即为此模式。
	ApprovalFull ApprovalMode = iota
	// ApprovalDenyOnly 前置执行 Deny 规则兜底；条件审批与决策记录由工具内部
	// 按需调用 approval.CheckApproval 完成。
	ApprovalDenyOnly
)

// PolicyProvider 提供工具运行时生效的超时策略；实现方必须并发安全。
// ManagedTool 在每次解析元数据时调用它，因此改策略无需重建工具即可生效。
type PolicyProvider interface {
	// ResolveTimeout 返回工具 name 当前生效的超时；codeDefault 为代码默认兜底。
	ResolveTimeout(name string, codeDefault time.Duration) time.Duration
}

// ToolMeta 是 ADK tool.Tool 没有表达的执行治理元数据。
type ToolMeta struct {
	ReadOnly bool
	Retry    RetryPolicy
	// Timeout 是单次工具调用的总时限（含内部重试与退避）；0 表示不限时。
	// 等待用户审批的时间不计入此超时。
	Timeout time.Duration
	// Approval 决定 ManagedTool 的审批职责边界；零值为 ApprovalFull。
	Approval ApprovalMode
}

// runnableTool 是 ADK 可执行工具的内部形状。
type runnableTool interface {
	Run(ctx agent.Context, args any) (map[string]any, error)
}

// declarer 是能向模型声明函数签名的工具。
type declarer interface {
	Declaration() *genai.FunctionDeclaration
}

// displayArgSanitizer 由注入了展示字段的工具实现，审批与执行前移除这些字段，
// 使它们不进入审批 payload，也不转发给底层工具。
type displayArgSanitizer interface {
	SanitizeDisplayArgs(args any) any
}

// ManagedTool 统一托管工具的：1.元数据(ToolMeta) 2.审批拦截(Guard) 3.超时与重试(ExecWithRetry)
type ManagedTool struct {
	inner  adktool.Tool
	meta   ToolMeta
	guard  *approval.Guard
	policy PolicyProvider
}

var (
	_ adktool.Tool = (*ManagedTool)(nil)
	_ declarer     = (*ManagedTool)(nil)
)

// Wrap 将任意 adktool.Tool 包装为受统一治理的 ManagedTool。
// 传入非空的 overrideMeta 时使用该元数据，否则使用默认元数据；
// policy 为可选的动态超时策略提供方（nil 表示只用 ToolMeta.Timeout）。
// 更细粒度的按工具配置由 ManagedToolset.WithMetaResolver 完成。
func Wrap(t adktool.Tool, guard *approval.Guard, overrideMeta *ToolMeta, policy PolicyProvider) *ManagedTool {
	if t == nil {
		return nil
	}
	if mt, ok := t.(*ManagedTool); ok && overrideMeta == nil && guard == nil && policy == nil {
		return mt
	}

	meta := ToolMeta{
		ReadOnly: false,
		Timeout:  DefaultTimeout,
	}
	if overrideMeta != nil {
		meta = *overrideMeta
	}

	return &ManagedTool{
		inner:  t,
		meta:   meta,
		guard:  guard,
		policy: policy,
	}
}

// NewFunctionTool 创建自带 ToolMeta 和 Guard 审批拦截的声明式工具。
// 注意：请勿在 cfg 中重复设置 RequireConfirmation，避免触发双重弹窗。
func NewFunctionTool[TArgs, TResults any](
	cfg functiontool.Config,
	handler functiontool.Func[TArgs, TResults],
	meta ToolMeta,
	guard *approval.Guard,
	policy PolicyProvider,
) (*ManagedTool, error) {
	// 确保原生确认钩子关闭，统一由 ManagedTool 接管
	cfg.RequireConfirmation = false
	cfg.RequireConfirmationProvider = nil

	rawTool, err := functiontool.New(cfg, handler)
	if err != nil {
		return nil, err
	}
	return Wrap(rawTool, guard, &meta, policy), nil
}

// --- 基础与可选接口透传 ---

func (w *ManagedTool) Name() string        { return w.inner.Name() }
func (w *ManagedTool) Description() string { return w.inner.Description() }
func (w *ManagedTool) IsLongRunning() bool { return w.inner.IsLongRunning() }

// Meta 返回该工具当前生效的执行治理元数据：超时经 PolicyProvider 动态解析。
func (w *ManagedTool) Meta() ToolMeta {
	meta := w.meta
	if w.policy != nil {
		meta.Timeout = w.policy.ResolveTimeout(w.Name(), meta.Timeout)
	}
	return meta
}

// Unwrap 返回被包装的底层工具。
func (w *ManagedTool) Unwrap() adktool.Tool { return w.inner }

// Declaration 转发底层工具的函数声明。ADK 通过这个接口把工具暴露给模型。
func (w *ManagedTool) Declaration() *genai.FunctionDeclaration {
	if d, ok := w.inner.(declarer); ok {
		return d.Declaration()
	}
	if fd, ok := w.inner.(interface {
		FunctionDeclaration() *genai.FunctionDeclaration
	}); ok {
		return fd.FunctionDeclaration()
	}
	return nil
}

// FunctionDeclaration 保留旧式调用名，内部转发到 ADK v2 的 Declaration。
func (w *ManagedTool) FunctionDeclaration() *genai.FunctionDeclaration {
	return w.Declaration()
}

// ProcessRequest 把包装后的自身放进 LLM 请求。
//
// 对于声明式工具（functiontool、MCP 工具、手写工具）必须把 w 自身打包进
// 请求，绝不能转发内层 ProcessRequest，否则 ADK 会直接用内层工具执行并绕过审批。
// 只有无 FunctionDeclaration 的模型内置工具（如 GoogleSearch）才透传内层
// ProcessRequest，让它们继续向 req.Config 注入服务端工具定义。
func (w *ManagedTool) ProcessRequest(ctx agent.Context, req *model.LLMRequest) error {
	if req == nil {
		return errors.New("tool: nil LLM request")
	}
	if w.Declaration() != nil {
		return toolutils.PackTool(req, w)
	}
	if pr, ok := w.inner.(interface {
		ProcessRequest(agent.Context, *model.LLMRequest) error
	}); ok {
		return pr.ProcessRequest(ctx, req)
	}
	return nil
}

// --- 核心执行入口：先审批，后超时/重试 ---

func (w *ManagedTool) Run(ctx agent.Context, args any) (map[string]any, error) {
	args = normalizeDisplayAlias(w.Declaration(), args)
	if sanitizer, ok := w.inner.(displayArgSanitizer); ok {
		args = sanitizer.SanitizeDisplayArgs(args)
	}
	// 1. 审批检查：挂起等待用户点击不消耗 Timeout；拒绝或挂起时直接返回，不触发 Retry
	if w.guard != nil {
		// 审批策略、运行策略、凭据与数据库属于控制面：任何工具（含 MCP）都不能借入参读写，
		// 也不受 allow 规则或审批按钮豁免；这些文件只允许人工维护。
		if w.guard.CheckProtectedArgs(args) {
			return nil, fmt.Errorf("tool %q cannot access protected control-plane file: %w", w.Name(), adktool.ErrConfirmationRejected)
		}
		if w.meta.Approval == ApprovalDenyOnly {
			// 内置工具的条件审批在 handler 内部按领域条件触发；这里保证全局/会话
			// Deny 规则覆盖所有调用（含工具原本免审的分支）。
			if w.guard.CheckDeny(ctx.SessionID(), w.Name(), args) {
				return nil, fmt.Errorf("tool %q execution denied by security policy: %w", w.Name(), adktool.ErrConfirmationRejected)
			}
		} else if err := approval.CheckApproval(ctx, w.guard, w.Name(), args, approval.WithUnconstrained()); err != nil {
			return nil, err
		}
	}

	runner, ok := w.inner.(runnableTool)
	if !ok {
		return nil, fmt.Errorf("tool %q does not implement Run", w.Name())
	}

	// 2. 通过审批后，进入带总时限与重试的执行引擎
	return ExecWithRetry(ctx, w.Meta(), func(execCtx agent.Context) (map[string]any, error) {
		return runner.Run(execCtx, args)
	})
}

// ExecWithRetry 按 ToolMeta 执行带总超时（Timeout）与重试策略的调用。
//
// ctx 必须是 ADK 工具上下文：超时通过 ctx.WithAgentTimeout 派生，保留
// SessionID / Actions / ToolConfirmation 等 ADK 方法。
func ExecWithRetry[T any](
	ctx agent.Context,
	meta ToolMeta,
	fn func(execCtx agent.Context) (T, error),
) (T, error) {
	var zero T
	if ctx == nil {
		return zero, errors.New("tool: nil tool context")
	}
	if fn == nil {
		return zero, errors.New("tool: nil execution handler")
	}

	execCtx := ctx
	if meta.Timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = ctx.WithAgentTimeout(meta.Timeout)
		defer cancel()
	}
	return execWithRetry(execCtx, meta.Retry, meta.ReadOnly, func(context.Context) (T, error) {
		return fn(execCtx)
	})
}

// ExecWithContext 是只带普通 context.Context 的重试入口，供不持有 ADK 工具
// 上下文的内部调用（如 artifacts 预取）复用同一套重试逻辑。
func ExecWithContext[T any](
	ctx context.Context,
	policy RetryPolicy,
	fn func(context.Context) (T, error),
) (T, error) {
	var zero T
	if ctx == nil {
		return zero, errors.New("tool: nil context")
	}
	if fn == nil {
		return zero, errors.New("tool: nil execution handler")
	}
	return execWithRetry(ctx, policy, false, fn)
}

func execWithRetry[T any](
	ctx context.Context,
	policy RetryPolicy,
	fallbackReadOnly bool,
	fn func(context.Context) (T, error),
) (T, error) {
	var zero T

	maxAttempts := policy.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return zero, fmt.Errorf("%w (last error: %v)", err, lastErr)
			}
			return zero, err
		}

		res, err := fn(ctx)
		if err == nil {
			return res, nil
		}
		lastErr = err

		if attempt >= maxAttempts || !isRetryable(policy, fallbackReadOnly, err) {
			break
		}

		if policy.Backoff > 0 {
			timer := time.NewTimer(policy.Backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return zero, fmt.Errorf("%w (last error: %v)", ctx.Err(), lastErr)
			case <-timer.C:
			}
		}
	}
	return zero, lastErr
}

func isRetryable(policy RetryPolicy, fallbackReadOnly bool, err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, adktool.ErrConfirmationRequired) || errors.Is(err, adktool.ErrConfirmationRejected) {
		return false
	}
	if policy.Retryable != nil {
		return policy.Retryable(err)
	}
	// 默认策略：仅只读工具允许在未显式配置 Retryable 时自动重试，防止写操作产生副作用
	return fallbackReadOnly
}
