package wintweak

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExpandedCatalogIntegrityAndPresets(t *testing.T) {
	cat := Catalog()
	if len(cat) < 85 {
		t.Fatalf("expected expanded catalog >= 85 tweaks, got %d", len(cat))
	}
	seenIDs := map[string]bool{}
	for _, spec := range cat {
		if seenIDs[spec.ID] {
			t.Fatalf("duplicate tweak ID: %q", spec.ID)
		}
		seenIDs[spec.ID] = true
		if len(spec.Options) < 2 {
			t.Fatalf("tweak %q must have >= 2 options, got %d", spec.ID, len(spec.Options))
		}
		defFound := false
		for _, opt := range spec.Options {
			if opt.Value == spec.DefaultValue {
				defFound = true
			}
		}
		if !defFound {
			t.Fatalf("tweak %q default value %q not found in options", spec.ID, spec.DefaultValue)
		}
	}

	// 验证 ai_clean 预设中所有条目均存在于目录且值合法
	foundAIClean := false
	for _, pr := range Presets() {
		if pr.ID == "ai_clean" {
			foundAIClean = true
		}
		for _, item := range pr.Items {
			spec, ok := FindSpec(item.SpecID)
			if !ok {
				t.Fatalf("preset %q references unknown tweak %q", pr.ID, item.SpecID)
			}
			valid := false
			for _, opt := range spec.Options {
				if opt.Value == item.Value {
					valid = true
					break
				}
			}
			if !valid {
				t.Fatalf("preset %q item %q has invalid value %q", pr.ID, item.SpecID, item.Value)
			}
		}
	}
	if !foundAIClean {
		t.Fatalf("expected ai_clean preset in Presets()")
	}
}

func TestMaxBuildAndS0StandbyGating(t *testing.T) {
	tmp := t.TempDir()
	be := NewDemoBackend()
	be.System.BuildNumber = 26100
	be.System.SupportsModernStandby = false

	svc := NewService(be, filepath.Join(tmp, "snaps"), filepath.Join(tmp, "data"), 15)
	rep := svc.Scan(context.Background())

	// disable_modern_standby_net requires S0 Modern Standby
	if st := rep.States["disable_modern_standby_net"]; st.Supported {
		t.Fatalf("expected disable_modern_standby_net unsupported when SupportsModernStandby=false")
	}
	// start_all_apps_view requires Build 26200+ (25H2+)
	if st := rep.States["start_all_apps_view"]; st.Supported {
		t.Fatalf("expected start_all_apps_view unsupported on build 26100")
	}

	// 升级到 26200 且支持 S0 后均应受支持
	be.System.BuildNumber = 26200
	be.System.SupportsModernStandby = true
	rep2 := svc.Scan(context.Background())
	if st := rep2.States["disable_modern_standby_net"]; !st.Supported {
		t.Fatalf("expected disable_modern_standby_net supported when SupportsModernStandby=true")
	}
	if st := rep2.States["start_all_apps_view"]; !st.Supported {
		t.Fatalf("expected start_all_apps_view supported on build 26200")
	}
}

func TestIsMachineRegRootClassifiesHKCRAndHKU(t *testing.T) {
	if !isMachineRegRoot("HKLM") || !isMachineRegRoot("HKCR") || !isMachineRegRoot("HKU") {
		t.Fatalf("HKLM/HKCR/HKU must be classified as machine scope")
	}
	if isMachineRegRoot("HKCU") {
		t.Fatalf("HKCU must not be classified as machine scope")
	}
}

func TestExportAndParseTweakProfileRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	be := NewDemoBackend()
	svc := NewService(be, filepath.Join(tmp, "snaps"), filepath.Join(tmp, "data"), 15)
	rep := svc.Scan(context.Background())

	raw, err := ExportTweakProfile(rep.System, rep.States, true)
	if err != nil {
		t.Fatalf("ExportTweakProfile: %v", err)
	}
	items, skipped, err := ParseTweakProfile(raw)
	if err != nil {
		t.Fatalf("ParseTweakProfile: %v", err)
	}
	if len(items) < 50 {
		t.Fatalf("expected >= 50 parsed items, got %d", len(items))
	}
	if len(skipped) != 0 {
		t.Fatalf("expected 0 skipped items on roundtrip, got %v", skipped)
	}

	// 混合合法项、未知项与非法值时应正确忽略非法项
	mixed := `{"schemaVersion":1,"tweaks":{"disable_edge_ai":"enabled","unknown_tweak_xyz":"enabled","disable_edge_ads":"bogus_val"}}`
	items2, skipped2, err := ParseTweakProfile([]byte(mixed))
	if err != nil {
		t.Fatalf("ParseTweakProfile mixed: %v", err)
	}
	if len(items2) != 1 || items2[0].SpecID != "disable_edge_ai" || items2[0].Value != "enabled" {
		t.Fatalf("unexpected mixed items: %+v", items2)
	}
	if len(skipped2) != 2 {
		t.Fatalf("expected 2 skipped items, got %v", skipped2)
	}

	// 不支持的高版本号应拒绝
	if _, _, err := ParseTweakProfile([]byte(`{"schemaVersion":99,"tweaks":{"disable_edge_ai":"enabled"}}`)); err == nil {
		t.Fatalf("expected error for unsupported schemaVersion 99")
	}
}

func TestAppXBatchCommandExcludesProtectedAndPresetsWork(t *testing.T) {
	apps := AppXCatalog()
	if len(apps) < 50 {
		t.Fatalf("expected expanded AppX catalog >= 50 items, got %d", len(apps))
	}
	// 确认 Windows Terminal 与 Microsoft Store 均受保护
	protectedFound := 0
	for i := range apps {
		apps[i].Installed = true
		if apps[i].Protected {
			protectedFound++
		}
	}
	if protectedFound < 2 {
		t.Fatalf("expected at least 2 protected AppX entries, got %d", protectedFound)
	}

	cmd := BatchAppXUninstallCommand(apps, true)
	if strings.Contains(cmd, "WindowsStore") || strings.Contains(cmd, "WindowsTerminal") {
		t.Fatalf("protected packages must NEVER appear in batch uninstall command: %s", cmd)
	}

	for _, preset := range BuiltinAppXPresets() {
		matched := FilterInstalledAppXForPreset(apps, preset)
		if len(matched) == 0 {
			t.Fatalf("preset %q matched 0 installed apps", preset.ID)
		}
		for _, m := range matched {
			if m.Protected {
				t.Fatalf("preset %q leaked protected app %q", preset.ID, m.ID)
			}
		}
	}
}

func TestPSBuilderNewSpecialOpsAndRestorePoint(t *testing.T) {
	specials := []SpecialApplyItem{
		{SpecialID: "service_diagtrack", Value: "disabled"},
		{SpecialID: "service_wsaifabric", Value: "manual"},
		{SpecialID: "opt_sandbox", Value: "enabled"},
		{SpecialID: "opt_wsl", Value: "enabled"},
		{SpecialID: "create_restore_point", Value: "AgentDeck Test"},
	}
	script := BuildElevatedScript(nil, nil, specials, SystemOverview{}, "")
	for _, needle := range []string{
		"DiagTrack",
		"WSAIFabricSvc",
		"Containers-DisposableClientVM",
		"Microsoft-Windows-Subsystem-Linux",
		"VirtualMachinePlatform",
		"Checkpoint-Computer",
	} {
		if !strings.Contains(script, needle) {
			t.Fatalf("BuildElevatedScript missing %q", needle)
		}
	}

	tmp := t.TempDir()
	be := NewDemoBackend()
	svc := NewService(be, filepath.Join(tmp, "snaps"), filepath.Join(tmp, "data"), 15)
	if err := svc.CreateRestorePoint(context.Background(), "AgentDeck Unit Test"); err != nil {
		t.Fatalf("CreateRestorePoint on demo backend: %v", err)
	}

	swCmdIn := BatchSoftwareWinGetCommand([]CuratedSoftware{
		{ID: "git", WingetID: "Git.Git"},
		{ID: "vscode", WingetID: "Microsoft.VisualStudioCode"},
		{ID: "dup", WingetID: "Git.Git"},
	}, true)
	if !strings.Contains(swCmdIn, "winget install --id Git.Git") || !strings.Contains(swCmdIn, "Microsoft.VisualStudioCode") || strings.Count(swCmdIn, "Git.Git") != 1 {
		t.Fatalf("unexpected BatchSoftwareWinGetCommand(install): %s", swCmdIn)
	}
	swCmdUn := BatchSoftwareWinGetCommand([]CuratedSoftware{{ID: "git", WingetID: "Git.Git"}}, false)
	if !strings.Contains(swCmdUn, "winget uninstall --id Git.Git") {
		t.Fatalf("unexpected BatchSoftwareWinGetCommand(uninstall): %s", swCmdUn)
	}
}

func TestDeleteKeyTweaksRollbackRestoresKeysAndValues(t *testing.T) {
	tmp := t.TempDir()
	be := NewDemoBackend()
	svc := NewService(be, filepath.Join(tmp, "snaps"), filepath.Join(tmp, "data"), 15)
	ctx := context.Background()

	// 1. 先启用 disable_start_webview2 与 disable_game_bar_uri（写入键和值）
	rep0 := svc.Scan(ctx)
	resEnable, err := svc.ApplyBatch(ctx, rep0.System, rep0.States, "enable_delete_key_tweaks", []PresetItem{
		{SpecID: "disable_start_webview2", Value: "enabled"},
		{SpecID: "disable_game_bar_uri", Value: "enabled"},
	})
	if err != nil {
		t.Fatalf("ApplyBatch(enable): %v", err)
	}
	rep1 := svc.Scan(ctx)
	if rep1.States["disable_start_webview2"].CurrentValue != "enabled" ||
		rep1.States["disable_game_bar_uri"].CurrentValue != "enabled" {
		t.Fatalf("expected both enabled, got webview2=%q gamebar=%q",
			rep1.States["disable_start_webview2"].CurrentValue,
			rep1.States["disable_game_bar_uri"].CurrentValue)
	}

	// 2. 切回 disabled（触发 RegDeleteKey 删除整个注册表键），随后从该快照回滚必须完整重建键和值
	resDisable, err := svc.ApplyBatch(ctx, rep1.System, rep1.States, "disable_delete_key_tweaks", []PresetItem{
		{SpecID: "disable_start_webview2", Value: "disabled"},
		{SpecID: "disable_game_bar_uri", Value: "disabled"},
	})
	if err != nil {
		t.Fatalf("ApplyBatch(disable): %v", err)
	}
	if exists, _ := be.RegKeyExists("HKLM", `SYSTEM\CurrentControlSet\Control\FeatureManagement\Overrides\8\1694661260`); exists {
		t.Fatalf("expected webview2 key deleted after disabling")
	}
	if exists, _ := be.RegKeyExists("HKCR", `ms-gamebar\shell\open\command`); exists {
		t.Fatalf("expected ms-gamebar command key deleted after disabling")
	}

	if _, err := svc.RollbackFromSnapshot(ctx, rep1.System, resDisable.SnapshotPath); err != nil {
		t.Fatalf("RollbackFromSnapshot(disable): %v", err)
	}
	repAfterRb := svc.Scan(ctx)
	if repAfterRb.States["disable_start_webview2"].CurrentValue != "enabled" {
		t.Fatalf("expected webview2 restored to enabled after rollback, got %q", repAfterRb.States["disable_start_webview2"].CurrentValue)
	}
	if repAfterRb.States["disable_game_bar_uri"].CurrentValue != "enabled" {
		t.Fatalf("expected game_bar_uri restored to enabled after rollback, got %q", repAfterRb.States["disable_game_bar_uri"].CurrentValue)
	}
	cmdVal, err := be.ReadRegValue("HKCR", `ms-gamebar\shell\open\command`, "")
	if err != nil || !cmdVal.ValExisted || cmdVal.StringValue != `%SystemRoot%\System32\systray.exe` {
		t.Fatalf("expected ms-gamebar command default value restored, got %+v err=%v", cmdVal, err)
	}

	// 3. 从初始快照回滚（enabled -> disabled）：新建的键必须被彻底删除
	if _, err := svc.RollbackFromSnapshot(ctx, rep0.System, resEnable.SnapshotPath); err != nil {
		t.Fatalf("RollbackFromSnapshot(enable): %v", err)
	}
	if exists, _ := be.RegKeyExists("HKLM", `SYSTEM\CurrentControlSet\Control\FeatureManagement\Overrides\8\1694661260`); exists {
		t.Fatalf("expected webview2 key removed after rolling back initial enable")
	}
	if exists, _ := be.RegKeyExists("HKCR", `ms-gamebar\shell\open\command`); exists {
		t.Fatalf("expected ms-gamebar command key removed after rolling back initial enable")
	}
}

func TestMultiKeyDetectReadbackForSpotlightAndStartAllApps(t *testing.T) {
	tmp := t.TempDir()
	be := NewDemoBackend()
	be.System.BuildNumber = 26200
	svc := NewService(be, filepath.Join(tmp, "snaps"), filepath.Join(tmp, "data"), 15)
	ctx := context.Background()

	// desktop_spotlight: hide_icon 与 disabled 均须精准读回
	rep := svc.Scan(ctx)
	if _, err := svc.ApplySingle(ctx, rep.System, rep.States, "desktop_spotlight", "hide_icon"); err != nil {
		t.Fatalf("apply desktop_spotlight=hide_icon: %v", err)
	}
	rep = svc.Scan(ctx)
	if st := rep.States["desktop_spotlight"]; st.CurrentValue != "hide_icon" || !st.Modified {
		t.Fatalf("desktop_spotlight hide_icon readback failed: %+v", st)
	}
	if _, err := svc.ApplySingle(ctx, rep.System, rep.States, "desktop_spotlight", "disabled"); err != nil {
		t.Fatalf("apply desktop_spotlight=disabled: %v", err)
	}
	rep = svc.Scan(ctx)
	if st := rep.States["desktop_spotlight"]; st.CurrentValue != "disabled" || !st.Modified {
		t.Fatalf("desktop_spotlight disabled readback failed: %+v", st)
	}

	// start_all_apps_view: 先切 grid 再切 hidden 必须精准读回 hidden
	if _, err := svc.ApplySingle(ctx, rep.System, rep.States, "start_all_apps_view", "grid"); err != nil {
		t.Fatalf("apply start_all_apps_view=grid: %v", err)
	}
	rep = svc.Scan(ctx)
	if st := rep.States["start_all_apps_view"]; st.CurrentValue != "grid" {
		t.Fatalf("start_all_apps_view grid readback failed: %+v", st)
	}
	if _, err := svc.ApplySingle(ctx, rep.System, rep.States, "start_all_apps_view", "hidden"); err != nil {
		t.Fatalf("apply start_all_apps_view=hidden: %v", err)
	}
	rep = svc.Scan(ctx)
	if st := rep.States["start_all_apps_view"]; st.CurrentValue != "hidden" || !st.Modified {
		t.Fatalf("start_all_apps_view hidden readback failed: %+v", st)
	}
}

func TestParsePowerCfgModernStandbyDistinguishesAvailableVsNotAvailable(t *testing.T) {
	noS0EN := `The following sleep states are available on this system:
    Standby ( S3 )
    Hibernate
    Hybrid Sleep
    Fast Startup

The following sleep states are not available on this system:
    Standby (S1)
        The system firmware does not support this standby state.
    Standby (S0 Low Power Idle)
        The system firmware does not support this standby state.
`
	if ParsePowerCfgModernStandby(noS0EN) {
		t.Fatalf("expected false when S0 only appears in English 'not available' section")
	}

	noS0ZH := `此系统上有以下睡眠状态:
    待机 ( S3 )
    休眠
    混合睡眠
    快速启动

此系统上没有以下睡眠状态:
    待机 (S1)
        系统固件不支持此待机状态。
    待机 (S0 低功耗空闲)
        系统固件不支持此待机状态。
`
	if ParsePowerCfgModernStandby(noS0ZH) {
		t.Fatalf("expected false when S0 only appears in Chinese 'not available' section")
	}

	hasS0EN := `The following sleep states are available on this system:
    Standby (S0 Low Power Idle) Network Connected
    Hibernate
    Fast Startup

The following sleep states are not available on this system:
    Standby (S3)
`
	if !ParsePowerCfgModernStandby(hasS0EN) {
		t.Fatalf("expected true when S0 appears in English available section")
	}

	hasS0ZH := `此系统上有以下睡眠状态:
    待机 (S0 低功耗空闲) 网络已连接
    休眠

此系统上没有以下睡眠状态:
    待机 ( S3 )
`
	if !ParsePowerCfgModernStandby(hasS0ZH) {
		t.Fatalf("expected true when S0 appears in Chinese available section")
	}
}

func TestWSLDualFeatureStateCombinationAndRollbackScript(t *testing.T) {
	if got := CombineWSLFeatureStates(true, true); got != "enabled" {
		t.Fatalf("CombineWSLFeatureStates(true,true) = %q, want enabled", got)
	}
	if got := CombineWSLFeatureStates(true, false); got != "wsl1_only" {
		t.Fatalf("CombineWSLFeatureStates(true,false) = %q, want wsl1_only", got)
	}
	if got := CombineWSLFeatureStates(false, true); got != "vmp_only" {
		t.Fatalf("CombineWSLFeatureStates(false,true) = %q, want vmp_only", got)
	}
	if got := CombineWSLFeatureStates(false, false); got != "disabled" {
		t.Fatalf("CombineWSLFeatureStates(false,false) = %q, want disabled", got)
	}

	scriptWSL1 := BuildElevatedScript(nil, nil, []SpecialApplyItem{{SpecialID: "opt_wsl", Value: "wsl1_only"}}, SystemOverview{}, "")
	if !strings.Contains(scriptWSL1, "Enable-WindowsOptionalFeature -Online -FeatureName 'Microsoft-Windows-Subsystem-Linux'") ||
		!strings.Contains(scriptWSL1, "Disable-WindowsOptionalFeature -Online -FeatureName 'VirtualMachinePlatform'") {
		t.Fatalf("unexpected wsl1_only rollback script: %s", scriptWSL1)
	}

	scriptVMP := BuildElevatedScript(nil, nil, []SpecialApplyItem{{SpecialID: "opt_wsl", Value: "vmp_only"}}, SystemOverview{}, "")
	if !strings.Contains(scriptVMP, "Disable-WindowsOptionalFeature -Online -FeatureName 'Microsoft-Windows-Subsystem-Linux'") ||
		!strings.Contains(scriptVMP, "Enable-WindowsOptionalFeature -Online -FeatureName 'VirtualMachinePlatform'") {
		t.Fatalf("unexpected vmp_only rollback script: %s", scriptVMP)
	}
}

func TestAllCatalogDynamicKeysExistInEnglishLocale(t *testing.T) {
	enPath := filepath.Join("..", "..", "kit", "i18n", "catalogs", "en.json")
	raw, err := os.ReadFile(enPath)
	if err != nil {
		t.Fatalf("read en.json: %v", err)
	}
	var en map[string]string
	if err := json.Unmarshal(raw, &en); err != nil {
		t.Fatalf("parse en.json: %v", err)
	}

	var missing []string
	for _, spec := range builtinTweaks {
		base := "t_wintweak_tweak_" + spec.ID
		for _, k := range []string{base + "_title", base + "_subtitle", base + "_desc"} {
			if strings.TrimSpace(en[k]) == "" {
				missing = append(missing, k)
			}
		}
		if spec.Warning != "" && strings.TrimSpace(en[base+"_warning"]) == "" {
			missing = append(missing, base+"_warning")
		}
		for _, opt := range spec.Options {
			k := base + "_opt_" + opt.Value
			if strings.TrimSpace(en[k]) == "" {
				missing = append(missing, k)
			}
		}
	}
	for _, appx := range builtinAppX {
		base := "t_wintweak_appx_" + appx.ID
		for _, k := range []string{base + "_name", base + "_desc"} {
			if strings.TrimSpace(en[k]) == "" {
				missing = append(missing, k)
			}
		}
	}
	for _, pr := range builtinPresets {
		base := "t_wintweak_preset_" + pr.ID
		for _, k := range []string{base + "_title", base + "_subtitle", base + "_desc", base + "_badge"} {
			if strings.TrimSpace(en[k]) == "" {
				missing = append(missing, k)
			}
		}
	}
	if len(missing) > 0 {
		t.Fatalf("missing %d dynamic win_tweak i18n keys in en.json (first 10): %v", len(missing), missing[:min(len(missing), 10)])
	}
}

type elevationAuditBackend struct {
	*MemoryBackend
	directRegOps         []RegOp
	directRestoreSnaps   []RegSnapshotValue
	directSpecials       []SpecialApplyItem
	elevatedRegOps       []RegOp
	elevatedRestoreSnaps []RegSnapshotValue
	elevatedSpecials     []SpecialApplyItem
}

func (b *elevationAuditBackend) ApplyRegOps(ops []RegOp) error {
	b.directRegOps = append(b.directRegOps, ops...)
	return b.MemoryBackend.ApplyRegOps(ops)
}

func (b *elevationAuditBackend) RestoreRegSnapshots(snaps []RegSnapshotValue) error {
	b.directRestoreSnaps = append(b.directRestoreSnaps, snaps...)
	return b.MemoryBackend.RestoreRegSnapshots(snaps)
}

func (b *elevationAuditBackend) ApplySpecial(ctx context.Context, specialID, value string, sys SystemOverview) error {
	b.directSpecials = append(b.directSpecials, SpecialApplyItem{SpecialID: specialID, Value: value})
	return b.MemoryBackend.ApplySpecial(ctx, specialID, value, sys)
}

func (b *elevationAuditBackend) ApplyElevatedBatch(ctx context.Context, regOps []RegOp, restoreSnaps []RegSnapshotValue, specials []SpecialApplyItem, sys SystemOverview) error {
	b.elevatedRegOps = append(b.elevatedRegOps, regOps...)
	b.elevatedRestoreSnaps = append(b.elevatedRestoreSnaps, restoreSnaps...)
	b.elevatedSpecials = append(b.elevatedSpecials, specials...)
	return b.MemoryBackend.ApplyElevatedBatch(ctx, regOps, restoreSnaps, specials, sys)
}

func TestIMETweaksDetectApplyAndLosslessRollback(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	rawBe := NewDemoBackend()
	rawBe.System.IsAdmin = false
	be := &elevationAuditBackend{MemoryBackend: rawBe}
	svc := NewService(be, filepath.Join(tmp, "snaps"), filepath.Join(tmp, "data"), 15)
	ctx := context.Background()

	// 1. 校验架构边界（P1-1 / P1-4 / P2-5）：繁体语言清理绝不进入双向 TweakSpec 目录、预设或 JSON 方案导出
	if _, exists := FindSpec("remove_extra_cht_ime"); exists {
		t.Fatalf("remove_extra_cht_ime must not be modeled as a stateless TweakSpec toggle")
	}
	assertPresetContains := func(presetID, specID, wantVal string, wantPresent bool) {
		t.Helper()
		pr, ok := FindPreset(presetID)
		if !ok {
			t.Fatalf("preset %q not found", presetID)
		}
		found := false
		for _, it := range pr.Items {
			if it.SpecID == specID {
				found = true
				if wantPresent && it.Value != wantVal {
					t.Fatalf("preset %q spec %q value = %q, want %q", presetID, specID, it.Value, wantVal)
				}
			}
		}
		if found != wantPresent {
			t.Fatalf("preset %q spec %q present = %v, want %v", presetID, specID, found, wantPresent)
		}
	}
	for _, pid := range []string{"recommended_safe", "dev_power"} {
		assertPresetContains(pid, "disable_ime_toggle_hotkeys", "enabled", true)
		assertPresetContains(pid, "disable_mspinyin_cht_switch", "enabled", true)
		assertPresetContains(pid, "remove_extra_cht_ime", "", false)
	}
	assertPresetContains("stock_safe_reset", "disable_ime_toggle_hotkeys", "disabled", true)
	assertPresetContains("stock_safe_reset", "disable_mspinyin_cht_switch", "disabled", true)
	assertPresetContains("stock_safe_reset", "remove_extra_cht_ime", "", false)

	// 2. disable_ime_toggle_hotkeys（含 P2-8 回归：当 Language Hotkey=3 且 Layout Hotkey=3 但缺失 Hotkey 时，绝不能误判为 enabled）
	rep0 := svc.Scan(ctx)
	if got := rep0.States["disable_ime_toggle_hotkeys"].CurrentValue; got != "disabled" {
		t.Fatalf("empty Toggle expected disabled, got %q", got)
	}
	_ = be.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: `Keyboard Layout\Toggle`, Name: "Language Hotkey", Kind: RegSZ, StringValue: "3"},
		{Root: "HKCU", Path: `Keyboard Layout\Toggle`, Name: "Layout Hotkey", Kind: RegSZ, StringValue: "3"},
	})
	if st := svc.ProbeSpecs(ctx, rep0.System, []string{"disable_ime_toggle_hotkeys"})["disable_ime_toggle_hotkeys"]; st.CurrentValue != "disabled" {
		t.Fatalf("P2-8 regression: missing Hotkey with Language=3 & Layout=3 must report disabled, got %q", st.CurrentValue)
	}
	// 当 Hotkey=1（非 3）时同样必须为 disabled
	_ = be.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: `Keyboard Layout\Toggle`, Name: "Hotkey", Kind: RegSZ, StringValue: "1"},
	})
	if st := svc.ProbeSpecs(ctx, rep0.System, []string{"disable_ime_toggle_hotkeys"})["disable_ime_toggle_hotkeys"]; st.CurrentValue != "disabled" {
		t.Fatalf("Hotkey=1 with Language=3 & Layout=3 must report disabled, got %q", st.CurrentValue)
	}

	// 清回空状态后应用 enabled，再回滚必须彻底删除新增的 3 个值（ValExisted=false）
	_ = be.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: `Keyboard Layout\Toggle`, Name: "Hotkey", Kind: RegDeleteValue},
		{Root: "HKCU", Path: `Keyboard Layout\Toggle`, Name: "Language Hotkey", Kind: RegDeleteValue},
		{Root: "HKCU", Path: `Keyboard Layout\Toggle`, Name: "Layout Hotkey", Kind: RegDeleteValue},
	})
	repEmpty := svc.Scan(ctx)
	resToggle, err := svc.ApplySingle(ctx, repEmpty.System, repEmpty.States, "disable_ime_toggle_hotkeys", "enabled")
	if err != nil {
		t.Fatalf("ApplySingle(disable_ime_toggle_hotkeys): %v", err)
	}
	if resToggle.UsedElevation {
		t.Fatalf("disable_ime_toggle_hotkeys must be pure ScopeUser without UAC elevation")
	}
	for _, name := range []string{"Hotkey", "Language Hotkey", "Layout Hotkey"} {
		v, rerr := be.ReadRegValue("HKCU", `Keyboard Layout\Toggle`, name)
		if rerr != nil || !v.ValExisted || v.StringValue != "3" {
			t.Fatalf("expected %q=\"3\" written after apply, got %+v err=%v", name, v, rerr)
		}
	}
	if st := svc.ProbeSpecs(ctx, repEmpty.System, []string{"disable_ime_toggle_hotkeys"})["disable_ime_toggle_hotkeys"]; st.CurrentValue != "enabled" {
		t.Fatalf("expected enabled after ApplySingle, got %+v", st)
	}
	if _, err := svc.RollbackFromSnapshot(ctx, repEmpty.System, resToggle.SnapshotPath); err != nil {
		t.Fatalf("RollbackFromSnapshot(disable_ime_toggle_hotkeys): %v", err)
	}
	for _, name := range []string{"Hotkey", "Language Hotkey", "Layout Hotkey"} {
		v, rerr := be.ReadRegValue("HKCU", `Keyboard Layout\Toggle`, name)
		if rerr != nil || v.ValExisted {
			t.Fatalf("expected %q deleted after rollback to empty Toggle, got existed=%v err=%v", name, v.ValExisted, rerr)
		}
	}

	// 3. disable_mspinyin_cht_switch：热键已关但 Output CharSet=1（卡在繁体）时仍应识别为 disabled 并一键修复，且保留其他偏好
	_ = be.ApplyRegOps([]RegOp{
		{Root: "HKCU", Path: `Software\Microsoft\InputMethod\Settings\CHS`, Name: "EnableSimplifiedTraditionalOutputSwitch", Kind: RegDWORD, DWORDValue: 0},
		{Root: "HKCU", Path: `Software\Microsoft\InputMethod\Settings\CHS`, Name: "Output CharSet", Kind: RegDWORD, DWORDValue: 1},
		{Root: "HKCU", Path: `Software\Microsoft\InputMethod\Settings\CHS`, Name: "Fuzzy Pair Setting", Kind: RegDWORD, DWORDValue: 0x387},
	})
	repPinyin := svc.Scan(ctx)
	if got := repPinyin.States["disable_mspinyin_cht_switch"].CurrentValue; got != "disabled" {
		t.Fatalf("expected disabled when Output CharSet=1, got %q", got)
	}
	resPinyin, err := svc.ApplySingle(ctx, repPinyin.System, repPinyin.States, "disable_mspinyin_cht_switch", "enabled")
	if err != nil {
		t.Fatalf("ApplySingle(disable_mspinyin_cht_switch): %v", err)
	}
	outCS, _ := be.ReadRegValue("HKCU", `Software\Microsoft\InputMethod\Settings\CHS`, "Output CharSet")
	fuzzy, _ := be.ReadRegValue("HKCU", `Software\Microsoft\InputMethod\Settings\CHS`, "Fuzzy Pair Setting")
	if !outCS.ValExisted || outCS.DWORDValue != 0 || !fuzzy.ValExisted || fuzzy.DWORDValue != 0x387 {
		t.Fatalf("unexpected CHS values after apply: outCS=%+v fuzzy=%+v", outCS, fuzzy)
	}
	if _, err := svc.RollbackFromSnapshot(ctx, repPinyin.System, resPinyin.SnapshotPath); err != nil {
		t.Fatalf("RollbackFromSnapshot(disable_mspinyin_cht_switch): %v", err)
	}
	outCSRb, _ := be.ReadRegValue("HKCU", `Software\Microsoft\InputMethod\Settings\CHS`, "Output CharSet")
	if !outCSRb.ValExisted || outCSRb.DWORDValue != 1 {
		t.Fatalf("expected Output CharSet=1 restored on rollback, got %+v", outCSRb)
	}

	// 4. P1-3 混合批量操作注册表分流校验：非管理员状态下同时勾选 HKCU (ScopeUser) 与 HKLM (ScopeMachine) 项目，
	// HKCU 写入与回滚必须始终在当前用户上下文直接执行，绝不送入 UAC 提权队列修改其他管理员账户。
	_ = be.ApplyRegOps([]RegOp{
		{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\FileSystem`, Name: "LongPathsEnabled", Kind: RegDWORD, DWORDValue: 0},
	})
	be.directRegOps = nil
	be.elevatedRegOps = nil
	repMix := svc.Scan(ctx)
	resMix, err := svc.ApplyBatch(ctx, repMix.System, repMix.States, "Mixed Scope Test", []PresetItem{
		{SpecID: "disable_ime_toggle_hotkeys", Value: "enabled"},
		{SpecID: "enable_long_paths", Value: "enabled"},
	})
	if err != nil {
		t.Fatalf("ApplyBatch(mixed ScopeUser + ScopeMachine): %v", err)
	}
	if !resMix.UsedElevation {
		t.Fatalf("expected UsedElevation=true because enable_long_paths is ScopeMachine")
	}
	for _, op := range be.elevatedRegOps {
		if strings.EqualFold(op.Root, "HKCU") {
			t.Fatalf("P1-3 regression: HKCU regOp leaked into elevated UAC batch: %+v", op)
		}
	}
	if len(be.directRegOps) != 3 {
		t.Fatalf("expected 3 HKCU Toggle ops executed directly in current user context, got %d", len(be.directRegOps))
	}

	be.directRestoreSnaps = nil
	be.elevatedRestoreSnaps = nil
	if _, err := svc.RollbackFromSnapshot(ctx, repMix.System, resMix.SnapshotPath); err != nil {
		t.Fatalf("RollbackFromSnapshot(mixed ScopeUser + ScopeMachine): %v", err)
	}
	for _, sn := range be.elevatedRestoreSnaps {
		if strings.EqualFold(sn.Root, "HKCU") {
			t.Fatalf("P1-3 regression on rollback: HKCU snapshot leaked into elevated UAC batch: %+v", sn)
		}
	}
	if len(be.directRestoreSnaps) != 3 {
		t.Fatalf("expected 3 HKCU Toggle snapshots restored directly in user context, got %d", len(be.directRestoreSnaps))
	}

	// 5. P1-4 跨电脑导出/导入隔离校验：全量导出绝不包含 remove_extra_cht_ime，旧方案若含该键在导入解析时也会被安全忽略
	profBytes, err := ExportTweakProfile(repMix.System, repMix.States, true)
	if err != nil {
		t.Fatalf("ExportTweakProfile: %v", err)
	}
	if strings.Contains(string(profBytes), "remove_extra_cht_ime") {
		t.Fatalf("P1-4 regression: exported profile must never contain remove_extra_cht_ime:\n%s", string(profBytes))
	}
	parsedItems, skipped, err := ParseTweakProfile([]byte(`{
	  "schemaVersion": 1,
	  "tweaks": {
	    "disable_ime_toggle_hotkeys": "enabled",
	    "remove_extra_cht_ime": "cleaned"
	  }
	}`))
	if err != nil {
		t.Fatalf("ParseTweakProfile: %v", err)
	}
	if len(parsedItems) != 1 || parsedItems[0].SpecID != "disable_ime_toggle_hotkeys" || len(skipped) != 1 {
		t.Fatalf("expected remove_extra_cht_ime safely skipped on import, got items=%+v skipped=%+v", parsedItems, skipped)
	}
}

func TestEvaluateExtraTraditionalIMEAndMergeOrder(t *testing.T) {
	t.Parallel()

	// 1. 简体为主且混入 zh-Hant-TW 与 zh-CHT（P2-10 同构匹配） -> Supported=true, HasExtraTraditional=true
	stDetected := EvaluateExtraTraditionalIME(IMEProbeInput{
		UserLangsReadOK:    true,
		UserLangs:          []string{"zh-Hans-CN", "zh-Hant-TW", "zh-CHT", "en-US"},
		ActiveUserUILangID: 0x0804,
		DesktopPreferredUI: []string{"zh-CN"},
		PreloadKLIDs:       []string{"00000804", "00000404"},
	})
	if !stDetected.Supported || !stDetected.HasExtraTraditional || len(stDetected.DetectedLangTags) != 2 {
		t.Fatalf("expected detected zh-Hant-TW + zh-CHT, got %+v", stDetected)
	}

	// 2. 简体 + en-US + 残留 CTF 0x00000c04 -> Supported=true, HasExtraTraditional=true
	stCTF := EvaluateExtraTraditionalIME(IMEProbeInput{
		UserLangsReadOK:       true,
		UserLangs:             []string{"zh-Hans-CN", "en-US"},
		ActiveUserUILangID:    0x0804,
		DesktopPreferredUI:    []string{"en-US"},
		PreloadKLIDs:          []string{"00000804", "00000409"},
		CTFEnabledTradLangIDs: []string{"0x00000c04"},
	})
	if !stCTF.Supported || !stCTF.HasExtraTraditional {
		t.Fatalf("expected HasExtraTraditional=true for residual CTF 0c04, got %+v", stCTF)
	}

	// 3. 简体 + en-US 已干净 -> Supported=true, HasExtraTraditional=false
	stClean := EvaluateExtraTraditionalIME(IMEProbeInput{
		UserLangsReadOK:    true,
		UserLangs:          []string{"zh-Hans-CN", "en-US"},
		ActiveUserUILangID: 0x0804,
		DesktopPreferredUI: []string{"zh-CN"},
		PreloadKLIDs:       []string{"00000804", "00000409"},
	})
	if !stClean.Supported || stClean.HasExtraTraditional {
		t.Fatalf("expected Supported=true and HasExtraTraditional=false, got %+v", stClean)
	}

	// 4. P2-6 繁体系统保护：ActiveUserUILangID 为 0x0404/0x0C04 或 PreferredUILanguages 首项为繁体时必须锁定保护
	stTradUI := EvaluateExtraTraditionalIME(IMEProbeInput{
		UserLangsReadOK:    true,
		UserLangs:          []string{"zh-Hant-TW", "zh-Hans-CN"},
		ActiveUserUILangID: 0x0404,
		PreloadKLIDs:       []string{"00000404", "00000804"},
	})
	if stTradUI.Supported || stTradUI.UnsupportedReason != "traditional_ui" {
		t.Fatalf("P2-6 regression: expected traditional_ui protection when ActiveUserUILangID=0x0404, got %+v", stTradUI)
	}

	// 5. P2-6 语言列表读取失败时，即使 Preload 残留 00000804 也严禁放行清理
	stReadFail := EvaluateExtraTraditionalIME(IMEProbeInput{
		UserLangsReadOK:    false,
		ActiveUserUILangID: 0x0409,
		PreloadKLIDs:       []string{"00000804", "00000404"},
	})
	if stReadFail.Supported {
		t.Fatalf("P2-6 regression: must reject cleanup when UserLangsReadOK=false even if Preload has 00000804, got %+v", stReadFail)
	}

	// 6. 纯英文用户（无简体中文） -> Supported=false
	stNoSimp := EvaluateExtraTraditionalIME(IMEProbeInput{
		UserLangsReadOK:    true,
		UserLangs:          []string{"en-US"},
		ActiveUserUILangID: 0x0409,
		PreloadKLIDs:       []string{"00000409"},
	})
	if stNoSimp.Supported || stNoSimp.UnsupportedReason != "no_simplified_chinese" {
		t.Fatalf("expected no_simplified_chinese when user has no Simplified Chinese, got %+v", stNoSimp)
	}

	// 7. P1-2 增量有序插回：回滚时完整保留清理后新添加的 ja-JP，不覆盖无关语言
	merged := MergeOrderedIndexedItems(
		[]string{"zh-Hans-CN", "en-US", "ja-JP"},
		[]IndexedStringItem{{OriginalIndex: 1, Value: "zh-Hant-TW"}},
	)
	wantMerged := []string{"zh-Hans-CN", "zh-Hant-TW", "en-US", "ja-JP"}
	if strings.Join(merged, ",") != strings.Join(wantMerged, ",") {
		t.Fatalf("MergeOrderedIndexedItems got %v, want %v", merged, wantMerged)
	}

	// 8. P2-9 PowerShell 脚本校验：SPI_SETLANGTOGGLE 必须开启 SetLastError 并检查返回值抛错，且绝不触碰 HKU\.DEFAULT
	scriptToggle := BuildElevatedScript(
		nil,
		nil,
		[]SpecialApplyItem{{SpecialID: "reload_lang_toggle", Value: "enabled"}},
		SystemOverview{},
		"",
	)
	for _, want := range []string{
		"SetLastError = true",
		"SystemParametersInfo(0x005B",
		"Win32Exception",
	} {
		if !strings.Contains(scriptToggle, want) {
			t.Fatalf("expected reload_lang_toggle PS script to contain %q, got:\n%s", want, scriptToggle)
		}
	}
	if strings.Contains(strings.ToUpper(scriptToggle), ".DEFAULT") || strings.Contains(strings.ToUpper(scriptToggle), "HKEY_USERS") {
		t.Fatalf("script must never touch HKEY_USERS\\.DEFAULT:\n%s", scriptToggle)
	}
}

func TestMixedScopeUserSpecialNeverEntersElevatedBatch(t *testing.T) {
	orig := builtinTweaks
	builtinTweaks = append(append([]TweakSpec(nil), orig...), TweakSpec{
		ID:               "test_user_scope_special",
		Category:         CatDevPerf,
		Title:            "Test User Scope Special",
		Kind:             KindToggle,
		Risk:             RiskLow,
		Scope:            ScopeUser,
		Effect:           EffectInstant,
		DefaultValue:     "off",
		RecommendedValue: "on",
		Options: []TweakOption{
			{Value: "on", Label: "On"},
			{Value: "off", Label: "Off"},
		},
		SpecialID: "test_user_special_op",
	})
	defer func() { builtinTweaks = orig }()

	tmp := t.TempDir()
	rawBe := NewDemoBackend()
	rawBe.System.IsAdmin = false
	rawBe.Specials["test_user_special_op"] = "off"
	rawBe.Specials["win_sudo"] = "disabled"
	be := &elevationAuditBackend{MemoryBackend: rawBe}
	svc := NewService(be, filepath.Join(tmp, "snaps"), filepath.Join(tmp, "data"), 15)
	ctx := context.Background()

	rep := svc.Scan(ctx)
	res, err := svc.ApplyBatch(ctx, rep.System, rep.States, "Mixed Special Scope", []PresetItem{
		{SpecID: "test_user_scope_special", Value: "on"},
		{SpecID: "enable_win_sudo", Value: "inline"},
	})
	if err != nil {
		t.Fatalf("ApplyBatch(mixed ScopeUser special + ScopeMachine special): %v", err)
	}
	if !res.UsedElevation {
		t.Fatalf("expected UsedElevation=true for enable_win_sudo")
	}
	if len(be.directSpecials) != 1 || be.directSpecials[0].SpecialID != "test_user_special_op" || be.directSpecials[0].Value != "on" {
		t.Fatalf("P1-3 regression: expected ScopeUser special executed directly in user context, got %+v", be.directSpecials)
	}
	if len(be.elevatedSpecials) != 1 || be.elevatedSpecials[0].SpecialID != "win_sudo" {
		t.Fatalf("P1-3 regression: expected only ScopeMachine win_sudo in elevated UAC batch, got %+v", be.elevatedSpecials)
	}

	be.directSpecials = nil
	be.elevatedSpecials = nil
	if _, err := svc.RollbackFromSnapshot(ctx, rep.System, res.SnapshotPath); err != nil {
		t.Fatalf("RollbackFromSnapshot(mixed specials): %v", err)
	}
	if len(be.directSpecials) != 1 || be.directSpecials[0].SpecialID != "test_user_special_op" || be.directSpecials[0].Value != "off" {
		t.Fatalf("P1-3 regression on rollback: expected ScopeUser special restored in user context, got %+v", be.directSpecials)
	}
	if len(be.elevatedSpecials) != 1 || be.elevatedSpecials[0].SpecialID != "win_sudo" || be.elevatedSpecials[0].Value != "disabled" {
		t.Fatalf("P1-3 regression on rollback: expected only win_sudo in elevated UAC batch, got %+v", be.elevatedSpecials)
	}
}
