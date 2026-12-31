package tools

import (
	"time"

	adktool "google.golang.org/adk/v2/tool"

	arktool "github.com/hellolyx1618/ark/internal/tool"

	"github.com/hellolyx1618/ark/internal/domain"
)

const defaultRetryBackoff = 100 * time.Millisecond

// ErrorClassifier / RetryPolicy / ToolMeta 统一复用 internal/tool 的定义，
// 内置工具和 MCP 工具共享同一套超时/重试语义。
type (
	ErrorClassifier = arktool.ErrorClassifier
	RetryPolicy     = arktool.RetryPolicy
	ToolMeta        = arktool.ToolMeta
)

// MetaProvider 是手写工具可选的自描述元数据能力接口。
// ManagedTool 自动实现该接口，手写工具需要自己实现 Meta() 并在 Run 内通过
// internal/tool 的 ExecWithRetry / ExecWithContext 执行，元数据才会真正生效。
type MetaProvider interface {
	adktool.Tool
	Meta() ToolMeta
}

// DefaultClassifier 直接基于现有 ClassifyError 的可重试判断。
func DefaultClassifier(err error) bool {
	classified := ClassifyError(err)
	return classified != nil && classified.Retryable
}

// readOnlyMeta 返回普通只读工具的默认元数据：可重试一次，退避 100ms。
func readOnlyMeta() ToolMeta {
	return ToolMeta{
		ReadOnly: true,
		Retry: RetryPolicy{
			MaxAttempts: 2,
			Backoff:     defaultRetryBackoff,
			Retryable:   DefaultClassifier,
		},
	}
}

// writeMeta 返回写工具的默认元数据：不自动重试。写操作可能已有副作用。
func writeMeta() ToolMeta { return ToolMeta{} }

// 内置工具的默认超时。按阻塞风险分档：外部 I/O 最长，文件/artifact 次之，其余本地工具兜底。
const (
	// DefaultToolTimeout 是 policy.json 中 tool_timeout 的默认值，也是未单独列出工具的默认超时。
	DefaultToolTimeout = arktool.DefaultTimeout

	timeoutGenerateImage = 5*time.Minute + 30*time.Second
	timeoutPhotoContent  = 2*time.Minute + 30*time.Second
	timeoutLoadArtifacts = time.Minute
	timeoutLocal         = arktool.DefaultTimeout
	timeoutRunCommand    = MaxCommandTimeout + 30*time.Second
)

// defaultToolTimeouts 是内置工具按阻塞风险的默认超时，既是工具自身代码默认，
// 也是 policy.json 首次写入 tool_timeouts 的内容。
var defaultToolTimeouts = map[string]time.Duration{
	domain.ToolGenerateImage:        timeoutGenerateImage,
	domain.ToolQueryPhotosByContent: timeoutPhotoContent,
	domain.ToolQueryPhotosByTime:    timeoutLocal,
	domain.ToolQueryPhotosByPeople:  timeoutLocal,
	domain.ToolQueryPhotosByPlace:   timeoutLocal,
	domain.ToolReadFile:             timeoutLocal,
	domain.ToolWriteFile:            timeoutLocal,
	domain.ToolEditFile:             timeoutLocal,
	domain.ToolListDirectory:        timeoutLocal,
	domain.ToolGlob:                 timeoutLocal,
	domain.ToolGrep:                 timeoutLocal,
	domain.ToolRunCommand:           timeoutRunCommand,
	domain.ToolMemory:               timeoutLocal,
	domain.ToolCreateImportTask:     timeoutLocal,
	domain.ToolGetImportTask:        timeoutLocal,
	domain.ToolListImportTasks:      timeoutLocal,
	domain.ToolCancelImportTask:     timeoutLocal,
	domain.ToolRetryImportTask:      timeoutLocal,
	domain.ToolListArtifacts:        timeoutLocal,
	domain.ToolLoadArtifacts:        timeoutLoadArtifacts,
}

// DefaultTimeouts 返回内置工具默认超时的副本，供 policy.json 默认值与首次写入使用。
func DefaultTimeouts() map[string]time.Duration {
	out := make(map[string]time.Duration, len(defaultToolTimeouts))
	for name, d := range defaultToolTimeouts {
		out[name] = d
	}
	return out
}

// resolveToolTimeout 在 provider 非空时解析生效超时，否则返回代码默认。
func resolveToolTimeout(provider arktool.PolicyProvider, name string, codeDefault time.Duration) time.Duration {
	if provider == nil {
		return codeDefault
	}
	return provider.ResolveTimeout(name, codeDefault)
}
