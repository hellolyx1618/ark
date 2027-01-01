package usage

import (
	"encoding/json"
	"math"
	"unicode"

	"google.golang.org/genai"
)

// BytesPerTokenEstimate 是未测尾部内容按字节估算 token 的保守比例。
// 常规英文约 4 字节/token，但上下文里暴涨的通常是 JSON、日志与工具输出，
// 标点、缩进与长标识符都会让 tokenizer 分得更碎；取 3 宁可高估一点，让
// 上下文占比偏保守，也不让一次大工具输出把窗口悄悄顶爆。
const BytesPerTokenEstimate = 3

// EstimateTokensFromBytes 把字节数换算成保守的 token 估算值。
func EstimateTokensFromBytes(n int64) int64 {
	if n <= 0 {
		return 0
	}
	return n / BytesPerTokenEstimate
}

// EstimateTextTokens 用 CJK 与 ASCII 的混合规则估算文本 token 数：中日韩字符
// 约 1 token/字，其余约 4 字符/token。用于相对比例与内容尾部估算。
func EstimateTextTokens(s string) float64 {
	var n float64
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			n++
		} else {
			n += 0.25
		}
	}
	return n
}

// EstimateImageTokens 按图片数据的字节大小给一个固定档位的 token 近似，
// 避免把 base64 字符数当作 token 数（会被夸大成几万 token）。
func EstimateImageTokens(sizeBytes int64) float64 {
	switch {
	case sizeBytes <= 256<<10:
		return 1000
	case sizeBytes <= 1<<20:
		return 1200
	default:
		return 1500
	}
}

// EstimateContentTokens 估算一段对话内容追加进上下文后新增的 token 数。
// 纯文本按 UTF-8 字节数除以 BytesPerTokenEstimate（CJK 约 3 字节/字，
// 恰好接近 1 token/字）；结构化部件（工具调用与工具结果）序列化后按同样
// 比例；图片按尺寸档位给固定近似。
func EstimateContentTokens(content *genai.Content) int64 {
	if content == nil {
		return 0
	}
	var tokens float64
	for _, part := range content.Parts {
		if part == nil {
			continue
		}
		if part.Text != "" && part.FunctionCall == nil && part.FunctionResponse == nil && part.InlineData == nil {
			tokens += float64(len(part.Text)) / BytesPerTokenEstimate
			continue
		}
		if part.InlineData != nil {
			tokens += EstimateImageTokens(int64(len(part.InlineData.Data)))
			continue
		}
		raw, err := json.Marshal(part)
		if err != nil {
			continue
		}
		tokens += float64(len(raw)) / BytesPerTokenEstimate
	}
	if tokens <= 0 {
		return 0
	}
	return int64(math.Ceil(tokens))
}
