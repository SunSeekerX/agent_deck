//go:build windows

package sysnet

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modIphlpapiSysNet  = windows.NewLazySystemDLL("iphlpapi.dll")
	procIcmpCreateFile = modIphlpapiSysNet.NewProc("IcmpCreateFile")
	procIcmpClose      = modIphlpapiSysNet.NewProc("IcmpCloseHandle")
	procIcmpSendEcho   = modIphlpapiSysNet.NewProc("IcmpSendEcho")
)

const (
	ipStatusSuccess           uint32 = 0
	ipStatusDestNetUnreach    uint32 = 11002
	ipStatusDestHostUnreach   uint32 = 11003
	ipStatusDestProtUnreach   uint32 = 11004
	ipStatusDestPortUnreach   uint32 = 11005
	ipStatusReqTimedOut       uint32 = 11010
	ipStatusTTLExpiredTransit uint32 = 11013
	ipStatusTTLExpiredReassem uint32 = 11014
)

// ipOptionInfoWin 映射 Windows IP_OPTION_INFORMATION（与当前进程指针宽度一致）
type ipOptionInfoWin struct {
	TTL         uint8
	TOS         uint8
	Flags       uint8
	OptionsSize uint8
	OptionsData uintptr
}

// ProbeICMPHop 使用 Windows 原生 iphlpapi.dll (IcmpSendEcho) 执行免管理员单跳 TTL ICMP 探测
func ProbeICMPHop(ctx context.Context, dstIP string, ttl int, timeout time.Duration) TraceHopProbe {
	if ctx == nil {
		ctx = context.Background()
	}
	if ttl < 1 {
		ttl = 1
	}
	if ttl > 64 {
		ttl = 64
	}
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	if dl, ok := ctx.Deadline(); ok {
		rem := time.Until(dl)
		if rem <= 0 {
			return TraceHopProbe{TTL: ttl, Timeout: true, Proto: "icmp", Error: ctx.Err().Error(), At: time.Now()}
		}
		if rem < timeout {
			timeout = rem
		}
	}
	if ctx.Err() != nil {
		return TraceHopProbe{TTL: ttl, Timeout: true, Proto: "icmp", Error: ctx.Err().Error(), At: time.Now()}
	}

	probe := TraceHopProbe{
		TTL:   ttl,
		Proto: "icmp",
		At:    time.Now(),
	}

	ip := net.ParseIP(dstIP)
	if ip == nil {
		probe.Timeout = true
		probe.Error = "invalid ip address"
		return probe
	}
	v4 := ip.To4()
	if v4 == nil {
		probe.Timeout = true
		probe.Error = "ipv6 icmp requires tcp fallback"
		return probe
	}

	handle, _, herr := procIcmpCreateFile.Call()
	if handle == 0 || handle == uintptr(windows.InvalidHandle) {
		probe.Timeout = true
		probe.Error = fmt.Sprintf("IcmpCreateFile failed: %v", herr)
		return probe
	}
	defer procIcmpClose.Call(handle)

	// IPAddr 按网络字节序存放在 uint32 低位（与 inet_addr 一致，在小端主机上即 LittleEndian.Uint32(v4)）
	destAddr := binary.LittleEndian.Uint32(v4)
	payload := []byte("AgentDeckRouteProbe0123456789abc")
	opts := ipOptionInfoWin{
		TTL: uint8(ttl),
	}

	// 留足回复缓冲（兼容 64 位 ICMP_ECHO_REPLY + payload + 额外 ICMP 错误报头）
	replyBuf := make([]byte, 256+len(payload))
	timeoutMs := uint32(timeout.Milliseconds())
	if timeoutMs < 150 {
		timeoutMs = 150
	}

	t0 := time.Now()
	ret, _, callErr := procIcmpSendEcho.Call(
		handle,
		uintptr(destAddr),
		uintptr(unsafe.Pointer(&payload[0])),
		uintptr(len(payload)),
		uintptr(unsafe.Pointer(&opts)),
		uintptr(unsafe.Pointer(&replyBuf[0])),
		uintptr(len(replyBuf)),
		uintptr(timeoutMs),
	)
	wallMs := math.Round(float64(time.Since(t0).Microseconds())/100.0) / 10.0

	// ICMP_ECHO_REPLY 与 ICMP_ECHO_REPLY32 前 12 字节布局完全一致：Address(0..4), Status(4..8), RoundTripTime(8..12)
	repAddr := binary.LittleEndian.Uint32(replyBuf[0:4])
	repStatus := binary.LittleEndian.Uint32(replyBuf[4:8])
	repRTT := binary.LittleEndian.Uint32(replyBuf[8:12])
	probe.Status = repStatus

	if ret == 0 && repAddr == 0 {
		probe.Timeout = true
		if callErr != nil && callErr != windows.Errno(0) {
			probe.Error = callErr.Error()
		}
		return probe
	}

	if repAddr != 0 {
		var ipBytes [4]byte
		binary.LittleEndian.PutUint32(ipBytes[:], repAddr)
		probe.IP = net.IP(ipBytes[:]).String()
	}

	rttMs := float64(repRTT)
	if rttMs <= 0 && wallMs > 0 {
		rttMs = wallMs
	}
	probe.RTTMs = math.Round(rttMs*10) / 10

	switch repStatus {
	case ipStatusSuccess:
		probe.Reached = true
		if probe.IP == "" {
			probe.IP = v4.String()
		}
	case ipStatusTTLExpiredTransit, ipStatusTTLExpiredReassem:
		// 中间路由跳数正常返回
		if probe.IP == "" {
			probe.Timeout = true
		}
	case ipStatusDestNetUnreach, ipStatusDestHostUnreach, ipStatusDestProtUnreach, ipStatusDestPortUnreach:
		if probe.IP == "" {
			probe.Timeout = true
		}
		probe.Error = fmt.Sprintf("icmp unreachable (%d)", repStatus)
	case ipStatusReqTimedOut:
		probe.Timeout = true
		probe.IP = ""
	default:
		if probe.IP == "" {
			probe.Timeout = true
			probe.Error = fmt.Sprintf("icmp status %d", repStatus)
		}
	}
	return probe
}
