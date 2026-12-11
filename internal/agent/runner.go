package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/plugin/loggingplugin"
	adkrunner "google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/genai"

	"ark/internal/app"
	"ark/internal/llm"
	"ark/internal/store"
)

const systemInstruction = `你是 Ark，一个基于本机记忆库的私人助理。
用中文回答，语气自然、克制，像在帮主人回忆往事，不要套话。
回答必须尽量依据检索到的记忆；没有相关记忆时直说没有找到，不要编造。
需要查记忆时调用工具：search_memory 做语义检索，query_people 按人物查。
用户明确要求导入本地照片文件或文件夹时调用 create_import_task；单张照片也要创建只含 1 个文件的任务。它只创建任务并立即返回 task_id，不等待导入完成，回答里告诉用户可在导入页查看进度。查询导入进度用 get_import_task 或 list_import_tasks。
只输出最终回答本身，不要展示工具调用过程，也不要输出推理过程。`

// EmitFunc 把一轮对话的增量事件交给调用方（原生界面用 c.Post 写 Signal）。
type EmitFunc func(app.AgentTokenPayload)

// Runner 负责一轮对话：构造 adk-go Runner、挂载检索工具、驱动事件循环。
type Runner struct {
	store    *store.Store
	sessions session.Service
	tools    *Tools
	registry *llm.Registry
	model    model.LLM // 非空时覆盖注册表配置，主要给测试注入替身
	emit     EmitFunc
}

// NewRunner 创建对话运行器。提供方与密钥从本机设置读取，默认 DeepSeek。
func NewRunner(st *store.Store, emb Embedder, registry *llm.Registry, emit EmitFunc) *Runner {
	return &Runner{
		store:    st,
		sessions: st.SessionService(),
		tools:    NewTools(st, emb),
		registry: registry,
		emit:     emit,
	}
}

// NewRunnerWithService 创建带导入任务工具的对话运行器。
func NewRunnerWithService(st *store.Store, emb Embedder, svc *app.Service, registry *llm.Registry, emit EmitFunc) *Runner {
	r := NewRunner(st, emb, registry, emit)
	r.tools = NewToolsWithService(st, emb, svc)
	return r
}

// NewRunnerWithModel 注入一个模型实例，供测试绕过网络。
func NewRunnerWithModel(st *store.Store, emb Embedder, mdl model.LLM, emit EmitFunc) *Runner {
	r := NewRunner(st, emb, nil, emit)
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

	return []tool.Tool{search, people, create, getTask, listTasks, cancelTask, retryTask}, nil
}

// SendWithEmit 用一次性的回调发送消息，适合界面把增量投递给当前消息。
func (r *Runner) SendWithEmit(ctx context.Context, convID string, text string, emit EmitFunc) (string, error) {
	old := r.emit
	r.emit = emit
	defer func() { r.emit = old }()
	return r.Send(ctx, convID, text)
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

// Send 处理一条用户消息，并把回复以增量形式推送给界面。返回落库后的回复消息 ID。
// convID 必须是已经由 CreateSession 创建的真实 session ID。
func (r *Runner) Send(ctx context.Context, convID string, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("ark/agent: 消息不能为空")
	}
	sessionID := strings.TrimSpace(convID)
	if sessionID == "" {
		return "", errors.New("ark/agent: 会话 ID 不能为空，请先调用 CreateSession")
	}

	mdl, err := r.buildModel(ctx)
	if err != nil {
		return "", err
	}
	tools, err := r.buildTools()
	if err != nil {
		return "", fmt.Errorf("构造检索工具失败：%w", err)
	}
	a, err := llmagent.New(llmagent.Config{
		Name:        "ark_memory_agent",
		Description: "基于本机记忆库回答私人问题的助理。",
		Model:       mdl,
		Instruction: systemInstruction,
		Tools:       tools,
	})
	if err != nil {
		return "", fmt.Errorf("构造 Agent 失败：%w", err)
	}
	// 会话历史由基于 SQLite 的 ADK session.Service 持久化；每轮复用同一个会话 ID。
	loggingPlugin, err := loggingplugin.New("ark")
	if err != nil {
		return "", fmt.Errorf("构造日志插件失败：%w", err)
	}
	runner, err := adkrunner.New(adkrunner.Config{
		AppName:        store.AgentAppName,
		Agent:          a,
		SessionService: r.sessions,
		PluginConfig: adkrunner.PluginConfig{
			Plugins: []*plugin.Plugin{loggingPlugin},
		},
	})
	if err != nil {
		return "", fmt.Errorf("构造 Runner 失败：%w", err)
	}

	var answer strings.Builder
	var runErr error
	seenEvidence := map[evidenceKey]bool{}
	for event, err := range runner.Run(
		ctx, store.AgentUserID, sessionID,
		genai.NewContentFromText(text, genai.RoleUser),
		agent.RunConfig{StreamingMode: agent.StreamingModeSSE},
	) {
		if err != nil {
			runErr = err
			break
		}
		if event == nil {
			continue
		}
		r.collectEvidence(event, sessionID, seenEvidence)
		if event.ErrorMessage != "" {
			runErr = errors.New(event.ErrorMessage)
			break
		}
		delta := textParts(event.Content)
		if delta == "" {
			continue
		}
		if event.Partial {
			answer.WriteString(delta)
			r.emitDelta(sessionID, delta)
			continue
		}
		// 非流式模型只有这条完整文本；流式模型这里通常与已推送的增量重复。
		if answer.Len() == 0 {
			answer.WriteString(delta)
			r.emitDelta(sessionID, delta)
		}
	}
	if runErr != nil {
		r.emitError(sessionID, runErr)
		return "", runErr
	}
	if answer.Len() == 0 {
		fallback := "（模型没有返回文本）"
		answer.WriteString(fallback)
		r.emitDelta(sessionID, fallback)
		if _, err := r.store.AppendMessage(ctx, sessionID, "assistant", fallback, ""); err != nil {
			return "", fmt.Errorf("保存回复失败：%w", err)
		}
	}
	msgs, err := r.store.RecentMessages(ctx, sessionID, 1)
	if err != nil {
		return "", fmt.Errorf("读取回复失败：%w", err)
	}
	msgID := ""
	if len(msgs) > 0 {
		msgID = msgs[len(msgs)-1].ID
	}
	if r.emit != nil {
		r.emit(app.AgentTokenPayload{ConvID: sessionID, Done: true})
	}
	return msgID, nil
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

type evidenceKey struct {
	id   int64
	path string
}

// collectEvidence 从检索工具的函数响应里取回命中详情，去重后交给界面。
// 它不碰文本增量，避免把工具原始 JSON 混进回答。
func (r *Runner) collectEvidence(event *session.Event, convID string, seen map[evidenceKey]bool) {
	if r.emit == nil || event == nil || event.Content == nil {
		return
	}
	for _, part := range event.Content.Parts {
		if part == nil || part.FunctionResponse == nil {
			continue
		}
		resp := part.FunctionResponse
		if resp.Name != "search_memory" && resp.Name != "query_people" {
			continue
		}
		fresh := make([]app.AgentEvidence, 0, len(resp.Response))
		for _, hit := range evidenceFromResponse(resp.Response) {
			key := evidenceKey{id: hit.ID, path: hit.Path}
			if seen[key] || (hit.ID == 0 && hit.Path == "" && hit.Caption == "") {
				continue
			}
			seen[key] = true
			fresh = append(fresh, hit)
		}
		if len(fresh) > 0 {
			r.emit(app.AgentTokenPayload{ConvID: convID, Evidence: fresh})
		}
	}
}

func evidenceFromResponse(response any) []app.AgentEvidence {
	raw, err := json.Marshal(response)
	if err != nil {
		return nil
	}
	var wrapped struct {
		Result []app.AgentEvidence `json:"result"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && len(wrapped.Result) > 0 {
		return wrapped.Result
	}
	var direct []app.AgentEvidence
	if err := json.Unmarshal(raw, &direct); err == nil {
		return direct
	}
	return nil
}

func (r *Runner) emitDelta(convID string, delta string) {
	if delta == "" || r.emit == nil {
		return
	}
	r.emit(app.AgentTokenPayload{ConvID: convID, Delta: delta})
}

func (r *Runner) emitError(convID string, err error) {
	if r.emit == nil || err == nil {
		return
	}
	r.emit(app.AgentTokenPayload{ConvID: convID, Error: err.Error(), Done: true})
}

// RecentMessages 暴露最近几轮对话，供界面或测试检查历史；历史由 ADK session.Service 持久化。
func (r *Runner) RecentMessages(ctx context.Context, convID string, limit int) ([]store.Message, error) {
	return r.store.RecentMessages(ctx, convID, limit)
}
