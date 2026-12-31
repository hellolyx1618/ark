package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/hellolyx1618/ark/internal/approval"
	"github.com/hellolyx1618/ark/internal/config"
	"github.com/hellolyx1618/ark/internal/contextfiles"
	"github.com/hellolyx1618/ark/internal/service"

	"github.com/hellolyx1618/ark/internal/domain"
)

// ---------- 文件读写 ----------

type WriteFileArgs struct {
	DisplayArgs
	Path      string `json:"path"`
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

type ReadFileArgs struct {
	DisplayArgs
	Path     string `json:"path"`
	Offset   int64  `json:"offset,omitempty"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

// FileEdit 是一次定向替换。
type FileEdit struct {
	Old        string `json:"old"`
	New        string `json:"new"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

type EditFileArgs struct {
	DisplayArgs
	Path  string     `json:"path"`
	Edits []FileEdit `json:"edits"`
}

// ReadFileResult 是 read_file 的返回结构。
type ReadFileResult struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Size       int64  `json:"size"`
	TotalSize  int64  `json:"total_size,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	NextOffset int64  `json:"next_offset,omitempty"`
}

// WriteFileResult 是 write_file 的返回结构。
type WriteFileResult struct {
	Path   string `json:"path"`
	FileID string `json:"fileId,omitempty"`
	Size   int64  `json:"size"`
}

// EditFileResult 是 edit_file 的返回结构。
type EditFileResult struct {
	Path         string `json:"path"`
	Replacements int    `json:"replacements"`
	Size         int64  `json:"size"`
	FileID       string `json:"fileId,omitempty"`
}

type fileTools struct {
	files    FileAccess
	personal PersonalFiles
	paths    config.Paths
	guard    *approval.Guard
}

var (
	errSensitiveRead        = errors.New("ark/tools: 敏感或凭据路径不可读取")
	errProtectedControlFile = errors.New("ark/tools: 控制面文件受保护，不可由工具访问")
)

// rejectProtectedTarget 阻止内置工具直接读写控制面文件（审批策略、运行策略、
// MCP 配置与凭据、追踪凭据、主数据库）。这些文件只允许人工维护，避免 Agent
// 借文件工具给自己扩权、改写凭据或绕过白名单。
func rejectProtectedTarget(guard *approval.Guard, raw string) error {
	if guard != nil && guard.IsProtectedPath(raw) {
		return fmt.Errorf("%w：%s", errProtectedControlFile, strings.TrimSpace(raw))
	}
	return nil
}

func personalFileForPath(ps PersonalFiles, raw string) (contextfiles.File, string, bool) {
	if ps == nil {
		return "", "", false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || !filepath.IsAbs(raw) {
		return "", "", false
	}
	path := filepath.Clean(raw)
	for _, file := range []contextfiles.File{contextfiles.Identity, contextfiles.Soul, contextfiles.User, contextfiles.Memory} {
		personalPath := ps.Path(file)
		if path == personalPath {
			return file, personalPath, true
		}
	}
	return "", "", false
}

// ReadFile 是 read_file 工具的执行逻辑。
func (t *fileTools) ReadFile(ctx agent.Context, args ReadFileArgs) (ReadFileResult, error) {
	files, ps := t.files, t.personal
	rawPath := strings.TrimSpace(args.Path)
	if rawPath == "" || !filepath.IsAbs(rawPath) {
		return ReadFileResult{}, ErrInvalidArgs
	}
	if args.Offset < 0 || (args.MaxBytes > 0 && args.MaxBytes < utf8.UTFMax) {
		return ReadFileResult{}, fmt.Errorf("%w：offset 不能为负，max_bytes 不能小于 %d", ErrInvalidArgs, utf8.UTFMax)
	}
	if err := rejectProtectedTarget(t.guard, rawPath); err != nil {
		return ReadFileResult{}, err
	}
	maxBytes := args.MaxBytes
	if maxBytes == 0 {
		maxBytes = service.DefaultReadBytes
	}
	if maxBytes > service.DefaultReadBytes {
		maxBytes = service.DefaultReadBytes
	}
	if file, path, ok := personalFileForPath(ps, rawPath); ok {
		content, err := ps.Read(file)
		if err != nil {
			return ReadFileResult{}, err
		}
		chunk, total, truncated, next, err := windowReadContent(content, args.Offset, maxBytes)
		if err != nil {
			return ReadFileResult{}, err
		}
		return ReadFileResult{
			Path: path, Content: chunk, Size: int64(len(chunk)), TotalSize: total,
			Truncated: truncated, NextOffset: next,
		}, nil
	}
	if files == nil {
		return ReadFileResult{}, service.ErrNotImplemented
	}
	resolved, err := files.ResolveUserFilePath(ctx.SessionID(), rawPath)
	if err != nil {
		return ReadFileResult{}, fmt.Errorf("ark/tools: 读取被拒绝：%w", err)
	}
	if isSensitiveReadPath(resolved.Path, t.paths.RootDir) {
		return ReadFileResult{}, fmt.Errorf("%w：%s", errSensitiveRead, resolved.Path)
	}
	data, err := files.ReadUserFilePath(resolved, args.Offset, maxBytes)
	if err != nil {
		return ReadFileResult{}, err
	}
	return ReadFileResult{
		Path: data.Path, Content: data.Content, Size: data.Size, TotalSize: data.TotalSize,
		Truncated: data.Truncated, NextOffset: data.NextOffset,
	}, nil
}

// readUserFileAll 读取完整内容，供 edit_file 在拿到编辑许可后使用；它不做
// 面向模型的截断，但仍然执行和 read_file 相同的路径与敏感文件限制。
func (t *fileTools) readUserFileAll(ctx agent.Context, rawPath string) (ReadFileResult, error) {
	files, ps := t.files, t.personal
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" || !filepath.IsAbs(rawPath) {
		return ReadFileResult{}, ErrInvalidArgs
	}
	if file, path, ok := personalFileForPath(ps, rawPath); ok {
		content, err := ps.Read(file)
		if err != nil {
			return ReadFileResult{}, err
		}
		return ReadFileResult{Path: path, Content: content, Size: int64(len(content)), TotalSize: int64(len(content))}, nil
	}
	if files == nil {
		return ReadFileResult{}, service.ErrNotImplemented
	}
	resolved, err := files.ResolveUserFilePath(ctx.SessionID(), rawPath)
	if err != nil {
		return ReadFileResult{}, err
	}
	if isSensitiveReadPath(resolved.Path, t.paths.RootDir) {
		return ReadFileResult{}, fmt.Errorf("%w：%s", errSensitiveRead, resolved.Path)
	}
	data, err := files.ReadUserFileAnywhere(ctx, resolved.Path)
	if err != nil {
		return ReadFileResult{}, err
	}
	return ReadFileResult{Path: data.Path, Content: data.Content, Size: data.Size, TotalSize: data.TotalSize}, nil
}

// windowReadContent 在内存中的字符串上复用与服务层相同的字节窗口语义。
func windowReadContent(content string, offset int64, maxBytes int) (string, int64, bool, int64, error) {
	total := int64(len(content))
	if offset < 0 || offset > total {
		return "", total, false, 0, fmt.Errorf("%w：offset 超出文件范围", ErrInvalidArgs)
	}
	if offset > 0 && offset < total && !utf8.RuneStart(content[offset]) {
		return "", total, false, 0, fmt.Errorf("%w：offset 必须位于 UTF-8 字符边界", ErrInvalidArgs)
	}
	chunk := content[offset:]
	if len(chunk) > maxBytes {
		n := maxBytes
		for n > 0 && !utf8.RuneStart(chunk[n]) {
			n--
		}
		chunk = chunk[:n]
	}
	if !utf8.ValidString(chunk) {
		return "", total, false, 0, fmt.Errorf("%w：文件不是有效的 UTF-8 文本", ErrInvalidArgs)
	}
	next := offset + int64(len(chunk))
	nextOffset := int64(0)
	if next < total {
		nextOffset = next
	}
	return chunk, total, offset > 0 || next < total, nextOffset, nil
}

// WriteFile 是 write_file 工具的落盘逻辑，按目标路径分两条路径处理：
//
//  1. 个人上下文文件（IDENTITY/SOUL/USER/MEMORY）：属于宿主状态而非交付物，
//     仅通过 contextfiles.Store 写真实文件（含白名单校验与原子替换），不留生成物快照。
//     IDENTITY/SOUL 会先展示修改前后 diff 并经用户批准，批准前不写盘；USER/MEMORY
//     只能走 memory 工具。默认不覆盖已有文件（返回错误），args.Overwrite 为 true
//     时才整份替换。
//
//  2. 普通文件：路径必须是绝对路径，且位于当前会话目录或用户主目录内（相对路径
//     与主目录之外的路径拒绝）。位于会话目录之外时，工具通过 ADK 的
//     RequestConfirmation 请求用户批准，首次调用不写盘；批准后 ADK 会用同样的
//     参数重新调用工具才写盘。写盘成功后登记 agent_session_files 索引，返回真实
//     路径、索引 ID 与字节数。
//
// 审批流程（Agent 设定文件和会话目录之外的普通文件）：
//  1. 首次调用 checkApproval 经 Guard 发出确认请求后立刻返回，不写盘；
//  2. ADK 发出 adk_request_confirmation 并暂停本轮，适配层把它作为 interrupt 交给界面；
//  3. 用户批准或拒绝，界面用 interrupt ID + {"confirmed": bool} 构造 Resume，在同一
//     会话重新调用 Runner.Run；
//  4. ADK 用相同参数再次调用本函数：批准时 ToolConfirmation.Confirmed 为 true 才写盘；
//     拒绝时 functiontool 在进入本函数前就返回 ErrConfirmationRejected。
//
// 路径为空或内容为空白时返回 ErrInvalidArgs；两类服务未就绪时返回 ErrNotImplemented。
func (t *fileTools) WriteFile(ctx agent.Context, args WriteFileArgs) (WriteFileResult, error) {
	files, ps := t.files, t.personal
	rawPath := strings.TrimSpace(args.Path)
	if rawPath == "" || strings.TrimSpace(args.Content) == "" {
		return WriteFileResult{}, ErrInvalidArgs
	}
	if err := rejectProtectedTarget(t.guard, rawPath); err != nil {
		return WriteFileResult{}, err
	}

	// 个人上下文是宿主状态，不是本轮交付物：只写真实文件，不留生成物快照。
	if file, path, ok := personalFileForPath(ps, rawPath); ok {
		if file == contextfiles.User || file == contextfiles.Memory {
			return WriteFileResult{}, memoryFileToolOnly(file)
		}
		before, exists, err := readPersonaFileSnapshot(file, path)
		if err != nil {
			return WriteFileResult{}, err
		}
		if !args.Overwrite && exists {
			return WriteFileResult{}, fmt.Errorf("ark/tools: 文件已存在，未覆盖：%s", rawPath)
		}
		if err := checkPersonaFileLength(file, args.Content); err != nil {
			return WriteFileResult{}, err
		}
		if exists && before == args.Content {
			// 内容完全相同，不必打扰用户。
			return WriteFileResult{Path: path, Size: int64(len(args.Content))}, nil
		}
		diff := buildFileDiff(path, before, args.Content)
		approved, pending, err := checkApproval(ctx, t.guard, domain.ToolWriteFile,
			map[string]any{"path": path, "content": args.Content, "overwrite": args.Overwrite},
			personaApprovalHint("写入", file, path, before, args.Content),
			map[string]any{
				"kind": domain.ApprovalKindFileDiff,
				"path": path,
				"file": string(file),
				"note": personaApprovalNote("写入", file, path),
				"diff": diff,
			},
			&approval.Constraints{ArgExact: map[string]any{"path": path, "overwrite": args.Overwrite}},
		)
		if err != nil {
			return WriteFileResult{}, err
		}
		if pending {
			return WriteFileResult{Path: path}, nil
		}
		if !approved {
			return WriteFileResult{}, fmt.Errorf("ark/tools: 用户拒绝了写入：%s", path)
		}
		if err := ps.Write(file, args.Content); err != nil {
			return WriteFileResult{}, err
		}
		recordFileDiff(ctx, diff)
		return WriteFileResult{Path: path, Size: int64(len(args.Content))}, nil
	}

	if files == nil {
		return WriteFileResult{}, service.ErrNotImplemented
	}
	if !filepath.IsAbs(rawPath) {
		return WriteFileResult{}, fmt.Errorf("%w：path 必须是绝对路径：%s", ErrInvalidArgs, rawPath)
	}
	resolved, err := files.ResolveUserFilePath(ctx.SessionID(), rawPath)
	if err != nil {
		return WriteFileResult{}, err
	}
	if err := rejectProtectedTarget(t.guard, resolved.Path); err != nil {
		return WriteFileResult{}, err
	}
	if !resolved.InSession {
		hint := fmt.Sprintf("写入会话目录外的文件：%s", resolved.Path)
		if args.Overwrite {
			hint = fmt.Sprintf("覆盖会话目录外的文件：%s", resolved.Path)
		}
		approved, pending, err := checkApproval(ctx, t.guard, domain.ToolWriteFile,
			map[string]any{"path": resolved.Path, "content": args.Content, "overwrite": args.Overwrite},
			hint,
			map[string]any{"path": resolved.Path, "overwrite": args.Overwrite},
			&approval.Constraints{ArgExact: map[string]any{"path": resolved.Path, "overwrite": args.Overwrite}},
		)
		if err != nil {
			return WriteFileResult{}, err
		}
		if pending {
			return WriteFileResult{Path: resolved.Path}, nil
		}
		if !approved {
			return WriteFileResult{}, fmt.Errorf("ark/tools: 用户拒绝了写入：%s", resolved.Path)
		}
	}
	before := readFileContentForDiff(resolved.Path)
	userFile, err := files.WriteUserFilePath(ctx, ctx.SessionID(), rawPath, strings.NewReader(args.Content), args.Overwrite)
	if err != nil {
		return WriteFileResult{}, err
	}
	recordFileDiff(ctx, buildFileDiff(userFile.Path, before, args.Content))

	return WriteFileResult{
		Path:   userFile.Path,
		FileID: userFile.FileID,
		Size:   userFile.Size,
	}, nil
}

func previewEditText(s string) string {
	s = strings.ReplaceAll(s, "\n", "\\n")
	runes := []rune(s)
	if len(runes) > 40 {
		return string(runes[:40]) + "..."
	}
	return s
}

// personaFileLimit 返回 Agent 设定文件的字符上限。
func personaFileLimit(file contextfiles.File) int {
	switch file {
	case contextfiles.Identity:
		return contextfiles.IdentityLimit
	case contextfiles.Soul:
		return contextfiles.SoulLimit
	default:
		return 0
	}
}

func checkPersonaFileLength(file contextfiles.File, content string) error {
	if limit := personaFileLimit(file); limit > 0 && utf8.RuneCountInString(content) > limit {
		return fmt.Errorf("%w：%s 最多 %d 字符，实际 %d", contextfiles.ErrTooLong, file, limit, utf8.RuneCountInString(content))
	}
	return nil
}

// readPersonaFileSnapshot 读取 Agent 设定文件的当前内容，只用于生成审批 diff，
// 不会像 Store.Read 那样在文件缺失时落盘默认内容。调用方已用 personalFileForPath
// 确认过 path 来自 contextfiles.Store 的白名单。
func readPersonaFileSnapshot(file contextfiles.File, path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("ark/tools: 检查 %s：%w", file, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("ark/contextfiles: %s 是符号链接，拒绝写入", file)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, fmt.Errorf("ark/tools: 读取 %s：%w", file, err)
	}
	return string(data), true, nil
}

// personaApprovalNote 是 Agent 设定文件审批的说明部分：明确目标文件和影响范围。
func personaApprovalNote(verb string, file contextfiles.File, path string) string {
	return fmt.Sprintf("将%s Agent 设定文件 %s（%s）。这会改变 Agent 之后会话中的行为。", verb, file, path)
}

// personaApprovalHint 是 Agent 设定文件写入/编辑的纯文本审批文案。结构化
// payload 里也有同一份 note 与 diff，界面优先渲染结构化 diff，这份文本留作
// 兼容回退和日志。
func personaApprovalHint(verb string, file contextfiles.File, path, before, after string) string {
	return personaApprovalNote(verb, file, path) + "\n\n" + approvalDiffText(before, after)
}

// readFileContentForDiff 在 write_file 覆盖前读取旧内容，只用于生成工具详情的
// diff。读不到时按空文件处理：diff 只是展示信息，不应阻止随后的写入本身。
func readFileContentForDiff(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// recordFileDiff 把成功写入/编辑后的 diff 放进本事件的 StateDelta，供 AG-UI
// 转换层附到工具结果事件上。它不会进入工具结果 JSON，也不影响模型上下文。
func recordFileDiff(ctx agent.Context, diff *domain.FileDiff) {
	if diff == nil || ctx == nil {
		return
	}
	diff.CallID = ctx.FunctionCallID()
	actions := ctx.Actions()
	if actions == nil {
		return
	}
	if actions.StateDelta == nil {
		actions.StateDelta = map[string]any{}
	}
	actions.StateDelta[domain.FileDiffStateKey] = diff
}

func applyFileEdits(content string, edits []FileEdit) (string, int, error) {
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

// EditFile 是 edit_file 工具的执行逻辑。
func (t *fileTools) EditFile(ctx agent.Context, args EditFileArgs) (EditFileResult, error) {
	files, ps := t.files, t.personal
	rawPath := strings.TrimSpace(args.Path)
	if rawPath == "" || len(args.Edits) == 0 {
		return EditFileResult{}, ErrInvalidArgs
	}
	if err := rejectProtectedTarget(t.guard, rawPath); err != nil {
		return EditFileResult{}, err
	}
	if file, _, ok := personalFileForPath(ps, rawPath); ok && (file == contextfiles.User || file == contextfiles.Memory) {
		return EditFileResult{}, memoryFileToolOnly(file)
	}
	// 编辑是先读后写：非个人文件在读取前就要求是会话目录或主目录内的绝对路径，
	// 与写回时的 WriteUserFilePath 约束一致；会话目录之外的目标首次不读不写，
	// 先由用户确认。个人文件的路径由 contextfiles.Store 的白名单管理；其中
	// IDENTITY/SOUL 在写盘前再展示 diff 请求用户批准，USER/MEMORY 已在更早处拒绝。
	if _, _, isPersonal := personalFileForPath(ps, rawPath); !isPersonal {
		if files == nil {
			return EditFileResult{}, service.ErrNotImplemented
		}
		if !filepath.IsAbs(rawPath) {
			return EditFileResult{}, fmt.Errorf("%w：path 必须是绝对路径：%s", ErrInvalidArgs, rawPath)
		}
		resolved, err := files.ResolveUserFilePath(ctx.SessionID(), rawPath)
		if err != nil {
			return EditFileResult{}, err
		}
		if err := rejectProtectedTarget(t.guard, resolved.Path); err != nil {
			return EditFileResult{}, err
		}
		if isSensitiveReadPath(resolved.Path, t.paths.RootDir) {
			return EditFileResult{}, fmt.Errorf("%w：%s", errSensitiveRead, resolved.Path)
		}
		if !resolved.InSession {
			approved, pending, err := checkApproval(ctx, t.guard, domain.ToolEditFile,
				map[string]any{"path": resolved.Path, "edits": args.Edits},
				fmt.Sprintf("编辑会话目录外的文件：%s（%d 处修改）", resolved.Path, len(args.Edits)),
				map[string]any{
					"path":  resolved.Path,
					"edits": len(args.Edits),
				},
				&approval.Constraints{ArgExact: map[string]any{"path": resolved.Path}},
			)
			if err != nil {
				return EditFileResult{}, err
			}
			if pending {
				return EditFileResult{Path: resolved.Path}, nil
			}
			if !approved {
				return EditFileResult{}, fmt.Errorf("ark/tools: 用户拒绝了编辑：%s", resolved.Path)
			}
		}
	}
	current, err := t.readUserFileAll(ctx, rawPath)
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
		if file == contextfiles.User || file == contextfiles.Memory {
			return EditFileResult{}, memoryFileToolOnly(file)
		}
		if err := checkPersonaFileLength(file, next); err != nil {
			return EditFileResult{}, err
		}
		diff := buildFileDiff(path, current.Content, next)
		approved, pending, err := checkApproval(ctx, t.guard, domain.ToolEditFile,
			map[string]any{"path": path, "edits": args.Edits},
			personaApprovalHint("编辑", file, path, current.Content, next),
			map[string]any{
				"kind":  domain.ApprovalKindFileDiff,
				"path":  path,
				"file":  string(file),
				"edits": len(args.Edits),
				"note":  personaApprovalNote("编辑", file, path),
				"diff":  diff,
			},
			&approval.Constraints{ArgExact: map[string]any{"path": path}},
		)
		if err != nil {
			return EditFileResult{}, err
		}
		if pending {
			return EditFileResult{Path: path}, nil
		}
		if !approved {
			return EditFileResult{}, fmt.Errorf("ark/tools: 用户拒绝了编辑：%s", path)
		}
		if err := ps.Write(file, next); err != nil {
			return EditFileResult{}, err
		}
		recordFileDiff(ctx, diff)
		return EditFileResult{Path: path, Replacements: replacements, Size: int64(len(next))}, nil
	}
	if files == nil {
		return EditFileResult{}, service.ErrNotImplemented
	}

	userFile, err := files.WriteUserFilePath(ctx, ctx.SessionID(), rawPath, strings.NewReader(next), true)
	if err != nil {
		return EditFileResult{}, err
	}
	recordFileDiff(ctx, buildFileDiff(userFile.Path, current.Content, next))
	return EditFileResult{
		Path:         userFile.Path,
		Replacements: replacements,
		Size:         userFile.Size,
		FileID:       userFile.FileID,
	}, nil
}

func memoryFileToolOnly(file contextfiles.File) error {
	return fmt.Errorf("ark/tools: %s 只能通过 memory 工具（add / replace / remove）修改", file)
}

// FileTools 构建文件读写与目录检索工具。
func FileTools(deps FileDeps) Group {
	if deps.Files == nil && deps.Personal == nil {
		return NewGroup()
	}
	t := &fileTools{files: deps.Files, personal: deps.Personal, paths: deps.Paths, guard: deps.Approval}
	b := newGroupBuilder(deps.Approval, deps.Policy)
	b.addFunc(functiontool.Config{
		Name:        domain.ToolReadFile,
		Description: "读取文本文件。path 必须是绝对路径，只能读取当前会话目录或用户主目录内的普通文件（位置见 <host_context> 与 <paths>）；敏感、凭据路径不可读取。单次最多 32KB，可能被截断；truncated=true 且 next_offset 非 0 时用 next_offset 继续，不要假设未返回内容。只在需要核对、引用或比较时调用，不要只凭文件名猜测内容。",
	}, t.ReadFile, readOnlyMeta())
	b.addFunc(functiontool.Config{
		Name:        domain.ToolEditFile,
		Description: "对已有文本文件做局部精确替换。path 必须是绝对路径，只能编辑当前会话目录或用户主目录内的普通文件，敏感路径不可编辑。先 read_file 获取原文；每个 old 必须完全匹配，默认只替换唯一命中处，replace_all 才替换全部。Agent 设定文件（IDENTITY.md / SOUL.md）按 <paths> 更新，不产生生成物，修改前展示 diff 并请求用户批准，批准前不会修改；其他文件登记生成物索引；会话目录外也会先请求用户批准。长期记忆与用户档案请用 memory 工具修改。",
	}, t.EditFile, writeMeta())
	b.addFunc(functiontool.Config{
		Name:        domain.ToolWriteFile,
		Description: "写入文本文件。path 必须是绝对路径，且只能是当前会话目录或用户主目录内的文件。默认不覆盖；更新已有文件需 overwrite=true。Agent 设定文件（IDENTITY.md / SOUL.md）只改真实文件、不产生生成物，内容受字符上限约束，写入前展示 diff 并请求用户批准，批准前不会写入；其他文件登记生成物索引；会话目录外也会先请求用户批准。长期记忆与用户档案请使用 memory 工具。",
	}, t.WriteFile, writeMeta())
	b.addFunc(functiontool.Config{
		Name:        domain.ToolListDirectory,
		Description: "列出目录直接子项（目录在前、按名称排序），返回 name、path、is_dir、size。path 省略默认当前会话目录，显式给出须为会话目录或主目录内绝对路径；敏感路径拒绝。默认跳过隐藏项和符号链接，include_hidden=true 可含隐藏项（敏感仍拒绝）。按名找文件用 glob，按内容找用 grep。",
	}, t.ListDirectory, readOnlyMeta())
	b.addFunc(functiontool.Config{
		Name:        domain.ToolGlob,
		Description: "按文件名模式递归找文件。path 省略默认当前会话目录，显式给出须为会话目录或主目录内绝对路径；默认跳过敏感、隐藏项、依赖目录（node_modules/vendor）和符号链接（include_hidden=true 可含隐藏项，敏感与依赖目录仍拒绝）。pattern 必填：不含 / 匹配文件名（*.md），含 / 匹配相对路径且支持 **（**/*.go）；max_results 默认 100、上限 200，truncated 表示还有更多。命中后用 read_file 核对。",
	}, t.GlobFiles, readOnlyMeta())
	b.addFunc(functiontool.Config{
		Name:        domain.ToolGrep,
		Description: "按正则或字面量逐行检索文本。path 规则同 glob，也可直接指向单个文件；跳过敏感/隐藏/依赖目录、符号链接与二进制文件。pattern 必填（Go 正则；literal=true 按纯文本，ignore_case=true 忽略大小写）；glob 可选，过滤文件名或相对路径。返回 path、从 1 起的行号 line 与行文本 text（长行截断）；max_results 默认 50、上限 100，truncated 表示还有更多，files_searched 为实际检索文件数。命中后用 read_file 看上下文。",
	}, t.GrepFiles, readOnlyMeta())
	return b.group()
}

// sensitiveReadDirs 是主目录内默认拒绝读取的目录（相对主目录、大小写不敏感）。
// 这是凭据与浏览器/系统隐私数据的最小集合；新增敏感目录时在这里扩展。
var sensitiveReadDirs = [][]string{
	{".ssh"},
	{".gnupg"},
	{".aws"},
	{".azure"},
	{".kube"},
	{".docker"},
	{".myark"},
	{".password-store"},
	{".config", "gcloud"},
	{".config", "gh"},
	{".config", "op"},
	{".config", "1password"},
	{".local", "share", "keyrings"},
	{"library", "keychains"},
	{"library", "cookies"},
	{"library", "safari"},
	{"library", "mail"},
	{"library", "messages"},
	{"library", "application support", "google", "chrome"},
	{"library", "application support", "brave software"},
	{"library", "application support", "firefox"},
	{"library", "application support", "microsoft edge"},
	{"library", "application support", "arc"},
	{"library", "application support", "1password"},
	{"library", "application support", "bitwarden"},
}

var sensitiveReadNames = map[string]struct{}{
	".netrc":             {},
	".npmrc":             {},
	".pypirc":            {},
	".git-credentials":   {},
	".zsh_history":       {},
	".bash_history":      {},
	".history":           {},
	".python_history":    {},
	".node_repl_history": {},
	".psql_history":      {},
	".mysql_history":     {},
	".htpasswd":          {},
	"id_rsa":             {},
	"id_dsa":             {},
	"id_ecdsa":           {},
	"id_ed25519":         {},
}

var sensitiveReadSuffixes = []string{
	".pem",
	".key",
	".p12",
	".pfx",
	".jks",
	".kdbx",
	".keystore",
	".ppk",
	".gpg",
}

// isSensitiveReadPath 判断解析后的路径是否属于默认拒绝读取的敏感位置。
// 只用于主目录内的普通文件；contextFiles 的四个文件在调用本函数前已经单独放行。
func isSensitiveReadPath(path, dataRoot string) bool {
	clean := filepath.Clean(path)

	if strings.TrimSpace(dataRoot) != "" {
		if pathWithin(canonicalReadPath(dataRoot), clean) {
			return true
		}
	}

	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return false
	}
	home = canonicalReadPath(home)
	rel, err := filepath.Rel(home, clean)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	parts := strings.Split(strings.ToLower(rel), string(filepath.Separator))
	for _, dir := range sensitiveReadDirs {
		if hasPathPrefix(parts, dir) {
			return true
		}
	}

	base := strings.ToLower(filepath.Base(clean))
	if _, ok := sensitiveReadNames[base]; ok {
		return true
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	for _, suffix := range sensitiveReadSuffixes {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

func canonicalReadPath(path string) string {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

func pathWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func hasPathPrefix(parts, prefix []string) bool {
	if len(parts) < len(prefix) {
		return false
	}
	for i := range prefix {
		if parts[i] != prefix[i] {
			return false
		}
	}
	return true
}
