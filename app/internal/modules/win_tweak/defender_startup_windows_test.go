//go:build windows

package wintweak

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	winreg "golang.org/x/sys/windows/registry"
)

func TestWindowsNativeWin32AndRegistryProbes(t *testing.T) {
	if gb := probeMemoryTotalGBNative(); gb <= 0 {
		t.Fatalf("probeMemoryTotalGBNative() = %.1f, want > 0", gb)
	}
	if disks := probeDiskSummaryNative(); disks == "" {
		t.Fatal("probeDiskSummaryNative() returned empty summary on Windows host")
	}
	if _, ok := probeModernStandbyNative(); !ok {
		t.Fatal("probeModernStandbyNative() failed CallNtPowerInformation")
	}
	if _, ok := readActivePowerSchemeUltimateNative(); !ok {
		t.Fatal("readActivePowerSchemeUltimateNative() failed PowerGetActiveScheme")
	}

	// Defender exclusions direct registry probe must return Supported=true without spawning PowerShell
	defState := ListDefenderExclusions(context.Background())
	if !defState.Supported {
		t.Fatalf("ListDefenderExclusions expected Supported=true on Windows, got %+v", defState)
	}
	if defState.Error != "" && !defState.NeedsAdmin {
		t.Logf("ListDefenderExclusions non-admin error: %+v", defState)
	}

	// Startup items pure winreg enumeration must succeed cleanly
	if _, err := ListStartupItems(context.Background()); err != nil {
		t.Fatalf("ListStartupItems failed: %v", err)
	}
}

func TestWindowsDirectStartupRegistryMovePreservesValueType(t *testing.T) {
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	baseKey := `Software\AgentDeckTestStartup_` + suffix
	srcPath := baseKey + `\Run`
	dstPath := baseKey + `\DisabledRun`
	t.Cleanup(func() {
		_ = winreg.DeleteKey(winreg.CURRENT_USER, srcPath)
		_ = winreg.DeleteKey(winreg.CURRENT_USER, dstPath)
		_ = winreg.DeleteKey(winreg.CURRENT_USER, baseKey)
	})

	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, srcPath, winreg.SET_VALUE)
	if err != nil {
		t.Fatalf("CreateKey src: %v", err)
	}
	wantCmd := `%LOCALAPPDATA%\Programs\agent_deck\agent_deck.exe --tray`
	if err := k.SetExpandStringValue("TestExpandItem", wantCmd); err != nil {
		_ = k.Close()
		t.Fatalf("SetExpandStringValue: %v", err)
	}
	_ = k.Close()

	// Disable: move from src -> dst preserving REG_EXPAND_SZ
	if err := dsMoveStartupRegValue(winreg.CURRENT_USER, srcPath, dstPath, "TestExpandItem", ""); err != nil {
		t.Fatalf("dsMoveStartupRegValue disable: %v", err)
	}
	dk, err := winreg.OpenKey(winreg.CURRENT_USER, dstPath, winreg.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open dst after move: %v", err)
	}
	gotVal, gotType, err := dk.GetStringValue("TestExpandItem")
	_ = dk.Close()
	if err != nil || gotVal != wantCmd || gotType != winreg.EXPAND_SZ {
		t.Fatalf("moved value mismatch: val=%q type=%d err=%v", gotVal, gotType, err)
	}
	if sk, err := winreg.OpenKey(winreg.CURRENT_USER, srcPath, winreg.QUERY_VALUE); err == nil {
		_, _, verr := sk.GetStringValue("TestExpandItem")
		_ = sk.Close()
		if verr == nil {
			t.Fatal("expected value removed from src key after move")
		}
	}

	// Re-enable: move back from dst -> src
	if err := dsMoveStartupRegValue(winreg.CURRENT_USER, dstPath, srcPath, "TestExpandItem", ""); err != nil {
		t.Fatalf("dsMoveStartupRegValue enable: %v", err)
	}
	sk, err := winreg.OpenKey(winreg.CURRENT_USER, srcPath, winreg.QUERY_VALUE)
	if err != nil {
		t.Fatalf("open src after restore: %v", err)
	}
	restoredVal, restoredType, err := sk.GetStringValue("TestExpandItem")
	_ = sk.Close()
	if err != nil || !strings.EqualFold(restoredVal, wantCmd) || restoredType != winreg.EXPAND_SZ {
		t.Fatalf("restored value mismatch: val=%q type=%d err=%v", restoredVal, restoredType, err)
	}
}
