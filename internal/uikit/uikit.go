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

	// 状态语义色：正常静默、异常高亮，各模块统一取用。
	GoodFg      = s.LightDark(s.Hex("#166534"), s.Hex("#86efac"))
	GoodBg      = s.LightDark(s.Hex("#edf9f1"), s.Hex("#173322"))
	WarnFg      = s.LightDark(s.Hex("#a16207"), s.Hex("#fbbf24"))
	WarnBg      = s.LightDark(s.Hex("#fff6e6"), s.Hex("#33291d"))
	WarnBorder  = s.LightDark(s.Hex("#f0d8b4"), s.Hex("#5a4a2a"))
	BadFg       = s.LightDark(s.Hex("#b42318"), s.Hex("#fca5a5"))
	BadBg       = s.LightDark(s.Hex("#fdeeee"), s.Hex("#331d1d"))
	BadBorder   = s.LightDark(s.Hex("#f4c7c3"), s.Hex("#5a2a2a"))
	SoftBg      = s.LightDark(s.Hex("#fdf3e3"), s.Hex("#33291d"))
	SoftHover   = s.LightDark(s.Hex("#fae6c8"), s.Hex("#42311d"))
	SoftPressed = s.LightDark(s.Hex("#f4d7ab"), s.Hex("#513c23"))
	OffBg       = s.LightDark(s.Hex("#f3f4f6"), s.Hex("#22262e"))
	SubtleBg    = s.LightDark(s.Hex("#f8f9fb"), s.Hex("#1f232a"))
	SwitchOff   = s.LightDark(s.Hex("#d8dce3"), s.Hex("#3a414c"))
	White       = s.Hex("#ffffff")
)

// ---------- 跨模块共用的样式 ----------

var (
	// 容器与输入底座。
	Card = s.Of(
		s.Radius(12), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	DialogCard = s.Of(Card, s.Padding(22), s.Radius(18))
	Input      = s.Of(
		s.Height(40), s.Padding(s.Pad(9, 12)),
		s.Background(s.Palette.Surface), s.Radius(10),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(14),
	)

	// 按钮底座：强调色只给主按钮，其余按描边/轻量/链接/危险分级。
	PrimaryButton = s.Of(
		s.Radius(8), s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText),
		s.FontSize(12), s.FontWeight(s.Semibold), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.AccentHover), s.TextColor(s.Palette.AccentText)),
		s.Pressed(s.Background(s.Palette.AccentPressed), s.TextColor(s.Palette.AccentText)),
		s.Disabled(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.TextMuted)),
	)
	OutlineButton = s.Of(
		s.Radius(8), s.Background(s.Transparent), s.TextColor(s.Palette.Text),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.FontSize(12), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
		s.Disabled(s.Background(s.Palette.Surface), s.TextColor(s.Palette.TextMuted)),
	)
	GhostButton = s.Of(
		s.Radius(8), s.Background(s.Transparent), s.BorderWidth(0),
		s.TextColor(s.Palette.TextMuted), s.FontSize(12), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Text)),
	)
	LinkButton = s.Of(
		GhostButton, s.TextColor(s.Palette.Accent), s.FontWeight(s.Medium),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Accent)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.AccentPressed)),
		s.Disabled(s.TextColor(s.Palette.TextMuted)),
	)
	DangerGhostButton = s.Of(
		GhostButton, s.TextColor(s.Palette.Danger), s.FontWeight(s.Medium),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Danger)),
		s.Pressed(s.Background(s.Palette.SurfacePressed), s.TextColor(s.Palette.Danger)),
		s.Disabled(s.TextColor(s.Palette.TextMuted)),
	)
	DangerOutlineButton = s.Of(
		OutlineButton, s.BorderColor(BadBorder), s.TextColor(BadFg),
		s.Hover(s.Background(BadBg), s.TextColor(BadFg)),
		s.Pressed(s.Background(BadBg), s.TextColor(BadFg)),
	)

	// 文字层级：统一字号、字重与灰度，避免各页自行发挥。
	TitleText = s.Of(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	DescText  = s.Of(s.FontSize(13), s.LineHeight(1.45), s.TextColor(s.Palette.TextMuted))
	BodyText  = s.Of(s.FontSize(12), s.LineHeight(1.5), s.TextColor(s.Palette.TextMuted))
	MetaText  = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	LabelText = s.Of(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
	HintText  = s.Of(s.FontSize(11), s.TextColor(s.Palette.TextMuted))
	CodeChip  = s.Of(
		s.Padding(s.Pad(1, 5)), s.Radius(5), s.Background(s.Palette.SurfaceHover),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(12),
		s.TextColor(s.Palette.Text),
	)

	// 开关控件底座。
	SwitchTrack = s.Of(
		s.Width(38), s.Height(22), s.Radius(999), s.Padding(3),
		s.Direction(s.Horizontal), s.Align(s.Center), s.BorderWidth(0),
		s.Cursor(s.CursorPointer), s.Disabled(s.Opacity(0.45)),
	)
	SwitchThumb = s.Of(s.Width(16), s.Height(16), s.Radius(999), s.Background(White), s.NoShrink(true))

	// FilterStyle 是筛选下拉框的胶囊样式。
	FilterStyle = s.Of(s.Padding(s.Pad(5, 10)), s.Radius(999), s.Background(NavOn), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	// FilterInputStyle 是列表页顶部的搜索框样式。
	FilterInputStyle = s.Of(s.Width(240), s.Padding(s.Pad(6, 12)), s.Radius(999), s.Background(NavOn),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	// DayCardStyle 是媒体库日卡片与人物卡共用的卡片底座。
	DayCardStyle = s.Of(Card, s.Width(s.Fill), s.Padding(s.Pad(14, 16)), s.Gap(10),
		s.Background(NavOn), s.Margin(s.Pad(0, 0, 12)))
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
