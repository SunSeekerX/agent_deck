package hardwareinfo

import (
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

func buildSMBIOSStruct(structType byte, body []byte, strs ...string) []byte {
	hdr := make([]byte, 4+len(body))
	hdr[0] = structType
	hdr[1] = byte(len(hdr))
	copy(hdr[4:], body)
	out := append([]byte(nil), hdr...)
	if len(strs) == 0 {
		return append(out, 0, 0)
	}
	for _, s := range strs {
		out = append(out, []byte(s)...)
		out = append(out, 0)
	}
	return append(out, 0)
}

func TestParseSMBIOSRawFullDesktop(t *testing.T) {
	t.Parallel()

	var table []byte
	// Type 0: BIOS (len 10)
	b0 := make([]byte, 6)
	b0[0] = 1 // vendor
	b0[1] = 2 // version
	b0[4] = 3 // date
	table = append(table, buildSMBIOSStruct(0, b0, "American Megatrends Inc.", "1801", "11/12/2025")...)

	// Type 1: System (len 8)
	b1 := make([]byte, 4)
	b1[0] = 1
	b1[1] = 2
	table = append(table, buildSMBIOSStruct(1, b1, "To be filled by O.E.M.", "ROG Desktop")...)

	// Type 2: Baseboard (len 8)
	b2 := make([]byte, 4)
	b2[0] = 1
	b2[1] = 2
	b2[2] = 3
	table = append(table, buildSMBIOSStruct(2, b2, "ASUSTeK COMPUTER INC.", "ROG STRIX Z790-E", "Rev 1.xx")...)

	// Type 3: Chassis (Tower = 7)
	b3 := make([]byte, 4)
	b3[1] = 7
	table = append(table, buildSMBIOSStruct(3, b3)...)

	// Type 4: Processor (len 48)
	b4 := make([]byte, 44)
	b4[0] = 1                                         // socket (offset 4)
	b4[1] = 3                                         // Central Processor (offset 5)
	b4[3] = 2                                         // vendor (offset 7)
	b4[12] = 3                                        // version/name (offset 16)
	binary.LittleEndian.PutUint16(b4[16:18], 6000)    // max MHz (offset 20)
	binary.LittleEndian.PutUint16(b4[18:20], 3200)    // cur MHz (offset 22)
	b4[20] = 0x41                                     // populated + enabled (offset 24)
	b4[31] = 24                                       // cores (offset 35)
	b4[33] = 32                                       // threads (offset 37)
	table = append(table, buildSMBIOSStruct(4, b4, "LGA1700", "Intel", "Intel Core i9-14900K")...)

	// Type 16: Physical Memory Array (4 slots)
	b16 := make([]byte, 11)
	b16[1] = 0x03 // System Memory (offset 5)
	binary.LittleEndian.PutUint16(b16[9:11], 4) // NumberOfMemoryDevices (offset 13)
	table = append(table, buildSMBIOSStruct(16, b16)...)

	// Type 17: 32GB DDR5 6000 MT/s DIMM (extended size 0x7FFF)
	b17 := make([]byte, 36)
	binary.LittleEndian.PutUint16(b17[8:10], 0x7FFF) // size -> extended (offset 12)
	b17[10] = 0x09                                   // DIMM (offset 14)
	b17[12] = 1                                      // slot (offset 16)
	b17[13] = 2                                      // bank (offset 17)
	b17[14] = 0x22                                   // DDR5 (offset 18)
	binary.LittleEndian.PutUint16(b17[17:19], 6000)  // speed (offset 21)
	b17[19] = 3                                      // manufacturer (offset 23)
	b17[22] = 4                                      // part number (offset 26)
	binary.LittleEndian.PutUint32(b17[24:28], 32768) // 32768 MB (offset 28)
	binary.LittleEndian.PutUint16(b17[28:30], 6000)  // configured speed (offset 32)
	binary.LittleEndian.PutUint16(b17[34:36], 1350)  // voltage mV (offset 38)
	table = append(table, buildSMBIOSStruct(17, b17, "DIMM_A2", "BANK 0", "80AD", "F5-6000J3040G32G")...)

	// Type 17: empty slot (size == 0 -> skipped)
	b17Empty := make([]byte, 20)
	table = append(table, buildSMBIOSStruct(17, b17Empty, "DIMM_A1")...)

	// Type 127: End of Table
	table = append(table, buildSMBIOSStruct(127, nil)...)

	raw := make([]byte, 8+len(table))
	raw[1] = 3
	raw[2] = 5
	binary.LittleEndian.PutUint32(raw[4:8], uint32(len(table)))
	copy(raw[8:], table)

	got := ParseSMBIOSRaw(raw)
	if got.Board.BIOSVendor != "American Megatrends Inc." || got.Board.BIOSVersion != "1801" || got.Board.BIOSDate != "11/12/2025" {
		t.Fatalf("unexpected BIOS info: %+v", got.Board)
	}
	if got.Board.Manufacturer != "" {
		t.Fatalf("expected O.E.M. placeholder filtered, got %q", got.Board.Manufacturer)
	}
	if got.Board.BoardModel != "ROG STRIX Z790-E" || got.Board.ChassisType != "Tower" {
		t.Fatalf("unexpected board/chassis: %+v", got.Board)
	}
	if got.CPUSocket != "LGA1700" || got.CPUMaxMHz != 6000 || got.CPUCores != 24 || got.CPUThreads != 32 {
		t.Fatalf("unexpected CPU SMBIOS: %+v", got)
	}
	if got.TotalSlots != 4 || len(got.Modules) != 1 {
		t.Fatalf("expected 4 total slots and 1 populated DIMM, got total=%d modules=%d", got.TotalSlots, len(got.Modules))
	}
	m := got.Modules[0]
	if m.SizeBytes != 32*giB || m.Type != "DDR5" || m.ConfiguredMTs != 6000 || m.Manufacturer != "SK Hynix" || m.FormFactor != "DIMM" {
		t.Fatalf("unexpected DIMM parsed: %+v", m)
	}
}

func TestParseEDIDMonitorDescriptor(t *testing.T) {
	t.Parallel()

	raw := make([]byte, 128)
	copy(raw[0:8], []byte{0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x00})
	// PNP "GSM" (G=7, S=19, M=13) -> (7<<10)|(19<<5)|13 = 0x1E6D
	binary.BigEndian.PutUint16(raw[8:10], (7<<10)|(19<<5)|13)
	raw[17] = 34 // 1990 + 34 = 2024
	raw[21] = 60 // 60 cm
	raw[22] = 34 // 34 cm (~27.1")

	// Descriptor 0 @54: Detailed Timing 3840x2160
	raw[54] = 0x02
	raw[55] = 0x3A
	raw[56] = byte(3840 & 0xFF)
	raw[58] = byte((3840 >> 8) << 4)
	raw[59] = byte(2160 & 0xFF)
	raw[61] = byte((2160 >> 8) << 4)

	// Descriptor 1 @72: Monitor Name (0xFC)
	raw[75] = 0xFC
	copy(raw[77:90], []byte("LG ULTRAGEAR\n"))

	edid := ParseEDID(raw)
	if !edid.Valid {
		t.Fatal("expected valid EDID")
	}
	if edid.PNPCode != "GSM" || edid.Manufacturer != "LG" {
		t.Fatalf("unexpected PNP/manufacturer: %+v", edid)
	}
	if edid.Model != "LG ULTRAGEAR" || edid.ManufactureYear != 2024 {
		t.Fatalf("unexpected model/year: %+v", edid)
	}
	if edid.PreferredWidth != 3840 || edid.PreferredHeight != 2160 {
		t.Fatalf("unexpected preferred timing: %dx%d", edid.PreferredWidth, edid.PreferredHeight)
	}
	if edid.DiagonalInch < 26.5 || edid.DiagonalInch > 27.5 {
		t.Fatalf("unexpected diagonal inch: %.1f", edid.DiagonalInch)
	}
}

func TestEvaluateAIReadinessTiers(t *testing.T) {
	t.Parallel()

	demo := BuildDemoSnapshot()
	if demo.AIReadiness.Tier != "flagship" || demo.AIReadiness.Score < 85 {
		t.Fatalf("expected RTX 4090 demo to be flagship >=85, got %+v", demo.AIReadiness)
	}
	if len(demo.AIReadiness.ModelTiers) != 4 || demo.AIReadiness.ModelTiers[0].Status != "optimal" {
		t.Fatalf("unexpected demo model tiers: %+v", demo.AIReadiness.ModelTiers)
	}

	cpuOnly := HardwareSnapshot{
		CPU:    CPUInfo{Name: "Intel i5", PhysicalCores: 6, LogicalCores: 12},
		Memory: MemoryInfo{TotalBytes: 32 * giB},
		GPUs:   []GPUInfo{{Name: "Intel UHD", Discrete: false, VRAMBytes: 128 * miB}},
	}
	rep := EvaluateAIReadiness(cpuOnly)
	if rep.Tier != "cpu_only" || rep.TotalDiscreteVRAMBytes != 0 {
		t.Fatalf("expected cpu_only tier, got %+v", rep)
	}
	if rep.ModelTiers[0].Status != "ram_offload" {
		t.Fatalf("expected 7B-8B on 32GB CPU-only to be ram_offload, got %+v", rep.ModelTiers[0])
	}
}

func TestSpecSheetExportFormats(t *testing.T) {
	t.Parallel()

	snap := BuildDemoSnapshot()
	txtZH := FormatSpecSheetText(snap, "zh-Hans")
	if !strings.Contains(txtZH, "本机硬件配置单") || !strings.Contains(txtZH, "RTX 4090") || !strings.Contains(txtZH, "SK Hynix") {
		t.Fatalf("unexpected zh spec sheet:\n%s", txtZH)
	}
	txtEN := FormatSpecSheetText(snap, "en")
	if !strings.Contains(txtEN, "Hardware Spec Sheet") || !strings.Contains(txtEN, "Local AI Readiness") {
		t.Fatalf("unexpected en spec sheet:\n%s", txtEN)
	}
	md := FormatSpecSheetMarkdown(snap, "zh-Hans")
	if !strings.Contains(md, "# AgentDeck") || !strings.Contains(md, "DIMM_A2") {
		t.Fatalf("unexpected markdown report:\n%s", md)
	}
	raw, err := FormatSpecSheetJSON(snap)
	if err != nil {
		t.Fatalf("FormatSpecSheetJSON failed: %v", err)
	}
	var decoded HardwareSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("round-trip JSON failed: %v", err)
	}
	if decoded.CPU.Name != snap.CPU.Name || len(decoded.GPUs) != len(snap.GPUs) {
		t.Fatalf("JSON round-trip mismatch: %+v", decoded.CPU)
	}
}
