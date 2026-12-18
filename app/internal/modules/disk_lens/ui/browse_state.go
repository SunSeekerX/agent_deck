package ui

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
	"github.com/egoist/mygo/ui"
)

// 原生 Windows Shell 右键菜单顶部插入的 AgentDeck 专属命令 ID（1..999 保留段）
const (
	diskShellCmdOpen uint32 = 10 + iota
	diskShellCmdExpandToggle
	diskShellCmdEnterDir
	diskShellCmdLocateTree
	diskShellCmdAnalyzeDir
	diskShellCmdRefreshDir
	diskShellCmdNewFolder
	diskShellCmdRename
	diskShellCmdTagApp
	diskShellCmdOpenTerminal
	diskShellCmdCopyPaths
	diskShellCmdSelectAll
	diskShellCmdClearSel
	diskShellCmdRecycle
	diskShellCmdDeletePerm
)

// selectDiskSidebarTarget 点击左侧垂直菜单盘符/WSL/目录项：
// 若已分析过则秒切回缓存的空间分析结果；若未分析则零等待秒开普通文件管理视图（不自动弹 UAC）。
func (m *Module) selectDiskSidebarTarget(t disklens.ScanTarget) {
	m.diskWS.SelectedTargetID = t.ID
	m.diskWS.ScanErr = ""
	if cached, ok := m.diskWS.AnalyzedTrees[t.ID]; ok && cached != nil {
		m.setActiveDiskTreeLocked(cached)
		m.diskWS.BrowseMode = false
		m.diskWS.DrillRoot = 0
		m.clearDiskSelection()
		m.diskWS.Expanded = make(map[uint32]bool, 64)
		m.expandTopDiskChildrenLocked()
		m.diskWS.FlatDirty = true
		return
	}
	m.setActiveDiskTreeLocked(nil)
	m.diskWS.BrowseMode = true
	m.clearDiskSelection()
	m.openDiskBrowseDir(t, t.Path)
}

// switchDiskToBrowseMode 从空间分析视图切换为当前目标的实时文件管理模式（默认定位到当前钻取目录）。
func (m *Module) switchDiskToBrowseMode() {
	tgt, ok := m.selectedDiskTarget()
	if !ok {
		return
	}
	startPath := tgt.Path
	if m.diskWS.ActiveTree != nil && m.diskWS.ActiveTree.Target.ID == tgt.ID {
		if m.diskWS.DrillRoot > 0 && int(m.diskWS.DrillRoot) < len(m.diskWS.ActiveTree.Nodes) {
			startPath = m.diskWS.ActiveTree.FullPath(m.diskWS.DrillRoot)
		}
	}
	m.diskWS.BrowseMode = true
	m.openDiskBrowseDir(tgt, startPath)
}

// switchDiskToAnalysisMode 若当前目标已缓存分析结果，立即切回完整空间分析视图。
func (m *Module) switchDiskToAnalysisMode() {
	tgt, ok := m.selectedDiskTarget()
	if !ok {
		return
	}
	if cached, exists := m.diskWS.AnalyzedTrees[tgt.ID]; exists && cached != nil {
		m.setActiveDiskTreeLocked(cached)
		m.diskWS.BrowseMode = false
		m.diskWS.FlatDirty = true
	}
}

// AnalyzeFolder 对任意子目录直接启动空间占用分析。
func (m *Module) AnalyzeFolder(baseTarget disklens.ScanTarget, dirPath string) {
	var folderTarget disklens.ScanTarget
	if baseTarget.Kind == disklens.TargetWSL {
		folderTarget = baseTarget
		folderTarget.Path = disklens.NormalizeBrowsePath(baseTarget, dirPath)
		if folderTarget.Path != "/" {
			folderTarget.ID = "wsl:" + strings.ToLower(baseTarget.Distro) + ":" + folderTarget.Path
			folderTarget.Label = baseTarget.Distro + " · " + folderTarget.Path
		}
	} else {
		folderTarget = disklens.TargetForFolder(dirPath)
		if len(strings.TrimRight(folderTarget.Path, `\`)) <= 2 {
			folderTarget = baseTarget
		}
	}

	if folderTarget.Kind == disklens.TargetFolder || folderTarget.ID != baseTarget.ID {
		found := false
		for i := range m.diskWS.Targets {
			if m.diskWS.Targets[i].ID == folderTarget.ID {
				m.diskWS.Targets[i] = folderTarget
				found = true
				break
			}
		}
		if !found {
			m.diskWS.Targets = append(m.diskWS.Targets, folderTarget)
		}
	}
	m.diskWS.SelectedTargetID = folderTarget.ID
	if m.isDemo() {
		m.selectDiskTarget(folderTarget, true)
		return
	}
	if folderTarget.Kind == disklens.TargetDrive && folderTarget.SupportsMFT {
		m.startDiskScanInternal(folderTarget, true, !disklens.IsProcessElevated(), true)
		return
	}
	m.StartDiskScan(folderTarget, folderTarget.SupportsMFT && disklens.IsProcessElevated(), false)
}

// openDiskBrowseDir 实时列出指定目录单层子项并附加微秒级软件归属匹配。
func (m *Module) openDiskBrowseDir(target disklens.ScanTarget, dirPath string, fallback ...bool) {
	fb := len(fallback) > 0 && fallback[0]
	m.openDiskBrowseDirInternal(target, dirPath, fb, false)
}

func (m *Module) openDiskBrowseDirInternal(target disklens.ScanTarget, dirPath string, fallback, preserveSelection bool) {
	norm := disklens.NormalizeBrowsePath(target, dirPath)
	sameDir := m.diskWS.BrowseTarget.ID == target.ID && m.diskWS.BrowsePath == norm
	if !sameDir {
		if m.diskWS.BrowseScroll != nil {
			m.diskWS.BrowseScroll.ScrollTo(0, 0)
		}
	}
	m.invalidateRecycleMetaCacheLocked()
	m.diskWS.lastBrowseClickPath = ""
	m.diskWS.lastBrowseClickAt = time.Time{}
	m.diskWS.BrowseTarget = target
	m.diskWS.BrowsePath = norm
	m.diskWS.BrowseErr = ""
	if !preserveSelection || !sameDir {
		m.clearDiskBrowseSelection()
	}

	if m.isDemo() {
		entries := buildDemoBrowseEntries(target, norm, m.diskWS.RuleMgr)
		disklens.SortBrowseEntries(entries, m.diskWS.BrowseSortCol, m.diskWS.BrowseSortAsc)
		m.diskWS.BrowseEntries = entries
		m.diskWS.BrowseLoading = false
		return
	}

	m.diskWS.BrowseSeq++
	seq := m.diskWS.BrowseSeq
	if !preserveSelection || !sameDir {
		m.diskWS.BrowseEntries = nil
	}
	m.diskWS.BrowseLoading = true
	rm := m.diskWS.RuleMgr
	localIdx := m.diskWS.LocalApps
	sortCol := m.diskWS.BrowseSortCol
	sortAsc := m.diskWS.BrowseSortAsc

	go func() {
		osKind := "windows"
		if target.Kind == disklens.TargetWSL {
			osKind = "wsl"
		}
		ae := disklens.CachedAttributionEngine(rm, localIdx, osKind)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		entries, err := disklens.ListDirectory(ctx, target, norm, ae)
		if err == nil {
			disklens.SortBrowseEntries(entries, sortCol, sortAsc)
		}
		if m.shuttingDown.Load() {
			return
		}
		m.updateUI(func() {
			if m.diskWS.BrowseSeq != seq {
				return
			}
			m.diskWS.BrowseLoading = false
			if err != nil {
				if fallback {
					if parent, ok := disklens.ParentDirPath(target, norm); ok {
						m.openDiskBrowseDir(target, parent, true)
						return
					}
				}
				m.diskWS.BrowseErr = err.Error()
				m.diskWS.BrowseEntries = nil
				return
			}
			m.diskWS.BrowseErr = ""
			m.diskWS.BrowseEntries = entries
			if preserveSelection && len(m.diskWS.BrowseSelected) > 0 {
				present := make(map[string]bool, len(entries))
				for _, e := range entries {
					present[e.FullPath] = true
				}
				for p := range m.diskWS.BrowseSelected {
					if !present[p] {
						delete(m.diskWS.BrowseSelected, p)
					}
				}
				if m.diskWS.BrowseActivePath != "" && !present[m.diskWS.BrowseActivePath] {
					m.diskWS.BrowseActivePath = ""
					for p := range m.diskWS.BrowseSelected {
						m.diskWS.BrowseActivePath = p
						break
					}
				}
				if m.diskWS.BrowseAnchorPath != "" && !present[m.diskWS.BrowseAnchorPath] {
					m.diskWS.BrowseAnchorPath = m.diskWS.BrowseActivePath
				}
			}
		})
	}()
}

func (m *Module) refreshDiskBrowseDir() {
	if m.diskWS.BrowsePath == "" {
		if tgt, ok := m.selectedDiskTarget(); ok {
			m.openDiskBrowseDir(tgt, tgt.Path)
		}
		return
	}
	m.openDiskBrowseDir(m.diskWS.BrowseTarget, m.diskWS.BrowsePath)
}

func (m *Module) refreshDiskBrowseDirPreserveSel() {
	if m.diskWS.BrowsePath == "" {
		return
	}
	m.openDiskBrowseDirInternal(m.diskWS.BrowseTarget, m.diskWS.BrowsePath, false, true)
}

func (m *Module) reattributeDiskBrowseEntriesLocked() {
	if len(m.diskWS.BrowseEntries) == 0 || m.diskWS.RuleMgr == nil {
		return
	}
	osKind := "windows"
	if m.diskWS.BrowseTarget.Kind == disklens.TargetWSL {
		osKind = "wsl"
	}
	ae := disklens.CachedAttributionEngine(m.diskWS.RuleMgr, m.diskWS.LocalApps, osKind)
	for i := range m.diskWS.BrowseEntries {
		e := &m.diskWS.BrowseEntries[i]
		sz := e.AllocSize
		if e.LogicalSize > sz {
			sz = e.LogicalSize
		}
		e.Attr = ae.MatchSinglePathForFS(e.FullPath, e.IsDir, sz, m.diskWS.BrowseTarget.FileSystem)
	}
}

func (m *Module) toggleDiskBrowseSort(col disklens.SortColumn) {
	if m.diskWS.BrowseSortCol == col {
		m.diskWS.BrowseSortAsc = !m.diskWS.BrowseSortAsc
	} else {
		m.diskWS.BrowseSortCol = col
		m.diskWS.BrowseSortAsc = col == disklens.SortByName
	}
	disklens.SortBrowseEntries(m.diskWS.BrowseEntries, m.diskWS.BrowseSortCol, m.diskWS.BrowseSortAsc)
}

func (m *Module) filteredDiskBrowseEntries() []disklens.BrowseEntry {
	q := strings.ToLower(strings.TrimSpace(m.activeQuery()))
	if q == "" {
		return m.diskWS.BrowseEntries
	}
	loc := m.effectiveLocale()
	out := make([]disklens.BrowseEntry, 0, len(m.diskWS.BrowseEntries))
	for _, e := range m.diskWS.BrowseEntries {
		if strings.Contains(strings.ToLower(e.Name), q) {
			out = append(out, e)
			continue
		}
		if e.Attr != nil && strings.Contains(strings.ToLower(e.Attr.LocalizedName(loc)), q) {
			out = append(out, e)
		}
	}
	return out
}

func (m *Module) clearDiskBrowseSelection() {
	m.diskWS.BrowseActivePath = ""
	m.diskWS.BrowseAnchorPath = ""
	if len(m.diskWS.BrowseSelected) > 0 {
		m.diskWS.BrowseSelected = make(map[string]bool, 16)
	}
}

func (m *Module) isDiskBrowseSelected(fullPath string) bool {
	if fullPath == "" {
		return false
	}
	return m.diskWS.BrowseSelected[fullPath]
}

func (m *Module) diskBrowseSelectedCount() int {
	return len(m.diskWS.BrowseSelected)
}

func (m *Module) selectSingleDiskBrowseEntry(fullPath string) {
	m.diskWS.BrowseSelected = map[string]bool{fullPath: true}
	m.diskWS.BrowseActivePath = fullPath
	m.diskWS.BrowseAnchorPath = fullPath
}

func (m *Module) toggleDiskBrowseSelection(fullPath string) {
	if m.diskWS.BrowseSelected == nil {
		m.diskWS.BrowseSelected = make(map[string]bool, 16)
	}
	if m.diskWS.BrowseSelected[fullPath] {
		delete(m.diskWS.BrowseSelected, fullPath)
		if m.diskWS.BrowseActivePath == fullPath {
			m.diskWS.BrowseActivePath = ""
			for k := range m.diskWS.BrowseSelected {
				m.diskWS.BrowseActivePath = k
				break
			}
		}
	} else {
		m.diskWS.BrowseSelected[fullPath] = true
		m.diskWS.BrowseActivePath = fullPath
		m.diskWS.BrowseAnchorPath = fullPath
	}
}

func (m *Module) selectDiskBrowseRowWithModifiers(fullPath string, mods ui.Modifiers, visible []disklens.BrowseEntry) {
	if mods&(ui.Ctrl|ui.Cmd) != 0 {
		m.toggleDiskBrowseSelection(fullPath)
		return
	}
	if mods&ui.Shift != 0 && m.diskWS.BrowseAnchorPath != "" && len(visible) > 0 {
		startPos, endPos := -1, -1
		for i, e := range visible {
			if e.FullPath == m.diskWS.BrowseAnchorPath {
				startPos = i
			}
			if e.FullPath == fullPath {
				endPos = i
			}
		}
		if startPos >= 0 && endPos >= 0 {
			if startPos > endPos {
				startPos, endPos = endPos, startPos
			}
			m.diskWS.BrowseSelected = make(map[string]bool, endPos-startPos+1)
			for i := startPos; i <= endPos; i++ {
				m.diskWS.BrowseSelected[visible[i].FullPath] = true
			}
			m.diskWS.BrowseActivePath = fullPath
			return
		}
	}
	m.selectSingleDiskBrowseEntry(fullPath)
}

func (m *Module) ensureDiskBrowseSelectedForContextMenu(fullPath string) {
	if !m.isDiskBrowseSelected(fullPath) {
		m.selectSingleDiskBrowseEntry(fullPath)
	}
}

func (m *Module) isAllVisibleDiskBrowseSelected(visible []disklens.BrowseEntry) bool {
	if len(visible) == 0 {
		return false
	}
	for _, e := range visible {
		if !m.diskWS.BrowseSelected[e.FullPath] {
			return false
		}
	}
	return true
}

func (m *Module) toggleDiskBrowseSelectAll(visible []disklens.BrowseEntry) {
	if len(visible) == 0 {
		return
	}
	if m.isAllVisibleDiskBrowseSelected(visible) {
		m.clearDiskBrowseSelection()
		return
	}
	m.diskWS.BrowseSelected = make(map[string]bool, len(visible))
	for _, e := range visible {
		m.diskWS.BrowseSelected[e.FullPath] = true
	}
	m.diskWS.BrowseActivePath = visible[0].FullPath
	m.diskWS.BrowseAnchorPath = visible[0].FullPath
}

type diskBrowseSelectionSummary struct {
	All            []disklens.BrowseEntry
	Deletable      []disklens.BrowseEntry
	TotalBytes     int64
	ProtectedCount int
}

func (m *Module) diskBrowseSelection() diskBrowseSelectionSummary {
	var sum diskBrowseSelectionSummary
	if len(m.diskWS.BrowseSelected) == 0 {
		return sum
	}
	for _, e := range m.diskWS.BrowseEntries {
		if !m.diskWS.BrowseSelected[e.FullPath] {
			continue
		}
		sum.All = append(sum.All, e)
		if !e.IsDir {
			sum.TotalBytes += e.AllocSize
		}
		if err := disklens.CheckDeletePathSafety(m.diskWS.BrowseTarget, e.FullPath, e.Attr); err == nil {
			sum.Deletable = append(sum.Deletable, e)
		} else {
			sum.ProtectedCount++
		}
	}
	return sum
}

func (m *Module) copySelectedDiskBrowsePaths() {
	sum := m.diskBrowseSelection()
	if len(sum.All) == 0 {
		return
	}
	paths := make([]string, len(sum.All))
	for i, e := range sum.All {
		paths[i] = e.FullPath
	}
	lbl := i18n.T("t_disk_action_copy_path")
	if len(paths) > 1 {
		lbl = i18n.T("t_disk_multi_btn_copy_paths")
	}
	m.copyText(lbl, strings.Join(paths, "\n"))
}

// OpenBrowseDeleteModal 针对普通文件管理模式的选中项打开统一的防呆删除确认弹窗。
func (m *Module) OpenBrowseDeleteModal(entries []disklens.BrowseEntry, permanent bool) {
	m.openDiskBrowseDeleteForTarget(m.diskWS.BrowseTarget, entries, permanent)
}

func (m *Module) openDiskBrowseDeleteForTarget(tgt disklens.ScanTarget, entries []disklens.BrowseEntry, permanent bool) {
	if len(entries) == 0 {
		return
	}
	isWSL := tgt.Kind == disklens.TargetWSL
	if isWSL {
		permanent = true
	}

	items := make([]diskDeleteItem, 0, len(entries))
	var totalBytes int64
	protectedSkip := 0
	autoPairedCount := 0
	seenPath := make(map[string]bool, len(entries))
	addEntry := func(e disklens.BrowseEntry, autoPaired bool) bool {
		lk := diskDeletePathLockKey(tgt, e.FullPath)
		if seenPath[lk] {
			return false
		}
		seenPath[lk] = true
		if err := disklens.CheckDeletePathSafety(tgt, e.FullPath, e.Attr); err != nil {
			protectedSkip++
			return false
		}
		sz := int64(0)
		fc := uint32(0)
		if !e.IsDir {
			sz = e.AllocSize
			fc = 1
		}
		items = append(items, diskDeleteItem{
			Path:       e.FullPath,
			Name:       e.Name,
			SizeBytes:  sz,
			FileCount:  fc,
			Attr:       e.Attr,
			IsBrowse:   true,
			IsDir:      e.IsDir,
			AutoPaired: autoPaired,
		})
		if autoPaired {
			autoPairedCount++
		}
		totalBytes += sz
		return true
	}
	for _, e := range entries {
		addEntry(e, false)
	}

	if !isWSL {
		var wanted map[string]bool
		for _, it := range items {
			if comp, ok := disklens.RecycleBinCompanionPath(it.Path); ok {
				if wanted == nil {
					wanted = make(map[string]bool)
				}
				wanted[diskDeletePathLockKey(tgt, comp)] = true
			}
		}
		if len(wanted) > 0 {
			for _, entry := range m.diskWS.BrowseEntries {
				if wanted[diskDeletePathLockKey(tgt, entry.FullPath)] {
					addEntry(entry, true)
				}
			}
		}
	}

	if len(items) == 0 {
		m.toast(i18n.T("t_disk_del_failed"), i18n.T("t_disk_protected_hint"), "warning")
		return
	}
	m.dismissDiskDeleteModal()
	m.diskWS.DeleteModalSeq++
	modalSeq := m.diskWS.DeleteModalSeq
	m.diskWS.DeleteModal = diskDeleteModalState{
		Open:            true,
		ModalSeq:        modalSeq,
		Target:          tgt,
		IsBrowse:        true,
		Items:           items,
		TotalBytes:      totalBytes,
		TotalFiles:      uint64(len(items)),
		ProtectedSkip:   protectedSkip,
		AutoPairedCount: autoPairedCount,
		Permanent:       permanent,
		IsWSL:           isWSL,
	}
	m.prepareDeleteModalIdentitiesLocked(modalSeq)
}

// OpenTagModalForPath 支持在普通文件管理模式下对任意路径标记软件归属。
func (m *Module) OpenTagModalForPath(target disklens.ScanTarget, fullPath, fallbackName string, attr *disklens.Attribution) {
	osKind := "windows"
	if target.Kind == disklens.TargetWSL {
		osKind = "wsl"
	}
	tm := diskTagModalState{
		Open:   true,
		Path:   fullPath,
		OSKind: osKind,
		Role:   disklens.RoleUserData,
		Safety: disklens.SafetyCaution,
	}
	if attr != nil {
		tm.AppName = attr.LocalizedName(m.effectiveLocale())
		if attr.Role != "" {
			tm.Role = attr.Role
		}
		if attr.Safety != "" && attr.Safety != disklens.SafetySystem {
			tm.Safety = attr.Safety
		}
		tm.Note = attr.LocalizedNote(m.effectiveLocale())
	} else {
		tm.AppName = fallbackName
	}
	m.diskWS.TagModal = tm
}

func (m *Module) openDiskPathInTerminal(target disklens.ScanTarget, fullPath, title string, isDir bool) {
	p := fullPath
	if !isDir {
		if target.Kind == disklens.TargetWSL {
			if slash := strings.LastIndexByte(p, '/'); slash > 0 {
				p = p[:slash]
			} else {
				p = "/"
			}
		} else {
			p = filepath.Dir(p)
		}
	}
	env := envscan.Environment{Kind: envscan.KindWindows, ID: "windows", Label: "Windows"}
	if target.Kind == disklens.TargetWSL {
		env = envscan.Environment{
			Kind:   envscan.KindWSL,
			ID:     "wsl:" + strings.ToLower(target.Distro),
			Distro: target.Distro,
			Label:  target.Label,
		}
	}
	m.openTerminal(host.TerminalLaunchRequest{
		Title:   title,
		WorkDir: p,
		Env:     env,
	})
}

// OpenNewFolderModal 打开新建文件夹弹窗。
func (m *Module) OpenNewFolderModal() {
	if m.diskWS.BrowsePath == "" {
		return
	}
	m.diskWS.NewFolderModal = diskNewFolderModalState{
		Open:      true,
		Target:    m.diskWS.BrowseTarget,
		ParentDir: m.diskWS.BrowsePath,
	}
}

func (m *Module) confirmDiskNewFolderAsync() {
	nm := m.diskWS.NewFolderModal
	if !nm.Open || nm.Busy {
		return
	}
	isWSL := nm.Target.Kind == disklens.TargetWSL
	name := nm.NameDraft
	if !isWSL {
		name = strings.TrimSpace(name)
	}
	if err := disklens.ValidateEntryName(name, isWSL); err != nil {
		m.diskWS.NewFolderModal.ErrMsg = err.Error()
		m.modalRev.Bump()
		return
	}
	if m.isDemo() {
		full := filepath.Join(nm.ParentDir, name)
		if isWSL {
			full = strings.TrimRight(nm.ParentDir, "/") + "/" + name
		}
		m.diskWS.BrowseEntries = append([]disklens.BrowseEntry{{
			Name:     name,
			FullPath: full,
			IsDir:    true,
			Flags:    disklens.FlagDir,
			ModTime:  time.Now().Unix(),
		}}, m.diskWS.BrowseEntries...)
		disklens.SortBrowseEntries(m.diskWS.BrowseEntries, m.diskWS.BrowseSortCol, m.diskWS.BrowseSortAsc)
		m.syncAnalyzedCacheAfterNewFolderLocked(nm.Target, nm.ParentDir, name)
		m.diskWS.NewFolderModal.Open = false
		m.modalRev.Bump()
		m.contentRev.Bump()
		m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_toast_folder_created", i18n.Args{"name": name}), "success")
		return
	}

	m.diskWS.NewFolderModal.Busy = true
	m.diskWS.NewFolderModal.ErrMsg = ""
	m.modalRev.Bump()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := disklens.CreateFolder(ctx, nm.Target, nm.ParentDir, name)
		m.updateUI(func() {
			m.diskWS.NewFolderModal.Busy = false
			if err != nil {
				m.diskWS.NewFolderModal.ErrMsg = err.Error()
				return
			}
			m.diskWS.NewFolderModal.Open = false
			m.refreshDiskBrowseDir()
			m.syncAnalyzedCacheAfterNewFolderLocked(nm.Target, nm.ParentDir, name)
			m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_toast_folder_created", i18n.Args{"name": name}), "success")
		})
	}()
}

// OpenRenameModal 打开文件/文件夹重命名弹窗（同时兼容普通浏览模式与已分析树模式）。
func (m *Module) OpenRenameModal(target disklens.ScanTarget, fullPath, oldName string, isBrowse bool, nodeIdx uint32, source ...*disklens.ScanTree) {
	if disklens.IsProtectedPathForFS(fullPath, target.Kind == disklens.TargetWSL, target.FileSystem) {
		m.toast(i18n.T("t_disk_toast_op_failed"), i18n.T("t_disk_protected_hint"), "warning")
		return
	}
	var srcTree *disklens.ScanTree
	if !isBrowse {
		if len(source) > 0 {
			srcTree = source[0]
		} else {
			srcTree = m.diskWS.AnalyzedTrees[target.ID]
		}
		if srcTree == nil && m.diskWS.ActiveTree != nil && m.diskWS.ActiveTree.Target.ID == target.ID {
			srcTree = m.diskWS.ActiveTree
		}
		if srcTree == nil {
			return
		}
		idx, ok := srcTree.FindNodeByPath(fullPath)
		if !ok || idx == 0 {
			return
		}
		nodeIdx = idx
	}
	m.diskWS.RenameModal = diskRenameModalState{
		Open:       true,
		Target:     target,
		SourceTree: srcTree,
		TargetPath: fullPath,
		OldName:    oldName,
		NameDraft:  oldName,
		IsBrowse:   isBrowse,
		NodeIdx:    nodeIdx,
	}
}

func (m *Module) confirmDiskRenameAsync() {
	rm := m.diskWS.RenameModal
	if !rm.Open || rm.Busy {
		return
	}
	isWSL := rm.Target.Kind == disklens.TargetWSL
	newName := rm.NameDraft
	if !isWSL {
		newName = strings.TrimSpace(newName)
	}
	if err := disklens.ValidateEntryName(newName, isWSL); err != nil {
		m.diskWS.RenameModal.ErrMsg = err.Error()
		m.modalRev.Bump()
		return
	}
	if newName == rm.OldName {
		m.diskWS.RenameModal.Open = false
		m.modalRev.Bump()
		return
	}
	if m.isDemo() {
		if rm.IsBrowse {
			for i := range m.diskWS.BrowseEntries {
				if m.diskWS.BrowseEntries[i].FullPath == rm.TargetPath {
					m.diskWS.BrowseEntries[i].Name = newName
					if isWSL {
						dir := strings.TrimRight(rm.TargetPath[:strings.LastIndex(rm.TargetPath, "/")+1], "/")
						m.diskWS.BrowseEntries[i].FullPath = dir + "/" + newName
					} else {
						m.diskWS.BrowseEntries[i].FullPath = filepath.Join(filepath.Dir(rm.TargetPath), newName)
					}
					break
				}
			}
			disklens.SortBrowseEntries(m.diskWS.BrowseEntries, m.diskWS.BrowseSortCol, m.diskWS.BrowseSortAsc)
			m.clearDiskBrowseSelection()
			m.syncAnalyzedCacheAfterRenameLocked(rm.Target, rm.TargetPath, newName)
		} else if rm.SourceTree != nil && rm.NodeIdx > 0 {
			m.stopDiskFlatSearchLocked()
			if renameDiskTreePath(rm.SourceTree, rm.TargetPath, newName) {
				m.reattributeDiskTreeLocked(rm.SourceTree)
				if m.diskWS.ActiveTree == rm.SourceTree {
					m.diskWS.FlatDirty = true
				}
			}
		}
		m.diskWS.RenameModal.Open = false
		m.modalRev.Bump()
		m.contentRev.Bump()
		m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_toast_renamed", i18n.Args{"name": newName}), "success")
		return
	}

	m.diskWS.RenameModal.Busy = true
	m.diskWS.RenameModal.ErrMsg = ""
	m.modalRev.Bump()
	srcTree := rm.SourceTree
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := disklens.RenameItem(ctx, rm.Target, rm.TargetPath, newName)
		m.updateUI(func() {
			m.diskWS.RenameModal.Busy = false
			if err != nil {
				m.diskWS.RenameModal.ErrMsg = err.Error()
				return
			}
			m.diskWS.RenameModal.Open = false
			m.invalidateRecycleMetaCacheLocked()
			if rm.IsBrowse {
				m.clearDiskBrowseSelection()
				m.syncAnalyzedCacheAfterRenameLocked(rm.Target, rm.TargetPath, newName)
				m.refreshDiskBrowseDir()
			} else if srcTree != nil && rm.NodeIdx > 0 && int(rm.NodeIdx) < len(srcTree.Nodes) {
				m.stopDiskFlatSearchLocked()
				if renameDiskTreePath(srcTree, rm.TargetPath, newName) {
					m.reattributeDiskTreeLocked(srcTree)
					if m.diskWS.ActiveTree == srcTree {
						m.diskWS.FlatDirty = true
					}
				}
				m.syncAnalyzedCacheAfterRenameLocked(rm.Target, rm.TargetPath, newName)
			}
			m.toast(i18n.T("t_disk_title"), i18n.Tf("t_disk_toast_renamed", i18n.Args{"name": newName}), "success")
		})
	}()
}

// shouldUseNativeWinShellMenu 判断当前右键目标是否默认直出 Windows 原生 Shell 右键菜单。
func (m *Module) shouldUseNativeWinShellMenu(target disklens.ScanTarget) bool {
	if runtime.GOOS != "windows" || m.isDemo() || m.disableDesktop() {
		return false
	}
	return target.Kind != disklens.TargetWSL
}

// isDiskTreeSelectionCrossDir 检测在分析树/大文件榜中右键点击 idx 时，当前有效选中集合是否跨多个父目录。
func (m *Module) isDiskTreeSelectionCrossDir(tree *disklens.ScanTree, idx uint32) bool {
	if tree == nil || idx == 0 || !m.isDiskNodeSelected(idx) || m.diskSelectedCount() <= 1 {
		return false
	}
	ws := &m.diskWS
	if ws.CrossDirTree == tree && ws.CrossDirRevision == tree.Revision && ws.CrossDirSelectionSeq == ws.SelectionSeq {
		return ws.CrossDirValue
	}
	ws.CrossDirTree, ws.CrossDirRevision, ws.CrossDirSelectionSeq = tree, tree.Revision, ws.SelectionSeq
	ws.CrossDirValue = false
	var parent uint32
	haveParent := false
	for id := range ws.SelectedSet {
		if id == 0 || int(id) >= len(tree.Nodes) || tree.Nodes[id].IsDeleted() {
			continue
		}
		covered := false
		for cur, guard := tree.Nodes[id].Parent, 0; cur != 0 && int(cur) < len(tree.Nodes) && guard < 256; guard++ {
			if ws.SelectedSet[cur] {
				covered = true
				break
			}
			next := tree.Nodes[cur].Parent
			if next == cur {
				break
			}
			cur = next
		}
		if covered {
			continue
		}
		if haveParent && tree.Nodes[id].Parent != parent {
			ws.CrossDirValue = true
			break
		}
		parent, haveParent = tree.Nodes[id].Parent, true
	}
	return ws.CrossDirValue
}

// triggerDiskTreeNativeShellMenu 在独立 STA 线程弹出 Windows 原生 Shell 右键菜单（顶部集成 AgentDeck 专属命令）。
func (m *Module) triggerDiskTreeNativeShellMenu(tree *disklens.ScanTree, idx uint32, inTreeTab, extended bool) {
	if tree == nil || idx == 0 || int(idx) >= len(tree.Nodes) || tree.Nodes[idx].IsDeleted() {
		return
	}
	m.ensureDiskNodeSelectedForContextMenu(idx)
	sum := m.diskEffectiveSelection(tree)
	if len(sum.All) == 0 {
		return
	}

	isWSL := tree.Target.Kind == disklens.TargetWSL
	winPaths := make([]string, 0, len(sum.All))
	for _, id := range sum.All {
		p := tree.FullPath(id)
		if isWSL {
			p = disklens.WSLPathToUNC(tree.Target.Distro, p)
			if p == "" {
				m.toast(i18n.T("t_disk_toast_op_failed"), disklens.ErrWSLWindowsPath.Error(), "warning")
				return
			}
		}
		if p != "" {
			winPaths = append(winPaths, p)
		}
	}
	if len(winPaths) == 0 {
		return
	}

	var custom []disklens.ShellMenuCustomItem
	if len(sum.All) > 1 {
		custom = append(custom,
			disklens.ShellMenuCustomItem{
				ID:       diskShellCmdCopyPaths,
				Label:    i18n.T("t_disk_multi_btn_copy_paths"),
				Disabled: false,
			},
			disklens.ShellMenuCustomItem{
				ID:    diskShellCmdClearSel,
				Label: i18n.T("t_disk_multi_btn_clear"),
			},
		)
		if !isWSL {
			custom = append(custom, disklens.ShellMenuCustomItem{
				ID:       diskShellCmdRecycle,
				Label:    i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)}),
				Disabled: len(sum.Deletable) == 0,
			})
		}
		custom = append(custom, disklens.ShellMenuCustomItem{
			ID:             diskShellCmdDeletePerm,
			Label:          i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)}),
			Disabled:       len(sum.Deletable) == 0,
			SeparatorAfter: true,
		})
	} else {
		nd := tree.Nodes[idx]
		if inTreeTab && nd.IsDir() {
			expLbl := i18n.T("t_disk_menu_expand")
			if m.diskWS.Expanded[idx] {
				expLbl = i18n.T("t_disk_menu_collapse")
			}
			custom = append(custom,
				disklens.ShellMenuCustomItem{ID: diskShellCmdExpandToggle, Label: expLbl},
				disklens.ShellMenuCustomItem{ID: diskShellCmdEnterDir, Label: i18n.T("t_disk_action_enter")},
				disklens.ShellMenuCustomItem{ID: diskShellCmdRefreshDir, Label: i18n.T("t_disk_action_refresh_dir")},
			)
		} else if !inTreeTab {
			custom = append(custom, disklens.ShellMenuCustomItem{
				ID:    diskShellCmdLocateTree,
				Label: i18n.T("t_disk_action_locate_tree"),
			})
		}
		custom = append(custom,
			disklens.ShellMenuCustomItem{ID: diskShellCmdTagApp, Label: i18n.T("t_disk_action_tag")},
			disklens.ShellMenuCustomItem{ID: diskShellCmdOpenTerminal, Label: i18n.T("t_disk_action_terminal")},
			disklens.ShellMenuCustomItem{ID: diskShellCmdCopyPaths, Label: i18n.T("t_disk_action_copy_path"), SeparatorAfter: true},
		)
	}

	parentIdx := tree.Nodes[idx].Parent
	fullPath := tree.FullPath(idx)
	nodeName := tree.NodeName(idx)
	targetCopy := tree.Target
	forceProtected := sum.ProtectedCount > 0
	affectedNodes := append([]uint32(nil), sum.All...)
	affectedPaths := make([]string, len(sum.All))
	for i, id := range sum.All {
		affectedPaths[i] = tree.FullPath(id)
	}

	go func() {
		res, err := disklens.ShowWindowsShellContextMenuWithGuard(winPaths, extended, forceProtected, custom)
		m.updateUI(func() {
			if err != nil {
				if errors.Is(err, disklens.ErrProtectedSystemPath) {
					m.toast(i18n.T("t_disk_toast_op_failed"), i18n.T("t_disk_protected_hint"), "warning")
					return
				}
				m.toast(i18n.T("t_disk_toast_op_failed"), err.Error(), "error")
				return
			}
			if res.Cancelled {
				return
			}
			if res.CustomID > 0 {
				if res.CustomID == diskShellCmdCopyPaths {
					m.copyText(i18n.T("t_disk_multi_btn_copy_paths"), strings.Join(affectedPaths, "\n"))
					return
				}
				contextTree := m.diskWS.AnalyzedTrees[targetCopy.ID]
				if contextTree == nil {
					return
				}
				contextIdx, found := contextTree.FindNodeByPath(fullPath)
				if !found || contextIdx == 0 {
					return
				}
				switch res.CustomID {
				case diskShellCmdExpandToggle, diskShellCmdEnterDir, diskShellCmdLocateTree:
					if m.diskWS.ActiveTree != contextTree {
						m.selectDiskSidebarTarget(contextTree.Target)
					}
					if res.CustomID == diskShellCmdExpandToggle {
						m.toggleDiskNodeExpand(contextIdx)
					}
					if res.CustomID == diskShellCmdEnterDir {
						m.drillIntoDiskNode(contextIdx)
					}
					if res.CustomID == diskShellCmdLocateTree {
						m.LocateNodeInTree(contextIdx)
					}
				case diskShellCmdRefreshDir:
					m.refreshDiskTreeNodeAsync(contextTree, contextIdx, true)
				case diskShellCmdTagApp:
					m.OpenTagModalForPath(targetCopy, fullPath, nodeName, contextTree.NodeAttr(contextIdx))
				case diskShellCmdOpenTerminal:
					m.openDiskPathInTerminal(targetCopy, fullPath, nodeName, contextTree.Nodes[contextIdx].IsDir())
				case diskShellCmdClearSel:
					if m.diskWS.ActiveTree == contextTree {
						m.clearDiskSelection()
					}
				case diskShellCmdRecycle, diskShellCmdDeletePerm:
					ids := make([]uint32, 0, len(affectedPaths))
					for _, p := range affectedPaths {
						id, ok := contextTree.FindNodeByPath(p)
						if !ok || id == 0 {
							return
						}
						ids = append(ids, id)
					}
					m.openDiskDeleteFromTree(contextTree, ids, res.CustomID == diskShellCmdDeletePerm)
				}
				return
			}

			if res.NativeVerb == "rename" {
				if forceProtected {
					m.toast(i18n.T("t_disk_toast_op_failed"), i18n.T("t_disk_protected_hint"), "warning")
					return
				}
				m.OpenRenameModal(targetCopy, fullPath, nodeName, false, idx, tree)
				return
			}
			if res.InvokedNative && shouldRefreshAfterShellVerb(res.NativeVerb) {
				go func() {
					time.Sleep(260 * time.Millisecond)
					m.updateUI(func() {
						if parentIdx > 0 {
							m.refreshDiskTreeNodeAsync(tree, parentIdx, false)
						} else {
							m.syncDiskTreeAfterRootChildNativeOpAsync(tree, affectedNodes, affectedPaths)
						}
					})
				}()
			}
		})
	}()
}

// triggerDiskBrowseNativeShellMenu 在普通文件管理模式下直出 Windows 原生 Shell 右键菜单。
func (m *Module) triggerDiskBrowseNativeShellMenu(target disklens.ScanTarget, entry disklens.BrowseEntry, extended bool) {
	m.ensureDiskBrowseSelectedForContextMenu(entry.FullPath)
	sum := m.diskBrowseSelection()
	if len(sum.All) == 0 {
		return
	}

	isWSL := target.Kind == disklens.TargetWSL
	winPaths := make([]string, 0, len(sum.All))
	for _, e := range sum.All {
		p := e.FullPath
		if isWSL {
			p = disklens.WSLPathToUNC(target.Distro, p)
			if p == "" {
				m.toast(i18n.T("t_disk_toast_op_failed"), disklens.ErrWSLWindowsPath.Error(), "warning")
				return
			}
		}
		if p != "" {
			winPaths = append(winPaths, p)
		}
	}
	if len(winPaths) == 0 {
		return
	}

	var custom []disklens.ShellMenuCustomItem
	if len(sum.All) > 1 {
		custom = append(custom,
			disklens.ShellMenuCustomItem{ID: diskShellCmdCopyPaths, Label: i18n.T("t_disk_multi_btn_copy_paths")},
			disklens.ShellMenuCustomItem{ID: diskShellCmdClearSel, Label: i18n.T("t_disk_multi_btn_clear")},
		)
		if !isWSL {
			custom = append(custom, disklens.ShellMenuCustomItem{
				ID:       diskShellCmdRecycle,
				Label:    i18n.Tf("t_disk_multi_btn_recycle", i18n.Args{"count": len(sum.Deletable)}),
				Disabled: len(sum.Deletable) == 0,
			})
		}
		custom = append(custom, disklens.ShellMenuCustomItem{
			ID:             diskShellCmdDeletePerm,
			Label:          i18n.Tf("t_disk_multi_btn_delete_perm", i18n.Args{"count": len(sum.Deletable)}),
			Disabled:       len(sum.Deletable) == 0,
			SeparatorAfter: true,
		})
	} else {
		if entry.IsDir {
			custom = append(custom,
				disklens.ShellMenuCustomItem{ID: diskShellCmdEnterDir, Label: i18n.T("t_disk_action_enter")},
				disklens.ShellMenuCustomItem{ID: diskShellCmdAnalyzeDir, Label: i18n.T("t_disk_browse_btn_analyze_dir")},
			)
		} else {
			custom = append(custom, disklens.ShellMenuCustomItem{ID: diskShellCmdOpen, Label: i18n.T("t_disk_browse_btn_open")})
		}
		custom = append(custom,
			disklens.ShellMenuCustomItem{ID: diskShellCmdTagApp, Label: i18n.T("t_disk_action_tag")},
			disklens.ShellMenuCustomItem{ID: diskShellCmdOpenTerminal, Label: i18n.T("t_disk_action_terminal")},
			disklens.ShellMenuCustomItem{ID: diskShellCmdCopyPaths, Label: i18n.T("t_disk_action_copy_path"), SeparatorAfter: true},
		)
	}

	forceProtected := sum.ProtectedCount > 0
	browseDir := m.diskWS.BrowsePath
	selectedPaths := make([]string, len(sum.All))
	for i, e := range sum.All {
		selectedPaths[i] = e.FullPath
	}

	go func() {
		res, err := disklens.ShowWindowsShellContextMenuWithGuard(winPaths, extended, forceProtected, custom)
		m.updateUI(func() {
			if err != nil {
				if errors.Is(err, disklens.ErrProtectedSystemPath) {
					m.toast(i18n.T("t_disk_toast_op_failed"), i18n.T("t_disk_protected_hint"), "warning")
					return
				}
				m.toast(i18n.T("t_disk_toast_op_failed"), err.Error(), "error")
				return
			}
			if res.Cancelled {
				return
			}
			if res.CustomID > 0 {
				switch res.CustomID {
				case diskShellCmdEnterDir:
					m.diskWS.SelectedTargetID = target.ID
					m.diskWS.ActiveTree = m.diskWS.AnalyzedTrees[target.ID]
					m.diskWS.BrowseMode = true
					m.openDiskBrowseDir(target, entry.FullPath)
				case diskShellCmdOpen:
					m.openDiskItemDefault(target, entry.FullPath)
				case diskShellCmdAnalyzeDir:
					m.AnalyzeFolder(target, entry.FullPath)
				case diskShellCmdTagApp:
					m.OpenTagModalForPath(target, entry.FullPath, entry.Name, entry.Attr)
				case diskShellCmdOpenTerminal:
					m.openDiskPathInTerminal(target, entry.FullPath, entry.Name, entry.IsDir)
				case diskShellCmdCopyPaths:
					m.copyText(i18n.T("t_disk_multi_btn_copy_paths"), strings.Join(selectedPaths, "\n"))
				case diskShellCmdClearSel:
					if m.diskWS.BrowseTarget.ID == target.ID {
						m.clearDiskBrowseSelection()
					}
				case diskShellCmdRecycle:
					m.openDiskBrowseDeleteForTarget(target, sum.All, false)
				case diskShellCmdDeletePerm:
					m.openDiskBrowseDeleteForTarget(target, sum.All, true)
				}
				return
			}
			if res.NativeVerb == "rename" {
				if forceProtected {
					m.toast(i18n.T("t_disk_toast_op_failed"), i18n.T("t_disk_protected_hint"), "warning")
					return
				}
				m.OpenRenameModal(target, entry.FullPath, entry.Name, true, 0)
				return
			}
			if res.InvokedNative && shouldRefreshAfterShellVerb(res.NativeVerb) {
				m.syncDiskBrowseAfterNativeOpAsync(target, browseDir, selectedPaths)
			}
		})
	}()
}

func (m *Module) syncDiskBrowseAfterNativeOpAsync(target disklens.ScanTarget, browseDir string, selectedPaths []string) {
	paths := append([]string(nil), selectedPaths...)
	go func() {
		time.Sleep(260 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		entries, err := disklens.ListDirectory(ctx, target, browseDir, nil)
		key := func(p string) string {
			if target.Kind == disklens.TargetWSL {
				return p
			}
			return strings.ToLower(p)
		}
		present := make(map[string]bool, len(entries))
		for _, entry := range entries {
			present[key(entry.FullPath)] = true
		}
		var gonePaths []string
		if err == nil {
			for _, p := range paths {
				if !present[key(p)] {
					gonePaths = append(gonePaths, p)
				}
			}
		}
		m.updateUI(func() {
			if m.diskWS.BrowseMode && diskTargetSameScope(m.diskWS.BrowseTarget, target) && key(m.diskWS.BrowsePath) == key(browseDir) {
				m.refreshDiskBrowseDir()
			}
			if len(gonePaths) > 0 {
				m.syncAnalyzedCacheAfterDeleteLocked(target, gonePaths)
			}
			if err == nil && browseDir != "" {
				for _, cached := range m.diskWS.AnalyzedTrees {
					if cached == nil || !diskTargetSameScope(cached.Target, target) {
						continue
					}
					if dirIdx, ok := cached.FindNodeByPath(browseDir); ok {
						if dirIdx > 0 {
							m.refreshDiskTreeNodeAsync(cached, dirIdx, false)
						} else {
							var ids []uint32
							for _, p := range paths {
								if id, exists := cached.FindNodeByPath(p); exists && id > 0 {
									ids = append(ids, id)
								}
							}
							m.syncDiskTreeAfterRootChildNativeOpAsync(cached, ids, paths)
						}
					}
				}
			}
			m.refreshDiskTargetCapacityAsync(target)
		})
	}()
}

func shouldRefreshAfterShellVerb(verb string) bool {
	switch strings.ToLower(strings.TrimSpace(verb)) {
	case "copy", "properties", "open", "explore", "find", "preview", "print":
		return false
	default:
		return true
	}
}

func renameDiskTreePath(tree *disklens.ScanTree, oldPath, newName string) bool {
	if tree == nil {
		return false
	}
	idx, ok := tree.FindNodeByPath(oldPath)
	return ok && idx > 0 && tree.RenameNode(idx, newName)
}

func (m *Module) openDiskItemDefault(target disklens.ScanTarget, fullPath string) {
	if m.isDemo() || m.disableDesktop() {
		return
	}
	go func() {
		if err := disklens.OpenItemDefault(target, fullPath); err != nil {
			m.updateUI(func() { m.toast(i18n.T("t_disk_toast_op_failed"), err.Error(), "error") })
		}
	}()
}

func (m *Module) revealDiskItem(target disklens.ScanTarget, fullPath string, isDir bool) {
	if m.isDemo() || m.disableDesktop() {
		return
	}
	go func() {
		if err := disklens.RevealInExplorer(target, fullPath, isDir); err != nil {
			m.updateUI(func() { m.toast(i18n.T("t_disk_toast_op_failed"), err.Error(), "error") })
		}
	}()
}
