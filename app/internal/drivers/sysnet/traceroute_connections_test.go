package sysnet

import (
	"context"
	"net"
	"runtime"
	"testing"
	"time"
)

func TestResolveTraceTargetAndTCPProbe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	res, err := ResolveTraceTarget(context.Background(), "https://"+ln.Addr().String()+"/v1/models")
	if err != nil {
		t.Fatalf("ResolveTraceTarget failed: %v", err)
	}
	if res.ResolvedIP != "127.0.0.1" || res.IsIPv6 {
		t.Fatalf("unexpected resolution: %+v", res)
	}

	tcpRes := ProbeTCPConnect(context.Background(), "127.0.0.1", res.Port, 1, time.Second)
	if !tcpRes.Reached || tcpRes.Timeout || tcpRes.IP != "127.0.0.1" {
		t.Fatalf("expected reachable local tcp probe, got %+v", tcpRes)
	}

	if runtime.GOOS == "windows" {
		icmpRes := ProbeICMPHop(context.Background(), "127.0.0.1", 1, time.Second)
		if !icmpRes.Reached || icmpRes.Timeout || icmpRes.IP != "127.0.0.1" {
			t.Fatalf("expected reachable Windows loopback ICMP probe, got %+v", icmpRes)
		}
	}
}

func TestIsPublicRemoteIPAndConnectionGrouping(t *testing.T) {
	if IsPublicRemoteIP("127.0.0.1") || IsPublicRemoteIP("192.168.1.1") || IsPublicRemoteIP("10.0.0.5") ||
		IsPublicRemoteIP("198.18.0.14") || IsPublicRemoteIP("100.64.1.1") || IsPublicRemoteIP("::1") {
		t.Fatalf("private/loopback/fake-ip must not be treated as public")
	}
	if !IsPublicRemoteIP("1.1.1.1") || !IsPublicRemoteIP("104.18.7.192") || !IsPublicRemoteIP("2606:4700:4700::1111") {
		t.Fatalf("valid public IPs must be recognized as public")
	}

	conns := []ActiveConnection{
		{Protocol: "tcp", RemoteAddr: "104.18.7.192", RemotePort: 443, PID: 100, ProcessName: "claude.exe", Category: "claude", IsPrivate: false},
		{Protocol: "tcp", RemoteAddr: "140.82.114.4", RemotePort: 443, PID: 100, ProcessName: "claude.exe", Category: "claude", IsPrivate: false},
		{Protocol: "tcp", RemoteAddr: "192.168.1.20", RemotePort: 8080, PID: 200, ProcessName: "node.exe", Category: "node", IsPrivate: true},
	}
	groups := GroupActiveConnectionsByProcess(conns)
	if len(groups) != 2 {
		t.Fatalf("expected 2 groups, got %d", len(groups))
	}
	if groups[0].ProcessName != "claude.exe" || groups[0].PublicConns != 2 || len(groups[0].RemoteIPs) != 2 {
		t.Fatalf("unexpected top group: %+v", groups[0])
	}

	if runtime.GOOS == "windows" {
		if _, err := ListActiveConnections(context.Background(), true); err != nil {
			t.Fatalf("ListActiveConnections on windows failed: %v", err)
		}
	}
}
