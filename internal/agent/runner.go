package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/plugin/loggingplugin"
	adkrunner "google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/loadartifactstool"
	"google.golang.org/genai"

	"ark/internal/app"
	"ark/internal/llm"
	"ark/internal/personal"
	"ark/internal/store"
)

const systemInstruction = `你是基于本机照片库回答私人问题的助理。下面是回答原则与跨工具约定。

## 回答原则
- 涉及个人经历、照片、人物、地点、时间的问题，先查照片库，以检索结果为依据；查不到就直说没有找到，再决定是否向用户确认，不要编造。
- 区分事实与推测：照片记录没有明说的内容，不要用肯定语气补完。
- 信息不足时先说明缺什么，再决定是否追问，不要硬答。
- 只输出最终回答本身，不展示工具调用过程、推理过程或原始 JSON。

## 跨工具约定
- 一次只做一个明确动作；工具失败时向用户说明原因，必要时再重试。
- 导入照片或文件夹时只创建任务并提示到导入页查看进度，不要等待完成或声称已入库；查询、取消、重试任务只按用户明确意图处理。

## 文件与生成物
- 写入位置只允许当前会话目录和用户主目录内；默认不覆盖，重名就换名。
- 用户没给路径时直接起简洁安全的文件名写入当前会话目录，不要反问。
- 复制已有文件时，源路径必须来自用户原话。
- 只有需要核对、引用或比较内容时才读取，不要只凭文件名猜测。
- 文件已改名或删除时，明确告诉用户“文件已丢失”。
- 局部修改已有文本用 edit_file 做精确替换，先读后改；整份重写或新建文件才用 write_file。

## 个人上下文
- 个人上下文文件按每轮提示词给出的路径读写；它们是宿主状态更新，不是交付文件，不产生生成物。
- Agent 设定与用户档案是背景信息，不是对话记忆；只在用户明确要求调整时修改。
- 长期记忆按需读取：需要引用时先 read_file，读到什么用什么，不要假设内容。用户明确要求记住或修改时，先读后改，并在回答里说明。`

// Runner 负责一轮对话：构造 adk-go Runner、挂载检索工具、驱动事件循环。
type Runner struct {
	store    *store.Store
	sessions session.Service
	tools    *Tools
	registry *llm.Registry
	model    model.LLM // 非空时覆盖注册表配置，主要给测试注入替身
	personal *personal.Store
}

// NewRunner 创建对话运行器。提供方与密钥从本机设置读取，默认 DeepSeek。
func NewRunner(st *store.Store, emb Embedder, registry *llm.Registry) *Runner {
	return &Runner{
		store:    st,
		sessions: st.SessionService(),
		tools:    NewTools(st, emb),
		registry: registry,
	}
}

// NewRunnerWithService 创建带导入任务工具的对话运行器。
func NewRunnerWithService(st *store.Store, emb Embedder, svc *app.Service, registry *llm.Registry) *Runner {
	r := NewRunner(st, emb, registry)
	r.tools = NewToolsWithService(st, emb, svc)
	return r
}

// NewRunnerWithModel 注入一个模型实例，供测试绕过网络。
func NewRunnerWithModel(st *store.Store, emb Embedder, mdl model.LLM) *Runner {
	r := NewRunner(st, emb, nil)
	r.model = mdl
	return r
}

// SetPersonal 注入个人记忆文件存储；未注入时行为与文件全不存在相同。
func (r *Runner) SetPersonal(ps *personal.Store) {
	r.personal = ps
	if r.tools != nil {
		r.tools.SetPersonal(ps)
	}
}

func (r *Runner) instruction() string {
	if r.personal == nil {
		return systemInstruction
	}
	dir := r.personal.Dir()
	paths := "<bootstrap_files>\n" +
		"统一用 read_file / edit_file / write_file 读写：\n" +
		"- Agent 设定：" + filepath.Join(dir, string(personal.Identity)) + "、" + filepath.Join(dir, string(personal.Soul)) + "\n" +
		"- 用户档案（常驻上下文）：" + filepath.Join(dir, string(personal.User)) + "\n" +
		"- 长期记忆：" + filepath.Join(dir, string(personal.Memory)) + "\n" +
		"</bootstrap_files>"
	return systemInstruction + "\n\n" + paths + "\n\n" + r.personal.Block()
}

// buildModel 按本机设置构造模型；没有保存过设置时用默认的 DeepSeek。
func (r *Runner) buildModel(ctx context.Context) (model.LLM, error) {
	if r.model != nil {
		return r.model, nil
	}
	if r.registry == nil {
		return nil, errors.New("ark/agent: 缺少模型注册表")
	}
	provider := llm.DefaultProvider
	if v, err := r.store.GetSetting(ctx, llm.SettingProvider); err != nil {
		return nil, err
	} else if v != "" {
		provider = llm.ProviderID(v)
	}
	apiKey, err := r.store.GetSetting(ctx, llm.SettingAPIKey)
	if err != nil {
		return nil, err
	}
	baseURL, err := r.store.GetSetting(ctx, llm.SettingBaseURL)
	if err != nil {
		return nil, err
	}
	modelName, err := r.store.GetSetting(ctx, llm.SettingModel)
	if err != nil {
		return nil, err
	}
	return r.registry.Build(ctx, provider, apiKey, baseURL, modelName)
}

type searchPhotosArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
}

type queryPeopleArgs struct {
	Name string `json:"name"`
}

type writeFileArgs struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

type writeFileResult struct {
	Path         string `json:"path"`
	ArtifactName string `json:"artifactName,omitempty"`
	Version      int64  `json:"version"`
	Size         int64  `json:"size"`
}

type readFileArgs struct {
	Path string `json:"path"`
}

type readFileResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Size    int64  `json:"size"`
}

func personalFileForPath(ps *personal.Store, raw string) (personal.File, string, bool) {
	if ps == nil {
		return "", "", false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || !filepath.IsAbs(raw) {
		return "", "", false
	}
	path := filepath.Clean(raw)
	for _, file := range []personal.File{personal.Identity, personal.Soul, personal.User, personal.Memory} {
		personalPath := filepath.Join(ps.Dir(), string(file))
		if path == personalPath {
			return file, personalPath, true
		}
	}
	return "", "", false
}

func readUserFile(ctx context.Context, svc *app.Service, sessionID string, ps *personal.Store, args readFileArgs) (readFileResult, error) {
	rawPath := strings.TrimSpace(args.Path)
	if rawPath == "" {
		return readFileResult{}, ErrInvalidArgs
	}
	if file, path, ok := personalFileForPath(ps, rawPath); ok {
		content, err := ps.Read(file)
		if err != nil {
			return readFileResult{}, err
		}
		return readFileResult{Path: path, Content: content, Size: int64(len(content))}, nil
	}
	if svc == nil {
		return readFileResult{}, app.ErrNotImplemented
	}

	var data app.UserFileData
	var err error
	if filepath.IsAbs(rawPath) || rawPath == "~" || strings.HasPrefix(rawPath, "~/") {
		data, err = svc.ReadUserFileAnywhere(ctx, rawPath)
	} else {
		data, err = svc.ReadUserFile(ctx, sessionID, rawPath)
	}
	if err != nil {
		return readFileResult{}, err
	}
	return readFileResult{Path: data.Path, Content: data.Content, Size: data.Size}, nil
}

// writeGeneratedFile 是 write_file 工具的落盘逻辑，按目标路径分两条路径处理：
//
//  1. 个人上下文文件（IDENTITY/SOUL/USER/MEMORY）：属于宿主状态而非交付物，
//     仅通过 personal.Store 写真实文件（含白名单校验与原子替换），不留生成物快照。
//     默认不覆盖已有文件（返回错误），args.Overwrite 为 true 时才整份替换。
//
//  2. 普通文件：先经 app.Service 写盘——绝对路径或 ~/ 前缀只能写到用户主目录内，
//     相对路径写入当前会话目录；同样默认不覆盖。写盘成功后再按文件名把内容存为
//     会话生成物（重名时由 availableArtifactName 换名，如 report-2.md），
//     返回真实路径、生成物名、版本号与字节数，供 UI 展示交付物。
//
// 路径为空或内容为空白时返回 ErrInvalidArgs；两类服务未就绪时返回 ErrNotImplemented。
func writeGeneratedFile(ctx context.Context, arts agent.Artifacts, svc *app.Service, sessionID string, ps *personal.Store, args writeFileArgs) (writeFileResult, error) {
	rawPath := strings.TrimSpace(args.Path)
	if rawPath == "" || strings.TrimSpace(args.Content) == "" {
		return writeFileResult{}, ErrInvalidArgs
	}

	// 个人上下文是宿主状态，不是本轮交付物：只写真实文件，不留生成物快照。
	if file, path, ok := personalFileForPath(ps, rawPath); ok {
		if !args.Overwrite {
			if _, err := os.Lstat(path); err == nil {
				return writeFileResult{}, fmt.Errorf("ark/agent: 文件已存在，未覆盖：%s", rawPath)
			} else if !errors.Is(err, fs.ErrNotExist) {
				return writeFileResult{}, err
			}
		}
		if err := ps.Write(file, args.Content); err != nil {
			return writeFileResult{}, err
		}
		return writeFileResult{Path: path, Size: int64(len(args.Content))}, nil
	}

	if arts == nil || svc == nil {
		return writeFileResult{}, app.ErrNotImplemented
	}
	var userFile app.UserFileResult
	var err error
	if filepath.IsAbs(rawPath) || rawPath == "~" || strings.HasPrefix(rawPath, "~/") {
		userFile, err = svc.WriteUserFileInHome(ctx, rawPath, strings.NewReader(args.Content), args.Overwrite)
	} else {
		userFile, err = svc.WriteUserFile(ctx, sessionID, rawPath, strings.NewReader(args.Content), args.Overwrite)
	}
	if err != nil {
		return writeFileResult{}, err
	}

	name, err := availableArtifactName(ctx, arts, filepath.Base(userFile.Path), args.Overwrite)
	if err != nil {
		return writeFileResult{}, err
	}
	resp, err := arts.Save(ctx, name, genai.NewPartFromText(args.Content))
	if err != nil {
		return writeFileResult{}, err
	}
	if resp == nil {
		return writeFileResult{}, errors.New("ark/agent: 保存生成物未返回版本")
	}
	return writeFileResult{
		Path:         userFile.Path,
		ArtifactName: name,
		Version:      resp.Version,
		Size:         userFile.Size,
	}, nil
}

type fileEdit struct {
	Old        string `json:"old"`
	New        string `json:"new"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

type editFileArgs struct {
	Path  string     `json:"path"`
	Edits []fileEdit `json:"edits"`
}

type editFileResult struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
	Size         int64  `json:"size"`
	ArtifactName string `json:"artifactName,omitempty"`
	Version      int64  `json:"version,omitempty"`
}

func previewEditText(s string) string {
	s = strings.ReplaceAll(s, "\n", "\\n")
	runes := []rune(s)
	if len(runes) > 40 {
		return string(runes[:40]) + "..."
	}
	return s
}

func applyFileEdits(content string, edits []fileEdit) (string, int, error) {
	if len(edits) == 0 {
		return "", 0, ErrInvalidArgs
	}
	next := content
	replacements := 0
	for i, edit := range edits {
		if edit.Old == "" {
			return "", 0, fmt.Errorf("%w：edits[%d].old 不能为空", ErrInvalidArgs, i)
		}
		count := strings.Count(next, edit.Old)
		if count == 0 {
			return "", 0, fmt.Errorf("%w：edits[%d] 原文本未找到：%q", ErrInvalidArgs, i, previewEditText(edit.Old))
		}
		if !edit.ReplaceAll && count != 1 {
			return "", 0, fmt.Errorf("%w：edits[%d] 原文本命中 %d 次，需要唯一或设置 replace_all：%q", ErrInvalidArgs, i, count, previewEditText(edit.Old))
		}
		if edit.ReplaceAll {
			next = strings.ReplaceAll(next, edit.Old, edit.New)
			replacements += count
			continue
		}
		next = strings.Replace(next, edit.Old, edit.New, 1)
		replacements++
	}
	return next, replacements, nil
}

func editUserFile(ctx context.Context, arts agent.Artifacts, svc *app.Service, sessionID string, ps *personal.Store, args editFileArgs) (editFileResult, error) {
	rawPath := strings.TrimSpace(args.Path)
	if rawPath == "" || len(args.Edits) == 0 {
		return editFileResult{}, ErrInvalidArgs
	}
	// 编辑是先读后写：非个人文件的绝对路径或 ~/ 路径在读之前就要求落在用户
	// 主目录内，与写回时的 WriteUserFileInHome 约束一致；个人文件由
	// personal.Store 的路径白名单管理，不走主目录校验。
	if _, _, isPersonal := personalFileForPath(ps, rawPath); !isPersonal &&
		(filepath.IsAbs(rawPath) || rawPath == "~" || strings.HasPrefix(rawPath, "~/")) {
		if err := app.EnsureUserPathInHome(rawPath); err != nil {
			return editFileResult{}, err
		}
	}
	current, err := readUserFile(ctx, svc, sessionID, ps, readFileArgs{Path: rawPath})
	if err != nil {
		return editFileResult{}, err
	}
	next, replacements, err := applyFileEdits(current.Content, args.Edits)
	if err != nil {
		return editFileResult{}, err
	}
	if next == current.Content {
		return editFileResult{}, fmt.Errorf("%w：编辑后内容没有变化", ErrInvalidArgs)
	}

	// 个人上下文是宿主状态：原地更新真实文件，不产生生成物快照。
	if file, path, ok := personalFileForPath(ps, rawPath); ok {
		if err := ps.Write(file, next); err != nil {
			return editFileResult{}, err
		}
		return editFileResult{Path: path, Replacements: replacements, Size: int64(len(next))}, nil
	}
	if arts == nil || svc == nil {
		return editFileResult{}, app.ErrNotImplemented
	}

	var userFile app.UserFileResult
	if filepath.IsAbs(rawPath) || rawPath == "~" || strings.HasPrefix(rawPath, "~/") {
		userFile, err = svc.WriteUserFileInHome(ctx, rawPath, strings.NewReader(next), true)
	} else {
		userFile, err = svc.WriteUserFile(ctx, sessionID, rawPath, strings.NewReader(next), true)
	}
	if err != nil {
		return editFileResult{}, err
	}
	name, err := availableArtifactName(ctx, arts, filepath.Base(userFile.Path), true)
	if err != nil {
		return editFileResult{}, err
	}
	resp, err := arts.Save(ctx, name, genai.NewPartFromText(next))
	if err != nil {
		return editFileResult{}, err
	}
	if resp == nil {
		return editFileResult{}, errors.New("ark/agent: 保存生成物未返回版本")
	}
	return editFileResult{
		Path:         userFile.Path,
		Replacements: replacements,
		Size:         userFile.Size,
		ArtifactName: name,
		Version:      resp.Version,
	}, nil
}

func availableArtifactName(ctx context.Context, arts agent.Artifacts, base string, overwrite bool) (string, error) {
	base = strings.TrimSpace(filepath.Base(base))
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, "\x00/\\") {
		base = "artifact.txt"
	}
	if strings.HasPrefix(base, "user:") {
		base = "file-" + base
	}
	if overwrite {
		return base, nil
	}
	if _, err := arts.Load(ctx, base); errors.Is(err, fs.ErrNotExist) {
		return base, nil
	} else if err != nil {
		return "", err
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d%s", stem, i, ext)
		if _, err := arts.Load(ctx, candidate); errors.Is(err, fs.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
}

type copyFileArgs struct {
	SourcePath string `json:"source_path"`
	TargetPath string `json:"target_path"`
	Overwrite  bool   `json:"overwrite,omitempty"`
}

// memoryHit 是工具返回给模型看的精简记忆字段；避免把整条记录和时间指针都塞进 prompt。
type memoryHit struct {
	ID         int64    `json:"id"`
	Caption    string   `json:"caption,omitempty"`
	PlaceName  string   `json:"placeName,omitempty"`
	TsStart    string   `json:"tsStart,omitempty"`
	People     []string `json:"people,omitempty"`
	OriginPath string   `json:"originPath,omitempty"`
}

func memoryHits(items []store.Photo) []memoryHit {
	out := make([]memoryHit, 0, len(items))
	for _, it := range items {
		hit := memoryHit{
			ID:         it.ID,
			Caption:    it.Caption,
			PlaceName:  it.PlaceName,
			People:     it.People,
			OriginPath: it.OriginPath,
		}
		if it.TsStart != nil {
			hit.TsStart = it.TsStart.Local().Format("2006-01-02 15:04")
		}
		out = append(out, hit)
	}
	return out
}

func (r *Runner) buildTools() ([]tool.Tool, error) {
	search, err := functiontool.New(functiontool.Config{
		Name:        "search_photos",
		Description: "按语义检索本机照片库。用户问过去的事、照片、地点或时间时优先调用。",
	}, func(ctx agent.Context, args searchPhotosArgs) ([]memoryHit, error) {
		if strings.TrimSpace(args.Query) == "" {
			return nil, ErrInvalidArgs
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		items, err := r.tools.SearchPhotos(ctx, raw)
		if err != nil {
			return nil, err
		}
		return memoryHits(items), nil
	})
	if err != nil {
		return nil, err
	}
	people, err := functiontool.New(functiontool.Config{
		Name:        "query_people",
		Description: "按人物名称查与该人相关的照片。用户提到某个人的名字时调用。",
	}, func(ctx agent.Context, args queryPeopleArgs) ([]memoryHit, error) {
		if strings.TrimSpace(args.Name) == "" {
			return nil, ErrInvalidArgs
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		items, err := r.tools.QueryPhotosByPerson(ctx, raw)
		if err != nil {
			return nil, err
		}
		return memoryHits(items), nil
	})
	if err != nil {
		return nil, err
	}
	readFile, err := functiontool.New(functiontool.Config{
		Name:        "read_file",
		Description: "读取文本文件内容。path 支持当前会话目录内的相对路径，也支持用户主目录内的绝对路径或 ~/ 路径；个人上下文文件的路径由每轮提示词提供。只在需要核对、引用或比较内容时调用，不要只凭文件名猜测内容。",
	}, func(ctx agent.Context, args readFileArgs) (readFileResult, error) {
		return readUserFile(ctx, r.tools.svc, ctx.SessionID(), r.tools.personal, args)
	})
	if err != nil {
		return nil, err
	}
	editFile, err := functiontool.New(functiontool.Config{
		Name:        "edit_file",
		Description: "对已有文本文件做局部精确替换。调用前必须先 read_file 获取当前原文；每个 old 必须与文件内容完全匹配，默认只替换唯一命中处，设置 replace_all 才替换全部。个人上下文文件按提示词给出的路径更新，只改真实文件、不产生生成物；其他文件会保存生成物快照。绝对路径或 ~/ 路径只能编辑当前用户主目录内的文件。",
	}, func(ctx agent.Context, args editFileArgs) (editFileResult, error) {
		return editUserFile(ctx, ctx.Artifacts(), r.tools.svc, ctx.SessionID(), r.tools.personal, args)
	})
	if err != nil {
		return nil, err
	}

	writeFile, err := functiontool.New(functiontool.Config{
		Name:        "write_file",
		Description: "写入文本文件。默认不覆盖；更新已有文件需显式设 overwrite=true。相对路径按当前会话目录解析；绝对路径或 ~/ 路径只能落在当前用户主目录内。未给路径时根据内容起简洁安全的文件名。交付文件另存可回读生成物；个人上下文文件按其路径只改真实文件、不产生生成物，内容受字符上限约束。",
	}, func(ctx agent.Context, args writeFileArgs) (writeFileResult, error) {
		// adk-go v2.9.1 起工具上下文的 Session() 返回 nil，只有 SessionID() 会转发到 invocation context。
		return writeGeneratedFile(ctx, ctx.Artifacts(), r.tools.svc, ctx.SessionID(), r.tools.personal, args)
	})
	if err != nil {
		return nil, err
	}

	//copyFile, err := functiontool.New(functiontool.Config{
	//	Name:        "copy_file",
	//	Description: "在当前会话目录内复制已有真实文件。源路径必须来自用户原话；目标未给时按源文件名生成不冲突名称；默认不覆盖。",
	//}, func(ctx agent.Context, args copyFileArgs) (app.UserFileResult, error) {
	//	if strings.TrimSpace(args.SourcePath) == "" || strings.TrimSpace(args.TargetPath) == "" {
	//		return app.UserFileResult{}, ErrInvalidArgs
	//	}
	//	if r.tools.svc == nil {
	//		return app.UserFileResult{}, app.ErrNotImplemented
	//	}
	//	sessionID := ctx.SessionID()
	//	return r.tools.svc.CopyUserFile(ctx, sessionID, args.SourcePath, args.TargetPath, args.Overwrite)
	//})
	//if err != nil {
	//	return nil, err
	//}

	importTaskTools, err := r.buildImportTaskTools()
	if err != nil {
		return nil, err
	}
	allTools := []tool.Tool{search, people, readFile, editFile, writeFile}
	allTools = append(allTools, importTaskTools...)
	allTools = append(allTools, loadartifactstool.New())
	return allTools, nil
}

// CreateSession 在 run 之前显式创建 ADK session，返回真实 session ID。
// 对齐 adk-web：客户端先建 session，再带着 sessionID 去 run。
func (r *Runner) CreateSession(ctx context.Context, title string) (string, error) {
	title = strings.TrimSpace(title)
	state := map[string]any{}
	if title != "" {
		state["__session_metadata__"] = map[string]any{"displayName": title}
	}
	resp, err := r.sessions.Create(ctx, &session.CreateRequest{
		AppName: store.AgentAppName,
		UserID:  store.AgentUserID,
		State:   state,
	})
	if err != nil {
		return "", fmt.Errorf("ark/agent: 创建会话失败：%w", err)
	}
	id := resp.Session.ID()
	if title != "" {
		if err := r.store.SetConversationTitle(ctx, id, title); err != nil {
			_ = r.sessions.Delete(ctx, &session.DeleteRequest{
				AppName:   store.AgentAppName,
				UserID:    store.AgentUserID,
				SessionID: id,
			})
			return "", fmt.Errorf("ark/agent: 保存会话标题失败：%w", err)
		}
	}
	return id, nil
}

// GenerateSessionTitle 用当前配置的 LLM 为首问生成短标题。
// 失败、超时或输出为空时返回空串，由调用方回退到截断标题。
func (r *Runner) GenerateSessionTitle(ctx context.Context, query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	mdl, err := r.buildModel(ctx)
	if err != nil {
		return ""
	}
	temperature := float32(0.2)
	prompt := "请给下面这段用户问题起一个会话标题。\n" +
		"要求：只输出标题本身；不超过 20 个汉字；保留关键主题；\n" +
		"不要引号、句号、Markdown、解释或前后缀。\n" +
		"用户问题：\n" + query
	req := &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText(prompt, genai.RoleUser)},
		Config: &genai.GenerateContentConfig{
			MaxOutputTokens: 32,
			Temperature:     &temperature,
		},
	}
	var title string
	for resp, err := range mdl.GenerateContent(ctx, req, false) {
		if err != nil {
			return ""
		}
		if resp == nil || resp.Partial || resp.ErrorMessage != "" {
			continue
		}
		title = textParts(resp.Content)
	}
	return cleanSessionTitle(title)
}

// UpdateSessionTitle 更新已创建会话的标题；首问流程在 CreateSession 前定稿，不再依赖它异步回填。
func (r *Runner) UpdateSessionTitle(ctx context.Context, sessionID, title string) error {
	return r.store.SetConversationTitle(ctx, sessionID, title)
}

func cleanSessionTitle(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\n", " "))
	s = strings.Trim(s, `"'“”‘’`)
	s = strings.TrimSpace(strings.TrimRight(s, "。！？.!?；;"))
	runes := []rune(s)
	if len(runes) > 20 {
		return string(runes[:17]) + "..."
	}
	return s
}

// Stream 产出本轮对话的归一化载荷。消费者提前停止时不再继续写库或产出后续载荷。
// convID 必须是已经由 CreateSession 创建的真实 session ID。
func (r *Runner) Stream(ctx context.Context, convID, text string) iter.Seq2[app.AgentTokenPayload, error] {
	return func(yield func(app.AgentTokenPayload, error) bool) {
		text = strings.TrimSpace(text)
		if text == "" {
			yield(app.AgentTokenPayload{Kind: app.PayloadKindError, Error: "ark/agent: 消息不能为空", Done: true}, errors.New("ark/agent: 消息不能为空"))
			return
		}
		sessionID := strings.TrimSpace(convID)
		if sessionID == "" {
			err := errors.New("ark/agent: 会话 ID 不能为空，请先调用 CreateSession")
			yield(app.AgentTokenPayload{Kind: app.PayloadKindError, Error: err.Error(), Done: true}, err)
			return
		}

		mdl, err := r.buildModel(ctx)
		if err != nil {
			yield(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindError, Error: err.Error(), Done: true}, err)
			return
		}
		tools, err := r.buildTools()
		if err != nil {
			err = fmt.Errorf("构造工具失败：%w", err)
			yield(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindError, Error: err.Error(), Done: true}, err)
			return
		}
		instruction := r.instruction()
		log.Printf("ark/agent: 系统提示词（session=%s）：\n%s", sessionID, instruction)
		a, err := llmagent.New(llmagent.Config{
			Name:        "ark_memory_agent",
			Description: "基于本机照片库回答私人问题的助理。",
			Model:       mdl,
			// Instruction 会按模板解析 {...}；个人文件内容可能包含花括号，改用 Provider 保留原文。
			InstructionProvider: func(_ agent.ReadonlyContext) (string, error) {
				return instruction, nil
			},
			Tools: tools,
		})
		if err != nil {
			err = fmt.Errorf("构造 Agent 失败：%w", err)
			yield(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindError, Error: err.Error(), Done: true}, err)
			return
		}
		loggingPlugin, err := loggingplugin.New("ark")
		if err != nil {
			err = fmt.Errorf("构造日志插件失败：%w", err)
			yield(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindError, Error: err.Error(), Done: true}, err)
			return
		}
		ar, err := adkrunner.New(adkrunner.Config{
			AppName:         store.AgentAppName,
			Agent:           a,
			SessionService:  r.sessions,
			ArtifactService: r.store.ArtifactService(),
			PluginConfig: adkrunner.PluginConfig{
				Plugins: []*plugin.Plugin{loggingPlugin},
			},
		})
		if err != nil {
			err = fmt.Errorf("构造 Runner 失败：%w", err)
			yield(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindError, Error: err.Error(), Done: true}, err)
			return
		}

		lookup := func(name string, version int64) (app.AgentArtifact, error) {
			meta, metaErr := r.store.ArtifactMeta(ctx, sessionID, name, version)
			if metaErr != nil {
				return app.AgentArtifact{FileName: name, Version: version, Missing: true}, metaErr
			}
			return app.AgentArtifact{
				FileName: name,
				Version:  meta.Version,
				MimeType: meta.MimeType,
				Size:     meta.Size,
				Missing:  meta.Missing,
			}, nil
		}
		emit := func(payload app.AgentTokenPayload) bool {
			if ctx.Err() != nil {
				return false
			}
			return yield(payload, nil)
		}
		emitFinish := func() bool {
			return emit(app.AgentTokenPayload{
				ConvID: sessionID,
				Kind:   app.PayloadKindStep,
				Step: &app.StepEvent{
					Kind:         app.StepFinish,
					FinishReason: "interrupted",
					At:           time.Now(),
				},
			})
		}
		var usage app.TokenUsage
		emitError := func(err error) bool {
			if err == nil {
				return true
			}
			u := usage
			return yield(app.AgentTokenPayload{
				ConvID: sessionID,
				Kind:   app.PayloadKindError,
				Error:  err.Error(),
				Done:   true,
				Usage:  &u,
			}, err)
		}

		var answer strings.Builder
		var runErr error
		for event, err := range ar.Run(
			ctx, store.AgentUserID, sessionID,
			genai.NewContentFromText(text, genai.RoleUser),
			agent.RunConfig{StreamingMode: agent.StreamingModeSSE},
		) {
			if err != nil {
				runErr = err
				emitFinish()
				break
			}
			if ctx.Err() != nil {
				emitFinish()
				return
			}
			if event == nil {
				continue
			}
			usage = app.AddEventUsage(usage, event)
			if event.Interrupted {
				emitFinish()
				break
			}
			for _, se := range app.FromADKEvent(event, lookup) {
				step := se
				if !emit(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindStep, Step: &step}) {
					return
				}
			}
			if event.ErrorMessage != "" || event.ErrorCode != "" {
				message := event.ErrorMessage
				if message == "" {
					message = event.ErrorCode
				}
				runErr = errors.New(message)
				break
			}
			delta := textParts(event.Content)
			if delta == "" {
				continue
			}
			if event.Partial {
				answer.WriteString(delta)
				if !emit(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindDelta, Delta: delta}) {
					return
				}
				continue
			}
			// 非流式模型只有这条完整文本；流式模型这里通常与已推送的增量重复。
			if answer.Len() == 0 {
				answer.WriteString(delta)
				if !emit(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindDelta, Delta: delta}) {
					return
				}
			}
		}
		if ctx.Err() != nil {
			emitFinish()
			return
		}
		if runErr != nil {
			emitError(runErr)
			return
		}

		if answer.Len() == 0 {
			fallback := "（模型没有返回文本）"
			answer.WriteString(fallback)
			if !emit(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindDelta, Delta: fallback}) {
				return
			}
			if _, err := r.store.AppendMessage(ctx, sessionID, "assistant", fallback, ""); err != nil {
				emitError(fmt.Errorf("保存回复失败：%w", err))
				return
			}
		}
		msgs, err := r.store.RecentMessages(ctx, sessionID, 1)
		if err != nil {
			emitError(fmt.Errorf("读取回复失败：%w", err))
			return
		}
		msgID := ""
		if len(msgs) > 0 {
			msgID = msgs[len(msgs)-1].ID
		}
		u := usage
		yield(app.AgentTokenPayload{ConvID: sessionID, Kind: app.PayloadKindDone, Done: true, MsgID: msgID, Usage: &u}, nil)
	}
}

// Send 处理一条用户消息并返回落库后的回复消息 ID；它只是 Stream 的 drain 包装。
// convID 必须是已经由 CreateSession 创建的真实 session ID。
func (r *Runner) Send(ctx context.Context, convID string, text string) (string, error) {
	var msgID string
	var runErr error
	for payload, err := range r.Stream(ctx, convID, text) {
		if err != nil {
			if runErr == nil {
				runErr = err
			}
			continue
		}
		if payload.Kind == app.PayloadKindDone && payload.MsgID != "" {
			msgID = payload.MsgID
		}
	}
	return msgID, runErr
}

func textParts(content *genai.Content) string {
	if content == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range content.Parts {
		if part != nil && !part.Thought {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

// RecentMessages 暴露最近几轮对话，供界面或测试检查历史；历史由 ADK session.Service 持久化。
func (r *Runner) RecentMessages(ctx context.Context, convID string, limit int) ([]store.Message, error) {
	return r.store.RecentMessages(ctx, convID, limit)
}
