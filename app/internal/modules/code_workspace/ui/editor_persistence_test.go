package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui/editor"
)

func editorTestFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func expectEditorFile(t *testing.T, path, want string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != want {
		t.Fatalf("%s: got %q (%v), want %q", filepath.Base(path), raw, err, want)
	}
}

func TestRemoteSSHDistinctWhitespaceTabsAndCorruptMount(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	local := filepath.Join(t.TempDir(), "damaged.deck_ws.json")
	m.codeWS.ActiveFileCorrupt = true
	m.codeWS.ActiveCorruptPath = local
	m.codeWS.Data.ActiveWorkspaceFile = local
	count := len(m.codeWS.Data.Folders)
	if err := m.MountRemoteSSHFolder("host", "/project ", "remote"); err == nil || len(m.codeWS.Data.Folders) != count {
		t.Fatal("corrupt workspace accepted a remote folder")
	}
	m.codeWS.Data.ActiveWorkspaceFile = ""
	m.codeWS.ActiveFileCorrupt = false
	a := &codeEditorTab{Path: codews.BuildRemoteSSHURI("host", "/project/src.go"), EditBuf: editor.NewBuffer("plain")}
	b := &codeEditorTab{Path: codews.BuildRemoteSSHURI("host", "/project/src.go "), EditBuf: editor.NewBuffer("space")}
	m.codeWS.Tabs = []*codeEditorTab{a, b}
	m.codeWS.ActiveTabPath = a.Path
	if canonicalTabPathKey(a.Path) == canonicalTabPathKey(b.Path) || m.findWorkspaceCodeTab(b.Path) != b {
		t.Fatal("collapsed remote path names")
	}
	m.openWorkspaceFilePreview(b.Path)
	if m.activeCodeTab() != b || len(m.codeWS.tabMRU) == 0 || m.codeWS.tabMRU[0] != b.Path {
		t.Fatal("selected the wrong remote tab")
	}
	m.codeWS.Data.SplitEditorMode = "horizontal"
	m.codeWS.Data.SecondaryFilePath = b.Path
	m.codeWS.ActiveTabPath = a.Path
	if m.secondarySplitTab() != b {
		t.Fatal("selected wrong secondary remote tab")
	}
}

func TestEditorHistoryDiffReadError(t *testing.T) {
	m, _ := newTestCodeWSModule(t, false)
	path := t.TempDir()
	store := m.ensureLocalHistoryStore()
	e, _, err := store.RecordSnapshotWithMeta(path, "old", "manual", "utf-8", "LF")
	if err != nil {
		t.Fatal(err)
	}
	lm := &m.ensureCWSPower().LocalHistoryModal
	lm.Open = true
	lm.FilePath = path
	lm.SelectedID = e.ID
	m.rebuildLocalHistoryDiff()
	if lm.ErrMsg == "" || lm.Diff != nil {
		t.Fatal("read failure shown as an empty current file")
	}
}

func editorTestUI(t *testing.T, m *Module) chan func() {
	t.Helper()
	queue := make(chan func(), 128)
	m.uiUpdateHook = func(fn func()) { queue <- fn }
	return queue
}

func editorNextUpdate(t *testing.T, queue chan func()) func() {
	t.Helper()
	select {
	case fn := <-queue:
		return fn
	case <-time.After(5 * time.Second):
		t.Fatal("desktop update timed out")
		return nil
	}
}

func editorDrainUntil(t *testing.T, queue chan func(), done func() bool) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for !done() {
		select {
		case fn := <-queue:
			fn()
		case <-timer.C:
			t.Fatal("desktop operation did not finish")
		}
	}
}

func TestEditorSaveAsConcurrentDestination(t *testing.T) {
	for _, mode := range []string{"dirty", "save", "reload", "reopen"} {
		t.Run(mode, func(t *testing.T) {
			m, h := newTestCodeWSModule(t, false)
			dir := t.TempDir()
			src := editorTestFile(t, dir, "src.txt", "src")
			dst := editorTestFile(t, dir, "dst.txt", "dst")
			bak := editorTestFile(t, dir, "dst.txt.bak", "keep")
			m.openWorkspaceFile(src)
			a := m.activeCodeTab()
			a.EditBuf.Set("source edits")
			m.openWorkspaceFile(dst)
			b := m.activeCodeTab()
			a.closeAfterSave = true
			queue := editorTestUI(t, m)
			toasts := len(h.toasts)
			if err := m.saveCodeTabAsAsync(a, dst, false); err != nil {
				t.Fatal(err)
			}
			editorNextUpdate(t, queue)()
			commit := editorNextUpdate(t, queue)
			expectEditorFile(t, dst, "source edits")
			if block := m.BeforeQuit(false); block == nil || !block.WaitOnly {
				t.Fatal("in-flight write must block quit")
			}
			wantText, wantDisk := "target edits", "dst"
			switch mode {
			case "save", "dirty":
				b.EditBuf.Set(wantText)
				b.invalidateCachedText()
				if mode == "save" {
					m.saveCodeTab(b, false)
					wantDisk = wantText
				}
			case "reload":
				b.EditBuf = editor.NewBuffer(wantText)
			case "reopen":
				m.closeCodeTabForce(dst)
				b = &codeEditorTab{Path: dst, Name: "dst.txt", EditBuf: editor.NewBuffer(wantText)}
				m.codeWS.Tabs = append(m.codeWS.Tabs, b)
			}
			commit()
			editorDrainUntil(t, queue, func() bool { return !a.Saving && !b.Saving })
			m.codeWS.activeSaveWG.Wait()
			if a.closeAfterSave || m.findWorkspaceCodeTab(src) != a || a.EditBuf.String() != "source edits" || m.findWorkspaceCodeTab(dst) != b || b.EditBuf.String() != wantText || b.ExternalChanged {
				t.Fatalf("lost a concurrent edit or offered a stale external reload in %s", mode)
			}
			if len(h.toasts) <= toasts {
				t.Fatal("missing retry warning")
			}
			expectEditorFile(t, src, "src")
			expectEditorFile(t, dst, wantDisk)
			if mode != "save" {
				expectEditorFile(t, bak, "keep")
			}
		})
	}
}

func TestEditorSaveConfirmationAndQuitIdentity(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	dir := t.TempDir()
	src := editorTestFile(t, dir, "source.txt", "old")
	dst := editorTestFile(t, dir, "target.txt", "target")
	m.openWorkspaceFile(src)
	a := m.activeCodeTab()
	a.EditBuf.Set("new")
	m.openWorkspaceFile(dst)
	b := m.activeCodeTab()
	b.ReadOnly = true
	if err := m.SaveCodeTabAsToPathOpts(a, dst, true); err == nil {
		t.Fatal("read-only destination was replaced")
	}
	b.ReadOnly = false
	b.EditBuf.Set("dirty")
	a.closeAfterSave = true
	m.confirmSaveAsOverwrite(a, b, dst)
	h.confirms[len(h.confirms)-1].OnCancel()
	if a.closeAfterSave {
		t.Fatal("canceled confirmation kept :wq armed")
	}
	m.confirmSaveAsOverwrite(a, b, dst)
	b.EditBuf.Set("later")
	h.confirms[len(h.confirms)-1].OnConfirm()
	if m.findWorkspaceCodeTab(src) != a || m.findWorkspaceCodeTab(dst) != b || b.EditBuf.String() != "later" {
		t.Fatal("late confirmation overwrote newer edits")
	}
	expectEditorFile(t, dst, "target")
	a.ReadOnly = true
	m.executeVimExCommand(a, a.State, codews.VimExCommand{Kind: "save_quit"})
	if a.closeAfterSave {
		t.Fatal("read-only :wq kept close intent")
	}
	a.ReadOnly = false
	queue := editorTestUI(t, m)
	m.executeVimExCommand(a, a.State, codews.VimExCommand{Kind: "save_quit"})
	late := editorNextUpdate(t, queue)
	m.closeCodeTabForce(src)
	reopened := &codeEditorTab{Path: src, Name: "source.txt", EditBuf: editor.NewBuffer("other buffer")}
	m.codeWS.Tabs = append(m.codeWS.Tabs, reopened)
	late()
	if m.findWorkspaceCodeTab(src) != reopened || reopened.EditBuf.String() != "other buffer" {
		t.Fatal("delayed :wq closed another buffer")
	}
	expectEditorFile(t, src, "new")
}

func TestEditorHistoryIdentityAndShutdown(t *testing.T) {
	for _, mode := range []string{"path", "buffer", "shutdown", "created"} {
		t.Run(mode, func(t *testing.T) {
			m, _ := newTestCodeWSModule(t, false)
			dir := t.TempDir()
			path := filepath.Join(dir, "history.txt")
			store := m.ensureLocalHistoryStore()
			entry, _, err := store.RecordSnapshotWithMeta(path, "old", "manual", "utf-8", "LF")
			if err != nil {
				t.Fatal(err)
			}
			var tab *codeEditorTab
			if mode == "path" || mode == "buffer" {
				editorTestFile(t, dir, "history.txt", "current")
				m.openWorkspaceFile(path)
				tab = m.activeCodeTab()
			}
			queue := editorTestUI(t, m)
			if err = m.RestoreLocalHistoryVersion(path, entry.ID); err != nil {
				t.Fatal(err)
			}
			step := editorNextUpdate(t, queue)
			switch mode {
			case "path":
				tab.Path = filepath.Join(dir, "new.txt")
			case "buffer":
				tab.EditBuf = editor.NewBuffer("current")
			case "created":
				editorTestFile(t, dir, "history.txt", "created meanwhile")
			case "shutdown":
				if err = m.Shutdown(context.Background()); err != nil {
					t.Fatal(err)
				}
				if w := m.ensureLocalHistoryWorker(); w != nil || !errors.Is(w.DoSync(func() error { return nil }), context.Canceled) {
					t.Fatal("history queue reopened after shutdown")
				}
			}
			step()
			m.codeWS.activeSaveWG.Wait()
			if tab != nil && tab.EditBuf.String() != "current" {
				t.Fatal("history restored onto a different buffer")
			}
			if mode == "created" {
				expectEditorFile(t, path, "created meanwhile")
			}
			if mode == "shutdown" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("late restore after shutdown: %v", err)
				}
			}
		})
	}
}
