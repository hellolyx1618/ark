package app

import (
	"github.com/egoist/mygo/ui"

	"ark/internal/chat"
	"ark/internal/importer"
	"ark/internal/media"
	"ark/internal/people"
	"ark/internal/personal"
	service "ark/internal/service"
	"ark/internal/settings"
	"ark/internal/sidecar"
	"ark/internal/thumbs"
	"ark/internal/uikit"
)

// newTestApp 按 main 的组装方式造一个外壳；runner 传 nil 时对话模块走示例数据。
func newTestApp(svc *service.Service, ps *personal.Store) *App {
	cache := thumbs.New(svc)
	ready := false
	if svc != nil {
		state, _ := svc.LocalServiceStatus()
		ready = state == sidecar.StateReady
	}
	sidecarReady := ui.NewSignal(ready)
	return New(Deps{
		Service:  svc,
		Sidecar:  sidecarReady,
		Thumbs:   cache,
		Chat:     chat.NewModel(svc, nil, cache),
		Media:    media.NewModel(svc, cache),
		People:   people.NewModel(svc, ps, cache),
		Importer: importer.NewModel(svc, sidecarReady),
		Settings: settings.NewModel(svc, ps, sidecarReady),
	})
}

// mount 画整个外壳：与真实窗口一样，标题栏、侧栏与内容区都在。
func mount(a *App) func() {
	return func() {
		c := ui.Current()
		c.SetThemes(uikit.Theme(false), uikit.Theme(true))
		root(a)
	}
}
