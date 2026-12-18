package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"ark/internal/chat"
	"ark/internal/importer"
	"ark/internal/media"
	"ark/internal/people"
	"ark/internal/personal"
	"ark/internal/service"
	"ark/internal/settings"
	"ark/internal/sidecar"
	"ark/internal/store"
	"ark/internal/thumbs"
	"ark/internal/uikit"
)

type testServices struct {
	*service.PhotoService
	*service.ConversationService
	*service.ArtifactService
	*service.FileService
	*service.ImportService
	*service.SettingsService
	*service.LocalModelService
}

func (s *testServices) Close() { s.ImportService.Close() }

func newTestServices(t *testing.T, st *store.Store, client *sidecar.Client, manager service.LocalServiceManager) *testServices {
	t.Helper()
	photos := service.NewPhotoService(st.Photos, client, nil)
	settings, err := service.NewSettingsService(st, manager)
	if err != nil {
		t.Fatal(err)
	}
	imports, err := service.NewImportService(st, client, photos)
	if err != nil {
		t.Fatal(err)
	}
	return &testServices{
		PhotoService:        photos,
		ConversationService: service.NewConversationService(st),
		ArtifactService:     service.NewArtifactService(st),
		FileService:         service.NewFileService(st),
		ImportService:       imports,
		SettingsService:     settings,
		LocalModelService:   service.NewLocalModelService(client, manager),
	}
}

func newTestService(t *testing.T, st *store.Store, client *sidecar.Client) *testServices {
	return newTestServices(t, st, client, nil)
}

func newTestServiceWithManager(t *testing.T, st *store.Store, client *sidecar.Client, manager service.LocalServiceManager) *testServices {
	return newTestServices(t, st, client, manager)
}

func newTestPersonal(t *testing.T) *personal.Store {
	t.Helper()
	ps, err := personal.NewAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

// newTestApp 按 main 的组装方式造一个外壳；runner 传 nil 时对话模块走示例数据。
func newTestApp(svc *testServices, ps *personal.Store) *App {
	var photos *service.PhotoService
	var conversations *service.ConversationService
	var artifacts *service.ArtifactService
	var imports *service.ImportService
	var settingsSvc *service.SettingsService
	var local *service.LocalModelService
	if svc != nil {
		photos = svc.PhotoService
		conversations = svc.ConversationService
		artifacts = svc.ArtifactService
		imports = svc.ImportService
		settingsSvc = svc.SettingsService
		local = svc.LocalModelService
	}
	cache := thumbs.New(photos, artifacts)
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
		Chat:        chat.NewModel(photos, artifacts, conversations, nil, cache),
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
