package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

// treeEntryDrag is the internal drag payload for moving files/folders inside the explorer tree.
type treeEntryDrag struct {
	Path     string
	IsDir    bool
	FolderID string
}

// =============================================================================
// 1. Reveal Path in Explorer Tree & Auto-Reveal
// =============================================================================

func (m *Module) withSuppressAutoReveal(fn func()) {
	m.codeWS.suppressAutoReveal++
	defer func() { m.codeWS.suppressAutoReveal-- }()
	fn()
}

func (m *Module) maybeAutoRevealInSidebarTree(filePath string) {
	if m.codeWS.suppressAutoReveal > 0 || m.codeWS.Data.DisableAutoReveal || strings.TrimSpace(filePath) == "" {
		return
	}
	m.revealPathInSidebarTreeOpts(filePath, true)
}

// revealPathInSidebarTree expands all ancestor directories of targetPath inside its
// workspace root folder and queues a virtual-list scroll to center it.
func (m *Module) revealPathInSidebarTree(targetPath string) bool {
	return m.revealPathInSidebarTreeOpts(targetPath, false)
}

func (m *Module) revealPathInSidebarTreeOpts(targetPath string, onlyIfOffscreen bool) bool {
	clean := filepath.Clean(strings.TrimSpace(targetPath))
	if clean == "" || clean == "." {
		return false
	}
	var matched *codews.WorkspaceFolder
	bestLen := -1
	for i := range m.codeWS.Data.Folders {
		f := &m.codeWS.Data.Folders[i]
		if isPathWithinRoot(clean, f.Path) {
			if l := len(canonicalTabPathKey(f.Path)); l > bestLen {
				bestLen = l
				matched = f
			}
		}
	}
	if matched == nil {
		return false
	}
	root := filepath.Clean(matched.Path)
	m.codeWS.Data.ActiveFolderID = matched.ID
	if !m.isWorkspaceDirExpanded(matched.ID, root, root) {
		m.setWorkspaceDirExpanded(matched.ID, root, root, true)
	} else {
		m.ensureDirLoaded(root)
	}

	isTargetDir := equalPath(clean, root)
	if !isTargetDir {
		if info, serr := os.Stat(clean); serr == nil && info.IsDir() {
			isTargetDir = true
		}
	}

	// Walk from root down to the parent directory of clean, expanding each segment.
	if !equalPath(clean, root) {
		rel, err := filepath.Rel(root, clean)
		if err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			parts := strings.Split(filepath.ToSlash(rel), "/")
			cur := root
			// Expand all parent directories (exclude the final file segment unless target itself is a dir).
			lastIdx := len(parts) - 1
			if isTargetDir {
				lastIdx = len(parts)
			}
			for i := 0; i < lastIdx; i++ {
				if parts[i] == "" {
					continue
				}
				cur = filepath.Join(cur, parts[i])
				if !m.isWorkspaceDirExpanded(matched.ID, root, cur) {
					m.setWorkspaceDirExpanded(matched.ID, root, cur, true)
				} else {
					m.ensureDirLoaded(cur)
				}
			}
		}
	}

	key := "f:" + matched.ID + ":" + clean
	if isTargetDir {
		key = "d:" + matched.ID + ":" + clean
		if equalPath(clean, root) {
			key = "r:" + matched.ID
		}
	}
	m.selectSingleTreePath(key, clean, isTargetDir)
	m.codeWS.PendingRevealPath = clean
	m.codeWS.PendingRevealIfOffscreen = onlyIfOffscreen
	m.sidebarRev.Bump()
	return true
}

// =============================================================================
// 2. Internal Tree Copy / Cut / Paste / Duplicate / Drag-Move
// =============================================================================

func (m *Module) snapshotExternalClipboardFingerprint(c *ui.Context) string {
	hasImg, hasFiles := m.clipboardPasteCapabilities(c)
	if !hasImg && !hasFiles {
		return ""
	}
	h := sha256.New()
	if hasFiles {
		h.Write([]byte("files:"))
		for _, f := range m.readClipboardFiles(c) {
			h.Write([]byte(f))
			h.Write([]byte{0})
		}
	}
	if hasImg {
		h.Write([]byte("img:"))
		if payload, ok := m.readClipboardImage(c); ok {
			b := payload.Bytes
			fmt.Fprintf(h, "%s:%d:", payload.Ext, len(b))
			if len(b) > 256 {
				h.Write(b[:256])
				h.Write(b[len(b)-256:])
			} else {
				h.Write(b)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func (m *Module) clearInternalTreeClipboard() {
	m.codeWS.TreeClipboardPaths = nil
	m.codeWS.TreeClipboardCut = false
	m.codeWS.TreeClipboardSeq = 0
	m.codeWS.TreeClipboardOSFP = ""
}

func (m *Module) CopyTreeEntryToInternalClipboard(entryPath string) {
	clean := filepath.Clean(strings.TrimSpace(entryPath))
	if clean == "" || clean == "." {
		return
	}
	m.setTreeClipboard([]string{clean}, false)
}

func (m *Module) CutTreeEntryToInternalClipboard(entryPath string) {
	clean := filepath.Clean(strings.TrimSpace(entryPath))
	if clean == "" || clean == "." {
		return
	}
	m.setTreeClipboard([]string{clean}, true)
}

func treeItemSummary(first string, count int) string {
	name := filepath.Base(first)
	if count > 1 {
		return i18n.Tf("t_codews_tree_toast_pasted_files_multi", i18n.Args{"name": name, "count": count})
	}
	return name
}

func (m *Module) setTreeClipboard(paths []string, cut bool) {
	if len(paths) == 0 {
		return
	}
	title := "t_codews_tree_cut_toast"
	if !cut {
		m.writeTreeEntriesToSystemClipboard(m.focusContext, paths)
		title = "t_codews_tree_copied_toast"
	}
	m.codeWS.TreeClipboardPaths = paths
	m.codeWS.TreeClipboardCut = cut
	m.codeWS.TreeClipboardSeq = osClipboardSequenceNumber()
	m.codeWS.TreeClipboardOSFP = m.snapshotExternalClipboardFingerprint(m.focusContext)
	m.toast(i18n.T(title), treeItemSummary(paths[0], len(paths)), "info")
}

func (m *Module) HasInternalTreeClipboard() bool {
	return len(m.codeWS.TreeClipboardPaths) > 0
}

// isInternalTreeClipboardCurrent reports whether the internal tree clipboard is still valid
// and has not been superseded by a newer external OS clipboard change (screenshot or Explorer copy).
func (m *Module) isInternalTreeClipboardCurrent(c *ui.Context) bool {
	if len(m.codeWS.TreeClipboardPaths) == 0 {
		return false
	}
	curSeq := osClipboardSequenceNumber()
	if curSeq != 0 && m.codeWS.TreeClipboardSeq != 0 && curSeq != m.codeWS.TreeClipboardSeq {
		m.clearInternalTreeClipboard()
		return false
	}
	if curFP := m.snapshotExternalClipboardFingerprint(c); curFP != "" && curFP != m.codeWS.TreeClipboardOSFP {
		m.clearInternalTreeClipboard()
		return false
	}
	return true
}

type treeMoveRecord struct {
	oldPath string
	newPath string
	isDir   bool
}

type treePasteOutcome struct {
	movedOrCopied int
	lastDst       string
	lastDstIsDir  bool
	affectedDirs  map[string]bool
	movedRecords  []treeMoveRecord
	firstErrTitle string
	firstErrMsg   string
}

// PasteInternalTreeClipboardToDir copies or moves the tree clipboard items into targetDir
// without blocking the UI thread when running in desktop mode.
func (m *Module) PasteInternalTreeClipboardToDir(targetDir string) bool {
	if len(m.codeWS.TreeClipboardPaths) == 0 {
		return false
	}
	dstDir := filepath.Clean(strings.TrimSpace(targetDir))
	if dstDir == "" {
		return false
	}
	isCut := m.codeWS.TreeClipboardCut
	sources := append([]string(nil), m.codeWS.TreeClipboardPaths...)
	if isCut {
		// Clear cut clipboard immediately so duplicate Ctrl+V cannot re-trigger a concurrent move.
		m.clearInternalTreeClipboard()
	}
	return m.transferTreeEntries(sources, dstDir, isCut)
}

func (m *Module) transferTreeEntries(sources []string, dstDir string, isCut bool) bool {
	selSnap := m.captureTreePasteSelectionSnapshot()
	epoch := m.codeWS.WorkspaceEpoch
	runWork := func() treePasteOutcome {
		out := treePasteOutcome{
			affectedDirs: map[string]bool{dstDir: true},
		}
		for _, src := range sources {
			if src == "" {
				continue
			}
			if isCut {
				dst, isDir, err := moveEntryIntoDirFS(src, dstDir)
				if err != nil {
					if out.firstErrMsg == "" && err.Error() != "" {
						out.firstErrTitle = i18n.T("t_codews_tree_move_err")
						out.firstErrMsg = err.Error()
					}
					continue
				}
				out.affectedDirs[filepath.Dir(src)] = true
				out.movedRecords = append(out.movedRecords, treeMoveRecord{oldPath: src, newPath: dst, isDir: isDir})
				out.lastDst = dst
				out.lastDstIsDir = isDir
				out.movedOrCopied++
				continue
			}
			dst, isDir, err := copyEntryIntoDirUnique(src, dstDir, false)
			if err != nil {
				if out.firstErrMsg == "" {
					out.firstErrTitle = i18n.T("t_codews_tree_paste_err")
					out.firstErrMsg = err.Error()
				}
				continue
			}
			out.lastDst = dst
			out.lastDstIsDir = isDir
			out.movedOrCopied++
		}
		return out
	}

	finish := func(out treePasteOutcome) bool {
		if m.codeWS.WorkspaceEpoch != epoch {
			return false
		}
		for _, rec := range out.movedRecords {
			m.rebindOpenTabsAfterMove(rec.oldPath, rec.newPath, rec.isDir)
		}
		if out.firstErrMsg != "" {
			m.toast(out.firstErrTitle, out.firstErrMsg, "error")
		}
		if out.movedOrCopied == 0 {
			return false
		}
		applySel := out.lastDst != "" && m.canApplyTreePasteSelection(selSnap, dstDir)
		if applySel {
			m.expandWorkspaceDirForPaste(dstDir)
			m.selectSingleTreePath("", out.lastDst, out.lastDstIsDir)
			m.codeWS.LastTreeDir = dstDir
			m.codeWS.PendingRevealPath = out.lastDst
			m.codeWS.PendingRevealIfOffscreen = false
			m.codeWS.LastPasteSelectedPath = out.lastDst
		}
		dirs := make([]string, 0, len(out.affectedDirs))
		for dir := range out.affectedDirs {
			dirs = append(dirs, dir)
		}
		m.invalidateTreeDirAndReload(dirs...)
		if out.lastDst != "" {
			m.toast(i18n.T("t_codews_tree_pasted_toast"), treeItemSummary(out.lastDst, out.movedOrCopied), "success")
		}
		return true
	}

	if !m.shouldRunWorkspaceIOAsync() {
		return finish(runWork())
	}
	go func() {
		out := runWork()
		m.updateUI(func() { finish(out) })
	}()
	return true
}

// DuplicateTreeEntry creates a sibling copy of srcPath (e.g. foo.go -> foo copy.go)
// asynchronously in desktop mode to avoid blocking the UI thread.
func (m *Module) DuplicateTreeEntry(srcPath string) bool {
	clean := filepath.Clean(strings.TrimSpace(srcPath))
	if clean == "" {
		return false
	}
	parent := filepath.Dir(clean)
	runDup := func() (dst string, isDir bool, err error) {
		return copyEntryIntoDirUnique(clean, parent, false)
	}
	finish := func(dst string, isDir bool, err error) bool {
		if err != nil {
			m.toast(i18n.T("t_codews_tree_paste_err"), err.Error(), "error")
			return false
		}
		m.invalidateTreeDirAndReload(parent)
		m.toast(i18n.T("t_codews_tree_duplicated_toast"), filepath.Base(dst), "success")
		if !isDir {
			m.openWorkspaceFile(dst)
		}
		return true
	}
	if !m.shouldRunWorkspaceIOAsync() {
		dst, isDir, err := runDup()
		return finish(dst, isDir, err)
	}
	go func() {
		dst, isDir, err := runDup()
		m.updateUI(func() { finish(dst, isDir, err) })
	}()
	return true
}

// MoveTreeEntryToDir moves srcPath into dstDir (used by drag-and-drop and cut-paste),
// executing disk I/O off the UI thread in desktop mode.
func (m *Module) MoveTreeEntryToDir(srcPath, dstDir string) bool {
	src := filepath.Clean(strings.TrimSpace(srcPath))
	dir := filepath.Clean(strings.TrimSpace(dstDir))
	if src == "" || dir == "" || equalPath(filepath.Dir(src), dir) || equalPath(src, dir) {
		return false
	}
	finish := func(dst string, isDir bool, err error) bool {
		if err != nil {
			if err.Error() != "" {
				m.toast(i18n.T("t_codews_tree_move_err"), err.Error(), "error")
			}
			return false
		}
		m.rebindOpenTabsAfterMove(src, dst, isDir)
		m.invalidateTreeDirAndReload(filepath.Dir(src), dir)
		m.toast(i18n.T("t_codews_tree_moved_toast"), filepath.Base(dst), "success")
		m.trackFeature(telemetry.CategoryWorkspace, "workspace.tree.move", "workspace", nil)
		return true
	}
	if !m.shouldRunWorkspaceIOAsync() {
		dst, isDir, err := moveEntryIntoDirFS(src, dir)
		return finish(dst, isDir, err)
	}
	go func() {
		dst, isDir, err := moveEntryIntoDirFS(src, dir)
		m.updateUI(func() { finish(dst, isDir, err) })
	}()
	return true
}

// moveEntryIntoDirFS performs pure filesystem move (same-volume rename with lossless cross-device fallback).
// Source is NEVER deleted unless the destination copy completes with zero errors and zero omitted entries.
func moveEntryIntoDirFS(srcPath, dstDir string) (string, bool, error) {
	src := filepath.Clean(strings.TrimSpace(srcPath))
	dir := filepath.Clean(strings.TrimSpace(dstDir))
	if src == "" || dir == "" {
		return "", false, fmt.Errorf("")
	}
	if equalPath(filepath.Dir(src), dir) || equalPath(src, dir) {
		return "", false, fmt.Errorf("")
	}
	info, err := os.Lstat(src)
	if err != nil {
		return "", false, err
	}
	isSymlink := info.Mode()&os.ModeSymlink != 0
	isDir := !isSymlink && info.IsDir()
	if isDir && isPathWithinRoot(dir, src) {
		return "", true, fmt.Errorf("cannot move folder into itself")
	}
	for attempt := 0; attempt <= 9999; attempt++ {
		dst := filepath.Join(dir, copyCandidateName(filepath.Base(src), attempt, false))
		err := codews.RenamePathNoReplace(src, dst)
		if err == nil {
			return dst, isDir, nil
		}
		if os.IsExist(err) {
			continue
		}
		if !errors.Is(err, codews.ErrRenameRequiresCopy) {
			// Windows may report access denied for a destination directory that already exists.
			if _, statErr := os.Lstat(dst); statErr == nil {
				continue
			}
			return "", isDir, err
		}
		// Only unsupported/cross-device renames fall back to a fully reserved copy.
		copiedDst, copiedIsDir, cerr := copyEntryIntoDirUnique(src, dir, false)
		if cerr != nil {
			return "", copiedIsDir, cerr
		}
		dst = copiedDst
		isDir = copiedIsDir
		if isDir {
			if rerr := os.RemoveAll(src); rerr != nil {
				return dst, true, rerr
			}
		} else {
			if rerr := os.Remove(src); rerr != nil {
				return dst, false, rerr
			}
		}
		return dst, isDir, nil
	}
	return "", isDir, fmt.Errorf("failed to allocate unique destination for %s", filepath.Base(src))
}

func (m *Module) rebindOpenTabsAfterMove(oldPath, newPath string, isDir bool) {
	changed := false
	for _, t := range m.codeWS.Tabs {
		if t == nil {
			continue
		}
		if !isDir && equalPath(t.Path, oldPath) {
			t.Path = newPath
			t.Name = filepath.Base(newPath)
			changed = true
		} else if isDir && isPathWithinRoot(t.Path, oldPath) {
			if rel, err := filepath.Rel(oldPath, t.Path); err == nil && !strings.HasPrefix(rel, "..") {
				t.Path = filepath.Join(newPath, rel)
				changed = true
			}
		}
	}
	if !isDir && equalPath(m.codeWS.ActiveTabPath, oldPath) {
		m.codeWS.ActiveTabPath = newPath
	} else if isDir && isPathWithinRoot(m.codeWS.ActiveTabPath, oldPath) {
		if rel, err := filepath.Rel(oldPath, m.codeWS.ActiveTabPath); err == nil && !strings.HasPrefix(rel, "..") {
			m.codeWS.ActiveTabPath = filepath.Join(newPath, rel)
		}
	}
	if changed {
		m.saveCodeWorkspaceAsync()
		m.editorRev.Bump()
	}
}

func uniqueCopyPathInDir(dstDir, baseName string) string {
	candidate := filepath.Join(dstDir, baseName)
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return candidate
	}
	ext := filepath.Ext(baseName)
	stem := strings.TrimSuffix(baseName, ext)
	if stem == "" {
		stem = baseName
		ext = ""
	}
	for i := 1; i <= 999; i++ {
		var name string
		if i == 1 {
			name = stem + " copy" + ext
		} else {
			name = fmt.Sprintf("%s copy %d%s", stem, i, ext)
		}
		p := filepath.Join(dstDir, name)
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return p
		}
	}
	return filepath.Join(dstDir, fmt.Sprintf("%s_copy%s", stem, ext))
}

func (m *Module) treeEntryVisible(ent codews.DirEntry) bool {
	if strings.EqualFold(ent.Name, ".git") {
		return m.codeWS.Data.ShowHiddenFiles && m.codeWS.Data.ShowGitDir
	}
	return !ent.Hidden || m.codeWS.Data.ShowHiddenFiles
}

// resolveCompactDirChain collapses a single-child directory chain (e.g. src -> main -> java)
// into a single visual display label "src/main/java" pointing to the leaf directory when
// Compact Folders is enabled.
func (m *Module) resolveCompactDirChain(folderID, rootPath string, ent codews.DirEntry) (displayName string, leaf codews.DirEntry, expanded bool) {
	displayName = ent.Name
	leaf = ent
	expanded = m.isWorkspaceDirExpanded(folderID, rootPath, leaf.Path)
	if m.codeWS.Data.DisableCompactFolders || !expanded {
		return displayName, leaf, expanded
	}
	for hop := 0; hop < 6; hop++ {
		children, loaded := m.codeWS.DirCache[leaf.Path]
		if !loaded {
			break
		}
		var next codews.DirEntry
		for _, child := range children {
			if !m.treeEntryVisible(child) {
				continue
			}
			if next.IsDir || !child.IsDir {
				return displayName, leaf, expanded
			}
			next = child
		}
		if !next.IsDir {
			break
		}
		displayName += "/" + next.Name
		leaf = next
		expanded = m.isWorkspaceDirExpanded(folderID, rootPath, leaf.Path)
		if !expanded {
			break
		}
	}
	return displayName, leaf, expanded
}
