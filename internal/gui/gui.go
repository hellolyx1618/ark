// Package gui 是 Ark 的原生界面：用 MyGo 的原生 UI 以纯 Go 绘制，没有网页和前端工具链。
//
// 导入页已经接入 internal/app 的真实服务：选择的照片由本地模型服务加工成记忆并写入记忆库。
// 对话页在接入服务时调用 Agent Runner，通过进程内回调流式更新回复；无服务时保留示例数据。
package gui

import (
	"context"
	"image"
	"image/color"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"ark/internal/agent"
	"ark/internal/app"
	"ark/internal/idutil"
	"ark/internal/llm"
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
	navOn    = s.LightDark(s.Hex("#ffffff"), s.Hex("#22262e"))
	userText = s.LightDark(s.Hex("#ffffff"), s.Hex("#1a1d23"))
)

// ---------- 状态 ----------

// Msg 是对话中的一条消息。AI 的回复由 Text 逐步追加而成。
type Msg struct {
	ID            string
	User          bool
	Text          *ui.Signal[string]
	Found         *ui.Signal[bool] // 检索完成，可以显示检索过程
	Done          *ui.Signal[bool] // 回复不再变化：完整生成，或被用户停止
	Complete      *ui.Signal[bool] // 完整生成，可以显示检索过程与依据
	Open          *ui.Signal[bool] // 检索过程是否展开
	Tools         []string
	EvidenceSig   *ui.Signal[int]                 // 依据的条数；检索完成后才写入
	EvidenceItems *ui.Signal[[]app.AgentEvidence] // 依据详情：缩略图路径与照片描述
	Real          bool                            // true 表示真实检索的结果，不是模拟回答
	StartedAt     time.Time                       // 本轮回复开始时间，用于计算用时
	Elapsed       *ui.Signal[time.Duration]       // 回复完成的实际用时
}

func sameEvidence(a, b []app.AgentEvidence) bool { return slices.Equal(a, b) }

// Conv 是一次会话。ID 是 ADK session.Service 生成的 UUID 字符串，草稿会话为空串。
type Conv struct {
	ID    string
	Title string
	Group string // "最近" 或 "旧一些"
	Msgs  *ui.Signal[[]Msg]
}

// Shell 是应用外壳的状态。
type Shell struct {
	Page           *ui.Signal[string] // chat | memories | people | import | settings
	Conv           *ui.Signal[string] // 当前会话 UUID；空串表示尚未落库的新对话
	Convs          *ui.Signal[[]Conv]
	ShowAllConvs   *ui.Signal[bool]
	VisibleConvs   *ui.Memo[[]Conv]
	RenamingConvID *ui.Signal[string]
	RenameDraft    *ui.Signal[string]
	Draft          *ui.Signal[string]
	Streaming      *ui.Signal[bool]
	md             markdown.Options

	Svc    *app.Service  // 真实服务；为 nil 表示界面没有接入服务，只能浏览示例数据
	Runner *agent.Runner // 对话运行器；为 nil 时对话页走示例模拟

	// 设置页状态。密钥只写本机 SQLite，默认供应商为 DeepSeek。
	LLMProvider    *ui.Signal[string]
	LLMAPIKey      *ui.Signal[string]
	LLMBaseURL     *ui.Signal[string]
	LLMModel       *ui.Signal[string]
	SettingsStatus *ui.Signal[string]

	// 记忆页状态。MemoryItems 由后台读取记忆库后填入；筛选条件写信号，视图按信号重画。
	MemoryItems  *ui.Signal[[]memoryItem]
	MemoryView   *ui.Signal[string] // timeline | map
	MemoryYear   *ui.Signal[string]
	MemoryPlace  *ui.Signal[string]
	MemoryPerson *ui.Signal[string]
	MemoryType   *ui.Signal[string]
	MemoryQuery  *ui.Signal[string]
	ThumbVersion *ui.Signal[int] // 照片缩略图加载完成后递增，触发时间轴重画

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

	// 以下字段只在主线程读写，不需要信号。
	importSubscribed bool                  // 已经订阅 Service 的任务事件
	checking         bool                  // 正在后台探测本地服务
	picking          bool                  // 文件选择框已经打开，还没有返回
	searchCancel     context.CancelFunc    // 正在进行的问句检索，取消它时不再更新那条回复
	photoThumbs      map[string]*ui.Bitmap // 按源文件路径缓存的照片缩略图
	thumbLoading     map[string]bool       // 正在加载的路径，避免重复启动
	thumbSem         chan struct{}         // 限制同时解码的照片数
}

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

// New 创建外壳的状态，并装入示例会话。svc 是应用服务，可以为 nil。
//
// 信号应当在创建时就带着初值，不要在视图构建的过程中再写入：MyGo 会在运行时报告这种写法。
func New(svc *app.Service) *Shell {
	// 记忆条数与任务列表在创建信号时就带上初值；之后再按 Service 事件更新。
	ctx := context.Background()
	var memories int64
	var tasks []app.ImportTask
	defaults := llm.NewRegistry().Default()
	provider, apiKey, baseURL, model := string(defaults.ID), "", defaults.DefaultBaseURL, defaults.DefaultModel
	if svc != nil {
		memories = svc.MemoryCount()
		tasks, _ = svc.ListImportTasks(ctx, 0)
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
	sh := &Shell{
		Page:             ui.NewSignal("chat"),
		Conv:             ui.NewSignal(convState.active),
		Convs:            ui.NewSignalFunc(convState.convs, nil),
		ShowAllConvs:     ui.NewSignal(false),
		RenamingConvID:   ui.NewSignal(""),
		RenameDraft:      ui.NewSignal(""),
		Draft:            ui.NewSignal(""),
		Streaming:        ui.NewSignal(false),
		md:               markdown.Options{Theme: markdown.DefaultTheme(Theme(false))},
		Svc:              svc,
		LLMProvider:      ui.NewSignal(provider),
		LLMAPIKey:        ui.NewSignal(apiKey),
		LLMBaseURL:       ui.NewSignal(baseURL),
		LLMModel:         ui.NewSignal(model),
		SettingsStatus:   ui.NewSignal(""),
		MemoryItems:      ui.NewSignalFunc([]memoryItem(nil), sameMemoryItems),
		MemoryView:       ui.NewSignal("timeline"),
		MemoryYear:       ui.NewSignal("全部"),
		MemoryPlace:      ui.NewSignal("全部"),
		MemoryPerson:     ui.NewSignal("全部"),
		MemoryType:       ui.NewSignal("全部"),
		MemoryQuery:      ui.NewSignal(""),
		ThumbVersion:     ui.NewSignal(0),
		People:           ui.NewSignalFunc([]personItem(nil), samePeople),
		PeopleQuery:      ui.NewSignal(""),
		PeopleEditing:    ui.NewSignal(int64(0)),
		PeopleDraft:      ui.NewSignal(""),
		PeopleMerging:    ui.NewSignal(false),
		PeopleSelected:   ui.NewSignalFunc([]int64(nil), sameIDs),
		PeopleClustering: ui.NewSignal(false),
		PeopleError:      ui.NewSignal(""),
		PeopleNotice:     ui.NewSignal(""),
		Sidecar:          ui.NewSignal(false),
		Memories:         ui.NewSignal(memories),
		ImportTasks:      ui.NewSignalFunc(tasks, sameImportTasks),
		ImportItems:      ui.NewSignalFunc([]app.ImportTaskItem(nil), sameImportItems),
		ActiveTaskID:     ui.NewSignal(activeTaskID),
		ImportTab:        ui.NewSignal("active"),
		ImportShowAll:    ui.NewSignal(false),
		SelectedPaths:    ui.NewSignalFunc([]string(nil), nil),
		ImportError:      ui.NewSignal(""),
		PickPhotos:       pickPhotos,
		PickFolders:      pickFolders,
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
	sh.thumbSem = make(chan struct{}, 4)
	return sh
}

func sampleConversations() []Conv {
	conv := func(id, title, group string, questions []string) Conv {
		var msgs []Msg
		for i, q := range questions {
			a := answerFor(q)
			msgs = append(msgs, Msg{ID: id + "-user-" + strconv.Itoa(i), User: true, Text: ui.NewSignal(q)})
			msgs = append(msgs, Msg{ID: id + "-assistant-" + strconv.Itoa(i), Text: ui.NewSignal(a.Text), Found: ui.NewSignal(true), Done: ui.NewSignal(true), Complete: ui.NewSignal(true), Open: ui.NewSignal(false), Tools: a.Tools, EvidenceSig: ui.NewSignal(a.Evidence), EvidenceItems: ui.NewSignalFunc([]app.AgentEvidence(nil), sameEvidence), Elapsed: ui.NewSignal(time.Duration(0))})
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
	Tools    []string
	Evidence int
}

var answers = []struct {
	test string
	answer
}{
	{"去过", answer{"你一共去过 8 个城市。最难忘的应该是 **2023 年 7 月的青岛**，你和妈妈在海边看了日落，第二天还一起去了栈桥。", []string{"地点", "时间线", "人物"}, 12}},
	{"妈妈", answer{"你和妈妈的合照共有 347 张。最近的一组是 2023 年 7 月 14 日在青岛栈桥拍的，一共 24 张。", []string{"人物", "类型"}, 6}},
	{"吃了什么", answer{"那天你们在栈桥附近的一家小馆吃了海鲜饺子和辣炒蛤蜊，日记里写着这是这次旅行最好吃的一顿。", []string{"语义检索", "时间线"}, 3}},
}
var fallback = answer{"我在你的记忆里找到了一些相关的内容，整理在下方。点开任意一张缩略图可以查看这条记忆的详情。", []string{"语义检索", "时间线"}, 4}

func answerFor(q string) answer {
	for _, a := range answers {
		if strings.Contains(q, a.test) {
			return a.answer
		}
	}
	return fallback
}

// View 是主窗口的视图。svc 与 runner 可以为 nil；为 nil 时保留示例数据与模拟回复。
func View(svc *app.Service, runner *agent.Runner) {
	sh := New(svc)
	sh.Runner = runner
	c := ui.Current()
	c.SetThemes(Theme(false), Theme(true))
	root(sh)
	sh.checkSidecar()
}

func root(sh *Shell) {
	sh.startImportEvents()
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		sidebar(sh)
		// 高度必须显式撑满：只写 Grow 的话，这一列的高度按内容计算，会被最外层的行垂直居中。
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(pageBG)).Children(func() {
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
	})
}

// ---------- 侧栏 ----------

func sidebar(sh *Shell) {
	ui.Column().Style(s.Width(220), s.NoShrink(true), s.Height(s.Fill), s.Padding(s.Pad(14, 10, 10)), s.Gap(2)).Children(func() {
		ui.Text("Ark").Style(s.FontSize(17), s.FontWeight(s.Bold), s.Padding(s.Pad(0, 10)), s.Margin(s.Pad(0, 0, 12)))
		ui.Button("＋ 新对话").Key("new-chat").Style(sideBtn).OnClick(func() { sh.startNewChat(); sh.Page.Set("chat") })
		ui.Spacer().Style(s.Height(10))
		for _, n := range nav {
			n := n
			selected := func() bool { return sh.Page.Get() == n.ID }
			ui.ButtonBase().Label(n.Label).Key("nav-"+n.ID).Style(navItem, s.Background(func() s.Color {
				if selected() {
					return navOn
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
				})).OnClick(func() {
				sh.Conv.Set(c.ID)
				sh.Page.Set("chat")
			}).Children(func() {
				ui.Show(func() bool { return c.ID == draftConvID || sh.RenamingConvID.Get() != c.ID }, func() {
					ui.ButtonBase().Label(c.Title).Key("conv-"+c.ID).Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Start), s.Background(s.Transparent), s.BorderWidth(0)).OnClick(func() {
						sh.Conv.Set(c.ID)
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
	sideBtn  = s.Of(s.Width(s.Fill), s.Justify(s.Start), s.Padding(s.Pad(7, 10)), s.Radius(8))
	navItem  = s.Of(s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Gap(8), s.Padding(s.Pad(6, 10)), s.Radius(8), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.LightDark(s.Hex("#e2e5ea"), s.Hex("#1c2028")))))
	convItem = s.Of(s.Width(s.Fill), s.MinWidth(0), s.Justify(s.Start), s.Padding(s.Pad(5, 10)), s.Radius(8), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.LightDark(s.Hex("#e2e5ea"), s.Hex("#1c2028")))))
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

func settingsPage(sh *Shell) {
	field := func(label string, value *ui.Signal[string], placeholder string) {
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium))
			ui.TextInput(value).Placeholder(placeholder).Key("settings-"+label).Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Background(s.Palette.Surface), s.Radius(8))
		})
	}
	ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text("设置").Style(s.FontSize(20), s.FontWeight(s.Medium))
		})
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MaxWidth(560), s.Padding(s.Pad(20)), s.Gap(14)).Children(func() {
			ui.Text("对话模型").Style(s.FontSize(15), s.FontWeight(s.Semibold))
			ui.Text("默认使用 DeepSeek；密钥只保存在本机数据库，不会随代码提交。").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			field("供应商", sh.LLMProvider, "deepseek")
			field("模型", sh.LLMModel, "deepseek-v4-flash")
			field("接口地址", sh.LLMBaseURL, "https://api.deepseek.com")
			field("API Key", sh.LLMAPIKey, "sk-...")
			ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Button("保存").Key("settings-save").Style(sendBtn).OnClick(func() {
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
				ui.Text(sh.SettingsStatus).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
		})
	})
}

func chat(sh *Shell) {
	var feed ui.Element
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(12, 20)), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Text(func() string {
				if c := current(sh); c != nil {
					return c.Title
				}
				return "新对话"
			}).Style(s.FontSize(14), s.FontWeight(s.Semibold))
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
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
					ui.Text(m.Text).Style(s.FontSize(16), s.LineHeight(1.5), s.MaxWidth(s.Percent(78)), s.Padding(s.Pad(8, 12)),
						s.Radius(14, 14, 4, 14), s.Background(s.Palette.Accent), s.TextColor(userText), s.SelectionColor(s.LightDark(s.Hex("#ffffff66"), s.Hex("#00000055")))).Selectable()
				})
				return
			}
			aiMessage(sh, m)
		})
	})
}

func aiMessage(sh *Shell, m Msg) {
	ui.Column().Style(s.Gap(6)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("A").Style(s.Width(24), s.Height(24), s.TextAlign(s.Center), s.LineHeight(24.0/12.0), s.FontSize(12), s.FontWeight(s.Bold),
				s.Radius(7), s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText)).Label("Ark 头像")
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.Text("Ark").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text)).Label("回复作者 Ark")
				ui.Show(func() bool { return m.Real && m.Complete.Get() && m.Elapsed.Get() > 0 }, func() {
					ui.Text(func() string { return "已完成 " + formatElapsed(m.Elapsed.Get()) }).
						Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)).
						Label("已完成用时")
				})
			})
		})
		ui.Show(func() bool { return m.Found.Get() }, func() {
			markdown.Stream(m.Text, m.Done, &sh.md).Style(s.FontSize(16))
		}, func() {
			ui.Text("正在查找相关记忆……").Style(s.FontSize(16), s.TextColor(s.Palette.TextMuted))
		})
		ui.Show(m.Complete, func() {
			toolLabel := "查了 " + itoa(len(m.Tools)) + " 次：" + strings.Join(m.Tools, "、")
			co := ui.CollapsibleBase(m.Open)
			co.Trigger.Label(toolLabel).Style(s.Direction(s.Horizontal), s.Gap(6), s.Align(s.Center), s.Padding(0),
				s.Radius(6), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() {
				ui.Text(toolLabel).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if m.Open.Get() {
						return "⌄"
					}
					return "›"
				}).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
			})
			co.Panel(func(panel ui.Element) {
				panel.Style(s.Gap(4), s.Padding(s.Pad(2, 0, 2, 0)))
				for range m.Tools {
					ui.Text(func() string { return "按相关度检索记忆，返回 " + itoa(m.EvidenceSig.Get()) + " 条" }).
						Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Margin(s.Pad(4, 0, 0))).Children(func() {
				ui.Text(func() string { return "依据 · " + itoa(m.EvidenceSig.Get()) + " 条记忆" }).
					Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
				ui.Show(func() bool { return !m.Real }, func() {
					// 记忆列表页还是占位，示例回答里的“查看全部”暂时只适用于演示数据。
					ui.Link("查看全部", "").OnClick(func() { sh.Page.Set("memories") }).Style(s.FontSize(12))
				})
			})
			ui.Show(func() bool { return len(m.EvidenceItems.Get()) > 0 }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					ui.For(m.EvidenceItems, func(e app.AgentEvidence) string {
						if e.ID != 0 {
							return strconv.FormatInt(e.ID, 10)
						}
						return e.Path
					}, func(e app.AgentEvidence) {
						ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Padding(8), s.Radius(10),
							s.Background(s.Palette.Surface), s.Align(s.Center)).Children(func() {
							ui.Dynamic(func() {
								// 缩略图异步解码完成后版本递增，这里让证据卡片换成真实照片。
								sh.ThumbVersion.Get()
								ui.Image(memoryThumb(sh, memoryItem{ID: e.ID, OriginPath: e.Path})).Fit(ui.Cover).
									Label("证据缩略图").Key("evidence-thumb-"+strconv.FormatInt(e.ID, 10)).
									Style(s.Width(64), s.Height(64), s.Radius(6), s.NoShrink(true))
							})
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
								ui.Text(func() string {
									if strings.TrimSpace(e.Caption) != "" {
										return e.Caption
									}
									return "照片 " + strconv.FormatInt(e.ID, 10)
								}).Style(s.FontSize(13), s.LineHeight(1.4))
							})
						})
					})
				})
			})
			ui.Show(func() bool { return !m.Real && len(m.EvidenceItems.Get()) == 0 }, func() {
				ui.Row().Style(s.Gap(6)).Children(func() {
					// 示例回答没有真实依据时仍保留占位缩略图。
					for i := 0; i < 8; i++ {
						i := i
						ui.Show(func() bool { return i < m.EvidenceSig.Get() }, func() {
							ui.Image(thumbs[i%len(thumbs)]).Style(s.Width(56), s.Height(56), s.Radius(6), s.Cursor(s.CursorPointer))
						})
					}
				})
			})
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
	sendBtn = s.Of(s.Width(30), s.Height(30), s.NoShrink(true), s.Radius(8), s.Padding(s.Pad(0)), s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText), s.FontWeight(s.Bold))
	// composerBtn 只用于对话输入区；设置页的“保存”沿用较小的 sendBtn。
	// 背景与交互色由 ui.PrimaryButton / 停止按钮自己提供，避免悬停时被基础按钮样式改成灰色。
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
	ask := Msg{ID: newMsgID(), User: true, Text: ui.NewSignal(q)}
	// 检索次数与依据条数在创建时就是已知的，只是等回答完成（Done）后才显示。
	reply := Msg{
		ID: newMsgID(), Text: ui.NewSignal(""), Found: ui.NewSignal(false), Done: ui.NewSignal(false),
		Complete: ui.NewSignal(false), Open: ui.NewSignal(false), Real: real,
		StartedAt: time.Now(), Elapsed: ui.NewSignal(time.Duration(0)),
	}
	evidence := 0
	if real {
		reply.Tools = []string{"语义检索"}
	} else {
		reply.Tools, evidence = a.Tools, a.Evidence
	}
	reply.EvidenceSig = ui.NewSignal(evidence)
	reply.EvidenceItems = ui.NewSignalFunc([]app.AgentEvidence(nil), sameEvidence)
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
