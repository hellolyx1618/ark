package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/localmodels"
	"github.com/hellolyx1618/ark/internal/sidecar"
)

// LocalModelService 负责本地模型服务进程、模型下载任务与下载缓存。
type LocalModelService struct {
	client  *sidecar.Client
	manager LocalServiceManager
	paths   config.Paths

	localMu sync.Mutex
	// 服务停止时无法向 Python 查询，缓存最后一次可见状态，避免把已下载模型显示成未下载。
	localModels []LocalModelView
	localJobs   map[string]LocalDownloadJob
	// downloadRates 保存每个下载任务上一次字节数与时间，用来估算速度。
	downloadRates map[string]downloadRateSample
}

type downloadRateSample struct {
	at    time.Time
	bytes int64
	speed int64
}

// minDownloadRateInterval 内的重复查询沿用上一次速度，避免 200ms 与 1s 两个轮询
// 同时到达时用极短的时间差算出虚高的速度。
const minDownloadRateInterval = 250 * time.Millisecond

// NewLocalModelService 创建本地模型服务。
func NewLocalModelService(client *sidecar.Client, manager LocalServiceManager, paths config.Paths) *LocalModelService {
	return &LocalModelService{
		client:        client,
		manager:       manager,
		paths:         paths,
		localJobs:     make(map[string]LocalDownloadJob),
		downloadRates: make(map[string]downloadRateSample),
	}
}

// SidecarReady 探测本地模型服务是否在运行。
func (s *LocalModelService) SidecarReady() bool {
	_, err := s.client.Health(context.Background())
	return err == nil
}

// SidecarMemory 返回 sidecar 进程的实时内存快照。
func (s *LocalModelService) SidecarMemory(ctx context.Context) (sidecar.MemoryStats, error) {
	if s == nil || s.client == nil {
		return sidecar.MemoryStats{}, ErrSidecarUnavailable
	}
	return s.client.MemoryStats(ctx)
}

// ListLocalModels 返回内置模型的展示状态。服务不可用时保留最后一次已知状态，
// 只把运行时状态改成 unloaded，避免把已下载模型误显示为未下载。
func (s *LocalModelService) ListLocalModels(ctx context.Context) ([]LocalModelView, error) {
	var infos []sidecar.ModelInfo
	var err error
	if s.client != nil {
		infos, err = s.client.ListModels(ctx)
	} else {
		err = ErrSidecarUnavailable
	}
	ready := s.localServiceReady()
	s.localMu.Lock()
	defer s.localMu.Unlock()
	if err != nil {
		return s.cachedLocalModelsLocked(ready), nil
	}
	byID := make(map[string]sidecar.ModelInfo, len(infos))
	for _, info := range infos {
		byID[info.ID] = info
	}
	catalog := localmodels.All()
	views := make([]LocalModelView, 0, len(catalog))
	for i, descriptor := range catalog {
		info, found := byID[descriptor.ID]
		view := newLocalModelView(descriptor, info, found)
		view.GroupFirst = i == 0 || catalog[i-1].GroupLabel != descriptor.GroupLabel
		view = effectiveLocalModelView(view, ready)
		views = append(views, view)
	}
	s.localModels = append([]LocalModelView(nil), views...)
	return append([]LocalModelView(nil), views...), nil
}

// DownloadLocalModel 创建下载任务并返回 job_id。
func (s *LocalModelService) DownloadLocalModel(ctx context.Context, modelID string) (string, error) {
	descriptor, ok := localmodels.Get(modelID)
	if !ok {
		return "", fmt.Errorf("未知的本地模型：%s", modelID)
	}
	if !descriptor.Downloadable() {
		return "", fmt.Errorf("模型 %s 不可下载：%s", modelID, descriptor.Reason)
	}
	jobID, err := s.client.DownloadModel(ctx, modelID)
	if err != nil {
		return "", err
	}
	s.localMu.Lock()
	s.localJobs[jobID] = LocalDownloadJob{JobID: jobID, ModelID: modelID, Status: "downloading"}
	s.localMu.Unlock()
	return jobID, nil
}

// LocalDownloadJob 返回一次下载任务的状态；服务短暂不可用时回落到缓存。
func (s *LocalModelService) LocalDownloadJob(ctx context.Context, jobID string) (LocalDownloadJob, error) {
	job, err := s.client.DownloadJob(ctx, jobID)
	ready := s.localServiceReady()
	now := time.Now()
	if err == nil {
		cached := LocalDownloadJob{
			JobID: job.JobID, ModelID: job.ModelID, Status: job.Status, Error: job.Error,
			Progress: job.Progress, DownloadedBytes: job.DownloadedBytes, TotalBytes: job.TotalBytes,
		}
		cached = effectiveLocalDownloadJob(cached, ready)
		s.localMu.Lock()
		cached.SpeedBytesPerSecond = s.nextDownloadSpeedLocked(jobID, cached, now)
		s.localJobs[jobID] = cached
		s.localMu.Unlock()
		return cached, nil
	}
	s.localMu.Lock()
	defer s.localMu.Unlock()
	if cached, ok := s.localJobs[jobID]; ok {
		cached = effectiveLocalDownloadJob(cached, ready)
		cached.SpeedBytesPerSecond = 0
		return cached, nil
	}
	return LocalDownloadJob{}, err
}

// nextDownloadSpeedLocked 用上一次采样的字节数与时间差估算速度。调用方需持有 localMu。
func (s *LocalModelService) nextDownloadSpeedLocked(jobID string, job LocalDownloadJob, at time.Time) int64 {
	if job.Status != "downloading" {
		delete(s.downloadRates, jobID)
		return 0
	}
	previous, ok := s.downloadRates[jobID]
	if !ok {
		s.downloadRates[jobID] = downloadRateSample{at: at, bytes: job.DownloadedBytes}
		return 0
	}
	elapsed := at.Sub(previous.at)
	if elapsed < minDownloadRateInterval {
		return previous.speed
	}
	if elapsed <= 0 || job.DownloadedBytes <= previous.bytes {
		s.downloadRates[jobID] = downloadRateSample{at: at, bytes: job.DownloadedBytes}
		return 0
	}
	speed := int64(float64(job.DownloadedBytes-previous.bytes) / elapsed.Seconds())
	s.downloadRates[jobID] = downloadRateSample{at: at, bytes: job.DownloadedBytes, speed: speed}
	return speed
}

// CancelLocalDownload 取消一次下载；已完整下载的文件保留，可再次下载续传。
func (s *LocalModelService) CancelLocalDownload(ctx context.Context, jobID string) error {
	job, err := s.client.CancelDownload(ctx, jobID)
	if err != nil {
		return err
	}
	s.localMu.Lock()
	delete(s.downloadRates, jobID)
	s.localJobs[jobID] = LocalDownloadJob{
		JobID: job.JobID, ModelID: job.ModelID, Status: job.Status, Error: job.Error,
		Progress: job.Progress, DownloadedBytes: job.DownloadedBytes, TotalBytes: job.TotalBytes,
	}
	s.localMu.Unlock()
	return nil
}

// RefreshLocalDownloadJobs 轮询所有已跟踪任务的真实状态，供界面定时调用。
func (s *LocalModelService) RefreshLocalDownloadJobs(ctx context.Context) {
	s.localMu.Lock()
	ids := make([]string, 0, len(s.localJobs))
	for id := range s.localJobs {
		ids = append(ids, id)
	}
	s.localMu.Unlock()
	for _, id := range ids {
		_, _ = s.LocalDownloadJob(ctx, id)
	}
}

// LocalDownloadJobs 返回当前已跟踪的下载任务。
func (s *LocalModelService) LocalDownloadJobs() map[string]LocalDownloadJob {
	ready := s.localServiceReady()
	s.localMu.Lock()
	defer s.localMu.Unlock()
	jobs := make(map[string]LocalDownloadJob, len(s.localJobs))
	for id, job := range s.localJobs {
		jobs[id] = effectiveLocalDownloadJob(job, ready)
	}
	return jobs
}

func (s *LocalModelService) localServiceReady() bool {
	// NewService 的 client 约定指向运行中的本地服务；没有守护器时按就绪处理。
	if s.manager == nil {
		return true
	}
	return s.manager.State() == sidecar.StateReady
}

func effectiveLocalDownloadJob(job LocalDownloadJob, ready bool) LocalDownloadJob {
	job.Status = effectiveDownloadStatus(job.Status, ready)
	if job.Status == DownloadInterrupted && job.Error == "" {
		job.Error = "本地服务已停止，下载已中断"
	}
	return job
}

func effectiveDownloadStatus(status string, ready bool) string {
	if ready || status != "downloading" {
		return status
	}
	return DownloadInterrupted
}

func effectiveLocalModelView(view LocalModelView, ready bool) LocalModelView {
	view.DownloadStatus = effectiveDownloadStatus(view.DownloadStatus, ready)
	if ready {
		return view
	}
	// 本地服务停止后 sidecar 可能还在优雅退出窗口内返回旧清单；运行时状态不能
	// 再沿用，否则会出现左侧“已停止”、右侧“运行中”的不一致。
	view.Loaded = false
	if view.RuntimeStatus != "unsupported" {
		view.RuntimeStatus = "unloaded"
	}
	return view
}

// StartLocalService 启动本地模型服务，并阻塞到健康检查通过。
func (s *LocalModelService) StartLocalService(ctx context.Context) error {
	if s.manager == nil {
		return errors.New("本地服务守护器未配置")
	}
	return s.manager.Start(ctx)
}

// StopLocalService 优雅停止本地模型服务。
func (s *LocalModelService) StopLocalService() error {
	if s.manager == nil {
		return errors.New("本地服务守护器未配置")
	}
	return s.manager.Stop(5 * time.Second)
}

// RestartLocalService 先停止再启动本地模型服务。
func (s *LocalModelService) RestartLocalService(ctx context.Context) error {
	if err := s.StopLocalService(); err != nil {
		return err
	}
	return s.StartLocalService(ctx)
}

// LocalServiceStatus 原子返回本地模型服务的状态与错误。
func (s *LocalModelService) LocalServiceStatus() (sidecar.State, error) {
	if s.manager == nil {
		return sidecar.StateStopped, nil
	}
	return s.manager.Status()
}

// LocalServiceState 返回本地模型服务的进程状态。
func (s *LocalModelService) LocalServiceState() sidecar.State {
	state, _ := s.LocalServiceStatus()
	return state
}

// LocalServiceError 返回最近一次启动失败或进程退出错误。
func (s *LocalModelService) LocalServiceError() error {
	_, err := s.LocalServiceStatus()
	return err
}

// LoadLocalModel 按需加载一个模型。
func (s *LocalModelService) LoadLocalModel(ctx context.Context, modelID string) error {
	descriptor, ok := localmodels.Get(modelID)
	if !ok {
		return fmt.Errorf("未知的本地模型：%s", modelID)
	}
	if !descriptor.Loadable() {
		return fmt.Errorf("模型 %s 不可运行：%s", modelID, descriptor.Reason)
	}
	return s.client.LoadModel(ctx, modelID)
}

// UnloadLocalModel 卸载一个按需模型。
func (s *LocalModelService) UnloadLocalModel(ctx context.Context, modelID string) error {
	if _, ok := localmodels.Get(modelID); !ok {
		return fmt.Errorf("未知的本地模型：%s", modelID)
	}
	return s.client.UnloadModel(ctx, modelID)
}

func newLocalModelView(descriptor localmodels.Descriptor, info sidecar.ModelInfo, found bool) LocalModelView {
	view := LocalModelView{
		ID:              descriptor.ID,
		Kind:            descriptor.Kind,
		Group:           descriptor.Group,
		GroupLabel:      descriptor.GroupLabel,
		Label:           descriptor.Label,
		Description:     descriptor.Description,
		Repo:            descriptor.Repo,
		DetailURL:       descriptor.DetailURL(),
		DetailLabel:     descriptor.DetailLabel(),
		DetailPrefix:    descriptor.DetailPrefix(),
		Reason:          descriptor.Reason,
		Memory:          descriptor.Memory,
		MemoryMinGB:     descriptor.MemoryMinGB,
		MemoryMaxGB:     descriptor.MemoryMaxGB,
		Default:         descriptor.Default,
		Selectable:      descriptor.Selectable,
		Pinned:          descriptor.Pinned,
		RequiresReindex: descriptor.RequiresReindex,
		Enabled:         descriptor.Enabled,
		Downloadable:    descriptor.Downloadable(),
		Loadable:        descriptor.Loadable(),
		DownloadStatus:  "unknown",
		RuntimeStatus:   "unloaded",
	}
	if descriptor.Kind == "asr" {
		view.RuntimeStatus = "unsupported"
	}
	if !found {
		return view
	}
	view.Downloaded = info.Downloaded
	view.Loaded = info.Loaded
	if info.DownloadStatus != "" {
		view.DownloadStatus = info.DownloadStatus
	} else if info.Downloaded {
		view.DownloadStatus = "downloaded"
	}
	if info.RuntimeStatus != "" {
		view.RuntimeStatus = info.RuntimeStatus
	} else if info.Loaded {
		view.RuntimeStatus = "loaded"
	}
	return view
}

func (s *LocalModelService) cachedLocalModelsLocked(ready bool) []LocalModelView {
	catalog := localmodels.All()
	cached := make(map[string]LocalModelView, len(s.localModels))
	for _, view := range s.localModels {
		cached[view.ID] = view
	}
	modelsDir := s.paths.ModelsDir()
	views := make([]LocalModelView, 0, len(catalog))
	for i, descriptor := range catalog {
		view := newLocalModelView(descriptor, sidecar.ModelInfo{}, false)
		view.GroupFirst = i == 0 || catalog[i-1].GroupLabel != descriptor.GroupLabel
		old, hasOld := cached[descriptor.ID]
		if hasOld && old.DownloadStatus != "" && old.DownloadStatus != "unknown" {
			// sidecar 曾经报告过状态时，保留最后一次已知结果。
			view.Downloaded = old.Downloaded
			view.DownloadStatus = old.DownloadStatus
		} else if descriptor.DownloadedAt(modelsDir) {
			// 冷启动时没有缓存，直接按本地权重目录判定磁盘事实。
			view.Downloaded = true
			view.DownloadStatus = "downloaded"
		}
		view = effectiveLocalModelView(view, ready)
		views = append(views, view)
	}
	return views
}

// SidecarState 是本地 Python 服务的状态。
type SidecarState string

const (
	SidecarStopped    SidecarState = "stopped"
	SidecarStarting   SidecarState = "starting"
	SidecarReady      SidecarState = "ready"
	SidecarRestarting SidecarState = "restarting" // 崩溃重启，或空闲回收后的重启窗口
)

// SidecarInfo 描述本地 Python 服务（单进程，127.0.0.1:8970）。
type SidecarInfo struct {
	State   SidecarState `json:"state"`
	Address string       `json:"address"`
	Role    string       `json:"role"` // P0 固定为 "all"
}
