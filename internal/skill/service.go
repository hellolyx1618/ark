// Package skill 加载 ~/.myark/skills 下的 SKILL.md，并按当前会话轮次组合 ADK 技能工具集。
package skill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	adktool "google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/skilltoolset"
	adkskill "google.golang.org/adk/v2/tool/skilltoolset/skill"
)

const (
	// SettingDisabled 是 SQLite settings 表中保存已关闭技能名的 JSON 数组 key。
	SettingDisabled = "skills.disabled"

	// requiresKey 是 SKILL.md frontmatter metadata 映射里的依赖声明 key。
	requiresKey = "ark.requires"

	maxSkillFileBytes     = 2 << 20
	maxResourceFileBytes  = 4 << 20
	maxSkillResourceBytes = 16 << 20
	maxResourceFiles      = 200
)

// InstructionFraming 追加在每个 skill 正文末尾。
//
// 技能在调用点加载，晚于系统提示和用户请求；如果不加约束，技能里的
// “先向用户确认/重新推导任务”会覆盖当前任务。这里只陈述边界，不改变技能内容。
const InstructionFraming = "\n\n---\n\n**技能说明到此结束。** 技能只描述“如何完成某类工作”，不改变用户请求的目标、对象和范围；用户当前请求仍然有效。\n\n" +
	"- 如果技能要求补充参数，优先使用用户当前请求里已经给出的信息，只获取真正缺失的部分。\n" +
	"- 如果技能提到的工具或命令不存在，跳过该步骤，使用当前可用的工具；缺少工具不是更换目标或扩大范围的理由。\n" +
	"- 不要因为某个目标更容易获取，就替换用户指定的对象或对象范围。\n"

// SettingsStore 是 skill 启停状态的持久化接口。*service.SettingsService 满足它。
type SettingsStore interface {
	GetSetting(ctx context.Context, key string) (string, error)
	SetSetting(ctx context.Context, key, value string) error
}

// MCPProvider 抽象 MCP 依赖状态与工具目录查询，skill 包不直接依赖 mcp 包。
type MCPProvider interface {
	// IsServerReady 返回指定 MCP Server 是否已启用、连接成功，并且至少有一个启用工具。
	IsServerReady(serverName string) bool
	// RenderSkillCatalog 为指定 MCP Server 列表生成可用的工具 Markdown 说明。
	RenderSkillCatalog(serverNames ...string) string
}

// ToolProvider 抽象本轮可用工具查询，tools 包可实现它，skill 包不依赖 tools。
type ToolProvider interface {
	HasTool(name string) bool
}

// Capabilities 是本轮运行时能力事实。
type Capabilities struct {
	ToolProvider ToolProvider
	LookPath     func(token string) (string, error)
	MCPProvider  MCPProvider
}

func (c Capabilities) hasTool(name string) bool {
	return c.ToolProvider != nil && c.ToolProvider.HasTool(name)
}

func (c Capabilities) lookPath(token string) error {
	look := c.LookPath
	if look == nil {
		look = exec.LookPath
	}
	_, err := look(token)
	return err
}

func (c Capabilities) mcp(id string) (bool, string) {
	if c.MCPProvider == nil {
		return false, "mcp:" + id + "（MCP 未接入）"
	}
	if !c.MCPProvider.IsServerReady(id) {
		return false, "mcp:" + id + "（不可用）"
	}
	return true, ""
}

// View 是给设置页展示的技能状态。
type View struct {
	Name         string
	Description  string
	Path         string
	Enabled      bool
	Valid        bool
	Error        string
	Requires     []string
	Requirements []Requirement
	Missing      []string
	Available    bool
}

// Requirement 是单条能力声明的求值结果，供设置页逐条展示状态。
type Requirement struct {
	Token  string
	OK     bool
	Reason string
}

// Dropped 记录因依赖不满足而没有进入本轮工具集的技能。
type Dropped struct {
	Name   string
	Reason string
}

// Result 是一轮技能加载结果。
type Result struct {
	Toolset adktool.Toolset
	Views   []View
	Dropped []Dropped
}

type entry struct {
	view         View
	frontmatter  *adkskill.Frontmatter
	instructions string
	resources    map[string][]byte
}

// Service 负责技能文件的扫描、校验、启停状态和 ADK Source 构造。
type Service struct {
	dir      string
	settings SettingsStore

	mu sync.Mutex // 串行化 skills.disabled 的读改写
}

func NewService(dir string, settings SettingsStore) *Service {
	return &Service{dir: dir, settings: settings}
}

// Load 扫描 skills 目录，构造本轮技能工具集。没有可用技能时 Toolset 为 nil。
func (s *Service) Load(ctx context.Context, caps Capabilities) (Result, error) {
	entries, views, err := s.scan(ctx, caps)
	if err != nil {
		return Result{}, err
	}
	result := Result{Views: views}

	inMemory := make([]adkskill.InMemorySkill, 0, len(entries))
	for _, e := range entries {
		if !e.view.Available {
			if e.view.Valid && e.view.Enabled && len(e.view.Missing) > 0 {
				result.Dropped = append(result.Dropped, Dropped{
					Name:   e.view.Name,
					Reason: unmetReason(e.view.Missing),
				})
			}
			continue
		}
		inMemory = append(inMemory, adkskill.InMemorySkill{
			Frontmatter:  e.frontmatter,
			Instructions: instructionsFor(e, caps),
			Resources:    e.resources,
		})
	}
	if len(inMemory) == 0 {
		return result, nil
	}

	source, err := adkskill.NewInMemorySource(inMemory...)
	if err != nil {
		return Result{}, fmt.Errorf("ark/skill: 构造内存 Source：%w", err)
	}
	ts, err := skilltoolset.New(ctx, skilltoolset.Config{Source: source})
	if err != nil {
		return Result{}, fmt.Errorf("ark/skill: 构造 skilltoolset：%w", err)
	}
	// 只暴露工具，不暴露 ProcessRequest：ADK 会通过 ProcessRequest 自动
	// 追加内置 skill 系统指令和技能清单，这里由 Ark 自己渲染提示词。
	result.Toolset = toolsOnlyToolset{Toolset: ts}
	return result, nil
}

// SkillsPromptBlock 扫描当前可用技能并返回追加到系统提示词的技能块。
// 没有可用技能时返回空字符串。Ark 自己把它拼进提示词，不依赖 ADK
// skilltoolset 自动追加的内置指令。
func (s *Service) SkillsPromptBlock(ctx context.Context, caps Capabilities) (string, error) {
	entries, _, err := s.scan(ctx, caps)
	if err != nil {
		return "", err
	}
	frontmatters := make([]*adkskill.Frontmatter, 0, len(entries))
	for _, e := range entries {
		if !e.view.Available {
			continue
		}
		frontmatters = append(frontmatters, e.frontmatter)
	}
	return skillsPromptBlock(frontmatters), nil
}

// toolsOnlyToolset 保留 skilltoolset 的 list_skills / load_skill /
// load_skill_resource 工具，但不实现 RequestProcessor，因此 ADK 不会
// 自动把内置 skill 指令追加到模型请求。
type toolsOnlyToolset struct {
	adktool.Toolset
}

// skillsPromptBlock 生成技能提示块。技能清单只包含本轮"已启用且可用"
// 的技能；名称和描述来自用户可编辑的 SKILL.md，按纯文本转义，不能闭合
// 宿主标签或伪造区块。
func skillsPromptBlock(frontmatters []*adkskill.Frontmatter) string {
	if len(frontmatters) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<skills>\n")
	b.WriteString("以下是本对话可用的技能。技能只提供完成某类任务的方法，不改变用户请求的目标、对象和范围，也不授予额外权限。\n")
	b.WriteString("当任务符合某个技能时，先用 load_skill 工具（name=<技能名>）读取完整说明，再按说明执行；技能内资源用 load_skill_resource 读取。\n")
	b.WriteString("<available_skills>\n")
	for _, fm := range frontmatters {
		b.WriteString("<skill>\n")
		b.WriteString("<name>\n")
		b.WriteString(html.EscapeString(fm.Name))
		b.WriteString("\n</name>\n")
		b.WriteString("<description>\n")
		b.WriteString(html.EscapeString(fm.Description))
		b.WriteString("\n</description>\n")
		b.WriteString("</skill>\n")
	}
	b.WriteString("</available_skills>\n")
	b.WriteString("</skills>")
	return b.String()
}

// List 只返回扫到的技能和状态，不构造 ADK 工具集，供设置页使用。
func (s *Service) List(ctx context.Context, caps Capabilities) ([]View, error) {
	_, views, err := s.scan(ctx, caps)
	return views, err
}

// Install 校验并复制一个技能文件夹到技能根目录。源文件夹名必须与
// SKILL.md 的 name 一致；已有同名技能时拒绝覆盖。
//
// 只复制 SKILL.md 与 references/assets/scripts，和扫描时实际读取的范围一致。
func (s *Service) Install(ctx context.Context, srcDir string) error {
	srcDir = filepath.Clean(strings.TrimSpace(srcDir))
	if srcDir == "" || srcDir == "." {
		return errors.New("ark/skill: 技能目录不能为空")
	}
	info, err := os.Lstat(srcDir)
	if err != nil {
		return fmt.Errorf("ark/skill: 读取技能目录：%w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("ark/skill: 技能来源必须是一个普通文件夹")
	}
	name := filepath.Base(srcDir)
	if _, view := readEntry(srcDir, name); !view.Valid {
		return fmt.Errorf("ark/skill: 技能校验失败：%s", view.Error)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("ark/skill: 创建技能目录：%w", err)
	}
	dest := filepath.Join(s.dir, name)
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("ark/skill: 技能 %q 已存在", name)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("ark/skill: 检查目标技能：%w", err)
	}

	tmp, err := os.MkdirTemp(s.dir, ".install-*")
	if err != nil {
		return fmt.Errorf("ark/skill: 创建临时技能目录：%w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmp)
		}
	}()

	if err := copyFile(filepath.Join(srcDir, "SKILL.md"), filepath.Join(tmp, "SKILL.md")); err != nil {
		return fmt.Errorf("ark/skill: 复制 SKILL.md：%w", err)
	}
	for _, sub := range []string{"references", "assets", "scripts"} {
		if err := copyTree(filepath.Join(srcDir, sub), filepath.Join(tmp, sub)); err != nil {
			return fmt.Errorf("ark/skill: 复制 %s：%w", sub, err)
		}
	}
	if _, view := readEntry(tmp, name); !view.Valid {
		return fmt.Errorf("ark/skill: 复制后的技能校验失败：%s", view.Error)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("ark/skill: 安装技能：%w", err)
	}
	cleanup = false
	return nil
}

// SetEnabled 写入 skills.disabled。默认全部启用，所以只存关闭的技能名。
func (s *Service) SetEnabled(ctx context.Context, name string, enabled bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("ark/skill: 技能名不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	disabled := map[string]bool{}
	if s.settings != nil {
		raw, err := s.settings.GetSetting(ctx, SettingDisabled)
		if err != nil {
			return fmt.Errorf("ark/skill: 读取技能开关：%w", err)
		}
		parsed, err := parseDisabled(raw)
		if err != nil {
			return fmt.Errorf("ark/skill: %s 格式错误：%w", SettingDisabled, err)
		}
		disabled = parsed
	}
	if enabled {
		delete(disabled, name)
	} else {
		disabled[name] = true
	}
	value, err := encodeDisabled(disabled)
	if err != nil {
		return err
	}
	if s.settings == nil {
		return nil
	}
	if err := s.settings.SetSetting(ctx, SettingDisabled, value); err != nil {
		return fmt.Errorf("ark/skill: 保存技能开关：%w", err)
	}
	return nil
}

func (s *Service) scan(ctx context.Context, caps Capabilities) ([]entry, []View, error) {
	disabled := map[string]bool{}
	if s.settings != nil {
		raw, err := s.settings.GetSetting(ctx, SettingDisabled)
		if err != nil {
			slog.Warn("ark/skill: 读取设置失败", "setting", SettingDisabled, "err", err)
		} else {
			parsed, parseErr := parseDisabled(raw)
			if parseErr != nil {
				slog.Warn("ark/skill: 设置格式错误，按未关闭处理", "setting", SettingDisabled, "err", parseErr)
			} else {
				disabled = parsed
			}
		}
	}

	dirEntries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("ark/skill: 读取技能目录：%w", err)
	}

	entries := make([]entry, 0, len(dirEntries))
	views := make([]View, 0, len(dirEntries))
	for _, de := range dirEntries {
		if !de.IsDir() {
			continue
		}
		// 安装过程的临时目录以 . 开头，不当作技能展示或加载。
		if strings.HasPrefix(de.Name(), ".") {
			continue
		}
		dir := filepath.Join(s.dir, de.Name())
		e, view := readEntry(dir, de.Name())
		view.Enabled = !disabled[de.Name()]
		if view.Valid {
			view.Requirements, view.Missing = evaluateRequires(view.Requires, caps)
		}
		view.Available = view.Valid && view.Enabled && len(view.Missing) == 0
		views = append(views, view)
		e.view = view
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].view.Name < entries[j].view.Name })
	sort.Slice(views, func(i, j int) bool { return views[i].Name < views[j].Name })
	return entries, views, nil
}

func readEntry(dir, name string) (entry, View) {
	view := View{Name: name, Path: dir}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		view.Error = "技能目录不存在或不是目录"
		return entry{}, view
	}
	if info.Mode()&os.ModeSymlink != 0 {
		view.Error = "技能目录不能是符号链接"
		return entry{}, view
	}

	skillPath := filepath.Join(dir, "SKILL.md")
	data, err := readFileLimited(skillPath, maxSkillFileBytes)
	if err != nil {
		view.Error = "读取 SKILL.md 失败：" + err.Error()
		return entry{}, view
	}
	fm, body, err := adkskill.ParseBytes(data)
	if err != nil {
		view.Error = "SKILL.md 校验失败：" + err.Error()
		return entry{}, view
	}
	if fm.Name != name {
		view.Error = fmt.Sprintf("目录名 %q 与 SKILL.md 的 name %q 不一致", name, fm.Name)
		return entry{}, view
	}
	view.Description = fm.Description
	view.Valid = true

	requires, err := parseRequires(fm.Metadata)
	if err != nil {
		view.Valid = false
		view.Error = err.Error()
		return entry{}, view
	}
	view.Requires = requires

	// 模型不需要看到 Ark 的依赖声明；allowed-tools 也不作为本版本的权限语义。
	fm.AllowedTools = nil
	if len(fm.Metadata) > 0 {
		delete(fm.Metadata, requiresKey)
		if len(fm.Metadata) == 0 {
			fm.Metadata = nil
		}
	}

	resources, err := readResources(dir)
	if err != nil {
		view.Valid = false
		view.Error = err.Error()
		return entry{}, view
	}

	return entry{
		view:         view,
		frontmatter:  fm,
		instructions: body,
		resources:    resources,
	}, view
}

func parseRequires(metadata map[string]string) ([]string, error) {
	if metadata == nil {
		return nil, nil
	}
	raw, ok := metadata[requiresKey]
	if !ok {
		return nil, nil
	}
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	if len(tokens) == 0 {
		return nil, fmt.Errorf("metadata.%s 格式错误：必须是非空的能力列表字符串", requiresKey)
	}
	for _, tok := range tokens {
		if strings.HasPrefix(tok, "mcp:") && strings.TrimSpace(strings.TrimPrefix(tok, "mcp:")) == "" {
			return nil, fmt.Errorf("metadata.%s 格式错误：mcp: 后缺少 server ID", requiresKey)
		}
	}
	return tokens, nil
}

func evaluateRequires(tokens []string, caps Capabilities) ([]Requirement, []string) {
	requirements := make([]Requirement, 0, len(tokens))
	missing := make([]string, 0)
	for _, tok := range tokens {
		switch {
		case tok == "shell" || tok == "bash" || tok == "run_command":
			if !caps.hasTool("run_command") {
				reason := "run_command（未注册）"
				requirements = append(requirements, Requirement{Token: tok, Reason: reason})
				missing = append(missing, reason)
			} else {
				requirements = append(requirements, Requirement{Token: tok, OK: true})
			}
		case strings.HasPrefix(tok, "mcp:"):
			id := strings.TrimPrefix(tok, "mcp:")
			ok, reason := caps.mcp(id)
			requirements = append(requirements, Requirement{Token: tok, OK: ok, Reason: reason})
			if !ok {
				missing = append(missing, reason)
			}
		default:
			if caps.hasTool(tok) {
				requirements = append(requirements, Requirement{Token: tok, OK: true})
				continue
			}
			if err := caps.lookPath(tok); err != nil {
				reason := tok + "（不是已注册工具，且 PATH 中不存在）"
				requirements = append(requirements, Requirement{Token: tok, Reason: reason})
				missing = append(missing, reason)
			} else {
				requirements = append(requirements, Requirement{Token: tok, OK: true})
			}
		}
	}
	return requirements, missing
}

func unmetReason(missing []string) string {
	return `unmet "requires:" — ` + strings.Join(missing, "; ")
}

func frameInstructions(body string) string {
	if strings.TrimSpace(body) == "" {
		return body
	}
	return strings.TrimRight(body, "\n") + InstructionFraming
}

// instructionsFor 把技能依赖的 MCP 工具目录追加到技能正文，再统一加边界说明。
func instructionsFor(e entry, caps Capabilities) string {
	body := e.instructions
	if catalog := renderMCPCatalog(caps.MCPProvider, e.view.Requirements); catalog != "" {
		if strings.TrimSpace(body) == "" {
			body = catalog
		} else {
			body = strings.TrimRight(body, "\n") + "\n\n" + catalog
		}
	}
	return frameInstructions(body)
}

func renderMCPCatalog(provider MCPProvider, requirements []Requirement) string {
	if provider == nil {
		return ""
	}
	ids := make([]string, 0)
	for _, req := range requirements {
		if strings.HasPrefix(req.Token, "mcp:") {
			if id := strings.TrimPrefix(req.Token, "mcp:"); id != "" {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return strings.TrimSpace(provider.RenderSkillCatalog(ids...))
}

func parseDisabled(raw string) (map[string]bool, error) {
	out := map[string]bool{}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return nil, err
	}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n != "" {
			out[n] = true
		}
	}
	return out, nil
}

func encodeDisabled(disabled map[string]bool) (string, error) {
	names := make([]string, 0, len(disabled))
	for name := range disabled {
		names = append(names, name)
	}
	sort.Strings(names)
	value, err := json.Marshal(names)
	if err != nil {
		return "", err
	}
	return string(value), nil
}

func readResources(dir string) (map[string][]byte, error) {
	resources := make(map[string][]byte)
	total := 0
	count := 0
	for _, resourceDir := range []string{"references", "assets", "scripts"} {
		root := filepath.Join(dir, resourceDir)
		info, err := os.Lstat(root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("读取技能资源目录 %s 失败：%w", resourceDir, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, fmt.Errorf("技能资源目录 %s 不能是符号链接或文件", resourceDir)
		}
		err = filepath.WalkDir(root, func(path string, de fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if de.IsDir() {
				return nil
			}
			if de.Type()&fs.ModeSymlink != 0 {
				return fmt.Errorf("技能资源不能是符号链接：%s", path)
			}
			info, err := de.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("技能资源必须是普通文件：%s", path)
			}
			count++
			if count > maxResourceFiles {
				return fmt.Errorf("技能资源文件超过 %d 个", maxResourceFiles)
			}
			data, err := readFileLimited(path, maxResourceFileBytes)
			if err != nil {
				return err
			}
			total += len(data)
			if total > maxSkillResourceBytes {
				return fmt.Errorf("技能资源总大小超过 %d 字节", maxSkillResourceBytes)
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			resources[filepath.ToSlash(rel)] = data
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(resources) == 0 {
		return nil, nil
	}
	return resources, nil
}

func copyTree(src, dst string) error {
	info, err := os.Lstat(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("技能来源目录不能是符号链接或文件")
	}
	return filepath.WalkDir(src, func(path string, de fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if de.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if de.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("技能资源不能是符号链接：%s", rel)
		}
		info, err := de.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("技能资源必须是普通文件：%s", rel)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return copyFile(path, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func readFileLimited(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s 超过 %d 字节限制", filepath.Base(path), limit)
	}
	return data, nil
}
