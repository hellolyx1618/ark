package chat

import "strings"

// sampleAnswerFor 是没有接入服务时的示例回答。
func sampleAnswerFor(query string) string {
	switch {
	case strings.Contains(query, "妈妈"):
		return "你和妈妈的合照共有 347 张。最近的一组是 2023 年 7 月 14 日在青岛栈桥拍的，一共 24 张。"
	case strings.Contains(query, "吃了什么"):
		return "那天你们在栈桥附近的一家小馆吃了海鲜饺子和辣炒蛤蜊，日记里写着这是这次旅行最好吃的一顿。"
	case strings.Contains(query, "去过"):
		return "你一共去过 8 个城市。最难忘的应该是 **2023 年 7 月的青岛**，你和妈妈在海边看了日落，第二天还一起去了栈桥。"
	}
	return "我在你的记忆里找到了一些相关的内容，整理在下方。"
}
