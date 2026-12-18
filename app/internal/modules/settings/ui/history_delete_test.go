package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func applyUpdatesUntil(t *testing.T, h *historyDiffTestHost, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		rem := time.Until(deadline)
		if rem <= 0 {
			t.Fatal("timed out waiting for history background update condition")
		}
		select {
		case fn := <-h.updates:
			fn()
		case <-time.After(rem):
			t.Fatal("timed out waiting for history background update")
		}
	}
}

func TestHistoryCategoryFilterCompatibilityAndOnRoute(t *testing.T) {
	prevLocale := i18n.Active()
	t.Cleanup(func() { i18n.SetActive(prevLocale) })
	i18n.SetActive("zh-Hans")

	h := newStubHost(t, false)
	h.active = host.ModuleHistory
	_, hf, _ := NewFeatureSet()
	if err := hf.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	ctrl := hf.Controller()
	ctrl.changeLogs = []appcfg.ChangeRecord{
		{ID: "r-cfg", Category: "config", Action: "visual_save"},
		{ID: "r-raw", Category: "raw", Action: "raw_edit"},
		{ID: "r-mcp", Category: "mcp", Action: "mcp_sync"},
		{ID: "r-rule", Category: "rule", Action: "rule_save"},
		{ID: "r-gw", Category: "gateway", Action: "gateway_switch"},
		{ID: "r-wt", Category: "wintweak", Action: "wintweak_apply"},
		{ID: "r-rb", Category: "rollback", Action: "rollback"},
	}

	ctrl.historyFilter = "agent_config"
	if got := ctrl.filteredChangeLogs(); len(got) != 2 {
		t.Fatalf("agent_config filter should match config+raw, got %d: %+v", len(got), got)
	}
	ctrl.historyFilter = "mcp_sync"
	if got := ctrl.filteredChangeLogs(); len(got) != 1 || got[0].ID != "r-mcp" {
		t.Fatalf("mcp_sync filter should match mcp, got %+v", got)
	}
	ctrl.historyFilter = "rule_edit"
	if got := ctrl.filteredChangeLogs(); len(got) != 1 || got[0].ID != "r-rule" {
		t.Fatalf("rule_edit filter should match rule, got %+v", got)
	}
	ctrl.historyFilter = "gateway_route"
	if got := ctrl.filteredChangeLogs(); len(got) != 1 || got[0].ID != "r-gw" {
		t.Fatalf("gateway_route filter should match gateway, got %+v", got)
	}
	hf.OnRoute("wintweak")
	if ctrl.historyFilter != "wintweak" {
		t.Fatalf("OnRoute(wintweak) failed, got %q", ctrl.historyFilter)
	}
	if got := ctrl.filteredChangeLogs(); len(got) != 1 || got[0].ID != "r-wt" {
		t.Fatalf("wintweak filter should match wintweak, got %+v", got)
	}
}

func TestHistoryDeleteSingleBatchCleanupAndOptionalOrphanSnapshots(t *testing.T) {
	ui.TakeTurn(t)
	prevLocale := i18n.Active()
	t.Cleanup(func() { i18n.SetActive(prevLocale) })
	i18n.SetActive("zh-Hans")

	h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 16)}
	h.active = host.ModuleHistory
	_, hf, _ := NewFeatureSet()
	if err := hf.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	ctrl := hf.Controller()

	target := filepath.Join(h.DataDir(), "claude_settings.json")
	if err := os.WriteFile(target, []byte("{\"v\":1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap1, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("{\"v\":2}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap2, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("{\"v\":3}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap3, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	base, ok := appcfg.GetBaselineSnapshot(h.SnapDir(), "claude", target)
	if !ok {
		t.Fatal("expected baseline created")
	}

	now := time.Now().UTC()
	recs := []appcfg.ChangeRecord{
		{
			ID:           "chg-old-40d",
			Timestamp:    now.Add(-40 * 24 * time.Hour),
			Category:     "config",
			Action:       "visual_save",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			TargetPath:   target,
			SnapshotPath: snap1.SnapPath,
			Summary:      "40d old edit",
			CanRollback:  true,
		},
		{
			ID:           "chg-invalid-10d",
			Timestamp:    now.Add(-10 * 24 * time.Hour),
			Category:     "mcp",
			Action:       "mcp_sync",
			AgentID:      "codex",
			AgentName:    "Codex CLI",
			TargetPath:   target,
			SnapshotPath: filepath.Join(h.SnapDir(), "missing_snap.json"),
			Summary:      "stale no-snapshot edit",
			CanRollback:  false,
		},
		{
			ID:           "chg-mid-1d",
			Timestamp:    now.Add(-24 * time.Hour),
			Category:     "config",
			Action:       "raw_edit",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			TargetPath:   target,
			SnapshotPath: snap2.SnapPath,
			Summary:      "yesterday edit",
			CanRollback:  true,
		},
		{
			ID:           "chg-latest",
			Timestamp:    now,
			Category:     "config",
			Action:       "raw_edit",
			AgentID:      "claude",
			AgentName:    "Claude Code",
			TargetPath:   target,
			SnapshotPath: snap3.SnapPath,
			Summary:      "latest edit",
			CanRollback:  true,
		},
	}
	for _, r := range recs {
		if _, err := appcfg.AppendChangeLog(h.DataDir(), r); err != nil {
			t.Fatalf("AppendChangeLog(%s): %v", r.ID, err)
		}
	}
	loaded, err := appcfg.ListChangeLogs(h.DataDir(), 500)
	if err != nil || len(loaded) != 4 {
		t.Fatalf("ListChangeLogs: err=%v len=%d", err, len(loaded))
	}
	// Bump generation so any in-flight initial empty reload from Init is cleanly superseded (also regression-testing stale reload rejection).
	ctrl.changeLogReloadMu.Lock()
	ctrl.changeLogGen++
	ctrl.changeLogReloadMu.Unlock()
	ctrl.changeLogs = loaded
	ctrl.selectedChangeID = "chg-latest"
	ctrl.historySnapCache["chg-latest"] = HistorySnapStatus{Ready: true, Exists: true, HasBase: true}
	ctrl.historySnapCache["chg-mid-1d"] = HistorySnapStatus{Ready: true, Exists: true, HasBase: true}
	ctrl.historySnapCache["chg-invalid-10d"] = HistorySnapStatus{Ready: true, Exists: false}
	ctrl.historySnapCache["chg-old-40d"] = HistorySnapStatus{Ready: true, Exists: true, HasBase: true}

	// Verify cleanup scope collectors.
	if got := ctrl.historyOlderThanIDs(30 * 24 * time.Hour); len(got) != 1 || got[0] != "chg-old-40d" {
		t.Fatalf("olderThan(30d) = %v, want [chg-old-40d]", got)
	}
	if got := ctrl.historyOlderThanIDs(7 * 24 * time.Hour); len(got) != 2 {
		t.Fatalf("olderThan(7d) = %v, want 2 items", got)
	}
	if got := ctrl.historyNonRollbackableIDs(); len(got) != 1 || got[0] != "chg-invalid-10d" {
		t.Fatalf("nonRollbackable = %v, want [chg-invalid-10d]", got)
	}

	// 1. Delete single record (chg-latest): snap3 is handed off to chg-mid-1d so chg-mid-1d keeps its exact full diff -> 0 orphans!
	ctrl.requestDeleteSingleChangeLog(loaded[0]) // chg-latest
	if !ctrl.historyDeleteModal.Open || ctrl.historyDeleteModal.DeleteOrphanSnapshots {
		t.Fatalf("expected delete modal open with DeleteOrphanSnapshots=false, got %+v", ctrl.historyDeleteModal)
	}
	applyUpdatesUntil(t, h, func() bool { return ctrl.historyDeleteModal.OrphanReady })
	if !ctrl.historyDeleteModal.OrphanReady || ctrl.historyDeleteModal.OrphanCount != 0 {
		t.Fatalf("expected 0 orphan snapshots for chg-latest while chg-mid-1d needs snap3, got %+v", ctrl.historyDeleteModal)
	}

	// Render history module + delete modal headless and verify 0 untracked reads.
	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
				hf.Render(p)
			})
			ctrl.renderHistoryDeleteModal(p)
		})
	}, 1280, 760)
	t.Cleanup(tt.Close)
	tt.Frame()
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads with delete modal open, got %v", got)
	}
	if !tt.HasText(i18n.T("t_history_delete_orphan_label")) || !tt.HasText(i18n.T("t_history_delete_safe_note")) {
		t.Fatalf("expected orphan option and safety note rendered in delete modal")
	}
	if dir := strings.TrimSpace(os.Getenv("CAPTURE_HISTORY_DIFF_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if img := tt.Image(); img != nil {
			if f, err := os.Create(filepath.Join(dir, "history_delete_modal_dark.png")); err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
	}

	// Confirm default single delete (keeps snap3 handed off to chg-mid-1d, advances selection to chg-mid-1d).
	ctrl.confirmHistoryDeleteAsync()
	applyUpdatesUntil(t, h, func() bool { return !ctrl.historyDeleteBusy && len(ctrl.changeLogs) == 3 })
	if len(ctrl.changeLogs) != 3 || ctrl.selectedChangeID != "chg-mid-1d" {
		t.Fatalf("after single delete: len=%d selected=%q", len(ctrl.changeLogs), ctrl.selectedChangeID)
	}
	if _, err := os.Stat(snap3.SnapPath); err != nil {
		t.Fatalf("snap3 must be preserved by default delete: %v", err)
	}
	if len(ctrl.changeLogs[0].Files) != 1 ||
		ctrl.changeLogs[0].Files[0].AfterState != appcfg.ChangeAfterStateSnapshot ||
		ctrl.changeLogs[0].Files[0].AfterSnapshotPath != snap3.SnapPath {
		t.Fatalf("expected chg-mid-1d in memory to inherit snap3 after-state, got %+v", ctrl.changeLogs[0])
	}

	// 2. Multi-select batch delete with DeleteOrphanSnapshots=true (deletes chg-mid-1d + chg-old-40d and cleans snap1 + snap2 + handed-off snap3, keeping baseline + target).
	ctrl.toggleHistorySelectMode()
	ctrl.toggleHistorySelectID("chg-mid-1d")
	ctrl.toggleHistorySelectID("chg-old-40d")
	ctrl.requestDeleteSelectedChangeLogs()
	applyUpdatesUntil(t, h, func() bool { return ctrl.historyDeleteModal.OrphanReady })
	if ctrl.historyDeleteModal.OrphanCount != 3 {
		t.Fatalf("expected 3 orphan snapshots previewed (snap1+snap2+snap3), got %+v", ctrl.historyDeleteModal)
	}
	ctrl.historyDeleteModal.DeleteOrphanSnapshots = true
	ctrl.confirmHistoryDeleteAsync()
	applyUpdatesUntil(t, h, func() bool { return !ctrl.historyDeleteBusy && len(ctrl.changeLogs) == 1 })
	if len(ctrl.changeLogs) != 1 || ctrl.changeLogs[0].ID != "chg-invalid-10d" {
		t.Fatalf("expected only chg-invalid-10d remaining, got %+v", ctrl.changeLogs)
	}
	for _, removed := range []string{snap1.SnapPath, snap2.SnapPath, snap3.SnapPath} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected orphan %s removed, err=%v", removed, err)
		}
	}
	if _, err := os.Stat(base.SnapPath); err != nil {
		t.Fatalf("baseline must NEVER be deleted: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("target config must NEVER be deleted: %v", err)
	}

	// 3. Clear remaining record.
	ctrl.requestClearAllChangeLogs()
	applyUpdatesUntil(t, h, func() bool { return ctrl.historyDeleteModal.OrphanReady })
	ctrl.confirmHistoryDeleteAsync()
	applyUpdatesUntil(t, h, func() bool { return !ctrl.historyDeleteBusy && len(ctrl.changeLogs) == 0 })
	if len(ctrl.changeLogs) != 0 || ctrl.historySelectMode {
		t.Fatalf("expected empty logs and select mode exited after clear all, len=%d selectMode=%v", len(ctrl.changeLogs), ctrl.historySelectMode)
	}
	diskAfter, err := appcfg.ListChangeLogs(h.DataDir(), 500)
	if err != nil || len(diskAfter) != 0 {
		t.Fatalf("expected 0 records on disk after clear all, err=%v len=%d", err, len(diskAfter))
	}
}

func TestHistoryDeleteMiddleRecordKeepsPredecessorFullDiffExact(t *testing.T) {
	for _, deleteOrphans := range []bool{false, true} {
		name := "keep_snapshots"
		if deleteOrphans {
			name = "cleanup_orphans"
		}
		t.Run(name, func(t *testing.T) {
			h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 16)}
			h.active = host.ModuleHistory
			_, hf, _ := NewFeatureSet()
			if err := hf.Init(h); err != nil {
				t.Fatalf("Init: %v", err)
			}
			ctrl := hf.Controller()
			ctrl.changeLogReloadMu.Lock()
			ctrl.changeLogGen++
			ctrl.changeLogReloadMu.Unlock()

			target := filepath.Join(h.DataDir(), "config.txt")
			v0, v1, v2, v3 := "line0\n", "line0\neditA\n", "line0\neditA\neditB\n", "line0\neditA\neditB\neditC\n"
			if err := os.WriteFile(target, []byte(v0), 0o600); err != nil {
				t.Fatal(err)
			}
			snapA, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", target, 10)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(v1), 0o600); err != nil {
				t.Fatal(err)
			}
			snapB, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", target, 10)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(v2), 0o600); err != nil {
				t.Fatal(err)
			}
			snapC, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", target, 10)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(v3), 0o600); err != nil {
				t.Fatal(err)
			}

			t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
			for _, rec := range []appcfg.ChangeRecord{
				{ID: "rec-a", Timestamp: t0, Category: "config", Action: "raw_edit", AgentID: "claude", TargetPath: target, SnapshotPath: snapA.SnapPath, DiffPreview: "+ editA"},
				{ID: "rec-b", Timestamp: t0.Add(time.Minute), Category: "config", Action: "raw_edit", AgentID: "claude", TargetPath: target, SnapshotPath: snapB.SnapPath, DiffPreview: "+ editB"},
				{ID: "rec-c", Timestamp: t0.Add(2 * time.Minute), Category: "config", Action: "raw_edit", AgentID: "claude", TargetPath: target, SnapshotPath: snapC.SnapPath, DiffPreview: "+ editC"},
			} {
				if _, err := appcfg.AppendChangeLog(h.DataDir(), rec); err != nil {
					t.Fatal(err)
				}
			}
			loaded, err := appcfg.ListChangeLogs(h.DataDir(), 500)
			if err != nil || len(loaded) != 3 {
				t.Fatalf("ListChangeLogs: err=%v len=%d", err, len(loaded))
			}
			ctrl.changeLogs = loaded

			// Delete middle record B.
			ctrl.requestDeleteSingleChangeLog(loaded[1]) // rec-b
			applyUpdatesUntil(t, h, func() bool { return ctrl.historyDeleteModal.OrphanReady })
			if ctrl.historyDeleteModal.OrphanCount != 0 {
				t.Fatalf("snapB is needed by rec-a full diff, want 0 orphans, got %+v", ctrl.historyDeleteModal)
			}
			ctrl.historyDeleteModal.DeleteOrphanSnapshots = deleteOrphans
			ctrl.confirmHistoryDeleteAsync()
			applyUpdatesUntil(t, h, func() bool { return !ctrl.historyDeleteBusy && len(ctrl.changeLogs) == 2 })

			// SnapB must still exist on disk and rec-a full diff MUST strictly compare v0 <-> v1 (never including editB!).
			if _, err := os.Stat(snapB.SnapPath); err != nil {
				t.Fatalf("snapB must remain intact for rec-a full diff: %v", err)
			}
			recA := ctrl.changeLogs[1]
			if recA.ID != "rec-a" {
				t.Fatalf("expected rec-a at index 1, got %+v", ctrl.changeLogs)
			}
			ctrl.ensureHistoryFullDiff(recA)
			keyA := historyDiffCacheKey(recA.ID, target)
			applyUpdatesUntil(t, h, func() bool {
				e := ctrl.historyFullDiffCache[keyA]
				return e != nil && e.Ready
			})
			fullA := ctrl.historyFullDiffCache[keyA]
			if !fullA.Available || fullA.OldText != v0 || fullA.NewText != v1 || strings.Contains(fullA.NewText, "editB") {
				t.Fatalf("rec-a full diff contaminated after deleting rec-b: %+v", fullA)
			}
		})
	}

	t.Run("missing_snapshot_middle_record_blocks_skip_to_c", func(t *testing.T) {
		h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 16)}
		h.active = host.ModuleHistory
		_, hf, _ := NewFeatureSet()
		if err := hf.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		ctrl := hf.Controller()
		ctrl.changeLogReloadMu.Lock()
		ctrl.changeLogGen++
		ctrl.changeLogReloadMu.Unlock()

		target := filepath.Join(h.DataDir(), "config.txt")
		if err := os.WriteFile(target, []byte("v0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		snapA, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", target, 10)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("v2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		snapC, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", target, 10)
		if err != nil {
			t.Fatal(err)
		}
		t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
		for _, rec := range []appcfg.ChangeRecord{
			{ID: "rec-a", Timestamp: t0, Category: "config", Action: "raw_edit", AgentID: "claude", TargetPath: target, SnapshotPath: snapA.SnapPath, DiffPreview: "+ editA"},
			{ID: "rec-b-nosnap", Timestamp: t0.Add(time.Minute), Category: "config", Action: "raw_edit", AgentID: "claude", TargetPath: target, SnapshotPath: ""},
			{ID: "rec-c", Timestamp: t0.Add(2 * time.Minute), Category: "config", Action: "raw_edit", AgentID: "claude", TargetPath: target, SnapshotPath: snapC.SnapPath, DiffPreview: "+ editC"},
		} {
			if _, err := appcfg.AppendChangeLog(h.DataDir(), rec); err != nil {
				t.Fatal(err)
			}
		}
		loaded, err := appcfg.ListChangeLogs(h.DataDir(), 500)
		if err != nil || len(loaded) != 3 {
			t.Fatalf("ListChangeLogs: err=%v len=%d", err, len(loaded))
		}
		ctrl.changeLogs = loaded

		ctrl.requestDeleteSingleChangeLog(loaded[1])
		applyUpdatesUntil(t, h, func() bool { return ctrl.historyDeleteModal.OrphanReady })
		ctrl.confirmHistoryDeleteAsync()
		applyUpdatesUntil(t, h, func() bool { return !ctrl.historyDeleteBusy && len(ctrl.changeLogs) == 2 })

		recA := ctrl.changeLogs[1]
		ctrl.ensureHistoryFullDiff(recA)
		keyA := historyDiffCacheKey(recA.ID, target)
		applyUpdatesUntil(t, h, func() bool {
			e := ctrl.historyFullDiffCache[keyA]
			return e != nil && e.Ready
		})
		fullA := ctrl.historyFullDiffCache[keyA]
		if fullA.Available || fullA.ErrKey != "t_history_diff_version_missing" {
			t.Fatalf("deleting snapshotless B must seal A as version_missing instead of skipping to C: %+v", fullA)
		}
	})
}

func TestHistoryCreatedFileRemainsRollbackableAfterDetailCheck(t *testing.T) {
	h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 16)}
	h.active = host.ModuleHistory
	_, hf, _ := NewFeatureSet()
	if err := hf.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	ctrl := hf.Controller()
	ctrl.changeLogReloadMu.Lock()
	ctrl.changeLogGen++
	ctrl.changeLogReloadMu.Unlock()

	createdPath := filepath.Join(h.DataDir(), "brand_new.json")
	existingPath := filepath.Join(h.DataDir(), "existing.json")
	if err := os.WriteFile(existingPath, []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	existingSnap, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", existingPath, 10)
	if err != nil {
		t.Fatal(err)
	}

	createdRec, err := appcfg.AppendChangeLog(h.DataDir(), appcfg.ChangeRecord{
		ID:         "chg-created-only",
		Category:   "config",
		Action:     "raw_edit",
		AgentID:    "claude",
		TargetPath: createdPath,
		Files: []appcfg.RollbackFileEntry{
			{TargetPath: createdPath, ExistedBefore: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mixedValidRec, err := appcfg.AppendChangeLog(h.DataDir(), appcfg.ChangeRecord{
		ID:           "chg-mixed-valid",
		Category:     "config",
		Action:       "raw_edit",
		AgentID:      "claude",
		TargetPath:   existingPath,
		SnapshotPath: existingSnap.SnapPath,
		Files: []appcfg.RollbackFileEntry{
			{TargetPath: existingPath, SnapshotPath: existingSnap.SnapPath, ExistedBefore: true},
			{TargetPath: createdPath, ExistedBefore: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mixedBrokenRec, err := appcfg.AppendChangeLog(h.DataDir(), appcfg.ChangeRecord{
		ID:           "chg-mixed-broken",
		Category:     "config",
		Action:       "raw_edit",
		AgentID:      "claude",
		TargetPath:   existingPath,
		SnapshotPath: existingSnap.SnapPath, // Primary snap exists, but second existing file's snap is missing!
		Files: []appcfg.RollbackFileEntry{
			{TargetPath: existingPath, SnapshotPath: existingSnap.SnapPath, ExistedBefore: true},
			{TargetPath: filepath.Join(h.DataDir(), "other.json"), SnapshotPath: filepath.Join(h.SnapDir(), "missing.json"), ExistedBefore: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	loaded, err := appcfg.ListChangeLogs(h.DataDir(), 500)
	if err != nil || len(loaded) != 3 {
		t.Fatalf("ListChangeLogs: err=%v len=%d", err, len(loaded))
	}
	ctrl.changeLogs = loaded

	// Simulate opening details for all three records so ensureHistorySnapChecked populates historySnapCache.
	for _, r := range loaded {
		ctrl.ensureHistorySnapChecked(r)
	}
	applyUpdatesUntil(t, h, func() bool {
		return ctrl.historySnapCache[createdRec.ID].Ready &&
			ctrl.historySnapCache[mixedValidRec.ID].Ready &&
			ctrl.historySnapCache[mixedBrokenRec.ID].Ready
	})

	if !ctrl.historySnapCache[createdRec.ID].Exists || !ctrl.historyRecordRollbackable(createdRec) {
		t.Fatalf("created-file record (ExistedBefore=false) must stay rollbackable after detail check: st=%+v rec=%+v",
			ctrl.historySnapCache[createdRec.ID], createdRec)
	}
	if !ctrl.historySnapCache[mixedValidRec.ID].Exists || !ctrl.historyRecordRollbackable(mixedValidRec) {
		t.Fatalf("mixed valid record must stay rollbackable: st=%+v", ctrl.historySnapCache[mixedValidRec.ID])
	}
	if ctrl.historySnapCache[mixedBrokenRec.ID].Exists || ctrl.historyRecordRollbackable(mixedBrokenRec) {
		t.Fatalf("mixed record with missing snapshot must be marked non-rollbackable: st=%+v", ctrl.historySnapCache[mixedBrokenRec.ID])
	}

	stale := ctrl.historyNonRollbackableIDs()
	if len(stale) != 1 || stale[0] != mixedBrokenRec.ID {
		t.Fatalf("historyNonRollbackableIDs = %v, want only [%s]", stale, mixedBrokenRec.ID)
	}
}

func TestHistoryClearAllLateCallbackPreservesNewlyAppendedRecord(t *testing.T) {
	h := &historyDiffTestHost{stubHost: newStubHost(t, false), updates: make(chan func(), 16)}
	h.active = host.ModuleHistory
	_, hf, _ := NewFeatureSet()
	if err := hf.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	ctrl := hf.Controller()
	ctrl.changeLogReloadMu.Lock()
	ctrl.changeLogGen++
	ctrl.changeLogReloadMu.Unlock()

	t0 := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	for _, rec := range []appcfg.ChangeRecord{
		{ID: "chg-old-1", Timestamp: t0, Category: "config", Action: "raw_edit", Summary: "old 1"},
		{ID: "chg-old-2", Timestamp: t0.Add(time.Minute), Category: "config", Action: "raw_edit", Summary: "old 2"},
	} {
		if _, err := appcfg.AppendChangeLog(h.DataDir(), rec); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := appcfg.ListChangeLogs(h.DataDir(), 500)
	if err != nil || len(loaded) != 2 {
		t.Fatalf("ListChangeLogs: err=%v len=%d", err, len(loaded))
	}
	ctrl.changeLogs = loaded
	ctrl.selectedChangeID = "chg-old-2"

	// Drain any pending initial reload callback from Init before starting clear.
	for len(h.updates) > 0 {
		(<-h.updates)()
	}

	ctrl.requestClearAllChangeLogs()
	applyUpdatesUntil(t, h, func() bool { return ctrl.historyDeleteModal.OrphanReady })

	// Trigger Clear All, wait for the background clear to finish and enqueue its UI callback,
	// WITHOUT executing that UI callback yet.
	ctrl.confirmHistoryDeleteAsync()
	var lateClearCB func()
	select {
	case lateClearCB = <-h.updates:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for clear-all UI callback")
	}

	// While clear-all UI callback is still queued, a new change is written to DB and shown in UI.
	newRec, err := appcfg.AppendChangeLog(h.DataDir(), appcfg.ChangeRecord{
		ID:        "chg-new-3",
		Timestamp: t0.Add(2 * time.Minute),
		Category:  "config",
		Action:    "raw_edit",
		Summary:   "brand new edit after clear",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctrl.prependChangeRecord(newRec)

	// Now execute the late clear-all UI callback.
	lateClearCB()

	if ctrl.historyDeleteBusy {
		t.Fatal("historyDeleteBusy should be false after callback")
	}
	if len(ctrl.changeLogs) != 1 || ctrl.changeLogs[0].ID != newRec.ID {
		t.Fatalf("late clear-all callback hid newly appended record: got %+v, want [%s]", ctrl.changeLogs, newRec.ID)
	}
	if ctrl.selectedChangeID != newRec.ID {
		t.Fatalf("expected selection to stay/advance to surviving new record %q, got %q", newRec.ID, ctrl.selectedChangeID)
	}
	diskNow, err := appcfg.ListChangeLogs(h.DataDir(), 500)
	if err != nil || len(diskNow) != 1 || diskNow[0].ID != newRec.ID {
		t.Fatalf("expected DB to contain [%s], got err=%v disk=%+v", newRec.ID, err, diskNow)
	}

	// Subcase 2: a ChangeLogAppendedEvent fires during Clear All without prependChangeRecord;
	// late callback must NOT swallow the event's reload and must surface the new record from DB.
	ctrl.requestClearAllChangeLogs()
	applyUpdatesUntil(t, h, func() bool { return ctrl.historyDeleteModal.OrphanReady })
	ctrl.confirmHistoryDeleteAsync()
	select {
	case lateClearCB = <-h.updates:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second clear-all UI callback")
	}
	evRec, err := appcfg.AppendChangeLog(h.DataDir(), appcfg.ChangeRecord{
		ID:        "chg-new-event-4",
		Timestamp: t0.Add(3 * time.Minute),
		Category:  "config",
		Action:    "raw_edit",
		Summary:   "appended via event bus during clear",
	})
	if err != nil {
		t.Fatal(err)
	}
	if h.Events() != nil {
		uistore.Publish(h.Events(), host.ChangeLogAppendedEvent{Category: evRec.Category, RecordID: evRec.ID})
	}
	lateClearCB()
	applyUpdatesUntil(t, h, func() bool {
		return len(ctrl.changeLogs) == 1 && ctrl.changeLogs[0].ID == evRec.ID
	})
}

func TestHistoryClearAllKeepsRecordsAddedAfterOpening(t *testing.T) {
	for _, mode := range []string{"jsonl", "database", "demo"} {
		t.Run(mode, func(t *testing.T) {
			demo := mode == "demo"
			h := &historyDiffTestHost{stubHost: newStubHost(t, demo), updates: make(chan func(), 16)}
			if mode == "database" {
				core, err := storage.OpenCoreDB(filepath.Join(h.DataDir(), "history.db"))
				if err != nil {
					t.Fatal(err)
				}
				appcfg.RegisterChangeLogBackend(h.DataDir(), core)
				t.Cleanup(func() {
					appcfg.RegisterChangeLogBackend(h.DataDir(), nil)
					_ = core.Close()
				})
			}
			appendRecord := func(id string) appcfg.ChangeRecord {
				t.Helper()
				target := filepath.Join(h.DataDir(), id+".txt")
				if err := os.WriteFile(target, []byte(id), 0o600); err != nil {
					t.Fatal(err)
				}
				snap, err := appcfg.CreateSnapshot(h.SnapDir(), "claude", target, 10)
				if err != nil {
					t.Fatal(err)
				}
				rec := appcfg.ChangeRecord{
					ID: id, Timestamp: time.Now().UTC(), Category: "config", AgentID: "claude",
					TargetPath: target, SnapshotPath: snap.SnapPath, CanRollback: true,
				}
				if !demo {
					rec, err = appcfg.AppendChangeLog(h.DataDir(), rec)
					if err != nil {
						t.Fatal(err)
					}
				}
				return rec
			}

			old := appendRecord("before_open")
			ctrl := NewController()
			ctrl.host = h
			ctrl.changeLogs = []appcfg.ChangeRecord{old}
			ctrl.requestClearAllChangeLogs()
			if ids := ctrl.historyDeleteModal.TargetIDs; len(ids) != 1 || ids[0] != old.ID {
				t.Fatalf("clear-all must capture the displayed records when opening: %v", ids)
			}

			fresh := appendRecord("after_open")
			ctrl.prependChangeRecord(fresh)
			applyUpdatesUntil(t, h, func() bool { return ctrl.historyDeleteModal.OrphanReady })
			if ctrl.historyDeleteModal.OrphanCount != 1 {
				t.Fatalf("preview included a snapshot added after opening: %+v", ctrl.historyDeleteModal)
			}
			ctrl.historyDeleteModal.DeleteOrphanSnapshots = true
			ctrl.confirmHistoryDeleteAsync()
			applyUpdatesUntil(t, h, func() bool { return !ctrl.historyDeleteBusy })
			if len(ctrl.changeLogs) != 1 || ctrl.changeLogs[0].ID != fresh.ID {
				t.Fatalf("record added before final confirmation was lost: %+v", ctrl.changeLogs)
			}
			if !demo {
				records, err := appcfg.ListChangeLogs(h.DataDir(), 0)
				if err != nil || len(records) != 1 || records[0].ID != fresh.ID {
					t.Fatalf("unexpected persisted records after clear: %+v, %v", records, err)
				}
				if _, err := os.Stat(old.SnapshotPath); !os.IsNotExist(err) {
					t.Fatalf("confirmed orphan snapshot was not deleted: %v", err)
				}
			}
			for _, path := range []string{fresh.SnapshotPath, fresh.TargetPath, old.TargetPath} {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("unselected snapshot or target file was removed: %s: %v", path, err)
				}
			}
		})
	}
}
