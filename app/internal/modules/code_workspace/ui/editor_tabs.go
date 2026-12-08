package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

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

func isPathWithinRoot(filePath, rootPath string) bool {
	fp := strings.ToLower(normalizeSlashPath(filePath))
	rp := strings.ToLower(normalizeSlashPath(rootPath))
	if fp == "" || rp == "" {
		return false
	}
	if fp == rp {
		return true
	}
	return strings.HasPrefix(fp, rp+"/")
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
		if seg == "" || strings.HasSuffix(seg, ":") {
			continue
		}
		segs = append(segs, seg)
	}
	return segs
}

// computeTabDisambigHints 为多个同名已打开文件生成最短可区分父目录提示（唯一文件名返回空串）。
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
		if maxDepth > 4 {
			maxDepth = 4
		}
		resolved := make(map[string]string, len(dup))
		for depth := 1; depth <= maxDepth; depth++ {
			counts := make(map[string]int, len(dup))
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
			}
			for _, t := range dup {
				if _, done := resolved[t.Path]; done {
					continue
				}
				cand := cands[t.Path]
				if cand != "" && (counts[strings.ToLower(cand)] == 1 || depth == maxDepth) {
					resolved[t.Path] = cand
				}
			}
			if len(resolved) == len(dup) {
				break
			}
		}
		for p, h := range resolved {
			hints[p] = h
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
		k := "folder:" + firstNonEmpty(f.ID, strings.ToLower(normalizeSlashPath(f.Path)))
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
					if l := len(normalizeSlashPath(f.Path)); l > bestLen {
						bestLen = l
						fCopy := f
						matched = &fCopy
					}
				}
			}
		}
		if matched != nil {
			k := "folder:" + firstNonEmpty(matched.ID, strings.ToLower(normalizeSlashPath(matched.Path)))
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
		rp := normalizeSlashPath(grp.RootPath)
		if strings.EqualFold(dir, rp) {
			return ""
		}
		if strings.HasPrefix(strings.ToLower(dir), strings.ToLower(rp)+"/") {
			return dir[len(rp)+1:]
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
		menu.Item(i18n.T("t_codews_tab_close_all")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
			m.closeAllCodeTabs()
		}))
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
		menu.Item(i18n.T("t_codews_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
			_ = registry.OpenInVSCode(registry.VSCodeOpenOptions{Path: tCopy.Path})
		}))
		menu.Item(i18n.T("t_codews_menu_reveal_dir")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
			m.RevealTreeEntryInExplorer(tCopy.Path)
		}))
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
				m.codeWS.ActiveTabPath = tCopy.Path
				m.saveCodeWorkspaceAsync()
				m.bumpEditorTabChange()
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
		tabsHash     uint64
		fileIconPack uikit.FileIconPackID
		locale       string
	}
	ui.Row().Unselectable().Style(mygostyle.Height(33), mygostyle.NoShrink(true), mygostyle.Padding(0, 8), mygostyle.Gap(6), mygostyle.Align(mygostyle.Center), mygostyle.Background(p.SurfaceSub), mygostyle.BorderColor(p.Divider), mygostyle.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.ScrollView().Style(mygostyle.Direction(mygostyle.Horizontal), mygostyle.Overflow(mygostyle.ScrollX), mygostyle.Grow(1), mygostyle.MinWidth(0)).Children(func() {
			ui.DynamicOn(func() editorTabBarKey {
				m.editorRev.Track()
				h, _ := m.editorTabsHash()
				return editorTabBarKey{
					count:        len(m.codeWS.Tabs),
					activePath:   m.codeWS.ActiveTabPath,
					tabsHash:     h,
					fileIconPack: m.effectiveFileIconPack(),
					locale:       i18n.Active(),
				}
			}, func(_ editorTabBarKey) {
				hints := computeTabDisambigHints(m.codeWS.Tabs)
				ui.Row().Unselectable().Style(mygostyle.Height(31), mygostyle.Gap(4), mygostyle.Align(mygostyle.Center)).Children(func() {
					for _, t := range m.codeWS.Tabs {
						tCopy := t
						active := equalPath(tCopy.Path, m.codeWS.ActiveTabPath)
						dirty := tCopy.modified()
						hint := hints[tCopy.Path]
						bgCol := mygostyle.Transparent
						borderCol := mygostyle.Transparent
						hoverAttr := mygostyle.Hover(mygostyle.Background(p.CardHover))
						if active {
							bgCol = p.Card
							borderCol = p.AccentBorder
							if dirty {
								borderCol = p.Warning.Alpha(0.55)
							}
							hoverAttr = mygostyle.Hover(mygostyle.Background(p.Card))
						}
						tabLabel := tCopy.Name
						if dirty {
							tabLabel = i18n.Tf("t_codews_tab_unsaved_a11y", i18n.Args{"file": tCopy.Name})
						}
						btn := ui.ButtonBase().Key("cwstab-"+tCopy.Path).Style(
							mygostyle.Height(26), mygostyle.Padding(0, 8), mygostyle.Radius(6),
							mygostyle.Align(mygostyle.Center), mygostyle.Gap(5), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
							mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(borderCol), hoverAttr,
						).Label(tabLabel)
						btn.Children(func() {
							m.renderFileIcon(p, tCopy.Name, 13.5)
							fg := p.TextSecondary
							fw := 500
							if active {
								fg = p.Text
								fw = 600
							} else if dirty {
								fg = p.Text
							}
							ui.Text(tCopy.Name).Style(mygostyle.FontSize(p.FS(11.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(fw))), mygostyle.TextColor(fg), mygostyle.SingleLine(true))
							if hint != "" {
								ui.Text(hint).Style(mygostyle.FontSize(p.FS(10)), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true)).Direction(ui.LeftToRight)
							}
							m.renderCodeTabCloseDot(p, tCopy, dirty)
						})
						btn.OnClick(uikit.Action(func() {
							m.codeWS.ActiveTabPath = tCopy.Path
							m.saveCodeWorkspaceAsync()
							m.bumpEditorTabChange()
						}))
						m.attachCodeTabContextMenu(btn, tCopy)
					}
				})
			})
		})

		type tabBarControlsKey struct {
			total  int
			dirty  int
			locale string
		}
		ui.DynamicOn(func() tabBarControlsKey {
			m.editorRev.Track()
			_, dirtyCnt := m.editorTabsHash()
			return tabBarControlsKey{total: len(m.codeWS.Tabs), dirty: dirtyCnt, locale: i18n.Active()}
		}, func(ck tabBarControlsKey) {
			ui.Row().Unselectable().Style(mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.NoShrink(true)).Children(func() {
				if ck.dirty >= 2 {
					uikit.RenderPillButton(p, "cws-save-all-tabs", uikit.IconCheck, i18n.Tf("t_codews_btn_save_all", i18n.Args{"count": ck.dirty}), true, func() {
						m.saveAllDirtyCodeTabs()
					})
				}
				openLbl := i18n.Tf("t_codews_tabs_open_count", i18n.Args{"count": ck.total})
				dropBtn := ui.ButtonBase().Key("cws-tabs-open-menu").Style(
					mygostyle.Height(24), mygostyle.Padding(0, 7), mygostyle.Radius(6),
					mygostyle.Align(mygostyle.Center), mygostyle.Gap(4), mygostyle.Cursor(mygostyle.CursorPointer), mygostyle.NoShrink(true),
					mygostyle.Background(p.Card), mygostyle.BorderWidth(1), mygostyle.BorderColor(p.Border),
					mygostyle.Hover(mygostyle.Background(p.CardHover)), uikit.ControlMotion,
				).Label(openLbl)
				dropBtn.Children(func() {
					ui.Icon(uikit.IconList).Style(uikit.SizeAttr(11.5, 11.5), mygostyle.TextColor(p.TextSecondary), mygostyle.NoShrink(true))
					ui.Text(openLbl).Style(mygostyle.FontSize(p.FS(11)), mygostyle.FontWeight(mygostyle.Weight(p.FW(600))), mygostyle.FontFeatures("tnum"), mygostyle.TextColor(p.Text), mygostyle.SingleLine(true))
					ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
				})
				dropBtn.Menu(m.buildOpenTabsMenu)

				uikit.RenderPillButton(p, "cws-tabs-mode-vertical", uikit.IconSidebar, i18n.T("t_codews_tabs_vertical_btn"), false, func() {
					m.setEditorTabMode(codews.EditorTabVertical)
				})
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

func (m *Module) renderEditorVerticalTabRail(p uikit.Palette) {
	type vtabHeaderKey struct {
		total  int
		dirty  int
		locale string
	}
	type vtabListKey struct {
		count        int
		activePath   string
		tabsHash     uint64
		folderCount  int
		fileIconPack uikit.FileIconPackID
		locale       string
	}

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

		// Scrollable project-grouped vertical tab list (ScrollView outside DynamicOn keeps scroll position stable).
		ui.ScrollView().Key("cws-vtabs-scroll").Style(mygostyle.Grow(1), mygostyle.MinHeight(0), mygostyle.Width(mygostyle.Fill)).Children(func() {
			ui.DynamicOn(func() vtabListKey {
				m.editorRev.Track()
				_ = m.sidebarRev.Get()
				h, _ := m.editorTabsHash()
				return vtabListKey{
					count:        len(m.codeWS.Tabs),
					activePath:   m.codeWS.ActiveTabPath,
					tabsHash:     h,
					folderCount:  len(m.codeWS.Data.Folders),
					fileIconPack: m.effectiveFileIconPack(),
					locale:       i18n.Active(),
				}
			}, func(_ vtabListKey) {
				groups := groupEditorTabsByProject(m.codeWS.Tabs, m.codeWS.Data.Folders)
				showGroupHeaders := len(groups) > 1 || len(m.codeWS.Data.Folders) > 1
				ui.Column().Style(mygostyle.Width(mygostyle.Fill), mygostyle.Padding(6, 6), mygostyle.Gap(4)).Children(func() {
					for gi, grp := range groups {
						if showGroupHeaders {
							topPad := float32(2)
							if gi > 0 {
								topPad = 8
							}
							ui.Row().Unselectable().Style(
								mygostyle.Width(mygostyle.Fill), mygostyle.Padding(topPad, 6, 2, 6), mygostyle.Gap(5),
								mygostyle.Align(mygostyle.Center), mygostyle.NoShrink(true),
							).Children(func() {
								ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(11, 11), mygostyle.TextColor(p.TextMuted), mygostyle.NoShrink(true))
								ui.Text(grp.Title).Style(
									mygostyle.FontSize(p.FS(10.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(700))),
									mygostyle.TextColor(p.TextSecondary), mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.SingleLine(true),
								).Direction(ui.LeftToRight)
								ui.Text(fmt.Sprintf("%d", len(grp.Tabs))).Style(
									mygostyle.FontSize(p.FS(10)), mygostyle.FontFeatures("tnum"),
									mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true), mygostyle.NoShrink(true),
								)
							})
						}
						for _, t := range grp.Tabs {
							tCopy := t
							active := equalPath(tCopy.Path, m.codeWS.ActiveTabPath)
							dirty := tCopy.modified()
							relDir := tabGroupRelDir(tCopy, grp)
							bgCol := mygostyle.Transparent
							borderCol := mygostyle.Transparent
							hoverAttr := mygostyle.Hover(mygostyle.Background(p.CardHover))
							if active {
								bgCol = p.Card
								borderCol = p.AccentBorder
								if dirty {
									borderCol = p.Warning.Alpha(0.55)
								}
								hoverAttr = mygostyle.Hover(mygostyle.Background(p.Card))
							}
							tabLabel := tCopy.Name
							if dirty {
								tabLabel = i18n.Tf("t_codews_tab_unsaved_a11y", i18n.Args{"file": tCopy.Name})
							}
							btn := ui.ButtonBase().Key("cwstab-"+tCopy.Path).Style(
								mygostyle.Width(mygostyle.Fill), mygostyle.Padding(5, 7), mygostyle.Radius(7),
								mygostyle.Align(mygostyle.Center), mygostyle.Gap(6), mygostyle.Cursor(mygostyle.CursorPointer),
								mygostyle.Background(bgCol), mygostyle.BorderWidth(1), mygostyle.BorderColor(borderCol), hoverAttr,
							).Label(tabLabel)
							btn.Children(func() {
								if active {
									accentBar := p.Accent
									if dirty {
										accentBar = p.Warning
									}
									ui.Box().Style(mygostyle.Width(2.5), mygostyle.Height(16), mygostyle.Radius(2), mygostyle.Background(accentBar), mygostyle.NoShrink(true))
								}
								m.renderFileIcon(p, tCopy.Name, 13.5)
								fg := p.TextSecondary
								fw := 500
								if active {
									fg = p.Text
									fw = 600
								} else if dirty {
									fg = p.Text
								}
								ui.Column().Style(mygostyle.Grow(1), mygostyle.MinWidth(0), mygostyle.Gap(1)).Children(func() {
									ui.Text(tCopy.Name).Style(
										mygostyle.FontSize(p.FS(11.5)), mygostyle.FontWeight(mygostyle.Weight(p.FW(fw))),
										mygostyle.TextColor(fg), mygostyle.SingleLine(true),
									).Direction(ui.LeftToRight)
									if relDir != "" {
										ui.Text(relDir).Style(
											mygostyle.FontSize(p.FS(10)), mygostyle.TextColor(p.TextMuted), mygostyle.SingleLine(true),
										).Direction(ui.LeftToRight)
									}
								})
								m.renderCodeTabCloseDot(p, tCopy, dirty)
							})
							btn.OnClick(uikit.Action(func() {
								m.codeWS.ActiveTabPath = tCopy.Path
								m.saveCodeWorkspaceAsync()
								m.bumpEditorTabChange()
							}))
							m.attachCodeTabContextMenu(btn, tCopy)
						}
					}
				})
			})
		})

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
