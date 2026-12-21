// Package agent 负责对话运行：模型选择、系统提示词快照、会话与事件桥接。
package agent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log"
	"strings"
	"sync"
	"time"

	aguiev "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	aguitypes "github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/types"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/platform"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/plugin/loggingplugin"
	adkrunner "google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"ark/internal/agent/agui"
	"ark/internal/agent/tools"
	"ark/internal/config"
	"ark/internal/contextfiles"
	"ark/internal/idutil"
	"ark/internal/llm"
	"ark/internal/model"
	"ark/internal/service"
)

// Runner 负责一轮对话：构造 adk-go Runner、挂载检索工具、驱动事件循环。
// RunnerDeps 是对话运行器需要注入的具体服务。
type RunnerDeps struct {
	Photos         *service.PhotoService
	Conversations  *service.ConversationService
	Sessions       *service.ADKSessionService
	Settings       *service.SettingsService
	Imports        *service.ImportService
	WorkspaceFiles *service.WorkspaceFileService
	Registry       *llm.Registry
	ContextFiles   *contextfiles.Store
	Paths          config.Paths
}

type Runner struct {
	conversations  *service.ConversationService
	sessions       session.Service
	settings       *service.SettingsService
	workspaceFiles *service.WorkspaceFileService
	tools          *tools.Tools
	registry       *llm.Registry
	model          adkmodel.LLM // 非空时覆盖注册表配置，主要给测试注入替身
	contextFiles   *contextfiles.Store
	paths          config.Paths
	snapshotsMu    sync.Mutex
	snapshots      map[string]string // 会话 → 会话开始时的系统提示词快照

	langfusePlugins  []*plugin.Plugin // Langfuse 追踪插件，未接入时为空
	langfuseShutdown func(context.Context) error
}

// NewRunner 用显式依赖创建对话运行器。提供方与密钥从本机设置读取，默认 DeepSeek。
// 工具集由 NewRunner 构造，调用方无需直接创建 Tools。
func NewRunner(deps RunnerDeps) *Runner {
	r := &Runner{
		conversations:  deps.Conversations,
		sessions:       deps.Sessions,
		settings:       deps.Settings,
		workspaceFiles: deps.WorkspaceFiles,
		tools: tools.NewTools(tools.ToolDeps{
			Photos: deps.Photos, Imports: deps.Imports, WorkspaceFiles: deps.WorkspaceFiles,
			ContextFiles: deps.ContextFiles, Settings: deps.Settings, Paths: deps.Paths,
		}),
		registry:     deps.Registry,
		contextFiles: deps.ContextFiles,
		paths:        deps.Paths,
	}
	// ~/.myark/langfuse.json 提供凭据时接入追踪；未配置时为空操作。
	// 接入失败不影响运行器构造，追踪只是可选能力。
	if err := r.enableLangfuse(); err != nil {
		log.Printf("接入 Langfuse 失败：%v", err)
	}
	return r
}

// ThinkingMode 是本轮对话的思考模式。
type ThinkingMode int

const (
	ThinkingDefault ThinkingMode = iota // 沿用默认：开启思考，中等强度
	ThinkingOff
	ThinkingLow
	ThinkingMedium
	ThinkingHigh
)

// RunInput 是一轮对话的输入。
type RunInput struct {
	SessionID string // AG-UI threadId；agent 侧对应 ADK sessionID；为空表示首轮，由 agent 创建
	Prompt    string
	Thinking  ThinkingMode
	// RunID 是本次 AG-UI run 的 ID；为空时生成新的 UUIDv7。审批恢复是一次新
	// run，因此也必须用新的 RunID，不能复用 ADK invocationID。
	RunID string
	// Resume 非空表示恢复因工具审批暂停的 run。恢复时 Prompt 必须为空。
	Resume []aguitypes.ResumeEntry
}

// newADKRunner 为当前轮构造 ADK runner；只在 ADK 事件流内部调用，不对外暴露 runner 对象。
//
// 这里的错误都属于 RUN_STARTED 之前的失败，由上层以 error 产出；
// 进入运行期后的失败由 ADK 事件流透出并由 streamAGUI 转成 RUN_ERROR。
func (r *Runner) newADKRunner(ctx context.Context, in RunInput) (*adkrunner.Runner, error) {
	text := strings.TrimSpace(in.Prompt)
	if len(in.Resume) == 0 && text == "" {
		return nil, errors.New("ark/agent: 消息不能为空")
	}
	sessionID := strings.TrimSpace(in.SessionID)
	if sessionID == "" {
		return nil, errors.New("ark/agent: 会话 ID 不能为空，请先调用 CreateSession")
	}

	mdl, err := r.buildModel(ctx)
	if err != nil {
		return nil, err
	}
	tools, err := r.tools.Build()
	if err != nil {
		return nil, fmt.Errorf("构造工具失败：%w", err)
	}
	a, err := llmagent.New(llmagent.Config{
		Name:        "ark_agent",
		Description: "",
		Model:       mdl,
		// Instruction 会按模板解析 {...}；个人文件内容可能包含花括号，改用 Provider 保留原文。
		InstructionProvider: func(_ agent.ReadonlyContext) (string, error) {
			instruction, fresh := r.sessionInstruction(sessionID)
			if fresh {
				log.Printf("ark/agent: 系统提示词（session=%s）：\n%s", sessionID, instruction)
			}
			return instruction, nil
		},
		Tools: tools,
		GenerateContentConfig: &genai.GenerateContentConfig{
			ThinkingConfig: thinkingConfig(in.Thinking),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("构造 Agent 失败：%w", err)
	}
	sessionDir := ""
	if r.workspaceFiles != nil {
		if dir, dirErr := r.workspaceFiles.SessionDir(sessionID); dirErr == nil {
			sessionDir = dir
		}
	}
	hostContextPlugin, err := newHostContextPlugin(sessionDir, time.Now)
	if err != nil {
		return nil, fmt.Errorf("构造宿主上下文插件失败：%w", err)
	}
	loggingPlugin, err := loggingplugin.New("ark")
	if err != nil {
		return nil, fmt.Errorf("构造日志插件失败：%w", err)
	}
	plugins := []*plugin.Plugin{hostContextPlugin, loggingPlugin}
	plugins = append(plugins, r.langfusePlugins...)
	ar, err := adkrunner.New(adkrunner.Config{
		AppName:        model.AgentAppName,
		Agent:          a,
		SessionService: r.sessions,
		PluginConfig: adkrunner.PluginConfig{
			Plugins: plugins,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("构造 Runner 失败：%w", err)
	}
	return ar, nil
}

// errStreamStopped 表示用户主动停止了本轮，不是运行错误；streamAGUI 据此
// 产出 user_stop 的中断终态，而不是 RUN_ERROR。
var errStreamStopped = errors.New("ark/agent: 用户停止了这一轮")

// streamADK 准备并运行一轮 ADK，产出原始 ADK session.Event。
//
// 会话创建与标题设置由 Run 在调用前完成；这里假定 in.SessionID 非空。
// prepare 阶段的失败以 error 产出，ADK 运行期的 error 原样透出。
func (r *Runner) streamADK(ctx context.Context, in RunInput) iter.Seq2[*session.Event, error] {
	return func(yield func(*session.Event, error) bool) {
		ar, err := r.newADKRunner(ctx, in)
		if err != nil {
			yield(nil, err)
			return
		}
		if ar == nil {
			return
		}
		// 覆盖框架默认的随机 UUIDv4：框架生成模型事件 ID 的地方用的就是
		// platform.NewUUID(ctx)，装上 provider 后事件 ID 变成 UUIDv7。UUIDv7 的字典序
		// 就是生成序，库内 ORDER BY timestamp, id 在时间戳并列时才能保住同一轮事件的
		// 先后顺序；随机 v4 会让同一轮里的顺序随机。
		ctx = platform.WithUUIDProvider(ctx, idutil.UUIDv7Provider())
		sessionID := strings.TrimSpace(in.SessionID)
		msg, err := buildRunMessage(in)
		if err != nil {
			yield(nil, err)
			return
		}
		cfg := agent.RunConfig{StreamingMode: agent.StreamingModeSSE}
		for ev, err := range ar.Run(ctx, model.AgentUserID, sessionID, msg, cfg) {
			// 取消优先于错误：ctx 取消后框架多半会再吐一个 error，
			// 那是「用户停了」而不是「这一轮失败了」。交给 streamAGUI
			// 转成 user_stop 的 interrupt 终态。
			if ctx.Err() != nil {
				yield(nil, errStreamStopped)
				return
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}

// streamAGUI 把 ADK 事件流翻译成 AG-UI 事件。meta 非空时在 RUN_STARTED 之后
// 立即补一条 CUSTOM 会话元数据事件，界面用它切换草稿会话并设置标题。
//
// RUN_STARTED 产出之前的失败以 error 产出；一旦 RUN_STARTED 产出，后续失败
// 一律在事件流里表达为 RUN_ERROR。
func (r *Runner) streamAGUI(ctx context.Context, in RunInput, meta *SessionMeta) iter.Seq2[aguiev.Event, error] {
	return func(yield func(aguiev.Event, error) bool) {
		e := agui.NewEmitter(func(ev aguiev.Event) bool { return yield(ev, nil) })
		c := agui.NewConverter(in.SessionID)
		c.SetRunID(in.RunID)
		started := false
		for ev, err := range r.streamADK(ctx, in) {
			if err != nil {
				if errors.Is(err, errStreamStopped) {
					if !started {
						return
					}
					e.Emit(c.FinishRunStopped()...)
					return
				}
				if !started {
					yield(nil, err)
					return
				}
				e.Emit(c.ErrorRun(err)...)
				return
			}
			if ev == nil {
				continue
			}
			if !started {
				c.SetInvocationID(ev.InvocationID)
				if !e.Emit(c.StartRun()) {
					return
				}
				started = true
				if meta != nil && !e.Emit(NewSessionMetaEvent(*meta)) {
					return
				}
			}

			// 错误事件优先于同事件的正文：事件带错时这一轮已经结束，剩下的半截正文不该再出去。
			if ev.ErrorMessage != "" || ev.ErrorCode != "" {
				c.AddUsage(ev)
				message := ev.ErrorMessage
				if message == "" {
					message = ev.ErrorCode
				}
				e.Emit(c.ErrorRun(errors.New(message))...)
				return
			}
			// 转换层只造事件，投递层只送事件：两步分开。
			if !e.Emit(c.Convert(ev)...) {
				return // 消费者 break：不补终态
			}
		}
		// 没有 RUN_STARTED 就不发终态，避免出现只有 RUN_FINISHED 的非法序列。
		if !started {
			return
		}
		if len(c.PendingInterrupts()) > 0 {
			e.Emit(c.FinishRunInterrupted()...)
		} else {
			e.Emit(c.FinishRun()...)
		}
	}
}

// Run 实现 chat.Runner：自描述地跑完一轮对话，把 AG-UI 事件逐个产出。
//
// sessionId 为空表示首轮：先定标题、创建 ADK 会话，再在 RUN_STARTED 之后
// 产出 CUSTOM session_meta 事件（携带真实 threadId 与标题），界面据此把草稿
// 会话切换成真实会话。RUN_STARTED 之前的失败以 error 产出；产出之后，后续
// 失败一律在事件流里表达为 RUN_ERROR。
func (r *Runner) Run(ctx context.Context, in RunInput) iter.Seq2[aguiev.Event, error] {
	return func(yield func(aguiev.Event, error) bool) {
		resume := len(in.Resume) > 0
		prompt := strings.TrimSpace(in.Prompt)
		if !resume && prompt == "" {
			yield(nil, errors.New("ark/agent: 消息不能为空"))
			return
		}
		if resume && prompt != "" {
			yield(nil, errors.New("ark/agent: 恢复审批时不能同时发送消息"))
			return
		}
		if resume && strings.TrimSpace(in.SessionID) == "" {
			yield(nil, errors.New("ark/agent: 恢复审批需要会话 ID"))
			return
		}
		if resume {
			if err := r.validateResume(ctx, in); err != nil {
				yield(nil, err)
				return
			}
		}
		if strings.TrimSpace(in.RunID) == "" {
			runID, err := idutil.NewUUIDv7()
			if err != nil {
				yield(nil, err)
				return
			}
			in.RunID = runID
		}
		if resume {
			for ev, err := range r.streamAGUI(ctx, in, nil) {
				if err != nil {
					yield(nil, err)
					return
				}
				if ev == nil {
					continue
				}
				if !yield(ev, nil) {
					return
				}
			}
			return
		}
		sessionId := strings.TrimSpace(in.SessionID)
		var meta *SessionMeta
		if sessionId == "" {
			title := r.sessionTitle(ctx, prompt)
			id, err := r.CreateSession(ctx, title)
			if err != nil {
				yield(nil, err)
				return
			}
			sessionId = id
			meta = &SessionMeta{ThreadID: id, Title: title}
		}
		runInput := in
		runInput.SessionID = sessionId
		for ev, err := range r.streamAGUI(ctx, runInput, meta) {
			if err != nil {
				yield(nil, err)
				return
			}
			if ev == nil {
				continue
			}
			if !yield(ev, nil) {
				return
			}
		}
	}
}
