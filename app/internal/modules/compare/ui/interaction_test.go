package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type interactionHost struct {
	*stubCompareHost
	updates chan func()
	pending host.ConfirmSpec
}

func (h *interactionHost) UpdateUI(f func())          { h.updates <- f }
func (h *interactionHost) Confirm(c host.ConfirmSpec) { h.pending = c }
func setupComparison(t *testing.T, locale string, w, h float32) (*Module, *interactionHost, *ui.Tester) {
	t.Helper()
	ui.TakeTurn(t)
	original := i18n.Active()
	i18n.SetActive(locale)
	t.Cleanup(func() { i18n.SetActive(original) })
	stub := &interactionHost{stubCompareHost: newStubCompareHost(t, false), updates: make(chan func(), 256)}
	m := New()
	m.host = stub
	m.ensureState()
	p := uikit.PaletteForOptions("obsidian", true, 100)
	tt := ui.NewTester(func() { m.Render(p); m.renderCompareModal(p) }, w, h)
	t.Cleanup(func() { m.Shutdown(t.Context()); tt.Close() })
	tt.Frame()
	return m, stub, tt
}

func (h *interactionHost) drain(t *testing.T, tt *ui.Tester, done func() bool) {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for !done() {
		select {
		case f := <-h.updates:
			f()
			tt.Frame()
		case <-timer.C:
			t.Fatal("UI task did not finish")
		}
	}
	tt.Advance(250 * time.Millisecond)
}

func TestCompareStudioDropAndRefresh(t *testing.T) {
	m, h, tt := setupComparison(t, "zh-Hans", 1080, 680)
	l, r := t.TempDir(), t.TempDir()
	for _, dir := range []string{l, r} {
		if err := os.Mkdir(filepath.Join(dir, "sub"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "sub", "file.txt"), []byte(dir), 0644); err != nil {
			t.Fatal(err)
		}
	}
	tab := m.openNewTab(compare.SessionFolder, "", "", "", "")
	tt.Advance(300 * time.Millisecond)
	drop := func(k, p string) {
		rect, ok := tt.Find(i18n.T(k))
		if !ok {
			t.Fatalf("no drop zone %s %v", k, tt.Texts())
		}
		if !tt.DropFiles(rect.Center(), p) {
			t.Fatal("unhandled drop")
		}
		tt.Advance(200 * time.Millisecond)
	}
	drop("t_compare_pane_left_title", l)
	if tab.leftSig().Peek() != l || tab.RightPath != "" {
		t.Fatalf("unexpected left drop: %s %s", tab.LeftPath, tab.RightPath)
	}
	drop("t_compare_pane_right_title", r)
	if tab.rightSig().Peek() != r || !tab.Loading || !tt.HasText(i18n.T("t_compare_status_running")) {
		t.Fatalf("loading not visible %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tab.Loading {
		t.Fatal("escape failed")
	}
	if err := tt.Click(i18n.T("t_compare_btn_compare")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tab.Loading {
		t.Fatal("button did not start comparison")
	}
	gotProgress := false
	h.drain(t, tt, func() bool {
		if tab.Loading && tab.LoadingStage == "scanning" && tab.LoadingLeft > 0 {
			gotProgress = true
			if strings.Contains(tab.LoadingDetail, "{") || !strings.Contains(tab.LoadingDetail, "2") {
				t.Fatal(tab.LoadingDetail)
			}
		}
		return !tab.Loading
	})
	if !gotProgress || tab.FolderResult == nil || !tt.HasText("file.txt") {
		t.Fatalf("no results %v %s %v", gotProgress, tab.ErrorMsg, tt.Texts())
	}
	for _, open := range []bool{false, true, false, true} {
		if err := tt.Click("sub"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(200 * time.Millisecond)
		if tt.HasExactText("file.txt") != open {
			t.Fatalf("expand %v: %v", open, tt.Texts())
		}
	}
	m.setFolderExpandAll(tab, false)
	tt.Frame()
	m.setFolderExpandAll(tab, true)
	tt.Frame()
	if !tt.HasExactText("file.txt") {
		t.Fatal("expand all did not restore children")
	}
	if err := tt.Click("file.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(selectedFolderPaths(tab)) != 1 {
		t.Fatal("selection failed")
	}
	tab.FolderLastClickAt = time.Time{}
	if err := tt.Click("file.txt"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(selectedFolderPaths(tab)) != 0 || tt.HasExactText(i18n.T("t_compare_act_batch_rename")) {
		t.Fatal("stale actions after deselection")
	}
	tab.setRightPath(filepath.Join(r, "missing"))
	if m.canWrite(tab) {
		t.Fatal("stale target enabled")
	}
	m.runTabCompare(tab)
	h.drain(t, tt, func() bool { return !tab.Loading })
	if tab.ErrorMsg == "" || tab.FolderResult != nil || m.canWrite(tab) {
		t.Fatal("previous result survived failure")
	}
	if len(tt.Untracked()) != 0 {
		t.Fatal(tt.Untracked())
	}
}

func TestCompareStudioSaveAndQuit(t *testing.T) {
	m, h, tt := setupComparison(t, "zh-Hans", 1080, 680)
	dir := t.TempDir()
	file := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(file, []byte("old\r\n"), 0644); err != nil {
		t.Fatal(err)
	}
	tab := m.openNewTab(compare.SessionText, "", file, "", "")
	m.runTabCompare(tab)
	h.drain(t, tt, func() bool { return !tab.Loading })
	if tab.TextDiff == nil {
		t.Fatal(tab.ErrorMsg)
	}
	if err := tt.Click(i18n.T("t_compare_mode_live_editor")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tab.rightEd == nil || tab.leftEd == nil {
		t.Fatal("both editor buffers required")
	}
	tab.rightEd.Buffer.Edit(editor.Edit{Start: 0, End: 3, Text: "new"})
	if !tab.dirty() {
		t.Fatal("lost live edit")
	}
	m.closeTab(tab.ID)
	if h.pending.OnConfirm == nil || m.activeTab() != tab {
		t.Fatal("closed dirty tab")
	}
	m.handleSideFileDrop(tab, "right", []string{filepath.Join(dir, "next")})
	if tab.RightPath != file || !tab.dirty() {
		t.Fatal("drop replaced unsaved edits")
	}
	blocker := m.BeforeQuit(false)
	if blocker == nil || blocker.RetrySave == nil || blocker.RetrySave() == nil {
		t.Fatal("retry bypassed unsaved edits")
	}
	h.drain(t, tt, func() bool { return !tab.Loading })
	if b, _ := os.ReadFile(file); string(b) != "new\r\n" || tab.dirty() {
		t.Fatalf("retry %q dirty=%v err=%s", b, tab.dirty(), tab.ErrorMsg)
	}
	tab.rightEd.Buffer.Edit(editor.Edit{Start: 0, End: 3, Text: "key"})
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Frame()
	h.drain(t, tt, func() bool { return !tab.Loading })
	if b, _ := os.ReadFile(file); string(b) != "key\r\n" || tab.dirty() {
		t.Fatalf("saved %q dirty=%v err=%s", b, tab.dirty(), tab.ErrorMsg)
	}
	waiting := make(chan struct{})
	m.runWrite(tab, func(ctx context.Context, _ progressFn) error { <-ctx.Done(); <-waiting; return ctx.Err() }, nil)
	m.cancelTabCompare(tab)
	if b := m.BeforeQuit(false); b == nil || !b.WaitOnly || !tab.Loading {
		close(waiting)
		t.Fatal("in-flight cancellation did not block quit")
	}
	close(waiting)
	h.drain(t, tt, func() bool { return !tab.Loading })
	if tab.SyncRunning || tab.StatusMsg != i18n.T("t_compare_status_cancelled") {
		t.Fatal("operation did not stop")
	}
}

func TestCompareStudioMergeEdits(t *testing.T) {
	m, _, tt := setupComparison(t, "zh-Hans", 1080, 680)
	tab := m.openNewTab(compare.SessionTextMerge, "", "", "", "")
	tab.TextMerge = compare.MergeText3Way("top\nleft\nend\n", "top\nbase\nend\n", "top\nright\nend\n", tab.TextRules)
	tab.OutputText = tab.TextMerge.BuildOutput()
	tab.syncMergeOutputBuffer()
	tab.accepted = tab.input()
	m.contentRev.Bump()
	tt.Frame()
	tab.MergeOutEdState.Buffer.Edit(editor.Edit{Start: 0, End: 3, Text: "manual"})
	m.resolveAllConflicts(tab, compare.ChoiceRight)
	if got := bufferText(tab.MergeOutEdState.Buffer); got != "manual\nright\nend\n" {
		t.Fatalf("manual edit lost: %q", got)
	}
	m.handleSideFileDrop(tab, "output", []string{"new.txt"})
	if tab.OutputPath != "new.txt" || !tab.dirty() || tab.Loading {
		t.Fatal("changing output caused refresh")
	}
}

func TestCompareStudioSyncOverrideAndConfirmation(t *testing.T) {
	m, h, tt := setupComparison(t, "zh-Hans", 1080, 680)
	l, r := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(l, "left.txt"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	tab := m.openNewTab(compare.SessionFolderSync, l, r, "", "")
	m.runTabCompare(tab)
	h.drain(t, tt, func() bool { return !tab.Loading })
	if tab.SyncPlan == nil || len(tab.SyncPlan.Items) != 1 {
		t.Fatal(tab.ErrorMsg)
	}
	it := tab.SyncPlan.Items[0]
	if err := tt.Click(syncActionLabel(it.Action)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if it.Action != compare.SyncDeleteLeft || !tt.HasExactText(syncActionLabel(compare.SyncDeleteLeft)) || tt.HasExactText(syncActionLabel(compare.SyncCopyToRight)) {
		t.Fatalf("stale sync preview: %s %v", it.Action, tt.Texts())
	}
	m.confirmAndRunSync(tab)
	if h.pending.OnConfirm == nil || !h.pending.Danger || !strings.Contains(h.pending.Message, "1") {
		t.Fatal("missing destructive confirmation")
	}
	tab.viewVersion++
	h.pending.OnConfirm()
	if tab.SyncRunning {
		t.Fatal("stale confirmation allowed")
	}
	tab.RightPath = ""
	m.runTabCompare(tab)
	tt.Frame()
	if tab.SyncPlan != nil || tab.Loading || tab.ErrorMsg == "" {
		t.Fatal("empty sync destination accepted")
	}
}

func TestCompareStudioPresetAndScripts(t *testing.T) {
	m, h, tt := setupComparison(t, "zh-Hans", 1080, 680)
	m.openScriptModal()
	tt.Advance(300 * time.Millisecond)
	scripts := m.st.Store.SavedScripts
	if err := tt.Click(scripts[1].Name); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	md := &m.st.Modal
	if md.scriptSig == nil || md.scriptSig.Peek() != scripts[1].Content {
		t.Fatal("preset not mirrored")
	}
	if err := tt.Click(scripts[0].Name); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if md.scriptSig.Peek() != scripts[0].Content {
		t.Fatal("stale mirror preset")
	}
	m.runScriptFromModal()
	if h.pending.OnConfirm == nil || md.ScriptRunning || md.Open {
		t.Fatal("script did not wait for confirmation")
	}
	h.pending.OnCancel()
	tt.Frame()
	if !md.Open || md.ScriptRunning {
		t.Fatal("cancel ran script")
	}
}

func TestCompareStudioEditorGuardsAndDemo(t *testing.T) {
	m, h, tt := setupComparison(t, "zh-Hans", 1080, 680)
	tab := m.openNewTab(compare.SessionHex, "a.png", "b.png", "", "")
	if tab.autoKind {
		t.Fatal("explicit mode was not preserved")
	}
	tab.DirtyLeft = true
	m.handleSideFileDrop(tab, "left", []string{"a.png"})
	if h.pending.OnConfirm != nil || !tab.DirtyLeft {
		t.Fatal("same path prompted discard")
	}
	h.demo = true
	savePath := filepath.Join(t.TempDir(), "demo.txt")
	tab.RightPath = savePath
	tab.accepted = tab.input()
	tab.RightBytes = []byte("unexpected")
	tab.HexResult = compare.CompareHex(nil, tab.RightBytes, tab.HexRules)
	m.saveHexSide(tab, false)
	if _, err := os.Stat(savePath); !os.IsNotExist(err) || tab.SyncRunning {
		t.Fatal("demo write")
	}
	tt.Frame()
}

func TestCompareStudioLanguageAndNarrowWindow(t *testing.T) {
	m, _, tt := setupComparison(t, "zh-Hans", 840, 600)
	tab := m.openNewTab(compare.SessionFolder, "", "", "", "")
	for _, lang := range []string{"zh-Hans", "zh-Hant", "en", "de", "fr", "it", "es", "pt-BR", "ru", "pl", "tr", "ja", "ko", "vi", "id", "ar"} {
		i18n.SetActive(lang)
		newTab := m.openNewTab(compare.SessionFolder, "", "", "", "")
		m.closeTab(tab.ID)
		tab = newTab
		tt.Advance(250 * time.Millisecond)
		label := i18n.T("t_compare_btn_compare")
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.X+r.W > 841 || r.X < 0 {
			t.Errorf("%s compare button %q out of bounds %v", lang, label, r)
		}
		for _, key := range []string{"t_compare_pane_left_title", "t_compare_pane_right_title"} {
			area, ok := tt.Find(i18n.T(key))
			if !ok || area.W <= 0 || area.Y+area.H > 601 || area.X < 0 || area.X+area.W > 841 {
				t.Errorf("%s %s out of bounds %v", lang, key, area)
			}
		}
		s := i18n.Tf("t_compare_progress_scanning", i18n.Args{"left": 13, "right": 37})
		if !strings.Contains(s, "13") || !strings.Contains(s, "37") || strings.Contains(s, "{") {
			t.Fatalf("%s progress %s", lang, s)
		}
	}
	if len(tt.Untracked()) != 0 {
		t.Fatal(tt.Untracked())
	}
}

func TestCompareStudioRejectExternallyChangedFile(t *testing.T) {
	m, h, tt := setupComparison(t, "en", 1100, 700)
	fn := filepath.Join(t.TempDir(), "test.txt")
	if err := os.WriteFile(fn, []byte("one"), 0644); err != nil {
		t.Fatal(err)
	}
	tab := m.openNewTab(compare.SessionText, "", fn, "", "")
	m.runTabCompare(tab)
	h.drain(t, tt, func() bool { return !tab.Loading })
	tab.RightText = "new"
	tab.recomputeTextDiff()
	tab.DirtyRight = true
	if err := os.WriteFile(fn, []byte("two"), 0644); err != nil {
		t.Fatal(err)
	}
	m.saveTextSide(tab, false)
	h.drain(t, tt, func() bool { return !tab.Loading })
	if raw, _ := os.ReadFile(fn); string(raw) != "two" || !tab.dirty() || tab.ErrorMsg == "" {
		t.Fatalf("unexpected overwrite %q dirty=%v err=%s", raw, tab.dirty(), tab.ErrorMsg)
	}
}

func TestCompareStudioMissingSessionStoreAndDamagedJSON(t *testing.T) {
	h := newStubCompareHost(t, false)
	base := filepath.Join(h.dataDir, "config")
	if err := os.MkdirAll(base, 0755); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(base, "compare_sessions.json")
	if err := os.WriteFile(name, []byte("{damaged"), 0644); err != nil {
		t.Fatal(err)
	}
	m := New()
	defer m.Shutdown(t.Context())
	m.host = h
	m.initStorePersistence()
	if m.storeErr == nil || m.savePart != nil {
		t.Fatal("damaged store was accepted")
	}
	tab := m.openNewTab(compare.SessionText, "a", "b", "", "")
	m.recordRecentSession(tab)
	m.saveCurrentTabAsSession("test", "")
	if got, _ := os.ReadFile(name); string(got) != "{damaged" {
		t.Fatal("store overwritten")
	}
}

func TestCompareStudioMergeProgressAndReport(t *testing.T) {
	m, h, tt := setupComparison(t, "en", 1080, 680)
	l, b, r := t.TempDir(), t.TempDir(), t.TempDir()
	for dir, s := range map[string]string{l: "A\nb", b: "a\nb", r: "a\nB"} {
		if err := os.WriteFile(filepath.Join(dir, "data.txt"), []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	tab := m.openNewTab(compare.SessionFolderMerge, l, r, b, t.TempDir())
	m.runTabCompare(tab)
	stages := map[string]bool{}
	h.drain(t, tt, func() bool {
		if tab.Loading {
			stages[tab.LoadingStage] = true
		}
		return !tab.Loading
	})
	if !stages["comparing"] || !stages["building"] || tab.MergeResult == nil {
		t.Fatal(stages, tab.ErrorMsg)
	}
	m.openReportModal()
	h.drain(t, tt, func() bool { return !m.st.Modal.ReportLoading })
	if !strings.Contains(m.st.Modal.ReportPreview, "data.txt") {
		t.Fatal("missing merge report")
	}
	m.st.Modal.Open = false
	m.modalRev.Bump()
	m.confirmAndRunMerge(tab)
	if h.pending.OnConfirm == nil {
		t.Fatal("merge not confirmed")
	}
	h.pending.OnConfirm()
	h.drain(t, tt, func() bool { return !tab.Loading })
	if content, err := os.ReadFile(filepath.Join(tab.OutputPath, "data.txt")); err != nil || string(content) != "A\nB" {
		t.Fatal(err, tab.ErrorMsg, string(content))
	}
}
func TestCompareStudioCrossTabAndGeneration(t *testing.T) {
	m, h, tt := setupComparison(t, "en", 1080, 680)
	l, r := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(l, "old"), []byte("a"), 0644); err != nil {
		t.Fatal(err)
	}
	tab := m.openNewTab(compare.SessionAuto, l, r, "", "")
	m.runTabCompare(tab)
	m.workers.Wait()
	// Old progress and completion are queued but have not yet been dispatched.
	m.changePath(tab, "left", []string{r}, "", true)
	h.drain(t, tt, func() bool { return !tab.Loading })
	if tab.Kind != compare.SessionFolder || tab.FolderResult == nil || tab.FolderResult.Stats.TotalFiles != 0 {
		t.Fatal("stale result", tab.ErrorMsg)
	}
	a, b := filepath.Join(l, "a.txt"), filepath.Join(r, "b.txt")
	for _, n := range []string{a, b} {
		if err := os.WriteFile(n, []byte("sample"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	m.handleSideFileDrop(tab, "left", []string{a, b})
	h.drain(t, tt, func() bool { return !tab.Loading })
	if tab.Kind != compare.SessionText || tab.TextDiff == nil {
		t.Fatal("automatic file detection", tab.ErrorMsg)
	}
	tab.TextEditorMode = true
	m.contentRev.Bump()
	tt.Frame()
	tab.leftEd.Buffer.Edit(editor.Edit{Start: 0, End: 6, Text: "keep"})
	second := m.openNewTab(compare.SessionFolder, "", "", "", "")
	tt.Frame()
	m.closeTab(second.ID)
	tt.Frame()
	if bufferText(tab.leftEd.Buffer) != "keep" || !m.HasUnsavedDrafts() {
		t.Fatal("lost edits on tab remount")
	}
}

func TestCompareStudioIndependentSaveResults(t *testing.T) {
	m, h, tt := setupComparison(t, "zh-Hans", 1080, 680)
	d := t.TempDir()
	l, r := filepath.Join(d, "l.txt"), filepath.Join(d, "r.txt")
	for _, p := range []string{l, r} {
		if err := os.WriteFile(p, []byte("old"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	tab := m.openNewTab(compare.SessionText, l, r, "", "")
	m.runTabCompare(tab)
	h.drain(t, tt, func() bool { return !tab.Loading })
	if tab.TextDiff == nil {
		t.Fatal(tab.ErrorMsg)
	}
	tab.LeftText, tab.RightText = "left", "right"
	tab.DirtyLeft, tab.DirtyRight = true, true
	tab.recomputeTextDiff()
	if err := os.WriteFile(r, []byte("external"), 0644); err != nil {
		t.Fatal(err)
	}
	m.saveSides(tab, true, true)
	h.drain(t, tt, func() bool { return !tab.Loading })
	if tab.DirtyLeft || !tab.DirtyRight || tab.ErrorMsg == "" || len(m.saveTargets) != 0 {
		t.Fatalf("lost per-side state left=%v right=%v err=%s", tab.DirtyLeft, tab.DirtyRight, tab.ErrorMsg)
	}
	for p, want := range map[string]string{l: "left", r: "external"} {
		if got, err := os.ReadFile(p); err != nil || string(got) != want {
			t.Errorf("%s %q %v", p, got, err)
		}
	}
	tab.LeftText = "left-again"
	tab.DirtyLeft = true
	m.saveSides(tab, true, false)
	h.drain(t, tt, func() bool { return !tab.Loading })
	if got, _ := os.ReadFile(l); string(got) != "left-again" || tab.DirtyLeft {
		t.Fatal("failed retry", tab.ErrorMsg)
	}
}
