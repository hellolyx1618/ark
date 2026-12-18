package agent

import (
	"testing"

	"google.golang.org/adk/v2/model"

	"ark/internal/llm"
	"ark/internal/personal"
	"ark/internal/service"
	"ark/internal/sidecar"
	"ark/internal/store"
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

func (s *testServices) runnerDeps(registry *llm.Registry, ps *personal.Store) RunnerDeps {
	return RunnerDeps{
		Photos:        s.PhotoService,
		Conversations: s.ConversationService,
		Artifacts:     s.ArtifactService,
		Settings:      s.SettingsService,
		Imports:       s.ImportService,
		Files:         s.FileService,
		Registry:      registry,
		Personal:      ps,
	}
}

func newTestServices(t *testing.T, st *store.Store, client *sidecar.Client, photos *service.PhotoService) *testServices {
	t.Helper()
	settings, err := service.NewSettingsService(st, nil)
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
		LocalModelService:   service.NewLocalModelService(client, nil),
	}
}

func newTestService(t *testing.T, st *store.Store, client *sidecar.Client) *testServices {
	return newTestServices(t, st, client, service.NewPhotoService(st.Photos, client, nil))
}

func newTestRunnerWithModel(t *testing.T, st *store.Store, emb service.Embedder, mdl model.LLM) *Runner {
	t.Helper()
	photos := service.NewPhotoService(st.Photos, nil, emb)
	svc := newTestServices(t, st, nil, photos)
	r := NewRunner(svc.runnerDeps(nil, nil))
	r.model = mdl
	return r
}

func newTestPersonal(t *testing.T) *personal.Store {
	t.Helper()
	return newTestPersonalAt(t, t.TempDir())
}

func newTestPersonalAt(t *testing.T, dir string) *personal.Store {
	t.Helper()
	ps, err := personal.NewAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	return ps
}
