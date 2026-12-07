package windrv

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestClassifyPackagesStrictPartialOrderAndGuardrails(t *testing.T) {
	t.Parallel()
	dOld := time.Date(2024, 10, 1, 0, 0, 0, 0, time.UTC)
	dNew := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)

	pkgs := []DriverPackage{
		{
			PublishedName: "oem10.inf",
			OriginalName:  "nv_dispig.inf",
			Class:         "Display",
			Provider:      "NVIDIA",
			Version:       DriverVersion{32, 0, 15, 7242},
			Date:          dNew,
			Devices:       []DeviceRef{{InstanceID: `PCI\VEN_10DE`, Name: "RTX 4090", Present: true}},
		},
		{
			PublishedName: "oem09.inf",
			OriginalName:  "nv_dispig.inf",
			Class:         "Display",
			Provider:      "NVIDIA",
			Version:       DriverVersion{32, 0, 15, 6614},
			Date:          dOld,
		},
		{
			// 同版同日期重复包：oem08 比 oem09 编号小但 oem09 已超旧；这里测试另一组精确重复
			PublishedName: "oem20.inf",
			OriginalName:  "rt640x64.inf",
			Class:         "Net",
			Provider:      "Realtek",
			Version:       DriverVersion{10, 68, 815, 2023},
			Date:          dOld,
		},
		{
			PublishedName: "oem25.inf",
			OriginalName:  "rt640x64.inf",
			Class:         "Net",
			Provider:      "Realtek",
			Version:       DriverVersion{10, 68, 815, 2023},
			Date:          dOld,
		},
		{
			// 版本与日期倒挂：绝不可自动判旧，必须标 Review
			PublishedName: "oem30.inf",
			OriginalName:  "audio_ext.inf",
			Class:         "Extension",
			Provider:      "Realtek",
			Version:       DriverVersion{6, 0, 9600, 1},
			Date:          dOld,
		},
		{
			PublishedName: "oem31.inf",
			OriginalName:  "audio_ext.inf",
			Class:         "Extension",
			Provider:      "Realtek",
			Version:       DriverVersion{6, 0, 9500, 1},
			Date:          dNew,
		},
		{
			// ntprint.inf 永久豁免不得自动勾选
			PublishedName: "oem40.inf",
			OriginalName:  "ntprint.inf",
			Class:         "Printer",
			Provider:      "Microsoft",
			Version:       DriverVersion{10, 0, 22621, 1},
			Date:          dOld,
		},
		{
			PublishedName: "oem41.inf",
			OriginalName:  "ntprint.inf",
			Class:         "Printer",
			Provider:      "Microsoft",
			Version:       DriverVersion{10, 0, 26100, 1},
			Date:          dNew,
		},
	}

	ClassifyPackages(pkgs, nil)

	if pkgs[0].Status != StatusActive || pkgs[0].AutoSelectable {
		t.Fatalf("oem10 should be Active and not auto-selectable: %+v", pkgs[0])
	}
	if pkgs[1].Status != StatusOldSuperseded || !pkgs[1].AutoSelectable || pkgs[1].SupersededBy != "oem10.inf" {
		t.Fatalf("oem09 should be OldSuperseded & AutoSelectable: %+v", pkgs[1])
	}
	if pkgs[2].Status != StatusUnusedLatest || pkgs[3].Status != StatusOldDuplicate || !pkgs[3].AutoSelectable {
		t.Fatalf("duplicate tie-breaker failed: oem20=%+v oem25=%+v", pkgs[2], pkgs[3])
	}
	if pkgs[4].Status != StatusReview || pkgs[5].Status != StatusReview || pkgs[4].AutoSelectable || pkgs[5].AutoSelectable {
		t.Fatalf("version/date inversion must be Review and never auto-selected: oem30=%+v oem31=%+v", pkgs[4], pkgs[5])
	}
	if pkgs[6].Status != StatusOldSuperseded || pkgs[6].AutoSelectable {
		t.Fatalf("ntprint.inf must NEVER be AutoSelectable: %+v", pkgs[6])
	}
}

func TestVerifyTOCTOUDetectsDrift(t *testing.T) {
	t.Parallel()
	d1 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	want := []DriverPackage{{
		PublishedName: "oem12.inf",
		OriginalName:  "old_drv.inf",
		Version:       DriverVersion{1, 0, 0, 1},
		Date:          d1,
	}}
	freshDrifted := []DriverPackage{{
		PublishedName: "oem12.inf",
		OriginalName:  "new_reused.inf",
		Version:       DriverVersion{2, 0, 0, 1},
		Date:          d1,
	}}
	safe, drifted := VerifyTOCTOU(want, freshDrifted, false)
	if len(safe) != 0 || drifted["oem12.inf"] == "" {
		t.Fatalf("expected TOCTOU drift rejection, got safe=%v drifted=%v", safe, drifted)
	}
}

func TestExportParseAndVerifyBackupManifest(t *testing.T) {
	t.Parallel()
	srcDir := t.TempDir()
	pkgDir := filepath.Join(srcDir, "nv_dispig.inf_amd64_1234")
	if err := os.MkdirAll(filepath.Join(pkgDir, "x64"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "nv_dispig.inf"), []byte("[Version]\nSignature=$Windows NT$\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "x64", "nvlddmkm.sys"), []byte("binary-payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	backupRoot := t.TempDir()
	pkgs := []DriverPackage{{
		PublishedName: "oem56.inf",
		OriginalName:  "nv_dispig.inf",
		StoreFolder:   pkgDir,
		Class:         "Display",
		Provider:      "NVIDIA",
		Version:       DriverVersion{32, 0, 15, 7242},
		Date:          time.Date(2025, 2, 12, 0, 0, 0, 0, time.UTC),
		Devices:       []DeviceRef{{InstanceID: `PCI\VEN_10DE&DEV_2684\4&1`}},
	}}

	manifest, pkgErrs, err := ExportPackages(context.Background(), pkgs, backupRoot)
	if err != nil || len(pkgErrs) != 0 || len(manifest.Packages) != 1 {
		t.Fatalf("ExportPackages failed: err=%v pkgErrs=%v manifest=%+v", err, pkgErrs, manifest)
	}

	parsed, err := ParseManifest(filepath.Join(manifest.Dir, manifestFileName))
	if err != nil || len(parsed.Packages) != 1 || len(parsed.Packages[0].Files) != 2 {
		t.Fatalf("ParseManifest failed: err=%v parsed=%+v", err, parsed)
	}
	if vErrs := VerifyBackupManifest(context.Background(), parsed); len(vErrs) != 0 {
		t.Fatalf("VerifyBackupManifest expected 0 errors, got %v", vErrs)
	}

	// 篡改任一备份文件必须立即被 SHA-256 校验检出
	tampered := filepath.Join(manifest.Dir, filepath.FromSlash(parsed.Packages[0].Folder), "x64", "nvlddmkm.sys")
	if err := os.WriteFile(tampered, []byte("corrupt-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if vErrs := VerifyBackupManifest(context.Background(), parsed); len(vErrs) == 0 {
		t.Fatalf("VerifyBackupManifest failed to catch tampered file")
	}

	// 拒绝含路径穿越的恶意 manifest
	badManifest := filepath.Join(t.TempDir(), "manifest.txt")
	_ = os.WriteFile(badManifest, []byte("[Package]\nPublished=oem1.inf\nInf=a.inf\nFolder=..\\escape\nFile="+strings.Repeat("a", 64)+"|1|a.inf\n"), 0o644)
	if _, err := ParseManifest(badManifest); err == nil {
		t.Fatalf("ParseManifest must reject path traversal Folder")
	}
}

func TestCatalogParsingAndDomainWhitelist(t *testing.T) {
	t.Parallel()
	sampleHTML := `<html><body>
<input type="hidden" id="__VIEWSTATE" value="VS123" />
<input type="hidden" id="__EVENTVALIDATION" value="EV456" />
<table id="ctl00_catalogBody_updateMatches">
  <tr id="headerRow"><td>Title</td></tr>
  <tr>
    <td></td>
    <td><a id="11111111-2222-3333-4444-555555555555_link">NVIDIA - Display - 32.0.15.7242</a></td>
    <td>Windows 11</td>
    <td>Drivers (Display)</td>
    <td>2/12/2025</td>
    <td>n/a</td>
    <td><span>820 MB</span><span>859832320</span></td>
    <td><input id="11111111-2222-3333-4444-555555555555" /></td>
  </tr>
</table></body></html>`

	rows, st := ParseCatalogSearchHTML(sampleHTML)
	if st.ViewState != "VS123" || st.EventValidation != "EV456" {
		t.Fatalf("unexpected ASP.NET state: %+v", st)
	}
	if len(rows) != 1 || rows[0].Version != "32.0.15.7242" || rows[0].SizeBytes != 859832320 {
		t.Fatalf("unexpected parsed catalog rows: %+v", rows)
	}

	dialogJS := `
downloadInformation[0].files[0].url = 'http://www.download.windowsupdate.com/d/msdownload/update/driver/drv.cab';
downloadInformation[0].files[1].url = 'https://evil.example.com/malware.cab';
downloadInformation[0].files[2].url = 'https://dl.delivery.mp.microsoft.com/filestreamingservice/files/abc.cab';
`
	urls := ExtractAllowedMSDownloadURLs(dialogJS)
	if len(urls) != 2 {
		t.Fatalf("expected exactly 2 official MS URLs, got %v", urls)
	}
	for _, u := range urls {
		if strings.Contains(u, "evil.example.com") {
			t.Fatalf("non-Microsoft URL must be blocked: %s", u)
		}
	}
}

func TestInfHardwareMatchRequiresExactModelsEntry(t *testing.T) {
	t.Parallel()
	devHWIDs := []string{
		`PCI\VEN_10DE&DEV_2684&SUBSYS_40901458&REV_A1`,
		`PCI\VEN_10DE&DEV_2684&SUBSYS_40901458`,
	}

	// 1. 仅出现在注释中的硬件 ID 不得匹配
	commentInf := filepath.Join(t.TempDir(), "comment.inf")
	_ = os.WriteFile(commentInf, []byte(`
[Version]
Signature="$Windows NT$"
CatalogFile=demo.cat
[Manufacturer]
%NV%=NVIDIA,NTamd64
[NVIDIA.NTamd64]
; %Dev%=InstallSec, PCI\VEN_10DE&DEV_2684&SUBSYS_40901458
%Other%=InstallSec, PCI\VEN_10DE&DEV_9999&SUBSYS_00000000
`), 0o644)
	if InfContainsAnyHardwareID(commentInf, devHWIDs) {
		t.Fatalf("commented HWID must NOT match")
	}

	// 2. 不同子系统（更长 SUBSYS）不得通过子串匹配
	otherSubsysInf := filepath.Join(t.TempDir(), "subsys.inf")
	_ = os.WriteFile(otherSubsysInf, []byte(`
[Version]
Signature="$Windows NT$"
CatalogFile.NTamd64=demo64.cat
[Manufacturer]
%NV%=NVIDIA,NTamd64
[NVIDIA.NTamd64]
%Dev%=InstallSec, PCI\VEN_10DE&DEV_2684&SUBSYS_99998888
`), 0o644)
	if InfContainsAnyHardwareID(otherSubsysInf, []string{`PCI\VEN_10DE&DEV_2684`}) {
		t.Fatalf("different SUBSYS must NOT match shorter base HWID by substring")
	}
	if InfContainsAnyHardwareID(otherSubsysInf, devHWIDs) {
		t.Fatalf("different SUBSYS must NOT match target SUBSYS")
	}

	// 3. [Models] 节精确声明的硬件 ID 应匹配并解析出 [Version] CatalogFile
	exactInf := filepath.Join(t.TempDir(), "exact.inf")
	rawExact := []byte(`
[Version]
Signature="$Windows NT$"
CatalogFile.NTamd64=nv_dispig.cat
[Manufacturer]
%NV%=NVIDIA_Devices,NTamd64.10.0
[NVIDIA_Devices.NTamd64.10.0]
%Dev%=Section001, PCI\VEN_10DE&DEV_2684&SUBSYS_40901458
`)
	_ = os.WriteFile(exactInf, rawExact, 0o644)
	if !InfContainsAnyHardwareID(exactInf, devHWIDs) {
		t.Fatalf("exact [Models] HWID should match")
	}
	meta := ParseInfMetadata(rawExact)
	cats := meta.DeclaredCatalogFiles()
	if len(cats) == 0 || cats[0] != "nv_dispig.cat" {
		t.Fatalf("expected CatalogFile.NTamd64=nv_dispig.cat, got %v", cats)
	}
}

func TestVerifyTOCTOUBlocksProtectedPackages(t *testing.T) {
	t.Parallel()
	d := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	v := DriverVersion{Major: 1, Minor: 0, Build: 0, Revision: 1}
	pkg := DriverPackage{
		PublishedName: "oem12.inf",
		OriginalName:  "demo.inf",
		Version:       v,
		Date:          d,
		Protected:     true,
	}
	safe, drifted := VerifyTOCTOU([]DriverPackage{pkg}, []DriverPackage{pkg}, false)
	if len(safe) != 0 || drifted["oem12.inf"] == "" {
		t.Fatalf("protected package must NEVER pass VerifyTOCTOU: safe=%+v drifted=%+v", safe, drifted)
	}
}

func TestCancelledBackupVerificationMarksAllRemainingPackages(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := BackupManifest{
		Dir: t.TempDir(),
		Packages: []BackupPackageEntry{
			{Published: "oem1.inf", Folder: "p1"},
			{Published: "oem2.inf", Folder: "p2"},
			{Published: "oem3.inf", Folder: "p3"},
		},
	}
	errs := VerifyBackupManifest(ctx, m)
	for _, pub := range []string{"oem1.inf", "oem2.inf", "oem3.inf"} {
		if errs[pub] == nil {
			t.Fatalf("cancelled verification left unverified package %s without error", pub)
		}
	}
}

func TestWindowsLiveDriverSnapshotReadOnly(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	snap, err := ScanSnapshot(ctx, nil)
	if err != nil {
		t.Fatalf("ScanSnapshot failed: %v", err)
	}
	if !snap.LayoutVerified {
		t.Fatalf("drvstore.dll struct layout verification failed: %s", snap.LayoutError)
	}
	if len(snap.Devices) == 0 {
		t.Fatalf("expected non-zero PnP devices on live Windows host")
	}
	if len(snap.Packages) == 0 {
		t.Fatalf("expected non-zero third-party DriverStore packages on live Windows host")
	}
	t.Logf("Live Windows scan: devices=%d pkgs=%d old=%d (%d MB) problems=%d ghosts=%d elapsed=%dms",
		len(snap.Devices), len(snap.Packages), snap.OldPackagesCount, snap.OldPackagesBytes/(1<<20),
		snap.ProblemDeviceCount, snap.GhostDeviceCount, snap.ElapsedMs)
}

func BenchmarkClassifyPackages(b *testing.B) {
	base := make([]DriverPackage, 120)
	d := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range base {
		base[i] = DriverPackage{
			PublishedName: "oem" + string(rune('1'+i%9)) + ".inf",
			OriginalName:  "drv.inf",
			Class:         "Display",
			Provider:      "Vendor",
			Version:       DriverVersion{1, 0, uint16(i / 3), uint16(i)},
			Date:          d.AddDate(0, 0, i),
		}
	}
	work := make([]DriverPackage, len(base))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		copy(work, base)
		ClassifyPackages(work, nil)
	}
}
