package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	sshcore "agent_deck/internal/drivers/ssh"
)

func TestSSHTickNeedCheckerZeroIdleWakeupAndVaultEnforcement(t *testing.T) {
	// 1. Demo mode never requests UI ticks.
	mDemo := New()
	if err := mDemo.Init(newStubSSHHost(true)); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() { _ = mDemo.Shutdown(context.Background()) })

	var checker host.TickNeedChecker = mDemo
	now := time.Now()
	for tick := uint64(1); tick <= 20; tick++ {
		if checker.NeedsUITick(now.Add(time.Duration(tick)*time.Second), tick) {
			t.Fatalf("demo mode requested tick on tick=%d", tick)
		}
	}

	// 2. Live mode without active SSH tab, without watch ssh config, without vault password -> 0Hz idle wakeup.
	hLive := newStubSSHHost(false)
	mLive := New()
	if err := mLive.Init(hLive); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = mLive.Shutdown(context.Background()) })

	mLive.sshCfg.WatchLocalSSHConfig = false
	mLive.sshCfg.BottomMonitorEnabled = false
	mLive.syncTickAtomics()

	for tick := uint64(1); tick <= 20; tick++ {
		if mLive.NeedsUITick(now.Add(time.Duration(tick)*time.Second), tick) {
			t.Fatalf("idle live module requested unexpected tick on tick=%d", tick)
		}
	}

	// 3. With vault master password enabled & unlocked -> wakes ONLY on 10s cadence, then drops back to 0Hz when locked.
	if err := mLive.sshWS.vaultLock.SetupPassword(mLive.sshWS.store, "master1234", 15); err != nil {
		t.Fatalf("SetupPassword failed: %v", err)
	}
	mLive.syncTickAtomics()
	if mLive.NeedsUITick(now, 3) {
		t.Fatal("expected tick=3 skipped while vault unlocked")
	}
	if !mLive.NeedsUITick(now, 10) {
		t.Fatal("expected tick=10 needed for vault idle lock check")
	}
	mLive.sshWS.vaultLock.Lock()
	if mLive.NeedsUITick(now, 20) {
		t.Fatal("expected tick=20 skipped once vault is already locked")
	}
}

func TestSSHLazyDPAPIReloadAndInlineRenamePreservesFolderProxyPass(t *testing.T) {
	h := newStubSSHHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	fld, err := m.sshWS.store.SaveFolder(sshcore.Folder{
		Name:             "SecureFolder",
		DefaultProxyType: sshcore.ProxySOCKS5,
		DefaultProxyHost: "127.0.0.1",
		DefaultProxyPort: 1080,
		DefaultProxyUser: "puser",
		DefaultProxyPass: "FolderSecret!77",
		Expanded:         true,
	})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}
	savedHost, err := m.sshWS.store.SaveHost(sshcore.HostProfile{
		FolderID:              fld.ID,
		Name:                  "lazy-prod-01",
		Host:                  "10.20.30.40",
		Port:                  22,
		User:                  "deploy",
		AuthType:              sshcore.AuthPassword,
		Password:              "LazySecret!88",
		InheritFolderDefaults: true,
	})
	if err != nil {
		t.Fatalf("SaveHost: %v", err)
	}

	m.reloadSSHStoreLocked()
	if len(m.sshWS.hosts) != 1 || len(m.sshWS.folders) != 1 {
		t.Fatalf("unexpected counts hosts=%d folders=%d", len(m.sshWS.hosts), len(m.sshWS.folders))
	}
	// List reload must stay metadata-only (zero plaintext secrets in list RAM).
	if m.sshWS.hosts[0].Password != "" || !m.sshWS.hosts[0].HasPassword || m.sshWS.hosts[0].SecretsLoaded {
		t.Fatalf("expected metadata-only host after reload, got %+v", m.sshWS.hosts[0])
	}
	if m.sshWS.folders[0].DefaultProxyPass != "" || !m.sshWS.folders[0].HasDefaultProxyPass || m.sshWS.folders[0].SecretsLoaded {
		t.Fatalf("expected metadata-only folder after reload, got %+v", m.sshWS.folders[0])
	}

	// Opening edit modal hydrates secrets on demand.
	m.openEditHostModal(m.sshWS.hosts[0])
	if !m.sshWS.hostModal.Open || m.sshWS.hostModal.Password != "LazySecret!88" {
		t.Fatalf("expected hydrated host password in modal, got open=%v pw=%q", m.sshWS.hostModal.Open, m.sshWS.hostModal.Password)
	}
	m.sshWS.hostModal.Open = false

	m.openEditFolderModal(m.sshWS.folders[0])
	if !m.sshWS.folderModal.Open || m.sshWS.folderModal.DefaultProxyPass != "FolderSecret!77" {
		t.Fatalf("expected hydrated folder proxy pass in modal, got open=%v pw=%q", m.sshWS.folderModal.Open, m.sshWS.folderModal.DefaultProxyPass)
	}
	m.sshWS.folderModal.Open = false

	// Export preview with IncludeSecrets hydrates directly from store.
	m.sshWS.exportModal = sshExportModalState{
		Open:           true,
		Format:         sshcore.ExportFormatAgentDeckJSON,
		IncludeSecrets: true,
	}
	m.refreshSSHExportPreview()
	if !strings.Contains(m.sshWS.exportModal.PreviewText, "LazySecret!88") {
		t.Fatalf("expected export preview to include hydrated secret, err=%q", m.sshWS.exportModal.ErrMsg)
	}

	// Inline folder rename must NOT clobber encrypted DefaultProxyPass.
	m.startInlineRenameFolder(m.sshWS.folders[0])
	m.sshWS.inlineRenameText = "SecureFolderV2"
	m.commitInlineRenameFolder()

	reloadedFld, ok, err := m.sshWS.store.GetFolderWithSecrets(fld.ID)
	if err != nil || !ok {
		t.Fatalf("GetFolderWithSecrets err=%v ok=%v", err, ok)
	}
	if reloadedFld.Name != "SecureFolderV2" || reloadedFld.DefaultProxyPass != "FolderSecret!77" {
		t.Fatalf("inline rename corrupted folder: name=%q proxyPass=%q", reloadedFld.Name, reloadedFld.DefaultProxyPass)
	}

	// Verify resolveEffectiveHostWithSecrets resolves both host and ancestor folder secrets.
	eff, _ := m.resolveEffectiveHostWithSecrets(m.sshWS.hosts[0], m.sshWS.folders)
	if eff.ID != savedHost.ID || eff.Password != "LazySecret!88" || eff.ProxyPass != "FolderSecret!77" {
		t.Fatalf("resolveEffectiveHostWithSecrets mismatch: pw=%q proxyPass=%q", eff.Password, eff.ProxyPass)
	}
}

func TestSSHTreeViewModelCacheAndEmbeddedSFTPCache(t *testing.T) {
	m := New()
	if err := m.Init(newStubSSHHost(true)); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	vm1 := m.ensureSSHTreeViewModel("", "", "all")
	if len(vm1.rows) == 0 || len(vm1.visibleHostIDs) == 0 {
		t.Fatalf("expected populated tree view model rows=%d hosts=%d", len(vm1.rows), len(vm1.visibleHostIDs))
	}
	firstRowPtr := &vm1.rows[0]

	// Cache hit must reuse exact slice backing array without rebuilding.
	vm2 := m.ensureSSHTreeViewModel("", "", "all")
	if &vm2.rows[0] != firstRowPtr {
		t.Fatal("expected tree view model cache hit to reuse rows slice")
	}

	// Filter change must rebuild cleanly.
	vmFiltered := m.ensureSSHTreeViewModel("", "gpu-01", "all")
	if len(vmFiltered.visibleHostIDs) != 1 || vmFiltered.visibleHostIDs[0] != "ssh-gpu-01" {
		t.Fatalf("unexpected filtered visibleHostIDs: %v", vmFiltered.visibleHostIDs)
	}

	// Embedded SFTP list cache.
	rows1 := m.cachedSortedSFTPEntries()
	if len(rows1) == 0 {
		t.Fatal("expected demo embedded SFTP entries")
	}
	row0Ptr := &rows1[0]
	rows2 := m.cachedSortedSFTPEntries()
	if &rows2[0] != row0Ptr {
		t.Fatal("expected embedded SFTP list cache hit to reuse rows slice")
	}
	m.sshWS.sftpFilter = "deploy"
	rows3 := m.cachedSortedSFTPEntries()
	if len(rows3) == 0 || len(rows3) >= len(rows1) {
		t.Fatalf("expected filtered embedded SFTP subset, got %d vs %d", len(rows3), len(rows1))
	}
}
