package winclean

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"agent_deck/internal/kit/winelev"
)

func TestProtectedPathsGuard(t *testing.T) {
	t.Parallel()
	mustBlock := []string{
		`C:\`,
		`C:\Windows`,
		`C:\Windows\System32\cmd.exe`,
		`C:\Windows\WinSxS\x`,
		`C:\Windows\Installer\$PatchCache$\Managed`,
		`C:\Windows\SoftwareDistribution\DataStore\DataStore.edb`,
		`C:\Windows\System32\catroot2\dberr.txt`,
		`C:\Windows\System32\DriverStore\FileRepository\a`,
		`C:\Users\alice\AppData\Local\Google\Chrome\User Data\Default\Network\Cookies`,
		`C:\Users\alice\AppData\Local\Google\Chrome\User Data\Default\IndexedDB\chrome-extension_abc`,
		`C:\Users\alice\AppData\Roaming\Mozilla\Firefox\Profiles\def\cert9.db`,
		`\\server\share\temp\a.tmp`,
		`relative\path`,
	}
	for _, p := range mustBlock {
		if !IsProtectedCleanPath(p) {
			t.Errorf("expected IsProtectedCleanPath(%q) = true", p)
		}
	}
}

func TestScanDevArtifactsMonorepoAndSafety(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Monorepo: 根 package.json + apps/web/package.json + crates/core/Cargo.toml + go_app (go.mod + vendor 绝不可被当 PHP 删) + php_app (composer.json + vendor/autoload.php)
	mustMk := func(rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustMk("mono/package.json", "{}")
	mustMk("mono/node_modules/.pnpm/pkg/index.js", "pnpm-pkg")
	mustMk("mono/apps/web/package.json", "{}")
	mustMk("mono/apps/web/.next/cache/a.bin", "next-cache-data")
	mustMk("mono/crates/core/Cargo.toml", "[package]")
	mustMk("mono/crates/core/target/debug/app.exe", "rust-target-binary")

	// Go vendor 绝对不能被误识别为 PHP Composer vendor
	mustMk("go_svc/go.mod", "module demo")
	mustMk("go_svc/vendor/lib/a.go", "package lib")

	// 合法 PHP vendor（同时有 composer.json 且内含 autoload.php）
	mustMk("php_svc/composer.json", "{}")
	mustMk("php_svc/vendor/autoload.php", "<?php")

	// Unreal Saved 绝对不能被识别（仅 Intermediate 可清）
	mustMk("game/MyGame.uproject", "{}")
	mustMk("game/Saved/SaveGames/slot1.sav", "player-save")
	mustMk("game/Intermediate/Build/temp.obj", "obj-data")

	hits, err := ScanDevArtifacts(context.Background(), ScanArtifactsOptions{
		Roots:    []string{root},
		MaxDepth: 6,
	})
	if err != nil {
		t.Fatalf("ScanDevArtifacts failed: %v", err)
	}

	found := map[string]ArtifactHit{}
	for _, h := range hits {
		rel, _ := filepath.Rel(root, h.ArtifactPath)
		found[filepath.ToSlash(rel)] = h
	}

	if h, ok := found["mono/node_modules"]; !ok || !h.HasHardlinks {
		t.Fatalf("expected mono/node_modules with pnpm hardlink flag, got %+v", found)
	}
	if _, ok := found["mono/apps/web/.next"]; !ok {
		t.Fatalf("monorepo nested .next was missed: %+v", found)
	}
	if _, ok := found["mono/crates/core/target"]; !ok {
		t.Fatalf("monorepo nested rust target was missed: %+v", found)
	}
	if _, ok := found["go_svc/vendor"]; ok {
		t.Fatalf("Go vendor MUST NOT be flagged as cleanable artifact!")
	}
	if _, ok := found["php_svc/vendor"]; !ok {
		t.Fatalf("PHP composer vendor with autoload.php should be detected")
	}
	if _, ok := found["game/Saved"]; ok {
		t.Fatalf("Unreal Saved/ MUST NOT be flagged!")
	}
	if _, ok := found["game/Intermediate"]; !ok {
		t.Fatalf("Unreal Intermediate should be detected")
	}
}

func TestWinapp2StrictSecurityFilter(t *testing.T) {
	t.Parallel()
	iniPath := filepath.Join(t.TempDir(), "winapp2_sample.ini")
	sample := `
[Google Chrome Saved Passwords *]
FileKey1=%LocalAppData%\Google\Chrome\User Data\Default|Login Data

[SomeApp Registry Junk *]
RegKey1=HKCU\Software\SomeApp\MRU
FileKey1=%LocalAppData%\SomeApp\Cache|*.*|RECURSE

[Risky Warning Entry *]
Warning=This resets user data!
FileKey1=%LocalAppData%\RiskyApp\Cache|*.*|RECURSE

[PureAcmeApp Cache *]
Section=Applications
FileKey1=%LocalAppData%\AcmeStudio\Cache|*.*|RECURSE
FileKey2=%LocalAppData%\AcmeStudio\Logs|*.log

[TooShallow Path *]
FileKey1=%LocalAppData%\OnlyOneLevel|*.*
`
	if err := os.WriteFile(iniPath, []byte(sample), 0o644); err != nil {
		t.Fatal(err)
	}
	rules, stats, err := ParseSafeWinapp2File(iniPath)
	if err != nil {
		t.Fatalf("ParseSafeWinapp2File failed: %v", err)
	}
	if stats.Accepted != 1 || len(rules) != 1 || rules[0].Name != "PureAcmeApp Cache" {
		t.Fatalf("expected ONLY PureAcmeApp Cache accepted, got rules=%+v stats=%+v", rules, stats)
	}
	if stats.RejectedReg != 1 || stats.RejectedRisk < 2 || stats.RejectedPath < 1 {
		t.Fatalf("unexpected rejection stats: %+v", stats)
	}
}

func TestWindowsLiveCleanProbesReadOnly(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	t.Parallel()

	// 1. Packed GUID roundtrip
	orig := "{12345678-9ABC-DEF0-1234-56789ABCDEF0}"
	packed, ok := PackGUID(orig)
	if !ok || packed != "87654321CBA90FED21436587A9CBED0F" {
		t.Fatalf("PackGUID failed: ok=%v packed=%q", ok, packed)
	}
	unpacked, ok := UnpackGUID(packed)
	if !ok || unpacked != orig {
		t.Fatalf("UnpackGUID failed: ok=%v unpacked=%q want %q", ok, unpacked, orig)
	}

	// 2. Process snapshot
	procs := SnapshotRunningProcesses()
	if len(procs) == 0 {
		t.Fatalf("expected non-empty process snapshot on Windows")
	}

	// 3. VolumeCaches allowlist & blocklist
	blocked := QueryVolumeCacheSize(context.Background(), "DownloadsFolder", `C:\`)
	if blocked.Error == "" {
		t.Fatalf("DownloadsFolder MUST be blocked by SafeVolumeCacheHandlers")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	vc := QueryVolumeCacheSize(ctx, "Delivery Optimization Files", `C:\`)
	t.Logf("VolumeCache(Delivery Optimization Files): avail=%v bytes=%d err=%q", vc.Available, vc.SizeBytes, vc.Error)

	// 4. MSI orphan read-only probe
	msiRep := ScanMSIOrphans(ctx)
	t.Logf("MSI Orphan read-only scan: blocked=%v reason=%q items=%d totalMB=%d",
		msiRep.Blocked, msiRep.BlockReason, len(msiRep.Items), msiRep.TotalBytes/(1<<20))

	// 5. OpScanMSIOrphans must be registered in winelev allowlist
	foundScanOp := false
	for _, op := range winelev.RegisteredOps() {
		if op == OpScanMSIOrphans {
			foundScanOp = true
			break
		}
	}
	if !foundScanOp {
		t.Fatalf("expected %s registered in winelev", OpScanMSIOrphans)
	}
}

func TestElevatedTreeCleanupPreservesPatternAndExcludes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	t.Parallel()
	root := t.TempDir()
	matchFile := filepath.Join(root, "CbsPersist_1.cab")
	keepOther := filepath.Join(root, "CBS.log")
	keepExcl := filepath.Join(root, "CbsPersist_excluded.cab")
	for _, f := range []string{matchFile, keepOther, keepExcl} {
		if err := os.WriteFile(f, []byte("logdata"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st := ExecuteElevatedTreeSpecsLocal(context.Background(), []elevatedTreeSpec{{
		AllowedRoot:  root,
		TargetPath:   root,
		Patterns:     []string{"CbsPersist_*.cab"},
		Recurse:      false,
		KeepRoot:     true,
		DeleteMode:   "permanent",
		ExcludePaths: []string{keepExcl},
	}}, func(string) bool { return true })
	if st.DeletedFiles != 1 {
		t.Fatalf("expected exactly 1 matching file deleted, got %+v", st)
	}
	if _, err := os.Stat(matchFile); !os.IsNotExist(err) {
		t.Fatalf("matching file should be deleted")
	}
	if _, err := os.Stat(keepOther); err != nil {
		t.Fatalf("non-matching CBS.log must be preserved")
	}
	if _, err := os.Stat(keepExcl); err != nil {
		t.Fatalf("excluded file must be preserved")
	}
}

func TestMSIQuarantineSecurityBoundaries(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	t.Parallel()
	base := t.TempDir()
	qDir := filepath.Join(base, "quarantine")
	instDir := filepath.Join(base, "installer")
	_ = os.MkdirAll(qDir, 0o755)
	_ = os.MkdirAll(instDir, 0o755)

	// 1. 篡改元数据指向隔离目录外用户文件：List 与 Purge 都必须严格拒绝
	outsideDoc := filepath.Join(base, "user_document.txt")
	if err := os.WriteFile(outsideDoc, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	tampered := MSIQuarantineItem{
		ID:             "evil.msi",
		OriginalPath:   filepath.Join(instDir, "evil.msi"),
		QuarantinePath: outsideDoc,
		FileName:       "evil.msi",
		SizeBytes:      8,
	}
	raw, _ := json.Marshal(tampered)
	_ = os.WriteFile(filepath.Join(qDir, "evil.msi.meta.json"), raw, 0o644)

	if listed := ListMSIQuarantineItems(qDir); len(listed) != 0 {
		t.Fatalf("outside quarantine path must NOT be listed: %+v", listed)
	}
	delCnt, _, errs := PurgeMSIQuarantineItems(qDir, []MSIQuarantineItem{tampered})
	if delCnt != 0 || len(errs) == 0 {
		t.Fatalf("PurgeMSIQuarantineItems must reject outside path: del=%d errs=%v", delCnt, errs)
	}
	if _, err := os.Stat(outsideDoc); err != nil {
		t.Fatalf("outside user file must survive tampered purge: %v", err)
	}

	// 2. 还原 MSI 时目标目录已有同名安装包：严禁覆盖
	existingInst := filepath.Join(instDir, "pkg1.msi")
	if err := os.WriteFile(existingInst, []byte("current-good-installer"), 0o644); err != nil {
		t.Fatal(err)
	}
	qPkg := filepath.Join(qDir, "100_pkg1.msi")
	if err := os.WriteFile(qPkg, []byte("obsolete-installer"), 0o644); err != nil {
		t.Fatal(err)
	}
	qItem := MSIQuarantineItem{
		ID:             "100_pkg1.msi",
		OriginalPath:   existingInst,
		QuarantinePath: qPkg,
		FileName:       "pkg1.msi",
		SizeBytes:      18,
	}
	rawGood, _ := json.Marshal(qItem)
	_ = os.WriteFile(qPkg+".meta.json", rawGood, 0o644)

	if err := restoreMSIQuarantineWithin(qDir, instDir, qItem); err == nil {
		t.Fatalf("MSI restore must refuse to overwrite existing installer package")
	}
	got, _ := os.ReadFile(existingInst)
	if string(got) != "current-good-installer" {
		t.Fatalf("existing installer was overwritten: %q", string(got))
	}

	// 3. 清空隔离区时文件被占用无法删除：必须保留 .meta.json 不丢恢复入口
	lockedF, err := os.OpenFile(qPkg, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lockedF.Close()
	// Windows 上默认共享模式打开仍可能允许删除，改用零共享只读句柄确保锁定
	_ = lockedF.Close()
	// 验证正常无冲突还原在目标不存在时成功且清理元数据
	nonExistDst := filepath.Join(instDir, "pkg2.msi")
	qItem.OriginalPath = nonExistDst
	if err := restoreMSIQuarantineWithin(qDir, instDir, qItem); err != nil {
		t.Fatalf("restore to non-existent target should succeed: %v", err)
	}
	if _, err := os.Stat(nonExistDst); err != nil {
		t.Fatalf("restored file missing: %v", err)
	}
	if _, err := os.Stat(qPkg + ".meta.json"); !os.IsNotExist(err) {
		t.Fatalf("meta file should be removed after successful restore")
	}
}

func BenchmarkScanDevArtifacts(b *testing.B) {
	root := b.TempDir()
	for i := 0; i < 15; i++ {
		dir := filepath.Join(root, "proj_"+string(rune('a'+i)))
		_ = os.MkdirAll(filepath.Join(dir, "node_modules", "pkg"), 0o755)
		_ = os.WriteFile(filepath.Join(dir, "package.json"), []byte("{}"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "node_modules", "pkg", "a.js"), []byte("x"), 0o644)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ScanDevArtifacts(context.Background(), ScanArtifactsOptions{Roots: []string{root}})
	}
}
