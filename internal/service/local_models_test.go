package service_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
)

type fakeManager struct {
	state      sidecar.State
	err        error
	starts     int
	stops      int
	hfEndpoint string
}

func (m *fakeManager) Start(context.Context) error {
	m.starts++
	if m.err != nil {
		m.state = sidecar.StateError
		return m.err
	}
	m.state = sidecar.StateReady
	return nil
}

func (m *fakeManager) Stop(time.Duration) error {
	m.stops++
	m.state = sidecar.StateStopped
	return nil
}

func (m *fakeManager) State() sidecar.State { return m.state }
func (m *fakeManager) LastError() error     { return m.err }
func (m *fakeManager) Status() (sidecar.State, error) {
	return m.state, m.err
}
func (m *fakeManager) SetHFEndpoint(endpoint string) { m.hfEndpoint = endpoint }

func TestSidecarReadyFollowsManagedState(t *testing.T) {
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := &fakeManager{state: sidecar.StateStopped}
	// 替身的 /health 正常，模拟上次异常退出遗留在端口上的 sidecar。
	svc := mustServiceWithManager(t, st, (&sidecartest.Fake{}).Start(t), manager)
	if svc.SidecarReady() {
		t.Error("守护器未启动时，遗留的健康 sidecar 不应显示为已就绪")
	}
	manager.state = sidecar.StateReady
	if !svc.SidecarReady() {
		t.Error("守护器就绪时 SidecarReady 应为 true")
	}
}

func TestListLocalModelsMergesCatalogAndKeepsCache(t *testing.T) {
	fake := &sidecartest.Fake{Models: []sidecar.ModelInfo{{
		ID:             "Qwen3-VL-4B-Instruct-4bit",
		Kind:           "vlm",
		Default:        true,
		Downloaded:     true,
		Loaded:         true,
		DownloadStatus: "downloaded",
		RuntimeStatus:  "active",
	}}}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := mustServiceWithManager(t, st, fake.Start(t), &fakeManager{state: sidecar.StateReady})

	views, err := svc.ListLocalModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 4 {
		t.Fatalf("模型行数 = %d，期望 4", len(views))
	}
	var vlm, asr, embedding service.LocalModelView
	for _, view := range views {
		switch view.ID {
		case "Qwen3-VL-4B-Instruct-4bit":
			vlm = view
		case "Qwen3-ASR-0.6B-8bit":
			asr = view
		case "Qwen3-Embedding-0.6B-4bit-DWQ":
			embedding = view
		}
	}
	if vlm.Label != "Qwen3-VL-4B-Instruct-4bit" || vlm.GroupLabel != "视觉理解模型" || !vlm.GroupFirst || !vlm.Downloaded || vlm.RuntimeStatus != "active" || !vlm.Loadable {
		t.Errorf("VLM 视图 = %+v", vlm)
	}
	if vlm.Repo != "mlx-community/Qwen3-VL-4B-Instruct-4bit" || vlm.DetailURL != "https://huggingface.co/mlx-community/Qwen3-VL-4B-Instruct-4bit" {
		t.Errorf("VLM 仓库信息 = %q, %q", vlm.Repo, vlm.DetailURL)
	}
	if vlm.DetailPrefix != "仓库：" || vlm.DetailLabel != vlm.Repo {
		t.Errorf("VLM 详情链接文案 = %q, %q", vlm.DetailPrefix, vlm.DetailLabel)
	}
	if asr.RuntimeStatus != "unsupported" || !asr.Downloadable || asr.Loadable {
		t.Errorf("ASR 视图 = %+v", asr)
	}
	if !embedding.Pinned || embedding.Selectable || !embedding.Loadable {
		t.Errorf("Embedding 视图 = %+v", embedding)
	}
	for _, view := range views {
		if view.GroupLabel == "" || view.Memory == "" || view.MemoryMinGB <= 0 || view.MemoryMaxGB < view.MemoryMinGB {
			t.Errorf("模型缺少分组或内存预估：%+v", view)
		}
	}

	// 服务停止时不能查询 Python，但仍要保留已下载的事实。
	fake.ModelStatus = http.StatusServiceUnavailable
	views, err = svc.ListLocalModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.ID == "Qwen3-VL-4B-Instruct-4bit" {
			if !view.Downloaded || view.Loaded || view.RuntimeStatus != "unloaded" {
				t.Errorf("缓存视图 = %+v", view)
			}
		}
	}
}

func TestListLocalModelsClearsRuntimeWhenServiceStops(t *testing.T) {
	fake := &sidecartest.Fake{Models: []sidecar.ModelInfo{{
		ID: "Qwen3-VL-4B-Instruct-4bit", Kind: "vlm", Downloaded: true, Loaded: true,
		DownloadStatus: "downloaded", RuntimeStatus: "active",
	}}}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := &fakeManager{state: sidecar.StateReady}
	svc := mustServiceWithManager(t, st, fake.Start(t), manager)

	views, err := svc.ListLocalModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.ID == "Qwen3-VL-4B-Instruct-4bit" && (!view.Loaded || view.RuntimeStatus != "active") {
			t.Fatalf("就绪时运行时状态 = %+v", view)
		}
	}

	manager.state = sidecar.StateStopped
	views, err = svc.ListLocalModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.ID != "Qwen3-VL-4B-Instruct-4bit" {
			continue
		}
		if view.Loaded || view.RuntimeStatus != "unloaded" {
			t.Errorf("停止后运行时状态 = %+v", view)
		}
		if !view.Downloaded || view.DownloadStatus != "downloaded" {
			t.Errorf("停止后下载事实丢失：%+v", view)
		}
	}
}

func TestListLocalModelsFallsBackToCatalogWhenSidecarStopped(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ARK_ROOT_DIR", root)
	modelsDir := filepath.Join(root, "models")
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(modelsDir, "Qwen3-Embedding-0.6B-4bit-DWQ", "config.json"))
	write(filepath.Join(modelsDir, "Qwen3-Embedding-0.6B-4bit-DWQ", "model.safetensors"))
	for _, name := range []string{"det_10g.onnx", "w600k_r50.onnx", "2d106det.onnx", "1k3d68.onnx", "genderage.onnx"} {
		write(filepath.Join(modelsDir, "buffalo_l", name))
	}

	fake := &sidecartest.Fake{ModelStatus: http.StatusServiceUnavailable}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := mustService(t, st, fake.Start(t))

	views, err := svc.ListLocalModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 4 {
		t.Fatalf("模型行数 = %d，期望 4", len(views))
	}
	wantDownloaded := map[string]bool{
		"Qwen3-Embedding-0.6B-4bit-DWQ": true,
		"insightface":                   true,
	}
	seen := make(map[string]bool, len(views))
	for _, view := range views {
		seen[view.ID] = true
		if view.GroupLabel == "" || view.Memory == "" || (!view.Downloadable && !view.Loadable) {
			t.Errorf("兜底模型缺少 catalog 元数据：%+v", view)
		}
		if view.Kind == "faces" {
			wantURL := "https://huggingface.co/datasets/Gourieff/ReActor/blob/main/models/buffalo_l.zip"
			if view.DetailURL != wantURL || view.DetailPrefix != "详情：" || view.DetailLabel != "Gourieff/ReActor · buffalo_l.zip" {
				t.Errorf("faces 详情链接 = %q, %q, %q", view.DetailURL, view.DetailPrefix, view.DetailLabel)
			}
		}
		if want := wantDownloaded[view.ID]; view.Downloaded != want {
			t.Errorf("模型 %s Downloaded = %v，期望 %v", view.ID, view.Downloaded, want)
		}
		if view.Downloaded && view.DownloadStatus != "downloaded" {
			t.Errorf("已下载模型状态 = %s", view.DownloadStatus)
		}
		if view.Loaded {
			t.Errorf("服务停止时不应显示已加载：%+v", view)
		}
	}
	for _, id := range []string{
		"Qwen3-VL-4B-Instruct-4bit",
		"Qwen3-Embedding-0.6B-4bit-DWQ",
		"insightface",
		"Qwen3-ASR-0.6B-8bit",
	} {
		if !seen[id] {
			t.Errorf("兜底清单缺少 %s", id)
		}
	}
}

func TestDownloadLocalModelTracksJobs(t *testing.T) {
	fake := &sidecartest.Fake{}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := mustService(t, st, fake.Start(t))

	jobID, err := svc.DownloadLocalModel(context.Background(), "Qwen3-ASR-0.6B-8bit")
	if err != nil || jobID != "job-1" {
		t.Fatalf("DownloadLocalModel = %q, %v", jobID, err)
	}
	jobs := svc.LocalDownloadJobs()
	if len(jobs) != 1 || jobs[jobID].Status != "downloading" {
		t.Fatalf("已跟踪任务 = %+v", jobs)
	}

	fake.DownloadJobs[jobID] = sidecar.DownloadJob{JobID: jobID, ModelID: "Qwen3-ASR-0.6B-8bit", Status: "downloaded"}
	job, err := svc.LocalDownloadJob(context.Background(), jobID)
	if err != nil || job.Status != "downloaded" {
		t.Fatalf("LocalDownloadJob = %+v, %v", job, err)
	}
	if _, err := svc.DownloadLocalModel(context.Background(), "nope"); err == nil {
		t.Error("未知模型应报错")
	}
}

func TestSidecarMemoryFacade(t *testing.T) {
	fake := &sidecartest.Fake{MemoryStats: sidecar.MemoryStats{RSSBytes: 1024, PeakBytes: 2048}}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := mustService(t, st, fake.Start(t))

	stats, err := svc.SidecarMemory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats != (sidecar.MemoryStats{RSSBytes: 1024, PeakBytes: 2048}) {
		t.Errorf("SidecarMemory = %+v", stats)
	}
}

func TestLoadLocalModelRejectsASR(t *testing.T) {
	fake := &sidecartest.Fake{}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := mustService(t, st, fake.Start(t))

	if err := svc.LoadLocalModel(context.Background(), "insightface"); err != nil {
		t.Fatal(err)
	}
	if loads := fake.Loads(); len(loads) != 1 || loads[0] != "insightface" {
		t.Errorf("运行请求 = %v", loads)
	}
	if err := svc.LoadLocalModel(context.Background(), "Qwen3-ASR-0.6B-8bit"); err == nil {
		t.Error("ASR 在转写端点接通前不应可运行")
	}
}

func TestLocalServiceStatusIsAtomic(t *testing.T) {
	manager := &fakeManager{state: sidecar.StateError, err: errors.New("exit status 3")}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := mustServiceWithManager(t, st, nil, manager)

	state, lastErr := svc.LocalServiceStatus()
	if state != sidecar.StateError || lastErr == nil || lastErr.Error() != "exit status 3" {
		t.Fatalf("LocalServiceStatus = %s, %v", state, lastErr)
	}
}

func TestLocalServiceLifecycleFacade(t *testing.T) {
	manager := &fakeManager{state: sidecar.StateStopped}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := mustServiceWithManager(t, st, nil, manager)

	if state := svc.LocalServiceState(); state != sidecar.StateStopped {
		t.Fatalf("初始状态 = %s", state)
	}
	if err := svc.StartLocalService(context.Background()); err != nil {
		t.Fatal(err)
	}
	if state := svc.LocalServiceState(); state != sidecar.StateReady {
		t.Fatalf("启动后状态 = %s", state)
	}
	if err := svc.RestartLocalService(context.Background()); err != nil {
		t.Fatal(err)
	}
	if manager.starts != 2 || manager.stops != 1 {
		t.Errorf("重启计数 = starts %d, stops %d", manager.starts, manager.stops)
	}
}

func TestHFEndpointSetting(t *testing.T) {
	ctx := context.Background()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Settings.SetSetting(ctx, service.SettingHFEndpoint, "https://mirror.example/"); err != nil {
		t.Fatal(err)
	}
	manager := &fakeManager{state: sidecar.StateStopped}
	svc := mustServiceWithManager(t, st, nil, manager)

	if manager.hfEndpoint != "https://mirror.example" {
		t.Errorf("初始化时 manager 端点 = %q", manager.hfEndpoint)
	}
	if endpoint, err := svc.HFEndpoint(ctx); err != nil || endpoint != "https://mirror.example" {
		t.Fatalf("HFEndpoint = %q, %v", endpoint, err)
	}
	if err := svc.SetHFEndpoint(ctx, service.HFEndpointMirror); err != nil {
		t.Fatal(err)
	}
	if manager.hfEndpoint != service.HFEndpointMirror {
		t.Errorf("保存后 manager 端点 = %q", manager.hfEndpoint)
	}
	if err := svc.SetHFEndpoint(ctx, "  "); err != nil {
		t.Fatal(err)
	}
	if manager.hfEndpoint != "" {
		t.Errorf("清空后 manager 端点 = %q", manager.hfEndpoint)
	}
	for _, invalid := range []string{"ftp://mirror.example", "https://", "mirror.example"} {
		if err := svc.SetHFEndpoint(ctx, invalid); err == nil {
			t.Errorf("非法端点 %q 应被拒绝", invalid)
		}
	}
}

func TestLocalDownloadJobTracksProgressAndInterruption(t *testing.T) {
	ctx := context.Background()
	modelID := "Qwen3-ASR-0.6B-8bit"
	fake := &sidecartest.Fake{Models: []sidecar.ModelInfo{{
		ID: modelID, Kind: "asr", DownloadStatus: "downloading", RuntimeStatus: "unsupported",
	}}}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := &fakeManager{state: sidecar.StateReady}
	svc := mustServiceWithManager(t, st, fake.Start(t), manager)

	jobID, err := svc.DownloadLocalModel(ctx, modelID)
	if err != nil {
		t.Fatal(err)
	}
	fake.DownloadJobs[jobID] = sidecar.DownloadJob{
		JobID: jobID, ModelID: modelID, Status: "downloading",
		Progress: 42, DownloadedBytes: 420, TotalBytes: 1000,
	}
	svc.RefreshLocalDownloadJobs(ctx)
	job, ok := svc.LocalDownloadJobs()[jobID]
	if !ok || job.Progress != 42 || job.DownloadedBytes != 420 || job.TotalBytes != 1000 {
		t.Fatalf("刷新后的下载任务 = %+v, ok=%v", job, ok)
	}

	manager.state = sidecar.StateStopped
	if got := svc.LocalDownloadJobs()[jobID]; got.Status != service.DownloadInterrupted {
		t.Errorf("服务停止后任务状态 = %q", got.Status)
	}
	views, err := svc.ListLocalModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.ID == modelID && view.DownloadStatus != service.DownloadInterrupted {
			t.Errorf("服务停止后模型状态 = %q", view.DownloadStatus)
		}
	}
}

func TestLocalDownloadJobCanBeCancelled(t *testing.T) {
	ctx := context.Background()
	modelID := "Qwen3-ASR-0.6B-8bit"
	fake := &sidecartest.Fake{Models: []sidecar.ModelInfo{{
		ID: modelID, Kind: "asr", DownloadStatus: "downloading", RuntimeStatus: "unsupported",
	}}}
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := mustServiceWithManager(t, st, fake.Start(t), &fakeManager{state: sidecar.StateReady})

	jobID, err := svc.DownloadLocalModel(ctx, modelID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CancelLocalDownload(ctx, jobID); err != nil {
		t.Fatal(err)
	}
	cancelled := svc.LocalDownloadJobs()[jobID]
	if cancelled.Status != service.DownloadCancelled || cancelled.Error != "下载已取消" {
		t.Errorf("取消后的任务 = %+v", cancelled)
	}
	views, err := svc.ListLocalModels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		if view.ID == modelID && view.DownloadStatus != service.DownloadCancelled {
			t.Errorf("取消后的模型状态 = %q", view.DownloadStatus)
		}
	}
}
