package appcfg

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
