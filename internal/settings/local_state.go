package settings

import (
	"strings"

	"github.com/hellolyx1618/ark/internal/service"
)

// localModelPhase 是一张本地模型卡片此刻唯一的状态。下载、加载、运行与“不支持”
// 都从同一份状态派生，避免徽标、按钮和进度条各自判断、互相打架。
type localModelPhase string

const (
	localPhaseNotDownloaded localModelPhase = "not-downloaded"
	localPhaseDownloading   localModelPhase = "downloading"
	localPhaseInterrupted   localModelPhase = "interrupted"
	localPhaseDownloadFail  localModelPhase = "download-failed"
	localPhaseCancelled     localModelPhase = "cancelled"
	localPhaseDownloaded    localModelPhase = "downloaded"
	localPhaseStarting      localModelPhase = "starting"
	localPhaseRunning       localModelPhase = "running"
	localPhaseStopping      localModelPhase = "stopping"
	localPhaseUnavailable   localModelPhase = "unavailable"
)

const (
	localOpStarting = "starting"
	localOpStopping = "stopping"
)

// LocalModelOp 是一次还没完成的模型级操作（启动 / 停止），或它留下的错误。
// 单独放进信号里，界面才能在接口返回前立即显示“启动中 / 停止中”。
type LocalModelOp struct {
	ModelID string
	Kind    string // starting | stopping
	Error   string
}

type localModelState struct {
	Phase  localModelPhase
	Label  string
	Reason string
}

// deriveLocalModelState 从模型、下载任务与进行中的操作派生唯一的状态。
// 模型列表和任务列表都可能是旧快照，所以顺序以更具体的证据为先：任务状态 >
// 下载结果 > 进行中的操作 / sidecar 加载状态 > 已加载 > 可运行性。
func deriveLocalModelState(model service.LocalModelView, job service.LocalDownloadJob, hasJob bool, op LocalModelOp) localModelState {
	status := model.DownloadStatus
	if hasJob && job.Status != "" {
		status = job.Status
	}
	switch status {
	case "downloading":
		return localModelState{Phase: localPhaseDownloading, Label: "下载中"}
	case service.DownloadInterrupted:
		reason := job.Error
		if reason == "" {
			reason = "本地服务已停止，下载已中断"
		}
		return localModelState{Phase: localPhaseInterrupted, Label: "下载中断", Reason: reason}
	case "download_failed":
		reason := job.Error
		if reason == "" {
			reason = "下载失败，可重试下载"
		}
		return localModelState{Phase: localPhaseDownloadFail, Label: "下载失败", Reason: reason}
	case service.DownloadCancelled:
		reason := job.Error
		if reason == "" {
			reason = "下载已取消"
		}
		return localModelState{Phase: localPhaseCancelled, Label: "已取消", Reason: reason}
	}
	if !model.Downloaded {
		return localModelState{Phase: localPhaseNotDownloaded, Label: "未下载"}
	}
	pending := op.ModelID == model.ID
	if (pending && op.Kind == localOpStarting) || model.RuntimeStatus == "loading" {
		return localModelState{Phase: localPhaseStarting, Label: "启动中"}
	}
	if pending && op.Kind == localOpStopping {
		return localModelState{Phase: localPhaseStopping, Label: "停止中"}
	}
	if localModelRunning(model) {
		return localModelState{Phase: localPhaseRunning, Label: "运行中"}
	}
	if !model.Loadable {
		reason := strings.TrimSpace(model.Reason)
		if reason == "" {
			reason = "当前版本暂不支持运行这个模型"
		}
		return localModelState{Phase: localPhaseUnavailable, Label: "不可用", Reason: reason}
	}
	return localModelState{Phase: localPhaseDownloaded, Label: "已下载"}
}

// canStopLocalModel 表示这个模型可以单独停止。常驻模型只能随本地服务启停。
func canStopLocalModel(model service.LocalModelView) bool {
	return localModelRunning(model) && model.Loadable && !model.Pinned
}

// localPhaseAllowsDownload 判断这一状态是否应提供下载 / 重试按钮。
func localPhaseAllowsDownload(phase localModelPhase, model service.LocalModelView) bool {
	if !model.Downloadable {
		return false
	}
	switch phase {
	case localPhaseNotDownloaded, localPhaseInterrupted, localPhaseDownloadFail, localPhaseCancelled:
		return true
	default:
		return false
	}
}

// runningLocalModelsText 是左侧服务卡里的“正在运行哪些类型”的一行概览。
func runningLocalModelsText(models []service.LocalModelView) string {
	var names []string
	for _, model := range models {
		if localModelRunning(model) {
			name := model.GroupLabel
			if name == "" {
				name = model.Label
			}
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "暂无模型运行"
	}
	return "运行中：" + strings.Join(names, "、")
}
