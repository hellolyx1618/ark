// Package settings 是设置模块：对话模型、本地模型、助手人设、记忆与图像生成。
//
// 模块自包含「模型 + 视图」：Model 持有自己的信号与后台刷新入口，View 只读 Model。
// 它不持有其它模块的引用：本地服务就绪信号由组装方注入，模型名信号由 app 读走给对话模块。
package settings

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/imagegen"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/mcp"
	"github.com/hellolyx1618/ark/internal/memory"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/skill"
)

const (
	fullRefreshInterval       = time.Second
	jobRefreshInterval        = 200 * time.Millisecond
	extensionsRefreshInterval = 2 * time.Second
	connectionCheckTimeout    = 15 * time.Second
)

// Model 是设置模块的状态。app 持有它并把 View 接到路由上。
type Model struct {
	settings     *service.SettingsService
	local        *service.LocalModelService
	contextFiles *contextfiles.Store
	registry     *llm.Registry
	skills       *skill.Service
	mcp          *mcp.Manager
	skillTools   skill.ToolProvider
	mcpPath      string
	skillsDir    string

	// Sidecar 是本地服务是否就绪的共享信号：本模块与导入模块都会写它，由组装方创建后注入。
	Sidecar *ui.Signal[bool]

	Provider      *ui.Signal[string]
	APIKey        *ui.Signal[string]
	BaseURL       *ui.Signal[string]
	Model         *ui.Signal[string]
	Name          *ui.Signal[string]
	ContextWindow *ui.Signal[string]
	Status        *ui.Signal[string]
	Tab           *ui.Signal[int] // 顺序与 settingsSections 中启用的分区一致；图像生成分区仅在 imagegen.Enabled 时存在

	Connections       *ui.Signal[[]llm.Connection] // 全部已保存的连接
	ActiveConnection  *ui.Signal[string]           // 当前生效连接的 ID
	EditingConnection *ui.Signal[string]           // 编辑区正在编辑的连接 ID
	ActiveProvider    *ui.Signal[string]           // 当前生效连接的供应商，用于对话用量展示
	ActiveModel       *ui.Signal[string]           // 当前生效连接的模型，用于对话用量展示

	ConvCheck  *ui.Signal[ConnectionCheck] // 最近一次“测试连接”及其对应的草稿指纹
	ConvSaved  *ui.Signal[string]          // 已保存配置的指纹，用来判断是否有未保存改动
	ConvSaving *ui.Signal[bool]

	ImageProvider *ui.Signal[string]
	ImageAPIKey   *ui.Signal[string]
	ImageBaseURL  *ui.Signal[string]
	ImageModel    *ui.Signal[string]
	ImageStatus   *ui.Signal[string]
	ImageCheck    *ui.Signal[ConnectionCheck]
	ImageSaved    *ui.Signal[string]
	ImageSaving   *ui.Signal[bool]
	Identity      *ui.Signal[string]
	Soul          *ui.Signal[string]
	PersonalMsg   *ui.Signal[string]
	Memory        *memory.Model

	LocalModels   *ui.Signal[[]service.LocalModelView]
	LocalOp       *ui.Signal[LocalModelOp]
	ServiceState  *ui.Signal[sidecar.State]
	ServiceError  *ui.Signal[string]
	MemoryStats   *ui.Signal[sidecar.MemoryStats]
	DownloadJobs  *ui.Signal[map[string]service.LocalDownloadJob]
	EndpointMode  *ui.Signal[string]
	EndpointValue *ui.Signal[string]
	EndpointMsg   *ui.Signal[string]
	Skills        *ui.Signal[[]skill.View]
	SkillsErr     *ui.Signal[string]
	MCP           *ui.Signal[[]mcp.ServerView]
	MCPErr        *ui.Signal[string]
	// ExtTab 是设置 → 扩展里当前打开的子页：0 技能，1 MCP 服务。
	ExtTab *ui.Signal[int]
	// ExtRefreshing 表示“重新扫描 / 刷新状态”正在后台执行，用于禁用按钮并显示进度。
	ExtRefreshing *ui.Signal[bool]
	// MCPToolsExpanded 记录哪些 MCP 服务的工具列表被手动展开；工具过多时默认折叠。
	MCPToolsExpanded *ui.Signal[map[string]bool]
	// PickSkillFolder 是“添加技能”的文件夹选择器；测试可替换。
	PickSkillFolder func() (string, error)

	// MCP 服务表单。MCPFormEditID 为空表示新增，否则表示编辑对应 server。
	MCPDialogOpen       *ui.Signal[bool]
	MCPFormEditID       *ui.Signal[string]
	MCPFormID           *ui.Signal[string]
	MCPFormName         *ui.Signal[string]
	MCPFormTransport    *ui.Signal[int] // 0 stdio，1 http
	MCPFormCommand      *ui.Signal[string]
	MCPFormArgs         *ui.Signal[string]
	MCPFormEnv          *ui.Signal[string]
	MCPFormURL          *ui.Signal[string]
	MCPFormHeaders      *ui.Signal[string]
	MCPFormOAuth        *ui.Signal[bool]   // HTTP OAuth 2.1 授权
	MCPFormClientID     *ui.Signal[string] // 预注册 OAuth client_id；留空走 DCR
	MCPFormClientSecret *ui.Signal[string] // 预注册 OAuth client_secret
	MCPFormRedirectURI  *ui.Signal[string] // 预注册 OAuth 固定回调，留空用默认
	MCPFormEnabled      *ui.Signal[bool]
	MCPFormErr          *ui.Signal[string]
	MCPFileOpen         *ui.Signal[bool]
	MCPFileText         *ui.Signal[string]
	MCPFileErr          *ui.Signal[string]

	// skipProviderPreset 记录刚刚载入连接的供应商，让切换供应商时带出
	// 预设模型与地址的监听跳过这一次载入。只在界面线程读写。
	skipProviderPreset string
}

// Deps 是设置模块的全部依赖。Settings、Local 与 Personal 都可以为 nil：
// 没有服务时对应设置不落库，没有人设目录时助手人设页不可用。
type Deps struct {
	Settings   *service.SettingsService
	Local      *service.LocalModelService
	Personal   *contextfiles.Store
	Sidecar    *ui.Signal[bool]
	Skills     *skill.Service
	MCP        *mcp.Manager
	SkillTools skill.ToolProvider
	MCPPath    string
	SkillsDir  string
}

// NewModel 创建设置模块。sidecar 是 app 持有的共享就绪信号。
func NewModel(deps Deps) *Model {
	settings, local, ps := deps.Settings, deps.Local, deps.Personal
	sidecarReady := deps.Sidecar
	ctx := context.Background()
	hfEndpoint := ""
	registry := llm.NewRegistry()
	defaults := registry.Default()
	connections := []llm.Connection{{
		ID:       llm.DefaultConnectionID,
		Provider: defaults.ID,
		Model:    defaults.DefaultModel,
		BaseURL:  defaults.DefaultBaseURL,
	}}
	activeID := connections[0].ID
	status := ""
	if settings != nil {
		loaded, loadedActive, stored, loadErr := llm.LoadConnections(ctx, settings)
		switch {
		case loadErr != nil:
			status = "读取对话模型连接失败：" + loadErr.Error()
		case len(loaded) > 0:
			connections = loaded
			activeID = loadedActive
			if !stored {
				// 首次运行：把默认连接落库，保证设置页与 Runner 读到同一份配置。
				if err := llm.SaveConnection(ctx, settings, connections[0]); err != nil {
					status = "保存默认连接失败：" + err.Error()
				} else if err := llm.SetActiveConnection(ctx, settings, activeID); err != nil {
					status = "保存默认连接失败：" + err.Error()
				}
			}
		}
	}
	active, ok := connectionByID(connections, activeID)
	if !ok {
		active = connections[0]
		activeID = active.ID
	}
	imageDefaults := imagegen.DefaultConfig()
	imageProvider, imageAPIKey, imageBaseURL, imageModel := imageDefaults.Provider, "", imageDefaults.BaseURL, imageDefaults.Model
	if settings != nil {
		hfEndpoint, _ = settings.HFEndpoint(ctx)
		for key, dst := range map[string]*string{
			imagegen.SettingProvider: &imageProvider,
			imagegen.SettingAPIKey:   &imageAPIKey,
			imagegen.SettingBaseURL:  &imageBaseURL,
			imagegen.SettingModel:    &imageModel,
		} {
			if v, err := settings.GetSetting(ctx, key); err == nil && v != "" {
				*dst = v
			}
		}
	}
	localState := sidecar.StateStopped
	var localServiceErr error
	localJobs := map[string]service.LocalDownloadJob{}
	if local != nil {
		// 模型清单依赖 sidecar HTTP，由设置页的 startRefresh 在后台拉取，
		// 避免启动阶段在主线程等待 sidecar。
		localState, localServiceErr = local.LocalServiceStatus()
		localJobs = local.LocalDownloadJobs()
	}
	localErrText := ""
	if localServiceErr != nil {
		localErrText = localServiceErr.Error()
	}
	return &Model{
		settings:          settings,
		local:             local,
		contextFiles:      ps,
		registry:          registry,
		skills:            deps.Skills,
		mcp:               deps.MCP,
		skillTools:        deps.SkillTools,
		mcpPath:           deps.MCPPath,
		skillsDir:         deps.SkillsDir,
		Sidecar:           sidecarReady,
		Provider:          ui.NewSignal(string(active.Provider)),
		APIKey:            ui.NewSignal(active.APIKey),
		BaseURL:           ui.NewSignal(active.BaseURL),
		Model:             ui.NewSignal(active.Model),
		Name:              ui.NewSignal(active.Name),
		ContextWindow:     ui.NewSignal(contextWindowText(active.ContextWindow)),
		Status:            ui.NewSignal(status),
		Tab:               ui.NewSignal(0),
		Connections:       ui.NewSignalFunc(connections, sameConnections),
		ActiveConnection:  ui.NewSignal(activeID),
		EditingConnection: ui.NewSignal(""),
		ActiveProvider:    ui.NewSignal(string(active.Provider)),
		ActiveModel:       ui.NewSignal(active.Model),
		ConvCheck:         ui.NewSignal(ConnectionCheck{}),
		ConvSaved: ui.NewSignal(connectionKey(
			active.Name, string(active.Provider), active.Model, active.BaseURL, active.APIKey,
			contextWindowText(active.ContextWindow))),
		ConvSaving:    ui.NewSignal(false),
		ImageProvider: ui.NewSignal(imageProvider),
		ImageAPIKey:   ui.NewSignal(imageAPIKey),
		ImageBaseURL:  ui.NewSignal(imageBaseURL),
		ImageModel:    ui.NewSignal(imageModel),
		ImageStatus:   ui.NewSignal(""),
		ImageCheck:    ui.NewSignal(ConnectionCheck{}),
		ImageSaved:    ui.NewSignal(connectionKey(imageProvider, imageModel, imageBaseURL, imageAPIKey)),
		ImageSaving:   ui.NewSignal(false),
		Identity:      ui.NewSignal(""),
		Soul:          ui.NewSignal(""),
		PersonalMsg:   ui.NewSignal(""),
		Memory:        memory.NewModel(ps),
		LocalModels:   ui.NewSignalFunc([]service.LocalModelView(nil), sameLocalModels),
		LocalOp:       ui.NewSignal(LocalModelOp{}),
		ServiceState:  ui.NewSignal(localState),
		ServiceError:  ui.NewSignal(localErrText),
		MemoryStats:   ui.NewSignal(sidecar.MemoryStats{}),
		DownloadJobs:  ui.NewSignalFunc(localJobs, sameLocalDownloadJobs),

		EndpointMode:        ui.NewSignal(endpointMode(hfEndpoint)),
		EndpointValue:       ui.NewSignal(endpointCustomValue(hfEndpoint)),
		EndpointMsg:         ui.NewSignal(""),
		Skills:              ui.NewSignalFunc([]skill.View{}, sameDeep[[]skill.View]),
		SkillsErr:           ui.NewSignal(""),
		MCP:                 ui.NewSignalFunc([]mcp.ServerView{}, sameDeep[[]mcp.ServerView]),
		MCPErr:              ui.NewSignal(""),
		ExtTab:              ui.NewSignal(0),
		ExtRefreshing:       ui.NewSignal(false),
		MCPToolsExpanded:    ui.NewSignalFunc(map[string]bool{}, func(a, b map[string]bool) bool { return maps.Equal(a, b) }),
		PickSkillFolder:     pickSkillFolder,
		MCPDialogOpen:       ui.NewSignal(false),
		MCPFormEditID:       ui.NewSignal(""),
		MCPFormID:           ui.NewSignal(""),
		MCPFormName:         ui.NewSignal(""),
		MCPFormTransport:    ui.NewSignal(0),
		MCPFormCommand:      ui.NewSignal(""),
		MCPFormArgs:         ui.NewSignal(""),
		MCPFormEnv:          ui.NewSignal(""),
		MCPFormURL:          ui.NewSignal(""),
		MCPFormHeaders:      ui.NewSignal(""),
		MCPFormOAuth:        ui.NewSignal(false),
		MCPFormClientID:     ui.NewSignal(""),
		MCPFormClientSecret: ui.NewSignal(""),
		MCPFormRedirectURI:  ui.NewSignal(""),
		MCPFormEnabled:      ui.NewSignal(true),
		MCPFormErr:          ui.NewSignal(""),
		MCPFileOpen:         ui.NewSignal(false),
		MCPFileText:         ui.NewSignal(""),
		MCPFileErr:          ui.NewSignal(""),
	}
}

// startRefresh 启动本地模型与服务状态的轮询；视图构建时调用一次。
func (m *Model) startRefresh() {
	c := ui.Current()
	stop := make(chan struct{})
	ui.OnCleanup(func() { close(stop) })

	refreshAll := func() {
		if m.local == nil {
			return
		}
		ctx := context.Background()
		models, _ := m.local.ListLocalModels(ctx)
		m.local.RefreshLocalDownloadJobs(ctx)
		jobs := m.local.LocalDownloadJobs()
		state, serviceErr := m.local.LocalServiceStatus()
		memory, _ := m.local.SidecarMemory(ctx)
		errText := ""
		if serviceErr != nil {
			errText = serviceErr.Error()
		}
		c.Post(func() {
			m.LocalModels.Set(models)
			m.DownloadJobs.Set(jobs)
			m.ServiceState.Set(state)
			m.Sidecar.Set(state == sidecar.StateReady)
			m.ServiceError.Set(errText)
			m.MemoryStats.Set(memory)
		})
	}
	refreshJobs := func() {
		if m.local == nil {
			return
		}
		hasActive := false
		for _, job := range m.local.LocalDownloadJobs() {
			if job.Status == "downloading" {
				hasActive = true
				break
			}
		}
		if !hasActive {
			return
		}
		ctx := context.Background()
		m.local.RefreshLocalDownloadJobs(ctx)
		jobs := m.local.LocalDownloadJobs()
		c.Post(func() { m.DownloadJobs.Set(jobs) })
	}

	go func() {
		refreshAll()
		fullTicker := time.NewTicker(fullRefreshInterval)
		jobTicker := time.NewTicker(jobRefreshInterval)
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

// saveConversation 保存正在编辑的连接。新建连接在这一步分配 ID，但不会
// 自动切换当前使用的连接；用户需要在列表里点「设为当前」。
func (m *Model) saveConversation() {
	if m.settings == nil {
		m.Status.Set("未接入服务，设置未保存")
		return
	}
	if m.ConvSaving.Peek() {
		return
	}
	c := ui.Current()
	name := strings.TrimSpace(m.Name.Peek())
	provider := strings.TrimSpace(m.Provider.Peek())
	modelName := strings.TrimSpace(m.Model.Peek())
	baseURL := strings.TrimSpace(m.BaseURL.Peek())
	apiKey := strings.TrimSpace(m.APIKey.Peek())
	contextWindow, err := parseContextWindow(m.ContextWindow.Peek())
	if err != nil {
		m.Status.Set("保存失败：" + err.Error())
		return
	}
	editing := m.EditingConnection.Peek()
	list := append([]llm.Connection(nil), m.Connections.Peek()...)
	index := connectionIndex(list, editing)
	conn := llm.Connection{
		Name:          name,
		Provider:      llm.ProviderID(provider),
		Model:         modelName,
		BaseURL:       baseURL,
		APIKey:        apiKey,
		ContextWindow: contextWindow,
	}
	if index >= 0 {
		conn.ID = list[index].ID
		list[index] = conn
	} else {
		conn.ID = nextConnectionIDForList(list)
		list = append(list, conn)
	}
	activeID := m.ActiveConnection.Peek()
	if _, ok := connectionByID(list, activeID); !ok {
		activeID = list[0].ID
	}
	active, ok := connectionByID(list, activeID)
	if !ok {
		active = list[0]
		activeID = active.ID
	}
	key := connectionKey(name, provider, modelName, baseURL, apiKey, contextWindowText(contextWindow))
	m.ConvSaving.Set(true)
	m.Status.Set("正在保存…")
	go func() {
		status := "已保存到本机设置"
		ctx := context.Background()
		ok := true
		if err := llm.SaveConnection(ctx, m.settings, conn); err != nil {
			status = "保存失败：" + err.Error()
			ok = false
		}
		c.Post(func() {
			m.ConvSaving.Set(false)
			if ok {
				m.Connections.Set(list)
				m.ActiveConnection.Set(activeID)
				m.EditingConnection.Set("")
				m.ActiveProvider.Set(string(active.Provider))
				m.ActiveModel.Set(active.Model)
				m.ConvSaved.Set(key)
			}
			m.Status.Set(status)
		})
		if ok && contextWindow == 0 {
			m.probeSavedConnection(c, conn)
		}
	}()
}

// probeSavedConnection 在保存连接时窗口留空的情况下后台尽力探测并回填。
// 这样即使用户没有点「测试连接」，只要网关提供窗口字段，下一轮对话就能用上
// 真实窗口；探测不到时压缩仍会用策略里的保守兜底阈值，不会报错或阻塞保存。
// c 必须在界面 goroutine 里取好传入，后台 goroutine 不能直接调用 ui.Current。
func (m *Model) probeSavedConnection(c *ui.Context, conn llm.Connection) {
	if m.settings == nil || m.registry == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), connectionCheckTimeout)
		defer cancel()
		window := m.registry.ProbeContextWindow(ctx, conn.Provider, conn.APIKey, conn.BaseURL, conn.Model)
		if window <= 0 {
			return
		}
		// 回填前重新读取当前记录：探测期间用户可能改过这条连接，绝不覆盖新改动。
		// 探测用的 ctx 可能已接近超时，本地读写单独用无超时上下文。
		dbCtx := context.Background()
		current, exists, err := m.settings.GetConnection(dbCtx, conn.ID)
		if err != nil || !exists || current.ContextWindow != 0 ||
			current.Name != conn.Name || current.Provider != conn.Provider || current.Model != conn.Model ||
			current.BaseURL != conn.BaseURL || current.APIKey != conn.APIKey {
			return
		}
		current.ContextWindow = window
		if err := llm.SaveConnection(dbCtx, m.settings, current); err != nil {
			return
		}
		c.Post(func() {
			list := append([]llm.Connection(nil), m.Connections.Peek()...)
			if i := connectionIndex(list, current.ID); i >= 0 {
				list[i].ContextWindow = window
				m.Connections.Set(list)
			}
			// 若用户正打开这条连接且窗口仍为空，回填输入框并同步已保存指纹。
			if m.EditingConnection.Peek() == current.ID &&
				contextWindowDraftText(m.ContextWindow.Peek()) == "" {
				m.ContextWindow.Set(contextWindowText(window))
				m.ConvSaved.Set(connectionKey(
					m.Name.Peek(), m.Provider.Peek(), m.Model.Peek(),
					m.BaseURL.Peek(), m.APIKey.Peek(), contextWindowText(window)))
			}
		})
	}()
}

// saveImage 把图像生成后端的连接信息写入本机设置。
func (m *Model) saveImage() {
	if m.settings == nil {
		m.ImageStatus.Set("未接入服务，设置未保存")
		return
	}
	if m.ImageSaving.Peek() {
		return
	}
	c := ui.Current()
	provider := strings.TrimSpace(m.ImageProvider.Peek())
	modelName := strings.TrimSpace(m.ImageModel.Peek())
	baseURL := strings.TrimSpace(m.ImageBaseURL.Peek())
	apiKey := strings.TrimSpace(m.ImageAPIKey.Peek())
	key := connectionKey(provider, modelName, baseURL, apiKey)
	values := []struct{ key, value string }{
		{imagegen.SettingProvider, provider},
		{imagegen.SettingModel, modelName},
		{imagegen.SettingBaseURL, baseURL},
		{imagegen.SettingAPIKey, apiKey},
	}
	m.ImageSaving.Set(true)
	m.ImageStatus.Set("正在保存…")
	go func() {
		status := "已保存到本机设置"
		ok := true
		for _, kv := range values {
			if err := m.settings.SetSetting(context.Background(), kv.key, kv.value); err != nil {
				status = "保存失败：" + err.Error()
				ok = false
				break
			}
		}
		c.Post(func() {
			m.ImageSaving.Set(false)
			if ok {
				m.ImageSaved.Set(key)
			}
			m.ImageStatus.Set(status)
		})
	}()
}

// testConversation 在后台用当前草稿测试对话模型连接，不保存设置。
// 窗口留空时，测试成功后会顺带探测并回填上下文窗口。
func (m *Model) testConversation() {
	name := strings.TrimSpace(m.Name.Peek())
	provider := strings.TrimSpace(m.Provider.Peek())
	modelName := strings.TrimSpace(m.Model.Peek())
	baseURL := strings.TrimSpace(m.BaseURL.Peek())
	apiKey := strings.TrimSpace(m.APIKey.Peek())
	window := contextWindowDraftText(m.ContextWindow.Peek())
	key := connectionKey(name, provider, modelName, baseURL, apiKey, window)
	if check := m.ConvCheck.Peek(); check.Phase == CheckChecking && check.ConfigKey == key {
		return
	}
	m.runConnectionCheck(m.ConvCheck, key, m.conversationDraftKey,
		func(ctx context.Context) (int, error) {
			probed, err := m.registry.CheckConnection(ctx, llm.ProviderID(provider), apiKey, baseURL, modelName)
			if err != nil || window != "" { // 用户已手填窗口时不覆盖
				return 0, err
			}
			return probed, nil
		})
}

// testImage 在后台用当前草稿测试图像生成连接，不保存设置。
func (m *Model) testImage() {
	provider := strings.TrimSpace(m.ImageProvider.Peek())
	modelName := strings.TrimSpace(m.ImageModel.Peek())
	baseURL := strings.TrimSpace(m.ImageBaseURL.Peek())
	apiKey := strings.TrimSpace(m.ImageAPIKey.Peek())
	key := connectionKey(provider, modelName, baseURL, apiKey)
	if check := m.ImageCheck.Peek(); check.Phase == CheckChecking && check.ConfigKey == key {
		return
	}
	m.runConnectionCheck(m.ImageCheck, key, m.imageDraftKey,
		func(ctx context.Context) (int, error) {
			return 0, imagegen.TestConnection(ctx, imagegen.Config{
				Provider: provider, APIKey: apiKey, BaseURL: baseURL, Model: modelName,
			})
		})
}

// runConnectionCheck 执行一次连接测试。结果回来时如果草稿已经变了就丢弃，
// 避免旧的测试结果被安到新配置上。test 可顺带返回探测到的上下文窗口。
func (m *Model) runConnectionCheck(check *ui.Signal[ConnectionCheck], key string, currentKey func() string, test func(context.Context) (int, error)) {
	c := ui.Current()
	check.Set(ConnectionCheck{Phase: CheckChecking, ConfigKey: key})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), connectionCheckTimeout)
		defer cancel()
		start := time.Now()
		window, err := test(ctx)
		latency := time.Since(start)
		result := ConnectionCheck{ConfigKey: key, ContextWindow: window}
		if err != nil {
			result.Phase = CheckFailed
			result.Message = err.Error()
		} else {
			result.Phase = CheckOK
			result.Latency = latency
		}
		c.Post(func() {
			if currentKey() != key {
				return
			}
			if err == nil && window > 0 && check == m.ConvCheck {
				m.ContextWindow.Set(contextWindowText(window))
			}
			result.ConfigKey = currentKey()
			check.Set(result)
		})
	}()
}

// saveEndpoint 保存模型下载镜像设置。
func (m *Model) saveEndpoint() {
	c := ui.Current()
	endpoint, err := endpointFromMode(m.EndpointMode.Peek(), m.EndpointValue.Peek())
	if err != nil {
		m.EndpointMsg.Set(err.Error())
		return
	}
	if m.settings == nil {
		m.EndpointMsg.Set("未接入服务，设置未保存")
		return
	}
	status := "已保存；下次启动生效"
	if m.ServiceState.Peek() == sidecar.StateReady {
		status = "已保存；重启本地服务后生效"
	}
	go func() {
		if err := m.settings.SetHFEndpoint(context.Background(), endpoint); err != nil {
			c.Post(func() { m.EndpointMsg.Set("保存失败：" + err.Error()) })
			return
		}
		c.Post(func() { m.EndpointMsg.Set(status) })
	}()
}

func (m *Model) runAction(success string, action func(context.Context) error) {
	m.runActionThen(success, action, nil)
}

func (m *Model) runActionThen(success string, action func(context.Context) error, done func(error)) {
	c := ui.Current()
	if m.local == nil {
		m.Status.Set("未接入服务，操作未执行")
		if done != nil {
			done(errors.New("未接入服务"))
		}
		return
	}
	go func() {
		err := action(context.Background())
		status := success
		if err != nil {
			status = success + "失败：" + err.Error()
		}
		ctx := context.Background()
		models, _ := m.local.ListLocalModels(ctx)
		m.local.RefreshLocalDownloadJobs(ctx)
		jobs := m.local.LocalDownloadJobs()
		state, serviceErr := m.local.LocalServiceStatus()
		memory, _ := m.local.SidecarMemory(ctx)
		errText := ""
		if serviceErr != nil {
			errText = serviceErr.Error()
		}
		c.Post(func() {
			m.Status.Set(status)
			m.LocalModels.Set(models)
			m.DownloadJobs.Set(jobs)
			m.ServiceState.Set(state)
			m.Sidecar.Set(state == sidecar.StateReady)
			m.ServiceError.Set(errText)
			m.MemoryStats.Set(memory)
			if done != nil {
				done(err)
			}
		})
	}()
}

func (m *Model) runLocalModel(model service.LocalModelView) {
	m.LocalOp.Set(LocalModelOp{ModelID: model.ID, Kind: localOpStarting})
	m.runActionThen("模型已运行："+model.Label, func(ctx context.Context) error {
		return m.local.LoadLocalModel(ctx, model.ID)
	}, func(err error) {
		if err != nil {
			m.LocalOp.Set(LocalModelOp{ModelID: model.ID, Error: "启动失败：" + err.Error()})
			return
		}
		m.LocalOp.Set(LocalModelOp{})
	})
}

// stopLocalModel 卸载一个按需模型。常驻模型不提供停止，随本地服务一起启停。
func (m *Model) stopLocalModel(model service.LocalModelView) {
	if !canStopLocalModel(model) {
		return
	}
	m.LocalOp.Set(LocalModelOp{ModelID: model.ID, Kind: localOpStopping})
	m.runActionThen("模型已停止："+model.Label, func(ctx context.Context) error {
		return m.local.UnloadLocalModel(ctx, model.ID)
	}, func(err error) {
		if err != nil {
			m.LocalOp.Set(LocalModelOp{ModelID: model.ID, Error: "停止失败：" + err.Error()})
			return
		}
		m.LocalOp.Set(LocalModelOp{})
	})
}

func (m *Model) downloadLocalModel(model service.LocalModelView) {
	c := ui.Current()
	if m.local == nil {
		m.Status.Set("未接入服务，下载未开始")
		return
	}
	go func() {
		jobID, err := m.local.DownloadLocalModel(context.Background(), model.ID)
		status := "已开始下载：" + model.Label
		if err != nil {
			status = "下载失败：" + err.Error()
		} else {
			status += "（" + jobID + "）"
		}
		jobs := m.local.LocalDownloadJobs()
		c.Post(func() {
			m.Status.Set(status)
			m.DownloadJobs.Set(jobs)
		})
	}()
}

func (m *Model) cancelLocalDownload(model service.LocalModelView) {
	job, ok := downloadJobForModel(m.DownloadJobs.Peek(), model.ID)
	if !ok || job.Status != "downloading" {
		return
	}
	m.runAction("已取消下载："+model.Label, func(ctx context.Context) error {
		return m.local.CancelLocalDownload(ctx, job.JobID)
	})
}

// loadPersonal 在后台读取助手人设文件，写回主线程的信号。
func (m *Model) loadPersonal(c *ui.Context) {
	if m.contextFiles == nil {
		return
	}
	fields := []struct {
		file contextfiles.File
		sig  *ui.Signal[string]
	}{
		{contextfiles.Identity, m.Identity},
		{contextfiles.Soul, m.Soul},
	}
	type loadedValue struct {
		sig     *ui.Signal[string]
		content string
	}
	values := make([]loadedValue, 0, len(fields))
	var readErr error
	for _, f := range fields {
		content, err := m.contextFiles.Read(f.file)
		if err != nil {
			readErr = err
			break
		}
		values = append(values, loadedValue{sig: f.sig, content: content})
	}
	c.Post(func() {
		if readErr != nil {
			m.PersonalMsg.Set("读取失败：" + readErr.Error())
			return
		}
		for _, value := range values {
			value.sig.Set(value.content)
		}
		m.PersonalMsg.Set("")
	})
}

// savePersonal 把一个助手人设文件写回磁盘。
func (m *Model) savePersonal(c *ui.Context, file contextfiles.File, value *ui.Signal[string], name string) {
	if m.contextFiles == nil {
		m.PersonalMsg.Set("人设目录未接入，设置未保存")
		return
	}
	content := value.Peek()
	go func() {
		saveErr := m.contextFiles.Write(file, content)
		c.Post(func() {
			if saveErr != nil {
				m.PersonalMsg.Set("保存失败：" + saveErr.Error())
				return
			}
			m.PersonalMsg.Set(name + "已保存，新对话开始时生效")
		})
	}()
}

// ---------- 镜像选项 ----------

const (
	modeDefault = "默认（直连 HF）"
	modeMirror  = "国内镜像（hf-mirror.com）"
	modeCustom  = "自定义"
)

var endpointModes = []string{modeDefault, modeMirror, modeCustom}

func endpointMode(endpoint string) string {
	switch endpoint {
	case "":
		return modeDefault
	case service.HFEndpointMirror:
		return modeMirror
	default:
		return modeCustom
	}
}

func endpointCustomValue(endpoint string) string {
	if endpointMode(endpoint) == modeCustom {
		return endpoint
	}
	return ""
}

func endpointFromMode(mode, custom string) (string, error) {
	switch mode {
	case modeDefault:
		return "", nil
	case modeMirror:
		return service.HFEndpointMirror, nil
	case modeCustom:
		value := strings.TrimSpace(custom)
		if value == "" {
			return "", errors.New("请填写自定义镜像地址")
		}
		return value, nil
	default:
		return "", errors.New("未知的镜像选项")
	}
}

// ---------- 本地模型读数 ----------

func localModelRunning(m service.LocalModelView) bool {
	return m.Loaded || m.RuntimeStatus == "loaded" || m.RuntimeStatus == "active"
}

func downloadJobForModel(jobs map[string]service.LocalDownloadJob, modelID string) (service.LocalDownloadJob, bool) {
	var best service.LocalDownloadJob
	found := false
	for _, job := range jobs {
		if job.ModelID != modelID {
			continue
		}
		if !found || downloadJobPriority(job.Status) > downloadJobPriority(best.Status) {
			best = job
			found = true
		}
	}
	return best, found
}

func downloadJobPriority(status string) int {
	switch status {
	case "downloading":
		return 5
	case service.DownloadInterrupted:
		return 4
	case "download_failed":
		return 3
	case service.DownloadCancelled:
		return 2
	case "downloaded":
		return 1
	default:
		return 0
	}
}

func downloadProgressValue(jobs map[string]service.LocalDownloadJob, modelID string) float64 {
	job, ok := downloadJobForModel(jobs, modelID)
	if !ok || job.Status != "downloading" {
		return -1
	}
	return downloadFraction(job)
}

// downloadFraction 优先用已下载字节数算进度。sidecar 的 progress 是整数百分比，
// 2 MB / 275 MB 会先被截成 0%；字节数能保留这个阶段的真实进度。
func downloadFraction(job service.LocalDownloadJob) float64 {
	var value float64
	switch {
	case job.TotalBytes > 0:
		value = float64(job.DownloadedBytes) / float64(job.TotalBytes)
	case job.Progress > 0:
		value = float64(job.Progress) / 100
	default:
		return -1
	}
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

func sameLocalModels(a, b []service.LocalModelView) bool { return slices.Equal(a, b) }

func sameLocalDownloadJobs(a, b map[string]service.LocalDownloadJob) bool { return maps.Equal(a, b) }

func sameConnections(a, b []llm.Connection) bool { return slices.Equal(a, b) }
