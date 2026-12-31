package utils

import "strings"

// ConversationTitleFromQuery 生成不超过 20 字的兜底会话标题：超过 20 字取前 17 字加省略号。
func ConversationTitleFromQuery(query string) string {
	text := strings.TrimSpace(query)
	runes := []rune(text)
	if len(runes) <= 20 {
		return text
	}
	return string(runes[:17]) + "..."
}
