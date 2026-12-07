package sshcore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	_ "turso.tech/database/tursogo"
)

func TestVaultAndStoreEncryptionNoPlaintext(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "ssh_vault_test.db")
	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore failed: %v", err)
	}
	defer store.Close()

	secretPass := "Sup3rS3cret!SSH#Pass"
	secretPhrase := "MyKeyPassphrase!99"

	// 校验 DPAPI 往返加密解密
	enc, err := ProtectSecret(secretPass)
	if err != nil {
		t.Fatalf("ProtectSecret failed: %v", err)
	}
	if strings.Contains(enc, secretPass) {
		t.Fatalf("encrypted blob leaked plaintext: %q", enc)
	}
	if runtime.GOOS == "windows" && !strings.HasPrefix(enc, "dpapi:v1:") {
		t.Fatalf("expected dpapi:v1: prefix on Windows, got %q", enc)
	}
	dec, err := UnprotectSecret(enc)
	if err != nil || dec != secretPass {
		t.Fatalf("UnprotectSecret mismatch: got %q err=%v", dec, err)
	}

	// 保存主机后检查 SQLite 原始表内不含明文密码/口令
	saved, err := store.SaveHost(HostProfile{
		Name:       "gpu-test",
		Host:       "10.0.0.88",
		Port:       2222,
		User:       "deploy",
		AuthType:   AuthKeyAndPassword,
		Password:   secretPass,
		KeyPath:    "~/.ssh/id_ed25519",
		Passphrase: secretPhrase,
		FollowSFTP: true,
	})
	if err != nil {
		t.Fatalf("SaveHost failed: %v", err)
	}

	rawDB, err := sql.Open("turso", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite failed: %v", err)
	}
	defer rawDB.Close()

	var rawPassEnc, rawPhraseEnc string
	if err := rawDB.QueryRow(`SELECT password_enc, passphrase_enc FROM ssh_hosts WHERE id = ?`, saved.ID).Scan(&rawPassEnc, &rawPhraseEnc); err != nil {
		t.Fatalf("query raw ssh_hosts failed: %v", err)
	}
	if strings.Contains(rawPassEnc, secretPass) || strings.Contains(rawPhraseEnc, secretPhrase) {
		t.Fatalf("plaintext secret found in sqlite columns: pass=%q phrase=%q", rawPassEnc, rawPhraseEnc)
	}
	if rawPassEnc == "" || rawPhraseEnc == "" {
		t.Fatalf("expected non-empty encrypted columns")
	}

	got, ok, err := store.GetHost(saved.ID)
	if err != nil || !ok {
		t.Fatalf("GetHost failed: ok=%v err=%v", ok, err)
	}
	if got.Password != secretPass || got.Passphrase != secretPhrase {
		t.Fatalf("decrypted fields mismatch: pass=%q phrase=%q", got.Password, got.Passphrase)
	}
}

func TestFolderCycleDetectionAndCRUD(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatalf("OpenStore memory failed: %v", err)
	}
	defer store.Close()

	fA, err := store.SaveFolder(Folder{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	fB, err := store.SaveFolder(Folder{ParentID: fA.ID, Name: "B"})
	if err != nil {
		t.Fatal(err)
	}
	// 尝试把 A 设为 B 的子节点形成环，应被拒绝
	if _, err := store.SaveFolder(Folder{ID: fA.ID, ParentID: fB.ID, Name: "A"}); err == nil {
		t.Fatalf("expected folder cycle error, got nil")
	}

	snips, err := store.ListSnippets()
	if err != nil || len(snips) == 0 {
		t.Fatalf("expected default quick snippets seeded, got len=%d err=%v", len(snips), err)
	}
}

func TestImportOpenSSHAndMobaXterm(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	sshCfg := `
# test openssh config
Host bastion
    HostName 1.2.3.4
    User jump
    Port 2200
    IdentityFile ~/.ssh/id_bastion

Host prod-gpu
    HostName 10.10.0.5
    User deploy
    ProxyJump bastion
    IdentityFile ~/.ssh/id_ed25519

Host *
    ServerAliveInterval 30
`
	res1, err := ImportOpenSSHConfigText(store, sshCfg, "test_config")
	if err != nil {
		t.Fatalf("ImportOpenSSHConfigText failed: %v", err)
	}
	if res1.HostsImported != 2 {
		t.Fatalf("expected 2 hosts imported, got %+v", res1)
	}
	// 二次导入应去重跳过
	res2, err := ImportOpenSSHConfigText(store, sshCfg, "test_config")
	if err != nil || res2.HostsSkipped != 2 {
		t.Fatalf("expected 2 hosts skipped on duplicate import, got %+v err=%v", res2, err)
	}

	hosts, _ := store.ListHosts()
	var bastionID, gpuJumpID string
	for _, h := range hosts {
		if h.Name == "bastion" {
			bastionID = h.ID
		}
		if h.Name == "prod-gpu" {
			gpuJumpID = h.JumpHostID
		}
	}
	if bastionID == "" || gpuJumpID != bastionID {
		t.Fatalf("expected prod-gpu JumpHostID=%q linked to bastion, got %q", bastionID, gpuJumpID)
	}

	mobaText := `
[Bookmarks]
SubRep=
ImgNum=42

[Bookmarks_1]
SubRep=Cloud\GPU Cluster
ImgNum=41
H100-Node=#109#0%10.88.1.9%22%ubuntu%%-1%-1%%%22%%0%0%0%%%-1%0%0%0%%1080%%0%0%1#MobaFont%10%0%0%-1%15%236,236,236%30,30,30%180,180,192%0%-1%0%%xterm%-1%0%_Std_Colors_0_%80%24%0%1%-1%<none>%%0%0%-1#0# #-1
`
	mres, err := ImportMobaXtermText(store, mobaText, "test.mxtsessions")
	if err != nil {
		t.Fatalf("ImportMobaXtermText failed: %v", err)
	}
	if mres.FoldersCreated != 2 || mres.HostsImported != 1 {
		t.Fatalf("expected 2 folders and 1 host from MobaXterm, got %+v", mres)
	}
}

// startTestSSHServer 启动内存态本地 SSH 测试服务器（支持密码认证、direct-tcpip 转发与会话执行）
func startTestSSHServer(t *testing.T, password string) (addr string, hostKey ssh.Signer, cleanup func()) {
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
			if string(pass) == password {
				return &ssh.Permissions{}, nil
			}
			return nil, io.EOF
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleTestSSHConn(conn, cfg)
		}
	}()

	return ln.Addr().String(), signer, func() {
		_ = ln.Close()
		<-done
	}
}

func handleTestSSHConn(raw net.Conn, cfg *ssh.ServerConfig) {
	defer raw.Close()
	sConn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		return
	}
	defer sConn.Close()

	go func() {
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		}
	}()

	for newCh := range chans {
		switch newCh.ChannelType() {
		case "direct-tcpip":
			var payload struct {
				DestHost string
				DestPort uint32
				OrigHost string
				OrigPort uint32
			}
			if err := ssh.Unmarshal(newCh.ExtraData(), &payload); err != nil {
				_ = newCh.Reject(ssh.ConnectionFailed, "bad payload")
				continue
			}
			targetAddr := net.JoinHostPort(payload.DestHost, itoa(int(payload.DestPort)))
			dst, err := net.DialTimeout("tcp", targetAddr, 3*time.Second)
			if err != nil {
				_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			ch, reqCh, err := newCh.Accept()
			if err != nil {
				_ = dst.Close()
				continue
			}
			go ssh.DiscardRequests(reqCh)
			go func() {
				defer ch.Close()
				defer dst.Close()
				go io.Copy(dst, ch)
				_, _ = io.Copy(ch, dst)
			}()
		case "session":
			ch, reqCh, err := newCh.Accept()
			if err != nil {
				continue
			}
			go func() {
				defer ch.Close()
				for req := range reqCh {
					if req.WantReply {
						_ = req.Reply(true, nil)
					}
					if req.Type == "exec" {
						_, _ = io.WriteString(ch, "OK\n")
						_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
						return
					}
				}
			}()
		default:
			_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
		}
	}
}

func TestPoolMultiplexingTOFUAndTunnels(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	addr1, _, stop1 := startTestSSHServer(t, "testpass")
	defer stop1()

	host, portStr, _ := net.SplitHostPort(addr1)
	var port int
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}

	prof, err := store.SaveHost(HostProfile{
		Name:     "local-ssh",
		Host:     host,
		Port:     port,
		User:     "tester",
		AuthType: AuthPassword,
		Password: "testpass",
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. 验证连接池单连接多路复用
	lease1, err := pool.Acquire(ctx, prof)
	if err != nil {
		t.Fatalf("first Acquire failed: %v", err)
	}
	lease2, err := pool.Acquire(ctx, prof)
	if err != nil {
		t.Fatalf("second Acquire failed: %v", err)
	}
	if lease1.Client != lease2.Client {
		t.Fatalf("expected multiplexed lease to reuse underlying ssh.Client")
	}

	// 2. 验证 PrimarySessionGate 礼让机制
	releasePrimary := lease1.ClaimPrimarySession()
	waitDone := make(chan struct{})
	go func() {
		lease1.WaitPrimarySession(ctx)
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatalf("WaitPrimarySession should block until primary session releases gate")
	case <-time.After(60 * time.Millisecond):
	}
	releasePrimary()
	select {
	case <-waitDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("WaitPrimarySession did not unblock after primary release")
	}

	// 3. 启动本地 Echo 服务，验证 Local (-L) 与 Dynamic SOCKS5 (-D) 端口转发真实流量
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	echoHost, echoPortStr, _ := net.SplitHostPort(echoLn.Addr().String())
	echoPort := 0
	for _, ch := range echoPortStr {
		echoPort = echoPort*10 + int(ch-'0')
	}

	tm := NewTunnelManager(pool)
	defer tm.StopAll()

	localSt, err := tm.Start(ctx, TunnelRule{
		ID:         "tun-local-test",
		HostID:     prof.ID,
		Name:       "Echo Local",
		Mode:       TunnelLocal,
		BindHost:   "127.0.0.1",
		ListenPort: 0,
		TargetHost: echoHost,
		TargetPort: echoPort,
	}, prof)
	if err != nil {
		t.Fatalf("start local tunnel failed: %v", err)
	}
	connL, err := net.DialTimeout("tcp", localSt.ListenAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial local tunnel failed: %v", err)
	}
	_, _ = connL.Write([]byte("HELLO_LOCAL_TUNNEL"))
	buf := make([]byte, 18)
	if _, err := io.ReadFull(connL, buf); err != nil || string(buf) != "HELLO_LOCAL_TUNNEL" {
		t.Fatalf("local tunnel echo mismatch: %q err=%v", string(buf), err)
	}
	_ = connL.Close()

	// 验证纯 Go RFC 1928 动态 SOCKS5 隧道
	socksSt, err := tm.Start(ctx, TunnelRule{
		ID:         "tun-socks-test",
		HostID:     prof.ID,
		Name:       "Dynamic SOCKS5",
		Mode:       TunnelDynamic,
		BindHost:   "127.0.0.1",
		ListenPort: 0,
	}, prof)
	if err != nil {
		t.Fatalf("start dynamic socks5 tunnel failed: %v", err)
	}
	connS, err := net.DialTimeout("tcp", socksSt.ListenAddr, 3*time.Second)
	if err != nil {
		t.Fatalf("dial socks5 tunnel failed: %v", err)
	}
	defer connS.Close()
	// SOCKS5 greeting: ver=5, nmethods=1, no-auth=0
	_, _ = connS.Write([]byte{0x05, 0x01, 0x00})
	greetReply := make([]byte, 2)
	if _, err := io.ReadFull(connS, greetReply); err != nil || greetReply[0] != 0x05 || greetReply[1] != 0x00 {
		t.Fatalf("socks5 greeting failed: %v err=%v", greetReply, err)
	}
	// SOCKS5 CONNECT IPv4 127.0.0.1:echoPort
	req := []byte{0x05, 0x01, 0x00, 0x01, 127, 0, 0, 1, 0, 0}
	binary.BigEndian.PutUint16(req[8:10], uint16(echoPort))
	_, _ = connS.Write(req)
	connReply := make([]byte, 10)
	if _, err := io.ReadFull(connS, connReply); err != nil || connReply[1] != 0x00 {
		t.Fatalf("socks5 connect failed: %v err=%v", connReply, err)
	}
	_, _ = connS.Write([]byte("HELLO_SOCKS5"))
	sbuf := make([]byte, 12)
	if _, err := io.ReadFull(connS, sbuf); err != nil || string(sbuf) != "HELLO_SOCKS5" {
		t.Fatalf("socks5 tunnel echo mismatch: %q err=%v", string(sbuf), err)
	}

	// 4. 验证 TOFU KnownHosts 篡改公钥拦截：向同一 host:port 替换新公钥记录后连接必须被拒绝
	pool.CloseAll()
	if err := store.SaveKnownHost(KnownHostEntry{
		HostAddr:    net.JoinHostPort(host, portStr),
		KeyType:     "ssh-ed25519",
		Fingerprint: "SHA256:TAMPERED_KEY_FINGERPRINT_FOR_TEST",
		PublicKey:   "AAAAC3NzaC1lZDI1NTE5AAAAITAMPERED",
		AddedAt:     time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Acquire(ctx, prof); err == nil {
		t.Fatalf("expected TOFU host key mismatch error, got nil")
	}
}

func TestConnectionProbeStagesAndKnownHostReset(t *testing.T) {
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	addr, _, stopSrv := startTestSSHServer(t, "probe-pass")
	defer stopSrv()

	host, portStr, _ := net.SplitHostPort(addr)
	port := 0
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. 空主机参数校验
	emptyRes := pool.TestConnection(ctx, HostProfile{}, true)
	if emptyRes.OK || emptyRes.Stage != "params" {
		t.Fatalf("expected params stage error, got %+v", emptyRes)
	}

	// 2. 正确未保存草稿测试通过，且不污染连接池与 known_hosts
	draft := HostProfile{
		Name:     "unsaved-draft",
		Host:     host,
		Port:     port,
		User:     "tester",
		AuthType: AuthPassword,
		Password: "probe-pass",
	}
	okRes := pool.TestConnection(ctx, draft, true)
	if !okRes.OK || okRes.Stage != "ok" || okRes.ServerVersion == "" || !strings.HasPrefix(okRes.HostFingerprint, "SHA256:") {
		t.Fatalf("expected successful connection test, got %+v", okRes)
	}
	if okRes.HostKeyStatus != "new" {
		t.Fatalf("expected HostKeyStatus=new on first dry-run test, got %q", okRes.HostKeyStatus)
	}
	if len(pool.ActiveHostIDs()) != 0 {
		t.Fatalf("dry-run test must not retain pooled connections, got %v", pool.ActiveHostIDs())
	}
	if _, found, _ := store.GetKnownHost(addr); found {
		t.Fatalf("dry-run test must not mutate known_hosts")
	}

	// 3. 错误密码命中 auth 阶段并返回排查建议
	badPass := draft
	badPass.Password = "wrong-pass"
	authRes := pool.TestConnection(ctx, badPass, true)
	if authRes.OK || authRes.Stage != "auth" || authRes.Hint == "" {
		t.Fatalf("expected auth stage failure with hint, got %+v", authRes)
	}

	// 4. 不可达端口命中 tcp 阶段
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, deadPortStr, _ := net.SplitHostPort(deadLn.Addr().String())
	_ = deadLn.Close()
	deadPort := 0
	for _, ch := range deadPortStr {
		deadPort = deadPort*10 + int(ch-'0')
	}
	badPort := draft
	badPort.Port = deadPort
	tcpRes := pool.TestConnection(ctx, badPort, false)
	if tcpRes.OK || tcpRes.Stage != "tcp" || tcpRes.Hint == "" {
		t.Fatalf("expected tcp stage failure with hint, got %+v", tcpRes)
	}

	// 5. 篡改 known_hosts 命中 hostkey 阶段，重置指纹后重测通过
	if err := store.SaveKnownHost(KnownHostEntry{
		HostAddr:    addr,
		KeyType:     "ssh-ed25519",
		Fingerprint: "SHA256:FAKE_OLD_FINGERPRINT",
		PublicKey:   "AAAAC3NzaC1lZDI1NTE5AAAAIFAKE",
		AddedAt:     time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	hkRes := pool.TestConnection(ctx, draft, false)
	if hkRes.OK || hkRes.Stage != "hostkey" || hkRes.HostKeyStatus != "mismatch" {
		t.Fatalf("expected hostkey mismatch failure, got %+v", hkRes)
	}
	if err := pool.ResetKnownHost(host, port); err != nil {
		t.Fatalf("ResetKnownHost failed: %v", err)
	}
	retest := pool.TestConnection(ctx, draft, false)
	if !retest.OK {
		t.Fatalf("expected retest OK after ResetKnownHost, got %+v", retest)
	}
}

func TestHostProfileAdvancedFieldsPersistenceAndMigration(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "ssh_adv_migrate.db")
	// 模拟老版本 ssh_hosts 表（不含 connect_timeout_sec/term_type/forward_agent/env_vars 列）
	legacyDB, err := sql.Open("turso", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacyDB.Exec(`CREATE TABLE ssh_hosts (
		id TEXT PRIMARY KEY,
		folder_id TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL,
		host TEXT NOT NULL,
		port INTEGER NOT NULL DEFAULT 22,
		username TEXT NOT NULL DEFAULT 'root',
		auth_type TEXT NOT NULL DEFAULT 'password',
		password_enc TEXT NOT NULL DEFAULT '',
		key_path TEXT NOT NULL DEFAULT '',
		key_content_enc TEXT NOT NULL DEFAULT '',
		passphrase_enc TEXT NOT NULL DEFAULT '',
		jump_host_id TEXT NOT NULL DEFAULT '',
		proxy_type TEXT NOT NULL DEFAULT 'none',
		proxy_host TEXT NOT NULL DEFAULT '',
		proxy_port INTEGER NOT NULL DEFAULT 0,
		proxy_user TEXT NOT NULL DEFAULT '',
		proxy_pass_enc TEXT NOT NULL DEFAULT '',
		proxy_command TEXT NOT NULL DEFAULT '',
		keep_alive_sec INTEGER NOT NULL DEFAULT 30,
		startup_cmd TEXT NOT NULL DEFAULT '',
		follow_sftp INTEGER NOT NULL DEFAULT 1,
		tags_json TEXT NOT NULL DEFAULT '[]',
		notes TEXT NOT NULL DEFAULT '',
		os_family TEXT NOT NULL DEFAULT '',
		sort_order INTEGER NOT NULL DEFAULT 0,
		last_used_at INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0
	);`)
	if err != nil {
		t.Fatal(err)
	}
	_ = legacyDB.Close()

	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore migration failed: %v", err)
	}
	defer store.Close()

	saved, err := store.SaveHost(HostProfile{
		Name:              "adv-node",
		Host:              "10.0.8.8",
		Port:              2222,
		User:              "ops",
		AuthType:          AuthAgent,
		KeepAliveSec:      45,
		ConnectTimeoutSec: 25,
		TermType:          "screen-256color",
		ForwardAgent:      true,
		EnvVars:           "LANG=en_US.UTF-8;EDITOR=vim",
		FollowSFTP:        true,
	})
	if err != nil {
		t.Fatalf("SaveHost advanced failed: %v", err)
	}
	got, ok, err := store.GetHost(saved.ID)
	if err != nil || !ok {
		t.Fatalf("GetHost failed: ok=%v err=%v", ok, err)
	}
	if got.KeepAliveSec != 45 || got.ConnectTimeoutSec != 25 || got.TermType != "screen-256color" || !got.ForwardAgent || got.EnvVars != "LANG=en_US.UTF-8;EDITOR=vim" {
		t.Fatalf("advanced fields mismatch: %+v", got)
	}
	if got.EffectiveConnectTimeout() != 25*time.Second || got.EffectiveTermType() != "screen-256color" {
		t.Fatalf("unexpected effective getters: timeout=%v term=%q", got.EffectiveConnectTimeout(), got.EffectiveTermType())
	}
}

func TestMonitorZeroSleepDeltaAndGPUParsing(t *testing.T) {
	t.Parallel()
	t0 := time.Now().Add(-2 * time.Second)
	t1 := t0.Add(2 * time.Second)

	rawFirst := strings.Join([]string{
		"HOST=gpu-node-01",
		"HOME=/home/deploy",
		"KERNEL=Linux 6.8.0",
		"CORES=16",
		"---OSREL---",
		`PRETTY_NAME="Ubuntu 24.04.1 LTS"`,
		`ID=ubuntu`,
		`VERSION_ID="24.04"`,
		"---ENDOSREL---",
		"UPTIME=86400",
		"LOAD=1.60 1.20 1.00",
		"CPURAW=10000 7000",
		"MEM=65536 16384",
		"NET=1000000 500000",
		"DISK=/ 104857600 41943040 40%",
		"HASGPU=1",
		"GPU=NVIDIA H100 80GB HBM3, 38 %, 24000 MiB, 81559 MiB",
	}, "\n")

	s1 := RemoteStats{HostID: "h1", SampledAt: t0}
	parseRemoteStatsOutput(&s1, rawFirst)
	ApplyStatsDelta(&s1, nil)
	if s1.Hostname != "gpu-node-01" || s1.CPUCores != 16 || s1.GPUUtilPct != 38 || s1.GPUMemUsedMB != 24000 || s1.GPUMemTotalMB != 81559 {
		t.Fatalf("unexpected first sample stats: %+v", s1)
	}
	if s1.HasGPU == nil || !*s1.HasGPU {
		t.Fatalf("expected HasGPU=true")
	}
	if s1.CPUPercent <= 0 {
		t.Fatalf("expected positive estimated CPU on first sample, got %.2f", s1.CPUPercent)
	}

	// 第二次轻量采样仅含动态字段：本地差分计算精确 CPU=40.0%、Rx=2MB/s、Tx=500KB/s，并保留静态字段
	rawSecond := strings.Join([]string{
		"UPTIME=86402",
		"LOAD=2.00 1.50 1.10",
		"CPURAW=11000 7600",
		"MEM=65536 20480",
		"NET=5000000 1500000",
		"DISK=/ 104857600 42991616 41%",
		"GPU=NVIDIA H100 80GB HBM3, 62 %, 31000 MiB, 81559 MiB",
	}, "\n")

	s2 := RemoteStats{HostID: "h1", SampledAt: t1}
	parseRemoteStatsOutput(&s2, rawSecond)
	ApplyStatsDelta(&s2, &s1)

	if s2.Hostname != "gpu-node-01" || s2.OSPretty != "Ubuntu 24.04.1 LTS" || s2.CPUCores != 16 {
		t.Fatalf("expected static fields preserved from prev sample, got %+v", s2)
	}
	if s2.CPUPercent < 39.9 || s2.CPUPercent > 40.1 {
		t.Fatalf("expected exact delta CPU 40.0%%, got %.2f%%", s2.CPUPercent)
	}
	if s2.NetRxBPS != 2000000 || s2.NetTxBPS != 500000 {
		t.Fatalf("expected NetRx=2000000 NetTx=500000, got rx=%d tx=%d", s2.NetRxBPS, s2.NetTxBPS)
	}
	if s2.GPUUtilPct != 62 || s2.DiskPercent != 41 {
		t.Fatalf("expected updated GPU=62%% and Disk=41%%, got gpu=%d disk=%d", s2.GPUUtilPct, s2.DiskPercent)
	}
}

func TestKeyVaultGenerateImportEncryptionAndHostRoundTrip(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "ssh_pro_vault.db")
	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore failed: %v", err)
	}
	defer store.Close()

	// 1. 纯 Go 生成 Ed25519 与带口令 RSA-3072 密钥对
	edKey, err := GenerateSSHKeyPair("prod-ed25519", "ed25519", "")
	if err != nil {
		t.Fatalf("GenerateSSHKeyPair ed25519 failed: %v", err)
	}
	if !strings.HasPrefix(edKey.Fingerprint, "SHA256:") || !strings.HasPrefix(edKey.PublicKey, "ssh-ed25519 ") {
		t.Fatalf("unexpected ed25519 key output: fp=%q pub=%q", edKey.Fingerprint, edKey.PublicKey)
	}
	rsaKey, err := GenerateSSHKeyPair("legacy-rsa", "rsa", "RsaPass#2026")
	if err != nil {
		t.Fatalf("GenerateSSHKeyPair rsa failed: %v", err)
	}
	if rsaKey.KeyType != "rsa" || !strings.HasPrefix(rsaKey.PublicKey, "ssh-rsa ") {
		t.Fatalf("unexpected rsa key output: type=%q pub=%q", rsaKey.KeyType, rsaKey.PublicKey)
	}

	// 验证 PEM 导入解析回环（指纹一致）
	reParsed, err := ParseImportedSSHKey("reimport-rsa", rsaKey.PrivateKey, "RsaPass#2026")
	if err != nil {
		t.Fatalf("ParseImportedSSHKey failed: %v", err)
	}
	if reParsed.Fingerprint != rsaKey.Fingerprint {
		t.Fatalf("fingerprint mismatch after re-import: %q vs %q", reParsed.Fingerprint, rsaKey.Fingerprint)
	}

	// 2. 落库并核验 SQLite 原始表无明文私钥/口令/TOTP 密钥
	savedKey, err := store.SaveKey(rsaKey)
	if err != nil {
		t.Fatalf("SaveKey failed: %v", err)
	}
	savedHost, err := store.SaveHost(HostProfile{
		Name:        "prod-h100-vault",
		Host:        "10.88.0.10",
		Port:        22,
		User:        "deploy",
		AuthType:    AuthKey,
		KeyID:       savedKey.ID,
		TOTPSecret:  "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
		EnvTier:     "prod",
		TmuxSession: "gpu-main",
	})
	if err != nil {
		t.Fatalf("SaveHost with pro fields failed: %v", err)
	}

	rawDB, err := sql.Open("turso", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite failed: %v", err)
	}
	defer rawDB.Close()

	var rawPrivEnc, rawPhraseEnc string
	if err := rawDB.QueryRow(`SELECT private_key_enc, passphrase_enc FROM ssh_keys WHERE id = ?`, savedKey.ID).Scan(&rawPrivEnc, &rawPhraseEnc); err != nil {
		t.Fatalf("query ssh_keys raw failed: %v", err)
	}
	if strings.Contains(rawPrivEnc, "BEGIN OPENSSH PRIVATE KEY") || strings.Contains(rawPhraseEnc, "RsaPass#2026") {
		t.Fatalf("plaintext key material leaked in ssh_keys table")
	}

	var rawTOTPEnc string
	if err := rawDB.QueryRow(`SELECT totp_secret_enc FROM ssh_hosts WHERE id = ?`, savedHost.ID).Scan(&rawTOTPEnc); err != nil {
		t.Fatalf("query ssh_hosts totp raw failed: %v", err)
	}
	if strings.Contains(rawTOTPEnc, "GEZDGNBV") || rawTOTPEnc == "" {
		t.Fatalf("expected encrypted totp_secret_enc without plaintext, got %q", rawTOTPEnc)
	}

	gotHost, ok, err := store.GetHost(savedHost.ID)
	if err != nil || !ok {
		t.Fatalf("GetHost failed: ok=%v err=%v", ok, err)
	}
	if gotHost.KeyID != savedKey.ID || gotHost.TOTPSecret != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" || gotHost.EnvTier != "prod" || gotHost.TmuxSession != "gpu-main" {
		t.Fatalf("pro host fields mismatch after round-trip: %+v", gotHost)
	}

	gotKey, ok, err := store.GetKey(savedKey.ID)
	if err != nil || !ok || gotKey.PrivateKey != rsaKey.PrivateKey || gotKey.Passphrase != "RsaPass#2026" {
		t.Fatalf("GetKey decrypt mismatch: ok=%v err=%v", ok, err)
	}

	// 3. 验证跨主机命令历史写入与清理
	if err := store.RecordCommandHistory(savedHost.ID, savedHost.Name, "nvidia-smi --query-gpu=utilization.gpu"); err != nil {
		t.Fatalf("RecordCommandHistory failed: %v", err)
	}
	if err := store.RecordCommandHistory(savedHost.ID, savedHost.Name, "nvidia-smi --query-gpu=utilization.gpu"); err != nil {
		t.Fatalf("RecordCommandHistory repeat failed: %v", err)
	}
	hist, err := store.ListCommandHistory(20)
	if err != nil || len(hist) != 1 || hist[0].UsedCount < 2 {
		t.Fatalf("expected deduplicated history entry with UsedCount>=2, got %+v err=%v", hist, err)
	}
	if err := store.ClearCommandHistory(); err != nil {
		t.Fatalf("ClearCommandHistory failed: %v", err)
	}
	histAfter, _ := store.ListCommandHistory(20)
	if len(histAfter) != 0 {
		t.Fatalf("expected empty history after clear, got %d", len(histAfter))
	}
}

func TestTOTPAndPool2FAAndUnknownHostKeyConfirm(t *testing.T) {
	t.Parallel()
	// 1. 验证 RFC 6238 官方测试向量（Secret="12345678901234567890" -> Base32 "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"）
	uri := "otpauth://totp/AgentDeck:prod?secret=gezd-gnbv-gy3t-qojq-gezd-gnbv-gy3t-qojq&issuer=AgentDeck"
	norm := NormalizeTOTPSecret(uri)
	if norm != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" {
		t.Fatalf("NormalizeTOTPSecret mismatch: got %q", norm)
	}
	code1, _, err := GenerateTOTPCode(uri, time.Unix(59, 0))
	if err != nil || code1 != "287082" {
		t.Fatalf("RFC 6238 vector t=59 mismatch: got %q err=%v (want 287082)", code1, err)
	}
	code2, _, err := GenerateTOTPCode(norm, time.Unix(1111111109, 0))
	if err != nil || code2 != "081804" {
		t.Fatalf("RFC 6238 vector t=1111111109 mismatch: got %q err=%v (want 081804)", code2, err)
	}

	if !IsOTPChallengePrompt("Verification code: ") || IsOTPChallengePrompt("Password: ") {
		t.Fatalf("IsOTPChallengePrompt classification mismatch")
	}
	if !IsPasswordChallengePrompt("Password: ") || IsPasswordChallengePrompt("Authenticator OTP code:") {
		t.Fatalf("IsPasswordChallengePrompt classification mismatch")
	}

	// 2. 启动带 Keyboard-Interactive 2FA 挑战的本地 SSH 服务器
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	totpSecret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	cfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(conn ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			ans, err := client("tester", "2FA Required", []string{"Verification code: "}, []bool{true})
			if err != nil || len(ans) != 1 {
				return nil, io.EOF
			}
			now := time.Now()
			expectedNow, _, _ := GenerateTOTPCode(totpSecret, now)
			expectedPrev, _, _ := GenerateTOTPCode(totpSecret, now.Add(-30*time.Second))
			if ans[0] == expectedNow || ans[0] == expectedPrev || ans[0] == "MANUAL-999888" {
				return &ssh.Permissions{}, nil
			}
			return nil, io.EOF
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go handleTestSSHConn(c, cfg)
		}
	}()
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := 0
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}

	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	profAuto, err := store.SaveHost(HostProfile{
		Name:       "2fa-auto-host",
		Host:       host,
		Port:       port,
		User:       "tester",
		AuthType:   AuthPassword,
		Password:   "unused-pass",
		TOTPSecret: totpSecret,
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	// 2a. 开启未知主机指纹确认且用户拒绝 -> 必须阻断连接
	confirmCalled := 0
	pool.SetHostKeyConfirmHandler(true, func(ctx context.Context, req HostKeyConfirmRequest) (bool, error) {
		confirmCalled++
		return false, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := pool.Acquire(ctx, profAuto); err == nil {
		t.Fatalf("expected unknown host key rejection to fail Acquire")
	}
	if confirmCalled == 0 {
		t.Fatalf("expected hostKeyConfirmFn to be invoked for unknown host key")
	}

	// 2b. 用户信任指纹 -> 自动填充 TOTP 动态码完成 2FA 握手
	pool.SetHostKeyConfirmHandler(true, func(ctx context.Context, req HostKeyConfirmRequest) (bool, error) {
		return true, nil
	})
	lease1, err := pool.Acquire(ctx, profAuto)
	if err != nil {
		t.Fatalf("expected auto-TOTP 2FA Acquire to succeed, got %v", err)
	}
	pool.Release(profAuto.ID, true)
	_ = lease1

	// 2c. 未配置 TOTP 密钥的主机 -> 触发交互式 2FA 弹窗回调并成功登录
	profManual, err := store.SaveHost(HostProfile{
		Name:     "2fa-manual-host",
		Host:     host,
		Port:     port,
		User:     "tester",
		AuthType: AuthPassword,
		Password: "unused-pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	challengeCalled := 0
	pool.SetChallengeHandler(func(ctx context.Context, req AuthChallengeRequest) ([]string, error) {
		challengeCalled++
		return []string{"MANUAL-999888"}, nil
	})
	if _, err := pool.Acquire(ctx, profManual); err != nil {
		t.Fatalf("expected manual interactive 2FA Acquire to succeed, got %v", err)
	}
	if challengeCalled == 0 {
		t.Fatalf("expected challengeFn to be called for manual 2FA host")
	}
	pool.Release(profManual.ID, true)
}

func TestDangerCommandDetectionAndParameterizedSnippets(t *testing.T) {
	t.Parallel()
	dangerous := []string{
		"rm -rf /",
		"sudo rm -rf /*",
		"mkfs.ext4 /dev/sdb1",
		"dd if=/dev/zero of=/dev/sda bs=1M",
		"psql -c 'DROP TABLE orders;'",
		"kubectl delete ns production",
		"sudo reboot",
		"iptables -F",
		"chmod -R 777 /",
	}
	for _, cmd := range dangerous {
		if m, hit := DetectDangerousCommand(cmd); !hit || m.RuleID == "" {
			t.Fatalf("expected dangerous command to trigger guard: %q", cmd)
		}
	}

	safe := []string{
		"ls -la /var/log",
		"rm -rf ./build_cache",
		"git status",
		"docker logs --tail=200 vllm-h100",
		"# rm -rf /",
		"",
	}
	for _, cmd := range safe {
		if m, hit := DetectDangerousCommand(cmd); hit {
			t.Fatalf("safe command falsely flagged by rule %q: %q", m.RuleID, cmd)
		}
	}

	tmpl := "docker logs -f --tail={{lines:200}} {{container:vllm-h100}} # {{container:ignored}}"
	params := ParseSnippetParams(tmpl)
	if len(params) != 2 || params[0].Name != "lines" || params[0].DefaultValue != "200" || params[1].Name != "container" || params[1].DefaultValue != "vllm-h100" {
		t.Fatalf("ParseSnippetParams mismatch: %+v", params)
	}
	renderedDefault := RenderSnippetTemplate(tmpl, nil)
	if renderedDefault != "docker logs -f --tail=200 vllm-h100 # ignored" {
		t.Fatalf("RenderSnippetTemplate default mismatch: %q", renderedDefault)
	}
	renderedCustom := RenderSnippetTemplate(tmpl, map[string]string{"lines": "500", "container": "api-gw"})
	if renderedCustom != "docker logs -f --tail=500 api-gw # api-gw" {
		t.Fatalf("RenderSnippetTemplate custom mismatch: %q", renderedCustom)
	}
}

func TestRemoteInspectOutputParsing(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		"---PROCS---",
		"1420 deploy 92.4 18.2 12582912 python3 -m vllm.entrypoints.openai.api_server --port 8000",
		"881 root 11.5 2.1 524288 /usr/bin/dockerd -H fd://",
		"---PORTS---",
		`LISTEN 0 4096 0.0.0.0:8000 0.0.0.0:* users:(("python3",pid=1420,fd=14))`,
		`LISTEN 0 4096 [::]:5432 [::]:* users:(("postgres",pid=612,fd=7))`,
		`tcp 0 0 127.0.0.1:6379 0.0.0.0:* LISTEN 901/redis-server`,
		"---DOCKER---",
		"__DOCKER_OK__",
		"a1b2c3d4e5f6|vllm-h100|vllm/vllm-openai:v0.6.4|running|Up 6 days|0.0.0.0:8000->8000/tcp",
		"f6e5d4c3b2a1|metrics-job|prom/node-exporter:latest|exited|Exited (0) 2 hours ago|",
		"---DISKS---",
		"/dev/nvme0n1p1|/|524288000|214958080|41%",
		"/dev/nvme1n1|/data/models|2147483648|1331439861|62%",
		"---GPUS---",
		"0, NVIDIA H100 80GB HBM3, 74, 61200, 81559, 64",
		"1, NVIDIA H100 80GB HBM3, 48, 42100, 81559, 58",
	}, "\n")

	var snap RemoteInspectSnapshot
	ParseRemoteInspectOutput(&snap, raw)

	if len(snap.Processes) != 2 || snap.Processes[0].PID != 1420 || snap.Processes[0].CPUPct < 92.0 {
		t.Fatalf("unexpected Processes parsed: %+v", snap.Processes)
	}
	if len(snap.Ports) != 3 || snap.Ports[0].Port != 8000 || snap.Ports[0].ProcessName != "python3" || snap.Ports[1].Port != 5432 || snap.Ports[2].Port != 6379 {
		t.Fatalf("unexpected Ports parsed: %+v", snap.Ports)
	}
	if !snap.HasDocker || len(snap.Containers) != 2 || snap.Containers[0].Name != "vllm-h100" || snap.Containers[1].State != "exited" {
		t.Fatalf("unexpected Containers parsed: hasDocker=%v list=%+v", snap.HasDocker, snap.Containers)
	}
	if len(snap.Disks) != 2 || snap.Disks[1].Mount != "/data/models" || snap.Disks[1].UsedPct != 62 {
		t.Fatalf("unexpected Disks parsed: %+v", snap.Disks)
	}
	if len(snap.GPUs) != 2 || snap.GPUs[0].UtilPct != 74 || snap.GPUs[1].TempC != 58 {
		t.Fatalf("unexpected GPUs parsed: %+v", snap.GPUs)
	}
}

func TestDangerCommandMultilineAndCommentBypass(t *testing.T) {
	t.Parallel()
	cases := []string{
		"echo ready\nreboot",
		"# maintenance\nrm -rf /",
		"# step 1\r\necho ok\r\nsudo rm -rf /*",
		"rm -rf \\\n /",
		"DROP\nTABLE orders;",
	}
	for _, cmd := range cases {
		if m, hit := DetectDangerousCommand(cmd); !hit || m.RuleID == "" {
			t.Fatalf("expected multiline dangerous command to be caught: %q", cmd)
		}
	}
}

func TestProbeHonorsUnknownHostKeyConfirmAndFailsClosedOnDBError(t *testing.T) {
	t.Parallel()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	var passwordChecks atomic.Int32
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			passwordChecks.Add(1)
			if string(pass) == "probe-pass" {
				return &ssh.Permissions{}, nil
			}
			return nil, io.EOF
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go handleTestSSHConn(c, cfg)
		}
	}()
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := 0
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}

	dbPath := filepath.Join(t.TempDir(), "probe_hk.db")
	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	prof := HostProfile{
		ID:       "h-probe",
		Name:     "probe-host",
		Host:     host,
		Port:     port,
		User:     "tester",
		AuthType: AuthPassword,
		Password: "probe-pass",
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	// 1. 开启未知主机指纹确认且处理器拒绝 -> TestConnection 必须在 hostkey 阶段拦截且绝不发送密码凭据 (#5)
	var confirmCalls atomic.Int32
	pool.SetHostKeyConfirmHandler(true, func(ctx context.Context, req HostKeyConfirmRequest) (bool, error) {
		confirmCalls.Add(1)
		return false, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	res := pool.TestConnection(ctx, prof, false)
	if res.OK || res.Stage != "hostkey" || confirmCalls.Load() != 1 {
		t.Fatalf("expected TestConnection rejected at hostkey stage with 1 confirm call, got res=%+v calls=%d", res, confirmCalls.Load())
	}
	if passwordChecks.Load() != 0 {
		t.Fatalf("expected ZERO auth credentials sent when unknown host key is rejected, got %d", passwordChecks.Load())
	}

	// 2. 用户放行后 TestConnection 通过，且保持只读不污染 known_hosts
	pool.SetHostKeyConfirmHandler(true, func(ctx context.Context, req HostKeyConfirmRequest) (bool, error) {
		return true, nil
	})
	resOK := pool.TestConnection(ctx, prof, false)
	if !resOK.OK || resOK.HostKeyStatus != "new" {
		t.Fatalf("expected TestConnection OK after user approval, got %+v", resOK)
	}
	if _, found, _ := store.GetKnownHost(net.JoinHostPort(host, portStr)); found {
		t.Fatalf("TestConnection should remain read-only and not persist known_hosts")
	}

	// 3. 破坏 ssh_known_hosts 表模拟数据库读取错误 -> Pool.Acquire 与 TestConnection 均必须 fail-closed (#6)
	if _, err := store.db.Exec(`DROP TABLE ssh_known_hosts`); err != nil {
		t.Fatal(err)
	}
	pool.SetHostKeyConfirmHandler(false, nil)
	if _, err := pool.Acquire(ctx, prof); err == nil {
		t.Fatalf("expected Pool.Acquire to fail-closed when known_hosts DB query fails")
	}
	resDBErr := pool.TestConnection(ctx, prof, false)
	if resDBErr.OK || resDBErr.Stage != "hostkey" {
		t.Fatalf("expected TestConnection to fail-closed on known_hosts DB error, got %+v", resDBErr)
	}
}

func TestEncryptedBackupAndOverwritePreserveKeysAndProFields(t *testing.T) {
	t.Parallel()
	storeA, err := OpenStore(filepath.Join(t.TempDir(), "vault_a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer storeA.Close()

	genKey, err := GenerateSSHKeyPair("prod-ed-vault", "ed25519", "VaultKeyPass!9")
	if err != nil {
		t.Fatal(err)
	}
	savedKey, err := storeA.SaveKey(genKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = storeA.SaveHost(HostProfile{
		Name:              "prod-h100-full",
		Host:              "10.88.1.50",
		Port:              2222,
		User:              "deploy",
		AuthType:          AuthKey,
		KeyID:             savedKey.ID,
		TOTPSecret:        "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
		EnvTier:           "prod",
		TmuxSession:       "train-main",
		KeepAliveSec:      45,
		ConnectTimeoutSec: 25,
		TermType:          "screen-256color",
		ForwardAgent:      true,
		EnvVars:           "LANG=en_US.UTF-8;EDITOR=vim",
		FollowSFTP:        true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 导出加密备份包并导入全新空库 StoreB -> 完整恢复托管密钥与全部安全/高级字段 (#7)
	exp, err := ExportFromStore(storeA, ExportOptions{
		Format:     ExportFormatAgentDeckEncrypted,
		Passphrase: "MigratePass#2026",
	})
	if err != nil || exp.KeyCount != 1 {
		t.Fatalf("ExportFromStore encrypted failed: err=%v exp=%+v", err, exp)
	}

	storeB, err := OpenStore(filepath.Join(t.TempDir(), "vault_b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer storeB.Close()

	prev, err := ParseUniversalImport(nil, exp.Content, "backup.json", ImportFormatAuto, "MigratePass#2026")
	if err != nil || len(prev.Keys) != 1 || len(prev.Items) != 1 {
		t.Fatalf("ParseUniversalImport backup failed: err=%v keys=%d items=%d", err, len(prev.Keys), len(prev.Items))
	}
	impRes, err := ApplyImportPreview(storeB, prev, DuplicateSkip)
	if err != nil || impRes.KeysImported != 1 || impRes.HostsImported != 1 {
		t.Fatalf("ApplyImportPreview failed: err=%v res=%+v", err, impRes)
	}
	keysB, err := storeB.ListKeys()
	if err != nil || len(keysB) != 1 || keysB[0].Fingerprint != savedKey.Fingerprint {
		t.Fatalf("restored keys mismatch: %+v err=%v", keysB, err)
	}
	gotKeyB, ok, _ := storeB.GetKey(keysB[0].ID)
	if !ok || gotKeyB.PrivateKey != genKey.PrivateKey || gotKeyB.Passphrase != "VaultKeyPass!9" {
		t.Fatalf("restored private key / passphrase mismatch")
	}
	hostsB, _ := storeB.ListHosts()
	if len(hostsB) != 1 {
		t.Fatalf("expected 1 host in storeB, got %d", len(hostsB))
	}
	hb := hostsB[0]
	if hb.KeyID != keysB[0].ID || hb.TOTPSecret != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" ||
		hb.EnvTier != "prod" || hb.TmuxSession != "train-main" ||
		hb.KeepAliveSec != 45 || hb.ConnectTimeoutSec != 25 ||
		hb.TermType != "screen-256color" || !hb.ForwardAgent || hb.EnvVars != "LANG=en_US.UTF-8;EDITOR=vim" {
		t.Fatalf("restored host missing pro/security fields: %+v", hb)
	}

	// 2. 用不含凭据的 URI 执行覆盖导入 -> 原 KeyID / TOTPSecret / EnvTier / TmuxSession / 高级配置绝不能被清空 (#8)
	uriPrev, err := ParseUniversalImport(hostsB, "ssh://deploy@10.88.1.50:2222#prod-h100-full\n", "paste", ImportFormatLines, "")
	if err != nil {
		t.Fatalf("ParseUniversalImport URI failed: %v", err)
	}
	if _, err := ApplyImportPreview(storeB, uriPrev, DuplicateOverwrite); err != nil {
		t.Fatalf("ApplyImportPreview overwrite failed: %v", err)
	}
	afterHosts, _ := storeB.ListHosts()
	ah := afterHosts[0]
	if ah.KeyID != keysB[0].ID || ah.TOTPSecret != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" ||
		ah.AuthType != AuthKey || ah.EnvTier != "prod" || ah.TmuxSession != "train-main" ||
		ah.KeepAliveSec != 45 || ah.ConnectTimeoutSec != 25 || ah.TermType != "screen-256color" || !ah.ForwardAgent {
		t.Fatalf("overwrite import wiped existing KeyID/TOTP/security fields: %+v", ah)
	}
}

func TestKeepaliveBlackholeTimeoutAndContextCancelAndManagedKeyPassphrase(t *testing.T) {
	t.Parallel()
	// 1. 构造支持托管公钥认证、黑洞心跳（丢弃 keepalive 不回包）及卡住 exec 的本地 SSH 服务器
	genKey, err := GenerateSSHKeyPair("unencrypted-vault-key", "ed25519", "")
	if err != nil {
		t.Fatal(err)
	}
	pubAllowed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(genKey.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}

	var dropKeepalive atomic.Bool
	var lastDeployCmd atomic.Value
	hangDone := make(chan struct{})
	defer close(hangDone)
	srvCfg := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if string(key.Marshal()) == string(pubAllowed.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, io.EOF
		},
	}
	srvCfg.AddHostKey(hostSigner)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			raw, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sConn, chans, reqs, herr := ssh.NewServerConn(c, srvCfg)
				if herr != nil {
					return
				}
				defer sConn.Close()
				go func() {
					for req := range reqs {
						if req.Type == "keepalive@openssh.com" && dropKeepalive.Load() {
							// 故意不回复，模拟网络黑洞
							continue
						}
						if req.WantReply {
							_ = req.Reply(true, nil)
						}
					}
				}()
				for newCh := range chans {
					ch, rch, err := newCh.Accept()
					if err != nil {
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
								if strings.Contains(payload.Cmd, "authorized_keys") {
									lastDeployCmd.Store(payload.Cmd)
								}
								if strings.Contains(payload.Cmd, "docker ") || strings.Contains(payload.Cmd, "kill ") || strings.Contains(payload.Cmd, "authorized_keys") {
									// 模拟远端命令永久卡死，直到测试结束或客户端超时关闭通道
									<-hangDone
									return
								}
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
								return
							}
						}
					}()
				}
			}(raw)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := 0
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}

	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	savedKey, err := store.SaveKey(genKey)
	if err != nil {
		t.Fatal(err)
	}

	// #17：主机曾有旧本地私钥口令，切换为无口令托管密钥后必须忽略旧 Passphrase 成功登录
	prof, err := store.SaveHost(HostProfile{
		Name:         "vault-auth-host",
		Host:         host,
		Port:         port,
		User:         "deploy",
		AuthType:     AuthKey,
		KeyID:        savedKey.ID,
		Passphrase:   "stale-old-local-passphrase",
		KeepAliveSec: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	lease, err := pool.Acquire(ctx, prof)
	if err != nil {
		t.Fatalf("expected managed vault key auth to ignore stale host passphrase (#17), got err=%v", err)
	}

	// #16：DockerContainerAction / KillRemoteProcess / DeployPublicKey 在 ctx 取消时必须立刻退出，绝不卡死
	c1, cancel1 := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel1()
	t0 := time.Now()
	if err := DockerContainerAction(c1, lease, "stuck-ctr", "restart"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DockerContainerAction deadline exceeded, got %v", err)
	}
	if time.Since(t0) > time.Second {
		t.Fatalf("DockerContainerAction blocked past context deadline: %v", time.Since(t0))
	}

	c2, cancel2 := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel2()
	if err := KillRemoteProcess(c2, lease, 9999, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected KillRemoteProcess deadline exceeded, got %v", err)
	}

	c3, cancel3 := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel3()
	if _, err := DeployPublicKey(c3, lease, genKey.PublicKey); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeployPublicKey deadline exceeded, got %v", err)
	}

	// #18：核验公钥部署脚本已包含 authorized_keys 末尾缺失换行检测补齐逻辑
	cmdStr, _ := lastDeployCmd.Load().(string)
	if !strings.Contains(cmdStr, `tail -c 1 "$AUTH" | wc -l`) {
		t.Fatalf("expected DeployPublicKey script to guard missing trailing newline (#18), got %q", cmdStr)
	}

	// #13：开启心跳黑洞模式 -> 1s 间隔 × 3 次单次超时后必须自动驱逐关闭租约
	dropKeepalive.Store(true)
	evictDeadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(evictDeadline) {
		if lease.IsClosed() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("expected keepalive per-request timeout to evict blackholed lease (#13)")
}
