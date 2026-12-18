//go:build windows

package wintweak

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	winreg "golang.org/x/sys/windows/registry"
)

func TestIMESandboxCustomDACLAndOverrideOnly(t *testing.T) {
	_, s := newIsolatedIMERegistryScope(t)
	s.OverrideActiveUIID = 0x0409
	ctx := context.Background()
	dir := t.TempDir()
	wb := &windowsBackend{}
	seedIMELanguages(t, s, "en-US", "zh-Hans-CN")
	if err := wb.ApplyRegOps([]RegOp{{Root: "HKCU", Path: s.UserProfilePath, Name: "InputMethodOverride", Kind: RegSZ, StringValue: "0404:00000404"}}); err != nil {
		t.Fatal(err)
	}
	st := probeExtraTraditionalIMEScoped(s)
	if !st.HasExtraTraditional || st.InputMethodOverride != "0404:00000404" {
		t.Fatalf("override-only not detected: %+v", st)
	}
	clean, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, st)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := wb.ReadRegValue("HKCU", s.UserProfilePath, "InputMethodOverride"); v.ValExisted {
		t.Fatal("stale override not removed")
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, clean.SnapshotMeta.SnapPath, dir, s); err != nil {
		t.Fatal(err)
	}
	if v, _ := wb.ReadRegValue("HKCU", s.UserProfilePath, "InputMethodOverride"); v.StringValue != "0404:00000404" {
		t.Fatal("override not restored")
	}
	assertIMELanguages(t, s, "en-US", "zh-Hans-CN")
	path := s.UserProfilePath + `\zh-Hant-HK`
	if err := wb.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: s.UserProfilePath, Name: "WindowsOverride", Kind: RegSZ, StringValue: "zh-Hant-HK"},
		{Root: "HKCU", Path: path, Name: "0C04:00000C04", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: s.PreloadPath, Name: "OtherSetting", Kind: RegSZ, StringValue: "user property"},
		{Root: "HKCU", Path: s.PreloadPath, Name: "1", Kind: RegSZ, StringValue: "00000c04"},
	}); err != nil {
		t.Fatal(err)
	}
	owner, err := imeOwner(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreIMEDACL(path, "D:P(A;CI;KA;;;"+owner+")(A;CI;KA;;;SY)"); err != nil {
		t.Fatal(err)
	}
	before, err := readIMETree(wb, path)
	if err != nil {
		t.Fatal(err)
	}
	clean, err = cleanExtraTraditionalIMEScoped(ctx, dir, s, probeExtraTraditionalIMEScoped(s))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := wb.ReadRegValue("HKCU", s.UserProfilePath, "WindowsOverride"); v.StringValue != "en-US" {
		t.Fatalf("display fell back to %q", v.StringValue)
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, clean.SnapshotMeta.SnapPath, dir, s); err != nil {
		t.Fatal(err)
	}
	restored, err := readIMETree(wb, path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, restored) {
		t.Fatal("custom protected registry permissions were not restored")
	}
	if v, _ := wb.ReadRegValue("HKCU", s.PreloadPath, "OtherSetting"); v.StringValue != "user property" {
		t.Fatal("non-numeric registry property was modified")
	}
}

func TestIMEGuardedLegacyAndInvalidSnapshots(t *testing.T) {
	dir := t.TempDir()
	_, s := newIsolatedIMERegistryScope(t)
	ctx := context.Background()
	be := NewDemoBackend()
	svc := NewService(be, dir, "", 10)
	prev := rollbackBackendFactory
	rollbackBackendFactory = func() Backend { return be }
	defer func() { rollbackBackendFactory = prev }()
	for _, p := range []string{`Control Panel\International\User Profile`, `Keyboard Layout\Preload`, `Software\Microsoft\CTF`} {
		old := SnapshotPayload{SchemaVersion: 2, RegTrees: []RegTreeSnapshot{{Root: "HKCU", Path: p}}}
		meta, err := saveWinTweakSnapshot(dir, old, 10)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.RollbackFromSnapshot(ctx, be.System, meta.SnapPath); err == nil {
			t.Fatal("legacy full tree was not blocked")
		}
		if _, err := appcfg.RestoreBaseline(dir, t.TempDir(), "win11_tweak", "", "windows", "", SnapshotBucketTargetPath, 10); err == nil || !strings.Contains(err.Error(), legacyIMESnapshotError().Error()) {
			t.Fatalf("unsafe legacy baseline: %v", err)
		}
		if _, err := appcfg.RollbackChange(dir, t.TempDir(), appcfg.ChangeRecord{AgentID: "win11_tweak", TargetPath: SnapshotBucketTargetPath, SnapshotPath: meta.SnapPath}, 10); err == nil || !strings.Contains(err.Error(), legacyIMESnapshotError().Error()) {
			t.Fatalf("unsafe legacy cleanup from history: %v", err)
		}
		if _, err := os.Stat(meta.SnapPath); err != nil {
			t.Fatal("old file removed")
		}
	}
	seedIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW")
	res, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, probeExtraTraditionalIMEScoped(s))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := readIMESnapshot(res.SnapshotMeta.SnapPath)
	if err != nil {
		t.Fatal(err)
	}
	snap.Owner = "other"
	if err := finishIMERecord(res.SnapshotMeta, snap); err != nil {
		t.Fatal(err)
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, res.SnapshotMeta.SnapPath, dir, s); err == nil {
		t.Fatal("wrong account accepted")
	}
	assertIMELanguages(t, s, "zh-Hans-CN")
	snap.Owner, err = imeOwner(s)
	if err != nil {
		t.Fatal(err)
	}
	snap.Before.Win = []IMERemovedLangEntry{{LanguageTag: "zh-Hans-CN zh-Hant-TW"}}
	if err := finishIMERecord(res.SnapshotMeta, snap); err != nil {
		t.Fatal(err)
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, res.SnapshotMeta.SnapPath, dir, s); err == nil {
		t.Fatal("merged language tag accepted")
	}
	assertIMELanguages(t, s, "zh-Hans-CN")
}

func TestIMERealPSAndSandboxLifecycle(t *testing.T) {
	_, s := newIsolatedIMERegistryScope(t)
	dir := t.TempDir()
	ctx := context.Background()
	seedIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW", "en-US", "zh-Hant-HK")
	s.UseWinLangCmdlets = true
	s.languagePS = func(ctx context.Context, body string, dst any) error {
		input, ok := readRegMultiOrSingleStrings(winreg.CURRENT_USER, s.UserProfilePath, "Languages")
		if !ok {
			return errors.New("missing input")
		}
		if err := memoryLanguagePS(input)(ctx, body, dst); err != nil {
			return err
		}
		if strings.Contains(body, "Set-WinUserLanguageList") {
			out := dst.(*imeLanguageList)
			var tags []string
			for _, row := range out.Items {
				tags = append(tags, row.LanguageTag)
			}
			return writeRegMultiStringsChecked(winreg.CURRENT_USER, s.UserProfilePath, "Languages", tags)
		}
		return nil
	}
	res, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, probeExtraTraditionalIMEScoped(s))
	if err != nil {
		t.Fatal(err)
	}
	assertIMELanguages(t, s, "zh-Hans-CN", "en-US")
	snap, err := readIMESnapshot(res.SnapshotMeta.SnapPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Before.Win) != 2 || snap.Before.Win[0].OriginalIndex != 1 || snap.Before.Win[1].OriginalIndex != 3 || len(snap.After.Win) > 0 {
		t.Fatalf("incorrect delta %+v", snap.Before.Win)
	}
	seedIMELanguages(t, s, "zh-Hans-CN", "en-US", "ja-JP")
	rb, err := restoreExtraTraditionalIMEScoped(ctx, res.SnapshotMeta.SnapPath, dir, s)
	if err != nil {
		t.Fatal(err)
	}
	assertIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW", "en-US", "zh-Hant-HK", "ja-JP")
	if _, err := restoreExtraTraditionalIMEScoped(ctx, rb.SnapshotMeta.SnapPath, dir, s); err != nil {
		t.Fatal(err)
	}
	assertIMELanguages(t, s, "zh-Hans-CN", "en-US", "ja-JP")
}

func TestIMEUnreadableRequiredHotkeys(t *testing.T) {
	be := &imeReadErrorBackend{MemoryBackend: NewDemoBackend()}
	svc := NewService(be, t.TempDir(), "", 10)
	spec, _ := FindSpec("disable_ime_toggle_hotkeys")
	if err := be.ApplyRegOps(spec.ApplyOps["enabled"]); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"Hotkey", "Language Hotkey", "Layout Hotkey"} {
		be.broken = value
		st := svc.probeSpec(context.Background(), spec, be.System)
		if st.CurrentValue == "enabled" || st.ReadError == "" {
			t.Fatalf("unreadable %s was considered ready: %+v", value, st)
		}
	}
}

func TestIMEUncertainLayoutEnumerationAndConflictingRestore(t *testing.T) {
	_, s := newIsolatedIMERegistryScope(t)
	seedIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW")
	s.UnloadLiveHKLs = true
	s.unloadLayouts = func(allowed map[string]bool) (int, int, error) {
		if len(allowed) != 1 || !allowed["0404"] {
			t.Fatalf("unconfirmed layouts %v", allowed)
		}
		return 0, 0, errors.New("enumeration failed")
	}
	ctx := context.Background()
	dir := t.TempDir()
	res, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, probeExtraTraditionalIMEScoped(s))
	if err != nil || !res.LayoutStatusUnknown || !res.RequiresSignOut || res.Notice() == "" {
		t.Fatalf("unknown layout treated as success %+v %v", res, err)
	}
	seedIMELanguages(t, s, "en-US", "zh-Hans-CN", "zh-Hant-TW")
	rb, err := restoreExtraTraditionalIMEScoped(ctx, res.SnapshotMeta.SnapPath, dir, s)
	if err != nil || len(rb.Skipped) != 1 || rb.SnapshotMeta.SnapPath != "" {
		t.Fatalf("all-conflict must skip and report %+v %v", rb, err)
	}
	assertIMELanguages(t, s, "en-US", "zh-Hans-CN", "zh-Hant-TW")
}

type imeReadErrorBackend struct {
	*MemoryBackend
	broken string
}

func (b *imeReadErrorBackend) ReadRegValue(root, path, name string) (RegSnapshotValue, error) {
	if isKeyboardLayoutToggleOp(root, path) && name == b.broken {
		return RegSnapshotValue{}, errors.New("read failed")
	}
	return b.MemoryBackend.ReadRegValue(root, path, name)
}

func TestIMEProtectedSnapshotMustBeWritable(t *testing.T) {
	_, s := newIsolatedIMERegistryScope(t)
	dir := t.TempDir()
	ctx := context.Background()
	seedIMELanguages(t, s, "zh-Hans-CN", "zh-Hant-TW")
	res, err := cleanExtraTraditionalIMEScoped(ctx, dir, s, probeExtraTraditionalIMEScoped(s))
	if err != nil {
		t.Fatal(err)
	}
	all, err := appcfg.ListSnapshots(dir, "win11_tweak", IMECleanupTargetPath)
	if err != nil || len(all) != 2 || !all[0].IsBaseline {
		t.Fatalf("snapshot list: %v", err)
	}
	// 用沙盒内的目录冲突模拟保护备份落盘失败，不能继续写注册表。
	p := all[0].SnapPath
	if err := os.Rename(p, filepath.Join(dir, "saved-baseline")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := restoreExtraTraditionalIMEScoped(ctx, res.SnapshotMeta.SnapPath, dir, s); err == nil {
		t.Fatal("pre-backup failed but rollback proceeded")
	}
	assertIMELanguages(t, s, "zh-Hans-CN")
	if v, err := os.ReadFile(res.SnapshotMeta.SnapPath); err != nil || len(v) == 0 {
		t.Fatal("previous cleanup lost")
	}
}
