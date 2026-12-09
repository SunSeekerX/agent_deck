package ui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func clipboardPasteKinds(c *ui.Context) (hasImage bool, hasFiles bool) {
	var formats []transfer.Format
	if c != nil {
		formats = c.Clipboard().Formats()
	}
	for _, f := range formats {
		switch f {
		case transfer.PNG:
			hasImage = true
		case transfer.FileList, transfer.URIList:
			hasFiles = true
		}
	}
	return hasImage, hasFiles
}

func (m *Module) readClipboardTransferData(c *ui.Context, formats ...transfer.Format) transfer.Data {
	if c != nil {
		return c.Clipboard().Data(formats...)
	}
	if !m.disableDesktop() {
		if d, err := mygo.Clipboard.Read(formats...); err == nil {
			return d
		}
	}
	return transfer.Data{}
}

func (m *Module) selectedTreePasteTargetDir() string {
	if d := strings.TrimSpace(m.codeWS.LastTreeDir); d != "" {
		clean := filepath.Clean(d)
		if af := m.activeCodeFolder(); af != nil && (equalPath(clean, af.Path) || pathWithinDir(clean, af.Path)) {
			return clean
		}
		for _, f := range m.codeWS.Data.Folders {
			if equalPath(clean, f.Path) || pathWithinDir(clean, f.Path) {
				return clean
			}
		}
	}
	if wd := strings.TrimSpace(m.activeWorkingDir()); wd != "" {
		return filepath.Clean(wd)
	}
	if af := m.activeCodeFolder(); af != nil && strings.TrimSpace(af.Path) != "" {
		return filepath.Clean(af.Path)
	}
	return ""
}

func (m *Module) expandWorkspaceDirForPaste(targetDir string) {
	clean := filepath.Clean(strings.TrimSpace(targetDir))
	if clean == "" || clean == "." {
		return
	}
	if m.codeWS.Data.ExpandedDirs == nil {
		m.codeWS.Data.ExpandedDirs = map[string]bool{}
	}
	m.codeWS.Data.ExpandedDirs[clean] = true
	for _, f := range m.codeWS.Data.Folders {
		if equalPath(clean, f.Path) || pathWithinDir(clean, f.Path) {
			m.setWorkspaceDirExpanded(f.ID, f.Path, clean, true)
			break
		}
	}
}

func (m *Module) appendTreePasteMenuItems(menu *ui.Menu, targetDir string) {
	cleanDir := filepath.Clean(strings.TrimSpace(targetDir))
	if menu == nil || cleanDir == "" || cleanDir == "." {
		return
	}
	c := ui.Current()
	if m.isInternalTreeClipboardCurrent(c) {
		menu.Item(i18n.T("t_codews_menu_paste")).
			Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).
			Shortcut(ui.Cmd, ui.KeyV).
			OnClick(uikit.Action(func() {
				m.PasteInternalTreeClipboardToDir(cleanDir)
			}))
		return
	}
	hasImage, hasFiles := clipboardPasteKinds(c)
	switch {
	case hasFiles && hasImage:
		menu.Item(i18n.T("t_codews_menu_paste_files")).
			Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).
			Shortcut(ui.Cmd, ui.KeyV).
			OnClick(uikit.Action(func() {
				data := m.readClipboardTransferData(c, transfer.FileList, transfer.URIList)
				files, _ := data.Files()
				m.PasteClipboardFilesToDir(cleanDir, files)
			}))
		menu.Item(i18n.T("t_codews_menu_paste_image")).
			Icon(uikit.MenuIconForSVG(uikit.IconImage)).
			OnClick(uikit.Action(func() {
				data := m.readClipboardTransferData(c, transfer.PNG)
				pngBytes, _ := data.Read(transfer.PNG)
				m.PasteClipboardImageToDir(cleanDir, pngBytes)
			}))
	case hasImage:
		menu.Item(i18n.T("t_codews_menu_paste_image")).
			Icon(uikit.MenuIconForSVG(uikit.IconImage)).
			Shortcut(ui.Cmd, ui.KeyV).
			OnClick(uikit.Action(func() {
				data := m.readClipboardTransferData(c, transfer.PNG)
				pngBytes, _ := data.Read(transfer.PNG)
				m.PasteClipboardImageToDir(cleanDir, pngBytes)
			}))
	case hasFiles:
		menu.Item(i18n.T("t_codews_menu_paste_files")).
			Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).
			Shortcut(ui.Cmd, ui.KeyV).
			OnClick(uikit.Action(func() {
				data := m.readClipboardTransferData(c, transfer.FileList, transfer.URIList)
				files, _ := data.Files()
				m.PasteClipboardFilesToDir(cleanDir, files)
			}))
	default:
		menu.Item(i18n.T("t_codews_menu_paste")).
			Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).
			Shortcut(ui.Cmd, ui.KeyV).
			Disabled(true)
	}
}

// PasteClipboardToDir 将剪贴板中的文件或 PNG 图像粘贴到指定工作区目录，返回是否消费了粘贴动作。
func (m *Module) PasteClipboardToDir(targetDir string, data transfer.Data) bool {
	cleanDir := filepath.Clean(strings.TrimSpace(targetDir))
	if cleanDir == "" || cleanDir == "." {
		return false
	}
	if files, err := data.Files(); err == nil && len(files) > 0 {
		m.PasteClipboardFilesToDir(cleanDir, files)
		return true
	}
	if pngBytes, err := data.Read(transfer.PNG); err == nil && len(pngBytes) > 0 {
		m.PasteClipboardImageToDir(cleanDir, pngBytes)
		return true
	}
	return false
}

// PasteClipboardImageToDir 将剪贴板 PNG 图像原子保存到 targetDir 下不重名文件（image.png / image_1.png ...）。
func (m *Module) PasteClipboardImageToDir(targetDir string, pngBytes []byte) {
	cleanDir := filepath.Clean(strings.TrimSpace(targetDir))
	if cleanDir == "" || cleanDir == "." {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), "image.png", "info")
		return
	}
	if !termkit.IsValidPNG(pngBytes) {
		m.toast(i18n.T("t_codews_tree_toast_paste_empty"), "", "info")
		return
	}
	payload := slices.Clone(pngBytes)
	runSave := func() (string, error) {
		return termkit.ReserveAndSaveClipboardImage(cleanDir, "image", ".png", payload)
	}
	finish := func(dst string, err error) {
		if err != nil {
			m.toast(i18n.T("t_codews_tree_toast_op_failed"), err.Error(), "error")
			return
		}
		m.expandWorkspaceDirForPaste(cleanDir)
		m.invalidateTreeDirAndReload(cleanDir)
		m.sidebarRev.Bump()
		m.toast(i18n.T("t_codews_tree_toast_pasted_image"), filepath.Base(dst), "success")
	}
	if !m.shouldRunWorkspaceIOAsync() {
		dst, err := runSave()
		finish(dst, err)
		return
	}
	go func() {
		dst, err := runSave()
		m.updateUI(func() { finish(dst, err) })
	}()
}

// PasteClipboardFilesToDir 将剪贴板中的本地文件/目录安全复制到 targetDir，不覆盖同名已有条目。
func (m *Module) PasteClipboardFilesToDir(targetDir string, files []string) {
	cleanDir := filepath.Clean(strings.TrimSpace(targetDir))
	if cleanDir == "" || cleanDir == "." || len(files) == 0 {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), filepath.Base(files[0]), "info")
		return
	}
	srcList := append([]string(nil), files...)
	runCopy := func() ([]string, error) {
		var copied []string
		for _, raw := range srcList {
			src := filepath.Clean(strings.TrimSpace(raw))
			if src == "" || src == "." {
				continue
			}
			dst, err := copyPathIntoDirNonClobbering(src, cleanDir)
			if err != nil {
				return copied, err
			}
			copied = append(copied, dst)
		}
		return copied, nil
	}
	finish := func(copied []string, err error) {
		if len(copied) > 0 {
			m.expandWorkspaceDirForPaste(cleanDir)
			m.invalidateTreeDirAndReload(cleanDir)
			m.sidebarRev.Bump()
		}
		if err != nil {
			m.toast(i18n.T("t_codews_tree_toast_op_failed"), err.Error(), "error")
			return
		}
		if len(copied) == 0 {
			m.toast(i18n.T("t_codews_tree_toast_paste_empty"), "", "info")
			return
		}
		desc := filepath.Base(copied[0])
		if len(copied) > 1 {
			desc = i18n.Tf("t_codews_tree_toast_pasted_files_multi", i18n.Args{
				"name":  filepath.Base(copied[0]),
				"count": len(copied),
			})
		}
		m.toast(i18n.T("t_codews_tree_toast_pasted_files"), desc, "success")
	}
	if !m.shouldRunWorkspaceIOAsync() {
		copied, err := runCopy()
		finish(copied, err)
		return
	}
	go func() {
		copied, err := runCopy()
		m.updateUI(func() { finish(copied, err) })
	}()
}

func copyCandidateName(baseName string, idx int, underscore bool) string {
	base := filepath.Base(baseName)
	if idx <= 0 {
		return base
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem = base
		ext = ""
	}
	if underscore {
		if idx == 1 {
			return stem + "_copy" + ext
		}
		return fmt.Sprintf("%s_copy_%d%s", stem, idx, ext)
	}
	if idx == 1 {
		return stem + " copy" + ext
	}
	return fmt.Sprintf("%s copy %d%s", stem, idx, ext)
}

func nextAvailableCopyPath(targetDir, origName string) string {
	for i := 0; i <= 9999; i++ {
		cand := filepath.Join(targetDir, copyCandidateName(origName, i, true))
		if _, err := os.Lstat(cand); os.IsNotExist(err) {
			return cand
		}
	}
	base := filepath.Base(origName)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem = base
		ext = ""
	}
	return filepath.Join(targetDir, fmt.Sprintf("%s_copy_%d%s", stem, os.Getpid(), ext))
}

func copyPathIntoDirNonClobbering(src, targetDir string) (string, error) {
	dst, _, err := copyEntryIntoDirUnique(src, targetDir, true)
	return dst, err
}

// copyEntryIntoDirUnique atomically reserves a non-colliding destination path in targetDir
// using kernel-enforced O_CREATE|O_EXCL (files), os.Mkdir (directories), or os.Symlink (symlinks),
// preventing concurrent async copy/paste/duplicate tasks from overwriting each other.
func copyEntryIntoDirUnique(src, targetDir string, underscore bool) (string, bool, error) {
	info, err := os.Lstat(src)
	if err != nil {
		return "", false, err
	}
	isSymlink := info.Mode()&os.ModeSymlink != 0
	isDir := !isSymlink && info.IsDir()
	if isDir && (equalPath(src, targetDir) || pathWithinDir(targetDir, src) || isPathWithinRoot(targetDir, src)) {
		return "", true, fmt.Errorf("%s", i18n.T("t_codews_tree_err_copy_into_self"))
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", isDir, err
	}
	baseName := filepath.Base(src)

	if isSymlink {
		target, lerr := os.Readlink(src)
		if lerr != nil {
			return "", false, lerr
		}
		for i := 0; i <= 9999; i++ {
			cand := filepath.Join(targetDir, copyCandidateName(baseName, i, underscore))
			serr := os.Symlink(target, cand)
			if serr == nil {
				return cand, false, nil
			}
			if os.IsExist(serr) {
				continue
			}
			return "", false, serr
		}
		return "", false, fmt.Errorf("failed to allocate unique symlink name for %s", baseName)
	}

	if isDir {
		perm := info.Mode().Perm() | 0o700
		for i := 0; i <= 9999; i++ {
			cand := filepath.Join(targetDir, copyCandidateName(baseName, i, underscore))
			merr := os.Mkdir(cand, perm)
			if merr == nil {
				if cerr := copyDirChildrenRecursive(src, cand, 0); cerr != nil {
					_ = os.RemoveAll(cand)
					return "", true, cerr
				}
				return cand, true, nil
			}
			if os.IsExist(merr) {
				continue
			}
			return "", true, merr
		}
		return "", true, fmt.Errorf("failed to allocate unique directory name for %s", baseName)
	}

	perm := info.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	in, err := os.Open(src)
	if err != nil {
		return "", false, err
	}
	defer in.Close()

	for i := 0; i <= 9999; i++ {
		cand := filepath.Join(targetDir, copyCandidateName(baseName, i, underscore))
		out, oerr := os.OpenFile(cand, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if oerr != nil {
			if os.IsExist(oerr) {
				continue
			}
			return "", false, oerr
		}
		if _, cerr := io.Copy(out, in); cerr != nil {
			_ = out.Close()
			_ = os.Remove(cand)
			return "", false, cerr
		}
		if cerr := out.Close(); cerr != nil {
			_ = os.Remove(cand)
			return "", false, cerr
		}
		return cand, false, nil
	}
	return "", false, fmt.Errorf("failed to allocate unique file name for %s", baseName)
}

func copyFileAtomic(src, dst string, perm os.FileMode) error {
	if perm == 0 {
		perm = 0o644
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".agentdeck_copy_*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

const maxCopyDirDepth = 256

func copyDirRecursive(src, dst string, depth int) error {
	if depth > maxCopyDirDepth {
		return fmt.Errorf("directory nesting exceeds maximum copy depth (%d): %s", maxCopyDirDepth, src)
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()|0o700); err != nil {
		return err
	}
	return copyDirChildrenRecursive(src, dst, depth)
}

func copyDirChildrenRecursive(src, dst string, depth int) error {
	if depth > maxCopyDirDepth {
		return fmt.Errorf("directory nesting exceeds maximum copy depth (%d): %s", maxCopyDirDepth, src)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		childSrc := filepath.Join(src, ent.Name())
		childDst := filepath.Join(dst, ent.Name())
		if ent.Type()&os.ModeSymlink != 0 {
			linkTarget, lerr := os.Readlink(childSrc)
			if lerr != nil {
				return fmt.Errorf("read symlink %s: %w", childSrc, lerr)
			}
			if serr := os.Symlink(linkTarget, childDst); serr != nil {
				return fmt.Errorf("recreate symlink %s -> %s: %w", childDst, linkTarget, serr)
			}
			continue
		}
		if ent.IsDir() {
			if err := copyDirRecursive(childSrc, childDst, depth+1); err != nil {
				return err
			}
			continue
		}
		fi, err := ent.Info()
		if err != nil {
			return err
		}
		if err := copyFileAtomic(childSrc, childDst, fi.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}
