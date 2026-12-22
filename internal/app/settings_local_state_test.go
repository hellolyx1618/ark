package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/sidecar/sidecartest"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/uitest"
)

// openLocalModelsTester 打开设置里的本地模型页，并等到第一次模型清单读数到达。
func openLocalModelsTester(t *testing.T, fake *sidecartest.Fake) (*App, *ui.Tester) {
	t.Helper()
	st, err := store.InitAt(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := newTestServiceWithManager(t, st, fake.Start(t), &settingsManager{state: sidecar.StateReady})
	a := newTestApp(svc, nil)
	tt := ui.NewTesterWith(mount(a), 1180, 760, ui.TesterOptions{})
	t.Cleanup(tt.Close)
	tt.Frame()
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("本地模型"); err != nil {
		t.Fatal(err)
	}
	uitest.WaitUntil(t, tt, func() bool { return len(a.Settings.LocalModels.Peek()) == 4 })
	tt.Frame()
	return a, tt
}

func TestSettingsLocalRunningModelsShowMemoryAndStop(t *testing.T) {
	const vlmID = "Qwen3-VL-4B-Instruct-4bit"
	release := make(chan struct{})
	fake := &sidecartest.Fake{
		MemoryStats:   sidecar.MemoryStats{RSSBytes: 128 << 20, PeakBytes: 256 << 20},
		UnloadRelease: release,
		Models: []sidecar.ModelInfo{
			{ID: vlmID, Kind: "vlm", Downloaded: true, Loaded: true, DownloadStatus: "downloaded", RuntimeStatus: "active"},
			{ID: "Qwen3-Embedding-0.6B-4bit-DWQ", Kind: "embedding", Downloaded: true, Loaded: true, Pinned: true, DownloadStatus: "downloaded", RuntimeStatus: "loaded"},
			{ID: "Qwen3-ASR-0.6B-8bit", Kind: "asr", Downloaded: true, DownloadStatus: "downloaded", RuntimeStatus: "unsupported"},
		},
	}
	_, tt := openLocalModelsTester(t, fake)

	if !tt.HasText("运行中 2 个") || !tt.HasText("本地服务内存 128 MB") {
		t.Error("列表顶部应概括运行中的模型数量与本地服务实测内存")
	}
	if !tt.HasText("运行中：视觉理解模型、文本检索模型") {
		t.Error("本地服务卡应列出正在运行的模型类型")
	}
	if !tt.HasText("常驻，随服务启停") {
		t.Error("常驻模型应说明它随服务启停")
	}
	if _, ok := tt.Find("停止 Qwen3-Embedding-0.6B-4bit-DWQ"); ok {
		t.Error("常驻的嵌入模型不应提供单独停止按钮")
	}
	if !tt.HasText("不可用") || !tt.HasText("视频转写功能尚未接入，暂时不能运行") {
		t.Error("下载完成但不可运行的模型应显示“不可用”及原因")
	}

	if err := tt.Click("停止 " + vlmID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("停止中") {
		t.Error("点击停止后、接口返回前应显示停止中")
	}
	close(release)
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("运行中 1 个") })
	tt.Frame()
	if got := fake.Unloads(); len(got) != 1 || got[0] != vlmID {
		t.Errorf("卸载请求 = %v", got)
	}
	if !tt.HasText("运行中：文本检索模型") {
		t.Error("停止后运行概览应只保留常驻的文本检索模型")
	}
	if _, ok := tt.Find("停止 " + vlmID); ok {
		t.Error("停止成功后不应继续显示停止按钮")
	}
	if _, ok := tt.Find("运行 " + vlmID); !ok {
		t.Error("停止后的模型应回到已下载状态并显示运行按钮")
	}
	uitest.CheckClean(t, tt)
}

func TestSettingsLocalModelStartingState(t *testing.T) {
	release := make(chan struct{})
	fake := &sidecartest.Fake{
		LoadRelease: release,
		Models: []sidecar.ModelInfo{
			{ID: "insightface", Kind: "faces", Downloaded: true, DownloadStatus: "downloaded", RuntimeStatus: "unloaded"},
		},
	}
	_, tt := openLocalModelsTester(t, fake)
	if err := tt.Click("运行 insightface / buffalo_l"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("启动中") {
		t.Error("点击运行后、接口返回前应显示启动中")
	}
	if _, ok := tt.Find("运行 insightface / buffalo_l"); ok {
		t.Error("启动中不应仍显示运行按钮")
	}
	close(release)
	uitest.WaitUntil(t, tt, func() bool { return tt.HasText("运行中 1 个") })
	tt.Frame()
	if tt.HasText("启动中") {
		t.Error("加载完成后不应还显示启动中")
	}
	if _, ok := tt.Find("停止 insightface / buffalo_l"); !ok {
		t.Error("加载完成后应显示停止按钮")
	}
	uitest.CheckClean(t, tt)
}
