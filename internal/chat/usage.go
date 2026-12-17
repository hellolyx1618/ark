package chat

import (
	"strconv"
	"strings"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"
)

// usageTotal 汇总一轮的 token 用量。
func usageTotal(usage []events.TokenUsage) int64 {
	var total int64
	for _, u := range usage {
		if u.TotalTokens != nil {
			total += *u.TotalTokens
			continue
		}
		if u.InputTokens != nil {
			total += *u.InputTokens
		}
		if u.OutputTokens != nil {
			total += *u.OutputTokens
		}
	}
	return total
}

// usageModel 取这一轮用的模型标签；多模型时取第一个非空的。
func usageModel(usage []events.TokenUsage) string {
	for _, u := range usage {
		if u.Model != "" {
			return u.Model
		}
	}
	return ""
}

// formatTokenCount 把 token 数写成带千分位的短文本。
func formatTokenCount(n int64) string {
	if n <= 0 {
		return "—"
	}
	digits := strconv.FormatInt(n, 10)
	if len(digits) <= 3 {
		return digits
	}
	var out strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(c)
	}
	return out.String()
}
