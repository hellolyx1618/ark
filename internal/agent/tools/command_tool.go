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

	"github.com/hellolyx1618/ark/internal/service"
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

// ApprovalKindCommand 是 run_command 审批 payload 的 kind 值。审批文案本身
// 已经可直接阅读，payload 同时保留结构化字段，方便日后展示或审计。
const ApprovalKindCommand = "command"

// RunCommandArgs 是 run_command 的入参。Command 按用户本机 shell 语法解释；
// Cwd 省略时使用当前会话目录，相对路径按当前会话目录解析。
type RunCommandArgs struct {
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

// RunCommand 是 run_command 工具的执行逻辑。
//
// 工作目录在当前会话目录内时直接执行，不请求批准；cwd 在会话目录外（仍在
// 用户主目录内）时才通过 ADK 的 RequestConfirmation 请求用户批准：第一次
// 调用只登记审批并立刻返回，ADK 暂停本轮；用户批准后 ADK 用同样的参数再次
// 调用本函数，此时 ToolConfirmation 为真才启动进程。命令在独立进程组中运行，
// 超时或上下文取消会终止整组进程；stdin 为空，stdout/stderr 各自有界截断。
func (t *Tools) RunCommand(ctx agent.Context, args RunCommandArgs) (RunCommandResult, error) {
	if t == nil || t.workspaceFiles == nil {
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
	cwd, inSession, err := t.commandCwd(sessionID, args.Cwd)
	if err != nil {
		return RunCommandResult{}, err
	}

	shell, shellArgs := commandShell()
	if !inSession {
		hint := fmt.Sprintf(
			"运行本地命令（以当前用户身份在本机执行，不受沙箱限制）：\n\n%s\n\n工作目录：%s\n超时：%d 秒",
			command, cwd, int(timeout/time.Second),
		)
		approved, pending, err := requestApproval(ctx, hint, map[string]any{
			"kind":            ApprovalKindCommand,
			"command":         command,
			"cwd":             cwd,
			"timeout_seconds": int(timeout / time.Second),
		})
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

// commandCwd 解析命令的工作目录：省略时用当前会话目录；相对路径按当前会话
// 目录解析；其余路径遵循文件工具的相同边界（当前会话目录或用户主目录内）。
// 目标必须是已经存在的目录，不替用户创建目录。返回值还报告目录是否位于
// 当前会话目录内：在会话目录内执行不需要审批，之外才需要用户批准。
func (t *Tools) commandCwd(sessionID, raw string) (string, bool, error) {
	dir, err := t.workspaceFiles.SessionDir(sessionID)
	if err != nil {
		return "", false, fmt.Errorf("%w：获取当前会话目录失败：%w", ErrInvalidArgs, err)
	}
	dir = filepath.Clean(dir)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return dir, true, nil
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", false, fmt.Errorf("%w：cwd 不能包含 NUL", ErrInvalidArgs)
	}
	target := raw
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	target = filepath.Clean(target)
	if target == dir {
		return dir, true, nil
	}
	resolved, err := t.workspaceFiles.ResolveUserFilePath(sessionID, target)
	if err != nil {
		return "", false, fmt.Errorf("%w：cwd 无效：%w", ErrInvalidArgs, err)
	}
	info, err := os.Stat(resolved.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, fmt.Errorf("%w：cwd 不存在：%s", ErrInvalidArgs, resolved.Path)
		}
		return "", false, fmt.Errorf("ark/tools: 检查 cwd 失败：%w", err)
	}
	if !info.IsDir() {
		return "", false, fmt.Errorf("%w：cwd 不是目录：%s", ErrInvalidArgs, resolved.Path)
	}
	return resolved.Path, resolved.InSession, nil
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

func (t *Tools) registerCommandTool() {
	RegisterFunc(t.registry, functiontool.Config{
		Name: ToolRunCommand,
		Description: "在本机执行一条 shell 命令并返回退出码、stdout 和 stderr。" +
			"command 是单个字符串，按用户本机 shell 语法解释（支持管道、重定向等）。" +
			"cwd 可选，默认为当前会话目录；相对路径按当前会话目录解析，目标必须是当前会话目录或用户主目录内已存在的目录。" +
			"cwd 在当前会话目录内时直接执行，不需要审批；cwd 在会话目录外时会先请求用户批准，批准前不会运行，不要在获得批准前声称命令已经执行。" +
			"没有标准输入、不能交互，请使用非交互参数，否则可能一直等到超时。" +
			"timeout_seconds 默认 120，最大 600。" +
			"即使退出码非 0 也会正常返回结果而不是工具错误，必须检查 exit_code、stdout、stderr 并如实告知；" +
			"timed_out 为 true 表示已超时且整个进程组被终止。" +
			"stdout、stderr 各自最多保留约 16KB，超长时只保留开头和结尾，并分别用 stdout_truncated、stderr_truncated 标记；" +
			"需要完整长输出时，把输出重定向到当前会话目录中的文件，再用 read_file 读取。" +
			"优先用 read_file / write_file / edit_file 处理文件，不要用 run_command 绕过这些工具的路径限制或审批；" +
			"不要执行无法向用户说明的命令。",
	}, t.RunCommand, writeOption(), WithTimeout(MaxCommandTimeout+30*time.Second))
}
