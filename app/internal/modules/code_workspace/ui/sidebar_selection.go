package ui

import (
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 选区以带根目录 ID 的行键为准，同一目录可以同时作为根和另一棵树中的子项。
// 普通单选只记焦点，按住修饰键才分配集合。空集合表示用户已取消全部选择。
type sidebarTreeSelection struct {
	anchor string
	focus  string
	keys   map[string]bool
}

func (m *Module) selectSingleTreePath(key, path string, dir bool) {
	m.codeWS.treeSelection = sidebarTreeSelection{anchor: key, focus: key}
	m.setTreeFocusPath(path, dir)
}

func (m *Module) setTreeFocusPath(path string, dir bool) {
	m.syncTreeSelectionCount()
	m.codeWS.treeRevealGeneration++
	m.codeWS.TreeSelectedPath = path
	m.codeWS.TreeSelectedIsDir = dir
	m.codeWS.PendingRevealPath = ""
	m.codeWS.PendingRevealIfOffscreen = false
	m.codeWS.LastPasteSelectedPath = ""
	m.codeWS.LastTreeDir = path
	if path != "" && !dir {
		m.codeWS.LastTreeDir = filepath.Dir(path)
	}
}

func (m *Module) syncTreeSelectionCount() {
	if count := m.codeWS.treeSelectionCount; count != nil {
		count.Set(len(m.codeWS.treeSelection.keys))
	}
}

func (m *Module) treeRowSelected(row sidebarTreeRow) bool {
	sel := &m.codeWS.treeSelection
	if sel.keys != nil {
		return sel.keys[row.Key]
	}
	if sel.focus != "" {
		return sel.focus == row.Key
	}
	path, _ := sidebarTreeRowTarget(row)
	return path != "" && equalPath(m.codeWS.TreeSelectedPath, path)
}

func (m *Module) treeSelectionColors(p uikit.Palette, key string) (style.Color, style.Color) {
	sel := &m.codeWS.treeSelection
	if sel.keys == nil {
		return p.NavActiveBg, p.NavActiveBorder
	}
	if sel.focus == key {
		return p.Accent.Alpha(0.20), p.Accent.Alpha(0.65)
	}
	return p.Accent.Alpha(0.14), style.Transparent
}

// 仅在列表结构变化时清掉折叠、过滤或移除的行，滚出视口不丢选区。
func (m *Module) reconcileTreeSelection() {
	sel := &m.codeWS.treeSelection
	cache := &m.codeWS.treeRowsCache
	if sel.keys == nil {
		if _, ok := cache.indexByKey[sel.focus]; !ok && sel.focus != "" && m.codeWS.PendingRevealPath == "" {
			m.selectSingleTreePath("", "", false)
		}
		return
	}
	for key := range sel.keys {
		if _, ok := cache.indexByKey[key]; !ok {
			delete(sel.keys, key)
		}
	}
	m.syncTreeSelectionCount()
	if !sel.keys[sel.focus] {
		m.focusRemainingTreeSelection()
	}
	if _, ok := cache.indexByKey[sel.anchor]; !ok {
		sel.anchor = sel.focus
	}
}

func (m *Module) focusRemainingTreeSelection() {
	sel := &m.codeWS.treeSelection
	cache := &m.codeWS.treeRowsCache
	best := len(cache.rows)
	for key := range sel.keys {
		if i, ok := cache.indexByKey[key]; ok && i < best {
			best = i
		}
	}
	if best == len(cache.rows) {
		sel.focus = ""
		m.setTreeFocusPath("", false)
		return
	}
	row := cache.rows[best]
	sel.focus = row.Key
	m.setTreeFocusPath(sidebarTreeRowTarget(row))
}

func (m *Module) handleModifiedTreeClick(key string) bool {
	mods := ui.Untrack(ui.Current().Modifiers)
	if mods&(ui.Shift|ui.Cmd|ui.Ctrl) == 0 {
		return false
	}
	if i, ok := m.codeWS.treeRowsCache.indexByKey[key]; ok {
		m.extendTreeSelection(i, mods, false)
	}
	return true
}

func (m *Module) extendTreeSelection(to int, mods ui.Modifiers, reveal bool) {
	cache := &m.codeWS.treeRowsCache
	sel := &m.codeWS.treeSelection
	row := cache.rows[to]
	add := mods&(ui.Cmd|ui.Ctrl) != 0
	from, ok := cache.indexByKey[sel.anchor]
	if !ok && m.codeWS.TreeSelectedPath != "" {
		from = m.findSelectedSidebarTreeRowIndex(cache.rows)
		ok = from >= 0
	}
	if !ok {
		from = to
	}
	if !add || sel.keys == nil {
		sel.keys = make(map[string]bool)
		if add && ok {
			sel.keys[cache.rows[from].Key] = true
		}
	}
	if mods&ui.Shift != 0 {
		sel.anchor = cache.rows[from].Key
		for i := min(from, to); i <= max(from, to); i++ {
			if r := &cache.rows[i]; isNavigableTreeRow(*r) {
				sel.keys[r.Key] = true
			}
		}
	} else {
		sel.anchor = row.Key
		if sel.keys[row.Key] {
			delete(sel.keys, row.Key)
		} else {
			sel.keys[row.Key] = true
		}
	}
	if sel.keys[row.Key] {
		sel.focus = row.Key
		m.setTreeFocusPath(sidebarTreeRowTarget(row))
	} else if !sel.keys[sel.focus] {
		m.focusRemainingTreeSelection()
	} else {
		m.setTreeFocusPath(m.codeWS.TreeSelectedPath, m.codeWS.TreeSelectedIsDir)
	}
	if reveal {
		m.codeWS.PendingRevealPath = m.codeWS.TreeSelectedPath
		m.codeWS.PendingRevealIfOffscreen = true
	}
	m.focusSidebarTree()
	m.sidebarRev.Bump()
}

func (m *Module) selectTreeSiblings() bool {
	rows := m.currentSidebarTreeRows()
	i := m.findSelectedSidebarTreeRowIndex(rows)
	if i < 0 {
		return false
	}
	parent := rows[i].ParentRow
	if rows[i].Kind == sidebarRowRoot {
		parent = i
	}
	if parent < 0 {
		return false
	}
	keys := make(map[string]bool)
	for j := parent + 1; j < len(rows) && rows[j].Depth > rows[parent].Depth; j++ {
		if rows[j].ParentRow == parent && isNavigableTreeRow(rows[j]) {
			keys[rows[j].Key] = true
		}
	}
	if len(keys) == 0 {
		return false
	}
	sel := &m.codeWS.treeSelection
	sel.keys = keys
	if !keys[sel.focus] {
		m.focusRemainingTreeSelection()
	} else {
		m.setTreeFocusPath(m.codeWS.TreeSelectedPath, m.codeWS.TreeSelectedIsDir)
	}
	sel.anchor = sel.focus
	m.sidebarRev.Bump()
	return true
}

func (m *Module) collapseTreeSelection() bool {
	if m.codeWS.treeSelection.keys == nil {
		return false
	}
	m.selectSingleTreePath(m.codeWS.treeSelection.focus, m.codeWS.TreeSelectedPath, m.codeWS.TreeSelectedIsDir)
	m.focusSidebarTree()
	m.sidebarRev.Bump()
	return true
}

type treeSelectionItem struct {
	root, path string
	dir        bool
}

// 只在用户执行命令时按树的显示顺序采集。路径复制保留子项，文件操作只处理最外层。
func (m *Module) selectedTreeItems(topLevel bool) []treeSelectionItem {
	rows := m.currentSidebarTreeRows()
	keys := m.codeWS.treeSelection.keys
	items := make([]treeSelectionItem, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for i := range rows {
		r := &rows[i]
		if !keys[r.Key] {
			continue
		}
		path, dir := sidebarTreeRowTarget(*r)
		key := canonicalTabPathKey(path)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		items = append(items, treeSelectionItem{r.Folder.Path, path, dir})
	}
	if !topLevel {
		return items
	}
	kept := items[:0]
	for _, item := range items {
		if !treeHasAncestor(seen, canonicalTabPathKey(item.path)) {
			kept = append(kept, item)
		}
	}
	return kept
}

func treeHasAncestor(paths map[string]bool, key string) bool {
	for {
		i := strings.LastIndexByte(key, '/')
		if i < 0 {
			return false
		}
		key = key[:i]
		if paths[key] {
			return true
		}
	}
}

// 根项目也可能在另一棵树里显示为普通子目录，不能通过多选将它或它的上层移走。
func (m *Module) canChangeTreeItems(items []treeSelectionItem) bool {
	if len(items) == 0 || m.workspaceChangesBlocked() {
		return false
	}
	dirs := make(map[string]bool)
	for _, item := range items {
		if item.dir {
			dirs[canonicalTabPathKey(item.path)] = true
		}
	}
	for _, folder := range m.codeWS.Data.Folders {
		key := canonicalTabPathKey(folder.Path)
		if dirs[key] || treeHasAncestor(dirs, key) {
			return false
		}
	}
	return true
}

func treeItemPaths(items []treeSelectionItem) []string {
	paths := make([]string, len(items))
	for i := range items {
		paths[i] = items[i].path
	}
	return paths
}

func (m *Module) copySelectedTreeItems(cut bool) {
	items := m.selectedTreeItems(true)
	if !cut || m.canChangeTreeItems(items) {
		m.setTreeClipboard(treeItemPaths(items), cut)
	}
}

func (m *Module) moveDraggedTreeEntries(src treeEntryDrag, target string) {
	prefix := "f:"
	if src.IsDir {
		prefix = "d:"
	}
	if keys := m.codeWS.treeSelection.keys; len(keys) > 1 && keys[prefix+src.FolderID+":"+src.Path] {
		items := m.selectedTreeItems(true)
		if !m.canChangeTreeItems(items) {
			return
		}
		for _, item := range items {
			if item.dir && (equalPath(item.path, target) || pathWithinDir(target, item.path)) {
				m.toast(i18n.T("t_codews_tree_move_err"), i18n.T("t_codews_tree_err_copy_into_self"), "error")
				return
			}
		}
		m.transferTreeEntries(treeItemPaths(items), target, true)
		return
	}
	m.MoveTreeEntryToDir(src.Path, target)
}

func (m *Module) copySelectedTreePaths(relative bool) {
	items := m.selectedTreeItems(false)
	if len(items) == 0 {
		return
	}
	lines := make([]string, len(items))
	for i, item := range items {
		lines[i] = treePathText(item.root, item.path, relative)
	}
	m.copyTreePathText(strings.Join(lines, "\n"), treeItemSummary(items[0].path, len(items)))
}

func (m *Module) appendTreeSelectionMenu(menu *ui.Menu, key string) bool {
	if keys := m.codeWS.treeSelection.keys; len(keys) < 2 || !keys[key] {
		return false
	}
	canChange := m.canChangeTreeItems(m.selectedTreeItems(true))
	menu.Item(i18n.T("t_codews_tree_menu_copy")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Cmd, ui.KeyC).OnClick(uikit.Action(func() {
		m.copySelectedTreeItems(false)
	}))
	menu.Item(i18n.T("t_codews_tree_menu_cut")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).Shortcut(ui.Cmd, ui.KeyX).Disabled(!canChange).OnClick(uikit.Action(func() {
		m.copySelectedTreeItems(true)
	}))
	menu.Separator()
	menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Shift|ui.Alt, ui.KeyC).OnClick(uikit.Action(func() {
		m.copySelectedTreePaths(false)
	}))
	menu.Item(i18n.T("t_codews_menu_copy_rel_path")).Icon(uikit.MenuIconForSVG(uikit.IconLink)).Shortcut(ui.Cmd|ui.Shift|ui.Alt, ui.KeyC).OnClick(uikit.Action(func() {
		m.copySelectedTreePaths(true)
	}))
	menu.Separator()
	menu.Item(i18n.T("t_common_delete")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().Disabled(!canChange).OnClick(uikit.Action(m.confirmDeleteTreeSelection))
	return true
}
