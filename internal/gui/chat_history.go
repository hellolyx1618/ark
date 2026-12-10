package gui

import (
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/store"
)

// draftConvID 是尚未落库的新对话占位 ID；严格对齐 adk-web：点击“新对话”只重置 UI，
// 首问发送时才创建 ADK session 并换成真实 UUID。
const draftConvID = ""

// conversationState 是 Shell 创建时需要的会话初值。
// 这些值用于创建信号，不在视图构建过程中写信号。
type conversationState struct {
	convs  []Conv
	active string
	nextID int
}

// loadConversationState 从本机数据库恢复会话列表与消息；没有历史时建一个空会话。
func loadConversationState(svc *app.Service) conversationState {
	ctx := context.Background()
	stored, err := svc.ListConversations(ctx)
	if err != nil || len(stored) == 0 {
		blank := newLocalConversation(draftConvID, "新对话")
		return conversationState{convs: []Conv{blank}, active: blank.ID, nextID: 1}
	}

	convs := make([]Conv, 0, len(stored))
	maxMsg := 0
	for _, c := range stored {
		msgs, err := svc.RecentMessages(ctx, c.ID, 200)
		if err != nil {
			continue
		}
		convs = append(convs, Conv{
			ID:    c.ID,
			Title: c.Title,
			Group: "最近",
			Msgs:  ui.NewSignalFunc(messagesFromStore(msgs), nil),
		})
		for _, m := range msgs {
			if int(m.ID) > maxMsg {
				maxMsg = int(m.ID)
			}
		}
	}
	if len(convs) == 0 {
		blank := newLocalConversation(draftConvID, "新对话")
		return conversationState{convs: []Conv{blank}, active: blank.ID, nextID: 1}
	}
	return conversationState{
		convs:  convs,
		active: convs[0].ID,
		nextID: max(1, maxMsg+1),
	}
}

func newLocalConversation(id, title string) Conv {
	return Conv{ID: id, Title: title, Group: "最近", Msgs: ui.NewSignalFunc([]Msg{}, nil)}
}

// newLocalConv 创建一个还没落库的空会话；首问发出时才创建 ADK session。
func (sh *Shell) newLocalConv(title string) Conv {
	return newLocalConversation(draftConvID, title)
}

// displayNameFromQuery 生成不超过 20 字的兜底标题：超过 20 字取前 17 字加省略号。
// 首问超过 20 字时先让 LLM 总结；总结失败才用这个兜底值创建 session。
func displayNameFromQuery(query string) string {
	text := strings.TrimSpace(query)
	runes := []rune(text)
	if len(runes) <= 20 {
		return text
	}
	return string(runes[:17]) + "..."
}

// startNewChat 对齐 adk-web 的 onNewSessionClick：只重置 UI，不创建服务端 session。
func (sh *Shell) startNewChat() {
	convs := slices.Clone(sh.Convs.Peek())
	for i := range convs {
		if convs[i].ID == draftConvID {
			convs[i] = sh.newLocalConv("新对话")
			sh.Convs.Set(convs)
			sh.Conv.Set(draftConvID)
			return
		}
	}
	blank := sh.newLocalConv("新对话")
	sh.Convs.Set(append([]Conv{blank}, convs...))
	sh.Conv.Set(blank.ID)
}

// adoptConversation 把占位会话替换成显式创建的会话 ID，并保留已经显示的消息。
// 只能在主线程调用（通过 c.Post）。
func (sh *Shell) adoptConversation(id, title string) {
	convs := slices.Clone(sh.Convs.Peek())
	for i := range convs {
		if convs[i].ID != draftConvID {
			continue
		}
		convs[i].ID = id
		if title != "" {
			convs[i].Title = title
		}
		sh.Convs.Set(convs)
		if sh.Conv.Peek() == draftConvID {
			sh.Conv.Set(id)
		}
		return
	}
	for i := range convs {
		if convs[i].ID == id {
			if title != "" {
				convs[i].Title = title
			}
			sh.Convs.Set(convs)
			return
		}
	}
}

func (sh *Shell) renameConversation(id, title string) {
	convs := slices.Clone(sh.Convs.Peek())
	for i := range convs {
		if convs[i].ID == id {
			convs[i].Title = title
			sh.Convs.Set(convs)
			return
		}
	}
}

func messagesFromStore(msgs []store.Message) []Msg {
	out := make([]Msg, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "user" {
			out = append(out, Msg{ID: int(m.ID), User: true, Text: ui.NewSignal(m.Content)})
			continue
		}
		tools := []string{"对话"}
		if m.ToolCalls != "" {
			tools = []string{"语义检索"}
		}
		out = append(out, Msg{
			ID:          int(m.ID),
			Text:        ui.NewSignal(m.Content),
			Found:       ui.NewSignal(true),
			Done:        ui.NewSignal(true),
			Complete:    ui.NewSignal(true),
			Open:        ui.NewSignal(false),
			Tools:       tools,
			EvidenceSig: ui.NewSignal(0),
			Real:        true,
		})
	}
	return out
}
