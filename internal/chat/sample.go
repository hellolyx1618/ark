package chat

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"ark/internal/agent"
)

// ---------- 示例数据 ----------
// 没有接入服务时界面仍然能走通一遍：会话、提问与回答都是示例，工具卡与真实路径同口径。

// sampleThreadState 是没有接入服务时的会话初值。
func sampleThreadState() threadState {
	threads := sampleThreads()
	return threadState{threads: threads, active: threads[0].ID}
}

func sampleThreads() []Thread {
	thread := func(id, title, group string, questions []string) Thread {
		var msgs []Message
		for i, q := range questions {
			a := answerFor(q)
			ask := newUserMessage(id, q)
			ask.ID = id + "-user-" + strconv.Itoa(i)
			ask.CreatedAt = time.Unix(1_700_000_000+int64(i)*60, 0)
			msgs = append(msgs, ask)

			reply := newAssistantMessage(id, false)
			reply.ID = id + "-assistant-" + strconv.Itoa(i)
			reply.Parts.Set(sampleParts(a))
			reply.Found.Set(true)
			reply.Done.Set(true)
			reply.Complete.Set(true)
			reply.Elapsed.Set(time.Duration(0))
			reply.FinishedAt.Set(time.Time{})
			msgs = append(msgs, reply)
		}
		return Thread{ID: id, Title: title, Group: group, Msgs: ui.NewSignalFunc(msgs, nil)}
	}
	return []Thread{
		thread("demo-1", "青岛之行", "最近", []string{"我都去过哪些地方？", "那当时吃了什么？"}),
		thread("demo-2", "妈妈的合照", "最近", []string{"找找和妈妈的合照"}),
		thread("demo-3", "今年的计划", "最近", []string{"今年的计划完成得怎么样？"}),
		thread("demo-4", "五一去哪儿", "旧一些", []string{"五一去哪儿玩了？"}),
		thread("demo-5", "旧电脑里的照片", "旧一些", []string{"旧电脑里的照片是什么时候的？"}),
	}
}

// answer 是示例回答：正文 + 若干工具卡。
//
// 工具卡只给工具名，标题、图标、摘要都由 ToolPresenter 查出来，
// 与真实路径同口径（§7.5.2）。
type answer struct {
	Text  string
	Tools []string
}

func sampleTools(names ...string) []string {
	return names
}

var answers = []struct {
	test string
	answer
}{
	{"去过", answer{"你一共去过 8 个城市。最难忘的应该是 **2023 年 7 月的青岛**，你和妈妈在海边看了日落，第二天还一起去了栈桥。", sampleTools(agent.ToolSearchPhotos, agent.ToolQueryPeople)}},
	{"妈妈", answer{"你和妈妈的合照共有 347 张。最近的一组是 2023 年 7 月 14 日在青岛栈桥拍的，一共 24 张。", sampleTools(agent.ToolSearchPhotos, agent.ToolQueryPeople)}},
	{"吃了什么", answer{"那天你们在栈桥附近的一家小馆吃了海鲜饺子和辣炒蛤蜊，日记里写着这是这次旅行最好吃的一顿。", sampleTools(agent.ToolSearchPhotos, agent.ToolQueryPeople)}},
}

var fallback = answer{"我在你的记忆里找到了一些相关的内容，整理在下方。点开任意一张缩略图可以查看这条记忆的详情。", sampleTools(agent.ToolSearchPhotos)}

func answerFor(q string) answer {
	for _, a := range answers {
		if strings.Contains(q, a.test) {
			return a.answer
		}
	}
	return fallback
}

// sampleParts 把示例回答变成 part 列表：正文段 + 工具段。
//
// 工具卡只给工具名，标题、图标、摘要都由 ToolPresenter 查出来，
// 与真实路径同口径（§7.5.2）。
func sampleParts(a answer) []Part {
	parts := NewParts()
	appendPart(parts, newTextPart("sample-text"))
	if len(a.Tools) > 0 {
		cards := make([]ToolCard, 0, len(a.Tools))
		for i, name := range a.Tools {
			card := NewToolCard("sample-"+strconv.Itoa(i), name)
			card.ArgsText = "“" + a.Text + "”"
			card.ResultText = "已找到相关记忆"
			card.Status = "ok"
			card.Duration = time.Duration(i+1) * time.Second
			card.refreshLine()
			cards = append(cards, *card)
		}
		appendPart(parts, newToolsPart(cards))
	}
	return parts.Peek()
}
