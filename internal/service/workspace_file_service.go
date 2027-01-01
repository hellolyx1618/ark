package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/hellolyx1618/ark/internal/domain"
	"github.com/hellolyx1618/ark/internal/store"
	"github.com/hellolyx1618/ark/internal/utils"
)

// errOutsideSessionDir 表示路径不在当前会话目录内，供文件工具判断能否回退到主目录规则。
var errOutsideSessionDir = errors.New("ark/service: 路径不在当前会话目录内")

const (
	// DefaultReadLines 是 read_file 未指定 limit 时返回的最大行数。
	DefaultReadLines = 500
	// MaxReadLines 是 read_file 单次返回的最大行数。
	MaxReadLines = 2000
	// DefaultReadBytes 是 read_file 单次返回内容的字节上限；行数未满但字节超限时提前截断。
	DefaultReadBytes = 32 << 10
	// MaxReadLineRunes 是单行返回的最大字符数；超长行会被截断并留下标注。
	MaxReadLineRunes = 2000
)

// readLineTruncatedSuffix 是超长行截断后追加的标注，提醒模型这一行并不完整。
const readLineTruncatedSuffix = " …（本行过长，已截断）"

// 按行读取文本时会返回给模型的稳定错误，供工具层映射成参数错误或原样说明。
var (
	// ErrReadStartLineOutOfRange 表示 start_line 超出文件总行数。
	ErrReadStartLineOutOfRange = errors.New("ark/service: start_line 超出文件范围")
	// ErrReadBinaryFile 表示文件包含 NUL，不是可读的文本。
	ErrReadBinaryFile = errors.New("ark/service: 二进制文件不支持读取")
	// ErrReadInvalidUTF8 表示文件内容不是有效的 UTF-8 文本。
	ErrReadInvalidUTF8 = errors.New("ark/service: 文件不是有效的 UTF-8 文本")
)

// WorkspaceFileService 负责用户可见文件的读写与复制；会话内文件以工作区目录为边界。
type WorkspaceFileService struct {
	workspaces *store.WorkspaceStore
	files      *store.SessionFileStore
}

// NewWorkspaceFileService 创建文件服务。st 提供会话工作区映射。
func NewWorkspaceFileService(st *store.Store) *WorkspaceFileService {
	return &WorkspaceFileService{workspaces: st.Workspaces, files: st.SessionFiles}
}

// UserFileResult 是写盘工具返回给 agent 的结果摘要。
type UserFileResult struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	// FileID 是 agent_session_files 索引中的当前文件 ID；所有文件工具结果用它关联对话生成物。
	FileID string `json:"fileId,omitempty"`
}

// UserFileData 是读取工具返回给 agent 的文本内容。
type UserFileData struct {
	Path          string `json:"path"`
	Content       string `json:"content"`
	StartLine     int    `json:"startLine,omitempty"`
	EndLine       int    `json:"endLine,omitempty"`
	TotalLines    int    `json:"totalLines,omitempty"`
	Size          int64  `json:"size"`
	TotalSize     int64  `json:"totalSize,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
	NextStartLine int    `json:"nextStartLine,omitempty"`
}

// ReadUserFile 读取当前会话目录内的文本文件。
func (s *WorkspaceFileService) ReadUserFile(ctx context.Context, sessionID, rawSource string) (UserFileData, error) {
	dir, err := s.workspaces.WorkspaceDir(sessionID)
	if err != nil {
		return UserFileData{}, err
	}
	source, err := resolveUserPath(dir, rawSource)
	if err != nil {
		return UserFileData{}, err
	}
	return readUserFileFromPath(source, rawSource)
}

// ReadUserFileAnywhere 按用户明确给出的路径读取文本文件。
// 相对路径按进程工作目录解析；以 ~ 开头的路径按当前用户主目录展开。
func (s *WorkspaceFileService) ReadUserFileAnywhere(_ context.Context, rawSource string) (UserFileData, error) {
	source, err := resolveAnyUserPath(rawSource)
	if err != nil {
		return UserFileData{}, err
	}
	return readUserFileFromPath(source, rawSource)
}

func readUserFileFromPath(source, rawSource string) (UserFileData, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}
	if !info.Mode().IsRegular() {
		return UserFileData{}, fmt.Errorf("ark/service: 只能读取普通文件：%s", rawSource)
	}
	if info.Size() > int64(domain.MaxFileSize) {
		return UserFileData{}, fmt.Errorf("ark/service: 文件超过 %d 字节上限", domain.MaxFileSize)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}
	return UserFileData{Path: source, Content: string(data), Size: int64(len(data)), TotalSize: info.Size()}, nil
}

// ReadUserFilePath 从已经由 ResolveUserFilePath 校验过的路径按行读取文本窗口。
// startLine 是从 1 开始的起始行号（0 等同 1），limit 是最多返回的行数（0 用默认值，
// 超过上限时截到 MaxReadLines）。窗口总落在完整行上，不会把 UTF-8 字符切开；
// 还有后续内容时 Truncated 为 true，NextStartLine 是下一批的起始行号。
func (s *WorkspaceFileService) ReadUserFilePath(resolved UserFilePath, startLine, limit int) (UserFileData, error) {
	if strings.TrimSpace(resolved.Path) == "" {
		return UserFileData{}, errors.New("ark/service: 文件路径不能为空")
	}
	if startLine < 0 {
		return UserFileData{}, errors.New("ark/service: start_line 不能为负")
	}

	info, err := os.Lstat(resolved.Path)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}
	if !info.Mode().IsRegular() {
		return UserFileData{}, fmt.Errorf("ark/service: 只能读取普通文件：%s", resolved.Path)
	}
	if info.Size() > int64(domain.MaxFileSize) {
		return UserFileData{}, fmt.Errorf("ark/service: 文件超过 %d 字节上限", domain.MaxFileSize)
	}
	data, err := os.ReadFile(resolved.Path)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}
	out, err := ReadTextWindow(string(data), startLine, limit)
	if err != nil {
		return UserFileData{}, err
	}
	out.Path = resolved.Path
	out.TotalSize = info.Size()
	return out, nil
}

// ReadTextWindow 在内存文本上按行切出读取窗口，供个人上下文文件等已读入
// 内存的内容复用与 ReadUserFilePath 完全一致的语义。
//
// startLine 是从 1 开始的起始行号（0 等同 1）；limit 是最多返回的行数（0 用
// DefaultReadLines，超过 MaxReadLines 时截到上限）。返回内容以完整行为单位：
// 单行超过 MaxReadLineRunes 字符时截断该行并追加标注，累计内容超过
// DefaultReadBytes 字节时提前结束。Truncated 表示结果不是完整文件内容（起始行
// 大于 1、还有后续行或超长行被截断），NextStartLine 非 0 时用它作为 start_line 继续读。
func ReadTextWindow(content string, startLine, limit int) (UserFileData, error) {
	if startLine < 0 {
		return UserFileData{}, errors.New("ark/service: start_line 不能为负")
	}
	if startLine == 0 {
		startLine = 1
	}
	if limit <= 0 {
		limit = DefaultReadLines
	}
	if limit > MaxReadLines {
		limit = MaxReadLines
	}

	lines := splitTextLines(content)
	totalLines := len(lines)
	totalSize := int64(len(content))
	if totalLines == 0 {
		if startLine > 1 {
			return UserFileData{}, fmt.Errorf("%w：文件共 0 行", ErrReadStartLineOutOfRange)
		}
		return UserFileData{TotalSize: totalSize}, nil
	}
	if startLine > totalLines {
		return UserFileData{}, fmt.Errorf("%w：文件共 %d 行", ErrReadStartLineOutOfRange, totalLines)
	}

	var b strings.Builder
	firstLine, endLine := 0, 0
	lineTruncated := false
	for i := startLine - 1; i < totalLines; i++ {
		line := lines[i]
		if strings.IndexByte(line, 0) >= 0 {
			return UserFileData{}, ErrReadBinaryFile
		}
		if !utf8.ValidString(line) {
			return UserFileData{}, ErrReadInvalidUTF8
		}
		clipped, clippedOK := clipLongReadLine(line)
		if clippedOK {
			lineTruncated = true
		}
		if b.Len() > 0 && b.Len()+len(clipped) > DefaultReadBytes {
			break
		}
		if firstLine == 0 {
			firstLine = i + 1
		}
		b.WriteString(clipped)
		endLine = i + 1
		if endLine-firstLine+1 >= limit {
			break
		}
	}

	nextStartLine := 0
	if endLine < totalLines {
		nextStartLine = endLine + 1
	}
	return UserFileData{
		Content:       b.String(),
		StartLine:     firstLine,
		EndLine:       endLine,
		TotalLines:    totalLines,
		Size:          int64(b.Len()),
		TotalSize:     totalSize,
		Truncated:     firstLine > 1 || nextStartLine != 0 || lineTruncated,
		NextStartLine: nextStartLine,
	}, nil
}

// splitTextLines 按 \n 切分文本并保留每行末尾的换行符；末尾由换行符产生的
// 空片段不算一行，空文件返回 nil。
func splitTextLines(content string) []string {
	if content == "" {
		return nil
	}
	lines := strings.SplitAfter(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// clipLongReadLine 把超过 MaxReadLineRunes 字符的单行截到上限并留下标注，
// 避免压缩后的超长行挤占整个窗口；截断按字符进行，不会破坏 UTF-8。
func clipLongReadLine(line string) (string, bool) {
	body, ending := splitLineEnding(line)
	if utf8.RuneCountInString(body) <= MaxReadLineRunes {
		return line, false
	}
	count := 0
	cut := len(body)
	for i := range body {
		if count == MaxReadLineRunes {
			cut = i
			break
		}
		count++
	}
	return body[:cut] + readLineTruncatedSuffix + ending, true
}

func splitLineEnding(line string) (string, string) {
	switch {
	case strings.HasSuffix(line, "\r\n"):
		return line[:len(line)-2], "\r\n"
	case strings.HasSuffix(line, "\n"):
		return line[:len(line)-1], "\n"
	default:
		return line, ""
	}
}

// WriteUserFile 是当前会话目录内唯一的用户文件写入门面。
// rawTarget 可以是相对路径，也可以是落在当前会话目录内的绝对路径。
func (s *WorkspaceFileService) WriteUserFile(ctx context.Context, sessionID, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	dir, err := s.workspaces.WorkspaceDir(sessionID)
	if err != nil {
		return UserFileResult{}, err
	}
	target, err := resolveUserPath(dir, rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	result, err := writeUserFileToTarget(target, rawTarget, src, overwrite)
	if err != nil {
		return UserFileResult{}, err
	}
	if err := s.indexSessionFile(ctx, sessionID, &result); err != nil {
		return UserFileResult{}, err
	}
	return result, nil
}

// WriteUserFileInHome 按用户明确给出的绝对路径或 ~/ 路径写文件，
// 目标必须落在当前用户主目录内；相对路径按进程工作目录解析，同样受主目录约束。
func (s *WorkspaceFileService) WriteUserFileInHome(_ context.Context, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	target, err := resolveAnyUserPath(rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	if err := ensurePathInHome(target); err != nil {
		return UserFileResult{}, err
	}
	return writeUserFileToTarget(target, rawTarget, src, overwrite)
}

// UserFilePath 是文件工具解析后的绝对路径。
type UserFilePath struct {
	Path      string // 规范化后的绝对路径
	InSession bool   // 是否位于当前会话目录内
	InHome    bool   // 是否位于当前用户主目录内（含会话目录）
}

// SessionDir 返回 sessionID 对应的会话目录绝对路径，必要时创建。
// 供系统提示词把当前会话目录告诉模型。
func (s *WorkspaceFileService) SessionDir(sessionID string) (string, error) {
	return s.workspaces.WorkspaceDir(sessionID)
}

// ResolveUserFilePath 解析文件工具传入的路径：必须是绝对路径，规范化并拒绝符号链接目标。
// 会话目录内的路径可直接使用；位于用户主目录内的路径按各工具规则决定是否需要审批；
// 主目录外的路径同样解析成功，由调用方要求用户审批后再访问。
func (s *WorkspaceFileService) ResolveUserFilePath(sessionID, raw string) (UserFilePath, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00") {
		return UserFilePath{}, errors.New("ark/service: 文件路径不能为空或包含 NUL")
	}
	dir, err := s.workspaces.WorkspaceDir(sessionID)
	if err != nil {
		return UserFilePath{}, err
	}
	if !filepath.IsAbs(raw) {
		return UserFilePath{}, fmt.Errorf("ark/service: 文件路径必须是绝对路径（当前会话目录：%s）：%s", dir, raw)
	}
	target, err := resolveUserPath(dir, raw)
	if err == nil {
		return UserFilePath{Path: target, InSession: true, InHome: pathInHome(target)}, nil
	}
	if !errors.Is(err, errOutsideSessionDir) {
		return UserFilePath{}, err
	}
	target, err = resolveAnyUserPath(raw)
	if err != nil {
		return UserFilePath{}, err
	}
	return UserFilePath{Path: target, InHome: pathInHome(target)}, nil
}

// WriteUserFilePath 按文件工具的路径规则写入绝对路径：目标必须位于当前会话目录或
// 用户主目录内，相对路径拒绝；其余约束与 WriteUserFile 一致。
func (s *WorkspaceFileService) WriteUserFilePath(ctx context.Context, sessionID, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	resolved, err := s.ResolveUserFilePath(sessionID, rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	result, err := writeUserFileToTarget(resolved.Path, rawTarget, src, overwrite)
	if err != nil {
		return UserFileResult{}, err
	}
	if err := s.indexSessionFile(ctx, sessionID, &result); err != nil {
		return UserFileResult{}, err
	}
	return result, nil
}

// EnsureUserPathInHome 校验用户给出的绝对路径或 ~/ 路径位于当前用户主目录内，
// 与 WriteUserFileInHome 同一套解析与边界规则（含符号链接展开）。
// 供先读后写的操作在读之前就拒绝越界路径，避免读到主目录外内容后写入才失败。
func EnsureUserPathInHome(raw string) error {
	target, err := resolveAnyUserPath(raw)
	if err != nil {
		return err
	}
	return ensurePathInHome(target)
}

// ensurePathInHome 校验目标位于当前用户主目录内（含主目录本身），拒绝主目录之外的路径。
// resolveAnyUserPath 已把父目录解析为真实路径（展开符号链接），这里对主目录
// 做同样的展开后再比较，防止 ~/link -> /etc 这类符号链接逃逸出主目录。
func ensurePathInHome(target string) error {
	home, err := resolvedHomeDir()
	if err != nil {
		return err
	}
	target = filepath.Clean(target)
	if target == home || strings.HasPrefix(target, home+string(filepath.Separator)) {
		return nil
	}
	return fmt.Errorf("ark/service: 只能访问用户主目录内的路径：%s", target)
}

// pathInHome 报告已经解析过的路径是否位于当前用户主目录内（含主目录本身）。
func pathInHome(target string) bool {
	home, err := resolvedHomeDir()
	if err != nil {
		return false
	}
	target = filepath.Clean(target)
	return target == home || strings.HasPrefix(target, home+string(filepath.Separator))
}

func resolvedHomeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("ark/service: 获取用户主目录失败：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	return filepath.Clean(home), nil
}

func resolveAnyUserPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00") {
		return "", errors.New("ark/service: 文件路径不能为空或包含 NUL")
	}
	expanded, err := expandUserHome(raw)
	if err != nil {
		return "", err
	}
	target := filepath.Clean(expanded)
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	parent, err := resolveExistingDir(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	target = filepath.Join(parent, filepath.Base(abs))
	if info, err := os.Lstat(target); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("ark/service: 目标是符号链接：%s", raw)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return target, nil
}

func expandUserHome(raw string) (string, error) {
	if raw != "~" && !strings.HasPrefix(raw, "~/") {
		return raw, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("ark/service: 展开 ~ 失败：%w", err)
	}
	if raw == "~" {
		return home, nil
	}
	return filepath.Join(home, strings.TrimPrefix(raw, "~/")), nil
}

func writeUserFileToTarget(target, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	if src == nil {
		return UserFileResult{}, errors.New("ark/service: 写入内容不能为空")
	}
	if info, err := os.Lstat(target); err == nil {
		if info.IsDir() {
			return UserFileResult{}, fmt.Errorf("ark/service: 目标路径是目录：%s", rawTarget)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return UserFileResult{}, fmt.Errorf("ark/service: 目标是符号链接：%s", rawTarget)
		}
		if !overwrite {
			return UserFileResult{}, fmt.Errorf("ark/service: 文件已存在，未覆盖：%s", rawTarget)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return UserFileResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return UserFileResult{}, fmt.Errorf("ark/service: 创建目标目录：%w", err)
	}

	tmpPath := filepath.Join(filepath.Dir(target), ".tmp-"+uuid.NewString())
	file, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return UserFileResult{}, fmt.Errorf("ark/service: 创建临时文件：%w", err)
	}
	hasher := sha256.New()
	limit := int64(domain.MaxFileSize)
	size, copyErr := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(src, limit+1))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		if copyErr != nil {
			return UserFileResult{}, fmt.Errorf("ark/service: 写入文件：%w", copyErr)
		}
		return UserFileResult{}, fmt.Errorf("ark/service: 关闭文件：%w", closeErr)
	}
	if size > limit {
		_ = os.Remove(tmpPath)
		return UserFileResult{}, fmt.Errorf("ark/service: 文件超过 %d 字节上限", limit)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return UserFileResult{}, fmt.Errorf("ark/service: 保存文件：%w", err)
	}
	return UserFileResult{
		Path:   target,
		Size:   size,
		SHA256: hex.EncodeToString(hasher.Sum(nil)),
	}, nil
}

// CopyUserFile 在当前会话目录内复制真实文件。
func (s *WorkspaceFileService) CopyUserFile(ctx context.Context, sessionID, rawSource, rawTarget string, overwrite bool) (UserFileResult, error) {
	dir, err := s.workspaces.WorkspaceDir(sessionID)
	if err != nil {
		return UserFileResult{}, err
	}
	source, err := resolveUserPath(dir, rawSource)
	if err != nil {
		return UserFileResult{}, err
	}
	target, err := resolveUserPath(dir, rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	if source == target {
		return UserFileResult{}, errors.New("ark/service: 源路径与目标路径不能相同")
	}
	info, err := os.Stat(source)
	if err != nil {
		return UserFileResult{}, fmt.Errorf("ark/service: 源文件不可用：%w", err)
	}
	if !info.Mode().IsRegular() {
		return UserFileResult{}, errors.New("ark/service: 源文件必须是普通文件")
	}
	file, err := os.Open(source)
	if err != nil {
		return UserFileResult{}, fmt.Errorf("ark/service: 打开源文件：%w", err)
	}
	defer file.Close()
	return s.WriteUserFile(ctx, sessionID, rawTarget, file, overwrite)
}

// indexSessionFile 在当前文件写入成功后登记会话生成物索引。索引只记录当前文件，
// 不保存内容或版本；写入失败不会留下记录。
func (s *WorkspaceFileService) indexSessionFile(ctx context.Context, sessionID string, result *UserFileResult) error {
	if s.files == nil {
		return errors.New("ark/service: 会话文件索引服务未初始化")
	}
	id, err := utils.NewUUIDv7()
	if err != nil {
		return fmt.Errorf("ark/service: 生成会话文件 ID：%w", err)
	}
	record, err := s.files.UpsertSessionFile(ctx, domain.SessionFile{
		ID:        id,
		SessionID: sessionID,
		Path:      result.Path,
		Name:      filepath.Base(result.Path),
		MimeType:  FileMimeType(result.Path),
		Size:      result.Size,
	})
	if err != nil {
		return err
	}
	result.FileID = record.ID
	return nil
}

var sessionFileMIMETypes = map[string]string{
	".md":       "text/markdown",
	".markdown": "text/markdown",
	".txt":      "text/plain",
	".log":      "text/plain",
	".csv":      "text/csv",
	".json":     "application/json",
	".jsonl":    "application/json",
	".yaml":     "text/yaml",
	".yml":      "text/yaml",
	".toml":     "text/toml",
	".xml":      "application/xml",
	".html":     "text/html",
	".htm":      "text/html",
	".css":      "text/css",
	".js":       "text/javascript",
	".ts":       "text/plain",
	".go":       "text/plain",
	".py":       "text/plain",
	".sh":       "text/plain",
}

// FileMimeType 先按扩展名判断，未知扩展名再嗅探文件头；结果用于 UI 预览类型。
func FileMimeType(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if value := sessionFileMIMETypes[ext]; value != "" {
		return value
	}
	if value := mime.TypeByExtension(ext); value != "" {
		if i := strings.Index(value, ";"); i >= 0 {
			value = value[:i]
		}
		return value
	}
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		buf := make([]byte, 512)
		if n, readErr := f.Read(buf); readErr == nil || n > 0 {
			return http.DetectContentType(buf[:n])
		}
	}
	return "application/octet-stream"
}

func resolveUserPath(base, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00") {
		return "", errors.New("ark/service: 文件路径不能为空或包含 NUL")
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	// 先解析目录符号链接，避免用户传入的真实路径（macOS 下 /var 即 /private/var）
	// 与未解析的会话目录字符串比较而被误判为越界。
	resolvedBase, err := resolveExistingDir(baseAbs)
	if err != nil {
		return "", err
	}
	target := filepath.Clean(raw)
	if !filepath.IsAbs(target) {
		target = filepath.Join(baseAbs, target)
	}
	resolvedParent, err := resolveExistingDir(filepath.Dir(target))
	if err != nil {
		return "", err
	}
	if !withinUserBase(resolvedBase, resolvedParent) {
		return "", fmt.Errorf("%w：%s", errOutsideSessionDir, raw)
	}
	target = filepath.Join(resolvedParent, filepath.Base(target))
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("ark/service: 目标是符号链接：%s", raw)
	}
	return target, nil
}

func withinUserBase(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveExistingDir 解析路径中已存在的最深祖先的符号链接，再拼回不存在的子路径。
func resolveExistingDir(path string) (string, error) {
	current := path
	missing := make([]string, 0, 4)
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}
