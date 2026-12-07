package sysnet

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestValidateNetTargetHostAndParsers(t *testing.T) {
	if h, err := ValidateNetTargetHost("https://1.1.1.1/test"); err != nil || h != "1.1.1.1" {
		t.Fatalf("ValidateNetTargetHost valid got (%q, %v)", h, err)
	}
	for _, bad := range []string{"", "-c 1", "1.1.1.1;whoami", "host|id"} {
		if _, err := ValidateNetTargetHost(bad); err == nil {
			t.Fatalf("expected ValidateNetTargetHost to reject %q", bad)
		}
	}

	// 多语种 Ping 回包解析（英文 / 中文 / <1ms / 超时）
	pingLines := []struct {
		line      string
		reachable bool
		ms        float64
		ttl       int
	}{
		{"Reply from 1.1.1.1: bytes=32 time=14ms TTL=57", true, 14, 57},
		{"来自 1.1.1.1 的回复: 字节=32 时间<1ms TTL=64", true, 0.5, 64},
		{"64 bytes from 8.8.8.8: icmp_seq=1 ttl=118 time=12.4 ms", true, 12.4, 118},
		{"Request timed out.", false, 0, 0},
		{"请求超时。", false, 0, 0},
	}
	var replies []PingReply
	for i, tc := range pingLines {
		rep, ok := ParsePingReplyLine(tc.line, i+1)
		if !ok || rep.Reachable != tc.reachable || rep.LatencyMs != tc.ms || rep.TTL != tc.ttl {
			t.Fatalf("ParsePingReplyLine(%q) = (%+v, %v)", tc.line, rep, ok)
		}
		replies = append(replies, rep)
	}
	sum := SummarizeICMPPing("1.1.1.1", replies)
	if sum.Sent != 5 || sum.Received != 3 || sum.LossPct != 40 || sum.MinMs != 0.5 || sum.MaxMs != 14 {
		t.Fatalf("unexpected ping summary: %+v", sum)
	}

	// Traceroute 单跳解析
	hop1, ok1 := ParseTracerouteHopLine("  1    <1 ms    <1 ms    <1 ms  192.168.1.1")
	if !ok1 || hop1.Hop != 1 || hop1.Address != "192.168.1.1" || hop1.Timeout {
		t.Fatalf("unexpected hop1: %+v ok=%v", hop1, ok1)
	}
	hop2, ok2 := ParseTracerouteHopLine("  4     *        *        *     Request timed out.")
	if !ok2 || hop2.Hop != 4 || !hop2.Timeout || hop2.Address != "*" {
		t.Fatalf("unexpected hop2: %+v ok=%v", hop2, ok2)
	}
}

func TestParsePortSpecAndCheckTCPPortsLocal(t *testing.T) {
	ports, err := ParsePortSpec("443, 22, 8000-8002, 22")
	if err != nil {
		t.Fatalf("ParsePortSpec: %v", err)
	}
	want := []int{22, 443, 8000, 8001, 8002}
	if len(ports) != len(want) {
		t.Fatalf("ParsePortSpec got %v, want %v", ports, want)
	}
	for i := range want {
		if ports[i] != want[i] {
			t.Fatalf("ParsePortSpec[%d]=%d, want %d", i, ports[i], want[i])
		}
	}
	// 超过 64 个端口应拒绝
	if _, err := ParsePortSpec("1-100"); err == nil {
		t.Fatalf("expected ParsePortSpec to reject >64 ports")
	}

	// 启动本机回环监听器验证 open 判定
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	openPort := ln.Addr().(*net.TCPAddr).Port

	res, err := CheckTCPPorts(context.Background(), "127.0.0.1", []int{openPort}, 1500*time.Millisecond)
	if err != nil || len(res) != 1 || res[0].Status != "open" {
		t.Fatalf("expected loopback port %d open, got %+v err=%v", openPort, res, err)
	}
}

func TestWakeOnLANPacketAndSubnetCalculator(t *testing.T) {
	mac1, err1 := ParseMACAddress("aa:bb:cc:dd:ee:ff")
	mac2, err2 := ParseMACAddress("AA-BB-CC-DD-EE-FF")
	mac3, err3 := ParseMACAddress("aabb.ccdd.eeff")
	if err1 != nil || err2 != nil || err3 != nil || mac1 != mac2 || mac2 != mac3 {
		t.Fatalf("MAC parsing mismatch: %v %v %v", err1, err2, err3)
	}
	pkt := BuildWoLMagicPacket(mac1)
	if len(pkt) != 102 {
		t.Fatalf("expected 102-byte magic packet, got %d", len(pkt))
	}
	for i := 0; i < 6; i++ {
		if pkt[i] != 0xFF {
			t.Fatalf("magic packet header byte %d = 0x%02x, want 0xFF", i, pkt[i])
		}
	}
	for i := 0; i < 16; i++ {
		for j := 0; j < 6; j++ {
			if pkt[6+i*6+j] != mac1[j] {
				t.Fatalf("magic packet repeat %d byte %d mismatch", i, j)
			}
		}
	}

	// IPv4 /24, /31, /32, CGNAT & IPv6 /64
	s24, err := CalculateSubnet("192.168.1.42/24")
	if err != nil || s24.NetworkAddr != "192.168.1.0" || s24.BroadcastAddr != "192.168.1.255" ||
		s24.SubnetMask != "255.255.255.0" || s24.WildcardMask != "0.0.0.255" ||
		s24.FirstUsable != "192.168.1.1" || s24.LastUsable != "192.168.1.254" ||
		s24.UsableHosts != "254" || s24.Scope != "private_rfc1918" {
		t.Fatalf("unexpected /24 subnet: %+v err=%v", s24, err)
	}

	s31, err := CalculateSubnet("100.64.0.1/31")
	if err != nil || s31.UsableHosts != "2" || s31.Scope != "cgnat_rfc6598" {
		t.Fatalf("unexpected /31 CGNAT subnet: %+v err=%v", s31, err)
	}

	s32, err := CalculateSubnet("8.8.8.8/32")
	if err != nil || s32.UsableHosts != "1" || s32.Scope != "public" {
		t.Fatalf("unexpected /32 subnet: %+v err=%v", s32, err)
	}

	s6, err := CalculateSubnet("fd00:1234::5/64")
	if err != nil || s6.Version != 6 || s6.NetworkAddr != "fd00:1234::" || s6.Scope != "ula_fc00" {
		t.Fatalf("unexpected IPv6 /64 subnet: %+v err=%v", s6, err)
	}
}

func TestPingAndTracerouteReturnErrorOnUnresolvableHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	const badHost = "nonexistent.agentdeck.invalid"
	if _, _, err := RunICMPPing(ctx, badHost, 1, nil); err == nil {
		t.Fatalf("expected RunICMPPing(%q) to return non-nil error", badHost)
	}
	if _, err := RunTraceroute(ctx, badHost, 1, nil); err == nil {
		t.Fatalf("expected RunTraceroute(%q) to return non-nil error", badHost)
	}
}
