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
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/importer"
	"github.com/hellolyx1618/ark/internal/mcp"
	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/people"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/settings"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/skill"
	"github.com/hellolyx1618/ark/internal/thumbs"
	"github.com/hellolyx1618/ark/internal/uikit"
)

// Deps 是组装外壳所需的共享设施与业务服务，由 main 创建后交给 New。
//
// 模块各自持有自己的 Model；New 用这些依赖构造各模块，并在构造时通过各自的
// Deps 接上跨模块协作，模块之间不互相引用。
type Deps struct {
	LocalModels *service.LocalModelService

	Photos          *service.PhotoService
	Conversations   *service.ConversationService
	Sessions        chat.Sessions
	Runner          chat.Runner
	Imports         *service.ImportService
	Personal        *contextfiles.Store
	Paths           config.Paths
	SettingsService *service.SettingsService
	Skills          *skill.Service
	MCP             *mcp.Manager
	SkillTools      skill.ToolProvider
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

// 接口一致性断言放在装配层：settings 实现 chat 需要的连接状态与切换动作，
// 但两个模块都不互相引用。
var _ chat.ModelSwitcher = (*settings.Model)(nil)

// New 构造所有模块并通过构造参数完成跨模块接线，再创建外壳状态。
func New(deps Deps) *App {
	cache := thumbs.New(deps.Photos)
	ready := false
	if deps.LocalModels != nil {
		state, _ := deps.LocalModels.LocalServiceStatus()
		ready = state == sidecar.StateReady
	}
	sidecarReady := ui.NewSignal(ready)
	a := &App{
		Page:         ui.NewSignal("chat"),
		SidebarWidth: ui.NewSignal(defaultSidebarWidth),
		Sidecar:      sidecarReady,
		local:        deps.LocalModels,
		thumbs:       cache,
		ProcessUsage: ui.NewSignalFunc(processUsage{}, sameProcessUsage),
	}

	a.Settings = settings.NewModel(settings.Deps{
		Settings:   deps.SettingsService,
		Local:      deps.LocalModels,
		Personal:   deps.Personal,
		Sidecar:    sidecarReady,
		Skills:     deps.Skills,
		MCP:        deps.MCP,
		SkillTools: deps.SkillTools,
		MCPPath:    deps.Paths.MCPFile(),
		SkillsDir:  deps.Paths.SkillsDir(),
	})

	a.Media = media.NewModel(deps.Photos, cache)

	// 对话模块：切页与高亮都问外壳；模型/连接状态由设置模块实现，构造时注入。
	a.Chat = chat.NewModel(chat.Deps{
		Photos:        deps.Photos,
		Conversations: deps.Conversations,
		Sessions:      deps.Sessions,
		Runner:        deps.Runner,
		Thumbs:        cache,
		Paths:         deps.Paths,
		Navigate:      func() { a.Page.Set("chat") },
		OnChatPage:    func() bool { return a.Page.Get() == "chat" },
		ModelSwitcher: a.Settings,
	})

	// 人物 → 媒体库：点开人物时带上人物筛选并切到媒体页。
	a.People = people.NewModel(people.Deps{
		Photos:   deps.Photos,
		Personal: deps.Personal,
		Thumbs:   cache,
		OpenMedia: func(name string) {
			a.Media.ShowPerson(name)
			a.Page.Set("media")
			a.Media.Refresh()
		},
	})

	// 导入 → 对话/媒体库：查看 Agent 任务的来源会话，或本次导入成功的照片。
	a.Importer = importer.NewModel(importer.Deps{
		Imports: deps.Imports,
		Photos:  deps.Photos,
		Local:   deps.LocalModels,
		Sidecar: sidecarReady,
		ViewSource: func(threadID string) {
			a.Chat.OpenThread(threadID)
			a.Page.Set("chat")
		},
		ViewPhotos: func(ids []int64) {
			a.Media.ShowPhotoIDs(ids)
			a.Page.Set("media")
			a.Media.Refresh()
		},
	})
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

const (
	titleBarMinHeight   float32 = 34
	titleBarBottomGap   float32 = 6
	titleBarLeftGap     float32 = 8
	titleBarRightGap    float32 = 12
	toastTitleBarGap    float32 = 10
	processStatsTimeout         = 2 * time.Second
)

// titleBarHeight 是标题栏的展示高度：至少留出窗口控制按钮的高度，并给底部留一点余量。
// 标题栏与 Toast 共用它，避免两处各自写死高度后错位。
func titleBarHeight(bar ui.TitleBar) float32 {
	return max(bar.Bottom+titleBarBottomGap, titleBarMinHeight)
}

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

func windowTitleBar(a *App, bar ui.Reader[ui.TitleBar]) {
	ui.Row().DragWindow().Label("窗口标题栏").Style(
		s.Width(s.Fill), s.Background(s.Palette.Background),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
		s.Align(s.Center), s.Justify(s.End),
		s.Dynamic(func() s.Attr {
			b := bar.Get()
			return s.Of(
				s.Height(titleBarHeight(b)),
				s.Padding(0, b.Right+titleBarRightGap, 0, b.Left+titleBarLeftGap),
			)
		}),
	).Children(func() {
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
	if a.local == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	refresh := func() {
		reqCtx, reqCancel := context.WithTimeout(ctx, processStatsTimeout)
		stats, err := a.local.SidecarMemory(reqCtx)
		reqCancel()
		if err != nil {
			stats = sidecar.MemoryStats{}
		}
		if ctx.Err() != nil {
			return
		}
		usage := a.sampleProcessUsage(stats)
		c.Post(func() { a.ProcessUsage.Set(usage) })
	}
	go func() {
		refresh()
		ticker := time.NewTicker(processRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				refresh()
			}
		}
	}()
}

const processRefreshInterval = time.Second
