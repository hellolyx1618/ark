package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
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
	"ark/internal/store"
)

const systemInstruction = `你是 Ark，一个基于本机记忆库工作的私人助理。
用中文回答，语气自然、克制，像在帮主人回忆往事，不说套话。
工具的使用时机与参数以工具声明为准；下面只约定回答原则和跨工具行为。

## 回答依据
- 涉及个人经历、照片、人物、地点、时间等问题时，以检索到的本机记忆为依据。
- 没有相关记忆时直说没有找到，不要编造。
- 区分事实与推测：记忆没有明说的内容，不要用肯定语气补完。
- 只输出最终回答本身，不展示工具调用过程、推理过程或原始 JSON。

## 本地任务
- 用户要求导入照片或文件夹时，只创建任务并提示到导入页查看进度；不要等待完成或声称已入库。
- 查询、取消、重试任务只按用户明确意图处理。

## 文件与生成物
- 生成或写入文本文件时，用户没给文件名就直接起简洁安全的名字并保存，不要反问；默认不覆盖，重名就换名。
- 复制已有文件时，源路径必须来自用户原话。
- 只有需要核对、引用或比较生成物内容时才读取；不要只凭文件名猜测。读取会增加 token。
- 文件已改名或删除时，明确告诉用户“文件已丢失”。

## 风格
- 回答要直接、简短，先给结论，必要时再补依据。
- 不要重复用户的问题，不要罗列工具过程，不要输出空泛客套。`

// Runner 负责一轮对话：构造 adk-go Runner、挂载检索工具、驱动事件循环。
type Runner struct {
	store    *store.Store
	sessions session.Service
	tools    *Tools
	registry *llm.Registry
	model    model.LLM // 非空时覆盖注册表配置，主要给测试注入替身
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

type searchMemoryArgs struct {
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
	Path    string `json:"path"`
	Version int64  `json:"version"`
	Size    int64  `json:"size"`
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

func memoryHits(items []store.Item) []memoryHit {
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
		Name:        "search_memory",
		Description: "按语义检索本机记忆。用户问过去的事、照片、地点或时间时优先调用。",
	}, func(ctx agent.Context, args searchMemoryArgs) ([]memoryHit, error) {
		if strings.TrimSpace(args.Query) == "" {
			return nil, ErrInvalidArgs
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		items, err := r.tools.SearchMemory(ctx, raw)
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
		Description: "按人物名称查与该人相关的记忆。用户提到某个人的名字时调用。",
	}, func(ctx agent.Context, args queryPeopleArgs) ([]memoryHit, error) {
		if strings.TrimSpace(args.Name) == "" {
			return nil, ErrInvalidArgs
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		items, err := r.tools.QueryPeople(ctx, raw)
		if err != nil {
			return nil, err
		}
		return memoryHits(items), nil
	})
	if err != nil {
		return nil, err
	}
	create, err := functiontool.New(functiontool.Config{
		Name:        "create_import_task",
		Description: "用户明确要求导入本地照片文件或文件夹时调用。单张照片也创建只含 1 个文件的任务。只创建任务并立即返回 task_id，不等待导入完成。paths 可以是用户明确说出的单张图片文件，也可以是用户确认或明确说出的文件夹。",
	}, func(ctx agent.Context, args createImportTaskArgs) (importTaskSummary, error) {
		if len(args.Paths) == 0 {
			return importTaskSummary{}, ErrInvalidArgs
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return importTaskSummary{}, err
		}
		sessionID := ""
		if s := ctx.Session(); s != nil {
			sessionID = s.ID()
		}
		return r.tools.CreateImportTask(ctx, sessionID, ctx.FunctionCallID(), raw)
	})
	if err != nil {
		return nil, err
	}

	getTask, err := functiontool.New(functiontool.Config{
		Name:        "get_import_task",
		Description: "按 task_id 查询导入任务的状态、进度、统计和最近失败项。",
	}, func(ctx agent.Context, args getImportTaskArgs) (importTaskDetail, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			return importTaskDetail{}, err
		}
		return r.tools.GetImportTask(ctx, raw)
	})
	if err != nil {
		return nil, err
	}

	listTasks, err := functiontool.New(functiontool.Config{
		Name:        "list_import_tasks",
		Description: "列出最近的导入任务。用户问“我之前的导入怎么样了”时调用。",
	}, func(ctx agent.Context, args listImportTasksArgs) ([]importTaskSummary, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		return r.tools.ListImportTasks(ctx, raw)
	})
	if err != nil {
		return nil, err
	}

	cancelTask, err := functiontool.New(functiontool.Config{
		Name:        "cancel_import_task",
		Description: "取消排队、运行或暂停中的导入任务；已入库的记忆不会被删除。只在用户明确要求取消时调用。",
	}, func(ctx agent.Context, args cancelImportTaskArgs) (importTaskOp, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			return importTaskOp{}, err
		}
		return r.tools.CancelImportTask(ctx, raw)
	})
	if err != nil {
		return nil, err
	}

	retryTask, err := functiontool.New(functiontool.Config{
		Name:        "retry_import_task",
		Description: "重试导入任务的失败项；item_ids 为空表示重试全部失败项。",
	}, func(ctx agent.Context, args retryImportTaskArgs) (importTaskSummary, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			return importTaskSummary{}, err
		}
		return r.tools.RetryImportTask(ctx, raw)
	})
	if err != nil {
		return nil, err
	}

	write, err := functiontool.New(functiontool.Config{
		Name:        "write_file",
		Description: "把文本内容写到当前会话目录，并保存为可回读的生成物；用户未给文件名时根据内容起一个简洁安全的文件名，默认不覆盖。路径不得越出当前会话目录，文件名不能包含路径分隔符。",
	}, func(ctx agent.Context, args writeFileArgs) (writeFileResult, error) {
		name := strings.TrimSpace(args.Path)
		if name == "" || strings.TrimSpace(args.Content) == "" {
			return writeFileResult{}, ErrInvalidArgs
		}
		arts := ctx.Artifacts()
		if arts == nil {
			return writeFileResult{}, app.ErrNotImplemented
		}
		if !args.Overwrite {
			if _, err := arts.Load(ctx, name); err == nil {
				return writeFileResult{}, fmt.Errorf("ark/agent: 生成物已存在，未覆盖：%s", name)
			} else if !errors.Is(err, fs.ErrNotExist) {
				return writeFileResult{}, err
			}
		}
		resp, err := arts.Save(ctx, name, genai.NewPartFromText(args.Content))
		if err != nil {
			return writeFileResult{}, err
		}
		if resp == nil {
			return writeFileResult{}, errors.New("ark/agent: 保存生成物未返回版本")
		}
		return writeFileResult{Path: name, Version: resp.Version, Size: int64(len(args.Content))}, nil
	})
	if err != nil {
		return nil, err
	}

	copyFile, err := functiontool.New(functiontool.Config{
		Name:        "copy_file",
		Description: "在当前会话目录内复制已有真实文件。源路径必须来自用户原话；目标未给时按源文件名生成不冲突名称；默认不覆盖。",
	}, func(ctx agent.Context, args copyFileArgs) (app.UserFileResult, error) {
		if strings.TrimSpace(args.SourcePath) == "" || strings.TrimSpace(args.TargetPath) == "" {
			return app.UserFileResult{}, ErrInvalidArgs
		}
		if r.tools.svc == nil {
			return app.UserFileResult{}, app.ErrNotImplemented
		}
		sessionID := ""
		if s := ctx.Session(); s != nil {
			sessionID = s.ID()
		}
		return r.tools.svc.CopyUserFile(ctx, sessionID, args.SourcePath, args.TargetPath, args.Overwrite)
	})
	if err != nil {
		return nil, err
	}

	return []tool.Tool{
		search, people, create, getTask, listTasks, cancelTask, retryTask,
		write, copyFile, loadartifactstool.New(),
	}, nil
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
		a, err := llmagent.New(llmagent.Config{
			Name:        "ark_memory_agent",
			Description: "基于本机记忆库回答私人问题的助理。",
			Model:       mdl,
			Instruction: systemInstruction,
			Tools:       tools,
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
