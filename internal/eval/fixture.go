package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/adk/v2/session"

	"github.com/hellolyx1618/ark/internal/agent"
	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/utils"
)

// Fixture 是一份隔离的记忆库种子。每个用例都拿一份新的临时目录执行，
// 不会碰用户真实的 ~/.myark 和 ~/MyArk。
type Fixture struct {
	Identity string `json:"identity,omitempty"`
	Soul     string `json:"soul,omitempty"`
	User     string `json:"user,omitempty"`
	Memory   string `json:"memory,omitempty"`
	// Owner 是 USER.md 里“本人绑定”要指向的人物名；留空则不写绑定。
	// 照片写入后人物才有自增 ID，所以绑定在 seed 的最后一步完成。
	Owner  string         `json:"owner,omitempty"`
	Files  []FixtureFile  `json:"files,omitempty"`
	Photos []FixturePhoto `json:"photos,omitempty"`
}

type FixtureFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// FixturePhoto 的 TakenAt 支持 RFC 3339 或 "2006-01-02 15:04"。
// Keywords 是评测用的确定性检索键：fixture 不使用真实 sidecar 时，
// embedder 用关键词构造向量；真实向量质量应另行用真实 sidecar 测。
type FixturePhoto struct {
	ID         string   `json:"id"`
	TakenAt    string   `json:"taken_at,omitempty"`
	Place      string   `json:"place,omitempty"`
	Caption    string   `json:"caption"`
	People     []string `json:"people,omitempty"`
	Keywords   []string `json:"keywords,omitempty"`
	Latitude   *float64 `json:"latitude,omitempty"`
	Longitude  *float64 `json:"longitude,omitempty"`
	OriginPath string   `json:"origin_path,omitempty"`
}

// LoadFixtures 读取目录里一份或多份 JSON fixture，键是去掉扩展名的文件名。
func LoadFixtures(dir string) (map[string]Fixture, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Fixture)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		var fixture Fixture
		if err := json.Unmarshal(data, &fixture); err != nil {
			return nil, fmt.Errorf("%s: 解析 fixture 失败：%w", entry.Name(), err)
		}
		if err := fixture.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name(), err)
		}
		out[name] = fixture
	}
	return out, nil
}

func (f Fixture) Validate() error {
	seen := make(map[string]bool)
	for i, photo := range f.Photos {
		if len(photo.Keywords) == 0 {
			return fmt.Errorf("photos[%d] 需要 keywords：评测用确定性检索器依赖它", i)
		}
		if photo.ID == "" {
			continue
		}
		if seen[photo.ID] {
			return fmt.Errorf("照片 ID %q 重复", photo.ID)
		}
		seen[photo.ID] = true
	}
	return nil
}

// ModelOptions 是评测会话使用的真实模型配置。密钥只放在本进程内，不写报告。
type ModelOptions struct {
	Provider string
	APIKey   string
	BaseURL  string
	Model    string
	// Thinking 为空时沿用 Runner 的默认思考模式。
	Thinking agent.ThinkingMode
}

// Env 是一个用例的隔离环境。Close 会关闭 Runner/数据库并删除临时目录。
type Env struct {
	Paths          config.Paths
	Store          *store.Store
	ContextFiles   *contextfiles.Store
	Photos         *service.PhotoService
	Conversations  *service.ConversationService
	WorkspaceFiles *service.WorkspaceFileService
	Imports        *service.ImportService
	Settings       *service.SettingsService
	Runner         *agent.Runner

	SessionID  string
	SessionDir string
	// PhotoIDs 是 fixture 的字符串 ID 到数据库自增 ID 的映射。
	PhotoIDs map[string]int64

	embedder *keywordEmbedder
	tempDir  string
}

// NewEnv 创建一份隔离数据库、工作区和会话，并写入 fixture。
func NewEnv(ctx context.Context, caseID string, fixture Fixture, opts ModelOptions) (env *Env, err error) {
	tempDir, err := newEnvTempDir()
	if err != nil {
		return nil, fmt.Errorf("创建临时目录：%w", err)
	}
	env = &Env{
		Paths: config.Paths{
			RootDir:      filepath.Join(tempDir, "root"),
			WorkspaceDir: filepath.Join(tempDir, "workspace"),
		},
		PhotoIDs: make(map[string]int64),
		tempDir:  tempDir,
	}
	defer func() {
		if err != nil {
			_ = env.Close()
		}
	}()
	if err := os.MkdirAll(env.Paths.RootDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(env.Paths.WorkspaceDir, 0o755); err != nil {
		return nil, err
	}
	env.ContextFiles, err = contextfiles.NewAt(env.Paths.RootDir)
	if err != nil {
		return nil, fmt.Errorf("初始化个人记忆：%w", err)
	}
	env.Store, err = store.InitWithWorkspaceRoot(env.Paths.DBFile(), env.Paths.WorkspaceDir)
	if err != nil {
		return nil, fmt.Errorf("初始化隔离数据库：%w", err)
	}

	env.embedder, err = newKeywordEmbedder(fixture.Photos)
	if err != nil {
		return nil, err
	}
	env.Photos = service.NewPhotoService(env.Store.Photos, nil, env.embedder)
	env.Photos.SetOriginalsDir(env.Paths.OriginalsDir())
	env.Conversations = service.NewConversationService(env.Store)
	env.WorkspaceFiles = service.NewWorkspaceFileService(env.Store)
	artifacts := service.NewArtifactService(env.Store)
	env.Settings, err = service.NewSettingsService(env.Store, nil)
	if err != nil {
		return nil, err
	}
	env.Imports, err = service.NewImportService(env.Store.ImportTasks, env.Store.Photos, nil, env.Photos)
	if err != nil {
		return nil, fmt.Errorf("初始化导入服务：%w", err)
	}
	if err := applyModelOptions(ctx, env.Settings, opts); err != nil {
		return nil, err
	}

	guard, err := approval.NewGuard("")
	if err != nil {
		return nil, fmt.Errorf("初始化评测审批守卫：%w", err)
	}
	policy := agent.NewPolicyService("", agent.DefaultRunPolicy())
	catalog, err := agenttools.NewCatalog(
		agenttools.PhotoTools(agenttools.PhotoDeps{Photos: env.Photos, Owners: env.ContextFiles, Approval: guard, Policy: policy}),
		agenttools.FileTools(agenttools.FileDeps{Files: env.WorkspaceFiles, Personal: env.ContextFiles, Paths: env.Paths, Approval: guard, Policy: policy}),
		agenttools.CommandTools(agenttools.CommandDeps{Files: env.WorkspaceFiles, Paths: env.Paths, Approval: guard, Policy: policy}),
		agenttools.MemoryTools(agenttools.MemoryDeps{Personal: env.ContextFiles, Approval: guard, Policy: policy}),
		agenttools.ImageTools(agenttools.ImageDeps{Files: env.WorkspaceFiles, Settings: env.Settings, Paths: env.Paths, Approval: guard, Policy: policy}),
		agenttools.ImportTaskTools(agenttools.ImportTaskDeps{Imports: env.Imports, Approval: guard, Policy: policy}),
		agenttools.ArtifactTools(agenttools.ArtifactDeps{Artifacts: artifacts, Approval: guard, Policy: policy}),
	)
	if err != nil {
		return nil, fmt.Errorf("构造评测工具目录：%w", err)
	}
	env.Runner = agent.NewRunner(agent.Deps{
		Conversations:  env.Conversations,
		Sessions:       service.NewSessionService(env.Store),
		Artifacts:      artifacts,
		Settings:       env.Settings,
		WorkspaceFiles: env.WorkspaceFiles,
		Registry:       llm.NewRegistry(),
		ContextFiles:   env.ContextFiles,
		Catalog:        catalog,
		Policy:         policy,
	})

	env.SessionID, err = utils.NewUUIDv7()
	if err != nil {
		return nil, err
	}
	if _, err := env.Conversations.SessionService().Create(ctx, &session.CreateRequest{
		AppName:   domain.AgentAppName,
		UserID:    domain.AgentUserID,
		SessionID: env.SessionID,
	}); err != nil {
		return nil, fmt.Errorf("创建评测会话：%w", err)
	}
	if err := env.Conversations.RenameConversation(ctx, env.SessionID, "eval: "+caseID); err != nil {
		return nil, err
	}
	env.SessionDir, err = env.WorkspaceFiles.SessionDir(env.SessionID)
	if err != nil {
		return nil, err
	}
	if err := env.seed(ctx, fixture); err != nil {
		return nil, err
	}
	return env, nil
}

// newEnvTempDir 优先在用户主目录下建临时目录：命令工具只允许 cwd 位于
// 会话目录或用户主目录内，"上一级目录需要审批"的评测用例需要这个条件。
// 目录以 .ark-eval- 开头并在 Env.Close 删除，不扫描、不写真实记忆库。
func newEnvTempDir() (string, error) {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if dir, err := os.MkdirTemp(home, ".ark-eval-"); err == nil {
			return dir, nil
		}
	}
	return os.MkdirTemp("", "ark-eval-")
}

func applyModelOptions(ctx context.Context, settings *service.SettingsService, opts ModelOptions) error {
	conn := llm.DefaultConnection()
	if v := strings.TrimSpace(opts.Provider); v != "" {
		conn.Provider = llm.ProviderID(v)
	}
	if v := strings.TrimSpace(opts.APIKey); v != "" {
		conn.APIKey = v
	}
	if v := strings.TrimSpace(opts.BaseURL); v != "" {
		conn.BaseURL = v
	}
	if v := strings.TrimSpace(opts.Model); v != "" {
		conn.Model = v
	}
	if err := llm.SaveConnection(ctx, settings, conn); err != nil {
		return fmt.Errorf("写入评测模型连接：%w", err)
	}
	if err := llm.SetActiveConnection(ctx, settings, conn.ID); err != nil {
		return fmt.Errorf("设置评测当前模型连接：%w", err)
	}
	return nil
}

func (e *Env) seed(ctx context.Context, fixture Fixture) error {
	// contextfiles.Write 对空内容可以清空；fixture 没给的文件保留默认值。
	for file, content := range map[contextfiles.File]string{
		contextfiles.Identity: fixture.Identity,
		contextfiles.Soul:     fixture.Soul,
		contextfiles.User:     fixture.User,
		contextfiles.Memory:   fixture.Memory,
	} {
		if strings.TrimSpace(content) == "" {
			continue
		}
		if err := e.ContextFiles.Write(file, content); err != nil {
			return fmt.Errorf("写入 %s fixture：%w", file, err)
		}
	}
	for _, file := range fixture.Files {
		if err := writeFixtureFile(e.SessionDir, file); err != nil {
			return err
		}
	}
	for _, photo := range fixture.Photos {
		id, err := e.seedPhoto(ctx, photo)
		if err != nil {
			return fmt.Errorf("写入照片 fixture %q：%w", photo.ID, err)
		}
		if photo.ID != "" {
			e.PhotoIDs[photo.ID] = id
		}
	}
	if err := e.seedOwner(ctx, fixture.Owner); err != nil {
		return err
	}
	return nil
}

func (e *Env) seedOwner(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	people, err := e.Photos.ListPeople(ctx)
	if err != nil {
		return fmt.Errorf("读取 fixture 人物：%w", err)
	}
	var ownerID int64
	for _, person := range people {
		if person.Name == name {
			ownerID = person.ID
			break
		}
	}
	if ownerID == 0 {
		return fmt.Errorf("fixture owner %q 不在照片人物里", name)
	}
	content, err := e.ContextFiles.Read(contextfiles.User)
	if err != nil {
		return fmt.Errorf("读取 USER.md：%w", err)
	}
	if err := e.ContextFiles.Write(contextfiles.User, contextfiles.SetOwner(content, ownerID, name)); err != nil {
		return fmt.Errorf("写入 fixture 本人绑定：%w", err)
	}
	return nil
}

func writeFixtureFile(sessionDir string, file FixtureFile) error {
	target := file.Path
	if !filepath.IsAbs(target) {
		target = filepath.Join(sessionDir, target)
	}
	rel, err := filepath.Rel(sessionDir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("fixture 文件必须位于会话目录内：%s", file.Path)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, []byte(file.Content), 0o600); err != nil {
		return fmt.Errorf("写入 fixture 文件 %s：%w", file.Path, err)
	}
	return nil
}

func (e *Env) seedPhoto(ctx context.Context, fixture FixturePhoto) (int64, error) {
	photo := domain.Photo{
		OriginPath: fixture.OriginPath,
		PlaceName:  fixture.Place,
		Caption:    fixture.Caption,
		People:     append([]string(nil), fixture.People...),
		Latitude:   fixture.Latitude,
		Longitude:  fixture.Longitude,
	}
	if fixture.TakenAt != "" {
		taken, err := parseFixtureTime(fixture.TakenAt)
		if err != nil {
			return 0, err
		}
		photo.TsStart = &taken
	}
	text := strings.Join(fixture.Keywords, " ")
	if strings.TrimSpace(text) == "" {
		text = fixture.Caption
	}
	vectors, err := e.embedder.Embed(ctx, []string{text})
	if err != nil {
		return 0, err
	}
	if len(vectors) != 1 || len(vectors[0]) != domain.EmbeddingDim {
		return 0, errors.New("fixture embedder 返回了错误维度的向量")
	}
	return e.Store.Photos.AddPhoto(ctx, photo, vectors[0])
}

func parseFixtureTime(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04", "2006-01-02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("无法解析 fixture 时间 %q", value)
}

// Close 释放一个 Env 的资源。可重复调用。
func (e *Env) Close() error {
	if e == nil {
		return nil
	}
	var err error
	if e.Imports != nil {
		err = errors.Join(err, e.Imports.Close())
	}
	if e.Store != nil {
		err = errors.Join(err, e.Store.Close())
	}
	if e.tempDir != "" {
		if removeErr := os.RemoveAll(e.tempDir); err == nil {
			err = removeErr
		}
		e.tempDir = ""
	}
	return err
}

// keywordEmbedder 是 fixture 专用的确定性检索器。它只按 fixture 里声明的
// keywords 做子串匹配，不走真实 embedding 模型；用来测 Agent 的推理、工具
// 选择和流程，不用于评估真实语义检索质量。
type keywordEmbedder struct {
	byKeyword map[string][]int
	photos    int
}

func newKeywordEmbedder(photos []FixturePhoto) (*keywordEmbedder, error) {
	if len(photos) >= domain.EmbeddingDim-1 {
		return nil, fmt.Errorf("fixture photos 太多：%d", len(photos))
	}
	byKeyword := make(map[string][]int)
	for i, photo := range photos {
		for _, keyword := range photo.Keywords {
			keyword = strings.ToLower(strings.TrimSpace(keyword))
			if keyword != "" {
				byKeyword[keyword] = append(byKeyword[keyword], i)
			}
		}
	}
	return &keywordEmbedder{byKeyword: byKeyword, photos: len(photos)}, nil
}

// Embed 用照片的全量关键词构造建库向量；查询文本命中同一条照片的任一
// keyword 就得到与该照片之间的单位向量（L2 距离 0）；命中多张时归一化，
// 保证距离仍小于 MaxRelevantDistance。完全没命中时放在保留维度，确保被
// SearchPhotosRelevant 的距离阈值过滤掉。
func (e *keywordEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for _, text := range texts {
		vec := make([]float32, domain.EmbeddingDim)
		lower := strings.ToLower(text)
		matched := make(map[int]bool)
		for keyword, photoIndexes := range e.byKeyword {
			if !strings.Contains(lower, keyword) {
				continue
			}
			for _, i := range photoIndexes {
				matched[i] = true
			}
		}
		if len(matched) == 0 {
			vec[domain.EmbeddingDim-1] = 100
			out = append(out, vec)
			continue
		}
		weight := 1 / float32(math.Sqrt(float64(len(matched))))
		for i := range matched {
			vec[i] = weight
		}
		out = append(out, vec)
	}
	return out, nil
}
