package app

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/chat"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/importer"
	"github.com/hellolyx1618/ark/internal/media"
	"github.com/hellolyx1618/ark/internal/people"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/settings"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/thumbs"
	"github.com/hellolyx1618/ark/internal/uikit"
)

type testServices struct {
	*service.PhotoService
	*service.ConversationService
	*service.WorkspaceFileService
	*service.ImportService
	*service.SettingsService
	*service.LocalModelService
}

func (s *testServices) Close() { s.ImportService.Close() }

func newTestServices(t *testing.T, st *store.Store, client *sidecar.Client, manager service.LocalServiceManager) *testServices {
	t.Helper()
	paths, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	photos := service.NewPhotoService(st.Photos, client, nil)
	photos.SetOriginalsDir(filepath.Join(t.TempDir(), "originals"))
	settings, err := service.NewSettingsService(st, manager)
	if err != nil {
		t.Fatal(err)
	}
	imports, err := service.NewImportService(st.ImportTasks, st.Photos, client, photos)
	if err != nil {
		t.Fatal(err)
	}
	return &testServices{
		PhotoService:         photos,
		ConversationService:  service.NewConversationService(st),
		WorkspaceFileService: service.NewWorkspaceFileService(st),
		ImportService:        imports,
		SettingsService:      settings,
		LocalModelService:    service.NewLocalModelService(client, manager, paths),
	}
}

func newTestService(t *testing.T, st *store.Store, client *sidecar.Client) *testServices {
	return newTestServices(t, st, client, nil)
}

func newTestServiceWithManager(t *testing.T, st *store.Store, client *sidecar.Client, manager service.LocalServiceManager) *testServices {
	return newTestServices(t, st, client, manager)
}

func newTestPersonal(t *testing.T) *contextfiles.Store {
	t.Helper()
	ps, err := contextfiles.NewAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

// newTestApp 按 main 的组装方式造一个外壳；runner 传 nil 时对话模块走示例数据。
func newTestApp(svc *testServices, ps *contextfiles.Store) *App {
	var photos *service.PhotoService
	var conversations *service.ConversationService
	var imports *service.ImportService
	var settingsSvc *service.SettingsService
	var local *service.LocalModelService
	if svc != nil {
		photos = svc.PhotoService
		conversations = svc.ConversationService
		imports = svc.ImportService
		settingsSvc = svc.SettingsService
		local = svc.LocalModelService
	}
	cache := thumbs.New(photos)
	paths, _ := config.Load()
	ready := false
	if local != nil {
		state, _ := local.LocalServiceStatus()
		ready = state == sidecar.StateReady
	}
	sidecarReady := ui.NewSignal(ready)
	return New(Deps{
		LocalModels: local,
		Sidecar:     sidecarReady,
		Thumbs:      cache,
		Chat:        chat.NewModel(photos, conversations, nil, cache, paths),
		Media:       media.NewModel(photos, cache),
		People:      people.NewModel(photos, ps, cache),
		Importer:    importer.NewModel(imports, photos, local, sidecarReady),
		Settings:    settings.NewModel(settingsSvc, local, ps, sidecarReady),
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
