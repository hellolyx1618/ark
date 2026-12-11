package gui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/store"
)

// searchLimit 是一次问句检索最多返回的记忆条数，与 agent 的 search_memory 工具一致。
const searchLimit = 10

// realAnswer 用 Agent Runner 生成回复；没有注入 Runner 时退回原始的语义检索展示。
// 模型调用在协程里进行；信号属于主线程，所有增量都通过 c.Post 送回去。
func (sh *Shell) realAnswer(c *ui.Context, m Msg, query string, feed *ui.Element, convID string) {
	if sh.searchCancel != nil {
		// 应用一次只处理一条消息：上一条若还在生成，先取消它。
		sh.searchCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	sh.searchCancel = cancel
	go func() {
		defer cancel()
		if sh.Runner == nil {
			items, err := sh.Svc.Search(ctx, query, searchLimit)
			c.Post(func() {
				sh.searchCancel = nil
				if m.Done.Peek() {
					return
				}
				m.Found.Set(true)
				m.Text.Set(formatSearchAnswer(items, err))
				evidence := evidenceFromItems(items)
				m.EvidenceItems.Set(evidence)
				m.EvidenceSig.Set(len(evidence))
				for _, hit := range evidence {
					sh.loadThumb(hit.Path)
				}
				m.Done.Set(true)
				m.Complete.Set(true)
				finishAnswer(m)
				sh.Streaming.Set(false)
				if feed != nil {
					feed.ScrollTo(0, 1e6)
				}
			})
			return
		}
		emit := func(p app.AgentTokenPayload) {
			c.Post(func() {
				if m.Done.Peek() && p.Delta != "" {
					// 用户点了停止，忽略迟到的增量。
					return
				}
				switch {
				case p.Error != "":
					m.Text.Set("对话失败：" + p.Error)
					m.Found.Set(true)
				case p.Done:
					m.Found.Set(true)
					m.Done.Set(true)
					m.Complete.Set(true)
					finishAnswer(m)
					sh.searchCancel = nil
					sh.Streaming.Set(false)
				case len(p.Evidence) > 0:
					if m.Done.Peek() {
						return
					}
					items := mergeEvidence(m.EvidenceItems.Peek(), p.Evidence)
					m.EvidenceItems.Set(items)
					m.EvidenceSig.Set(len(items))
					for _, hit := range p.Evidence {
						sh.loadThumb(hit.Path)
					}
				case p.Delta != "":
					m.Found.Set(true)
					m.Text.Update(func(s string) string { return s + p.Delta })
				}
				if feed != nil {
					feed.ScrollTo(0, 1e6)
				}
			})
		}
		sessionID := convID
		if sessionID == "" {
			// 严格按顺序：先定标题，再建 session，等侧栏刷新完成，最后发起对话。
			title := displayNameFromQuery(query)
			if len([]rune(strings.TrimSpace(query))) > 20 {
				titleCtx, cancelTitle := context.WithTimeout(ctx, 5*time.Second)
				if generated := sh.Runner.GenerateSessionTitle(titleCtx, query); generated != "" {
					title = generated
				}
				cancelTitle()
			}
			created, err := sh.Runner.CreateSession(ctx, title)
			if err != nil {
				c.Post(func() {
					m.Text.Set("创建会话失败：" + err.Error())
					m.Found.Set(true)
					m.Done.Set(true)
					m.Complete.Set(true)
					finishAnswer(m)
					sh.searchCancel = nil
					sh.Streaming.Set(false)
				})
				return
			}
			sessionID = created
			refreshed := make(chan struct{})
			c.Post(func() {
				sh.adoptConversation(sessionID, title)
				close(refreshed)
			})
			// c.Post 只是入队；等主线程真正执行完刷新，再同步调用 Agent。
			select {
			case <-refreshed:
			case <-ctx.Done():
				return
			}
		}

		_, err := sh.Runner.SendWithEmit(ctx, sessionID, query, emit)

		c.Post(func() {
			sh.searchCancel = nil
			if m.Done.Peek() {
				return
			}
			if err != nil && !strings.Contains(m.Text.Peek(), "对话失败：") {
				m.Text.Set("对话失败：" + strings.TrimSpace(strings.ReplaceAll(err.Error(), "ark: ", "")))
			}
			m.Found.Set(true)
			m.Done.Set(true)
			m.Complete.Set(true)
			finishAnswer(m)
			sh.Streaming.Set(false)
			if feed != nil {
				feed.ScrollTo(0, 1e6)
			}
		})
	}()
}

// formatSearchAnswer 把检索结果写成可以直接显示的文本。
// 这一步只展示原始记忆：云端对话模型还没有接入，不会生成新的回答。
func formatSearchAnswer(items []store.Item, err error) string {
	if err != nil {
		if errors.Is(err, app.ErrSidecarUnavailable) {
			return "本地模型服务没有运行，暂时不能检索记忆。请先在终端启动它。"
		}
		return "检索失败：" + strings.TrimSpace(strings.ReplaceAll(err.Error(), "ark: ", ""))
	}
	if len(items) == 0 {
		return "没有找到足够相关的记忆。可以换一种更具体的说法，或先在“导入”页添加照片。"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "我在记忆里找到 %s 条相关记录：\n\n", strconv.Itoa(len(items)))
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
	b.WriteString("\n对话模型还没有接入，以上是按语义检索到的原始记忆。")
	return b.String()
}

type guiEvidenceKey struct {
	id   int64
	path string
}

func evidenceFromItems(items []store.Item) []app.AgentEvidence {
	out := make([]app.AgentEvidence, 0, len(items))
	for _, item := range items {
		out = append(out, app.AgentEvidence{ID: item.ID, Caption: item.Caption, Path: item.OriginPath})
	}
	return out
}

func mergeEvidence(current, incoming []app.AgentEvidence) []app.AgentEvidence {
	out := append([]app.AgentEvidence(nil), current...)
	seen := make(map[guiEvidenceKey]bool, len(out)+len(incoming))
	for _, hit := range out {
		seen[guiEvidenceKey{id: hit.ID, path: hit.Path}] = true
	}
	for _, hit := range incoming {
		key := guiEvidenceKey{id: hit.ID, path: hit.Path}
		if seen[key] || (hit.ID == 0 && hit.Path == "" && hit.Caption == "") {
			continue
		}
		seen[key] = true
		out = append(out, hit)
	}
	return out
}
