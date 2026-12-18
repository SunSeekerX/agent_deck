package ui

import (
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	clusterRunSeq    atomic.Uint64
	revProxyDetectSq atomic.Uint64
	demoRevProxyMu   sync.Mutex
	demoRevProxies   = map[string]sshcore.ReverseProxySession{}
)

// --- Non-SSH interactive protocol connections (Serial / Telnet / Docker / K8s) ---

func (a *Module) connectNonSSHProtocolTabAsync(tab *sshTerminalTab, prof sshcore.HostProfile) {
	ws := a.sshWS
	if ws == nil || tab == nil {
		return
	}
	if a.isSSHVaultLocked() {
		tab.Connecting = false
		tab.Connected = false
		tab.StatusText = i18n.T("t_ssh_vault_locked_desc")
		a.guardSSHVaultLocked()
		return
	}
	a.touchSSHVaultActivity()
	prof, _ = a.resolveEffectiveHostWithSecrets(prof, ws.folders)
	proto := prof.EffectiveProtocol()
	cols, rows := 100, 30
	if tab.widget != nil && tab.widget.lastCols >= 20 && tab.widget.lastRows >= 8 {
		cols, rows = tab.widget.lastCols, tab.widget.lastRows
	}

	// Copy main-thread state before spawning background goroutine
	termProfile := a.hostConfig().TerminalProfile
	autoRecordLog := a.sshCfg.AutoRecordLog
	canWrite := a.isWritable() && ws.store != nil
	pool := ws.pool
	store := ws.store

	var (
		jumpHost    sshcore.HostProfile
		hasJumpHost bool
		execSSHID   string
	)
	if (proto == sshcore.ProtocolDocker || proto == sshcore.ProtocolK8s) && prof.ProtocolCfg.Exec != nil {
		execSSHID = strings.TrimSpace(prof.ProtocolCfg.Exec.SSHHostID)
		if execSSHID != "" {
			if rawHost, ok := a.findSSHHost(execSSHID); ok {
				jumpHost, _ = a.resolveEffectiveHostWithSecrets(rawHost, ws.folders)
				hasJumpHost = true
			}
		}
	}

	dialTimeout := prof.EffectiveConnectTimeout() + 10*time.Second
	tab.ConnectSeq++
	connSeq := tab.ConnectSeq
	timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), dialTimeout)
	dialCtx, releasePermit := ws.vaultLock.ConnectionContext(timeoutCtx)
	dialCancel := func() { timeoutCancel(); releasePermit() }
	tab.ConnectCancel = dialCancel

	go func() {
		deliveryPending := false
		defer func() {
			if !deliveryPending {
				dialCancel()
			}
		}()

		var (
			stream       termemu.Stream
			serialHandle *sshcore.SerialStream
			lease        *sshcore.Lease
			err          error
		)
		if err = dialCtx.Err(); err != nil {
			a.updateUI(func() {
				if a.sshWS == ws && !tab.UserClosed && ws.tabs[tab.ID] == tab && tab.ConnectSeq == connSeq {
					tab.ConnectCancel = nil
					tab.Connecting = false
					tab.Connected = false
					tab.StatusText = i18n.Tf("t_ssh_status_connect_failed", i18n.Args{"err": i18n.FormatError(err)})
				}
			})
			return
		}

		switch proto {
		case sshcore.ProtocolSerial:
			scfg := sshcore.SerialConfig{
				PortName:    prof.Host,
				BaudRate:    115200,
				DataBits:    8,
				StopBits:    1,
				Parity:      "none",
				FlowControl: "none",
			}
			if prof.ProtocolCfg.Serial != nil {
				scfg = *prof.ProtocolCfg.Serial
				if strings.TrimSpace(scfg.PortName) == "" {
					scfg.PortName = prof.Host
				}
			}
			serialHandle, err = sshcore.OpenSerialStream(scfg)
			if err == nil {
				stream = serialHandle
			}

		case sshcore.ProtocolTelnet:
			stream, err = sshcore.OpenTelnetStream(dialCtx, prof.Host, prof.EffectivePort(), cols, rows)

		case sshcore.ProtocolDocker, sshcore.ProtocolK8s:
			execCfg := sshcore.ExecTargetConfig{}
			if prof.ProtocolCfg.Exec != nil {
				execCfg = *prof.ProtocolCfg.Exec
			}
			if proto == sshcore.ProtocolDocker && strings.TrimSpace(execCfg.Container) == "" {
				execCfg.Container = prof.Host
			}
			if proto == sshcore.ProtocolK8s && strings.TrimSpace(execCfg.Pod) == "" {
				execCfg.Pod = prof.Host
			}

			if execSSHID != "" {
				if !hasJumpHost || pool == nil {
					err = i18n.NewError("t_err_ssh_exec_host_not_found", "Target SSH host for remote container exec was not found", nil, nil)
				} else {
					lease, err = pool.Acquire(dialCtx, jumpHost)
					if err == nil {
						if dialCtx.Err() != nil {
							pool.Release(lease.HostID, true)
							lease = nil
							err = dialCtx.Err()
						} else {
							stream, err = sshcore.OpenRemoteExecStream(dialCtx, lease, execCfg, proto, cols, rows)
							if err != nil {
								pool.Release(lease.HostID, true)
								lease = nil
							}
						}
					}
				}
			} else {
				bin, args, berr := sshcore.BuildLocalExecArgs(execCfg, proto)
				if berr != nil {
					err = berr
				} else {
					cmdLine := formatLocalExecCommand(termProfile, bin, args)
					stream, err = termemu.OpenLocalStream(termemu.LocalShellOptions{
						Command: cmdLine,
						Profile: termProfile,
						Cols:    cols,
						Rows:    rows,
					})
				}
			}

		default:
			err = i18n.NewError("t_err_ssh_exec_unsupported_kind", "Unsupported protocol: {kind}", i18n.Args{"kind": proto}, nil)
		}

		if err != nil {
			a.updateUI(func() {
				if a.sshWS != ws || tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq {
					return
				}
				tab.ConnectCancel = nil
				tab.Connecting = false
				tab.Connected = false
				tab.StatusText = i18n.Tf("t_ssh_status_connect_failed", i18n.Args{"err": i18n.FormatError(err)})
				a.pushToast(i18n.T("t_ssh_toast_connect_failed"), prof.Name+" · "+i18n.FormatError(err), "error")
			})
			return
		}

		if dialCtx.Err() != nil {
			_ = stream.Close()
			if lease != nil && pool != nil {
				pool.Release(lease.HostID, true)
			}
			a.updateUI(func() {
				if a.sshWS == ws && !tab.UserClosed && ws.tabs[tab.ID] == tab && tab.ConnectSeq == connSeq {
					tab.ConnectCancel = nil
					tab.Connecting = false
					tab.Connected = false
					tab.StatusText = i18n.Tf("t_ssh_status_connect_failed", i18n.Args{"err": i18n.FormatError(dialCtx.Err())})
				}
			})
			return
		}

		sess := a.newBoundTermSession(tab, stream)
		stopPendingClose := context.AfterFunc(dialCtx, func() { _ = sess.Close() })
		if autoRecordLog {
			a.startTabSessionLogQuiet(tab, sess)
		}
		if canWrite && prof.ID != "" {
			_ = store.TouchHostUsed(prof.ID, prof.OSFamily)
		}

		deliveryPending = true
		a.updateUI(func() {
			defer dialCancel()
			stillPending := stopPendingClose()
			if !stillPending || dialCtx.Err() != nil || a.sshWS != ws || tab.UserClosed || ws.tabs[tab.ID] != tab || tab.ConnectSeq != connSeq || a.isSSHVaultLocked() {
				_ = sess.Close()
				if lease != nil && pool != nil {
					pool.Release(lease.HostID, true)
				}
				if a.sshWS == ws && !tab.UserClosed && ws.tabs[tab.ID] == tab && tab.ConnectSeq == connSeq {
					tab.ConnectCancel = nil
					tab.Connecting = false
					tab.Connected = false
					tab.StatusText = i18n.Tf("t_ssh_status_connect_failed", i18n.Args{"err": i18n.FormatError(context.Canceled)})
				}
				return
			}
			tab.ConnectCancel = nil
			tab.Lease = lease
			tab.serialStream = serialHandle
			tab.session = sess
			tab.Connecting = false
			tab.Connected = true
			tab.ReconnectAttempt = 0
			tab.StatusText = i18n.Tf("t_ssh_proto_connected_status", i18n.Args{"proto": strings.ToUpper(string(proto))})
			if prof.ID != "" {
				ws.activeHostIDs[prof.ID] = true
				ws.treeRev++
			}
			a.syncTickAtomics()
			a.syncTerminalVisibility()
			a.focusTerminalWidget(tab)
			if strings.TrimSpace(prof.AutoMacroID) != "" {
				a.runAutoMacroAfterConnect(tab, prof.AutoMacroID)
			}
		})
	}()
}

func formatLocalExecCommand(profile, bin string, args []string) string {
	prof := strings.ToLower(strings.TrimSpace(profile))
	switch prof {
	case "cmd":
		parts := make([]string, 0, 1+len(args))
		parts = append(parts, quoteCmdArg(bin))
		for _, arg := range args {
			parts = append(parts, quoteCmdArg(arg))
		}
		return strings.Join(parts, " ")
	case "wsl":
		parts := make([]string, 0, 1+len(args))
		parts = append(parts, quotePOSIXSingle(bin))
		for _, arg := range args {
			parts = append(parts, quotePOSIXSingle(arg))
		}
		return strings.Join(parts, " ")
	default:
		// PowerShell / pwsh safe call expression
		parts := make([]string, 0, 2+len(args))
		parts = append(parts, "&", quotePowerShellSingle(bin))
		for _, arg := range args {
			parts = append(parts, quotePowerShellSingle(arg))
		}
		return strings.Join(parts, " ")
	}
}

func quotePowerShellSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func quotePOSIXSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quoteCmdArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"&|<>^") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// --- One-click reverse proxy injection ---

func (a *Module) activeRevProxyForHost(hostID string) (sshcore.ReverseProxySession, bool) {
	ws := a.sshWS
	if ws == nil || strings.TrimSpace(hostID) == "" {
		return sshcore.ReverseProxySession{}, false
	}
	if a.isDemo() {
		demoRevProxyMu.Lock()
		defer demoRevProxyMu.Unlock()
		sess, ok := demoRevProxies[hostID]
		return sess, ok
	}
	if ws.revProxyMgr == nil {
		return sshcore.ReverseProxySession{}, false
	}
	return ws.revProxyMgr.Active(hostID)
}

func (a *Module) openRevProxyModal(hostID string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	if strings.TrimSpace(hostID) == "" {
		if ft := a.focusedTerminalTab(); ft != nil && ft.Kind == "ssh" && ft.HostID != "" {
			hostID = ft.HostID
		} else {
			hostID = ws.selectedHostID
		}
	}
	prefill := ""
	if sess, ok := a.activeRevProxyForHost(hostID); ok {
		prefill = sess.LocalProxyAddr
	}
	ws.revProxyModal = sshRevProxyModalState{
		Open:           true,
		HostID:         hostID,
		LocalProxyAddr: prefill,
		AutoInject:     true,
	}
	if prefill == "" {
		if a.isDemo() {
			ws.revProxyModal.LocalProxyAddr = "127.0.0.1:7890"
			return
		}
		a.detectRevProxyLocalAddrAsync(true)
	}
}

func (a *Module) detectRevProxyLocalAddrAsync(silent bool) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.isDemo() {
		ws.revProxyModal.LocalProxyAddr = "127.0.0.1:7890"
		ws.revProxyModal.ErrMsg = ""
		if !silent {
			a.pushToast(i18n.T("t_ssh_revproxy_detected_title"), "127.0.0.1:7890", "info")
		}
		return
	}
	seq := revProxyDetectSq.Add(1)
	go func() {
		detected := sshcore.DetectLocalProxyAddr()
		a.updateUI(func() {
			if a.sshWS != ws || !ws.revProxyModal.Open || revProxyDetectSq.Load() != seq {
				return
			}
			if detected != "" {
				if !silent || strings.TrimSpace(ws.revProxyModal.LocalProxyAddr) == "" {
					ws.revProxyModal.LocalProxyAddr = detected
				}
				ws.revProxyModal.ErrMsg = ""
				if !silent {
					a.pushToast(i18n.T("t_ssh_revproxy_detected_title"), detected, "success")
				}
			} else if !silent {
				ws.revProxyModal.ErrMsg = i18n.T("t_ssh_revproxy_detect_none")
			}
		})
	}()
}

func (a *Module) startRevProxyAsync() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.revProxyModal
	m.ErrMsg = ""
	if a.guardSSHVaultLocked() {
		m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
		return
	}
	a.touchSSHVaultActivity()
	hostID := strings.TrimSpace(m.HostID)
	localAddr := strings.TrimSpace(m.LocalProxyAddr)
	autoInject := m.AutoInject
	if hostID == "" {
		m.ErrMsg = i18n.T("t_ssh_toast_connect_host_first")
		return
	}

	if a.isDemo() {
		if localAddr == "" {
			localAddr = "127.0.0.1:7890"
			m.LocalProxyAddr = localAddr
		}
		remoteAddr := "127.0.0.1:43821"
		exportCmd, unsetCmd := sshcore.BuildReverseProxyCommandsForProxy(remoteAddr, localAddr)
		sess := sshcore.ReverseProxySession{
			HostID:         hostID,
			LocalProxyAddr: localAddr,
			RemoteAddr:     remoteAddr,
			RemotePort:     43821,
			ExportCmd:      exportCmd,
			UnsetCmd:       unsetCmd,
			StartedAt:      time.Now(),
		}
		demoRevProxyMu.Lock()
		demoRevProxies[hostID] = sess
		demoRevProxyMu.Unlock()
		if autoInject {
			a.sendCommandToHostTerminal(hostID, sess.ExportCmd, true)
		}
		a.pushToast(i18n.T("t_ssh_revproxy_started_title"), sess.RemoteAddr+" -> "+sess.LocalProxyAddr, "success")
		return
	}

	if ws.pool == nil {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		m.ErrMsg = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	if ws.revProxyMgr == nil {
		ws.revProxyMgr = sshcore.NewReverseProxyManager()
	}
	mgr := ws.revProxyMgr

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		sess, err := mgr.Start(ctx, lease, hostID, localAddr)
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			if err != nil {
				ws.revProxyModal.ErrMsg = i18n.FormatError(err)
				return
			}
			ws.revProxyModal.LocalProxyAddr = sess.LocalProxyAddr
			ws.revProxyModal.ErrMsg = ""
			if autoInject {
				a.sendCommandToHostTerminal(hostID, sess.ExportCmd, true)
			}
			a.pushToast(i18n.T("t_ssh_revproxy_started_title"), sess.RemoteAddr+" -> "+sess.LocalProxyAddr, "success")
		})
	}()
}

func (a *Module) stopRevProxy(hostID string, unsetInTerm bool) {
	ws := a.sshWS
	if ws == nil || strings.TrimSpace(hostID) == "" {
		return
	}
	_, defaultUnset := sshcore.BuildReverseProxyCommands("127.0.0.1:0")
	unsetCmd := defaultUnset
	if sess, ok := a.activeRevProxyForHost(hostID); ok && strings.TrimSpace(sess.UnsetCmd) != "" {
		unsetCmd = sess.UnsetCmd
	}

	if a.isDemo() {
		demoRevProxyMu.Lock()
		delete(demoRevProxies, hostID)
		demoRevProxyMu.Unlock()
	} else if ws.revProxyMgr != nil {
		ws.revProxyMgr.Stop(hostID)
	}

	if unsetInTerm && a.findTerminalTabForHost(hostID) != nil {
		a.sendCommandToHostTerminal(hostID, unsetCmd, true)
	}
	a.pushToast(i18n.T("t_ssh_revproxy_stopped_title"), "", "info")
}

// --- Visual tunnel topology card ---

func (a *Module) renderSSHTunnelTopologyDiagram(p uikit.Palette, r sshcore.TunnelRule, hostLabel string, running bool) {
	bind := a.maskHostOrDomain(firstNonEmpty(strings.TrimSpace(r.BindHost), "127.0.0.1"))
	target := a.maskHostOrDomain(firstNonEmpty(strings.TrimSpace(r.TargetHost), "127.0.0.1"))
	hostDisplay := uikit.TruncateText(firstNonEmpty(strings.TrimSpace(hostLabel), r.HostID, "SSH"), 14)

	var leftTag, leftAddr, arrow1, arrow2, rightTag, rightAddr string
	switch r.Mode {
	case sshcore.TunnelRemote:
		leftTag = i18n.T("t_ssh_tun_topo_local")
		leftAddr = fmt.Sprintf("%s:%d", target, r.TargetPort)
		arrow1 = "<-"
		arrow2 = "<-"
		rightTag = i18n.T("t_ssh_tun_topo_remote")
		rightAddr = fmt.Sprintf("%s:%d", bind, r.ListenPort)
	case sshcore.TunnelDynamic:
		leftTag = "SOCKS5"
		leftAddr = fmt.Sprintf("%s:%d", bind, r.ListenPort)
		arrow1 = "<->"
		arrow2 = "->"
		rightTag = i18n.T("t_ssh_tun_topo_any")
		rightAddr = "*:*"
	default:
		leftTag = i18n.T("t_ssh_tun_topo_local")
		leftAddr = fmt.Sprintf("%s:%d", bind, r.ListenPort)
		arrow1 = "->"
		arrow2 = "->"
		rightTag = i18n.T("t_ssh_tun_topo_target")
		rightAddr = fmt.Sprintf("%s:%d", target, r.TargetPort)
	}

	nodeBg := p.SurfaceSub
	nodeBorder := p.Border
	arrowCol := p.TextMuted
	midBg := p.SurfaceSub
	midBorder := p.Border
	midFg := p.TextSecondary
	if running {
		nodeBg = p.SuccessSoft
		nodeBorder = p.Success.Alpha(0.45)
		arrowCol = p.Success
		midBg = p.AccentSoft
		midBorder = p.AccentBorder
		midFg = p.Accent
	}

	renderNode := func(tag, addr string, bg, brd, tagFg style.Color) {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(4, 6), style.Gap(1), style.Radius(6), style.Background(bg), style.BorderWidth(1), style.BorderColor(brd)).Direction(ui.LeftToRight).Children(func() {

			ui.Text(tag).Style(style.FontSize(p.FS(8.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(tagFg), style.SingleLine(true))

			ui.Text(addr).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
		})
	}

	ui.Row().Key("tun-topo-"+r.ID).Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center)).Direction(ui.LeftToRight).Children(func() {
		renderNode(leftTag, leftAddr, nodeBg, nodeBorder, p.TextMuted)

		ui.Text(arrow1).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(arrowCol), style.SingleLine(true), style.NoShrink(true)).Direction(ui.LeftToRight)
		renderNode("SSH", hostDisplay, midBg, midBorder, midFg)

		ui.Text(arrow2).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(arrowCol), style.SingleLine(true), style.NoShrink(true)).Direction(ui.LeftToRight)
		renderNode(rightTag, rightAddr, nodeBg, nodeBorder, p.TextMuted)
	})
}

// --- Folder-level Cluster Runner ---

func (a *Module) openClusterRunnerForFolder(folderID string) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	a.cancelClusterRunner()

	rawHosts := sshcore.CollectFolderHostsRecursive(folderID, ws.folders, ws.hosts)
	folderByID := make(map[string]sshcore.Folder, len(ws.folders))
	for _, f := range ws.folders {
		folderByID[f.ID] = f
	}
	targets := make([]sshcore.HostProfile, 0, len(rawHosts))
	for _, h := range rawHosts {
		if h.EffectiveProtocol() != sshcore.ProtocolSSH {
			continue
		}
		eff, _ := sshcore.ResolveEffectiveHostWithMap(h, folderByID)
		targets = append(targets, eff)
	}
	if len(targets) == 0 {
		a.pushToast(i18n.T("t_ssh_cluster_title"), i18n.T("t_ssh_cluster_no_hosts"), "warning")
		return
	}

	label := i18n.T("t_ssh_cluster_all_hosts")
	if strings.TrimSpace(folderID) != "" {
		if crumb := sshcore.BuildFolderBreadcrumb(folderID, ws.folders); crumb != "" {
			label = crumb
		}
	}

	plan := sshcore.BuildClusterPlan(targets, false)
	ws.clusterModal = sshClusterModalState{
		Open:           true,
		FolderID:       folderID,
		FolderLabel:    label,
		Targets:        targets,
		TimeoutSecTxt:  "30",
		ConcurrencyTxt: "6",
		CanaryMode:     plan.ProdCount > 0 || len(targets) > 1,
		GroupedView:    len(targets) >= 3,
	}
}

func (a *Module) startClusterRunnerAsync() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.clusterModal
	if m.Running {
		return
	}
	m.ErrMsg = ""
	cmd := strings.TrimSpace(m.Command)
	if cmd == "" {
		m.ErrMsg = i18n.T("t_ssh_cluster_err_cmd_empty")
		return
	}
	if len(m.Targets) == 0 {
		m.ErrMsg = i18n.T("t_ssh_cluster_no_hosts")
		return
	}
	if a.guardSSHVaultLocked() {
		m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
		return
	}
	a.touchSSHVaultActivity()

	if !strings.EqualFold(strings.TrimSpace(a.sshCfg.DangerGuardMode), "off") {
		if match, dangerous := sshcore.DetectDangerousCommand(cmd); dangerous {
			a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_cluster_danger_title"),
				Message:      i18n.Tf("t_ssh_cluster_danger_msg", i18n.Args{"count": len(m.Targets), "pattern": match.Pattern, "cmd": uikit.TruncateText(cmd, 120)}),
				ConfirmLabel: i18n.T("t_ssh_danger_confirm_btn"),
				Danger:       true,
				OnConfirm:    func() { a.executeClusterRunnerConfirmed() },
			})
			return
		}
	}
	a.executeClusterRunnerConfirmed()
}

func (a *Module) executeClusterRunnerConfirmed() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.clusterModal
	if m.Running || len(m.Targets) == 0 {
		return
	}
	if a.guardSSHVaultLocked() {
		m.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
		return
	}
	a.touchSSHVaultActivity()
	cmd := strings.TrimSpace(m.Command)
	if cmd == "" {
		return
	}
	timeoutSec, _ := strconv.Atoi(strings.TrimSpace(m.TimeoutSecTxt))
	if timeoutSec <= 0 {
		timeoutSec = 30
	}
	if timeoutSec > 600 {
		timeoutSec = 600
	}
	conc, _ := strconv.Atoi(strings.TrimSpace(m.ConcurrencyTxt))
	if conc <= 0 {
		conc = 6
	}
	if conc > 32 {
		conc = 32
	}

	folderByID := make(map[string]sshcore.Folder, len(ws.folders))
	for _, f := range ws.folders {
		folderByID[f.ID] = f
	}
	targets := make([]sshcore.HostProfile, 0, len(m.Targets))
	for _, raw := range m.Targets {
		eff, _ := sshcore.ResolveEffectiveHostWithMap(raw, folderByID)
		targets = append(targets, eff)
	}
	initResults := make([]sshcore.ClusterHostResult, len(targets))
	for i, h := range targets {
		initResults[i] = sshcore.ClusterHostResult{
			HostID:   h.ID,
			HostName: firstNonEmpty(h.Name, h.Host),
			Endpoint: h.EndpointLabel(),
			ExitCode: -1,
			Done:     false,
		}
	}
	m.Results = initResults
	m.ExpandedHostID = ""
	m.ErrMsg = ""

	ctx, cancel := context.WithCancel(context.Background())
	m.Cancel = cancel
	m.Running = true
	seq := clusterRunSeq.Add(1)

	if a.isDemo() {
		go func() {
			defer cancel()
			var wg sync.WaitGroup
			for i, h := range targets {
				wg.Add(1)
				go func(idx int, host sshcore.HostProfile) {
					defer wg.Done()
					delay := time.Duration(140+(idx*110)%420) * time.Millisecond
					timer := time.NewTimer(delay)
					defer timer.Stop()
					select {
					case <-ctx.Done():
						return
					case <-a.stopCh:
						return
					case <-timer.C:
					}
					res := buildDemoClusterResult(host, cmd, delay.Milliseconds())
					a.updateUI(func() {
						if a.sshWS != ws || clusterRunSeq.Load() != seq {
							return
						}
						applyClusterHostResult(ws.clusterModal.Results, res)
					})
				}(i, h)
			}
			wg.Wait()
			a.updateUI(func() {
				if a.sshWS != ws || clusterRunSeq.Load() != seq {
					return
				}
				ws.clusterModal.Summary = sshcore.ClusterPhasedSummary{
					Results: ws.clusterModal.Results,
					Groups:  sshcore.GroupClusterResults(ws.clusterModal.Results),
				}
				ws.clusterModal.Running = false
				ws.clusterModal.Cancel = nil
				a.pushClusterSummaryToast(ws.clusterModal.Results)
			})
		}()
		return
	}

	pool := ws.pool
	auditPath := ""
	if dd := strings.TrimSpace(a.dataDir()); dd != "" {
		auditPath = filepath.Join(dd, "logs", "cluster_audit.jsonl")
	}
	opts := sshcore.ClusterPhasedOptions{
		ClusterExecOptions: sshcore.ClusterExecOptions{
			Command:     cmd,
			TimeoutSec:  timeoutSec,
			Concurrency: conc,
		},
		CanaryMode:              m.CanaryMode,
		StopOnCanaryFail:        true,
		MaxConsecutiveAuthFails: 3,
		AuditLogPath:            auditPath,
		RedactCommandInAudit:    true,
	}
	go func() {
		defer cancel()
		summary := sshcore.RunClusterPhased(ctx, pool, targets, opts, func(res sshcore.ClusterHostResult) {
			rCopy := res
			a.updateUI(func() {
				if a.sshWS != ws || clusterRunSeq.Load() != seq {
					return
				}
				applyClusterHostResult(ws.clusterModal.Results, rCopy)
			})
		})
		a.updateUI(func() {
			if a.sshWS != ws || clusterRunSeq.Load() != seq {
				return
			}
			ws.clusterModal.Results = summary.Results
			ws.clusterModal.Summary = summary
			ws.clusterModal.Running = false
			ws.clusterModal.Cancel = nil
			a.pushClusterSummaryToast(summary.Results)
		})
	}()
}

func applyClusterHostResult(results []sshcore.ClusterHostResult, res sshcore.ClusterHostResult) {
	for i := range results {
		if results[i].HostID == res.HostID {
			results[i] = res
			return
		}
	}
}

func buildDemoClusterResult(h sshcore.HostProfile, cmd string, durMs int64) sshcore.ClusterHostResult {
	low := strings.ToLower(cmd)
	out := fmt.Sprintf("[%s] executed: %s\nstatus=ok", firstNonEmpty(h.Name, h.Host), cmd)
	switch {
	case strings.Contains(low, "uname"):
		out = fmt.Sprintf("Linux %s 6.8.0-49-generic #49-Ubuntu SMP x86_64 GNU/Linux", firstNonEmpty(h.Name, h.Host))
	case strings.Contains(low, "uptime"):
		out = " 14:22:18 up 18 days,  6:12,  1 user,  load average: 1.42, 1.38, 1.29"
	case strings.Contains(low, "df"):
		out = "Filesystem      Size  Used Avail Use% Mounted on\n/dev/nvme0n1p2  980G  412G  519G  45% /"
	case strings.Contains(low, "nvidia-smi"):
		out = "0, NVIDIA H100 80GB HBM3, 34 %, 28410 MiB / 81559 MiB, 52 C"
	}
	return sshcore.ClusterHostResult{
		HostID:     h.ID,
		HostName:   firstNonEmpty(h.Name, h.Host),
		Endpoint:   h.EndpointLabel(),
		ExitCode:   0,
		Stdout:     out,
		DurationMs: durMs,
		Done:       true,
	}
}

func (a *Module) pushClusterSummaryToast(results []sshcore.ClusterHostResult) {
	okCnt, failCnt := 0, 0
	for _, r := range results {
		if r.Done && r.Err == "" && r.ExitCode == 0 {
			okCnt++
		} else {
			failCnt++
		}
	}
	kind := "success"
	if failCnt > 0 {
		kind = "warning"
	}
	a.pushToast(
		i18n.T("t_ssh_cluster_done_title"),
		i18n.Tf("t_ssh_cluster_done_summary", i18n.Args{"ok": okCnt, "fail": failCnt, "total": len(results)}),
		kind,
	)
}

func (a *Module) cancelClusterRunner() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	m := &ws.clusterModal
	if m.Cancel != nil {
		m.Cancel()
		m.Cancel = nil
	}
	if m.Running {
		m.Running = false
		clusterRunSeq.Add(1)
		a.pushToast(i18n.T("t_ssh_cluster_canceled"), "", "info")
	}
}

func (a *Module) copyClusterReportMarkdown() {
	ws := a.sshWS
	if ws == nil || len(ws.clusterModal.Results) == 0 {
		return
	}
	md := sshcore.FormatClusterReportMarkdown(ws.clusterModal.Command, ws.clusterModal.Results)
	a.copyTextToClipboard(i18n.T("t_ssh_cluster_report_label"), md)
}

func (a *Module) copyClusterReportTSV() {
	ws := a.sshWS
	if ws == nil || len(ws.clusterModal.Results) == 0 {
		return
	}
	tsv := sshcore.FormatClusterReportTSV(ws.clusterModal.Command, ws.clusterModal.Results)
	a.copyTextToClipboard(i18n.T("t_ssh_cluster_copy_tsv_btn"), tsv)
}

func (a *Module) copyClusterReportJSON() {
	ws := a.sshWS
	if ws == nil || len(ws.clusterModal.Results) == 0 {
		return
	}
	raw, err := sshcore.FormatClusterReportJSON(ws.clusterModal.Command, ws.clusterModal.Results)
	if err != nil {
		return
	}
	a.copyTextToClipboard(i18n.T("t_ssh_cluster_copy_json_btn"), string(raw))
}

func (a *Module) sendSerialBreakAsync(tab *sshTerminalTab) {
	if tab == nil || tab.serialStream == nil {
		return
	}
	st := tab.serialStream
	go func() {
		err := st.SendBreak(250 * time.Millisecond)
		a.updateUI(func() {
			if err != nil {
				a.pushToast(i18n.T("t_ssh_serial_break_btn"), i18n.FormatError(err), "error")
				return
			}
			a.pushToast(i18n.T("t_ssh_serial_break_btn"), i18n.T("t_ssh_serial_break_sent"), "success")
		})
	}()
}

// --- Portable temporary HTTP file share ---

func (a *Module) openHTTPShareModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	if ws.httpShare == nil {
		ws.httpShare = sshcore.NewHTTPShareServer()
	}
	m := &ws.httpShareModal
	m.Open = true
	m.ErrMsg = ""
	if strings.TrimSpace(m.PortTxt) == "" {
		m.PortTxt = "0"
	}
	if strings.TrimSpace(m.TTLMinTxt) == "" {
		m.TTLMinTxt = "30"
	}
	if !a.isDemo() {
		m.Status = ws.httpShare.Status()
	}
}

func (a *Module) pickHTTPSharePath(isDir bool) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if a.isDemo() {
		if isDir {
			ws.httpShareModal.LocalPath = `C:\workspace\releases`
		} else {
			ws.httpShareModal.LocalPath = `C:\workspace\releases\deploy_bundle.tar.gz`
		}
		return
	}
	if a.disableDesktop() {
		return
	}
	title := i18n.T("t_ssh_share_pick_file_title")
	if isDir {
		title = i18n.T("t_ssh_share_pick_dir_title")
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:    a.win(),
			Title:     title,
			Directory: isDir,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		picked := paths[0]
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			ws.httpShareModal.LocalPath = picked
			ws.httpShareModal.ErrMsg = ""
		})
	}()
}

func (a *Module) startHTTPShare() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	a.touchSSHVaultActivity()
	m := &ws.httpShareModal
	m.ErrMsg = ""
	lp := strings.TrimSpace(m.LocalPath)
	if lp == "" {
		m.ErrMsg = i18n.T("t_ssh_share_err_path_required")
		return
	}
	port, err := strconv.Atoi(firstNonEmpty(strings.TrimSpace(m.PortTxt), "0"))
	if err != nil || port < 0 || port > 65535 {
		m.ErrMsg = i18n.T("t_ssh_share_err_port_invalid")
		return
	}
	ttlMins, _ := strconv.Atoi(strings.TrimSpace(m.TTLMinTxt))
	if ttlMins <= 0 {
		ttlMins = 30
		m.TTLMinTxt = "30"
	}
	bindAddr := "127.0.0.1"
	if m.BindLAN {
		bindAddr = "0.0.0.0"
	}

	if a.isDemo() {
		var rawTok [16]byte
		_, _ = rand.Read(rawTok[:])
		tok := hex.EncodeToString(rawTok[:])
		actualPort := port
		if actualPort == 0 {
			actualPort = 18920
		}
		base := filepath.Base(lp)
		isDir := !strings.Contains(base, ".")
		suffix := "/s/" + tok + "/"
		if !isDir {
			suffix += url.PathEscape(base)
		}
		urls := []string{fmt.Sprintf("http://127.0.0.1:%d%s", actualPort, suffix)}
		if m.BindLAN {
			urls = append([]string{fmt.Sprintf("http://192.168.1.88:%d%s", actualPort, suffix)}, urls...)
		}
		curlCmd := fmt.Sprintf("curl -fLO %q", urls[0])
		wgetCmd := fmt.Sprintf("wget %q", urls[0])
		if isDir {
			curlCmd = fmt.Sprintf("curl -fL %q", urls[0])
			wgetCmd = fmt.Sprintf("wget -r -np -nH --cut-dirs=2 %q", urls[0])
		}
		m.Status = sshcore.HTTPShareStatus{
			Running:   true,
			SharePath: lp,
			IsDir:     isDir,
			Token:     tok,
			Port:      actualPort,
			BindAddr:  bindAddr,
			URLs:      urls,
			CurlCmd:   curlCmd,
			WgetCmd:   wgetCmd,
			ExpiresAt: time.Now().Add(time.Duration(ttlMins) * time.Minute),
			Downloads: 0,
		}
		a.pushToast(i18n.T("t_ssh_share_started_title"), urls[0], "success")
		return
	}

	if ws.httpShare == nil {
		ws.httpShare = sshcore.NewHTTPShareServer()
	}
	st, serr := ws.httpShare.Start(sshcore.HTTPShareConfig{
		LocalPath:  lp,
		BindAddr:   bindAddr,
		Port:       port,
		TTLMinutes: ttlMins,
	})
	if serr != nil {
		m.ErrMsg = i18n.FormatError(serr)
		return
	}
	m.Status = st
	primary := ""
	if len(st.URLs) > 0 {
		primary = st.URLs[0]
	}
	a.pushToast(i18n.T("t_ssh_share_started_title"), primary, "success")
}

func (a *Module) extendHTTPShare(mins int) {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if mins <= 0 {
		mins = 30
	}
	m := &ws.httpShareModal
	if a.isDemo() {
		if !m.Status.Running {
			return
		}
		base := m.Status.ExpiresAt
		if base.Before(time.Now()) {
			base = time.Now()
		}
		m.Status.ExpiresAt = base.Add(time.Duration(mins) * time.Minute)
		a.pushToast(i18n.T("t_ssh_share_extended_title"), fmt.Sprintf("+%dm", mins), "info")
		return
	}
	if ws.httpShare == nil {
		return
	}
	st := ws.httpShare.Extend(mins)
	m.Status = st
	if st.Running {
		a.pushToast(i18n.T("t_ssh_share_extended_title"), fmt.Sprintf("+%dm", mins), "info")
	}
}

func (a *Module) stopHTTPShare() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	if !a.isDemo() && ws.httpShare != nil {
		ws.httpShare.Stop()
	}
	ws.httpShareModal.Status = sshcore.HTTPShareStatus{}
	a.pushToast(i18n.T("t_ssh_share_stopped_title"), "", "info")
}

// --- Remote Systemd service actions ---

func (a *Module) runRemoteSystemdActionAsync(hostID, unit, action string) {
	ws := a.sshWS
	if ws == nil || strings.TrimSpace(hostID) == "" || strings.TrimSpace(unit) == "" {
		return
	}
	if a.isDemo() {
		if ws.inspectDrawer.Snap != nil && ws.inspectDrawer.Snap.HostID == hostID {
			for i := range ws.inspectDrawer.Snap.Services {
				if ws.inspectDrawer.Snap.Services[i].Unit == unit {
					if action == "stop" {
						ws.inspectDrawer.Snap.Services[i].Active = "inactive"
						ws.inspectDrawer.Snap.Services[i].Sub = "dead"
					} else {
						ws.inspectDrawer.Snap.Services[i].Active = "active"
						ws.inspectDrawer.Snap.Services[i].Sub = "running"
					}
				}
			}
		}
		a.pushToast("systemctl "+action, unit, "success")
		return
	}
	if ws.pool == nil {
		a.pushToast(i18n.T("t_ssh_toast_not_connected"), "", "warning")
		return
	}
	lease, ok := ws.pool.GetActiveLease(hostID)
	if !ok {
		a.pushToast(i18n.T("t_ssh_toast_not_connected"), "", "warning")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		err := sshcore.RunRemoteSystemdAction(ctx, lease, unit, action)
		a.updateUI(func() {
			if a.sshWS != ws {
				return
			}
			if err != nil {
				a.pushToast(i18n.T("t_ssh_inspect_action_failed"), i18n.FormatError(err), "error")
				return
			}
			a.pushToast("systemctl "+action, unit, "success")
			a.refreshSSHInspectAsync(hostID)
		})
	}()
}

// --- Master password vault lock ---

func (a *Module) isSSHVaultLocked() bool {
	return a != nil && a.sshWS != nil && a.sshWS.vaultLock != nil && a.sshWS.vaultLock.IsLocked()
}

func (a *Module) guardSSHVaultLocked() bool {
	if !a.isSSHVaultLocked() {
		return false
	}
	a.openVaultUnlockModal()
	a.pushToast(i18n.T("t_ssh_vault_locked_title"), i18n.T("t_ssh_vault_locked_desc"), "warning")
	return true
}

func (a *Module) touchSSHVaultActivity() {
	if a == nil || a.sshWS == nil || a.sshWS.vaultLock == nil {
		return
	}
	if a.sshWS.vaultLock.IsEnabled() && !a.sshWS.vaultLock.IsLocked() {
		a.sshWS.vaultLock.TouchActivity()
		a.vaultActivityTouches.Add(1)
	}
}

func (a *Module) onSSHVaultLocked() {
	if a == nil || a.sshWS == nil {
		return
	}
	ws := a.sshWS
	if ws.hostModal.Open && ws.hostModal.EditID != "" {
		a.cancelHostModalTest()
		ws.hostModal = sshHostModalState{}
	}
	if ws.keyVaultModal.Open {
		ws.keyVaultModal = sshKeyVaultModalState{}
	}
	if ws.exportModal.Open && exportNeedsVaultSecrets(ws.exportModal) {
		ws.exportModal.PreviewText = ""
		ws.exportModal.PreviewResult = nil
		ws.exportModal.Passphrase = ""
		ws.exportModal.ConfirmPass = ""
		ws.exportModal.ErrMsg = i18n.T("t_ssh_vault_locked_desc")
	}
}

func (a *Module) openVaultUnlockModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	ws.vaultLockModal = sshVaultLockModalState{
		Open: true,
		Mode: "unlock",
	}
}

func (a *Module) openVaultSetupModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	idle := 15
	if ws.vaultLock != nil && ws.vaultLock.IdleMinutes() > 0 {
		idle = ws.vaultLock.IdleMinutes()
	}
	ws.vaultLockModal = sshVaultLockModalState{
		Open:       true,
		Mode:       "setup",
		IdleMinTxt: strconv.Itoa(idle),
	}
}

func (a *Module) openVaultChangeModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	idle := 15
	if ws.vaultLock != nil {
		idle = ws.vaultLock.IdleMinutes()
	}
	ws.vaultLockModal = sshVaultLockModalState{
		Open:       true,
		Mode:       "change",
		IdleMinTxt: strconv.Itoa(idle),
	}
}

func (a *Module) openVaultDisableModal() {
	ws := a.sshWS
	if ws == nil {
		return
	}
	ws.vaultLockModal = sshVaultLockModalState{
		Open: true,
		Mode: "disable",
	}
}

func (a *Module) lockVaultNow() {
	ws := a.sshWS
	if ws == nil || ws.vaultLock == nil {
		return
	}
	if !ws.vaultLock.IsEnabled() {
		a.openVaultSetupModal()
		return
	}
	ws.vaultLock.Lock()
	a.onSSHVaultLocked()
	a.pushToast(i18n.T("t_ssh_vault_locked_now"), "", "info")
}

func (a *Module) submitVaultLockModal() {
	ws := a.sshWS
	if ws == nil || ws.vaultLock == nil {
		return
	}
	m := &ws.vaultLockModal
	m.ErrMsg = ""

	var store *sshcore.Store
	if !a.isDemo() {
		store = ws.store
	}

	switch m.Mode {
	case "unlock":
		if m.Password == "" {
			m.ErrMsg = i18n.T("t_ssh_vault_err_pw_empty")
			return
		}
		if !ws.vaultLock.Unlock(m.Password) {
			m.Password = ""
			m.ErrMsg = i18n.T("t_ssh_vault_err_pw_invalid")
			return
		}
		ws.vaultLockModal = sshVaultLockModalState{}
		a.pushToast(i18n.T("t_ssh_vault_unlocked_ok"), "", "success")

	case "setup":
		if len(m.Password) < 4 {
			m.ErrMsg = i18n.T("t_ssh_vault_err_pw_short")
			return
		}
		if m.Password != m.ConfirmPass {
			m.ErrMsg = i18n.T("t_ssh_vault_err_pw_mismatch")
			return
		}
		if !a.isDemo() {
			if ro := a.sshStorageReadOnlyErr(); ro != "" {
				m.ErrMsg = ro
				return
			}
		}
		idleMins, _ := strconv.Atoi(strings.TrimSpace(m.IdleMinTxt))
		if err := ws.vaultLock.SetupPassword(store, m.Password, idleMins); err != nil {
			m.ErrMsg = i18n.FormatError(err)
			return
		}
		ws.vaultLockModal = sshVaultLockModalState{}
		a.pushToast(i18n.T("t_ssh_vault_setup_ok"), "", "success")

	case "change":
		if m.OldPassword == "" {
			m.ErrMsg = i18n.T("t_ssh_vault_err_old_pw_empty")
			return
		}
		if len(m.Password) < 4 {
			m.ErrMsg = i18n.T("t_ssh_vault_err_pw_short")
			return
		}
		if m.Password != m.ConfirmPass {
			m.ErrMsg = i18n.T("t_ssh_vault_err_pw_mismatch")
			return
		}
		if !a.isDemo() {
			if ro := a.sshStorageReadOnlyErr(); ro != "" {
				m.ErrMsg = ro
				return
			}
		}
		if err := ws.vaultLock.ChangePassword(store, m.OldPassword, m.Password); err != nil {
			m.ErrMsg = i18n.FormatError(err)
			return
		}
		if strings.TrimSpace(m.IdleMinTxt) != "" {
			idleMins, _ := strconv.Atoi(strings.TrimSpace(m.IdleMinTxt))
			_ = ws.vaultLock.SetIdleMinutes(store, idleMins)
		}
		ws.vaultLockModal = sshVaultLockModalState{}
		a.pushToast(i18n.T("t_ssh_vault_changed_ok"), "", "success")

	case "disable":
		if m.Password == "" {
			m.ErrMsg = i18n.T("t_ssh_vault_err_pw_empty")
			return
		}
		if !a.isDemo() {
			if ro := a.sshStorageReadOnlyErr(); ro != "" {
				m.ErrMsg = ro
				return
			}
		}
		if err := ws.vaultLock.DisablePassword(store, m.Password); err != nil {
			m.ErrMsg = i18n.FormatError(err)
			return
		}
		ws.vaultLockModal = sshVaultLockModalState{}
		a.pushToast(i18n.T("t_ssh_vault_disabled_ok"), "", "info")
	}
}

func (a *Module) checkSSHVaultIdleLock() {
	ws := a.sshWS
	if ws == nil || ws.vaultLock == nil {
		return
	}
	wasLocked := ws.vaultLock.IsLocked()
	if !wasLocked && ws.vaultLock.CheckIdleLock() {
		a.updateUI(func() {
			a.onSSHVaultLocked()
			a.pushToast(i18n.T("t_ssh_vault_idle_locked_title"), i18n.T("t_ssh_vault_idle_locked_desc"), "warning")
		})
	}
}
