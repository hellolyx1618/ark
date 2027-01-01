package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/service"

	"github.com/hellolyx1618/ark/internal/domain"
)

const (
	// DefaultCommandTimeout 是 run_command 未指定 timeout_seconds 时的默认时限。
	DefaultCommandTimeout = 120 * time.Second
	// MaxCommandTimeout 是 run_command 单次执行允许设置的最长时限。
	MaxCommandTimeout = 10 * time.Minute
	// MaxCommandOutputBytes 是 stdout / stderr 各自保留的最大字节数。超出后只
	// 保留开头和结尾，中间用省略标记代替，避免一条命令把模型上下文撑满。
	MaxCommandOutputBytes = 16 << 10

	maxCommandLength = 32 << 10
	// commandWaitDelay 限制超时/取消后等待子进程关闭输出管道的时间，避免
	// 后台孙进程一直持有管道而让工具调用无法返回。
	commandWaitDelay = 2 * time.Second
)

// RunCommandArgs 是 run_command 的入参。Command 按用户本机 shell 语法解释；
// Cwd 省略时使用当前会话目录，显式给出时必须是绝对路径。
type RunCommandArgs struct {
	DisplayArgs
	Command        string `json:"command"`
	Cwd            string `json:"cwd,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

// RunCommandResult 是 run_command 的返回结构。非零退出码属于正常结果而不是
// Go 错误：模型需要看到 exit_code 与 stderr 才能判断命令是否成功。
type RunCommandResult struct {
	Cwd             string `json:"cwd"`
	ExitCode        int    `json:"exit_code"`
	Stdout          string `json:"stdout,omitempty"`
	Stderr          string `json:"stderr,omitempty"`
	StdoutBytes     int    `json:"stdout_bytes"`
	StderrBytes     int    `json:"stderr_bytes"`
	StdoutTruncated bool   `json:"stdout_truncated,omitempty"`
	StderrTruncated bool   `json:"stderr_truncated,omitempty"`
	TimedOut        bool   `json:"timed_out,omitempty"`
	DurationMS      int64  `json:"duration_ms"`
}

type commandTools struct {
	files FileAccess
	paths config.Paths
	guard *approval.Guard
}

// RunCommand 是 run_command 工具的执行逻辑。
//
// cwd 选填：省略或空白时使用当前会话目录；显式给出时必须是绝对路径且目录
// 存在，可位于任意位置（含主目录外）。
//
// 普通命令在当前会话目录与可信根内直接执行（仍受 Guard 的 Deny 规则约束）；
// 以下情况经 Guard 请求用户批准，审批提示与 payload 会列出每一条原因：
//   - cwd 位于当前会话目录与可信根之外（含主目录外）；
//   - 命令包含高风险操作（删除类命令、动态脚本执行、find/xargs/git 高危操作、
//     无法可靠解析的 shell 结构）；
//   - 命令静态扫描到会话目录与可信根之外的路径或敏感路径（含重定向、cd 逃逸、
//     无法解析的路径变量），敏感路径在会话目录与可信根内同样触发。
//
// 第一次调用只登记审批并立刻返回，ADK 暂停本轮；用户批准后 ADK 用同样的参数
// 再次调用本函数，此时 ToolConfirmation 为真才启动进程。审批约束按 command
// 精确绑定，命令效果与目录相关时再绑定规范化 cwd。命令在独立进程组中运行，
// 超时或上下文取消会终止整组进程；stdin 为空，stdout/stderr 各自有界截断。
// 完整审批规则见 approval.go。
func (t *commandTools) RunCommand(ctx agent.Context, args RunCommandArgs) (RunCommandResult, error) {
	if t == nil || t.files == nil {
		return RunCommandResult{}, service.ErrNotImplemented
	}
	command := args.Command
	if strings.TrimSpace(command) == "" {
		return RunCommandResult{}, fmt.Errorf("%w：command 不能为空", ErrInvalidArgs)
	}
	if strings.ContainsRune(command, '\x00') {
		return RunCommandResult{}, fmt.Errorf("%w：command 不能包含 NUL", ErrInvalidArgs)
	}
	if len(command) > maxCommandLength {
		return RunCommandResult{}, fmt.Errorf("%w：command 不能超过 %d 字节", ErrInvalidArgs, maxCommandLength)
	}
	timeout, err := commandTimeout(args.TimeoutSeconds)
	if err != nil {
		return RunCommandResult{}, err
	}
	sessionID := strings.TrimSpace(ctx.SessionID())
	if sessionID == "" {
		return RunCommandResult{}, fmt.Errorf("%w：缺少会话 ID", ErrInvalidArgs)
	}
	cwd, sessionDir, inSession, err := t.commandCwd(sessionID, args.Cwd)
	if err != nil {
		return RunCommandResult{}, err
	}
	if t.guard != nil && t.guard.CheckProtectedCommand(command, cwd) {
		return RunCommandResult{}, fmt.Errorf("%w：%s", errProtectedControlFile, t.guard.ControlRootDir())
	}

	shell, shellArgs := commandShell()
	reasons := t.commandApprovalReasons(command, cwd, sessionDir, inSession)
	if len(reasons) > 0 {
		// 命令目标全是绝对路径时，工作目录不影响执行结果，提示与授权范围都不必带上它；
		// 否则必须把 cwd 一起绑定，避免同一条相对路径命令在别的目录被放行。
		cwdMatters := !domain.CommandCwdIsIrrelevant(command)
		approved, pending, err := checkApproval(ctx, t.guard, domain.ToolRunCommand,
			map[string]any{
				"command":         command,
				"cwd":             cwd,
				"timeout_seconds": int(timeout / time.Second),
			},
			commandApprovalHint(command, cwd, cwdMatters, reasons, timeout),
			map[string]any{
				"kind":            domain.ApprovalKindCommand,
				"command":         command,
				"cwd":             cwd,
				"timeout_seconds": int(timeout / time.Second),
				"reasons":         reasons,
			},
			commandApprovalConstraints(command, cwd, cwdMatters),
		)
		if err != nil {
			return RunCommandResult{}, err
		}
		if pending {
			return RunCommandResult{Cwd: cwd}, nil
		}
		if !approved {
			return RunCommandResult{}, fmt.Errorf("ark/tools: 用户拒绝了命令执行：%s", command)
		}
	}

	result, err := runLocalCommand(ctx, shell, shellArgs, command, cwd, timeout)
	if err != nil {
		return RunCommandResult{}, err
	}
	return result, nil
}

// commandTimeout 解析 timeout_seconds：0 使用默认值，负数或超过上限均拒绝。
func commandTimeout(seconds int) (time.Duration, error) {
	if seconds < 0 {
		return 0, fmt.Errorf("%w：timeout_seconds 不能为负数", ErrInvalidArgs)
	}
	if seconds == 0 {
		return DefaultCommandTimeout, nil
	}
	if seconds > int(MaxCommandTimeout/time.Second) {
		return 0, fmt.Errorf("%w：timeout_seconds 最大 %d 秒", ErrInvalidArgs, int(MaxCommandTimeout/time.Second))
	}
	return time.Duration(seconds) * time.Second, nil
}

// commandCwd 解析命令的工作目录：省略时用当前会话目录；显式给出时必须是
// 绝对路径，可位于任意位置（主目录外同样允许，由调用方走审批）。
// 目标必须是已经存在的目录，不替用户创建目录。返回值还报告会话目录与目录是否
// 位于当前会话目录内，供审批原因与约束判断。
func (t *commandTools) commandCwd(sessionID, raw string) (cwd, sessionDir string, inSession bool, err error) {
	dir, err := t.files.SessionDir(sessionID)
	if err != nil {
		return "", "", false, fmt.Errorf("%w：获取当前会话目录失败：%w", ErrInvalidArgs, err)
	}
	dir = filepath.Clean(dir)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return dir, dir, true, nil
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", "", false, fmt.Errorf("%w：cwd 不能包含 NUL", ErrInvalidArgs)
	}
	if !filepath.IsAbs(raw) {
		return "", "", false, fmt.Errorf("%w：cwd 必须是绝对路径：%s", ErrInvalidArgs, raw)
	}
	target := filepath.Clean(raw)
	if target == dir {
		return dir, dir, true, nil
	}
	resolved, err := t.files.ResolveUserFilePath(sessionID, target)
	if err != nil {
		return "", "", false, fmt.Errorf("%w：cwd 无效：%w", ErrInvalidArgs, err)
	}
	info, err := os.Stat(resolved.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", false, fmt.Errorf("%w：cwd 不存在：%s", ErrInvalidArgs, resolved.Path)
		}
		return "", "", false, fmt.Errorf("ark/tools: 检查 cwd 失败：%w", err)
	}
	if !info.IsDir() {
		return "", "", false, fmt.Errorf("%w：cwd 不是目录：%s", ErrInvalidArgs, resolved.Path)
	}
	return resolved.Path, dir, resolved.InSession, nil
}

// commandShell 返回执行命令的用户 shell 与参数。macOS 的图形应用环境往往
// 没有终端里的 PATH，因此对 zsh / bash / fish 使用登录 shell 以读取用户配置；
// 其它 shell（例如 dash）不支持 -l，退回普通的 -c。找不到 $SHELL 时用系统
// 默认 shell。
func commandShell() (string, []string) {
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		if runtime.GOOS == "darwin" {
			shell = "/bin/zsh"
		} else {
			shell = "sh"
		}
	}
	if !filepath.IsAbs(shell) {
		if found, err := exec.LookPath(shell); err == nil {
			shell = found
		}
	}
	args := []string{"-c"}
	switch strings.ToLower(filepath.Base(shell)) {
	case "zsh", "bash", "fish":
		args = []string{"-l", "-c"}
	}
	return shell, args
}

// runLocalCommand 启动 shell 并等待其结束。超时返回 TimedOut=true 的结果
// （保留已收集到的输出），父上下文被取消（用户停止或整轮超时）则返回上下文
// 错误；两种情况都会终止命令所在的整个进程组。
func runLocalCommand(
	parent context.Context,
	shell string,
	shellArgs []string,
	command, cwd string,
	timeout time.Duration,
) (RunCommandResult, error) {
	stdout := newCommandOutputBuffer(MaxCommandOutputBytes)
	stderr := newCommandOutputBuffer(MaxCommandOutputBytes)

	runCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	argv := append(append([]string{}, shellArgs...), command)
	start := time.Now()
	cmd := exec.CommandContext(runCtx, shell, argv...)
	cmd.Dir = cwd
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = commandWaitDelay
	configureCommandProcess(cmd)

	err := cmd.Run()
	elapsed := time.Since(start)
	// 父上下文取消优先：这是用户停止或整轮超时，不应伪装成普通的命令结果。
	if parent.Err() != nil {
		return RunCommandResult{}, context.Cause(parent)
	}

	out, outTruncated, outBytes := stdout.result()
	errOut, errTruncated, errBytes := stderr.result()
	res := RunCommandResult{
		Cwd:             cwd,
		Stdout:          out,
		Stderr:          errOut,
		StdoutBytes:     outBytes,
		StderrBytes:     errBytes,
		StdoutTruncated: outTruncated,
		StderrTruncated: errTruncated,
		DurationMS:      elapsed.Milliseconds(),
	}
	switch {
	case err == nil:
		res.ExitCode = 0
	case runCtx.Err() == context.DeadlineExceeded:
		res.ExitCode = -1
		res.TimedOut = true
	default:
		var exitErr *exec.ExitError
		switch {
		case errors.As(err, &exitErr):
			res.ExitCode = exitErr.ExitCode()
		case errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil:
			// 主进程已经退出，只是后台子进程还持有输出管道；进程状态仍可信。
			res.ExitCode = cmd.ProcessState.ExitCode()
		default:
			return RunCommandResult{}, fmt.Errorf("ark/tools: 启动或等待命令失败：%w", err)
		}
	}
	return res, nil
}

// commandOutputBuffer 是有界的输出收集器：总量未超限时完整保留；超限后只保留
// 开头与结尾各一半，中间用省略标记代替。Write 永远接受全部字节，因此不会
// 因为输出太多而阻塞命令。并发安全（stdout/stderr 可能由不同的 goroutine 写入）。
type commandOutputBuffer struct {
	mu        sync.Mutex
	head      []byte
	tail      commandTailBuffer
	total     int
	headLimit int
}

func newCommandOutputBuffer(limit int) *commandOutputBuffer {
	if limit < 1 {
		limit = 1
	}
	headLimit := limit / 2
	return &commandOutputBuffer{
		head:      make([]byte, 0, headLimit),
		headLimit: headLimit,
		tail:      newCommandTailBuffer(limit - headLimit),
	}
}

// Write 实现 io.Writer。多出的字节进入尾部环形缓冲，保证最后的内容仍可见。
func (b *commandOutputBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n := len(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.total += n
	if room := b.headLimit - len(b.head); room > 0 {
		take := len(p)
		if take > room {
			take = room
		}
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	if len(p) > 0 {
		b.tail.Write(p)
	}
	return n, nil
}

// result 返回保留后的文本、是否截断以及原始总字节数。截断只发生在字节边界
// 时可能切断 UTF-8 字符，因此会在头尾各做一次有限的边界修正。
func (b *commandOutputBuffer) result() (text string, truncated bool, total int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	head := append([]byte(nil), b.head...)
	tail := b.tail.Bytes()
	total = b.total

	if total <= b.headLimit+b.tail.Len() {
		return string(append(head, tail...)), false, total
	}

	headRaw, tailRaw := len(head), len(tail)
	// 只在边界附近修正：完整输出里本来就有的非法字节交给 ToValidUTF8。
	for i := 0; i < utf8.UTFMax && len(head) > 0 && !utf8.Valid(head); i++ {
		head = head[:len(head)-1]
	}
	for i := 0; i < utf8.UTFMax && len(tail) > 0 && !utf8.Valid(tail); i++ {
		tail = tail[1:]
	}
	head = bytes.ToValidUTF8(head, []byte("\uFFFD"))
	tail = bytes.ToValidUTF8(tail, []byte("\uFFFD"))
	omitted := total - headRaw - tailRaw
	if omitted < 0 {
		omitted = 0
	}

	var sb strings.Builder
	sb.Grow(len(head) + len(tail) + 64)
	sb.Write(head)
	fmt.Fprintf(&sb, "\n…[中间省略 %d 字节]…\n", omitted)
	sb.Write(tail)
	return sb.String(), true, total
}

// commandTailBuffer 是固定容量的环形缓冲，保存最后写入的字节。
type commandTailBuffer struct {
	buf  []byte
	pos  int
	full bool
}

func newCommandTailBuffer(size int) commandTailBuffer {
	if size < 0 {
		size = 0
	}
	return commandTailBuffer{buf: make([]byte, size)}
}

func (t *commandTailBuffer) Write(p []byte) {
	if len(t.buf) == 0 {
		return
	}
	for len(p) > 0 {
		n := copy(t.buf[t.pos:], p)
		t.pos += n
		if t.pos == len(t.buf) {
			t.pos = 0
			t.full = true
		}
		p = p[n:]
	}
}

func (t *commandTailBuffer) Len() int {
	if t.full {
		return len(t.buf)
	}
	return t.pos
}

func (t *commandTailBuffer) Bytes() []byte {
	if !t.full {
		return append([]byte(nil), t.buf[:t.pos]...)
	}
	out := make([]byte, 0, len(t.buf))
	out = append(out, t.buf[t.pos:]...)
	out = append(out, t.buf[:t.pos]...)
	return out
}

func CommandTools(deps CommandDeps) Group {
	if deps.Files == nil {
		return NewGroup()
	}
	t := &commandTools{files: deps.Files, paths: deps.Paths, guard: deps.Approval}
	b := newGroupBuilder(deps.Approval, deps.Policy)
	b.addFunc(functiontool.Config{
		Name: domain.ToolRunCommand,
		Description: "在本机 shell 执行命令，返回 exit_code、stdout、stderr；支持管道与重定向。" +
			"command 必填；cwd 可选，默认会话目录，显式须为绝对路径，可在任意目录。" +
			"会话目录与可信根内普通命令不需要审批；cwd 在会话目录与可信根外、高危命令或涉及外部/敏感路径时先请求用户批准，批准前不运行。" +
			"无 stdin；timeout_seconds 默认 120、最大 600；stdout/stderr 各约 16KB，超出标记 stdout_truncated、stderr_truncated。" +
			"文件操作优先用 read_file，不要用 run_command 绕过限制或审批。" +
			"purpose 可选，简短中文用途，仅界面展示。",
	}, t.RunCommand, writeMeta())
	return b.group()
}
