package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/agent"
	"github.com/hellolyx1618/ark/internal/app"
	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/chat"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/importer"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/mcp"
	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/people"
	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/settings"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/skill"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/thumbs"
)

func main() {
	mygo.App.WhenReady(func() {
		rt, err := initRuntime()
		if err != nil {
			log.Printf("初始化失败：%v", err)
			mygo.Dialog.Error("Ark 无法启动", err.Error())
			return
		}
		mygo.App.OnQuit(rt.shutdown)
		a := newApp(rt)
		// 应用启动时不自动拉起 sidecar；用户在设置 → 本地模型中显式启动或关闭。
		mygo.NewWindow(mygo.WindowOptions{
			Title:           "Ark",
			Width:           1180,
			Height:          760,
			MinWidth:        480,
			MinHeight:       360,
			BackgroundColor: "light-dark(#f6f7f9, #0f1115)", // 需与 uikit.Theme 的页面底色保持一致
			StateKey:        "main",                         // 在上次关闭的位置打开
			TitleBarStyle:   mygo.TitleBarHiddenInset,       // 自绘标题栏，右上角放进程资源指标
			TitleBarHeight:  34,                             // 与自绘标题栏同高，让红黄绿按钮垂直居中
			Content:         ui.View(func() { app.View(a) }),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// runtime 是主进程运行期持有的核心对象，退出时统一释放。
type runtime struct {
	paths          config.Paths
	store          *store.Store
	runner         *agent.Runner
	contextFiles   *contextfiles.Store
	photos         *service.PhotoService
	conversations  *service.ConversationService
	workspaceFiles *service.WorkspaceFileService
	imports        *service.ImportService
	settings       *service.SettingsService
	local          *service.LocalModelService
	mcp            *mcp.Manager
	skills         *skill.Service
	approval       *approval.Guard
	policy         *agent.PolicyService
}

// initRuntime 按顺序完成初始化：解析路径、打开数据库、创建服务与 Runner。
// 可能失败的步骤都放在打开数据库之前，避免中途失败留下半开的资源。
func initRuntime() (*runtime, error) {
	paths, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("找不到数据目录配置：%w", err)
	}
	if err := paths.Ensure(); err != nil {
		return nil, fmt.Errorf("创建数据目录 %s：%w", paths.RootDir, err)
	}
	// 离线行政区划数据不在仓库里，首次使用时下载到 ~/.myark/regions/。
	regions.SetRegionDataFile(paths.RegionDataFile())
	contextFiles, err := contextfiles.NewAt(paths.RootDir)
	if err != nil {
		return nil, fmt.Errorf("初始化个人记忆：%w", err)
	}

	st, err := store.InitWithWorkspaceRoot(paths.DBFile(), paths.WorkspaceDir)
	if err != nil {
		return nil, fmt.Errorf("打不开媒体库：%w", err)
	}

	manager := sidecar.NewManager(sidecar.Config{
		BinaryPath: sidecar.DefaultBinaryPath(),
		DataDir:    paths.RootDir,
		ModelsDir:  paths.ModelsDir(),
		Port:       sidecar.DefaultPort,
		Role:       sidecar.RoleAll,
	})
	client := manager.Client()
	photos := service.NewPhotoService(st.Photos, client, nil)
	photos.SetOriginalsDir(paths.OriginalsDir())
	sessions := service.NewSessionService(st)
	conversations := service.NewConversationService(st)
	workspaceFiles := service.NewWorkspaceFileService(st)
	artifacts := service.NewArtifactService(st)
	settings, err := service.NewSettingsService(st, manager)
	if err != nil {
		return nil, err
	}
	local := service.NewLocalModelService(client, manager, paths)
	imports, err := service.NewImportService(st.ImportTasks, st.Photos, client, photos)
	if err != nil {
		return nil, err
	}
	approvalGuard, err := approval.NewGuard(paths.AllowlistFile())
	if err != nil {
		// 白名单文件损坏时降级为空规则的内存守卫；工具依然需要逐次审批。
		log.Printf("ark/approval: 加载白名单失败：%v", err)
		approvalGuard, _ = approval.NewGuard("")
	}
	if err := approvalGuard.Watch(); err != nil {
		log.Printf("ark/approval: 启动白名单监听失败：%v", err)
	}
	policyService := agent.NewPolicyService(paths.PolicyFile(), agent.DefaultRunPolicy())
	if err := policyService.Watch(); err != nil {
		log.Printf("ark/agent: 启动策略文件监听失败：%v", err)
	}
	mcpManager := mcp.NewManager(paths.MCPFile(), approvalGuard)
	oauthBroker, err := mcp.NewOAuthBroker(paths.MCPOAuthFile(), mygo.Shell.OpenExternal)
	if err != nil {
		log.Printf("ark/mcp: 加载 OAuth 凭据失败：%v", err)
	} else {
		mcpManager.SetOAuthBroker(oauthBroker)
	}
	skills := skill.NewService(paths.SkillsDir(), settings)
	runner := agent.NewRunner(agent.RunnerDeps{
		Photos:         photos,
		Conversations:  conversations,
		Sessions:       sessions,
		Artifacts:      artifacts,
		Settings:       settings,
		Imports:        imports,
		WorkspaceFiles: workspaceFiles,
		Registry:       llm.NewRegistry(),
		ContextFiles:   contextFiles,
		Paths:          paths,
		MCP:            mcpManager,
		Skills:         skills,
		Approval:       approvalGuard,
		Policy:         policyService,
	})
	if err := mcpManager.Start(context.Background()); err != nil {
		log.Printf("ark/mcp: 启动失败：%v", err)
	}
	return &runtime{
		paths:          paths,
		store:          st,
		runner:         runner,
		contextFiles:   contextFiles,
		photos:         photos,
		conversations:  conversations,
		workspaceFiles: workspaceFiles,
		imports:        imports,
		settings:       settings,
		local:          local,
		mcp:            mcpManager,
		skills:         skills,
		approval:       approvalGuard,
		policy:         policyService,
	}, nil
}

// shutdown 按顺序释放主进程持有的资源：追踪、后台任务与 sidecar、数据库。
func (rt *runtime) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.runner.Shutdown(ctx); err != nil {
		log.Printf("关闭 Langfuse 失败：%v", err)
	}
	if rt.mcp != nil {
		if err := rt.mcp.Close(); err != nil {
			log.Printf("关闭 MCP 失败：%v", err)
		}
	}
	if rt.approval != nil {
		rt.approval.Close()
	}
	if rt.policy != nil {
		if err := rt.policy.Close(); err != nil {
			log.Printf("关闭策略文件监听失败：%v", err)
		}
	}
	rt.imports.Close()
	if err := rt.local.StopLocalService(); err != nil {
		log.Printf("停止本地模型服务失败：%v", err)
	}
	if err := rt.store.Close(); err != nil {
		log.Printf("关闭媒体库失败：%v", err)
	}
}

// newApp 组装共享设施与各模块，外壳（app.New）只负责它们之间的接线。
func newApp(rt *runtime) *app.App {
	cache := thumbs.New(rt.photos)
	state, _ := rt.local.LocalServiceStatus()
	sidecarReady := ui.NewSignal(state == sidecar.StateReady)
	settingsModel := settings.NewModel(rt.settings, rt.local, rt.contextFiles, sidecarReady)
	settingsModel.SetExtensions(rt.skills, rt.mcp, rt.runner.SkillCapabilities)
	settingsModel.SetExtensionPaths(rt.paths.MCPFile(), rt.paths.SkillsDir())
	if rt.mcp != nil {
		chat.SetMCPToolLabeler(func(name string) string {
			if serverID, rawTool, ok := rt.mcp.DescribeTool(name); ok {
				return "MCP · " + serverID + " / " + rawTool
			}
			return ""
		})
	}
	return app.New(app.Deps{
		LocalModels: rt.local,
		Sidecar:     sidecarReady,
		Thumbs:      cache,
		Chat:        chat.NewModel(rt.photos, rt.conversations, rt.runner, cache, rt.paths),
		Media:       media.NewModel(rt.photos, cache),
		People:      people.NewModel(rt.photos, rt.contextFiles, cache),
		Importer:    importer.NewModel(rt.imports, rt.photos, rt.local, sidecarReady),
		Settings:    settingsModel,
	})
}
