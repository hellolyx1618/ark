package media

import (
	"context"
	"fmt"
	"sort"

	"github.com/egoist/mygo/ui"

	"ark/internal/uikit"
)

func (m *Model) favoriteOf(id int64) bool {
	for _, item := range m.Items.Peek() {
		if item.ID == id {
			return item.Favorite
		}
	}
	return false
}

// setFavoriteLocal 在服务写入成功后更新本地列表，避免为了一个心形重新拉一次全库。
func (m *Model) setFavoriteLocal(ids []int64, favorite bool) {
	if len(ids) == 0 {
		return
	}
	set := make(map[int64]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	items := m.Items.Peek()
	next := append([]Item(nil), items...)
	for i := range next {
		if set[next[i].ID] {
			next[i].Favorite = favorite
		}
	}
	m.Items.Set(next)
}

func (m *Model) toggleFavorite(c *ui.Context, id int64) {
	if m.photos == nil {
		c.Toast("媒体库服务不可用")
		return
	}
	favorite := !m.favoriteOf(id)
	ids := []int64{id}
	go func() {
		err := m.photos.SetPhotosFavorite(context.Background(), ids, favorite)
		c.Post(func() {
			if err != nil {
				c.Toast("收藏失败：" + uikit.Truncate(err.Error(), 100))
				return
			}
			m.setFavoriteLocal(ids, favorite)
			if favorite {
				c.Toast("已收藏这张照片")
			} else {
				c.Toast("已取消收藏")
			}
		})
	}()
}

func (m *Model) favoriteSelected(c *ui.Context) {
	if m.photos == nil {
		c.Toast("媒体库服务不可用")
		return
	}
	ids := selectedIDs(m.Selected.Peek())
	if len(ids) == 0 {
		return
	}
	go func() {
		err := m.photos.SetPhotosFavorite(context.Background(), ids, true)
		c.Post(func() {
			if err != nil {
				c.Toast("收藏失败：" + uikit.Truncate(err.Error(), 100))
				return
			}
			m.setFavoriteLocal(ids, true)
			m.clearSelection()
			c.Toast(fmt.Sprintf("已收藏 %d 张照片", len(ids)))
		})
	}()
}

// selectedIDs 把选择集变成排序后的 ID 列表，方便日志与测试断言。
func selectedIDs(set map[int64]bool) []int64 {
	ids := make([]int64, 0, len(set))
	for id, on := range set {
		if on {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// askTrashSelected 打开批量删除确认框。
func (m *Model) askTrashSelected() {
	ids := selectedIDs(m.Selected.Peek())
	if len(ids) == 0 {
		return
	}
	m.DeleteIDs.Set(ids)
	m.DeleteConfirmOpen.Set(true)
}

// askTrashOne 是详情里删除单张照片的入口。
func (m *Model) askTrashOne(id int64) {
	m.DeleteIDs.Set([]int64{id})
	m.DeleteConfirmOpen.Set(true)
}

func (m *Model) cancelTrash() {
	m.DeleteConfirmOpen.Set(false)
	m.DeleteIDs.Set(nil)
}

// confirmTrash 确认后把照片移入最近删除。只写媒体库的 deleted_at 标记，不删原文件。
func (m *Model) confirmTrash(c *ui.Context) {
	ids := append([]int64(nil), m.DeleteIDs.Peek()...)
	m.cancelTrash()
	if len(ids) == 0 {
		return
	}
	if m.photos == nil {
		c.Toast("媒体库服务不可用")
		return
	}
	go func() {
		err := m.photos.TrashPhotos(context.Background(), ids)
		c.Post(func() {
			if err != nil {
				c.Toast("移入最近删除失败：" + uikit.Truncate(err.Error(), 100))
				return
			}
			remove := make(map[int64]bool, len(ids))
			for _, id := range ids {
				remove[id] = true
			}
			items := m.Items.Peek()
			next := make([]Item, 0, len(items))
			for _, item := range items {
				if !remove[item.ID] {
					next = append(next, item)
				}
			}
			m.Items.Set(next)
			m.clearSelection()
			if m.DetailOpen.Peek() && remove[m.DetailID.Peek()] {
				m.closeDetail()
			}
			c.Toast(fmt.Sprintf("已移入最近删除（%d 张）", len(ids)))
		})
	}()
}

// openTrash 打开最近删除面板并读取列表。
func (m *Model) openTrash(c *ui.Context) {
	m.FilterOpen.Set(false)
	m.TrashOpen.Set(true)
	m.loadTrash(c)
}

func (m *Model) loadTrash(c *ui.Context) {
	if m.photos == nil {
		m.TrashLoading.Set(false)
		m.TrashItems.Set(nil)
		return
	}
	m.TrashLoading.Set(true)
	go func() {
		items, err := m.photos.ListTrashedPhotos(context.Background())
		c.Post(func() {
			m.TrashLoading.Set(false)
			if err != nil {
				c.Toast("读取最近删除失败：" + uikit.Truncate(err.Error(), 100))
				return
			}
			m.TrashItems.Set(items)
		})
	}()
}

// restoreTrash 把一张照片从最近删除恢复，并刷新媒体库和最近删除列表。
func (m *Model) restoreTrash(c *ui.Context, id int64) {
	if m.photos == nil {
		c.Toast("媒体库服务不可用")
		return
	}
	go func() {
		err := m.photos.RestorePhotos(context.Background(), []int64{id})
		c.Post(func() {
			if err != nil {
				c.Toast("恢复失败：" + uikit.Truncate(err.Error(), 100))
				return
			}
			c.Toast("已恢复到媒体库")
			m.Refresh()
			m.loadTrash(c)
		})
	}()
}

// allSelectedVisible 报告当前结果是否已经全部选中（批量条用）。
func (m *Model) allSelectedVisible() bool {
	items := m.visibleItems()
	if len(items) == 0 {
		return false
	}
	sel := m.Selected.Peek()
	for _, item := range items {
		if !sel[item.ID] {
			return false
		}
	}
	return true
}

// selectedVisibleCount 报告当前选择集里仍在可见结果内的数量（用于显示）。
func (m *Model) selectedVisibleCount() int {
	items := m.visibleItems()
	sel := m.Selected.Peek()
	n := 0
	for _, item := range items {
		if sel[item.ID] {
			n++
		}
	}
	return n
}
