package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"ark/internal/imagegen"
	"ark/internal/personal"
	"ark/internal/service"
	"ark/internal/sidecar"
	"ark/internal/sidecar/sidecartest"
	"ark/internal/store"
	"ark/internal/uitest"
)

type settingsManager struct {
	mu         sync.RWMutex
	state      sidecar.State
	err        error
	hfEndpoint string
}

func (m *settingsManager) Start(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state = sidecar.StateReady
	return nil
}

func (m *settingsManager) Stop(time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state = sidecar.StateStopped
	return nil
}

func (m *settingsManager) State() sidecar.State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.state
}
func (m *settingsManager) LastError() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.err
}
func (m *settingsManager) Status() (sidecar.State, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.state, m.err
}
func (m *settingsManager) SetHFEndpoint(endpoint string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hfEndpoint = endpoint
}
func (m *settingsManager) endpoint() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.hfEndpoint
}

func TestSettingsLocalModelsTab(t *testing.T) {
	fake := &sidecartest.Fake{
		MemoryStats: sidecar.MemoryStats{RSSBytes: 128 * 1024 * 1024, PeakBytes: 256 * 1024 * 1024},
		Models: []sidecar.ModelInfo{
			{
				ID: "Qwen3-VL-4B-Instruct-4bit", Kind: "vlm", Downloaded: true, Loaded: true,
				DownloadStatus: "downloaded", RuntimeStatus: "active",
			},
			{
				ID: "insightface", Kind: "faces", Downloaded: true,
				DownloadStatus: "downloaded", RuntimeStatus: "unloaded",
			},
			{
				ID: "Qwen3-ASR-0.6B-8bit", Kind: "asr",
				DownloadStatus: "not_downloaded", RuntimeStatus: "unsupported",
			},
		},
	}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := &settingsManager{state: sidecar.StateReady, err: errors.New("exit status 3")}
	svc := newTestServiceWithManager(t, st, fake.Start(t), manager)
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if !a.Sidecar.Peek() {
		t.Error("守护器报告已就绪时，侧栏状态也应同步为已就绪")
	}
	if tt.HasText("本地服务未启动") {
		t.Error("守护器已就绪时，侧栏不应显示“本地服务未启动”")
	}

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Settings.Tab.Peek() != 0 {
		t.Fatalf("设置页初始标签 = %d，期望对话模型", a.Settings.Tab.Peek())
	}
	card, ok := tt.Find("对话模型配置")
	if !ok {
		t.Fatal("对话模型页应显示配置卡片")
	}
	if card.W > 640 {
		t.Errorf("对话模型配置卡片过宽：%v", card)
	}
	save, ok := tt.Find("保存")
	if !ok {
		t.Fatal("对话模型页应显示保存按钮")
	}
	if save.W < 70 || save.H < 30 {
		t.Errorf("保存按钮过小：%v", save)
	}
	status, ok := tt.Find("保存状态")
	if !ok {
		t.Fatal("对话模型页应显示保存状态区域")
	}
	if status.X+status.W > save.X {
		t.Errorf("保存按钮应右对齐：状态 %v，按钮 %v", status, save)
	}
	if _, ok := tt.Find("显示 API Key"); !ok {
		t.Error("API Key 应提供显示切换")
	}
	if tt.HasExactText("显示") {
		t.Error("API Key 显示切换应只显示图标")
	}
	for range 2 {
		if err := tt.Click("显示 API Key"); err != nil {
			t.Fatal(err)
		}
	}
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.Settings.Tab.Peek() != 1 {
		t.Fatalf("点击本地模型后标签 = %d", a.Settings.Tab.Peek())
	}
	if !tt.HasText("Qwen3-VL-4B-Instruct-4bit") || !tt.HasText("Qwen3-ASR-0.6B-8bit") {
		t.Error("本地模型分页应显示固定模型清单")
	}
	if tt.HasText("Qwen3-VL-8B-Instruct-4bit") || tt.HasText("视频转写 · Qwen3-ASR-1.7B") {
		t.Error("不应出现 8B 或旧 ASR 占位文案")
	}
	if !tt.HasText("已就绪") {
		t.Error("本地服务状态应显示简洁中文")
	}
	if tt.HasText("exit status 3") {
		t.Error("ready 状态不应同时显示旧的进程错误")
	}
	if !tt.HasText("本地服务内存") || !tt.HasText("128 MB") || !tt.HasText("峰值 256 MB") {
		t.Error("左侧应显示本地服务实时内存与峰值")
	}
	if !tt.HasText("运行中 1 个") {
		t.Error("模型列表顶部应概括运行中的模型数量")
	}
	if !tt.HasText("运行中：视觉理解模型") {
		t.Error("本地服务卡应列出正在运行的模型")
	}
	if !tt.HasText("预计内存 常驻 4–6 GB") {
		t.Error("模型卡应显示精简后的预计内存")
	}
	if !tt.HasText("仓库：") || !tt.HasText("mlx-community/Qwen3-VL-4B-Instruct-4bit") {
		t.Error("模型卡应在模型名下方显示 Hugging Face 仓库")
	}
	if err := tt.Click("mlx-community/Qwen3-VL-4B-Instruct-4bit"); err != nil {
		t.Fatal(err)
	}
	if urls := tt.OpenedURLs(); len(urls) != 1 || urls[0] != "https://huggingface.co/mlx-community/Qwen3-VL-4B-Instruct-4bit" {
		t.Errorf("仓库链接打开地址 = %v", urls)
	}
	if !tt.HasText("详情：") || !tt.HasText("Gourieff/ReActor · buffalo_l.zip") {
		t.Error("人脸模型卡应显示 Hugging Face 数据集详情链接")
	}
	if err := tt.Click("Gourieff/ReActor · buffalo_l.zip"); err != nil {
		t.Fatal(err)
	}
	wantFaceURL := "https://huggingface.co/datasets/Gourieff/ReActor/blob/main/models/buffalo_l.zip"
	if urls := tt.OpenedURLs(); len(urls) != 2 || urls[1] != wantFaceURL {
		t.Errorf("人脸详情链接打开地址 = %v", urls)
	}
	if !tt.HasText("运行中") || !tt.HasText("未下载") {
		t.Error("模型卡应显示简洁的运行与下载状态")
	}
	if tt.HasText("来源：") || tt.HasText("状态模型（与技术方案一致）") {
		t.Error("模型卡与左侧不应再堆砌说明文字")
	}
	if err := tt.Click("卸载"); err == nil {
		t.Error("不应出现卸载按钮")
	}

	if err := tt.Click("下载 Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.Settings.DownloadJobs.Peek()) > 0 })
	jobs := a.Settings.DownloadJobs.Peek()
	if len(jobs) != 1 {
		t.Fatalf("下载任务数 = %d", len(jobs))
	}
	for _, job := range jobs {
		if job.ModelID != "Qwen3-ASR-0.6B-8bit" || job.Status != "downloading" {
			t.Errorf("下载任务 = %+v", job)
		}
	}

	if err := tt.Click("运行 insightface / buffalo_l"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(fake.Loads()) == 1 })
	if loads := fake.Loads(); len(loads) != 1 || loads[0] != "insightface" {
		t.Errorf("运行请求 = %v", loads)
	}

	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.ServiceState.Peek() == sidecar.StateStopped })
	if err := tt.Click("启动"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.ServiceState.Peek() == sidecar.StateReady })
	if !a.Sidecar.Peek() || tt.HasText("本地服务未启动") {
		t.Error("设置页启动本地服务后，侧栏状态应立即更新为已就绪")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsLocalModelsShowCatalogWhenServiceStopped(t *testing.T) {
	// 服务停止时按磁盘事实兜底；隔离出空目录，避免读到本机已下载模型。
	t.Setenv("ARK_MODELS_DIR", t.TempDir())
	fake := &sidecartest.Fake{ModelStatus: http.StatusServiceUnavailable}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := &settingsManager{state: sidecar.StateStopped}
	svc := newTestServiceWithManager(t, st, fake.Start(t), manager)
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.Settings.LocalModels.Peek()) == 4 })
	if !tt.HasText("已停止") {
		t.Error("本地服务应显示已停止")
	}
	if !tt.HasText("本地服务未启动，暂时不能运行模型") {
		t.Error("服务停止时模型列表标题应说明暂时不能运行及原因")
	}
	if !tt.HasText("Qwen3-VL-4B-Instruct-4bit") || !tt.HasText("Qwen3-ASR-0.6B-8bit") {
		t.Error("服务停止时仍应显示固定模型清单")
	}
	if err := tt.Click("下载 Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.Settings.DownloadJobs.Peek()) != 0 {
		t.Error("服务停止时下载按钮应不可用")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsHFEndpoint(t *testing.T) {
	fake := &sidecartest.Fake{ModelStatus: http.StatusServiceUnavailable}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := &settingsManager{state: sidecar.StateReady}
	svc := newTestServiceWithManager(t, st, fake.Start(t), manager)
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("模型下载镜像") || !tt.HasText("默认（直连 HF）") {
		t.Fatal("本地模型页应显示默认直连的镜像设置")
	}
	if !tt.HasText("镜像用于 Hugging Face 与人脸模型下载") {
		t.Error("镜像说明应覆盖人脸模型")
	}

	if err := tt.Click("镜像选择"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("国内镜像（hf-mirror.com）"); err != nil {
		t.Fatal(err)
	}
	if a.Settings.EndpointMode.Peek() != "国内镜像（hf-mirror.com）" {
		t.Fatalf("镜像选项 = %q", a.Settings.EndpointMode.Peek())
	}
	if err := tt.Click("保存镜像设置"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.EndpointMsg.Peek() != "" })
	if endpoint, err := svc.HFEndpoint(context.Background()); err != nil || endpoint != service.HFEndpointMirror {
		t.Fatalf("保存的镜像 = %q, %v", endpoint, err)
	}
	if manager.endpoint() != service.HFEndpointMirror {
		t.Errorf("manager 镜像 = %q", manager.endpoint())
	}

	if err := tt.Click("镜像选择"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("自定义"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("自定义镜像地址"); err != nil {
		t.Fatal(err)
	}
	tt.Type("https://mirror.example")
	if a.Settings.EndpointValue.Peek() != "https://mirror.example" {
		t.Fatalf("自定义镜像输入 = %q", a.Settings.EndpointValue.Peek())
	}
	if err := tt.Click("保存镜像设置"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		endpoint, _ := svc.HFEndpoint(context.Background())
		return endpoint == "https://mirror.example"
	})
	if manager.endpoint() != "https://mirror.example" {
		t.Errorf("manager 自定义镜像 = %q", manager.endpoint())
	}
	uitest.CheckClean(t, tt)
}

func TestLocalModelCardTextIsCopyable(t *testing.T) {
	fake := &sidecartest.Fake{Models: []sidecar.ModelInfo{{
		ID: "Qwen3-VL-4B-Instruct-4bit", Kind: "vlm", Downloaded: true, Loaded: true,
		DownloadStatus: "downloaded", RuntimeStatus: "active",
	}}}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := &settingsManager{state: sidecar.StateReady}
	svc := newTestServiceWithManager(t, st, fake.Start(t), manager)
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.Settings.LocalModels.Peek()) == 4 })
	if err := tt.Click("本地模型：Qwen3-VL-4B-Instruct-4bit"); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboard("")
	if !tt.Command("selectAll") || !tt.Command("copy") {
		t.Fatal("本地模型卡片应支持全选和复制")
	}
	copied := tt.Clipboard()
	for _, want := range []string{
		"视觉理解模型",
		"Qwen3-VL-4B-Instruct-4bit",
		"mlx-community/Qwen3-VL-4B-Instruct-4bit",
		"预计内存 常驻 4–6 GB",
		"运行中",
	} {
		if !strings.Contains(copied, want) {
			t.Errorf("复制内容缺少 %q：%q", want, copied)
		}
	}
	if err := tt.Click("mlx-community/Qwen3-VL-4B-Instruct-4bit"); err != nil {
		t.Fatal(err)
	}
	if urls := tt.OpenedURLs(); len(urls) != 1 || urls[0] != "https://huggingface.co/mlx-community/Qwen3-VL-4B-Instruct-4bit" {
		t.Errorf("仓库链接打开地址 = %v", urls)
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsLocalDownloadProgressAndInterruption(t *testing.T) {
	modelID := "Qwen3-VL-4B-Instruct-4bit"
	fake := &sidecartest.Fake{
		Models: []sidecar.ModelInfo{{
			ID: modelID, Kind: "vlm", DownloadStatus: "downloading", RuntimeStatus: "unloaded",
		}},
		DownloadJobs: map[string]sidecar.DownloadJob{
			"job-1": {
				JobID: "job-1", ModelID: modelID, Status: "downloading",
				Progress: 42, DownloadedBytes: 420, TotalBytes: 1000,
			},
		},
	}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := &settingsManager{state: sidecar.StateReady}
	svc := newTestServiceWithManager(t, st, fake.Start(t), manager)
	jobID, err := svc.DownloadLocalModel(context.Background(), modelID)
	if err != nil || jobID != "job-1" {
		t.Fatalf("DownloadLocalModel = %q, %v", jobID, err)
	}
	fake.DownloadJobs[jobID] = sidecar.DownloadJob{
		JobID: jobID, ModelID: modelID, Status: "downloading",
		Progress: 42, DownloadedBytes: 420, TotalBytes: 1000,
	}
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("42%") })
	if !tt.HasText("下载进度") {
		t.Error("下载中应显示进度条与进度文案")
	}
	if !tt.HasText("正在下载 1 个模型") {
		t.Error("下载中列表顶部应概括正在下载的模型数量")
	}

	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("下载中断") })
	if !tt.HasText("重试下载") {
		t.Error("服务停止后应允许重试下载")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsLocalDownloadCancel(t *testing.T) {
	modelID := "Qwen3-VL-4B-Instruct-4bit"
	fake := &sidecartest.Fake{
		Models: []sidecar.ModelInfo{{
			ID: modelID, Kind: "vlm", DownloadStatus: "downloading", RuntimeStatus: "unloaded",
		}},
		DownloadJobs: map[string]sidecar.DownloadJob{
			"job-1": {
				JobID: "job-1", ModelID: modelID, Status: "downloading",
				Progress: 42, DownloadedBytes: 420, TotalBytes: 1000,
			},
		},
	}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := newTestServiceWithManager(t, st, fake.Start(t), &settingsManager{state: sidecar.StateReady})
	jobID, err := svc.DownloadLocalModel(context.Background(), modelID)
	if err != nil || jobID != "job-1" {
		t.Fatalf("DownloadLocalModel = %q, %v", jobID, err)
	}
	fake.DownloadJobs[jobID] = sidecar.DownloadJob{
		JobID: jobID, ModelID: modelID, Status: "downloading",
		Progress: 42, DownloadedBytes: 420, TotalBytes: 1000,
	}
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("42%") })
	if !tt.HasText("取消下载") {
		t.Fatal("下载中应提供取消按钮")
	}
	if err := tt.Click("取消下载"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("已取消") })
	if !tt.HasText("重新下载") {
		t.Error("取消后应允许重新下载")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsLocalDownloadAfterCancelShowsCurrentJob(t *testing.T) {
	modelID := "Qwen3-VL-4B-Instruct-4bit"
	fake := &sidecartest.Fake{
		Models: []sidecar.ModelInfo{{
			ID: modelID, Kind: "vlm", DownloadStatus: "downloading", RuntimeStatus: "unloaded",
		}},
	}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := newTestServiceWithManager(t, st, fake.Start(t), &settingsManager{state: sidecar.StateReady})

	oldJob, err := svc.DownloadLocalModel(context.Background(), modelID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CancelLocalDownload(context.Background(), oldJob); err != nil {
		t.Fatal(err)
	}
	newJob, err := svc.DownloadLocalModel(context.Background(), modelID)
	if err != nil || newJob == oldJob {
		t.Fatalf("重新下载 = %q, %v", newJob, err)
	}
	fake.DownloadJobs[newJob] = sidecar.DownloadJob{
		JobID: newJob, ModelID: modelID, Status: "downloading",
		Progress: 42, DownloadedBytes: 420, TotalBytes: 1000,
	}

	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("42%") })

	if err := tt.Click("取消下载"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return a.Settings.DownloadJobs.Peek()[newJob].Status == service.DownloadCancelled })
	if got := a.Settings.DownloadJobs.Peek()[oldJob].Status; got != service.DownloadCancelled {
		t.Errorf("旧任务状态 = %q", got)
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsLocalDownloadShowsFailureReason(t *testing.T) {
	modelID := "Qwen3-Embedding-0.6B-4bit-DWQ"
	fake := &sidecartest.Fake{
		Models: []sidecar.ModelInfo{{
			ID: modelID, Kind: "embedding", DownloadStatus: "download_failed", RuntimeStatus: "unloaded",
		}},
	}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := newTestServiceWithManager(t, st, fake.Start(t), &settingsManager{state: sidecar.StateReady})
	jobID, err := svc.DownloadLocalModel(context.Background(), modelID)
	if err != nil {
		t.Fatal(err)
	}
	fake.DownloadJobs[jobID] = sidecar.DownloadJob{
		JobID: jobID, ModelID: modelID, Status: "download_failed", Error: "[Errno 32] Broken pipe",
	}
	fake.Models[0].DownloadStatus = "download_failed"

	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("[Errno 32] Broken pipe") })
	if !tt.HasText("下载失败") {
		t.Error("失败模型应显示下载失败状态")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsLocalModelsStopClearsRunningLabel(t *testing.T) {
	fake := &sidecartest.Fake{Models: []sidecar.ModelInfo{{
		ID: "Qwen3-VL-4B-Instruct-4bit", Kind: "vlm", Downloaded: true, Loaded: true,
		DownloadStatus: "downloaded", RuntimeStatus: "active",
	}}}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := newTestServiceWithManager(t, st, fake.Start(t), &settingsManager{state: sidecar.StateReady})
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("运行中") })

	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("已停止") })
	if tt.HasText("运行中") {
		t.Error("本地服务停止后不应继续显示运行中")
	}
	if !tt.HasText("已下载") {
		t.Error("已下载模型仍应显示已下载")
	}
	uitest.CheckClean(t, tt)
}

func TestLocalModelLinkStaysSingleLineWhenNarrow(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fake := &sidecartest.Fake{}
	a := newTestApp(newTestService(t, st, fake.Start(t)), nil)
	a.SidebarWidth.Set(maxSidebarWidth)
	tt := ui.NewTesterWith(mount(a), 900, 700, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.Settings.LocalModels.Peek()) == 4 })

	link, ok := tt.Find("mlx-community/Qwen3-VL-4B-Instruct-4bit")
	if !ok {
		t.Fatal("未找到 VLM 仓库链接")
	}
	if link.H > 22 {
		t.Errorf("窄宽度下仓库链接换行了：%v", link)
	}
	prefix, ok := tt.Find("仓库：")
	if !ok {
		t.Fatal("未找到仓库前缀")
	}
	if prefix.H > 22 {
		t.Errorf("仓库前缀被拆行：%v", prefix)
	}
	memory, ok := tt.Find("预计内存 常驻 4–6 GB")
	if !ok {
		t.Fatal("未找到内存说明")
	}
	if link.Y+link.H > memory.Y+1 {
		t.Errorf("仓库链接与内存说明重叠：链接 %v，内存 %v", link, memory)
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsImageProviderTabSaves(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := newTestService(t, st, (&sidecartest.Fake{}).Start(t))
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("图像生成"); err != nil {
		t.Fatal(err)
	}
	if a.Settings.Tab.Peek() != 3 {
		t.Fatalf("点击图像生成后标签 = %d，期望 3", a.Settings.Tab.Peek())
	}
	if !tt.HasText("图像生成配置") || !tt.HasText("图像 API Key") {
		t.Fatal("图像生成页应显示配置卡片和 API Key 输入")
	}
	a.Settings.ImageModel.Set("gpt-image-1-test")
	if err := tt.Click("保存图像设置"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return strings.Contains(a.Settings.ImageStatus.Peek(), "已保存") })
	got, err := svc.SettingsService.GetSetting(context.Background(), imagegen.SettingModel)
	if err != nil || got != "gpt-image-1-test" {
		t.Fatalf("图像模型设置应保存：%q / %v", got, err)
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsAssistantTabLoadsAndSavesPersonalFiles(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ps := newTestPersonal(t)
	if err := ps.Write(personal.User, "# 用户档案\n\n- 性别：男\n"); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(newTestService(t, st, (&sidecartest.Fake{}).Start(t)), ps)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("个性化"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		return a.Settings.Identity.Peek() != "" && a.Settings.User.Peek() != ""
	})
	if !strings.Contains(a.Settings.User.Peek(), "- 性别：男") {
		t.Fatalf("用户档案应从 USER.md 加载：%q", a.Settings.User.Peek())
	}
	if a.Settings.PersonalMsg.Peek() != "" || tt.HasText("已读取本地文件") {
		t.Fatalf("初始不应显示读取状态：%q", a.Settings.PersonalMsg.Peek())
	}
	if a.Settings.Tab.Peek() != 2 {
		t.Fatalf("点击个性化后标签 = %d，期望 2", a.Settings.Tab.Peek())
	}
	if !tt.HasText("个性化") || !tt.HasText("助手身份（≤200 字符）") ||
		!tt.HasText("表达风格（≤2000 字符）") || !tt.HasText("用户档案（≤1000 字符）") ||
		!tt.HasText("长期记忆（≤4000 字符）") ||
		!tt.HasText("定义助手的名字、身份与整体气质") ||
		!tt.HasText("调整助手的语气、措辞与回答习惯") ||
		!tt.HasText("记录你希望助手长期了解的信息") ||
		!tt.HasText("跨会话保留的重要信息与结论") ||
		!tt.HasText("保存助手身份") || !tt.HasText("保存表达风格") ||
		!tt.HasText("保存用户档案") || !tt.HasText("保存长期记忆") {
		t.Fatal("个性化页应显示四个语义字段、字符上限、字段说明与独立保存按钮")
	}
	if tt.HasText("Ark 的身份") || tt.HasText("设定 Ark 的回答原则") {
		t.Fatal("个性化页不应出现 Ark 前缀")
	}
	if tt.HasText("IDENTITY.md") || tt.HasText("SOUL.md") ||
		tt.HasText("USER.md") || tt.HasText("MEMORY.md") {
		t.Fatal("个性化页不应显示文件名")
	}
	for _, tc := range []struct {
		label string
		minH  float32
	}{
		{"identity-input", 140}, {"soul-input", 180}, {"user-input", 140}, {"memory-input", 200},
	} {
		r, ok := tt.Find(tc.label)
		if !ok || r.H < tc.minH {
			t.Errorf("%s 输入框应足够高（至少 %v），实际 %+v（找到=%v）", tc.label, tc.minH, r, ok)
		}
	}

	// 文本域加高后一屏放不下四个字段：先把目标滚到窗口内再点击。
	scrollTo := func(label string) {
		t.Helper()
		for i := 0; i < 20; i++ {
			r, ok := tt.Find(label)
			if ok && r.Y+r.H/2 > 160 && r.Y+r.H/2 < 720 {
				return
			}
			tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 400)
			tt.Frame()
		}
		t.Fatalf("滚动后仍看不到 %q", label)
	}

	scrollTo("identity-input")
	if err := tt.Click("identity-input"); err != nil {
		t.Fatal(err)
	}
	tt.Type("- 身份更新")
	if !strings.Contains(a.Settings.Identity.Peek(), "- 身份更新") {
		t.Fatalf("身份输入 = %q", a.Settings.Identity.Peek())
	}
	if err := tt.Click("保存助手身份"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		content, err := ps.Read(personal.Identity)
		return err == nil && strings.Contains(content, "- 身份更新") &&
			strings.Contains(a.Settings.PersonalMsg.Peek(), "助手身份已保存")
	})
	if content, err := ps.Read(personal.Memory); err != nil || strings.Contains(content, "- 身份更新") {
		t.Fatalf("保存身份不应写入长期记忆：%q, %v", content, err)
	}

	scrollTo("user-input")
	if err := tt.Click("user-input"); err != nil {
		t.Fatal(err)
	}
	tt.Type("- 称呼：老李")
	if !strings.Contains(a.Settings.User.Peek(), "- 称呼：老李") {
		t.Fatalf("用户档案输入 = %q", a.Settings.User.Peek())
	}
	if err := tt.Click("保存用户档案"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		content, err := ps.Read(personal.User)
		return err == nil && strings.Contains(content, "- 性别：男") &&
			strings.Contains(content, "- 称呼：老李") &&
			strings.Contains(a.Settings.PersonalMsg.Peek(), "用户档案已保存")
	})

	scrollTo("memory-input")
	if err := tt.Click("memory-input"); err != nil {
		t.Fatal(err)
	}
	tt.Type("- 回答先给结论")
	if a.Settings.Memory.Peek() != "- 回答先给结论" {
		t.Fatalf("长期记忆输入 = %q", a.Settings.Memory.Peek())
	}
	if err := tt.Click("保存长期记忆"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool {
		content, err := ps.Read(personal.Memory)
		return err == nil && content == "- 回答先给结论" &&
			strings.Contains(a.Settings.PersonalMsg.Peek(), "长期记忆已保存")
	})
	uitest.CheckClean(t, tt)
}
