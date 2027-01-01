package tools

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"google.golang.org/adk/v2/agent"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/service"
)

// ---------- 目录与文本检索 ----------

type ListDirectoryArgs struct {
	DisplayArgs
	Path          string `json:"path,omitempty"`
	IncludeHidden bool   `json:"include_hidden,omitempty"`
}

type DirectoryEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size,omitempty"`
}

type ListDirectoryResult struct {
	Path      string           `json:"path"`
	Entries   []DirectoryEntry `json:"entries"`
	Count     int              `json:"count"`
	Truncated bool             `json:"truncated,omitempty"`
}

type GlobFilesArgs struct {
	DisplayArgs
	Path          string `json:"path,omitempty"`
	Pattern       string `json:"pattern"`
	IncludeHidden bool   `json:"include_hidden,omitempty"`
	MaxResults    int    `json:"max_results,omitempty"`
}

type GlobFilesResult struct {
	Path      string   `json:"path"`
	Pattern   string   `json:"pattern"`
	Paths     []string `json:"paths"`
	Count     int      `json:"count"`
	Truncated bool     `json:"truncated,omitempty"`
}

type GrepFilesArgs struct {
	DisplayArgs
	Path          string `json:"path,omitempty"`
	Pattern       string `json:"pattern"`
	Glob          string `json:"glob,omitempty"`
	IgnoreCase    bool   `json:"ignore_case,omitempty"`
	Literal       bool   `json:"literal,omitempty"`
	IncludeHidden bool   `json:"include_hidden,omitempty"`
	MaxResults    int    `json:"max_results,omitempty"`
}

type GrepMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type GrepFilesResult struct {
	Path          string      `json:"path"`
	Pattern       string      `json:"pattern"`
	Matches       []GrepMatch `json:"matches"`
	Count         int         `json:"count"`
	FilesSearched int         `json:"files_searched"`
	Truncated     bool        `json:"truncated,omitempty"`
}

const (
	// 单次递归检索的遍历上限，避免在主目录里失控。
	maxSearchEntries   = 4000
	maxSearchFiles     = 2000
	maxSearchFileBytes = 1 << 20
	maxSearchLineRunes = 240

	defaultSearchResults = 50
	maxGrepResults       = 100
	defaultGlobResults   = 100
	maxGlobResults       = 200
	maxDirectoryEntries  = 200
)

var errSearchLimit = errors.New("ark/tools: 检索达到上限")

// searchSkippedDirs 参考 core-agent / ripgrep 的默认排除集：这些目录即使
// include_hidden=true 也不遍历，避免仓库元数据与依赖目录拖慢或污染检索。
var searchSkippedDirs = map[string]bool{
	".git": true, ".svn": true, ".hg": true, ".cache": true,
	"node_modules": true, "vendor": true,
}

// resolveSearchPath 解析检索起点：省略 path 时默认当前会话目录；显式给出时
// 必须是绝对路径。会话目录内免审批；会话目录外普通路径免审批，只有命中敏感
// 目录/敏感文件（isSensitiveReadPath）才先请求用户批准。allowFile 为 true 时
// 允许 path 指向单个普通文件（grep 单文件模式）。完整审批规则见 approval.go。
// 返回 pending=true 表示审批已发出，调用方应返回空结果等待重放。
func (t *fileTools) resolveSearchPath(
	ctx agent.Context,
	toolName, raw, action string,
	allowFile bool,
) (root string, pending bool, err error) {
	files := t.files
	if files == nil {
		return "", false, service.ErrNotImplemented
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		dir, err := files.SessionDir(ctx.SessionID())
		if err != nil {
			return "", false, err
		}
		return canonicalReadPath(dir), false, nil
	}
	if !filepath.IsAbs(raw) {
		return "", false, fmt.Errorf("%w：path 必须是绝对路径：%s", ErrInvalidArgs, raw)
	}
	resolved, err := files.ResolveUserFilePath(ctx.SessionID(), raw)
	if err != nil {
		return "", false, err
	}
	needsApproval := !resolved.InSession && isSensitiveReadPath(resolved.Path, t.paths.RootDir)
	info, err := os.Stat(resolved.Path)
	if err != nil {
		return "", false, fmt.Errorf("ark/tools: 检索路径不可用：%w", err)
	}
	if info.IsDir() {
		if needsApproval {
			pending, err := approvePathAccess(ctx, t.guard, toolName, resolved.Path, action)
			if err != nil {
				return "", false, err
			}
			if pending {
				return resolved.Path, true, nil
			}
		}
		return resolved.Path, false, nil
	}
	if !allowFile || !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("%w：path 必须是目录：%s", ErrInvalidArgs, resolved.Path)
	}
	if needsApproval {
		pending, err := approvePathAccess(ctx, t.guard, toolName, resolved.Path, action)
		if err != nil {
			return "", false, err
		}
		if pending {
			return resolved.Path, true, nil
		}
	}
	return resolved.Path, false, nil
}

// searchEntryAllowed 报告遍历中的条目是否因排除目录、隐藏或敏感策略需要跳过。
// 调用方对目录返回 filepath.SkipDir，对文件只返回 nil。
func (t *fileTools) searchEntryAllowed(name, fullPath string, isDir, includeHidden bool) bool {
	if isDir && searchSkippedDirs[name] {
		return true
	}
	if !includeHidden && strings.HasPrefix(name, ".") {
		return true
	}
	return isSensitiveReadPath(fullPath, t.paths.RootDir)
}

// ListDirectory 列出指定目录的直接子项，目录排在文件前，按名称排序。
func (t *fileTools) ListDirectory(ctx agent.Context, args ListDirectoryArgs) (ListDirectoryResult, error) {
	root, pending, err := t.resolveSearchPath(ctx, domain.ToolListDirectory, args.Path, "读取敏感路径", false)
	if err != nil {
		return ListDirectoryResult{}, err
	}
	if pending {
		return ListDirectoryResult{Path: root}, nil
	}
	items, err := os.ReadDir(root)
	if err != nil {
		return ListDirectoryResult{}, fmt.Errorf("ark/tools: 读取目录失败：%w", err)
	}
	entries := make([]DirectoryEntry, 0, len(items))
	for _, item := range items {
		if ctx.Err() != nil {
			return ListDirectoryResult{}, ctx.Err()
		}
		info, err := item.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return ListDirectoryResult{}, fmt.Errorf("ark/tools: 读取目录项失败：%w", err)
		}
		fullPath := filepath.Join(root, item.Name())
		if t.searchEntryAllowed(item.Name(), fullPath, info.IsDir(), args.IncludeHidden) ||
			info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() && !info.IsDir() {
			continue
		}
		entry := DirectoryEntry{Name: item.Name(), Path: fullPath, IsDir: info.IsDir()}
		if !entry.IsDir {
			entry.Size = info.Size()
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return entries[i].Name < entries[j].Name
	})
	truncated := len(entries) > maxDirectoryEntries
	if truncated {
		entries = entries[:maxDirectoryEntries]
	}
	return ListDirectoryResult{Path: root, Entries: entries, Count: len(entries), Truncated: truncated}, nil
}

// GlobFiles 按文件名模式递归查找文件。pattern 不含 "/" 时匹配文件名，
// 含 "/" 时匹配相对检索根目录的路径，支持 "**" 匹配任意层级目录。
func (t *fileTools) GlobFiles(ctx agent.Context, args GlobFilesArgs) (GlobFilesResult, error) {
	pattern, err := normalizeGlobPattern(args.Pattern)
	if err != nil {
		return GlobFilesResult{}, err
	}
	limit, err := clampSearchLimit(args.MaxResults, defaultGlobResults, maxGlobResults)
	if err != nil {
		return GlobFilesResult{}, err
	}
	root, pending, err := t.resolveSearchPath(ctx, domain.ToolGlob, args.Path, "读取敏感路径并查找文件", false)
	if err != nil {
		return GlobFilesResult{}, err
	}
	if pending {
		return GlobFilesResult{Path: root, Pattern: pattern, Paths: []string{}}, nil
	}
	paths := make([]string, 0)
	truncated := false
	walkErr := t.walkSearchFiles(ctx, root, args.IncludeHidden, func(p string) error {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		if !matchSearchGlob(pattern, filepath.ToSlash(rel)) {
			return nil
		}
		if len(paths) >= limit {
			truncated = true
			return errSearchLimit
		}
		paths = append(paths, p)
		return nil
	})
	if walkErr != nil {
		return GlobFilesResult{}, walkErr
	}
	return GlobFilesResult{Path: root, Pattern: pattern, Paths: paths, Count: len(paths), Truncated: truncated}, nil
}

// GrepFiles 在检索路径内按正则或字面量逐行查找文本，只读取 UTF-8 文本文件，
// 跳过二进制、超过上限的文件与敏感/隐藏路径；path 指向单个文件时只检索该文件。
func (t *fileTools) GrepFiles(ctx agent.Context, args GrepFilesArgs) (GrepFilesResult, error) {
	pattern := strings.TrimSpace(args.Pattern)
	if pattern == "" || strings.ContainsRune(pattern, 0) {
		return GrepFilesResult{}, fmt.Errorf("%w：pattern 不能为空", ErrInvalidArgs)
	}
	var fileGlob string
	var err error
	if strings.TrimSpace(args.Glob) != "" {
		fileGlob, err = normalizeGlobPattern(args.Glob)
		if err != nil {
			return GrepFilesResult{}, err
		}
	}
	limit, err := clampSearchLimit(args.MaxResults, defaultSearchResults, maxGrepResults)
	if err != nil {
		return GrepFilesResult{}, err
	}
	var re *regexp.Regexp
	if !args.Literal {
		expr := pattern
		if args.IgnoreCase {
			expr = "(?i:" + expr + ")"
		}
		re, err = regexp.Compile(expr)
		if err != nil {
			return GrepFilesResult{}, fmt.Errorf("%w：正则不合法：%v", ErrInvalidArgs, err)
		}
	}
	root, pending, err := t.resolveSearchPath(ctx, domain.ToolGrep, args.Path, "读取敏感路径并检索内容", true)
	if err != nil {
		return GrepFilesResult{}, err
	}
	if pending {
		return GrepFilesResult{Path: root, Pattern: pattern, Matches: []GrepMatch{}}, nil
	}
	needle := pattern
	if args.Literal && args.IgnoreCase {
		needle = strings.ToLower(pattern)
	}

	matches := make([]GrepMatch, 0)
	filesSearched := 0
	truncated := false
	// scanFile 返回是否还有未展示的命中；errSearchLimit 表示已达到结果上限。
	scanFile := func(p string) (bool, error) {
		data, err := readSearchTextFile(p)
		if err != nil {
			// 二进制与隐藏/敏感文件本就不在检索范围，不算结果截断；
			// 超过大小上限的文本文件可能含命中，需要标记截断。
			if errors.Is(err, errSearchFileTooLarge) {
				return true, nil
			}
			if errors.Is(err, errSearchBinaryFile) || errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			return false, err
		}
		filesSearched++
		for i, line := range strings.Split(string(data), "\n") {
			if args.Literal {
				haystack := line
				if args.IgnoreCase {
					haystack = strings.ToLower(haystack)
				}
				if !strings.Contains(haystack, needle) {
					continue
				}
			} else if !re.MatchString(line) {
				continue
			}
			if len(matches) >= limit {
				return true, errSearchLimit
			}
			matches = append(matches, GrepMatch{
				Path: p,
				Line: i + 1,
				Text: clipMatchLine(strings.TrimRight(line, " \t\r")),
			})
		}
		return false, nil
	}

	info, err := os.Lstat(root)
	if err != nil {
		return GrepFilesResult{}, fmt.Errorf("ark/tools: 检索路径不可用：%w", err)
	}
	if !info.IsDir() {
		clipped, err := scanFile(root)
		return GrepFilesResult{
			Path: root, Pattern: pattern, Matches: matches,
			Count: len(matches), FilesSearched: filesSearched, Truncated: clipped,
		}, err
	}

	walkErr := t.walkSearchFiles(ctx, root, args.IncludeHidden, func(p string) error {
		if fileGlob != "" {
			rel, err := filepath.Rel(root, p)
			if err != nil || !matchSearchGlob(fileGlob, filepath.ToSlash(rel)) {
				return nil
			}
		}
		clipped, err := scanFile(p)
		if clipped {
			truncated = true
		}
		return err
	})
	if walkErr != nil {
		return GrepFilesResult{}, walkErr
	}
	return GrepFilesResult{
		Path: root, Pattern: pattern, Matches: matches,
		Count: len(matches), FilesSearched: filesSearched, Truncated: truncated,
	}, nil
}

var (
	errSearchFileTooLarge = errors.New("ark/tools: 文件超过检索大小上限")
	errSearchBinaryFile   = errors.New("ark/tools: 跳过二进制文件")
)

func readSearchTextFile(p string) ([]byte, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSearchFileBytes {
		return nil, errSearchFileTooLarge
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, errSearchBinaryFile
	}
	return data, nil
}

func clampSearchLimit(raw, def, cap int) (int, error) {
	if raw < 0 {
		return 0, fmt.Errorf("%w：max_results 不能为负", ErrInvalidArgs)
	}
	if raw == 0 {
		return def, nil
	}
	if raw > cap {
		return cap, nil
	}
	return raw, nil
}

func normalizeGlobPattern(raw string) (string, error) {
	pattern := filepath.ToSlash(strings.TrimSpace(raw))
	pattern = strings.TrimPrefix(pattern, "./")
	if pattern == "" || strings.ContainsRune(pattern, 0) {
		return "", fmt.Errorf("%w：pattern 不能为空", ErrInvalidArgs)
	}
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return "", fmt.Errorf("%w：glob pattern 不合法：%s", ErrInvalidArgs, raw)
		}
	}
	return pattern, nil
}

func matchSearchGlob(pattern, rel string) bool {
	if !strings.Contains(pattern, "/") {
		ok, err := path.Match(pattern, path.Base(rel))
		return err == nil && ok
	}
	return matchGlobSegments(strings.Split(pattern, "/"), strings.Split(rel, "/"))
}

func matchGlobSegments(pattern, segments []string) bool {
	if len(pattern) == 0 {
		return len(segments) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(segments); i++ {
			if matchGlobSegments(pattern[1:], segments[i:]) {
				return true
			}
		}
		return false
	}
	if len(segments) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], segments[0])
	if err != nil || !ok {
		return false
	}
	return matchGlobSegments(pattern[1:], segments[1:])
}

func clipMatchLine(line string) string {
	runes := []rune(line)
	if len(runes) > maxSearchLineRunes {
		return string(runes[:maxSearchLineRunes]) + "…"
	}
	return line
}

// walkSearchFiles 按字典序递归遍历 root 下的普通文件，跳过符号链接、隐藏项、
// 敏感路径与非常规文件；visit 返回 errSearchLimit 或达到遍历上限时提前结束。
func (t *fileTools) walkSearchFiles(ctx agent.Context, root string, includeHidden bool, visit func(string) error) error {
	entries := 0
	files := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p != root && errors.Is(walkErr, fs.ErrPermission) {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == root {
			return nil
		}
		if t.searchEntryAllowed(d.Name(), p, d.IsDir(), includeHidden) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			entries++
			if entries > maxSearchEntries {
				return errSearchLimit
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		entries++
		files++
		if entries > maxSearchEntries || files > maxSearchFiles {
			return errSearchLimit
		}
		return visit(p)
	})
	if errors.Is(err, errSearchLimit) {
		return nil
	}
	return err
}
