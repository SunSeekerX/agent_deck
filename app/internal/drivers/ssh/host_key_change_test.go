package sshcore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type rotatableTestSSHServer struct {
	mu       sync.RWMutex
	signer   ssh.Signer
	password string
	ln       net.Listener
	done     chan struct{}
}

func startRotatableKeySSHServer(t *testing.T, password string) (*rotatableTestSSHServer, string, int) {
	t.Helper()
	srv := &rotatableTestSSHServer{
		password: password,
		done:     make(chan struct{}),
	}
	srv.RotateKey(t)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv.ln = ln

	go func() {
		defer close(srv.done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			srv.mu.RLock()
			signer := srv.signer
			srv.mu.RUnlock()
			cfg := &ssh.ServerConfig{
				PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
					if string(pass) == srv.password {
						return &ssh.Permissions{}, nil
					}
					return nil, io.EOF
				},
			}
			cfg.AddHostKey(signer)
			go handleTestSSHConn(conn, cfg)
		}
	}()

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		<-srv.done
	})
	return srv, host, port
}

func (s *rotatableTestSSHServer) RotateKey(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.signer = signer
	s.mu.Unlock()
	return ssh.FingerprintSHA256(signer.PublicKey())
}

func (s *rotatableTestSSHServer) Fingerprint() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return ssh.FingerprintSHA256(s.signer.PublicKey())
}

func TestHostKeyChangeInteractiveConfirmAndNonInteractiveFailClosed(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	srv, host, port := startRotatableKeySSHServer(t, "pass-123")
	oldFP := srv.Fingerprint()
	addr := net.JoinHostPort(host, strconv.Itoa(port))

	prof, err := store.SaveHost(HostProfile{
		Name:        "reinstalled-box",
		Host:        host,
		Port:        port,
		User:        "root",
		AuthType:    AuthPassword,
		Password:    "pass-123",
		KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	// 1. 首次连接（未开启首次确认开关）静默记录旧指纹
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := pool.Acquire(ctx, prof); err != nil {
		t.Fatalf("initial Acquire failed: %v", err)
	}
	pool.Release(prof.ID, true)

	// 2. 服务端重装更换公钥；即便 confirmUnknownHost=false，指纹变更也必须弹窗确认
	newFP := srv.RotateKey(t)
	if newFP == oldFP {
		t.Fatal("expected rotated host key fingerprint to differ")
	}

	var gotReq HostKeyConfirmRequest
	confirmCalls := 0
	pool.SetHostKeyConfirmHandler(false, func(_ context.Context, req HostKeyConfirmRequest) (bool, error) {
		confirmCalls++
		gotReq = req
		return false, nil
	})

	// 2a. 用户拒绝新指纹 -> 返回结构化 HostKeyChangedError 且不篡改已保存旧指纹
	if _, err := pool.Acquire(ctx, prof); err == nil {
		t.Fatal("expected Acquire to fail when user rejects changed host key")
	} else {
		if !IsHostKeyChangedError(err) {
			t.Fatalf("expected IsHostKeyChangedError=true, got %v", err)
		}
		hkErr, ok := AsHostKeyChangedError(err)
		if !ok || hkErr.HostAddr != addr || hkErr.OldFingerprint != oldFP || hkErr.NewFingerprint != newFP || hkErr.IsJumpHost {
			t.Fatalf("unexpected HostKeyChangedError: %+v", hkErr)
		}
	}
	if confirmCalls != 1 || !gotReq.Changed || gotReq.OldFingerprint != oldFP || gotReq.Fingerprint != newFP || gotReq.HostAddr != addr || gotReq.IsJumpHost {
		t.Fatalf("unexpected confirm request: calls=%d req=%+v", confirmCalls, gotReq)
	}
	saved, found, err := store.GetKnownHost(addr)
	if err != nil || !found || saved.Fingerprint != oldFP {
		t.Fatalf("rejected host key change must keep old fingerprint; found=%v fp=%q err=%v", found, saved.Fingerprint, err)
	}

	// 2b. 非交互上下文（如后台自动重连 / 批量运维）绝对禁止弹窗，必须静默 fail-closed
	bgCtx, bgCancel := context.WithTimeout(WithInteractiveAuth(context.Background(), false), 8*time.Second)
	defer bgCancel()
	prevCalls := confirmCalls
	if _, err := pool.Acquire(bgCtx, prof); !IsHostKeyChangedError(err) {
		t.Fatalf("expected non-interactive Acquire to fail with HostKeyChangedError, got %v", err)
	}
	if confirmCalls != prevCalls {
		t.Fatalf("non-interactive Acquire must never invoke hostKeyConfirmFn (before=%d after=%d)", prevCalls, confirmCalls)
	}

	// 2c. 用户同意信任新指纹 -> 原子覆盖数据库并一步建连成功，无需二次重连
	pool.SetHostKeyConfirmHandler(false, func(_ context.Context, req HostKeyConfirmRequest) (bool, error) {
		confirmCalls++
		gotReq = req
		return true, nil
	})
	if _, err := pool.Acquire(ctx, prof); err != nil {
		t.Fatalf("expected Acquire to succeed immediately after approving new host key, got %v", err)
	}
	pool.Release(prof.ID, true)

	saved, found, err = store.GetKnownHost(addr)
	if err != nil || !found || saved.Fingerprint != newFP {
		t.Fatalf("approved host key must persist new fingerprint %q; got found=%v fp=%q err=%v", newFP, found, saved.Fingerprint, err)
	}

	// 2d. 再次连接不再弹窗且直接成功
	callsBeforeReopen := confirmCalls
	if _, err := pool.Acquire(ctx, prof); err != nil {
		t.Fatalf("subsequent Acquire failed after fingerprint update: %v", err)
	}
	if confirmCalls != callsBeforeReopen {
		t.Fatalf("expected no confirm prompt once new fingerprint is trusted, got extra calls %d", confirmCalls-callsBeforeReopen)
	}
	pool.Release(prof.ID, true)
}

func TestJumpHostKeyChangeSetsJumpHostFlag(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	jumpSrv, jumpHost, jumpPort := startRotatableKeySSHServer(t, "jump-pass")
	_, targetHost, targetPort := startRotatableKeySSHServer(t, "target-pass")

	jumpProf, err := store.SaveHost(HostProfile{
		Name:         "bastion",
		Host:         jumpHost,
		Port:         jumpPort,
		User:         "jump",
		AuthType:     AuthPassword,
		Password:     "jump-pass",
		KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	targetProf, err := store.SaveHost(HostProfile{
		Name:         "app-node",
		Host:         targetHost,
		Port:         targetPort,
		User:         "app",
		AuthType:     AuthPassword,
		Password:     "target-pass",
		JumpHostID:   jumpProf.ID,
		KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := pool.Acquire(ctx, targetProf); err != nil {
		t.Fatalf("initial jump Acquire failed: %v", err)
	}
	pool.Release(targetProf.ID, true)

	// 轮换跳板机公钥
	newJumpFP := jumpSrv.RotateKey(t)
	var seenReq HostKeyConfirmRequest
	pool.SetHostKeyConfirmHandler(false, func(_ context.Context, req HostKeyConfirmRequest) (bool, error) {
		seenReq = req
		return false, nil
	})
	_, err = pool.Acquire(ctx, targetProf)
	if !IsHostKeyChangedError(err) {
		t.Fatalf("expected jump host key change to unwrap to HostKeyChangedError, got %v", err)
	}
	hkErr, ok := AsHostKeyChangedError(err)
	if !ok || !hkErr.IsJumpHost || hkErr.NewFingerprint != newJumpFP {
		t.Fatalf("expected IsJumpHost=true and newJumpFP=%q, got %+v", newJumpFP, hkErr)
	}
	if !seenReq.Changed || !seenReq.IsJumpHost || seenReq.Fingerprint != newJumpFP {
		t.Fatalf("expected jump host confirm request flag, got %+v", seenReq)
	}

	// 同意跳板机新指纹后直接打通整条跳板链路
	pool.SetHostKeyConfirmHandler(false, func(_ context.Context, req HostKeyConfirmRequest) (bool, error) {
		return true, nil
	})
	if _, err := pool.Acquire(ctx, targetProf); err != nil {
		t.Fatalf("expected jump chain Acquire to succeed after approving jump host key, got %v", err)
	}
	pool.Release(targetProf.ID, true)
}

func TestStoreListAndDeleteKnownHosts(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.SaveKnownHost(KnownHostEntry{
		HostAddr:    "10.0.0.1:22",
		KeyType:     "ssh-ed25519",
		Fingerprint: "SHA256:FIRST_FP",
		PublicKey:   "ssh-ed25519 AAA1",
		AddedAt:     1000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveKnownHost(KnownHostEntry{
		HostAddr:    "10.0.0.2:2222",
		KeyType:     "ecdsa-sha2-nistp256",
		Fingerprint: "SHA256:SECOND_FP",
		PublicKey:   "ecdsa-sha2-nistp256 AAA2",
		AddedAt:     2000,
	}); err != nil {
		t.Fatal(err)
	}

	pool := NewPool(store)
	list, err := pool.ListKnownHosts()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].HostAddr != "10.0.0.2:2222" || list[1].HostAddr != "10.0.0.1:22" {
		t.Fatalf("unexpected ListKnownHosts order/content: %+v", list)
	}

	if err := pool.DeleteKnownHostAddr("10.0.0.2:2222"); err != nil {
		t.Fatal(err)
	}
	after, err := pool.ListKnownHosts()
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 1 || after[0].HostAddr != "10.0.0.1:22" {
		t.Fatalf("unexpected ListKnownHosts after delete: %+v", after)
	}
}

func TestHostKeyChangeConcurrentCASPreventsStaleOverwrite(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	srv, host, port := startRotatableKeySSHServer(t, "cas-pass")
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	prof, err := store.SaveHost(HostProfile{
		Name:         "cas-box",
		Host:         host,
		Port:         port,
		User:         "root",
		AuthType:     AuthPassword,
		Password:     "cas-pass",
		KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	var hookMu sync.Mutex
	var hookAddrs []string
	pool.SetKnownHostChangedHook(func(changedAddr string) {
		hookMu.Lock()
		hookAddrs = append(hookAddrs, changedAddr)
		hookMu.Unlock()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := pool.Acquire(ctx, prof); err != nil {
		t.Fatalf("initial Acquire failed: %v", err)
	}
	pool.Release(prof.ID, true)

	// 换为指纹 B，发起第一个待确认握手并阻塞在确认回调中
	fpB := srv.RotateKey(t)
	inConfirmB := make(chan struct{})
	releaseB := make(chan struct{})
	inConfirmC := make(chan struct{})
	releaseC := make(chan struct{})

	var callMu sync.Mutex
	callIdx := 0
	pool.SetHostKeyConfirmHandler(false, func(_ context.Context, req HostKeyConfirmRequest) (bool, error) {
		callMu.Lock()
		idx := callIdx
		callIdx++
		callMu.Unlock()
		if idx == 0 {
			close(inConfirmB)
			<-releaseB
			return true, nil
		}
		close(inConfirmC)
		<-releaseC
		return true, nil
	})

	prof1 := prof
	prof1.ConnectionID = "conn-1"
	prof2 := prof
	prof2.ConnectionID = "conn-2"

	errCh1 := make(chan error, 1)
	go func() {
		_, aerr := pool.Acquire(ctx, prof1)
		errCh1 <- aerr
	}()
	<-inConfirmB

	// 在第一个确认尚未提交前，服务端再换为指纹 C，第二个并发握手也读取到旧指纹 A 并进入确认
	fpC := srv.RotateKey(t)
	if fpC == fpB {
		t.Fatal("expected distinct rotated fingerprint C")
	}
	errCh2 := make(chan error, 1)
	go func() {
		_, aerr := pool.Acquire(ctx, prof2)
		errCh2 <- aerr
	}()
	<-inConfirmC

	// 先批准 B：应当成功更新为 B
	close(releaseB)
	if err := <-errCh1; err != nil {
		t.Fatalf("expected first concurrent approval (B) to succeed, got %v", err)
	}
	// 再批准基于旧指纹 A 的过期确认 C：CAS 必须拒绝覆盖 B！
	close(releaseC)
	err2 := <-errCh2
	if !IsHostKeyChangedError(err2) {
		t.Fatalf("expected stale concurrent approval (C) to fail with HostKeyChangedError, got %v", err2)
	}

	cur, found, err := store.GetKnownHost(addr)
	if err != nil || !found || cur.Fingerprint != fpB {
		t.Fatalf("expected stored fingerprint to remain B (%q), got found=%v fp=%q err=%v", fpB, found, cur.Fingerprint, err)
	}

	// 验证同指纹幂等 CAS 返回 true
	sameOK, err := store.UpdateKnownHostIfFingerprintMatches(KnownHostEntry{
		HostAddr:    addr,
		KeyType:     cur.KeyType,
		Fingerprint: fpB,
		PublicKey:   cur.PublicKey,
	}, "SHA256:STALE_OLD_FP")
	if err != nil || !sameOK {
		t.Fatalf("expected idempotent CAS when DB already holds target fingerprint B, got ok=%v err=%v", sameOK, err)
	}

	hookMu.Lock()
	gotHooks := len(hookAddrs)
	hookMu.Unlock()
	if gotHooks < 2 {
		t.Fatalf("expected KnownHostChangedHook to fire on initial save and update, got %d", gotHooks)
	}
}

func TestProbeJumpHostRemainsReadOnlyAndMarksJumpFlag(t *testing.T) {
	t.Parallel()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	jumpSrv, jumpHost, jumpPort := startRotatableKeySSHServer(t, "jump-ro")
	_, targetHost, targetPort := startRotatableKeySSHServer(t, "target-ro")
	jumpAddr := net.JoinHostPort(jumpHost, strconv.Itoa(jumpPort))
	targetAddr := net.JoinHostPort(targetHost, strconv.Itoa(targetPort))

	jumpProf, err := store.SaveHost(HostProfile{
		Name:         "bastion-ro",
		Host:         jumpHost,
		Port:         jumpPort,
		User:         "jump",
		AuthType:     AuthPassword,
		Password:     "jump-ro",
		KeepAliveSec: -1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 新建未保存草稿目标机（ID 为空），指向 jumpProf
	draftTarget := HostProfile{
		Name:         "draft-app",
		Host:         targetHost,
		Port:         targetPort,
		User:         "app",
		AuthType:     AuthPassword,
		Password:     "target-ro",
		JumpHostID:   jumpProf.ID,
		KeepAliveSec: -1,
	}

	pool := NewPool(store)
	defer pool.CloseAll()

	// 1. 开启未知主机确认时测试未保存草稿：首层跳板机必须标记 IsJumpHost=true，且测试通过后绝不写入 known_hosts
	var seenJumpConfirm bool
	pool.SetHostKeyConfirmHandler(true, func(_ context.Context, req HostKeyConfirmRequest) (bool, error) {
		if req.HostAddr == jumpAddr {
			if !req.IsJumpHost {
				t.Errorf("expected unsaved draft probe jump host to have IsJumpHost=true, got %+v", req)
			}
			seenJumpConfirm = true
		}
		return true, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res := pool.TestConnection(ctx, draftTarget, false)
	if !res.OK {
		t.Fatalf("expected read-only draft jump probe to succeed, got %+v", res)
	}
	if !seenJumpConfirm {
		t.Fatal("expected unknown jump host confirmation during probe")
	}
	if _, found, _ := store.GetKnownHost(jumpAddr); found {
		t.Fatal("TestConnection must not persist jump host key into ssh_known_hosts")
	}
	if _, found, _ := store.GetKnownHost(targetAddr); found {
		t.Fatal("TestConnection must not persist target host key into ssh_known_hosts")
	}

	// 2. 预存跳板机旧指纹并更换跳板机密钥：TestConnection 必须 fail-closed 在 jump 阶段，绝不弹窗覆盖旧指纹
	oldJumpFP := jumpSrv.Fingerprint()
	if err := store.SaveKnownHost(KnownHostEntry{
		HostAddr:    jumpAddr,
		KeyType:     "ssh-ed25519",
		Fingerprint: oldJumpFP,
		PublicKey:   "ssh-ed25519 AAAA",
	}); err != nil {
		t.Fatal(err)
	}
	_ = jumpSrv.RotateKey(t)

	jumpChangePrompted := false
	pool.SetHostKeyConfirmHandler(false, func(_ context.Context, req HostKeyConfirmRequest) (bool, error) {
		if req.HostAddr == jumpAddr && req.Changed {
			jumpChangePrompted = true
		}
		return true, nil
	})
	res2 := pool.TestConnection(ctx, draftTarget, false)
	if res2.OK || res2.Stage != "jump" || res2.HostKeyMismatchAddr != jumpAddr {
		t.Fatalf("expected probe with changed jump host key to fail at jump stage, got %+v", res2)
	}
	if jumpChangePrompted {
		t.Fatal("read-only TestConnection must not prompt to overwrite changed jump host key")
	}
	middle, err := store.SaveHost(HostProfile{
		Name: "middle", Host: targetHost, Port: targetPort, User: "app",
		AuthType: AuthPassword, Password: "target-ro", JumpHostID: jumpProf.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	draftTarget.JumpHostID = middle.ID
	if multi := pool.TestConnection(ctx, draftTarget, false); multi.HostKeyMismatchAddr != jumpAddr || multi.Stage != "jump" {
		t.Fatalf("probe lost the failing jump host in a multi-hop chain: %+v", multi)
	}
	after, found, _ := store.GetKnownHost(jumpAddr)
	if !found || after.Fingerprint != oldJumpFP {
		t.Fatalf("read-only TestConnection must leave stored jump fingerprint untouched (%q), got found=%v fp=%q", oldJumpFP, found, after.Fingerprint)
	}
}
