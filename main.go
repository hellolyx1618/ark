package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"google.golang.org/adk/v2/plugin"

	"github.com/hellolyx1618/ark/internal/agent"
	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/app"
	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/mcp"
	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/skill"
	"github.com/hellolyx1618/ark/internal/store"
)

func main() {
	setupLogging()
	mygo.App.WhenReady(func() {
		rt, err := initRuntime()
		if err != nil {
			slog.Error("初始化失败", "err", err)
			mygo.Dialog.Error("Ark 无法启动", err.Error())
			mygo.App.Quit()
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
		slog.Error("应用运行失败", "err", err)
		os.Exit(1)
	}
}

// setupLogging 初始化全局日志，级别由 ARK_LOG_LEVEL 控制，默认 info。
// 支持 debug / info / warn / error（大小写不敏感）及 slog 的 +/- 级别偏移。
func setupLogging() {
	level := slog.LevelInfo
	raw := strings.TrimSpace(os.Getenv("ARK_LOG_LEVEL"))
	var err error
	if raw != "" {
		err = level.UnmarshalText([]byte(raw))
		if err != nil {
			level = slog.LevelInfo
		}
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
	if err != nil {
		logger.Warn("无效的 ARK_LOG_LEVEL，使用 info", "value", raw, "err", err)
	}
}

// runtime 是主进程运行期持有的核心对象，退出时统一释放。
type runtime struct {
	paths            config.Paths
	store            *store.Store
	contextFiles     *contextfiles.Store
	photos           *service.PhotoService
	conversations    *service.ConversationService
	adkSessions      *service.ADKSessionService
	workspaceFiles   *service.WorkspaceFileService
	artifacts        *service.ArtifactService
	imports          *service.ImportService
	settings         *service.SettingsService
	local            *service.LocalModelService
	approval         *approval.Guard
	policy           *agent.PolicyService
	mcp              *mcp.Manager
	skills           *skill.Service
	skillTools       skill.ToolProvider
	plugins          []*plugin.Plugin
	runner           *agent.Runner
	sessions         *service.SessionManager
	langfuseShutdown func(context.Context) error
}

// initRuntime 依次初始化存储、业务服务、治理组件与 Agent 运行时。
// 初始化失败时直接返回错误，由启动流程提示并退出。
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

	rt := &runtime{paths: paths}
	if err := rt.initStorage(); err != nil {
		return nil, err
	}
	if err := rt.initServices(); err != nil {
		return nil, err
	}
	if err := rt.initGovernance(); err != nil {
		return nil, err
	}
	if err := rt.initAgent(); err != nil {
		return nil, err
	}
	if err := rt.mcp.Start(context.Background()); err != nil {
		slog.Warn("ark/mcp: 启动失败", "err", err)
	}
	return rt, nil
}

// initStorage 打开个人记忆与媒体库存储。
func (rt *runtime) initStorage() error {
	contextFiles, err := contextfiles.NewAt(rt.paths.RootDir)
	if err != nil {
		return fmt.Errorf("初始化个人记忆：%w", err)
	}
	st, err := store.InitWithWorkspaceRoot(rt.paths.DBFile(), rt.paths.WorkspaceDir)
	if err != nil {
		return fmt.Errorf("打不开媒体库：%w", err)
	}
	rt.contextFiles = contextFiles
	rt.store = st
	return nil
}

// initServices 创建 sidecar 客户端与各业务服务。
func (rt *runtime) initServices() error {
	manager := sidecar.NewManager(sidecar.Config{
		BinaryPath: sidecar.DefaultBinaryPath(),
		DataDir:    rt.paths.RootDir,
		ModelsDir:  rt.paths.ModelsDir(),
		Port:       sidecar.DefaultPort,
		Role:       sidecar.RoleAll,
	})
	client := manager.Client()

	rt.photos = service.NewPhotoService(rt.store.Photos, client, nil)
	rt.photos.SetOriginalsDir(rt.paths.OriginalsDir())
	rt.conversations = service.NewConversationService(rt.store)
	rt.adkSessions = service.NewSessionService(rt.store)
	rt.workspaceFiles = service.NewWorkspaceFileService(rt.store)
	rt.artifacts = service.NewArtifactService(rt.store)

	settings, err := service.NewSettingsService(rt.store, manager)
	if err != nil {
		return fmt.Errorf("初始化设置服务：%w", err)
	}
	rt.settings = settings
	rt.local = service.NewLocalModelService(client, manager, rt.paths)

	imports, err := service.NewImportService(rt.store.ImportTasks, rt.store.Photos, client, rt.photos)
	if err != nil {
		return fmt.Errorf("初始化导入服务：%w", err)
	}
	rt.imports = imports
	return nil
}

// initGovernance 加载审批、策略与追踪配置，并创建 MCP 与技能服务。
func (rt *runtime) initGovernance() error {
	guard, err := approval.NewGuard(rt.paths.AllowlistFile(), approval.WithProtectedPaths(rt.paths.ControlFiles()...))
	if err != nil {
		return fmt.Errorf("加载审批白名单失败：%w", err)
	}
	if err := guard.Watch(); err != nil {
		slog.Warn("ark/approval: 启动白名单监听失败", "err", err)
	}
	rt.approval = guard

	policyService := agent.NewPolicyService(rt.paths.PolicyFile(), agent.DefaultRunPolicy())
	if err := policyService.Watch(); err != nil {
		slog.Warn("ark/agent: 启动策略文件监听失败", "err", err)
	}
	rt.policy = policyService

	plugins, shutdown, err := agent.SetupLangfuse(rt.paths.LangfuseConfigFile())
	if err != nil {
		slog.Warn("接入 Langfuse 失败", "err", err)
	}
	rt.plugins = plugins
	rt.langfuseShutdown = shutdown

	rt.mcp = newMCPManager(rt.paths, rt.approval, rt.policy)
	rt.skills = skill.NewService(rt.paths.SkillsDir(), rt.settings)
	return nil
}

// newMCPManager 创建 MCP 管理器；OAuth 凭据可用时启用浏览器授权。
func newMCPManager(paths config.Paths, guard *approval.Guard, policy *agent.PolicyService) *mcp.Manager {
	opts := []mcp.Option{mcp.WithPolicyProvider(policy)}
	if broker, err := mcp.NewOAuthBroker(paths.MCPOAuthFile(), mygo.Shell.OpenExternal); err != nil {
		slog.Warn("ark/mcp: 加载 OAuth 凭据失败", "err", err)
	} else {
		opts = append(opts, mcp.WithOAuthBroker(broker))
	}
	return mcp.NewManager(paths.MCPFile(), guard, opts...)
}

// initAgent 装配内置工具、对话 Runner 与会话管理器。
func (rt *runtime) initAgent() error {
	catalog, err := agenttools.NewCatalog(
		agenttools.PhotoTools(agenttools.PhotoDeps{Photos: rt.photos, Owners: rt.contextFiles, Approval: rt.approval, Policy: rt.policy}),
		agenttools.FileTools(agenttools.FileDeps{Files: rt.workspaceFiles, Personal: rt.contextFiles, Paths: rt.paths, Approval: rt.approval, Policy: rt.policy}),
		agenttools.CommandTools(agenttools.CommandDeps{Files: rt.workspaceFiles, Paths: rt.paths, Approval: rt.approval, Policy: rt.policy}),
		agenttools.MemoryTools(agenttools.MemoryDeps{Personal: rt.contextFiles, Approval: rt.approval, Policy: rt.policy}),
		agenttools.ImageTools(agenttools.ImageDeps{Files: rt.workspaceFiles, Settings: rt.settings, Paths: rt.paths, Approval: rt.approval, Policy: rt.policy}),
		agenttools.ImportTaskTools(agenttools.ImportTaskDeps{Imports: rt.imports, Approval: rt.approval, Policy: rt.policy}),
		agenttools.ArtifactTools(agenttools.ArtifactDeps{Artifacts: rt.artifacts, Approval: rt.approval, Policy: rt.policy}),
	)
	if err != nil {
		return fmt.Errorf("构造内置工具目录：%w", err)
	}
	rt.skillTools = catalog

	rt.runner = agent.NewRunner(agent.Deps{
		Conversations:  rt.conversations,
		Sessions:       rt.adkSessions,
		Artifacts:      rt.artifacts,
		Settings:       rt.settings,
		WorkspaceFiles: rt.workspaceFiles,
		Registry:       llm.NewRegistry(),
		ContextFiles:   rt.contextFiles,
		MCP:            rt.mcp,
		Skills:         rt.skills,
		Catalog:        catalog,
		Policy:         rt.policy,
		Plugins:        rt.plugins,
	})
	rt.sessions = service.NewSessionManager(rt.conversations, rt.approval, rt.runner)
	return nil
}

// shutdown 按顺序释放主进程持有的资源：追踪、后台任务与 sidecar、数据库。
func (rt *runtime) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if rt.langfuseShutdown != nil {
		if err := rt.langfuseShutdown(ctx); err != nil {
			slog.Warn("关闭 Langfuse 失败", "err", err)
		}
	}
	if err := errors.Join(
		rt.mcp.Close(),
		rt.approval.Close(),
		rt.policy.Close(),
		rt.imports.Close(),
		rt.local.StopLocalService(),
		rt.store.Close(),
	); err != nil {
		slog.Warn("释放资源失败", "err", err)
	}
}

// newApp 把运行期服务交给装配层，由 app.New 构造各模块并完成跨模块接线。
func newApp(rt *runtime) *app.App {
	return app.New(app.Deps{
		LocalModels:     rt.local,
		Photos:          rt.photos,
		Conversations:   rt.conversations,
		Sessions:        rt.sessions,
		Runner:          rt.runner,
		Imports:         rt.imports,
		Personal:        rt.contextFiles,
		Paths:           rt.paths,
		SettingsService: rt.settings,
		Skills:          rt.skills,
		MCP:             rt.mcp,
		SkillTools:      rt.skillTools,
	})
}
