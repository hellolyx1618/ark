package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/genai"

	"ark/internal/personal"
	"ark/internal/service"
)

type writeFileArgs struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

type readFileArgs struct {
	Path string `json:"path"`
}

func personalFileForPath(ps *personal.Store, raw string) (personal.File, string, bool) {
	if ps == nil {
		return "", "", false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || !filepath.IsAbs(raw) {
		return "", "", false
	}
	path := filepath.Clean(raw)
	for _, file := range []personal.File{personal.Identity, personal.Soul, personal.User, personal.Memory} {
		personalPath := filepath.Join(ps.Dir(), string(file))
		if path == personalPath {
			return file, personalPath, true
		}
	}
	return "", "", false
}

func readUserFile(ctx context.Context, files *service.FileService, sessionID string, ps *personal.Store, args readFileArgs) (ReadFileResult, error) {
	rawPath := strings.TrimSpace(args.Path)
	if rawPath == "" {
		return ReadFileResult{}, ErrInvalidArgs
	}
	if file, path, ok := personalFileForPath(ps, rawPath); ok {
		content, err := ps.Read(file)
		if err != nil {
			return ReadFileResult{}, err
		}
		return ReadFileResult{Path: path, Content: content, Size: int64(len(content))}, nil
	}
	if files == nil {
		return ReadFileResult{}, service.ErrNotImplemented
	}

	var data service.UserFileData
	var err error
	if filepath.IsAbs(rawPath) || rawPath == "~" || strings.HasPrefix(rawPath, "~/") {
		data, err = files.ReadUserFileAnywhere(ctx, rawPath)
	} else {
		data, err = files.ReadUserFile(ctx, sessionID, rawPath)
	}
	if err != nil {
		return ReadFileResult{}, err
	}
	return ReadFileResult{Path: data.Path, Content: data.Content, Size: data.Size}, nil
}

// writeGeneratedFile 是 write_file 工具的落盘逻辑，按目标路径分两条路径处理：
//
//  1. 个人上下文文件（IDENTITY/SOUL/USER/MEMORY）：属于宿主状态而非交付物，
//     仅通过 personal.Store 写真实文件（含白名单校验与原子替换），不留生成物快照。
//     默认不覆盖已有文件（返回错误），args.Overwrite 为 true 时才整份替换。
//
//  2. 普通文件：先经 FileService 写盘——绝对路径或 ~/ 前缀只能写到用户主目录内，
//     相对路径写入当前会话目录；同样默认不覆盖。写盘成功后再按文件名把内容存为
//     会话生成物（重名时由 availableArtifactName 换名，如 report-2.md），
//     返回真实路径、生成物名、版本号与字节数，供 UI 展示交付物。
//
// 路径为空或内容为空白时返回 ErrInvalidArgs；两类服务未就绪时返回 ErrNotImplemented。
func writeGeneratedFile(ctx context.Context, arts agent.Artifacts, files *service.FileService, sessionID string, ps *personal.Store, args writeFileArgs) (WriteFileResult, error) {
	rawPath := strings.TrimSpace(args.Path)
	if rawPath == "" || strings.TrimSpace(args.Content) == "" {
		return WriteFileResult{}, ErrInvalidArgs
	}

	// 个人上下文是宿主状态，不是本轮交付物：只写真实文件，不留生成物快照。
	if file, path, ok := personalFileForPath(ps, rawPath); ok {
		if !args.Overwrite {
			if _, err := os.Lstat(path); err == nil {
				return WriteFileResult{}, fmt.Errorf("ark/agent: 文件已存在，未覆盖：%s", rawPath)
			} else if !errors.Is(err, fs.ErrNotExist) {
				return WriteFileResult{}, err
			}
		}
		if err := ps.Write(file, args.Content); err != nil {
			return WriteFileResult{}, err
		}
		return WriteFileResult{Path: path, Size: int64(len(args.Content))}, nil
	}

	if arts == nil || files == nil {
		return WriteFileResult{}, service.ErrNotImplemented
	}
	var userFile service.UserFileResult
	var err error
	if filepath.IsAbs(rawPath) || rawPath == "~" || strings.HasPrefix(rawPath, "~/") {
		userFile, err = files.WriteUserFileInHome(ctx, rawPath, strings.NewReader(args.Content), args.Overwrite)
	} else {
		userFile, err = files.WriteUserFile(ctx, sessionID, rawPath, strings.NewReader(args.Content), args.Overwrite)
	}
	if err != nil {
		return WriteFileResult{}, err
	}

	name, err := availableArtifactName(ctx, arts, filepath.Base(userFile.Path), args.Overwrite)
	if err != nil {
		return WriteFileResult{}, err
	}
	resp, err := arts.Save(ctx, name, genai.NewPartFromText(args.Content))
	if err != nil {
		return WriteFileResult{}, err
	}
	if resp == nil {
		return WriteFileResult{}, errors.New("ark/agent: 保存生成物未返回版本")
	}
	return WriteFileResult{
		Path:         userFile.Path,
		ArtifactName: name,
		Version:      resp.Version,
		Size:         userFile.Size,
	}, nil
}

type fileEdit struct {
	Old        string `json:"old"`
	New        string `json:"new"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

type editFileArgs struct {
	Path  string     `json:"path"`
	Edits []fileEdit `json:"edits"`
}

func previewEditText(s string) string {
	s = strings.ReplaceAll(s, "\n", "\\n")
	runes := []rune(s)
	if len(runes) > 40 {
		return string(runes[:40]) + "..."
	}
	return s
}

func applyFileEdits(content string, edits []fileEdit) (string, int, error) {
	if len(edits) == 0 {
		return "", 0, ErrInvalidArgs
	}
	next := content
	replacements := 0
	for i, edit := range edits {
		if edit.Old == "" {
			return "", 0, fmt.Errorf("%w：edits[%d].old 不能为空", ErrInvalidArgs, i)
		}
		count := strings.Count(next, edit.Old)
		if count == 0 {
			return "", 0, fmt.Errorf("%w：edits[%d] 原文本未找到：%q", ErrInvalidArgs, i, previewEditText(edit.Old))
		}
		if !edit.ReplaceAll && count != 1 {
			return "", 0, fmt.Errorf("%w：edits[%d] 原文本命中 %d 次，需要唯一或设置 replace_all：%q", ErrInvalidArgs, i, count, previewEditText(edit.Old))
		}
		if edit.ReplaceAll {
			next = strings.ReplaceAll(next, edit.Old, edit.New)
			replacements += count
			continue
		}
		next = strings.Replace(next, edit.Old, edit.New, 1)
		replacements++
	}
	return next, replacements, nil
}

func editUserFile(ctx context.Context, arts agent.Artifacts, files *service.FileService, sessionID string, ps *personal.Store, args editFileArgs) (EditFileResult, error) {
	rawPath := strings.TrimSpace(args.Path)
	if rawPath == "" || len(args.Edits) == 0 {
		return EditFileResult{}, ErrInvalidArgs
	}
	// 编辑是先读后写：非个人文件的绝对路径或 ~/ 路径在读之前就要求落在用户
	// 主目录内，与写回时的 WriteUserFileInHome 约束一致；个人文件由
	// personal.Store 的路径白名单管理，不走主目录校验。
	if _, _, isPersonal := personalFileForPath(ps, rawPath); !isPersonal &&
		(filepath.IsAbs(rawPath) || rawPath == "~" || strings.HasPrefix(rawPath, "~/")) {
		if err := service.EnsureUserPathInHome(rawPath); err != nil {
			return EditFileResult{}, err
		}
	}
	current, err := readUserFile(ctx, files, sessionID, ps, readFileArgs{Path: rawPath})
	if err != nil {
		return EditFileResult{}, err
	}
	next, replacements, err := applyFileEdits(current.Content, args.Edits)
	if err != nil {
		return EditFileResult{}, err
	}
	if next == current.Content {
		return EditFileResult{}, fmt.Errorf("%w：编辑后内容没有变化", ErrInvalidArgs)
	}

	// 个人上下文是宿主状态：原地更新真实文件，不产生生成物快照。
	if file, path, ok := personalFileForPath(ps, rawPath); ok {
		if err := ps.Write(file, next); err != nil {
			return EditFileResult{}, err
		}
		return EditFileResult{Path: path, Replacements: replacements, Size: int64(len(next))}, nil
	}
	if arts == nil || files == nil {
		return EditFileResult{}, service.ErrNotImplemented
	}

	var userFile service.UserFileResult
	if filepath.IsAbs(rawPath) || rawPath == "~" || strings.HasPrefix(rawPath, "~/") {
		userFile, err = files.WriteUserFileInHome(ctx, rawPath, strings.NewReader(next), true)
	} else {
		userFile, err = files.WriteUserFile(ctx, sessionID, rawPath, strings.NewReader(next), true)
	}
	if err != nil {
		return EditFileResult{}, err
	}
	name, err := availableArtifactName(ctx, arts, filepath.Base(userFile.Path), true)
	if err != nil {
		return EditFileResult{}, err
	}
	resp, err := arts.Save(ctx, name, genai.NewPartFromText(next))
	if err != nil {
		return EditFileResult{}, err
	}
	if resp == nil {
		return EditFileResult{}, errors.New("ark/agent: 保存生成物未返回版本")
	}
	return EditFileResult{
		Path:         userFile.Path,
		Replacements: replacements,
		Size:         userFile.Size,
		ArtifactName: name,
		Version:      resp.Version,
	}, nil
}

// availableArtifactName 为交付文件选一个不冲突的生成物名。
//
// base 取文件名的基名，非法或为空时回退到 artifact.txt；以 "user:" 开头会加
// "file-" 前缀，避免与 ADK 内部命名空间冲突。overwrite 为 true 直接返回原名；
// 否则用 arts.Load 探测是否已存在，重名时按 report.md → report-2.md 递增后缀，
// 直到找到空位。调用方据此把同一内容存成会话 artifact 快照。
func availableArtifactName(ctx context.Context, arts agent.Artifacts, base string, overwrite bool) (string, error) {
	base = strings.TrimSpace(filepath.Base(base))
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, "\x00/\\") {
		base = "artifact.txt"
	}
	if strings.HasPrefix(base, "user:") {
		base = "file-" + base
	}
	if overwrite {
		return base, nil
	}
	if _, err := arts.Load(ctx, base); errors.Is(err, fs.ErrNotExist) {
		return base, nil
	} else if err != nil {
		return "", err
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d%s", stem, i, ext)
		if _, err := arts.Load(ctx, candidate); errors.Is(err, fs.ErrNotExist) {
			return candidate, nil
		} else if err != nil {
			return "", err
		}
	}
}
