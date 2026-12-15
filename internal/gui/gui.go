// Package gui 是 Ark 的原生界面：用 MyGo 的原生 UI 以纯 Go 绘制，没有网页和前端工具链。
//
// 导入页已经接入 internal/app 的真实服务：选择的照片由本地模型服务加工成记忆并写入记忆库。
// 对话页在接入服务时调用 Agent Runner.Stream，逐项送回主线程更新回复；无服务时保留示例数据。
package gui

import (
	"context"
	"errors"
	"image"
	"image/color"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"ark/internal/agent"
	"ark/internal/app"
	"ark/internal/idutil"
	"ark/internal/llm"
	"ark/internal/personal"
	"ark/internal/sidecar"
)

// ---------- 主题 ----------
// 颜色取自 docs/ui-design.md §5.2。

// Theme 返回 Ark 的主题；dark 为 true 时是深色外观。
func Theme(dark bool) *ui.Theme {
	t := ui.LightTheme()
	if dark {
		t = ui.DarkTheme()
	}
	set := func(dst *s.Color, hex string) { *dst = s.Hex(hex) }
	if dark {
		set(&t.Background, "#0f1115")
		set(&t.Surface, "#1a1d23")
		set(&t.SurfaceHover, "#22262e")
		set(&t.SurfacePressed, "#2b3038")
		set(&t.Border, "#2b3038")
		set(&t.Text, "#e8eaed")
		set(&t.TextMuted, "#9aa0a6")
		set(&t.Accent, "#f59e0b")
		set(&t.AccentHover, "#fbbf24")
		set(&t.AccentPressed, "#d97706")
		set(&t.AccentText, "#1a1d23")
		set(&t.Success, "#4ade80")
	} else {
		set(&t.Background, "#eceef2") // 窗口底色即侧栏底色
		set(&t.Surface, "#ffffff")
		set(&t.SurfaceHover, "#f3f4f6")
		set(&t.SurfacePressed, "#e5e7eb")
		set(&t.Border, "#dfe2e7")
		set(&t.Text, "#16181d")
		set(&t.TextMuted, "#6b7280")
		set(&t.Accent, "#b45309")
		set(&t.AccentHover, "#c2610f")
		set(&t.AccentPressed, "#9a4707")
		set(&t.AccentText, "#ffffff")
		set(&t.Success, "#16a34a")
	}
	t.Radius = 10
	t.FontSize = 14
	return t
}

// 主题调色板之外、随明暗变化的颜色。
var (
	pageBG   = s.LightDark(s.Hex("#f6f7f9"), s.Hex("#0f1115"))
	navOn    = s.LightDark(s.Hex("#e4e7ec"), s.Hex("#22262e"))
	navHover = s.LightDark(s.Hex("#dfe3e9"), s.Hex("#292e37"))
	userText = s.LightDark(s.Hex("#ffffff"), s.Hex("#1a1d23"))
)

// ---------- 状态 ----------

// Msg 是对话中的一条消息。AI 的回复由 Text 逐步追加而成。
// AI 消息的过程、依据和生成物分别放在独立信号里，共用 app 层的归一化事件。
type Msg struct {
	ID            string
	ConvID        string // 历史消息所属会话，用于生成物缩略图缓存
	User          bool
	Text          *ui.Signal[string]
	Found         *ui.Signal[bool] // 检索完成，可以显示检索过程
	Done          *ui.Signal[bool] // 回复不再变化：完整生成，或被用户停止
	Complete      *ui.Signal[bool] // 完整生成，可以显示依据
	Steps         *ui.Signal[[]app.AgentStep]
	EvidenceSig   *ui.Signal[int]                 // 整轮依据条数；保留给兼容读取
	EvidenceItems *ui.Signal[[]app.AgentEvidence] // 整轮依据汇总；不再单独渲染
	StepEvidence  *ui.Signal[[]stepEvidenceGroup] // 按步骤 ID 归属的依据，放回对应检索步骤
	Artifacts     *ui.Signal[[]app.AgentArtifact] // 生成物元数据；Done 后整区显示
	Segments      *ui.Signal[[]MsgSegment]        // 正文分段：文本段与工具卡片段的顺序
	Body          *MsgBody                        // 各段的内容，按段下标取
	Real          bool                            // true 表示真实检索的结果，不是模拟回答
	StartedAt     time.Time                       // 本轮回复开始时间，用于计算用时
	Elapsed       *ui.Signal[time.Duration]       // 回复完成的实际用时
	Usage         *ui.Signal[app.TokenUsage]      // 本轮 token 用量与模型
	FinishedAt    *ui.Signal[time.Time]           // 本轮完成时间，用于回复信息栏
	CreatedAt     time.Time                       // 用户提问时间；回复消息不用
}

// MsgSegmentKind 区分正文分段是正文还是工具卡片。
type MsgSegmentKind int

const (
	// SegmentText 是正文文本段。
	SegmentText MsgSegmentKind = iota
	// SegmentSteps 是工具卡片段，渲染成「执行过程」折叠面板。
	SegmentSteps
)

// MsgSegment 是正文里的一段。它只带稳定的下标与类型：每段的内容放在 MsgBody 里
// 按下标取，这样 ui.For 的行不会因为正文增长而重建，markdown 的流式渲染才能保持连续。
type MsgSegment struct {
	Index int
	Kind  MsgSegmentKind
}

// MsgBody 是一条消息正文各段的内容。分段顺序在 Msg.Segments 里，这里按下标存内容。
type MsgBody struct {
	texts   []*ui.Signal[string]
	stepIDs [][]string
}

// newMsgBody 建一条空的正文分段容器。
func newMsgBody() *MsgBody { return &MsgBody{} }

// reset 清空所有分段内容，历史重建前先调用。
func (b *MsgBody) reset() {
	b.texts = nil
	b.stepIDs = nil
}

// addText 追加一段正文，返回它的段下标。
func (b *MsgBody) addText(text string) int {
	b.texts = append(b.texts, ui.NewSignal(text))
	b.stepIDs = append(b.stepIDs, nil)
	return len(b.texts) - 1
}

// appendText 往已有的正文段追加内容。
func (b *MsgBody) appendText(index int, text string) {
	if index < 0 || index >= len(b.texts) || b.texts[index] == nil {
		return
	}
	b.texts[index].Update(func(s string) string { return s + text })
}

// addSteps 追加一段工具卡片，返回它的段下标。
func (b *MsgBody) addSteps(stepIDs ...string) int {
	b.texts = append(b.texts, nil)
	b.stepIDs = append(b.stepIDs, append([]string(nil), stepIDs...))
	return len(b.stepIDs) - 1
}

// addStepID 往已有的工具片段追加一个步骤；同一个步骤只挂一次。
func (b *MsgBody) addStepID(index int, stepID string) {
	if index < 0 || index >= len(b.stepIDs) || stepID == "" {
		return
	}
	for _, id := range b.stepIDs[index] {
		if id == stepID {
			return
		}
	}
	b.stepIDs[index] = append(b.stepIDs[index], stepID)
}

// text 取一段正文的内容。
func (b *MsgBody) text(index int) string {
	if index < 0 || index >= len(b.texts) || b.texts[index] == nil {
		return ""
	}
	return b.texts[index].Peek()
}

// steps 取一段工具卡片的步骤：按段里的步骤 ID 从消息的步骤列表取，拿到的是最新状态。
func (b *MsgBody) steps(all []app.AgentStep, index int) []app.AgentStep {
	if index < 0 || index >= len(b.stepIDs) || len(b.stepIDs[index]) == 0 {
		return nil
	}
	out := make([]app.AgentStep, 0, len(b.stepIDs[index]))
	for _, step := range all {
		for _, id := range b.stepIDs[index] {
			if step.ID == id {
				out = append(out, step)
				break
			}
		}
	}
	return out
}

// stepEvidenceGroup 把一个步骤ID和它产生的证据绑在一起，供 ui.For 使用稳定 key。
type stepEvidenceGroup struct {
	StepID string
	Items  []app.AgentEvidence
}

func sameEvidence(a, b []app.AgentEvidence) bool { return slices.Equal(a, b) }

func sameSteps(a, b []app.AgentStep) bool { return slices.Equal(a, b) }

// sameSegments 比较正文分段；分段只在下标与类型上有差别，顺序变了就是变了。
func sameSegments(a, b []MsgSegment) bool { return slices.Equal(a, b) }

func sameStepEvidence(a, b []stepEvidenceGroup) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].StepID != b[i].StepID || !sameEvidence(a[i].Items, b[i].Items) {
			return false
		}
	}
	return true
}

func sameArtifacts(a, b []app.AgentArtifact) bool { return slices.Equal(a, b) }

func sameLocalModels(a, b []app.LocalModelView) bool { return slices.Equal(a, b) }

func sameLocalDownloadJobs(a, b map[string]app.LocalDownloadJob) bool { return maps.Equal(a, b) }

// stepEvidenceItems 返回某个步骤的证据；只读 Peek，调用方应在绑定或 handler 中使用。
func stepEvidenceItems(m Msg, stepID string) []app.AgentEvidence {
	if m.StepEvidence == nil {
		return nil
	}
	for _, group := range m.StepEvidence.Get() {
		if group.StepID == stepID {
			return group.Items
		}
	}
	return nil
}

// lastStepID 返回最近一步的 ID；独立证据载荷没有步骤 ID 时归到最近一步。
func lastStepID(m Msg) string {
	if m.Steps == nil {
		return ""
	}
	steps := m.Steps.Peek()
	if len(steps) == 0 {
		return ""
	}
	return steps[len(steps)-1].ID
}

// setStepEvidence 把新证据合并到对应步骤，保留首次出现顺序并按 ID/Path 去重。
func setStepEvidence(m Msg, stepID string, items []app.AgentEvidence) {
	if m.StepEvidence == nil || stepID == "" || len(items) == 0 {
		return
	}
	groups := slices.Clone(m.StepEvidence.Peek())
	idx := -1
	for i := range groups {
		if groups[i].StepID == stepID {
			idx = i
			break
		}
	}
	if idx < 0 {
		groups = append(groups, stepEvidenceGroup{StepID: stepID})
		idx = len(groups) - 1
	}
	merged := append([]app.AgentEvidence(nil), groups[idx].Items...)
	seen := make(map[app.AgentEvidence]bool, len(merged)+len(items))
	for _, e := range merged {
		seen[e] = true
	}
	for _, e := range items {
		if seen[e] {
			continue
		}
		seen[e] = true
		merged = append(merged, e)
	}
	groups[idx].Items = merged
	m.StepEvidence.Set(groups)
}

// Conv 是一次会话。ID 是 ADK session.Service 生成的 UUID 字符串，草稿会话为空串。
type Conv struct {
	ID    string
	Title string
	Group string // "最近" 或 "旧一些"
	Msgs  *ui.Signal[[]Msg]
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

// Shell 是应用外壳的状态。
type Shell struct {
	Page           *ui.Signal[string]  // chat | memories | people | import | settings
	SidebarWidth   *ui.Signal[float32] // 侧栏宽度，由中间分隔条拖拽调整
	Conv           *ui.Signal[string]  // 当前会话 UUID；空串表示尚未落库的新对话
	Convs          *ui.Signal[[]Conv]
	ShowAllConvs   *ui.Signal[bool]
	VisibleConvs   *ui.Memo[[]Conv]
	RenamingConvID *ui.Signal[string]
	RenameDraft    *ui.Signal[string]
	Draft          *ui.Signal[string]
	Streaming      *ui.Signal[bool]
	md             markdown.Options

	Svc           *app.Service    // 真实服务；为 nil 表示界面没有接入服务，只能浏览示例数据
	Runner        *agent.Runner   // 对话运行器；为 nil 时对话页走示例模拟
	Personal      *personal.Store // 个人记忆文件；为 nil 时个性化页显示未接入
	initialConvID string          // New 时的活动会话，供 root 触发一次历史恢复

	// 设置页状态。密钥只写本机 SQLite，默认供应商为 DeepSeek。
	LLMProvider       *ui.Signal[string]
	LLMAPIKey         *ui.Signal[string]
	LLMBaseURL        *ui.Signal[string]
	LLMModel          *ui.Signal[string]
	SettingsStatus    *ui.Signal[string]
	SettingsTab       *ui.Signal[int] // 0 对话模型，1 本地模型，2 个性化
	PersonalIdentity  *ui.Signal[string]
	PersonalSoul      *ui.Signal[string]
	PersonalMemory    *ui.Signal[string]
	PersonalStatus    *ui.Signal[string]
	LocalModels       *ui.Signal[[]app.LocalModelView]
	LocalServiceState *ui.Signal[sidecar.State]
	LocalServiceError *ui.Signal[string]
	LocalMemoryStats  *ui.Signal[sidecar.MemoryStats]
	ProcessUsage      *ui.Signal[processUsage]
	LocalDownloadJobs *ui.Signal[map[string]app.LocalDownloadJob]
	HFEndpointMode    *ui.Signal[string]
	HFEndpointCustom  *ui.Signal[string]
	HFEndpointStatus  *ui.Signal[string]

	// 记忆页状态。MemoryItems 由后台读取记忆库后填入；筛选条件写信号，视图按信号重画。
	MemoryItems     *ui.Signal[[]memoryItem]
	MemoryView      *ui.Signal[string] // timeline | map
	MemoryYear      *ui.Signal[string]
	MemoryPlace     *ui.Signal[string]
	MemoryPerson    *ui.Signal[string]
	MemoryQuery     *ui.Signal[string]
	ThumbVersion    *ui.Signal[int] // 照片缩略图加载完成后递增，触发时间轴重画
	ArtifactVersion *ui.Signal[int] // 生成物缩略图加载完成后递增

	// 人物页状态。人物列表来自后台读取；编辑/合并等临时状态写信号，由视图分支显示。
	People           *ui.Signal[[]personItem]
	PeopleQuery      *ui.Signal[string]
	PeopleEditing    *ui.Signal[int64] // 正在改名的人物 ID，0 表示没有
	PeopleDraft      *ui.Signal[string]
	PeopleMerging    *ui.Signal[bool]
	PeopleSelected   *ui.Signal[[]int64]
	PeopleClustering *ui.Signal[bool]
	PeopleError      *ui.Signal[string]
	PeopleNotice     *ui.Signal[string]

	// 导入页与侧栏状态。GUI 只持有任务快照，真实状态在 Service/Store。
	Sidecar            *ui.Signal[bool]
	Memories           *ui.Signal[int64]
	ImportTasks        *ui.Signal[[]app.ImportTask]
	VisibleImportTasks *ui.Memo[[]app.ImportTask]
	ImportItems        *ui.Signal[[]app.ImportTaskItem]
	VisibleImportItems *ui.Memo[[]app.ImportTaskItem]
	ActiveTaskID       *ui.Signal[string]
	ImportTab          *ui.Signal[string] // active | done
	ImportShowAll      *ui.Signal[bool]
	SelectedPaths      *ui.Signal[[]string]
	ImportError        *ui.Signal[string]
	PickPhotos         func() ([]string, error) // 弹出照片文件多选框；测试里替换成直接返回路径的函数
	PickFolders        func() ([]string, error) // 弹出文件夹多选框；测试里替换成直接返回路径的函数

	// 进程资源采样状态只在后台刷新 goroutine 里读写。
	procMu         sync.Mutex
	lastProcSample cpuSample

	// 以下字段只在主线程读写，不需要信号。
	importSubscribed bool                  // 已经订阅 Service 的任务事件
	checking         bool                  // 正在后台探测本地服务
	picking          bool                  // 文件选择框已经打开，还没有返回
	searchCancel     context.CancelFunc    // 正在进行的问句检索，取消它时不再更新那条回复
	photoThumbs      map[string]*ui.Bitmap // 按源文件路径缓存的照片缩略图
	thumbLoading     map[string]bool       // 正在加载的路径，避免重复启动
	artifactThumbs   map[string]*ui.Bitmap // 按会话与生成物版本缓存的缩略图
	artifactLoading  map[string]bool       // 正在加载的生成物，避免重复启动
	thumbSem         chan struct{}         // 限制同时解码的图片数
}

const (
	defaultSidebarWidth float32 = 220
	minSidebarWidth     float32 = 180
	maxSidebarWidth     float32 = 360
	minContentWidth     float32 = 420
)

var nav = []struct{ ID, Label string }{
	{"chat", "对话"}, {"memories", "记忆"}, {"people", "人物"}, {"import", "导入"}, {"settings", "设置"},
}

var navIcons = map[string]*ui.SVG{
	"chat":     ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M2.5 3.5h11v7h-6L4 13v-2.5H2.5z" fill="none" stroke="#000" stroke-width="1.3" stroke-linejoin="round"/></svg>`)),
	"memories": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M2.5 2.5h5v5h-5zM8.5 2.5h5v5h-5zM2.5 8.5h5v5h-5zM8.5 8.5h5v5h-5z" fill="none" stroke="#000" stroke-width="1.3" stroke-linejoin="round"/></svg>`)),
	"people":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M8 2.2a2.3 2.3 0 1 1 0 4.6 2.3 2.3 0 0 1 0-4.6ZM3 13.5c0-2.4 2.2-3.8 5-3.8s5 1.4 5 3.8" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"/></svg>`)),
	"import":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M8 2v8M4.8 6.8 8 10l3.2-3.2M3 12.5h10" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"/></svg>`)),
	"settings": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M3 4h10M3 8h10M3 12h10M6 2.5v3M10 6.5v3M5.5 10.5v3" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round"/></svg>`)),
}

var (
	eyeIcon    = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><path d="M1.5 8s2.4-4.2 6.5-4.2S14.5 8 14.5 8s-2.4 4.2-6.5 4.2S1.5 8 1.5 8Z"/><circle cx="8" cy="8" r="2.1"/></svg>`))
	eyeOffIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><path d="M1.5 8s2.4-4.2 6.5-4.2c1.6 0 2.9.6 3.9 1.4M14.5 8s-2.4 4.2-6.5 4.2c-1.6 0-2.9-.6-3.9-1.4"/><path d="m2.5 13.5 11-11"/></svg>`))
)

var (
	chevronDownIcon  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="m4 6 4 4 4-4" fill="none" stroke="#000" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
	chevronRightIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="m6 4 4 4-4 4" fill="none" stroke="#000" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
)

var stepIcons = map[string]*ui.SVG{
	"search": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="7" cy="7" r="4.2" fill="none" stroke="#000" stroke-width="1.3"/><path d="m10.2 10.2 3.3 3.3" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round"/></svg>`)),
	"write":  ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M11.4 2.6 13.4 4.6 6 12l-3 .8.8-3z" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"/><path d="M10.2 3.8 12.2 5.8" fill="none" stroke="#000" stroke-width="1.3"/></svg>`)),
	"file":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M4 2.5h5l3 3v8H4z" fill="none" stroke="#000" stroke-width="1.3" stroke-linejoin="round"/><path d="M9 2.5v3h3M6 9h4M6 11.5h4" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round"/></svg>`)),
	"task":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="M5.5 2.5h5v1.3h-5zM4 3.8h8v10H4zM6 7h4M6 9.5h4M6 12h2.5" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"/></svg>`)),
	"check":  ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="m3.5 8.5 3 3 6-7" fill="none" stroke="#000" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`)),
	"error":  ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path d="m4 4 8 8M12 4l-8 8" fill="none" stroke="#000" stroke-width="1.5" stroke-linecap="round"/></svg>`)),
	"stop":   ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="4" y="4" width="8" height="8" rx="1.5" fill="none" stroke="#000" stroke-width="1.5"/></svg>`)),
}

var replyIcons = map[string]*ui.SVG{
	"copy": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="5.5" y="5.5" width="8" height="8" rx="1.5" fill="none" stroke="#000" stroke-width="1.3"/><path d="M10.5 3.5h-7a1 1 0 0 0-1 1v7" fill="none" stroke="#000" stroke-width="1.3" stroke-linecap="round"/></svg>`)),
}

var evidenceIcons = map[string]*ui.SVG{
	"photo": ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect x="2.2" y="3" width="11.6" height="10" rx="2" fill="none" stroke="#000" stroke-width="1.2"/><circle cx="6" cy="6.4" r="1.1" fill="none" stroke="#000" stroke-width="1.1"/><path d="m3.2 11.4 3-3 2.2 2.2 2-1.8 2.4 2.6" fill="none" stroke="#000" stroke-width="1.2" stroke-linecap="round" stroke-linejoin="round"/></svg>`)),
}

// New 创建外壳的状态，并装入示例会话。svc 是应用服务，可以为 nil。
//
// 信号应当在创建时就带着初值，不要在视图构建的过程中再写入：MyGo 会在运行时报告这种写法。
func New(svc *app.Service) *Shell { return newShell(svc, nil) }

// NewWithPersonal 创建外壳并注入个人记忆文件存储。
func NewWithPersonal(svc *app.Service, ps *personal.Store) *Shell { return newShell(svc, ps) }

func newShell(svc *app.Service, ps *personal.Store) *Shell {
	// 记忆条数与任务列表在创建信号时就带上初值；之后再按 Service 事件更新。
	ctx := context.Background()
	var memories int64
	var tasks []app.ImportTask
	hfEndpoint := ""
	defaults := llm.NewRegistry().Default()
	provider, apiKey, baseURL, model := string(defaults.ID), "", defaults.DefaultBaseURL, defaults.DefaultModel
	if svc != nil {
		memories = svc.MemoryCount()
		tasks, _ = svc.ListImportTasks(ctx, 0)
		hfEndpoint, _ = svc.HFEndpoint(ctx)
		for key, dst := range map[string]*string{
			llm.SettingProvider: &provider,
			llm.SettingAPIKey:   &apiKey,
			llm.SettingBaseURL:  &baseURL,
			llm.SettingModel:    &model,
		} {
			if v, err := svc.GetSetting(ctx, key); err == nil && v != "" {
				*dst = v
			}
		}
	}
	convConvs := sampleConversations()
	convState := conversationState{convs: convConvs, active: convConvs[0].ID}
	if svc != nil {
		convState = loadConversationState(svc)
	}
	activeTaskID := ""
	if len(tasks) > 0 {
		activeTaskID = tasks[0].ID
	}
	localModels := []app.LocalModelView(nil)
	localState := sidecar.StateStopped
	var localServiceErr error
	localJobs := map[string]app.LocalDownloadJob{}
	if svc != nil {
		localModels, _ = svc.ListLocalModels(ctx)
		localState, localServiceErr = svc.LocalServiceStatus()
		localJobs = svc.LocalDownloadJobs()
	}
	localErrText := ""
	if localServiceErr != nil {
		localErrText = localServiceErr.Error()
	}
	sh := &Shell{
		Page:              ui.NewSignal("chat"),
		SidebarWidth:      ui.NewSignal(defaultSidebarWidth),
		Conv:              ui.NewSignal(convState.active),
		Convs:             ui.NewSignalFunc(convState.convs, nil),
		ShowAllConvs:      ui.NewSignal(false),
		RenamingConvID:    ui.NewSignal(""),
		RenameDraft:       ui.NewSignal(""),
		Draft:             ui.NewSignal(""),
		Streaming:         ui.NewSignal(false),
		md:                markdown.Options{Theme: markdown.DefaultTheme(Theme(false))},
		Svc:               svc,
		Personal:          ps,
		initialConvID:     convState.active,
		LLMProvider:       ui.NewSignal(provider),
		LLMAPIKey:         ui.NewSignal(apiKey),
		LLMBaseURL:        ui.NewSignal(baseURL),
		LLMModel:          ui.NewSignal(model),
		SettingsStatus:    ui.NewSignal(""),
		SettingsTab:       ui.NewSignal(0),
		PersonalIdentity:  ui.NewSignal(""),
		PersonalSoul:      ui.NewSignal(""),
		PersonalMemory:    ui.NewSignal(""),
		PersonalStatus:    ui.NewSignal(""),
		LocalModels:       ui.NewSignalFunc(localModels, sameLocalModels),
		LocalServiceState: ui.NewSignal(localState),
		LocalServiceError: ui.NewSignal(localErrText),
		LocalMemoryStats:  ui.NewSignal(sidecar.MemoryStats{}),
		ProcessUsage:      ui.NewSignalFunc(processUsage{}, sameProcessUsage),
		LocalDownloadJobs: ui.NewSignalFunc(localJobs, sameLocalDownloadJobs),
		HFEndpointMode:    ui.NewSignal(hfEndpointMode(hfEndpoint)),
		HFEndpointCustom:  ui.NewSignal(hfEndpointCustomValue(hfEndpoint)),
		HFEndpointStatus:  ui.NewSignal(""),
		MemoryItems:       ui.NewSignalFunc([]memoryItem(nil), sameMemoryItems),
		MemoryView:        ui.NewSignal("timeline"),
		MemoryYear:        ui.NewSignal("全部"),
		MemoryPlace:       ui.NewSignal("全部"),
		MemoryPerson:      ui.NewSignal("全部"),
		MemoryQuery:       ui.NewSignal(""),
		ThumbVersion:      ui.NewSignal(0),
		ArtifactVersion:   ui.NewSignal(0),
		People:            ui.NewSignalFunc([]personItem(nil), samePeople),
		PeopleQuery:       ui.NewSignal(""),
		PeopleEditing:     ui.NewSignal(int64(0)),
		PeopleDraft:       ui.NewSignal(""),
		PeopleMerging:     ui.NewSignal(false),
		PeopleSelected:    ui.NewSignalFunc([]int64(nil), sameIDs),
		PeopleClustering:  ui.NewSignal(false),
		PeopleError:       ui.NewSignal(""),
		PeopleNotice:      ui.NewSignal(""),
		Sidecar:           ui.NewSignal(localState == sidecar.StateReady),
		Memories:          ui.NewSignal(memories),
		ImportTasks:       ui.NewSignalFunc(tasks, sameImportTasks),
		ImportItems:       ui.NewSignalFunc([]app.ImportTaskItem(nil), sameImportItems),
		ActiveTaskID:      ui.NewSignal(activeTaskID),
		ImportTab:         ui.NewSignal("active"),
		ImportShowAll:     ui.NewSignal(false),
		SelectedPaths:     ui.NewSignalFunc([]string(nil), nil),
		ImportError:       ui.NewSignal(""),
		PickPhotos:        pickPhotos,
		PickFolders:       pickFolders,
	}
	sh.VisibleImportTasks = ui.NewMemoFunc(func() []app.ImportTask {
		tab := sh.ImportTab.Get()
		out := make([]app.ImportTask, 0)
		for _, task := range sh.ImportTasks.Get() {
			if (tab == "active") == task.IsActive() {
				out = append(out, task)
			}
		}
		return out
	}, sameImportTasks)
	sh.VisibleImportItems = ui.NewMemoFunc(func() []app.ImportTaskItem {
		items := sh.ImportItems.Get()
		if sh.ImportShowAll.Get() || len(items) <= 4 {
			return items
		}
		return slices.Clone(items[:4])
	}, sameImportItems)
	sh.VisibleConvs = ui.NewMemoFunc(func() []Conv {
		convs := sh.Convs.Get()
		if sh.ShowAllConvs.Get() || len(convs) <= collapsedConversationLimit {
			return convs
		}
		return slices.Clone(convs[:collapsedConversationLimit])
	}, nil)
	sh.photoThumbs = map[string]*ui.Bitmap{}
	sh.thumbLoading = map[string]bool{}
	sh.artifactThumbs = map[string]*ui.Bitmap{}
	sh.artifactLoading = map[string]bool{}
	sh.thumbSem = make(chan struct{}, 4)
	return sh
}

func sampleConversations() []Conv {
	conv := func(id, title, group string, questions []string) Conv {
		var msgs []Msg
		for i, q := range questions {
			a := answerFor(q)
			msgs = append(msgs, Msg{
				ID: id + "-user-" + strconv.Itoa(i), User: true, Text: ui.NewSignal(q),
				CreatedAt: time.Unix(1_700_000_000+int64(i)*60, 0),
			})
			msgs = append(msgs, Msg{
				ID:            id + "-assistant-" + strconv.Itoa(i),
				Text:          ui.NewSignal(a.Text),
				Found:         ui.NewSignal(true),
				Done:          ui.NewSignal(true),
				Complete:      ui.NewSignal(true),
				Steps:         ui.NewSignalFunc(a.Steps, sameSteps),
				EvidenceSig:   ui.NewSignal(a.Evidence),
				EvidenceItems: ui.NewSignalFunc([]app.AgentEvidence(nil), sameEvidence),
				StepEvidence:  ui.NewSignalFunc([]stepEvidenceGroup(nil), sameStepEvidence),
				Artifacts:     ui.NewSignalFunc([]app.AgentArtifact(nil), sameArtifacts),
				Segments:      ui.NewSignalFunc([]MsgSegment(nil), sameSegments),
				Body:          newMsgBody(),
				Elapsed:       ui.NewSignal(time.Duration(0)),
				Usage:         ui.NewSignal(app.TokenUsage{}),
				FinishedAt:    ui.NewSignal(time.Time{}),
			})
		}
		return Conv{ID: id, Title: title, Group: group, Msgs: ui.NewSignalFunc(msgs, nil)}
	}
	return []Conv{
		conv("demo-1", "青岛之行", "最近", []string{"我都去过哪些地方？", "那当时吃了什么？"}),
		conv("demo-2", "妈妈的合照", "最近", []string{"找找和妈妈的合照"}),
		conv("demo-3", "今年的计划", "最近", []string{"今年的计划完成得怎么样？"}),
		conv("demo-4", "五一去哪儿", "旧一些", []string{"五一去哪儿玩了？"}),
		conv("demo-5", "旧电脑里的照片", "旧一些", []string{"旧电脑里的照片是什么时候的？"}),
	}
}

type answer struct {
	Text     string
	Steps    []app.AgentStep
	Evidence int
}

func sampleSteps(titles ...string) []app.AgentStep {
	out := make([]app.AgentStep, 0, len(titles))
	for i, title := range titles {
		out = append(out, app.AgentStep{
			ID:         "sample-" + strconv.Itoa(i),
			Title:      title,
			Status:     "ok",
			ResultText: "已找到相关记忆",
			Duration:   time.Duration(i+1) * time.Second,
		})
	}
	return out
}

var answers = []struct {
	test string
	answer
}{
	{"去过", answer{"你一共去过 8 个城市。最难忘的应该是 **2023 年 7 月的青岛**，你和妈妈在海边看了日落，第二天还一起去了栈桥。", sampleSteps("地点", "时间线", "人物"), 12}},
	{"妈妈", answer{"你和妈妈的合照共有 347 张。最近的一组是 2023 年 7 月 14 日在青岛栈桥拍的，一共 24 张。", sampleSteps("人物", "类型"), 6}},
	{"吃了什么", answer{"那天你们在栈桥附近的一家小馆吃了海鲜饺子和辣炒蛤蜊，日记里写着这是这次旅行最好吃的一顿。", sampleSteps("语义检索", "时间线"), 3}},
}
var fallback = answer{"我在你的记忆里找到了一些相关的内容，整理在下方。点开任意一张缩略图可以查看这条记忆的详情。", sampleSteps("语义检索", "时间线"), 4}

func answerFor(q string) answer {
	for _, a := range answers {
		if strings.Contains(q, a.test) {
			return a.answer
		}
	}
	return fallback
}

// View 是主窗口的视图。svc 与 runner 可以为 nil；为 nil 时保留示例数据与模拟回复。
func View(svc *app.Service, runner *agent.Runner, ps *personal.Store) {
	sh := NewWithPersonal(svc, ps)
	sh.Runner = runner
	c := ui.Current()
	c.SetThemes(Theme(false), Theme(true))
	root(sh)
	sh.checkSidecar()
}

func windowTitleBar(sh *Shell) {
	bar := ui.Current().TitleBar()
	ui.Row().DragWindow().Label("窗口标题栏").Style(s.Width(s.Fill), s.Background(pageBG),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border), s.Align(s.End), s.Gap(12),
		s.Dynamic(func() s.Attr {
			b := bar.Get()
			return s.Of(s.Height(max(b.Bottom+6, 34)), s.Padding(0, b.Right+12, 8, b.Left+8))
		})).Children(func() {
		ui.Spacer().Style(s.Grow(1))
		ui.Text(func() string {
			usage := sh.ProcessUsage.Get()
			if usage.RSSBytes <= 0 {
				return "内存 — · CPU —"
			}
			return processMemoryText(usage) + " · " + processCPUText(usage)
		}).Label("进程资源指标").Style(s.NoShrink(true), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
}

func root(sh *Shell) {
	sh.startImportEvents()
	startProcessRefresh(sh)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		windowTitleBar(sh)
		split := ui.Split(sh.SidebarWidth,
			func() { sidebar(sh) },
			func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(s.Fill), s.Background(pageBG)).Children(func() {
					ui.Dynamic(func() {
						switch sh.Page.Get() {
						case "chat":
							chat(sh)
						case "import":
							importPage(sh)
						case "memories":
							memoryPage(sh)
						case "people":
							peoplePage(sh)
						case "settings":
							settingsPage(sh)
						default:
							placeholder(sh)
						}
					})
				})
			}).
			Limits(ui.SplitLimits{
				FirstMin:  minSidebarWidth,
				FirstMax:  maxSidebarWidth,
				SecondMin: minContentWidth,
			}).
			Reset(defaultSidebarWidth)
		split.Style(s.Width(s.Fill), s.Height(s.Fill))
	})
	// 启动进入的活动会话也算“打开会话”：只恢复这一个会话的历史，不为全部会话拉事件。
	sh.loadConversationSteps(sh.initialConvID)
}

// ---------- 侧栏 ----------

func sidebar(sh *Shell) {
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(s.Fill), s.Padding(s.Pad(14, 10, 10)), s.Gap(2)).Children(func() {
		ui.Text("Ark").Style(s.FontSize(17), s.FontWeight(s.Bold), s.Padding(s.Pad(0, 10)), s.Margin(s.Pad(0, 0, 12)))
		ui.ButtonBase().Label("新对话").Key("new-chat").Style(sideBtn).OnClick(func() { sh.startNewChat(); sh.Page.Set("chat") }).Children(func() {
			ui.Text("＋ 新对话")
		})
		ui.Spacer().Style(s.Height(10))
		for _, n := range nav {
			n := n
			selected := func() bool { return sh.Page.Get() == n.ID }
			ui.ButtonBase().Label(n.Label).Key("nav-"+n.ID).Style(navItem, s.Background(func() s.Color {
				if selected() {
					return navOn
				}
				return s.Transparent
			}), s.BorderColor(func() s.Color {
				if selected() {
					return s.Palette.Accent
				}
				return s.Transparent
			}), s.FontWeight(func() s.Weight {
				if selected() {
					return s.Semibold
				}
				return s.Regular
			})).OnClick(func() {
				sh.Page.Set(n.ID)
				switch n.ID {
				case "import":
					// 进入导入页时重新读任务与本地服务状态。
					sh.refreshImportTasks()
					sh.checkSidecar()
				case "memories":
					// 每次进入记忆页都重新读库，导入后回到这里也能看到最新内容。
					sh.refreshMemories()
				case "people":
					// 人物可能被改名、合并或忽略，进入时重新读库。
					sh.refreshPeople()
				}
			}).Children(func() {
				ui.Icon(navIcons[n.ID]).Style(s.Width(16), s.Height(16))
				ui.Text(n.Label).Style(s.SingleLine(true), s.MinWidth(0))
			})
		}
		ui.Spacer().Style(s.Height(12))
		ui.Text("最近").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.Padding(s.Pad(8, 10, 2)))
		ui.For(sh.VisibleConvs, func(c Conv) string { return c.ID }, func(c Conv) {
			ui.Row().Key("conv-row-"+c.ID).Label("会话行："+c.Title).
				Style(convItem, s.Background(func() s.Color {
					if sh.Page.Get() == "chat" && sh.Conv.Get() == c.ID {
						return navOn
					}
					return s.Transparent
				}), s.BorderColor(func() s.Color {
					if sh.Page.Get() == "chat" && sh.Conv.Get() == c.ID {
						return s.Palette.Accent
					}
					return s.Transparent
				})).OnClick(func() {
				sh.openConversation(c.ID)
				sh.Page.Set("chat")
			}).Children(func() {
				ui.Show(func() bool { return c.ID == draftConvID || sh.RenamingConvID.Get() != c.ID }, func() {
					ui.ButtonBase().Label(c.Title).Key("conv-"+c.ID).Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Start), s.Background(s.Transparent), s.BorderWidth(0)).OnClick(func() {
						sh.openConversation(c.ID)
						sh.Page.Set("chat")
					}).Children(func() {
						ui.Text(c.Title).Style(s.SingleLine(true), s.MinWidth(0), s.TextAlign(s.Start))
					})
				})
				ui.Show(func() bool { return c.ID != draftConvID && sh.RenamingConvID.Get() == c.ID }, func() {
					input := ui.TextInput(sh.RenameDraft)
					input.Label("重命名会话").Key("rename-" + c.ID)
					input.OnSubmit(func() { sh.commitConversationRename(c.ID) }).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEscape {
								sh.cancelConversationRename()
								return true
							}
							return false
						}).
						Style(s.Grow(1), s.MinWidth(0), s.Padding(s.Pad(4, 6)), s.Radius(6), s.Background(s.Palette.Surface), s.FontSize(14)).
						AutoFocus()
					ui.Button("✓").Key("rename-save-"+c.ID).Label("保存重命名").
						Style(s.Width(22), s.Height(22), s.NoShrink(true), s.Padding(0), s.FontSize(12), s.Background(s.Transparent), s.TextColor(s.Palette.Success)).
						OnClick(func() { sh.commitConversationRename(c.ID) })
					ui.Button("×").Key("rename-cancel-"+c.ID).Label("取消重命名").
						Style(s.Width(22), s.Height(22), s.NoShrink(true), s.Padding(0), s.FontSize(12), s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted)).
						OnClick(func() { sh.cancelConversationRename() })
				})
				menuOpen := ui.NewSignal(false)
				menu := ui.MenuBase(menuOpen)
				menu.Trigger.Label("会话操作："+c.Title).Key("conv-menu-"+c.ID).
					Style(s.Width(24), s.Height(24), s.NoShrink(true), s.Padding(0), s.FontSize(14),
						s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted),
						s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text))).
					Children(func() { ui.Text("⋯") })
				menu.Popup(func(panel ui.Element) {
					panel.Style(s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
						s.Radius(10), s.Padding(s.Pad(4)), s.Width(160), s.Gap(2))
					if c.ID != draftConvID {
						menu.Item().Label("重命名").OnClick(func() { sh.beginConversationRename(c.ID, c.Title) }).
							Style(s.Padding(s.Pad(8, 10)), s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover))).
							Children(func() { ui.Text("重命名") })
						menu.Separator().Style(s.Height(1), s.Background(s.Palette.Border), s.Margin(s.Pad(4, 0)))
					}
					menu.Item().Label("删除").OnClick(func() { sh.deleteConversation(c.ID) }).
						Style(s.Padding(s.Pad(8, 10)), s.Radius(6), s.Hover(s.Background(s.Palette.SurfaceHover))).
						Children(func() { ui.Text("删除").Style(s.TextColor(s.Palette.Danger)) })
				})
			})
		})
		ui.Show(func() bool { return len(sh.Convs.Get()) > collapsedConversationLimit }, func() {
			ui.ButtonBase().Label("切换会话列表").Key("toggle-conv-list").
				Style(s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Gap(6),
					s.Padding(s.Pad(7, 10)), s.Margin(s.Pad(4, 0, 2)), s.Radius(6),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text))).
				OnClick(func() { sh.ShowAllConvs.Set(!sh.ShowAllConvs.Peek()) }).Children(func() {
				ui.Text(func() string {
					if sh.ShowAllConvs.Get() {
						return "收起"
					}
					return "查看更多 (" + strconv.Itoa(len(sh.Convs.Get())-collapsedConversationLimit) + ")"
				}).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if sh.ShowAllConvs.Get() {
						return "⌃"
					}
					return "⌄"
				}).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
			})
		})
		ui.Spacer().Style(s.Grow(1))
		// 状态点与文字从运行中的导入任务派生；没有任务时才显示本地服务状态。
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10, 2)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border), s.Gap(7)).Children(func() {
			ui.Box().Style(s.Width(8), s.Height(8), s.Radius(999), s.Background(func() s.Color {
				switch {
				case sh.runningImportTask() != nil:
					return s.Palette.Accent
				case sh.hasQueuedImport():
					return s.Palette.Warning
				case sh.Sidecar.Get():
					return s.Palette.Success
				}
				return s.Palette.Danger
			}))
			ui.Text(sh.statusText).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0))
		})
	})
}

var (
	sideBtn = s.Of(
		s.Width(s.Fill), s.Justify(s.Start), s.Gap(8),
		s.Padding(s.Pad(8, 10)), s.Radius(8),
		s.Background(navHover), s.TextColor(s.Palette.Text), s.FontWeight(s.Medium),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.LightDark(s.Hex("#d7dce4"), s.Hex("#303641")))),
		s.Pressed(s.Background(s.LightDark(s.Hex("#ccd2dc"), s.Hex("#383f4a")))),
	)
	navItem = s.Of(
		s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Gap(8),
		s.Padding(s.Pad(6, 10, 6, 7)), s.Radius(8), s.BorderWidth(0, 0, 0, 3),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(navHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)
	convItem = s.Of(
		s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start),
		s.Padding(s.Pad(5, 10, 5, 7)), s.Radius(8), s.BorderWidth(0, 0, 0, 3),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(navHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)),
	)

	localCard = s.Of(
		s.Padding(16),
		s.Background(s.Palette.Surface),
		s.Radius(12),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	)
	localStatusPill = s.Of(
		s.Gap(6),
		s.Align(s.Center),
		s.Padding(s.Pad(4, 9)),
		s.Radius(999),
		s.Background(s.Palette.SurfaceHover),
	)
	settingsInput = s.Of(
		s.Height(40),
		s.Padding(s.Pad(9, 12)),
		s.Background(s.Palette.Surface),
		s.Radius(10),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.FontSize(14),
	)
	settingsSecretWrap = s.Of(settingsInput, s.Padding(0), s.Align(s.Center))
	settingsSecretText = s.Of(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Padding(s.Pad(9, 12)), s.Background(s.Transparent), s.BorderWidth(0),
		s.FontSize(14),
	)
	settingsRevealBtn = s.Of(
		s.Width(36), s.Height(36), s.NoShrink(true), s.Padding(0), s.Radius(8),
		s.Background(s.Transparent), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
	)
	settingsSaveBtn = s.Of(
		s.Height(34),
		s.MinWidth(76),
		s.Padding(s.Pad(0, 18)),
		s.Radius(8),
		s.FontSize(13),
		s.FontWeight(s.Semibold),
	)
	personalSaveBtn = s.Of(
		s.Height(26),
		s.Padding(s.Pad(2, 10)),
		s.Radius(6),
		s.FontSize(12),
		s.FontWeight(s.Medium),
	)
	localSecondaryBtn = s.Of(
		s.Padding(s.Pad(5, 11)),
		s.Radius(8),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.TextColor(s.Palette.Text),
		s.FontSize(12),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.Disabled(s.Background(s.Palette.Surface), s.TextColor(s.Palette.TextMuted)),
	)
	localPrimaryBtn = s.Of(
		s.Padding(s.Pad(5, 11)),
		s.Radius(8),
		s.Background(s.Palette.Accent),
		s.TextColor(s.Palette.AccentText),
		s.FontSize(12),
		s.FontWeight(s.Semibold),
		s.Hover(s.Background(s.Palette.AccentHover), s.TextColor(s.Palette.AccentText)),
		s.Pressed(s.Background(s.Palette.AccentPressed), s.TextColor(s.Palette.AccentText)),
		s.Disabled(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.TextMuted)),
	)
	localMutedText    = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	localDetailPrefix = s.Of(localMutedText, s.NoShrink(true), s.SingleLine(true))
	localDetailLink   = s.Of(s.FontSize(12), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
)

// ---------- 页面 ----------

func placeholder(sh *Shell) {
	label := ""
	for _, n := range nav {
		if n.ID == sh.Page.Get() {
			label = n.Label
		}
	}
	ui.Column().Style(s.Grow(1)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text(label).Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(20), s.FontWeight(s.Medium))
			ui.Text("界面待实现").Style(s.TextColor(s.Palette.TextMuted))
		})
	})
}

const (
	hfModeDefault = "默认（直连 HF）"
	hfModeMirror  = "国内镜像（hf-mirror.com）"
	hfModeCustom  = "自定义"
)

var hfEndpointModes = []string{hfModeDefault, hfModeMirror, hfModeCustom}

func hfEndpointMode(endpoint string) string {
	switch endpoint {
	case "":
		return hfModeDefault
	case app.HFEndpointMirror:
		return hfModeMirror
	default:
		return hfModeCustom
	}
}

func hfEndpointCustomValue(endpoint string) string {
	if hfEndpointMode(endpoint) == hfModeCustom {
		return endpoint
	}
	return ""
}

func hfEndpointFromMode(mode, custom string) (string, error) {
	switch mode {
	case hfModeDefault:
		return "", nil
	case hfModeMirror:
		return app.HFEndpointMirror, nil
	case hfModeCustom:
		value := strings.TrimSpace(custom)
		if value == "" {
			return "", errors.New("请填写自定义镜像地址")
		}
		return value, nil
	default:
		return "", errors.New("未知的镜像选项")
	}
}

func settingsPage(sh *Shell) {
	showKey := ui.NewSignal(false)
	field := func(label string, value *ui.Signal[string], placeholder string) {
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.TextInput(value).Placeholder(placeholder).Key("settings-" + label).Style(settingsInput)
		})
	}
	secretField := func(label string, value *ui.Signal[string], placeholder string) {
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
			ui.Row().Style(settingsSecretWrap).Children(func() {
				input := ui.TextInput(value).Placeholder(placeholder).Password(func() bool { return !showKey.Get() })
				input.Key("settings-" + label).Style(settingsSecretText)
				ui.ToggleBase(showKey).Key("settings-api-key-visible").Label("显示 API Key").
					Style(settingsRevealBtn).Children(func() {
					ui.Icon(func() *ui.SVG {
						if showKey.Get() {
							return eyeOffIcon
						}
						return eyeIcon
					}).Style(s.Width(16), s.Height(16))
				})
			})
		})
	}
	conversationPanel := func() {
		ui.Column().Style(s.Gap(14), s.Width(s.Fill)).Children(func() {
			ui.Column().Label("对话模型配置").Style(localCard, s.Width(s.Fill), s.MaxWidth(640),
				s.Align(s.Stretch), s.Margin(s.Pad(0, s.AutoMargin)), s.Padding(20), s.Gap(18)).Children(func() {
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text("连接信息").Style(s.FontSize(15), s.FontWeight(s.Semibold))
					ui.Text("默认使用 DeepSeek；密钥只保存在本机数据库，不会随代码提交。").Style(localMutedText)
				})
				field("供应商", sh.LLMProvider, "deepseek")
				field("模型", sh.LLMModel, "deepseek-v4-flash")
				field("接口地址", sh.LLMBaseURL, "https://api.deepseek.com")
				secretField("API Key", sh.LLMAPIKey, "sk-...")
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center),
					s.Padding(s.Pad(16, 0, 0, 0)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
					ui.Text(sh.SettingsStatus).Label("保存状态").Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					ui.PrimaryButton("保存").Key("settings-save").Style(settingsSaveBtn).OnClick(func() {
						c := ui.Current()
						values := []struct{ key, value string }{
							{llm.SettingProvider, sh.LLMProvider.Peek()},
							{llm.SettingModel, sh.LLMModel.Peek()},
							{llm.SettingBaseURL, sh.LLMBaseURL.Peek()},
							{llm.SettingAPIKey, sh.LLMAPIKey.Peek()},
						}
						if sh.Svc == nil {
							sh.SettingsStatus.Set("未接入服务，设置未保存")
							return
						}
						go func() {
							status := "已保存到本机设置"
							for _, kv := range values {
								if err := sh.Svc.SetSetting(context.Background(), kv.key, kv.value); err != nil {
									status = "保存失败：" + err.Error()
									break
								}
							}
							c.Post(func() { sh.SettingsStatus.Set(status) })
						}()
					})
				})
			})
		})
	}
	localPanel := func() {
		ui.Column().Style(s.Gap(14), s.Width(s.Fill)).Children(func() {
			startLocalModelRefresh(sh)
			ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Start)).Children(func() {
				ui.Column().Style(s.Width(s.Percent(32)), s.MinWidth(220), s.MaxWidth(304), s.Gap(12)).Children(func() {
					ui.Column().Style(localCard, s.Width(s.Fill), s.Gap(12), s.MinHeight(104)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Text("本地服务").Style(s.Grow(1), s.FontSize(15), s.FontWeight(s.Semibold))
							ui.Row().Style(localStatusPill).Children(func() {
								ui.Column().Style(s.Width(8), s.Height(8), s.Radius(999), s.Background(func() s.Color {
									return localStateColor(sh.LocalServiceState.Get())
								}))
								ui.Text(func() string { return localServiceLabel(sh.LocalServiceState.Get()) }).Style(s.FontWeight(s.Semibold))
							})
						})
						ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
							ui.Button("启动").Key("local-service-start").Style(localPrimaryBtn, s.Grow(1)).
								Disabled(func() bool {
									state := sh.LocalServiceState.Get()
									return state != sidecar.StateStopped && state != sidecar.StateError
								}).
								OnClick(func() {
									runLocalAction(sh, "本地服务已启动", func(ctx context.Context) error { return sh.Svc.StartLocalService(ctx) })
								})
							ui.Button("关闭").Key("local-service-stop").Style(localSecondaryBtn, s.Grow(1)).
								Disabled(func() bool { return sh.LocalServiceState.Get() != sidecar.StateReady }).
								OnClick(func() {
									runLocalAction(sh, "本地服务已关闭", func(context.Context) error { return sh.Svc.StopLocalService() })
								})
							ui.Button("重启").Key("local-service-restart").Style(localSecondaryBtn, s.Grow(1)).
								Disabled(func() bool { return sh.LocalServiceState.Get() != sidecar.StateReady }).
								OnClick(func() {
									runLocalAction(sh, "本地服务已重启", func(ctx context.Context) error { return sh.Svc.RestartLocalService(ctx) })
								})
						})
						ui.Text(func() string {
							if sh.LocalServiceState.Get() != sidecar.StateError {
								return ""
							}
							return sh.LocalServiceError.Get()
						}).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
					})
					ui.Column().Style(localCard, s.Width(s.Fill), s.Gap(5), s.MinHeight(104)).Children(func() {
						ui.Text("本地服务内存").Style(localMutedText)
						ui.Text(func() string {
							return formatMemoryBytes(sh.LocalMemoryStats.Get().RSSBytes)
						}).Style(s.FontSize(18), s.FontWeight(s.Semibold))
						ui.ProgressBar(func() float64 {
							return localMemoryUsage(sh.LocalMemoryStats.Get())
						}).Label("本地服务内存占用").Style(s.Width(s.Fill), s.Height(5))
						ui.Text(func() string {
							stats := sh.LocalMemoryStats.Get()
							if stats.PeakBytes <= 0 {
								return "每秒刷新"
							}
							return "峰值 " + formatMemoryBytes(stats.PeakBytes) + " · 每秒刷新"
						}).Style(localMutedText)
					})
					ui.Column().Style(localCard, s.Width(s.Fill), s.Gap(10)).Children(func() {
						ui.Text("模型下载镜像").Style(localMutedText)
						ui.Select(sh.HFEndpointMode, hfEndpointModes).Label("镜像选择").Key("hf-endpoint-mode").
							Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Background(s.Palette.Surface), s.Radius(8),
								s.BorderWidth(1), s.BorderColor(s.Palette.Border))
						ui.Show(func() bool { return sh.HFEndpointMode.Get() == hfModeCustom }, func() {
							ui.TextInput(sh.HFEndpointCustom).Placeholder("https://...").Label("自定义镜像地址").Key("hf-endpoint-custom").
								Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Background(s.Palette.Surface), s.Radius(8),
									s.BorderWidth(1), s.BorderColor(s.Palette.Border))
						})
						ui.Button("保存镜像设置").Key("hf-endpoint-save").Style(localPrimaryBtn, s.Width(s.Fill)).
							OnClick(func() {
								c := ui.Current()
								endpoint, err := hfEndpointFromMode(sh.HFEndpointMode.Peek(), sh.HFEndpointCustom.Peek())
								if err != nil {
									sh.HFEndpointStatus.Set(err.Error())
									return
								}
								if sh.Svc == nil {
									sh.HFEndpointStatus.Set("未接入服务，设置未保存")
									return
								}
								status := "已保存；下次启动生效"
								if sh.LocalServiceState.Peek() == sidecar.StateReady {
									status = "已保存；重启本地服务后生效"
								}
								go func() {
									if err := sh.Svc.SetHFEndpoint(context.Background(), endpoint); err != nil {
										c.Post(func() { sh.HFEndpointStatus.Set("保存失败：" + err.Error()) })
										return
									}
									c.Post(func() { sh.HFEndpointStatus.Set(status) })
								}()
							})
						ui.Text(sh.HFEndpointStatus).Style(localMutedText)
						ui.Text("镜像用于 Hugging Face 与人脸模型下载；仅影响新下载。").Style(localMutedText)
					})
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(12)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(0, 2, 8)), s.Gap(10), s.Align(s.Center),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Selectable().Children(func() {
						ui.Text("内置模型").Style(s.FontSize(15), s.FontWeight(s.Semibold))
						ui.Text("下载后点运行，无需重启").Style(s.Grow(1), s.Align(s.End), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					})
					ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
						ui.Column().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
							ui.For(sh.LocalModels, func(m app.LocalModelView) string { return m.ID }, func(m app.LocalModelView) {
								localModelRow(sh, m)
							})
						})
					})
				})
			})
		})
	}
	assistantPanel := func() {
		if sh.Personal != nil {
			c := ui.Current()
			go loadPersonalSettings(sh, c)
		}
		personalField := func(label, desc, key, name string, file personal.File, value *ui.Signal[string], height float64) {
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
						ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Medium))
						if desc != "" {
							ui.Text(desc).Style(localMutedText)
						}
					})
					ui.Button("保存").Key("personal-save-" + key).Label("保存" + name).Style(personalSaveBtn).OnClick(func() {
						c := ui.Current()
						savePersonalFile(sh, c, file, value, name)
					})
				})
				ui.TextArea(value).Key("personal-"+key).Label(key+"-input").Style(settingsInput, s.Height(height))
			})
		}
		ui.Column().Style(s.Gap(14), s.Width(s.Fill)).Children(func() {
			ui.Column().Label("个性化").Style(localCard, s.Width(s.Fill), s.MaxWidth(760),
				s.Align(s.Stretch), s.Margin(s.Pad(0, s.AutoMargin)), s.Padding(20), s.Gap(14)).Children(func() {
				ui.Text("个性化").Style(s.FontSize(15), s.FontWeight(s.Semibold))
				personalField("身份（≤200 字符）", "设定助手的身份、性格与表达风格，对所有回复生效。", "identity", "身份", personal.Identity, sh.PersonalIdentity, 48)
				personalField("行为准则（≤2000 字符）", "设定回答原则、边界与风格，对所有回复生效。", "soul", "行为准则", personal.Soul, sh.PersonalSoul, 72)
				personalField("长期记忆（≤4000 字符）", "跨会话保存的重要信息与结论，可随时查看和修改。", "memory", "长期记忆", personal.Memory, sh.PersonalMemory, 72)
				ui.Show(func() bool { return sh.PersonalStatus.Get() != "" }, func() {
					ui.Row().Style(s.Width(s.Fill),
						s.Padding(s.Pad(12, 0, 0, 0)), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
						ui.Text(sh.PersonalStatus).Style(s.Grow(1), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					})
				})
			})
		})
	}
	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("设置").Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MaxWidth(1080), s.Padding(s.Pad(16, 20)), s.Gap(14)).Children(func() {
			ui.Tabs(sh.SettingsTab, "对话模型", "本地模型", "个性化")
			ui.TabPanels(sh.SettingsTab, conversationPanel, localPanel, assistantPanel)
		})
	})
}

func loadPersonalSettings(sh *Shell, c *ui.Context) {
	if sh.Personal == nil {
		return
	}
	fields := []struct {
		file personal.File
		sig  *ui.Signal[string]
	}{
		{personal.Identity, sh.PersonalIdentity},
		{personal.Soul, sh.PersonalSoul},
		{personal.Memory, sh.PersonalMemory},
	}
	type loadedValue struct {
		sig     *ui.Signal[string]
		content string
	}
	values := make([]loadedValue, 0, len(fields))
	var readErr error
	for _, f := range fields {
		content, err := sh.Personal.Read(f.file)
		if err != nil {
			readErr = err
			break
		}
		values = append(values, loadedValue{sig: f.sig, content: content})
	}
	c.Post(func() {
		if readErr != nil {
			sh.PersonalStatus.Set("读取失败：" + readErr.Error())
			return
		}
		for _, value := range values {
			value.sig.Set(value.content)
		}
		sh.PersonalStatus.Set("")
	})
}

func savePersonalFile(sh *Shell, c *ui.Context, file personal.File, value *ui.Signal[string], name string) {
	if sh.Personal == nil {
		sh.PersonalStatus.Set("个人记忆目录未接入，设置未保存")
		return
	}
	content := value.Peek()
	go func() {
		saveErr := sh.Personal.Write(file, content)
		c.Post(func() {
			if saveErr != nil {
				sh.PersonalStatus.Set("保存失败：" + saveErr.Error())
				return
			}
			sh.PersonalStatus.Set(name + "已保存，下一轮对话生效")
		})
	}()
}

func localModelRow(sh *Shell, m app.LocalModelView) {
	ui.Column().Key("local-model-"+m.ID).Label("本地模型："+m.Label).
		Style(localCard, s.Width(s.Fill), s.Gap(10)).
		Selectable().
		Children(func() {
			if m.GroupFirst {
				ui.Text(m.GroupLabel).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.Margin(s.Pad(0, 0, 2)))
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(14), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
					ui.Text(m.Label).Style(s.FontWeight(s.Semibold))
					if m.DetailURL != "" {
						ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
							ui.Text(m.DetailPrefix).Style(localDetailPrefix)
							ui.Link(m.DetailLabel, m.DetailURL).Style(localDetailLink).Tooltip(m.DetailLabel)
						})
					}
					ui.Text("预计内存 " + m.Memory).Style(localMutedText)
					ui.Show(func() bool {
						job, ok := localDownloadJobForModel(sh.LocalDownloadJobs.Get(), m.ID)
						return ok && job.Status == "downloading"
					}, func() {
						ui.Column().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Text("下载进度").Style(localMutedText)
								ui.Text(func() string {
									job, ok := localDownloadJobForModel(sh.LocalDownloadJobs.Get(), m.ID)
									if !ok {
										return ""
									}
									return formatLocalDownloadProgress(job)
								}).Style(s.Grow(1), s.Align(s.End), s.FontSize(12), s.TextColor(s.Palette.TextMuted))
							})
							ui.ProgressBar(func() float64 {
								return localDownloadProgressValue(sh.LocalDownloadJobs.Get(), m.ID)
							}).Label("下载进度").Style(s.Width(s.Fill), s.Height(6))
						})
					})
					ui.Show(func() bool {
						job, ok := localDownloadJobForModel(sh.LocalDownloadJobs.Get(), m.ID)
						return ok && job.Error != "" && (job.Status == "download_failed" || job.Status == app.DownloadInterrupted)
					}, func() {
						ui.Text(func() string {
							job, ok := localDownloadJobForModel(sh.LocalDownloadJobs.Get(), m.ID)
							if !ok {
								return ""
							}
							return job.Error
						}).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
					})
				})
				ui.Column().Style(s.Gap(8), s.Align(s.End), s.NoShrink(true)).Children(func() {
					ui.Row().Style(localStatusPill).Children(func() {
						ui.Column().Style(s.Width(7), s.Height(7), s.Radius(999), s.Background(func() s.Color {
							return localModelStateColor(m)
						}))
						ui.Text(localModelStateLabel(m)).Style(s.FontSize(12), s.FontWeight(s.Semibold))
					})
					switch {
					case m.DownloadStatus == "downloading":
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Button("下载中").Key("local-model-downloading-" + m.ID).Style(localSecondaryBtn).Disabled(true)
							ui.Button("取消下载").Key("local-model-cancel-" + m.ID).Style(localSecondaryBtn).
								Disabled(func() bool { return sh.LocalServiceState.Get() != sidecar.StateReady }).
								OnClick(func() { cancelLocalDownload(sh, m) })
						})
					case !m.Downloaded && m.Downloadable:
						ui.Button(localDownloadLabel(m)).Key("local-model-download-" + m.ID).Style(localSecondaryBtn).
							Label(localDownloadLabel(m) + " " + m.Label).
							Disabled(func() bool { return sh.LocalServiceState.Get() != sidecar.StateReady }).
							OnClick(func() { downloadLocalModel(sh, m) })
					case m.Downloaded && m.Loadable && !localModelRunning(m) && m.RuntimeStatus != "loading":
						ui.Button("运行").Key("local-model-run-" + m.ID).Style(localSecondaryBtn).
							Label("运行 " + m.Label).
							Disabled(func() bool { return sh.LocalServiceState.Get() != sidecar.StateReady }).
							OnClick(func() { runLocalModel(sh, m) })
					}
				})
			})
		})
}

func localModelRunning(m app.LocalModelView) bool {
	return m.Loaded || m.RuntimeStatus == "loaded" || m.RuntimeStatus == "active"
}

func localDownloadJobForModel(jobs map[string]app.LocalDownloadJob, modelID string) (app.LocalDownloadJob, bool) {
	var best app.LocalDownloadJob
	found := false
	for _, job := range jobs {
		if job.ModelID != modelID {
			continue
		}
		if !found || localDownloadJobPriority(job.Status) > localDownloadJobPriority(best.Status) {
			best = job
			found = true
		}
	}
	return best, found
}

func localDownloadJobPriority(status string) int {
	switch status {
	case "downloading":
		return 5
	case app.DownloadInterrupted:
		return 4
	case "download_failed":
		return 3
	case app.DownloadCancelled:
		return 2
	case "downloaded":
		return 1
	default:
		return 0
	}
}

func localDownloadProgressValue(jobs map[string]app.LocalDownloadJob, modelID string) float64 {
	job, ok := localDownloadJobForModel(jobs, modelID)
	if !ok || job.Status != "downloading" || job.TotalBytes <= 0 {
		return -1
	}
	value := float64(job.Progress) / 100
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func formatLocalDownloadProgress(job app.LocalDownloadJob) string {
	if job.TotalBytes > 0 {
		return formatMemoryBytes(job.DownloadedBytes) + " / " + formatMemoryBytes(job.TotalBytes) + " · " + strconv.Itoa(job.Progress) + "%"
	}
	if job.DownloadedBytes > 0 {
		return "已下载 " + formatMemoryBytes(job.DownloadedBytes)
	}
	return "正在准备下载"
}

func localModelStateLabel(m app.LocalModelView) string {
	switch {
	case m.DownloadStatus == "downloading":
		return "下载中"
	case m.DownloadStatus == app.DownloadInterrupted:
		return "下载中断"
	case m.DownloadStatus == app.DownloadCancelled:
		return "已取消"
	case m.DownloadStatus == "download_failed":
		return "下载失败"
	case !m.Downloaded:
		return "未下载"
	case m.RuntimeStatus == "unsupported":
		return "已下载 · 暂不支持运行"
	case m.RuntimeStatus == "loading":
		return "加载中"
	case localModelRunning(m):
		return "运行中"
	default:
		return "已下载"
	}
}

func localModelStateColor(m app.LocalModelView) s.Color {
	switch {
	case m.DownloadStatus == "downloading" || m.RuntimeStatus == "loading":
		return s.Palette.Warning
	case m.DownloadStatus == "download_failed" || m.DownloadStatus == app.DownloadInterrupted:
		return s.Palette.Danger
	case m.DownloadStatus == app.DownloadCancelled:
		return s.Palette.TextMuted
	case m.Downloaded && localModelRunning(m):
		return s.Palette.Success
	default:
		return s.Palette.TextMuted
	}
}

func localDownloadLabel(m app.LocalModelView) string {
	if m.DownloadStatus == app.DownloadCancelled {
		return "重新下载"
	}
	if m.DownloadStatus == "download_failed" || m.DownloadStatus == app.DownloadInterrupted {
		return "重试下载"
	}
	return "下载"
}

func localServiceLabel(state sidecar.State) string {
	switch state {
	case sidecar.StateReady:
		return "已就绪"
	case sidecar.StateStarting:
		return "启动中"
	case sidecar.StateStopping:
		return "停止中"
	case sidecar.StateError:
		return "异常"
	default:
		return "已停止"
	}
}

func localStateColor(state sidecar.State) s.Color {
	switch state {
	case sidecar.StateReady:
		return s.Palette.Success
	case sidecar.StateStarting, sidecar.StateStopping:
		return s.Palette.Warning
	case sidecar.StateError, sidecar.StateStopped:
		return s.Palette.Danger
	default:
		return s.Palette.TextMuted
	}
}

func localMemoryUsage(stats sidecar.MemoryStats) float64 {
	if stats.PeakBytes <= 0 || stats.RSSBytes <= 0 {
		return 0
	}
	value := float64(stats.RSSBytes) / float64(stats.PeakBytes)
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func formatMemoryBytes(bytes int64) string {
	if bytes <= 0 {
		return "—"
	}
	const mb = 1024 * 1024
	if bytes < 1024*mb {
		return strconv.FormatFloat(float64(bytes)/mb, 'f', 0, 64) + " MB"
	}
	return strconv.FormatFloat(float64(bytes)/(1024*mb), 'f', 1, 64) + " GB"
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
	return "内存 " + formatMemoryBytes(usage.RSSBytes)
}

func processCPUText(usage processUsage) string {
	if usage.RSSBytes <= 0 {
		return "CPU —"
	}
	return "CPU " + strconv.FormatFloat(usage.CPUPercent, 'f', 1, 64) + "%"
}

// sampleProcessUsage 把主进程与 sidecar 的 CPU 时间差换算成合计使用率，
// 并合计两者当前 RSS。sidecar 重启导致累计时间回退时按 0 处理。
func (sh *Shell) sampleProcessUsage(stats sidecar.MemoryStats) processUsage {
	mainCPU := 0.0
	var rusage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &rusage); err == nil {
		mainCPU = rusageCPUSeconds(rusage)
	}
	now := time.Now()

	sh.procMu.Lock()
	defer sh.procMu.Unlock()
	cpu := 0.0
	if elapsed := now.Sub(sh.lastProcSample.at).Seconds(); elapsed > 0 && !sh.lastProcSample.at.IsZero() {
		mainDelta := mainCPU - sh.lastProcSample.mainSeconds
		sideDelta := stats.CPUSeconds - sh.lastProcSample.sidecarSeconds
		if mainDelta < 0 {
			mainDelta = 0
		}
		if sideDelta < 0 {
			sideDelta = 0
		}
		cpu = (mainDelta + sideDelta) / elapsed * 100
	}
	sh.lastProcSample = cpuSample{mainSeconds: mainCPU, sidecarSeconds: stats.CPUSeconds, at: now}
	return processUsage{
		RSSBytes:   processRSSBytes(os.Getpid()) + stats.RSSBytes,
		CPUPercent: roundCPUPercent(cpu),
	}
}

func startProcessRefresh(sh *Shell) {
	c := ui.Current()
	stop := make(chan struct{})
	ui.OnCleanup(func() { close(stop) })
	refresh := func() {
		if sh.Svc == nil {
			return
		}
		stats, err := sh.Svc.SidecarMemory(context.Background())
		if err != nil {
			stats = sidecar.MemoryStats{}
		}
		usage := sh.sampleProcessUsage(stats)
		c.Post(func() { sh.ProcessUsage.Set(usage) })
	}
	refresh()
	go func() {
		ticker := time.NewTicker(localFullRefreshInterval)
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

const (
	localFullRefreshInterval = time.Second
	localJobRefreshInterval  = 200 * time.Millisecond
)

func startLocalModelRefresh(sh *Shell) {
	c := ui.Current()
	stop := make(chan struct{})
	ui.OnCleanup(func() { close(stop) })

	refreshAll := func() {
		if sh.Svc == nil {
			return
		}
		ctx := context.Background()
		models, _ := sh.Svc.ListLocalModels(ctx)
		sh.Svc.RefreshLocalDownloadJobs(ctx)
		jobs := sh.Svc.LocalDownloadJobs()
		state, serviceErr := sh.Svc.LocalServiceStatus()
		memory, _ := sh.Svc.SidecarMemory(ctx)
		errText := ""
		if serviceErr != nil {
			errText = serviceErr.Error()
		}
		c.Post(func() {
			sh.LocalModels.Set(models)
			sh.LocalDownloadJobs.Set(jobs)
			sh.LocalServiceState.Set(state)
			sh.Sidecar.Set(state == sidecar.StateReady)
			sh.LocalServiceError.Set(errText)
			sh.LocalMemoryStats.Set(memory)
		})
	}
	refreshJobs := func() {
		if sh.Svc == nil {
			return
		}
		hasActive := false
		for _, job := range sh.Svc.LocalDownloadJobs() {
			if job.Status == "downloading" {
				hasActive = true
				break
			}
		}
		if !hasActive {
			return
		}
		ctx := context.Background()
		sh.Svc.RefreshLocalDownloadJobs(ctx)
		jobs := sh.Svc.LocalDownloadJobs()
		c.Post(func() { sh.LocalDownloadJobs.Set(jobs) })
	}

	go func() {
		refreshAll()
		fullTicker := time.NewTicker(localFullRefreshInterval)
		jobTicker := time.NewTicker(localJobRefreshInterval)
		defer fullTicker.Stop()
		defer jobTicker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-fullTicker.C:
				refreshAll()
			case <-jobTicker.C:
				refreshJobs()
			}
		}
	}()
}

func runLocalAction(sh *Shell, success string, action func(context.Context) error) {
	c := ui.Current()
	if sh.Svc == nil {
		sh.SettingsStatus.Set("未接入服务，操作未执行")
		return
	}
	go func() {
		err := action(context.Background())
		status := success
		if err != nil {
			status = success + "失败：" + err.Error()
		}
		ctx := context.Background()
		models, _ := sh.Svc.ListLocalModels(ctx)
		sh.Svc.RefreshLocalDownloadJobs(ctx)
		jobs := sh.Svc.LocalDownloadJobs()
		state, serviceErr := sh.Svc.LocalServiceStatus()
		memory, _ := sh.Svc.SidecarMemory(ctx)
		errText := ""
		if serviceErr != nil {
			errText = serviceErr.Error()
		}
		c.Post(func() {
			sh.SettingsStatus.Set(status)
			sh.LocalModels.Set(models)
			sh.LocalDownloadJobs.Set(jobs)
			sh.LocalServiceState.Set(state)
			sh.Sidecar.Set(state == sidecar.StateReady)
			sh.LocalServiceError.Set(errText)
			sh.LocalMemoryStats.Set(memory)
		})
	}()
}

func runLocalModel(sh *Shell, m app.LocalModelView) {
	runLocalAction(sh, "模型已运行："+m.Label, func(ctx context.Context) error {
		return sh.Svc.LoadLocalModel(ctx, m.ID)
	})
}

func downloadLocalModel(sh *Shell, m app.LocalModelView) {
	c := ui.Current()
	if sh.Svc == nil {
		sh.SettingsStatus.Set("未接入服务，下载未开始")
		return
	}
	go func() {
		jobID, err := sh.Svc.DownloadLocalModel(context.Background(), m.ID)
		status := "已开始下载：" + m.Label
		if err != nil {
			status = "下载失败：" + err.Error()
		} else {
			status += "（" + jobID + "）"
		}
		jobs := sh.Svc.LocalDownloadJobs()
		c.Post(func() {
			sh.SettingsStatus.Set(status)
			sh.LocalDownloadJobs.Set(jobs)
		})
	}()
}

func cancelLocalDownload(sh *Shell, m app.LocalModelView) {
	job, ok := localDownloadJobForModel(sh.LocalDownloadJobs.Peek(), m.ID)
	if !ok || job.Status != "downloading" {
		return
	}
	runLocalAction(sh, "已取消下载："+m.Label, func(ctx context.Context) error {
		return sh.Svc.CancelLocalDownload(ctx, job.JobID)
	})
}

func chat(sh *Shell) {
	var feed ui.Element
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(14, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text(func() string {
				if c := current(sh); c != nil {
					return c.Title
				}
				return "新对话"
			}).Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.Show(func() bool {
			c := current(sh)
			return c != nil && len(c.Msgs.Get()) > 0
		}, func() {
			// 有消息时消息流占满剩余空间，输入框固定在底部。
			ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Padding(s.Pad(20, 24))).Ref(&feed).Children(func() {
				ui.Dynamic(func() { thread(sh) })
			})
			composer(sh, &feed)
		}, func() {
			// 空的新会话里，欢迎语、建议问题和输入框一起居中。
			ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(s.Pad(20, 24))).Children(func() {
				emptyChatWelcome(sh, &feed)
				composer(sh, &feed)
			})
		})
	})
}

func current(sh *Shell) *Conv {
	id := sh.Conv.Get()
	for _, c := range sh.Convs.Get() {
		if c.ID == id {
			cc := c
			return &cc
		}
	}
	return nil
}

// emptyChatWelcome 画空的新会话欢迎语和建议问题。
func emptyChatWelcome(sh *Shell, feed *ui.Element) {
	ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
		ui.Text("Ark").Style(s.FontSize(26), s.FontWeight(s.Bold))
		ui.Text("你的个人记忆助手").Style(s.TextColor(s.Palette.TextMuted))
		ui.Spacer().Style(s.Height(18))
		for i, q := range []string{"我都去过哪些地方？", "2023 年我做了什么？", "找找和妈妈的合照"} {
			ui.Button(q).Key("suggest-"+strconv.Itoa(i)).Style(s.Width(300), s.Margin(s.Pad(0, 0, 8))).OnClick(func() { sh.Draft.Set(q); sh.Send(feed) })
		}
	})
}

// thread 画已有消息的消息流。
func thread(sh *Shell) {
	c := current(sh)
	if c == nil || len(c.Msgs.Get()) == 0 {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.MaxWidth(640), s.Align(s.Stretch), s.Margin(s.Pad(0, s.AutoMargin)), s.Gap(20)).Children(func() {
		ui.For(c.Msgs, func(m Msg) string { return m.ID }, func(m Msg) {
			if m.User {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.End), s.Gap(4)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
						ui.Text(m.Text).Style(s.FontSize(16), s.LineHeight(1.5), s.MaxWidth(s.Percent(78)), s.Padding(s.Pad(8, 12)),
							s.Radius(14, 14, 4, 14), s.Background(s.Palette.Accent), s.TextColor(userText), s.SelectionColor(s.LightDark(s.Hex("#ffffff66"), s.Hex("#00000055")))).Selectable()
					})
					userFooter(m)
				})
				return
			}
			aiMessage(sh, m)
		})
	})
}

// userFooter 在提问气泡下显示发送时间与复制按钮。
func userFooter(m Msg) {
	ui.Show(func() bool { return !m.CreatedAt.IsZero() }, func() {
		copied := ui.NewSignal(false)
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(m.CreatedAt.Format("15:04")).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.ButtonBase().Label("复制提问").Style(s.Gap(4), s.Padding(0), s.BorderWidth(0),
				s.Background(s.Transparent), s.Radius(6), s.Cursor(s.CursorPointer)).OnClick(func() {
				c := ui.Current()
				c.WriteClipboard(m.Text.Peek())
				copied.Set(true)
				c.After(2*time.Second, func() { copied.Set(false) })
			}).Children(func() {
				ui.Icon(replyIcons["copy"]).Label("复制提问图标").Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if copied.Get() {
						return "已复制"
					}
					return ""
				}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
		})
	})
}

func aiMessage(sh *Shell, m Msg) {
	ui.Column().Style(s.Gap(6)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("A").Style(s.Width(24), s.Height(24), s.TextAlign(s.Center), s.LineHeight(24.0/12.0), s.FontSize(12), s.FontWeight(s.Bold),
				s.Radius(7), s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText)).Label("Ark 头像")
			ui.Text("Ark").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)).Label("回复作者 Ark")
		})
		bodySegments(sh, m)
		artifactCards(sh, m)
		replyFooter(sh, m)
	})
}

// bodySegments 按分段渲染正文：正文段是回答文字，工具片段是「执行过程」折叠面板。
// 分段顺序即生成顺序，所以预叙文本在工具卡片之前、最终回答在工具卡片之后。
// 还没有分段时退回旧渲染（面板在上、正文在下）：示例回答、本地检索与刚起头的回复走这条路。
//
// 条件用 Get 读分段：Peek 不订阅，条件不会随分段重算，流进行中就永远停在旧渲染，
// 预叙文本被压在工具面板下面；对话结束换消息重建后才会切回来。
func bodySegments(sh *Shell, m Msg) {
	if m.Segments == nil {
		legacyBody(sh, m)
		return
	}
	ui.Show(func() bool { return len(m.Segments.Get()) > 0 }, func() {
		ui.For(m.Segments, func(sg MsgSegment) int { return sg.Index }, func(sg MsgSegment) {
			switch sg.Kind {
			case SegmentSteps:
				stepPanelAt(sh, m, sg.Index)
			default:
				segmentText(sh, m, sg.Index)
			}
		})
	}, func() {
		legacyBody(sh, m)
	})
}

// legacyBody 是分段出现之前的正文渲染：执行过程面板在上，正文在下。
func legacyBody(sh *Shell, m Msg) {
	stepPanel(sh, m)
	ui.Show(func() bool { return m.Found.Get() }, func() {
		markdown.Stream(m.Text, m.Done, &sh.md).Style(s.FontSize(16))
	}, func() {
		ui.Text("正在查找相关记忆……").Style(s.FontSize(16), s.TextColor(s.Palette.TextMuted))
	})
}

// segmentText 渲染一段正文。封段后的正文直接显示，还在生成的段走流式动画。
func segmentText(sh *Shell, m Msg, index int) {
	if m.Body == nil {
		return
	}
	ui.Show(func() bool { return m.Found.Get() }, func() {
		markdown.Stream(func() string { return m.Body.text(index) }, func() bool {
			return m.Done.Peek() || m.segmentSealed(index)
		}, &sh.md).Style(s.FontSize(16))
	}, func() {
		ui.Text("正在查找相关记忆……").Style(s.FontSize(16), s.TextColor(s.Palette.TextMuted))
	})
}

// segmentSealed 判断这一段是否已经封段：后面还有别的段就是封段了。
func (m Msg) segmentSealed(index int) bool {
	if m.Segments == nil {
		return false
	}
	segs := m.Segments.Peek()
	for i, sg := range segs {
		if sg.Index == index {
			return i < len(segs)-1
		}
	}
	return false
}

// stepPanelAt 渲染某一段工具卡片：折叠面板里是这一段的步骤。
func stepPanelAt(sh *Shell, m Msg, index int) {
	steps := func() []app.AgentStep {
		if m.Body == nil || m.Steps == nil {
			return nil
		}
		return m.Body.steps(m.Steps.Peek(), index)
	}
	ui.Show(func() bool { return len(steps()) > 0 || m.Complete.Get() }, func() {
		open := ui.NewSignal(false)
		co := ui.CollapsibleBase(open)
		co.Trigger.Label("执行过程").Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center), s.Padding(s.Pad(2, 0)),
			s.Radius(7), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() {
			ui.Text(func() string { return segmentProcessTitle(m, steps()) }).Label("完成状态文案").
				Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
			ui.Icon(func() *ui.SVG {
				if open.Get() {
					return chevronDownIcon
				}
				return chevronRightIcon
			}).Label("展开图标").Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		})
		co.Panel(func(panel ui.Element) {
			panel.Style(s.Gap(8), s.Padding(s.Pad(4, 0, 2, 0)), s.Margin(s.Pad(4, 0, 0, 0)))
			ui.For(steps, func(step app.AgentStep) string { return step.ID }, func(step app.AgentStep) {
				stepRow(sh, m, step)
			})
		})
	})
}

// segmentProcessTitle 是分段面板的标题：用这一段自己的步骤与耗时，不掺整轮的用时。
func segmentProcessTitle(m Msg, steps []app.AgentStep) string {
	if len(steps) == 0 {
		return "执行过程"
	}
	running := false
	for _, step := range steps {
		if step.Status == "running" {
			running = true
			break
		}
	}
	if running {
		return stepPanelTitle(steps)
	}
	title := "执行过程 · " + itoa(len(steps)) + " 步"
	if m.Complete.Get() {
		title = "已完成 · " + itoa(len(steps)) + " 步"
	}
	if d := stepsDuration(steps); d > 0 {
		title += " · 用时 " + formatStepDuration(d)
	}
	return title
}

// replyFooter 在一轮回答完成后显示复制、token、模型与时间；示例回答没有真实完成时隐藏。
func replyFooter(sh *Shell, m Msg) {
	ui.Show(func() bool {
		return m.Complete.Get() && (!m.FinishedAt.Get().IsZero() || m.Usage.Get().Total > 0)
	}, func() {
		copied := ui.NewSignal(false)
		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center), s.Margin(s.Pad(4, 0, 0))).Children(func() {
			ui.ButtonBase().Label("复制回答").Style(s.Gap(4), s.Padding(0), s.BorderWidth(0),
				s.Background(s.Transparent), s.Radius(6), s.Cursor(s.CursorPointer)).OnClick(func() {
				c := ui.Current()
				c.WriteClipboard(m.Text.Peek())
				copied.Set(true)
				c.After(2*time.Second, func() { copied.Set(false) })
			}).Children(func() {
				ui.Icon(replyIcons["copy"]).Label("复制图标").Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if copied.Get() {
						return "已复制"
					}
					return "复制"
				}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			ui.Text(func() string { return "共消耗 " + formatTokenCount(m.Usage.Get().Total) + " tokens" }).
				Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string {
				if model := m.Usage.Get().Model; model != "" {
					return model
				}
				if model := sh.LLMModel.Get(); model != "" {
					return model
				}
				return "未知模型"
			}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string {
				if t := m.FinishedAt.Get(); !t.IsZero() {
					return t.Format("15:04")
				}
				return "--:--"
			}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
	})
}

func formatTokenCount(n int32) string {
	if n <= 0 {
		return "—"
	}
	s := strconv.FormatInt(int64(n), 10)
	if len(s) <= 3 {
		return s
	}
	var out strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(c)
	}
	return out.String()
}

// stepPanel 把完成状态做成可折叠主行，展开后直接是步骤列表。折叠状态属于组件本身，不写回 Msg。
func stepPanel(sh *Shell, m Msg) {
	ui.Show(func() bool { return len(m.Steps.Get()) > 0 || m.Complete.Get() }, func() {
		open := ui.NewSignal(false)
		co := ui.CollapsibleBase(open)
		co.Trigger.Label("执行过程").Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center), s.Padding(s.Pad(2, 0)),
			s.Radius(7), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() {
			ui.Text(func() string { return processTitle(m) }).Label("完成状态文案").
				Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
			ui.Icon(func() *ui.SVG {
				if open.Get() {
					return chevronDownIcon
				}
				return chevronRightIcon
			}).Label("展开图标").Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
		})
		co.Panel(func(panel ui.Element) {
			panel.Style(s.Gap(8), s.Padding(s.Pad(4, 0, 2, 0)), s.Margin(s.Pad(4, 0, 0, 0)))
			ui.For(m.Steps, func(step app.AgentStep) string { return step.ID }, func(step app.AgentStep) {
				stepRow(sh, m, step)
			})
		})
	})
}

// processTitle 把完成时间与步骤数合并成过程入口标题；运行中仍显示当前动作。
func processTitle(m Msg) string {
	steps := m.Steps.Get()
	if len(steps) == 0 {
		if m.Done.Get() && !m.Complete.Get() {
			return "已停止"
		}
		if m.Complete.Get() {
			title := "已完成"
			if m.Elapsed.Get() > 0 {
				title += " " + formatStepDuration(m.Elapsed.Get())
			}
			return title + " · 0 步"
		}
		return "正在查找相关记忆…"
	}
	if !m.Complete.Get() {
		if m.Done.Get() {
			return "已停止 · " + itoa(len(steps)) + " 步"
		}
		return stepPanelTitle(steps)
	}
	title := "已完成"
	elapsed := m.Elapsed.Get()
	if elapsed <= 0 {
		elapsed = stepsDuration(steps)
	}
	if elapsed > 0 {
		title += " " + formatStepDuration(elapsed)
	}
	return title + " · " + itoa(len(steps)) + " 步"
}

func stepPanelTitle(steps []app.AgentStep) string {
	if len(steps) == 0 {
		return "执行过程 · 0 步"
	}
	var running, done int
	runningTitle := ""
	for _, step := range steps {
		switch step.Status {
		case "running":
			running++
			runningTitle = step.Title
		case "ok":
			done++
		}
	}
	if running == 1 {
		title := "正在" + runningTitle + "…"
		if done > 0 {
			title += " · 已完成 " + itoa(done) + " 步"
		}
		return title
	}
	if running > 1 {
		title := "正在同时执行 " + itoa(running) + " 个步骤…"
		if done > 0 {
			title += " · 已完成 " + itoa(done) + " 步"
		}
		return title
	}
	title := "执行过程 · " + itoa(len(steps)) + " 步"
	if total := stepsDuration(steps); total > 0 {
		title += " · 用时 " + formatStepDuration(total)
	}
	return title
}

func stepsDuration(steps []app.AgentStep) time.Duration {
	var total time.Duration
	for _, step := range steps {
		total += step.Duration
	}
	return total
}

func formatStepDuration(d time.Duration) string {
	if d < 10*time.Second {
		return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "s"
	}
	return formatElapsed(d)
}

func stepRow(sh *Shell, m Msg, step app.AgentStep) {
	icon, iconLabel := stepIcon(step)
	color := s.Palette.TextMuted
	if step.Status == "error" {
		color = s.Palette.Danger
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Start), s.Padding(s.Pad(2, 0, 2, 0))).Children(func() {
		ui.Row().Style(s.Width(24), s.Height(24), s.NoShrink(true), s.Radius(7), s.Background(s.Palette.SurfaceHover),
			s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			if step.Status == "running" {
				ui.Spinner().Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.Accent)).Label("步骤进行中")
			} else {
				ui.Icon(icon).Label(iconLabel).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(color))
			}
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.MinHeight(18)).Children(func() {
				ui.Text(step.Title).Style(s.FontSize(12), s.FontWeight(s.Medium), s.NoShrink(true)).Label("步骤名称")
				if step.ArgsText != "" {
					ui.Text(step.ArgsText).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Label("步骤参数")
				} else {
					ui.Spacer().Style(s.Grow(1))
				}
				if step.Duration > 0 {
					ui.Text(formatStepDuration(step.Duration)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).Label("步骤耗时")
				}
			})
			if step.ResultText != "" {
				resultColor := s.Palette.TextMuted
				if step.Status == "error" {
					resultColor = s.Palette.Danger
				}
				ui.Text(step.ResultText).Style(s.FontSize(12), s.TextColor(resultColor), s.SingleLine(true)).Label("步骤结果")
			}
			stepEvidenceCards(sh, m, step.ID)
		}).Selectable().Label("步骤内容")
	})
}

// stepEvidenceCards 把属于这一步的依据卡片放在结果行下面；没有证据时不占位。
func stepEvidenceCards(sh *Shell, m Msg, stepID string) {
	ui.Dynamic(func() {
		items := stepEvidenceItems(m, stepID)
		if len(items) == 0 {
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Margin(s.Pad(6, 0, 0, 0)),
			s.BorderWidth(0, 0, 0, 2), s.BorderColor(s.Palette.Border), s.Padding(s.Pad(0, 0, 0, 9))).
			Label("步骤记忆卡片").Children(func() {
			for _, item := range items {
				e := item
				evidenceCard(sh, e)
			}
		})
	})
}

func evidenceCard(sh *Shell, e app.AgentEvidence) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Padding(s.Pad(7, 9, 7, 9)), s.Radius(9),
		s.Background(s.Palette.SurfaceHover), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Align(s.Center)).Children(func() {
		ui.Dynamic(func() {
			// 缩略图异步解码完成后版本递增，这里让证据卡片换成真实照片。
			sh.ThumbVersion.Get()
			ui.Image(memoryThumb(sh, memoryItem{ID: e.ID, OriginPath: e.Path})).Fit(ui.Cover).
				Label("证据缩略图").Key("evidence-thumb-"+strconv.FormatInt(e.ID, 10)).
				Style(s.Width(56), s.Height(56), s.Radius(7), s.NoShrink(true))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.MinWidth(0)).Children(func() {
			ui.Icon(evidenceIcons["photo"]).Label("记忆图标").
				Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
			ui.Text(func() string {
				if strings.TrimSpace(e.Caption) != "" {
					return e.Caption
				}
				return "照片 " + strconv.FormatInt(e.ID, 10)
			}).Style(s.FontSize(13), s.LineHeight(1.4), s.Grow(1), s.MinWidth(0), s.MaxLines(2)).
				Label("证据描述").TooltipTruncated()
		})
	})
}

// stepIcon 按工具语义选图标；失败与中断不用工具图标，避免把错误状态藏起来。
func stepIcon(step app.AgentStep) (*ui.SVG, string) {
	switch step.Status {
	case "error":
		return stepIcons["error"], "步骤失败图标"
	case "interrupted":
		return stepIcons["stop"], "步骤中断图标"
	}
	switch step.Name {
	case "search_photos", "query_people":
		return stepIcons["search"], "检索图标"
	case "write_file":
		return stepIcons["write"], "写文件图标"
	case "load_artifacts":
		return stepIcons["file"], "文件图标"
	case "create_import_task", "get_import_task", "list_import_tasks", "cancel_import_task", "retry_import_task":
		return stepIcons["task"], "任务图标"
	}
	return stepIcons["check"], "步骤完成图标"
}

// artifactCards 在 Done 后整区出现；卡片只展示元数据，不提供导出或打开按钮。
func artifactCards(sh *Shell, m Msg) {
	ui.Show(func() bool { return m.Done.Get() && len(m.Artifacts.Get()) > 0 }, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Margin(s.Pad(4, 0, 0))).Children(func() {
			ui.Text("生成物").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			ui.For(m.Artifacts, func(a app.AgentArtifact) string { return a.FileName }, func(a app.AgentArtifact) {
				artifactCard(sh, m, a)
			})
		})
	})
}

func artifactCard(sh *Shell, m Msg, a app.AgentArtifact) {
	zoom := ui.NewSignal(false)
	key := artifactKey(m.ConvID, a)
	ui.Row().Label("生成物卡片："+a.FileName).Style(s.Width(s.Fill), s.Gap(10), s.Padding(8), s.Radius(10),
		s.Background(s.Palette.Surface), s.Align(s.Center)).Children(func() {
		ui.Dynamic(func() {
			sh.ArtifactVersion.Get()
			bitmap := sh.artifactThumbs[key]
			if a.Missing {
				ui.Text("文件已丢失").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Width(96))
				return
			}
			if bitmap == nil {
				// 文本等非图片生成物没有缩略图：直接显示文件图标，避免“预览加载中”永久停留。
				ui.Row().Label("生成物文件图标："+a.FileName).Style(
					s.Width(96), s.Height(64), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				).Children(func() {
					ui.Icon(stepIcons["file"]).Style(s.Width(28), s.Height(28), s.TextColor(s.Palette.TextMuted))
				})
				return
			}
			ui.Image(bitmap).Fit(ui.Cover).Label("生成物缩略图").Style(
				s.Width(func() s.Length {
					if zoom.Get() {
						return 480
					}
					return 96
				}),
				s.Height(func() s.Length {
					if zoom.Get() {
						return 320
					}
					return 64
				}),
				s.Radius(6), s.NoShrink(true), s.Cursor(s.CursorPointer),
			).OnClick(func() { zoom.Set(!zoom.Peek()) })
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(a.FileName).Style(s.FontSize(13), s.FontWeight(s.Medium))
			full := shortPath(a.Path)
			ui.Text(truncate(full, 40)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).
				Label("生成物路径：" + a.FileName).Tooltip(full)
		})
	})
}

func itoa(n int) string { return strconv.Itoa(n) }

// newMsgID 为新消息分配稳定的界面主键；落库后的历史消息使用事件 UUID。
func newMsgID() string {
	id, err := idutil.NewUUIDv7()
	if err != nil {
		return "tmp-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return id
}

// formatElapsed 把回复用时写成 WorkBuddy 那种简短的秒数。
func formatElapsed(d time.Duration) string {
	if d < time.Second {
		return "<1s"
	}
	secs := int(d.Seconds())
	if secs < 60 {
		return strconv.Itoa(secs) + "s"
	}
	return strconv.Itoa(secs/60) + "m" + strconv.Itoa(secs%60) + "s"
}

// finishAnswer 在回复完成时记下实际用时；停止生成的消息不写，避免出现“已完成”。
func finishAnswer(m Msg) {
	if m.StartedAt.IsZero() || m.Elapsed == nil || m.Elapsed.Peek() > 0 {
		return
	}
	m.Elapsed.Set(time.Since(m.StartedAt))
}

// ---------- 输入区 ----------

func composer(sh *Shell, feed *ui.Element) {
	ui.Row().Label("聊天输入框").Style(s.Width(s.Fill), s.MaxWidth(720), s.Margin(16, s.AutoMargin, 40, s.AutoMargin), s.Gap(10), s.Align(s.Center),
		s.Padding(s.Pad(14, 16, 14, 18)), s.MinHeight(56), s.Radius(14), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.TextArea(sh.Draft).Placeholder("问点什么……").Lines(1, 6).Label("问点什么").Key("draft").
			OnKey(func(e ui.KeyEvent) bool {
				// Enter 发送，Shift+Enter 换行。输入法组字时的按键先交给输入法，不会走到这里。
				if e.Key == ui.KeyEnter && e.Mods&ui.Shift == 0 {
					sh.Send(feed)
					return true
				}
				return false
			}).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Padding(s.Pad(4, 0)), s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(17))
		ui.Show(sh.Streaming, func() {
			ui.Button("■").Key("stop").Label("停止生成").Style(composerBtn, s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text),
				s.Hover(s.Background(s.Palette.SurfaceHover))).OnClick(func() { sh.Stop() })
		}, func() {
			ui.PrimaryButton("↵").Key("send").Label("发送").Style(composerBtn).
				OnClick(func() { sh.Send(feed) })
		})
	})
}

var (
	// composerBtn 只用于对话输入区；背景与交互色由 ui.PrimaryButton / 停止按钮自己提供，
	// 避免悬停时被基础按钮样式改成灰色。
	composerBtn = s.Of(s.Width(40), s.Height(40), s.NoShrink(true), s.Radius(10), s.Padding(s.Pad(0)), s.FontSize(18), s.FontWeight(s.Bold))
)

// Send 发送输入框里的文字。接入了服务时用真实检索；否则保留示例的模拟回答。
func (sh *Shell) Send(feed *ui.Element) {
	q := strings.TrimSpace(sh.Draft.Peek())
	if q == "" || sh.Streaming.Peek() {
		return
	}
	c := ui.Current()
	real := sh.Svc != nil
	a := answer{}
	if !real {
		a = answerFor(q)
	}
	sh.Draft.Set("")
	if current(sh) == nil {
		nv := sh.newLocalConv(q)
		// Set 一份新的切片，不在原切片上原地修改。
		sh.Convs.Set(append([]Conv{nv}, sh.Convs.Peek()...))
		sh.Conv.Set(nv.ID)
	}
	conv := current(sh)
	// 接入 Runner 的新会话要等摘要/兜底标题定稿后由 adoptConversation 一次性写入，
	// 中间不闪现原始问句；降级路径没有这一步，仍立刻用原句作标题。
	deferTitle := real && sh.Runner != nil && conv.ID == draftConvID
	if conv.Title == "新对话" && !deferTitle {
		sh.renameConversation(conv.ID, q)
	}
	ask := Msg{ID: newMsgID(), User: true, Text: ui.NewSignal(q), CreatedAt: time.Now()}
	// 真实回复的步骤、依据与生成物由 Runner.Stream 的载荷逐步写入；示例回复在这里就带齐样例步骤。
	reply := Msg{
		ID: newMsgID(), ConvID: conv.ID, Text: ui.NewSignal(""), Found: ui.NewSignal(false),
		Done: ui.NewSignal(false), Complete: ui.NewSignal(false), Real: real,
		Segments: ui.NewSignalFunc([]MsgSegment(nil), sameSegments), Body: newMsgBody(),
		StartedAt: time.Now(), Elapsed: ui.NewSignal(time.Duration(0)),
	}
	evidence := 0
	steps := []app.AgentStep(nil)
	if !real {
		steps, evidence = a.Steps, a.Evidence
	}
	reply.Steps = ui.NewSignalFunc(steps, sameSteps)
	reply.EvidenceSig = ui.NewSignal(evidence)
	reply.EvidenceItems = ui.NewSignalFunc([]app.AgentEvidence(nil), sameEvidence)
	reply.StepEvidence = ui.NewSignalFunc([]stepEvidenceGroup(nil), sameStepEvidence)
	reply.Artifacts = ui.NewSignalFunc([]app.AgentArtifact(nil), sameArtifacts)
	reply.Usage = ui.NewSignal(app.TokenUsage{Model: sh.LLMModel.Peek()})
	reply.FinishedAt = ui.NewSignal(time.Time{})
	conv.Msgs.Update(func(ms []Msg) []Msg { return append(slices.Clone(ms), ask, reply) })
	sh.Streaming.Set(true)
	if real {
		sh.realAnswer(c, reply, q, feed, conv.ID)
	} else {
		sh.answer(c, reply, a, feed)
	}
}

// Stop 结束正在生成的回答。
func (sh *Shell) Stop() {
	if sh.searchCancel != nil {
		sh.searchCancel()
		sh.searchCancel = nil
	}
	for _, cv := range sh.Convs.Peek() {
		for _, m := range cv.Msgs.Peek() {
			if !m.User && !m.Done.Peek() {
				m.Found.Set(true)
				m.Done.Set(true)
			}
		}
	}
	sh.Streaming.Set(false)
}

// answer 模拟 Agent 的回答：先检索，再逐字输出。真实实现里这些更新来自 Agent 的流式事件。
//
// 用窗口的定时器（Context.After）推进，而不是 goroutine 加 time.Sleep：回调在主线程运行，
// 可以直接写信号；窗口关闭后定时器随之取消；测试里可以用 Tester.Advance 推进时间。
func (sh *Shell) answer(c *ui.Context, m Msg, a answer, feed *ui.Element) {
	step := func(d time.Duration, fn func()) {
		c.After(d, func() {
			fn()
			feed.ScrollTo(0, 1e6) // 滚到底部，显示最新的内容
		})
	}
	runes := []rune(a.Text)
	var next func(i int)
	next = func(i int) {
		if m.Done.Peek() {
			return
		}
		if i == len(runes) {
			m.Done.Set(true)
			m.Complete.Set(true)
			if m.FinishedAt != nil {
				m.FinishedAt.Set(time.Now())
			}
			finishAnswer(m)
			sh.Streaming.Set(false)
			return
		}
		r := runes[i]
		m.Text.Update(func(t string) string { return t + string(r) })
		step(24*time.Millisecond, func() { next(i + 1) })
	}
	step(900*time.Millisecond, func() { m.Found.Set(true) })
	step(924*time.Millisecond, func() { next(0) })
}

// ---------- 示例缩略图 ----------
// 真实实现里是记忆的照片；这里用渐变色块代替。

var thumbs []*ui.Bitmap

func init() {
	pairs := [][2]string{{"#f6c177", "#e8734a"}, {"#9fd3e6", "#3f8fbf"}, {"#c8e6a0", "#5f9e52"}, {"#e9e2d0", "#a99b7f"}, {"#d9c2f0", "#7f63b8"}, {"#f7d6d0", "#c96f6a"}, {"#f3e6b8", "#b89a3c"}, {"#cfe8e3", "#4f9a8c"}}
	for _, p := range pairs {
		img := image.NewRGBA(image.Rect(0, 0, 112, 112))
		for y := 0; y < 112; y++ {
			for x := 0; x < 112; x++ {
				t := float64(x+y) / 223
				img.Set(x, y, mix(s.Hex(p[0]), s.Hex(p[1]), t))
			}
		}
		thumbs = append(thumbs, ui.NewBitmap(img))
	}
}

func mix(a, b s.Color, t float64) color.RGBA {
	return color.RGBA{
		uint8(float64(a.R)*(1-t) + float64(b.R)*t),
		uint8(float64(a.G)*(1-t) + float64(b.G)*t),
		uint8(float64(a.B)*(1-t) + float64(b.B)*t),
		255,
	}
}
