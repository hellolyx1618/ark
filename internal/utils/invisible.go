package utils

import (
	"strings"
	"unicode"
)

// CleanInvisibleText 清洗不可信文本里的不可见字符：零宽字符、bidi 方向控制符、
// Unicode 标签字符及其它格式控制字符。它只用于展示和注入前的归一化，不修改磁盘
// 上的原文。换行与制表符保留；CRLF、CR、U+2028、U+2029 统一成 \n。
func CleanInvisibleText(s string) string {
	if s == "" {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r == '\u2028' || r == '\u2029' {
			return '\n'
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || isInvisibleFiller(r) {
			return -1
		}
		return r
	}, s)
}

// isInvisibleFiller 是少数不在 Cf/Control 里、但常用于隐藏文本的空白填充字符。
func isInvisibleFiller(r rune) bool {
	switch r {
	case '\u115F', '\u1160', '\u17B4', '\u17B5', '\u3164', '\uFFA0':
		return true
	}
	return false
}
