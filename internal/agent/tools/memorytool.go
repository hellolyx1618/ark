package tools

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"google.golang.org/adk/v2/agent"

	"ark/internal/contextfiles"
)

// MemoryArgs 是 memory 工具的入参。target 默认 memory；old_text 是定位条目的唯一原文片段。
type MemoryArgs struct {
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

// Memory 是长期记忆与用户档案的专用写入工具。
//
// 它只做 add / replace / remove，操作对象是 contextfiles.Store 里的 MEMORY.md 或
// USER.md。replace/remove 用 old_text 在目标文件里定位唯一一条顶层 Markdown
// 列表项，并整条替换/删除；写回仍走 contextfiles.Store 的字符上限与原子替换。
func (t *Tools) Memory(_ agent.Context, args MemoryArgs) (MemoryResult, error) {
	if t == nil || t.contextFiles == nil {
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
	content, err := t.contextFiles.Read(file)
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
		next = content[:entry.start] + block + content[entry.end:]
	case "remove":
		entry, err := findMemoryEntry(content, args.OldText)
		if err != nil {
			return MemoryResult{}, err
		}
		next = removeMemoryEntry(content, entry)
	default:
		return MemoryResult{}, fmt.Errorf("%w：action 只能是 add、replace 或 remove", ErrInvalidArgs)
	}
	if err := t.contextFiles.Write(file, next); err != nil {
		if errors.Is(err, contextfiles.ErrTooLong) {
			return MemoryResult{}, fmt.Errorf("%w。当前 %d / %d 字符；请先用 replace 或 remove 整合，再 add", err, utf8.RuneCountInString(content), limit)
		}
		return MemoryResult{}, err
	}
	return MemoryResult{
		Target: target, Action: action, Used: utf8.RuneCountInString(next), Limit: limit,
		Message: "已写入 " + string(file),
	}, nil
}

type memoryEntry struct {
	start int // 条目首个字节（顶层列表标记）
	end   int // 条目最后一行内容的末尾，不含行尾换行
}

// memoryEntries 找出 content 里的顶层 Markdown 列表项。一个条目包含它的缩进
// 子项和续行；条目之间可以有空行。标题和普通段落不属于可替换的条目。
func memoryEntries(content string) []memoryEntry {
	type line struct {
		start, end int
		text       string
	}
	var lines []line
	for pos := 0; pos < len(content); {
		nl := strings.IndexByte(content[pos:], '\n')
		end := len(content)
		if nl >= 0 {
			end = pos + nl + 1
		}
		textEnd := end
		if nl >= 0 {
			textEnd--
			if textEnd > pos && content[textEnd-1] == '\r' {
				textEnd--
			}
		}
		lines = append(lines, line{start: pos, end: textEnd, text: content[pos:textEnd]})
		pos = end
	}
	var entries []memoryEntry
	for i := 0; i < len(lines); i++ {
		if !topLevelListLine(lines[i].text) {
			continue
		}
		entry := memoryEntry{start: lines[i].start, end: lines[i].end}
		for j := i + 1; j < len(lines); j++ {
			text := lines[j].text
			if strings.TrimSpace(text) == "" {
				continue
			}
			if strings.HasPrefix(text, " ") || strings.HasPrefix(text, "\t") {
				entry.end = lines[j].end
				continue
			}
			break
		}
		entries = append(entries, entry)
	}
	return entries
}

func topLevelListLine(line string) bool {
	if line == "" || line[0] == ' ' || line[0] == '\t' {
		return false
	}
	if len(line) >= 2 && strings.ContainsRune("-*+", rune(line[0])) && (line[1] == ' ' || line[1] == '\t') {
		return true
	}
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	return digits > 0 && digits+1 < len(line) && (line[digits] == '.' || line[digits] == ')') &&
		(line[digits+1] == ' ' || line[digits+1] == '\t')
}

// normalizeMemoryEntry 要求 content 是一条完整的顶层 Markdown 列表项，避免
// replace/add 之后留下无法再被 remove/replace 定位的散段。
func normalizeMemoryEntry(content string) (string, error) {
	block := strings.TrimSpace(content)
	if block == "" {
		return "", fmt.Errorf("%w：content 不能为空", ErrInvalidArgs)
	}
	entries := memoryEntries(block)
	if len(entries) != 1 || entries[0].start != 0 || entries[0].end != len(block) {
		return "", fmt.Errorf("%w：content 必须是一条顶层 Markdown 列表项（以“- ”开头，续行缩进）", ErrInvalidArgs)
	}
	return block, nil
}

// findMemoryEntry 用 old_text 的唯一一次出现定位一条顶层列表项。old_text 不必
// 是完整条目，但必须全文唯一且只落在一条里；replace/remove 操作的是整条。
func findMemoryEntry(content, oldText string) (memoryEntry, error) {
	if oldText == "" {
		return memoryEntry{}, fmt.Errorf("%w：old_text 不能为空", ErrInvalidArgs)
	}
	if strings.Count(content, oldText) == 0 {
		return memoryEntry{}, fmt.Errorf("%w：old_text 没有命中任何内容；先看当前快照或用更有辨识度的片段", ErrInvalidArgs)
	}
	if strings.Count(content, oldText) > 1 {
		return memoryEntry{}, fmt.Errorf("%w：old_text 命中多处；请给出只属于一条的片段", ErrInvalidArgs)
	}
	start := strings.Index(content, oldText)
	for _, entry := range memoryEntries(content) {
		if start >= entry.start && start+len(oldText) <= entry.end {
			return entry, nil
		}
	}
	return memoryEntry{}, fmt.Errorf("%w：old_text 不在顶层 Markdown 列表项中；只能定位列表条目", ErrInvalidArgs)
}

func removeMemoryEntry(content string, entry memoryEntry) string {
	left := strings.TrimRight(content[:entry.start], "\r\n")
	right := strings.TrimLeft(content[entry.end:], "\r\n")
	next := left + right
	if left != "" && right != "" {
		next = left + "\n\n" + right
	}
	if strings.HasSuffix(content, "\n") && next != "" && !strings.HasSuffix(next, "\n") {
		next += "\n"
	}
	return next
}
