package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/telemetry"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// localHistoryModalState hosts the disk-persisted per-file Local History Timeline & Diff viewer.
type localHistoryModalState struct {
	Open         bool
	FilePath     string
	FileName     string
	Entries      []codews.LocalHistoryEntry
	SelectedID   string
	CompareID    string // "" = compare SelectedID vs current buffer/disk; non-empty = compare SelectedID vs CompareID
	Split        bool
	Wrap         bool
	Loading      bool
	DiffGen      uint64
	DiffReadyGen uint64
	ErrMsg       string
	OldTitle     string
	NewTitle     string
	OldBuf       *editor.Buffer
	NewBuf       *editor.Buffer
	Diff         *editor.DiffState
}

// localHistoryWorker 使用互斥锁 + 条件变量的无界切片队列，严格按 FIFO 顺序串行执行全部本地历史读写/删除/清空/迁移操作：
// 1. 绝不会发生 send on closed channel panic（#11）；
// 2. 支持 DoSync 在串行队列中同步等待并返回真实错误（供另存为覆写前强备份与历史还原使用，#4/#19）。
type localHistoryWorker struct {
	mu     sync.Mutex
	cond   *sync.Cond
	jobs   []func()
	wg     sync.WaitGroup
	closed bool
}

func newLocalHistoryWorker() *localHistoryWorker {
	w := &localHistoryWorker{}
	w.cond = sync.NewCond(&w.mu)
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		for {
			w.mu.Lock()
			for len(w.jobs) == 0 && !w.closed {
				w.cond.Wait()
			}
			if len(w.jobs) == 0 && w.closed {
				w.mu.Unlock()
				return
			}
			fn := w.jobs[0]
			w.jobs[0] = nil
			w.jobs = w.jobs[1:]
			if len(w.jobs) == 0 && cap(w.jobs) > 64 {
				w.jobs = nil
			}
			w.mu.Unlock()
			if fn != nil {
				fn()
			}
		}
	}()
	return w
}

func (w *localHistoryWorker) Enqueue(fn func()) bool {
	if w == nil || fn == nil {
		return false
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return false
	}
	w.jobs = append(w.jobs, fn)
	w.cond.Signal()
	w.mu.Unlock()
	return true
}

// DoSync 将 fn 排入 FIFO 队列并阻塞等待其执行完毕返回错误；若队列已关闭则直接返回 context.Canceled。
func (w *localHistoryWorker) DoSync(fn func() error) error {
	if w == nil {
		return context.Canceled
	}
	if fn == nil {
		return nil
	}
	errCh := make(chan error, 1)
	if !w.Enqueue(func() {
		errCh <- fn()
	}) {
		return context.Canceled
	}
	return <-errCh
}

func (w *localHistoryWorker) Flush(timeout time.Duration) {
	if w == nil {
		return
	}
	done := make(chan struct{})
	if !w.Enqueue(func() { close(done) }) {
		return
	}
	if timeout <= 0 {
		<-done
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func (w *localHistoryWorker) Close(timeout time.Duration) {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.cond.Broadcast()
	w.mu.Unlock()

	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	if timeout <= 0 {
		<-done
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func (m *Module) ensureLocalHistoryWorker() *localHistoryWorker {
	m.codeWS.historyMu.Lock()
	defer m.codeWS.historyMu.Unlock()
	if m.codeWS.historyClosed {
		return nil
	}
	if m.codeWS.historyQueue == nil {
		m.codeWS.historyQueue = newLocalHistoryWorker()
	}
	return m.codeWS.historyQueue
}

func (m *Module) flushLocalHistory(timeout time.Duration) {
	m.codeWS.historyMu.Lock()
	w := m.codeWS.historyQueue
	m.codeWS.historyMu.Unlock()
	if w != nil {
		w.Flush(timeout)
	}
}

func (m *Module) closeLocalHistoryWorker(timeout time.Duration) {
	m.codeWS.historyMu.Lock()
	w := m.codeWS.historyQueue
	m.codeWS.historyClosed = true
	m.codeWS.historyQueue = nil
	m.codeWS.historyMu.Unlock()
	if w != nil {
		w.Close(timeout)
	}
}

func (m *Module) ensureLocalHistoryStore() *codews.LocalHistoryStore {
	retentionDays := m.codeWS.Data.LocalHistoryRetentionDays
	maxEntries := m.codeWS.Data.LocalHistoryMaxEntries
	m.codeWS.historyMu.Lock()
	defer m.codeWS.historyMu.Unlock()
	if m.codeWS.LocalHistory != nil {
		m.codeWS.LocalHistory.SetLimits(retentionDays, maxEntries)
		return m.codeWS.LocalHistory
	}
	dd := m.dataDir()
	if dd == "" && m.codeWS.StatePath != "" {
		dd = filepath.Dir(m.codeWS.StatePath)
	}
	if dd == "" {
		return nil
	}
	store := codews.NewLocalHistoryStore(
		filepath.Join(dd, "local_history"),
		retentionDays,
		maxEntries,
	)
	m.codeWS.LocalHistory = store
	return store
}

// recordLocalHistorySnapshot persists a gzipped snapshot of filePath into <DataDir>/local_history/ in strict FIFO order.
func (m *Module) recordLocalHistorySnapshot(filePath, content, label string) {
	m.recordLocalHistorySnapshotWithMeta(filePath, content, label, "", "")
}

func (m *Module) recordLocalHistorySnapshotWithMeta(filePath, content, label, encodingID, lineEnding string) {
	if m.isDemo() || filePath == "" || (!codews.IsRemoteSSHURI(filePath) && strings.TrimSpace(filePath) == "") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(filePath)), "untitled:") {
		return
	}
	store := m.ensureLocalHistoryStore()
	if store == nil {
		return
	}
	if !m.shouldRunWorkspaceIOAsync() {
		_, _, _ = store.RecordSnapshotWithMeta(filePath, content, label, encodingID, lineEnding)
		return
	}
	w := m.ensureLocalHistoryWorker()
	fp, body, lbl, enc, eol := filePath, content, label, encodingID, lineEnding
	w.Enqueue(func() {
		_, _, _ = store.RecordSnapshotWithMeta(fp, body, lbl, enc, eol)
	})
}

// recordLocalHistorySnapshotSync 在严格 FIFO 队列中同步写入快照并返回真实错误，供破坏性覆盖前强备份校验（#4/#15）。
func (m *Module) recordLocalHistorySnapshotSync(filePath, content, label, encodingID, lineEnding string) error {
	if m.isDemo() || filePath == "" || (!codews.IsRemoteSSHURI(filePath) && strings.TrimSpace(filePath) == "") || strings.HasPrefix(strings.ToLower(strings.TrimSpace(filePath)), "untitled:") {
		return nil
	}
	store := m.ensureLocalHistoryStore()
	if store == nil {
		return fmt.Errorf("local history unavailable")
	}
	if !m.shouldRunWorkspaceIOAsync() {
		_, _, err := store.RecordSnapshotWithMeta(filePath, content, label, encodingID, lineEnding)
		return err
	}
	w := m.ensureLocalHistoryWorker()
	return w.DoSync(func() error {
		_, _, err := store.RecordSnapshotWithMeta(filePath, content, label, encodingID, lineEnding)
		return err
	})
}

func (m *Module) migrateLocalHistoryFile(oldPath, newPath string) {
	if m.isDemo() || oldPath == "" || newPath == "" {
		return
	}
	if !codews.IsRemoteSSHURI(oldPath) && strings.TrimSpace(oldPath) == "" {
		return
	}
	if !codews.IsRemoteSSHURI(newPath) && strings.TrimSpace(newPath) == "" {
		return
	}
	store := m.ensureLocalHistoryStore()
	if store == nil {
		return
	}
	if !m.shouldRunWorkspaceIOAsync() {
		if err := store.MigrateFile(oldPath, newPath); err != nil {
			m.toast(i18n.T("t_codews_lh_title"), err.Error(), "warning")
		}
		return
	}
	w := m.ensureLocalHistoryWorker()
	op, np := oldPath, newPath
	w.Enqueue(func() {
		if err := store.MigrateFile(op, np); err != nil {
			m.updateUI(func() {
				if !m.quitting {
					m.toast(i18n.T("t_codews_lh_title"), err.Error(), "warning")
				}
			})
		}
	})
}

func (m *Module) currentContentWithMetaForHistory(filePath string) (content, enc, eol string, err error) {
	for _, tab := range m.codeWS.Tabs {
		if tab != nil && equalPath(tab.Path, filePath) && tab.EditBuf != nil {
			return tab.EditBuf.String(), codews.NormalizeEncoding(tab.Encoding), tab.LineEnding, nil
		}
	}
	return m.readUnopenedFileForHistory(filePath)
}

func (m *Module) readUnopenedFileForHistory(filePath string) (content, enc, eol string, err error) {
	if codews.IsRemoteSSHURI(filePath) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, rerr := m.readRemoteSSHTextFile(ctx, filePath)
		if rerr != nil {
			return "", "", "", rerr
		}
		if res.IsBinary {
			return "", res.Encoding, "LF", fmt.Errorf("binary file")
		}
		return res.Content, codews.NormalizeEncoding(res.Encoding), codews.DetectLineEnding(res.Content), nil
	}
	raw, rerr := os.ReadFile(filePath)
	if rerr != nil {
		return "", "", "", rerr
	}
	dec, detectedEnc, isBin := codews.DetectAndDecodeText(raw)
	if isBin {
		return "", detectedEnc, "LF", fmt.Errorf("binary file")
	}
	return dec, detectedEnc, codews.DetectLineEnding(dec), nil
}

func (m *Module) currentContentForHistory(filePath string) (string, error) {
	content, _, _, err := m.currentContentWithMetaForHistory(filePath)
	return content, err
}

// OpenLocalHistoryModal opens the Local History Timeline modal for filePath (covering non-Git and external files).
func (m *Module) OpenLocalHistoryModal(filePath string) {
	target := filePath
	if !codews.IsRemoteSSHURI(target) {
		target = strings.TrimSpace(target)
	}
	if target == "" {
		if tab := m.focusedCodeTab(); tab != nil && !tab.Untitled {
			target = tab.Path
		}
	}
	if target == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(target)), "untitled:") {
		return
	}
	pw := m.ensureCWSPower()
	lm := &pw.LocalHistoryModal
	lm.DiffGen++
	lm.Open = true
	lm.FilePath = target
	if codews.IsRemoteSSHURI(target) {
		lm.FileName = codews.RemoteSSHBaseName(target)
	} else {
		lm.FileName = filepath.Base(target)
	}
	lm.Split = true
	lm.CompareID = ""
	lm.ErrMsg = ""
	lm.Entries = nil
	lm.SelectedID = ""
	lm.Diff = nil
	lm.OldBuf = nil
	lm.NewBuf = nil

	store := m.ensureLocalHistoryStore()
	if store == nil {
		lm.Loading = false
		m.bumpOverlayVisibility()
		return
	}

	applyLoaded := func(entries []codews.LocalHistoryEntry, err error) {
		lm.Loading = false
		if err != nil {
			lm.ErrMsg = err.Error()
			m.modalRev.Bump()
			return
		}
		lm.Entries = entries
		if len(entries) > 0 {
			lm.SelectedID = entries[0].ID
			m.rebuildLocalHistoryDiff()
		} else {
			lm.Diff = nil
		}
		m.modalRev.Bump()
	}

	if !m.shouldRunWorkspaceIOAsync() {
		entries, err := store.ListEntries(target)
		applyLoaded(entries, err)
		m.bumpOverlayVisibility()
		return
	}

	lm.Loading = true
	m.bumpOverlayVisibility()
	m.ensureLocalHistoryWorker().Enqueue(func() {
		entries, err := store.ListEntries(target)
		m.updateUI(func() {
			if m.quitting || !lm.Open || !equalPath(lm.FilePath, target) {
				return
			}
			applyLoaded(entries, err)
		})
	})
	m.trackFeature(telemetry.CategoryWorkspace, "workspace.local_history.open", "workspace", nil)
}

func (m *Module) rebuildLocalHistoryDiff() {
	if m.cwsPower == nil {
		return
	}
	lm := &m.cwsPower.LocalHistoryModal
	store := m.ensureLocalHistoryStore()
	if store == nil || lm.SelectedID == "" {
		lm.Diff = nil
		return
	}
	lm.DiffGen++
	gen := lm.DiffGen
	filePath := lm.FilePath
	fileName := lm.FileName
	selID := lm.SelectedID
	cmpID := lm.CompareID
	split := lm.Split
	wrap := lm.Wrap
	oldTitle := m.historyEntryTitle(selID)
	var newTitle string
	if cmpID != "" && cmpID != selID {
		newTitle = m.historyEntryTitle(cmpID)
	} else {
		newTitle = i18n.T("t_codews_lh_current_version")
	}
	// 在 UI 线程抓取已打开标签缓冲快照（若有），避免后台协程读可变标签状态。
	var openBufText string
	hasOpenBuf := false
	if cmpID == "" || cmpID == selID {
		for _, tab := range m.codeWS.Tabs {
			if tab != nil && equalPath(tab.Path, filePath) && tab.EditBuf != nil {
				openBufText = tab.EditBuf.String()
				hasOpenBuf = true
				break
			}
		}
	}

	applyDiff := func(oldText, newText string, err error) {
		if err != nil {
			lm.ErrMsg = err.Error()
			lm.Diff = nil
			m.modalRev.Bump()
			return
		}
		lm.ErrMsg = ""
		lm.OldTitle = oldTitle
		lm.NewTitle = newTitle
		oldBuf := editor.NewBuffer(oldText)
		newBuf := editor.NewBuffer(newText)
		lang := resolveEditorLanguage(fileName, newText)
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
		layout := editor.DiffUnified
		if split {
			layout = editor.DiffSplit
		}
		lm.OldBuf = oldBuf
		lm.NewBuf = newBuf
		lm.Diff = &editor.DiffState{
			Old:    oldBuf,
			New:    newBuf,
			Layout: layout,
			Wrap:   wrap,
		}
		lm.DiffReadyGen++
		m.modalRev.Bump()
	}

	loadPair := func() (string, string, error) {
		oldText, err := store.ReadSnapshot(filePath, selID)
		if err != nil {
			return "", "", err
		}
		if cmpID != "" && cmpID != selID {
			nt, nerr := store.ReadSnapshot(filePath, cmpID)
			if nerr != nil {
				return "", "", nerr
			}
			return oldText, nt, nil
		}
		if hasOpenBuf {
			return oldText, openBufText, nil
		}
		cur, _, _, readErr := m.readUnopenedFileForHistory(filePath)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return "", "", readErr
		}
		return oldText, cur, nil
	}

	if !m.shouldRunWorkspaceIOAsync() {
		o, n, err := loadPair()
		applyDiff(o, n, err)
		return
	}
	m.ensureLocalHistoryWorker().Enqueue(func() {
		o, n, err := loadPair()
		m.updateUI(func() {
			if m.quitting || !lm.Open || lm.DiffGen != gen {
				return
			}
			applyDiff(o, n, err)
		})
	})
}

func (m *Module) historyEntryTitle(entryID string) string {
	if m.cwsPower == nil {
		return entryID
	}
	for _, e := range m.cwsPower.LocalHistoryModal.Entries {
		if e.ID == entryID {
			return fmt.Sprintf("%s (%s)", e.Timestamp.Local().Format("2006-01-02 15:04:05"), localizeHistoryLabel(e.Label))
		}
	}
	return entryID
}

func localizeHistoryLabel(label string) string {
	switch label {
	case "save":
		return i18n.T("t_codews_lh_lbl_save")
	case "before_save":
		return i18n.T("t_codews_lh_lbl_before_save")
	case "rename":
		return i18n.T("t_codews_lh_lbl_rename")
	case "conflict":
		return i18n.T("t_codews_lh_lbl_conflict")
	case "restore", "before_restore":
		return i18n.T("t_codews_lh_lbl_restore")
	case "manual":
		return i18n.T("t_codews_lh_lbl_manual")
	default:
		return label
	}
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RestoreLocalHistoryVersion replaces the target file's buffer (or disk/remote file) with the selected snapshot,
// after strictly recording a backup snapshot of the current content first, verifying file state, and preserving encoding/EOL (#15/#16/#19/#42).
func (m *Module) RestoreLocalHistoryVersion(filePath, entryID string) error {
	if m.isPathUnderActiveDeletion(filePath) {
		return errEditorTargetChanged
	}
	store := m.ensureLocalHistoryStore()
	if store == nil {
		return fmt.Errorf("local history unavailable")
	}
	var openTab *codeEditorTab
	for _, t := range m.codeWS.Tabs {
		if t != nil && equalPath(t.Path, filePath) {
			openTab = t
			break
		}
	}
	if openTab != nil && (openTab.ReadOnly || openTab.TruncatedPreview || openTab.Loading || openTab.Saving || openTab.EditBuf == nil) {
		return fmt.Errorf("%s", i18n.T("t_codews_readonly_toast_title"))
	}

	displayName := filepath.Base(filePath)
	if codews.IsRemoteSSHURI(filePath) {
		displayName = codews.RemoteSSHBaseName(filePath)
	}

	if openTab != nil && openTab.EditBuf != nil {
		tabRef := openTab
		oldStr := tabRef.EditBuf.String()
		rev := captureEditorRevision(tabRef)
		origEnc := tabRef.Encoding
		origEOL := tabRef.LineEnding

		applyOpenRestore := func(targetContent string, err error) error {
			if err != nil {
				return err
			}
			if tabRef.EditBuf == nil || tabRef.ReadOnly || tabRef.TruncatedPreview {
				return fmt.Errorf("%s", i18n.T("t_codews_readonly_toast_title"))
			}
			if !rev.matches(m.findWorkspaceCodeTab(filePath)) || tabRef.Saving || tabRef.Loading {
				return fmt.Errorf("file changed while preparing history restore; please retry")
			}
			curStr := tabRef.EditBuf.String()
			tabRef.EditBuf.Edit(editor.Edit{Start: 0, End: len(curStr), Text: targetContent})
			tabRef.invalidateCachedText()
			m.refreshTabMergeConflicts(tabRef)
			m.scheduleTabDiagnostics(tabRef)
			m.syncTabLSPChange(tabRef)
			m.syncTearOutWindowForTab(tabRef)
			m.editorRev.Bump()
			m.toast(i18n.T("t_codews_lh_title"), i18n.Tf("t_codews_lh_restored_toast", i18n.Args{"file": displayName}), "success")
			return nil
		}

		prepareOpen := func() (string, error) {
			targetContent, err := store.ReadSnapshot(filePath, entryID)
			if err != nil {
				return "", err
			}
			if _, _, berr := store.RecordSnapshotWithMeta(filePath, oldStr, "before_restore", origEnc, origEOL); berr != nil {
				return "", fmt.Errorf("backup before restore failed: %w", berr)
			}
			return targetContent, nil
		}

		if !m.shouldRunWorkspaceIOAsync() {
			content, err := prepareOpen()
			return applyOpenRestore(content, err)
		}
		done := m.beginEditorWrite()
		if !m.ensureLocalHistoryWorker().Enqueue(func() {
			defer done()
			content, err := prepareOpen()
			_ = m.editorUIStep(context.Background(), func() error {
				if aerr := applyOpenRestore(content, err); aerr != nil {
					m.toast(i18n.T("t_codews_lh_title"), aerr.Error(), "error")
				}
				return nil
			})
		}) {
			done()
			return context.Canceled
		}
		return nil
	}

	// 未打开文件（本地或远端 SSH）：全部通过 FIFO 历史队列串行执行；
	// 严格校验当前文件可读、非二进制、还原前快照写入成功，且写入前二次验证外部与标签状态防并发覆写（#15/#16/#19）。
	restoreUnopened := func() error {
		targetContent, err := store.ReadSnapshot(filePath, entryID)
		if err != nil {
			return err
		}
		ent, _, eerr := store.GetEntry(filePath, entryID)
		if eerr != nil {
			return eerr
		}
		targetEnc := codews.EncodingUTF8
		targetEOL := codews.DetectLineEnding(targetContent)
		if ent.Encoding != "" {
			targetEnc = codews.NormalizeEncoding(ent.Encoding)
		}
		if ent.LineEnding != "" {
			targetEOL = ent.LineEnding
		}

		var origHash string
		origExisted := false
		if codews.IsRemoteSSHURI(filePath) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			raw, _, rerr := m.readRemoteSSHRawBytes(ctx, filePath, codews.DefaultMaxEditableFileBytes)
			cancel()
			if rerr != nil {
				if !errors.Is(rerr, os.ErrNotExist) && !os.IsNotExist(rerr) {
					return fmt.Errorf("read current remote file before restore: %w", rerr)
				}
			} else {
				origExisted = true
				origHash = sha256HexBytes(raw)
				dec, detectedEnc, isBin := codews.DetectAndDecodeText(raw)
				if isBin {
					return fmt.Errorf("refusing to overwrite binary remote file via history restore")
				}
				curEOL := codews.DetectLineEnding(dec)
				if _, _, berr := store.RecordSnapshotWithMeta(filePath, dec, "before_restore", detectedEnc, curEOL); berr != nil {
					return fmt.Errorf("backup before restore failed: %w", berr)
				}
				if detectedEnc != "" {
					targetEnc = codews.NormalizeEncoding(detectedEnc)
				}
				if curEOL != "" {
					targetEOL = curEOL
				}
			}
		} else {
			raw, rerr := os.ReadFile(filePath)
			if rerr != nil {
				if !errors.Is(rerr, os.ErrNotExist) && !os.IsNotExist(rerr) {
					return fmt.Errorf("read current file before restore: %w", rerr)
				}
			} else {
				origExisted = true
				origHash = sha256HexBytes(raw)
				dec, detectedEnc, isBin := codews.DetectAndDecodeText(raw)
				if isBin {
					return fmt.Errorf("refusing to overwrite binary file via history restore")
				}
				curEOL := codews.DetectLineEnding(dec)
				if _, _, berr := store.RecordSnapshotWithMeta(filePath, dec, "before_restore", detectedEnc, curEOL); berr != nil {
					return fmt.Errorf("backup before restore failed: %w", berr)
				}
				if detectedEnc != "" {
					targetEnc = codews.NormalizeEncoding(detectedEnc)
				}
				if curEOL != "" {
					targetEOL = curEOL
				}
			}
		}

		// 若异步期间用户在编辑器中打开了该文件，中止静默写盘避免与打开的编辑缓冲区冲突（#16）。
		checkUnopened := func() error {
			if m.quittingAtomic.Load() {
				return context.Canceled
			}
			if !m.shouldRunWorkspaceIOAsync() {
				return nil
			}
			return m.editorUIStep(context.Background(), func() error {
				if m.findWorkspaceCodeTab(filePath) != nil {
					return errEditorTargetChanged
				}
				return nil
			})
		}
		if m.quittingAtomic.Load() {
			return context.Canceled
		}
		diskText := codews.ConvertLineEnding(targetContent, targetEOL)
		if codews.IsRemoteSSHURI(filePath) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			curRaw, _, cerr := m.readRemoteSSHRawBytes(ctx, filePath, codews.DefaultMaxEditableFileBytes)
			if err := checkUnopened(); err != nil {
				return err
			}
			if !origExisted {
				if !errors.Is(cerr, os.ErrNotExist) {
					return errEditorTargetChanged
				}
				return m.createRemoteHistoryTarget(ctx, filePath, diskText, targetEnc)
			}
			if origExisted {
				if cerr != nil || sha256HexBytes(curRaw) != origHash {
					return fmt.Errorf("remote file changed externally during history restore; aborted")
				}
			}
			_, _, werr := m.writeRemoteSSHTextFileWithEncoding(ctx, filePath, diskText, targetEnc)
			return werr
		}
		m.editorDisk <- struct{}{}
		defer func() { <-m.editorDisk }()
		if err := checkUnopened(); err != nil {
			return err
		}
		encoded, err := codews.EncodeTextWithEncoding(diskText, targetEnc)
		if err != nil {
			return err
		}
		if !origExisted {
			return createEditorFile(filePath, encoded)
		}
		cur, err := readEditorDisk(filePath)
		if err != nil {
			return err
		}
		if cur.info == nil || sha256HexBytes(cur.data) != origHash {
			return errEditorTargetChanged
		}
		_, err = cur.replace(encoded)
		return err
	}

	if !m.shouldRunWorkspaceIOAsync() {
		if err := restoreUnopened(); err != nil {
			return err
		}
		m.toast(i18n.T("t_codews_lh_title"), i18n.Tf("t_codews_lh_restored_toast", i18n.Args{"file": displayName}), "success")
		return nil
	}

	done := m.beginEditorWrite()
	if !m.ensureLocalHistoryWorker().Enqueue(func() {
		defer done()
		err := restoreUnopened()
		m.updateUI(func() {
			if m.quitting {
				return
			}
			if err != nil {
				m.toast(i18n.T("t_codews_lh_title"), err.Error(), "error")
				return
			}
			m.toast(i18n.T("t_codews_lh_title"), i18n.Tf("t_codews_lh_restored_toast", i18n.Args{"file": displayName}), "success")
		})
	}) {
		done()
		return context.Canceled
	}
	return nil
}

func (m *Module) saveManualLocalHistorySnapshot(filePath string) {
	store := m.ensureLocalHistoryStore()
	if store == nil {
		return
	}
	var openContent, openEnc, openEOL string
	hasOpen := false
	for _, tab := range m.codeWS.Tabs {
		if tab != nil && equalPath(tab.Path, filePath) && tab.EditBuf != nil {
			openContent = tab.EditBuf.String()
			openEnc = codews.NormalizeEncoding(tab.Encoding)
			openEOL = tab.LineEnding
			hasOpen = true
			break
		}
	}

	applyDone := func(added bool, entries []codews.LocalHistoryEntry, err error) {
		if err != nil {
			if errors.Is(err, codews.ErrLocalHistoryTooLarge) {
				m.toast(i18n.T("t_codews_lh_title"), err.Error(), "warning")
			} else {
				m.toast(i18n.T("t_codews_lh_title"), err.Error(), "error")
			}
			return
		}
		if added {
			m.toast(i18n.T("t_codews_lh_title"), i18n.T("t_codews_lh_snapshot_saved"), "success")
		} else {
			m.toast(i18n.T("t_codews_lh_title"), i18n.T("t_codews_lh_snapshot_unchanged"), "info")
		}
		if m.cwsPower != nil && m.cwsPower.LocalHistoryModal.Open && equalPath(m.cwsPower.LocalHistoryModal.FilePath, filePath) {
			m.cwsPower.LocalHistoryModal.Entries = entries
			if len(entries) > 0 && m.cwsPower.LocalHistoryModal.SelectedID == "" {
				m.cwsPower.LocalHistoryModal.SelectedID = entries[0].ID
			}
			m.rebuildLocalHistoryDiff()
			m.modalRev.Bump()
		}
	}

	run := func() (bool, []codews.LocalHistoryEntry, error) {
		cur, enc, eol := openContent, openEnc, openEOL
		if !hasOpen {
			var rerr error
			cur, enc, eol, rerr = m.readUnopenedFileForHistory(filePath)
			if rerr != nil {
				return false, nil, rerr
			}
		}
		_, added, err := store.RecordSnapshotWithMeta(filePath, cur, "manual", enc, eol)
		if err != nil {
			return false, nil, err
		}
		entries, _ := store.ListEntries(filePath)
		return added, entries, nil
	}

	if !m.shouldRunWorkspaceIOAsync() {
		added, entries, err := run()
		applyDone(added, entries, err)
		return
	}
	m.ensureLocalHistoryWorker().Enqueue(func() {
		added, entries, err := run()
		m.updateUI(func() {
			if !m.quitting {
				applyDone(added, entries, err)
			}
		})
	})
}

func (m *Module) renderLocalHistoryModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.cwsPower != nil && m.cwsPower.LocalHistoryModal.Open
	}, func() {
		ui.Overlay(func() {
			lm := &m.cwsPower.LocalHistoryModal
			c := ui.Current()
			back := ui.Box().Key("cws-lh-back").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(p.Backdrop), style.ZIndex(45), uikit.BackdropMotion,
			)
			back.OnClick(uikit.Action(func() {
				lm.Open = false
				m.bumpOverlayVisibility()
			}))

			winSz := c.Size().Peek()
			modalW := float32(1040)
			modalH := float32(640)
			if winSz.Width > 0 {
				modalW = min(max(float32(720), winSz.Width*0.84), float32(1320))
			}
			if winSz.Height > 0 {
				safeTop := uikit.OverlaySafeTop(c)
				modalH = min(max(float32(420), (winSz.Height-safeTop-24)*0.84), float32(820))
			}

			ui.Box().Key("cws-lh-wrap").Style(
				style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(0),
				style.Padding(10, 14), style.Align(style.Center), style.Justify(style.Center),
				style.ZIndex(46), uikit.ModalMotion,
			).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cws-lh-panel").Selectable().Style(
					style.Width(modalW), style.MaxWidth(style.Percent(100)),
					style.Height(modalH), style.MaxHeight(style.Percent(100)),
					style.Overflow(style.Clip),
				).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_lh_title"))
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {
					ui.DynamicOn(func() struct {
						sel          string
						cmp          string
						split        bool
						wrap         bool
						count        int
						loading      bool
						diffReadyGen uint64
						hasDiff      bool
						errMsg       string
						filePath     string
						locale       string
					} {
						m.modalRev.Track()
						return struct {
							sel          string
							cmp          string
							split        bool
							wrap         bool
							count        int
							loading      bool
							diffReadyGen uint64
							hasDiff      bool
							errMsg       string
							filePath     string
							locale       string
						}{
							sel:          lm.SelectedID,
							cmp:          lm.CompareID,
							split:        lm.Split,
							wrap:         lm.Wrap,
							count:        len(lm.Entries),
							loading:      lm.Loading,
							diffReadyGen: lm.DiffReadyGen,
							hasDiff:      lm.Diff != nil,
							errMsg:       lm.ErrMsg,
							filePath:     lm.FilePath,
							locale:       i18n.Active(),
						}
					}, func(lk struct {
						sel          string
						cmp          string
						split        bool
						wrap         bool
						count        int
						loading      bool
						diffReadyGen uint64
						hasDiff      bool
						errMsg       string
						filePath     string
						locale       string
					}) {
						// Header toolbar
						ui.Row().Unselectable().Style(
							style.MinHeight(44), style.NoShrink(true), style.Padding(6, 14), style.Gap(8),
							style.Align(style.Center), style.Background(p.Card),
							style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
						).Children(func() {
							ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
							ui.Text(i18n.T("t_codews_lh_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.NoShrink(true))
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, lm.FileName)
							uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%d", lk.count))
							ui.Spacer()
							uikit.RenderPillButton(p, "cws-lh-snap", uikit.IconSave, i18n.T("t_codews_lh_save_snapshot"), false, func() {
								m.saveManualLocalHistorySnapshot(lm.FilePath)
							})
							uikit.RenderToggleChip(p, "cws-lh-split", i18n.T("t_codews_ext_diff_split"), lk.split, func() {
								lm.Split = !lm.Split
								m.rebuildLocalHistoryDiff()
								m.modalRev.Bump()
							})
							uikit.RenderToggleChip(p, "cws-lh-wrap", i18n.T("t_agents_raw_soft_wrap"), lk.wrap, func() {
								lm.Wrap = !lm.Wrap
								m.rebuildLocalHistoryDiff()
								m.modalRev.Bump()
							})
							if lk.sel != "" {
								uikit.RenderPrimaryAction(p, "cws-lh-restore", uikit.IconRefresh, i18n.T("t_codews_lh_restore"), func() {
									if err := m.RestoreLocalHistoryVersion(lm.FilePath, lk.sel); err != nil {
										m.toast(i18n.T("t_codews_lh_title"), err.Error(), "error")
										return
									}
									lm.Open = false
									m.bumpOverlayVisibility()
								})
							}
							if lk.count > 0 {
								uikit.RenderPillButton(p, "cws-lh-clear", uikit.IconTrash, i18n.T("t_codews_lh_clear_file"), false, func() {
									fp := lm.FilePath
									m.confirm(host.ConfirmSpec{
										Title:        i18n.T("t_codews_lh_clear_file"),
										Message:      i18n.Tf("t_codews_lh_clear_confirm", i18n.Args{"file": lm.FileName}),
										ConfirmLabel: i18n.T("t_common_delete"),
										Danger:       true,
										OnConfirm: func() {
											applyCleared := func(cerr error) {
												if cerr != nil {
													m.toast(i18n.T("t_codews_lh_title"), cerr.Error(), "error")
													return
												}
												if equalPath(lm.FilePath, fp) {
													lm.Entries = nil
													lm.SelectedID = ""
													lm.CompareID = ""
													lm.Diff = nil
													lm.DiffReadyGen++
													m.modalRev.Bump()
												}
											}
											if st := m.ensureLocalHistoryStore(); st != nil {
												if !m.shouldRunWorkspaceIOAsync() {
													applyCleared(st.ClearFile(fp))
												} else {
													m.ensureLocalHistoryWorker().Enqueue(func() {
														cerr := st.ClearFile(fp)
														m.updateUI(func() {
															if !m.quitting {
																applyCleared(cerr)
															}
														})
													})
												}
											}
										},
									})
								})
							}
							uikit.RenderIconButton(p, "cws-lh-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								lm.Open = false
								m.bumpOverlayVisibility()
							})
						})

						// Main split body: Left version timeline | Right side-by-side GPU diff
						ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
							// Left list
							ui.Column().Style(
								style.Width(276), style.NoShrink(true), style.Height(style.Fill),
								style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.BorderWidth(0, 1, 0, 0),
							).Children(func() {
								ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
									ui.Column().Style(style.Padding(8), style.Gap(5)).Children(func() {
										if lk.loading {
											ui.Text(i18n.T("t_common_loading")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
											return
										}
										if len(lm.Entries) == 0 {
											ui.Column().Style(style.Padding(20, 10), style.Align(style.Center), style.Gap(6)).Children(func() {
												ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(20, 20), style.TextColor(p.TextMuted))
												ui.Text(i18n.T("t_codews_lh_empty")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
											})
											return
										}
										for i, ent := range lm.Entries {
											eCopy := ent
											isSel := eCopy.ID == lk.sel
											isCmp := eCopy.ID == lk.cmp
											bg := p.Card
											bdr := p.Divider
											if isSel {
												bg = p.AccentSoft
												bdr = p.AccentBorder
											} else if isCmp {
												bg = p.WarningSoft
												bdr = p.Warning
											}
											card := ui.Column().Key(fmt.Sprintf("cws-lh-item-%d-%s", i, eCopy.ID)).Style(
												style.Width(style.Fill), style.Padding(7, 9), style.Radius(7), style.Gap(4),
												style.Background(bg), style.BorderWidth(1), style.BorderColor(bdr),
												style.Hover(style.Background(p.CardHover)),
											)
											card.Children(func() {
												selBtn := ui.ButtonBase().Key("cws-lh-pick-"+eCopy.ID).Style(
													style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Start), style.Gap(6),
													style.Cursor(style.CursorPointer),
												).Label(eCopy.Timestamp.Local().Format("01-02 15:04:05"))
												selBtn.Children(func() {
													uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, localizeHistoryLabel(eCopy.Label))
													ui.Text(eCopy.Timestamp.Local().Format("01-02 15:04:05")).Style(
														style.FontSize(p.FS(11)), style.FontFeatures("tnum"),
														style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true),
													)
													ui.Text(uikit.FormatBytes(eCopy.SizeBytes)).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted), style.NoShrink(true))
												})
												selBtn.OnClick(uikit.Action(func() {
													lm.SelectedID = eCopy.ID
													if lm.CompareID == eCopy.ID {
														lm.CompareID = ""
													}
													m.rebuildLocalHistoryDiff()
													m.modalRev.Bump()
												}))
												if eCopy.Preview != "" {
													ui.Text(eCopy.Preview).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
												}
												ui.Row().Unselectable().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
													if !isSel {
														cmpLbl := i18n.T("t_codews_lh_compare_btn")
														if isCmp {
															cmpLbl = i18n.T("t_codews_lh_comparing")
														}
														uikit.RenderToggleChip(p, "cws-lh-cmp-"+eCopy.ID, cmpLbl, isCmp, func() {
															if lm.CompareID == eCopy.ID {
																lm.CompareID = ""
															} else {
																lm.CompareID = eCopy.ID
															}
															m.rebuildLocalHistoryDiff()
															m.modalRev.Bump()
														})
													}
													ui.Spacer()
													uikit.RenderIconButton(p, "cws-lh-del-"+eCopy.ID, uikit.IconTrash, i18n.T("t_common_delete"), false, func() {
														fp := lm.FilePath
														delID := eCopy.ID
														applyDeleted := func(entries []codews.LocalHistoryEntry, derr error) {
															if derr != nil {
																m.toast(i18n.T("t_codews_lh_title"), derr.Error(), "error")
																return
															}
															if !equalPath(lm.FilePath, fp) {
																return
															}
															lm.Entries = entries
															if lm.SelectedID == delID {
																if len(entries) > 0 {
																	lm.SelectedID = entries[0].ID
																} else {
																	lm.SelectedID = ""
																}
															}
															if lm.CompareID == delID {
																lm.CompareID = ""
															}
															m.rebuildLocalHistoryDiff()
															m.modalRev.Bump()
														}
														if st := m.ensureLocalHistoryStore(); st != nil {
															if !m.shouldRunWorkspaceIOAsync() {
																derr := st.DeleteEntry(fp, delID)
																entries, _ := st.ListEntries(fp)
																applyDeleted(entries, derr)
															} else {
																m.ensureLocalHistoryWorker().Enqueue(func() {
																	derr := st.DeleteEntry(fp, delID)
																	entries, _ := st.ListEntries(fp)
																	m.updateUI(func() {
																		if !m.quitting {
																			applyDeleted(entries, derr)
																		}
																	})
																})
															}
														}
													})
												})
											})
										}
									})
								})
							})

							// Right diff viewer
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Background(p.Canvas)).Children(func() {
								if lk.errMsg != "" {
									ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24)).Children(func() {
										ui.Text(lk.errMsg).Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger))
									})
									return
								}
								if lm.Diff == nil {
									ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(8)).Children(func() {
										ui.Text(i18n.T("t_codews_lh_select_hint")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
									})
									return
								}
								ui.Row().Unselectable().Style(
									style.Height(28), style.NoShrink(true), style.Padding(0, 12), style.Gap(8),
									style.Align(style.Center), style.Background(p.SurfaceSub),
									style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0),
								).Children(func() {
									ui.Text(lm.OldTitle).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
									ui.Text("→").Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
									ui.Text(lm.NewTitle).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.Grow(1), style.SingleLine(true))
								})
								uikit.RenderDiffWithMinimap(lm.Diff, p, uikit.DiffMinimapOptions{
									Key:        fmt.Sprintf("cws-lh-diff-%s-%s-%v-%d", lk.sel, lk.cmp, lk.split, lk.diffReadyGen),
									FontOffset: -0.5,
								})
							})
						})
					})
				})
			})
		})
	})
}

var _ = time.Now
