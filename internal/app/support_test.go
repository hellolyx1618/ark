package app

import (
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

import (
	"github.com/egoist/mygo/ui"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/regions"
	"github.com/hellolyx1618/ark/internal/regions/regionstest"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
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
	paths, _ := config.Load()
	return New(Deps{
		LocalModels:     local,
		Photos:          photos,
		Conversations:   conversations,
		Imports:         imports,
		Personal:        ps,
		Paths:           paths,
		SettingsService: settingsSvc,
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

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ark-app-regions-")
	if err != nil {
		panic(err)
	}
	regions.SetRegionDataFile(regionstest.Write(dir))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// writeTestPhoto 在测试临时目录里生成一张可解码的 JPEG，并返回它的路径。
// 测试只需要能解码的图片，不依赖任何外部素材。
func writeTestPhoto(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	fill := color.RGBA{R: uint8(len(name) * 23), G: 128, B: 200, A: 255}
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			img.SetRGBA(x, y, fill)
		}
	}
	if err := jpeg.Encode(f, img, nil); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
