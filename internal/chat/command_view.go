package chat

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/utils"
)

// runCommandArgs 是界面展示命令卡所需的 run_command 入参字段子集。
// 工具入参与结果类型归工具实现所有，界面只解出自己要用到的字段，不反向依赖工具包。
type runCommandArgs struct {
	Command string `json:"command"`
	Cwd     string `json:"cwd,omitempty"`
}

// runCommandResult 是界面展示命令卡所需的 run_command 结果字段子集。
type runCommandResult struct {
	Cwd             string `json:"cwd"`
	ExitCode        int    `json:"exit_code"`
	Stdout          string `json:"stdout,omitempty"`
	Stderr          string `json:"stderr,omitempty"`
	StdoutBytes     int    `json:"stdout_bytes"`
	StderrBytes     int    `json:"stderr_bytes"`
	StdoutTruncated bool   `json:"stdout_truncated,omitempty"`
	StderrTruncated bool   `json:"stderr_truncated,omitempty"`
	TimedOut        bool   `json:"timed_out,omitempty"`
}

// runCommandArgsOf 解出 run_command 的入参。参数还没流式传完或 JSON 不合法时
// 返回 false，详情卡会显示等待占位，待参数完整后随信号更新。
func runCommandArgsOf(act *ActivityState) (runCommandArgs, bool) {
	if act == nil || act.Args == nil {
		return runCommandArgs{}, false
	}
	raw := strings.TrimSpace(act.Args.Get())
	if raw == "" {
		return runCommandArgs{}, false
	}
	var args runCommandArgs
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return runCommandArgs{}, false
	}
	return args, true
}

// runCommandDetailResult 从 run_command 的工具结果 JSON 中解出结构化结果。
// 错误结果、未完成结果和解析失败都返回 false，调用方回退到通用展示。
func runCommandDetailResult(act *ActivityState) (runCommandResult, bool) {
	if act == nil || act.Action != domain.ToolRunCommand || act.Result == nil {
		return runCommandResult{}, false
	}
	raw := strings.TrimSpace(act.Result.Get())
	if raw == "" || errorText([]byte(raw)) != "" {
		return runCommandResult{}, false
	}
	var result runCommandResult
	if !decodePayload([]byte(raw), &result) || result.Cwd == "" {
		return runCommandResult{}, false
	}
	return result, true
}

// commandApprovalInfo 是命令审批说明里的结构化字段。审批说明的文字是给人
// 看的，但展示时仍按字段分层，不把命令、目录、时限和说明挤成同一种样式。
type commandApprovalInfo struct {
	Command        string
	Cwd            string
	TimeoutSeconds int
}

// parseCommandApprovalDetail 解析 run_command 的审批说明（由工具层生成）：
//
//	运行本地命令（以当前用户身份在本机执行，不受沙箱限制）：
//
//	<command>
//
//	[工作目录：<cwd>]
//	超时：<N> 秒
//
// 工作目录只在命令与 cwd 有关时出现；格式对不上时返回 false，调用方继续按原始文本展示。
func parseCommandApprovalDetail(detail string) (commandApprovalInfo, bool) {
	const head = "运行本地命令（以当前用户身份在本机执行，不受沙箱限制）：\n\n"
	const cwdMarker = "\n\n工作目录："
	const timeoutMarker = "\n超时："

	rest, ok := strings.CutPrefix(strings.TrimRight(detail, "\n"), head)
	if !ok {
		return commandApprovalInfo{}, false
	}
	command, tail := rest, ""
	cwd := ""
	if cut := strings.LastIndex(rest, cwdMarker); cut >= 0 {
		command = rest[:cut]
		afterCwd := rest[cut+len(cwdMarker):]
		cut = strings.LastIndex(afterCwd, timeoutMarker)
		if cut < 0 {
			return commandApprovalInfo{}, false
		}
		cwd = afterCwd[:cut]
		tail = afterCwd[cut+len(timeoutMarker):]
	} else {
		cut := strings.LastIndex(rest, timeoutMarker)
		if cut < 0 {
			return commandApprovalInfo{}, false
		}
		command = rest[:cut]
		tail = rest[cut+len(timeoutMarker):]
	}
	if command == "" || (cwd != "" && strings.ContainsRune(cwd, '\n')) {
		return commandApprovalInfo{}, false
	}
	timeoutText, ok := strings.CutSuffix(tail, " 秒")
	if !ok {
		return commandApprovalInfo{}, false
	}
	seconds, err := strconv.Atoi(timeoutText)
	if err != nil || seconds <= 0 {
		return commandApprovalInfo{}, false
	}
	return commandApprovalInfo{Command: command, Cwd: cwd, TimeoutSeconds: seconds}, true
}

// commandApprovalDetailView 把命令审批说明拆成两行：第一行是可选的 工作目录、超时
// 和拒绝状态，第二行是独立展示的完整命令。待审批和已拒绝的工具详情共用。
func commandApprovalDetailView(info commandApprovalInfo, rejected bool) {
	// 命令目标全是绝对路径时 cwd 不影响执行结果，且授权范围已写明 cwd，不再重复展示。
	showCwd := info.Cwd != "" && !domain.CommandCwdIsIrrelevant(info.Command)
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			if showCwd {
				ui.Text("工作目录").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted),
					s.NoShrink(true)).Label("命令审批字段")
				ui.Text(info.Cwd).Style(s.MinWidth(0), s.Font("monospace"), s.FontSize(12),
					s.SingleLine(true), s.TextColor(s.Palette.Text)).Label("命令工作目录").Selectable().TooltipTruncated()
			}
			ui.Text("超时").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted),
				s.NoShrink(true)).Label("命令审批字段")
			ui.Text(fmt.Sprintf("%d 秒", info.TimeoutSeconds)).Style(s.FontSize(12),
				s.TextColor(s.Palette.Text), s.NoShrink(true)).Label("命令超时设置")
			ui.Spacer().Style(s.Grow(1))
			if rejected {
				ui.Text("已拒绝").Style(s.FontSize(11), s.FontWeight(s.Medium),
					s.TextColor(s.Palette.Danger), s.Background(s.Palette.Danger.Alpha(0.12)),
					s.Padding(s.Pad(1, 6)), s.Radius(999), s.NoShrink(true)).Label("命令拒绝状态")
			}
		})
		ui.Text(info.Command).Style(s.Width(s.Fill), s.Font("monospace"), s.FontSize(14),
			s.LineHeight(1.65), s.BreakAll(true), s.TextColor(s.Palette.Text)).
			Label("运行命令输入").Selectable()
	})
}

// commandToolDetailPanel 是 run_command 展开后的终端式卡片：头部依次是状态点、
// 完整命令、可选的工作目录标签和复制按钮，分隔线下直接显示可读的 stdout / stderr。
// 命令目标全是绝对路径时工作目录与执行结果无关，不展示，避免时间戳形式的会话目录名
// 被误读成命令的一部分。
func commandToolDetailPanel(turn *Turn, act *ActivityState) {
	copied := ui.NewSignal(false)
	ui.Column().Style(s.Width(s.Fill), s.Background(s.Palette.SurfaceHover), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Radius(10)).Selectable().Children(func() {
		ui.Dynamic(func() {
			args, argsOK := runCommandArgsOf(act)
			command := args.Command
			hasCommand := argsOK && strings.TrimSpace(command) != ""
			displayCommand := command
			if !hasCommand {
				displayCommand = "（等待完整命令…）"
			}
			result, hasResult := runCommandDetailResult(act)
			running := act.Status.Get() == ActivityRunning && !terminalStatus(turn.Status.Get())
			raw := ""
			if act.Result != nil {
				raw = stripToolProvenance(strings.TrimSpace(act.Result.Get()))
			}
			cwdName, cwdFull := commandWorkingDir(args, argsOK, result, hasResult)
			showCwd := !domain.CommandCwdIsIrrelevant(command)

			dot := s.Palette.Danger
			switch {
			case running:
				dot = s.Palette.Accent
			case hasResult && !result.TimedOut && result.ExitCode == 0:
				dot = s.Palette.Success
			}

			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start),
				s.Padding(s.Pad(10, 14))).Children(func() {
				ui.Box().Label("命令状态").Style(s.Width(8), s.Height(8), s.Radius(999),
					s.Background(dot), s.NoShrink(true), s.Margin(s.Pad(6, 0, 0, 0)))
				ui.Text(displayCommand).Style(s.Grow(1), s.MinWidth(0), s.Font("monospace"), s.FontSize(13),
					s.LineHeight(1.6), s.BreakAll(true), s.TextColor(s.Palette.Text)).Label("运行命令输入")
				if showCwd {
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true),
						s.Margin(s.Pad(2, 0, 0, 0))).Children(func() {
						ui.Text("工作目录：").Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted),
							s.NoShrink(true)).Label("命令工作目录标签")
						ui.Text(cwdName).Style(s.Font("monospace"), s.FontSize(11),
							s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).Label("命令工作目录").Tooltip(cwdFull)
					})
				}
				if hasCommand {
					commandCopyButton(copied, act.ID, command)
				}
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Border))
			commandDetailBody(result, hasResult, raw, running)
		})
	})
}

// commandWorkingDir 返回卡片头部要显示的当前工作目录名（路径的 basename）与
// 完整路径。结果里的 cwd 是工具已经解析并实际使用的目录；结果到达前先用
// 入参给出的 cwd 撑住，未指定时等结果显示，不能用进程工作目录冒充会话目录。
func commandWorkingDir(args runCommandArgs, argsOK bool, result runCommandResult, hasResult bool) (name, full string) {
	if hasResult && strings.TrimSpace(result.Cwd) != "" {
		full = result.Cwd
	} else if argsOK {
		full = strings.TrimSpace(args.Cwd)
	}
	if full == "" {
		return "…", ""
	}
	full = filepath.Clean(full)
	name = filepath.Base(full)
	if name == "" || name == "." {
		name = full
	}
	return name, full
}

// commandDetailBody 在头部下方显示命令输出。stdout 和 stderr 按出现顺序直接
// 拼成等宽文本；超时、截断和工具错误用一小段说明交代，不再摊开 JSON。
func commandDetailBody(result runCommandResult, hasResult bool, raw string, running bool) {
	if hasResult {
		if result.TimedOut {
			ui.Text("运行超时，进程已终止").Style(s.FontSize(12), s.TextColor(s.Palette.Danger),
				s.Padding(s.Pad(10, 14, 0, 14))).Label("命令超时说明")
		}
		output := commandCombinedOutput(result)
		if strings.TrimSpace(output) == "" {
			ui.Text("（无输出）").Style(s.FontSize(12), s.Padding(s.Pad(10, 14, 12, 14)),
				s.TextColor(s.Palette.TextMuted)).Label("命令输出")
		} else {
			ui.ScrollView().Label("命令输出").Style(s.Width(s.Fill), s.MaxHeight(320)).Children(func() {
				ui.Text(output).Style(s.Width(s.Fill), s.Padding(s.Pad(10, 14, 12, 14)),
					s.Font("monospace"), s.FontSize(12), s.LineHeight(1.6), s.BreakAll(true),
					s.TextColor(s.Palette.Text)).Label("工具命令输出")
			})
		}
		if result.StdoutTruncated || result.StderrTruncated {
			ui.Text(fmt.Sprintf("输出已截断：仅保留开头和结尾（原始输出共 %d 字节）。", result.StdoutBytes+result.StderrBytes)).
				Style(s.FontSize(11), s.Padding(s.Pad(8, 14, 10, 14)), s.TextColor(s.Palette.TextMuted)).
				Label("命令输出截断说明")
		}
		return
	}
	if running {
		ui.Text("等待结果…").Style(s.FontSize(12), s.Padding(s.Pad(10, 14, 12, 14)),
			s.TextColor(s.Palette.TextMuted)).Label("命令输出")
		return
	}
	if raw == "" {
		ui.Text("（无结果）").Style(s.FontSize(12), s.Padding(s.Pad(10, 14, 12, 14)),
			s.TextColor(s.Palette.TextMuted)).Label("命令输出")
		return
	}
	if msg := errorText([]byte(raw)); msg != "" {
		ui.Text("错误："+msg).Style(s.FontSize(12), s.Padding(s.Pad(10, 14, 12, 14)),
			s.TextColor(s.Palette.Danger)).Label("命令错误")
		return
	}
	ui.ScrollView().Label("命令输出").Style(s.Width(s.Fill), s.MaxHeight(320)).Children(func() {
		ui.Text(formatToolJSON(raw)).Style(s.Width(s.Fill), s.Padding(s.Pad(10, 14, 12, 14)),
			s.Font("monospace"), s.FontSize(12), s.LineHeight(1.6), s.BreakAll(true),
			s.TextColor(s.Palette.Text)).Label("工具命令输出")
	})
}

// commandCombinedOutput 把 stdout 与 stderr 拼成一段文本。两者之间补一个换行，
// 避免上一条输出没有行尾时和错误输出粘在一起。
func commandCombinedOutput(result runCommandResult) string {
	stdout := utils.CleanInvisibleText(result.Stdout)
	stderr := utils.CleanInvisibleText(result.Stderr)
	if stderr == "" {
		return stdout
	}
	if stdout == "" {
		return stderr
	}
	if !strings.HasSuffix(stdout, "\n") {
		stdout += "\n"
	}
	return stdout + stderr
}

// commandCopyButton 是命令卡头部的“复制”按钮：复制完整命令本身，成功时
// 临时显示“已复制”，两秒后恢复。按钮不另占一行，跟在命令右侧。
func commandCopyButton(copied *ui.Signal[bool], actID, command string) {
	ui.ButtonBase().Key("copy-command-"+actID).Label("复制命令").Tooltip(func() string {
		if copied.Get() {
			return "已复制"
		}
		return "复制命令"
	}).Style(s.Padding(s.Pad(3, 6)), s.Radius(6), s.BorderWidth(0), s.Background(s.Transparent),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfacePressed)),
		s.NoShrink(true)).OnClick(func() {
		c := ui.Current()
		c.WriteClipboard(command)
		copied.Set(true)
		c.After(2*time.Second, func() { copied.Set(false) })
	}).Children(func() {
		ui.Text(func() string {
			if copied.Get() {
				return "已复制"
			}
			return "复制"
		}).Style(s.FontSize(12), s.TextColor(func() s.Color {
			if copied.Get() {
				return s.Palette.Success
			}
			return s.Palette.TextMuted
		}))
	})
}
