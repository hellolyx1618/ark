package tools

import (
	"context"
	"errors"
	"io/fs"
	"strings"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
)

// 模型可见的结构化工具错误码。
const (
	CodeInvalidArgument  = "invalid_argument"
	CodeNotFound         = "not_found"
	CodeAmbiguous        = "ambiguous"
	CodePermissionDenied = "permission_denied"
	CodeConflict         = "conflict"
	CodeUnavailable      = "unavailable"
	CodeInternal         = "internal"
)

// ToolError 是给模型看的工具错误结构。Code 是稳定分类，Retryable 表示
// “现在重试有机会成功”，Message 是简短原因，Hint 是下一步建议。
type ToolError struct {
	Code      string `json:"code"`
	Retryable bool   `json:"retryable"`
	Message   string `json:"message"`
	Hint      string `json:"hint"`
	cause     error
}

func (e *ToolError) Error() string { return e.Message }
func (e *ToolError) Unwrap() error { return e.cause }

func newToolError(code string, retryable bool, message, hint string, cause error) *ToolError {
	return &ToolError{Code: code, Retryable: retryable, Message: message, Hint: hint, cause: cause}
}

// ClassifyError 把工具的任意 Go error 收成统一结构。它只认识错误本身，
// 不管工具是否只读；只读策略由 ToolMeta / OnToolError 调用方套用。
// 业务特定的 code、message、hint 应由错误产生处先返回 *ToolError。
func ClassifyError(err error) *ToolError {
	if err == nil {
		return nil
	}
	var existing *ToolError
	if errors.As(err, &existing) {
		return existing
	}

	message := strings.TrimSpace(err.Error())
	if message == "" {
		message = "工具调用失败"
	}
	var classified *ToolError
	switch {
	case errors.Is(err, regions.ErrPlaceAmbiguous):
		classified = newToolError(CodeAmbiguous, false, message,
			"向用户确认完整的省/市/区县名称后再调用。", err)
	case errors.Is(err, regions.ErrPlaceNotFound):
		classified = newToolError(CodeNotFound, false, message,
			"让用户确认地名，或换用更完整的行政区名称。", err)
	case errors.Is(err, ErrInvalidArgs), errors.Is(err, service.ErrInvalidSearchArgs):
		classified = newToolError(CodeInvalidArgument, false, message,
			"根据错误信息修正参数后再调用，不要用相同参数重试。", err)
	case errors.Is(err, contextfiles.ErrTooLong):
		classified = newToolError(CodeInvalidArgument, false, message,
			"先用 replace 或 remove 精简长期记忆，再添加新内容。", err)
	case errors.Is(err, store.ErrImportTaskNotFound):
		classified = newToolError(CodeNotFound, false, message,
			"先用 list_import_tasks 确认 task_id 再调用。", err)
	case errors.Is(err, service.ErrImportRunning):
		classified = newToolError(CodeConflict, true, message,
			"已有导入任务在运行；等待它完成或稍后重试。", err)
	case errors.Is(err, service.ErrSidecarUnavailable):
		classified = newToolError(CodeUnavailable, true, message,
			"稍后重试一次；若仍不可用，请告诉用户先在设置中启动本地模型服务。", err)
	case errors.Is(err, context.DeadlineExceeded):
		classified = newToolError(CodeUnavailable, true, "工具调用超时，未完成。",
			"稍后重试一次；若持续超时，请告诉用户本次操作没有完成。", err)
	case errors.Is(err, errSensitiveRead), errors.Is(err, errProtectedControlFile), errors.Is(err, adktool.ErrConfirmationRejected):
		classified = newToolError(CodePermissionDenied, false, message,
			"不要绕过权限；向用户说明需要授权，或请其换一个路径或操作。", err)
	case errors.Is(err, fs.ErrPermission):
		classified = newToolError(CodePermissionDenied, false, message,
			"不要绕过权限；向用户说明需要授权，或请其换一个路径或操作。", err)
	case errors.Is(err, fs.ErrNotExist):
		classified = newToolError(CodeNotFound, false, message,
			"先确认路径或标识是否存在，再决定是否调用。", err)
	case errors.Is(err, fs.ErrExist):
		classified = newToolError(CodeConflict, false, message,
			"目标已存在；先检查现有内容，或让用户确认是否覆盖。", err)
	case errors.Is(err, ErrNotImplemented), errors.Is(err, service.ErrNotImplemented):
		classified = newToolError(CodeInternal, false, message,
			"该能力尚未实现；向用户说明即可，不要重试。", err)
	default:
		classified = newToolError(CodeInternal, false, message,
			"向用户说明失败原因，不要用相同参数直接重试。", err)
	}
	return classified
}

// applyReadOnlyPolicy：写操作可能已经生效，不能把错误原样标成可重试。
func applyReadOnlyPolicy(te *ToolError, readOnly bool) *ToolError {
	if te == nil || readOnly || !te.Retryable {
		return te
	}
	copied := *te
	copied.Retryable = false
	copied.Hint = "该操作可能有副作用，不能直接重试；先用查询或读取确认当前状态，再决定下一步。"
	return &copied
}

// ToolErrorResult 把错误转成模型看到的 FunctionResponse 载荷，并按工具是否
// 只读套用重试策略。
func ToolErrorResult(err error, readOnly bool) map[string]any {
	te := applyReadOnlyPolicy(ClassifyError(err), readOnly)
	if te == nil {
		return nil
	}
	return map[string]any{"error": map[string]any{
		"code":      te.Code,
		"retryable": te.Retryable,
		"message":   te.Message,
		"hint":      te.Hint,
	}}
}

// ToolErrorCallback 把 Go error 转成结构化 FunctionResponse，而不是只给模型
// 一段错误字符串。只读标记直接从工具自身携带的 ToolMeta 读取；没有 Meta 的
// 工具按写工具处理。
type ToolErrorCallback struct{}

// NewToolErrorCallback 创建工具错误回调。
func NewToolErrorCallback() *ToolErrorCallback {
	return &ToolErrorCallback{}
}

// OnToolError 是 ADK 的 OnToolErrorCallback。返回 nil error 表示这已经是一个
// 正常返回给模型的工具结果。
func (c *ToolErrorCallback) OnToolError(_ adkagent.Context, t adktool.Tool, _ map[string]any, err error) (map[string]any, error) {
	if err == nil {
		return nil, nil
	}
	readOnly := false
	if t != nil {
		if provider, ok := t.(MetaProvider); ok {
			readOnly = provider.Meta().ReadOnly
		}
	}
	return ToolErrorResult(err, readOnly), nil
}
