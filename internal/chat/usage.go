package chat

import (
	"math"
	"strconv"
	"strings"

	"github.com/ag-ui-protocol/ag-ui/sdks/community/go/pkg/core/events"

	agentagui "github.com/hellolyx1618/ark/internal/agent/agui"
)

// contextUsageMetrics 是输入框右下角上下文提示的展示口径。
// Used 取最近一次模型请求上报的 PromptTokenCount，对应当前上下文窗口占用；
// Window 是当前生效连接的上下文窗口；SessionInput 是当前会话所有轮次累计
// 输入 token，只作展示，不参与窗口占比，也不代表单次请求的上下文大小。
type contextUsageMetrics struct {
	Used         int64
	Window       int64
	Ratio        float64
	HasRatio     bool
	SessionInput int64
	Breakdown    *agentagui.ContextUsageBreakdown
}

func contextUsageMetricsOf(used, window, sessionInput int64, bd *agentagui.ContextUsageBreakdown) contextUsageMetrics {
	m := contextUsageMetrics{Used: used, Window: window, SessionInput: sessionInput, Breakdown: bd}
	if used > 0 && window > 0 {
		m.Ratio = float64(used) / float64(window)
		m.HasRatio = true
	}
	return m
}

// contextUsagePercent 返回徽标显示的百分比文本；没有窗口或没有请求用量时为空。
func contextUsagePercent(m contextUsageMetrics) string {
	if !m.HasRatio {
		return ""
	}
	return strconv.Itoa(int(math.Round(m.Ratio*100))) + "%"
}

// contextUsageApproxText 把估算值写成 ~12.3K 这种紧凑形式；没有数据时显示 —。
func contextUsageApproxText(n int64, present bool) string {
	if !present {
		return "—"
	}
	return "~" + formatTokenCount(n)
}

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

// usageBreakdown 是一轮累计后的用量明细。Has* 用来区分「服务商没有上报」
// （nil）和真实上报的 0：前者显示 —，后者显示 0 tok。
type usageBreakdown struct {
	Total           int64
	Input           int64
	CachedInput     int64
	CacheWriteInput int64
	Output          int64
	Reasoning       int64

	HasInput           bool
	HasCachedInput     bool
	HasCacheWriteInput bool
	HasOutput          bool
	HasReasoning       bool
}

// usageBreakdownOf 把同一轮多次模型调用的用量字段逐项相加。
func usageBreakdownOf(usage []events.TokenUsage) usageBreakdown {
	b := usageBreakdown{Total: usageTotal(usage)}
	for _, u := range usage {
		if u.InputTokens != nil {
			b.Input += *u.InputTokens
			b.HasInput = true
		}
		if u.CachedInputTokens != nil {
			b.CachedInput += *u.CachedInputTokens
			b.HasCachedInput = true
		}
		if u.CacheWriteInputTokens != nil {
			b.CacheWriteInput += *u.CacheWriteInputTokens
			b.HasCacheWriteInput = true
		}
		if u.OutputTokens != nil {
			b.Output += *u.OutputTokens
			b.HasOutput = true
		}
		if u.ReasoningTokens != nil {
			b.Reasoning += *u.ReasoningTokens
			b.HasReasoning = true
		}
	}
	return b
}

// uncachedInput 是输入里既没有命中缓存、也不是新写入缓存的部分。
func (b usageBreakdown) uncachedInput() int64 {
	n := b.Input - b.CachedInput - b.CacheWriteInput
	if n < 0 {
		return 0
	}
	return n
}

// cacheHitRate 返回缓存命中百分比；没有输入或没有缓存字段时为 false。
func (b usageBreakdown) cacheHitRate() (float64, bool) {
	if !b.HasInput || !b.HasCachedInput || b.Input <= 0 {
		return 0, false
	}
	return float64(b.CachedInput) / float64(b.Input) * 100, true
}

// formatTokenCountExact 把 token 数按千分位写全，例如 2,328,310。
func formatTokenCountExact(n int64) string {
	if n < 0 {
		return "—"
	}
	digits := strconv.FormatInt(n, 10)
	if len(digits) <= 3 {
		return digits
	}
	var b strings.Builder
	lead := len(digits) % 3
	if lead > 0 {
		b.WriteString(digits[:lead])
		b.WriteByte(',')
	}
	for i := lead; i < len(digits); i += 3 {
		if i > lead {
			b.WriteByte(',')
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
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
