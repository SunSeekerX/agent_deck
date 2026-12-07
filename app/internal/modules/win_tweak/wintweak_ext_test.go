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
