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
	"github.com/egoist/mygo/transfer"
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

func (m *Module) maybeAutoRevealInSidebarTree(filePath string) {
	if m.codeWS.Data.DisableAutoReveal || strings.TrimSpace(filePath) == "" {
		return
	}
	m.revealPathInSidebarTree(filePath)
}

// revealPathInSidebarTree expands all ancestor directories of targetPath inside its
// workspace root folder and queues a virtual-list scroll to center it.
func (m *Module) revealPathInSidebarTree(targetPath string) bool {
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
	m.setWorkspaceDirExpanded(matched.ID, root, root, true)
	m.ensureDirLoaded(root)

	// Walk from root down to the parent directory of clean, expanding each segment.
	if !equalPath(clean, root) {
		rel, err := filepath.Rel(root, clean)
		if err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			parts := strings.Split(filepath.ToSlash(rel), "/")
			cur := root
			// Expand all parent directories (exclude the final file segment unless target itself is a dir).
			lastIdx := len(parts) - 1
			if info, serr := os.Stat(clean); serr == nil && info.IsDir() {
				lastIdx = len(parts)
			}
			for i := 0; i < lastIdx; i++ {
				if parts[i] == "" {
					continue
				}
				cur = filepath.Join(cur, parts[i])
				m.setWorkspaceDirExpanded(matched.ID, root, cur, true)
				m.ensureDirLoaded(cur)
			}
		}
	}

	m.codeWS.TreeSelectedPath = clean
	m.codeWS.PendingRevealPath = clean
	m.codeWS.TreeRevision++
	m.sidebarRev.Bump()
	return true
}

// =============================================================================
// 2. Internal Tree Copy / Cut / Paste / Duplicate / Drag-Move
// =============================================================================

func (m *Module) snapshotExternalClipboardFingerprint(c *ui.Context) string {
	hasImg, hasFiles := clipboardPasteKinds(c)
	if !hasImg && !hasFiles {
		return ""
	}
	h := sha256.New()
	if hasFiles {
		h.Write([]byte("files:"))
		d := m.readClipboardTransferData(c, transfer.FileList, transfer.URIList)
		if files, err := d.Files(); err == nil {
			for _, f := range files {
				h.Write([]byte(f))
				h.Write([]byte{0})
			}
		}
	}
	if hasImg {
		h.Write([]byte("png:"))
		d := m.readClipboardTransferData(c, transfer.PNG)
		if b, err := d.Read(transfer.PNG); err == nil {
			fmt.Fprintf(h, "%d:", len(b))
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
	if clean == "" {
		return
	}
	m.codeWS.TreeClipboardPaths = []string{clean}
	m.codeWS.TreeClipboardCut = false
	m.codeWS.TreeClipboardSeq = osClipboardSequenceNumber()
	m.codeWS.TreeClipboardOSFP = m.snapshotExternalClipboardFingerprint(m.focusContext)
	m.toast(i18n.T("t_codews_tree_copied_toast"), filepath.Base(clean), "info")
}

func (m *Module) CutTreeEntryToInternalClipboard(entryPath string) {
	clean := filepath.Clean(strings.TrimSpace(entryPath))
	if clean == "" {
		return
	}
	m.codeWS.TreeClipboardPaths = []string{clean}
	m.codeWS.TreeClipboardCut = true
	m.codeWS.TreeClipboardSeq = osClipboardSequenceNumber()
	m.codeWS.TreeClipboardOSFP = m.snapshotExternalClipboardFingerprint(m.focusContext)
	m.toast(i18n.T("t_codews_tree_cut_toast"), filepath.Base(clean), "info")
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
				out.movedOrCopied++
				continue
			}
			dst, _, err := copyEntryIntoDirUnique(src, dstDir, false)
			if err != nil {
				if out.firstErrMsg == "" {
					out.firstErrTitle = i18n.T("t_codews_tree_paste_err")
					out.firstErrMsg = err.Error()
				}
				continue
			}
			out.lastDst = dst
			out.movedOrCopied++
		}
		return out
	}

	finish := func(out treePasteOutcome) bool {
		for _, rec := range out.movedRecords {
			m.rebindOpenTabsAfterMove(rec.oldPath, rec.newPath, rec.isDir)
		}
		if out.firstErrMsg != "" {
			m.toast(out.firstErrTitle, out.firstErrMsg, "error")
		}
		if out.movedOrCopied == 0 {
			return false
		}
		for dir := range out.affectedDirs {
			m.invalidateTreeDirCache(dir)
		}
		m.codeWS.TreeRevision++
		m.sidebarRev.Bump()
		if out.lastDst != "" {
			m.toast(i18n.T("t_codews_tree_pasted_toast"), filepath.Base(out.lastDst), "success")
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
		m.invalidateTreeDirCache(parent)
		m.codeWS.TreeRevision++
		m.sidebarRev.Bump()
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
		m.invalidateTreeDirCache(filepath.Dir(src))
		m.invalidateTreeDirCache(dir)
		m.codeWS.TreeRevision++
		m.sidebarRev.Bump()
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

func (m *Module) invalidateTreeDirCache(dirPath string) {
	clean := filepath.Clean(strings.TrimSpace(dirPath))
	if clean == "" {
		return
	}
	delete(m.codeWS.DirCache, clean)
	m.codeWS.DirCacheGen++
	m.ensureDirLoaded(clean)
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

func (m *Module) filterVisibleDirEntries(entries []codews.DirEntry) []codews.DirEntry {
	if len(entries) == 0 {
		return nil
	}
	visible := make([]codews.DirEntry, 0, len(entries))
	for _, ent := range entries {
		if strings.EqualFold(ent.Name, ".git") {
			if !m.codeWS.Data.ShowHiddenFiles || !m.codeWS.Data.ShowGitDir {
				continue
			}
		} else if ent.Hidden && !m.codeWS.Data.ShowHiddenFiles {
			continue
		}
		visible = append(visible, ent)
	}
	return visible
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
		vis := m.filterVisibleDirEntries(children)
		if len(vis) != 1 || !vis[0].IsDir {
			break
		}
		next := vis[0]
		displayName += "/" + next.Name
		leaf = next
		expanded = m.isWorkspaceDirExpanded(folderID, rootPath, leaf.Path)
		if !expanded {
			break
		}
	}
	return displayName, leaf, expanded
}
