// Ark 桌面应用入口（MyGo 主进程）。
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"ark/internal/agent"
	"ark/internal/app"
	"ark/internal/chat"
	"ark/internal/config"
	"ark/internal/contextfiles"
	"ark/internal/importer"
	"ark/internal/llm"
	"ark/internal/media"
	"ark/internal/people"
	"ark/internal/service"
	"ark/internal/settings"
	"ark/internal/sidecar"
	"ark/internal/store"
	"ark/internal/thumbs"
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
	sessions := service.NewSessionService(st)
	conversations := service.NewConversationService(st)
	workspaceFiles := service.NewWorkspaceFileService(st)
	settings, err := service.NewSettingsService(st, manager)
	if err != nil {
		return nil, err
	}
	local := service.NewLocalModelService(client, manager, paths)
	imports, err := service.NewImportService(st, client, photos)
	if err != nil {
		return nil, err
	}
	runner := agent.NewRunner(agent.RunnerDeps{
		Photos:         photos,
		Conversations:  conversations,
		Sessions:       sessions,
		Settings:       settings,
		Imports:        imports,
		WorkspaceFiles: workspaceFiles,
		Registry:       llm.NewRegistry(),
		ContextFiles:   contextFiles,
		Paths:          paths,
	})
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
	}, nil
}

// shutdown 按顺序释放主进程持有的资源：追踪、后台任务与 sidecar、数据库。
func (rt *runtime) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.runner.Shutdown(ctx); err != nil {
		log.Printf("关闭 Langfuse 失败：%v", err)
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
	return app.New(app.Deps{
		LocalModels: rt.local,
		Sidecar:     sidecarReady,
		Thumbs:      cache,
		Chat:        chat.NewModel(rt.photos, rt.conversations, rt.runner, cache, rt.paths),
		Media:       media.NewModel(rt.photos, cache),
		People:      people.NewModel(rt.photos, rt.contextFiles, cache),
		Importer:    importer.NewModel(rt.imports, rt.photos, rt.local, sidecarReady),
		Settings:    settings.NewModel(rt.settings, rt.local, rt.contextFiles, sidecarReady),
	})
}
