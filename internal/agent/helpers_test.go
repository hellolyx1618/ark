package agent

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	adktool "google.golang.org/adk/v2/tool"

	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/approval"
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
	guard    *approval.Guard
	sessions *service.ADKSessionService
}

func (s *testServices) Close() { s.ImportService.Close() }

func (s *testServices) runnerDeps(registry *llm.Registry, ps *contextfiles.Store) Deps {
	policy := NewPolicyService("", DefaultRunPolicy())
	var (
		personal agenttools.PersonalFiles
		owners   agenttools.OwnerLookup
	)
	if ps != nil {
		personal = ps
		owners = ps
	}
	catalog, err := agenttools.NewCatalog(
		agenttools.PhotoTools(agenttools.PhotoDeps{Photos: s.PhotoService, Owners: owners, Approval: s.guard, Policy: policy}),
		agenttools.FileTools(agenttools.FileDeps{Files: s.WorkspaceFileService, Personal: personal, Paths: s.paths, Approval: s.guard, Policy: policy}),
		agenttools.CommandTools(agenttools.CommandDeps{Files: s.WorkspaceFileService, Paths: s.paths, Approval: s.guard, Policy: policy}),
		agenttools.MemoryTools(agenttools.MemoryDeps{Personal: personal, Approval: s.guard, Policy: policy}),
		agenttools.ImageTools(agenttools.ImageDeps{Files: s.WorkspaceFileService, Settings: s.SettingsService, Paths: s.paths, Approval: s.guard, Policy: policy}),
		agenttools.ImportTaskTools(agenttools.ImportTaskDeps{Imports: s.ImportService, Approval: s.guard, Policy: policy}),
		agenttools.ArtifactTools(agenttools.ArtifactDeps{Artifacts: s.ArtifactService, Approval: s.guard, Policy: policy}),
	)
	if err != nil {
		panic(err)
	}
	return Deps{
		Conversations:  s.ConversationService,
		Sessions:       s.sessions,
		Artifacts:      s.ArtifactService,
		Settings:       s.SettingsService,
		WorkspaceFiles: s.WorkspaceFileService,
		Registry:       registry,
		ContextFiles:   ps,
		Catalog:        catalog,
		Policy:         policy,
	}
}

func newTestGuard(t *testing.T) *approval.Guard {
	t.Helper()
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	return guard
}

func newTestCatalog(t *testing.T, groups ...agenttools.Group) *agenttools.Catalog {
	t.Helper()
	catalog, err := agenttools.NewCatalog(groups...)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func catalogTool(t *testing.T, catalog *agenttools.Catalog, name string) adktool.Tool {
	t.Helper()
	for _, tl := range catalog.All() {
		if tl.Name() == name {
			return tl
		}
	}
	t.Fatalf("tool %q not found", name)
	return nil
}

type runnableTool interface {
	Run(agent.Context, any) (map[string]any, error)
}

// runCatalogTool 通过公开的 Tool.Run 入口执行内置工具，再把结果解码回合约结构体。
func runCatalogTool[T any](t *testing.T, catalog *agenttools.Catalog, ctx agent.Context, name string, args map[string]any) (T, error) {
	t.Helper()
	var out T
	tl, ok := catalogTool(t, catalog, name).(runnableTool)
	if !ok {
		t.Fatalf("tool %q is not runnable", name)
	}
	raw, err := tl.Run(ctx, args)
	if err != nil {
		return out, err
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out, nil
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
	guard, err := approval.NewGuard("", approval.WithProtectedPaths(paths.ControlFiles()...))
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
		guard:                guard,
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
