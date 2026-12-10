package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
	"google.golang.org/genai"

	"ark/internal/app"
	"ark/internal/llm"
	"ark/internal/store"
)

const systemInstruction = `你是 Ark，一个基于本机记忆库的私人助理。
用中文回答，语气自然、克制，像在帮主人回忆往事，不要套话。
回答必须尽量依据检索到的记忆；没有相关记忆时直说没有找到，不要编造。
需要查记忆时调用工具：search_memory 做语义检索，query_people 按人物查。
只输出最终回答本身，不要展示工具调用过程，也不要输出推理过程。`

// historyLimit 是每次请求注入的最近消息条数。对话页也按同样口径恢复历史。
const historyLimit = 20

// EmitFunc 把一轮对话的增量事件交给调用方（原生界面用 c.Post 写 Signal）。
type EmitFunc func(app.AgentTokenPayload)

// Runner 负责一轮对话：构造 adk-go Runner、挂载检索工具、驱动事件循环。
type Runner struct {
	store    *store.Store
	tools    *Tools
	registry *llm.Registry
	model    model.LLM // 非空时覆盖注册表配置，主要给测试注入替身
	emit     EmitFunc
}

// NewRunner 创建对话运行器。提供方与密钥从本机设置读取，默认 DeepSeek。
func NewRunner(st *store.Store, emb Embedder, registry *llm.Registry, emit EmitFunc) *Runner {
	return &Runner{
		store:    st,
		tools:    NewTools(st, emb),
		registry: registry,
		emit:     emit,
	}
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
	return []tool.Tool{search, people}, nil
}

// buildInstruction 把最近的历史消息拼进系统提示。用 InstructionProvider 注入，
// 避免 ADK 把历史里的花括号当成模板占位符。
func (r *Runner) buildInstruction(ctx context.Context, convID int64) (string, error) {
	history, err := r.store.RecentMessages(ctx, convID, historyLimit)
	if err != nil {
		return "", fmt.Errorf("读取对话历史失败：%w", err)
	}
	if len(history) == 0 {
		return systemInstruction, nil
	}
	var b strings.Builder
	b.WriteString(systemInstruction)
	b.WriteString("\n\n以下是同一会话最近的消息，按时间从早到晚；当前问题在用户消息中给出：\n")
	for _, m := range history {
		role := "用户"
		if m.Role != "user" {
			role = "助手"
		}
		fmt.Fprintf(&b, "%s：%s\n", role, m.Content)
	}
	return b.String(), nil
}

// SendWithEmit 用一次性的回调发送消息，适合界面把增量投递给当前消息。
func (r *Runner) SendWithEmit(ctx context.Context, convID int64, text string, emit EmitFunc) (int64, error) {
	old := r.emit
	r.emit = emit
	defer func() { r.emit = old }()
	return r.Send(ctx, convID, text)
}

// Send 处理一条用户消息，并把回复以增量形式推送给界面。返回落库后的回复消息 ID。
func (r *Runner) Send(ctx context.Context, convID int64, text string) (int64, error) {
	text = strings.TrimSpace(text)
	if text == "" || convID == 0 {
		return 0, errors.New("ark/agent: 会话 ID 与消息不能为空")
	}
	instruction, err := r.buildInstruction(ctx, convID)
	if err != nil {
		return 0, err
	}
	if err := r.store.EnsureConversation(ctx, convID, text); err != nil {
		return 0, fmt.Errorf("保存会话失败：%w", err)
	}
	if _, err := r.store.AppendMessage(ctx, convID, "user", text, ""); err != nil {
		return 0, fmt.Errorf("保存用户消息失败：%w", err)
	}
	mdl, err := r.buildModel(ctx)
	if err != nil {
		return 0, err
	}
	tools, err := r.buildTools()
	if err != nil {
		return 0, fmt.Errorf("构造检索工具失败：%w", err)
	}
	a, err := llmagent.New(llmagent.Config{
		Name:        "ark_memory_agent",
		Description: "基于本机记忆库回答私人问题的助理。",
		Model:       mdl,
		InstructionProvider: func(agent.ReadonlyContext) (string, error) {
			return instruction, nil
		},
		Tools: tools,
	})
	if err != nil {
		return 0, fmt.Errorf("构造 Agent 失败：%w", err)
	}
	// 每轮都新建会话，历史只从 SQLite 注入，避免重启后“库历史”和“进程内 session”重复。
	loggingPlugin, err := loggingplugin.New("ark")
	if err != nil {
		return 0, fmt.Errorf("构造日志插件失败：%w", err)
	}
	runner, err := adkrunner.New(adkrunner.Config{
		AppName:           "ark",
		Agent:             a,
		SessionService:    session.InMemoryService(),
		AutoCreateSession: true,
		PluginConfig: adkrunner.PluginConfig{
			Plugins: []*plugin.Plugin{loggingPlugin},
		},
	})
	if err != nil {
		return 0, fmt.Errorf("构造 Runner 失败：%w", err)
	}

	var answer strings.Builder
	var runErr error
	for event, err := range runner.Run(
		ctx, "local", strconv.FormatInt(convID, 10)+"-"+strconv.FormatInt(time.Now().UnixNano(), 10),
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
			r.emitDelta(convID, delta)
			continue
		}
		// 非流式模型只有这条完整文本；流式模型这里通常与已推送的增量重复。
		if answer.Len() == 0 {
			answer.WriteString(delta)
			r.emitDelta(convID, delta)
		}
	}
	if runErr != nil {
		r.emitError(convID, runErr)
		return 0, runErr
	}
	if answer.Len() == 0 {
		answer.WriteString("（模型没有返回文本）")
		r.emitDelta(convID, "（模型没有返回文本）")
	}
	msgID, err := r.store.AppendMessage(ctx, convID, "assistant", answer.String(), "")
	if err != nil {
		return 0, fmt.Errorf("保存回复失败：%w", err)
	}
	r.emit(app.AgentTokenPayload{ConvID: convID, Done: true})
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

func (r *Runner) emitDelta(convID int64, delta string) {
	if delta == "" || r.emit == nil {
		return
	}
	r.emit(app.AgentTokenPayload{ConvID: convID, Delta: delta})
}

func (r *Runner) emitError(convID int64, err error) {
	if r.emit == nil || err == nil {
		return
	}
	r.emit(app.AgentTokenPayload{ConvID: convID, Error: err.Error(), Done: true})
}

// RecentMessages 暴露最近几轮对话，供界面或测试检查历史；普通一轮对话由 ADK 会话持有。
func (r *Runner) RecentMessages(ctx context.Context, convID int64, limit int) ([]store.Message, error) {
	return r.store.RecentMessages(ctx, convID, limit)
}
