package media

// Selected 记录多选的照片 ID 集合；界面上的选择态、底部批量条都读它。
func (m *Model) toggleSelected(id int64) {
	m.Selected.Update(func(set map[int64]bool) map[int64]bool {
		next := make(map[int64]bool, len(set)+1)
		for key, value := range set {
			next[key] = value
		}
		if next[id] {
			delete(next, id)
		} else {
			next[id] = true
		}
		return next
	})
}

func (m *Model) clearSelection() {
	if len(m.Selected.Peek()) > 0 {
		m.Selected.Set(map[int64]bool{})
	}
}

// selectAllVisible 选中当前筛选 / 搜索结果里的全部照片。
func (m *Model) selectAllVisible() {
	next := make(map[int64]bool)
	for _, item := range m.visibleItems() {
		next[item.ID] = true
	}
	m.Selected.Set(next)
}

// photoClicked 是点照片主体时的行为：已有选择项时继续多选，否则打开详情。
// 这是原型确认过的交互：多选模式下点图片不误开详情。
func (m *Model) photoClicked(id int64) {
	if len(m.Selected.Peek()) > 0 {
		m.toggleSelected(id)
		return
	}
	m.openDetail(id)
}

func (m *Model) openDetail(id int64) {
	m.DetailID.Set(id)
	m.DetailOpen.Set(true)
	m.SearchOpen.Set(false)
	m.FilterOpen.Set(false)
}

func (m *Model) closeDetail() {
	m.DetailOpen.Set(false)
}

// detailOrder 是详情里「上一张 / 下一张」的顺序：与当前时间轴的显示顺序一致
// （日期从新到旧，同一天从早到晚），而不是底层列表按时间倒序的原始顺序。
func (m *Model) detailOrder() []Item {
	var out []Item
	for _, year := range groupTimeline(m.visibleItems()) {
		for _, day := range year.Days {
			out = append(out, day.Items...)
		}
	}
	return out
}

// stepDetail 在当前可见结果里前后翻一张；到头后回到另一端。
func (m *Model) stepDetail(delta int) {
	order := m.detailOrder()
	if len(order) == 0 {
		return
	}
	index := -1
	id := m.DetailID.Peek()
	for i, item := range order {
		if item.ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	index = (index + delta + len(order)) % len(order)
	m.DetailID.Set(order[index].ID)
}
