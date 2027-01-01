// Package agent 负责对话运行：模型选择、系统提示词快照、会话与事件桥接。
package agent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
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
	"google.golang.org/adk/v2/session/compaction"
	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/genai"

	"github.com/hellolyx1618/ark/internal/agent/agui"
	"github.com/hellolyx1618/ark/internal/agent/guard"
	"github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/llm"
	"github.com/hellolyx1618/ark/internal/mcp"
	"github.com/hellolyx1618/ark/internal/service"
	"github.com/hellolyx1618/ark/internal/skill"
	"github.com/hellolyx1618/ark/internal/usage"
	"github.com/hellolyx1618/ark/internal/utils"
)

var (
	_ skill.MCPProvider     = (*mcp.Manager)(nil)
	_ skill.ToolProvider    = (*tools.Catalog)(nil)
	_ service.SessionScoped = (*Runner)(nil)
)

// Deps 是对话运行器需要注入的具体服务。
type Deps struct {
	Conversations  *service.ConversationService
	Sessions       *service.ADKSessionService
	Artifacts      *service.ArtifactService
	Settings       *service.SettingsService
	WorkspaceFiles *service.WorkspaceFileService
	ContextFiles   *contextfiles.Store
	Registry       *llm.Registry
	// Model 非空时覆盖注册表配置，主要给测试注入替身。
	Model   adkmodel.LLM
	Policy  *PolicyService
	Catalog *tools.Catalog
	MCP     *mcp.Manager
	Skills  *skill.Service
	// Plugins 是额外挂到 ADK runner 的插件（例如 Langfuse 追踪）；可为空。
	Plugins []*plugin.Plugin
}

// Runner 负责一轮对话：构造 adk-go Runner、挂载检索工具、驱动事件循环。
// 这里也是 skill 与 tools/mcp 的装配点；接口检查放在装配层，避免实现包反向导入 skill。
type Runner struct {
	conversations  *service.ConversationService
	sessions       session.Service
	artifacts      *service.ArtifactService
	settings       *service.SettingsService
	workspaceFiles *service.WorkspaceFileService
	contextFiles   *contextfiles.Store
	registry       *llm.Registry
	model          adkmodel.LLM // 非空时覆盖注册表配置，主要给测试注入替身
	policy         *PolicyService
	catalog        *tools.Catalog
	mcp            *mcp.Manager
	skills         *skill.Service
	extraPlugins   []*plugin.Plugin

	snapshotsMu sync.Mutex
	snapshots   map[string]string // 会话 → 会话开始时的系统提示词快照
}

const (
	agentName        = "ark_agent"
	agentDescription = ""
)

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
	Parts     []InputPart
	Thinking  ThinkingMode
	// RunID 是本次 AG-UI run 的 ID；为空时生成新的 UUIDv7。审批恢复是一次新
	// run，因此也必须用新的 RunID，不能复用 ADK invocationID。
	RunID string
	// Resume 非空表示恢复因工具审批暂停的 run。恢复时 Parts 必须为空。
	Resume []aguitypes.ResumeEntry
}

// turn 是一轮对话的运行期状态：策略快照，以及由它派生的全部预算守卫与用量计数器。
// 它们必须基于同一份快照，所以放在一起创建；sessionID 是 Run 归一化后的值。
type turn struct {
	sessionID    string
	started      time.Time
	policy       RunPolicy
	tokenGuard   *guard.TokenBudgetGuard
	toolGuard    *guard.ToolBudgetGuard
	outputGuards guard.ToolOutputGuards
	usageTracker *contextUsageTracker
	// compactions 接收本轮落库的压缩事件；adk-go 不把它们放进 Runner.Run 的事件流。
	compactions chan *session.Event
}

func newTurn(sessionID string, policy RunPolicy) *turn {
	return &turn{
		sessionID:    sessionID,
		started:      time.Now(),
		policy:       policy,
		tokenGuard:   guard.NewTokenBudgetGuard(policy.MaxTotalTokens),
		toolGuard:    guard.NewToolBudgetGuard(policy.ToolBudget),
		outputGuards: guard.NewToolOutputGuards(policy.ToolBudget.MaxOutputBytes),
		usageTracker: newContextUsageTracker(),
		compactions:  make(chan *session.Event, 8),
	}
}

// drainCompactions 取出本轮尚未投给 AG-UI 的压缩事件，按落库顺序返回。
func (t *turn) drainCompactions() []*session.Event {
	if t == nil || t.compactions == nil {
		return nil
	}
	var out []*session.Event
	for {
		select {
		case ev := <-t.compactions:
			out = append(out, ev)
		default:
			return out
		}
	}
}

// compactionObserver 包装 session.Service，只在压缩事件成功落库后通知本轮。
// adk-go 的 compactor 直接调用 session.Service.AppendEvent 写入摘要事件，
// 这条路径既不经过 Runner.Run 的事件流，也不经过插件，所以界面提示与摘要
// 用量都要从这里观察。
type compactionObserver struct {
	session.Service
	sessionID    string
	onCompaction func(*session.Event)
}

func (s *compactionObserver) AppendEvent(ctx context.Context, sess session.Session, ev *session.Event) error {
	if err := s.Service.AppendEvent(ctx, sess, ev); err != nil {
		return err
	}
	if ev != nil && ev.Actions.Compaction != nil && s.onCompaction != nil &&
		(s.sessionID == "" || sess == nil || sess.ID() == s.sessionID) {
		s.onCompaction(ev)
	}
	return nil
}

// NewRunner 用显式依赖创建对话运行器。提供方与密钥从本机设置读取，默认 DeepSeek。
// 内置工具由调用方通过 Catalog 注入，Runner 不隐式构造任何服务。
func NewRunner(deps Deps) *Runner {
	return &Runner{
		conversations:  deps.Conversations,
		sessions:       deps.Sessions,
		artifacts:      deps.Artifacts,
		settings:       deps.Settings,
		workspaceFiles: deps.WorkspaceFiles,
		contextFiles:   deps.ContextFiles,
		registry:       deps.Registry,
		model:          deps.Model,
		policy:         deps.Policy,
		catalog:        deps.Catalog,
		mcp:            deps.MCP,
		skills:         deps.Skills,
		extraPlugins:   deps.Plugins,
	}
}

// Run 实现 chat.Runner：自描述地跑完一轮对话，把 AG-UI 事件逐个产出。
//
// sessionId 为空表示首轮：先定标题、创建 ADK 会话，再在 RUN_STARTED 之后
// 产出 CUSTOM session_meta 事件（携带真实会话 ID 与标题），界面据此把草稿
// 会话切换成真实会话。RUN_STARTED 之前的失败以 error 产出；产出之后，后续
// 失败一律在事件流里表达为 RUN_ERROR。
func (r *Runner) Run(ctx context.Context, in RunInput) iter.Seq2[aguiev.Event, error] {
	return func(yield func(aguiev.Event, error) bool) {
		input := in
		// 本轮只取这一份策略快照：墙钟、预算与压缩配置都从它读取。
		policy := r.policy.Snapshot()
		// 墙钟只作用于本轮；它是 streamTurn 传入 context 的子 context。
		// 用户停止仍由父 context 的 cancel 触发，两者不能混成一个来源。
		runCtx := ctx
		if wallClock := policy.WallClock; wallClock > 0 {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithTimeoutCause(ctx, wallClock, errWallClockExceeded)
			defer cancel()
		}
		if err := r.validateRunInput(runCtx, input); err != nil {
			yield(nil, err)
			return
		}
		if strings.TrimSpace(input.RunID) == "" {
			runID, err := utils.NewUUIDv7()
			if err != nil {
				yield(nil, err)
				return
			}
			input.RunID = runID
		}

		input.SessionID = strings.TrimSpace(input.SessionID)
		var meta *agui.SessionMeta
		// 标题模型调用是旁路调用：保存到会话事件并计入本轮预算，但不进页脚。
		var sideUsage []usage.TurnUsage
		if len(input.Resume) == 0 && input.SessionID == "" {
			title, side := r.sessionTitleWithUsage(runCtx, strings.TrimSpace(input.PromptText()))
			id, err := r.createSession(runCtx, title)
			if err != nil {
				yield(nil, err)
				return
			}
			input.SessionID = id
			meta = &agui.SessionMeta{SessionID: id, Title: title}
			sideUsage = side
			if len(sideUsage) > 0 {
				r.persistSideUsage(runCtx, id, "title", sideUsage)
			}
		}

		t := newTurn(input.SessionID, policy)
		for _, u := range sideUsage {
			t.tokenGuard.Seed(u.Total())
		}
		for ev, err := range r.streamAGUI(runCtx, input, meta, t) {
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

func (r *Runner) validateRunInput(ctx context.Context, in RunInput) error {
	resume := len(in.Resume) > 0
	hasContent := strings.TrimSpace(in.PromptText()) != "" || in.HasImages()
	switch {
	case !resume && !hasContent:
		return errors.New("ark/agent: 消息不能为空")
	case resume && hasContent:
		return errors.New("ark/agent: 恢复审批时不能同时发送消息")
	case resume && strings.TrimSpace(in.SessionID) == "":
		return errors.New("ark/agent: 恢复审批需要会话 ID")
	}
	if !resume {
		images := 0
		for _, part := range in.Parts {
			if part.Image == nil {
				continue
			}
			images++
			if images > MaxImagesPerTurn {
				return fmt.Errorf("ark/agent: 一轮最多附带 %d 张图片", MaxImagesPerTurn)
			}
			if _, err := SupportedImageMIME(part.Image.Data); err != nil {
				return err
			}
		}
	}
	if resume {
		return r.validateResume(ctx, in)
	}
	return nil
}

// streamAGUI 把 ADK 事件流翻译成 AG-UI 事件。meta 非空时在 RUN_STARTED 之后
// 立即补一条 CUSTOM 会话元数据事件，界面用它切换草稿会话并设置标题。
//
// RUN_STARTED 产出之前的失败以 error 产出；一旦 RUN_STARTED 产出，后续失败
// 一律在事件流里表达为 RUN_ERROR。
func (r *Runner) streamAGUI(ctx context.Context, in RunInput, meta *agui.SessionMeta, t *turn) iter.Seq2[aguiev.Event, error] {
	return func(yield func(aguiev.Event, error) bool) {
		e := agui.NewEmitter(func(ev aguiev.Event) bool { return yield(ev, nil) })
		c := agui.NewConverter(in.SessionID)
		c.SetRunID(in.RunID)
		// RUN_STARTED 之前只能把错误交回调用方；之后一律走 AG-UI 终态事件。
		// finish 是唯一的错误出口：用户停止是中断终态，其他失败才是 RUN_ERROR。
		// persist 为 true 表示错误来自 streamADK 的 error 通道；ADK 没有把它存成
		// 会话事件，需要补一条，否则重启后无法从 agent_events 恢复失败轮次。
		// 压缩事件不进入 ADK 事件流，由 turn.compactions 观察队列送达；
		// CUSTOM 与 RUN_STARTED 的先后顺序交给 Converter 维护。
		emitCompactions := func() bool {
			for _, ev := range t.drainCompactions() {
				if !e.Emit(c.ObserveCompaction(ev)) {
					return false
				}
			}
			return true
		}
		// persistTurnContext 在终态收口前把本轮的上下文占用结果落库，历史
		// 回放直接读这份结果；只在 RUN_STARTED 之后调用。
		persistTurnContext := func() {
			used, estimated, bd := c.ContextState()
			r.persistTurnUsage(ctx, in.SessionID, c.InvocationID(), used, estimated, bd)
		}
		finish := func(err error, persist bool) {
			switch {
			case errors.Is(err, context.Canceled) && ctx.Err() != nil:
				if c.RunStarted() {
					r.persistRunStopped(ctx, in.SessionID, c.InvocationID())
					persistTurnContext()
					e.Emit(c.FinishRunStopped()...)
				}
			case c.RunStarted():
				details := runErrorDetails(err, t)
				if persist {
					r.persistRunFailure(ctx, in.SessionID, c.InvocationID(), err, details)
				}
				persistTurnContext()
				e.Emit(c.ErrorRunWithDetails(RunErrorMessageFor(err, details), RunErrorCode(err), details)...)
			default:
				yield(nil, err)
			}
		}
		for ev, err := range r.streamADK(ctx, in, t) {
			if !emitCompactions() {
				return
			}
			if err != nil {
				finish(err, true)
				return
			}
			if ev == nil {
				continue
			}
			if !c.RunStarted() {
				if !e.Emit(c.StartRun(ev.InvocationID)) {
					return
				}
				if meta != nil && !e.Emit(agui.NewSessionMetaEvent(*meta)) {
					return
				}
				if !e.Emit(c.FlushCompactions()...) {
					return
				}
			}

			// 错误事件优先于同事件的正文：事件带错时这一轮已经结束，剩下的半截正文不该再出去。
			if ev.ErrorMessage != "" || ev.ErrorCode != "" {
				c.ObserveContext(ev)
				finish(runErrorFromEvent(ev), false) // ADK 已把这个事件存进会话
				return
			}
			// 转换层只造事件，投递层只送事件：两步分开。
			if !e.Emit(c.Convert(ev)...) {
				return // 消费者 break：不补终态
			}
		}
		if !emitCompactions() {
			return
		}
		// 没有 RUN_STARTED 就不发终态，避免出现只有 RUN_FINISHED 的非法序列。
		if !c.RunStarted() {
			return
		}
		persistTurnContext()
		e.Emit(c.Finish()...)
	}
}

// runErrorFromEvent 把 ADK 事件自带的错误字段变成同一套 RunError，交给 finish 输出。
func runErrorFromEvent(ev *session.Event) error {
	message := ev.ErrorMessage
	if message == "" {
		message = ev.ErrorCode
	}
	return &RunError{Code: ev.ErrorCode, Message: message}
}

// streamADK 准备并运行一轮 ADK，产出原始 ADK session.Event。t 是 Run 为本轮
// 创建的运行期状态，这里只负责恢复轮的预算补种与事件循环。
//
// 会话创建与标题设置由 Run 在调用前完成；这里假定 in.SessionID 非空。
// prepare 阶段的失败以 error 产出，ADK 运行期的 error 原样透出。
func (r *Runner) streamADK(ctx context.Context, in RunInput, t *turn) iter.Seq2[*session.Event, error] {
	return func(yield func(*session.Event, error) bool) {
		if len(in.Resume) > 0 {
			// 预算覆盖整个逻辑轮次：把审批暂停前已落库的用量先计入，
			// 若已超限则在恢复轮的第一个模型调用前直接拦截。
			t.tokenGuard.Seed(r.priorTurnTokens(ctx, t.sessionID, in.Resume))
		}
		ar, err := r.newADKRunner(ctx, in, t)
		if err != nil {
			yield(nil, err)
			return
		}
		// 覆盖框架默认的随机 UUIDv4：框架生成模型事件 ID 的地方用的就是
		// platform.NewUUID(ctx)，装上 provider 后事件 ID 变成 UUIDv7。UUIDv7 的字典序
		// 就是生成序，库内 ORDER BY timestamp, id 在时间戳并列时才能保住同一轮事件的
		// 先后顺序；随机 v4 会让同一轮里的顺序随机。
		ctx = platform.WithUUIDProvider(ctx, utils.UUIDv7Provider())
		msg, err := buildRunMessage(in)
		if err != nil {
			yield(nil, err)
			return
		}
		cfg := agent.RunConfig{
			StreamingMode: agent.StreamingModeSSE,
			MaxLLMCalls:   t.policy.MaxLLMCalls,
		}
		for ev, err := range ar.Run(ctx, domain.AgentUserID, t.sessionID, msg, cfg) {
			// context 结束优先于框架随后返回的错误。
			if ctx.Err() != nil {
				// cause 已经带最终原因：WithTimeoutCause 给的是 errWallClockExceeded，
				// 用户取消是 context.Canceled；这里不再做二次转换。
				yield(nil, context.Cause(ctx))
				return
			}
			if err != nil {
				// 压缩只是优化：本轮事件已经落库，摘要失败不应把回答变成 RUN_ERROR。
				if errors.Is(err, compaction.ErrCompaction) {
					slog.Warn("ark/agent: 上下文压缩失败，继续本轮对话", "err", err)
					continue
				}
				yield(nil, err)
				return
			}
			// 事件流统一累计本轮预算：主模型响应经 tokenGuard.AddUsage 归一到
			// TurnUsage.Total()，跳过 partial 分片避免重复计数；压缩摘要由下方
			// 回调同样计入，标题等旁路调用在 Run 里通过 Seed 预置。
			if ev != nil && !ev.Partial {
				t.tokenGuard.AddUsage(ev.UsageMetadata)
			}
			if !yield(ev, nil) {
				return
			}
		}
	}
}

// newADKRunner 为当前轮构造 ADK runner；只在 ADK 事件流内部调用，不对外暴露 runner 对象。
// t 是本轮的预算与用量状态，这里只把它们接到回调上。
//
// 这里的错误都属于 RUN_STARTED 之前的失败，由上层以 error 产出；
// 进入运行期后的失败由 ADK 事件流透出并由 streamAGUI 转成 RUN_ERROR。
func (r *Runner) newADKRunner(ctx context.Context, in RunInput, t *turn) (*adkrunner.Runner, error) {
	mdl, err := r.buildModel(ctx, in.Thinking)
	if err != nil {
		return nil, err
	}
	builtTools := r.catalog.All()
	a, err := llmagent.New(llmagent.Config{
		Name:        agentName,
		Description: agentDescription,
		Model:       mdl,
		// Instruction 会按模板解析 {...}；个人文件内容可能包含花括号，改用 Provider 保留原文。
		InstructionProvider: func(ctx agent.ReadonlyContext) (string, error) {
			instruction, fresh := r.sessionInstruction(ctx, t.sessionID)
			if fresh {
				slog.Debug("ark/agent: 生成系统提示词", "session", t.sessionID, "chars", len(instruction))
			}
			return instruction, nil
		},
		Tools:                builtTools,
		Toolsets:             r.buildToolsets(ctx),
		BeforeModelCallbacks: []llmagent.BeforeModelCallback{t.toolGuard.BeforeModel, t.tokenGuard.BeforeModel, t.usageTracker.BeforeModel},
		AfterModelCallbacks:  []llmagent.AfterModelCallback{t.usageTracker.AfterModel},
		BeforeToolCallbacks:  []llmagent.BeforeToolCallback{t.toolGuard.BeforeTool, t.tokenGuard.BeforeTool},
		AfterToolCallbacks:   []llmagent.AfterToolCallback{t.toolGuard.AfterTool, t.outputGuards.AfterTool},
		OnToolErrorCallbacks: []llmagent.OnToolErrorCallback{tools.NewToolErrorCallback().OnToolError},
		GenerateContentConfig: &genai.GenerateContentConfig{
			ThinkingConfig: thinkingConfig(in.Thinking),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("构造 Agent 失败：%w", err)
	}
	plugins, err := r.plugins(t.sessionID)
	if err != nil {
		return nil, err
	}
	compactCfg, err := r.compactionConfig(ctx, mdl, t.policy)
	if err != nil {
		return nil, err
	}
	sessionSvc := r.sessions
	if sessionSvc != nil && t != nil && t.compactions != nil {
		sessionSvc = &compactionObserver{
			Service:   sessionSvc,
			sessionID: t.sessionID,
			onCompaction: func(ev *session.Event) {
				// 摘要调用也消耗 token，按本轮预算口径直接计入；不回注 ADK 事件流。
				if ev != nil && !ev.Partial {
					t.tokenGuard.AddUsage(ev.UsageMetadata)
				}
				select {
				case t.compactions <- ev:
				default:
				}
			},
		}
	}
	ar, err := adkrunner.New(adkrunner.Config{
		AppName:         domain.AgentAppName,
		Agent:           a,
		SessionService:  sessionSvc,
		ArtifactService: r.artifacts,
		Compaction:      compactCfg,
		PluginConfig: adkrunner.PluginConfig{
			Plugins: plugins,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("构造 Runner 失败：%w", err)
	}
	return ar, nil
}

// plugins 返回本轮挂到 ADK runner 上的插件：身份提示清理、宿主上下文、日志，
// 以及接入后才有的 Langfuse 追踪。
func (r *Runner) plugins(sessionID string) ([]*plugin.Plugin, error) {
	sessionDir := ""
	if r.workspaceFiles != nil {
		if dir, err := r.workspaceFiles.SessionDir(sessionID); err == nil {
			sessionDir = dir
		}
	}
	hostContextPlugin, err := newHostContextPlugin(sessionDir, time.Now)
	if err != nil {
		return nil, fmt.Errorf("构造宿主上下文插件失败：%w", err)
	}
	stripIdentityPlugin, err := newStripAgentIdentityPlugin(agentName, agentDescription)
	if err != nil {
		return nil, fmt.Errorf("构造身份提示清理插件失败：%w", err)
	}
	loggingPlugin, err := loggingplugin.New("ark")
	if err != nil {
		return nil, fmt.Errorf("构造日志插件失败：%w", err)
	}
	plugins := []*plugin.Plugin{stripIdentityPlugin, hostContextPlugin, loggingPlugin}
	return append(plugins, r.extraPlugins...), nil
}

// buildToolsets 组装本轮对话的 MCP 工具集和技能工具集。
// MCP 配置刷新与技能扫描在这里完成；单个来源失败只记录日志并降级，不阻断基础工具。
func (r *Runner) buildToolsets(ctx context.Context) []adktool.Toolset {
	var toolsets []adktool.Toolset
	if r.mcp != nil {
		if err := r.mcp.RefreshIfChanged(ctx); err != nil {
			slog.Warn("ark/mcp: 刷新配置失败", "err", err)
		}
		toolsets = r.mcp.Snapshot().Toolsets()
	}
	var skillResult skill.Result
	if r.skills != nil {
		var err error
		skillResult, err = r.skills.Load(ctx, r.skillCapabilities())
		if err != nil {
			slog.Warn("ark/skill: 加载失败", "err", err)
			skillResult = skill.Result{}
		}
	}
	if skillResult.Toolset != nil {
		toolsets = append(toolsets, skillResult.Toolset)
	}
	return toolsets
}

// skillCapabilities 返回当前内建工具和 MCP 状态组成的能力集，供技能求值与提示词生成使用。
// 提供方来自 Runner 自身持有的 Catalog / MCP，不额外注入。
func (r *Runner) skillCapabilities() skill.Capabilities {
	var toolProvider skill.ToolProvider
	if r != nil && r.catalog != nil {
		toolProvider = r.catalog
	}
	var mcpProvider skill.MCPProvider
	if r != nil && r.mcp != nil {
		mcpProvider = r.mcp
	}
	return skill.Capabilities{
		ToolProvider: toolProvider,
		MCPProvider:  mcpProvider,
	}
}
