// Ark 桌面应用入口（MyGo 主进程）。
//
// 职责划分见 docs/design.md §3：对话编排与检索在 Go，本地模型计算在 Python sidecar。
// 界面用 MyGo 的原生 UI 以纯 Go 绘制（internal/gui），不使用网页前端。
package main

import (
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
	"ark/internal/sidecar"
	"ark/internal/store"
)

func main() {
	mygo.App.WhenReady(func() {
		// 有副作用的初始化（打开数据库、拉起 sidecar）放在 WhenReady 里：
		// 应用就绪之前，窗口还没有创建。
		svc, runner, err := openService()
		if err != nil {
			log.Printf("初始化失败：%v", err)
			mygo.Dialog.Error("Ark 无法启动", err.Error())
			return
		}
		// TODO(M1): 由 sidecar.Manager 拉起并守护本地服务；现在它由用户在终端启动。
		mygo.NewWindow(mygo.WindowOptions{
			Title:           "Ark",
			Width:           1180,
			Height:          760,
			MinWidth:        480,
			MinHeight:       360,
			BackgroundColor: "light-dark(#f6f7f9, #0f1115)", // 需与 gui.Theme 的页面底色保持一致
			StateKey:        "main",                         // 在上次关闭的位置打开
			Content:         ui.View(func() { gui.View(svc, runner) }),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// openService 打开记忆库，并创建指向本地模型服务（127.0.0.1:8970）的应用服务。
// 记忆库是数据目录下的 ark.db，与本地模型服务的权重（同一目录下的 models/）放在一起。
func openService() (*app.Service, *agent.Runner, error) {
	dir, err := sidecar.DataDir()
	if err != nil {
		return nil, nil, fmt.Errorf("找不到数据目录：%w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("创建数据目录 %s：%w", dir, err)
	}
	st, err := store.Open(filepath.Join(dir, "ark.db"))
	if err != nil {
		return nil, nil, fmt.Errorf("打不开记忆库：%w", err)
	}
	client := sidecar.NewClient(sidecar.DefaultPort)
	svc := app.NewService(st, client)
	runner := agent.NewRunnerWithService(st, agent.QueryEmbedder{Client: client}, svc, llm.NewRegistry(), nil)
	return svc, runner, nil
}
