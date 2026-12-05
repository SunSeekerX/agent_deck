package ui

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	sshcore "agent_deck/internal/drivers/ssh"
	termemu "agent_deck/internal/drivers/terminal/emu"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type hubStubSSHHost struct {
	*stubSSHHost
	hub *storage.Hub
}

func (h *hubStubSSHHost) Hub() *storage.Hub {
	return h.hub
}

type pipeTermStream struct {
	pr        *io.PipeReader
	pw        *io.PipeWriter
	mu        sync.Mutex
	written   bytes.Buffer
	doneCh    chan struct{}
	closeOnce sync.Once
	exitErr   error
}

func newPipeTermStream() *pipeTermStream {
	pr, pw := io.Pipe()
	return &pipeTermStream{
		pr:     pr,
		pw:     pw,
		doneCh: make(chan struct{}),
	}
}

var _ termemu.Stream = (*pipeTermStream)(nil)

func (s *pipeTermStream) Read(p []byte) (int, error) {
	return s.pr.Read(p)
}

func (s *pipeTermStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.written.Write(p)
}

func (s *pipeTermStream) Resize(_, _ int) error {
	return nil
}

func (s *pipeTermStream) Wait() error {
	<-s.doneCh
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitErr
}

func (s *pipeTermStream) Close() error {
	s.finish(nil)
	_ = s.pr.Close()
	return nil
}

func (s *pipeTermStream) feed(text string) {
	_, _ = io.WriteString(s.pw, text)
}

func (s *pipeTermStream) finish(err error) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.exitErr = err
		s.mu.Unlock()
		_ = s.pw.CloseWithError(err)
		close(s.doneCh)
	})
}

func (s *pipeTermStream) writtenString() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.written.String()
}

func waitForCondition(t *testing.T, timeout time.Duration, fn func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestSSHVaultLockGuardsExportTunnelAndCredentialEntries(t *testing.T) {
	// 1. Live mode with real in-memory SQLite store and secret credentials
	h := newStubSSHHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	savedHost, err := m.sshWS.store.SaveHost(sshcore.HostProfile{
		Name:       "secret-prod",
		Protocol:   sshcore.ProtocolSSH,
		Host:       "10.10.20.30",
		Port:       22,
		User:       "deploy",
		AuthType:   sshcore.AuthPassword,
		Password:   "SuperSecretPass!99",
		Passphrase: "KeyPassphrase!88",
		TOTPSecret: "JBSWY3DPEHPK3PXP",
	})
	if err != nil {
		t.Fatalf("SaveHost failed: %v", err)
	}
	savedRule, err := m.sshWS.store.SaveTunnel(sshcore.TunnelRule{
		HostID:     savedHost.ID,
		Name:       "api-fwd",
		Mode:       sshcore.TunnelLocal,
		BindHost:   "127.0.0.1",
		ListenPort: 19901,
		TargetHost: "127.0.0.1",
		TargetPort: 8080,
	})
	if err != nil {
		t.Fatalf("SaveTunnel failed: %v", err)
	}
	m.reloadSSHStoreLocked()

	if err := m.sshWS.vaultLock.SetupPassword(m.sshWS.store, "master1234", 15); err != nil {
		t.Fatalf("SetupPassword failed: %v", err)
	}

	// Open edit modal and secret export preview BEFORE locking, then verify lockVaultNow wipes them
	m.openEditHostModal(savedHost)
	if !m.sshWS.hostModal.Open || m.sshWS.hostModal.Password != "SuperSecretPass!99" {
		t.Fatalf("expected edit host modal populated before lock, open=%v", m.sshWS.hostModal.Open)
	}
	m.sshWS.exportModal = sshExportModalState{
		Open:           true,
		Format:         sshcore.ExportFormatURI,
		IncludeSecrets: true,
	}
	m.refreshSSHExportPreview()
	if !strings.Contains(m.sshWS.exportModal.PreviewText, "SuperSecretPass") {
		t.Fatalf("expected secret in unlocked URI preview, got %q", m.sshWS.exportModal.PreviewText)
	}

	// Lock vault now -> open secret-bearing modals must be wiped/closed
	m.lockVaultNow()
	if !m.sshWS.vaultLock.IsLocked() {
		t.Fatal("expected vault to be locked")
	}
	if m.sshWS.hostModal.Open || m.sshWS.hostModal.Password != "" {
		t.Fatalf("expected edit host modal closed and password wiped on lock, open=%v", m.sshWS.hostModal.Open)
	}
	if m.sshWS.exportModal.PreviewText != "" || m.sshWS.exportModal.PreviewResult != nil {
		t.Fatalf("expected secret export preview cleared on lock, got %q", m.sshWS.exportModal.PreviewText)
	}

	// Export preview & final export MUST refuse secret formats while locked
	for _, tc := range []struct {
		name           string
		format         sshcore.ExportFormat
		includeSecrets bool
	}{
		{"csv_secrets", sshcore.ExportFormatCSV, true},
		{"uri_secrets", sshcore.ExportFormatURI, true},
		{"json_secrets", sshcore.ExportFormatAgentDeckJSON, true},
		{"encrypted_vault", sshcore.ExportFormatAgentDeckEncrypted, false},
	} {
		m.sshWS.exportModal = sshExportModalState{
			Open:           true,
			Format:         tc.format,
			IncludeSecrets: tc.includeSecrets,
			Passphrase:     "exportpass123",
			ConfirmPass:    "exportpass123",
		}
		m.refreshSSHExportPreview()
		if m.sshWS.exportModal.ErrMsg == "" || m.sshWS.exportModal.PreviewText != "" || m.sshWS.exportModal.PreviewResult != nil {
			t.Fatalf("%s: expected refreshSSHExportPreview refused while locked, err=%q preview=%q res=%v",
				tc.name, m.sshWS.exportModal.ErrMsg, m.sshWS.exportModal.PreviewText, m.sshWS.exportModal.PreviewResult)
		}
		res, berr := m.buildFinalExportResult()
		if berr == nil || strings.Contains(res.Content, "SuperSecretPass") || res.Content != "" {
			t.Fatalf("%s: expected buildFinalExportResult refused while locked, err=%v contentLen=%d",
				tc.name, berr, len(res.Content))
		}
	}

	// Opening encrypted export modal while locked opens unlock modal instead
	m.sshWS.exportModal = sshExportModalState{}
	m.sshWS.vaultLockModal = sshVaultLockModalState{}
	m.openSSHExportModal(sshcore.ExportFormatAgentDeckEncrypted)
	if m.sshWS.exportModal.Open {
		t.Fatal("expected encrypted export modal NOT opened while vault locked")
	}
	if !m.sshWS.vaultLockModal.Open || m.sshWS.vaultLockModal.Mode != "unlock" {
		t.Fatalf("expected unlock modal opened, got %+v", m.sshWS.vaultLockModal)
	}

	// Starting tunnel while locked must open unlock modal and NOT start
	m.sshWS.vaultLockModal = sshVaultLockModalState{}
	m.toggleTunnelAsync(savedRule)
	if !m.sshWS.vaultLockModal.Open || m.sshWS.vaultLockModal.Mode != "unlock" {
		t.Fatalf("expected toggleTunnelAsync start blocked and unlock modal opened, got %+v", m.sshWS.vaultLockModal)
	}
	if m.sshWS.tunnels.IsRunning(savedRule.ID) {
		t.Fatal("expected tunnel NOT running while vault locked")
	}

	// Other credential-using entry points must be blocked while locked
	m.sshWS.hostModal = sshHostModalState{}
	m.openEditHostModal(savedHost)
	if m.sshWS.hostModal.Open || m.sshWS.hostModal.Password != "" {
		t.Fatal("expected openEditHostModal blocked while vault locked")
	}

	m.sshWS.keyVaultModal = sshKeyVaultModalState{}
	m.openKeyVaultModal()
	if m.sshWS.keyVaultModal.Open {
		t.Fatal("expected openKeyVaultModal blocked while vault locked")
	}

	m.QuickConnectSSH("deploy@10.10.20.30:22")
	if len(m.sshWS.tabs) != 0 || m.sshWS.hostModal.Open {
		t.Fatalf("expected QuickConnectSSH blocked while locked, tabs=%d hostModal=%v", len(m.sshWS.tabs), m.sshWS.hostModal.Open)
	}

	m.testSavedHostAsync(savedHost)
	if m.sshWS.testingHost[savedHost.ID] {
		t.Fatal("expected testSavedHostAsync blocked while vault locked")
	}

	m.testAllHostsAsync()
	if m.sshWS.batchTesting {
		t.Fatal("expected testAllHostsAsync blocked while vault locked")
	}

	m.testSSHHostsBatchAsync([]sshcore.HostProfile{savedHost})
	if m.sshWS.testingHost[savedHost.ID] {
		t.Fatal("expected testSSHHostsBatchAsync blocked while vault locked")
	}

	m.sshWS.clusterModal = sshClusterModalState{Open: true, Command: "uptime", Targets: []sshcore.HostProfile{savedHost}}
	m.startClusterRunnerAsync()
	if m.sshWS.clusterModal.Running || m.sshWS.clusterModal.ErrMsg == "" {
		t.Fatalf("expected cluster runner blocked while vault locked, running=%v err=%q", m.sshWS.clusterModal.Running, m.sshWS.clusterModal.ErrMsg)
	}

	m.sshWS.revProxyModal = sshRevProxyModalState{Open: true, HostID: savedHost.ID, LocalProxyAddr: "127.0.0.1:7890"}
	m.startRevProxyAsync()
	if m.sshWS.revProxyModal.ErrMsg == "" {
		t.Fatal("expected startRevProxyAsync blocked while vault locked")
	}

	m.loadSFTPDirAsync(savedHost.ID, "~")
	if m.sshWS.sftpErr == "" || len(m.sshWS.sftpEntries) != 0 {
		t.Fatalf("expected loadSFTPDirAsync blocked while locked, err=%q entries=%d", m.sshWS.sftpErr, len(m.sshWS.sftpEntries))
	}

	// ReconnectTab on an existing disconnected SSH tab must be blocked while locked
	disconnTab := &sshTerminalTab{
		ID:      "tab-locked-1",
		Kind:    "ssh",
		HostID:  savedHost.ID,
		Profile: &savedHost,
		widget:  newTerminalWidgetState(),
	}
	m.sshWS.tabs[disconnTab.ID] = disconnTab
	m.ReconnectTab(disconnTab)
	if disconnTab.Connecting || disconnTab.Connected {
		t.Fatal("expected ReconnectTab blocked while vault locked")
	}

	// connectNonSSHProtocolTabAsync must refuse while locked
	nonSSHTab := &sshTerminalTab{
		ID:     "tab-k8s-locked",
		Kind:   "k8s",
		widget: newTerminalWidgetState(),
	}
	m.connectNonSSHProtocolTabAsync(nonSSHTab, sshcore.HostProfile{Protocol: sshcore.ProtocolK8s, Host: "pod-0"})
	if nonSSHTab.Connecting || nonSSHTab.Connected {
		t.Fatal("expected connectNonSSHProtocolTabAsync blocked while locked")
	}

	// Unlock -> secret export succeeds again
	if !m.sshWS.vaultLock.Unlock("master1234") {
		t.Fatal("expected Unlock with valid master password to succeed")
	}
	m.sshWS.exportModal = sshExportModalState{
		Open:           true,
		Format:         sshcore.ExportFormatURI,
		IncludeSecrets: true,
	}
	res, err := m.buildFinalExportResult()
	if err != nil || !strings.Contains(res.Content, "SuperSecretPass") {
		t.Fatalf("expected unlocked export to succeed with secret, err=%v", err)
	}

	// 2. Demo mode: stopping an active tunnel while locked remains usable, while starting is blocked
	hDemo := newStubSSHHost(true)
	mDemo := New()
	if err := mDemo.Init(hDemo); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() { _ = mDemo.Shutdown(context.Background()) })

	if err := mDemo.sshWS.vaultLock.SetupPassword(nil, "demo1234", 15); err != nil {
		t.Fatalf("demo SetupPassword failed: %v", err)
	}
	mDemo.lockVaultNow()
	if !mDemo.sshWS.demoTunnelsOn["tun-vllm"] {
		t.Fatal("expected demo tunnel tun-vllm initially running")
	}
	var vllmRule sshcore.TunnelRule
	for _, r := range mDemo.sshWS.tunnelRules {
		if r.ID == "tun-vllm" {
			vllmRule = r
			break
		}
	}
	// Stopping active tunnel while locked MUST succeed
	mDemo.toggleTunnelAsync(vllmRule)
	if mDemo.sshWS.demoTunnelsOn["tun-vllm"] {
		t.Fatal("expected stopping active tunnel while locked to succeed")
	}
	// Starting it again while locked MUST be blocked
	mDemo.toggleTunnelAsync(vllmRule)
	if mDemo.sshWS.demoTunnelsOn["tun-vllm"] {
		t.Fatal("expected starting tunnel while locked to be blocked")
	}
}

func TestSSHBroadcastIsolationSelectedAndFolderConnect(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	// Record all pre-existing demo tabs AND open an unrelated local terminal tab
	preExisting := map[string]bool{}
	for id := range m.sshWS.tabs {
		preExisting[id] = true
	}
	if err := m.OpenLocalTerminalTab(host.TerminalLaunchRequest{Title: "Local Unrelated"}, ""); err != nil {
		t.Fatalf("OpenLocalTerminalTab failed: %v", err)
	}
	localTab := m.focusedTerminalTab()
	if localTab == nil {
		t.Fatal("expected local tab created")
	}
	preExisting[localTab.ID] = true

	// 1. Selected hosts with broadcast: MUST NOT set broadcastAll and MUST NOT include pre-existing/local tabs
	m.sshWS.selectedHostIDs = map[string]bool{
		"ssh-gpu-02": true,
		"ssh-api-01": true,
	}
	m.connectSelectedSSHHosts(true)

	if !m.sshWS.broadcastEnabled {
		t.Fatal("expected broadcastEnabled=true after connectSelectedSSHHosts(true)")
	}
	if m.sshWS.broadcastAll {
		t.Fatal("connectSelectedSSHHosts(true) must NEVER set broadcastAll=true")
	}
	if len(m.sshWS.broadcastMembers) != 2 {
		t.Fatalf("expected exactly 2 broadcastMembers for selected batch, got %d (%v)", len(m.sshWS.broadcastMembers), m.sshWS.broadcastMembers)
	}
	for id := range m.sshWS.broadcastMembers {
		if preExisting[id] {
			t.Fatalf("pre-existing tab %q leaked into selected broadcastMembers", id)
		}
	}
	targets := m.broadcastTargets(m.focusedTerminalTab())
	if len(targets) != 2 {
		t.Fatalf("expected exactly 2 broadcastTargets, got %d", len(targets))
	}
	for _, tab := range targets {
		if preExisting[tab.ID] {
			t.Fatalf("pre-existing tab %q leaked into broadcastTargets", tab.ID)
		}
	}

	// Typing in the unrelated local tab while scoped broadcast is active must stay isolated to localTab
	localTargets := m.broadcastTargets(localTab)
	if len(localTargets) != 1 || localTargets[0].ID != localTab.ID {
		t.Fatalf("expected unrelated local tab to stay isolated from scoped broadcast, got %d targets", len(localTargets))
	}

	// Opening another unrelated local tab during scoped broadcast must NOT auto-join broadcastMembers
	if err := m.OpenLocalTerminalTab(host.TerminalLaunchRequest{Title: "Second Local"}, ""); err != nil {
		t.Fatalf("OpenLocalTerminalTab #2 failed: %v", err)
	}
	localTab2 := m.focusedTerminalTab()
	if m.sshWS.broadcastMembers[localTab2.ID] {
		t.Fatal("newly opened unrelated local tab must not auto-join scoped broadcastMembers")
	}

	// 2. Folder connect with broadcast: MUST scope ONLY to the newly opened folder tabs
	beforeFolder := map[string]bool{}
	for id := range m.sshWS.tabs {
		beforeFolder[id] = true
	}
	m.connectSSHFolderAll("fld-gpu", "grid", true)
	if !m.sshWS.broadcastEnabled || m.sshWS.broadcastAll {
		t.Fatalf("expected broadcastEnabled=true and broadcastAll=false after connectSSHFolderAll, enabled=%v all=%v",
			m.sshWS.broadcastEnabled, m.sshWS.broadcastAll)
	}
	if len(m.sshWS.broadcastMembers) != 2 {
		t.Fatalf("expected 2 folder tabs in fld-gpu broadcastMembers, got %d", len(m.sshWS.broadcastMembers))
	}
	folderTargets := m.broadcastTargets(m.focusedTerminalTab())
	if len(folderTargets) != 2 {
		t.Fatalf("expected 2 folder broadcastTargets, got %d", len(folderTargets))
	}
	for _, tab := range folderTargets {
		if beforeFolder[tab.ID] {
			t.Fatalf("pre-existing tab %q leaked into folder broadcastTargets", tab.ID)
		}
		if tab.HostID != "ssh-gpu-01" && tab.HostID != "ssh-gpu-02" {
			t.Fatalf("unexpected host %q in fld-gpu broadcastTargets", tab.HostID)
		}
	}
}

func TestSSHAICopilotSanitizeControlAndEscapeSequences(t *testing.T) {
	poisoned := "echo hi\x1b[201~\r\nwhoami\x1b[200~\x1b]52;c;YWJj\x07\x1b]0;pwn\x1b\\\x1bPdcs\x1b\\\x1b_apc\x1b\\\x1b^pm\x1b\\\x1bXsos\x1b\\\x1bM\u009b201~\u009b31m\x00\x03\x04\x07\x08\x7f\u0080\u0085\u009f\u2028\u2029\t--ok"
	clean := sanitizeSingleLineShellCommand(poisoned)

	if clean == "" {
		t.Fatal("expected sanitized command to retain safe shell tokens")
	}
	if strings.Contains(clean, "201~") || strings.Contains(clean, "52;c;") || strings.Contains(clean, "dcs") || strings.Contains(clean, "apc") {
		t.Fatalf("escape sequence payload leaked into sanitized command: %q", clean)
	}
	for _, r := range clean {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '\u2028' || r == '\u2029' {
			t.Fatalf("control rune U+%04X leaked into sanitized command %q", r, clean)
		}
	}
	if !strings.Contains(clean, "echo hi") || !strings.Contains(clean, "whoami") || !strings.Contains(clean, "--ok") {
		t.Fatalf("unexpected sanitized command output: %q", clean)
	}

	// Verify ExtractCommandFromAIResponse strips escape sequences from fenced code blocks and inline code
	fenced := "Run this:\n```bash\ndf -h\x1b[201~\u009b201~\u2028\x03\n```"
	if got := ExtractCommandFromAIResponse(fenced); got != "df -h" {
		t.Fatalf("ExtractCommandFromAIResponse(fenced) = %q, want %q", got, "df -h")
	}
	inline := "Try `uptime\x1b]0;evil\x07\x1b[201~` now"
	if got := ExtractCommandFromAIResponse(inline); got != "uptime" {
		t.Fatalf("ExtractCommandFromAIResponse(inline) = %q, want %q", got, "uptime")
	}

	// Verify insertAIGeneratedCommandToTerminal sanitizes right before pasting and never appends CR/LF
	h := newStubSSHHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	stream := newPipeTermStream()
	tab := &sshTerminalTab{
		ID:        "ai-term-1",
		Kind:      "ssh",
		Title:     "prod-1",
		HostID:    "h1",
		Connected: true,
		widget:    newTerminalWidgetState(),
	}
	tab.session = m.newBoundTermSession(tab, stream)
	m.sshWS.tabs[tab.ID] = tab
	m.sshWS.focusedTabID = tab.ID

	m.sshWS.aiCopilotModal = sshAICopilotModalState{
		Open:             true,
		HostID:           "h1",
		GeneratedCommand: "ls -la\x1b[201~\r\n\x1b]0;pwn\x07\u2028",
	}
	m.insertAIGeneratedCommandToTerminal()

	waitForCondition(t, 2*time.Second, func() bool {
		return strings.Contains(stream.writtenString(), "ls -la")
	}, "AI command pasted to terminal stream")

	written := stream.writtenString()
	if strings.ContainsAny(written, "\r\n") {
		t.Fatalf("AI insertion must NEVER append CR/LF, got %q", written)
	}
	if strings.Contains(written, "\x1b[201~") && !strings.HasSuffix(written, "\x1b[201~") {
		t.Fatalf("poisoned bracketed paste breakout found inside payload: %q", written)
	}
	if strings.Contains(written, "\x1b]0;pwn") || strings.ContainsRune(written, '\u2028') {
		t.Fatalf("unsanitized control payload written to terminal: %q", written)
	}
}

func TestSSHFolderDefaultsResolvedInTunnelAndTests(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	// ssh-gpu-02 lives in fld-gpu (child of fld-prod) with User="" and JumpHostID="" and InheritFolderDefaults=true.
	// Inherited values from fld-prod: User="deploy", JumpHostID="ssh-bastion", EnvTier="prod".
	var rawGPU2 sshcore.HostProfile
	for _, hostProf := range m.sshWS.hosts {
		if hostProf.ID == "ssh-gpu-02" {
			rawGPU2 = hostProf
			break
		}
	}
	if rawGPU2.ID == "" || rawGPU2.User != "" || rawGPU2.JumpHostID != "" {
		t.Fatalf("unexpected fixture ssh-gpu-02: %+v", rawGPU2)
	}

	// 1. testSavedHostAsync must resolve folder defaults
	delete(m.sshWS.testResults, rawGPU2.ID)
	m.testSavedHostAsync(rawGPU2)
	res, ok := m.sshWS.testResults[rawGPU2.ID]
	if !ok || !strings.Contains(res.Endpoint, "deploy@") || len(res.JumpChain) == 0 {
		t.Fatalf("expected testSavedHostAsync to resolve folder user & jump host, got %+v", res)
	}

	// 2. testHostModalConnectionAsync must resolve folder defaults
	m.openEditHostModal(rawGPU2)
	m.testHostModalConnectionAsync()
	if m.sshWS.hostModal.TestResult == nil || !strings.Contains(m.sshWS.hostModal.TestResult.Endpoint, "deploy@") {
		t.Fatalf("expected testHostModalConnectionAsync to resolve folder defaults, got %+v", m.sshWS.hostModal.TestResult)
	}

	// 3. testAllHostsAsync must resolve folder defaults
	delete(m.sshWS.testResults, rawGPU2.ID)
	m.testAllHostsAsync()
	resAll, ok := m.sshWS.testResults[rawGPU2.ID]
	if !ok || !strings.Contains(resAll.Endpoint, "deploy@") || len(resAll.JumpChain) == 0 {
		t.Fatalf("expected testAllHostsAsync to resolve folder defaults, got %+v", resAll)
	}

	// 4. ReconnectTab must resolve folder defaults onto tab.Profile
	rawCopy := rawGPU2
	tab := &sshTerminalTab{
		ID:      "tab-reconn-inherit",
		Kind:    "ssh",
		HostID:  rawGPU2.ID,
		Title:   rawGPU2.Name,
		Profile: &rawCopy,
		widget:  newTerminalWidgetState(),
	}
	m.sshWS.tabs[tab.ID] = tab
	m.ReconnectTab(tab)
	if tab.Profile == nil || tab.Profile.User != "deploy" || tab.Profile.JumpHostID != "ssh-bastion" || tab.Profile.EnvTier != "prod" {
		t.Fatalf("expected ReconnectTab to resolve folder defaults, got %+v", tab.Profile)
	}
}

func TestSSHK8sExecContainerModalRoundTrip(t *testing.T) {
	h := newStubSSHHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	initial := sshcore.HostProfile{
		Name:     "k8s-api",
		Protocol: sshcore.ProtocolK8s,
		Host:     "api-pod-0",
		ProtocolCfg: sshcore.ProtocolConfig{
			Exec: &sshcore.ExecTargetConfig{
				SSHHostID:   "jump-1",
				Container:   "sidecar-envoy",
				Namespace:   "production",
				Pod:         "api-pod-0",
				KubeContext: "prod-eks",
				Shell:       "/bin/bash",
			},
		},
	}
	saved, err := m.sshWS.store.SaveHost(initial)
	if err != nil {
		t.Fatalf("SaveHost K8s failed: %v", err)
	}
	m.reloadSSHStoreLocked()

	m.openEditHostModal(saved)
	if m.sshWS.hostModal.ExecContainer != "sidecar-envoy" {
		t.Fatalf("openEditHostModal ExecContainer = %q, want %q", m.sshWS.hostModal.ExecContainer, "sidecar-envoy")
	}

	// Modify container in modal and commit back to store
	m.sshWS.hostModal.ExecContainer = "main-app"
	built := m.buildHostProfileFromModal(&m.sshWS.hostModal)
	if built.ProtocolCfg.Exec == nil || built.ProtocolCfg.Exec.Container != "main-app" {
		t.Fatalf("buildHostProfileFromModal dropped K8s Exec.Container: %+v", built.ProtocolCfg.Exec)
	}

	m.commitHostModal()
	if m.sshWS.hostModal.ErrMsg != "" {
		t.Fatalf("commitHostModal failed: %s", m.sshWS.hostModal.ErrMsg)
	}

	reloaded, ok := m.findSSHHost(saved.ID)
	if !ok || reloaded.ProtocolCfg.Exec == nil || reloaded.ProtocolCfg.Exec.Container != "main-app" {
		t.Fatalf("reloaded K8s host missing Exec.Container: ok=%v exec=%+v", ok, reloaded.ProtocolCfg.Exec)
	}
}

func TestSSHSharedCatalogFolderInheritanceAndJumpClone(t *testing.T) {
	h := newStubSSHHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	m.sshWS.sharedCatalog = &sshcore.SharedSessionCatalog{
		Name:     "Platform Team",
		ReadOnly: true,
		Folders: []sshcore.Folder{
			{
				ID:                "sh-fld-prod",
				Name:              "Prod",
				DefaultEnvTier:    "prod",
				DefaultUser:       "ops",
				DefaultJumpHostID: "sh-bastion",
			},
			{
				ID:          "sh-fld-bastion",
				Name:        "Bastions",
				DefaultUser: "jumpuser",
			},
		},
		Hosts: []sshcore.HostProfile{
			{
				ID:                    "sh-bastion",
				FolderID:              "sh-fld-bastion",
				Name:                  "shared-bastion",
				Protocol:              sshcore.ProtocolSSH,
				Host:                  "bastion.team.internal",
				Port:                  2222,
				InheritFolderDefaults: true,
			},
			{
				ID:                    "sh-app-1",
				FolderID:              "sh-fld-prod",
				Name:                  "shared-app-1",
				Protocol:              sshcore.ProtocolSSH,
				Host:                  "10.50.0.10",
				Port:                  22,
				InheritFolderDefaults: true,
			},
			{
				ID:                    "sh-app-2",
				FolderID:              "sh-fld-prod",
				Name:                  "shared-app-2",
				Protocol:              sshcore.ProtocolSSH,
				Host:                  "10.50.0.11",
				Port:                  22,
				InheritFolderDefaults: true,
			},
		},
	}

	shApp1 := m.sshWS.sharedCatalog.Hosts[1]
	shApp2 := m.sshWS.sharedCatalog.Hosts[2]

	// 1. Direct connect resolution translates shared folder defaults + shared jump host into standalone ProxyCommand
	resolved := m.resolveSharedCatalogHost(shApp1)
	if resolved.User != "ops" || resolved.EnvTier != "prod" {
		t.Fatalf("expected shared folder defaults inherited (user=ops, env=prod), got user=%q env=%q", resolved.User, resolved.EnvTier)
	}
	if resolved.FolderID != "" || resolved.InheritFolderDefaults {
		t.Fatalf("expected resolved shared host detached from local folders, got folderID=%q inherit=%v", resolved.FolderID, resolved.InheritFolderDefaults)
	}
	if resolved.JumpHostID != "" || resolved.ProxyType != sshcore.ProxyCommand {
		t.Fatalf("expected unmatched shared jump translated to ProxyCommand, got jumpID=%q proxyType=%q", resolved.JumpHostID, resolved.ProxyType)
	}
	if !strings.Contains(resolved.ProxyCommand, "-W %h:%p") || !strings.Contains(resolved.ProxyCommand, "jumpuser@bastion.team.internal") || !strings.Contains(resolved.ProxyCommand, "-p 2222") {
		t.Fatalf("unexpected shared jump ProxyCommand: %q", resolved.ProxyCommand)
	}

	// 2. Cloning shared host bakes inherited defaults AND recursively clones shared jump host into managed store
	cloned1, ok := m.cloneSharedCatalogHost(shApp1)
	if !ok {
		t.Fatal("cloneSharedCatalogHost(shApp1) failed")
	}
	if cloned1.User != "ops" || cloned1.EnvTier != "prod" || cloned1.FolderID != "" || cloned1.InheritFolderDefaults {
		t.Fatalf("cloned shared host lost baked folder defaults: %+v", cloned1)
	}
	if cloned1.JumpHostID == "" || cloned1.JumpHostID == "sh-bastion" {
		t.Fatalf("expected cloned1.JumpHostID wired to managed cloned jump host, got %q", cloned1.JumpHostID)
	}
	managedJump, foundJump := m.findSSHHost(cloned1.JumpHostID)
	if !foundJump || managedJump.User != "jumpuser" || managedJump.Host != "bastion.team.internal" || managedJump.Port != 2222 {
		t.Fatalf("expected recursively cloned managed jump host with baked user=jumpuser, found=%v host=%+v", foundJump, managedJump)
	}

	// 3. Cloning second shared host reuses existing managed bastion instead of duplicating it
	hostsBefore := len(m.sshWS.hosts)
	cloned2, ok := m.cloneSharedCatalogHost(shApp2)
	if !ok {
		t.Fatal("cloneSharedCatalogHost(shApp2) failed")
	}
	if cloned2.JumpHostID != managedJump.ID {
		t.Fatalf("expected cloned2 to reuse managed jump host %q, got %q", managedJump.ID, cloned2.JumpHostID)
	}
	if len(m.sshWS.hosts) != hostsBefore+1 {
		t.Fatalf("expected exactly +1 host (reusing bastion), before=%d after=%d", hostsBefore, len(m.sshWS.hosts))
	}

	// 4. After bastion exists locally, resolveSharedCatalogHost links directly to local managed bastion ID
	resolvedAfter := m.resolveSharedCatalogHost(shApp1)
	if resolvedAfter.JumpHostID != managedJump.ID {
		t.Fatalf("expected resolveSharedCatalogHost to match local bastion %q, got %q", managedJump.ID, resolvedAfter.JumpHostID)
	}
}

func TestSSHPermanentTreeSortOnlineFirst(t *testing.T) {
	h := newStubSSHHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	hA, err := m.sshWS.store.SaveHost(sshcore.HostProfile{Name: "alpha", Host: "10.0.0.1", SortOrder: 10})
	if err != nil {
		t.Fatalf("save alpha: %v", err)
	}
	hB, err := m.sshWS.store.SaveHost(sshcore.HostProfile{Name: "beta", Host: "10.0.0.2", SortOrder: 20})
	if err != nil {
		t.Fatalf("save beta: %v", err)
	}
	hG, err := m.sshWS.store.SaveHost(sshcore.HostProfile{Name: "gamma", Host: "10.0.0.3", SortOrder: 30})
	if err != nil {
		t.Fatalf("save gamma: %v", err)
	}
	m.reloadSSHStoreLocked()

	m.sshWS.activeHostIDs[hG.ID] = true
	m.applySSHTreeSortMode(sshcore.TreeSortOnline, true)

	reloaded, err := m.sshWS.store.ListHosts()
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}
	orders := map[string]int{}
	for _, item := range reloaded {
		orders[item.ID] = item.SortOrder
	}
	if !(orders[hG.ID] < orders[hA.ID] && orders[hG.ID] < orders[hB.ID]) {
		t.Fatalf("expected online host gamma to have smallest permanent SortOrder, got gamma=%d alpha=%d beta=%d",
			orders[hG.ID], orders[hA.ID], orders[hB.ID])
	}
}

func TestSSHVaultActivityTouchResetsIdleLock(t *testing.T) {
	h := newStubSSHHost(true)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	if err := m.sshWS.vaultLock.SetupPassword(nil, "master1234", 15); err != nil {
		t.Fatalf("SetupPassword failed: %v", err)
	}

	tab := m.focusedTerminalTab()
	if tab == nil || tab.session == nil {
		t.Fatal("expected focused demo terminal tab")
	}

	start := m.vaultActivityTouches.Load()
	m.dispatchTerminalKey(tab, uv.KeyPressEvent{Code: vt.KeyEnter})
	m.dispatchTerminalText(tab, "ls")
	m.dispatchTerminalPaste(tab, "pwd")
	m.dispatchTerminalRaw(tab, []byte("x"))
	m.sendSSHCommand(tab, "echo ok", false, false)
	m.toggleSSHFolderExpanded("fld-prod")
	m.loadSFTPDirAsync("ssh-gpu-01", "/home/deploy")
	m.handleTerminalInput(tab, ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 12, Y: 12, Time: time.Now()})
	m.handleTerminalInput(tab, ui.InputEvent{Kind: ui.InputScroll, DY: -24, Time: time.Now()})
	m.handleTerminalInput(tab, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp, Time: time.Now()})

	afterDiscrete := m.vaultActivityTouches.Load()
	if afterDiscrete <= start+8 {
		t.Fatalf("expected discrete user events to touch vault activity, start=%d after=%d", start, afterDiscrete)
	}

	// PointerMove (60fps hover) must NOT touch vault activity
	m.handleTerminalInput(tab, ui.InputEvent{Kind: ui.InputPointerMove, X: 20, Y: 20, Time: time.Now()})
	if m.vaultActivityTouches.Load() != afterDiscrete {
		t.Fatalf("InputPointerMove must not touch vault activity, before=%d after=%d", afterDiscrete, m.vaultActivityTouches.Load())
	}

	// While locked, touchSSHVaultActivity must be a no-op and vault remains locked
	m.lockVaultNow()
	lockedCount := m.vaultActivityTouches.Load()
	m.touchSSHVaultActivity()
	if m.vaultActivityTouches.Load() != lockedCount || !m.sshWS.vaultLock.IsLocked() {
		t.Fatal("touchSSHVaultActivity must not advance activity or unlock while vault is locked")
	}
}

func TestSSHAutoArchiveLogsToFTSOnCloseExitReconnectShutdown(t *testing.T) {
	ftsPath := filepath.Join(t.TempDir(), "ssh_logs_fts.db")
	eng, err := storage.OpenSearchEngine("", ftsPath, false)
	if err != nil {
		t.Fatalf("OpenSearchEngine failed: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	baseHost := newStubSSHHost(false)
	baseHost.cfg.SSH.IndexLogsToFTS = true
	h := &hubStubSSHHost{
		stubSSHHost: baseHost,
		hub:         &storage.Hub{Search: eng},
	}

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}

	makeStreamTab := func(id, hostID, title string) (*sshTerminalTab, *pipeTermStream) {
		st := newPipeTermStream()
		tab := &sshTerminalTab{
			ID:        id,
			Kind:      "ssh",
			HostID:    hostID,
			HostName:  title,
			Title:     title,
			Connected: true,
			widget:    newTerminalWidgetState(),
		}
		tab.session = m.newBoundTermSession(tab, st)
		m.sshWS.tabs[tab.ID] = tab
		return tab, st
	}

	// 1. Archive on CloseTerminalPane + secret redaction
	tabClose, stClose := makeStreamTab("tab-close", "h-close", "node-close")
	stClose.feed("deploy_marker_close_alpha sk-proj-secret1234567890\r\n")
	waitForCondition(t, 2*time.Second, func() bool {
		return strings.Contains(tabClose.session.ExportTranscript(), "deploy_marker_close_alpha")
	}, "close tab transcript ready")
	m.CloseTerminalPane(tabClose.ID)

	waitForCondition(t, 3*time.Second, func() bool {
		return len(m.searchSSHLogsInFTS("deploy_marker_close_alpha")) == 1
	}, "FTS archive after CloseTerminalPane")
	if hits := m.searchSSHLogsInFTS("sk-proj-secret1234567890"); len(hits) != 0 {
		t.Fatalf("expected secret redacted from FTS index, got %d hits", len(hits))
	}

	// 2a. Archive on clean exit (OnExit(nil)) without duplicate archiving on CloseTerminalPane
	tabClean, stClean := makeStreamTab("tab-clean", "h-clean", "node-clean")
	stClean.feed("deploy_marker_clean_exit\r\n")
	waitForCondition(t, 2*time.Second, func() bool {
		return strings.Contains(tabClean.session.ExportTranscript(), "deploy_marker_clean_exit")
	}, "clean exit tab transcript ready")
	stClean.finish(nil)

	waitForCondition(t, 3*time.Second, func() bool {
		return len(m.searchSSHLogsInFTS("deploy_marker_clean_exit")) == 1
	}, "FTS archive after clean OnExit")
	m.CloseTerminalPane(tabClean.ID)
	time.Sleep(120 * time.Millisecond)
	if hits := m.searchSSHLogsInFTS("deploy_marker_clean_exit"); len(hits) != 1 {
		t.Fatalf("expected no duplicate FTS archive after clean exit + close, got %d hits", len(hits))
	}

	// 2b. Archive on unexpected disconnect / OnExit without duplicate archiving on subsequent CloseTerminalPane
	tabExit, stExit := makeStreamTab("tab-exit", "h-exit", "node-exit")
	stExit.feed("deploy_marker_exit_beta\r\n")
	waitForCondition(t, 2*time.Second, func() bool {
		return strings.Contains(tabExit.session.ExportTranscript(), "deploy_marker_exit_beta")
	}, "exit tab transcript ready")
	stExit.finish(errors.New("connection reset by peer"))

	waitForCondition(t, 3*time.Second, func() bool {
		return len(m.searchSSHLogsInFTS("deploy_marker_exit_beta")) == 1
	}, "FTS archive after OnExit disconnect")
	m.CloseTerminalPane(tabExit.ID)
	time.Sleep(120 * time.Millisecond)
	if hits := m.searchSSHLogsInFTS("deploy_marker_exit_beta"); len(hits) != 1 {
		t.Fatalf("expected no duplicate FTS archive after CloseTerminalPane, got %d hits", len(hits))
	}

	// 3. Archive before reconnectTab and reset logArchived for the next session
	tabReconn, stReconn := makeStreamTab("tab-reconn", "h-reconn", "node-reconn")
	stReconn.feed("deploy_marker_reconn_gamma\r\n")
	waitForCondition(t, 2*time.Second, func() bool {
		return strings.Contains(tabReconn.session.ExportTranscript(), "deploy_marker_reconn_gamma")
	}, "reconnect tab transcript ready")
	m.reconnectTab(tabReconn, false)
	if tabReconn.logArchived {
		t.Fatal("expected tab.logArchived reset to false on reconnectTab")
	}
	waitForCondition(t, 3*time.Second, func() bool {
		return len(m.searchSSHLogsInFTS("deploy_marker_reconn_gamma")) == 1
	}, "FTS archive before reconnectTab")

	// 4. Synchronous archive on Shutdown for still-open tabs
	tabShut, stShut := makeStreamTab("tab-shut", "h-shut", "node-shut")
	stShut.feed("deploy_marker_shutdown_delta\r\n")
	waitForCondition(t, 2*time.Second, func() bool {
		return strings.Contains(tabShut.session.ExportTranscript(), "deploy_marker_shutdown_delta")
	}, "shutdown tab transcript ready")
	if err := m.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if hits := m.searchSSHLogsInFTS("deploy_marker_shutdown_delta"); len(hits) != 1 {
		t.Fatalf("expected synchronous FTS archive on Shutdown, got %d hits", len(hits))
	}
}

func TestSSHEmptyFoldersAndMetadataExportImport(t *testing.T) {
	// 1. Live mode: store has ONLY empty nested folders (0 hosts)
	hSrc := newStubSSHHost(false)
	mSrc := New()
	if err := mSrc.Init(hSrc); err != nil {
		t.Fatalf("Init src failed: %v", err)
	}
	t.Cleanup(func() { _ = mSrc.Shutdown(context.Background()) })

	rootFld, err := mSrc.sshWS.store.SaveFolder(sshcore.Folder{Name: "Ops", DefaultEnvTier: "prod", DefaultUser: "deploy", Expanded: true})
	if err != nil {
		t.Fatalf("SaveFolder Ops failed: %v", err)
	}
	if _, err := mSrc.sshWS.store.SaveFolder(sshcore.Folder{Name: "EmptyLeaf", ParentID: rootFld.ID, Expanded: true}); err != nil {
		t.Fatalf("SaveFolder EmptyLeaf failed: %v", err)
	}
	mSrc.reloadSSHStoreLocked()

	if len(mSrc.sshWS.hosts) != 0 || len(mSrc.sshWS.folders) != 2 {
		t.Fatalf("unexpected fixture state: hosts=%d folders=%d", len(mSrc.sshWS.hosts), len(mSrc.sshWS.folders))
	}

	// Host-only format must still require hosts
	mSrc.sshWS.exportModal = sshExportModalState{Open: true, Format: sshcore.ExportFormatURI}
	if _, err := mSrc.buildFinalExportResult(); err == nil {
		t.Fatal("expected URI export to require at least 1 host")
	}

	// Folder-capable formats (AgentDeckJSON, MobaXterm, AgentDeckEncrypted) must succeed with 0 hosts
	mSrc.sshWS.exportModal = sshExportModalState{Open: true, Format: sshcore.ExportFormatMobaXterm}
	mobaRes, err := mSrc.buildFinalExportResult()
	if err != nil || !strings.Contains(mobaRes.Content, "EmptyLeaf") {
		t.Fatalf("expected MobaXterm export of empty folders to succeed, err=%v content=%q", err, mobaRes.Content)
	}

	mSrc.sshWS.exportModal = sshExportModalState{Open: true, Format: sshcore.ExportFormatAgentDeckJSON}
	jsonRes, err := mSrc.buildFinalExportResult()
	if err != nil || jsonRes.FolderCount != 2 {
		t.Fatalf("expected AgentDeckJSON export of empty folders to succeed, err=%v folders=%d", err, jsonRes.FolderCount)
	}

	// Import that empty-folder JSON backup into a fresh empty store
	hDst := newStubSSHHost(false)
	mDst := New()
	if err := mDst.Init(hDst); err != nil {
		t.Fatalf("Init dst failed: %v", err)
	}
	t.Cleanup(func() { _ = mDst.Shutdown(context.Background()) })

	buf := editor.NewBuffer(jsonRes.Content)
	mDst.sshWS.importModal = sshImportModalState{
		Open:            true,
		SourceTab:       0,
		PasteBuf:        buf,
		PasteEditor:     &editor.State{Buffer: buf},
		DuplicatePolicy: sshcore.DuplicateSkip,
	}
	mDst.refreshSSHImportPreview()
	if mDst.sshWS.importModal.ErrMsg != "" {
		t.Fatalf("refreshSSHImportPreview rejected empty-folder backup: %s", mDst.sshWS.importModal.ErrMsg)
	}
	mDst.commitImportModal()
	if mDst.sshWS.importModal.ErrMsg != "" || mDst.sshWS.importModal.Open {
		t.Fatalf("commitImportModal failed on empty-folder backup: err=%q open=%v", mDst.sshWS.importModal.ErrMsg, mDst.sshWS.importModal.Open)
	}
	if len(mDst.sshWS.folders) != 2 {
		t.Fatalf("expected 2 empty folders imported into fresh store, got %d", len(mDst.sshWS.folders))
	}

	// 2. Demo mode: applyDemoImportPreview imports empty folders when Items is empty
	hDemo := newStubSSHHost(true)
	mDemo := New()
	if err := mDemo.Init(hDemo); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() { _ = mDemo.Shutdown(context.Background()) })

	beforeFolders := len(mDemo.sshWS.folders)
	demoRes := mDemo.applyDemoImportPreview(sshcore.ImportPreview{
		DetectedFormat: sshcore.ImportFormatAgentDeckJSON,
		Folders:        []string{"NewEmptyRoot/NestedEmpty"},
	}, sshcore.DuplicateSkip)
	if demoRes.FoldersCreated != 2 || len(mDemo.sshWS.folders) != beforeFolders+2 {
		t.Fatalf("expected demo import to create 2 empty folders, created=%d before=%d after=%d",
			demoRes.FoldersCreated, beforeFolders, len(mDemo.sshWS.folders))
	}
}

func TestSSHDeepFolderTreeBeyondDepth32AndCycleGuard(t *testing.T) {
	h := newStubSSHHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	// Build a 40-level nested folder chain (depth > 32)
	parentID := ""
	for i := 0; i < 40; i++ {
		id := fmt.Sprintf("deep-fld-%02d", i)
		m.sshWS.folders = append(m.sshWS.folders, sshcore.Folder{
			ID:       id,
			ParentID: parentID,
			Name:     fmt.Sprintf("Level_%02d", i),
			Expanded: true,
		})
		m.sshWS.folderExpanded[id] = true
		parentID = id
	}
	m.sshWS.hosts = append(m.sshWS.hosts, sshcore.HostProfile{
		ID:       "deep-host-40",
		FolderID: parentID,
		Name:     "deep-node-40",
		Protocol: sshcore.ProtocolSSH,
		Host:     "10.40.0.1",
		Port:     22,
		User:     "root",
	})

	// 1. Recursive host counter must find the host at depth 40
	if got := m.countHostsInFolderRecursiveV2("deep-fld-00", "", "", "all", nil); got != 1 {
		t.Fatalf("countHostsInFolderRecursiveV2(deep-fld-00) = %d, want 1", got)
	}

	// 2. Render branch beyond depth 32 and confirm deep-host-40 appears in visibleHostIDs
	p := uikit.PaletteFor(true)
	var visibleIDs []string
	var anyDragging bool
	var hoverFold string
	tt := ui.NewTester(func(c *ui.Context) {
		visibleIDs = visibleIDs[:0]
		ui.Column(c).Fill().Children(func() {
			m.renderSSHFolderBranchV2(c, p, "", 0, map[string]bool{}, "", "", "all", &visibleIDs, &anyDragging, &hoverFold)
		})
	}, 400, 1200)
	tt.Frame()

	foundDeep := false
	for _, id := range visibleIDs {
		if id == "deep-host-40" {
			foundDeep = true
			break
		}
	}
	if !foundDeep {
		t.Fatalf("expected deep-host-40 at depth 40 to be rendered and visible, got visibleIDs=%v", visibleIDs)
	}

	// 3. Inject corrupted folder cycle -> both count and render must terminate cleanly without stack overflow
	m.sshWS.folders = append(m.sshWS.folders,
		sshcore.Folder{ID: "cyc-a", ParentID: "cyc-b", Name: "CycleA", Expanded: true},
		sshcore.Folder{ID: "cyc-b", ParentID: "cyc-a", Name: "CycleB", Expanded: true},
	)
	m.sshWS.folderExpanded["cyc-a"] = true
	m.sshWS.folderExpanded["cyc-b"] = true
	_ = m.countHostsInFolderRecursiveV2("cyc-a", "", "", "all", nil)

	ttCycle := ui.NewTester(func(c *ui.Context) {
		var ids []string
		var drag bool
		var hover string
		ui.Column(c).Fill().Children(func() {
			m.renderSSHFolderBranchV2(c, p, "cyc-a", 0, map[string]bool{}, "", "", "all", &ids, &drag, &hover)
		})
	}, 400, 600)
	ttCycle.Frame()
}

func TestSSHExternalConfigAndDemoReverseProxyHooks(t *testing.T) {
	// 1. Demo reverse proxy preserves scheme and credentials via BuildReverseProxyCommandsForProxy
	hDemo := newStubSSHHost(true)
	mDemo := New()
	if err := mDemo.Init(hDemo); err != nil {
		t.Fatalf("Init demo failed: %v", err)
	}
	t.Cleanup(func() { _ = mDemo.Shutdown(context.Background()) })

	mDemo.sshWS.revProxyModal = sshRevProxyModalState{
		Open:           true,
		HostID:         "ssh-gpu-01",
		LocalProxyAddr: "socks5://proxyuser:proxypass@127.0.0.1:7891",
		AutoInject:     false,
	}
	mDemo.startRevProxyAsync()
	sess, ok := mDemo.activeRevProxyForHost("ssh-gpu-01")
	if !ok {
		t.Fatal("expected demo reverse proxy session active")
	}
	if !strings.Contains(sess.ExportCmd, "socks5://") || !strings.Contains(sess.ExportCmd, "proxyuser:proxypass@") {
		t.Fatalf("expected demo reverse proxy ExportCmd to preserve scheme & auth, got %q", sess.ExportCmd)
	}

	// 2. Cloning external ~/.ssh/config entry uses ConvertExternalSSHConfigToProfileWithHosts
	hLive := newStubSSHHost(false)
	mLive := New()
	if err := mLive.Init(hLive); err != nil {
		t.Fatalf("Init live failed: %v", err)
	}
	t.Cleanup(func() { _ = mLive.Shutdown(context.Background()) })

	bastion, err := mLive.sshWS.store.SaveHost(sshcore.HostProfile{
		Name: "corp-jump",
		Host: "jump.corp.local",
		Port: 22,
		User: "jump",
	})
	if err != nil {
		t.Fatalf("SaveHost bastion failed: %v", err)
	}
	mLive.reloadSSHStoreLocked()

	mLive.cloneExternalSSHConfigHost(sshcore.ExternalSSHConfigHost{
		Alias:     "app-behind-jump",
		Host:      "10.20.30.40",
		Port:      22,
		User:      "ops",
		ProxyJump: "corp-jump",
	})
	var cloned sshcore.HostProfile
	for _, item := range mLive.sshWS.hosts {
		if item.Name == "app-behind-jump" {
			cloned = item
			break
		}
	}
	if cloned.ID == "" {
		t.Fatal("expected cloned external ssh config host in managed store")
	}
	if cloned.JumpHostID != bastion.ID {
		t.Fatalf("expected single-hop ProxyJump matched to managed bastion %q, got jumpHostID=%q proxyType=%q proxyCmd=%q",
			bastion.ID, cloned.JumpHostID, cloned.ProxyType, cloned.ProxyCommand)
	}
}

type mockSidebarReplacer struct {
	files        map[string]string
	failPosix    bool
	failOverwrite bool
	failStep     int
	renameCalls  int
}

func (m *mockSidebarReplacer) PosixRename(oldname, newname string) error {
	if m.failPosix {
		return errors.New("posix-rename unsupported")
	}
	return m.Rename(oldname, newname)
}

func (m *mockSidebarReplacer) Rename(oldname, newname string) error {
	m.renameCalls++
	if m.failStep > 0 && m.renameCalls == m.failStep {
		return errors.New("injected rename failure")
	}
	v, ok := m.files[oldname]
	if !ok {
		return os.ErrNotExist
	}
	if m.failOverwrite {
		if _, exists := m.files[newname]; exists {
			return errors.New("target exists")
		}
	}
	m.files[newname] = v
	delete(m.files, oldname)
	return nil
}

func (m *mockSidebarReplacer) Remove(p string) error {
	delete(m.files, p)
	return nil
}

func TestSSHSidebarSFTPSafeReplaceTarDefensePrefixVerifyAndExtEditPreserve(t *testing.T) {
	// 1. Issue #7: SSH sidebar sftpSafeReplaceRemoteFile rolls back original on rename failure (never loses both old & new)
	r1 := &mockSidebarReplacer{
		files:         map[string]string{"/srv/app.conf": "OLD_DATA", "/srv/.tmp": "NEW_DATA"},
		failPosix:     true,
		failOverwrite: true,
		failStep:      3, // 1: tmp->dst (exists), 2: dst->bak (ok), 3: tmp->dst (fail), 4: bak->dst (rollback ok)
	}
	if err := sftpSafeReplaceRemoteFile(r1, "/srv/.tmp", "/srv/app.conf", true); err == nil {
		t.Fatal("expected error when staged rename fails")
	}
	if got := r1.files["/srv/app.conf"]; got != "OLD_DATA" {
		t.Fatalf("expected original file restored on sidebar replace failure, got %q (files=%v)", got, r1.files)
	}

	// Success via backup-rename when POSIX overwrite is unavailable
	r2 := &mockSidebarReplacer{
		files:         map[string]string{"/srv/app.conf": "OLD_DATA", "/srv/.tmp": "NEW_DATA"},
		failPosix:     true,
		failOverwrite: true,
	}
	if err := sftpSafeReplaceRemoteFile(r2, "/srv/.tmp", "/srv/app.conf", true); err != nil {
		t.Fatalf("expected backup-rename fallback to succeed, err=%v", err)
	}
	if got := r2.files["/srv/app.conf"]; got != "NEW_DATA" || len(r2.files) != 1 {
		t.Fatalf("unexpected post-replace files: %v", r2.files)
	}

	// 2. Issue #4: SSH sidebar verifyReaderPrefixMatch rejects mismatched prefix ("OLD" vs "NEW_CONTENT")
	match, err := verifyReaderPrefixMatch(context.Background(), strings.NewReader("NEW_CONTENT"), strings.NewReader("OLD"), 3)
	if err != nil || match {
		t.Fatalf("expected prefix mismatch for OLD vs NEW_CONTENT, got match=%v err=%v", match, err)
	}
	match2, err := verifyReaderPrefixMatch(context.Background(), strings.NewReader("NEW_CONTENT"), strings.NewReader("NEW"), 3)
	if err != nil || !match2 {
		t.Fatalf("expected prefix match for NEW vs NEW_CONTENT, got match=%v err=%v", match2, err)
	}

	// 3. Issue #3: SSH sidebar extractTarGzipSafe blocks writes through existing junction/symlink
	dest := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(dest, "sub")
	if runtime.GOOS == "windows" {
		if out, cerr := exec.Command("cmd.exe", "/c", "mklink", "/J", link, outside).CombinedOutput(); cerr != nil {
			t.Fatalf("mklink /J failed: %v %s", cerr, out)
		}
		defer os.Remove(link)
	} else {
		if serr := os.Symlink(outside, link); serr != nil {
			t.Fatalf("Symlink failed: %v", serr)
		}
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "sub/escape.txt", Mode: 0o600, Size: 6}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write([]byte("ESCAPE"))
	_ = tw.Close()
	_ = gz.Close()
	if err := extractTarGzipSafe(context.Background(), bytes.NewReader(buf.Bytes()), dest, "", nil); err == nil {
		t.Fatal("expected SSH sidebar extractTarGzipSafe to reject junction/symlink escape")
	}
	if _, serr := os.Stat(filepath.Join(outside, "escape.txt")); !os.IsNotExist(serr) {
		t.Fatalf("file escaped outside destination via junction/symlink: stat err=%v", serr)
	}

	// 4. Issue #6: SSH sidebar sftpExternalEditManager.StopSessionPreserved keeps unsynced local changes
	mgr := sftpNewExternalEditManager()
	mgr.baseTempDir = t.TempDir()
	mgr.pollInterval = time.Hour
	mgr.launchFn = func(string, string) error { return nil }
	mgr.opsFactory = func(*sftpManager, *sshcore.Lease) remoteFileOps {
		return remoteFileOps{
			resolvePath: func(_ context.Context, p string) (string, error) { return p, nil },
			readFile:    func(context.Context, string) ([]byte, time.Time, error) { return []byte("orig"), time.Now(), nil },
		}
	}
	sess, err := mgr.OpenForExternalEdit(context.Background(), nil, nil, "h1", "/etc/demo.conf", "code", nil, nil)
	if err != nil {
		t.Fatalf("OpenForExternalEdit failed: %v", err)
	}
	if err := os.WriteFile(sess.LocalPath, []byte("unsynced sidebar edit"), 0o600); err != nil {
		t.Fatal(err)
	}
	preservedPath, preserved := mgr.StopSessionPreserved(sess.ID)
	if !preserved || preservedPath != sess.LocalPath {
		t.Fatalf("expected unsynced sidebar edit preserved, got preserved=%v path=%q want=%q", preserved, preservedPath, sess.LocalPath)
	}
	if data, rerr := os.ReadFile(sess.LocalPath); rerr != nil || string(data) != "unsynced sidebar edit" {
		t.Fatalf("expected unsynced local file intact, data=%q err=%v", string(data), rerr)
	}
}
