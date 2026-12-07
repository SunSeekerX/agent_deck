package ui

import (
	sshcore "agent_deck/internal/drivers/ssh"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type queuedSSHConnectionHost struct {
	*stubSSHHost
	mu      sync.Mutex
	pending []func()
}

func (h *queuedSSHConnectionHost) UpdateUI(fn func()) {
	h.mu.Lock()
	h.pending = append(h.pending, fn)
	h.mu.Unlock()
}

func (h *queuedSSHConnectionHost) flush() {
	h.mu.Lock()
	pending := h.pending
	h.pending = nil
	h.mu.Unlock()
	for _, fn := range pending {
		if fn != nil {
			fn()
		}
	}
}

func TestVaultLockCancelsUndeliveredTelnetConnection(t *testing.T) {
	h := newStubSSHHost(false)
	h.dataDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	if err := m.sshWS.vaultLock.SetupPassword(m.sshWS.store, "review_master_password", 15); err != nil {
		t.Fatal(err)
	}
	queued := &queuedSSHConnectionHost{stubSSHHost: h}
	m.host = queued
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	prof := sshcore.HostProfile{ID: "pending_telnet", Name: "pending", Protocol: sshcore.ProtocolTelnet, Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port}
	id := m.connectSSHHostWithPreAcquiredLease(prof, "", "", nil)
	var conn net.Conn
	select {
	case conn = <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("Telnet connection did not start")
	}
	defer conn.Close()
	m.sshWS.vaultLock.Lock()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.Copy(io.Discard, conn); err != nil {
		t.Fatalf("pending connection survived vault lock: %v", err)
	}
	if !m.sshWS.vaultLock.Unlock("review_master_password") {
		t.Fatal("unlock failed")
	}
	tab := m.sshWS.tabs[id]
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		queued.flush()
		if !tab.Connecting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if tab.Connecting || tab.Connected || tab.session != nil {
		t.Fatal("canceled connection was delivered after unlocking")
	}
}

func TestBatchConnectionStopsOnVaultLock(t *testing.T) {
	h := newStubSSHHost(false)
	h.dataDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	if err := m.sshWS.vaultLock.SetupPassword(m.sshWS.store, "review_master_password", 15); err != nil {
		t.Fatal(err)
	}
	var targets []sshcore.HostProfile
	for i := 0; i < 8; i++ {
		targets = append(targets, sshcore.HostProfile{ID: fmt.Sprint(i), Name: fmt.Sprint(i), Host: "example.test", EnvTier: "dev"})
	}
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	done := make(chan sshcore.BatchConnectSummary, 1)
	var afterLock atomic.Int32
	m.sshWS.batchDialFn = func(ctx context.Context, _ sshcore.HostProfile) (*sshcore.Lease, error) {
		if m.isSSHVaultLocked() {
			afterLock.Add(1)
		}
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, errors.New("fixture transport failure")
	}
	m.sshWS.onBatchConnectDone = func(sum sshcore.BatchConnectSummary) { done <- sum }
	m.executeFolderBatchConnect(targets, "tabs", false)
	for i := 0; i < 4; i++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			close(release)
			t.Fatal("workers did not enter")
		}
	}
	m.lockVaultNow()
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("batch did not finish")
	}
	if n := afterLock.Load(); n > 0 {
		t.Errorf("started %d further SSH dials after vault was explicitly locked", n)
	}
}

func TestFolderConnectionKeepsTelnetTargets(t *testing.T) {
	h := newStubSSHHost(false)
	h.dataDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	m.sshWS.hosts = []sshcore.HostProfile{{ID: "review_telnet", Name: "review telnet", Protocol: sshcore.ProtocolTelnet, Host: "127.0.0.1", Port: 1}}
	m.sshWS.folders = nil
	m.connectSSHFolderAll("", "tabs", false)
	if len(m.sshWS.tabs) == 0 {
		t.Errorf("folder Connect All silently discarded the Telnet target before dispatch")
	}
}

func TestQuickConnectJumpUsesTemporaryConnectionScope(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	target := sshcore.HostProfile{ID: "saved_target", Name: "target", Host: "target.test", User: "ops", Protocol: sshcore.ProtocolSSH}
	jump := sshcore.HostProfile{ID: "saved_jump", Name: "jump", Host: "jump.test", User: "ops", Protocol: sshcore.ProtocolSSH}
	m.sshWS.hosts = []sshcore.HostProfile{target, jump}
	m.ConnectSSHHost(target, "", "")
	old := m.focusedTerminalTab()
	m.QuickConnectSSH("ssh -J jump ops@target.test")
	fresh := m.focusedTerminalTab()
	if old == nil || fresh == nil || old == fresh {
		t.Fatal("quick connect did not preserve old tab and create a new one")
	}
	if fresh.Profile.ConnectionID == "" || fresh.HostID == old.HostID || fresh.Profile.JumpHostID != jump.ID {
		t.Fatal("explicit jump did not receive an isolated runtime scope")
	}
	if old.Profile.JumpHostID != "" || m.sshWS.hosts[0].JumpHostID != "" || m.sshWS.hosts[0].ConnectionID != "" {
		t.Fatal("temporary override mutated the original host or session")
	}
}
