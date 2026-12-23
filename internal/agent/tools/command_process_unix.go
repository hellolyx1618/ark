//go:build unix

package tools

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// configureCommandProcess 把命令放进独立的进程组，上下文中止时向整个进程组
// 发送 SIGKILL，避免 shell 被终止后它启动的子进程仍继续运行或持有输出管道。
func configureCommandProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}
