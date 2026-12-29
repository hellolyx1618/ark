package settings

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/hellolyx1618/ark/internal/llm"
)

// newConnectionID 是「新建连接」草稿在编辑区的标识。它不会写入设置；
// 保存时才会分配真正的连接 ID。
const newConnectionID = "__new__"

func connectionIndex(list []llm.Connection, id string) int {
	for i, conn := range list {
		if conn.ID == id {
			return i
		}
	}
	return -1
}

func connectionByID(list []llm.Connection, id string) (llm.Connection, bool) {
	if i := connectionIndex(list, id); i >= 0 {
		return list[i], true
	}
	return llm.Connection{}, false
}

// nextConnectionIDForList 分配一个列表里没用过的连接 ID。
func nextConnectionIDForList(list []llm.Connection) string {
	used := make(map[string]bool, len(list))
	for _, conn := range list {
		used[conn.ID] = true
	}
	for i := 1; ; i++ {
		id := fmt.Sprintf("conn-%d", i)
		if !used[id] && id != newConnectionID {
			return id
		}
	}
}

// connectionName 是连接在界面上的名称：用户填写的名称优先，否则使用
// 供应商名称。
func (m *Model) connectionName(conn llm.Connection) string {
	if name := strings.TrimSpace(conn.Name); name != "" {
		return name
	}
	return llm.ProviderLabel(conn.Provider)
}

// connectionTitle 是连接在摘要、提示与按钮标签中使用的完整名称。
func (m *Model) connectionTitle(conn llm.Connection) string {
	return conn.Title()
}

// connectionSummary 是连接行下方的说明：供应商、模型与自定义接口地址。
func (m *Model) connectionSummary(conn llm.Connection) string {
	return conn.Summary()
}

// loadConnection 把一条连接载入编辑区。它不改变当前生效的连接。
func (m *Model) loadConnection(conn llm.Connection) {
	// 载入会连同模型与地址一起设置；先记下供应商，让「切换供应商时
	// 带出默认模型与地址」的监听跳过这一次覆盖。
	m.skipProviderPreset = string(conn.Provider)
	m.Name.Set(conn.Name)
	m.Provider.Set(string(conn.Provider))
	m.Model.Set(conn.Model)
	m.BaseURL.Set(conn.BaseURL)
	m.APIKey.Set(conn.APIKey)
	m.EditingConnection.Set(conn.ID)
	m.ConvSaved.Set(connectionKey(conn.Name, string(conn.Provider), conn.Model, conn.BaseURL, conn.APIKey))
}

// editConnection 打开一条已保存连接的编辑区，不改变当前生效的连接。
func (m *Model) editConnection(id string) {
	conn, ok := connectionByID(m.Connections.Peek(), id)
	if !ok {
		return
	}
	m.loadConnection(conn)
	m.Status.Set("")
}

// cancelConversationEdit 关闭编辑区，丢弃尚未保存的草稿。
func (m *Model) cancelConversationEdit() {
	m.EditingConnection.Set("")
	m.Status.Set("")
}

// connectionActionsDisabled 表示连接行上的操作暂不可用：正在保存，或
// 已有编辑表单打开。单表单编辑时先保存或取消，避免未保存的草稿被
// 另一次操作悄悄丢掉。
func (m *Model) connectionActionsDisabled() bool {
	return m.ConvSaving.Get() || m.EditingConnection.Get() != ""
}

// startNewConnection 打开一张新建连接的空表，填入默认供应商的预设。
func (m *Model) startNewConnection() {
	defaults := m.registry.Default()
	conn := llm.Connection{
		ID:       newConnectionID,
		Provider: defaults.ID,
		Model:    defaults.DefaultModel,
		BaseURL:  defaults.DefaultBaseURL,
	}
	m.loadConnection(conn)
	// 新建草稿没有已保存版本，让保存状态显示未保存。
	m.ConvSaved.Set("")
	m.Status.Set("")
}

// activateConnection 把一条已保存的连接设为当前对话模型。旧版单连接设置
// 同步改写，Agent 下一次请求就会使用它。
func (m *Model) activateConnection(id string) {
	if m.settings == nil {
		m.Status.Set("未接入服务，设置未保存")
		return
	}
	if m.ConvSaving.Peek() {
		return
	}
	list := m.Connections.Peek()
	conn, ok := connectionByID(list, id)
	if !ok || m.ActiveConnection.Peek() == id {
		return
	}
	title := m.connectionTitle(conn)
	c := ui.Current()
	m.ConvSaving.Set(true)
	m.Status.Set("正在切换…")
	go func() {
		status := "已切换当前连接：" + title
		failed := false
		ctx := context.Background()
		if err := llm.SaveConnections(ctx, m.settings, list, id); err != nil {
			status = "切换失败：" + err.Error()
			failed = true
		} else if err := llm.SaveActiveSettings(ctx, m.settings, conn); err != nil {
			status = "切换失败：" + err.Error()
			failed = true
		}
		c.Post(func() {
			m.ConvSaving.Set(false)
			if !failed {
				m.ActiveConnection.Set(id)
				m.ActiveProvider.Set(string(conn.Provider))
				m.ActiveModel.Set(conn.Model)
			}
			m.Status.Set(status)
		})
	}()
}

// SetActiveConnection 切换当前对话模型连接。对话输入框的模型切换与设置页
// 的「设为当前」共用这套逻辑。
func (m *Model) SetActiveConnection(id string) {
	m.activateConnection(id)
}

// deleteConnection 删除一条已保存的连接。删除的是当前生效连接时，把
// 第一条剩下的连接设为当前；不允许删到一条都不剩。
func (m *Model) deleteConnection(id string) {
	if m.settings == nil {
		m.Status.Set("未接入服务，设置未保存")
		return
	}
	if m.ConvSaving.Peek() {
		return
	}
	list := m.Connections.Peek()
	index := connectionIndex(list, id)
	if index < 0 {
		return
	}
	if len(list) <= 1 {
		m.Status.Set("至少保留一个连接")
		return
	}
	removed := list[index]
	next := make([]llm.Connection, 0, len(list)-1)
	for i, conn := range list {
		if i != index {
			next = append(next, conn)
		}
	}
	activeID := m.ActiveConnection.Peek()
	if activeID == id {
		activeID = next[0].ID
	}
	active, ok := connectionByID(next, activeID)
	if !ok {
		active = next[0]
		activeID = active.ID
	}
	c := ui.Current()
	m.ConvSaving.Set(true)
	m.Status.Set("正在删除…")
	go func() {
		status := "已删除连接：" + m.connectionTitle(removed)
		failed := false
		ctx := context.Background()
		if err := llm.SaveConnections(ctx, m.settings, next, activeID); err != nil {
			status = "删除失败：" + err.Error()
			failed = true
		} else if err := llm.SaveActiveSettings(ctx, m.settings, active); err != nil {
			status = "删除失败：" + err.Error()
			failed = true
		}
		c.Post(func() {
			m.ConvSaving.Set(false)
			if !failed {
				m.Connections.Set(next)
				m.ActiveConnection.Set(activeID)
				m.ActiveProvider.Set(string(active.Provider))
				m.ActiveModel.Set(active.Model)
				if m.EditingConnection.Peek() == id {
					m.EditingConnection.Set("")
				}
			}
			m.Status.Set(status)
		})
	}()
}

// 以下方法让 settings.Model 结构性满足 chat.ModelSwitcher；
// 设置模块不引用 chat，编译期一致性断言放在 app 装配层。

func (m *Model) ActiveModelLabel() *ui.Signal[string] { return m.ActiveModel }

func (m *Model) ActiveProviderLabel() *ui.Signal[string] { return m.ActiveProvider }

func (m *Model) ConnectionList() *ui.Signal[[]llm.Connection] { return m.Connections }

func (m *Model) CurrentConnection() *ui.Signal[string] { return m.ActiveConnection }

func (m *Model) ConnectionSaving() *ui.Signal[bool] { return m.ConvSaving }
