// Ark 桌面应用入口（MyGo 主进程）。
//
// 职责划分见 docs/design.md §3：对话编排与检索在 Go，本地模型计算在 Python sidecar。
// 界面用 MyGo 的原生 UI 以纯 Go 绘制（internal/gui），不使用网页前端。
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"ark/internal/agent"
	"ark/internal/app"
	"ark/internal/gui"
	"ark/internal/llm"
	"ark/internal/personal"
	"ark/internal/sidecar"
	"ark/internal/store"
)

func main() {
	mygo.App.WhenReady(func() {
		// 有副作用的初始化（打开数据库、拉起 sidecar）放在 WhenReady 里：
		// 应用就绪之前，窗口还没有创建。
		svc, runner, personalStore, err := openService()
		if err != nil {
			log.Printf("初始化失败：%v", err)
			mygo.Dialog.Error("Ark 无法启动", err.Error())
			return
		}
		// ~/.myark/langfuse.json 提供凭据时接入追踪；退出时刷新剩余 span。
		if err := runner.EnableLangfuse(); err != nil {
			log.Printf("接入 Langfuse 失败：%v", err)
		} else {
			mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
				_ = runner.Shutdown(context.Background())
			})
		}
		// 应用启动时不自动拉起 sidecar；用户在设置 → 本地模型中显式启动或关闭。
		mygo.NewWindow(mygo.WindowOptions{
			Title:           "Ark",
			Width:           1180,
			Height:          760,
			MinWidth:        480,
			MinHeight:       360,
			BackgroundColor: "light-dark(#f6f7f9, #0f1115)", // 需与 gui.Theme 的页面底色保持一致
			StateKey:        "main",                         // 在上次关闭的位置打开
			TitleBarStyle:   mygo.TitleBarHiddenInset,       // 自绘标题栏，右上角放进程资源指标
			Content:         ui.View(func() { gui.View(svc, runner, personalStore) }),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// openService 打开记忆库，并创建指向本地模型服务（127.0.0.1:8970）的应用服务。
// 记忆库在数据目录 ~/.myark 下；模型权重在同级的 ~/.myark/models，不放在记忆库里。
func openService() (*app.Service, *agent.Runner, *personal.Store, error) {
	dir, err := sidecar.DataDir()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("找不到数据目录：%w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, nil, fmt.Errorf("创建数据目录 %s：%w", dir, err)
	}
	st, err := store.Open(filepath.Join(dir, "ark.db"))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("打不开记忆库：%w", err)
	}
	modelsDir, err := sidecar.ModelsDir()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("找不到模型目录：%w", err)
	}
	personalDir, err := personal.Dir()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("找不到个人记忆目录：%w", err)
	}
	personalStore := personal.New(personalDir)
	manager := sidecar.NewManager(sidecar.Config{
		BinaryPath: sidecar.DefaultBinaryPath(),
		DataDir:    dir,
		ModelsDir:  modelsDir,
		Port:       sidecar.DefaultPort,
		Role:       sidecar.RoleAll,
	})
	client := manager.Client()
	svc := app.NewServiceWithManager(st, client, manager)
	runner := agent.NewRunnerWithService(st, agent.QueryEmbedder{Client: client}, svc, llm.NewRegistry())
	runner.SetPersonal(personalStore)
	return svc, runner, personalStore, nil
}
