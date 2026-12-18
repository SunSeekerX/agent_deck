package ui

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	editorTabRailMinW     float32 = 156
	editorTabRailMaxW     float32 = 320
	editorTabRailDefaultW float32 = 204
)

type editorTabGroup struct {
	Key      string
	Title    string
	RootPath string
	Tabs     []*codeEditorTab
}

func (m *Module) effectiveEditorTabMode() codews.EditorTabMode {
	if m.codeWS.Data.EditorTabMode == codews.EditorTabVertical {
		return codews.EditorTabVertical
	}
	return codews.EditorTabHorizontal
}

func (m *Module) setEditorTabMode(mode codews.EditorTabMode) {
	if mode != codews.EditorTabVertical {
		mode = codews.EditorTabHorizontal
	}
	if m.codeWS.Data.EditorTabMode == mode {
		return
	}
	m.codeWS.Data.EditorTabMode = mode
	tabModeStr := "horizontal"
	if mode == codews.EditorTabVertical {
		tabModeStr = "vertical"
	}
	m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.TabMode = tabModeStr })
	m.saveCodeWorkspaceAsync()
	m.editorRev.Bump()
}

func (m *Module) effectiveEditorTabRailWidth() float32 {
	w := m.codeWS.Data.EditorTabRailWidth
	if w <= 0 {
		return editorTabRailDefaultW
	}
	if w < editorTabRailMinW {
		return editorTabRailMinW
	}
	if w > editorTabRailMaxW {
		return editorTabRailMaxW
	}
	return w
}

func (m *Module) setEditorTabRailWidth(w float32) {
	if w < editorTabRailMinW {
		w = editorTabRailMinW
	} else if w > editorTabRailMaxW {
		w = editorTabRailMaxW
	}
	if m.codeWS.Data.EditorTabRailWidth == w {
		return
	}
	m.codeWS.Data.EditorTabRailWidth = w
	m.scheduleCodeWorkspaceSaveDebounced(450 * time.Millisecond)
}

func normalizeSlashPath(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	for strings.HasSuffix(s, "/") && len(s) > 1 && !strings.HasSuffix(s, ":/") {
		s = strings.TrimSuffix(s, "/")
	}
	return s
}

// canonicalTabPathKey 与 equalPath 保持一致：WSL/Linux 路径严格区分大小写，Windows 本地路径忽略大小写。
func canonicalTabPathKey(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	if hid, rp, ok := codews.ParseRemoteSSHURI(p); ok {
		return "ssh:" + hid + ":" + rp
	}
	if distro, unixPath, ok := envscan.ToWSLUnixPath(s); ok {
		return "wsl:" + strings.ToLower(distro) + ":" + path.Clean(unixPath)
	}
	if strings.HasPrefix(s, "/") {
		return "unix:" + path.Clean(s)
	}
	return "win:" + strings.ToLower(normalizeSlashPath(filepath.Clean(s)))
}

func isPathWithinRoot(filePath, rootPath string) bool {
	return pathWithinDir(filePath, rootPath)
}

func splitParentSegments(filePath string) []string {
	norm := normalizeSlashPath(filePath)
	idx := strings.LastIndex(norm, "/")
	if idx <= 0 {
		return nil
	}
	dir := norm[:idx]
	raw := strings.Split(dir, "/")
	segs := make([]string, 0, len(raw))
	for _, seg := range raw {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		segs = append(segs, seg)
	}
	return segs
}

// computeTabDisambigHints 为多个同名已打开文件生成最短且严格唯一的可区分父目录提示（唯一文件名返回空串）。
func computeTabDisambigHints(tabs []*codeEditorTab) map[string]string {
	byName := make(map[string][]*codeEditorTab, len(tabs))
	for _, t := range tabs {
		if t == nil {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(t.Name))
		byName[k] = append(byName[k], t)
	}
	hints := make(map[string]string)
	for _, dup := range byName {
		if len(dup) < 2 {
			continue
		}
		segsByPath := make(map[string][]string, len(dup))
		maxDepth := 1
		for _, t := range dup {
			segs := splitParentSegments(t.Path)
			segsByPath[t.Path] = segs
			if len(segs) > maxDepth {
				maxDepth = len(segs)
			}
		}
		resolved := make(map[string]string, len(dup))
		usedLower := make(map[string]bool, len(dup))
		for depth := 1; depth <= maxDepth; depth++ {
			counts := make(map[string]int, len(dup))
			exactCounts := make(map[string]int, len(dup))
			cands := make(map[string]string, len(dup))
			for _, t := range dup {
				if _, done := resolved[t.Path]; done {
					continue
				}
				segs := segsByPath[t.Path]
				cand := ""
				if len(segs) > 0 {
					n := depth
					if n > len(segs) {
						n = len(segs)
					}
					cand = strings.Join(segs[len(segs)-n:], "/")
				}
				cands[t.Path] = cand
				counts[strings.ToLower(cand)]++
				exactCounts[cand]++
			}
			for _, t := range dup {
				if _, done := resolved[t.Path]; done {
					continue
				}
				cand := cands[t.Path]
				lower := strings.ToLower(cand)
				if cand != "" && !usedLower[lower] && counts[lower] == 1 {
					resolved[t.Path] = cand
					usedLower[lower] = true
				} else if depth == maxDepth && cand != "" && exactCounts[cand] == 1 {
					resolved[t.Path] = cand
				}
			}
			if len(resolved) == len(dup) {
				break
			}
		}
		for _, t := range dup {
			if h, ok := resolved[t.Path]; ok && h != "" {
				hints[t.Path] = h
				continue
			}
			norm := normalizeSlashPath(t.Path)
			if idx := strings.LastIndex(norm, "/"); idx > 0 {
				hints[t.Path] = norm[:idx]
			} else {
				hints[t.Path] = norm
			}
		}
	}
	return hints
}

// groupEditorTabsByProject 按工作区项目目录顺序将已打开文件分组，外部文件归入其父目录或「其他文件」。
func groupEditorTabsByProject(tabs []*codeEditorTab, folders []codews.WorkspaceFolder) []editorTabGroup {
	if len(tabs) == 0 {
		return nil
	}
	folderByID := make(map[string]codews.WorkspaceFolder, len(folders))
	for _, f := range folders {
		if f.ID != "" {
			folderByID[f.ID] = f
		}
	}

	groupOrder := make([]string, 0, len(folders)+1)
	groupsByKey := make(map[string]*editorTabGroup, len(folders)+1)
	addToGroup := func(key, title, rootPath string, tab *codeEditorTab) {
		g, ok := groupsByKey[key]
		if !ok {
			g = &editorTabGroup{Key: key, Title: title, RootPath: rootPath}
			groupsByKey[key] = g
			groupOrder = append(groupOrder, key)
		}
		g.Tabs = append(g.Tabs, tab)
	}

	// Pre-register folders in workspace order so project groups stay stable with the sidebar tree.
	orderedKeys := make([]string, 0, len(folders))
	for _, f := range folders {
		k := "folder:" + firstNonEmpty(f.ID, canonicalTabPathKey(f.Path))
		orderedKeys = append(orderedKeys, k)
	}

	for _, t := range tabs {
		if t == nil {
			continue
		}
		var matched *codews.WorkspaceFolder
		if t.FolderID != "" {
			if f, ok := folderByID[t.FolderID]; ok {
				fCopy := f
				matched = &fCopy
			}
		}
		if matched == nil {
			bestLen := -1
			for _, f := range folders {
				if isPathWithinRoot(t.Path, f.Path) {
					if l := len(canonicalTabPathKey(f.Path)); l > bestLen {
						bestLen = l
						fCopy := f
						matched = &fCopy
					}
				}
			}
		}
		if matched != nil {
			k := "folder:" + firstNonEmpty(matched.ID, canonicalTabPathKey(matched.Path))
			title := firstNonEmpty(strings.TrimSpace(matched.Name), filepath.Base(matched.Path))
			addToGroup(k, title, matched.Path, t)
		} else {
			segs := splitParentSegments(t.Path)
			title := i18n.T("t_codews_tabs_group_other")
			key := "other"
			if len(segs) > 0 {
				title = segs[len(segs)-1]
				key = "ext:" + strings.ToLower(title)
			}
			addToGroup(key, title, "", t)
		}
	}

	res := make([]editorTabGroup, 0, len(groupsByKey))
	seen := make(map[string]bool, len(groupsByKey))
	for _, k := range orderedKeys {
		if g, ok := groupsByKey[k]; ok && len(g.Tabs) > 0 {
			res = append(res, *g)
			seen[k] = true
		}
	}
	for _, k := range groupOrder {
		if seen[k] {
			continue
		}
		if g, ok := groupsByKey[k]; ok && len(g.Tabs) > 0 {
			res = append(res, *g)
		}
	}
	return res
}

func relativeDirWithinRoot(dirPath, rootPath string) (string, bool) {
	if dirPath == "" || rootPath == "" {
		return "", false
	}
	// A trailing separator keeps spaces in the final WSL directory segment intact.
	distroD, unixD, wslD := envscan.ToWSLUnixPath(dirPath + "/")
	distroR, unixR, wslR := envscan.ToWSLUnixPath(rootPath + "/")
	if wslD || wslR {
		if !wslD || !wslR || !strings.EqualFold(distroD, distroR) {
			return "", false
		}
		dirPath, rootPath = unixD, unixR
	} else {
		unixDir := strings.HasPrefix(dirPath, "/") && !strings.HasPrefix(dirPath, "//")
		unixRoot := strings.HasPrefix(rootPath, "/") && !strings.HasPrefix(rootPath, "//")
		if unixDir != unixRoot {
			return "", false
		}
		if !unixDir {
			rel, err := filepath.Rel(filepath.Clean(rootPath), filepath.Clean(dirPath))
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", false
			}
			if rel == "." {
				return "", true
			}
			return filepath.ToSlash(rel), true
		}
	}
	cd, cr := path.Clean(dirPath), path.Clean(rootPath)
	if cd == cr {
		return "", true
	}
	if cr == "/" {
		return strings.TrimPrefix(cd, "/"), true
	}
	if strings.HasPrefix(cd, cr+"/") {
		return cd[len(cr)+1:], true
	}
	return "", false
}

func tabGroupRelDir(tab *codeEditorTab, grp editorTabGroup) string {
	if tab == nil {
		return ""
	}
	fp := normalizeSlashPath(tab.Path)
	idx := strings.LastIndex(fp, "/")
	if idx <= 0 {
		return ""
	}
	dir := fp[:idx]
	if grp.RootPath != "" {
		if rel, ok := relativeDirWithinRoot(dir, grp.RootPath); ok {
			return rel
		}
	}
	// Fallback: strip filename from tab.RelPath when available.
	rel := normalizeSlashPath(tab.RelPath)
	if rIdx := strings.LastIndex(rel, "/"); rIdx > 0 {
		parent := rel[:rIdx]
		if grp.Title != "" && strings.EqualFold(parent, grp.Title) {
			return ""
		}
		if grp.Title != "" && strings.HasPrefix(strings.ToLower(parent), strings.ToLower(grp.Title)+"/") {
			return parent[len(grp.Title)+1:]
		}
		return parent
	}
	return ""
}

func (m *Module) editorTabsHash() (hash uint64, dirtyCnt int) {
	hash = uint64(fnvOffset64)
	for _, t := range m.codeWS.Tabs {
		if t == nil {
			continue
		}
		hash = fnvMixStr(hash, t.Path)
		hash = fnvMixStr(hash, t.Name)
		hash = fnvMixStr(hash, t.FolderID)
		if t.modified() {
			dirtyCnt++
			hash = fnvMixInt(hash, 1)
		} else {
			hash = fnvMixInt(hash, 0)
		}
		if t.Pinned {
			hash = fnvMixInt(hash, 3)
		}
		if t.Preview {
			hash = fnvMixInt(hash, 5)
		}
	}
	return hash, dirtyCnt
}

func (m *Module) attachCodeTabContextMenu(btn ui.Element, tCopy *codeEditorTab) {
	btn.ContextMenu(func(menu *ui.Menu) {
		menu.Item(i18n.T("t_common_close")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).OnClick(uikit.Action(func() {
			m.closeCodeTab(tCopy.Path)
		}))
		menu.Item(i18n.T("t_codews_tab_close_others")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Disabled(len(m.codeWS.Tabs) <= 1).OnClick(uikit.Action(func() {
			m.closeOtherCodeTabs(tCopy.Path)
		}))
		menu.Item(i18n.T("t_codews_tab_close_right")).Icon(uikit.MenuIconForSVG(uikit.IconChevronRight)).OnClick(uikit.Action(func() {
			m.closeCodeTabsToRight(tCopy.Path)
		}))
		menu.Item(i18n.T("t_codews_tab_close_saved")).Icon(uikit.MenuIconForSVG(uikit.IconCheck)).OnClick(uikit.Action(func() {
			m.closeSavedCodeTabs()
		}))
		menu.Item(i18n.T("t_codews_tab_close_all")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
			m.closeAllCodeTabs()
		}))
		menu.Separator()
		pinLbl := i18n.T("t_codews_tab_pin")
		if tCopy.Pinned {
			pinLbl = i18n.T("t_codews_tab_unpin")
		}
		menu.Item(pinLbl).Icon(uikit.MenuIconForSVG(uikit.IconPin)).Checked(tCopy.Pinned).OnClick(uikit.Action(func() {
			m.TogglePinCodeTab(tCopy.Path)
		}))
		if tCopy.Preview {
			menu.Item(i18n.T("t_codews_tab_keep_open")).Icon(uikit.MenuIconForSVG(uikit.IconCheck)).OnClick(uikit.Action(func() {
				m.PromotePreviewCodeTab(tCopy.Path)
			}))
		}
		menu.Item(i18n.T("t_codews_btn_save_as")).Icon(uikit.MenuIconForSVG(uikit.IconSave)).OnClick(uikit.Action(func() {
			m.SaveCodeTabAsDialogAsync(tCopy)
		}))
		menu.Item(i18n.T("t_codews_split_open_right")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).OnClick(uikit.Action(func() {
			m.OpenFileInSecondarySplit(tCopy.Path)
		}))
		menu.Item(i18n.T("t_codews_tearout_open")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(uikit.Action(func() {
			_ = m.TearOutEditorTab(tCopy.Path, false, false)
		}))
		if !tCopy.Untitled {
			menu.Item(i18n.T("t_codews_lh_title")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).OnClick(uikit.Action(func() {
				m.OpenLocalHistoryModal(tCopy.Path)
			}))
			menu.Item(i18n.T("t_codews_compare_clipboard")).Icon(uikit.MenuIconForSVG(uikit.IconDiff)).OnClick(uikit.Action(func() {
				m.CompareFileWithClipboard(tCopy.Path)
			}))
			menu.Item(i18n.T("t_git_timeline_open")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).OnClick(uikit.Action(func() {
				m.OpenFileGitHistoryModal(tCopy.Path, false)
			}))
			menu.Item(i18n.T("t_git_blame_open")).Icon(uikit.MenuIconForSVG(uikit.IconUser)).OnClick(uikit.Action(func() {
				m.OpenFileGitHistoryModal(tCopy.Path, true)
			}))
		}
		menu.Separator()
		if m.effectiveEditorTabMode() == codews.EditorTabVertical {
			menu.Item(i18n.T("t_codews_tabs_switch_horizontal")).Icon(uikit.MenuIconForSVG(uikit.IconList)).OnClick(uikit.Action(func() {
				m.setEditorTabMode(codews.EditorTabHorizontal)
			}))
		} else {
			menu.Item(i18n.T("t_codews_tabs_switch_vertical")).Icon(uikit.MenuIconForSVG(uikit.IconSidebar)).OnClick(uikit.Action(func() {
				m.setEditorTabMode(codews.EditorTabVertical)
			}))
		}
		menu.Item(i18n.T("t_codews_tab_preview_mode_toggle")).Icon(uikit.MenuIconForSVG(uikit.IconEye)).Checked(!m.codeWS.Data.DisablePreviewTabs).OnClick(uikit.Action(func() {
			m.codeWS.Data.DisablePreviewTabs = !m.codeWS.Data.DisablePreviewTabs
			dis := m.codeWS.Data.DisablePreviewTabs
			m.updateGlobalEditorConfig(func(e *appcfg.EditorConfig) { e.DisablePreviewTabs = dis })
			m.saveCodeWorkspaceAsync()
			m.bumpEditorTabChange()
		}))
		if !tCopy.Untitled {
			menu.Separator()
			tabRoot := ""
			if af := m.activeCodeFolder(); af != nil {
				tabRoot = af.Path
			}
			menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
				m.CopyTreeEntryPath(tabRoot, tCopy.Path, false)
			}))
			menu.Item(i18n.T("t_codews_menu_copy_rel_path")).Icon(uikit.MenuIconForSVG(uikit.IconLink)).OnClick(uikit.Action(func() {
				m.CopyTreeEntryPath(tabRoot, tCopy.Path, true)
			}))
			menu.Separator()
			menu.Item(i18n.T("t_codews_reveal_in_tree")).Icon(uikit.MenuIconForSVG(uikit.IconFocus)).OnClick(uikit.Action(func() {
				m.revealPathInSidebarTree(tCopy.Path)
			}))
			menu.Item(i18n.T("t_codews_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
				_ = registry.OpenInVSCode(registry.VSCodeOpenOptions{Path: tCopy.Path})
			}))
			menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
				m.RevealTreeEntryInExplorer(tCopy.Path)
			}))
		}
	})
}

func (m *Module) buildOpenTabsMenu(menu *ui.Menu) {
	if len(m.codeWS.Tabs) == 0 {
		return
	}
	menu.MaxWidth(340)
	groups := groupEditorTabsByProject(m.codeWS.Tabs, m.codeWS.Data.Folders)
	multiGroup := len(groups) > 1
	dirtyCnt := 0
	for gi, grp := range groups {
		if gi > 0 {
			menu.Separator()
		}
		if multiGroup {
			menu.Item(fmt.Sprintf("%s (%d)", grp.Title, len(grp.Tabs))).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).Disabled(true)
		}
		for _, t := range grp.Tabs {
			tCopy := t
			active := equalPath(tCopy.Path, m.codeWS.ActiveTabPath)
			dirty := tCopy.modified()
			if dirty {
				dirtyCnt++
			}
			it := menu.Item(tCopy.Name).Icon(uikit.MenuIconForSVG(uikit.IconFile)).Checked(active).OnClick(uikit.Action(func() {
				m.ensureCodeEditorVisible()
				m.activateCodeTab(tCopy.Path)
			}))
			if sub := tabGroupRelDir(tCopy, grp); sub != "" {
				it.Subtitle(sub)
			}
			if dirty {
				it.Trailing("●")
			}
		}
	}

	menu.Separator()
	menu.Item(i18n.T("t_codews_btn_new_untitled")).Icon(uikit.MenuIconForSVG(uikit.IconFilePlus)).OnClick(uikit.Action(func() {
		m.NewUntitledCodeTab()
	}))
	menu.Submenu(i18n.T("t_codews_tabs_quick_close"), func(sub *ui.Menu) {
		sub.MaxWidth(320)
		for gi, grp := range groups {
			if gi > 0 {
				sub.Separator()
			}
			if multiGroup {
				sub.Item(grp.Title).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).Disabled(true)
			}
			for _, t := range grp.Tabs {
				tCopy := t
				it := sub.Item(tCopy.Name).Icon(uikit.MenuIconForSVG(uikit.IconClose)).OnClick(uikit.Action(func() {
					m.closeCodeTab(tCopy.Path)
				}))
				if rel := tabGroupRelDir(tCopy, grp); rel != "" {
					it.Subtitle(rel)
				}
				if tCopy.modified() {
					it.Trailing("●")
				}
			}
		}
	})
	if m.effectiveEditorTabMode() == codews.EditorTabVertical {
		menu.Item(i18n.T("t_codews_tabs_switch_horizontal")).Icon(uikit.MenuIconForSVG(uikit.IconList)).OnClick(uikit.Action(func() {
			m.setEditorTabMode(codews.EditorTabHorizontal)
		}))
	} else {
		menu.Item(i18n.T("t_codews_tabs_switch_vertical")).Icon(uikit.MenuIconForSVG(uikit.IconSidebar)).OnClick(uikit.Action(func() {
			m.setEditorTabMode(codews.EditorTabVertical)
		}))
	}
	if dirtyCnt > 0 {
		menu.Item(i18n.Tf("t_codews_btn_save_all", i18n.Args{"count": dirtyCnt})).Icon(uikit.MenuIconForSVG(uikit.IconCheck)).OnClick(uikit.Action(func() {
			m.saveAllDirtyCodeTabs()
		}))
	}
	if cur := m.focusedCodeTab(); cur != nil {
		curCopy := cur
		hasState := curCopy.State != nil
		menu.Separator()
		if hasState {
			if !curCopy.TruncatedPreview {
				saveLbl := i18n.T("t_common_save")
				if m.isSplitEditorActive() && curCopy.Name != "" {
					saveLbl = saveLbl + " (" + curCopy.Name + ")"
				}
				menu.Item(saveLbl).Icon(uikit.MenuIconForSVG(uikit.IconCheck)).OnClick(uikit.Action(func() {
					m.saveCodeTab(curCopy, false)
				}))
			}
			menu.Item(i18n.T("t_codews_btn_save_as")).Icon(uikit.MenuIconForSVG(uikit.IconSave)).OnClick(uikit.Action(func() {
				m.SaveCodeTabAsDialogAsync(curCopy)
			}))
			findOpen := m.cwsPower != nil && m.cwsPower.FindBar.Open
			menu.Item(i18n.T("t_codews_btn_find_in_file")).Icon(uikit.MenuIconForSVG(uikit.IconSearch)).Checked(findOpen).OnClick(uikit.Action(func() {
				if m.cwsPower != nil && m.cwsPower.FindBar.Open {
					m.closeCodeEditorFindBar()
				} else {
					m.OpenCodeEditorFindBar()
				}
			}))
			menu.Item(i18n.T("t_codews_btn_outline")).Icon(uikit.MenuIconForSVG(uikit.IconList)).OnClick(uikit.Action(func() {
				m.OpenOutlineModal()
			}))
			if !curCopy.Untitled && !curCopy.TruncatedPreview {
				menu.Item(i18n.T("t_codews_btn_reload_file")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(uikit.Action(func() {
					m.reloadCodeTab(curCopy)
				}))
			}
			menu.Item(i18n.T("t_agents_raw_soft_wrap")).Icon(uikit.MenuIconForSVG(uikit.IconList)).Checked(curCopy.SoftWrap).OnClick(uikit.Action(func() {
				curCopy.SoftWrap = !curCopy.SoftWrap
				curCopy.UserOverrodeWrap = true
				for _, st := range m.allStatesForTab(curCopy) {
					st.SoftWrap = curCopy.SoftWrap
					st.Refresh()
				}
				m.editorRev.Bump()
			}))
			menu.Item(i18n.T("t_editor_minimap_label")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Checked(uikit.EditorMinimapVisible()).OnClick(uikit.Action(func() {
				uikit.ToggleEditorMinimap()
				uikit.MarkScopedUpdate()
			}))
		}
		if !curCopy.Untitled {
			menu.Item(i18n.T("t_codews_menu_copy_abs_path")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
				m.copyToClipboard(curCopy.Path)
				m.toast(i18n.T("t_common_copied"), curCopy.Name, "info")
				uikit.MarkScopedUpdate()
			}))
			menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).OnClick(uikit.Action(func() {
				_ = registry.OpenInExplorer(curCopy.Path)
				uikit.MarkScopedUpdate()
			}))
		}
	}
	menu.Separator()
	menu.Item(i18n.T("t_codews_tab_close_others")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Disabled(len(m.codeWS.Tabs) <= 1).OnClick(uikit.Action(func() {
		if m.codeWS.ActiveTabPath != "" {
			m.closeOtherCodeTabs(m.codeWS.ActiveTabPath)
		}
	}))
	menu.Item(i18n.T("t_codews_tab_close_all")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
		m.closeAllCodeTabs()
	}))
}

func (m *Module) renderCodeTabCloseDot(p uikit.Palette, tCopy *codeEditorTab, dirty bool) {
	hoverClose := ui.NewSignal(false)
	cls := ui.ButtonBase().Key("cwstab-cls-"+tCopy.Path).Style(
		uikit.SizeAttr(16, 16), mygostyle.Radius(4), mygostyle.Align(mygostyle.Center),
		mygostyle.Justify(mygostyle.Center), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
		mygostyle.Hover(mygostyle.Background(p.DangerSoft)),
	).Label(i18n.T("t_common_close"))
	cls.OnHover(func(in bool) { hoverClose.Set(in) })
	cls.Children(func() {
		ui.Show(func() bool {
			return dirty && !hoverClose.Get()
		}, func() {
			ui.Box().Key("cwstab-dirty-"+tCopy.Path).Style(uikit.SizeAttr(7.5, 7.5), mygostyle.Radius(99), mygostyle.Background(p.Warning), mygostyle.NoShrink(true))
		}, func() {
			ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), mygostyle.TextColor(p.TextMuted))
		})
	})
	cls.OnClick(uikit.Action(func() {
		m.closeCodeTab(tCopy.Path)
	}))
}

func (m *Module) renderEditorHorizontalTabBar(p uikit.Palette) {
	type editorTabBarKey struct {
		count        int
		activePath   string
		codeVisible  bool
		tabsHash     uint64
		fileIconPack uikit.FileIconPackID
		locale       string
	}
	ui.Row().Key("cws-persistent-tabbar").Unselectable().Style(mygostyle.Height(32), mygostyle.NoShrink(true), mygostyle.Padding(0, 8), mygostyle.Gap(6), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.ScrollView().Style(mygostyle.Direction(mygostyle.Horizontal), mygostyle.Overflow(mygostyle.ScrollX), mygostyle.Grow(1), mygostyle.MinWidth(0)).Children(func() {
			ui.DynamicOn(func() editorTabBarKey {
				m.editorRev.Track()
				_ = m.dockRev.Get()
				_ = m.canvasRev.Get()
				h, _ := m.editorTabsHash()
				return editorTabBarKey{
					count:        len(m.codeWS.Tabs),
					activePath:   m.codeWS.ActiveTabPath,
					codeVisible:  m.isCodeEditorCurrentlyVisible(),
					tabsHash:     h,
					fileIconPack: m.effectiveFileIconPack(),
					locale:       i18n.Active(),
				}
			}, func(tbk editorTabBarKey) {
				hints := computeTabDisambigHints(m.codeWS.Tabs)
				ui.Row().Unselectable().Style(mygostyle.Height(30), mygostyle.Gap(4), mygostyle.Align(mygostyle.Center)).Children(func() {
					for _, t := range m.codeWS.Tabs {
						tCopy := t
						active := equalPath(tCopy.Path, m.codeWS.ActiveTabPath)
						dirty := tCopy.modified()
						hint := hints[tCopy.Path]
						bgCol := mygostyle.Transparent
						borderCol := mygostyle.Transparent
						hoverAttr := mygostyle.Hover(mygostyle.Background(p.CardHover))
						if active {
							if tbk.codeVisible {
								bgCol = p.Card
								borderCol = p.AccentBorder
								if dirty {
									borderCol = p.Warning.Alpha(0.55)
								}
								hoverAttr = mygostyle.Hover(mygostyle.Background(p.Card))
							} else {
								bgCol = p.Card.Alpha(0.65)
								borderCol = p.Border
							}
						}
						tabLabel := tCopy.Name
						if dirty {
							tabLabel = i18n.Tf("t_codews_tab_unsaved_a11y", i18n.Args{"file": tCopy.Name})
						}
						btn := ui.ButtonBase().Key("cwstab-"+tCopy.Path).Style(
							mygostyle.Height(25), mygostyle.Padding(0, 8), mygostyle.Radius(6),
							mygostyle.Align(mygostyle.Center), mygostyle.Gap(5), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
							mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(borderCol), hoverAttr,
						).Label(tabLabel)
						btn.Children(func() {
							if tCopy.Pinned {
								ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
							}
							m.renderFileIcon(p, tCopy.Name, 13.5)
							fg := p.TextSecondary
							fw := 500
							if active && tbk.codeVisible {
								fg = p.Text
								fw = 600
							} else if active || dirty {
								fg = p.Text
							}
							nameAttr := []mygostyle.Attr{
								mygostyle.FontSize(p.FS(11.5)),
								mygostyle.FontWeight(mygostyle.Weight(p.FW(fw))),
								mygostyle.TextColor(fg),
								mygostyle.SingleLine(true),
							}
							if tCopy.Preview {
								nameAttr = append(nameAttr, mygostyle.Italic(true))
							}
							ui.Text(tCopy.Name).Style(nameAttr...)
							if hint != "" {
								ui.Text(hint).Style(mygostyle.FontSize(p.FS(10)), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
							}
							m.renderCodeTabCloseDot(p, tCopy, dirty)
						})
						btn.Drag(editorTabDrag{Path: tCopy.Path})
						btn.OnDrop(func(src editorTabDrag, _ ui.Point) {
							uikit.Action(func() {
								m.ReorderCodeTab(src.Path, tCopy.Path, false)
							})()
						})
						btn.OnPointer(func(ev ui.PointerEvent) {
							if ev.Kind == ui.PointerPress && ev.Button == 2 {
								uikit.Action(func() {
									m.closeCodeTab(tCopy.Path)
								})()
							} else if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 && tCopy.Preview {
								uikit.Action(func() {
									m.PromotePreviewCodeTab(tCopy.Path)
								})()
							}
						})
						btn.OnClick(uikit.Action(func() {
							wasVisible := m.isCodeEditorCurrentlyVisible()
							m.ensureCodeEditorVisible()
							if equalPath(m.codeWS.ActiveTabPath, tCopy.Path) && tCopy.Preview && wasVisible {
								m.PromotePreviewCodeTab(tCopy.Path)
								return
							}
							m.activateCodeTab(tCopy.Path)
						}))
						m.attachCodeTabContextMenu(btn, tCopy)
					}
				})
			})
		})

		type tabBarControlsKey struct {
			total       int
			dirty       int
			splitActive bool
			locale      string
		}
		ui.DynamicOn(func() tabBarControlsKey {
			m.editorRev.Track()
			_, dirtyCnt := m.editorTabsHash()
			return tabBarControlsKey{
				total:       len(m.codeWS.Tabs),
				dirty:       dirtyCnt,
				splitActive: m.isSplitEditorActive(),
				locale:      i18n.Active(),
			}
		}, func(ck tabBarControlsKey) {
			ui.Row().Unselectable().Style(mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.NoShrink(true)).Children(func() {
				uikit.RenderPillButton(p, "cws-tabs-split-toggle", uikit.IconSplitH, i18n.T("t_codews_split_btn"), ck.splitActive, func() {
					m.ensureCodeEditorVisible()
					m.ToggleSplitEditor()
				})

				moreLbl := i18n.T("t_codews_tabs_more")
				moreTip := i18n.Tf("t_codews_tabs_open_count", i18n.Args{"count": ck.total})
				moreBtn := ui.ButtonBase().Key("cws-tabs-more-menu").Style(
					mygostyle.Height(24), mygostyle.Padding(0, 7), mygostyle.Radius(6),
					mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
					mygostyle.Background(p.Card), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border),
					mygostyle.Hover(mygostyle.Background(p.CardHover)), uikit.ControlMotion,
				).Label(moreLbl).Tooltip(moreTip)
				moreBtn.Children(func() {
					if ck.dirty > 0 {
						ui.Box().Style(uikit.SizeAttr(6, 6), mygostyle.Radius(99), mygostyle.Background(p.Warning), mygostyle.NoShrink(true))
					}
					ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(11.5, 11.5), mygostyle.TextColor(p.TextSecondary), mygostyle.NoShrink(true))
					ui.Text(moreLbl).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.TextSecondary), mygostyle.SingleLine(true))
				})
				moreBtn.Menu(m.buildOpenTabsMenu)
			})
		})

		ui.Show(func() bool {
			m.canvasRev.Track()
			_ = m.dockRev.Get()
			return m.codeWS.Data.LayoutMode == codews.LayoutCanvas && m.codeWS.Data.Canvas.CodePanelOpen
		}, func() {
			uikit.RenderPillButton(p, "cws-code-hide-canvas", uikit.IconClose, i18n.T("t_codews_canvas_hide_code"), false, func() {
				m.codeWS.Data.Canvas.CodePanelOpen = false
				m.saveCodeWorkspaceAsync()
				m.canvasRev.Bump()
			})
		})
	})
}

func (m *Module) editorFoldersHash() uint64 {
	h := uint64(fnvOffset64)
	h = fnvMixInt(h, len(m.codeWS.Data.Folders))
	h = fnvMixInt(h, int(m.codeWS.WorkspaceRevision))
	for _, f := range m.codeWS.Data.Folders {
		h = fnvMixStr(h, f.ID)
		h = fnvMixStr(h, f.Name)
		h = fnvMixStr(h, f.Path)
	}
	return h
}

type vtabVirtualRow struct {
	Key      string
	IsHeader bool
	Title    string
	Count    int
	First    bool
	Tab      *codeEditorTab
	NormPath string
	RelDir   string
	Dirty    bool
	IconPack uikit.FileIconPackID
}

func vtabRowsEqual(a, b []vtabVirtualRow) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (m *Module) renderEditorVerticalTabRail(p uikit.Palette) {
	type vtabHeaderKey struct {
		total  int
		dirty  int
		locale string
	}
	type vtabStructKey struct {
		count        int
		tabsHash     uint64
		folderHash   uint64
		fileIconPack uikit.FileIconPackID
		locale       string
	}

	var lastKey vtabStructKey
	var lastRows []vtabVirtualRow
	var hasLast bool
	rowsMemo := ui.NewMemoFunc(func() []vtabVirtualRow {
		m.editorRev.Track()
		m.sidebarRev.Track()
		th, _ := m.editorTabsHash()
		fh := m.editorFoldersHash()
		pack := m.effectiveFileIconPack()
		key := vtabStructKey{
			count:        len(m.codeWS.Tabs),
			tabsHash:     th,
			folderHash:   fh,
			fileIconPack: pack,
			locale:       i18n.Active(),
		}
		if hasLast && key == lastKey {
			return lastRows
		}
		groups := groupEditorTabsByProject(m.codeWS.Tabs, m.codeWS.Data.Folders)
		showGroupHeaders := len(groups) > 1 || len(m.codeWS.Data.Folders) > 1
		rows := make([]vtabVirtualRow, 0, len(m.codeWS.Tabs)+len(groups))
		for gi, grp := range groups {
			if showGroupHeaders {
				rows = append(rows, vtabVirtualRow{
					Key:      fmt.Sprintf("hdr:%s:%s:%d:%v", grp.Key, grp.Title, len(grp.Tabs), gi == 0),
					IsHeader: true,
					Title:    grp.Title,
					Count:    len(grp.Tabs),
					First:    gi == 0,
				})
			}
			for _, t := range grp.Tabs {
				dirty := t.modified()
				relDir := tabGroupRelDir(t, grp)
				rows = append(rows, vtabVirtualRow{
					Key:      fmt.Sprintf("tab:%s:%s:%v:%s", t.Path, relDir, dirty, pack),
					Tab:      t,
					NormPath: canonicalTabPathKey(t.Path),
					RelDir:   relDir,
					Dirty:    dirty,
					IconPack: pack,
				})
			}
		}
		lastKey = key
		lastRows = rows
		hasLast = true
		return rows
	}, vtabRowsEqual)

	activePathMemo := ui.NewMemo(func() string {
		m.editorRev.Track()
		return canonicalTabPathKey(m.codeWS.ActiveTabPath)
	})
	activeSel := ui.NewSelector(activePathMemo)

	ui.Column().Key("cws-vtabs-rail").Unselectable().Style(
		mygostyle.Width(mygostyle.Fill), mygostyle.Height(mygostyle.Fill), mygostyle.MinWidth(0), mygostyle.MinHeight(0),
		mygostyle.Background(p.Rail), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(0, 1, 0, 0),
	).Children(func() {
		// Top compact header aligned with the 33px editor toolbar.
		ui.DynamicOn(func() vtabHeaderKey {
			m.editorRev.Track()
			_, dirtyCnt := m.editorTabsHash()
			return vtabHeaderKey{total: len(m.codeWS.Tabs), dirty: dirtyCnt, locale: i18n.Active()}
		}, func(hk vtabHeaderKey) {
			ui.Row().Unselectable().Style(
				mygostyle.Height(33), mygostyle.NoShrink(true), mygostyle.Padding(0, 8), mygostyle.Gap(4),
				mygostyle.Align(mygostyle.Center), mygostyle.Background(p.SurfaceSub),
				mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(0, 0, 1, 0),
			).Children(func() {
				ui.Text(i18n.Tf("t_codews_tabs_open_count", i18n.Args{"count": hk.total})).Style(
					mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))),
					mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.Text), mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.SingleLine(true),
				)
				if hk.dirty > 0 {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.Tf("t_codews_tabs_unsaved_badge", i18n.Args{"count": hk.dirty}))
				}
				uikit.RenderPillButton(p, "cws-tabs-mode-horizontal", uikit.IconList, i18n.T("t_codews_tabs_horizontal_btn"), false, func() {
					m.setEditorTabMode(codews.EditorTabHorizontal)
				})
				moreLbl := i18n.T("t_codews_tabs_more")
				moreBtn := ui.ButtonBase().Key("cws-vtabs-more").Style(
					mygostyle.Height(24), mygostyle.Padding(0, 6), mygostyle.Radius(6),
					mygostyle.Align(mygostyle.Center), mygostyle.Gap(3), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
					mygostyle.Background(mygostyle.Transparent), mygostyle.Hover(mygostyle.Background(p.CardHover)), uikit.ControlMotion,
				).Label(moreLbl)
				moreBtn.Children(func() {
					ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(12, 12), mygostyle.TextColor(p.TextSecondary), mygostyle.NoShrink(true))
					ui.Text(moreLbl).Style(mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.TextColor(p.TextSecondary), mygostyle.SingleLine(true))
				})
				moreBtn.Menu(m.buildOpenTabsMenu)
			})
		})

		// Virtualized project-grouped vertical tab list: mounts only visible rows + overscan and never rebuilds on active tab switch.
		ui.List(rowsMemo.Get, func(row vtabVirtualRow) string { return row.Key }, func(row vtabVirtualRow, _ ui.ListRow) {
			if row.IsHeader {
				topPad := float32(2)
				if !row.First {
					topPad = 8
				}
				ui.Row().Unselectable().Style(
					mygostyle.Width(mygostyle.Fill), mygostyle.Padding(topPad, 6, 2, 6), mygostyle.Gap(5),
					mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true),
				).Children(func() {
					ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
					ui.Text(row.Title).Style(
						mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))),
						mygostyle.TextColor(p.TextSecondary), mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.SingleLine(true),
					).Direction(ui.LeftToRight)
					ui.Text(fmt.Sprintf("%d", row.Count)).Style(
						mygostyle.FontSize(p.FS(10)), mygostyle.FontFeatures("tnum"),
						mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true), mygostyle.NoShrink(true),
					)
				})
				return
			}

			tCopy := row.Tab
			normPath := row.NormPath
			dirty := row.Dirty
			relDir := row.RelDir
			tabLabel := tCopy.Name
			if dirty {
				tabLabel = i18n.Tf("t_codews_tab_unsaved_a11y", i18n.Args{"file": tCopy.Name})
			}

			btn := ui.ButtonBase().Key("cwstab-"+tCopy.Path).Style(
				mygostyle.Width(mygostyle.Fill), mygostyle.Padding(5, 7), mygostyle.Radius(7),
				mygostyle.Align(mygostyle.Center), mygostyle.Gap(6), mygostyle.Cursor(mygostyle.CursorPointer),
				mygostyle.BorderWidth(1),
				mygostyle.Background(func() mygostyle.Color {
					if activeSel.Is(normPath) {
						return p.Card
					}
					return mygostyle.Transparent
				}),
				mygostyle.BorderColor(func() mygostyle.Color {
					if !activeSel.Is(normPath) {
						return mygostyle.Transparent
					}
					if dirty {
						return p.Warning.Alpha(0.55)
					}
					return p.AccentBorder
				}),
				mygostyle.Hover(mygostyle.Background(p.CardHover)),
			).Label(tabLabel)
			btn.Children(func() {
				ui.Box().Style(
					mygostyle.Width(2.5), mygostyle.Height(16), mygostyle.Radius(2), mygostyle.NoShrink(true),
					mygostyle.Background(func() mygostyle.Color {
						if !activeSel.Is(normPath) {
							return mygostyle.Transparent
						}
						if dirty {
							return p.Warning
						}
						return p.Accent
					}),
				)
				if tCopy.Pinned {
					ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.Accent), mygostyle.NoShrink(true))
				}
				m.renderFileIcon(p, tCopy.Name, 13.5)
				ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Gap(1)).Children(func() {
					nameStyles := []mygostyle.Attr{
						mygostyle.FontSize(p.FS(11.5)),
						mygostyle.FontWeight(func() mygostyle.Weight {
							if activeSel.Is(normPath) {
								return mygostyle.Weight(p.FW(600))
							}
							return mygostyle.Weight(p.FW(500))
						}),
						mygostyle.TextColor(func() mygostyle.Color {
							if activeSel.Is(normPath) || dirty {
								return p.Text
							}
							return p.TextSecondary
						}),
						mygostyle.SingleLine(true),
					}
					if tCopy.Preview {
						nameStyles = append(nameStyles, mygostyle.Italic(true))
					}
					ui.Text(tCopy.Name).Style(nameStyles...).Direction(ui.LeftToRight)
					if relDir != "" {
						ui.Text(relDir).Style(
							mygostyle.FontSize(p.FS(10)), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true),
						).Direction(ui.LeftToRight)
					}
				})
				m.renderCodeTabCloseDot(p, tCopy, dirty)
			})
			btn.Drag(editorTabDrag{Path: tCopy.Path})
			btn.OnDrop(func(src editorTabDrag, _ ui.Point) {
				uikit.Action(func() {
					m.ReorderCodeTab(src.Path, tCopy.Path, false)
				})()
			})
			btn.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 2 {
					uikit.Action(func() {
						m.closeCodeTab(tCopy.Path)
					})()
				} else if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks >= 2 && tCopy.Preview {
					uikit.Action(func() {
						m.PromotePreviewCodeTab(tCopy.Path)
					})()
				}
			})
			btn.OnClick(uikit.Action(func() {
				wasVisible := m.isCodeEditorCurrentlyVisible()
				m.ensureCodeEditorVisible()
				if equalPath(m.codeWS.ActiveTabPath, tCopy.Path) && tCopy.Preview && wasVisible {
					m.PromotePreviewCodeTab(tCopy.Path)
					return
				}
				m.activateCodeTab(tCopy.Path)
			}))
			m.attachCodeTabContextMenu(btn, tCopy)
		}).EstimatedRowHeight(32).
			Overscan(6).
			RowStyle(mygostyle.Of(mygostyle.Padding(0), mygostyle.Radius(0))).
			Key("cws-vtabs-list").
			Style(mygostyle.Grow(1), mygostyle.MinHeight(0), mygostyle.Width(mygostyle.Fill), mygostyle.Padding(6, 6), mygostyle.Gap(2))

		// Compact bottom footer shown only when batch-saving multiple dirty files or hiding canvas code panel.
		ui.DynamicOn(func() struct {
			dirty      int
			canvasHide bool
			locale     string
		} {
			m.editorRev.Track()
			m.canvasRev.Track()
			_ = m.dockRev.Get()
			_, dirtyCnt := m.editorTabsHash()
			return struct {
				dirty      int
				canvasHide bool
				locale     string
			}{
				dirty:      dirtyCnt,
				canvasHide: m.codeWS.Data.LayoutMode == codews.LayoutCanvas && m.codeWS.Data.Canvas.CodePanelOpen,
				locale:     i18n.Active(),
			}
		}, func(fk struct {
			dirty      int
			canvasHide bool
			locale     string
		}) {
			if fk.dirty < 2 && !fk.canvasHide {
				return
			}
			ui.Row().Unselectable().Style(
				mygostyle.Width(mygostyle.Fill), mygostyle.NoShrink(true), mygostyle.Padding(6, 8), mygostyle.Gap(6),
				mygostyle.Align(mygostyle.Center), mygostyle.Wrap(true),
				mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(1, 0, 0, 0),
			).Children(func() {
				if fk.dirty >= 2 {
					uikit.RenderPrimaryAction(p, "cws-save-all-tabs", uikit.IconCheck, i18n.Tf("t_codews_btn_save_all", i18n.Args{"count": fk.dirty}), func() {
						m.saveAllDirtyCodeTabs()
					})
				}
				if fk.canvasHide {
					uikit.RenderPillButton(p, "cws-code-hide-canvas", uikit.IconClose, i18n.T("t_codews_canvas_hide_code"), false, func() {
						m.codeWS.Data.Canvas.CodePanelOpen = false
						m.saveCodeWorkspaceAsync()
						m.canvasRev.Bump()
					})
				}
			})
		})
	})
}
