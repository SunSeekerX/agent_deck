package softwaremgr

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSplitWindowsCommandLineAndEnvExpansion(t *testing.T) {
	exe, args := SplitWindowsCommandLine(`"C:\Program Files\My App\unins000.exe" /VERYSILENT /NORESTART`)
	if exe != `C:\Program Files\My App\unins000.exe` || args != `/VERYSILENT /NORESTART` {
		t.Fatalf("quoted parse got exe=%q args=%q", exe, args)
	}

	exe2, args2 := SplitWindowsCommandLine(`C:\Program Files (x86)\Vendor Tool\uninstall.exe /S`)
	if exe2 != `C:\Program Files (x86)\Vendor Tool\uninstall.exe` || args2 != `/S` {
		t.Fatalf("unquoted space path parse got exe=%q args=%q", exe2, args2)
	}

	expanded := ExpandWinEnvVarsWith(`%ProgramFiles%\Demo\uninst.exe`, func(k string) string {
		if strings.EqualFold(k, "ProgramFiles") {
			return `C:\Program Files`
		}
		return ""
	})
	if expanded != `C:\Program Files\Demo\uninst.exe` {
		t.Fatalf("ExpandWinEnvVarsWith got %q", expanded)
	}
}

func TestDetectInstallerKindAndBuildUninstallPlans(t *testing.T) {
	// 1. MSI: /I 自动规范化为 /x，静默模式补 /qn /norestart
	msiEntry := SoftwareEntry{
		ID:               "reg:msi",
		DisplayName:      "Sample MSI App",
		Source:           SourceWin32X64,
		Scope:            "machine",
		RegistryRoot:     "HKLM",
		RegistrySubKey:   "{12345678-ABCD-EF01-2345-6789ABCDEF01}",
		UninstallString:  `MsiExec.exe /I{12345678-ABCD-EF01-2345-6789ABCDEF01}`,
		WindowsInstaller: true,
	}
	msiEntry.InstallerKind = DetectInstallerKind(msiEntry.UninstallString, "", msiEntry.RegistrySubKey, "", "", true, msiEntry.Source)
	if msiEntry.InstallerKind != InstallerMSI {
		t.Fatalf("expected MSI, got %s", msiEntry.InstallerKind)
	}
	stdPlan := BuildUninstallPlan(msiEntry, UninstallStandard)
	if !stdPlan.Supported || !strings.Contains(stdPlan.DisplayCommand, "/x {12345678-ABCD-EF01-2345-6789ABCDEF01}") {
		t.Fatalf("unexpected MSI std plan: %+v", stdPlan)
	}
	quietPlan := BuildUninstallPlan(msiEntry, UninstallQuiet)
	if !quietPlan.Supported || !quietPlan.QuietInferred || !strings.Contains(quietPlan.DisplayCommand, "/qn /norestart") {
		t.Fatalf("unexpected MSI quiet plan: %+v", quietPlan)
	}

	// 2. Inno Setup
	innoEntry := SoftwareEntry{
		DisplayName:     "VS Code",
		Source:          SourceWin32User,
		Scope:           "user",
		UninstallString: `"C:\Users\u\AppData\Local\Programs\VSCode\unins000.exe"`,
		RegistrySubKey:  "{GUID}_is1",
	}
	innoEntry.InstallerKind = DetectInstallerKind(innoEntry.UninstallString, "", innoEntry.RegistrySubKey, "", "", false, innoEntry.Source)
	if innoEntry.InstallerKind != InstallerInno {
		t.Fatalf("expected Inno, got %s", innoEntry.InstallerKind)
	}
	iq := BuildUninstallPlan(innoEntry, UninstallQuiet)
	if !iq.Supported || !strings.Contains(iq.Arguments, "/VERYSILENT") {
		t.Fatalf("unexpected Inno quiet plan: %+v", iq)
	}

	// 3. NSIS
	nsisEntry := SoftwareEntry{
		DisplayName:     "7-Zip",
		Source:          SourceWin32X64,
		Scope:           "machine",
		UninstallString: `"C:\Program Files\7-Zip\Uninstall.exe"`,
	}
	nsisEntry.InstallerKind = DetectInstallerKind(nsisEntry.UninstallString, "", "7-Zip", "", "", false, nsisEntry.Source)
	if nsisEntry.InstallerKind != InstallerNSIS {
		t.Fatalf("expected NSIS, got %s", nsisEntry.InstallerKind)
	}
	nq := BuildUninstallPlan(nsisEntry, UninstallQuiet)
	if !nq.Supported || !strings.Contains(nq.Arguments, "/S") {
		t.Fatalf("unexpected NSIS quiet plan: %+v", nq)
	}

	// 4. Squirrel
	sqEntry := SoftwareEntry{
		DisplayName:     "Discord",
		Source:          SourceWin32User,
		Scope:           "user",
		UninstallString: `"C:\Users\u\AppData\Local\Discord\Update.exe" --uninstall`,
	}
	sqEntry.InstallerKind = DetectInstallerKind(sqEntry.UninstallString, "", "Discord", "", "", false, sqEntry.Source)
	if sqEntry.InstallerKind != InstallerSquirrel {
		t.Fatalf("expected Squirrel, got %s", sqEntry.InstallerKind)
	}
	sq := BuildUninstallPlan(sqEntry, UninstallQuiet)
	if !sq.Supported || !strings.Contains(sq.Arguments, "-s") {
		t.Fatalf("unexpected Squirrel quiet plan: %+v", sq)
	}

	// 5. Store AppX & Protected Lock
	storeEntry := SoftwareEntry{
		DisplayName:     "Microsoft Store",
		Source:          SourceAppX,
		PackageFullName: "Microsoft.WindowsStore_22502.1401.9.0_x64__8wekyb3d8bbwe",
	}
	if prot, _ := IsProtectedApp(storeEntry); !prot {
		t.Fatalf("Microsoft Store must be protected")
	}
	storeEntry.IsProtected = true
	if p := BuildUninstallPlan(storeEntry, UninstallAppX); p.Supported {
		t.Fatalf("protected app must refuse uninstall plan")
	}

	// 6. AgentDeck self protection
	if prot, _ := IsProtectedApp(SoftwareEntry{DisplayName: "AgentDeck"}); !prot {
		t.Fatalf("AgentDeck itself must be protected")
	}

	// 7. Per-user MSI must NOT force elevation; machine MSI MUST require elevation
	userMSI := SoftwareEntry{
		ID:               "reg:user-msi",
		DisplayName:      "Per-User MSI Tool",
		Source:           SourceWin32User,
		Scope:            "user",
		RegistryRoot:     "HKCU",
		RegistrySubKey:   "{AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE}",
		UninstallString:  `MsiExec.exe /I{AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE}`,
		WindowsInstaller: true,
		InstallerKind:    InstallerMSI,
	}
	userMSIStd := BuildUninstallPlan(userMSI, UninstallStandard)
	if !userMSIStd.Supported || userMSIStd.RequiresElevation {
		t.Fatalf("per-user MSI standard uninstall must not force elevation: %+v", userMSIStd)
	}
	userMSIQ := BuildUninstallPlan(userMSI, UninstallQuiet)
	if !userMSIQ.Supported || userMSIQ.RequiresElevation {
		t.Fatalf("per-user MSI quiet uninstall must not force elevation: %+v", userMSIQ)
	}
	if !stdPlan.RequiresElevation || !quietPlan.RequiresElevation {
		t.Fatalf("machine MSI uninstall must require elevation: std=%+v quiet=%+v", stdPlan, quietPlan)
	}

	// 8. AppX entry with explicit UninstallWinGet mode MUST build winget plan rather than Remove-AppxPackage
	appxWithWinGet := SoftwareEntry{
		ID:              "appx:demo",
		DisplayName:     "PowerToys Store",
		Source:          SourceAppX,
		PackageFullName: "Microsoft.PowerToys_1.0_x64__8wekyb3d8bbwe",
		WingetID:        "Microsoft.PowerToys",
		InstallerKind:   InstallerAppX,
	}
	wgPlan := BuildUninstallPlan(appxWithWinGet, UninstallWinGet)
	if !wgPlan.Supported || wgPlan.Mode != UninstallWinGet || wgPlan.Executable != "winget.exe" || !strings.Contains(wgPlan.Arguments, "Microsoft.PowerToys") {
		t.Fatalf("AppX entry in UninstallWinGet mode must run winget.exe, got: %+v", wgPlan)
	}
	appxPlan := BuildUninstallPlan(appxWithWinGet, UninstallAppX)
	if !appxPlan.Supported || appxPlan.Mode != UninstallAppX || !strings.Contains(appxPlan.Arguments, "Remove-AppxPackage") {
		t.Fatalf("AppX entry in UninstallAppX mode must run Remove-AppxPackage, got: %+v", appxPlan)
	}
}

func TestWinGetParseAndMerge(t *testing.T) {
	sample := strings.Join([]string{
		"Name                          Id                         Version      Available  Source",
		"---------------------------------------------------------------------------------------",
		"Microsoft Visual Studio Code  Microsoft.VisualStudioCode 1.98.2       1.99.0     winget",
		"7-Zip 24.09 (x64)             7zip.7zip                  24.09                   winget",
		"Old Utility                   Vendor.OldUtil             < 2.0.0      2.1.0      winget",
		"Some Legacy                   ARP\\Machine\\X64\\Legacy    1.0.0",
	}, "\r\n")
	matches := ParseWinGetListOutput(sample)
	if len(matches) != 4 {
		t.Fatalf("expected 4 parsed winget rows, got %d: %+v", len(matches), matches)
	}
	if matches[0].ID != "Microsoft.VisualStudioCode" || matches[0].Version != "1.98.2" || matches[0].Available != "1.99.0" {
		t.Fatalf("unexpected row 0: %+v", matches[0])
	}
	if matches[2].Version != "< 2.0.0" || matches[2].Available != "2.1.0" {
		t.Fatalf("unexpected row 2 (< version): %+v", matches[2])
	}

	entries := []SoftwareEntry{
		{ID: "1", DisplayName: "Microsoft Visual Studio Code"},
		{ID: "2", DisplayName: "7-Zip 24.09 (x64)"},
		{ID: "3", DisplayName: "Some Legacy"},
	}
	cnt := MergeWinGetMatches(entries, matches)
	if cnt != 2 {
		t.Fatalf("expected 2 valid winget matches (skipping ARP\\), got %d", cnt)
	}
	if entries[0].WingetID != "Microsoft.VisualStudioCode" || entries[1].WingetID != "7zip.7zip" || entries[2].WingetID != "" {
		t.Fatalf("unexpected merged winget IDs: %+v", entries)
	}
}

func TestWinGetTableSingleSpaceColumnsAndRefreshUpdates(t *testing.T) {
	// 当名称恰好填满列宽、与 Id 列之间仅隔 1 个空格，以及包含 CJK 宽字符行时，仍应按表头列宽精准分列
	sample := strings.Join([]string{
		"Name                      Id                        Version  Available Source",
		"-----------------------------------------------------------------------------",
		"ExactWidthFullNameAppName Vendor.ExactWidthApp      1.2.3    1.3.0     winget",
		"中文工具集                Vendor.ChineseTool        2.0.0    2.1.0     winget",
		"7-Zip 24.09 (x64)         7zip.7zip                 24.09              winget",
	}, "\r\n")
	matches := ParseWinGetListOutput(sample)
	if len(matches) != 3 {
		t.Fatalf("expected 3 parsed rows, got %d: %+v", len(matches), matches)
	}
	if matches[0].Name != "ExactWidthFullNameAppName" || matches[0].ID != "Vendor.ExactWidthApp" || matches[0].Version != "1.2.3" || matches[0].Available != "1.3.0" {
		t.Fatalf("single-space full-width Name/Id row misparsed: %+v", matches[0])
	}
	if matches[1].ID != "Vendor.ChineseTool" || matches[1].Version != "2.0.0" || matches[1].Available != "2.1.0" {
		t.Fatalf("CJK display-width row misparsed: %+v", matches[1])
	}

	// 再次同步时：已关联条目应刷新版本与可更新版本；已不再存在于 winget list 的过期关联应被清空
	entries := []SoftwareEntry{
		{
			ID:              "app:1",
			DisplayName:     "ExactWidthFullNameAppName",
			WingetID:        "Vendor.ExactWidthApp",
			WingetVersion:   "1.0.0",
			WingetAvailable: "1.1.0",
		},
		{
			ID:              "app:stale",
			DisplayName:     "RemovedFromWinGet",
			WingetID:        "Vendor.StalePackage",
			WingetVersion:   "0.9.0",
			WingetAvailable: "1.0.0",
		},
	}
	matched := MergeWinGetMatches(entries, matches)
	if matched != 1 {
		t.Fatalf("expected 1 matched entry after refresh, got %d", matched)
	}
	if entries[0].WingetVersion != "1.2.3" || entries[0].WingetAvailable != "1.3.0" {
		t.Fatalf("existing WinGet association failed to refresh version/available: %+v", entries[0])
	}
	if entries[1].WingetID != "" || entries[1].WingetVersion != "" || entries[1].WingetAvailable != "" {
		t.Fatalf("stale WinGet metadata must be cleared on resync: %+v", entries[1])
	}
}

func TestFilterSortAndExport(t *testing.T) {
	entries := []SoftwareEntry{
		{ID: "a", DisplayName: "Beta", Publisher: "PubB", SizeBytes: 100, InstallDate: "2026-01-02", Source: SourceWin32X64},
		{ID: "b", DisplayName: "Alpha", Publisher: "PubA", SizeBytes: 500, InstallDate: "2026-03-04", Source: SourceAppX, WingetID: "Org.Alpha"},
		{ID: "c", DisplayName: "SysComp", Publisher: "MS", SizeBytes: 50, Source: SourceWin32X64, IsSystemComponent: true},
		{ID: "d", DisplayName: "GhostApp", Publisher: "Old", SizeBytes: 0, Source: SourceWin32X64, IsOrphaned: true},
	}

	got := FilterAndSortEntries(entries, FilterCriteria{SourceFilter: "all", ShowSystem: false, SortBy: SortBySize, SortAsc: false})
	if len(got) != 3 || got[0].ID != "b" || got[1].ID != "a" {
		t.Fatalf("unexpected size desc filter result: %+v", got)
	}

	orph := FilterAndSortEntries(entries, FilterCriteria{SourceFilter: "orphan"})
	if len(orph) != 1 || orph[0].ID != "d" {
		t.Fatalf("expected orphan only, got %+v", orph)
	}

	// CSV with UTF-8 BOM
	csvBytes, err := ExportEntries(got, ExportCSV)
	if err != nil || !bytes.HasPrefix(csvBytes, []byte{0xEF, 0xBB, 0xBF}) || !strings.Contains(string(csvBytes), "Alpha") {
		t.Fatalf("unexpected CSV export: err=%v len=%d", err, len(csvBytes))
	}
	// JSON round-trip
	jsonBytes, err := ExportEntries(got, ExportJSON)
	if err != nil {
		t.Fatalf("ExportJSON failed: %v", err)
	}
	var decoded []SoftwareEntry
	if err := json.Unmarshal(jsonBytes, &decoded); err != nil || len(decoded) != 3 {
		t.Fatalf("JSON round-trip mismatch: err=%v len=%d", err, len(decoded))
	}
	// Markdown
	mdBytes, err := ExportEntries(got, ExportMarkdown)
	if err != nil || !strings.Contains(string(mdBytes), "| Alpha |") {
		t.Fatalf("unexpected Markdown export: err=%v", err)
	}
}

func TestLeftoverProtectionAndConflictSafety(t *testing.T) {
	protectedPaths := []string{
		`C:\`,
		`C:\Windows`,
		`C:\Windows\System32`,
		`C:\Program Files`,
		`C:\Program Files (x86)`,
		`C:\ProgramData`,
		`C:\Users\ssx`,
		`C:\Users\ssx\AppData\Local`,
		`C:\Users\ssx\AppData\Roaming`,
		`C:\Users\ssx\AppData\Local\Programs`,
		`C:\Users\ssx\AppData\Roaming\agent_deck`,
	}
	for _, p := range protectedPaths {
		if !IsProtectedFilePath(p) {
			t.Errorf("path %q MUST be protected", p)
		}
	}
	if IsProtectedFilePath(`C:\Users\ssx\AppData\Local\Discord`) {
		t.Errorf("app-specific folder should not be marked protected")
	}

	// Registry whitelist safety
	if !IsProtectedRegistryPath("HKLM", `SYSTEM\CurrentControlSet\Services\Tcpip`) {
		t.Errorf("SYSTEM registry key must be protected")
	}
	if !IsProtectedRegistryPath("HKCU", `Software\Microsoft`) {
		t.Errorf("generic vendor root HKCU\\Software\\Microsoft must be protected")
	}
	if !IsProtectedRegistryPath("HKLM", `SOFTWARE\Google`) {
		t.Errorf("generic vendor root HKLM\\SOFTWARE\\Google must be protected")
	}
	if IsProtectedRegistryPath("HKCU", `Software\Microsoft\Windows\CurrentVersion\Uninstall\MyApp`) {
		t.Errorf("specific Uninstall subkey should be allowed")
	}
	if IsProtectedRegistryPath("HKCU", `Software\Discord`) {
		t.Errorf("specific app subkey under Software should be allowed")
	}

	// Cross-app conflict exclusion (both parent AND child containment)
	remaining := []SoftwareEntry{
		{ID: "keep-1", DisplayName: "Shared Suite Pro", InstallLocation: `C:\Program Files\Acme\Pro`},
	}
	conflicts := NewRemainingConflictIndex("removed-1", remaining)
	if !conflicts.ConflictsWithPath(`C:\Program Files\Acme`) {
		t.Fatalf("parent directory of a still-installed app MUST conflict and be excluded")
	}
	if !conflicts.ConflictsWithPath(`C:\Program Files\Acme\Pro`) {
		t.Fatalf("exact install directory of a still-installed app MUST conflict")
	}
	if !conflicts.ConflictsWithPath(`C:\Program Files\Acme\Pro\SubPlugin\Cache`) {
		t.Fatalf("subdirectory inside a still-installed app MUST conflict and be excluded")
	}
	if conflicts.ConflictsWithPath(`C:\Program Files\Acme\OldTool`) {
		t.Fatalf("unrelated sibling directory should not conflict")
	}

	// Still-installed target guard & deterministic unique leftover IDs across merged batch results
	liveTarget := SoftwareEntry{
		ID:              "keep-1",
		DisplayName:     "Shared Suite Pro",
		RegistryRoot:    "HKLM",
		RegistryKeyPath: `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\SharedSuite`,
	}
	if !IsTargetActiveInRemaining(liveTarget, remaining) {
		t.Fatalf("target present in remaining inventory must be detected as still active")
	}
	guarded := FinalizeLeftoverScan(LeftoverScanResult{
		AppID:                liveTarget.ID,
		TargetStillInstalled: true,
		Items: []LeftoverItem{
			{ID: "dir-1", Kind: LeftoverDir, Path: `C:\Apps\SharedSuite`, Confidence: ConfidenceHigh, Selected: true},
		},
	})
	if len(guarded.Items) != 1 || !guarded.Items[0].Protected || guarded.Items[0].Selected {
		t.Fatalf("TargetStillInstalled must force Protected=true and Selected=false: %+v", guarded.Items)
	}

	// Merged leftovers from two apps starting with identical local IDs ("dir-1") must receive distinct deterministic IDs
	merged := FinalizeLeftoverScan(LeftoverScanResult{
		Items: []LeftoverItem{
			{ID: "dir-1", Kind: LeftoverDir, Path: `C:\Users\demo\AppData\Local\AppAlpha`, Confidence: ConfidenceHigh, Selected: true},
			{ID: "dir-1", Kind: LeftoverDir, Path: `C:\Users\demo\AppData\Local\AppBeta`, Confidence: ConfidenceHigh, Selected: true},
		},
	})
	if len(merged.Items) != 2 || merged.Items[0].ID == merged.Items[1].ID {
		t.Fatalf("merged batch leftover items must have unique IDs, got: %+v", merged.Items)
	}

	// Confidence matching and sorting
	tok := ExtractAppTokens(SoftwareEntry{
		DisplayName:       "Discord",
		Publisher:         "Discord Inc.",
		InstallLocation:   `C:\Users\demo\AppData\Local\Discord`,
		PackageFamilyName: "DiscordInc.Discord_abc123",
	})
	if conf, _, ok := MatchFolderConfidence("Discord", tok); !ok || conf != ConfidenceHigh {
		t.Fatalf("expected high confidence for exact folder, got (%v, %v)", conf, ok)
	}
	if conf, _, ok := MatchFolderConfidence("discordinc.discord_abc123", tok); !ok || conf != ConfidenceHigh {
		t.Fatalf("expected high confidence for appx family, got (%v, %v)", conf, ok)
	}
	if _, _, ok := MatchFolderConfidence("Microsoft", tok); ok {
		t.Fatalf("generic folder Microsoft must never match")
	}
}

func TestFormatInstallDate(t *testing.T) {
	cases := map[string]string{
		"20261205":   "2026-12-05",
		"2026-12-05": "2026-12-05",
		"2026/12/05": "2026-12-05",
		"5/9/2026":   "2026-05-09",
		"invalid":    "",
	}
	for in, want := range cases {
		if got := FormatInstallDate(in); got != want {
			t.Errorf("FormatInstallDate(%q) = %q, want %q", in, got, want)
		}
	}
}

type stubLeftoverBackend struct {
	Backend
	singleCalls int
}

func (s *stubLeftoverBackend) ScanLeftovers(_ context.Context, target SoftwareEntry, _ []SoftwareEntry) LeftoverScanResult {
	s.singleCalls++
	return LeftoverScanResult{AppID: target.ID, AppName: target.DisplayName}
}

type stubBatchLeftoverBackend struct {
	stubLeftoverBackend
	batchCalls int
}

func (s *stubBatchLeftoverBackend) ScanLeftoversBatch(_ context.Context, targets []SoftwareEntry, _ []SoftwareEntry) []LeftoverScanResult {
	s.batchCalls++
	out := make([]LeftoverScanResult, len(targets))
	for i, t := range targets {
		out[i] = LeftoverScanResult{AppID: t.ID, AppName: t.DisplayName}
	}
	return out
}

func TestServiceScanLeftoversBatchDelegationAndFallback(t *testing.T) {
	targets := []SoftwareEntry{
		{ID: "app-1", DisplayName: "Alpha"},
		{ID: "app-2", DisplayName: "Beta"},
	}

	bBatch := &stubBatchLeftoverBackend{}
	svcBatch := NewService(bBatch, "")
	resBatch := svcBatch.ScanLeftoversBatch(context.Background(), targets, nil)
	if bBatch.batchCalls != 1 || bBatch.singleCalls != 0 || len(resBatch) != 2 {
		t.Fatalf("expected BatchLeftoverScanner delegation: batchCalls=%d singleCalls=%d len=%d", bBatch.batchCalls, bBatch.singleCalls, len(resBatch))
	}

	bSingle := &stubLeftoverBackend{}
	svcSingle := NewService(bSingle, "")
	resSingle := svcSingle.ScanLeftoversBatch(context.Background(), targets, nil)
	if bSingle.singleCalls != 2 || len(resSingle) != 2 {
		t.Fatalf("expected single fallback loop: singleCalls=%d len=%d", bSingle.singleCalls, len(resSingle))
	}
}
