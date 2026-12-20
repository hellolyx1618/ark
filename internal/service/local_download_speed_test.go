package service

import (
	"testing"
	"time"
)

func TestNextDownloadSpeedLocked(t *testing.T) {
	svc := &LocalModelService{downloadRates: map[string]downloadRateSample{}}
	start := time.Unix(1_000_000, 0)
	job := LocalDownloadJob{Status: "downloading", DownloadedBytes: 1000}
	if got := svc.nextDownloadSpeedLocked("job-1", job, start); got != 0 {
		t.Fatalf("第一次采样还没有速度，实际 %d", got)
	}
	job.DownloadedBytes = 1000 + 512*1024
	if got := svc.nextDownloadSpeedLocked("job-1", job, start.Add(500*time.Millisecond)); got != 1024*1024 {
		t.Errorf("0.5 秒下载 512 KB 的速度 = %d B/s，期望 1048576", got)
	}
	// 相邻的 200ms 与 1s 轮询同时到达时，不重新用极短时间差计算速度。
	job.DownloadedBytes += 1000
	if got := svc.nextDownloadSpeedLocked("job-1", job, start.Add(550*time.Millisecond)); got != 1024*1024 {
		t.Errorf("间隔太短时应沿用上一次速度，实际 %d", got)
	}
	// 下载结束后清掉采样；同一个 job id 再次下载时速度不沿用旧值。
	job.Status = "downloaded"
	if got := svc.nextDownloadSpeedLocked("job-1", job, start.Add(time.Second)); got != 0 {
		t.Errorf("下载完成后速度应归零，实际 %d", got)
	}
	job.Status = "downloading"
	if got := svc.nextDownloadSpeedLocked("job-1", job, start.Add(2*time.Second)); got != 0 {
		t.Errorf("完成后重新采样不应沿用旧速度，实际 %d", got)
	}
}
