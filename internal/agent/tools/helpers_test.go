package tools

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/sidecar"
	"github.com/hellolyx1618/ark/internal/store"
)

func newTestGuard(t *testing.T) *approval.Guard {
	t.Helper()
	guard, err := approval.NewGuard("")
	if err != nil {
		t.Fatal(err)
	}
	return guard
}

func mustCatalog(t *testing.T, groups ...Group) *Catalog {
	t.Helper()
	catalog, err := NewCatalog(groups...)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

// newFullTestCatalog 用空壳服务构造覆盖全部领域的 Catalog，供注册、元数据与体积测试使用。
func newFullTestCatalog(t *testing.T, guard *approval.Guard, paths config.Paths) *Catalog {
	t.Helper()
	personal := &contextfiles.Store{}
	files := new(service.WorkspaceFileService)
	return mustCatalog(t,
		PhotoTools(PhotoDeps{Photos: new(service.PhotoService), Approval: guard}),
		FileTools(FileDeps{Files: files, Personal: personal, Paths: paths, Approval: guard}),
		CommandTools(CommandDeps{Files: files, Approval: guard}),
		MemoryTools(MemoryDeps{Personal: personal, Approval: guard}),
		ImageTools(ImageDeps{Files: files, Settings: new(service.SettingsService), Paths: paths, Approval: guard}),
		ImportTaskTools(ImportTaskDeps{Imports: new(service.ImportService), Approval: guard}),
		ArtifactTools(ArtifactDeps{Artifacts: new(service.ArtifactService), Approval: guard}),
	)
}

type testServices struct {
	*service.PhotoService
	*service.ConversationService
	*service.WorkspaceFileService
	*service.ImportService
	*service.SettingsService
	*service.LocalModelService
	sessions *service.ADKSessionService
}

func (s *testServices) Close() { s.ImportService.Close() }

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
		sessions:             sessions,
	}
}

func newTestService(t *testing.T, st *store.Store, client *sidecar.Client) *testServices {
	return newTestServices(t, st, client, service.NewPhotoService(st.Photos, client, nil))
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

func testPaths(t *testing.T) config.Paths {
	t.Helper()
	paths, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

// testToolContext 给直接调用工具方法的测试提供会话与人工确认能力。
// 嵌入的 agent.Context 仅用于满足接口；测试只会走下面显式实现的方法。
type testToolContext struct {
	agent.Context
	base         context.Context
	sessionID    string
	callID       string
	artifacts    agent.Artifacts
	confirmation *toolconfirmation.ToolConfirmation
	actions      *session.EventActions
	hints        []string
	payloads     []map[string]any
}

func newTestToolContext(sessionID string) *testToolContext {
	return &testToolContext{base: context.Background(), sessionID: sessionID}
}

func (c *testToolContext) Deadline() (time.Time, bool) { return c.base.Deadline() }
func (c *testToolContext) Done() <-chan struct{}       { return c.base.Done() }
func (c *testToolContext) Err() error                  { return c.base.Err() }
func (c *testToolContext) Value(key any) any           { return c.base.Value(key) }

func (c *testToolContext) WithAgentTimeout(timeout time.Duration) (agent.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(c.base, timeout)
	clone := *c
	clone.base = ctx
	return &clone, cancel
}

func (c *testToolContext) SessionID() string { return c.sessionID }

func (c *testToolContext) FunctionCallID() string { return c.callID }

func (c *testToolContext) Artifacts() agent.Artifacts { return c.artifacts }

func (c *testToolContext) Actions() *session.EventActions {
	if c.actions == nil {
		c.actions = &session.EventActions{}
	}
	return c.actions
}

func (c *testToolContext) ToolConfirmation() *toolconfirmation.ToolConfirmation {
	return c.confirmation
}

func (c *testToolContext) RequestConfirmation(hint string, payload any) error {
	c.hints = append(c.hints, hint)
	if m, ok := payload.(map[string]any); ok {
		c.payloads = append(c.payloads, m)
	}
	return nil
}

// toolMetaByName 在测试里从工具自身携带的 MetaProvider 读取元数据。
func toolMetaByName(t *testing.T, catalog *Catalog, name string) ToolMeta {
	t.Helper()
	for _, tl := range catalog.All() {
		if tl.Name() != name {
			continue
		}
		provider, ok := tl.(MetaProvider)
		if !ok {
			t.Fatalf("tool %q does not implement MetaProvider", name)
		}
		return provider.Meta()
	}
	t.Fatalf("tool %q not found", name)
	return ToolMeta{}
}
