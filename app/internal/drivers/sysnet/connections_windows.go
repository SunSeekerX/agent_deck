//go:build windows

package sysnet

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"sort"
	"strings"
	"unsafe"
)

var procGetExtendedTcpTable = modIphlpapiSysNet.NewProc("GetExtendedTcpTable")

const (
	afInetWin              uintptr = 2
	afInet6Win             uintptr = 23
	tcpTableOwnerPIDAllWin uintptr = 5

	mibTCPStateSynSent     uint32 = 3
	mibTCPStateEstablished uint32 = 5
	mibTCPStateCloseWait   uint32 = 8

	errInsufficientBufferWin uintptr = 122
)

type mibTCPRowOwnerPID struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	OwningPID  uint32
}

type mibTCP6RowOwnerPID struct {
	LocalAddr     [16]byte
	LocalScopeID  uint32
	LocalPort     uint32
	RemoteAddr    [16]byte
	RemoteScopeID uint32
	RemotePort    uint32
	State         uint32
	OwningPID     uint32
}

func ntohsPort(raw uint32) int {
	b0 := byte(raw & 0xff)
	b1 := byte((raw >> 8) & 0xff)
	return int(uint16(b0)<<8 | uint16(b1))
}

func ipv4FromWinUint32(v uint32) string {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	return net.IP(b[:]).String()
}

func tcpStateLabel(st uint32) string {
	switch st {
	case mibTCPStateEstablished:
		return "ESTABLISHED"
	case mibTCPStateSynSent:
		return "SYN_SENT"
	case mibTCPStateCloseWait:
		return "CLOSE_WAIT"
	default:
		return fmt.Sprintf("STATE_%d", st)
	}
}

// ListActiveConnections 免管理员零子进程调用 Windows GetExtendedTcpTable 采集活跃 TCP 外连（过滤纯本地环回）
func ListActiveConnections(ctx context.Context, includePrivate bool) ([]ActiveConnection, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	procNames := snapshotProcessNameMap()
	pathCache := map[uint32]string{}
	resolveProc := func(pid uint32) (name, exe string) {
		name = procNames[pid]
		var ok bool
		exe, ok = pathCache[pid]
		if !ok {
			exe = queryProcessImagePathWin(pid)
			pathCache[pid] = exe
		}
		if name == "" && exe != "" {
			name = baseExeName(exe)
		}
		if name == "" && pid == 4 {
			name = "System"
		}
		return name, exe
	}

	var out []ActiveConnection
	v4Rows, err4 := readWinTCP4Connections(includePrivate, resolveProc)
	out = append(out, v4Rows...)
	v6Rows, err6 := readWinTCP6Connections(includePrivate, resolveProc)
	out = append(out, v6Rows...)

	if len(out) == 0 && err4 != nil && err6 != nil {
		return nil, err4
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].IsPrivate != out[j].IsPrivate {
			return !out[i].IsPrivate
		}
		ni, nj := strings.ToLower(out[i].ProcessName), strings.ToLower(out[j].ProcessName)
		if ni != nj {
			return ni < nj
		}
		if out[i].RemoteAddr != out[j].RemoteAddr {
			return out[i].RemoteAddr < out[j].RemoteAddr
		}
		return out[i].RemotePort < out[j].RemotePort
	})
	return out, nil
}

func queryExtendedTcpTableBuffer(family uintptr) ([]byte, error) {
	var size uint32
	for attempt := 0; attempt < 4; attempt++ {
		var bufPtr uintptr
		var buf []byte
		if size > 0 {
			buf = make([]byte, size)
			bufPtr = uintptr(unsafe.Pointer(&buf[0]))
		}
		ret, _, _ := procGetExtendedTcpTable.Call(
			bufPtr,
			uintptr(unsafe.Pointer(&size)),
			0, // bOrder = FALSE
			family,
			tcpTableOwnerPIDAllWin,
			0,
		)
		if ret == 0 {
			return buf, nil
		}
		if ret == errInsufficientBufferWin {
			// 多预留一些余量避免高并发时连接数抖动再次触发不足
			size += 4096
			continue
		}
		return nil, fmt.Errorf("GetExtendedTcpTable(family=%d) failed with code %d", family, ret)
	}
	return nil, fmt.Errorf("GetExtendedTcpTable(family=%d) buffer retry exhausted", family)
}

func readWinTCP4Connections(includePrivate bool, resolveProc func(uint32) (string, string)) ([]ActiveConnection, error) {
	buf, err := queryExtendedTcpTableBuffer(afInetWin)
	if err != nil || len(buf) < 4 {
		return nil, err
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	rowSize := int(unsafe.Sizeof(mibTCPRowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		maxFit := (len(buf) - 4) / rowSize
		if maxFit < count {
			count = maxFit
		}
	}
	if count <= 0 {
		return nil, nil
	}

	out := make([]ActiveConnection, 0, min(count, 128))
	for i := 0; i < count; i++ {
		off := 4 + i*rowSize
		row := *(*mibTCPRowOwnerPID)(unsafe.Pointer(&buf[off]))
		if row.State != mibTCPStateEstablished && row.State != mibTCPStateSynSent {
			continue
		}
		remPort := ntohsPort(row.RemotePort)
		if remPort <= 0 {
			continue
		}
		remIP := ipv4FromWinUint32(row.RemoteAddr)
		parsedRem := net.ParseIP(remIP)
		if parsedRem == nil || parsedRem.IsLoopback() || parsedRem.IsUnspecified() {
			continue
		}
		isPub := IsPublicRemoteIP(remIP)
		if !includePrivate && !isPub {
			continue
		}
		name, exe := resolveProc(row.OwningPID)
		out = append(out, ActiveConnection{
			Protocol:    "tcp",
			LocalAddr:   ipv4FromWinUint32(row.LocalAddr),
			LocalPort:   ntohsPort(row.LocalPort),
			RemoteAddr:  remIP,
			RemotePort:  remPort,
			State:       tcpStateLabel(row.State),
			PID:         int(row.OwningPID),
			ProcessName: name,
			ExePath:     exe,
			Category:    ClassifyConnectionProcess(name),
			IsPrivate:   !isPub,
		})
	}
	return out, nil
}

func readWinTCP6Connections(includePrivate bool, resolveProc func(uint32) (string, string)) ([]ActiveConnection, error) {
	buf, err := queryExtendedTcpTableBuffer(afInet6Win)
	if err != nil || len(buf) < 4 {
		return nil, err
	}
	count := int(binary.LittleEndian.Uint32(buf[0:4]))
	rowSize := int(unsafe.Sizeof(mibTCP6RowOwnerPID{}))
	if count <= 0 || 4+count*rowSize > len(buf) {
		maxFit := (len(buf) - 4) / rowSize
		if maxFit < count {
			count = maxFit
		}
	}
	if count <= 0 {
		return nil, nil
	}

	out := make([]ActiveConnection, 0, min(count, 64))
	for i := 0; i < count; i++ {
		off := 4 + i*rowSize
		row := *(*mibTCP6RowOwnerPID)(unsafe.Pointer(&buf[off]))
		if row.State != mibTCPStateEstablished && row.State != mibTCPStateSynSent {
			continue
		}
		remPort := ntohsPort(row.RemotePort)
		if remPort <= 0 {
			continue
		}
		remIPObj := net.IP(row.RemoteAddr[:])
		if remIPObj.IsLoopback() || remIPObj.IsUnspecified() {
			continue
		}
		remIP := remIPObj.String()
		isPub := IsPublicRemoteIP(remIP)
		if !includePrivate && !isPub {
			continue
		}
		name, exe := resolveProc(row.OwningPID)
		out = append(out, ActiveConnection{
			Protocol:    "tcp6",
			LocalAddr:   net.IP(row.LocalAddr[:]).String(),
			LocalPort:   ntohsPort(row.LocalPort),
			RemoteAddr:  remIP,
			RemotePort:  remPort,
			State:       tcpStateLabel(row.State),
			PID:         int(row.OwningPID),
			ProcessName: name,
			ExePath:     exe,
			Category:    ClassifyConnectionProcess(name),
			IsPrivate:   !isPub,
		})
	}
	return out, nil
}
