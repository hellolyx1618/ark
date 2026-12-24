// Package app 是应用外壳：窗口标题栏、侧栏、路由，以及各模块之间的接线。
//
// 模块（chat / media / people / importer / settings）各自自包含「模型 + 视图」，
// 互相不持有引用。模块与共享设施由 main 组装后随 Deps 传入；需要跨模块协作的
// 地方全部在这里接：共享信号注入模块、跨模块跳转通过回调交给这里。
package app

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/chat"
	"github.com/hellolyx1618/ark/internal/importer"
	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/people"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/settings"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/thumbs"
	"github.com/hellolyx1618/ark/internal/uikit"
)

// Deps 是外壳组装所需的全部模块与共享设施，由 main 创建后交给 New。
//
// 模块各自持有自己的 Model，共享信号与缩略图缓存也由组装方创建后注入，
// 这样各模块之间的接线只留在 app 包，main 只负责选择依赖。
type Deps struct {
	LocalModels *service.LocalModelService
	Sidecar     *ui.Signal[bool]
	Thumbs      *thumbs.Cache

	Chat     *chat.Model
	Media    *media.Model
	People   *people.Model
	Importer *importer.Model
	Settings *settings.Model
}

// App 是外壳状态：路由、侧栏宽度、共享信号与五个模块的模型。
type App struct {
	Page         *ui.Signal[string]  // chat | media | people | import | settings
	SidebarWidth *ui.Signal[float32] // 侧栏宽度，由中间分隔条拖拽调整

	// Sidecar 是本地服务是否就绪的共享信号：设置页与导入页都会写它，侧栏读它。
	Sidecar *ui.Signal[bool]

	Chat     *chat.Model
	Media    *media.Model
	People   *people.Model
	Importer *importer.Model
	Settings *settings.Model

	local  *service.LocalModelService
	thumbs *thumbs.Cache

	ProcessUsage *ui.Signal[processUsage]

	// 进程资源采样状态只在后台刷新 goroutine 里读写。
	procMu         sync.Mutex
	lastProcSample cpuSample
}

// New 接收 main 已组装好的模块与共享设施，创建外壳状态并接上跨模块协作。
func New(deps Deps) *App {
	sidecarReady := deps.Sidecar
	if sidecarReady == nil {
		sidecarReady = ui.NewSignal(false)
	}
	a := &App{
		Page:         ui.NewSignal("chat"),
		SidebarWidth: ui.NewSignal(defaultSidebarWidth),
		Sidecar:      sidecarReady,
		Chat:         deps.Chat,
		Media:        deps.Media,
		People:       deps.People,
		Importer:     deps.Importer,
		Settings:     deps.Settings,
		local:        deps.LocalModels,
		thumbs:       deps.Thumbs,
		ProcessUsage: ui.NewSignalFunc(processUsage{}, sameProcessUsage),
	}

	// 对话模块：切页与高亮都问外壳；用量明细卡片的模型/提供方取设置页的信号。
	a.Chat.Navigate = func() { a.Page.Set("chat") }
	a.Chat.OnChatPage = func() bool { return a.Page.Get() == "chat" }
	// 用量卡片展示当前生效的连接；设置页里的编辑草稿不改变它。
	a.Chat.ModelLabel = a.Settings.ActiveModel
	a.Chat.ProviderLabel = a.Settings.ActiveProvider
	// 对话输入框里的模型切换直接复用设置模块的连接列表与「设为当前」。
	a.Chat.Connections = a.Settings.Connections
	a.Chat.ActiveConnection = a.Settings.ActiveConnection
	a.Chat.ModelSwitching = a.Settings.ConvSaving
	a.Chat.SwitchModel = a.Settings.SetActiveConnection

	// 人物 → 媒体库：点开人物时带上人物筛选并切到媒体页。
	a.People.OpenMedia = func(name string) {
		a.Media.ShowPerson(name)
		a.Page.Set("media")
		a.Media.Refresh()
	}

	// 导入 → 对话：查看 Agent 任务的来源会话。
	a.Importer.ViewSource = func(threadID string) {
		a.Chat.OpenThread(threadID)
		a.Page.Set("chat")
	}

	// 导入 → 媒体库：查看这次导入成功的照片。用 PhotoIDs 筛选，不依赖空的 place_name。
	a.Importer.ViewPhotos = func(ids []int64) {
		a.Media.ShowPhotoIDs(ids)
		a.Page.Set("media")
		a.Media.Refresh()
	}
	return a
}

// View 是主窗口的视图：给已组装好的外壳挂主题、画根布局并启动后台刷新。
func View(a *App) {
	c := ui.Current()
	c.SetThemes(uikit.Theme(false), uikit.Theme(true))
	root(a)
	// 离线行政区划数据不随仓库分发：首次打开窗口时若本机还没有数据，后台下载一次。
	ui.Effect(func() { a.Media.EnsureRegionData(ui.Current()) })
	a.Importer.CheckSidecar()
}

// ---------- 窗口标题栏与进程资源 ----------

// processUsage 是 Ark 主进程与 sidecar 合计的资源占用快照。
type processUsage struct {
	RSSBytes   int64
	CPUPercent float64
}

func sameProcessUsage(a, b processUsage) bool {
	return a.RSSBytes == b.RSSBytes && a.CPUPercent == b.CPUPercent
}

type cpuSample struct {
	mainSeconds    float64
	sidecarSeconds float64
	at             time.Time
}

func windowTitleBar(a *App) {
	bar := ui.Current().TitleBar()
	ui.Row().DragWindow().Label("窗口标题栏").Style(s.Width(s.Fill), s.Background(uikit.PageBG),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border), s.Align(s.End), s.Gap(12),
		s.Dynamic(func() s.Attr {
			b := bar.Get()
			return s.Of(s.Height(max(b.Bottom+6, 34)), s.Padding(0, b.Right+12, 8, b.Left+8))
		})).Children(func() {
		ui.Spacer().Style(s.Grow(1))
		ui.Text(func() string {
			usage := a.ProcessUsage.Get()
			if usage.RSSBytes <= 0 {
				return "内存 — · CPU —"
			}
			return processMemoryText(usage) + " · " + processCPUText(usage)
		}).Label("进程资源指标").Style(s.NoShrink(true), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
}

func rusageCPUSeconds(r syscall.Rusage) float64 {
	toSeconds := func(sec int64, usec int32) float64 {
		return float64(sec) + float64(usec)/1e6
	}
	return toSeconds(r.Utime.Sec, r.Utime.Usec) + toSeconds(r.Stime.Sec, r.Stime.Usec)
}

func processRSSBytes(pid int) int64 {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return 0
	}
	kb, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
	if err != nil || kb <= 0 {
		return 0
	}
	return kb * 1024
}

func roundCPUPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	return float64(int(v*10+0.5)) / 10
}

func processMemoryText(usage processUsage) string {
	if usage.RSSBytes <= 0 {
		return "内存 —"
	}
	return "内存 " + uikit.FormatMemoryBytes(usage.RSSBytes)
}

func processCPUText(usage processUsage) string {
	if usage.RSSBytes <= 0 {
		return "CPU —"
	}
	return "CPU " + strconv.FormatFloat(usage.CPUPercent, 'f', 1, 64) + "%"
}

// sampleProcessUsage 把主进程与 sidecar 的 CPU 时间差换算成合计使用率，
// 并合计两者当前 RSS。sidecar 重启导致累计时间回退时按 0 处理。
func (a *App) sampleProcessUsage(stats sidecar.MemoryStats) processUsage {
	mainCPU := 0.0
	var rusage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &rusage); err == nil {
		mainCPU = rusageCPUSeconds(rusage)
	}
	now := time.Now()

	a.procMu.Lock()
	defer a.procMu.Unlock()
	cpu := 0.0
	if elapsed := now.Sub(a.lastProcSample.at).Seconds(); elapsed > 0 && !a.lastProcSample.at.IsZero() {
		mainDelta := mainCPU - a.lastProcSample.mainSeconds
		sideDelta := stats.CPUSeconds - a.lastProcSample.sidecarSeconds
		if mainDelta < 0 {
			mainDelta = 0
		}
		if sideDelta < 0 {
			sideDelta = 0
		}
		cpu = (mainDelta + sideDelta) / elapsed * 100
	}
	a.lastProcSample = cpuSample{mainSeconds: mainCPU, sidecarSeconds: stats.CPUSeconds, at: now}
	return processUsage{
		RSSBytes:   processRSSBytes(os.Getpid()) + stats.RSSBytes,
		CPUPercent: roundCPUPercent(cpu),
	}
}

func startProcessRefresh(a *App) {
	c := ui.Current()
	stop := make(chan struct{})
	ui.OnCleanup(func() { close(stop) })
	refresh := func() {
		if a.local == nil {
			return
		}
		stats, err := a.local.SidecarMemory(context.Background())
		if err != nil {
			stats = sidecar.MemoryStats{}
		}
		usage := a.sampleProcessUsage(stats)
		c.Post(func() { a.ProcessUsage.Set(usage) })
	}
	refresh()
	go func() {
		ticker := time.NewTicker(processRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				refresh()
			}
		}
	}()
}

const processRefreshInterval = time.Second
