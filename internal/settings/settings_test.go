package settings

import (
	"testing"

	"ark/internal/service"
	"ark/internal/sidecar"
)

func TestLocalDownloadJobForModelPrefersDownloading(t *testing.T) {
	jobs := map[string]service.LocalDownloadJob{
		"old": {JobID: "old", ModelID: "Qwen3-VL-4B-Instruct-4bit", Status: service.DownloadCancelled},
		"new": {JobID: "new", ModelID: "Qwen3-VL-4B-Instruct-4bit", Status: "downloading"},
	}
	got, ok := downloadJobForModel(jobs, "Qwen3-VL-4B-Instruct-4bit")
	if !ok || got.JobID != "new" {
		t.Fatalf("当前下载任务 = %+v, ok=%v", got, ok)
	}
}

func TestLocalModelStateLabelShowsDownloadedUnsupported(t *testing.T) {
	view := service.LocalModelView{
		ID:             "Qwen3-ASR-0.6B-8bit",
		Downloaded:     true,
		DownloadStatus: "downloaded",
		RuntimeStatus:  "unsupported",
	}
	if got := modelStateLabel(view); got != "已下载 · 暂不支持运行" {
		t.Fatalf("已下载 ASR 的状态标签 = %q", got)
	}
}

func TestLocalMemoryUsage(t *testing.T) {
	const mb = 1024 * 1024
	cases := []struct {
		stats sidecar.MemoryStats
		want  float64
	}{
		{stats: sidecar.MemoryStats{}, want: 0},
		{stats: sidecar.MemoryStats{RSSBytes: 128 * mb, PeakBytes: 256 * mb}, want: 0.5},
		{stats: sidecar.MemoryStats{RSSBytes: 300 * mb, PeakBytes: 256 * mb}, want: 1},
	}
	for _, tc := range cases {
		if got := memoryUsage(tc.stats); got != tc.want {
			t.Errorf("memoryUsage(%+v) = %v, want %v", tc.stats, got, tc.want)
		}
	}
}
