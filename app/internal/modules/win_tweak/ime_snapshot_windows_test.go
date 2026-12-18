//go:build windows

package wintweak

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	winreg "golang.org/x/sys/windows/registry"
)

// 在真实 Windows PowerShell 进程中建立强类型列表，仅替换读取与落地的边界。
// 未调用系统语言写入命令，生产序列化、反序列化及合并逻辑原样执行。
func memoryLanguagePS(tags []string) func(context.Context, string, any) error {
	return func(ctx context.Context, body string, out any) error {
		var pre strings.Builder
		fmt.Fprintf(&pre, "$script:model=New-WinUserLanguageList -Language %s\n", psQuote(tags[0]))
		for _, tag := range tags[1:] {
			fmt.Fprintf(&pre, "$script:model.Add(%s)\n", psQuote(tag))
		}
		pre.WriteString(`
function Read-MemoryLanguages { return ,$script:model }
function Save-MemoryLanguages($LanguageList,[switch]$Force) { $script:model=$LanguageList }
function Read-MemoryCulture { return @{ Name='en-US' } }
function Reject-Write { throw 'Unexpected language override' }
`)
		body = strings.NewReplacer("Get-WinUserLanguageList", "Read-MemoryLanguages", "Set-WinUserLanguageList", "Save-MemoryLanguages", "Get-UICulture", "Read-MemoryCulture", "Set-WinUILanguageOverride", "Reject-Write", "Set-WinDefaultInputMethodOverride", "Reject-Write").Replace(body)
		if strings.Contains(strings.ToLower(body), "set-win") {
			return errors.New("unsandboxed language write")
		}
		return runUserContextPSJSON(ctx, pre.String()+body, out)
	}
}

func TestWindowsPowerShellIMELanguageRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	for _, tags := range [][]string{{"zh-Hans-CN", "zh-Hant-TW"}, {"en-US", "zh-Hans-CN", "zh-Hant-HK", "zh-Hant-TW"}, {"zh-Hant-TW", "zh-Hans-CN", "en-US"}} {
		t.Run(strings.Join(tags, "_"), func(t *testing.T) {
			scope := imeCleanupScope{languagePS: memoryLanguagePS(tags), UseWinLangCmdlets: true}
			rows, err := queryIMELanguages(ctx, scope)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != len(tags) {
				t.Fatalf("language list collapsed: %+v", rows)
			}
			var before imeImage
			var kept []IMERemovedLangEntry
			for i, row := range rows {
				if row.LanguageTag != tags[i] || row.OriginalIndex != i || len(row.InputMethodTips) != 1 {
					t.Fatalf("invalid row %d: %+v", i, row)
				}
				before.Languages = append(before.Languages, row.LanguageTag)
				if IsTraditionalChineseLangTag(row.LanguageTag) {
					before.Win = append(before.Win, row)
				} else {
					kept = append(kept, row)
				}
			}
			after := imeImage{Languages: slices.DeleteFunc(slices.Clone(tags), IsTraditionalChineseLangTag)}
			cleanReq, err := imeListRequest(before, after, rows, true)
			if err != nil {
				t.Fatal(err)
			}
			if err := applyIMELanguages(ctx, scope, cleanReq); err != nil {
				t.Fatal(err)
			}
			scope.languagePS = memoryLanguagePS(after.Languages)
			restoreReq, err := imeListRequest(after, before, kept, false)
			if err != nil {
				t.Fatal(err)
			}
			if err := applyIMELanguages(ctx, scope, restoreReq); err != nil {
				t.Fatal(err)
			}
			if len(tags) == 2 {
				restoreReq.Target[1].InputMethodTips = []string{}
				restoreReq.Target[1].Handwriting = false
				restoreReq.Target[1].Spellchecking = false
				if err := applyIMELanguages(ctx, scope, restoreReq); err != nil {
					t.Fatal(err)
				}
				scope.languagePS = memoryLanguagePS([]string{"zh-Hans-CN", "ja-JP"})
				if err := applyIMELanguages(ctx, scope, restoreReq); err == nil {
					t.Fatal("unconfirmed change was accepted")
				}
			}
		})
	}
}

func seedIMELanguages(t *testing.T, s imeCleanupScope, tags ...string) {
	t.Helper()
	if err := writeRegMultiStringsChecked(winreg.CURRENT_USER, s.UserProfilePath, "Languages", tags); err != nil {
		t.Fatal(err)
	}
}

func assertIMELanguages(t *testing.T, s imeCleanupScope, tags ...string) {
	t.Helper()
	values, ok := readRegMultiOrSingleStrings(winreg.CURRENT_USER, s.UserProfilePath, "Languages")
	if !ok || !slices.Equal(values, tags) {
		t.Fatalf("expected %v, got %v", tags, values)
	}
}

func TestIMEConflictAndUndoRoundTrip(t *testing.T) {
	_, s := newIsolatedIMERegistryScope(t)
	dir := t.TempDir()
	ctx := context.Background()
	wb := &windowsBackend{}
	seedIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW", "en-US", "zh-Hant-HK")
	tw := s.UserProfilePath + `\zh-Hant-TW`
	if err := wb.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: tw, Name: "Old", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: s.UserProfilePath, Name: "InputMethodOverride", Kind: RegSZ, StringValue: "0404:00000404"},
		{Root: "HKCU", Path: s.UserProfilePath, Name: "WindowsOverride", Kind: RegSZ, StringValue: "zh-Hant-TW"},
		{Root: "HKCU", Path: s.PreloadPath, Name: "1", Kind: RegSZ, StringValue: "00000804"},
		{Root: "HKCU", Path: s.PreloadPath, Name: "2", Kind: RegSZ, StringValue: "00000404"},
		{Root: "HKCU", Path: s.PreloadPath, Name: "3", Kind: RegSZ, StringValue: "00000c04"},
	}); err != nil {
		t.Fatal(err)
	}
	clean, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, probeExtraTraditionalIMEScoped(s))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := readIMESnapshot(clean.SnapshotMeta.SnapPath)
	if err != nil {
		t.Fatal(err)
	}
	assertIMELanguages(t, s, "zh-Hans-CN", "en-US")
	seedIMELanguages(t, s, "zh-Hans-CN", "en-US", "ja-JP", "zh-Hant-TW")
	if err := wb.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: tw, Name: "New", Kind: RegDWORD, DWORDValue: 5},
		{Root: "HKCU", Path: s.UserProfilePath, Name: "InputMethodOverride", Kind: RegSZ, StringValue: "0409:00000409"},
		{Root: "HKCU", Path: s.UserProfilePath, Name: "WindowsOverride", Kind: RegSZ, StringValue: "en-US"},
		{Root: "HKCU", Path: s.PreloadPath, Name: "2", Kind: RegSZ, StringValue: "00000411"},
	}); err != nil {
		t.Fatal(err)
	}
	modified, _, err := readIMEState(s)
	if err != nil {
		t.Fatal(err)
	}
	res, err := restoreExtraTraditionalIMEScoped(ctx, clean.SnapshotMeta.SnapPath, dir, s)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Skipped, []string{"zh-Hant-TW", "WindowsOverride", "InputMethodOverride"}) || !strings.Contains(res.Notice(), "zh-Hant-TW") {
		t.Fatalf("wrong skipped items %+v", res)
	}
	assertIMELanguages(t, s, "zh-Hans-CN", "en-US", "ja-JP", "zh-Hant-HK", "zh-Hant-TW")
	restored, _, err := readIMEState(s)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored.Trees, modified.Trees) || !reflect.DeepEqual(restored.InputOverride, modified.InputOverride) || !reflect.DeepEqual(restored.WindowsOverride, modified.WindowsOverride) {
		t.Fatal("manual choices overwritten")
	}
	if p, e := latestIMESnapshot(dir, snap.Owner, ""); p != "" || e != nil {
		t.Fatalf("consumed cleanup reappeared %q %v", p, e)
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, clean.SnapshotMeta.SnapPath, dir, s); err == nil {
		t.Fatal("duplicate rollback accepted")
	}
	redo, err := restoreExtraTraditionalIMEScoped(ctx, res.SnapshotMeta.SnapPath, dir, s)
	if err != nil {
		t.Fatal(err)
	}
	now, _, err := readIMEState(s)
	if err != nil || !sameIMEState(now, modified) {
		t.Fatalf("undo rollback: %+v vs %+v (%v)", now, modified, err)
	}
	if p, e := latestIMESnapshot(dir, snap.Owner, ""); p != redo.SnapshotMeta.SnapPath || e != nil {
		t.Fatalf("wanted latest redo, got %q %v", p, e)
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, redo.SnapshotMeta.SnapPath, dir, s); err != nil {
		t.Fatal(err)
	}
	now, _, err = readIMEState(s)
	if err != nil || !sameIMEState(now, restored) {
		t.Fatalf("rollback redo failed: %v", err)
	}
}

func TestIMESnapshotAndReadFailuresBlockWrites(t *testing.T) {
	_, s := newIsolatedIMERegistryScope(t)
	dir := t.TempDir()
	ctx := context.Background()
	seedIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW")
	st := probeExtraTraditionalIMEScoped(s)
	seedIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW", "zh-Hant-HK")
	if _, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, st); err == nil {
		t.Fatal("stale confirmation accepted")
	}
	assertIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW", "zh-Hant-HK")
	bad := filepath.Join(dir, "file")
	if err := os.WriteFile(bad, []byte("unavailable"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, blocked := range []string{"", bad} {
		if _, err := cleanExtraTraditionalIMEScoped(ctx, blocked, s, probeExtraTraditionalIMEScoped(s)); err == nil {
			t.Fatal("applied without backup")
		}
		assertIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW", "zh-Hant-HK")
	}
	clean, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, probeExtraTraditionalIMEScoped(s))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, clean.SnapshotMeta.SnapPath, bad, s); err == nil {
		t.Fatal("rollback without backup")
	}
	assertIMELanguages(t, s, "zh-Hans-CN")
	if err := (&windowsBackend{}).ApplyRegOps([]RegOp{{Root: "HKCU", Path: s.UserProfilePath, Name: "Languages", Kind: RegDWORD, DWORDValue: 7}}); err != nil {
		t.Fatal(err)
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, clean.SnapshotMeta.SnapPath, dir, s); err == nil {
		t.Fatal("rollback despite read error")
	}
	v, err := (&windowsBackend{}).ReadRegValue("HKCU", s.UserProfilePath, "Languages")
	if err != nil || v.DWORDValue != 7 {
		t.Fatalf("failed read destroyed existing data: %v %v", v, err)
	}
}

func TestIMEHistoryUsesLatestEligibleCleanup(t *testing.T) {
	_, s := newIsolatedIMERegistryScope(t)
	ctx := context.Background()
	dir := t.TempDir()
	legacy, err := appcfg.CreateRawSnapshotBytes(dir, "win11_tweak", legacyIMETargetPath, ".ime_cleanup.json", []byte(`{"schemaVersion":1}`), 20)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := imeOwner(s)
	if err != nil {
		t.Fatal(err)
	}
	if p, e := latestIMESnapshot(dir, owner, ""); p != "" || e == nil {
		t.Fatal("unsafe old snapshot offered")
	}
	seedIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW")
	if _, err := restoreExtraTraditionalIMEScoped(ctx, legacy.SnapPath, dir, s); err == nil {
		t.Fatal("legacy snapshot accepted")
	}
	first, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, probeExtraTraditionalIMEScoped(s))
	if err != nil {
		t.Fatal(err)
	}
	seedIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-HK")
	second, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, probeExtraTraditionalIMEScoped(s))
	if err != nil {
		t.Fatal(err)
	}
	if p, e := latestIMESnapshot(dir, owner, ""); p != second.SnapshotMeta.SnapPath || e != nil {
		t.Fatalf("picked wrong snapshot %s %v", p, e)
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, second.SnapshotMeta.SnapPath, dir, s); err != nil {
		t.Fatal(err)
	}
	assertIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-HK")
	if p, e := latestIMESnapshot(dir, owner, ""); p != first.SnapshotMeta.SnapPath || e != nil {
		t.Fatalf("wrong remaining snapshot %s %v", p, e)
	}
	if data, e := os.ReadFile(legacy.SnapPath); e != nil || string(data) != `{"schemaVersion":1}` {
		t.Fatal("legacy snapshot changed")
	}
}
