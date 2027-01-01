package tools

import (
	"errors"
	"fmt"

	adkagent "google.golang.org/adk/v2/agent"
	adktool "google.golang.org/adk/v2/tool"

	"github.com/hellolyx1618/ark/internal/approval"
)

// 内置工具的审批规则（文件 / 命令 / 记忆 / 生成图片）。审批不改变“能不能
// 访问”，只决定是否先向用户确认；批准后 ADK 用同一组参数重放工具调用。
//
// 一、文件工具（read_file / list_directory / glob / grep / write_file / edit_file）
//
// 位置分三类：当前会话目录、用户主目录内（会话目录外）、主目录之外；另可由
// allowlist.json 的 trusted_roots 配置路径可信根。可信根内的普通路径在“位置”
// 维度视同会话目录：普通写免审批、命令的 cwd 与路径引用不触发“会话目录外”
// 原因。可信根不覆盖敏感路径、控制面保护文件与高风险命令，命中时照样审批或
// 硬拒绝。
//
//   - 读（read_file、list_directory、glob、grep）：
//     · 会话目录内：免审批（即使文件名敏感，例如会话目录里的 .env）。
//     · 会话目录外（主目录内或主目录外）：普通路径免审批；命中敏感路径才审批。
//     · 可信根内的敏感路径同样审批；普通读本来就免审批，因此可信根不改变读规则。
//     · path 规则：read_file 的 path 必填；list_directory/glob/grep 省略 path 时
//     默认当前会话目录；显式 path 必须是绝对路径。
//     · 个人上下文文件（IDENTITY/SOUL/USER/MEMORY）按白名单路径直接读取。
//     · 检索遍历内部仍会跳过敏感条目和排除目录（.git、node_modules 等），不因
//     起点获批而放开内容。
//   - 写（write_file、edit_file）：
//     · 会话目录内普通文件：免审批。
//     · 可信根内普通文件：免审批；命中敏感路径仍需审批。
//     · 会话目录与可信根之外（含主目录外）任意普通文件：首次调用先审批，批准
//     前不读不写。
//     · IDENTITY.md / SOUL.md：无论位置，写入/编辑前展示 diff 并审批；write_file
//     内容与现有文件完全相同时直接返回，不打扰用户。
//     · USER.md / MEMORY.md：文件工具拒绝修改，只能走 memory 工具。
//     · 写操作同样要求 path 为绝对路径。
//   - 敏感路径判定（isSensitiveReadPath）：
//     · 数据根目录（paths.RootDir，应用数据目录）内任意路径；
//     · 任意位置的敏感文件名（.netrc、.npmrc、.pypirc、.git-credentials、
//     *history、.htpasswd、id_rsa/id_dsa/id_ecdsa/id_ed25519）、.env / .env.*
//     以及敏感后缀（.pem、.key、.p12、.pfx、.jks、.kdbx、.keystore、.ppk、
//     .gpg）；
//     · 主目录内相对路径命中敏感目录（.ssh、.gnupg、.aws、.azure、.kube、
//     .docker、.myark、.password-store、.config/{gcloud,gh,op,1password}、
//     .local/share/keyrings、Library 下的钥匙串/Cookie/Safari/邮件/信息以及
//     Chrome/Firefox/Brave/Edge/Arc/1Password/Bitwarden 等应用数据）。
//
// 二、命令工具（run_command）
//
// cwd 选填：省略或空白时用当前会话目录；显式给出时必须是绝对路径且目录存在，
// 可以位于任意位置（含主目录外）。以下任一情况先审批，批准前不启动进程：
//
//   - cwd 位于当前会话目录与可信根之外（含主目录外）；
//   - 命令包含高风险操作（domain.CommandApprovalReason）：删除类命令
//     （rm/rmdir/unlink/shred/srm/truncate）、动态脚本执行（eval、sh/bash/zsh/dash/
//     ksh/fish -c）、xargs 接删除类命令、find -delete 或 -exec/-execdir/-ok/-okdir
//     删除、git clean/rm/reset --hard，以及引号未闭合、命令替换 $(...)、反引号
//     等无法可靠解析的结构；
//   - 命令静态扫描到会话目录与可信根之外的路径或敏感路径（commandPathApprovalReasons）：
//     绝对路径、~/、$HOME/、带目录的相对路径、通配符前缀、重定向目标（>、<、
//     2> 等）、cd/pushd 目标（无目标回到主目录、cd - 无法解析、cd 相对路径逃出
//     会话目录与可信根），以及含无法静态解析的变量路径（如 $SECRET/file）；/dev/null
//     忽略。会话目录与可信根内的普通路径不触发；cwd 已在会话与可信根外时，cwd
//     内的路径也不重复提示；但敏感路径即使位于会话目录或可信根内也会触发。
//
// 命令审批说明包含“审批原因”列表；审批约束按 command 精确绑定，命令效果与
// 目录相关（!domain.CommandCwdIsIrrelevant）时再绑定规范化后的 cwd。
//
// 三、其他工具与通用机制
//
//   - memory：add / replace / remove 每次都展示 diff 并审批。
//   - generate_image：显式 path 在会话目录外且不在可信根内（或位于可信根内的
//     敏感路径）时审批；省略 path 写入会话目录。
//   - 无需审批：照片检索（query_photos_*）、导入任务管理（*_import_task），以及
//     上述条件未命中的文件读写、检索与命令。
//   - 受保护的控制面文件（审批策略、运行策略、MCP 配置与凭据、追踪凭据、主
//     数据库）属于硬拒绝：文件工具先经 rejectProtectedTarget，run_command 经
//     CheckProtectedCommand 拒绝，不进入审批。
//   - 所有条件性审批都经 checkApproval（或路径专用的 approvePathAccess）交给
//     approval.Guard 评估：Deny 规则优先拒绝，命中 Allow 规则直接放行，其余按 Ask
//     发起确认；用户批准（once/session/always）后才继续执行。session/always 规则
//     必须带参数约束落盘，只对同一规范化参数生效。外层 ManagedTool 还会对所有工具
//     （含 MCP）预检 Deny 规则。
//   - approvePathAccess 绑定规范化后的路径作为约束；pending=true 表示审批已发出，
//     调用方应立即返回等待重放。
func approvePathAccess(
	ctx adkagent.Context,
	guard *approval.Guard,
	toolName string,
	path string,
	action string,
) (pending bool, err error) {
	_, pending, err = checkApproval(ctx, guard, toolName,
		map[string]any{"path": path},
		fmt.Sprintf("%s：%s", action, path),
		map[string]any{"path": path},
		&approval.Constraints{ArgExact: map[string]any{"path": path}},
	)
	return pending, err
}

// checkApproval 是内置工具统一的审批入口：所有条件性审批都交由 Guard 评估，
// 在确认请求中补齐 once/session/always 选项，并在用户决定后按 constraints
// 记录带参数约束的规则。
//
// args 应传入规范化后的调用参数（例如解析成绝对路径的 cwd/path），Guard 用
// 它匹配规则，并在恢复阶段由工具重新构造同一条约束；工具执行仍使用原始入参。
// pending=true 表示审批已发出，调用方必须立刻返回，等待 ADK 用同样的参数重试。
// constraints 为 nil 时 session/always 决策会被 Guard 拒绝落盘（fail-closed）。
func checkApproval(
	ctx adkagent.Context,
	guard *approval.Guard,
	toolName string,
	args any,
	hint string,
	payload map[string]any,
	constraints *approval.Constraints,
) (approved, pending bool, err error) {
	if guard == nil {
		return false, false, errors.New("ark/tools: 审批守卫未初始化")
	}
	opts := []approval.CheckOption{
		approval.WithHint(hint),
		approval.WithPayload(payload),
	}
	if constraints != nil {
		opts = append(opts, approval.WithConstraints(constraints))
	}
	err = approval.CheckApproval(ctx, guard, toolName, args, opts...)
	switch {
	case err == nil:
		return true, false, nil
	case errors.Is(err, adktool.ErrConfirmationRequired):
		return false, true, nil
	default:
		return false, false, err
	}
}
