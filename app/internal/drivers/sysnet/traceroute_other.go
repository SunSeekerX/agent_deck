//go:build !windows

package sysnet

import (
	"context"
	"time"
)

// ProbeICMPHop 在非 Windows 平台安全回退为有界 TCP 探测（用于跨平台编译与单元测试）
func ProbeICMPHop(ctx context.Context, dstIP string, ttl int, timeout time.Duration) TraceHopProbe {
	if ttl >= 2 {
		return ProbeTCPConnect(ctx, dstIP, 443, ttl, timeout)
	}
	return TraceHopProbe{
		TTL:     ttl,
		Timeout: true,
		Proto:   "icmp",
		Error:   "native unprivileged icmp probe is windows-only",
		At:      time.Now(),
	}
}
