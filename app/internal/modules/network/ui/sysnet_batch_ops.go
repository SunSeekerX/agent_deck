package ui

import (
	"context"
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
)

func portSelectionKey(port sysnet.ListeningPort) string {
	return fmt.Sprintf("%s:%s:%s:%d:%d", port.Env, port.Protocol, port.Address, port.Port, port.PID)
}

func (m *Module) selectedPortsList(st *sysNetUIState) []sysnet.ListeningPort {
	if st == nil || st.SelectedPorts.Count() == 0 {
		return nil
	}
	var out []sysnet.ListeningPort
	for _, p := range st.Ports {
		if !p.Protected && st.SelectedPorts.Has(portSelectionKey(p)) {
			out = append(out, p)
		}
	}
	return out
}

func (m *Module) copySelectedPortAddrs() {
	st := m.ensureSysNetUI()
	sel := m.selectedPortsList(st)
	if len(sel) == 0 {
		return
	}
	lines := make([]string, 0, len(sel))
	seen := map[string]bool{}
	for _, p := range sel {
		addr := sysnet.BuildConnectAddr(p)
		if addr != "" && !seen[addr] {
			seen[addr] = true
			lines = append(lines, addr)
		}
	}
	if len(lines) > 0 {
		m.copyTextToClipboard(i18n.T("t_sysnet_ports_btn_batch_copy"), strings.Join(lines, "\n"))
	}
}

func (m *Module) requestKillSelectedPorts() {
	st := m.ensureSysNetUI()
	if st.PortsBatchKilling || st.KillBusyPID != 0 {
		uikit.MarkScopedUpdate()
		return
	}
	sel := m.selectedPortsList(st)
	if len(sel) == 0 {
		uikit.MarkScopedUpdate()
		return
	}
	uikit.MarkScopedUpdate()
	// 按 Env+PID 去重，避免同一进程监听多个端口时重复终止
	seenPID := map[string]bool{}
	var targets []sysnet.ListeningPort
	var details []string
	for _, p := range sel {
		k := fmt.Sprintf("%s:%d", p.Env, p.PID)
		if seenPID[k] {
			continue
		}
		seenPID[k] = true
		targets = append(targets, p)
		procName := firstNonEmpty(p.ProcessName, fmt.Sprintf("PID %d", p.PID))
		details = append(details, fmt.Sprintf("[%s] :%d  %s (PID %d)", strings.ToUpper(p.Env), p.Port, procName, p.PID))
	}
	m.confirm(host.ConfirmSpec{
		Title:        i18n.Tf("t_sysnet_ports_batch_kill_title", i18n.Args{"count": len(targets)}),
		Message:      i18n.Tf("t_sysnet_ports_batch_kill_msg", i18n.Args{"count": len(targets)}),
		Details:      strings.Join(details, "\n"),
		ConfirmLabel: i18n.Tf("t_sysnet_ports_btn_batch_kill_n", i18n.Args{"count": len(targets)}),
		Danger:       true,
		OnConfirm: func() {
			m.killSelectedPortsAsync(targets)
		},
	})
}

type sysNetBatchKillOutcome struct {
	okCnt   int
	failCnt int
	lastErr error
}

func (m *Module) killSelectedPortsAsync(targets []sysnet.ListeningPort) {
	st := m.ensureSysNetUI()
	if len(targets) == 0 {
		return
	}
	if m.isDemo() {
		killed := map[string]bool{}
		for _, t := range targets {
			killed[fmt.Sprintf("%s:%d", t.Env, t.PID)] = true
		}
		next := make([]sysnet.ListeningPort, 0, len(st.Ports))
		for _, item := range st.Ports {
			if killed[fmt.Sprintf("%s:%d", item.Env, item.PID)] {
				continue
			}
			next = append(next, item)
		}
		st.Ports = next
		st.SelectedPorts.Clear()
		st.PortsVer++
		m.sysnetRev.Bump()
		m.tabRev.Bump()
		m.toast(
			i18n.T("t_sysnet_ports_kill_toast_ok"),
			i18n.Tf("t_sysnet_ports_batch_kill_done", i18n.Args{"ok": len(targets), "fail": 0}),
			"success",
		)
		return
	}

	st.PortsBatchKilling = true
	st.PortsVer++
	m.sysnetRev.Bump()
	snap := append([]sysnet.ListeningPort(nil), targets...)
	uistore.RunLatest(
		&st.BatchKillRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) sysNetBatchKillOutcome {
			var out sysNetBatchKillOutcome
			for _, p := range snap {
				if err := sysnet.KillPortProcessSafe(ctx, p); err != nil {
					out.failCnt++
					out.lastErr = err
				} else {
					out.okCnt++
				}
			}
			return out
		},
		func(out sysNetBatchKillOutcome) {
			cur := m.ensureSysNetUI()
			cur.PortsBatchKilling = false
			cur.SelectedPorts.Clear()
			cur.PortsVer++
			m.sysnetRev.Bump()
			kind := "success"
			if out.failCnt > 0 && out.okCnt > 0 {
				kind = "warning"
			} else if out.failCnt > 0 {
				kind = "error"
			}
			m.toast(
				i18n.T("t_sysnet_ports_kill_toast_ok"),
				i18n.Tf("t_sysnet_ports_batch_kill_done", i18n.Args{"ok": out.okCnt, "fail": out.failCnt}),
				kind,
			)
			m.ensureSysNetPortsLoaded(true)
		},
	)
}

// --- 本机网卡单张与批量启用/禁用 ---

func (m *Module) requestToggleAdapters(names []string, enable bool) {
	st := m.ensureSysNetUI()
	if st.AdapterToggleBusy || len(names) == 0 {
		uikit.MarkScopedUpdate()
		return
	}
	if enable {
		m.setAdaptersEnabledAsync(names, true)
		return
	}
	uikit.MarkScopedUpdate()
	m.confirm(host.ConfirmSpec{
		Title:        i18n.Tf("t_sysnet_adapters_disable_confirm_title", i18n.Args{"count": len(names)}),
		Message:      i18n.Tf("t_sysnet_adapters_disable_confirm_msg", i18n.Args{"list": strings.Join(names, ", ")}),
		ConfirmLabel: i18n.T("t_sysnet_adapters_btn_disable"),
		Danger:       true,
		OnConfirm: func() {
			m.setAdaptersEnabledAsync(names, false)
		},
	})
}

func (m *Module) requestToggleSelectedAdapters(enable bool) {
	st := m.ensureSysNetUI()
	var names []string
	for _, ad := range st.Adapters {
		if !ad.CanToggle || !st.SelectedAdapters.Has(ad.Name) {
			continue
		}
		if enable && ad.AdminDisabled {
			names = append(names, ad.Name)
		} else if !enable && !ad.AdminDisabled {
			names = append(names, ad.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	m.requestToggleAdapters(names, enable)
}

type sysNetAdapterToggleOutcome struct {
	res sysnet.AdapterToggleResult
	err error
}

func (m *Module) setAdaptersEnabledAsync(names []string, enable bool) {
	st := m.ensureSysNetUI()
	if len(names) == 0 {
		return
	}
	if m.isDemo() {
		nameSet := map[string]bool{}
		for _, n := range names {
			nameSet[strings.ToLower(n)] = true
		}
		for i := range st.Adapters {
			if nameSet[strings.ToLower(st.Adapters[i].Name)] && st.Adapters[i].CanToggle {
				st.Adapters[i].AdminDisabled = !enable
				st.Adapters[i].Up = enable
				st.Adapters[i].Running = enable
			}
		}
		st.SelectedAdapters.Clear()
		st.AdaptersVer++
		m.sysnetRev.Bump()
		msgKey := "t_sysnet_adapters_toast_disabled"
		if enable {
			msgKey = "t_sysnet_adapters_toast_enabled"
		}
		m.toast(i18n.T("t_sysnet_adapters_title"), i18n.Tf(msgKey, i18n.Args{"count": len(names)}), "success")
		return
	}

	st.AdapterToggleBusy = true
	st.AdaptersVer++
	m.sysnetRev.Bump()
	snap := append([]string(nil), names...)
	uistore.RunLatest(
		&st.AdapterToggleRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) sysNetAdapterToggleOutcome {
			res, err := sysnet.SetLocalAdaptersEnabled(ctx, snap, enable)
			return sysNetAdapterToggleOutcome{res: res, err: err}
		},
		func(out sysNetAdapterToggleOutcome) {
			cur := m.ensureSysNetUI()
			cur.AdapterToggleBusy = false
			cur.SelectedAdapters.Clear()
			cur.AdaptersVer++
			m.sysnetRev.Bump()
			if out.err != nil {
				m.toast(i18n.T("t_sysnet_adapters_toast_fail"), i18n.FormatError(out.err), "error")
				m.loadLocalAdaptersAsync()
				return
			}
			msgKey := "t_sysnet_adapters_toast_disabled"
			if enable {
				msgKey = "t_sysnet_adapters_toast_enabled"
			}
			cnt := len(out.res.Succeeded)
			if cnt == 0 {
				cnt = len(snap)
			}
			m.toast(i18n.T("t_sysnet_adapters_title"), i18n.Tf(msgKey, i18n.Args{"count": cnt}), "success")
			m.loadLocalAdaptersAsync()
		},
	)
}
