// Package memory 是长期记忆与用户档案的 Markdown 编辑器模块。
//
// 两份额外文件仍由 contextfiles.Store 读写：MEMORY.md 与 USER.md 都在
// ~/.myark/memories/。这里不做结构化解析，显示与保存的都是 Markdown 原文。
package memory

import (
	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/contextfiles"
)

// Model 是记忆模块的状态。store 可以为 nil：页面仍可打开，但读写不可用。
type Model struct {
	store *contextfiles.Store

	Memory    *ui.Signal[string]
	User      *ui.Signal[string]
	MemoryMsg *ui.Signal[string]
	UserMsg   *ui.Signal[string]

	// ClearOpen 控制清空长期记忆的确认对话框。
	ClearOpen *ui.Signal[bool]
}

// NewModel 创建记忆模块。
func NewModel(store *contextfiles.Store) *Model {
	return &Model{
		store:     store,
		Memory:    ui.NewSignal(""),
		User:      ui.NewSignal(""),
		MemoryMsg: ui.NewSignal(""),
		UserMsg:   ui.NewSignal(""),
		ClearOpen: ui.NewSignal(false),
	}
}

// load 读取两份 Markdown 原文。它只在进入记忆页时调用，不在编辑过程中覆盖输入。
func (m *Model) load(c *ui.Context) {
	if m.store == nil {
		return
	}
	memory, memoryErr := m.store.Read(contextfiles.Memory)
	user, userErr := m.store.Read(contextfiles.User)
	c.Post(func() {
		if memoryErr != nil {
			m.MemoryMsg.Set("读取长期记忆失败：" + memoryErr.Error())
		} else {
			m.Memory.Set(memory)
		}
		if userErr != nil {
			m.UserMsg.Set("读取用户档案失败：" + userErr.Error())
		} else {
			m.User.Set(user)
		}
		m.ClearOpen.Set(false)
	})
}

// save 把一个 Markdown 文件写回磁盘。字符上限、原子替换都沿用 contextfiles.Store。
func (m *Model) save(file contextfiles.File, value *ui.Signal[string], msg *ui.Signal[string], name string) {
	if m.store == nil {
		msg.Set("记忆目录未接入，设置未保存")
		return
	}
	c := ui.Current()
	content := value.Peek()
	go func() {
		err := m.store.Write(file, content)
		c.Post(func() {
			if err != nil {
				msg.Set("保存失败：" + err.Error())
				return
			}
			msg.Set(name + "已保存；新对话开始时生效")
		})
	}()
}

func (m *Model) saveMemory() {
	m.save(contextfiles.Memory, m.Memory, m.MemoryMsg, "长期记忆")
}

func (m *Model) saveUser() {
	m.save(contextfiles.User, m.User, m.UserMsg, "用户档案")
}

// confirmClear 在用户确认后清空长期记忆文件。
func (m *Model) confirmClear(c *ui.Context) {
	if m.store == nil {
		m.MemoryMsg.Set("记忆目录未接入，设置未保存")
		m.ClearOpen.Set(false)
		return
	}
	go func() {
		err := m.store.Write(contextfiles.Memory, "")
		c.Post(func() {
			m.ClearOpen.Set(false)
			if err != nil {
				m.MemoryMsg.Set("清空失败：" + err.Error())
				return
			}
			m.Memory.Set("")
			m.MemoryMsg.Set("长期记忆已清空；新对话开始时生效")
		})
	}()
}
