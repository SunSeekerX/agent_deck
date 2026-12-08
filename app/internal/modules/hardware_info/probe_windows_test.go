//go:build windows

package hardwareinfo

import (
	"context"
	"testing"
	"time"
)

func TestWindowsHardwareScanAndLiveSample(t *testing.T) {
	svc := NewService()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	snap, err := svc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if snap.ElapsedMs <= 0 || snap.ElapsedMs > 5000 {
		t.Fatalf("expected fast native zero-subprocess scan (<5s), got %dms", snap.ElapsedMs)
	}
	if snap.CPU.Name == "" || snap.CPU.PhysicalCores <= 0 || snap.CPU.LogicalCores <= 0 {
		t.Fatalf("unexpected CPU info: %+v", snap.CPU)
	}
	if snap.Memory.TotalBytes == 0 {
		t.Fatalf("expected non-zero system memory")
	}
	if len(snap.Volumes) == 0 && len(snap.Disks) == 0 {
		t.Fatalf("expected at least one mounted volume or physical disk")
	}
	if snap.AIReadiness.Score < 20 || snap.AIReadiness.Score > 100 || len(snap.AIReadiness.ModelTiers) != 4 {
		t.Fatalf("unexpected AI readiness evaluation: %+v", snap.AIReadiness)
	}

	live := svc.SampleLive(ctx)
	if live.MemTotalBytes == 0 {
		t.Fatalf("expected live telemetry MemTotalBytes > 0")
	}

	t.Logf("Native Windows hardware scan completed in %dms: CPU=%q (%dC/%dT) RAM=%s (%d DIMMs) GPUs=%d Disks=%d Displays=%d NICs=%d AI=%d/100 (%s)",
		snap.ElapsedMs,
		snap.CPU.Name,
		snap.CPU.PhysicalCores,
		snap.CPU.LogicalCores,
		FormatBytesIEC(snap.Memory.TotalBytes),
		len(snap.Memory.Modules),
		len(snap.GPUs),
		len(snap.Disks),
		len(snap.Displays),
		len(snap.Networks),
		snap.AIReadiness.Score,
		snap.AIReadiness.RecommendedMaxParams,
	)
	for _, g := range snap.GPUs {
		t.Logf("  GPU[%d]: %q discrete=%v vram=%s driver=%s cuda=%s temp=%dC", g.Index, g.Name, g.Discrete, FormatBytesIEC(g.VRAMBytes), g.DriverVersion, g.CUDAVersion, g.TempC)
	}
	for _, d := range snap.Disks {
		t.Logf("  Disk[%d]: %q bus=%s media=%s size=%s vols=%d", d.Index, d.Model, d.BusType, d.MediaType, FormatStorageCapacity(d.SizeBytes), len(d.Volumes))
	}
	for _, m := range snap.Displays {
		t.Logf("  Display: %s %q %dx%d@%dHz %.1f\" primary=%v", m.Manufacturer, m.Model, m.Width, m.Height, m.RefreshHz, m.DiagonalInch, m.Primary)
	}
}

func TestProbeMemoryWindowsRunningSpeedPrefersConfiguredOverRated(t *testing.T) {
	// 两根均运行在 4800 MT/s、标称 6000 MT/s 的内存，必须汇总为 4800 MT/s（而非误落入 else-if 分支读成 6000 MT/s）
	sm := SMBIOSInfo{
		TotalSlots: 4,
		Modules: []MemoryModule{
			{Slot: "DIMM_A2", SizeBytes: 32 << 30, Type: "DDR5", SpeedMTs: 6000, ConfiguredMTs: 4800},
			{Slot: "DIMM_B2", SizeBytes: 32 << 30, Type: "DDR5", SpeedMTs: 6000, ConfiguredMTs: 4800},
		},
	}
	mem := probeMemoryWindows(sm)
	if mem.MaxSpeedMTs != 4800 {
		t.Fatalf("expected MaxSpeedMTs=4800 when both DIMMs run at ConfiguredMTs=4800 (rated 6000), got %d", mem.MaxSpeedMTs)
	}

	// 若未上报 ConfiguredMTs（为 0），则平滑回退标称 SpeedMTs
	smFallback := SMBIOSInfo{
		TotalSlots: 2,
		Modules: []MemoryModule{
			{Slot: "DIMM_A1", SizeBytes: 16 << 30, Type: "DDR4", SpeedMTs: 3200, ConfiguredMTs: 0},
		},
	}
	if got := probeMemoryWindows(smFallback).MaxSpeedMTs; got != 3200 {
		t.Fatalf("expected fallback SpeedMTs=3200 when ConfiguredMTs=0, got %d", got)
	}
}
