package tools

import "google.golang.org/adk/v2/agent"

// requestApproval 在当前工具调用需要用户批准时发起 ADK 确认请求。
//
// pending=true 表示请求已登记，处理函数必须立刻返回，等待 ADK 在用户决定后
// 用同样的参数重新调用工具。pending=false 时 approved 给出已有决定；拒绝通常
// 在进入处理函数之前就被 functiontool 拦下，这里仍做防御性检查。
func requestApproval(ctx agent.Context, hint string, payload map[string]any) (approved, pending bool, err error) {
	if confirmation := ctx.ToolConfirmation(); confirmation != nil {
		return confirmation.Confirmed, false, nil
	}
	if err := ctx.RequestConfirmation(hint, payload); err != nil {
		return false, false, err
	}
	return false, true, nil
}
