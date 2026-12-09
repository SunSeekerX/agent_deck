package wintweak

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
)

func TestCatalogAndPresetsIntegrity(t *testing.T) {
	cat := Catalog()
	if len(cat) < 35 {
		t.Fatalf("expected at least 35 curated Windows 11 tweaks, got %d", len(cat))
	}

	seen := map[string]bool{}
	byCat := map[Category]int{}
	for _, spec := range cat {
		if spec.ID == "" || spec.Title == "" || spec.Description == "" || spec.InspectSummary == "" {
			t.Fatalf("incomplete tweak spec: %+v", spec)
		}
		if seen[spec.ID] {
			t.Fatalf("duplicate tweak spec ID: %s", spec.ID)
		}
		seen[spec.ID] = true
		byCat[spec.Category]++

		if len(spec.Options) < 2 {
			t.Fatalf("tweak %s must have at least 2 options", spec.ID)
		}
		if spec.OptionLabel(spec.DefaultValue) == spec.DefaultValue {
			t.Fatalf("tweak %s default value %q missing from options", spec.ID, spec.DefaultValue)
		}
		if spec.OptionLabel(spec.RecommendedValue) == spec.RecommendedValue {
			t.Fatalf("tweak %s recommended value %q missing from options", spec.ID, spec.RecommendedValue)
		}
		if spec.SpecialID == "" {
			if spec.Detect == nil {
				t.Fatalf("non-special tweak %s missing Detect rule", spec.ID)
			}
			for _, opt := range spec.Options {
				if len(spec.ApplyOps[opt.Value]) == 0 {
					t.Fatalf("non-special tweak %s missing ApplyOps for option %q", spec.ID, opt.Value)
				}
			}
		}
	}

	for _, c := range AllCategories {
		if byCat[c] == 0 {
			t.Fatalf("category %s has no tweaks", c)
		}
	}

	// 验证所有场景预设引用的 ID 与目标值均合法存在
	presets := Presets()
	if len(presets) < 4 {
		t.Fatalf("expected at least 4 presets, got %d", len(presets))
	}
	for _, p := range presets {
		if len(p.Items) == 0 {
			t.Fatalf("preset %s has no items", p.ID)
		}
		for _, it := range p.Items {
			spec, ok := FindSpec(it.SpecID)
			if !ok {
				t.Fatalf("preset %s references unknown spec %q", p.ID, it.SpecID)
			}
			if spec.OptionLabel(it.Value) == it.Value {
				t.Fatalf("preset %s spec %s has unknown option value %q", p.ID, it.SpecID, it.Value)
			}
		}
	}

	// 验证 Microsoft Store 在预装清单中被严格锁定保护
	storeProtected := false
	for _, a := range AppXCatalog() {
		if a.ID == "ms_store" && a.Protected && !a.SafeToRemove {
			storeProtected = true
		}
	}
	if !storeProtected {
		t.Fatal("expected Microsoft Store to be marked Protected=true in AppXCatalog")
	}

	foundArgus := false
	for _, sw := range CuratedSoftwareCatalog() {
		if sw.ID == "argus" {
			foundArgus = true
			if sw.WingetID != "Ray-lea.Argus" || sw.Homepage != "https://argustask.com/" {
				t.Fatalf("unexpected curated argus software spec: %+v", sw)
			}
			if !strings.Contains(SoftwareInstallCommand(sw), "Ray-lea.Argus") {
				t.Fatalf("unexpected argus install command: %s", SoftwareInstallCommand(sw))
			}
		}
	}
	if !foundArgus {
		t.Fatal("expected argus in CuratedSoftwareCatalog")
	}
}

func TestServiceApplyBatchSnapshotBaselineAndRollback(t *testing.T) {
	tmp := t.TempDir()
	snapDir := filepath.Join(tmp, "snapshots")
	dataDir := filepath.Join(tmp, "data")

	mem := NewDemoBackend()
	svc := NewService(mem, snapDir, dataDir, 15)
	ctx := context.Background()

	// 1. 初始扫描验证预置演示状态与默认状态
	rep0 := svc.Scan(ctx)
	if rep0.States["classic_context_menu"].CurrentValue != "classic" {
		t.Fatalf("expected demo classic_context_menu=classic, got %+v", rep0.States["classic_context_menu"])
	}
	if rep0.States["disable_bing_web_search"].CurrentValue != "disabled" {
		t.Fatalf("expected demo disable_bing_web_search=disabled, got %+v", rep0.States["disable_bing_web_search"])
	}
	if rep0.States["disable_ucpd"].CurrentValue != "enabled" {
		t.Fatalf("expected demo disable_ucpd=enabled, got %+v", rep0.States["disable_ucpd"])
	}

	// 2. 应用混合批量变更（用户态 HKCU + 系统级 HKLM + Special UCPD），校验非管理员自动走提权通道
	res, err := svc.ApplyBatch(ctx, rep0.System, rep0.States, "测试批量优化", []PresetItem{
		{SpecID: "disable_bing_web_search", Value: "enabled"},
		{SpecID: "no_shortcut_suffix", Value: "enabled"},
		{SpecID: "disable_recall", Value: "enabled"},
		{SpecID: "disable_ucpd", Value: "disabled"},
	})
	if err != nil {
		t.Fatalf("ApplyBatch failed: %v", err)
	}
	if res.AppliedCount != 4 || !res.UsedElevation || !res.BaselineCreated || !res.NeedsExplorer || !res.NeedsReboot {
		t.Fatalf("unexpected ApplyBatch result: %+v", res)
	}
	if mem.ElevatedLog != 1 {
		t.Fatalf("expected 1 elevated batch call, got %d", mem.ElevatedLog)
	}
	if _, err := os.Stat(res.SnapshotPath); err != nil {
		t.Fatalf("expected snapshot file created at %s: %v", res.SnapshotPath, err)
	}

	// 验证变更已经生效
	rep1 := svc.Scan(ctx)
	if rep1.States["disable_bing_web_search"].CurrentValue != "enabled" ||
		rep1.States["no_shortcut_suffix"].CurrentValue != "enabled" ||
		rep1.States["disable_recall"].CurrentValue != "enabled" ||
		rep1.States["disable_ucpd"].CurrentValue != "disabled" {
		t.Fatalf("expected applied states reflected on rescan, got bing=%s suffix=%s recall=%s ucpd=%s",
			rep1.States["disable_bing_web_search"].CurrentValue,
			rep1.States["no_shortcut_suffix"].CurrentValue,
			rep1.States["disable_recall"].CurrentValue,
			rep1.States["disable_ucpd"].CurrentValue,
		)
	}
	if !rep1.System.UCPDServiceDisabled {
		t.Fatal("expected SystemOverview UCPDServiceDisabled=true after disabling UCPD")
	}

	// 验证变更记录已落盘且可被全局「更新记录」识别为可回退
	logs, err := appcfg.ListChangeLogs(dataDir, 20)
	if err != nil || len(logs) == 0 {
		t.Fatalf("expected change log recorded, err=%v len=%d", err, len(logs))
	}
	if logs[0].Category != "wintweak" || !logs[0].CanRollback {
		t.Fatalf("expected rollbackable wintweak change record, got %+v", logs[0])
	}

	// 验证 ListTweakSnapshots 同时列出永久 baseline 与常规时间戳快照
	snaps := ListTweakSnapshots(snapDir)
	if len(snaps) < 2 {
		t.Fatalf("expected baseline + timestamp snapshot, got %d", len(snaps))
	}

	// 3. 通过 appcfg.RollbackChange（全局更新记录入口）验证端到端回退！
	prevFactory := rollbackBackendFactory
	rollbackBackendFactory = func() Backend { return mem }
	defer func() { rollbackBackendFactory = prevFactory }()

	rbRec, err := appcfg.RollbackChange(snapDir, dataDir, logs[0], 15)
	if err != nil {
		t.Fatalf("appcfg.RollbackChange failed: %v", err)
	}
	if rbRec.Category != "rollback" {
		t.Fatalf("expected rollback record category, got %+v", rbRec)
	}

	// 验证所有 4 项（含用户态二进制键、HKLM 策略、UCPD 特殊驱动项）均已 100% 精确还原
	rep2 := svc.Scan(ctx)
	if rep2.States["disable_bing_web_search"].CurrentValue != "disabled" ||
		rep2.States["no_shortcut_suffix"].CurrentValue != "disabled" ||
		rep2.States["disable_recall"].CurrentValue != "disabled" ||
		rep2.States["disable_ucpd"].CurrentValue != "enabled" {
		t.Fatalf("expected full state restored after rollback, got bing=%s suffix=%s recall=%s ucpd=%s",
			rep2.States["disable_bing_web_search"].CurrentValue,
			rep2.States["no_shortcut_suffix"].CurrentValue,
			rep2.States["disable_recall"].CurrentValue,
			rep2.States["disable_ucpd"].CurrentValue,
		)
	}
}

func TestBuildElevatedScriptSafetyAndCompleteness(t *testing.T) {
	sys := SystemOverview{OSName: "Windows 11 Pro", DisplayVersion: "24H2", BuildNumber: 26100, IsWin11: true}
	script := BuildElevatedScript(
		[]RegOp{
			{Root: "HKLM", Path: `SYSTEM\CurrentControlSet\Control\FileSystem`, Name: "LongPathsEnabled", Kind: RegDWORD, DWORDValue: 1},
			{Root: "HKCU", Path: `Software\Classes\CLSID\{86ca1aa0-34aa-4e8b-a509-50c905bae2a2}`, Kind: RegDeleteKey},
			{Root: "HKCU", Path: `Software\Microsoft\Windows\CurrentVersion\Explorer`, Name: "link", Kind: RegBinary, BinaryValue: []byte{0, 0, 0, 0}},
			{Root: "HKLM", Path: `SOFTWARE\Test`, Name: "Quoted'Val", Kind: RegSZ, StringValue: `it's $(calc)`},
		},
		nil,
		[]SpecialApplyItem{
			{SpecialID: "ucpd", Value: "disabled"},
			{SpecialID: "win_target_release", Value: "enabled"},
			{SpecialID: "win_sudo", Value: "inline"},
			{SpecialID: "bbr2", Value: "cubic"},
		},
		sys,
		`C:\Temp\out.json`,
	)

	for _, want := range []string{
		"LongPathsEnabled",
		"Remove-Item -LiteralPath",
		"0x00,0x00,0x00,0x00",
		"'it''s $(calc)'", // 单引号严格转义，$(calc) 在单引号中不会执行
		"UCPD velocity",
		"TargetReleaseVersionInfo",
		"'24H2'",
		"congestionprovider=cubic",
		`C:\Temp\out.json`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected elevated script to contain %q, got:\n%s", want, script)
		}
	}
}

func TestWin10MinBuildAutoSkip(t *testing.T) {
	mem := NewDemoBackend()
	mem.System.OSName = "Windows 10 IoT Enterprise LTSC 2021"
	mem.System.DisplayVersion = "22H2"
	mem.System.BuildNumber = 19045
	mem.System.IsWin11 = false

	svc := NewService(mem, "", "", 5)
	rep := svc.Scan(context.Background())

	if rep.States["classic_context_menu"].Supported {
		t.Fatal("expected classic_context_menu unsupported on Windows 10 build 19045")
	}
	if rep.States["enable_win_sudo"].Supported {
		t.Fatal("expected enable_win_sudo unsupported on Windows 10 build 19045")
	}
	if !rep.States["enable_long_paths"].Supported {
		t.Fatal("expected enable_long_paths supported on Windows 10 build 19045")
	}

	preset, ok := FindPreset("dev_power")
	if !ok {
		t.Fatal("dev_power preset not found")
	}
	plan := PreviewPlan(rep.States, preset.Items)
	for _, ch := range plan {
		if ch.Spec.MinBuild > 19045 && !ch.NoOp {
			t.Fatalf("expected Win11-only item %s to be marked NoOp on Win10 19045", ch.Spec.ID)
		}
	}
}

func TestReadOnlyRealWindowsProbeSmoke(t *testing.T) {
	if os.Getenv("AGENT_DECK_REAL_SMOKE") != "1" {
		t.Skip("set AGENT_DECK_REAL_SMOKE=1 for read-only real Windows probe smoke test")
	}
	svc := NewService(NewPlatformBackend(), "", "", 5)
	rep := svc.Scan(context.Background())
	t.Logf("REAL_WINTWEAK_SMOKE os=%q ver=%s build=%s admin=%v ucpd=%q defender=%q winget=%v(%s) elapsed=%dms tweaks=%d appx=%d sw=%d",
		rep.System.OSName, rep.System.DisplayVersion, rep.System.FullBuild, rep.System.IsAdmin,
		rep.System.UCPDStatusLabel, rep.System.DefenderStatusLabel,
		rep.System.WinGetAvailable, rep.System.WinGetVersion,
		rep.ElapsedMs, len(rep.States), len(rep.AppX), len(rep.Software),
	)
	if IsWindowsRuntime() && rep.System.BuildNumber == 0 {
		t.Fatalf("expected valid Windows build number on real Windows host, got %+v", rep.System)
	}
}

type probeCountingBackend struct {
	*MemoryBackend
	probeSystemCalls int
}

func (c *probeCountingBackend) ProbeSystem(ctx context.Context) (SystemOverview, []AppXApp, []CuratedSoftware, error) {
	c.probeSystemCalls++
	return c.MemoryBackend.ProbeSystem(ctx)
}

func TestServiceProbeSpecsAndRollbackAvoidsFullScan(t *testing.T) {
	snapDir := t.TempDir()
	dataDir := t.TempDir()
	cb := &probeCountingBackend{MemoryBackend: NewDemoBackend()}
	svc := NewService(cb, snapDir, dataDir, 10)

	rep := svc.Scan(context.Background())
	if cb.probeSystemCalls != 1 {
		t.Fatalf("expected 1 ProbeSystem call on initial Scan, got %d", cb.probeSystemCalls)
	}

	// Flip show_file_ext from its current demo state ("enabled" -> "disabled") so ApplySingle is non-NoOp
	origVal := rep.States["show_file_ext"].CurrentValue
	targetVal := "disabled"
	if origVal == "disabled" {
		targetVal = "enabled"
	}
	res, err := svc.ApplySingle(context.Background(), rep.System, rep.States, "show_file_ext", targetVal)
	if err != nil {
		t.Fatalf("ApplySingle: %v", err)
	}
	if res.AppliedCount != 1 || res.SnapshotPath == "" {
		t.Fatalf("expected AppliedCount=1 with snapshot, got %+v", res)
	}
	inc := svc.ProbeSpecs(context.Background(), rep.System, []string{"show_file_ext", "show_file_ext"})
	if cb.probeSystemCalls != 1 {
		t.Fatalf("ProbeSpecs must not call ProbeSystem, got %d", cb.probeSystemCalls)
	}
	if len(inc) != 1 || inc["show_file_ext"].CurrentValue != targetVal {
		t.Fatalf("unexpected incremental ProbeSpecs result: %+v (want %q)", inc, targetVal)
	}

	// RollbackFromSnapshot must also avoid calling full Scan / ProbeSystem
	rbRes, err := svc.RollbackFromSnapshot(context.Background(), rep.System, res.SnapshotPath)
	if err != nil {
		t.Fatalf("RollbackFromSnapshot: %v", err)
	}
	if cb.probeSystemCalls != 1 {
		t.Fatalf("RollbackFromSnapshot must not invoke full Scan/ProbeSystem, got %d calls", cb.probeSystemCalls)
	}
	if rbRes.AppliedCount != 1 {
		t.Fatalf("expected 1 rolled-back change, got %d", rbRes.AppliedCount)
	}
	after := svc.ProbeSpecs(context.Background(), rep.System, []string{"show_file_ext"})
	if after["show_file_ext"].CurrentValue != origVal {
		t.Fatalf("expected show_file_ext restored to %q, got %+v", origVal, after["show_file_ext"])
	}
}

func TestWinTweakNativeProbeParsers(t *testing.T) {
	name, ver, ok := parseWinTweakAppxSubkey("Microsoft.DesktopAppInstaller_1.24.25200.0_x64__8wekyb3d8bbwe")
	if !ok || name != "Microsoft.DesktopAppInstaller" || ver != "1.24.25200.0" {
		t.Fatalf("parseWinTweakAppxSubkey unexpected: name=%q ver=%q ok=%v", name, ver, ok)
	}
	if _, _, bad := parseWinTweakAppxSubkey("not_a_package"); bad {
		t.Fatal("parseWinTweakAppxSubkey must reject invalid package string")
	}

	// UTF-8 Task XML with disabled trigger but enabled Settings must report enabled (disabled=false)
	enabledXML := `<Task><Triggers><LogonTrigger><Enabled>false</Enabled></LogonTrigger></Triggers><Settings><Enabled>true</Enabled></Settings></Task>`
	if dis, parsed := parseTaskXMLDisabled([]byte(enabledXML)); !parsed || dis {
		t.Fatalf("expected enabled task XML -> (false, true), got (%v, %v)", dis, parsed)
	}

	// UTF-16LE with BOM Task XML with <Settings><Enabled>false</Enabled></Settings>
	utf8Disabled := `<?xml version="1.0" encoding="UTF-16"?><Task><Settings><Enabled>false</Enabled></Settings></Task>`
	utf16 := make([]byte, 2+len(utf8Disabled)*2)
	utf16[0], utf16[1] = 0xFF, 0xFE
	for i := 0; i < len(utf8Disabled); i++ {
		utf16[2+i*2] = utf8Disabled[i]
		utf16[2+i*2+1] = 0
	}
	if dis, parsed := parseTaskXMLDisabled(utf16); !parsed || !dis {
		t.Fatalf("expected UTF-16LE disabled task XML -> (true, true), got (%v, %v)", dis, parsed)
	}

	// Ultimate power scheme matching by GUID and localized friendly names
	if !isUltimatePowerSchemeName("e9a42b02-d5df-448d-aa00-03f14749eb61", "") {
		t.Fatal("expected official Ultimate GUID matched")
	}
	if !isUltimatePowerSchemeName("11111111-2222-3333-4444-555555555555", "Ultimate Performance") {
		t.Fatal("expected duplicated Ultimate Performance scheme matched by friendly name")
	}
	if !isUltimatePowerSchemeName("11111111-2222-3333-4444-555555555555", "卓越性能") {
		t.Fatal("expected Chinese Ultimate Performance scheme matched")
	}
	if isUltimatePowerSchemeName("381b4222-f694-41f0-9685-ff5bb260df2e", "Balanced") {
		t.Fatal("Balanced scheme must not match ultimate")
	}
}

func TestCuratedSoftwareRegistryMatchingExcludesArgusMonitor(t *testing.T) {
	t.Parallel()
	list := CuratedSoftwareCatalog()
	applyInstalledRegSoftwareMatches(list, []installedRegSoftware{
		{Name: "Argus Monitor", Publisher: "Argotronic eGbR", Version: "7.1.04"},
		{Name: "Argus", Publisher: "Argotronic eGbR", Version: "7.1.04"},
		{Name: "PowerToys (Preview) x64", Publisher: "Microsoft Corporation", Version: "0.89.0"},
	})
	var argus, powertoys CuratedSoftware
	for _, sw := range list {
		switch sw.ID {
		case "argus":
			argus = sw
		case "powertoys":
			powertoys = sw
		}
	}
	if argus.Installed {
		t.Fatalf("Argus Monitor must not mark Argus as installed: %+v", argus)
	}
	if !powertoys.Installed || powertoys.Version != "0.89.0" {
		t.Fatalf("substring RegHints should still match PowerToys: %+v", powertoys)
	}

	list2 := CuratedSoftwareCatalog()
	applyInstalledRegSoftwareMatches(list2, []installedRegSoftware{
		{Name: "Argus Monitor", Publisher: "Argotronic eGbR", Version: "7.1.04"},
		{Name: "Argus", Publisher: "Argus contributors", Version: "0.4.2"},
	})
	for _, sw := range list2 {
		if sw.ID == "argus" {
			if !sw.Installed || sw.Version != "0.4.2" {
				t.Fatalf("expected official Argus matched with version 0.4.2, got %+v", sw)
			}
			return
		}
	}
	t.Fatal("argus missing from CuratedSoftwareCatalog")
}
