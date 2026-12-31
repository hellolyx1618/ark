// Package service 是应用的服务层。
package service

import (
	"context"
	"errors"
	"time"

	"github.com/hellolyx1618/ark/internal/sidecar"
)

// ErrNotImplemented 表示该能力在当前骨架阶段尚未实现。
var ErrNotImplemented = errors.New("ark: 尚未实现（当前为框架骨架）")

// ErrSidecarUnavailable 表示本地模型服务没有运行（或中途退出），导入无法进行。
// 服务可由设置页通过 LocalServiceManager 显式启动；导入等能力在进程未就绪时仍返回此错误。
var ErrSidecarUnavailable = errors.New("ark: 本地模型服务没有运行")

// ErrImportRunning 表示已有一批文件正在导入。本地服务一次只加工一个文件，
// 同时提交两批只会排队，所以后提交的一批直接拒绝。
var ErrImportRunning = errors.New("ark: 已有一批文件正在导入")

const (
	// SettingHFEndpoint 保存模型下载使用的 Hugging Face 端点。空串表示直连官方站。
	SettingHFEndpoint = "local.hfEndpoint"
	// HFEndpointMirror 是国内镜像预设值，界面上也用它识别“国内镜像”选项。
	HFEndpointMirror = "https://hf-mirror.com"

	// DownloadInterrupted 表示本地服务停止后，原先的下载任务已不可能继续。
	DownloadInterrupted = "download_interrupted"
	// DownloadCancelled 表示用户主动取消下载；已完整下载的文件保留，可再次下载续传。
	DownloadCancelled = "download_cancelled"
)

// LocalServiceManager 是本地模型服务的进程守护能力，由 sidecar.Manager 实现。
// 测试用替身实现同一接口，GUI 不直接依赖进程管理细节。
type LocalServiceManager interface {
	Start(ctx context.Context) error
	Stop(grace time.Duration) error
	State() sidecar.State
	LastError() error
	Status() (sidecar.State, error)
}

// LocalModelView 是设置页展示的一行本地模型状态。
type LocalModelView struct {
	ID              string
	Kind            string
	Group           string
	GroupLabel      string
	GroupFirst      bool
	Label           string
	Description     string
	Repo            string
	DetailURL       string
	DetailLabel     string
	DetailPrefix    string
	Reason          string
	Default         bool
	Selectable      bool
	Pinned          bool
	RequiresReindex bool
	Enabled         bool
	Downloadable    bool
	Loadable        bool
	Downloaded      bool
	Loaded          bool
	DownloadStatus  string
	RuntimeStatus   string
	Memory          string
	MemoryMinGB     float64
	MemoryMaxGB     float64
}

// LocalDownloadJob 是一次模型下载的可轮询状态。
type LocalDownloadJob struct {
	JobID           string
	ModelID         string
	Status          string
	Error           string
	Progress        int
	DownloadedBytes int64
	TotalBytes      int64
	// SpeedBytesPerSecond 由 Go 侧相邻两次轮询的字节差估算；还没有第二个采样时为 0。
	SpeedBytesPerSecond int64
}

// 单个文件的导入结果，即 ImportProgressPayload.State 的取值。
const (
	ImportDone    = "done"    // 已加工成记忆并入库
	ImportFailed  = "failed"  // 加工失败，Error 里是原因
	ImportSkipped = "skipped" // 之前导入过，这次跳过
)

// ImportProgressPayload 描述单个文件的加工结果。
type ImportProgressPayload struct {
	Path    string `json:"path"`
	ItemID  int64  `json:"itemId"`
	State   string `json:"state"`             // done | failed | skipped
	Error   string `json:"error,omitempty"`   // 失败原因，state 为 failed 时有值
	Caption string `json:"caption,omitempty"` // 入库的画面描述，state 为 done 时有值
}
