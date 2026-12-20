package uikit

import "testing"

func TestThemeScrollbarStyleIsQuietAndThemeAware(t *testing.T) {
	var lightThumb = Theme(false).ScrollbarStyle.Thumb
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light"},
		{name: "dark", dark: true},
	} {
		style := Theme(tc.dark).ScrollbarStyle
		if style.ThumbWidth != 6 || style.TrackWidth != 16 {
			t.Fatalf("%s：滚动条视觉宽度应为 6、热区应为 16，实际 thumb=%v track=%v",
				tc.name, style.ThumbWidth, style.TrackWidth)
		}
		if style.Track.A != 0 {
			t.Fatalf("%s：滚动条不应画可见轨道，实际 alpha=%d", tc.name, style.Track.A)
		}
		if style.Thumb.A == 0 || style.Thumb.A >= style.Hover.A || style.Hover.A >= style.Active.A {
			t.Fatalf("%s：静止、悬停、拖动的颜色应逐级加深，实际 alpha=%d/%d/%d",
				tc.name, style.Thumb.A, style.Hover.A, style.Active.A)
		}
		if style.MaxLengthRatio <= 0 || style.MaxLengthRatio > 0.5 {
			t.Fatalf("%s：滑块最大长度应限制在轨道的 50%% 以内，实际 %v", tc.name, style.MaxLengthRatio)
		}
		if style.MinLength < 24 {
			t.Fatalf("%s：滑块最短长度过短，实际 %v", tc.name, style.MinLength)
		}
	}
	if lightThumb == Theme(true).ScrollbarStyle.Thumb {
		t.Fatal("浅色和深色主题应使用不同的滚动条颜色")
	}
}
