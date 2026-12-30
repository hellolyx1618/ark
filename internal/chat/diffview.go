package chat

import (
	"fmt"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	agenttools "github.com/hellolyx1618/ark/internal/agent/tools"
)

// fileDiffView 画一份结构化文件 diff：顶部是增删统计，下面逐行渲染 +/- 与
// 上下文。审批卡片和 write/edit 的展开详情共用这一份。
func fileDiffView(diff *agenttools.FileDiff) {
	if diff == nil {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(fileDiffStatsText(diff)).
				Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Label("差异统计")
		})
		ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.SurfaceHover),
			s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
			for _, line := range diff.Lines {
				fileDiffLineView(line)
			}
		})
	})
}

func fileDiffStatsText(diff *agenttools.FileDiff) string {
	if diff == nil {
		return ""
	}
	return fmt.Sprintf("+%d −%d", diff.Added, diff.Deleted)
}

func fileDiffLineView(line agenttools.FileDiffLine) {
	if line.Op == agenttools.DiffOpGap {
		ui.Row().Style(s.Width(s.Fill), s.Padding(s.Pad(3, 10))).Children(func() {
			ui.Text(line.Text).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)).Label("省略的未修改行")
		})
		return
	}

	marker := " "
	lineLabel := "未修改的行"
	markerColor := s.Palette.TextMuted
	textColor := s.Palette.Text
	background := s.Transparent
	switch line.Op {
	case agenttools.DiffOpAdded:
		marker = "+"
		lineLabel = "新增行"
		markerColor = s.Palette.Success
		background = s.Palette.Success.Alpha(0.12)
	case agenttools.DiffOpDeleted:
		marker = "−"
		lineLabel = "删除行"
		markerColor = s.Palette.Danger
		background = s.Palette.Danger.Alpha(0.12)
	case agenttools.DiffOpContext:
		textColor = s.Palette.TextMuted
	default:
		return
	}

	lineNumber := func(n int) string {
		if n <= 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	display := line.Text
	if display == "" {
		display = " "
	}
	ui.Row().Label(lineLabel).
		Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Start), s.Padding(s.Pad(1, 8)),
			s.Background(background)).Children(func() {
		ui.Text(marker).Style(s.Width(12), s.NoShrink(true), s.TextAlign(s.Center),
			s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(markerColor)).Label("差异标记")
		ui.Text(lineNumber(line.OldLine)).Style(s.Width(30), s.NoShrink(true), s.TextAlign(s.End),
			s.FontSize(11), s.TextColor(s.Palette.TextMuted)).Label("原文件行号")
		ui.Text(lineNumber(line.NewLine)).Style(s.Width(30), s.NoShrink(true), s.TextAlign(s.End),
			s.FontSize(11), s.TextColor(s.Palette.TextMuted)).Label("新文件行号")
		ui.Text(display).Style(s.Grow(1), s.MinWidth(0), s.Font("monospace"), s.FontSize(12),
			s.LineHeight(1.5), s.BreakAll(true), s.TextColor(textColor)).Label("差异行内容")
	})
}
