package ui

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

var clipboardExtraImageFormats = []transfer.Format{
	transfer.Format("image/jpeg"),
	transfer.Format("JFIF"),
	transfer.Format("image/webp"),
	transfer.Format("image/gif"),
	transfer.Format("GIF"),
	transfer.Format("image/bmp"),
	transfer.Format("image/svg+xml"),
}

func isClipboardImageFormat(f transfer.Format) bool {
	switch f {
	case transfer.PNG, transfer.Format("PNG"),
		transfer.Format("image/jpeg"), transfer.Format("JFIF"),
		transfer.Format("image/webp"),
		transfer.Format("image/gif"), transfer.Format("GIF"),
		transfer.Format("image/bmp"),
		transfer.Format("image/svg+xml"):
		return true
	}
	return false
}

func (m *Module) clipboardFormatsSafe(c *ui.Context) []transfer.Format {
	if c != nil {
		return c.Clipboard().Formats()
	}
	if !m.disableDesktop() {
		return mygo.Clipboard.Formats()
	}
	return nil
}

func (m *Module) clipboardPasteCapabilities(c *ui.Context) (hasImage bool, hasFiles bool) {
	formats := m.clipboardFormatsSafe(c)
	hasURIList := false
	for _, f := range formats {
		switch {
		case isClipboardImageFormat(f):
			hasImage = true
		case f == transfer.FileList:
			hasFiles = true
		case f == transfer.URIList:
			hasURIList = true
		}
	}
	// Windows 浏览器复制图片时常附带 UniformResourceLocatorW (https://...) 并映射为 transfer.URIList，
	// 须确认其确为本地 file:// 路径才归类为文件，避免覆盖「粘贴剪贴板图像」。
	if !hasFiles && hasURIList {
		if d := m.readClipboardTransferData(c, transfer.URIList); len(d.Formats()) > 0 {
			if files, err := d.Files(); err == nil && len(files) > 0 {
				hasFiles = true
			}
		}
	}
	if !m.disableDesktop() {
		if !hasImage && termkit.NativeClipboardHasImage() {
			hasImage = true
		}
		if !hasFiles && termkit.NativeClipboardHasFiles() {
			hasFiles = true
		}
	}
	if !hasImage && !hasFiles && slices.Contains(formats, transfer.HTML) {
		if d := m.readClipboardTransferData(c, transfer.HTML); len(d.Formats()) > 0 {
			if htmlBytes, err := d.Read(transfer.HTML); err == nil {
				if _, ok := termkit.ExtractDataURIImageFromHTML(htmlBytes); ok {
					hasImage = true
				}
			}
		}
	}
	return hasImage, hasFiles
}

func clipboardPasteKinds(c *ui.Context) (hasImage bool, hasFiles bool) {
	var formats []transfer.Format
	if c != nil {
		formats = c.Clipboard().Formats()
	}
	hasURIList := false
	for _, f := range formats {
		switch {
		case isClipboardImageFormat(f):
			hasImage = true
		case f == transfer.FileList:
			hasFiles = true
		case f == transfer.URIList:
			hasURIList = true
		}
	}
	if !hasFiles && hasURIList && c != nil {
		if d := c.Clipboard().Data(transfer.URIList); len(d.Formats()) > 0 {
			if files, err := d.Files(); err == nil && len(files) > 0 {
				hasFiles = true
			}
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

// readClipboardFiles 独立读取剪贴板中的本地文件列表（避免与图片格式合并读取时因单一格式失败而整批回空）。
func (m *Module) readClipboardFiles(c *ui.Context) []string {
	if d := m.readClipboardTransferData(c, transfer.FileList); len(d.Formats()) > 0 {
		if files, err := d.Files(); err == nil && len(files) > 0 {
			return files
		}
	}
	if d := m.readClipboardTransferData(c, transfer.URIList); len(d.Formats()) > 0 {
		if files, err := d.Files(); err == nil && len(files) > 0 {
			return files
		}
	}
	if !m.disableDesktop() {
		if files, ok := termkit.ReadNativeClipboardFiles(); ok && len(files) > 0 {
			return files
		}
	}
	return nil
}

// readClipboardImage 独立读取剪贴板中的图片载荷（兼容 MyGo PNG、其它图片 MIME、HTML data-URI 及 Windows 原生 DIB/DIBV5/CF_BITMAP 回退）。
func (m *Module) readClipboardImage(c *ui.Context) (termkit.ClipboardImagePayload, bool) {
	if d := m.readClipboardTransferData(c, transfer.PNG); len(d.Formats()) > 0 {
		if pngBytes, err := d.Read(transfer.PNG); err == nil && termkit.IsValidPNG(pngBytes) {
			return termkit.ClipboardImagePayload{Bytes: pngBytes, Ext: ".png"}, true
		}
	}
	formats := m.clipboardFormatsSafe(c)
	for _, f := range clipboardExtraImageFormats {
		if !slices.Contains(formats, f) {
			continue
		}
		if d := m.readClipboardTransferData(c, f); len(d.Formats()) > 0 {
			if raw, err := d.Read(f); err == nil {
				if ext, ok := termkit.DetectClipboardImageFormat(raw); ok {
					return termkit.ClipboardImagePayload{Bytes: raw, Ext: ext}, true
				}
			}
		}
	}
	if !m.disableDesktop() {
		if payload, ok := termkit.ReadNativeClipboardImage(); ok {
			return payload, true
		}
	}
	if slices.Contains(formats, transfer.HTML) {
		if d := m.readClipboardTransferData(c, transfer.HTML); len(d.Formats()) > 0 {
			if htmlBytes, err := d.Read(transfer.HTML); err == nil {
				if payload, ok := termkit.ExtractDataURIImageFromHTML(htmlBytes); ok {
					return payload, true
				}
			}
		}
	}
	return termkit.ClipboardImagePayload{}, false
}

func (m *Module) readClipboardHasPlainText(c *ui.Context) bool {
	if c != nil {
		return strings.TrimSpace(c.Clipboard().Text()) != ""
	}
	if !m.disableDesktop() {
		return strings.TrimSpace(mygo.Clipboard.ReadText()) != ""
	}
	return false
}

func (m *Module) workspaceRootFolderByPath(p string) *codews.WorkspaceFolder {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" || clean == "." {
		return nil
	}
	for i := range m.codeWS.Data.Folders {
		if equalPath(m.codeWS.Data.Folders[i].Path, clean) {
			return &m.codeWS.Data.Folders[i]
		}
	}
	return nil
}

func (m *Module) pathBelongsToWorkspaceFolders(clean string) bool {
	if clean == "" || clean == "." {
		return false
	}
	for _, f := range m.codeWS.Data.Folders {
		if equalPath(clean, f.Path) || pathWithinDir(clean, f.Path) {
			return true
		}
	}
	return false
}

func (m *Module) workspaceFolderRootForPath(entryPath string) string {
	clean := filepath.Clean(strings.TrimSpace(entryPath))
	if clean == "" || clean == "." {
		return ""
	}
	bestRoot := ""
	bestLen := -1
	for _, f := range m.codeWS.Data.Folders {
		if equalPath(clean, f.Path) || pathWithinDir(clean, f.Path) {
			if l := len(canonicalTabPathKey(f.Path)); l > bestLen {
				bestLen = l
				bestRoot = filepath.Clean(f.Path)
			}
		}
	}
	return bestRoot
}

func (m *Module) selectedTreeEntryForCopy() (folderRoot, entryPath string, ok bool) {
	if keys := m.codeWS.treeSelection.keys; keys != nil && len(keys) == 0 {
		return "", "", false
	}
	if sel := strings.TrimSpace(m.codeWS.TreeSelectedPath); sel != "" {
		clean := filepath.Clean(sel)
		if root := m.workspaceFolderRootForPath(clean); root != "" {
			return root, clean, true
		}
	}
	if dir := m.selectedTreePasteTargetDir(); dir != "" {
		return m.workspaceFolderRootForPath(dir), dir, true
	}
	return "", "", false
}

// buildTreeCopyTransferData 构建同时包含系统文件列表（CF_HDROP / FileList + URIList）与纯文本绝对路径的剪贴板载荷：
// 粘贴到资源管理器/微信/应用目录树时识别为文件或文件夹本体，粘贴到编辑器/聊天框/记事本时识别为完整路径，
// 粘贴到内置 WSL/PowerShell/CMD 终端时自动按目标环境转换并安全转义路径。
func buildTreeCopyTransferData(paths []string) transfer.Data {
	cleaned := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := filepath.Clean(strings.TrimSpace(raw))
		if p != "" && p != "." {
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return transfer.Data{}
	}
	items := make([]transfer.Item, 0, len(cleaned))
	for _, p := range cleaned {
		reps := make([]transfer.Representation, 0, 3)
		if fd, err := transfer.FileData(p); err == nil {
			if b, rerr := fd.Read(transfer.FileList); rerr == nil && len(b) > 0 {
				reps = append(reps, transfer.Bytes(transfer.FileList, b))
			}
			if b, rerr := fd.Read(transfer.URIList); rerr == nil && len(b) > 0 {
				reps = append(reps, transfer.Bytes(transfer.URIList, b))
			}
		}
		reps = append(reps, transfer.Bytes(transfer.Text, []byte(p)))
		items = append(items, transfer.NewItem(reps...))
	}
	return transfer.New(items...)
}

func (m *Module) writeTreeEntriesToSystemClipboard(c *ui.Context, paths []string) {
	data := buildTreeCopyTransferData(paths)
	if len(data.Formats()) == 0 {
		return
	}
	if c != nil {
		c.Clipboard().SetData(data)
		return
	}
	if !m.disableDesktop() {
		_ = mygo.Clipboard.Write(data)
		return
	}
	if m.host != nil {
		if txt, err := data.Read(transfer.Text); err == nil && len(txt) > 0 {
			m.host.CopyToClipboard(string(txt))
		}
	}
}

func (m *Module) focusSidebarTree() {
	if h := m.codeWS.TreeContainerHandle; h.Valid() {
		h.Focus(ui.FocusOptions{PreventScroll: true})
	}
}

func (m *Module) isSidebarTreeFocused() bool {
	if h := m.codeWS.TreeContainerHandle; h.Valid() {
		return ui.Untrack(func() bool {
			return h.Focused() || h.FocusWithin()
		})
	}
	return false
}

func (m *Module) isAnyCodeEditorFocused() bool {
	return ui.Untrack(func() bool {
		for _, t := range m.codeWS.Tabs {
			if t == nil {
				continue
			}
			if t.EditorHandle.Valid() && (t.EditorHandle.Focused() || t.EditorHandle.FocusWithin()) {
				return true
			}
			if t.SecondaryEditorHandle.Valid() && (t.SecondaryEditorHandle.Focused() || t.SecondaryEditorHandle.FocusWithin()) {
				return true
			}
		}
		return false
	})
}

func (m *Module) selectedTreePasteTargetDir() string {
	if sel := strings.TrimSpace(m.codeWS.TreeSelectedPath); sel != "" {
		cleanSel := filepath.Clean(sel)
		target := cleanSel
		if !m.codeWS.TreeSelectedIsDir {
			target = filepath.Dir(cleanSel)
		}
		if m.pathBelongsToWorkspaceFolders(target) {
			return target
		}
	}
	if d := strings.TrimSpace(m.codeWS.LastTreeDir); d != "" {
		clean := filepath.Clean(d)
		if af := m.activeCodeFolder(); af != nil && (equalPath(clean, af.Path) || pathWithinDir(clean, af.Path)) {
			return clean
		}
		if m.pathBelongsToWorkspaceFolders(clean) {
			return clean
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
		if !equalPath(clean, f.Path) && !pathWithinDir(clean, f.Path) {
			continue
		}
		root := filepath.Clean(f.Path)
		m.setWorkspaceDirExpanded(f.ID, root, root, true)
		m.ensureDirLoaded(root)
		if !equalPath(clean, root) {
			if rel, err := filepath.Rel(root, clean); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				cur := root
				for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
					if seg == "" {
						continue
					}
					cur = filepath.Join(cur, seg)
					m.setWorkspaceDirExpanded(f.ID, root, cur, true)
					if !equalPath(cur, clean) {
						m.ensureDirLoaded(cur)
					}
				}
			}
		}
		break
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
	hasImage, hasFiles := m.clipboardPasteCapabilities(c)
	switch {
	case hasFiles && hasImage:
		menu.Item(i18n.T("t_codews_menu_paste_files")).
			Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).
			Shortcut(ui.Cmd, ui.KeyV).
			OnClick(uikit.Action(func() {
				if files := m.readClipboardFiles(c); len(files) > 0 {
					m.PasteClipboardFilesToDir(cleanDir, files)
					return
				}
				if payload, ok := m.readClipboardImage(c); ok {
					m.PasteClipboardImagePayloadToDir(cleanDir, payload)
					return
				}
				m.toast(i18n.T("t_codews_tree_toast_paste_empty"), "", "info")
			}))
		menu.Item(i18n.T("t_codews_menu_paste_image")).
			Icon(uikit.MenuIconForSVG(uikit.IconImage)).
			OnClick(uikit.Action(func() {
				if payload, ok := m.readClipboardImage(c); ok {
					m.PasteClipboardImagePayloadToDir(cleanDir, payload)
					return
				}
				m.toast(i18n.T("t_codews_tree_toast_paste_empty"), "", "info")
			}))
	case hasImage:
		menu.Item(i18n.T("t_codews_menu_paste_image")).
			Icon(uikit.MenuIconForSVG(uikit.IconImage)).
			Shortcut(ui.Cmd, ui.KeyV).
			OnClick(uikit.Action(func() {
				if payload, ok := m.readClipboardImage(c); ok {
					m.PasteClipboardImagePayloadToDir(cleanDir, payload)
					return
				}
				m.toast(i18n.T("t_codews_tree_toast_paste_empty"), "", "info")
			}))
	case hasFiles:
		menu.Item(i18n.T("t_codews_menu_paste_files")).
			Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).
			Shortcut(ui.Cmd, ui.KeyV).
			OnClick(uikit.Action(func() {
				if files := m.readClipboardFiles(c); len(files) > 0 {
					m.PasteClipboardFilesToDir(cleanDir, files)
					return
				}
				m.toast(i18n.T("t_codews_tree_toast_paste_empty"), "", "info")
			}))
	default:
		menu.Item(i18n.T("t_codews_menu_paste")).
			Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).
			Shortcut(ui.Cmd, ui.KeyV).
			Disabled(true)
	}
}

// handleSidebarTreePaste 在目录树中执行统一粘贴：依次处理内部复制/剪切条目、外部本地文件列表、外部剪贴板图像。
// 严禁在 UI 线程执行 os.Lstat 等可能受失联 UNC/网络共享/WSL 9P 阻塞的系统调用；混合文件与图像的回退探测全部移至后台异步执行。
func (m *Module) handleSidebarTreePaste(c *ui.Context, targetDir string) bool {
	cleanDir := filepath.Clean(strings.TrimSpace(targetDir))
	if cleanDir == "" || cleanDir == "." {
		return false
	}
	if m.isInternalTreeClipboardCurrent(c) {
		m.PasteInternalTreeClipboardToDir(cleanDir)
		return true
	}
	files := m.readClipboardFiles(c)
	if len(files) > 0 {
		var fallbackImg *termkit.ClipboardImagePayload
		if hasImg, _ := m.clipboardPasteCapabilities(c); hasImg {
			if payload, ok := m.readClipboardImage(c); ok {
				cloned := termkit.ClipboardImagePayload{
					Bytes: slices.Clone(payload.Bytes),
					Ext:   payload.Ext,
				}
				fallbackImg = &cloned
			}
		}
		m.pasteClipboardFilesOrFallbackImageToDir(cleanDir, files, fallbackImg)
		return true
	}
	if payload, ok := m.readClipboardImage(c); ok {
		m.PasteClipboardImagePayloadToDir(cleanDir, payload)
		return true
	}
	return false
}

type treePasteSelectionSnapshot struct {
	selectedPath string
	lastTreeDir  string
	epoch        uint64
	generation   uint64
}

func (m *Module) captureTreePasteSelectionSnapshot() treePasteSelectionSnapshot {
	return treePasteSelectionSnapshot{
		selectedPath: strings.TrimSpace(m.codeWS.TreeSelectedPath),
		lastTreeDir:  strings.TrimSpace(m.codeWS.LastTreeDir),
		epoch:        m.codeWS.WorkspaceEpoch,
		generation:   m.codeWS.treeRevealGeneration,
	}
}

// canApplyTreePasteSelection 判定异步粘贴完成时是否仍可安全切换目录树选中项：
// 若用户在异步拷贝/写盘期间已点击切到其他目录或文件，则不抢回选中项，避免下一次粘贴落错位置。
func (m *Module) canApplyTreePasteSelection(snap treePasteSelectionSnapshot, targetDir string) bool {
	if snap.epoch != m.codeWS.WorkspaceEpoch {
		return false
	}
	curSel := strings.TrimSpace(m.codeWS.TreeSelectedPath)
	curDir := strings.TrimSpace(m.codeWS.LastTreeDir)
	sameSel := (curSel == "" && snap.selectedPath == "") || (curSel != "" && snap.selectedPath != "" && equalPath(curSel, snap.selectedPath))
	sameDir := (curDir == "" && snap.lastTreeDir == "") || (curDir != "" && snap.lastTreeDir != "" && equalPath(curDir, snap.lastTreeDir))
	if sameSel && sameDir && snap.generation == m.codeWS.treeRevealGeneration {
		return true
	}
	// 允许同一目标目录内连续并发粘贴时顺延选中最新落盘项（用户未手动切换至其他文件或目录）
	lastPaste := strings.TrimSpace(m.codeWS.LastPasteSelectedPath)
	if lastPaste != "" && curSel != "" && curDir != "" &&
		equalPath(curSel, lastPaste) && equalPath(curDir, targetDir) {
		return true
	}
	return false
}

func (m *Module) applyTreePasteCompletion(snap treePasteSelectionSnapshot, targetDir, createdPath string, createdIsDir bool) {
	if m.canApplyTreePasteSelection(snap, targetDir) {
		m.expandWorkspaceDirForPaste(targetDir)
		m.invalidateTreeDirAndReload(targetDir)
		m.selectSingleTreePath("", createdPath, createdIsDir)
		m.codeWS.LastTreeDir = targetDir
		m.codeWS.PendingRevealPath = createdPath
		m.codeWS.PendingRevealIfOffscreen = false
		m.codeWS.LastPasteSelectedPath = createdPath
	} else {
		m.invalidateTreeDirAndReload(targetDir)
	}
	m.codeWS.TreeRevision++
	m.sidebarRev.Bump()
}

// PasteClipboardToDir 将剪贴板中的文件或图像粘贴到指定工作区目录，返回是否消费了粘贴动作。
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
	for _, f := range clipboardExtraImageFormats {
		if raw, err := data.Read(f); err == nil && len(raw) > 0 {
			if ext, ok := termkit.DetectClipboardImageFormat(raw); ok {
				m.PasteClipboardImagePayloadToDir(cleanDir, termkit.ClipboardImagePayload{Bytes: raw, Ext: ext})
				return true
			}
		}
	}
	if htmlBytes, err := data.Read(transfer.HTML); err == nil && len(htmlBytes) > 0 {
		if payload, ok := termkit.ExtractDataURIImageFromHTML(htmlBytes); ok {
			m.PasteClipboardImagePayloadToDir(cleanDir, payload)
			return true
		}
	}
	return false
}

// PasteClipboardImageToDir 将剪贴板 PNG 图像原子保存到 targetDir 下不重名文件（image.png / image_1.png ...）。
func (m *Module) PasteClipboardImageToDir(targetDir string, pngBytes []byte) {
	m.PasteClipboardImagePayloadToDir(targetDir, termkit.ClipboardImagePayload{
		Bytes: pngBytes,
		Ext:   ".png",
	})
}

// PasteClipboardImagePayloadToDir 将任意受支持格式的剪贴板图像原子保存到 targetDir 下不重名文件，并展开目录选中新文件。
func (m *Module) PasteClipboardImagePayloadToDir(targetDir string, payload termkit.ClipboardImagePayload) {
	cleanDir := filepath.Clean(strings.TrimSpace(targetDir))
	if cleanDir == "" || cleanDir == "." {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), "image.png", "info")
		return
	}
	ext, ok := termkit.DetectClipboardImageFormat(payload.Bytes)
	if !ok {
		m.toast(i18n.T("t_codews_tree_toast_paste_empty"), "", "info")
		return
	}
	selSnap := m.captureTreePasteSelectionSnapshot()
	cloned := termkit.ClipboardImagePayload{
		Bytes: slices.Clone(payload.Bytes),
		Ext:   ext,
	}
	runSave := func() (string, error) {
		return termkit.ReserveAndSaveClipboardImagePayload(cleanDir, "image", cloned)
	}
	finish := func(dst string, err error) {
		if err != nil {
			m.toast(i18n.T("t_codews_tree_toast_op_failed"), err.Error(), "error")
			return
		}
		m.applyTreePasteCompletion(selSnap, cleanDir, dst, false)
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
	m.pasteClipboardFilesOrFallbackImageToDir(targetDir, files, nil)
}

func (m *Module) pasteClipboardFilesOrFallbackImageToDir(targetDir string, files []string, fallbackImg *termkit.ClipboardImagePayload) {
	cleanDir := filepath.Clean(strings.TrimSpace(targetDir))
	if cleanDir == "" || cleanDir == "." || len(files) == 0 {
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), filepath.Base(files[0]), "info")
		return
	}
	selSnap := m.captureTreePasteSelectionSnapshot()
	srcList := append([]string(nil), files...)
	var fallbackCopy *termkit.ClipboardImagePayload
	if fallbackImg != nil && len(fallbackImg.Bytes) > 0 {
		if ext, ok := termkit.DetectClipboardImageFormat(fallbackImg.Bytes); ok {
			cp := termkit.ClipboardImagePayload{
				Bytes: slices.Clone(fallbackImg.Bytes),
				Ext:   ext,
			}
			fallbackCopy = &cp
		}
	}
	type copiedItem struct {
		path  string
		isDir bool
	}
	type pasteResult struct {
		copied            []copiedItem
		pastedImage       string
		usedFallbackImage bool
		err               error
	}
	runWork := func() pasteResult {
		if fallbackCopy != nil {
			anyExists := false
			for _, raw := range srcList {
				src := filepath.Clean(strings.TrimSpace(raw))
				if src == "" || src == "." {
					continue
				}
				if _, err := os.Lstat(src); err == nil {
					anyExists = true
					break
				}
			}
			if !anyExists {
				dst, err := termkit.ReserveAndSaveClipboardImagePayload(cleanDir, "image", *fallbackCopy)
				return pasteResult{pastedImage: dst, usedFallbackImage: true, err: err}
			}
		}
		var copied []copiedItem
		for _, raw := range srcList {
			src := filepath.Clean(strings.TrimSpace(raw))
			if src == "" || src == "." {
				continue
			}
			dst, isDir, err := copyEntryIntoDirUnique(src, cleanDir, true)
			if err != nil {
				return pasteResult{copied: copied, err: err}
			}
			copied = append(copied, copiedItem{path: dst, isDir: isDir})
		}
		return pasteResult{copied: copied}
	}
	finish := func(res pasteResult) {
		if res.usedFallbackImage {
			if res.err != nil {
				m.toast(i18n.T("t_codews_tree_toast_op_failed"), res.err.Error(), "error")
				return
			}
			m.applyTreePasteCompletion(selSnap, cleanDir, res.pastedImage, false)
			m.toast(i18n.T("t_codews_tree_toast_pasted_image"), filepath.Base(res.pastedImage), "success")
			return
		}
		if len(res.copied) > 0 {
			last := res.copied[len(res.copied)-1]
			m.applyTreePasteCompletion(selSnap, cleanDir, last.path, last.isDir)
		}
		if res.err != nil {
			m.toast(i18n.T("t_codews_tree_toast_op_failed"), res.err.Error(), "error")
			return
		}
		if len(res.copied) == 0 {
			m.toast(i18n.T("t_codews_tree_toast_paste_empty"), "", "info")
			return
		}
		desc := filepath.Base(res.copied[0].path)
		if len(res.copied) > 1 {
			desc = i18n.Tf("t_codews_tree_toast_pasted_files_multi", i18n.Args{
				"name":  filepath.Base(res.copied[0].path),
				"count": len(res.copied),
			})
		}
		m.toast(i18n.T("t_codews_tree_toast_pasted_files"), desc, "success")
	}
	if !m.shouldRunWorkspaceIOAsync() {
		finish(runWork())
		return
	}
	go func() {
		res := runWork()
		m.updateUI(func() { finish(res) })
	}()
}

func markdownRelativeImageLink(curTabPath, savedImagePath string) string {
	dst := filepath.Clean(strings.TrimSpace(savedImagePath))
	if dst == "" || dst == "." {
		return ""
	}
	link := filepath.Base(dst)
	if cleanTab := filepath.Clean(strings.TrimSpace(curTabPath)); cleanTab != "" && cleanTab != "." {
		curDir := filepath.Dir(cleanTab)
		if rel, err := filepath.Rel(curDir, dst); err == nil && rel != "" {
			link = filepath.ToSlash(rel)
		} else if data, err := transfer.FileData(dst); err == nil {
			if urls, err := data.URLs(); err == nil && len(urls) > 0 {
				return strings.NewReplacer("(", "%28", ")", "%29").Replace(urls[0])
			}
		}
	}
	return encodeMarkdownLinkTarget(link)
}

func encodeMarkdownLinkTarget(link string) string {
	path := (&url.URL{Path: link}).EscapedPath()
	return strings.NewReplacer("(", "%28", ")", "%29").Replace(path)
}

func isEditorPasteInputEvent(ev editor.InputEvent) bool {
	if ev.Kind == editor.InputCommand {
		return ev.Text == "paste" || ev.Text == "pasteAndMatchStyle"
	}
	if ev.Kind == editor.InputKeyDown {
		if (ev.Mods == ui.Cmd || ev.Mods == ui.Ctrl) && ev.Key == ui.KeyV {
			return true
		}
		if ev.Mods == ui.Shift && ev.Key == ui.KeyInsert {
			return true
		}
	}
	return false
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
