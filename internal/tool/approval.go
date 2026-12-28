package tool

import (
	"github.com/hellolyx1618/ark/internal/approval"

	"google.golang.org/adk/v2/agent"
)

// ConfirmPayload 保留在 tool 包的别名；审批协议由 internal/approval 统一维护。
type ConfirmPayload = approval.ConfirmPayload

// CheckApproval 统一的工具前置审批拦截器，直接复用 internal/approval 的实现。
func CheckApproval(
	ctx agent.Context,
	guard *approval.Guard,
	toolName string,
	args any,
	skipConfirm bool,
) error {
	return approval.CheckApproval(ctx, guard, toolName, args, skipConfirm)
}
