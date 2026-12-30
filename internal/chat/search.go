package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/agent"
	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/service"
)

// realAnswer 用 Agent Runner 生成一轮回答，事件在后台产出、批量送回主线程折叠。
func (m *Model) realAnswer(c *ui.Context, s *Session, turn *Turn, query string) {
	m.streamTurn(c, s, turn, agent.RunInput{SessionID: s.ID, Prompt: query})
}

// streamTurn 用给定的 RunInput 跑一轮并把事件折回同一 Turn。普通新消息与
// 审批恢复共用这条链路，区别只在 RunInput 带的是 Prompt 还是 Resume。
func (m *Model) streamTurn(c *ui.Context, s *Session, turn *Turn, in agent.RunInput) {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	go func() {
		defer cancel()
		stream := make(chan events.Event, 16)
		runErr := make(chan error, 1)
		go func() {
			defer close(stream)
			for ev, err := range m.runner.Run(ctx, in) {
				if err != nil {
					select {
					case runErr <- err:
					case <-ctx.Done():
					}
					return
				}
				if ev == nil {
					continue
				}
				// 用户停止会先取消 ctx；Runner 在取消后还会发带已消耗用量的
				// RUN_FINISHED/RUN_ERROR。外层读循环一直读到 stream 关闭，
				// 这里阻塞也要把取消后的终态送出去，不能直接丢掉。
				stream <- ev
			}
		}()

		const (
			eventBatchMax  = 32
			eventBatchWait = 16 * time.Millisecond
		)
		ticker := time.NewTicker(eventBatchWait)
		defer ticker.Stop()
		batch := make([]events.Event, 0, eventBatchMax)
		flush := func() {
			if len(batch) == 0 {
				return
			}
			pending := batch
			batch = make([]events.Event, 0, eventBatchMax)
			c.Post(func() {
				m.applyGUIEvents(s, turn, pending)
			})
		}
		for {
			select {
			case ev, ok := <-stream:
				if !ok {
					flush()
					var err error
					select {
					case err = <-runErr:
					default:
					}
					m.finishStreamReply(c, s, turn, err, ctx)
					return
				}
				batch = append(batch, ev)
				if len(batch) >= eventBatchMax {
					flush()
				}
			case <-ticker.C:
				flush()
			}
		}
	}()
}

// applyGUIEvent 在主线程折叠一条官方 AG-UI 事件。
func (m *Model) applyGUIEvent(s *Session, turn *Turn, ev events.Event) {
	if ce, ok := ev.(*events.CustomEvent); ok {
		if meta, ok := agentagui.SessionMetaFromEvent(ce); ok {
			if meta.SessionID != "" {
				m.adoptSession(s, meta.SessionID, meta.Title)
			}
			return
		}
		if _, ok := agentagui.CompactionFromEvent(ce); ok {
			if s != nil && turn != nil {
				turn.Compaction.Set(true)
			}
			return
		}
	}
	if s == nil || turn == nil || ev == nil {
		return
	}
	if e, ok := ev.(*events.RunStartedEvent); ok {
		invocationID := e.RunID()
		if base := e.GetBaseEvent(); base != nil {
			if id, ok := base.Metadata[agentagui.InvocationIDMetadataKey].(string); ok && id != "" {
				invocationID = id
			}
		}
		m.useInvocationID(s, turn, invocationID)
	}
	rt := m.runtimeFor(s)
	trt := rt.turnRt[turn.ID]
	if trt == nil {
		trt = rt.addTurn(turn)
	}
	applyTurnEvent(turn, trt, ev)
	// 终态事件携带本轮最近一次模型请求的输入与分项；分项取最近一次而非累加，
	// 它对应当前上下文窗口里的构成，随后统一刷新输入框的上下文提示。
	switch ev.(type) {
	case *events.RunFinishedEvent, *events.RunErrorEvent:
		s.ContextBreakdown = terminalContextBreakdown(ev)
		m.syncContextUsage(s)
	}
}

func (m *Model) applyGUIEvents(s *Session, turn *Turn, evs []events.Event) {
	needFiles := false
	for _, ev := range evs {
		if e, ok := ev.(*events.ToolCallResultEvent); ok {
			if _, ok := toolResultFileRef(e.Content); ok {
				needFiles = true
			}
		}
		m.applyGUIEvent(s, turn, ev)
	}
	if needFiles {
		m.loadSessionFiles(s)
	}
	m.logTurnIfDone(s, turn)
}

func (m *Model) turnRuntimeFor(s *Session, turn *Turn) *turnRuntime {
	rt := m.runtimeFor(s)
	if trt := rt.turnRt[turn.ID]; trt != nil {
		return trt
	}
	return rt.addTurn(turn)
}

// finishStreamReply 在主线程收口一轮真实回复。
func (m *Model) finishStreamReply(c *ui.Context, s *Session, turn *Turn, err error, ctx context.Context) {
	c.Post(func() {
		s.Running.Set(false)
		if turn.Status.Peek() == TurnRunning {
			rt := m.turnRuntimeFor(s, turn)
			switch {
			case err != nil:
				failTurn(turn, rt, "对话失败："+streamErrorText(err), agent.RunErrorCode(err))
			case ctx.Err() != nil:
				turn.finish(TurnCancelled)
			default:
				turn.finish(TurnCompleted)
			}
		}
		m.loadSessionFiles(s)
		m.logTurnIfDone(s, turn)
	})
}

// localSearch 是没有注入 Runner 时的降级路径：直接用服务层检索照片并给出结果。
func (m *Model) localSearch(c *ui.Context, s *Session, turn *Turn, query string) {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	go func() {
		defer cancel()
		items, err := m.photos.Search(ctx, query, service.DefaultSearchLimit)
		c.Post(func() {
			if turn.Status.Peek() != TurnRunning {
				s.Running.Set(false)
				return
			}
			rt := m.turnRuntimeFor(s, turn)
			step := NewStep("local-tools-"+turn.ID, StepTools, "执行过程")
			act := NewActivity("local-search", agenttools.ToolQueryPhotosByContent)
			act.Name = toolDisplayName(agenttools.ToolQueryPhotosByContent)
			if err != nil {
				act.Status.Set(ActivityFailed)
				act.Result.Set(`{"error":{"message":"检索失败：` + streamErrorText(err) + `"}}`)
			} else {
				act.Status.Set(ActivityCompleted)
				hits := agenttools.PhotoHits(items)
				encoded, marshalErr := json.Marshal(hits)
				if marshalErr == nil {
					act.Result.Set(`{"result":` + string(encoded) + `}`)
				}
				act.Photos.Set(hits)
			}
			appendStep(turn, rt, step)
			appendActivity(rt, step, act)
			turn.Final.Set(formatSearchAnswer(items, err))
			turn.finish(TurnCompleted)
			s.Running.Set(false)
			m.logTurnIfDone(s, turn)
		})
	}()
}

// sampleAnswer 是没有服务层时的示例回答，直接填一段可展示的最终文本。
func (m *Model) sampleAnswer(s *Session, turn *Turn, query string) {
	rt := m.turnRuntimeFor(s, turn)
	step := NewStep("sample-tools-"+turn.ID, StepTools, "执行过程")
	act := NewActivity("sample-search", agenttools.ToolQueryPhotosByContent)
	act.Name = toolDisplayName(agenttools.ToolQueryPhotosByContent)
	act.Status.Set(ActivityCompleted)
	act.Result.Set(`{"result":[{"id":1}]}`)
	appendStep(turn, rt, step)
	appendActivity(rt, step, act)
	turn.Final.Set(sampleAnswerFor(query))
	turn.finish(TurnCompleted)
	s.Running.Set(false)
	m.logTurnIfDone(s, turn)
}

func streamErrorText(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(agent.RunErrorMessage(err), "ark: ", ""))
}

// formatSearchAnswer 把检索结果写成可以直接显示的文本。
func formatSearchAnswer(items []model.Photo, err error) string {
	if err != nil {
		if errors.Is(err, service.ErrSidecarUnavailable) {
			return "本地模型服务没有运行，暂时不能检索照片。请先在终端启动它。"
		}
		return "检索失败：" + streamErrorText(err)
	}
	if len(items) == 0 {
		return "没有找到足够相关的照片。可以换一种更具体的说法，或先在“导入”页添加照片。"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "我在照片库里找到 %s 张相关照片：\n\n", strconv.Itoa(len(items)))
	for i, item := range items {
		fmt.Fprintf(&b, "%d. **%s**\n", i+1, item.Caption)
		if item.OriginPath != "" {
			fmt.Fprintf(&b, "   - 来源：%s\n", filepath.Base(item.OriginPath))
		}
		if item.TsStart != nil {
			fmt.Fprintf(&b, "   - 时间：%s\n", item.TsStart.Local().Format("2006-01-02 15:04"))
		}
		if item.PlaceName != "" {
			fmt.Fprintf(&b, "   - 地点：%s\n", item.PlaceName)
		}
		if item.OCRText != "" {
			fmt.Fprintf(&b, "   - 照片里的文字：%s\n", item.OCRText)
		}
	}
	b.WriteString("\n对话模型还没有接入，以上是按语义检索到的原始照片记录。")
	return b.String()
}
