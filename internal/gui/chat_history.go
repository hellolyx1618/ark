package gui

import (
	"context"
	"slices"

	"github.com/egoist/mygo/ui"

	"ark/internal/app"
	"ark/internal/store"
)

// conversationState 是 Shell 创建时需要的会话初值。
// 这些值用于创建信号，不在视图构建过程中写信号。
type conversationState struct {
	convs    []Conv
	active   int
	nextConv int
	nextID   int
}

// loadConversationState 从本机数据库恢复会话列表与消息；没有历史时建一个空会话。
func loadConversationState(svc *app.Service) conversationState {
	ctx := context.Background()
	stored, err := svc.ListConversations(ctx)
	if err != nil || len(stored) == 0 {
		blank := newLocalConversation(100, "新对话")
		return conversationState{convs: []Conv{blank}, active: blank.ID, nextConv: 101, nextID: 1}
	}

	convs := make([]Conv, 0, len(stored))
	maxConv, maxMsg := 0, 0
	for _, c := range stored {
		msgs, err := svc.RecentMessages(ctx, int64(c.ID), 200)
		if err != nil {
			continue
		}
		convs = append(convs, Conv{
			ID:    int(c.ID),
			Title: c.Title,
			Group: "最近",
			Msgs:  ui.NewSignalFunc(messagesFromStore(msgs), nil),
		})
		if int(c.ID) > maxConv {
			maxConv = int(c.ID)
		}
		for _, m := range msgs {
			if int(m.ID) > maxMsg {
				maxMsg = int(m.ID)
			}
		}
	}
	if len(convs) == 0 {
		blank := newLocalConversation(100, "新对话")
		return conversationState{convs: []Conv{blank}, active: blank.ID, nextConv: 101, nextID: 1}
	}
	return conversationState{
		convs:    convs,
		active:   convs[0].ID,
		nextConv: max(100, maxConv+1),
		nextID:   max(1, maxMsg+1),
	}
}

func newLocalConversation(id int, title string) Conv {
	return Conv{ID: id, Title: title, Group: "最近", Msgs: ui.NewSignalFunc([]Msg{}, nil)}
}

// newLocalConv 创建一个还没落库的空会话；第一条消息发出后由 Runner 写入数据库。
func (sh *Shell) newLocalConv(title string) Conv {
	id := sh.nextConv
	sh.nextConv++
	return newLocalConversation(id, title)
}

func (sh *Shell) renameConversation(id int, title string) {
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
