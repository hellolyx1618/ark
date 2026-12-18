package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"ark/internal/model"
	"ark/internal/store"
)

// FileService 负责用户可见文件的读写与复制；会话内文件以工作区目录为边界。
type FileService struct {
	workspaces *store.WorkspaceStore
}

// NewFileService 创建文件服务。st 提供会话工作区映射。
func NewFileService(st *store.Store) *FileService {
	return &FileService{workspaces: st.Workspaces}
}

// UserFileResult 是写盘工具返回给 agent 的结果摘要。
type UserFileResult struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// UserFileData 是读取工具返回给 agent 的文本内容。
type UserFileData struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Size    int64  `json:"size"`
}

// ReadUserFile 读取当前会话目录内的文本文件。
func (s *FileService) ReadUserFile(ctx context.Context, sessionID, rawSource string) (UserFileData, error) {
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
func (s *FileService) ReadUserFileAnywhere(_ context.Context, rawSource string) (UserFileData, error) {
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
	if info.Size() > int64(model.MaxArtifactSize) {
		return UserFileData{}, fmt.Errorf("ark/service: 文件超过 %d 字节上限", model.MaxArtifactSize)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return UserFileData{}, fmt.Errorf("ark/service: 读取文件失败：%w", err)
	}
	return UserFileData{Path: source, Content: string(data), Size: int64(len(data))}, nil
}

// WriteUserFile 是当前会话目录内唯一的用户文件写入门面。
// rawTarget 可以是相对路径，也可以是落在当前会话目录内的绝对路径。
func (s *FileService) WriteUserFile(ctx context.Context, sessionID, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	dir, err := s.workspaces.WorkspaceDir(sessionID)
	if err != nil {
		return UserFileResult{}, err
	}
	target, err := resolveUserPath(dir, rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	return writeUserFileToTarget(target, rawTarget, src, overwrite)
}

// WriteUserFileInHome 按用户明确给出的绝对路径或 ~/ 路径写文件，
// 目标必须落在当前用户主目录内；相对路径按进程工作目录解析，同样受主目录约束。
func (s *FileService) WriteUserFileInHome(_ context.Context, rawTarget string, src io.Reader, overwrite bool) (UserFileResult, error) {
	target, err := resolveAnyUserPath(rawTarget)
	if err != nil {
		return UserFileResult{}, err
	}
	if err := ensureWriteInHome(target); err != nil {
		return UserFileResult{}, err
	}
	return writeUserFileToTarget(target, rawTarget, src, overwrite)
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
	limit := int64(model.MaxArtifactSize)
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

// CopyUserFile 在当前会话目录内复制真实文件，不读取 artifact 版本。
func (s *FileService) CopyUserFile(ctx context.Context, sessionID, rawSource, rawTarget string, overwrite bool) (UserFileResult, error) {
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
		return "", fmt.Errorf("ark/service: 路径不在当前会话目录内：%s", raw)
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
		return "", fmt.Errorf("ark/service: 路径经符号链接越界：%s", raw)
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
