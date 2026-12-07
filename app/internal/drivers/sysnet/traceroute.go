package sysnet

import (
	"context"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"time"
)

// TraceHopProbe 描述单次 TTL 跳数探测（ICMP 或 TCP 回退）的原子结果
type TraceHopProbe struct {
	TTL     int       `json:"ttl"`
	IP      string    `json:"ip,omitempty"`
	RTTMs   float64   `json:"rttMs,omitempty"`
	Reached bool      `json:"reached"`
	Timeout bool      `json:"timeout"`
	Proto   string    `json:"proto"` // icmp | tcp
	Status  uint32    `json:"status,omitempty"`
	Error   string    `json:"error,omitempty"`
	At      time.Time `json:"at"`
}

// TraceTargetResolution 描述输入目标解析后的主机名、端口与 IP 信息
type TraceTargetResolution struct {
	Input      string `json:"input"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	ResolvedIP string `json:"resolvedIp"`
	IsIPv6     bool   `json:"isIpv6"`
}

// ResolveTraceTarget 规范化并解析路由追踪目标（优先返回 IPv4 地址以兼容无特权 ICMP TTL 探测）
func ResolveTraceTarget(ctx context.Context, raw string) (TraceTargetResolution, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	host, hostPort, err := NormalizeHostPort(raw, 0)
	if err != nil {
		return TraceTargetResolution{}, err
	}
	port := 443
	if _, portStr, splitErr := net.SplitHostPort(hostPort); splitErr == nil {
		if p, perr := strconv.Atoi(portStr); perr == nil && p > 0 && p <= 65535 {
			port = p
		}
	}

	if ip := net.ParseIP(host); ip != nil {
		return TraceTargetResolution{
			Input:      strings.TrimSpace(raw),
			Host:       host,
			Port:       port,
			ResolvedIP: ip.String(),
			IsIPv6:     ip.To4() == nil,
		}, nil
	}

	rctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ips, lerr := net.DefaultResolver.LookupIP(rctx, "ip", host)
	if lerr != nil || len(ips) == 0 {
		if lerr != nil {
			return TraceTargetResolution{}, fmt.Errorf("resolve %s: %w", host, lerr)
		}
		return TraceTargetResolution{}, fmt.Errorf("resolve %s: no address found", host)
	}

	// 优先挑选 IPv4 地址，确保 Windows 免管理员 IcmpSendEcho 逐跳探测稳定可用
	chosen := ips[0]
	for _, cand := range ips {
		if v4 := cand.To4(); v4 != nil {
			chosen = v4
			break
		}
	}
	return TraceTargetResolution{
		Input:      strings.TrimSpace(raw),
		Host:       host,
		Port:       port,
		ResolvedIP: chosen.String(),
		IsIPv6:     chosen.To4() == nil,
	}, nil
}

// ReverseDNS 对公网路由跳数 IP 执行有界超时 PTR 反向解析（内网/空 IP 直接跳过）
func ReverseDNS(ctx context.Context, ipStr string) string {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rctx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()
	names, err := net.DefaultResolver.LookupAddr(rctx, ip.String())
	if err != nil || len(names) == 0 {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSpace(names[0]), ".")
}

// ProbeTCPConnect 对目标 IP:Port 执行一次纯 Go TCP 握手探测（作为禁 ICMP 终端或非 Windows 回退）
func ProbeTCPConnect(ctx context.Context, dstIP string, port int, ttl int, timeout time.Duration) TraceHopProbe {
	if ctx == nil {
		ctx = context.Background()
	}
	if port <= 0 {
		port = 443
	}
	if timeout <= 0 {
		timeout = 1800 * time.Millisecond
	}
	probe := TraceHopProbe{
		TTL:   ttl,
		Proto: "tcp",
		At:    time.Now(),
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	d := &net.Dialer{Timeout: timeout}
	t0 := time.Now()
	conn, err := d.DialContext(dctx, "tcp", net.JoinHostPort(dstIP, strconv.Itoa(port)))
	elapsed := math.Round(float64(time.Since(t0).Microseconds())/100.0) / 10.0
	if err != nil {
		probe.Timeout = true
		probe.Error = err.Error()
		return probe
	}
	_ = conn.Close()
	probe.IP = dstIP
	probe.RTTMs = elapsed
	probe.Reached = true
	return probe
}
