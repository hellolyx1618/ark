package settings

import (
	"testing"

	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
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
