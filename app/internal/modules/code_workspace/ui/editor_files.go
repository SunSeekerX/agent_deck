package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/editor"
)

const (
	maxRecentFilesCount   = 50
	largeFilePreviewBytes = 2 << 20 // 2 MiB head/tail preview slice
)

func cleanWorkspacePath(raw string) string {
	if hid, rp, ok := codews.ParseRemoteSSHURI(raw); ok {
		return codews.BuildRemoteSSHURI(hid, rp)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "untitled://") {
		return trimmed
	}
	clean := filepath.Clean(trimmed)
	if clean == "." {
		return ""
	}
	return clean
}

func (m *Module) recordRecentFile(absPath string) {
	clean := cleanWorkspacePath(absPath)
	if clean == "" || strings.HasPrefix(strings.ToLower(clean), "untitled://") {
		return
	}
	key := codews.PathKey(clean)
	out := make([]string, 0, min(len(m.codeWS.Data.RecentFiles)+1, maxRecentFilesCount))
	out = append(out, clean)
	for _, old := range m.codeWS.Data.RecentFiles {
		oldClean := cleanWorkspacePath(old)
		if oldClean == "" || codews.PathKey(oldClean) == key {
			continue
		}
		out = append(out, oldClean)
		if len(out) >= maxRecentFilesCount {
			break
		}
	}
	m.codeWS.Data.RecentFiles = out
}

func (m *Module) nextUntitledSeq() int {
	maxSeq := m.codeWS.untitledSeq
	for _, t := range m.codeWS.Tabs {
		if t != nil && t.Untitled && t.UntitledSeq > maxSeq {
			maxSeq = t.UntitledSeq
		}
	}
	maxSeq++
	m.codeWS.untitledSeq = maxSeq
	return maxSeq
}

// NewUntitledCodeTab creates and activates a new unsaved Untitled-N scratch file tab (Ctrl+N).
func (m *Module) NewUntitledCodeTab() *codeEditorTab {
	seq := m.nextUntitledSeq()
	name := fmt.Sprintf("Untitled-%d", seq)
	virtPath := "untitled://" + name
	origBuf := editor.NewBuffer("")
	editBuf := editor.NewBuffer("")
	ec := m.editorCfg()
	defWrap := ec.SoftWrapEnabled()
	defEOL := ec.NormalizedDefaultLineEnding()
	st := &editor.State{
		Buffer:   editBuf,
		DiffBase: origBuf,
		SoftWrap: defWrap,
	}
	tab := &codeEditorTab{
		Path:           virtPath,
		Name:           name,
		RelPath:        name,
		Untitled:       true,
		UntitledSeq:    seq,
		SoftWrap:       defWrap,
		LineEnding:     defEOL,
		DiskLineEnding: defEOL,
		Encoding:       "utf-8",
		DiskEncoding:   "utf-8",
		OrigBuf:        origBuf,
		EditBuf:        editBuf,
		State:          st,
	}
	m.configureCodeEditorState(tab, st, false)
	m.codeWS.Tabs = append(m.codeWS.Tabs, tab)
	m.codeWS.ActiveTabPath = tab.Path
	m.codeWS.FocusedSplitPane = 0
	m.touchTabMRU(tab.Path)
	m.ensureCodeEditorVisible()
	m.syncTickNeedFlags()
	m.saveCodeWorkspaceAsync()
	m.bumpEditorTabChange()
	m.trackFeature(telemetry.CategoryShortcut, "workspace.file.new_untitled", "workspace", nil)
	return tab
}

func (m *Module) defaultFileDialogDir() string {
	if tab := m.focusedCodeTab(); tab != nil && !tab.Untitled && !codews.IsRemoteSSHURI(tab.Path) && strings.TrimSpace(tab.Path) != "" {
		return filepath.Dir(tab.Path)
	}
	if af := m.activeCodeFolder(); af != nil && !codews.IsRemoteSSHURI(af.Path) && strings.TrimSpace(af.Path) != "" {
		return af.Path
	}
	return ""
}

// OpenFileDialogAsync opens the native multi-select file picker dialog and opens chosen files (Ctrl+O).
func (m *Module) OpenFileDialogAsync() {
	if m.isDemo() {
		m.OpenQuickOpenModal()
		return
	}
	parent := m.window()
	title := i18n.T("t_codews_dialog_open_file")
	defDir := m.defaultFileDialogDir()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      parent,
			Title:       title,
			DefaultPath: defDir,
			Multiple:    true,
			Filters: []mygo.FileFilter{
				{Name: "All Files", Extensions: []string{"*"}},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		m.updateUI(func() {
			m.HandleEditorDroppedPaths(paths, false)
		})
	}()
}

// SaveActiveCodeTabAs triggers Save As for the currently focused editor tab (Ctrl+Shift+S).
func (m *Module) SaveActiveCodeTabAs() {
	m.SaveCodeTabAsDialogAsync(m.focusedCodeTab())
}

func defaultTruncatedExportPath(origPath, previewMode string) string {
	dir := filepath.Dir(origPath)
	base := filepath.Base(origPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	suffix := "_preview"
	if previewMode == "head" || previewMode == "tail" {
		suffix = "_" + previewMode
	}
	return filepath.Join(dir, stem+suffix+ext)
}

// SaveCodeTabAsDialogAsync opens the native Save As dialog and saves tab content to the chosen path.
func (m *Module) SaveCodeTabAsDialogAsync(tab *codeEditorTab) {
	if tab == nil || tab.EditBuf == nil || tab.IsBinary || tab.Loading || tab.Saving {
		return
	}
	parent := m.window()
	title := i18n.T("t_codews_dialog_save_as")
	defPath := tab.Path
	if tab.Untitled || codews.IsRemoteSSHURI(defPath) || strings.TrimSpace(defPath) == "" {
		dir := m.defaultFileDialogDir()
		base := tab.Name
		if filepath.Ext(base) == "" {
			base += ".txt"
		}
		if dir != "" {
			defPath = filepath.Join(dir, base)
		} else {
			defPath = base
		}
	} else if tab.TruncatedPreview {
		// 大文件只读切片另存为时绝不默认指向原文件，避免误覆盖完整大文件。
		defPath = defaultTruncatedExportPath(defPath, tab.PreviewMode)
	}
	target := tab
	source := captureEditorRevision(tab)
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:            parent,
			Title:             title,
			DefaultPath:       defPath,
			CreateDirectories: true,
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			m.updateUI(func() {
				target.closeAfterSave = false
			})
			return
		}
		m.updateUI(func() {
			if !source.matches(m.findWorkspaceCodeTab(source.path)) {
				target.closeAfterSave = false
				m.toast(i18n.T("t_codews_save_conflict_title"), i18n.T("t_codews_save_as_changed_retry"), "warning")
				return
			}
			cleanDst := filepath.Clean(strings.TrimSpace(dst))
			if target.TruncatedPreview && (equalPath(cleanDst, target.Path) || equalPath(cleanDst+".bak", target.Path)) {
				target.closeAfterSave = false
				m.toast(i18n.T("t_codews_readonly_toast_title"), i18n.T("t_codews_large_preview_readonly_hint"), "warning")
				return
			}
			if target.ReadOnly && equalPath(cleanDst, target.Path) {
				target.closeAfterSave = false
				m.toast(i18n.T("t_codews_readonly_toast_title"), i18n.T("t_codews_readonly_toast_title"), "warning")
				return
			}
			// 若目标路径已被另一个未保存的标签打开，先弹窗确认并保留其历史快照，严禁静默丢弃他人修改。
			if other := m.findDirtyOtherTabForPath(target, cleanDst); other != nil {
				m.confirmSaveAsOverwrite(target, other, cleanDst)
				return
			}
			m.saveCodeTabAsDispatch(target, cleanDst, false)
		})
	}()
}

func (m *Module) confirmSaveAsOverwrite(tab, other *codeEditorTab, dst string) {
	src, dest := captureEditorRevision(tab), captureEditorRevision(other)
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_codews_save_conflict_title"),
		Message:      i18n.Tf("t_codews_save_conflict_msg", i18n.Args{"file": other.Name}),
		ConfirmLabel: i18n.T("t_codews_save_conflict_overwrite"), Danger: true,
		OnConfirm: func() {
			if !src.matches(m.findWorkspaceCodeTab(src.path)) || !dest.matches(m.findWorkspaceCodeTab(dst)) {
				tab.closeAfterSave = false
				m.toast(i18n.T("t_codews_save_conflict_title"), i18n.T("t_codews_save_as_changed_retry"), "warning")
				return
			}
			m.saveCodeTabAsDispatch(tab, dst, true)
		},
		OnCancel: func() { tab.closeAfterSave = false },
	})
}

func (m *Module) findDirtyOtherTabForPath(tab *codeEditorTab, cleanDst string) *codeEditorTab {
	for _, other := range m.codeWS.Tabs {
		if other != nil && other != tab && equalPath(other.Path, cleanDst) && other.modified() {
			return other
		}
	}
	return nil
}

func (m *Module) saveCodeTabAsDispatch(tab *codeEditorTab, cleanDst string, allowReplaceDirty bool) {
	if !m.shouldRunWorkspaceIOAsync() || m.isDemo() {
		if err := m.SaveCodeTabAsToPathOpts(tab, cleanDst, allowReplaceDirty); err != nil {
			m.toast(i18n.T("t_codews_op_save_file"), err.Error(), "error")
		}
		return
	}
	if err := m.saveCodeTabAsAsync(tab, cleanDst, allowReplaceDirty); err != nil {
		m.toast(i18n.T("t_codews_op_save_file"), err.Error(), "error")
	}
}

// SaveCodeTabAsToPath saves tab's buffer atomically to dstPath, refusing to overwrite a truncated preview's
// source file or silently discard another open tab's unsaved modifications.
func (m *Module) SaveCodeTabAsToPath(tab *codeEditorTab, dstPath string) error {
	return m.SaveCodeTabAsToPathOpts(tab, dstPath, false)
}

// SaveCodeTabAsToPathOpts performs Save As with explicit control over replacing another dirty open tab.
func (m *Module) SaveCodeTabAsToPathOpts(tab *codeEditorTab, dstPath string, allowReplaceDirty bool) error {
	prep, err := m.prepareSaveCodeTabAs(tab, dstPath, allowReplaceDirty)
	if err != nil {
		if tab != nil {
			tab.closeAfterSave = false
		}
		return err
	}
	tab.saveRevision++
	if m.isDemo() {
		prep.resolveSaveContent()
		m.codeWS.DemoVirtualFile[prep.cleanDst] = prep.diskContent
		m.finishSaveCodeTabAs(tab, prep, time.Now().UTC(), int64(len(prep.diskContent)))
		return nil
	}
	err = m.commitSaveAs(tab, prep, false)
	if err != nil {
		tab.closeAfterSave = false
	}
	return err
}

type saveAsPrepared struct {
	oldPath, cleanDst, bufContent, diskContent, targetEOL, enc string
	sourceBuf                                                  *editor.Buffer
	sourceVersion                                              uint64
	prefs                                                      appcfg.EditorConfig
	props                                                      codews.EditorConfigProps
	manualIndent                                               bool
	target                                                     editorRevision
	hasDirtyBackup                                             bool
	dirtyBackupText, dirtyBackupEnc, dirtyBackupEOL            string
}

func (m *Module) prepareSaveCodeTabAs(tab *codeEditorTab, dstPath string, allowReplaceDirty bool) (saveAsPrepared, error) {
	if tab == nil || tab.EditBuf == nil {
		return saveAsPrepared{}, fmt.Errorf("no active buffer")
	}
	if tab.Saving || tab.Loading || m.quittingAtomic.Load() || m.findWorkspaceCodeTab(tab.Path) != tab {
		return saveAsPrepared{}, errEditorTargetChanged
	}
	cleanDst := filepath.Clean(strings.TrimSpace(dstPath))
	if cleanDst == "" || cleanDst == "." {
		return saveAsPrepared{}, fmt.Errorf("invalid destination path")
	}
	if m.isPathUnderActiveDeletion(cleanDst) {
		return saveAsPrepared{}, errEditorTargetChanged
	}
	// 大文件只读切片禁止覆盖原大文件，也不得通过自动生成的 .bak 间接覆写原大文件（#1/#27）。
	if tab.TruncatedPreview && (equalPath(cleanDst, tab.Path) || equalPath(cleanDst+".bak", tab.Path)) {
		return saveAsPrepared{}, fmt.Errorf("%s", i18n.T("t_codews_large_preview_readonly_hint"))
	}
	// 单标签只读锁禁止通过另存为原路径绕过写保护（#26）。
	if equalPath(cleanDst+".bak", tab.Path) || (tab.ReadOnly && equalPath(cleanDst, tab.Path)) {
		return saveAsPrepared{}, fmt.Errorf("%s", i18n.T("t_codews_readonly_toast_title"))
	}
	existingOther := m.findWorkspaceCodeTab(cleanDst)
	if existingOther == tab {
		existingOther = nil
	}
	if existingOther != nil && (existingOther.Saving || existingOther.Loading || existingOther.ReadOnly || existingOther.TruncatedPreview) {
		return saveAsPrepared{}, errEditorTargetChanged
	}
	if backup := m.findWorkspaceCodeTab(cleanDst + ".bak"); backup != nil {
		return saveAsPrepared{}, errEditorTargetChanged
	}
	var hasDirtyBackup bool
	var dirtyBackupText, dirtyBackupEnc, dirtyBackupEOL string
	if existingOther != nil && existingOther.modified() {
		if !allowReplaceDirty {
			return saveAsPrepared{}, fmt.Errorf("target file %q has unsaved modifications in another open tab", existingOther.Name)
		}
		if existingOther.EditBuf != nil {
			hasDirtyBackup = true
			dirtyBackupText = existingOther.EditBuf.String()
			dirtyBackupEnc = existingOther.Encoding
			dirtyBackupEOL = existingOther.LineEnding
		}
	}
	m.cancelAutoSaveTimer(tab.Path)
	prefs := m.editorCfg()
	prefs.TrimTrailingOnSave = m.codeWS.Data.TrimTrailingOnSave
	prefs.InsertNewlineOnSave = m.codeWS.Data.InsertNewlineOnSave
	prefs.DisableEditorConfig = m.codeWS.Data.DisableEditorConfig || m.isDemo()
	if tab.UserOverrodeIndent {
		prefs.TabSize = tab.State.TabSize
		if tab.State.Indent == editor.IndentTabs {
			prefs.IndentStyle = "tabs"
		} else {
			prefs.IndentStyle = "spaces"
		}
	}
	var targetEOL, enc string
	if tab.UserOverrodeEOL {
		targetEOL = tab.LineEnding
	}
	if tab.UserOverrodeEncoding {
		enc = codews.NormalizeEncoding(tab.Encoding)
	}
	return saveAsPrepared{
		oldPath:         tab.Path,
		cleanDst:        cleanDst,
		bufContent:      tab.EditBuf.String(),
		sourceVersion:   tab.EditBuf.Version(),
		prefs:           prefs,
		manualIndent:    tab.UserOverrodeIndent,
		targetEOL:       targetEOL,
		enc:             enc,
		sourceBuf:       tab.EditBuf,
		target:          captureEditorRevision(existingOther),
		hasDirtyBackup:  hasDirtyBackup,
		dirtyBackupText: dirtyBackupText,
		dirtyBackupEnc:  dirtyBackupEnc,
		dirtyBackupEOL:  dirtyBackupEOL,
	}, nil
}

// 在写盘线程按目标路径解析规则，只读取发起另存为时的快照。
func (p *saveAsPrepared) resolveSaveContent() {
	if !p.prefs.DisableEditorConfig {
		p.props = codews.ResolveEditorConfig(p.cleanDst)
	}
	if p.targetEOL == "" {
		p.targetEOL = firstNonEmpty(p.props.EndOfLine, p.prefs.NormalizedDefaultLineEnding())
	}
	if p.enc == "" {
		p.enc = codews.NormalizeEncoding(p.props.Charset)
	}
	if p.prefs.FormatOnSave {
		props := p.props
		if p.manualIndent {
			props = codews.EditorConfigProps{}
		}
		indent, size := editorIndentForFile(p.prefs, props)
		p.bufContent, _ = formatFastInProcessForSave(p.cleanDst, p.bufContent, size, indent == editor.IndentTabs)
	}
	trim, newline := saveCleanupFlags(p.props, p.prefs.TrimTrailingOnSave, p.prefs.InsertNewlineOnSave)
	p.bufContent = codews.ApplySaveCleanup(p.bufContent, trim, newline, "LF")
	p.diskContent = codews.ConvertLineEnding(p.bufContent, p.targetEOL)
}

func (m *Module) saveCodeTabAsAsync(tab *codeEditorTab, dstPath string, allowReplaceDirty bool) error {
	prep, err := m.prepareSaveCodeTabAs(tab, dstPath, allowReplaceDirty)
	if err != nil {
		if tab != nil {
			tab.closeAfterSave = false
		}
		return err
	}
	tab.Saving = true
	tab.saveRevision++
	m.editorRev.Bump()
	done := m.beginEditorWrite()
	go func() {
		defer done()
		if err := m.commitSaveAs(tab, prep, true); err != nil {
			m.updateUI(func() {
				tab.Saving = false
				tab.closeAfterSave = false
				m.editorRev.Bump()
				if errors.Is(err, errEditorTargetChanged) {
					m.toast(i18n.T("t_codews_save_conflict_title"), i18n.T("t_codews_save_as_changed_retry"), "warning")
				} else {
					m.toast(i18n.T("t_codews_op_save_file"), err.Error(), "error")
				}
			})
		}
	}()
	return nil
}

func (m *Module) commitSaveAs(tab *codeEditorTab, p saveAsPrepared, async bool) error {
	runUI := func(fn func() error) error {
		if !async {
			return fn()
		}
		return m.editorUIStep(context.Background(), fn)
	}
	valid := func() error {
		if m.findWorkspaceCodeTab(p.oldPath) != tab || tab.Path != p.oldPath || tab.EditBuf != p.sourceBuf || tab.Loading || (tab.ReadOnly && equalPath(p.cleanDst, p.oldPath)) {
			return errEditorTargetChanged
		}
		other := m.findWorkspaceCodeTab(p.cleanDst)
		if other == tab {
			other = nil
		}
		if !p.target.matches(other) || (other != nil && (other.ReadOnly || other.Loading || other.Saving || other.TruncatedPreview)) || m.findWorkspaceCodeTab(p.cleanDst+".bak") != nil {
			return errEditorTargetChanged
		}
		return nil
	}
	p.resolveSaveContent()
	encoded, err := codews.EncodeTextWithEncoding(p.diskContent, p.enc)
	if err != nil {
		return err
	}
	before, err := readEditorDisk(p.cleanDst)
	if err != nil {
		return err
	}
	if p.hasDirtyBackup {
		if err = m.recordLocalHistorySnapshotSync(p.cleanDst, p.dirtyBackupText, "before_save", p.dirtyBackupEnc, p.dirtyBackupEOL); err != nil {
			return fmt.Errorf("backup before overwrite: %w", err)
		}
	}
	if prev, enc, eol, ok := before.historyText(); ok && (prev != p.diskContent || enc != p.enc || eol != p.targetEOL) {
		if err = m.recordLocalHistorySnapshotSync(p.cleanDst, prev, "before_save", enc, eol); err != nil {
			return err
		}
	}
	m.editorDisk <- struct{}{}
	defer func() { <-m.editorDisk }()
	if err = runUI(valid); err != nil {
		return err
	}
	written, err := before.replace(encoded)
	if err != nil {
		return err
	}
	err = (editorDiskSnapshot{path: p.cleanDst, info: written, data: encoded}).check()
	if err == nil {
		err = runUI(func() error {
			if err := valid(); err != nil {
				return err
			}
			tab.Saving = false
			m.finishSaveCodeTabAs(tab, p, written.ModTime().UTC(), written.Size())
			return nil
		})
	}
	if err != nil {
		if undoErr := before.undo(written, encoded); undoErr != nil {
			return fmt.Errorf("save as failed (%v), rollback failed: %w", err, undoErr)
		}
		return err
	}
	m.recordLocalHistorySnapshotWithMeta(p.cleanDst, p.bufContent, "save", p.enc, p.targetEOL)
	return nil
}

func (m *Module) finishSaveCodeTabAs(tab *codeEditorTab, prep saveAsPrepared, mtime time.Time, writtenBytes int64) {
	oldPath, cleanDst := prep.oldPath, prep.cleanDst
	if prep.target.tab != nil {
		for i, other := range m.codeWS.Tabs {
			if other == prep.target.tab {
				m.codeWS.Tabs = append(m.codeWS.Tabs[:i], m.codeWS.Tabs[i+1:]...)
				m.teardownRemovedCodeTab(other)
				break
			}
		}
	}
	if !equalPath(oldPath, cleanDst) {
		m.syncTabLSPClose(oldPath)
	}
	tab.Path = cleanDst
	tab.Name = filepath.Base(cleanDst)
	tab.Untitled = false
	tab.TruncatedPreview = false
	tab.PreviewMode = ""
	tab.ReadOnly = false
	tab.TooLarge = false
	tab.RemoteHostID = ""
	tab.RemotePath = ""
	tab.FolderID = ""
	tab.RelPath = cleanDst
	for _, f := range m.codeWS.Data.Folders {
		if codews.IsRemoteSSHURI(f.Path) {
			continue
		}
		if rel, err := filepath.Rel(f.Path, cleanDst); err == nil && !strings.HasPrefix(rel, "..") {
			tab.FolderID = f.ID
			tab.RelPath = f.Name + "/" + filepath.ToSlash(rel)
			break
		}
	}

	if tab.OrigBuf != nil {
		tab.OrigBuf.Set(prep.bufContent)
	}
	// 写入成功后再同步格式化结果，保留写盘期间用户继续输入的内容。
	if tab.EditBuf.String() == prep.bufContent {
		tab.EditBuf.MarkSaved()
	} else if tab.EditBuf.Version() == prep.sourceVersion {
		tab.EditBuf.Edit(editor.Edit{Start: 0, End: tab.EditBuf.Len(), Text: prep.bufContent})
		tab.EditBuf.MarkSaved()
	}
	if tab.CustomLangName == "" {
		lang := resolveEditorLanguage(tab.Name, prep.bufContent)
		tab.EditBuf.SetLanguage(lang)
		if tab.OrigBuf != nil {
			tab.OrigBuf.SetLanguage(lang)
		}
	}
	if tab.State != nil {
		tab.State.ReadOnly = false
	}
	if tab.SecondaryState != nil {
		tab.SecondaryState.ReadOnly = false
	}
	tab.LineEnding = prep.targetEOL
	tab.DiskContent = prep.diskContent
	tab.DiskLineEnding = prep.targetEOL
	tab.Encoding = prep.enc
	tab.DiskEncoding = prep.enc
	tab.DiskLoaded = true
	tab.Size = writtenBytes
	tab.ModTime = mtime
	tab.ExternalChanged = false
	tab.ExternalDiskContent = ""
	tab.ExternalModTime = time.Time{}
	tab.ExternalSize = 0
	tab.invalidateCachedText()

	m.rekeyEditorTearOutWindow(oldPath, cleanDst)
	m.syncTearOutWindowForTab(tab)

	if equalPath(m.codeWS.ActiveTabPath, oldPath) {
		m.codeWS.ActiveTabPath = cleanDst
	}
	if equalPath(m.codeWS.Data.SecondaryFilePath, oldPath) {
		m.codeWS.Data.SecondaryFilePath = cleanDst
	}
	m.applyResolvedEditorConfig(tab, prep.props)
	m.syncTabLSPOpen(tab)
	m.touchTabMRU(cleanDst)
	m.recordRecentFile(cleanDst)
	m.invalidateTreeDirAndReload(filepath.Dir(cleanDst))
	m.syncTickNeedFlags()
	m.saveCodeWorkspaceAsync()
	m.scheduleTabDiagnostics(tab)
	m.loadTabGitHeadDiffBaseAsync(tab)
	m.bumpEditorTabChange()
	m.sidebarRev.Bump()
	m.toast(i18n.T("t_codews_toast_saved"), tab.Name, "success")
	m.trackFeature(telemetry.CategoryShortcut, "workspace.file.save_as", "workspace", nil)
	// 支持未命名文件通过 Vim `:wq` 触发另存为成功后自动关闭（#41）。
	if tab.closeAfterSave {
		tab.closeAfterSave = false
		if m.findWorkspaceCodeTab(tab.Path) == tab && !tab.modified() {
			m.closeCodeTabForce(tab.Path)
		}
	}
}

func readLocalFileSnapshotForHistory(absPath string) (text, enc, eol string, ok bool) {
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() || info.Size() > codews.MaxLocalHistoryFileBytes {
		return "", "", "", false
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return "", "", "", false
	}
	decoded, detectedEnc, isBin := codews.DetectAndDecodeText(raw)
	if isBin {
		return "", "", "", false
	}
	return decoded, detectedEnc, codews.DetectLineEnding(decoded), true
}

// ReopenTabWithEncoding reloads tab from disk decoded with encodingID (confirming if unsaved).
func (m *Module) ReopenTabWithEncoding(tab *codeEditorTab, encodingID string) {
	if tab == nil || tab.Untitled || tab.TruncatedPreview || tab.IsBinary || tab.TooLarge || tab.Loading || tab.Saving {
		return
	}
	norm := codews.NormalizeEncoding(encodingID)
	if tab.modified() {
		target := tab
		m.confirm(host.ConfirmSpec{
			Title:        i18n.T("t_codews_dirty_reload_title"),
			Message:      i18n.Tf("t_codews_dirty_reload_msg", i18n.Args{"file": target.Name}),
			ConfirmLabel: i18n.T("t_codews_dirty_reload_confirm"),
			Danger:       true,
			OnConfirm: func() {
				m.reopenTabWithEncodingForce(target, norm)
			},
		})
		return
	}
	m.reopenTabWithEncodingForce(tab, norm)
}

func (m *Module) reopenTabWithEncodingForce(tab *codeEditorTab, encodingID string) {
	if tab == nil || tab.Untitled {
		return
	}
	norm := codews.NormalizeEncoding(encodingID)
	if m.isDemo() {
		tab.Encoding = norm
		tab.DiskEncoding = norm
		tab.UserOverrodeEncoding = true
		m.editorRev.Bump()
		m.toast(i18n.T("t_codews_enc_reopened_toast"), codews.EncodingDisplayName(norm), "info")
		return
	}
	tab.LoadGen++
	gen := tab.LoadGen
	filePath := tab.Path
	isRemote := codews.IsRemoteSSHURI(filePath)
	finish := func(res codews.TextFileReadResult, err error) {
		if err != nil {
			m.toast(i18n.T("t_codews_toast_reload_failed"), err.Error(), "error")
			return
		}
		applyLoadedCodeTabResult(tab, res, nil)
		tab.Encoding = norm
		tab.DiskEncoding = norm
		tab.UserOverrodeEncoding = true
		m.onCodeTabLoaded(tab)
		m.editorRev.Bump()
		m.toast(i18n.T("t_codews_enc_reopened_toast"), codews.EncodingDisplayName(norm), "info")
	}
	readFn := func() (codews.TextFileReadResult, error) {
		if isRemote {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			return m.readRemoteSSHTextFileWithEncoding(ctx, filePath, norm)
		}
		return codews.ReadEditableTextFileWithEncoding(filePath, codews.DefaultMaxEditableFileBytes, norm)
	}
	if !m.shouldRunWorkspaceIOAsync() {
		res, err := readFn()
		finish(res, err)
		return
	}
	tab.Loading = true
	m.editorRev.Bump()
	go func() {
		res, err := readFn()
		m.updateUI(func() {
			if tab.LoadGen != gen {
				uikit.MarkScopedUpdate()
				return
			}
			tab.Loading = false
			finish(res, err)
		})
	}()
}

// SaveTabWithEncoding converts the tab's target encoding and saves it immediately (or marks untitled target encoding).
func (m *Module) SaveTabWithEncoding(tab *codeEditorTab, encodingID string) {
	if tab == nil || tab.EditBuf == nil || tab.TruncatedPreview || tab.IsBinary || tab.TooLarge {
		return
	}
	norm := codews.NormalizeEncoding(encodingID)
	tab.Encoding = norm
	tab.UserOverrodeEncoding = true
	tab.invalidateCachedText()
	m.editorRev.Bump()
	if tab.Untitled {
		m.toast(i18n.T("t_codews_enc_saved_toast"), codews.EncodingDisplayName(norm), "info")
		return
	}
	m.saveCodeTab(tab, false)
}

// OpenLargeFilePreviewSlice opens a read-only 2 MiB head or tail slice of a large (>10 MiB) text file.
func (m *Module) OpenLargeFilePreviewSlice(tab *codeEditorTab, tail bool) {
	if tab == nil || tab.Untitled || strings.TrimSpace(tab.Path) == "" || tab.Loading {
		return
	}
	tab.LoadGen++
	gen := tab.LoadGen
	filePath := tab.Path
	enc := tab.Encoding
	finish := func(res codews.TextFileReadResult, err error) {
		if err != nil {
			m.toast(i18n.T("t_codews_toast_reload_failed"), err.Error(), "error")
			return
		}
		applyLoadedCodeTabResult(tab, res, nil)
		m.onCodeTabLoaded(tab)
		m.editorRev.Bump()
	}
	if !m.shouldRunWorkspaceIOAsync() {
		res, err := codews.ReadLargeFilePreviewSlice(filePath, largeFilePreviewBytes, tail, enc)
		finish(res, err)
		return
	}
	tab.Loading = true
	m.editorRev.Bump()
	go func() {
		res, err := codews.ReadLargeFilePreviewSlice(filePath, largeFilePreviewBytes, tail, enc)
		m.updateUI(func() {
			if tab.LoadGen != gen {
				uikit.MarkScopedUpdate()
				return
			}
			tab.Loading = false
			finish(res, err)
		})
	}()
}
