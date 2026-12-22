package settings

import (
	"strings"
	"testing"

	"github.com/hellolyx1618/ark/internal/service"
)

func TestDeriveLocalModelStateCoversEveryPhase(t *testing.T) {
	const modelID = "Qwen3-VL-4B-Instruct-4bit"
	base := service.LocalModelView{
		ID:             modelID,
		Downloaded:     true,
		DownloadStatus: "downloaded",
		RuntimeStatus:  "unloaded",
		Loadable:       true,
		Downloadable:   true,
	}
	notDownloaded := base
	notDownloaded.Downloaded = false
	notDownloaded.DownloadStatus = "not_downloaded"
	downloading := base
	downloading.Downloaded = false
	downloading.DownloadStatus = "downloading"
	interrupted := base
	interrupted.Downloaded = false
	interrupted.DownloadStatus = service.DownloadInterrupted
	downloadFailed := base
	downloadFailed.Downloaded = false
	downloadFailed.DownloadStatus = "download_failed"
	cancelled := base
	cancelled.Downloaded = false
	cancelled.DownloadStatus = service.DownloadCancelled
	loading := base
	loading.RuntimeStatus = "loading"
	running := base
	running.Loaded = true
	running.RuntimeStatus = "active"
	unavailable := base
	unavailable.ID = "Qwen3-ASR-0.6B-8bit"
	unavailable.Loadable = false
	unavailable.RuntimeStatus = "unsupported"
	unavailable.Reason = "视频转写功能尚未接入，暂时不能运行"

	cases := []struct {
		name       string
		model      service.LocalModelView
		job        service.LocalDownloadJob
		hasJob     bool
		op         LocalModelOp
		wantPhase  localModelPhase
		wantLabel  string
		wantReason string
	}{
		{
			name: "not downloaded", model: notDownloaded,
			wantPhase: localPhaseNotDownloaded, wantLabel: "未下载",
		},
		{
			name: "downloading", model: downloading,
			job:    service.LocalDownloadJob{Status: "downloading", Progress: 42, DownloadedBytes: 420, TotalBytes: 1000, SpeedBytesPerSecond: 1024},
			hasJob: true, wantPhase: localPhaseDownloading, wantLabel: "下载中",
		},
		{
			name: "interrupted", model: interrupted,
			job:    service.LocalDownloadJob{Status: service.DownloadInterrupted, Error: "本地服务已停止，下载已中断"},
			hasJob: true, wantPhase: localPhaseInterrupted, wantLabel: "下载中断", wantReason: "本地服务已停止，下载已中断",
		},
		{
			name: "failed with job reason", model: downloadFailed,
			job:    service.LocalDownloadJob{Status: "download_failed", Error: "[Errno 32] Broken pipe"},
			hasJob: true, wantPhase: localPhaseDownloadFail, wantLabel: "下载失败", wantReason: "[Errno 32] Broken pipe",
		},
		{
			name: "cancelled", model: cancelled,
			job:    service.LocalDownloadJob{Status: service.DownloadCancelled, Error: "下载已取消"},
			hasJob: true, wantPhase: localPhaseCancelled, wantLabel: "已取消", wantReason: "下载已取消",
		},
		{
			name: "downloaded", model: base,
			wantPhase: localPhaseDownloaded, wantLabel: "已下载",
		},
		{
			name: "starting from sidecar", model: loading,
			wantPhase: localPhaseStarting, wantLabel: "启动中",
		},
		{
			name: "starting from pending load", model: base,
			op:        LocalModelOp{ModelID: modelID, Kind: localOpStarting},
			wantPhase: localPhaseStarting, wantLabel: "启动中",
		},
		{
			name: "stopping from pending unload", model: running,
			op:        LocalModelOp{ModelID: modelID, Kind: localOpStopping},
			wantPhase: localPhaseStopping, wantLabel: "停止中",
		},
		{
			name: "running", model: running,
			wantPhase: localPhaseRunning, wantLabel: "运行中",
		},
		{
			name: "unavailable with reason", model: unavailable,
			wantPhase: localPhaseUnavailable, wantLabel: "不可用", wantReason: "视频转写功能尚未接入，暂时不能运行",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := deriveLocalModelState(tc.model, tc.job, tc.hasJob, tc.op)
			if got.Phase != tc.wantPhase || got.Label != tc.wantLabel {
				t.Fatalf("state = %+v，期望 phase=%q label=%q", got, tc.wantPhase, tc.wantLabel)
			}
			if got.Reason != tc.wantReason {
				t.Errorf("reason = %q，期望 %q", got.Reason, tc.wantReason)
			}
		})
	}
}

func TestCanStopLocalModel(t *testing.T) {
	m := service.LocalModelView{Downloaded: true, Loaded: true, Loadable: true}
	if !canStopLocalModel(m) {
		t.Error("已加载的按需模型应可停止")
	}
	m.Pinned = true
	if canStopLocalModel(m) {
		t.Error("常驻模型不应提供单独停止")
	}
	m.Pinned = false
	m.Loaded = false
	m.RuntimeStatus = "unloaded"
	if canStopLocalModel(m) {
		t.Error("未运行的模型不需要停止")
	}
}

func TestLocalPhaseAllowsDownload(t *testing.T) {
	model := service.LocalModelView{Downloadable: true}
	for _, phase := range []localModelPhase{localPhaseNotDownloaded, localPhaseInterrupted, localPhaseDownloadFail, localPhaseCancelled} {
		if !localPhaseAllowsDownload(phase, model) {
			t.Errorf("phase %q 应允许下载或重试", phase)
		}
	}
	for _, phase := range []localModelPhase{localPhaseDownloading, localPhaseDownloaded, localPhaseStarting, localPhaseRunning, localPhaseStopping, localPhaseUnavailable} {
		if localPhaseAllowsDownload(phase, model) {
			t.Errorf("phase %q 不应再显示下载按钮", phase)
		}
	}
	if localPhaseAllowsDownload(localPhaseNotDownloaded, service.LocalModelView{}) {
		t.Error("不可下载的模型不应显示下载按钮")
	}
}

func TestRunningLocalModelsText(t *testing.T) {
	models := []service.LocalModelView{
		{GroupLabel: "视觉理解模型", Loaded: true, RuntimeStatus: "active"},
		{GroupLabel: "文本检索模型", Loaded: true, RuntimeStatus: "loaded"},
		{GroupLabel: "人脸模型", Downloaded: true},
	}
	got := runningLocalModelsText(models)
	if got != "运行中：视觉理解模型、文本检索模型" {
		t.Errorf("runningLocalModelsText = %q", got)
	}
	if got := runningLocalModelsText(models[2:]); got != "暂无模型运行" {
		t.Errorf("没有运行模型时 = %q", got)
	}
}

func TestDownloadProgressPresentation(t *testing.T) {
	job := service.LocalDownloadJob{
		Status: "downloading", Progress: 42, DownloadedBytes: 1024 * 1024, TotalBytes: 4 * 1024 * 1024,
		SpeedBytesPerSecond: 2 * 1024 * 1024,
	}
	if got := formatDownloadAmount(job); got != "1.0 MB / 4.0 MB" {
		t.Errorf("formatDownloadAmount() = %q", got)
	}
	if got := downloadPercentText(job); got != "25%" {
		t.Errorf("进度应按字节数算成 25%%，实际 %q（不能沿用 sidecar 被截断的整数）", got)
	}
	got := formatDownloadSpeed(job)
	for _, want := range []string{"2.0 MB/s", "预计剩余约 2 秒"} {
		if !strings.Contains(got, want) {
			t.Errorf("formatDownloadSpeed() = %q，应包含 %q", got, want)
		}
	}

	// 2 MB / 275.3 MB 的真实百分比是 0.7%，不能显示成像卡住的 0%。
	tiny := service.LocalDownloadJob{
		ModelID: "m", Status: "downloading", Progress: 0,
		DownloadedBytes: 2_000_000, TotalBytes: 275_300_000, SpeedBytesPerSecond: 2_500_000,
	}
	if got := downloadPercentText(tiny); got != "0.7%" {
		t.Errorf("小比例进度 = %q，期望 0.7%%", got)
	}
	if got := downloadProgressValue(map[string]service.LocalDownloadJob{"job": tiny}, "m"); got <= 0 {
		t.Errorf("进度条应使用字节比例，实际 %v", got)
	}
	if got := formatDownloadAmount(service.LocalDownloadJob{Status: "downloading"}); got != "正在准备下载" {
		t.Errorf("未知字节数时 = %q", got)
	}
	if got := formatByteCount(420); got != "420 B" {
		t.Errorf("formatByteCount(420) = %q", got)
	}
	if got := formatByteCount(1536); got != "1.5 KB" {
		t.Errorf("formatByteCount(1536) = %q", got)
	}
	if got := formatDownloadSpeed(service.LocalDownloadJob{Status: "downloading"}); got != "" {
		t.Errorf("没有速度样本时 = %q", got)
	}
	for _, tc := range []struct {
		seconds float64
		want    string
	}{
		{0.4, "不到 1 秒"}, {12.1, "13 秒"}, {90, "1 分 30 秒"}, {3600, "1 小时"}, {3900, "1 小时 5 分"},
	} {
		if got := formatRemainingTime(tc.seconds); got != tc.want {
			t.Errorf("formatRemainingTime(%v) = %q，期望 %q", tc.seconds, got, tc.want)
		}
	}
}
