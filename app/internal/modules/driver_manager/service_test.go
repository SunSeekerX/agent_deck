package drivermgr

import (
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/drivers/hwids"
	"agent_deck/internal/drivers/windrv"
)

func TestConfigSectionRoundTrip(t *testing.T) {
	t.Parallel()
	cfg := appcfg.DefaultConfig()
	sec := LoadConfig(&cfg)
	if !sec.BackupBeforeDelete || !sec.EnableCatalogCheck {
		t.Fatalf("unexpected defaults: %+v", sec)
	}
	sec.ProtectedKeys = []string{"oem12.inf|nv_dispig.inf|32.0.15.7242"}
	if err := SaveConfig(&cfg, sec); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	reloaded := LoadConfig(&cfg)
	if !reloaded.ProtectedKeySet()["oem12.inf|nv_dispig.inf|32.0.15.7242"] {
		t.Fatalf("protected key did not survive roundtrip: %+v", reloaded)
	}
}

func TestBatteryGuardAndDiagnosisAndVendors(t *testing.T) {
	t.Parallel()
	if blocked, _ := CheckBatterySafeForInstall(windrv.PowerStatus{OnAC: false, HasBattery: true, BatteryPercent: 12}); !blocked {
		t.Fatalf("expected <=15%% battery on DC to block driver install")
	}
	if blocked, warn := CheckBatterySafeForInstall(windrv.PowerStatus{OnAC: false, HasBattery: true, BatteryPercent: 45}); blocked || !warn {
		t.Fatalf("expected 45%% battery on DC to warn without blocking")
	}
	if blocked, warn := CheckBatterySafeForInstall(windrv.PowerStatus{OnAC: true, HasBattery: true, BatteryPercent: 10}); blocked || warn {
		t.Fatalf("expected AC power to allow install cleanly")
	}

	d43 := DiagnoseProblemCode(43)
	if d43.Severity != "error" || !d43.CanRollbk {
		t.Fatalf("unexpected Code 43 diagnosis: %+v", d43)
	}
	d22 := DiagnoseProblemCode(22)
	if !d22.CanEnable {
		t.Fatalf("Code 22 should allow enable action")
	}

	vendors := CollectOfficialVendors([]windrv.DeviceInfo{
		{Present: true, Manufacturer: "NVIDIA", HWMatch: &hwids.Match{OfficialSupport: hwids.ResolveOfficialSupport("10DE", "", "")}},
		{Present: true, Manufacturer: "Intel", HWMatch: &hwids.Match{OfficialSupport: hwids.ResolveOfficialSupport("8086", "", "")}},
		{Present: true, Virtual: true, Manufacturer: "Microsoft"},
	})
	if len(vendors) != 2 || vendors[0].ID != "nvidia" {
		t.Fatalf("unexpected official vendors: %+v", vendors)
	}
}
