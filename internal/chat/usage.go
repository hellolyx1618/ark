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

// formatTokenCount 把 token 数写成紧凑的短文本，例如 28.6K。
func formatTokenCount(n int64) string {
	if n <= 0 {
		return "—"
	}
	if n < 1000 {
		return strconv.FormatInt(n, 10)
	}
	units := []struct {
		value  float64
		suffix string
	}{
		{1_000_000_000, "B"},
		{1_000_000, "M"},
		{1_000, "K"},
	}
	for i, unit := range units {
		if float64(n) < unit.value {
			continue
		}
		text := strconv.FormatFloat(float64(n)/unit.value, 'f', 1, 64)
		// 999,999 四舍五入后会写成 1000.0K，这里进位到 1M。
		if text == "1000.0" && i > 0 {
			prev := units[i-1]
			text = strings.TrimSuffix(strconv.FormatFloat(float64(n)/prev.value, 'f', 1, 64), ".0") + prev.suffix
			return text
		}
		text = strings.TrimSuffix(text, ".0")
		return text + unit.suffix
	}
	return strconv.FormatInt(n, 10)
}
