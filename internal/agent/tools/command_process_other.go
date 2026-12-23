//go:build !unix

package tools

import "os/exec"

// configureCommandProcess 保留 exec.CommandContext 的默认行为：上下文中止
// 时只终止主进程。其它平台没有可移植的进程组终止方式。
func configureCommandProcess(cmd *exec.Cmd) {}
