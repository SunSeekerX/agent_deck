package sysnet

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"unicode/utf16"
)

const (
	winMIBTCPStateListen uint32 = 2

	winTCPRowOwnerPIDSize  = 24 // State(4)+LocalAddr(4)+LocalPort(4)+RemoteAddr(4)+RemotePort(4)+OwningPID(4)
	winTCP6RowOwnerPIDSize = 56 // LocalAddr(16)+LocalScopeID(4)+LocalPort(4)+RemoteAddr(16)+RemoteScopeID(4)+RemotePort(4)+State(4)+OwningPID(4)
	winUDPRowOwnerPIDSize  = 12 // LocalAddr(4)+LocalPort(4)+OwningPID(4)
	winUDP6RowOwnerPIDSize = 28 // LocalAddr(16)+LocalScopeID(4)+LocalPort(4)+OwningPID(4)
)

func winPortFromNetworkUint32(raw uint32) int {
	b0 := byte(raw & 0xff)
	b1 := byte((raw >> 8) & 0xff)
	return int(uint16(b0)<<8 | uint16(b1))
}

func winIPv4FromUint32(v uint32) string {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	return net.IP(b[:]).String()
}

// parseWinTCP4ListenerTable parses a raw Windows MIB_TCPTABLE_OWNER_PID buffer
// returned by GetExtendedTcpTable(AF_INET, TCP_TABLE_OWNER_PID_LISTENER).
func parseWinTCP4ListenerTable(buf []byte) []ListeningPort {
	if len(buf) < 4 {
		return nil
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	maxFit := (len(buf) - 4) / winTCPRowOwnerPIDSize
	if count > maxFit {
		count = maxFit
	}
	if count <= 0 {
		return nil
	}
	out := make([]ListeningPort, 0, count)
	for i := 0; i < count; i++ {
		off := 4 + i*winTCPRowOwnerPIDSize
		state := binary.LittleEndian.Uint32(buf[off : off+4])
		if state != winMIBTCPStateListen {
			continue
		}
		localAddr := binary.LittleEndian.Uint32(buf[off+4 : off+8])
		localPort := winPortFromNetworkUint32(binary.LittleEndian.Uint32(buf[off+8 : off+12]))
		if localPort <= 0 || localPort > 65535 {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
		addr := winIPv4FromUint32(localAddr)
		out = append(out, ListeningPort{
			Protocol:      "tcp",
			Address:       addr,
			Port:          localPort,
			PID:           pid,
			Env:           "windows",
			ExposedPublic: IsExposedAddress(addr),
			Protected:     IsProtectedProcess(pid, ""),
			State:         "LISTENING",
		})
	}
	return out
}

// parseWinTCP6ListenerTable parses a raw Windows MIB_TCP6TABLE_OWNER_PID buffer
// returned by GetExtendedTcpTable(AF_INET6, TCP_TABLE_OWNER_PID_LISTENER).
func parseWinTCP6ListenerTable(buf []byte) []ListeningPort {
	if len(buf) < 4 {
		return nil
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	maxFit := (len(buf) - 4) / winTCP6RowOwnerPIDSize
	if count > maxFit {
		count = maxFit
	}
	if count <= 0 {
		return nil
	}
	out := make([]ListeningPort, 0, count)
	for i := 0; i < count; i++ {
		off := 4 + i*winTCP6RowOwnerPIDSize
		state := binary.LittleEndian.Uint32(buf[off+48 : off+52])
		if state != winMIBTCPStateListen {
			continue
		}
		localPort := winPortFromNetworkUint32(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
		if localPort <= 0 || localPort > 65535 {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(buf[off+52 : off+56]))
		var ip16 [16]byte
		copy(ip16[:], buf[off:off+16])
		addr := net.IP(ip16[:]).String()
		out = append(out, ListeningPort{
			Protocol:      "tcp6",
			Address:       addr,
			Port:          localPort,
			PID:           pid,
			Env:           "windows",
			ExposedPublic: IsExposedAddress(addr),
			Protected:     IsProtectedProcess(pid, ""),
			State:         "LISTENING",
		})
	}
	return out
}

// parseWinUDP4OwnerTable parses a raw Windows MIB_UDPTABLE_OWNER_PID buffer
// returned by GetExtendedUdpTable(AF_INET, UDP_TABLE_OWNER_PID).
func parseWinUDP4OwnerTable(buf []byte) []ListeningPort {
	if len(buf) < 4 {
		return nil
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	maxFit := (len(buf) - 4) / winUDPRowOwnerPIDSize
	if count > maxFit {
		count = maxFit
	}
	if count <= 0 {
		return nil
	}
	out := make([]ListeningPort, 0, count)
	for i := 0; i < count; i++ {
		off := 4 + i*winUDPRowOwnerPIDSize
		localAddr := binary.LittleEndian.Uint32(buf[off : off+4])
		localPort := winPortFromNetworkUint32(binary.LittleEndian.Uint32(buf[off+4 : off+8]))
		if localPort <= 0 || localPort > 65535 {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(buf[off+8 : off+12]))
		addr := winIPv4FromUint32(localAddr)
		out = append(out, ListeningPort{
			Protocol:      "udp",
			Address:       addr,
			Port:          localPort,
			PID:           pid,
			Env:           "windows",
			ExposedPublic: IsExposedAddress(addr),
			Protected:     IsProtectedProcess(pid, ""),
			State:         "LISTEN",
		})
	}
	return out
}

// parseWinUDP6OwnerTable parses a raw Windows MIB_UDP6TABLE_OWNER_PID buffer
// returned by GetExtendedUdpTable(AF_INET6, UDP_TABLE_OWNER_PID).
func parseWinUDP6OwnerTable(buf []byte) []ListeningPort {
	if len(buf) < 4 {
		return nil
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	maxFit := (len(buf) - 4) / winUDP6RowOwnerPIDSize
	if count > maxFit {
		count = maxFit
	}
	if count <= 0 {
		return nil
	}
	out := make([]ListeningPort, 0, count)
	for i := 0; i < count; i++ {
		off := 4 + i*winUDP6RowOwnerPIDSize
		localPort := winPortFromNetworkUint32(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
		if localPort <= 0 || localPort > 65535 {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(buf[off+24 : off+28]))
		var ip16 [16]byte
		copy(ip16[:], buf[off:off+16])
		addr := net.IP(ip16[:]).String()
		out = append(out, ListeningPort{
			Protocol:      "udp6",
			Address:       addr,
			Port:          localPort,
			PID:           pid,
			Env:           "windows",
			ExposedPublic: IsExposedAddress(addr),
			Protected:     IsProtectedProcess(pid, ""),
			State:         "LISTEN",
		})
	}
	return out
}

// mergeWinListeningPorts deduplicates and stably sorts listening ports across TCP/UDP v4/v6 tables.
func mergeWinListeningPorts(lists ...[]ListeningPort) []ListeningPort {
	total := 0
	for _, l := range lists {
		total += len(l)
	}
	seen := make(map[string]bool, total)
	out := make([]ListeningPort, 0, total)
	for _, l := range lists {
		for _, p := range l {
			key := fmt.Sprintf("%s|%s|%d|%d", p.Protocol, p.Address, p.Port, p.PID)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, p)
		}
	}
	SortListeningPorts(out)
	return out
}

// hasRunningWSLVMProcess returns true only when an active WSL2 VM or WSL host session process
// is present in the process snapshot (excluding idle background wslservice.exe).
func hasRunningWSLVMProcess(procNames map[uint32]string) bool {
	for _, name := range procNames {
		norm := NormalizeProcessBaseName(name)
		if norm == "vmmem" || norm == "vmmemwsl" || norm == "wslhost" || strings.HasPrefix(norm, "vmmem") {
			return true
		}
	}
	return false
}

// parseWSLRunningDistroNames decodes UTF-16LE or UTF-8 output from `wsl.exe -l -q --running`
// and excludes internal docker-desktop helper distributions.
func parseWSLRunningDistroNames(raw []byte) []string {
	text := decodeWSLBytes(raw)
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		name := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		name = strings.TrimSpace(strings.ReplaceAll(name, "\x00", ""))
		if name == "" {
			continue
		}
		low := strings.ToLower(name)
		if strings.HasPrefix(low, "docker-desktop") || seen[low] {
			continue
		}
		seen[low] = true
		out = append(out, name)
	}
	return out
}

// selectRunningWSLDistro chooses the preferred distro if it is currently running,
// otherwise the first non-docker running distro. Returns "" when no user distro is running.
func selectRunningWSLDistro(running []string, preferred string) string {
	pref := strings.TrimSpace(preferred)
	if pref != "" {
		for _, d := range running {
			if strings.EqualFold(d, pref) {
				return d
			}
		}
	}
	if len(running) > 0 {
		return running[0]
	}
	return ""
}

func decodeWSLBytes(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		return decodeUTF16LEBytes(raw[2:])
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return decodeUTF16LEBytes(raw)
	}
	return strings.TrimPrefix(string(raw), "\xef\xbb\xbf")
}

func decodeUTF16LEBytes(b []byte) string {
	n := len(b) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = binary.LittleEndian.Uint16(b[i*2 : i*2+2])
	}
	return strings.TrimPrefix(string(utf16.Decode(u16)), "\ufeff")
}

func parseCStringBytes(buf []byte) string {
	if idx := bytes.IndexByte(buf, 0); idx >= 0 {
		buf = buf[:idx]
	}
	return strings.TrimSpace(string(buf))
}

func buildGPUSnapshotFromNVML(name string, usedBytes, totalBytes uint64, utilGPU, tempC uint32) GPUSnapshot {
	if totalBytes == 0 {
		return GPUSnapshot{}
	}
	return GPUSnapshot{
		Available:   true,
		Name:        strings.TrimSpace(name),
		UsedMB:      float64(usedBytes) / (1024.0 * 1024.0),
		TotalMB:     float64(totalBytes) / (1024.0 * 1024.0),
		UtilPercent: float64(utilGPU),
		TempC:       int(tempC),
	}
}
