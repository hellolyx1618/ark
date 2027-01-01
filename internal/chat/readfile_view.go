package chat

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/hellolyx1618/ark/internal/agent/agui"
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
}

// readFileDetailResult 从 read_file 的工具结果 JSON 中解出文本内容。错误结果、
// 未完成结果和解析失败都返回 false，调用方回退到原来的输入/输出 JSON 详情。
func readFileDetailResult(act *ActivityState) (readFileResult, bool) {
	if act == nil || act.Action != agui.ToolReadFile || act.Result == nil {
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

// readFileProgressText 概括本次读取覆盖的行范围和字节进度，例如
// 「L1-120 / 共 350 行 · 7.5 KB / 共 14.9 KB」；完整读完时只写本次字节数。
func readFileProgressText(result readFileResult) string {
	parts := make([]string, 0, 2)
	switch {
	case result.TotalLines > 0 && result.StartLine > 0 && result.EndLine >= result.StartLine:
		span := fmt.Sprintf("L%d", result.StartLine)
		if result.EndLine > result.StartLine {
			span += fmt.Sprintf("-%d", result.EndLine)
		}
		parts = append(parts, fmt.Sprintf("%s / 共 %d 行", span, result.TotalLines))
	case result.TotalLines > 0:
		parts = append(parts, fmt.Sprintf("共 %d 行", result.TotalLines))
	case strings.TrimSpace(result.Content) == "":
		parts = append(parts, "0 行")
	}
	bytesText := formatReadBytes(result.Size)
	if result.TotalSize > 0 && result.TotalSize != result.Size {
		bytesText += " / 共 " + formatReadBytes(result.TotalSize)
	}
	parts = append(parts, bytesText)
	return strings.Join(parts, " · ")
}

// readFileDetailView 直接展示 read_file 返回的文件正文，而不是让用户看带
// 转义换行的 JSON 和宿主来源标注。能按路径识别语言的代码文件用只读编辑器
// 显示（语法高亮、行号、软换行）；未知语言的文本仍按等宽原文显示。
func readFileDetailView(act *ActivityState, result readFileResult) {
	content := utils.CleanInvisibleText(result.Content)
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		if result.TotalLines > 0 || result.Size > 0 {
			ui.Text(readFileProgressText(result)).
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)).Label("读取范围")
		}
		switch {
		case strings.TrimSpace(content) == "":
			readFilePlainContentView("（空文件）")
		default:
			if lang := editor.LanguageForText(result.Path, content); lang != nil {
				readFileCodeContentView(act, content, lang)
			} else {
				readFilePlainContentView(content)
			}
		}
		if result.Truncated {
			ui.Text(readFileTruncatedNotice(result)).
				Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)).Label("读取截断说明")
		}
	})
}

func readFilePlainContentView(content string) {
	ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.SurfaceHover)).Children(func() {
		ui.Text(content).Style(s.Width(s.Fill), s.Padding(s.Pad(8, 10)), s.Font("monospace"),
			s.FontSize(12), s.LineHeight(1.55), s.BreakAll(true), s.TextColor(s.Palette.Text)).
			Label("工具读取的文件内容")
	})
}

// readFileCodeContentView 用只读编辑器展示读到的代码正文。编辑器高度跟随
// 内容（FitContent），滚动交给外层的工具详情滚动区，避免嵌套滚动。
func readFileCodeContentView(act *ActivityState, content string, lang *editor.Language) {
	st := act.readFileEditor
	if st == nil {
		st = &editor.State{
			Buffer:     editor.NewBuffer(content),
			ReadOnly:   true,
			SoftWrap:   true,
			FitContent: true,
			Label:      "工具读取的文件内容",
		}
		st.Buffer.SetLanguage(lang)
		act.readFileEditor = st
		act.readFileShown = content
	} else {
		if st.Buffer.Language() != lang {
			st.Buffer.SetLanguage(lang)
		}
		if act.readFileShown != content {
			st.Buffer.Reset(content)
			act.readFileShown = content
		}
	}
	editor.View(st).Style(s.Width(s.Fill), s.NoShrink(true))
}

// readFileTruncatedNotice 说明当前窗口不是完整文件以及如何继续读下一批。
func readFileTruncatedNotice(result readFileResult) string {
	if result.NextStartLine > 0 {
		return fmt.Sprintf("已截断，可用 start_line %d 继续读取。", result.NextStartLine)
	}
	return "内容已截断。"
}
