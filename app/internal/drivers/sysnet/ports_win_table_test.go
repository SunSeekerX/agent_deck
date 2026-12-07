package sysnet

import (
	"encoding/binary"
	"net"
	"testing"
	"unicode/utf16"
)

func htonsUint32(port uint16) uint32 {
	b0 := byte(port >> 8)
	b1 := byte(port & 0xff)
	return uint32(b0) | (uint32(b1) << 8)
}

func ipv4ToWinUint32(s string) uint32 {
	v4 := net.ParseIP(s).To4()
	return binary.LittleEndian.Uint32(v4)
}

func TestParseWinExtendedTCPAndUDPTables(t *testing.T) {
	t.Parallel()

	// 1. MIB_TCPTABLE_OWNER_PID: 3 rows (2 LISTENING + 1 ESTABLISHED that must be skipped)
	tcp4Buf := make([]byte, 4+3*winTCPRowOwnerPIDSize)
	binary.LittleEndian.PutUint32(tcp4Buf[0:4], 3)
	writeTCP4Row := func(idx int, state uint32, ip string, port uint16, pid uint32) {
		off := 4 + idx*winTCPRowOwnerPIDSize
		binary.LittleEndian.PutUint32(tcp4Buf[off:off+4], state)
		binary.LittleEndian.PutUint32(tcp4Buf[off+4:off+8], ipv4ToWinUint32(ip))
		binary.LittleEndian.PutUint32(tcp4Buf[off+8:off+12], htonsUint32(port))
		binary.LittleEndian.PutUint32(tcp4Buf[off+20:off+24], pid)
	}
	writeTCP4Row(0, winMIBTCPStateListen, "0.0.0.0", 3000, 14220)
	writeTCP4Row(1, 5 /* ESTABLISHED */, "127.0.0.1", 54321, 9812)
	writeTCP4Row(2, winMIBTCPStateListen, "127.0.0.1", 8080, 9812)

	tcp4 := parseWinTCP4ListenerTable(tcp4Buf)
	if len(tcp4) != 2 {
		t.Fatalf("expected 2 tcp4 listening rows, got %d: %+v", len(tcp4), tcp4)
	}
	if tcp4[0].Port != 3000 || tcp4[0].Address != "0.0.0.0" || !tcp4[0].ExposedPublic || tcp4[0].PID != 14220 || tcp4[0].Protocol != "tcp" {
		t.Fatalf("unexpected tcp4[0]: %+v", tcp4[0])
	}
	if tcp4[1].Port != 8080 || tcp4[1].Address != "127.0.0.1" || tcp4[1].ExposedPublic || tcp4[1].PID != 9812 {
		t.Fatalf("unexpected tcp4[1]: %+v", tcp4[1])
	}

	// 2. MIB_TCP6TABLE_OWNER_PID: 2 rows (:: 445 PID 4 + ::1 5173)
	tcp6Buf := make([]byte, 4+2*winTCP6RowOwnerPIDSize)
	binary.LittleEndian.PutUint32(tcp6Buf[0:4], 2)
	writeTCP6Row := func(idx int, ip string, port uint16, state uint32, pid uint32) {
		off := 4 + idx*winTCP6RowOwnerPIDSize
		copy(tcp6Buf[off:off+16], net.ParseIP(ip).To16())
		binary.LittleEndian.PutUint32(tcp6Buf[off+20:off+24], htonsUint32(port))
		binary.LittleEndian.PutUint32(tcp6Buf[off+48:off+52], state)
		binary.LittleEndian.PutUint32(tcp6Buf[off+52:off+56], pid)
	}
	writeTCP6Row(0, "::", 445, winMIBTCPStateListen, 4)
	writeTCP6Row(1, "::1", 5173, winMIBTCPStateListen, 15010)

	tcp6 := parseWinTCP6ListenerTable(tcp6Buf)
	if len(tcp6) != 2 {
		t.Fatalf("expected 2 tcp6 rows, got %d: %+v", len(tcp6), tcp6)
	}
	if tcp6[0].Port != 445 || tcp6[0].Protocol != "tcp6" || !tcp6[0].ExposedPublic || !tcp6[0].Protected {
		t.Fatalf("unexpected tcp6[0]: %+v", tcp6[0])
	}
	if tcp6[1].Port != 5173 || tcp6[1].Address != "::1" || tcp6[1].ExposedPublic {
		t.Fatalf("unexpected tcp6[1]: %+v", tcp6[1])
	}

	// 3. MIB_UDPTABLE_OWNER_PID + MIB_UDP6TABLE_OWNER_PID + dedup merge
	udp4Buf := make([]byte, 4+2*winUDPRowOwnerPIDSize)
	binary.LittleEndian.PutUint32(udp4Buf[0:4], 2)
	binary.LittleEndian.PutUint32(udp4Buf[4:8], ipv4ToWinUint32("0.0.0.0"))
	binary.LittleEndian.PutUint32(udp4Buf[8:12], htonsUint32(5353))
	binary.LittleEndian.PutUint32(udp4Buf[12:16], 3204)
	// Duplicate entry to verify deduplication
	copy(udp4Buf[4+winUDPRowOwnerPIDSize:], udp4Buf[4:4+winUDPRowOwnerPIDSize])

	udp6Buf := make([]byte, 4+winUDP6RowOwnerPIDSize)
	binary.LittleEndian.PutUint32(udp6Buf[0:4], 1)
	copy(udp6Buf[4:20], net.ParseIP("::").To16())
	binary.LittleEndian.PutUint32(udp6Buf[24:28], htonsUint32(5353))
	binary.LittleEndian.PutUint32(udp6Buf[28:32], 3204)

	udp4 := parseWinUDP4OwnerTable(udp4Buf)
	udp6 := parseWinUDP6OwnerTable(udp6Buf)
	merged := mergeWinListeningPorts(tcp4, tcp6, udp4, udp6)
	if len(merged) != 6 {
		t.Fatalf("expected 6 deduplicated merged ports, got %d: %+v", len(merged), merged)
	}
	// Must be sorted ascending by port: 445, 3000, 5173, 5353(udp), 5353(udp6), 8080
	wantPorts := []int{445, 3000, 5173, 5353, 5353, 8080}
	for i, wp := range wantPorts {
		if merged[i].Port != wp {
			t.Fatalf("merged[%d].Port = %d, want %d (all=%+v)", i, merged[i].Port, wp, merged)
		}
	}

	// 4. Truncated buffer must never panic and only parse complete rows
	trunc := make([]byte, 4+winTCPRowOwnerPIDSize+7)
	binary.LittleEndian.PutUint32(trunc[0:4], 99)
	binary.LittleEndian.PutUint32(trunc[4:8], winMIBTCPStateListen)
	binary.LittleEndian.PutUint32(trunc[8:12], ipv4ToWinUint32("127.0.0.1"))
	binary.LittleEndian.PutUint32(trunc[12:16], htonsUint32(9000))
	binary.LittleEndian.PutUint32(trunc[24:28], 1234)
	gotTrunc := parseWinTCP4ListenerTable(trunc)
	if len(gotTrunc) != 1 || gotTrunc[0].Port != 9000 {
		t.Fatalf("unexpected truncated parse: %+v", gotTrunc)
	}
}

func TestWSLRunningDetectionAndNoWakeGuard(t *testing.T) {
	t.Parallel()

	// wslservice.exe alone must NOT count as a running WSL VM!
	if hasRunningWSLVMProcess(map[uint32]string{100: "wslservice.exe", 200: "svchost.exe"}) {
		t.Fatal("wslservice.exe alone must not trigger running WSL VM detection")
	}
	for _, proc := range []string{"vmmem", "vmmemWSL", "VmmemWSL.exe", "wslhost.exe"} {
		if !hasRunningWSLVMProcess(map[uint32]string{100: proc}) {
			t.Fatalf("expected %q to be detected as running WSL VM/host process", proc)
		}
	}

	// UTF-16LE with BOM output from wsl.exe --list --quiet --running
	text := "docker-desktop\r\ndocker-desktop-data\r\nUbuntu-24.04\r\nDebian\r\n"
	u16 := utf16.Encode([]rune(text))
	raw := make([]byte, 2+len(u16)*2)
	raw[0], raw[1] = 0xFF, 0xFE
	for i, c := range u16 {
		binary.LittleEndian.PutUint16(raw[2+i*2:], c)
	}

	running := parseWSLRunningDistroNames(raw)
	if len(running) != 2 || running[0] != "Ubuntu-24.04" || running[1] != "Debian" {
		t.Fatalf("unexpected running distros: %+v", running)
	}
	if got := selectRunningWSLDistro(running, "Debian"); got != "Debian" {
		t.Fatalf("selectRunningWSLDistro preferred = %q, want Debian", got)
	}
	if got := selectRunningWSLDistro(running, "StoppedArch"); got != "Ubuntu-24.04" {
		t.Fatalf("selectRunningWSLDistro fallback = %q, want Ubuntu-24.04", got)
	}
	if got := selectRunningWSLDistro(nil, "Ubuntu-24.04"); got != "" {
		t.Fatalf("expected empty distro when none running, got %q", got)
	}
}

func TestNVMLSnapshotBuilders(t *testing.T) {
	t.Parallel()

	if got := parseCStringBytes([]byte{'R', 'T', 'X', ' ', '4', '0', '9', '0', 0, 'X', 'Y'}); got != "RTX 4090" {
		t.Fatalf("parseCStringBytes = %q, want RTX 4090", got)
	}
	snap := buildGPUSnapshotFromNVML("NVIDIA GeForce RTX 4090", 4096<<20, 24576<<20, 38, 54)
	if !snap.Available || snap.Name != "NVIDIA GeForce RTX 4090" || snap.UsedMB != 4096 || snap.TotalMB != 24576 || snap.UtilPercent != 38 || snap.TempC != 54 {
		t.Fatalf("unexpected NVML GPUSnapshot: %+v", snap)
	}
	if zero := buildGPUSnapshotFromNVML("Bad", 0, 0, 0, 0); zero.Available {
		t.Fatalf("zero total memory must not report Available=true")
	}
}
