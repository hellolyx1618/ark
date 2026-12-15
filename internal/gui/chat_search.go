package gui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/store"
)

// searchLimit 是一次问句检索最多返回的照片数，与 agent 的 search_photos 工具一致。
const searchLimit = 10

// realAnswer 用 Agent Runner.Stream 生成回复；没有注入 Runner 时退回原始的语义检索展示。
// 载荷在协程里读取；信号属于主线程，所有增量都通过 c.Post 送回去。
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
				if m.Done.Peek() {
					return
				}
				m.Found.Set(true)
				m.Text.Set(formatSearchAnswer(items, err))
				var evidence app.EvidenceSet
				found := evidence.Append(evidenceFromItems(items))
				step := app.AgentStep{
					ID: "local-search", Name: "search_photos", Title: "照片检索",
					ArgsText: "“" + query + "”", Status: "ok",
					ResultText: "返回 " + itoa(len(found)) + " 张照片",
				}
				if err != nil {
					step.Status = "error"
					step.ResultText = "检索失败"
				}
				m.Steps.Set([]app.AgentStep{step})
				m.EvidenceItems.Set(found)
				m.EvidenceSig.Set(len(found))
				setStepEvidence(m, step.ID, found)
				for _, hit := range found {
					sh.loadThumb(hit.Path)
				}
				m.Done.Set(true)
				m.Complete.Set(true)
				if m.FinishedAt != nil {
					m.FinishedAt.Set(time.Now())
				}
				finishAnswer(m)
				sh.searchCancel = nil
				sh.Streaming.Set(false)
				scrollFeed(feed)
			})
			return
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
					m.Text.Set("创建会话失败：" + streamErrorText(err))
					sh.finishStreamReply(m, feed, nil)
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

		var evidenceSet app.EvidenceSet
		var artifactSet app.ArtifactSet
		var streamErr error
		for payload, err := range sh.Runner.Stream(ctx, sessionID, query) {
			if err != nil && streamErr == nil {
				streamErr = err
			}
			p := payload
			c.Post(func() {
				sh.applyStreamPayload(m, p, feed, &evidenceSet, &artifactSet)
			})
		}
		finalErr := streamErr
		c.Post(func() { sh.finishStreamReply(m, feed, finalErr) })
	}()
}

// applyStreamPayload 在主线程分发一条 Stream 载荷。
func (sh *Shell) applyStreamPayload(m Msg, p app.AgentTokenPayload, feed *ui.Element, evidence *app.EvidenceSet, artifacts *app.ArtifactSet) {
	switch p.Kind {
	case app.PayloadKindStep:
		if p.Step != nil {
			sh.applyStep(m, *p.Step, evidence, artifacts, p.ConvID)
		}
	case app.PayloadKindEvidence:
		sh.setEvidence(m, evidence.Append(p.Evidence), feed)
	case app.PayloadKindDelta:
		if m.Done.Peek() || p.Delta == "" {
			break
		}
		m.Found.Set(true)
		m.Text.Update(func(s string) string { return s + p.Delta })
		sh.appendSegmentText(m, p.Delta)
	case app.PayloadKindError:
		if text := streamErrorText(errors.New(p.Error)); p.Error != "" && text != "" && !strings.Contains(m.Text.Peek(), "对话失败：") {
			m.Text.Set("对话失败：" + text)
		}
		m.Found.Set(true)
		sh.applyPayloadUsage(m, p.Usage)
		sh.finishStreamReply(m, feed, nil)
		return
	case app.PayloadKindDone:
		replaceMessage(sh, p.ConvID, m.ID, p.MsgID)
		m.Found.Set(true)
		sh.applyPayloadUsage(m, p.Usage)
		sh.finishStreamReply(m, feed, nil)
		return
	}
	scrollFeed(feed)
}

// applyPayloadUsage 把 Done / Error 载荷里的模型用量写入消息；模型为空时用当前设置兜底。
func (sh *Shell) applyPayloadUsage(m Msg, usage *app.TokenUsage) {
	if usage == nil || m.Usage == nil {
		return
	}
	u := *usage
	if u.Model == "" {
		u.Model = sh.LLMModel.Peek()
	}
	m.Usage.Set(u)
}

// applyStep 调用 app.Apply，并把三路输出分别写入消息信号。
func (sh *Shell) applyStep(m Msg, se app.StepEvent, evidence *app.EvidenceSet, artifacts *app.ArtifactSet, convID string) {
	result := app.Apply(m.Steps.Peek(), se)
	if se.Kind == app.StepCall {
		// 工具卡片出现在正文之后：新调用开一段工具卡片，同一段里的后续调用挂上去。
		sh.appendSegmentStep(m, se.Key())
	}
	m.Steps.Set(result.Steps)
	if len(result.Evidence) > 0 {
		items := evidence.Append(result.Evidence)
		m.EvidenceItems.Set(items)
		m.EvidenceSig.Set(len(items))
		setStepEvidence(m, se.Key(), result.Evidence)
		for _, hit := range result.Evidence {
			sh.loadThumb(hit.Path)
		}
	}
	if len(result.Artifacts) > 0 {
		m.Artifacts.Set(artifacts.Append(result.Artifacts))
		for _, item := range result.Artifacts {
			if !item.Missing && strings.HasPrefix(item.MimeType, "image/") {
				sh.loadArtifact(convID, item.FileName, item.Version)
			}
		}
	}
}

// appendSegmentText 把流式正文追加到当前正文段；当前段不是正文段就新开一段。
// 工具卡片到达时正文段自然封段，下一段正文会落在卡片之后。
func (sh *Shell) appendSegmentText(m Msg, text string) {
	if text == "" || m.Segments == nil || m.Body == nil {
		return
	}
	segs := m.Segments.Peek()
	if n := len(segs); n > 0 && segs[n-1].Kind == SegmentText {
		m.Body.appendText(segs[n-1].Index, text)
		return
	}
	index := m.Body.addText(text)
	m.Segments.Set(append(slices.Clone(segs), MsgSegment{Index: index, Kind: SegmentText}))
}

// appendSegmentStep 把工具调用挂到当前工具片段；当前段不是工具段就新开一段。
func (sh *Shell) appendSegmentStep(m Msg, stepID string) {
	if stepID == "" || m.Segments == nil || m.Body == nil {
		return
	}
	segs := m.Segments.Peek()
	if n := len(segs); n > 0 && segs[n-1].Kind == SegmentSteps {
		m.Body.addStepID(segs[n-1].Index, stepID)
		return
	}
	index := m.Body.addSteps(stepID)
	m.Segments.Set(append(slices.Clone(segs), MsgSegment{Index: index, Kind: SegmentSteps}))
}

func (sh *Shell) setEvidence(m Msg, items []app.AgentEvidence, feed *ui.Element) {
	m.EvidenceItems.Set(items)
	m.EvidenceSig.Set(len(items))
	setStepEvidence(m, lastStepID(m), items)
	for _, hit := range items {
		sh.loadThumb(hit.Path)
	}
	scrollFeed(feed)
}

// finishStreamReply 收口一轮真实回复；停止后的迟到载荷不能再改正文或显示已完成。
func (sh *Shell) finishStreamReply(m Msg, feed *ui.Element, err error) {
	sh.searchCancel = nil
	if m.Done.Peek() {
		return
	}
	if err != nil && !strings.Contains(m.Text.Peek(), "对话失败：") {
		m.Text.Set("对话失败：" + streamErrorText(err))
	}
	m.Done.Set(true)
	m.Complete.Set(true)
	if m.Usage != nil && m.Usage.Peek().Model == "" {
		u := m.Usage.Peek()
		u.Model = sh.LLMModel.Peek()
		m.Usage.Set(u)
	}
	if m.FinishedAt != nil && m.FinishedAt.Peek().IsZero() {
		m.FinishedAt.Set(time.Now())
	}
	finishAnswer(m)
	sh.Streaming.Set(false)
	scrollFeed(feed)
}

// replaceMessage 把临时界面 ID 换成落库后的事件 ID，让历史恢复能按 Msg.ID 绑定步骤。
func replaceMessage(sh *Shell, convID, oldID, newID string) {
	if convID == "" || newID == "" || newID == oldID {
		return
	}
	convs := sh.Convs.Peek()
	for i := range convs {
		if convs[i].ID != convID {
			continue
		}
		msgs := slices.Clone(convs[i].Msgs.Peek())
		for j := range msgs {
			if msgs[j].ID != oldID {
				continue
			}
			msgs[j].ID = newID
			msgs[j].ConvID = convID
			convs[i].Msgs.Set(msgs)
			return
		}
	}
}

func streamErrorText(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(err.Error(), "ark: ", ""))
}

func scrollFeed(feed *ui.Element) {
	if feed != nil {
		feed.ScrollTo(0, 1e6)
	}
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

func evidenceFromItems(items []store.Photo) []app.AgentEvidence {
	out := make([]app.AgentEvidence, 0, len(items))
	for _, item := range items {
		out = append(out, app.AgentEvidence{ID: item.ID, Caption: item.Caption, Path: item.OriginPath})
	}
	return out
}
