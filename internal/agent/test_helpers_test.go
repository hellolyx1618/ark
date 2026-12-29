package agent

import (
	"path/filepath"
	"testing"

	"google.golang.org/adk/v2/model"

	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
)

type testServices struct {
	*service.PhotoService
	*service.ConversationService
	*service.WorkspaceFileService
	*service.ImportService
	*service.SettingsService
	*service.LocalModelService
	*service.ArtifactService
	paths    config.Paths
	sessions *service.ADKSessionService
}

func (s *testServices) Close() { s.ImportService.Close() }

func (s *testServices) runnerDeps(registry *llm.Registry, ps *contextfiles.Store) RunnerDeps {
	return RunnerDeps{
		Photos:         s.PhotoService,
		Conversations:  s.ConversationService,
		Sessions:       s.sessions,
		Artifacts:      s.ArtifactService,
		Settings:       s.SettingsService,
		Imports:        s.ImportService,
		WorkspaceFiles: s.WorkspaceFileService,
		Registry:       registry,
		ContextFiles:   ps,
		Paths:          s.paths,
	}
}

func newTestServices(t *testing.T, st *store.Store, client *sidecar.Client, photos *service.PhotoService) *testServices {
	t.Helper()
	if photos != nil {
		photos.SetOriginalsDir(filepath.Join(t.TempDir(), "originals"))
	}
	paths, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	settings, err := service.NewSettingsService(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	imports, err := service.NewImportService(st.ImportTasks, st.Photos, client, photos)
	if err != nil {
		t.Fatal(err)
	}
	sessions := service.NewSessionService(st)
	return &testServices{
		PhotoService:         photos,
		ConversationService:  service.NewConversationService(st),
		WorkspaceFileService: service.NewWorkspaceFileService(st),
		ImportService:        imports,
		SettingsService:      settings,
		LocalModelService:    service.NewLocalModelService(client, nil, paths),
		ArtifactService:      service.NewArtifactService(st),
		paths:                paths,
		sessions:             sessions,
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

// mutateTestPolicy 在测试里基于当前快照改写策略并写回 PolicyService。
func mutateTestPolicy(r *Runner, mutate func(*RunPolicy)) {
	policy := r.policy.Snapshot()
	mutate(&policy)
	r.policy.Set(policy)
}

func newTestPersonal(t *testing.T) *contextfiles.Store {
	t.Helper()
	return newTestPersonalAt(t, t.TempDir())
}

func newTestPersonalAt(t *testing.T, dir string) *contextfiles.Store {
	t.Helper()
	ps, err := contextfiles.NewAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	return ps
}
