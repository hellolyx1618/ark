package contextfiles

import "strings"

// MemoryEntry 是 MEMORY.md 中一条顶层 Markdown 列表项的字节区间。
// Start 是行首列表标记的位置；End 是条目最后一行内容的末尾（不含行尾换行）。
type MemoryEntry struct {
	Start int
	End   int
}

// MemoryEntries 找出 content 里的顶层 Markdown 列表项。一个条目包含它的缩进
// 子项和续行；条目之间可以有空行。标题和普通段落不属于条目。UI 条目计数与
// Agent 的 memory 工具共用这个定义。
func MemoryEntries(content string) []MemoryEntry {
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
	var entries []MemoryEntry
	for i := 0; i < len(lines); i++ {
		if !topLevelListLine(lines[i].text) {
			continue
		}
		entry := MemoryEntry{Start: lines[i].start, End: lines[i].end}
		for j := i + 1; j < len(lines); j++ {
			text := lines[j].text
			if strings.TrimSpace(text) == "" {
				continue
			}
			if strings.HasPrefix(text, " ") || strings.HasPrefix(text, "\t") {
				entry.End = lines[j].end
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
