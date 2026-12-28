package tools

import (
	"errors"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"

	"github.com/hellolyx1618/ark/internal/approval"
)

// requestApproval 在当前工具调用需要用户批准时发起 ADK 确认请求。
//
// pending=true 表示请求已登记，处理函数必须立刻返回，等待 ADK 在用户决定后
// 用同样的参数重新调用工具。pending=false 时 approved 给出已有决定；拒绝通常
// 在进入处理函数之前就被 functiontool 拦下，这里仍做防御性检查。
func requestApproval(ctx adkagent.Context, hint string, payload map[string]any) (approved, pending bool, err error) {
	if confirmation := ctx.ToolConfirmation(); confirmation != nil {
		return confirmation.Confirmed, false, nil
	}
	if err := ctx.RequestConfirmation(hint, payload); err != nil {
		return false, false, err
	}
	return false, true, nil
}

// checkApproval 走通用审批守卫；与 requestApproval 不同，它会记录用户选择的
// once/session/always 作用域，并让 allowlist.json 中的规则对所有内置工具生效。
// 未注入守卫时退回旧的 ADK 确认流程，兼容独立构造的 Tools。
func (t *Tools) checkApproval(
	ctx adkagent.Context,
	toolName string,
	args any,
	hint string,
	payload map[string]any,
) (approved, pending bool, err error) {
	if t == nil || t.approval == nil {
		return requestApproval(ctx, hint, payload)
	}
	err = approval.CheckApproval(
		ctx,
		t.approval,
		toolName,
		args,
		false,
		approval.WithHint(hint),
		approval.WithPayload(payload),
	)
	switch {
	case err == nil:
		return true, false, nil
	case errors.Is(err, adktool.ErrConfirmationRequired):
		return false, true, nil
	default:
		return false, false, err
	}
}
