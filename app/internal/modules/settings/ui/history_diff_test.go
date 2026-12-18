package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type historyDiffTestHost struct {
	*stubHost
	updates chan func()
}

func (h *historyDiffTestHost) UpdateUI(fn func()) { h.updates <- fn }

func (h *historyDiffTestHost) applyUpdate(t *testing.T) {
	t.Helper()
	select {
	case fn := <-h.updates:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("history background update did not complete")
	}
}

func TestHistoryDiffChoicesIncludeCreatedFiles(t *testing.T) {
	rec := appcfg.ChangeRecord{ID: "multi", Files: []appcfg.RollbackFileEntry{
		{TargetPath: "existing.json", SnapshotPath: "existing.snap", ExistedBefore: true, Kind: "file"},
		{TargetPath: "created.json", ExistedBefore: false, Kind: "file"},
	}}
	choices := historyDiffChoicesForRecord(rec)
	if len(choices) != 2 || !choices[0].ExistedBefore || choices[1].ExistedBefore {
		t.Fatalf("created file missing or before-state incorrect: %+v", choices)
	}
	ctrl := &Controller{historyFullDiffFile: map[string]string{rec.ID: "created.json"}}
	choice, _, ok := ctrl.selectedHistoryDiffChoice(rec)
	if !ok || choice.TargetPath != "created.json" {
		t.Fatal("new file cannot be selected")
	}
}

func TestHistoryDiffUsesPreservedAfterState(t *testing.T) {
	for _, state := range []string{appcfg.ChangeAfterStateSnapshot, appcfg.ChangeAfterStateAbsent, appcfg.ChangeAfterStateMissing} {
		t.Run(state, func(t *testing.T) {
			h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 4)}
			dir := t.TempDir()
			before, after, target := filepath.Join(dir, "before.txt"), filepath.Join(dir, "after.txt"), filepath.Join(dir, "config.txt")
			for path, contents := range map[string]string{before: "old\n", after: "historic\n", target: "unrelated current content\n"} {
				if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			rec := appcfg.ChangeRecord{ID: "preserved", DiffPreview: "+ historic", Files: []appcfg.RollbackFileEntry{{
				TargetPath: target, SnapshotPath: before, ExistedBefore: true, AfterState: state, AfterSnapshotPath: after,
			}}}
			ctrl := NewController()
			ctrl.host = h
			ctrl.changeLogs = []appcfg.ChangeRecord{rec}
			ctrl.ensureHistoryFullDiff(rec)
			h.applyUpdate(t)
			full := ctrl.historyFullDiffCache[historyDiffCacheKey(rec.ID, target)]
			if full == nil {
				t.Fatal("missing diff result")
			}
			switch state {
			case appcfg.ChangeAfterStateSnapshot:
				if !full.Available || full.OldText != "old\n" || full.NewText != "historic\n" {
					t.Fatalf("preserved snapshot was replaced by current content: %+v", full)
				}
			case appcfg.ChangeAfterStateAbsent:
				if !full.Available || full.NewText != "" {
					t.Fatalf("known absent version must compare against empty text: %+v", full)
				}
			case appcfg.ChangeAfterStateMissing:
				if full.Available || full.ErrKey != "t_history_diff_version_missing" || ctrl.changeLogs[0].DiffPreview != "+ historic" {
					t.Fatalf("missing version must preserve the summary without using current content: %+v", full)
				}
			}
		})
	}
}

func TestHistoryCreatedFileLoadsCompleteDiff(t *testing.T) {
	h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 4)}
	dir := t.TempDir()
	created := filepath.Join(dir, "created.json")
	afterSnapshot := filepath.Join(dir, "created_after.snap")
	content := "{\n" + strings.Repeat("  \"value\": 1,\n", 300) + "}\n"
	if err := os.WriteFile(afterSnapshot, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := appcfg.ChangeRecord{ID: "created", Files: []appcfg.RollbackFileEntry{
		{TargetPath: filepath.Join(dir, "existing.json"), SnapshotPath: filepath.Join(dir, "existing.snap"), ExistedBefore: true},
		{TargetPath: created, ExistedBefore: false},
	}}
	ctrl := &Controller{host: h, historyFullDiffFile: map[string]string{rec.ID: created}, historyDiffWrap: true}
	ctrl.resetHistoryDiffCache()
	ctrl.changeLogs = []appcfg.ChangeRecord{{ID: "next", TargetPath: created, SnapshotPath: afterSnapshot}, rec}
	ctrl.ensureHistoryFullDiff(rec)
	h.applyUpdate(t)
	full := ctrl.historyFullDiffCache[historyDiffCacheKey(rec.ID, created)]
	if full == nil || !full.Available || full.OldText != "" || full.NewText != content || full.RemovedLines != 0 || full.AddedLines != 302 {
		t.Fatalf("created file diff incorrect: %+v", full)
	}
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ctrl.renderChangeLogDiffWindow(uikit.PaletteFor(true), rec, full)
		})
	}, 800, 500)
	tt.Frame()
	if !tt.HasExactText("created.json") || !tt.HasExactText("existing.json") {
		t.Fatal("multi-file toolbar must include the new file")
	}
}

func TestHistoryStaleLoadDoesNotClearNewPendingLoad(t *testing.T) {
	h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 4)}
	dir := t.TempDir()
	snapshot := filepath.Join(dir, "before.snap")
	target := filepath.Join(dir, "config.txt")
	if err := os.WriteFile(snapshot, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := appcfg.ChangeRecord{ID: "change", TargetPath: target, SnapshotPath: snapshot}
	ctrl := &Controller{host: h}
	ctrl.resetHistoryDiffCache()
	ctrl.ensureHistoryFullDiff(rec)
	var stale func()
	select {
	case stale = <-h.updates:
	case <-time.After(5 * time.Second):
		t.Fatal("first background load did not complete")
	}
	ctrl.resetHistoryDiffCache()
	ctrl.ensureHistoryFullDiff(rec)
	stale()
	key := historyDiffCacheKey(rec.ID, target)
	if !ctrl.historyFullDiffBusy[key] || ctrl.historyFullDiffCache[key] != nil {
		t.Fatal("obsolete callback changed new load state")
	}
	h.applyUpdate(t)
	if ctrl.historyFullDiffBusy[key] || ctrl.historyFullDiffCache[key] == nil {
		t.Fatal("current load did not finish")
	}
}

func TestHistoryDiffNeverSkipsTheNextChange(t *testing.T) {
	for _, tc := range []struct {
		name   string
		next   appcfg.ChangeRecord
		absent bool
	}{
		{name: "missing_snapshot", next: appcfg.ChangeRecord{ID: "b", TargetPath: "config.txt", SnapshotPath: "missing.snap"}},
		{name: "no_snapshot", next: appcfg.ChangeRecord{ID: "b", TargetPath: "config.txt"}},
		{name: "multi_file_no_snapshot", next: appcfg.ChangeRecord{ID: "b", Files: []appcfg.RollbackFileEntry{{TargetPath: "config.txt", ExistedBefore: true}}}},
		{name: "file_absent_before_recreation", next: appcfg.ChangeRecord{ID: "b", Files: []appcfg.RollbackFileEntry{{TargetPath: "config.txt", ExistedBefore: false}}}, absent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 4)}
			dir := t.TempDir()
			target, before, later := filepath.Join(dir, "config.txt"), filepath.Join(dir, "before.snap"), filepath.Join(dir, "later.snap")
			for path, content := range map[string]string{before: "old\n", later: "old\na-change\nb-change\n", target: "old\na-change\nb-change\nc-change\n"} {
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			next := tc.next
			if len(next.Files) > 0 {
				next.Files = append([]appcfg.RollbackFileEntry(nil), next.Files...)
				next.Files[0].TargetPath = target
			} else {
				next.TargetPath = target
				if next.SnapshotPath != "" {
					next.SnapshotPath = filepath.Join(dir, next.SnapshotPath)
				}
			}
			rec := appcfg.ChangeRecord{ID: "a", TargetPath: target, SnapshotPath: before, DiffPreview: "+ a-change"}
			ctrl := &Controller{host: h, changeLogs: []appcfg.ChangeRecord{{ID: "c", TargetPath: target, SnapshotPath: later}, next, rec}}
			ctrl.resetHistoryDiffCache()
			ctrl.ensureHistoryFullDiff(rec)
			h.applyUpdate(t)
			full := ctrl.historyFullDiffCache[historyDiffCacheKey(rec.ID, target)]
			if full == nil {
				t.Fatal("diff load missing")
			}
			if tc.absent {
				if !full.Available || full.NewText != "" || full.AddedLines != 0 || full.RemovedLines != 1 {
					t.Fatalf("known absent file should compare against empty content: %+v", full)
				}
			} else if full.Available || full.ErrKey != "t_history_diff_version_missing" {
				t.Fatalf("missing adjacent version must not include later changes: %+v", full)
			}
		})
	}
}

func TestHistoryMissingVersionKeepsSummaryAndOtherFilesAccessible(t *testing.T) {
	ui.TakeTurn(t)
	previousLocale := i18n.Active()
	i18n.SetActive("zh-Hans")
	defer i18n.SetActive(previousLocale)
	rec := appcfg.ChangeRecord{ID: "missing", DiffPreview: "+ recorded_change", Files: []appcfg.RollbackFileEntry{
		{TargetPath: "existing.json", SnapshotPath: "before.snap", ExistedBefore: true},
		{TargetPath: "created.json", ExistedBefore: false},
	}}
	full := &historyFullDiffEntry{Ready: true, ErrKey: "t_history_diff_version_missing"}
	ctrl := &Controller{}
	for _, dark := range []bool{true, false} {
		palette := uikit.PaletteFor(dark)
		tt := ui.NewTester(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				ctrl.renderChangeLogDiffWindow(palette, rec, full)
			})
		}, 800, 500)
		tt.Frame()
		if _, found := tt.Find("Code editor"); found || !tt.HasExactText(i18n.T("t_history_diff_counts_only")) {
			t.Fatal("incomplete history must hide values")
		}
		if err := tt.Click(i18n.T("t_history_diff_reveal_preview")); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		summaryShown := ctrl.historySummaryEditor != nil && ctrl.historySummaryEditor.Buffer != nil && ctrl.historySummaryEditor.Buffer.String() == rec.DiffPreview
		_, edMounted := tt.Find("Code editor")
		if !tt.HasExactText(i18n.T(full.ErrKey)) || !summaryShown || !edMounted || !tt.HasExactText("created.json") {
			t.Fatal("missing version must preserve summary, explanation and file switching")
		}
		if dir := os.Getenv("CAPTURE_HISTORY_COMPLETION_DIR"); dir != "" {
			name := "history_missing_light.png"
			if dark {
				name = "history_missing_dark.png"
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			file, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			err = png.Encode(file, tt.Image())
			_ = file.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := tt.Click(i18n.T("t_history_diff_hide_preview")); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if _, mounted := tt.Find("Code editor"); mounted {
			t.Fatal("explicit relock did not close the summary")
		}
		tt.Close()
	}
	ctrl.historyFullDiffFile = nil
	ctrl.historyDiffModeOverride = nil
	tt := ui.NewTester(func() { ctrl.renderChangeLogDiffWindow(uikit.PaletteFor(true), rec, full) }, 800, 500)
	tt.Frame()
	if err := tt.Click("created.json"); err != nil {
		t.Fatal(err)
	}
	if ctrl.historyFullDiffFile[rec.ID] != "created.json" || ctrl.historyDiffModeOverride[rec.ID] != "full" {
		t.Fatal("selecting another file must open its full comparison")
	}
}

func TestHistoryCopyFullDiffRunsInBackgroundWithoutTruncation(t *testing.T) {
	h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 4)}
	ctrl := &Controller{host: h}
	full := &historyFullDiffEntry{Available: true, OldText: strings.Repeat("a\n", 60001), NewText: strings.Repeat("b\n", 60001)}
	ctrl.copyHistoryDiff(appcfg.ChangeRecord{}, full, "full")
	if !full.Copying || h.copiedText != "" {
		t.Fatal("copy should remain pending until background work returns to UI")
	}
	ctrl.copyHistoryDiff(appcfg.ChangeRecord{}, full, "full")
	h.applyUpdate(t)
	if full.Copying || strings.Count(h.copiedText, "- a") != 60001 || strings.Count(h.copiedText, "+ b") != 60001 {
		t.Fatal("full clipboard copy lost changed lines")
	}
	if strings.Contains(h.copiedText, "其余差异已省略") {
		t.Fatal("full copy contains truncation marker")
	}
	if full.CopyText != h.copiedText {
		t.Fatal("completed copy was not cached")
	}
	h.copiedText = ""
	ctrl.copyHistoryDiff(appcfg.ChangeRecord{}, full, "full")
	if h.copiedText != full.CopyText || full.Copying {
		t.Fatal("cached copy did not complete immediately")
	}
}
