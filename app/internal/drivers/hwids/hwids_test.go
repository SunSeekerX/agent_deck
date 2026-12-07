package hwids

import (
	"strings"
	"testing"
)

func TestLookupPCIUSBAndPNP(t *testing.T) {
	t.Parallel()

	// Windows SUBSYS 顺序验证：SUBSYS_40901458 -> SubDevice=4090, SubVendor=1458 (Gigabyte)
	m, ok := LookupHardwareID(`PCI\VEN_10DE&DEV_2684&SUBSYS_40901458&REV_A1`)
	if !ok {
		t.Fatalf("expected PCI match")
	}
	if m.VendorID != "10DE" || m.DeviceID != "2684" || m.SubVendorID != "1458" || m.SubDeviceID != "4090" {
		t.Fatalf("unexpected parsed PCI IDs: %+v", m)
	}
	if !strings.Contains(strings.ToLower(m.VendorName), "nvidia") {
		t.Fatalf("expected NVIDIA vendor, got %q", m.VendorName)
	}
	if !strings.Contains(strings.ToLower(m.SubVendorName), "giga-byte") && !strings.Contains(strings.ToLower(m.SubVendorName), "gigabyte") {
		t.Fatalf("expected Gigabyte sub-vendor, got %q", m.SubVendorName)
	}
	if m.OfficialSupport == nil || m.OfficialSupport.ID != "nvidia" {
		t.Fatalf("expected NVIDIA official support URL, got %+v", m.OfficialSupport)
	}

	// USB 解析
	um, ok := LookupHardwareID(`USB\VID_046D&PID_C52B&REV_1201`)
	if !ok || !strings.Contains(strings.ToLower(um.VendorName), "logitech") {
		t.Fatalf("expected Logitech USB match, got ok=%v match=%+v", ok, um)
	}

	// PNP/ACPI 解析
	pm, ok := LookupHardwareID(`ACPI\VEN_INT&DEV_3400`)
	if ok && pm.VendorName == "" {
		t.Fatalf("PNP match must have vendor name")
	}
	if LookupPNP("DEL") == "" {
		t.Fatalf("expected DEL in pnp.ids")
	}
}

func BenchmarkLookupHardwareID(b *testing.B) {
	_, _ = LookupHardwareID(`PCI\VEN_10DE&DEV_2684&SUBSYS_40901458&REV_A1`)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = LookupHardwareID(`PCI\VEN_10DE&DEV_2684&SUBSYS_40901458&REV_A1`)
	}
}
