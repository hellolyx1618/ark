package tools

import (
	"errors"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"

	"github.com/hellolyx1618/ark/internal/approval"
)

// checkApproval 是内置工具统一的审批入口：所有条件性审批都交由 Guard 评估，
// 在确认请求中补齐 once/session/always 选项，并在用户决定后按 constraints
// 记录带参数约束的规则。
//
// args 应传入规范化后的调用参数（例如解析成绝对路径的 cwd/path），Guard 用
// 它匹配规则，并在恢复阶段由工具重新构造同一条约束；工具执行仍使用原始入参。
// pending=true 表示审批已发出，调用方必须立刻返回，等待 ADK 用同样的参数重试。
// constraints 为 nil 时 session/always 决策会被 Guard 拒绝落盘（fail-closed）。
func (t *Tools) checkApproval(
	ctx adkagent.Context,
	toolName string,
	args any,
	hint string,
	payload map[string]any,
	constraints *approval.Constraints,
) (approved, pending bool, err error) {
	if t == nil || t.approval == nil {
		return false, false, errors.New("ark/tools: 审批守卫未初始化")
	}
	opts := []approval.CheckOption{
		approval.WithHint(hint),
		approval.WithPayload(payload),
	}
	if constraints != nil {
		opts = append(opts, approval.WithConstraints(constraints))
	}
	err = approval.CheckApproval(ctx, t.approval, toolName, args, opts...)
	switch {
	case err == nil:
		return true, false, nil
	case errors.Is(err, adktool.ErrConfirmationRequired):
		return false, true, nil
	default:
		return false, false, err
	}
}
