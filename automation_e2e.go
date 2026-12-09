//go:build e2e

package main

// 自动化插件：让 mygo-automation 等工具从外部操作正在运行的应用（读取元素、点击、输入、截图），
// 供智能体和端到端测试查看改动效果。
//
// 只有用 `-tags e2e` 构建并设置 MYGO_AUTOMATION 时才会启用；`mygo build` 的发布版本不包含它。
import _ "github.com/egoist/mygo/plugins/automation"
