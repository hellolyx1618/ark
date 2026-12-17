package chat

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
	"github.com/egoist/mygo/ui"

	"ark/internal/agent"
	"ark/internal/service"
	"ark/internal/store"
)

// searchLimit 是一次问句检索最多返回的照片数，与 agent 的 search_photos 工具一致。
const searchLimit = 10

// realAnswer 用 Agent Runner 生成回复；没有注入 Runner 时退回原始的语义检索展示。
//
// 事件在 agent 协程里产出；信号属于主线程，所有事件都通过 c.Post 送回去。
func (m *Model) realAnswer(c *ui.Context, msg Message, query string, feed *chatFeed, threadID string) {
	if m.searchCancel != nil {
		// 应用一次只处理一条消息：上一条若还在生成，先取消它。
		m.searchCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.searchCancel = cancel
	go func() {
		defer cancel()
		if m.runner == nil {
			m.localSearch(c, msg, query, feed)
			return
		}
		// 事件在 agent 迭代器里产出；攒批送回主线程，避免每个事件一次 Post。
		// 开流前的失败（会话不存在、模型或 agent 构建失败）由 Run 以 error 产出；
		// 开始后的失败一律在事件流里表达（RUN_ERROR，§5.7）。
		stream := make(chan events.Event, 16)
		runErr := make(chan error, 1)
		go func() {
			defer close(stream)
			for ev, err := range m.runner.Run(ctx, agent.RunInput{SessionID: threadID, Prompt: query}) {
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
				select {
				case stream <- ev:
				case <-ctx.Done():
					return
				}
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
			c.Post(func() { m.applyGUIEvents(msg, pending) })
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
					c.Post(func() { m.finishStreamReply(msg, feed, err) })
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
//
// 消息头由它直接写信号：RUN_STARTED 的 runId 进 RunID，终态的 usage 进 Usage。
// 其余交给归约层更新纯 Go 状态，再由投影层把变化写进对应段信号。
func (m *Model) applyGUIEvent(msg Message, ev events.Event) {
	if ce, ok := ev.(*events.CustomEvent); ok {
		if meta, ok := agent.SessionMetaFromEvent(ce); ok {
			// 首轮由 agent 自描述地创建会话：收到元数据后把草稿会话切换成真实会话。
			// 这一步不受 Done 影响：即使用户刚停止，也不能丢掉已经建好的会话身份。
			if meta.ThreadID != "" {
				m.adoptThread(meta.ThreadID, meta.Title)
			}
		}
	}
	if msg.Done != nil && msg.Done.Peek() {
		// 已收口（完成、出错或被停止）的消息不再接受迟到事件：
		// 停止后到达的正文与终态都不能改内容或把消息标成已完成（§7.6）。
		return
	}
	switch e := ev.(type) {
	case *events.RunStartedEvent:
		if msg.RunID != nil {
			msg.RunID.Set(e.RunID())
		}
	case *events.RunFinishedEvent:
		if msg.Usage != nil {
			msg.Usage.Set(e.Usage)
		}
		msg.Done.Set(true)
		if e.Outcome == nil || e.Outcome.Type != events.RunFinishedOutcomeTypeInterrupt {
			msg.Complete.Set(true)
		}
	case *events.RunErrorEvent:
		if msg.Usage != nil {
			msg.Usage.Set(e.Usage)
		}
		msg.Done.Set(true)
		msg.Complete.Set(true)
	case *events.TextMessageContentEvent:
		if msg.Found != nil {
			msg.Found.Set(true)
		}
	}
	applyTurnEvent(msg.turn, msg.Parts, ev)
}

// applyGUIEvents 在主线程按序折叠一批官方 AG-UI 事件。
//
// 一次 c.Post 内的写入由 MyGo 的 handler 统一批处理，只唤醒一次，
// 高频文本增量不会每个事件都触发一轮绑定重算。
func (m *Model) applyGUIEvents(msg Message, evs []events.Event) {
	for _, ev := range evs {
		m.applyGUIEvent(msg, ev)
	}
}

// localSearch 是没有接入 Runner 时的降级路径：直接检索照片库并摆好 part。
//
// 工具卡用 NewToolCard 建，标题与图标与真实路径同口径（§7.5.2）。
func (m *Model) localSearch(c *ui.Context, msg Message, query string, feed *chatFeed) {
	items, err := m.svc.Search(context.Background(), query, searchLimit)
	c.Post(func() {
		if msg.Done.Peek() {
			return
		}
		msg.Found.Set(true)
		appendPartText(msg, formatSearchAnswer(items, err))
		hits := agent.PhotoHits(items)
		card := NewToolCard("local-search", agent.ToolSearchPhotos)
		card.FillArgsMap(map[string]any{"query": query})
		if err != nil {
			card.Status = "error"
			card.ResultText = "检索失败"
			card.refreshLine()
		} else {
			card.FillResultMap(map[string]any{"result": hits})
			card.Status = "ok"
		}
		appendPart(msg.Parts, newToolsPart([]ToolCard{*card}))
		for _, hit := range hits {
			m.thumbs.Load(hit.OriginPath)
		}
		msg.Done.Set(true)
		msg.Complete.Set(true)
		if msg.FinishedAt != nil {
			msg.FinishedAt.Set(time.Now())
		}
		finishAnswer(msg)
		m.Streaming.Set(false)
		scrollFeed(feed)
	})
}

// failReply 报一个开始前就失败的问题：还没有事件流，界面直接给一行提示。
func (m *Model) failReply(msg Message, feed *chatFeed, err error) {
	if msg.Done.Peek() {
		return
	}
	msg.Found.Set(true)
	appendPart(msg.Parts, newErrMsgPart("errmsg-failed-"+msg.ID, "", "对话失败："+streamErrorText(err)))
	msg.Done.Set(true)
	msg.Complete.Set(true)
	if msg.FinishedAt != nil {
		msg.FinishedAt.Set(time.Now())
	}
	finishAnswer(msg)
	m.Streaming.Set(false)
	scrollFeed(feed)
}

// finishStreamReply 收口一轮真实回复；停止后的迟到事件不能再改正文或显示已完成。
//
// 终态事件（RUN_FINISHED / RUN_ERROR）已在 applyGUIEvent 里写下 Done/Complete，
// 这里仍需完成展示收尾（时间、用时、Streaming、滚动）；被停止或中断的消息
// Complete 仍为 false，直接返回，不再补完成态。
func (m *Model) finishStreamReply(msg Message, feed *chatFeed, err error) {
	if msg.Done.Peek() {
		if !msg.Complete.Peek() {
			return
		}
	} else if err != nil {
		m.failReply(msg, feed, err)
		return
	} else {
		msg.Done.Set(true)
		msg.Complete.Set(true)
	}
	if msg.Usage != nil && usageModel(msg.Usage.Peek()) == "" {
		msg.Usage.Set(nil)
	}
	if msg.FinishedAt != nil && msg.FinishedAt.Peek().IsZero() {
		msg.FinishedAt.Set(time.Now())
	}
	finishAnswer(msg)
	m.Streaming.Set(false)
	scrollFeed(feed)
}

func streamErrorText(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(err.Error(), "ark: ", ""))
}

func scrollFeed(feed *chatFeed) {
	feed.scrollToEnd()
}

// formatSearchAnswer 把检索结果写成可以直接显示的文本。
// 这一步只展示照片库里的原始记录：云端对话模型还没有接入，不会生成新的回答。
func formatSearchAnswer(items []store.Photo, err error) string {
	if err != nil {
		if errors.Is(err, app.ErrSidecarUnavailable) {
			return "本地模型服务没有运行，暂时不能检索照片。请先在终端启动它。"
		}
		return "检索失败：" + strings.TrimSpace(strings.ReplaceAll(err.Error(), "ark: ", ""))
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
