package uistore

import "sort"

// SelectionSet 是零值可用的通用多选状态集合，支持单项切换、全选/反选、区间连选、失效清理与按展示序提取。
// 不依赖任何 UI 或业务包，可在各模块 UI 状态中直接以值字段嵌入。
type SelectionSet struct {
	items  map[string]bool
	anchor string
}

// Has 判断指定 ID 当前是否处于选中状态。
func (s *SelectionSet) Has(id string) bool {
	if s == nil || len(s.items) == 0 {
		return false
	}
	return s.items[id]
}

// Count 返回当前已选条目总数。
func (s *SelectionSet) Count() int {
	if s == nil {
		return 0
	}
	return len(s.items)
}

// CountIn 返回在给定可见 ID 列表中被选中的条目数。
func (s *SelectionSet) CountIn(visible []string) int {
	if s == nil || len(s.items) == 0 || len(visible) == 0 {
		return 0
	}
	n := 0
	for _, id := range visible {
		if s.items[id] {
			n++
		}
	}
	return n
}

// AllSelected 返回给定非空可见列表中的全部条目是否均已被选中。
func (s *SelectionSet) AllSelected(visible []string) bool {
	if s == nil || len(visible) == 0 || len(s.items) == 0 {
		return false
	}
	for _, id := range visible {
		if !s.items[id] {
			return false
		}
	}
	return true
}

// Set 显式设置单个条目的选中状态。
func (s *SelectionSet) Set(id string, on bool) {
	if s == nil || id == "" {
		return
	}
	if on {
		if s.items == nil {
			s.items = make(map[string]bool)
		}
		s.items[id] = true
		s.anchor = id
		return
	}
	delete(s.items, id)
	if s.anchor == id {
		s.anchor = ""
	}
}

// Toggle 切换单个条目的选中状态，并返回切换后的结果。
func (s *SelectionSet) Toggle(id string) bool {
	if s == nil || id == "" {
		return false
	}
	next := !s.Has(id)
	s.Set(id, next)
	return next
}

// SelectRange 从上次锚点到 targetID 在 orderedVisible 范围内执行连续选中（适用于 Shift+点击）。
// 若锚点缺失或不在当前可见列表内，则退化为普通 Toggle。
func (s *SelectionSet) SelectRange(orderedVisible []string, targetID string) {
	if s == nil || targetID == "" {
		return
	}
	if s.anchor == "" {
		s.Toggle(targetID)
		return
	}
	aIdx, tIdx := -1, -1
	for i, id := range orderedVisible {
		if id == s.anchor {
			aIdx = i
		}
		if id == targetID {
			tIdx = i
		}
	}
	if aIdx < 0 || tIdx < 0 {
		s.Toggle(targetID)
		return
	}
	if aIdx > tIdx {
		aIdx, tIdx = tIdx, aIdx
	}
	if s.items == nil {
		s.items = make(map[string]bool, tIdx-aIdx+1)
	}
	for i := aIdx; i <= tIdx; i++ {
		if orderedVisible[i] != "" {
			s.items[orderedVisible[i]] = true
		}
	}
}

// SelectAll 将给定列表中的所有非空 ID 置为选中状态。
func (s *SelectionSet) SelectAll(ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	if s.items == nil {
		s.items = make(map[string]bool, len(ids))
	}
	for _, id := range ids {
		if id != "" {
			s.items[id] = true
		}
	}
}

// ToggleAll 若 visible 已全选则取消选中这些条目，否则全选 visible。
func (s *SelectionSet) ToggleAll(visible []string) {
	if s == nil || len(visible) == 0 {
		return
	}
	if s.AllSelected(visible) {
		for _, id := range visible {
			delete(s.items, id)
		}
		return
	}
	s.SelectAll(visible)
}

// Invert 翻转 visible 中每个唯一条目的选中状态（自动对重复传入的 ID 去重，防止二次翻转回原状）。
func (s *SelectionSet) Invert(visible []string) {
	if s == nil || len(visible) == 0 {
		return
	}
	if s.items == nil {
		s.items = make(map[string]bool, len(visible))
	}
	seen := make(map[string]bool, len(visible))
	for _, id := range visible {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if s.items[id] {
			delete(s.items, id)
		} else {
			s.items[id] = true
		}
	}
}

// Clear 清空全部选中状态与锚点。
func (s *SelectionSet) Clear() {
	if s == nil {
		return
	}
	clear(s.items)
	s.anchor = ""
}

// Prune 移除不在 validIDs 中的失效选中项，避免列表刷新或删除后残留幽灵计数。
func (s *SelectionSet) Prune(validIDs []string) {
	if s == nil || len(s.items) == 0 {
		return
	}
	valid := make(map[string]bool, len(validIDs))
	for _, id := range validIDs {
		valid[id] = true
	}
	for id := range s.items {
		if !valid[id] {
			delete(s.items, id)
		}
	}
	if s.anchor != "" && !valid[s.anchor] {
		s.anchor = ""
	}
}

// SelectedInOrder 按 ordered 展示顺序返回所有当前被选中的 ID。
func (s *SelectionSet) SelectedInOrder(ordered []string) []string {
	if s == nil || len(s.items) == 0 || len(ordered) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.items))
	for _, id := range ordered {
		if s.items[id] {
			out = append(out, id)
		}
	}
	return out
}

// IDs 返回按字典序稳定排序的全部选中 ID。
func (s *SelectionSet) IDs() []string {
	if s == nil || len(s.items) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.items))
	for id := range s.items {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
