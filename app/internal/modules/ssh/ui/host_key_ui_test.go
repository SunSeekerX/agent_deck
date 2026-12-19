package ui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/uikit"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestHostKeyChangedModalComparisonQueuePrivacyAndUntrackedZero(t *testing.T) {
	h := newStubSSHHost(true)
	h.cfg.PrivacyMask = true
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})
	m.RegisterOverlays(h.Overlays())

	resp1 := make(chan bool, 1)
	resp2 := make(chan bool, 1)
	// 两台同网段主机在默认隐私模式下地址脱敏结果接近，但必须通过 HostName 明确区分授权目标且不泄露明文 IP
	req1 := sshcore.HostKeyConfirmRequest{
		HostID:         "h1",
		HostName:       "alpha-web",
		HostAddr:       "10.20.1.11:22",
		KeyType:        "ssh-ed25519",
		Fingerprint:    "SHA256:TEST_NEW_FP_ALPHA_0000001",
		Changed:        true,
		OldKeyType:     "ssh-ed25519",
		OldFingerprint: "SHA256:TEST_OLD_FP_ALPHA_0000000",
		IsJumpHost:     true,
	}
	req2 := sshcore.HostKeyConfirmRequest{
		HostID:      "h2",
		HostName:    "beta-db",
		HostAddr:    "10.20.2.22:22",
		KeyType:     "ssh-ed25519",
		Fingerprint: "SHA256:TEST_UNKNOWN_FP_BETA_0002",
		Changed:     false,
	}
	m.sshWS.hostKeyModal = sshHostKeyConfirmModalState{
		Open:   true,
		Req:    req1,
		RespCh: resp1,
		Queue:  []pendingSSHHostKey{{Req: req2, RespCh: resp2}},
	}
	m.bumpModal()

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 780)
	defer tt.Close()
	tt.Frame()

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("host key changed modal had untracked signal reads: %v", u)
	}
	for _, want := range []string{
		i18n.T("t_ssh_hostkey_changed_modal_title"),
		i18n.T("t_ssh_hostkey_jump_badge"),
		"alpha-web",
		req1.OldFingerprint,
		req1.Fingerprint,
		i18n.T("t_ssh_hostkey_update_trust_btn"),
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("expected text %q in host key changed modal", want)
		}
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "10.20.1.11") {
			t.Fatalf("privacy mode leaked raw IP 10.20.1.11 in host key confirm modal text: %q", txt)
		}
	}

	// 复制新指纹时 Toast 不得泄露明文 IP
	if err := tt.Click(i18n.T("t_ssh_known_hosts_copy_fp")); err != nil {
		t.Fatalf("failed clicking copy fingerprint button: %v", err)
	}
	for _, toast := range h.toasts {
		if strings.Contains(toast.Title, "10.20.1.11") || strings.Contains(toast.Description, "10.20.1.11") {
			t.Fatalf("copy fingerprint toast leaked raw IP under PrivacyMask: %+v", toast)
		}
	}

	// 点击更新并信任新指纹 -> 放行第 1 条并立刻刷新显示队列中的第 2 台主机（显示 beta-db 且不泄明文 IP）
	if err := tt.Click(i18n.T("t_ssh_hostkey_update_trust_btn")); err != nil {
		t.Fatalf("failed clicking update & trust button: %v", err)
	}
	tt.Frame()

	select {
	case approved := <-resp1:
		if !approved {
			t.Fatal("expected first host key confirm response to be true")
		}
	default:
		t.Fatal("expected response on resp1 channel")
	}
	if !m.sshWS.hostKeyModal.Open {
		t.Fatal("expected modal to remain open for queued host")
	}
	if _, ok := tt.Find(req2.Fingerprint); !ok {
		t.Fatalf("expected modal to refresh and display queued fingerprint %q", req2.Fingerprint)
	}
	if _, ok := tt.Find("beta-db"); !ok {
		t.Fatal("expected queued modal to display HostName beta-db for disambiguation")
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "10.20.2.22") {
			t.Fatalf("privacy mode leaked raw IP 10.20.2.22 in queued modal text: %q", txt)
		}
	}

	// 点击拒绝连接 -> 拒绝第 2 条并关闭弹窗
	if err := tt.Click(i18n.T("t_ssh_hostkey_reject_btn")); err != nil {
		t.Fatalf("failed clicking reject button: %v", err)
	}
	tt.Frame()

	select {
	case approved := <-resp2:
		if approved {
			t.Fatal("expected second host key confirm response to be false")
		}
	default:
		t.Fatal("expected response on resp2 channel")
	}
	if m.sshWS.hostKeyModal.Open {
		t.Fatal("expected modal to close after queue drained")
	}
}

func TestSSHHostKeyPrivacyAndJumpMismatchIdentity(t *testing.T) {
	h := newStubSSHHost(true)
	h.cfg.PrivacyMask = true
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer m.Shutdown(context.Background())
	ws := m.sshWS
	target := sshcore.HostProfile{ID: "target", Host: "10.20.1.11", Name: "10.20.1.11", Port: 22, JumpHostID: "middle"}
	jump := sshcore.HostProfile{ID: "jump", Host: "10.20.2.22", Name: "10.20.2.22", Port: 22}
	ws.hosts = []sshcore.HostProfile{target, {ID: "middle", JumpHostID: jump.ID}, jump}
	targetAddr, jumpAddr := sshHostAddress(target), sshHostAddress(jump)
	first, second := m.sshHostLabel(target), m.sshHostLabel(jump)
	if first == second || !strings.HasPrefix(m.formatHostKeyDisplay(jump.Name, jumpAddr), second) ||
		strings.Contains(second, jump.Host) || strings.Contains(first, target.Host) {
		t.Fatalf("ambiguous or raw labels: %q / %q", first, second)
	}
	hk := &sshcore.HostKeyChangedError{HostAddr: jumpAddr, HostID: jump.ID, HostName: jump.Name, IsJumpHost: true}
	err := i18n.NewError("t_err_ssh_jump_connect_failed", "", i18n.Args{"name": jump.Name}, hk)
	if msg := m.sshConnectionError(err); strings.Contains(msg, jump.Host) || !strings.Contains(msg, second) {
		t.Fatalf("wrong jump error label: %q", msg)
	}
	tab := &sshTerminalTab{HostID: target.ID, HostKeyChanged: hk, StatusText: err.Error()}
	ws.tabs["failed"] = tab
	ws.testResults[target.ID] = sshcore.ConnectionTestResult{Stage: "jump", HostKeyMismatchAddr: jumpAddr}
	ws.testResults["middle"] = sshcore.ConnectionTestResult{Stage: "jump", Error: "password denied"}
	m.clearHostKeyMismatchState(targetAddr)
	if tab.HostKeyChanged != hk || ws.testResults[target.ID].HostKeyMismatchAddr != jumpAddr {
		t.Fatal("target reset removed a jump host warning")
	}
	m.clearHostKeyMismatchState(jumpAddr)
	if _, ok := ws.testResults[target.ID]; ok || tab.HostKeyChanged != nil || tab.StatusText == err.Error() {
		t.Fatal("multi-hop mismatch not cleared")
	}
	if ws.testResults["middle"].Error != "password denied" {
		t.Fatal("unrelated authentication failure removed")
	}
	h.cfg.PrivacyMask = false
	if m.sshHostLabel(target) != target.Host || m.formatHostKeyDisplay(jump.Name, jumpAddr) != jumpAddr {
		t.Fatal("privacy labels remained after disabling masking")
	}
}

func TestTerminalHostKeyBannerV2ContextMenuZeroDPAPIDecryptAndKeyVaultReset(t *testing.T) {
	h := newStubSSHHost(false)
	h.queueUI = true
	h.dataDir = t.TempDir()
	h.cfg.PrivacyMask = true
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
	})
	m.RegisterOverlays(h.Overlays())

	// 准备隔离 SQLite SSH 存储并写入一台目标机 + 一台未命名（IP 作名称）+ 一台含密码的无关主机
	storePath := filepath.Join(t.TempDir(), "ssh_test.db")
	st, err := sshcore.OpenStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	savedHost, err := st.SaveHost(sshcore.HostProfile{
		Name:       "198.51.100.10", // 故意使用 IP 作为未命名主机名，验证隐私模式绝不泄露
		Host:       "198.51.100.10",
		Pinned:     true,
		LastUsedAt: 123,
		Port:       2222,
		User:       "root",
		AuthType:   sshcore.AuthPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	secretHost, err := st.SaveHost(sshcore.HostProfile{
		Name:     "vault-secret-host",
		Host:     "203.0.113.50",
		Port:     22,
		User:     "ops",
		AuthType: sshcore.AuthPassword,
		Password: "super-secret-password",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 列表缓存默认仅持有脱敏元数据（SecretsLoaded=false, HasPassword=true）
	secretHostMeta := secretHost
	secretHostMeta.Password = ""
	secretHostMeta.HasPassword = true
	secretHostMeta.SecretsLoaded = false

	if err := st.SaveKnownHost(sshcore.KnownHostEntry{
		HostAddr:    "198.51.100.10:2222",
		KeyType:     "ssh-ed25519",
		Fingerprint: "SHA256:TEST_OLD_STORED_FP_123456",
		PublicKey:   "ssh-ed25519 AAAA",
		AddedAt:     time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	oldPool := m.sshWS.pool
	if oldPool != nil {
		oldPool.CloseAll()
	}
	m.sshWS.store = st
	m.sshWS.pool = sshcore.NewPool(st)
	m.sshWS.pool.SetKnownHostChangedHook(func(hostAddr string) {
		m.updateUI(func() {
			m.clearHostKeyMismatchState(hostAddr)
		})
	})
	m.sshWS.hosts = []sshcore.HostProfile{savedHost, secretHostMeta}
	m.sshWS.recentExpanded = true
	m.sshWS.testResults[savedHost.ID] = sshcore.ConnectionTestResult{
		HostID:              savedHost.ID,
		OK:                  false,
		Stage:               "hostkey",
		HostKeyStatus:       "mismatch",
		HostKeyMismatchAddr: sshHostAddress(savedHost),
	}

	// 构造两个同址终端页签，验证状态清理同步覆盖全部同址终端
	makeMismatchTab := func(id string) *sshTerminalTab {
		return &sshTerminalTab{
			ID:         id,
			Kind:       "ssh",
			Protocol:   sshcore.ProtocolSSH,
			Title:      "edge-node",
			HostID:     savedHost.ID,
			HostName:   savedHost.Host,
			Profile:    &savedHost,
			widget:     newTerminalWidgetState(),
			Connected:  false,
			Connecting: false,
			HostKeyChanged: &sshcore.HostKeyChangedError{
				HostID:         savedHost.ID,
				HostName:       savedHost.Name,
				HostAddr:       "198.51.100.10:2222",
				OldKeyType:     "ssh-ed25519",
				OldFingerprint: "SHA256:TEST_OLD_STORED_FP_123456",
				NewKeyType:     "ssh-ed25519",
				NewFingerprint: "SHA256:TEST_NEW_REMOTE_FP_ABCDEF",
			},
			StatusText: "host key changed",
		}
	}
	tab1 := makeMismatchTab("tab-hk-1")
	tab2 := makeMismatchTab("tab-hk-2")
	m.sshWS.tabs[tab1.ID] = tab1
	m.sshWS.tabs[tab2.ID] = tab2
	m.attachTabToWorkspace(tab1, "")
	m.bumpTermAndChrome()

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
		h.Overlays().RenderAll(p)
	}, 1280, 780)
	defer tt.Close()
	tt.Frame()

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("terminal hostkey banner had untracked signal reads: %v", u)
	}
	if _, ok := tt.Find(i18n.T("t_ssh_pane_verify_fp_btn")); !ok {
		t.Fatal("expected inline verify-new-fingerprint button in terminal pane")
	}
	if err := tt.Click(i18n.T("t_ssh_hostkey_copy_new_btn")); err != nil {
		t.Fatalf("failed clicking copy new fingerprint button: %v", err)
	}
	if len(h.copiedTexts) == 0 || h.copiedTexts[len(h.copiedTexts)-1] != "SHA256:TEST_NEW_REMOTE_FP_ABCDEF" {
		t.Fatalf("expected new fingerprint copied to clipboard, got %v", h.copiedTexts)
	}
	for _, toast := range h.toasts {
		if strings.Contains(toast.Title, "198.51.100.10") || strings.Contains(toast.Description, "198.51.100.10") {
			t.Fatalf("terminal copy-new-fingerprint toast leaked raw IP under PrivacyMask: %+v", toast)
		}
	}

	// 验证 V2 主机右键菜单真实包含「重置主机指纹」入口且确认文案遵守隐私保护（对应审查 #5）
	ttMenu := ui.NewTester(func() {
		ui.Current().SetMenuPresentation(ui.PopoverMenus)
		btn := ui.ButtonBase().Key("v2-ctx-host").Style(s.Width(120), s.Height(30))
		btn.Children(func() { ui.Text("v2-host-row") })
		btn.ContextMenu(func(menu *ui.Menu) {
			m.buildSSHHostContextMenu(menu, savedHost, savedHost)
		})
	}, 600, 400)
	defer ttMenu.Close()
	ttMenu.Frame()
	if err := ttMenu.RightClick("v2-host-row"); err != nil {
		t.Fatalf("failed opening V2 host context menu: %v", err)
	}
	ttMenu.Frame()
	if _, ok := ttMenu.Find(i18n.T("t_ssh_host_menu_reset_fp")); !ok {
		t.Fatal("expected V2 host context menu (buildSSHHostContextMenu) to contain Reset Host Fingerprint item")
	}
	if err := ttMenu.Click(i18n.T("t_ssh_host_menu_reset_fp")); err != nil {
		t.Fatalf("failed clicking V2 host context menu reset fingerprint item: %v", err)
	}
	if len(h.confirms) == 0 || strings.Contains(h.confirms[len(h.confirms)-1].Message, "198.51.100.10") {
		t.Fatalf("expected V2 context menu reset confirmation with masked endpoint, got %+v", h.confirms)
	}

	// 打开密钥保险库 Tab 3：隐私开启时绝不显示明文 IP（含主机名徽标与重置状态消息）
	m.openKeyVaultModal()
	m.sshWS.keyVaultModal.Tab = 3
	m.loadAppKnownHosts()
	waitForCondition(t, 3*time.Second, func() bool {
		h.DrainUI()
		return m.sshWS.keyVaultModal.AppKnownHostsLoaded
	}, "initial host keys")
	m.sshWS.keyVaultModal.KnownHostsLoaded = true
	m.bumpModal()
	tt.Frame()

	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "198.51.100.10") {
			t.Fatalf("expected raw IP 198.51.100.10 to stay hidden under PrivacyMask in Key Vault tab 3, got %q", txt)
		}
	}
	if _, ok := tt.Find("SHA256:TEST_OLD_STORED_FP_123456"); !ok {
		t.Fatal("expected stored AgentDeck known_hosts fingerprint in Key Vault tab 3")
	}

	// 验证密钥保险库复制指纹 Toast 在隐私模式下同样不泄露明文 IP
	if err := tt.Click(i18n.T("t_ssh_known_hosts_copy_fp")); err != nil {
		t.Fatalf("failed clicking Key Vault copy fingerprint button: %v", err)
	}
	for _, toast := range h.toasts {
		if strings.Contains(toast.Title, "198.51.100.10") || strings.Contains(toast.Description, "198.51.100.10") {
			t.Fatalf("Key Vault copy fingerprint toast leaked raw IP under PrivacyMask: %+v", toast)
		}
	}

	// 隐私模式下点击重置指纹：确认重置后状态提示也不得泄露明文 IP，且全部同址终端与测试失配态同步清理，同时未触发其他主机凭据解密
	if err := tt.Click(i18n.T("t_ssh_known_hosts_app_reset_btn")); err != nil {
		t.Fatalf("failed clicking reset fingerprint button: %v", err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("t_ssh_known_hosts_app_confirm_reset")); err != nil {
		t.Fatalf("failed clicking confirm reset button: %v", err)
	}
	waitForCondition(t, 3*time.Second, func() bool {
		h.DrainUI()
		vault := &m.sshWS.keyVaultModal
		return vault.AppKnownHostsLoaded && len(vault.AppKnownHosts) == 0 && vault.StatusMsg != ""
	}, "host key reset and refresh")
	tt.Frame()
	if got := m.sshWS.keyVaultModal.AppKnownHostsRev; got != 2 {
		t.Fatalf("expected one initial load and one refresh after deletion, got %d", got)
	}

	if list, err := st.ListKnownHosts(); err != nil || len(list) != 0 {
		t.Fatalf("expected known_hosts entry deleted after reset, got len=%d err=%v", len(list), err)
	}
	if tab1.HostKeyChanged != nil || tab2.HostKeyChanged != nil {
		t.Fatalf("expected ALL matching terminal HostKeyChanged states cleared, got tab1=%+v tab2=%+v", tab1.HostKeyChanged, tab2.HostKeyChanged)
	}
	if tab1.StatusText != i18n.T("t_ssh_toast_disconnected") || tab2.StatusText != tab1.StatusText {
		t.Fatal("stale host key error still visible")
	}
	if _, stillBad := m.sshWS.testResults[savedHost.ID]; stillBad {
		t.Fatal("expected stale hostkey mismatch test result cleared after reset")
	}
	if strings.Contains(m.sshWS.keyVaultModal.StatusMsg, "198.51.100.10") {
		t.Fatalf("expected Key Vault reset StatusMsg to mask IP under PrivacyMask, got %q", m.sshWS.keyVaultModal.StatusMsg)
	}
	if m.sshWS.hosts[1].SecretsLoaded {
		t.Fatal("resetting a known host must never hydrate/decrypt other hosts' secrets on the UI thread")
	}
}
