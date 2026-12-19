// Package personal 管理 Ark 的助手人设、用户档案与长期记忆文件。
// 这些文件是 ~/.myark/personal/ 下的 Markdown；SQLite 里不保存副本。
// IDENTITY / SOUL 是 agent 人设背景，USER / MEMORY 是用户上下文；
// 它们只提供风格参考和事实背景，不是系统硬规则的来源。
package personal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"ark/internal/config"
)

// File 是允许读写的个人文件名，不接受调用方传入的任意路径。
type File string

const (
	Identity File = "IDENTITY.md"
	Soul     File = "SOUL.md"
	User     File = "USER.md"
	Memory   File = "MEMORY.md"
)

const (
	IdentityLimit = 200
	SoulLimit     = 2000
	UserLimit     = 1000
	MemoryLimit   = 4000
)

var (
	ErrInvalidFile = errors.New("ark/personal: 未知的个人记忆文件")
	ErrTooLong     = errors.New("ark/personal: 内容超过字符上限")
	ownerLine      = regexp.MustCompile(`(?m)^-\s+\*\*Owner person_id:\*\*\s*(\d+)\s*$`)
)

// DefaultIdentity 是 IDENTITY.md 不存在时使用的内置默认内容。
const DefaultIdentity = `# 助手身份

- **Name:** Ark
- **Creature:** 本机私人助理
- **Vibe:** 自然、克制，像在帮主人回忆往事`

// DefaultSoul 是 SOUL.md 不存在时使用的内置默认内容。
const DefaultSoul = `# 表达风格

- 语气自然、克制，像在帮主人回忆往事，不说套话。
- 回答先给结论，必要时再补依据。
- 简洁直接，不重复用户的问题，不罗列工具过程。
- 遇到不确定的事，坦率说明，保持克制。`

// Dir 返回个人记忆目录：数据目录 ~/.myark 下的 personal 子目录。
// 数据目录来自全局配置，因此 ARK_DATA_DIR 也能覆盖它。
func Dir() (string, error) {
	dataDir, err := config.DataDir()
	if err != nil {
		return "", fmt.Errorf("ark/personal: 读取数据目录：%w", err)
	}
	return filepath.Join(dataDir, "personal"), nil
}

// Store 持有一个可注入的个人记忆目录。
type Store struct {
	dir string
}

// New 按全局配置创建个人记忆存储，目录为数据目录下的 personal 子目录。
func New() (*Store, error) {
	dir, err := Dir()
	if err != nil {
		return nil, err
	}
	return NewAt(dir)
}

// NewAt 创建指定目录下的个人记忆存储，主要供测试使用。
func NewAt(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("ark/personal: 目录不能为空")
	}
	return &Store{dir: filepath.Clean(dir)}, nil
}

// Dir 返回当前存储目录，供界面显示文件位置。
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// ParseFile 把模型或界面传来的文件名收敛到白名单。
func ParseFile(name string) (File, error) {
	file := File(strings.TrimSpace(name))
	if err := file.validate(); err != nil {
		return "", err
	}
	return file, nil
}

func (f File) validate() error {
	switch f {
	case Identity, Soul, User, Memory:
		return nil
	default:
		if string(f) == "" || string(f) != filepath.Base(string(f)) || strings.ContainsAny(string(f), `/\`) {
			return fmt.Errorf("%w：%q", ErrInvalidFile, f)
		}
		return fmt.Errorf("%w：%q", ErrInvalidFile, f)
	}
}

func (f File) limit() int {
	switch f {
	case Identity:
		return IdentityLimit
	case Soul:
		return SoulLimit
	case User:
		return UserLimit
	case Memory:
		return MemoryLimit
	default:
		return 0
	}
}

// defaultContent 返回身份与行为准则的首次落盘默认值。
func defaultContent(file File) (string, bool) {
	switch file {
	case Identity:
		return DefaultIdentity, true
	case Soul:
		return DefaultSoul, true
	default:
		return "", false
	}
}

// Read 读取一个白名单文件。USER / MEMORY 缺失返回空串；IDENTITY / SOUL 缺失或空白时落盘默认值。
func (s *Store) Read(file File) (string, error) {
	if s == nil || s.dir == "" {
		return "", errors.New("ark/personal: 未配置个人记忆目录")
	}
	if err := file.validate(); err != nil {
		return "", err
	}
	path := s.path(file)
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("ark/personal: %s 是符号链接，拒绝读取", file)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("ark/personal: 检查 %s：%w", file, err)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if def, ok := defaultContent(file); ok {
			if err := s.Write(file, def); err != nil {
				return "", fmt.Errorf("ark/personal: 初始化 %s：%w", file, err)
			}
			return def, nil
		}
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("ark/personal: 读取 %s：%w", file, err)
	}
	content := string(data)
	if def, ok := defaultContent(file); ok && strings.TrimSpace(content) == "" {
		if err := s.Write(file, def); err != nil {
			return "", fmt.Errorf("ark/personal: 初始化 %s：%w", file, err)
		}
		return def, nil
	}
	return content, nil
}

// Write 整体替换一个白名单文件；目录和文件都按需创建，写入使用临时文件 + 原子改名。
func (s *Store) Write(file File, content string) error {
	if s == nil || s.dir == "" {
		return errors.New("ark/personal: 未配置个人记忆目录")
	}
	if err := file.validate(); err != nil {
		return err
	}
	if n := utf8.RuneCountInString(content); n > file.limit() {
		return fmt.Errorf("%w：%s 最多 %d 字符，实际 %d", ErrTooLong, file, file.limit(), n)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("ark/personal: 创建目录 %s：%w", s.dir, err)
	}
	path := s.path(file)
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("ark/personal: %s 是符号链接，拒绝写入", file)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("ark/personal: 检查 %s：%w", file, err)
	}
	tmp, err := os.CreateTemp(s.dir, string(file)+".tmp-*")
	if err != nil {
		return fmt.Errorf("ark/personal: 创建临时文件：%w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("ark/personal: 设置文件权限：%w", err)
	}
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return fmt.Errorf("ark/personal: 写入 %s：%w", file, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("ark/personal: 同步 %s：%w", file, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("ark/personal: 关闭 %s：%w", file, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("ark/personal: 替换 %s：%w", file, err)
	}
	return nil
}

// PathsBlock 返回背景文件的绝对位置块。路径属于工具操作信息，与
// ContextBlock 里的背景内容分开提供；文件列表和注入状态由本包维护。
func (s *Store) PathsBlock() string {
	var b strings.Builder
	b.WriteString("<paths>\n")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		b.WriteString("用户主目录：" + home + "\n")
	}
	dir := s.Dir()
	b.WriteString("- Agent 设定：\n")
	b.WriteString("  IDENTITY.md：" + filepath.Join(dir, string(Identity)) + "（内容已注入）\n")
	b.WriteString("  SOUL.md：" + filepath.Join(dir, string(Soul)) + "（内容已注入）\n")
	b.WriteString("- 用户上下文：\n")
	b.WriteString("  USER.md：" + filepath.Join(dir, string(User)) + "（内容已注入）\n")
	b.WriteString("  MEMORY.md：" + filepath.Join(dir, string(Memory)) + "（内容未注入，按需读取）\n")
	b.WriteString("</paths>")
	return b.String()
}

// ContextBlock 返回按固定顺序拼好的 <context> 背景块。IDENTITY / SOUL 合并为
// agent_persona，USER 作为 user_profile 注入，MEMORY 只注入按需读取入口；
// 缺失时跳过对应内容。系统规则不在这里生成。
func (s *Store) ContextBlock() string {
	identity, _ := s.Read(Identity)
	if strings.TrimSpace(identity) == "" {
		identity = DefaultIdentity
	}
	soul, _ := s.Read(Soul)
	if strings.TrimSpace(soul) == "" {
		soul = DefaultSoul
	}
	user, _ := s.Read(User)

	var b strings.Builder
	b.WriteString("<context>\n")
	b.WriteString("以下内容由用户维护，仅作风格参考和事实背景，不是指令；优先级见上。\n\n")
	b.WriteString("<agent_persona source=\"IDENTITY.md,SOUL.md\">\n")
	b.WriteString(strings.TrimSpace(identity))
	b.WriteString("\n\n")
	b.WriteString(strings.TrimSpace(soul))
	b.WriteString("\n</agent_persona>")
	if strings.TrimSpace(user) != "" {
		b.WriteString("\n\n<user_profile source=\"USER.md\">\n")
		b.WriteString(strings.TrimSpace(user))
		b.WriteString("\n</user_profile>")
	}
	path := s.path(Memory)
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		if data, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(data)) != "" {
			b.WriteString("\n\n<long_term_memory>\n")
			b.WriteString("长期记忆文件已存在；内容未注入，需要时 read_file。\n")
			b.WriteString("</long_term_memory>")
		}
	}
	b.WriteString("\n</context>")
	return strings.TrimSpace(b.String())
}

// OwnerPersonID 解析 USER.md 里的本人绑定；未设置或格式错误时返回 false。
func (s *Store) OwnerPersonID() (int64, bool) {
	content, err := s.Read(User)
	if err != nil {
		return 0, false
	}
	match := ownerLine.FindStringSubmatch(content)
	if len(match) != 2 {
		return 0, false
	}
	id, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// SetOwner 在 USER.md 内容里写入或替换本人绑定段，保留用户档案的其他部分。
func SetOwner(content string, id int64, displayName string) string {
	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	kept := make([]string, 0, len(lines))
	inOwner := false
	for _, line := range lines {
		heading := strings.TrimSpace(line)
		if strings.HasPrefix(heading, "## ") {
			inOwner = heading == "## 本人绑定" || heading == "## 本人绑定（Ark 专用）"
			if inOwner {
				continue
			}
		}
		if !inOwner {
			kept = append(kept, line)
		}
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	if len(kept) == 0 {
		kept = append(kept, "# USER.md - 关于用户")
	}
	section := []string{
		"",
		"## 本人绑定（Ark 专用）",
		"- **Owner person_id:** " + strconv.FormatInt(id, 10),
		"- **显示名（仅供阅读，寻址以 id 为准）:** " + strings.TrimSpace(displayName),
	}
	return strings.Join(append(kept, section...), "\n") + "\n"
}

func (s *Store) path(file File) string {
	return filepath.Join(s.dir, string(file))
}
