package tools

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/contextfiles"

	"github.com/hellolyx1618/ark/internal/domain"
)

// MemoryArgs 是 memory 工具的入参。target 默认 memory；old_text 是定位条目的唯一原文片段。
type MemoryArgs struct {
	DisplayArgs
	Action  string `json:"action"`
	Target  string `json:"target,omitempty"`
	OldText string `json:"old_text,omitempty"`
	Content string `json:"content,omitempty"`
}

// MemoryResult 告诉 Agent 本次写入后的用量。超限会返回错误而不是自动截断或摘要。
type MemoryResult struct {
	Target  string `json:"target"`
	Action  string `json:"action"`
	Used    int    `json:"used"`
	Limit   int    `json:"limit"`
	Message string `json:"message,omitempty"`
}

type memoryTools struct {
	personal PersonalFiles
	guard    *approval.Guard
}

// Memory 是长期记忆与用户档案的专用写入工具。
//
// 它只做 add / replace / remove，操作对象是 contextfiles.Store 里的 MEMORY.md 或
// USER.md。replace/remove 用 old_text 在目标文件里定位唯一一条顶层 Markdown
// 列表项，并整条替换/删除；写回仍走 contextfiles.Store 的字符上限与原子替换。
// 每次写盘前展示修改前后 diff 并请求用户批准；批准前不写盘。
func (t *memoryTools) Memory(ctx agent.Context, args MemoryArgs) (MemoryResult, error) {
	if t == nil || t.personal == nil {
		return MemoryResult{}, ErrNotImplemented
	}
	target := strings.ToLower(strings.TrimSpace(args.Target))
	if target == "" {
		target = "memory"
	}
	var file contextfiles.File
	var limit int
	switch target {
	case "memory":
		file, limit = contextfiles.Memory, contextfiles.MemoryLimit
	case "user":
		file, limit = contextfiles.User, contextfiles.UserLimit
	default:
		return MemoryResult{}, fmt.Errorf("%w：target 只能是 memory 或 user", ErrInvalidArgs)
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	content, err := t.personal.Read(file)
	if err != nil {
		return MemoryResult{}, err
	}
	next := content
	switch action {
	case "add":
		block, err := normalizeMemoryEntry(args.Content)
		if err != nil {
			return MemoryResult{}, err
		}
		if strings.Contains(content, block) {
			return MemoryResult{}, fmt.Errorf("这条内容已经存在，不需要重复添加")
		}
		if strings.TrimSpace(content) == "" {
			next = block + "\n"
		} else {
			next = strings.TrimRight(content, "\n") + "\n\n" + block + "\n"
		}
	case "replace":
		block, err := normalizeMemoryEntry(args.Content)
		if err != nil {
			return MemoryResult{}, err
		}
		entry, err := findMemoryEntry(content, args.OldText)
		if err != nil {
			return MemoryResult{}, err
		}
		next = content[:entry.Start] + block + content[entry.End:]
	case "remove":
		entry, err := findMemoryEntry(content, args.OldText)
		if err != nil {
			return MemoryResult{}, err
		}
		next = removeMemoryEntry(content, entry)
	default:
		return MemoryResult{}, fmt.Errorf("%w：action 只能是 add、replace 或 remove", ErrInvalidArgs)
	}
	if utf8.RuneCountInString(next) > limit {
		return MemoryResult{}, memoryTooLongError(file, content, limit, nil)
	}
	diff := buildFileDiff(t.personal.Path(file), content, next)
	note := memoryApprovalNote(action, file)
	approved, pending, err := checkApproval(ctx, t.guard, domain.ToolMemory,
		map[string]any{"action": action, "target": target, "old_text": args.OldText, "content": args.Content},
		note+"\n\n"+approvalDiffText(content, next),
		map[string]any{
			"kind":   domain.ApprovalKindFileDiff,
			"path":   t.personal.Path(file),
			"file":   string(file),
			"target": target,
			"action": action,
			"note":   note,
			"diff":   diff,
		},
		&approval.Constraints{ArgExact: map[string]any{"target": target, "action": action}},
	)
	if err != nil {
		return MemoryResult{}, err
	}
	if pending {
		return MemoryResult{
			Target: target, Action: action, Used: utf8.RuneCountInString(content), Limit: limit,
		}, nil
	}
	if !approved {
		return MemoryResult{}, fmt.Errorf("ark/tools: 用户拒绝了记忆写入：%s", file)
	}
	if err := t.personal.Write(file, next); err != nil {
		if errors.Is(err, contextfiles.ErrTooLong) {
			return MemoryResult{}, memoryTooLongError(file, content, limit, err)
		}
		return MemoryResult{}, err
	}
	recordFileDiff(ctx, diff)
	return MemoryResult{
		Target: target, Action: action, Used: utf8.RuneCountInString(next), Limit: limit,
		Message: "已写入 " + string(file),
	}, nil
}

func memoryTooLongError(file contextfiles.File, content string, limit int, cause error) error {
	if cause == nil {
		cause = contextfiles.ErrTooLong
	}
	return newToolError(
		CodeInvalidArgument,
		false,
		fmt.Sprintf("%s 超出上限：当前 %d / %d 字符。", file, utf8.RuneCountInString(content), limit),
		fmt.Sprintf("先从 %s 删除或合并旧条目，再重新 add；不要原样重试。", file),
		cause,
	)
}

// memoryApprovalNote 是 memory 写入审批卡片的说明文字。
func memoryApprovalNote(action string, file contextfiles.File) string {
	label := "长期记忆"
	if file == contextfiles.User {
		label = "用户档案"
	}
	verb := "更新"
	switch action {
	case "add":
		verb = "新增一条"
	case "replace":
		verb = "修改一条"
	case "remove":
		verb = "删除一条"
	}
	return fmt.Sprintf("将%s%s（%s）。这会改变 Agent 之后会话中的记忆。", verb, label, file)
}

// normalizeMemoryEntry 要求 content 是一条完整的顶层 Markdown 列表项，避免
// replace/add 之后留下无法再被 remove/replace 定位的散段。
func normalizeMemoryEntry(content string) (string, error) {
	block := strings.TrimSpace(content)
	if block == "" {
		return "", fmt.Errorf("%w：content 不能为空", ErrInvalidArgs)
	}
	entries := contextfiles.MemoryEntries(block)
	if len(entries) != 1 || entries[0].Start != 0 || entries[0].End != len(block) {
		return "", fmt.Errorf("%w：content 必须是一条顶层 Markdown 列表项（以“- ”开头，续行缩进）", ErrInvalidArgs)
	}
	return block, nil
}

// findMemoryEntry 用 old_text 的唯一一次出现定位一条顶层列表项。old_text 不必
// 是完整条目，但必须全文唯一且只落在一条里；replace/remove 操作的是整条。
func findMemoryEntry(content, oldText string) (contextfiles.MemoryEntry, error) {
	if oldText == "" {
		return contextfiles.MemoryEntry{}, fmt.Errorf("%w：old_text 不能为空", ErrInvalidArgs)
	}
	if strings.Count(content, oldText) == 0 {
		return contextfiles.MemoryEntry{}, fmt.Errorf("%w：old_text 没有命中任何内容；先看当前快照或用更有辨识度的片段", ErrInvalidArgs)
	}
	if strings.Count(content, oldText) > 1 {
		return contextfiles.MemoryEntry{}, fmt.Errorf("%w：old_text 命中多处；请给出只属于一条的片段", ErrInvalidArgs)
	}
	start := strings.Index(content, oldText)
	for _, entry := range contextfiles.MemoryEntries(content) {
		if start >= entry.Start && start+len(oldText) <= entry.End {
			return entry, nil
		}
	}
	return contextfiles.MemoryEntry{}, fmt.Errorf("%w：old_text 不在顶层 Markdown 列表项中；只能定位列表条目", ErrInvalidArgs)
}

func removeMemoryEntry(content string, entry contextfiles.MemoryEntry) string {
	left := strings.TrimRight(content[:entry.Start], "\r\n")
	right := strings.TrimLeft(content[entry.End:], "\r\n")
	next := left + right
	if left != "" && right != "" {
		next = left + "\n\n" + right
	}
	if strings.HasSuffix(content, "\n") && next != "" && !strings.HasSuffix(next, "\n") {
		next += "\n"
	}
	return next
}

func MemoryTools(deps MemoryDeps) Group {
	if deps.Personal == nil {
		return NewGroup()
	}
	t := &memoryTools{personal: deps.Personal, guard: deps.Approval}
	b := newGroupBuilder(deps.Approval, deps.Policy)
	b.addFunc(functiontool.Config{
		Name:        domain.ToolMemory,
		Description: "维护长期记忆和用户档案。每个条目是一条顶层 Markdown 列表项（含缩进子项，以“- ”开头）。action：add 追加；replace 用 old_text 全文唯一匹配定位一条，再整条替换为 content；remove 定位后删除整条。add 和 replace 的 content 必须是完整的单条顶层列表项；old_text 只需全文唯一且落在这条内。target 默认 memory（MEMORY.md），也可 user（USER.md）。文件有严格字符上限，超限会报错，不会自动截断或摘要；满了先 replace/remove 整合。只有用户明确要求“记住 / 修改 / 忘记”时才修改，不要主动写入。写入前展示 diff 并请求用户批准，批准前不会写入。",
	}, t.Memory, writeMeta())
	return b.group()
}
