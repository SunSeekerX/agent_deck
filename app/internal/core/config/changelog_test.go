package appcfg

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/kit/i18n"
)

func TestChangeLogAppendListAndRollback(t *testing.T) {
	tmp := t.TempDir()
	snapDir := filepath.Join(tmp, "snapshots")
	target := filepath.Join(tmp, "settings.json")

	orig := "{\n  \"model\": \"claude-sonnet-4-5\",\n  \"baseUrl\": \"https://api.anthropic.com\"\n}\n"
	updated := "{\n  \"model\": \"claude-opus-4-1\",\n  \"baseUrl\": \"http://127.0.0.1:18787/proxy/claude\"\n}\n"

	if err := os.WriteFile(target, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(target, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}

	diffText, add, del := BuildCompactDiff(orig, updated, 40)
	if add != 2 || del != 2 || !strings.Contains(diffText, "-   \"model\": \"claude-sonnet-4-5\",") || !strings.Contains(diffText, "+   \"model\": \"claude-opus-4-1\",") {
		t.Fatalf("unexpected diff result: add=%d del=%d diff=\n%s", add, del, diffText)
	}

	rec, err := AppendChangeLog(tmp, ChangeRecord{
		Category:     "config",
		Action:       "可视化保存",
		AgentID:      "claude",
		AgentName:    "Claude Code",
		EnvID:        "windows",
		EnvLabel:     "Windows 10 (22H2)",
		TargetPath:   target,
		SnapshotPath: snap.SnapPath,
		Summary:      "切换模型至 claude-opus-4-1",
		AddedLines:   add,
		RemovedLines: del,
		DiffPreview:  diffText,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rec.CanRollback {
		t.Fatal("expected record to be rollbackable")
	}

	list, err := ListChangeLogs(tmp, 20)
	if err != nil || len(list) != 1 || list[0].ID != rec.ID {
		t.Fatalf("unexpected changelog list: err=%v list=%+v", err, list)
	}

	// 执行一键回退，验证目标文件恢复为修改前原貌，且生成新的可撤销回退记录
	rbRec, err := RollbackChange(snapDir, tmp, list[0], 10)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != orig {
		t.Fatalf("expected file restored to original, got:\n%s", string(restored))
	}
	if rbRec.Category != "rollback" || !rbRec.CanRollback {
		t.Fatalf("expected rollback record itself to be reversible: %+v", rbRec)
	}

	afterList, err := ListChangeLogs(tmp, 20)
	if err != nil || len(afterList) != 2 || afterList[0].Category != "rollback" {
		t.Fatalf("expected 2 records with newest=rollback, got %+v", afterList)
	}
}

func TestBaselineDefaultBackupNeverPrunedAndRestorable(t *testing.T) {
	tmp := t.TempDir()
	snapDir := filepath.Join(tmp, "snapshots")
	target := filepath.Join(tmp, "config.toml")

	// 用户装机自带的初始默认配置
	initialDefault := "model = \"gpt-5.3\"\napproval_policy = \"on-request\"\n"
	if err := os.WriteFile(target, []byte(initialDefault), 0o600); err != nil {
		t.Fatal(err)
	}

	// 连续修改 6 次，但 maxKeep 仅保留 2 份滚动快照 -> 验证初始默认备份绝不被覆盖、绝不被清理
	for i := 1; i <= 6; i++ {
		snap, err := CreateSnapshot(snapDir, "codex", target, 2)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 && !snap.BaselineCreated {
			t.Fatal("expected first modification to create baseline default backup")
		}
		if i > 1 && snap.BaselineCreated {
			t.Fatalf("expected iteration %d NOT to overwrite baseline backup", i)
		}
		next := "model = \"gpt-5.4-v" + string(rune('0'+i)) + "\"\n"
		if err := AtomicWriteFile(target, []byte(next), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	base, ok := GetBaselineSnapshot(snapDir, "codex", target)
	if !ok || !base.IsBaseline {
		t.Fatalf("expected permanent baseline backup to survive pruning, got ok=%v base=%+v", ok, base)
	}
	baseRaw, err := os.ReadFile(base.SnapPath)
	if err != nil || string(baseRaw) != initialDefault {
		t.Fatalf("expected baseline content preserved verbatim, got err=%v content=%q", err, string(baseRaw))
	}

	snaps, err := ListSnapshots(snapDir, "codex", target)
	if err != nil {
		t.Fatal(err)
	}
	// 1 份永久初始默认备份 + 最多 2 份滚动快照 = 3 份
	if len(snaps) != 3 || !snaps[0].IsBaseline {
		t.Fatalf("expected 1 pinned baseline + 2 rolling snapshots, got %d (%+v)", len(snaps), snaps)
	}

	// 一键恢复初始默认配置
	rbRec, err := RestoreBaseline(snapDir, tmp, "codex", "Codex CLI", "windows", "Windows 10 (22H2)", target, 2)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(target)
	if err != nil || string(restored) != initialDefault {
		t.Fatalf("expected file restored to initial default, got %q", string(restored))
	}
	if rbRec.Category != "rollback" || !rbRec.CanRollback {
		t.Fatalf("expected restore baseline logged and reversible: %+v", rbRec)
	}
}

func TestNormalizeActionCodeCoversSFTPAndEnglishFallback(t *testing.T) {
	cases := []struct {
		action   string
		category string
		want     string
	}{
		{"SFTP Remote Save", "remote", "sftp_save"},
		{"SFTP Save", "remote", "sftp_save"},
		{"SFTP 远程保存", "remote", "sftp_save"},
		{"Custom Localized Title", "remote", "sftp_save"},
		{"远端规则保存", "rule", "remote_rule_save"},
		{"remote_rule_save", "rule", "remote_rule_save"},
		{"Remote Rule Save", "rule", "remote_rule_save"},
		{"Remote-Regel-Speicherung", "rule", "remote_rule_save"},
		{"Bulk Rule Sync", "rule", "rule_sync_all"},
		{"MCP-Vollsync", "mcp", "mcp_sync_all"},
	}
	for _, tc := range cases {
		if got := NormalizeActionCode(tc.action, tc.category); got != tc.want {
			t.Errorf("NormalizeActionCode(%q, %q) = %q, want %q", tc.action, tc.category, got, tc.want)
		}
	}
	// 守卫：全部 16 种语种的远端规则保存文案均须准确还原为 remote_rule_save，不可退化为普通 rule_save
	for _, loc := range i18n.SupportedLocales {
		lbl := i18n.BundleFor(loc.Tag).T("t_history_action_remote_rule_save")
		if got := NormalizeActionCode(lbl, "rule"); got != "remote_rule_save" {
			t.Errorf("[%s] NormalizeActionCode(%q, \"rule\") = %q, want remote_rule_save", loc.Tag, lbl, got)
		}
	}
}

func TestBuildCompactDiffLargeFileSmallEditsUsesMyers(t *testing.T) {
	oldLines := make([]string, 600)
	newLines := make([]string, 600)
	for i := 0; i < 600; i++ {
		line := fmt.Sprintf("key_%03d = \"value_%03d\"", i, i)
		oldLines[i] = line
		newLines[i] = line
	}
	// 首尾各改 1 行：旧版 O(M*N) DP 会因 600*600 > 160000 退化为 +600 -600；Myers 必须精确算出 +2 -2
	newLines[2] = `key_002 = "updated_top"`
	newLines[597] = `key_597 = "updated_bottom"`

	diffText, add, del := BuildCompactDiff(strings.Join(oldLines, "\n"), strings.Join(newLines, "\n"), 60)
	if add != 2 || del != 2 {
		t.Fatalf("expected exact +2 -2 diff on 600-line file, got +%d -%d\n%s", add, del, diffText)
	}
	if !strings.Contains(diffText, `+ key_002 = "updated_top"`) || !strings.Contains(diffText, `+ key_597 = "updated_bottom"`) {
		t.Fatalf("expected both top and bottom edits in compact diff:\n%s", diffText)
	}
	if strings.Contains(diffText, "其余差异已省略") {
		t.Fatalf("unexpected truncation for 2-line diff:\n%s", diffText)
	}
}

func TestBuildFullDiffIncludesEveryChangedLine(t *testing.T) {
	before := strings.Repeat("old\n", 60001)
	after := strings.Repeat("new\n", 60001)
	text, added, removed := BuildFullDiff(before, after)
	if added != 60001 || removed != 60001 || strings.Count(text, "- old") != removed || strings.Count(text, "+ new") != added {
		t.Fatalf("full diff lost lines: +%d -%d, output lines %d", added, removed, strings.Count(text, "\n")+1)
	}
	if strings.Contains(text, "其余差异已省略") {
		t.Fatal("full diff must not truncate changed lines")
	}
	preview, previewAdded, previewRemoved := BuildCompactDiff(before, after, 10)
	if previewAdded != added || previewRemoved != removed || !strings.Contains(preview, "其余差异已省略") {
		t.Fatal("compact preview must retain its explicit output limit and complete totals")
	}
}

func TestDeleteAndClearChangeLogsWithOptionalOrphanSnapshotCleanup(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	snapDir := filepath.Join(tmp, "snapshots")
	outsideFile := filepath.Join(tmp, "outside_secret.txt")
	target := filepath.Join(tmp, "settings.json")

	if err := os.WriteFile(outsideFile, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	snap1, err := CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`{"v":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	snap2, err := CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	base, ok := GetBaselineSnapshot(snapDir, "claude", target)
	if !ok {
		t.Fatal("expected baseline snapshot created")
	}

	r1, err := AppendChangeLog(tmp, ChangeRecord{
		ID:           "chg-del-1",
		Category:     "config",
		Action:       "visual_save",
		AgentID:      "claude",
		TargetPath:   target,
		SnapshotPath: snap1.SnapPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := AppendChangeLog(tmp, ChangeRecord{
		ID:           "chg-del-2",
		Category:     "config",
		Action:       "visual_save",
		AgentID:      "claude",
		TargetPath:   target,
		SnapshotPath: snap2.SnapPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	// r3 shares snap2 AND also carries adversarial paths (baseline, target, outsideFile) that must NEVER be deleted
	r3, err := AppendChangeLog(tmp, ChangeRecord{
		ID:           "chg-del-3",
		Category:     "rollback",
		Action:       "rollback",
		AgentID:      "claude",
		TargetPath:   target,
		SnapshotPath: snap2.SnapPath,
		Files: []RollbackFileEntry{
			{TargetPath: target, SnapshotPath: base.SnapPath, ExistedBefore: true},
			{TargetPath: target, SnapshotPath: target, ExistedBefore: true},
			{TargetPath: target, SnapshotPath: outsideFile, ExistedBefore: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Default delete (DeleteOrphanSnapshots=false) deletes r1 record only and keeps snap1 intact.
	prev1, err := PreviewOrphanSnapshots(tmp, snapDir, []string{r1.ID}, false)
	if err != nil || prev1.Count != 1 || prev1.TotalBytes == 0 {
		t.Fatalf("unexpected orphan preview for r1: err=%v prev=%+v", err, prev1)
	}
	res1, err := DeleteChangeLogsWithOptions(tmp, []string{r1.ID, "nonexistent"}, ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: false,
	})
	if err != nil || res1.RecordsDeleted != 1 || res1.SnapshotsDeleted != 0 {
		t.Fatalf("unexpected delete r1 result: err=%v res=%+v", err, res1)
	}
	if _, err := os.Stat(snap1.SnapPath); err != nil {
		t.Fatalf("snap1 must remain intact when DeleteOrphanSnapshots=false: %v", err)
	}

	// 2. Deleting r2 with DeleteOrphanSnapshots=true MUST NOT delete snap2 because r3 still references snap2!
	prev2, err := PreviewOrphanSnapshots(tmp, snapDir, []string{r2.ID}, false)
	if err != nil || prev2.Count != 0 {
		t.Fatalf("shared snap2 must not be reported as orphan: err=%v prev=%+v", err, prev2)
	}
	res2, err := DeleteChangeLogsWithOptions(tmp, []string{r2.ID}, ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: true,
	})
	if err != nil || res2.RecordsDeleted != 1 || res2.SnapshotsDeleted != 0 {
		t.Fatalf("unexpected delete r2 result: err=%v res=%+v", err, res2)
	}
	if _, err := os.Stat(snap2.SnapPath); err != nil {
		t.Fatalf("snap2 still referenced by r3 must remain on disk: %v", err)
	}

	// 3. Clearing remaining r3 with DeleteOrphanSnapshots=true deletes ONLY snap2, never baseline/target/outsideFile!
	prev3, err := PreviewOrphanSnapshots(tmp, snapDir, nil, true)
	if err != nil || prev3.Count != 1 {
		t.Fatalf("expected only snap2 eligible for cleanup on clear all, got err=%v prev=%+v", err, prev3)
	}
	res3, err := ClearChangeLogsWithOptions(tmp, ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: true,
	})
	if err != nil || res3.RecordsDeleted != 1 || res3.SnapshotsDeleted != 1 || res3.SnapshotBytesFreed <= 0 {
		t.Fatalf("unexpected clear result: err=%v res=%+v", err, res3)
	}
	if _, err := os.Stat(snap2.SnapPath); !os.IsNotExist(err) {
		t.Fatalf("expected unreferenced snap2 deleted, stat err=%v", err)
	}
	for _, mustKeep := range []string{base.SnapPath, target, outsideFile, snap1.SnapPath} {
		if _, err := os.Stat(mustKeep); err != nil {
			t.Fatalf("protected path %s must NEVER be deleted: %v", mustKeep, err)
		}
	}
	_ = r3
	after, err := ListChangeLogs(tmp, 20)
	if err != nil || len(after) != 0 {
		t.Fatalf("expected empty changelog after clear, err=%v len=%d", err, len(after))
	}
}

func TestOrphanSnapshotCleanupNormalizesRelativeAndAbsolutePaths(t *testing.T) {
	// Uses os.Chdir to exercise genuine relative vs absolute path references; do not run in parallel.
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	snapDir := filepath.Join(tmp, "snapshots")
	target := filepath.Join(tmp, "settings.json")
	if err := os.WriteFile(target, []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	absSnap, err := filepath.Abs(snap.SnapPath)
	if err != nil {
		t.Fatal(err)
	}
	relSnap, err := filepath.Rel(tmp, absSnap)
	if err != nil || filepath.IsAbs(relSnap) {
		t.Fatalf("expected relative path, got %q (err=%v)", relSnap, err)
	}

	// Direction A: deleted record holds absolute path, surviving record holds relative path.
	dataA := filepath.Join(tmp, "dir_a")
	rAbs, err := AppendChangeLog(dataA, ChangeRecord{
		ID:           "chg-abs",
		Category:     "config",
		Action:       "visual_save",
		AgentID:      "claude",
		TargetPath:   target,
		SnapshotPath: absSnap,
	})
	if err != nil {
		t.Fatal(err)
	}
	rRel, err := AppendChangeLog(dataA, ChangeRecord{
		ID:           "chg-rel",
		Category:     "config",
		Action:       "visual_save",
		AgentID:      "claude",
		TargetPath:   filepath.Join(tmp, "other_a.json"),
		SnapshotPath: relSnap,
	})
	if err != nil {
		t.Fatal(err)
	}

	prevA, err := PreviewOrphanSnapshots(dataA, snapDir, []string{rAbs.ID}, false)
	if err != nil || prevA.Count != 0 {
		t.Fatalf("snapshot still referenced via relative path must not be orphaned: err=%v prev=%+v", err, prevA)
	}
	resA, err := DeleteChangeLogsWithOptions(dataA, []string{rAbs.ID}, ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: true,
	})
	if err != nil || resA.RecordsDeleted != 1 || resA.SnapshotsDeleted != 0 {
		t.Fatalf("unexpected delete result (abs deleted, rel kept): err=%v res=%+v", err, resA)
	}
	if _, err := os.Stat(absSnap); err != nil {
		t.Fatalf("shared snapshot must remain on disk: %v", err)
	}
	_ = rRel

	// Direction B: deleted record holds relative path, surviving record holds absolute path.
	dataB := filepath.Join(tmp, "dir_b")
	rRel2, err := AppendChangeLog(dataB, ChangeRecord{
		ID:           "chg-rel-2",
		Category:     "config",
		Action:       "visual_save",
		AgentID:      "claude",
		TargetPath:   filepath.Join(tmp, "other_b.json"),
		SnapshotPath: relSnap,
	})
	if err != nil {
		t.Fatal(err)
	}
	rAbs2, err := AppendChangeLog(dataB, ChangeRecord{
		ID:           "chg-abs-2",
		Category:     "config",
		Action:       "visual_save",
		AgentID:      "claude",
		TargetPath:   filepath.Join(tmp, "other_b2.json"),
		SnapshotPath: absSnap,
	})
	if err != nil {
		t.Fatal(err)
	}
	prevB, err := PreviewOrphanSnapshots(dataB, snapDir, []string{rRel2.ID}, false)
	if err != nil || prevB.Count != 0 {
		t.Fatalf("snapshot still referenced via absolute path must not be orphaned: err=%v prev=%+v", err, prevB)
	}
	resB, err := DeleteChangeLogsWithOptions(dataB, []string{rRel2.ID}, ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: true,
	})
	if err != nil || resB.RecordsDeleted != 1 || resB.SnapshotsDeleted != 0 {
		t.Fatalf("unexpected delete result (rel deleted, abs kept): err=%v res=%+v", err, resB)
	}
	if _, err := os.Stat(absSnap); err != nil {
		t.Fatalf("shared snapshot must remain on disk (reverse direction): %v", err)
	}

	// Direction C: deleting both relative & absolute references at once deduplicates to 1 orphan and deletes it cleanly.
	if _, err := AppendChangeLog(dataB, ChangeRecord{
		ID:           "chg-rel-dup",
		Category:     "config",
		Action:       "visual_save",
		AgentID:      "claude",
		TargetPath:   filepath.Join(tmp, "other_b3.json"),
		SnapshotPath: relSnap,
	}); err != nil {
		t.Fatal(err)
	}
	prevC, err := PreviewOrphanSnapshots(dataB, snapDir, []string{rAbs2.ID, "chg-rel-dup"}, false)
	if err != nil || prevC.Count != 1 {
		t.Fatalf("expected deduplicated orphan count 1, got err=%v prev=%+v", err, prevC)
	}
	resC, err := DeleteChangeLogsWithOptions(dataB, []string{rAbs2.ID, "chg-rel-dup"}, ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: true,
	})
	if err != nil || resC.RecordsDeleted != 2 || resC.SnapshotsDeleted != 1 {
		t.Fatalf("expected 2 records + 1 deduplicated snapshot deleted, got err=%v res=%+v", err, resC)
	}
	if _, err := os.Stat(absSnap); !os.IsNotExist(err) {
		t.Fatalf("expected unreferenced snapshot deleted once all aliases removed, stat err=%v", err)
	}
}

func TestDeleteIntermediateChangeRecordPreservesPredecessorAfterStateAndSnapshot(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	snapDir := filepath.Join(tmp, "snapshots")
	target := filepath.Join(tmp, "settings.json")

	// Sequential edits A (v0->v1), B (v1->v2), C (v2->v3)
	if err := os.WriteFile(target, []byte("v0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapA, err := CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapB, err := CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapC, err := CreateSnapshot(snapDir, "claude", target, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("v3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base, ok := GetBaselineSnapshot(snapDir, "claude", target)
	if !ok {
		t.Fatal("expected baseline snapshot")
	}

	t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	if _, err := AppendChangeLog(tmp, ChangeRecord{
		ID: "chg-a", Timestamp: t0, Category: "config", Action: "visual_save", AgentID: "claude",
		TargetPath: target, SnapshotPath: snapA.SnapPath,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendChangeLog(tmp, ChangeRecord{
		ID: "chg-b", Timestamp: t0.Add(time.Minute), Category: "config", Action: "visual_save", AgentID: "claude",
		TargetPath: target, SnapshotPath: snapB.SnapPath,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendChangeLog(tmp, ChangeRecord{
		ID: "chg-c", Timestamp: t0.Add(2 * time.Minute), Category: "config", Action: "visual_save", AgentID: "claude",
		TargetPath: target, SnapshotPath: snapC.SnapPath,
	}); err != nil {
		t.Fatal(err)
	}

	// Deleting middle record B must recognize snapB is handed off to A -> 0 orphan snapshots.
	prevB, err := PreviewOrphanSnapshots(tmp, snapDir, []string{"chg-b"}, false)
	if err != nil || prevB.Count != 0 {
		t.Fatalf("snapB is still required for A's full diff, expected 0 orphans, got err=%v prev=%+v", err, prevB)
	}
	resB, err := DeleteChangeLogsWithOptions(tmp, []string{"chg-b"}, ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: true,
	})
	if err != nil || resB.RecordsDeleted != 1 || resB.SnapshotsDeleted != 0 {
		t.Fatalf("unexpected delete B result: err=%v res=%+v", err, resB)
	}
	if _, err := os.Stat(snapB.SnapPath); err != nil {
		t.Fatalf("snapB must remain on disk while A needs it: %v", err)
	}
	if len(resB.UpdatedRecords) != 1 || resB.UpdatedRecords[0].ID != "chg-a" {
		t.Fatalf("expected chg-a updated with after-state handoff, got %+v", resB.UpdatedRecords)
	}
	if len(resB.UpdatedRecords[0].Files) != 1 ||
		resB.UpdatedRecords[0].Files[0].AfterState != ChangeAfterStateSnapshot ||
		resB.UpdatedRecords[0].Files[0].AfterSnapshotPath != snapB.SnapPath {
		t.Fatalf("unexpected chg-a handed-off files: %+v", resB.UpdatedRecords[0].Files)
	}

	// Reload from disk and verify handoff persisted cleanly.
	loaded, err := ListChangeLogs(tmp, 20)
	if err != nil || len(loaded) != 2 || loaded[1].ID != "chg-a" {
		t.Fatalf("unexpected remaining records: err=%v loaded=%+v", err, loaded)
	}
	if len(loaded[1].Files) != 1 ||
		loaded[1].Files[0].AfterState != ChangeAfterStateSnapshot ||
		loaded[1].Files[0].AfterSnapshotPath != snapB.SnapPath ||
		!loaded[1].CanRollback {
		t.Fatalf("persisted chg-a handoff mismatch: %+v", loaded[1])
	}

	// Once A is also deleted with DeleteOrphanSnapshots=true, BOTH snapA and snapB are freed while snapC/base/target survive.
	prevA, err := PreviewOrphanSnapshots(tmp, snapDir, []string{"chg-a"}, false)
	if err != nil || prevA.Count != 2 {
		t.Fatalf("expected 2 orphans (snapA+snapB) when deleting A, got err=%v prev=%+v", err, prevA)
	}
	resA, err := DeleteChangeLogsWithOptions(tmp, []string{"chg-a"}, ChangeLogDeleteOptions{
		SnapDir:               snapDir,
		DeleteOrphanSnapshots: true,
	})
	if err != nil || resA.RecordsDeleted != 1 || resA.SnapshotsDeleted != 2 {
		t.Fatalf("expected 1 record + 2 snapshots (snapA+snapB) deleted, got err=%v res=%+v", err, resA)
	}
	for _, removed := range []string{snapA.SnapPath, snapB.SnapPath} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted once A removed, stat err=%v", removed, err)
		}
	}
	for _, kept := range []string{snapC.SnapPath, base.SnapPath, target} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s preserved, err=%v", kept, err)
		}
	}
}

func TestDeleteChangeLogsKeepsVersionAcrossDeletionOrders(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		batches [][]string
	}{
		{"batch", [][]string{{"b", "c"}}},
		{"old_to_new", [][]string{{"b"}, {"c"}}},
		{"new_to_old", [][]string{{"c"}, {"b"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			snapDir := filepath.Join(root, "snapshots")
			if err := os.MkdirAll(snapDir, 0o755); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(root, "config.txt")
			for i, id := range []string{"a", "b", "c", "d"} {
				path := filepath.Join(snapDir, id+".txt")
				if err := os.WriteFile(path, []byte("before_"+id), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := AppendChangeLog(root, ChangeRecord{
					ID: id, Timestamp: time.Unix(int64(i+1), 0), TargetPath: target, SnapshotPath: path,
				}); err != nil {
					t.Fatal(err)
				}
			}
			for _, ids := range tc.batches {
				if _, err := DeleteChangeLogsWithOptions(root, ids, ChangeLogDeleteOptions{
					SnapDir: snapDir, DeleteOrphanSnapshots: true,
				}); err != nil {
					t.Fatal(err)
				}
			}
			records, err := ListChangeLogs(root, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(records) != 2 || records[0].ID != "d" || records[1].ID != "a" {
				t.Fatalf("wrong survivors: %+v", records)
			}
			a := records[1]
			if len(a.Files) != 1 || a.Files[0].AfterState != ChangeAfterStateSnapshot {
				t.Fatalf("missing preserved after version: %+v", a)
			}
			after, err := os.ReadFile(a.Files[0].AfterSnapshotPath)
			if err != nil || string(after) != "before_b" {
				t.Fatalf("A's original after version changed: %q, %v", after, err)
			}
			if _, err := os.Stat(filepath.Join(snapDir, "c.txt")); !os.IsNotExist(err) {
				t.Fatalf("unused C snapshot should be reclaimed: %v", err)
			}
		})
	}
}

func TestDeleteChangeLogsRetainsEachFileAfterState(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	snapDir := filepath.Join(root, "snapshots")
	if err := os.MkdirAll(snapDir, 0o755); err != nil {
		t.Fatal(err)
	}
	first, second, third := filepath.Join(root, "first.txt"), filepath.Join(root, "second.txt"), filepath.Join(root, "third.txt")
	aSnap, bSnap := filepath.Join(snapDir, "a.txt"), filepath.Join(snapDir, "b.txt")
	for _, path := range []string{aSnap, bSnap} {
		if err := os.WriteFile(path, []byte(path), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := ChangeRecord{ID: "a", Timestamp: time.Unix(1, 0), Files: []RollbackFileEntry{
		{TargetPath: first, SnapshotPath: aSnap, ExistedBefore: true},
		{TargetPath: second, ExistedBefore: false},
		{TargetPath: third, SnapshotPath: aSnap, ExistedBefore: true},
	}}
	b := ChangeRecord{ID: "b", Timestamp: time.Unix(2, 0), Files: []RollbackFileEntry{
		{TargetPath: first, SnapshotPath: bSnap, ExistedBefore: true},
		{TargetPath: second, ExistedBefore: false},
		{TargetPath: third, SnapshotPath: filepath.Join(snapDir, "missing.txt"), ExistedBefore: true},
	}}
	for _, rec := range []ChangeRecord{a, b} {
		if _, err := AppendChangeLog(root, rec); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := DeleteChangeLogsWithOptions(root, []string{"b"}, ChangeLogDeleteOptions{
		SnapDir: snapDir, DeleteOrphanSnapshots: true,
	}); err != nil {
		t.Fatal(err)
	}
	records, err := ListChangeLogs(root, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || len(records[0].Files) != 3 {
		t.Fatalf("wrong survivors: %+v", records)
	}
	files := records[0].Files
	if files[0].AfterState != ChangeAfterStateSnapshot || files[0].AfterSnapshotPath != bSnap ||
		files[1].AfterState != ChangeAfterStateAbsent || files[2].AfterState != ChangeAfterStateMissing {
		t.Fatalf("per-file versions lost: %+v", files)
	}
}
