package chat

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/utils"
)

// readFileResult 是界面展示 read_file 详情所需的字段子集。
type readFileResult struct {
	Path          string `json:"path"`
	Content       string `json:"content"`
	StartLine     int    `json:"start_line,omitempty"`
	EndLine       int    `json:"end_line,omitempty"`
	TotalLines    int    `json:"total_lines,omitempty"`
	Size          int64  `json:"size"`
	TotalSize     int64  `json:"total_size,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
	NextStartLine int    `json:"next_start_line,omitempty"`
	// NextOffset 是旧版按字节分页结果里的字段，仅用于展示历史会话记录。
	NextOffset int `json:"next_offset,omitempty"`
}

// readFileDetailResult 从 read_file 的工具结果 JSON 中解出文本内容。错误结果、
// 未完成结果和解析失败都返回 false，调用方回退到原来的输入/输出 JSON 详情。
func readFileDetailResult(act *ActivityState) (readFileResult, bool) {
	if act == nil || act.Action != domain.ToolReadFile || act.Result == nil {
		return readFileResult{}, false
	}
	raw := strings.TrimSpace(act.Result.Get())
	if raw == "" {
		return readFileResult{}, false
	}
	if errorText([]byte(raw)) != "" {
		return readFileResult{}, false
	}
	var result readFileResult
	if !decodePayload([]byte(raw), &result) || result.Path == "" {
		return readFileResult{}, false
	}
	return result, true
}

// readFileDetailView 直接展示 read_file 返回的文件正文，而不是让用户看带
// 转义换行的 JSON 和宿主来源标注。
func readFileDetailView(result readFileResult) {
	content := utils.CleanInvisibleText(result.Content)
	if strings.TrimSpace(content) == "" {
		content = "（空文件）"
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.SurfaceHover)).Children(func() {
			ui.Text(content).Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Font("monospace"),
				s.FontSize(12), s.LineHeight(1.55), s.BreakAll(true), s.TextColor(s.Palette.Text)).
				Label("工具读取的文件内容")
		})
		if result.Truncated {
			ui.Text(readFileTruncatedNotice(result)).
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)).Label("读取截断说明")
		}
	})
}

// readFileTruncatedNotice 说明当前窗口覆盖的范围以及如何继续读下一批。
// 旧会话里按字节分页的历史结果没有行号字段，仍按字节文案展示。
func readFileTruncatedNotice(result readFileResult) string {
	if result.TotalLines > 0 && result.StartLine > 0 {
		shown := fmt.Sprintf("第 %d-%d 行 / 共 %d 行", result.StartLine, result.EndLine, result.TotalLines)
		if result.NextStartLine > 0 {
			return fmt.Sprintf("已截断：当前显示%s，可用 start_line %d 继续读取。", shown, result.NextStartLine)
		}
		return fmt.Sprintf("已截断：当前显示%s。", shown)
	}
	if result.NextOffset > 0 {
		return fmt.Sprintf("已截断：当前显示 %s / 共 %s，可用 offset %d 继续读取。",
			formatReadBytes(result.Size), formatReadBytes(result.TotalSize), result.NextOffset)
	}
	return fmt.Sprintf("已截断：当前显示 %s / 共 %s。",
		formatReadBytes(result.Size), formatReadBytes(result.TotalSize))
}
