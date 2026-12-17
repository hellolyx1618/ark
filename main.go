// Ark 桌面应用入口（MyGo 主进程）。
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"ark/internal/agent"
	"ark/internal/app"
	"ark/internal/chat"
	"ark/internal/config"
	"ark/internal/importer"
	"ark/internal/llm"
	"ark/internal/media"
	"ark/internal/people"
	"ark/internal/personal"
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
	svc      *service.Service
	store    *store.Store
	runner   *agent.Runner
	personal *personal.Store
}

// initRuntime 按顺序完成初始化：解析路径、打开数据库、创建服务与 Runner。
// 可能失败的步骤都放在打开数据库之前，避免中途失败留下半开的资源。
func initRuntime() (*runtime, error) {
	dir, err := config.DataDir()
	if err != nil {
		return nil, fmt.Errorf("找不到数据目录：%w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("创建数据目录 %s：%w", dir, err)
	}
	modelsDir, err := config.ModelsDir()
	if err != nil {
		return nil, fmt.Errorf("找不到模型目录：%w", err)
	}
	personalDir, err := personal.Dir()
	if err != nil {
		return nil, fmt.Errorf("找不到个人记忆目录：%w", err)
	}

	st, err := store.Open(filepath.Join(dir, "ark.db"))
	if err != nil {
		return nil, fmt.Errorf("打不开媒体库：%w", err)
	}

	ps := personal.New(personalDir)
	manager := sidecar.NewManager(sidecar.Config{
		BinaryPath: sidecar.DefaultBinaryPath(),
		DataDir:    dir,
		ModelsDir:  modelsDir,
		Port:       sidecar.DefaultPort,
		Role:       sidecar.RoleAll,
	})
	client := manager.Client()
	svc := service.NewServiceWithManager(st, client, manager)
	runner := agent.NewRunner(
		st,
		st.SessionService(),
		st.ArtifactService(),
		agent.QueryEmbedder{Client: client},
		svc,
		llm.NewRegistry(),
		ps,
	)
	return &runtime{svc: svc, store: st, runner: runner, personal: ps}, nil
}

// shutdown 按顺序释放主进程持有的资源：追踪、后台任务与 sidecar、数据库。
func (rt *runtime) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.runner.Shutdown(ctx); err != nil {
		log.Printf("关闭 Langfuse 失败：%v", err)
	}
	rt.svc.Close()
	if err := rt.svc.StopLocalService(); err != nil {
		log.Printf("停止本地模型服务失败：%v", err)
	}
	if err := rt.store.Close(); err != nil {
		log.Printf("关闭媒体库失败：%v", err)
	}
}

// newApp 组装共享设施与各模块，外壳（app.New）只负责它们之间的接线。
func newApp(rt *runtime) *app.App {
	svc := rt.svc
	cache := thumbs.New(svc)
	state, _ := svc.LocalServiceStatus()
	sidecarReady := ui.NewSignal(state == sidecar.StateReady)
	return app.New(app.Deps{
		Service:  svc,
		Sidecar:  sidecarReady,
		Thumbs:   cache,
		Chat:     chat.NewModel(svc, rt.runner, cache),
		Media:    media.NewModel(svc, cache),
		People:   people.NewModel(svc, rt.personal, cache),
		Importer: importer.NewModel(svc, sidecarReady),
		Settings: settings.NewModel(svc, rt.personal, sidecarReady),
	})
}
