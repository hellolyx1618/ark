// Package uikit 放各模块共用的界面底座：主题、随明暗变化的颜色、跨模块复用的样式与纯文本小工具。
//
// 模块之间不互相引用；需要共用外观时从这里取，避免各自复制一份导致漂移。
package uikit

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ---------- 主题 ----------
// 颜色取自 docs/ui-design.md §5.2。

// Theme 返回 Ark 的主题；dark 为 true 时是深色外观。
func Theme(dark bool) *ui.Theme {
	t := ui.LightTheme()
	if dark {
		t = ui.DarkTheme()
	}
	set := func(dst *s.Color, hex string) { *dst = s.Hex(hex) }
	if dark {
		set(&t.Background, "#0f1115")
		set(&t.Surface, "#1a1d23")
		set(&t.SurfaceHover, "#22262e")
		set(&t.SurfacePressed, "#2b3038")
		set(&t.Border, "#2b3038")
		set(&t.Text, "#e8eaed")
		set(&t.TextMuted, "#9aa0a6")
		set(&t.Accent, "#f59e0b")
		set(&t.AccentHover, "#fbbf24")
		set(&t.AccentPressed, "#d97706")
		set(&t.AccentText, "#1a1d23")
		set(&t.Success, "#4ade80")
	} else {
		set(&t.Background, "#eceef2") // 窗口底色即侧栏底色
		set(&t.Surface, "#ffffff")
		set(&t.SurfaceHover, "#f3f4f6")
		set(&t.SurfacePressed, "#e5e7eb")
		set(&t.Border, "#dfe2e7")
		set(&t.Text, "#16181d")
		set(&t.TextMuted, "#6b7280")
		set(&t.Accent, "#b45309")
		set(&t.AccentHover, "#c2610f")
		set(&t.AccentPressed, "#9a4707")
		set(&t.AccentText, "#ffffff")
		set(&t.Success, "#16a34a")
	}
	t.Radius = 10
	t.FontSize = 14

	// 滚动条视觉上细而安静，但保留足够的拖拽热区。静止、悬停、拖动逐级加深，
	// 空轨道保持透明；限制滑块最大长度，避免内容很长时滑块看起来像分隔线。
	t.ScrollbarStyle = ui.ScrollbarStyle{
		TrackWidth: 16, ThumbWidth: 6, MinLength: 32, MaxLengthRatio: 0.45,
	}
	if dark {
		t.ScrollbarStyle.Thumb = s.RGBA(255, 255, 255, 0.16)
		t.ScrollbarStyle.Hover = s.RGBA(255, 255, 255, 0.28)
		t.ScrollbarStyle.Active = s.RGBA(255, 255, 255, 0.40)
	} else {
		t.ScrollbarStyle.Thumb = s.RGBA(15, 23, 42, 0.18)
		t.ScrollbarStyle.Hover = s.RGBA(15, 23, 42, 0.30)
		t.ScrollbarStyle.Active = s.RGBA(15, 23, 42, 0.42)
	}
	return t
}

// 主题调色板之外、随明暗变化的颜色。
var (
	PageBG   = s.LightDark(s.Hex("#f6f7f9"), s.Hex("#0f1115"))
	NavOn    = s.LightDark(s.Hex("#e4e7ec"), s.Hex("#22262e"))
	NavHover = s.LightDark(s.Hex("#dfe3e9"), s.Hex("#292e37"))
	UserText = s.LightDark(s.Hex("#ffffff"), s.Hex("#1a1d23"))
)

// ---------- 跨模块共用的样式 ----------

var (
	// FilterStyle 是筛选下拉框的胶囊样式。
	FilterStyle = s.Of(s.Padding(s.Pad(5, 10)), s.Radius(999), s.Background(NavOn), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	// FilterInputStyle 是列表页顶部的搜索框样式。
	FilterInputStyle = s.Of(s.Width(240), s.Padding(s.Pad(6, 12)), s.Radius(999), s.Background(NavOn),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	// DayCardStyle 是媒体库日卡片与人物卡共用的卡片底座。
	DayCardStyle = s.Of(s.Width(s.Fill), s.Padding(s.Pad(14, 16)), s.Radius(12), s.Gap(10),
		s.Background(NavOn), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Margin(s.Pad(0, 0, 12)))
	// AddBtn 是列表页顶部次要按钮的样式。
	AddBtn = s.Of(s.Padding(s.Pad(5, 12)), s.Radius(8))
)

// ---------- 纯文本小工具 ----------

// Truncate 按字符数截断文本：去掉首尾空白与换行，超出部分用省略号收尾。
func Truncate(text string, limit int) string {
	runes := []rune(strings.TrimSpace(strings.ReplaceAll(text, "\n", " ")))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "……"
}

// ShortPath 把用户主目录下的路径写成 ~/…，其余原样返回。
func ShortPath(path string) string {
	if path == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return filepath.Join("~", rel)
		}
	}
	return path
}

// FormatMemoryBytes 把字节数写成 MB / GB；没有数据时显示占位横线。
func FormatMemoryBytes(bytes int64) string {
	if bytes <= 0 {
		return "—"
	}
	const mb = 1024 * 1024
	if bytes < 1024*mb {
		return strconv.FormatFloat(float64(bytes)/mb, 'f', 0, 64) + " MB"
	}
	return strconv.FormatFloat(float64(bytes)/(1024*mb), 'f', 1, 64) + " GB"
}
