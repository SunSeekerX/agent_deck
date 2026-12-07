package sshcore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// 编译期接口契约检查：保证全部交互式协议流均天然满足 termemu.Stream 5 方法签名（且零循环依赖）
type streamContractCheck interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
	Resize(cols, rows int) error
	Wait() error
}

var (
	_ streamContractCheck = (*SerialStream)(nil)
	_ streamContractCheck = (*TelnetStream)(nil)
	_ streamContractCheck = (*RemoteExecStream)(nil)
)

func TestTelnetIACNegotiationNAWSAndFiltering(t *testing.T) {
	t.Parallel()
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()

	ts := NewTelnetStreamFromConn(clientConn, 120, 40)
	defer ts.Close()

	var (
		wireMu  sync.Mutex
		wireLog bytes.Buffer
		wireCh  = make(chan struct{}, 32)
	)
	go func() {
		buf := make([]byte, 512)
		for {
			n, err := serverConn.Read(buf)
			if n > 0 {
				wireMu.Lock()
				_, _ = wireLog.Write(buf[:n])
				wireMu.Unlock()
				select {
				case wireCh <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()

	waitWireContains := func(want []byte, desc string) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			wireMu.Lock()
			found := bytes.Contains(wireLog.Bytes(), want)
			wireMu.Unlock()
			if found {
				return
			}
			select {
			case <-wireCh:
			case <-deadline:
				wireMu.Lock()
				got := append([]byte(nil), wireLog.Bytes()...)
				wireMu.Unlock()
				t.Fatalf("timeout waiting for %s: want %x in %x", desc, want, got)
			}
		}
	}

	// 模拟远端 Telnet 服务端发送 DO NAWS、未知 DO 99、WILL SGA、未知 WILL 88、TTYPE 询问及正文数据（含转义 0xFF）
	serverPayload := []byte{
		telnetIAC, telnetDO, telnetOptNAWS,
		telnetIAC, telnetDO, 99,
		telnetIAC, telnetWILL, telnetOptSGA,
		telnetIAC, telnetWILL, 88,
		telnetIAC, telnetDO, telnetOptTTYPE,
		telnetIAC, telnetSB, telnetOptTTYPE, 1, telnetIAC, telnetSE,
		'H', 'e', 'l', 'l', 'o', ' ', telnetIAC, telnetIAC, '!', '\r', '\n',
	}
	if _, err := serverConn.Write(serverPayload); err != nil {
		t.Fatalf("server write failed: %v", err)
	}

	// 校验客户端响应 WILL NAWS + 初始 120x40 SB NAWS
	waitWireContains([]byte{telnetIAC, telnetWILL, telnetOptNAWS}, "WILL NAWS")
	waitWireContains([]byte{telnetIAC, telnetSB, telnetOptNAWS, 0x00, 120, 0x00, 40, telnetIAC, telnetSE}, "initial SB NAWS 120x40")
	waitWireContains([]byte{telnetIAC, telnetWONT, 99}, "WONT unknown option 99")
	waitWireContains([]byte{telnetIAC, telnetDO, telnetOptSGA}, "DO SGA")
	waitWireContains([]byte{telnetIAC, telnetDONT, 88}, "DONT unknown option 88")
	waitWireContains([]byte("xterm-256color"), "TTYPE xterm-256color")

	// 校验 Read 过滤全部 IAC 控制字节，仅输出干净正文 + 还原单字节 0xFF
	readBuf := make([]byte, 64)
	n, err := ts.Read(readBuf)
	if err != nil {
		t.Fatalf("TelnetStream.Read failed: %v", err)
	}
	wantText := []byte{'H', 'e', 'l', 'l', 'o', ' ', 0xFF, '!', '\r', '\n'}
	if !bytes.Equal(readBuf[:n], wantText) {
		t.Fatalf("filtered output mismatch: got %x want %x", readBuf[:n], wantText)
	}

	// 校验 Resize 实时发送新窗口尺寸 SB NAWS (200x60)
	if err := ts.Resize(200, 60); err != nil {
		t.Fatalf("TelnetStream.Resize failed: %v", err)
	}
	waitWireContains([]byte{telnetIAC, telnetSB, telnetOptNAWS, 0x00, 200, 0x00, 60, telnetIAC, telnetSE}, "updated SB NAWS 200x60")

	// 校验 Write 自动将字节 0xFF 转义为 0xFF 0xFF，且返回值保持原始 len(p)
	wn, err := ts.Write([]byte{'A', 0xFF, 'B'})
	if err != nil || wn != 3 {
		t.Fatalf("TelnetStream.Write unexpected: n=%d err=%v", wn, err)
	}
	waitWireContains([]byte{'A', 0xFF, 0xFF, 'B'}, "escaped 0xFF payload")

	_ = ts.Close()
	_ = ts.Wait()
}

func TestBuildRDPFileContent(t *testing.T) {
	t.Parallel()
	prof := HostProfile{
		Protocol: ProtocolRDP,
		Host:     "10.20.30.40\r\nmalicious:i:1",
		Port:     13389,
		User:     "opsadmin",
		Password: "secret",
		ProtocolCfg: ProtocolConfig{
			RDP: &RDPConfig{
				Domain:            "CORP",
				Width:             1920,
				Height:            1080,
				Fullscreen:        true,
				DriveRedirect:     true,
				ClipboardRedirect: true,
				AdminSession:      true,
			},
		},
	}
	content := BuildRDPFileContent(prof)
	if strings.Contains(content, "\nmalicious:i:1") {
		t.Fatalf("RDP content failed to sanitize CRLF injection: %q", content)
	}
	for _, want := range []string{
		"full address:s:[10.20.30.40malicious:i:1]:13389\r\n",
		"username:s:CORP\\opsadmin\r\n",
		"screen mode id:i:2\r\n",
		"desktopwidth:i:1920\r\n",
		"desktopheight:i:1080\r\n",
		"redirectclipboard:i:1\r\n",
		"drivestoredirect:s:*\r\n",
		"administrative session:i:1\r\n",
		"prompt for credentials:i:0\r\n",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("expected RDP content to contain %q, got:\n%s", want, content)
		}
	}

	// 校验窗口模式与默认端口 3389
	windowed := BuildRDPFileContent(HostProfile{
		Protocol: ProtocolRDP,
		Host:     "192.168.1.9",
		User:     "admin",
		ProtocolCfg: ProtocolConfig{
			RDP: &RDPConfig{
				Fullscreen:        false,
				ClipboardRedirect: false,
				DriveRedirect:     false,
			},
		},
	})
	if !strings.Contains(windowed, "full address:s:192.168.1.9:3389\r\n") ||
		!strings.Contains(windowed, "screen mode id:i:1\r\n") ||
		!strings.Contains(windowed, "redirectclipboard:i:0\r\n") ||
		!strings.Contains(windowed, "drivestoredirect:s:\r\n") {
		t.Fatalf("unexpected windowed RDP content:\n%s", windowed)
	}
}

func TestBuildLocalAndRemoteExecCommands(t *testing.T) {
	t.Parallel()
	cmd, args, err := BuildLocalExecArgs(ExecTargetConfig{
		Container: "web-api",
		Shell:     "/bin/bash",
	}, ProtocolDocker)
	if err != nil {
		t.Fatalf("BuildLocalExecArgs docker failed: %v", err)
	}
	if cmd != "docker" || strings.Join(args, " ") != "exec -it web-api /bin/bash" {
		t.Fatalf("unexpected docker exec args: cmd=%q args=%v", cmd, args)
	}

	kCmd, kArgs, err := BuildLocalExecArgs(ExecTargetConfig{
		KubeContext: "prod-cluster",
		Namespace:   "inference",
		Pod:         "vllm-0",
		Container:   "worker",
	}, ProtocolK8s)
	if err != nil {
		t.Fatalf("BuildLocalExecArgs k8s failed: %v", err)
	}
	wantK8s := "--context prod-cluster -n inference exec -it vllm-0 -c worker -- /bin/sh"
	if kCmd != "kubectl" || strings.Join(kArgs, " ") != wantK8s {
		t.Fatalf("unexpected k8s exec args: cmd=%q args=%q want=%q", kCmd, strings.Join(kArgs, " "), wantK8s)
	}

	// 校验远端安全单引号转义，防止注入字符被远端 Shell 执行
	remCmd, err := BuildRemoteExecCommand(ExecTargetConfig{
		Container: "app'$(id)",
		Shell:     "/bin/sh",
	}, ProtocolDocker)
	if err != nil {
		t.Fatalf("BuildRemoteExecCommand failed: %v", err)
	}
	if !strings.Contains(remCmd, `'app'\''$(id)'`) {
		t.Fatalf("expected single-quote escaped container name, got %q", remCmd)
	}

	// 空目标与控制字符必须拒绝
	if _, _, err := BuildLocalExecArgs(ExecTargetConfig{}, ProtocolDocker); err == nil {
		t.Fatalf("expected error for empty docker container")
	}
	if _, _, err := BuildLocalExecArgs(ExecTargetConfig{Pod: "bad\npod"}, ProtocolK8s); err == nil {
		t.Fatalf("expected error for newline in pod name")
	}
}

func TestSerialSortAndHexFormatter(t *testing.T) {
	t.Parallel()
	ports := []SerialPortInfo{
		{Name: "COM10", Device: `\Device\USBSER002`},
		{Name: "COM2", Device: `\Device\Serial0`},
		{Name: "COM3", Device: `\Device\USBSER000`},
		{Name: "COM1", Device: `\Device\Serial1`},
	}
	sortSerialPorts(ports)
	got := []string{ports[0].Name, ports[1].Name, ports[2].Name, ports[3].Name}
	if strings.Join(got, ",") != "COM1,COM2,COM3,COM10" {
		t.Fatalf("expected natural COM ordering, got %v", got)
	}

	var off uint64
	hexOut := string(formatSerialHexChunk([]byte("Hi!\n"), &off))
	if off != 4 || !strings.Contains(hexOut, "00000000  48 69 21 0a") || !strings.Contains(hexOut, "|Hi!.|") {
		t.Fatalf("unexpected hex dump output: off=%d out=%q", off, hexOut)
	}
}

func TestReverseProxyDetectionAndCommands(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	// 构造不可达地址 + 可达本地监听端口，验证并发探测在 150ms 内命中
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := deadLn.Addr().String()
	_ = deadLn.Close()

	got := probeFirstListeningAddr([]string{deadAddr, ln.Addr().String()}, 150*time.Millisecond)
	if got != ln.Addr().String() {
		t.Fatalf("probeFirstListeningAddr mismatch: got %q want %q", got, ln.Addr().String())
	}

	if parsed := parseProxyServerSetting("http=127.0.0.1:7890;https=127.0.0.1:7897"); parsed != "127.0.0.1:7897" {
		t.Fatalf("parseProxyServerSetting unexpected: %q", parsed)
	}
	if parsed := parseProxyServerSetting("socks=127.0.0.1:1080"); parsed != "socks5://127.0.0.1:1080" {
		t.Fatalf("parseProxyServerSetting socks unexpected: %q", parsed)
	}
	if parsed := parseProxyServerSetting("https=https://alice:pw123@127.0.0.1:8443"); parsed != "https://alice:pw123@127.0.0.1:8443" {
		t.Fatalf("parseProxyServerSetting explicit https auth unexpected: %q", parsed)
	}

	expCmd, unsetCmd := BuildReverseProxyCommands("127.0.0.1:45123")
	if !strings.Contains(expCmd, "export http_proxy=http://127.0.0.1:45123") ||
		!strings.Contains(expCmd, "https_proxy=http://127.0.0.1:45123") ||
		!strings.Contains(expCmd, "all_proxy=http://127.0.0.1:45123") {
		t.Fatalf("unexpected export command: %q", expCmd)
	}
	if unsetCmd != "unset http_proxy https_proxy all_proxy HTTP_PROXY HTTPS_PROXY ALL_PROXY" {
		t.Fatalf("unexpected unset command: %q", unsetCmd)
	}

	// 验证保留代理协议（socks5 / socks5h / https）与凭据及 Shell 安全引号转义
	socksExp, _ := BuildReverseProxyCommands("socks5h://127.0.0.1:45123")
	if !strings.Contains(socksExp, "export http_proxy=socks5h://127.0.0.1:45123") ||
		!strings.Contains(socksExp, "ALL_PROXY=socks5h://127.0.0.1:45123") {
		t.Fatalf("expected socks5h scheme preserved, got: %q", socksExp)
	}
	authExp, _ := BuildReverseProxyCommandsForProxy("127.0.0.1:45123", "socks5://alice:s$ec'ret@127.0.0.1:1080")
	wantQuoted := `'socks5://alice:s$ec%27ret@127.0.0.1:45123'`
	if !strings.Contains(authExp, "export http_proxy="+wantQuoted) ||
		!strings.Contains(authExp, "HTTPS_PROXY="+wantQuoted) {
		t.Fatalf("expected quoted socks5 credentials in export cmd, got: %q", authExp)
	}
	if q := shellQuoteProxyURL("http://a:b'c@127.0.0.1:8080"); q != `'http://a:b'\''c@127.0.0.1:8080'` {
		t.Fatalf("shellQuoteProxyURL single-quote escaping mismatch: %q", q)
	}

	// 验证 DetectLocalProxyAddr 从环境变量保留 scheme 与 userinfo（Windows 环境变量名大小写不敏感，须先清空再设 HTTPS_PROXY）
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("HTTPS_PROXY", "socks5://bob:secret@127.0.0.1:1080")
	if det := DetectLocalProxyAddr(); det != "socks5://bob:secret@127.0.0.1:1080" {
		t.Fatalf("DetectLocalProxyAddr dropped scheme/userinfo: got %q", det)
	}

	// 验证 ReverseProxyManager 端到端启动、查询与停止生命周期
	sshAddr, _, cleanupSSH := startExtMockSSHServer(t, nil)
	defer cleanupSSH()
	host, portStr, _ := net.SplitHostPort(sshAddr)
	port, _ := strconv.Atoi(portStr)
	pool := NewPool(nil)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, HostProfile{
		ID: "rp-host-1", Host: host, Port: port, User: "ops", AuthType: AuthPassword, Password: "pw", KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatalf("pool.Acquire failed: %v", err)
	}

	rpm := NewReverseProxyManager()
	defer rpm.StopAll()
	sess, err := rpm.Start(ctx, lease, lease.HostID, ln.Addr().String())
	if err != nil {
		t.Fatalf("ReverseProxyManager.Start failed: %v", err)
	}
	if sess.RemotePort != 41234 || !strings.Contains(sess.ExportCmd, "127.0.0.1:41234") {
		t.Fatalf("unexpected reverse proxy session: %+v", sess)
	}
	if active, ok := rpm.Active(lease.HostID); !ok || active.RemotePort != 41234 {
		t.Fatalf("expected active reverse proxy session, got ok=%v sess=%+v", ok, active)
	}
	// 带 socks5 协议与凭据启动时：ExportCmd 保留可用协议和凭据，LocalProxyAddr 隐藏明文密码
	sessSocks, err := rpm.Start(ctx, lease, lease.HostID, "socks5://alice:s3cr3t@"+ln.Addr().String())
	if err != nil {
		t.Fatalf("ReverseProxyManager.Start socks5 failed: %v", err)
	}
	if !strings.Contains(sessSocks.ExportCmd, "socks5://alice:s3cr3t@127.0.0.1:41234") {
		t.Fatalf("expected socks5 scheme & creds in ExportCmd, got: %q", sessSocks.ExportCmd)
	}
	if strings.Contains(sessSocks.LocalProxyAddr, "s3cr3t") || !strings.HasPrefix(sessSocks.LocalProxyAddr, "socks5://alice:***@") {
		t.Fatalf("expected masked LocalProxyAddr without plaintext password, got: %q", sessSocks.LocalProxyAddr)
	}
	rpm.Stop(lease.HostID)
	if _, ok := rpm.Active(lease.HostID); ok {
		t.Fatalf("expected reverse proxy session cleared after Stop")
	}
}

func TestTunnelPresetsPortAvailabilityAndSelfHeal(t *testing.T) {
	presets := BuiltinTunnelPresets()
	if len(presets) < 6 {
		t.Fatalf("expected at least 6 builtin tunnel presets, got %d", len(presets))
	}
	seenModes := map[TunnelMode]bool{}
	for _, p := range presets {
		seenModes[p.Mode] = true
		if p.ListenPort <= 0 {
			t.Fatalf("preset %+v missing listen port", p)
		}
	}
	if !seenModes[TunnelLocal] || !seenModes[TunnelRemote] || !seenModes[TunnelDynamic] {
		t.Fatalf("expected presets covering local/remote/dynamic modes, got %+v", seenModes)
	}

	// 验证端口占用检测与自动向上推荐空闲端口
	occLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	occPort := occLn.Addr().(*net.TCPAddr).Port
	avail, suggested := CheckLocalPortAvailable("127.0.0.1", occPort)
	if avail || suggested <= 0 || suggested == occPort {
		_ = occLn.Close()
		t.Fatalf("expected occupied port %d to suggest another free port, got avail=%v suggested=%d", occPort, avail, suggested)
	}
	_ = occLn.Close()

	availAfter, samePort := CheckLocalPortAvailable("127.0.0.1", occPort)
	if !availAfter || samePort != occPort {
		t.Fatalf("expected closed port %d to be available, got avail=%v port=%d", occPort, availAfter, samePort)
	}

	// 启动内存 SSH 测试服务验证隧道断线自愈与主动停止语义
	sshAddr, _, cleanupSSH := startExtMockSSHServer(t, nil)
	defer cleanupSSH()

	host, portStr, _ := net.SplitHostPort(sshAddr)
	port, _ := strconv.Atoi(portStr)
	profile := HostProfile{
		ID:           "host-heal-1",
		Name:         "heal-node",
		Host:         host,
		Port:         port,
		User:         "ops",
		AuthType:     AuthPassword,
		Password:     "testpw",
		KeepAliveSec: -1,
	}

	pool := NewPool(nil)
	defer pool.CloseAll()
	tm := NewTunnelManager(pool)
	defer tm.StopAll()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rule := TunnelRule{
		ID:         "rule-heal-1",
		HostID:     profile.ID,
		Name:       "local-heal",
		Mode:       TunnelLocal,
		BindHost:   "127.0.0.1",
		ListenPort: 0,
		TargetHost: "127.0.0.1",
		TargetPort: 8080,
	}
	if _, err := tm.Start(ctx, rule, profile); err != nil {
		t.Fatalf("TunnelManager.Start failed: %v", err)
	}
	if !tm.IsRunning(rule.ID) || tm.DesiredCount(profile.ID) != 1 {
		t.Fatalf("expected tunnel running and recorded in desired set")
	}

	// 模拟底层 SSH 意外断开 -> 隧道脱离 running，但保留在 desired 集合中
	pool.Disconnect(profile.ID)
	deadline := time.Now().Add(2 * time.Second)
	for tm.IsRunning(rule.ID) && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if tm.IsRunning(rule.ID) {
		t.Fatalf("expected local tunnel to stop running after SSH disconnect")
	}
	if tm.DesiredCount(profile.ID) != 1 {
		t.Fatalf("expected disconnected tunnel to remain in desired set for self-heal")
	}

	// 重连自愈拉起
	if resumed := tm.ResumeHostTunnels(ctx, profile.ID, profile); resumed != 1 {
		t.Fatalf("expected ResumeHostTunnels to restart 1 tunnel, got %d", resumed)
	}
	if !tm.IsRunning(rule.ID) {
		t.Fatalf("expected tunnel running again after ResumeHostTunnels")
	}

	// 用户显式 Stop 后不应再被自动恢复
	tm.Stop(rule.ID)
	if tm.DesiredCount(profile.ID) != 0 {
		t.Fatalf("expected explicit Stop to remove tunnel from desired set")
	}
	if resumed := tm.ResumeHostTunnels(ctx, profile.ID, profile); resumed != 0 {
		t.Fatalf("expected ResumeHostTunnels=0 after explicit Stop, got %d", resumed)
	}
}

func TestHTTPShareServerSecurityDownloadExtendAndExpiry(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	sampleFile := filepath.Join(tmpDir, "deploy_bundle.txt")
	wantBody := []byte("agentdeck-http-share-payload-2026")
	if err := os.WriteFile(sampleFile, wantBody, 0o600); err != nil {
		t.Fatal(err)
	}

	srv := NewHTTPShareServer()
	defer srv.Stop()

	st, err := srv.Start(HTTPShareConfig{
		LocalPath: sampleFile,
		BindAddr:  "127.0.0.1",
		Port:      0,
	})
	if err != nil {
		t.Fatalf("HTTPShareServer.Start failed: %v", err)
	}
	if !st.Running || len(st.Token) != 32 || len(st.URLs) == 0 || st.Port <= 0 {
		t.Fatalf("unexpected share status: %+v", st)
	}
	if !strings.Contains(st.CurlCmd, st.Token) || !strings.Contains(st.WgetCmd, st.Token) {
		t.Fatalf("expected curl/wget cmds to contain token: curl=%q wget=%q", st.CurlCmd, st.WgetCmd)
	}
	rem := time.Until(st.ExpiresAt)
	if rem < 28*time.Minute || rem > 31*time.Minute {
		t.Fatalf("expected default ~30m TTL, got %v", rem)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	base := "http://127.0.0.1:" + strconv.Itoa(st.Port)

	// 1. 无令牌或错误令牌必须返回 404 防扫描
	for _, badPath := range []string{
		"/",
		"/s/",
		"/s/00000000000000000000000000000000/deploy_bundle.txt",
		"/s/" + st.Token + "/../../etc/passwd",
		"/s/" + st.Token + "/%2e%2e/secret.txt",
		"/s/" + st.Token + "/other.txt",
	} {
		resp, rerr := client.Get(base + badPath)
		if rerr != nil {
			t.Fatalf("GET %s failed: %v", badPath, rerr)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 for %s, got %d", badPath, resp.StatusCode)
		}
	}

	// 2. 合法令牌单文件下载成功并递增下载计数
	resp, err := client.Get(st.URLs[0])
	if err != nil {
		t.Fatalf("GET share URL failed: %v", err)
	}
	gotBody, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(gotBody, wantBody) {
		t.Fatalf("download mismatch: status=%d err=%v body=%q", resp.StatusCode, err, string(gotBody))
	}
	if cur := srv.Status(); cur.Downloads != 1 {
		t.Fatalf("expected Downloads=1, got %d", cur.Downloads)
	}

	// 3. Extend 延长有效期
	extSt := srv.Extend(15)
	if extSt.ExpiresAt.Sub(st.ExpiresAt) < 14*time.Minute {
		t.Fatalf("expected Extend(15) to add ~15m: before=%v after=%v", st.ExpiresAt, extSt.ExpiresAt)
	}

	// 4. 短 TTL 自动到期停服验证
	if _, err := srv.startWithDuration(HTTPShareConfig{
		LocalPath: sampleFile,
		BindAddr:  "127.0.0.1",
		Port:      0,
	}, 60*time.Millisecond); err != nil {
		t.Fatalf("short TTL start failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for srv.Status().Running && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if srv.Status().Running {
		t.Fatalf("expected HTTPShareServer to auto-stop after TTL expiry")
	}
}

func TestInspectSystemdCrontabAndActionWhitelist(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		"---SYSTEMD---",
		"__SYSTEMD_OK__",
		"nginx.service loaded active running A high performance web server",
		"docker.service loaded active running Docker Application Container Engine",
		"---CRON---",
		"__CRON_SRC__|crontab",
		"# comment line",
		"SHELL=/bin/bash",
		"*/5 * * * * /usr/local/bin/check_gpu.sh --quiet",
		"@reboot /opt/agent/start.sh",
		"__CRON_SRC__|/etc/cron.d/certbot",
		"0 */12 * * * root certbot -q renew",
	}, "\n")

	var snap RemoteInspectSnapshot
	ParseRemoteInspectOutput(&snap, raw)

	if !snap.HasSystemd || len(snap.Services) != 2 {
		t.Fatalf("expected HasSystemd=true and 2 services, got has=%v services=%+v", snap.HasSystemd, snap.Services)
	}
	if snap.Services[0].Unit != "nginx.service" || snap.Services[0].Active != "active" || snap.Services[0].Sub != "running" {
		t.Fatalf("unexpected first systemd unit: %+v", snap.Services[0])
	}
	if len(snap.CronJobs) != 3 {
		t.Fatalf("expected 3 cron jobs, got %+v", snap.CronJobs)
	}
	if snap.CronJobs[0].Schedule != "*/5 * * * *" || snap.CronJobs[0].Command != "/usr/local/bin/check_gpu.sh --quiet" || snap.CronJobs[0].Source != "crontab" {
		t.Fatalf("unexpected user cron job: %+v", snap.CronJobs[0])
	}
	if snap.CronJobs[1].Schedule != "@reboot" || snap.CronJobs[1].Command != "/opt/agent/start.sh" {
		t.Fatalf("unexpected @reboot cron job: %+v", snap.CronJobs[1])
	}
	if snap.CronJobs[2].Schedule != "0 */12 * * *" || snap.CronJobs[2].Command != "certbot -q renew" || snap.CronJobs[2].Source != "/etc/cron.d/certbot" {
		t.Fatalf("unexpected /etc/cron.d cron job: %+v", snap.CronJobs[2])
	}

	// 白名单动作校验与防注入校验
	ctx := context.Background()
	for _, badAction := range []string{"", "mask", "disable", "status", "restart;id"} {
		if err := RunRemoteSystemdAction(ctx, nil, "nginx.service", badAction); err == nil {
			t.Fatalf("expected unsupported systemd action %q to fail", badAction)
		}
	}
	for _, badUnit := range []string{"", "-f", "..", "nginx; rm -rf /", "nginx|cat", "nginx$(id)", "a b.service", "foo/bar.service"} {
		if err := RunRemoteSystemdAction(ctx, nil, badUnit, "restart"); err == nil {
			t.Fatalf("expected invalid unit %q to be rejected", badUnit)
		}
	}

	// 合法动作与单元名应通过校验并向 SSH 发送安全命令
	var lastCmd atomic.Value
	sshAddr, _, cleanup := startExtMockSSHServer(t, func(cmd string) (string, string, int) {
		lastCmd.Store(cmd)
		return "ok\n", "", 0
	})
	defer cleanup()

	host, portStr, _ := net.SplitHostPort(sshAddr)
	port, _ := strconv.Atoi(portStr)
	pool := NewPool(nil)
	defer pool.CloseAll()
	lease, err := pool.Acquire(ctx, HostProfile{
		ID: "sysd-1", Host: host, Port: port, User: "root", AuthType: AuthPassword, Password: "pw", KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := RunRemoteSystemdAction(ctx, lease, "nginx@prod.service", "reload"); err != nil {
		t.Fatalf("RunRemoteSystemdAction failed: %v", err)
	}
	if gotCmd, _ := lastCmd.Load().(string); gotCmd != "systemctl reload -- nginx@prod.service" {
		t.Fatalf("unexpected systemctl command: %q", gotCmd)
	}
}

func TestVaultLockManagerLifecycleAndIdleLock(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	mgr := NewVaultLockManager(store)
	mgr.nowFn = func() time.Time { return now }

	// 默认未启用、未锁定
	if mgr.IsEnabled() || mgr.IsLocked() {
		t.Fatalf("expected vault lock disabled and unlocked by default")
	}
	mgr.Lock()
	if mgr.IsLocked() {
		t.Fatalf("Lock() should be a no-op when password is not enabled")
	}

	// 设密（短密码应被拒绝）
	if err := mgr.SetupPassword(store, "123", 10); err == nil {
		t.Fatalf("expected short password to be rejected")
	}
	if err := mgr.SetupPassword(store, "VaultMaster#2026", 10); err != nil {
		t.Fatalf("SetupPassword failed: %v", err)
	}
	if !mgr.IsEnabled() || mgr.IsLocked() || mgr.IdleMinutes() != 10 {
		t.Fatalf("unexpected state after SetupPassword: enabled=%v locked=%v idle=%d", mgr.IsEnabled(), mgr.IsLocked(), mgr.IdleMinutes())
	}

	// 锁定 -> 错误密码拒绝 -> 正确密码解锁
	mgr.Lock()
	if !mgr.IsLocked() {
		t.Fatalf("expected IsLocked=true after Lock()")
	}
	if mgr.Unlock("WrongPass!") || !mgr.IsLocked() {
		t.Fatalf("expected wrong password to fail unlock")
	}
	if !mgr.Unlock("VaultMaster#2026") || mgr.IsLocked() {
		t.Fatalf("expected correct password to unlock")
	}

	// 空闲超时自动锁定
	now = now.Add(9 * time.Minute)
	if mgr.CheckIdleLock() || mgr.IsLocked() {
		t.Fatalf("should not auto-lock before 10m idle threshold")
	}
	mgr.TouchActivity()
	now = now.Add(5 * time.Minute)
	if mgr.CheckIdleLock() {
		t.Fatalf("TouchActivity should reset idle timer")
	}
	now = now.Add(11 * time.Minute)
	if !mgr.CheckIdleLock() || !mgr.IsLocked() {
		t.Fatalf("expected CheckIdleLock to lock after 11m idle")
	}
	if !mgr.Unlock("VaultMaster#2026") {
		t.Fatalf("expected unlock after idle lock")
	}

	// 修改主密码与空闲时间
	if err := mgr.ChangePassword(store, "WrongOld", "NewPass#9999"); err == nil {
		t.Fatalf("expected ChangePassword to reject wrong old password")
	}
	if err := mgr.ChangePassword(store, "VaultMaster#2026", "NewPass#9999"); err != nil {
		t.Fatalf("ChangePassword failed: %v", err)
	}
	if err := mgr.SetIdleMinutes(store, 20); err != nil || mgr.IdleMinutes() != 20 {
		t.Fatalf("SetIdleMinutes failed: err=%v mins=%d", err, mgr.IdleMinutes())
	}

	// 重载全新实例验证持久化（已设密启动默认锁定）
	reloaded := NewVaultLockManager(store)
	if !reloaded.IsEnabled() || !reloaded.IsLocked() || reloaded.IdleMinutes() != 20 {
		t.Fatalf("reloaded manager state mismatch: enabled=%v locked=%v idle=%d", reloaded.IsEnabled(), reloaded.IsLocked(), reloaded.IdleMinutes())
	}
	if reloaded.Unlock("VaultMaster#2026") {
		t.Fatalf("old password must not unlock after ChangePassword")
	}
	if !reloaded.Unlock("NewPass#9999") {
		t.Fatalf("new password should unlock reloaded manager")
	}

	// 移除主密码
	if err := reloaded.DisablePassword(store, "WrongPass"); err == nil {
		t.Fatalf("expected DisablePassword to reject wrong password")
	}
	if err := reloaded.DisablePassword(store, "NewPass#9999"); err != nil {
		t.Fatalf("DisablePassword failed: %v", err)
	}
	if reloaded.IsEnabled() || reloaded.IsLocked() {
		t.Fatalf("expected vault lock disabled after DisablePassword")
	}
	afterDisable := NewVaultLockManager(store)
	if afterDisable.IsEnabled() || afterDisable.IsLocked() {
		t.Fatalf("expected fresh manager after DisablePassword to stay disabled")
	}
}

func TestClusterRunnerAndMarkdownReport(t *testing.T) {
	t.Parallel()
	sshAddr, _, cleanup := startExtMockSSHServer(t, func(cmd string) (string, string, int) {
		if strings.Contains(cmd, "fail") {
			return "", "permission denied\n", 2
		}
		return "uptime 42 days\n", "", 0
	})
	defer cleanup()

	host, portStr, _ := net.SplitHostPort(sshAddr)
	port, _ := strconv.Atoi(portStr)
	hosts := []HostProfile{
		{ID: "c1", Name: "node-a", Host: host, Port: port, User: "ops", AuthType: AuthPassword, Password: "pw", KeepAliveSec: -1},
		{ID: "c2", Name: "node-b", Host: host, Port: port, User: "ops", AuthType: AuthPassword, Password: "pw", KeepAliveSec: -1},
	}

	pool := NewPool(nil)
	defer pool.CloseAll()

	var progressCount atomic.Int32
	results := RunClusterCommand(context.Background(), pool, hosts, ClusterExecOptions{
		Command:     "uptime",
		TimeoutSec:  5,
		Concurrency: 2,
	}, func(res ClusterHostResult) {
		if res.Done {
			progressCount.Add(1)
		}
	})
	if len(results) != 2 || progressCount.Load() != 2 {
		t.Fatalf("expected 2 results & 2 progress callbacks, got len=%d cb=%d", len(results), progressCount.Load())
	}
	for _, r := range results {
		if r.ExitCode != 0 || !strings.Contains(r.Stdout, "uptime 42 days") {
			t.Fatalf("unexpected cluster host result: %+v", r)
		}
	}

	md := FormatClusterReportMarkdown("uptime", results)
	if !strings.Contains(md, "# Cluster Execution Report") ||
		!strings.Contains(md, "| node-a |") ||
		!strings.Contains(md, "uptime 42 days") {
		t.Fatalf("unexpected markdown report:\n%s", md)
	}
}

func writeTestXAuthorityEntry(buf *bytes.Buffer, family uint16, addr []byte, dispNum, name string, data []byte) {
	writeBytes := func(b []byte) {
		_ = binary.Write(buf, binary.BigEndian, uint16(len(b)))
		_, _ = buf.Write(b)
	}
	_ = binary.Write(buf, binary.BigEndian, family)
	writeBytes(addr)
	writeBytes([]byte(dispNum))
	writeBytes([]byte(name))
	writeBytes(data)
}

func TestX11ForwardingBridgeAndDisplayCandidates(t *testing.T) {
	cands := buildX11DisplayCandidates("127.0.0.1:2.0", "windows")
	if len(cands) != 2 || cands[0].network != "tcp" || cands[0].addr != "127.0.0.1:6002" || cands[1].addr != "127.0.0.1:6000" {
		t.Fatalf("unexpected Windows DISPLAY candidates: %+v", cands)
	}
	for _, c := range cands {
		if c.network == "unix" {
			t.Fatalf("Windows candidates must not include unusable Linux unix socket: %+v", cands)
		}
	}
	winDisp0 := buildX11DisplayCandidates(":0", "windows")
	for _, c := range winDisp0 {
		if c.network == "unix" {
			t.Fatalf("Windows :0 candidates must not include unix sockets: %+v", winDisp0)
		}
	}
	linuxDisp0 := buildX11DisplayCandidates(":0", "linux")
	foundLinuxUnix := false
	for _, c := range linuxDisp0 {
		if c.network == "unix" && c.addr == "/tmp/.X11-unix/X0" {
			foundLinuxUnix = true
		}
	}
	if !foundLinuxUnix {
		t.Fatalf("expected Linux :0 candidates to include /tmp/.X11-unix/X0: %+v", linuxDisp0)
	}

	// 准备临时 .Xauthority，验证伪 Cookie -> 真实本地 Cookie 翻译
	realCookie := []byte{0x10, 0x21, 0x32, 0x43, 0x54, 0x65, 0x76, 0x87, 0x98, 0xa9, 0xba, 0xcb, 0xdc, 0xed, 0xfe, 0x0f}
	var authBuf bytes.Buffer
	writeTestXAuthorityEntry(&authBuf, x11FamilyInternet, []byte{127, 0, 0, 1}, "0", x11AuthProtoMITMagicCookie, realCookie)
	authPath := filepath.Join(t.TempDir(), ".Xauthority")
	if err := os.WriteFile(authPath, authBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XAUTHORITY", authPath)

	// 启动模拟本地 X11 服务器：记录连接次数、解析翻译后的握手包并回显后续载荷
	x11Ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer x11Ln.Close()

	var localConnects atomic.Int32
	translatedSetupCh := make(chan x11SetupPacket, 2)
	go func() {
		for {
			c, aerr := x11Ln.Accept()
			if aerr != nil {
				return
			}
			localConnects.Add(1)
			go func(conn net.Conn) {
				defer conn.Close()
				pkt, rerr := readX11ClientSetupPacket(conn)
				if rerr != nil {
					return
				}
				translatedSetupCh <- pkt
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// 启动支持 x11-req 并先后用错误伪 Cookie 与合法伪 Cookie 发起 x11 通道的内存 SSH 服务端
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := ssh.NewSignerFromKey(priv)
	srvCfg := &ssh.ServerConfig{NoClientAuth: true}
	srvCfg.AddHostKey(signer)
	sshLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sshLn.Close()

	type x11TestOutcome struct {
		badRejected         bool
		badLocalConnects    int32
		goodRoundTripOK     bool
		fakeCookieFromReq   []byte
	}
	outcomeCh := make(chan x11TestOutcome, 1)
	go func() {
		raw, aerr := sshLn.Accept()
		if aerr != nil {
			return
		}
		defer raw.Close()
		sConn, chans, reqs, herr := ssh.NewServerConn(raw, srvCfg)
		if herr != nil {
			return
		}
		defer sConn.Close()
		go ssh.DiscardRequests(reqs)
		for nc := range chans {
			ch, rch, aerr := nc.Accept()
			if aerr != nil {
				continue
			}
			go func() {
				defer ch.Close()
				for req := range rch {
					if req.Type == "x11-req" {
						var parsed sshX11Request
						_ = ssh.Unmarshal(req.Payload, &parsed)
						ok := parsed.AuthProtocol == x11AuthProtoMITMagicCookie && len(parsed.AuthCookie) == 32
						_ = req.Reply(ok, nil)
						if ok {
							fakeCookie, _ := hex.DecodeString(parsed.AuthCookie)
							var out x11TestOutcome
							out.fakeCookieFromReq = fakeCookie

							// (a) 错误伪 Cookie 必须被拒绝且不触发本地 X Server 连接
							badCh, badReqs, oerr := sConn.OpenChannel("x11", ssh.Marshal(struct {
								OriginAddr string
								OriginPort uint32
							}{"127.0.0.1", 50000}))
							if oerr == nil {
								go ssh.DiscardRequests(badReqs)
								wrongCookie := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
								if bytes.Equal(wrongCookie, fakeCookie) {
									wrongCookie[0] ^= 0xff
								}
								_, _ = badCh.Write(buildX11ClientSetupPacket('l', 11, 0, x11AuthProtoMITMagicCookie, wrongCookie))
								var failHdr [8]byte
								if _, rerr := io.ReadFull(badCh, failHdr[:]); rerr == nil && failHdr[0] == 0 {
									reasonLen := int(failHdr[1])
									reasonBuf := make([]byte, x11Align4(reasonLen))
									if _, rerr2 := io.ReadFull(badCh, reasonBuf); rerr2 == nil && string(reasonBuf[:reasonLen]) == "X11 authentication failed" {
										out.badRejected = true
									}
								}
								_ = badCh.Close()
								out.badLocalConnects = localConnects.Load()
							}

							// (b) 合法伪 Cookie 通过核验、翻译为真实 .Xauthority Cookie 并完成载荷往返
							goodCh, goodReqs, oerr2 := sConn.OpenChannel("x11", ssh.Marshal(struct {
								OriginAddr string
								OriginPort uint32
							}{"127.0.0.1", 50001}))
							if oerr2 == nil {
								go ssh.DiscardRequests(goodReqs)
								_, _ = goodCh.Write(buildX11ClientSetupPacket('l', 11, 0, x11AuthProtoMITMagicCookie, fakeCookie))
								_, _ = goodCh.Write([]byte("X11PING"))
								buf := make([]byte, 7)
								_, rerr := io.ReadFull(goodCh, buf)
								_ = goodCh.Close()
								out.goodRoundTripOK = (rerr == nil && string(buf) == "X11PING")
							}
							outcomeCh <- out
						}
					} else if req.WantReply {
						_ = req.Reply(true, nil)
					}
				}
			}()
		}
	}()

	client, err := ssh.Dial("tcp", sshLn.Addr().String(), &ssh.ClientConfig{
		User:            "ops",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	cleanupX11, err := SetupSSHX11ForwardingTo(client, sess, 0, "tcp", x11Ln.Addr().String())
	if err != nil {
		t.Fatalf("SetupSSHX11ForwardingTo failed: %v", err)
	}
	defer cleanupX11()

	var out x11TestOutcome
	select {
	case out = <-outcomeCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timeout waiting for X11 channel bridge verification")
	}
	if !out.badRejected {
		t.Fatalf("expected invalid X11 fake cookie to receive X11 Failed reply")
	}
	if out.badLocalConnects != 0 {
		t.Fatalf("expected invalid cookie to never dial local X server, got connects=%d", out.badLocalConnects)
	}
	if !out.goodRoundTripOK {
		t.Fatalf("expected valid X11 fake cookie roundtrip to succeed")
	}
	select {
	case translated := <-translatedSetupCh:
		if translated.byteOrder != 'l' || translated.major != 11 || translated.minor != 0 {
			t.Fatalf("unexpected rewritten X11 setup header: %+v", translated)
		}
		if translated.authName != x11AuthProtoMITMagicCookie || !bytes.Equal(translated.authData, realCookie) {
			t.Fatalf("expected fake cookie translated to real Xauthority cookie, got name=%q data=%x want=%x", translated.authName, translated.authData, realCookie)
		}
		if bytes.Equal(translated.authData, out.fakeCookieFromReq) {
			t.Fatalf("local X server should receive real cookie instead of fake session cookie")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for mock local X11 server setup packet")
	}
	if localConnects.Load() != 1 {
		t.Fatalf("expected exactly 1 local X11 server connection, got %d", localConnects.Load())
	}
}

func TestX11LocalXAuthorityAndWSLgBridge(t *testing.T) {
	// 1. 验证 .Xauthority 多条目按 display 编号与地址匹配
	cookieDisp0 := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10}
	cookieDisp2 := []byte{0xa1, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xab, 0xac, 0xad, 0xae, 0xaf, 0xb0}
	var buf bytes.Buffer
	writeTestXAuthorityEntry(&buf, x11FamilyInternet, []byte{127, 0, 0, 1}, "0", x11AuthProtoMITMagicCookie, cookieDisp0)
	writeTestXAuthorityEntry(&buf, x11FamilyInternet, []byte{127, 0, 0, 1}, "2", x11AuthProtoMITMagicCookie, cookieDisp2)
	authPath := filepath.Join(t.TempDir(), "xauth")
	if err := os.WriteFile(authPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	name2, data2, found2 := readLocalXAuthority("tcp", "127.0.0.1:6002", authPath)
	if !found2 || name2 != x11AuthProtoMITMagicCookie || !bytes.Equal(data2, cookieDisp2) {
		t.Fatalf("expected display :2 cookie, got found=%v name=%q data=%x", found2, name2, data2)
	}
	if _, _, found5 := readLocalXAuthority("tcp", "127.0.0.1:6005", authPath); found5 {
		t.Fatalf("expected unmatched display :5 to return found=false")
	}
	name0, data0, found0 := readLocalXAuthority("wslg", "Ubuntu:/mnt/wslg/.X11-unix/X0", authPath)
	if !found0 || name0 != x11AuthProtoMITMagicCookie || !bytes.Equal(data0, cookieDisp0) {
		t.Fatalf("expected wslg :0 cookie match, got found=%v name=%q data=%x", found0, name0, data0)
	}

	// 2. 验证 WSLg 地址解析、UTF-16LE 列表解码、命令构造与安全校验
	distro, sock, ok := parseWSLgX11Addr("Ubuntu-24.04:/mnt/wslg/.X11-unix/X0")
	if !ok || distro != "Ubuntu-24.04" || sock != "/mnt/wslg/.X11-unix/X0" {
		t.Fatalf("parseWSLgX11Addr mismatch: ok=%v distro=%q sock=%q", ok, distro, sock)
	}
	if _, _, badOK := parseWSLgX11Addr("Ubuntu:/mnt/wslg/../etc/passwd"); badOK {
		t.Fatalf("expected path traversal socket to be rejected")
	}
	if _, _, badOK := parseWSLgX11Addr("Ubuntu;id:/mnt/wslg/.X11-unix/X0"); badOK {
		t.Fatalf("expected unsafe distro name to be rejected")
	}
	utf16List := []byte{0xFF, 0xFE, 'U', 0, 'b', 0, 'u', 0, 'n', 0, 't', 0, 'u', 0, '\r', 0, '\n', 0, 'D', 0, 'e', 0, 'b', 0, '\n', 0}
	distros := decodeWSLListOutput(utf16List)
	if strings.Join(distros, ",") != "Ubuntu,Deb" {
		t.Fatalf("decodeWSLListOutput UTF-16LE mismatch: %v", distros)
	}
	bridgeArgs := buildWSLgBridgeArgs("Ubuntu", "/mnt/wslg/.X11-unix/X0")
	if len(bridgeArgs) < 5 || bridgeArgs[0] != "-d" || bridgeArgs[1] != "Ubuntu" || !strings.Contains(bridgeArgs[len(bridgeArgs)-1], "UNIX-CONNECT:'/mnt/wslg/.X11-unix/X0'") {
		t.Fatalf("unexpected WSLg bridge args: %v", bridgeArgs)
	}

	// 3. 验证 DetectLocalX11Display 回退到 WSLg 探测与 dialX11Endpoint("wslg", ...) 钩子
	origDetect := x11DetectWSLgFn
	origDial := x11DialEndpointFn
	origDialWSLg := x11DialWSLgFn
	defer func() {
		x11DetectWSLgFn = origDetect
		x11DialEndpointFn = origDial
		x11DialWSLgFn = origDialWSLg
	}()

	x11DialEndpointFn = func(network, addr string, timeout time.Duration) (net.Conn, error) {
		if network == "wslg" {
			return dialX11Endpoint(network, addr, timeout)
		}
		return nil, io.EOF
	}
	x11DetectWSLgFn = func() (string, string, bool) {
		return "wslg", "Ubuntu:/mnt/wslg/.X11-unix/X0", true
	}
	t.Setenv("DISPLAY", "")
	netName, epAddr, avail := DetectLocalX11Display()
	if !avail || netName != "wslg" || epAddr != "Ubuntu:/mnt/wslg/.X11-unix/X0" {
		t.Fatalf("expected WSLg fallback display, got avail=%v net=%q addr=%q", avail, netName, epAddr)
	}

	var dialedWSLgAddr string
	x11DialWSLgFn = func(addr string, _ time.Duration) (net.Conn, error) {
		dialedWSLgAddr = addr
		c1, c2 := net.Pipe()
		go func() {
			defer c2.Close()
			_, _ = io.Copy(c2, c2)
		}()
		return c1, nil
	}
	conn, err := dialX11Endpoint("wslg", epAddr, time.Second)
	if err != nil {
		t.Fatalf("dialX11Endpoint wslg failed: %v", err)
	}
	defer conn.Close()
	if dialedWSLgAddr != epAddr {
		t.Fatalf("expected WSLg dialer addr %q, got %q", epAddr, dialedWSLgAddr)
	}
	if _, err := conn.Write([]byte("PING")); err != nil {
		t.Fatal(err)
	}
	respBuf := make([]byte, 4)
	if _, err := io.ReadFull(conn, respBuf); err != nil || string(respBuf) != "PING" {
		t.Fatalf("WSLg piped echo mismatch: got %q err=%v", string(respBuf), err)
	}
}

// startExtMockSSHServer 启动轻量级本地 SSH 测试服务端（支持 exec 回调与 tcpip-forward 反向监听）
func startExtMockSSHServer(t *testing.T, onExec func(cmd string) (stdout, stderr string, exitCode int)) (addr string, hostKey ssh.Signer, cleanup func()) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		for {
			raw, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sConn, chans, reqs, herr := ssh.NewServerConn(c, cfg)
				if herr != nil {
					return
				}
				defer sConn.Close()
				go func() {
					for req := range reqs {
						if req.Type == "tcpip-forward" && req.WantReply {
							var resp [4]byte
							binary.BigEndian.PutUint32(resp[:], 41234)
							_ = req.Reply(true, resp[:])
							continue
						}
						if req.WantReply {
							_ = req.Reply(true, nil)
						}
					}
				}()
				for nc := range chans {
					ch, rch, aerr := nc.Accept()
					if aerr != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range rch {
							if req.WantReply {
								_ = req.Reply(true, nil)
							}
							if req.Type == "exec" {
								var payload struct{ Cmd string }
								_ = ssh.Unmarshal(req.Payload, &payload)
								stdout, stderr, code := "", "", 0
								if onExec != nil {
									stdout, stderr, code = onExec(payload.Cmd)
								}
								if stdout != "" {
									_, _ = ch.Write([]byte(stdout))
								}
								if stderr != "" {
									_, _ = ch.Stderr().Write([]byte(stderr))
								}
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
								return
							}
						}
					}()
				}
			}(raw)
		}
	}()

	return ln.Addr().String(), signer, func() {
		_ = ln.Close()
	}
}
