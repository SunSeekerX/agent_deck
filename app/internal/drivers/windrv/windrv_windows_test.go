//go:build windows

package windrv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"agent_deck/internal/kit/winelev"
)

func TestDrvStoreStructLayoutsAndPowerProbe(t *testing.T) {
	t.Parallel()
	if got := unsafe.Sizeof(driverPackageInfo{}); got != 696 {
		t.Fatalf("driverPackageInfo size=%d, want 696", got)
	}
	if got := unsafe.Sizeof(driverPackageVersionInfo{}); got != 1776 {
		t.Fatalf("driverPackageVersionInfo size=%d, want 1776", got)
	}
	_ = QueryPowerStatus()
	fb := CheckDisplayFallbackSafe()
	t.Logf("DisplayFallbackSafe=%v (basicDisplayDisabled=%v basicRenderDisabled=%v)", fb.Safe, fb.BasicDisplayDisabled, fb.BasicRenderDisabled)
}

func TestCatalogMemberVerificationAgainstRealSignedDriverAndTamperedFile(t *testing.T) {
	t.Parallel()
	// 在本机真实 DriverStore 中找一个同时包含已签名 .cat 与同名 .inf 的驱动包只读校验
	repo := filepath.Join(os.Getenv("SystemRoot"), "System32", "DriverStore", "FileRepository")
	entries, err := os.ReadDir(repo)
	if err != nil {
		t.Skipf("cannot read FileRepository: %v", err)
	}
	var catPath, infPath string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(repo, e.Name())
		sub, serr := os.ReadDir(dir)
		if serr != nil {
			continue
		}
		var cFile, iFile string
		for _, f := range sub {
			if f.IsDir() {
				continue
			}
			low := strings.ToLower(f.Name())
			if strings.HasSuffix(low, ".cat") && cFile == "" {
				cFile = filepath.Join(dir, f.Name())
			}
			if strings.HasSuffix(low, ".inf") && iFile == "" {
				iFile = filepath.Join(dir, f.Name())
			}
		}
		if cFile != "" && iFile != "" {
			if _, ok, verr := VerifyFileSignatureCached(cFile); verr == nil && ok {
				if signer, mOK, merr := VerifyCatalogMemberCached(cFile, iFile); merr == nil && mOK {
					catPath, infPath = cFile, iFile
					t.Logf("Verified real signed catalog binding: %s -> %s (signer=%s)", filepath.Base(cFile), filepath.Base(iFile), signer)
					break
				}
			}
		}
	}
	if catPath == "" {
		t.Skip("no matching signed catalog+inf pair found in DriverStore")
	}

	// 伪造一个未入该 .cat 的 .inf 必须被严格拒绝
	fakeInf := filepath.Join(t.TempDir(), filepath.Base(infPath))
	if err := os.WriteFile(fakeInf, []byte("[Version]\nSignature=\"$Windows NT$\"\n; tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := VerifyCatalogMemberCached(catPath, fakeInf); ok || err == nil {
		t.Fatalf("unbound/tampered .inf MUST NOT pass catalog member verification")
	}
}

func TestWUASearchRespectsCancelledContextAndReenumerateOpRegistered(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SearchWindowsUpdateDrivers(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled WUA search must return context.Canceled, got %v", err)
	}
	found := false
	for _, op := range winelev.RegisteredOps() {
		if op == OpReenumerateHardware {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected %s registered in winelev allowlist", OpReenumerateHardware)
	}
}
