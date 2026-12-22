package service

import (
	"bytes"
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

	"github.com/hellolyx1618/ark/internal/idutil"
	"github.com/hellolyx1618/ark/internal/model"
	"github.com/hellolyx1618/ark/internal/store"
)

// errOutsideSessionDir 表示路径不在当前会话目录内，供文件工具判断能否回退到主目录规则。
var errOutsideSessionDir = errors.New("ark/service: 路径不在当前会话目录内")

const (
	// DefaultReadBytes 是 read_file 未指定 max_bytes 时的返回上限。
	DefaultReadBytes = 32 << 10
	// MaxReadBytes 是 read_file 单次返回的字节上限。
	MaxReadBytes = 64 << 10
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
	Path       string `json:"path"`
	Content    string `json:"content"`
	Size       int64  `json:"size"`
	TotalSize  int64  `json:"totalSize,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	NextOffset int64  `json:"nextOffset,omitempty"`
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
	if info.Size() > int64(model.MaxFileSize) {
		return UserFileData{}, fmt.Errorf("ark/service: 文件超过 %d 字节上限", model.MaxFileSize)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}
	return UserFileData{Path: source, Content: string(data), Size: int64(len(data)), TotalSize: info.Size()}, nil
}

// ReadUserFilePath 从已经由 ResolveUserFilePath 校验过的路径读取最多 maxBytes
// 字节的文本窗口。offset 和 maxBytes 都按字节计；返回的 Content 保证落在
// UTF-8 字符边界上，NextOffset 非零时可用它继续读取下一段。
func (s *WorkspaceFileService) ReadUserFilePath(resolved UserFilePath, offset int64, maxBytes int) (UserFileData, error) {
	if strings.TrimSpace(resolved.Path) == "" {
		return UserFileData{}, errors.New("ark/service: 文件路径不能为空")
	}
	if offset < 0 {
		return UserFileData{}, errors.New("ark/service: offset 不能为负")
	}
	if maxBytes <= 0 {
		maxBytes = DefaultReadBytes
	}
	if maxBytes > MaxReadBytes {
		maxBytes = MaxReadBytes
	}
	if maxBytes < utf8.UTFMax {
		return UserFileData{}, fmt.Errorf("ark/service: max_bytes 不能小于 %d", utf8.UTFMax)
	}

	info, err := os.Lstat(resolved.Path)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}
	if !info.Mode().IsRegular() {
		return UserFileData{}, fmt.Errorf("ark/service: 只能读取普通文件：%s", resolved.Path)
	}
	if offset > info.Size() {
		return UserFileData{}, errors.New("ark/service: offset 超出文件范围")
	}

	file, err := os.Open(resolved.Path)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}
	defer file.Close()

	if offset > 0 && offset < info.Size() {
		var first [1]byte
		if _, err := file.ReadAt(first[:], offset); err != nil {
			return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
		}
		if !utf8.RuneStart(first[0]) {
			return UserFileData{}, errors.New("ark/service: offset 必须位于 UTF-8 字符边界")
		}
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}

	// 多读几个字节，确保截断时能看见下一个字符的首字节并退回到字符边界。
	buf := make([]byte, maxBytes+utf8.UTFMax)
	n, err := io.ReadFull(file, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}
	data := buf[:n]
	if bytes.IndexByte(data, 0) >= 0 {
		return UserFileData{}, errors.New("ark/service: 二进制文件不支持读取")
	}
	if len(data) > maxBytes {
		n = maxBytes
		for n > 0 && !utf8.RuneStart(data[n]) {
			n--
		}
		data = data[:n]
	}
	if !utf8.Valid(data) {
		return UserFileData{}, errors.New("ark/service: 文件不是有效的 UTF-8 文本")
	}

	next := offset + int64(len(data))
	nextOffset := int64(0)
	if next < info.Size() {
		nextOffset = next
	}
	return UserFileData{
		Path:       resolved.Path,
		Content:    string(data),
		Size:       int64(len(data)),
		TotalSize:  info.Size(),
		Truncated:  offset > 0 || next < info.Size(),
		NextOffset: nextOffset,
	}, nil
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
	if err := ensureWriteInHome(target); err != nil {
		return UserFileResult{}, err
	}
	return writeUserFileToTarget(target, rawTarget, src, overwrite)
}

// UserFilePath 是文件工具解析后的绝对路径。
type UserFilePath struct {
	Path      string // 规范化后的绝对路径
	InSession bool   // 是否位于当前会话目录内；否则位于用户主目录内
}

// SessionDir 返回 sessionID 对应的会话目录绝对路径，必要时创建。
// 供系统提示词把当前会话目录告诉模型。
func (s *WorkspaceFileService) SessionDir(sessionID string) (string, error) {
	return s.workspaces.WorkspaceDir(sessionID)
}

// ResolveUserFilePath 解析文件工具传入的路径。路径必须是绝对路径，目标必须位于
// 当前会话目录或当前用户主目录内；相对路径、主目录之外的路径与符号链接目标一律拒绝。
// 位于会话目录内时 InSession 为 true，位于主目录其他位置时为 false。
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
		return UserFilePath{Path: target, InSession: true}, nil
	}
	if !errors.Is(err, errOutsideSessionDir) {
		return UserFilePath{}, err
	}
	target, err = resolveAnyUserPath(raw)
	if err != nil {
		return UserFilePath{}, err
	}
	if err := ensureWriteInHome(target); err != nil {
		return UserFilePath{}, fmt.Errorf("ark/service: 只能访问当前会话目录（%s）或用户主目录内的文件：%s", dir, raw)
	}
	return UserFilePath{Path: target}, nil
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
	return ensureWriteInHome(target)
}

// ensureWriteInHome 校验写目标位于当前用户主目录内，拒绝主目录之外的路径。
// resolveAnyUserPath 已把父目录解析为真实路径（展开符号链接），这里对主目录
// 做同样的展开后再比较，防止 ~/link -> /etc 这类符号链接逃逸出主目录。
func ensureWriteInHome(target string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("ark/service: 获取用户主目录失败：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	home = filepath.Clean(home)
	dir := filepath.Dir(target)
	if dir == home || strings.HasPrefix(dir, home+string(filepath.Separator)) {
		return nil
	}
	return fmt.Errorf("ark/service: 只能写入用户主目录内的文件：%s", target)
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
	limit := int64(model.MaxFileSize)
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
	id, err := idutil.NewUUIDv7()
	if err != nil {
		return fmt.Errorf("ark/service: 生成会话文件 ID：%w", err)
	}
	record, err := s.files.UpsertSessionFile(ctx, model.SessionFile{
		ID:        id,
		SessionID: sessionID,
		Path:      result.Path,
		Name:      filepath.Base(result.Path),
		MimeType:  sessionFileMime(result.Path),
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

// sessionFileMime 先按扩展名判断，未知扩展名再嗅探文件头；结果用于 UI 预览类型。
func sessionFileMime(path string) string {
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
	target := filepath.Clean(raw)
	if !filepath.IsAbs(target) {
		target = filepath.Join(baseAbs, target)
	}
	if target == baseAbs || !withinUserBase(baseAbs, target) {
		return "", fmt.Errorf("%w：%s", errOutsideSessionDir, raw)
	}
	resolvedBase, err := resolveExistingDir(baseAbs)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(target)
	resolvedParent, err := resolveExistingDir(parent)
	if err != nil {
		return "", err
	}
	if !withinUserBase(resolvedBase, resolvedParent) {
		return "", fmt.Errorf("%w（经符号链接越界）：%s", errOutsideSessionDir, raw)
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
