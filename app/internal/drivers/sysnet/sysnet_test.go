package sysnet

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHostsMergePreserveAndConflicts(t *testing.T) {
	originalHosts := strings.Join([]string{
		"# Copyright Microsoft Corp.",
		"# User custom entries must stay untouched",
		"127.0.0.1 localhost",
		"::1 localhost",
		"10.10.0.8 corp.internal # keep comment",
		"",
	}, "\n")

	profiles := []HostsProfile{
		{
			ID:      "dev",
			Name:    "Local Dev",
			Enabled: true,
			Content: "127.0.0.1 api.dev.local web.dev.local\n192.168.1.50 staging.local",
		},
		{
			ID:      "staging",
			Name:    "Staging Override",
			Enabled: true,
			Content: "10.0.0.22 api.dev.local\n# comment line\n10.10.0.99 corp.internal",
		},
		{
			ID:      "disabled_prof",
			Name:    "Disabled Group",
			Enabled: false,
			Content: "9.9.9.9 disabled.local\n9.9.9.9 api.dev.local",
		},
	}

	// 1. 冲突检测：IPv4 与 IPv6 的 localhost 不得误报冲突，api.dev.local 与 corp.internal 必须精确检出，禁用分组不得参与冲突
	conflicts := DetectHostsConflicts(originalHosts, profiles)
	if len(conflicts) != 2 {
		t.Fatalf("expected 2 conflicts (api.dev.local, corp.internal), got %d: %+v", len(conflicts), conflicts)
	}
	if conflicts[0].Hostname != "api.dev.local" || len(conflicts[0].IPs) != 2 {
		t.Fatalf("unexpected first conflict: %+v", conflicts[0])
	}
	if conflicts[1].Hostname != "corp.internal" || len(conflicts[1].IPs) != 2 {
		t.Fatalf("unexpected second conflict: %+v", conflicts[1])
	}

	// 2. 合并渲染：完整保留原系统 Hosts，且仅写入启用分组
	merged, activeLines := MergeHostsContent(originalHosts, profiles, false)
	if activeLines != 4 {
		t.Fatalf("expected 4 active mapping lines, got %d", activeLines)
	}
	if !strings.Contains(merged, "# Copyright Microsoft Corp.") || !strings.Contains(merged, "10.10.0.8 corp.internal # keep comment") {
		t.Fatalf("original system hosts lines were not preserved:\n%s", merged)
	}
	if !strings.Contains(merged, HostsManagedStart) || !strings.Contains(merged, HostsManagedEnd) {
		t.Fatalf("expected AgentDeck managed markers in merged hosts:\n%s", merged)
	}
	if strings.Contains(merged, "disabled.local") {
		t.Fatalf("disabled profile leaked into merged hosts:\n%s", merged)
	}

	// 3. 二次合并幂等性：不重复叠加托管区且不破坏用户原内容
	merged2, _ := MergeHostsContent(merged, profiles, false)
	if merged2 != merged {
		t.Fatalf("expected idempotent merge output:\nfirst:\n%s\nsecond:\n%s", merged, merged2)
	}

	// 4. 全部禁用后应洁净移除托管区块，完全还原用户原基线
	for i := range profiles {
		profiles[i].Enabled = false
	}
	restored, activeAfterDisable := MergeHostsContent(merged, profiles, false)
	if activeAfterDisable != 0 {
		t.Fatalf("expected 0 active lines after disabling all, got %d", activeAfterDisable)
	}
	if strings.Contains(restored, HostsManagedStart) || strings.Contains(restored, "api.dev.local") {
		t.Fatalf("expected managed block removed after disabling all profiles:\n%s", restored)
	}
	if !strings.Contains(restored, "10.10.0.8 corp.internal # keep comment") {
		t.Fatalf("expected original user entry retained after removing managed block:\n%s", restored)
	}

	// 5. 方案持久化往返与写前快照留档验证（隔离临时目录）
	tmpDir := t.TempDir()
	profiles[0].Enabled = true
	if err := SaveHostsProfiles(tmpDir, HostsProfilesStore{Version: 1, Profiles: profiles}); err != nil {
		t.Fatalf("SaveHostsProfiles failed: %v", err)
	}
	loaded, err := LoadHostsProfiles(tmpDir)
	if err != nil {
		t.Fatalf("LoadHostsProfiles failed: %v", err)
	}
	if len(loaded.Profiles) != 3 || !loaded.Profiles[0].Enabled || loaded.Profiles[0].ID != "dev" {
		t.Fatalf("unexpected loaded hosts profiles: %+v", loaded)
	}

	fakeHosts := filepath.Join(tmpDir, "hosts")
	snapDir := filepath.Join(tmpDir, "snapshots")
	if err := os.WriteFile(fakeHosts, []byte(originalHosts), 0o644); err != nil {
		t.Fatalf("write fake hosts: %v", err)
	}
	res, err := ApplyHostsToPath(context.Background(), fakeHosts, snapDir, 10, profiles, false)
	if err != nil {
		t.Fatalf("ApplyHostsToPath failed: %v", err)
	}
	if res.SnapshotPath == "" {
		t.Fatalf("expected backup snapshot created before writing hosts")
	}
	if _, serr := os.Stat(res.SnapshotPath); serr != nil {
		t.Fatalf("snapshot file missing at %s: %v", res.SnapshotPath, serr)
	}
	afterRaw, err := os.ReadFile(fakeHosts)
	if err != nil {
		t.Fatalf("read updated hosts: %v", err)
	}
	if !strings.Contains(string(afterRaw), "10.10.0.8 corp.internal") || !strings.Contains(string(afterRaw), "api.dev.local") {
		t.Fatalf("expected both preserved user content and active profile in written hosts:\n%s", string(afterRaw))
	}
}

func TestInspectTLSCertLocalServer(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())

	info, err := InspectTLSCertWithRoots(context.Background(), srv.URL, roots)
	if err != nil {
		t.Fatalf("InspectTLSCertWithRoots failed: %v", err)
	}
	if !info.Verified {
		t.Fatalf("expected test TLS server certificate verified against its root pool, err=%s", info.VerifyError)
	}
	if info.TLSVersion == "" || info.CipherSuite == "" || info.Fingerprint == "" {
		t.Fatalf("expected populated TLS metadata, got %+v", info)
	}
	if len(info.Chain) == 0 || info.Expired {
		t.Fatalf("unexpected chain/expiry: chain=%d expired=%v", len(info.Chain), info.Expired)
	}

	// 构造 5 天后过期的自签名证书，验证 <14 天预警逻辑
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1001),
		Subject:      pkix.Name{CommonName: "expiring.local", Organization: []string{"AgentDeck Test"}},
		NotBefore:    time.Now().Add(-24 * time.Hour),
		NotAfter:     time.Now().Add(5 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"expiring.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	tlsCert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{tlsCert}})
	if err != nil {
		t.Fatalf("tls listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer conn.Close()
		_ = conn.(*tls.Conn).Handshake()
		var buf [1]byte
		_, _ = conn.Read(buf[:])
	}()

	expInfo, err := InspectTLSCert(context.Background(), ln.Addr().String())
	if err != nil {
		t.Fatalf("InspectTLSCert on expiring server failed: %v", err)
	}
	if !expInfo.ExpiringSoon || expInfo.Expired {
		t.Fatalf("expected ExpiringSoon=true & Expired=false for 5-day cert, got days=%d expiringSoon=%v expired=%v",
			expInfo.DaysRemaining, expInfo.ExpiringSoon, expInfo.Expired)
	}
	if len(expInfo.SANs) < 2 {
		t.Fatalf("expected DNS + IP SANs extracted, got %v", expInfo.SANs)
	}
}

func TestRunTCPingSampleAndSummary(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	addr := ln.Addr().String()
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			_ = c.Close()
		}
	}()

	s1 := RunTCPingSample(context.Background(), addr)
	s2 := RunTCPingSample(context.Background(), addr)
	_ = ln.Close()

	if !s1.Reachable || !s2.Reachable {
		t.Fatalf("expected local TCP listener reachable, got s1=%+v s2=%+v", s1, s2)
	}
	if s1.LatencyMs < 0 || s1.Resolved == "" {
		t.Fatalf("unexpected sample metrics: %+v", s1)
	}

	sFail := TCPingSample{Seq: 3, Target: addr, Reachable: false, Error: "connection refused"}
	sum := SummarizeTCPing([]TCPingSample{s1, s2, sFail})
	if sum.Sent != 3 || sum.Received != 2 || sum.LossPct < 33 || sum.LossPct > 34 {
		t.Fatalf("unexpected TCPing summary: %+v", sum)
	}
	if sum.MinMs > sum.AvgMs || sum.AvgMs > sum.MaxMs {
		t.Fatalf("expected MinMs <= AvgMs <= MaxMs, got %+v", sum)
	}
}

func TestClassifyAdapterAndListLocalAdapters(t *testing.T) {
	cases := []struct {
		name  string
		flags net.Flags
		ips   []string
		want  AdapterKind
	}{
		{"Ethernet", net.FlagUp, []string{"192.168.1.20"}, AdapterPhysical},
		{"Wi-Fi", net.FlagUp, []string{"192.168.1.21"}, AdapterPhysical},
		{"Clash", net.FlagUp, []string{"198.18.0.1"}, AdapterProxyTUN},
		{"Mihomo", net.FlagUp, []string{"198.18.0.1"}, AdapterProxyTUN},
		{"utun3", net.FlagUp, []string{"198.18.0.1"}, AdapterProxyTUN},
		{"Tailscale", net.FlagUp, []string{"100.88.12.3"}, AdapterVPN},
		{"wg0", net.FlagUp, []string{"10.66.0.2"}, AdapterVPN},
		{"vEthernet (WSL (Hyper-V firewall))", net.FlagUp, []string{"172.24.16.1"}, AdapterWSLHyperV},
		{"docker0", net.FlagUp, []string{"172.17.0.1"}, AdapterDocker},
		{"vEthernet (DockerNAT)", net.FlagUp, []string{"10.0.75.1"}, AdapterDocker},
		{"Loopback Pseudo-Interface 1", net.FlagUp | net.FlagLoopback, []string{"127.0.0.1"}, AdapterLoopback},
		{"VMware Network Adapter VMnet8", net.FlagUp, []string{"192.168.80.1"}, AdapterVirtual},
	}
	for _, tc := range cases {
		got, tag := ClassifyAdapter(tc.name, tc.flags, tc.ips)
		if got != tc.want || tag == "" {
			t.Errorf("ClassifyAdapter(%q) = (%s, %q), want %s", tc.name, got, tag, tc.want)
		}
	}

	adapters, err := ListLocalAdapters()
	if err != nil {
		t.Fatalf("ListLocalAdapters failed: %v", err)
	}
	if len(adapters) == 0 {
		t.Fatalf("expected at least 1 local network adapter")
	}
}

func TestParsePortsProtectedAndHelpers(t *testing.T) {
	winOut := `
Active Connections

  Proto  Local Address          Foreign Address        State           PID
  TCP    0.0.0.0:3000           0.0.0.0:0              LISTENING       14220
  TCP    127.0.0.1:8080         0.0.0.0:0              LISTENING       9812
  TCP    127.0.0.1:54321        140.82.112.4:443       ESTABLISHED     9812
  TCP    [::]:445               [::]:0                 LISTENING       4
  TCP    [::1]:5173             [::]:0                 LISTENING       15010
  UDP    0.0.0.0:5353           *:*                                    3204
`
	winPorts := ParseWindowsNetstatOutput(winOut)
	if len(winPorts) != 5 {
		t.Fatalf("expected 5 listening ports (excluding ESTABLISHED), got %d: %+v", len(winPorts), winPorts)
	}
	byPort := map[int]ListeningPort{}
	for _, p := range winPorts {
		byPort[p.Port] = p
	}
	if !byPort[3000].ExposedPublic || byPort[3000].Protocol != "tcp" || byPort[3000].PID != 14220 {
		t.Fatalf("unexpected port 3000 parse: %+v", byPort[3000])
	}
	if byPort[8080].ExposedPublic {
		t.Fatalf("127.0.0.1:8080 should not be ExposedPublic")
	}
	if !byPort[445].ExposedPublic || byPort[445].Protocol != "tcp6" || !byPort[445].Protected {
		t.Fatalf("expected [::]:445 tcp6 exposed & protected PID 4: %+v", byPort[445])
	}
	if byPort[5173].ExposedPublic || byPort[5173].Protocol != "tcp6" {
		t.Fatalf("expected [::1]:5173 tcp6 non-exposed: %+v", byPort[5173])
	}
	if byPort[5353].Protocol != "udp" || !byPort[5353].ExposedPublic {
		t.Fatalf("expected 0.0.0.0:5353 udp exposed: %+v", byPort[5353])
	}

	wslOut := `
Netid State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process
tcp   LISTEN 0      511    127.0.0.1:3000     0.0.0.0:*         users:(("node",pid=4201,fd=21))
tcp   LISTEN 0      4096   *:8000             *:*               users:(("python3",pid=5100,fd=5))
tcp   LISTEN 0      128    [::1]:5432         [::]:*            users:(("postgres",pid=812,fd=7))
udp   UNCONN 0      0      127.0.0.53%lo:53   0.0.0.0:*
`
	wslPorts := ParseWSLSSOutput(wslOut, "Ubuntu-24.04")
	if len(wslPorts) != 4 {
		t.Fatalf("expected 4 WSL ports, got %d: %+v", len(wslPorts), wslPorts)
	}
	wslByPort := map[int]ListeningPort{}
	for _, p := range wslPorts {
		wslByPort[p.Port] = p
	}
	if wslByPort[3000].Env != "wsl" || wslByPort[3000].ProcessName != "node" || wslByPort[3000].PID != 4201 || wslByPort[3000].ExposedPublic {
		t.Fatalf("unexpected WSL port 3000: %+v", wslByPort[3000])
	}
	if !wslByPort[8000].ExposedPublic || wslByPort[8000].Address != "0.0.0.0" || wslByPort[8000].ProcessName != "python3" {
		t.Fatalf("unexpected WSL port 8000: %+v", wslByPort[8000])
	}
	if wslByPort[5432].Protocol != "tcp6" || wslByPort[5432].ExposedPublic {
		t.Fatalf("unexpected WSL port 5432: %+v", wslByPort[5432])
	}
	if wslByPort[53].Protocol != "udp" || wslByPort[53].Address != "127.0.0.53" || wslByPort[53].ExposedPublic {
		t.Fatalf("unexpected WSL port 53: %+v", wslByPort[53])
	}

	// 关键系统进程保护名单与自身 PID 严禁误杀
	for _, sysName := range []string{"System", "csrss.exe", "lsass.exe", "wininit.exe", "services.exe", "svchost.exe", "smss.exe", "winlogon.exe", "explorer.exe"} {
		if !IsProtectedProcess(2000, sysName) {
			t.Errorf("expected %q to be protected", sysName)
		}
	}
	if !IsProtectedProcess(os.Getpid(), "agent_deck.exe") {
		t.Fatalf("expected current process PID %d to be protected", os.Getpid())
	}
	if IsProtectedProcess(14220, "node.exe") {
		t.Fatalf("node.exe should not be protected")
	}
	if err := KillProcessSafe(os.Getpid()); err == nil {
		t.Fatalf("KillProcessSafe must refuse to terminate self process")
	}
	if err := KillProcessSafe(4); err == nil {
		t.Fatalf("KillProcessSafe must refuse to terminate PID 4")
	}

	// NVIDIA GPU 解析
	gpu := ParseNvidiaSMIOutput("NVIDIA GeForce RTX 4090, 4820, 24564, 34, 52\n")
	if !gpu.Available || gpu.UsedMB != 4820 || gpu.TotalMB != 24564 || gpu.TempC != 52 {
		t.Fatalf("unexpected GPU parse: %+v", gpu)
	}

	// DNS 差异与疑似劫持分析
	dnsRes := []DNSCompareResult{
		{ServerID: "system", IPs: []string{"198.18.0.15"}},
		{ServerID: "alidns", IPs: []string{"20.205.243.166"}},
		{ServerID: "cloudflare", IPs: []string{"20.205.243.166"}},
		{ServerID: "google", IPs: []string{"20.205.243.166"}},
	}
	AnalyzeDNSDivergence(dnsRes)
	if !dnsRes[0].Suspicious || !dnsRes[0].Differs {
		t.Fatalf("expected Fake-IP system DNS result flagged as Suspicious & Differs: %+v", dnsRes[0])
	}
	if dnsRes[1].Suspicious || dnsRes[2].Suspicious || dnsRes[3].Suspicious {
		t.Fatalf("expected consensus public DNS resolvers clean: %+v", dnsRes)
	}
}
