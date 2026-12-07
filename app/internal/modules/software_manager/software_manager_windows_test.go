//go:build windows

package softwaremgr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/kit/winicon"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

// TestWindowsReadOnlyLiveScanSmoke 真机只读冒烟测试：验证毫秒级注册表枚举、AppX 解析与真实图标提取，绝不执行任何写入或删除。
func TestWindowsReadOnlyLiveScanSmoke(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	svc := NewService(nil, "")
	rep, err := svc.ScanFast(ctx)
	if err != nil {
		t.Fatalf("ScanFast failed: %v", err)
	}
	if len(rep.Entries) == 0 {
		t.Fatalf("expected at least 1 installed Win32 software on Windows host")
	}
	t.Logf("ScanFast: total=%d visible=%d orphans=%d elapsed=%dms",
		rep.Summary.TotalCount, rep.Summary.VisibleCount, rep.Summary.OrphanCount, rep.ElapsedMs)

	// 验证真实图标提取：任选首个带有效 DisplayIcon / ExePath 的软件验证可产出合法 PNG
	extracted := false
	for _, e := range rep.Entries {
		spec := e.IconSpec()
		if spec == "" {
			continue
		}
		pngBytes, ierr := winicon.ExtractIconPNG(spec)
		if ierr == nil && len(pngBytes) > 8 && bytes.Equal(pngBytes[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
			t.Logf("ExtractIconPNG succeeded for %q (%s): %d bytes", e.DisplayName, spec, len(pngBytes))
			extracted = true
			break
		}
	}
	if !extracted {
		t.Logf("no extractable icon found among %d entries (non-fatal on minimal VM)", len(rep.Entries))
	}

	// 验证只读 AppX 枚举、Logo PNG 提取与核心系统保护锁
	appx, err := svc.ScanAppX(ctx)
	if err != nil {
		t.Fatalf("ScanAppX failed: %v", err)
	}
	logoOK := 0
	protectedCnt := 0
	for _, a := range appx {
		if a.Source != SourceAppX || a.PackageFullName == "" {
			t.Fatalf("invalid appx entry: %+v", a)
		}
		if a.IsProtected {
			protectedCnt++
		}
		if logoOK == 0 && a.DisplayIcon != "" {
			if pngBytes, ierr := winicon.ExtractIconPNG(a.DisplayIcon); ierr == nil && len(pngBytes) > 8 && bytes.Equal(pngBytes[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
				logoOK++
				t.Logf("AppX Logo PNG loaded for %q (%s): %d bytes", a.DisplayName, a.DisplayIcon, len(pngBytes))
			}
		}
	}
	t.Logf("ScanAppX: count=%d protected=%d logoVerified=%d", len(appx), protectedCnt, logoOK)

	// 验证虚构软件的只读残留扫描绝不误报任何受保护系统路径
	ghost := SoftwareEntry{
		ID:          "test-ghost",
		DisplayName: "AgentDeckNonExistentSmokeApp9981",
		Publisher:   "NoSuchVendor9981",
	}
	lo := svc.ScanLeftovers(ctx, ghost, rep.Entries)
	for _, item := range lo.Items {
		if item.Kind != LeftoverRegistryKey && IsProtectedFilePath(item.Path) {
			t.Fatalf("leftover scanner returned protected file path: %s", item.Path)
		}
		if item.Kind == LeftoverRegistryKey && IsProtectedRegistryPath(item.RegistryRoot, item.RegistryPath) {
			t.Fatalf("leftover scanner returned protected registry path: %s", item.Path)
		}
	}

	// 验证对仍在剩余清单中的已安装软件扫描残留会被严格阻断（返回 TargetStillInstalled=true 且零条目）
	activeApp := rep.Entries[0]
	activeApp.IsOrphaned = false
	blocked := svc.ScanLeftovers(ctx, activeApp, rep.Entries)
	if !blocked.TargetStillInstalled || len(blocked.Items) != 0 {
		t.Fatalf("still-installed app must be blocked from leftover scan: TargetStillInstalled=%v items=%d", blocked.TargetStillInstalled, len(blocked.Items))
	}
}

func TestRegistryBackupFailureAbortsDeleteAndPreventsOverwrite(t *testing.T) {
	origRunner := regCommandRunner
	defer func() { regCommandRunner = origRunner }()

	tmpSnap := t.TempDir()
	wb := &windowsBackend{}

	// 1. 备份失败时，RemoveOrphanKey 与 CleanLeftovers 均必须阻断 reg delete
	deleteCalled := false
	regCommandRunner = func(_ context.Context, args ...string) (string, error) {
		if len(args) > 0 && strings.EqualFold(args[0], "export") {
			return "disk full", errors.New("simulated reg export failure")
		}
		if len(args) > 0 && strings.EqualFold(args[0], "delete") {
			deleteCalled = true
		}
		return "", nil
	}

	orphan := SoftwareEntry{
		ID:              "reg:orphan-test",
		DisplayName:     "BrokenTool",
		RegistryRoot:    "HKCU",
		RegistryKeyPath: `Software\Microsoft\Windows\CurrentVersion\Uninstall\BrokenToolTest`,
		IsOrphaned:      true,
	}
	orphan.RegistryKeyPath += strconv.FormatInt(time.Now().UnixNano(), 10)
	k, _, keyErr := winreg.CreateKey(winreg.CURRENT_USER, orphan.RegistryKeyPath, winreg.SET_VALUE)
	if keyErr != nil {
		t.Fatal(keyErr)
	}
	missingDir := filepath.Join(tmpSnap, "missing_application")
	_ = k.SetStringValue("DisplayName", orphan.DisplayName)
	_ = k.SetStringValue("InstallLocation", missingDir)
	_ = k.SetStringValue("UninstallString", `"`+filepath.Join(missingDir, "uninstall.exe")+`"`)
	_ = k.Close()
	t.Cleanup(func() { _ = winreg.DeleteKey(winreg.CURRENT_USER, orphan.RegistryKeyPath) })
	if _, err := wb.RemoveOrphanKey(context.Background(), orphan, tmpSnap); err == nil {
		t.Fatalf("RemoveOrphanKey must fail when registry backup fails")
	}
	if deleteCalled {
		t.Fatalf("RemoveOrphanKey MUST NOT invoke reg delete after backup failure")
	}

	cleanRes := wb.CleanLeftovers(context.Background(), []LeftoverItem{
		{
			ID:           "reg-1",
			Kind:         LeftoverRegistryKey,
			Path:         `HKCU\Software\FakeVendorTest\BrokenTool`,
			RegistryRoot: "HKCU",
			RegistryPath: `Software\FakeVendorTest\BrokenTool`,
			Selected:     true,
		},
	}, tmpSnap)
	if deleteCalled {
		t.Fatalf("CleanLeftovers MUST NOT invoke reg delete after backup failure")
	}
	if cleanRes.FailedCount != 1 || cleanRes.RemovedCount != 0 || cleanRes.FailedIDs["reg-1"] == "" {
		t.Fatalf("expected backup failure recorded in FailedIDs without removal: %+v", cleanRes)
	}

	// 2. 同秒连续备份不同路径下的同名末级键，必须生成不同文件且严禁传入 /y 覆盖
	regCommandRunner = func(_ context.Context, args ...string) (string, error) {
		for _, a := range args {
			if strings.EqualFold(a, "/y") {
				return "", errors.New("unexpected /y overwrite flag")
			}
		}
		if len(args) >= 3 && strings.EqualFold(args[0], "export") {
			key := args[1]
			outFile := args[2]
			if _, serr := os.Stat(outFile); serr == nil {
				return "", fmt.Errorf("backup file collision: %s already exists", outFile)
			}
			if werr := os.WriteFile(outFile, []byte("Windows Registry Editor Version 5.00\r\n["+key+"]\r\n"), 0o644); werr != nil {
				return "", werr
			}
		}
		return "", nil
	}

	bk1, err := exportRegistryKeyBackup(context.Background(), "HKCU", `Software\VendorOne\SharedLeaf`, tmpSnap)
	if err != nil {
		t.Fatalf("first backup failed: %v", err)
	}
	bk2, err := exportRegistryKeyBackup(context.Background(), "HKCU", `Software\VendorTwo\SharedLeaf`, tmpSnap)
	if err != nil {
		t.Fatalf("second backup failed: %v", err)
	}
	if bk1 == bk2 {
		t.Fatalf("distinct registry keys collided onto the same backup filename: %s", bk1)
	}
	raw1, _ := os.ReadFile(bk1)
	raw2, _ := os.ReadFile(bk2)
	if !strings.Contains(string(raw1), "VendorOne") || !strings.Contains(string(raw2), "VendorTwo") {
		t.Fatalf("backup contents overwritten or corrupted: bk1=%q bk2=%q", string(raw1), string(raw2))
	}
}

func TestRunCommandInJobTerminatesDescendantTreeOnCancel(t *testing.T) {
	psExe := findPowerShellExe()
	if psExe == "" {
		t.Skip("powershell not available")
	}

	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "child.pid")
	escapedPidFile := strings.ReplaceAll(pidFile, "'", "''")

	// 父 PowerShell 派生一个长睡眠子 powershell 进程，并把子 PID 写入文件，再等待退出
	script := fmt.Sprintf(
		`$psi = New-Object System.Diagnostics.ProcessStartInfo; `+
			`$psi.FileName = 'powershell.exe'; `+
			`$psi.Arguments = '-NoProfile -NonInteractive -Command Start-Sleep -Seconds 60'; `+
			`$psi.UseShellExecute = $false; `+
			`$psi.CreateNoWindow = $true; `+
			`$c = [System.Diagnostics.Process]::Start($psi); `+
			`Set-Content -LiteralPath '%s' -Value $c.Id -Encoding Ascii; `+
			`Start-Sleep -Seconds 60`,
		escapedPidFile,
	)
	cmdLine := fmt.Sprintf(`"%s" -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "%s"`, psExe, script)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type jobOutcome struct {
		cancelled bool
		err       error
	}
	done := make(chan jobOutcome, 1)
	go func() {
		_, _, cancelled, err := runCommandInJob(ctx, psExe, cmdLine, true)
		done <- jobOutcome{cancelled: cancelled, err: err}
	}()

	// 等待子进程 PID 文件出现
	var childPID uint32
	waitDeadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(waitDeadline) {
		raw, rerr := os.ReadFile(pidFile)
		if rerr == nil {
			txt := strings.TrimSpace(string(raw))
			if parsed, perr := strconv.ParseUint(txt, 10, 32); perr == nil && parsed > 0 {
				childPID = uint32(parsed)
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
	}
	if childPID == 0 {
		cancel()
		<-done
		t.Fatalf("child process PID file was not produced within timeout")
	}

	// 触发取消：Job Object 必须同时回收父进程与派生子进程
	cancel()
	select {
	case out := <-done:
		if !out.cancelled {
			t.Fatalf("expected cancelled=true on context cancel, got err=%v", out.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("runCommandInJob did not exit promptly after cancel")
	}

	// 验证派生子进程已彻底退出
	alive := false
	checkDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(checkDeadline) {
		h, oerr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, childPID)
		if oerr != nil {
			alive = false
			break
		}
		var code uint32
		gerr := windows.GetExitCodeProcess(h, &code)
		_ = windows.CloseHandle(h)
		if gerr == nil && code != 259 { // STILL_ACTIVE = 259
			alive = false
			break
		}
		alive = true
		time.Sleep(100 * time.Millisecond)
	}
	if alive {
		// 仅按本次测试已知 childPID 兜底清理避免污染宿主机
		if h, oerr := windows.OpenProcess(windows.PROCESS_TERMINATE, false, childPID); oerr == nil {
			_ = windows.TerminateProcess(h, 1)
			_ = windows.CloseHandle(h)
		}
		t.Fatalf("descendant process PID %d survived after runCommandInJob cancel", childPID)
	}
}

func TestCleanLeftoversDetectsLockedFileAndElevatedFallback(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. 真实打开且不释放的本地临时文件：CleanLeftovers 必须将其识别并加入 LockedPaths
	lockedPath := filepath.Join(tmpDir, "held_open.bin")
	if err := os.WriteFile(lockedPath, []byte("locked-payload"), 0o644); err != nil {
		t.Fatalf("write locked file: %v", err)
	}
	f, err := os.OpenFile(lockedPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open locked file: %v", err)
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(lockedPath)
	}()

	wb := &windowsBackend{}
	lockRes := wb.CleanLeftovers(context.Background(), []LeftoverItem{
		{ID: "file-lock", Kind: LeftoverFile, Path: lockedPath, SizeBytes: 14, Selected: true},
	}, tmpDir)
	if lockRes.FailedCount != 1 || len(lockRes.LockedPaths) != 1 || !strings.EqualFold(lockRes.LockedPaths[0], lockedPath) {
		t.Fatalf("expected locked file recorded in LockedPaths, got: %+v", lockRes)
	}
	if lockRes.FailedIDs["file-lock"] == "" {
		t.Fatalf("expected FailedIDs populated for locked file: %+v", lockRes)
	}

	// 2. 非占用权限不足（0x80070005）且当前非提权时，应路由到按需提权回收通道并在验证磁盘已消失后计入 RemovedIDs
	if !wb.IsElevated() {
		origRecycle := recyclePathFn
		origElev := elevatedRecycleFn
		defer func() {
			recyclePathFn = origRecycle
			elevatedRecycleFn = origElev
		}()

		adminFile := filepath.Join(tmpDir, "need_admin.dat")
		if err := os.WriteFile(adminFile, []byte("admin-only"), 0o644); err != nil {
			t.Fatalf("write admin test file: %v", err)
		}

		recyclePathFn = func(_ string) error {
			return errors.New("recycle failed: 0x80070005 access is denied")
		}
		elevatedCalled := false
		elevatedRecycleFn = func(_ context.Context, paths []string) error {
			elevatedCalled = true
			for _, p := range paths {
				_ = os.Remove(p)
			}
			return nil
		}

		elevRes := wb.CleanLeftovers(context.Background(), []LeftoverItem{
			{ID: "file-elev", Kind: LeftoverFile, Path: adminFile, SizeBytes: 10, Selected: true},
		}, tmpDir)
		if !elevatedCalled {
			t.Fatalf("expected CleanLeftovers to invoke elevated recycle fallback on permission error")
		}
		if elevRes.RemovedCount != 1 || len(elevRes.RemovedIDs) != 1 || elevRes.RemovedIDs[0] != "file-elev" || elevRes.FailedCount != 0 {
			t.Fatalf("expected elevated fallback cleanup success, got: %+v", elevRes)
		}
	}

	// 3. MeasureDirSize 在小目录下返回精确体积 exact=true
	sizeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(sizeDir, "a.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatalf("write size fixture: %v", err)
	}
	sz, exact, merr := wb.MeasureDirSize(context.Background(), sizeDir)
	if merr != nil || sz != 4096 || !exact {
		t.Fatalf("expected MeasureDirSize=(4096, true, nil), got (%d, %v, %v)", sz, exact, merr)
	}
}

func TestCleanupRechecksOwnerAfterPreview(t *testing.T) {
	dir := t.TempDir()
	keyPath := `Software\Microsoft\Windows\CurrentVersion\Uninstall\AgentDeckOwnedPreview` + strconv.FormatInt(time.Now().UnixNano(), 10)
	owner := SoftwareEntry{ID: "owned-preview", DisplayName: "OwnedPreviewFixture", Source: SourceWin32User, RegistryRoot: "HKCU", RegistryKeyPath: keyPath, InstallLocation: dir}
	it := LeftoverItem{ID: "owned-dir", Owner: &owner, Path: dir, Kind: LeftoverDir, Selected: true}
	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, keyPath, winreg.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.SetStringValue("DisplayName", owner.DisplayName); err != nil {
		t.Fatal(err)
	}
	if err := k.SetStringValue("InstallLocation", dir); err != nil {
		t.Fatal(err)
	}
	k.Close()
	t.Cleanup(func() { winreg.DeleteKey(winreg.CURRENT_USER, keyPath) })
	original := recyclePathFn
	defer func() { recyclePathFn = original }()
	called := false
	recyclePathFn = func(string) error { called = true; return nil }
	result := NewPlatformBackend().CleanLeftovers(context.Background(), []LeftoverItem{it}, t.TempDir())
	if called || result.RemovedCount != 0 || result.FailedIDs[it.ID] == "" {
		t.Fatalf("reinstalled owner did not block deletion: %+v", result)
	}
	owner.IsOrphaned = true
	if _, err := NewPlatformBackend().RemoveOrphanKey(context.Background(), owner, t.TempDir()); err == nil {
		t.Fatal("stale orphan key deletion accepted")
	}
}

func TestAppXFullNameManifestAndFastLogoResolution(t *testing.T) {
	parsed, ok := parseAppxFullName("Microsoft.WindowsTerminal_1.21.2911.0_x64__8wekyb3d8bbwe")
	if !ok {
		t.Fatal("parseAppxFullName failed on valid MSIX package full name")
	}
	if parsed.Name != "Microsoft.WindowsTerminal" || parsed.Version != "1.21.2911.0" ||
		parsed.Arch != "x64" || parsed.ResourceID != "" ||
		parsed.PackageFamilyName != "Microsoft.WindowsTerminal_8wekyb3d8bbwe" {
		t.Fatalf("unexpected parseAppxFullName result: %+v", parsed)
	}

	withUnderscore, ok := parseAppxFullName("Vendor.My_App_2.3.4.5_arm64_split.scale-200_abc1234567890")
	if !ok || withUnderscore.Name != "Vendor.My_App" || withUnderscore.ResourceID != "split.scale-200" ||
		withUnderscore.PackageFamilyName != "Vendor.My_App_abc1234567890" {
		t.Fatalf("parseAppxFullName failed with underscore in name: %+v ok=%v", withUnderscore, ok)
	}

	if _, bad := parseAppxFullName("invalid_pkg"); bad {
		t.Fatal("parseAppxFullName must reject malformed full name")
	}

	manifestXML := `<?xml version="1.0" encoding="utf-8"?>
<Package xmlns="http://schemas.microsoft.com/appx/manifest/foundation/windows10">
  <Identity Name="Acme.Studio" Publisher="CN=Acme Corp, O=Acme" Version="3.1.0.0" ProcessorArchitecture="x64" />
  <Properties>
    <DisplayName>Acme Studio</DisplayName>
    <PublisherDisplayName>Acme Inc.</PublisherDisplayName>
    <Logo>Assets\StoreLogo.png</Logo>
    <Framework>true</Framework>
    <ResourcePackage>false</ResourcePackage>
  </Properties>
</Package>`
	meta := parseAppxManifestBytes([]byte(manifestXML))
	if meta.DisplayName != "Acme Studio" || meta.PublisherDisplayName != "Acme Inc." ||
		meta.LogoRel != `Assets\StoreLogo.png` || !meta.IsFramework || meta.IsResourcePackage ||
		meta.IdentityName != "Acme.Studio" || meta.IdentityVersion != "3.1.0.0" {
		t.Fatalf("unexpected parseAppxManifestBytes: %+v", meta)
	}

	// Fast single-ReadDir logo resolution prioritizes scale-200 over scale-100 & contrast variants
	pkgDir := t.TempDir()
	assetsDir := filepath.Join(pkgDir, "Assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []string{
		"StoreLogo.contrast-black_scale-200.png",
		"StoreLogo.scale-100.png",
		"StoreLogo.scale-200.png",
	} {
		if err := os.WriteFile(filepath.Join(assetsDir, fn), []byte("png"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gotLogo := ResolveAppXLogo(pkgDir, `Assets\StoreLogo.png`)
	wantLogo := filepath.Join(assetsDir, "StoreLogo.scale-200.png")
	if !strings.EqualFold(gotLogo, wantLogo) {
		t.Fatalf("ResolveAppXLogo = %q, want %q", gotLogo, wantLogo)
	}
}

func TestSingleKeyCurrentOrphanBatchLeftoversAndAppXRegCheck(t *testing.T) {
	wb := &windowsBackend{}
	ctx := context.Background()

	// 1. Direct AppX registry registration probe for nonexistent package must return (false, nil) without error
	reg, err := wb.IsEntryStillRegistered(ctx, SoftwareEntry{
		Source:          SourceAppX,
		PackageFullName: "AgentDeck.NonExistentProbePkg_1.0.0.0_x64__8wekyb3d8bbwe",
	})
	if err != nil || reg {
		t.Fatalf("nonexistent AppX probe = (%v, %v), want (false, nil)", reg, err)
	}

	// 2. Direct single-key currentOrphan verification without full Uninstall scan
	tmp := t.TempDir()
	missingDir := filepath.Join(tmp, "gone_app")
	keyPath := `Software\Microsoft\Windows\CurrentVersion\Uninstall\AgentDeckSingleKeyOrphan` + strconv.FormatInt(time.Now().UnixNano(), 10)
	k, _, kerr := winreg.CreateKey(winreg.CURRENT_USER, keyPath, winreg.SET_VALUE)
	if kerr != nil {
		t.Fatal(kerr)
	}
	_ = k.SetStringValue("DisplayName", "AgentDeckOrphanFixtureTool")
	_ = k.SetStringValue("InstallLocation", missingDir)
	_ = k.SetStringValue("UninstallString", `"`+filepath.Join(missingDir, "uninst.exe")+`"`)
	_ = k.Close()
	t.Cleanup(func() { _ = winreg.DeleteKey(winreg.CURRENT_USER, keyPath) })

	orphanTarget := SoftwareEntry{
		ID:              "reg:win32_user:orphan",
		DisplayName:     "AgentDeckOrphanFixtureTool",
		Source:          SourceWin32User,
		RegistryRoot:    "HKCU",
		RegistryKeyPath: keyPath,
		InstallLocation: missingDir,
		IsOrphaned:      true,
	}
	cur, cerr := wb.currentOrphan(ctx, orphanTarget)
	if cerr != nil || cur == nil || !cur.IsOrphaned {
		t.Fatalf("single-key currentOrphan expected valid orphan, got cur=%+v err=%v", cur, cerr)
	}

	// 3. Batch leftover scan shares one FS+registry snapshot across multiple targets
	fakeLocal := t.TempDir()
	alphaDir := filepath.Join(fakeLocal, "AgentDeckBatchAlpha991")
	betaDir := filepath.Join(fakeLocal, "AgentDeckBatchBeta992")
	_ = os.MkdirAll(alphaDir, 0o755)
	_ = os.MkdirAll(betaDir, 0o755)
	_ = os.WriteFile(filepath.Join(alphaDir, "a.dat"), []byte("1234"), 0o644)
	_ = os.WriteFile(filepath.Join(betaDir, "b.dat"), []byte("123456"), 0o644)
	t.Setenv("LOCALAPPDATA", fakeLocal)

	batchTargets := []SoftwareEntry{
		{
			ID:              "batch-alpha",
			DisplayName:     "AgentDeckBatchAlpha991",
			Source:          SourceWin32User,
			RegistryRoot:    "HKCU",
			RegistryKeyPath: `Software\Microsoft\Windows\CurrentVersion\Uninstall\MissingBatchAlpha991`,
		},
		{
			ID:              "batch-beta",
			DisplayName:     "AgentDeckBatchBeta992",
			Source:          SourceWin32User,
			RegistryRoot:    "HKCU",
			RegistryKeyPath: `Software\Microsoft\Windows\CurrentVersion\Uninstall\MissingBatchBeta992`,
		},
	}
	batchRes := wb.ScanLeftoversBatch(ctx, batchTargets, nil)
	if len(batchRes) != 2 {
		t.Fatalf("ScanLeftoversBatch len = %d, want 2", len(batchRes))
	}
	foundAlpha, foundBeta := false, false
	for _, it := range batchRes[0].Items {
		if strings.EqualFold(it.Path, alphaDir) {
			foundAlpha = true
		}
	}
	for _, it := range batchRes[1].Items {
		if strings.EqualFold(it.Path, betaDir) {
			foundBeta = true
		}
	}
	if !foundAlpha || !foundBeta {
		t.Fatalf("ScanLeftoversBatch missed expected dirs: alpha=%v beta=%v res=%+v", foundAlpha, foundBeta, batchRes)
	}
}
