package people

import (
	s "github.com/egoist/mygo/style"

	"github.com/hellolyx1618/ark/internal/uikit"
)

// 人物页改版沿用的几组随明暗变化的颜色。
var (
	peopleAccentSoft     = s.LightDark(s.Hex("#fcf3e6"), s.Hex("#3a2a17"))
	peopleAccentLine     = s.LightDark(s.Hex("#ecd4b3"), s.Hex("#5d4324"))
	peopleAccentInk      = s.LightDark(s.Hex("#7b3604"), s.Hex("#f7c67e"))
	peopleDanger         = s.LightDark(s.Hex("#b4483a"), s.Hex("#ff9d8f"))
	peopleSelectionBg    = s.LightDark(s.Hex("#1a1d23"), s.Hex("#e9ebef"))
	peopleSelectionFg    = s.LightDark(s.Hex("#f3f5f8"), s.Hex("#16181d"))
	peopleSelectionMuted = s.LightDark(s.Hex("#afb8c6"), s.Hex("#5c6470"))
	peoplePendingBg      = s.LightDark(s.Hex("#161A20"), s.Hex("#e8eaed"))
	peoplePendingFg      = s.LightDark(s.Hex("#F4F5F7"), s.Hex("#181B20"))
)

var (
	peopleCardStyle = s.Of(
		s.Width(s.Fill), s.MinWidth(0), s.Padding(s.Pad(10)), s.Radius(16),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)

	peopleTabContainerStyle = s.Of(
		s.Gap(2), s.Padding(s.Pad(3)), s.Radius(999), s.Background(uikit.NavOn), s.NoShrink(true),
	)
	peopleTabStyle = s.Of(
		s.Padding(s.Pad(4, 10)), s.Radius(999), s.FontSize(12), s.Cursor(s.CursorPointer),
		s.TextColor(s.Palette.TextMuted), s.Background(s.Transparent), s.BorderWidth(0),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	peopleTabActiveStyle = s.Of(
		s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text), s.FontWeight(s.Semibold),
	)

	peopleIconButtonStyle = s.Of(
		s.Width(30), s.Height(30), s.Padding(0), s.Radius(999), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)

	peopleNameButtonStyle = s.Of(
		s.Padding(0), s.BorderWidth(0), s.Background(s.Transparent), s.TextColor(s.Palette.Text),
		s.FontSize(15.5), s.FontWeight(s.Semibold), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Transparent), s.TextColor(s.Palette.Accent)),
	)
	peopleMetaStyle = s.Of(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
	peopleMutedText = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))

	peopleViewButtonStyle = s.Of(
		s.Padding(s.Pad(6, 12)), s.Radius(9), s.Background(peopleAccentSoft), s.TextColor(peopleAccentInk),
		s.FontSize(11.5), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer), s.BorderWidth(0),
		s.Hover(s.Background(peopleAccentLine)),
	)
	peopleEditButtonStyle = s.Of(
		s.Width(25), s.Height(25), s.Padding(0), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Transparent), s.BorderWidth(0), s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
	)
	peopleSmallButtonStyle = s.Of(
		s.Padding(s.Pad(4, 9)), s.Radius(8), s.FontSize(11.5), s.Cursor(s.CursorPointer),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Palette.Surface),
		s.TextColor(s.Palette.Text), s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	peoplePrimaryButtonStyle = s.Of(
		s.Padding(s.Pad(6, 14)), s.Radius(999), s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText),
		s.FontSize(12), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer), s.BorderWidth(0),
		s.Hover(s.Background(s.Palette.AccentHover)), s.Pressed(s.Background(s.Palette.AccentPressed)),
	)
	peopleGhostButtonStyle = s.Of(
		s.Padding(s.Pad(6, 14)), s.Radius(999), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text), s.FontSize(12),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	peopleSelectionButtonStyle = s.Of(
		s.Padding(s.Pad(5, 13)), s.Radius(999), s.BorderWidth(1), s.BorderColor(peopleSelectionMuted),
		s.Background(s.Transparent), s.TextColor(peopleSelectionFg), s.FontSize(12), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	peopleMenuItemStyle = s.Of(
		s.Padding(s.Pad(6, 8)), s.Radius(8), s.Background(s.Transparent), s.BorderWidth(0), s.Cursor(s.CursorPointer),
		s.TextColor(s.Palette.Text), s.FontSize(12), s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	peopleMenuPanelStyle = s.Of(
		s.Padding(s.Pad(5)), s.Radius(12), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)

	peopleDialogStyle = s.Of(
		s.Width(500), s.Padding(s.Pad(22)), s.Radius(18), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Gap(10),
	)
	peopleDialogTitleStyle = s.Of(s.FontSize(19), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	peopleDialogLeadStyle  = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))

	peopleLinkButtonStyle = s.Of(
		s.Padding(s.Pad(2, 4)), s.Radius(6), s.BorderWidth(0), s.Background(s.Transparent),
		s.TextColor(peopleAccentInk), s.FontSize(11.5), s.FontWeight(s.Medium), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(peopleAccentSoft)),
	)
	peopleRestoreButtonStyle = s.Of(
		s.Width(s.Fill), s.Padding(s.Pad(6, 8)), s.Radius(9), s.BorderWidth(0), s.Background(s.Palette.SurfaceHover),
		s.TextColor(s.Palette.Text), s.FontSize(11.5), s.Cursor(s.CursorPointer), s.Align(s.Center), s.Justify(s.Center), s.Gap(5),
		s.Hover(s.Background(s.Palette.SurfacePressed)),
	)

	peopleTipStyle = s.Of(
		s.Width(s.Fill), s.Padding(s.Pad(9, 13)), s.Radius(14), s.Background(peopleAccentSoft),
		s.BorderWidth(1), s.BorderColor(peopleAccentLine), s.Align(s.Center), s.Gap(10),
	)
	peopleSelectionBarStyle = s.Of(
		s.Width(s.Fill), s.Padding(s.Pad(8, 10, 8, 16)), s.Radius(14), s.Background(peopleSelectionBg),
		s.Align(s.Center), s.Gap(12),
	)
	peopleSelectionTitleStyle = s.Of(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(peopleSelectionFg))
	peopleSelectionCopyStyle  = s.Of(s.FontSize(11.5), s.TextColor(peopleSelectionMuted))
)

func peopleTabAttrs(active bool) []s.Attr {
	attrs := []s.Attr{peopleTabStyle}
	if active {
		attrs = append(attrs, peopleTabActiveStyle)
	}
	return attrs
}

func peopleEditAttrs(pending bool) []s.Attr {
	attrs := []s.Attr{peopleEditButtonStyle}
	if pending {
		attrs = append(attrs, s.Background(peopleAccentSoft), s.TextColor(peopleAccentInk),
			s.Hover(s.Background(peopleAccentSoft), s.TextColor(peopleAccentInk)))
	}
	return attrs
}

func peopleBadgeStyle(kind string) []s.Attr {
	base := []s.Attr{s.Padding(s.Pad(2, 7)), s.Radius(999), s.FontSize(10.5), s.FontWeight(s.Medium)}
	switch kind {
	case "me":
		base = append(base, s.Background(s.Palette.Surface), s.TextColor(peopleAccentInk))
	case "ignored":
		base = append(base, s.Background(s.Palette.Surface), s.TextColor(s.Palette.TextMuted))
	default:
		base = append(base, s.Background(peoplePendingBg), s.TextColor(peoplePendingFg))
	}
	return base
}
