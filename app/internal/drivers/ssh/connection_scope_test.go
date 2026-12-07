package sshcore

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"
)

func TestResolvedFolderProxyLoadsCredentials(t *testing.T) {
	st, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f, err := st.SaveFolder(Folder{Name: "proxy", DefaultProxyType: ProxySOCKS5, DefaultProxyHost: "127.0.0.1", DefaultProxyPort: 1080, DefaultProxyUser: "review", DefaultProxyPass: "fixture_password"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.SaveHost(HostProfile{Name: "target", Host: "example.test", FolderID: f.ID, InheritFolderDefaults: true})
	if err != nil {
		t.Fatal(err)
	}
	hosts, _ := st.ListHostsMeta()
	folders, _ := st.ListFoldersMeta()
	p := NewPool(st)
	ordinary := p.resolveProfileFolders(hosts[0], folders)
	if ordinary.ProxyPass == "" {
		t.Fatal("ordinary connection fixture did not hydrate folder password")
	}
	frozen, _ := ResolveEffectiveHost(hosts[0], folders)
	actual := p.resolveProfileFolders(frozen, folders)
	if actual.ProxyPass == "" {
		t.Errorf("batch pre-resolved proxy lost inherited password while ordinary resolution succeeds")
	}
}

func TestScopedJumpConnectionKeepsExistingDirectLease(t *testing.T) {
	targetAddr, _, stopTarget := startTestSSHServer(t, "target_password")
	defer stopTarget()
	jumpAddr, _, stopJump := startTestSSHServer(t, "jump_password")
	defer stopJump()
	store, err := OpenStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	makeHost := func(name, addr, password string) HostProfile {
		host, portStr, _ := net.SplitHostPort(addr)
		port, _ := strconv.Atoi(portStr)
		p, err := store.SaveHost(HostProfile{Name: name, Host: host, Port: port, User: "review", AuthType: AuthPassword, Password: password})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	target := makeHost("target", targetAddr, "target_password")
	jump := makeHost("jump", jumpAddr, "jump_password")
	pool := NewPool(store)
	defer pool.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	direct, err := pool.Acquire(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	request := target
	request.ConnectionID = "temporary_scope"
	request.JumpHostID = jump.ID
	scoped, err := pool.Acquire(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if scoped == direct || scoped.Client == direct.Client || scoped.HostID == direct.HostID {
		t.Fatal("explicit jump reused the direct connection")
	}
	if len(scoped.jumps) != 1 || scoped.Profile.JumpHostID != jump.ID {
		t.Fatal("temporary connection did not traverse the jump host")
	}
	stored, ok, err := store.GetHost(target.ID)
	if err != nil || !ok || stored.JumpHostID != "" || stored.ConnectionID != "" {
		t.Fatal("temporary override was persisted")
	}
	pool.Release(scoped.HostID, true)
	if _, ok := pool.GetActiveLease(scoped.HostID); ok {
		t.Fatal("temporary connection was not released")
	}
	if got, ok := pool.GetActiveLease(target.ID); !ok || got != direct || direct.IsClosed() {
		t.Fatal("temporary connection release affected the original")
	}
	session, err := direct.Client.NewSession()
	if err != nil {
		t.Fatalf("original SSH connection no longer usable: %v", err)
	}
	session.Close()
}

func TestVaultConnectionContextsCancelOnManualAndIdleLock(t *testing.T) {
	vault := NewVaultLockManager(nil)
	if err := vault.SetupPassword(nil, "fixture_master", 1); err != nil {
		t.Fatal(err)
	}
	first, releaseFirst := vault.ConnectionContext(context.Background())
	defer releaseFirst()
	vault.Lock()
	if first.Err() != context.Canceled {
		t.Fatal("manual lock did not synchronously cancel dial context")
	}
	blocked, releaseBlocked := vault.ConnectionContext(context.Background())
	defer releaseBlocked()
	if blocked.Err() != context.Canceled {
		t.Fatal("locked vault allowed a new dial")
	}
	if !vault.Unlock("fixture_master") {
		t.Fatal("unlock failed")
	}
	next, releaseNext := vault.ConnectionContext(context.Background())
	defer releaseNext()
	if next.Err() != nil || first.Err() != context.Canceled {
		t.Fatal("unlock revived old connection work")
	}
	vault.mu.Lock()
	vault.lastActivity = time.Now().Add(-2 * time.Minute)
	vault.mu.Unlock()
	if !vault.CheckIdleLock() || next.Err() != context.Canceled {
		t.Fatal("idle lock did not cancel new connection work")
	}
}
