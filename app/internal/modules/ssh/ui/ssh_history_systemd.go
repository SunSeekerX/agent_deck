package ui

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/storage"
	sshcore "agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
)

// --- SSH 远端主机 DuckDB 历史监控趋势异步加载 ---

func (a *Module) ensureSSHMetricsHistoryLoaded(hostID string, force bool) {
	hid := strings.TrimSpace(hostID)
	if hid == "" {
		return
	}
	if a.sshHistHostID != hid {
		a.sshHistHostID = hid
		a.sshHistRecords = nil
		a.sshHistErr = ""
		a.sshHistLoadedAt = time.Time{}
		a.sshHistLoading = false
	}
	if a.isDemo() {
		if force || len(a.sshHistRecords) == 0 {
			a.sshHistRecords = buildDemoSSHMetricsHistory(hid, 48)
			a.sshHistLoadedAt = time.Now()
			a.sshHistErr = ""
		}
		return
	}
	hub := a.hub()
	if hub == nil || hub.Analytics == nil {
		return
	}
	if a.sshHistLoading {
		return
	}
	if !force && !a.sshHistLoadedAt.IsZero() && time.Since(a.sshHistLoadedAt) < 10*time.Second {
		return
	}
	a.sshHistSeq++
	seq := a.sshHistSeq
	a.sshHistLoading = true
	a.sshHistErr = ""
	analytics := hub.Analytics
	go func() {
		rows, err := analytics.ListSSHMetrics(hid, 120)
		// DuckDB 按 timestamp_ms DESC 返回，反转为时间升序便于左到右趋势绘制
		for l, r := 0, len(rows)-1; l < r; l, r = l+1, r-1 {
			rows[l], rows[r] = rows[r], rows[l]
		}
		a.updateUI(func() {
			if a.sshHistSeq != seq || a.sshHistHostID != hid {
				return
			}
			a.sshHistLoading = false
			a.sshHistLoadedAt = time.Now()
			if err != nil {
				a.sshHistErr = err.Error()
				return
			}
			a.sshHistErr = ""
			a.sshHistRecords = rows
		})
	}()
}

func buildDemoSSHMetricsHistory(hostID string, count int) []storage.SSHMetricRecord {
	if count <= 0 {
		count = 48
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(hostID))
	seed := float64(h.Sum32()%17) * 0.35
	now := time.Now()
	out := make([]storage.SSHMetricRecord, 0, count)
	memTotal := int64(32768)
	for i := 0; i < count; i++ {
		phase := float64(i)*0.28 + seed
		cpu := 28.0 + 22.0*math.Sin(phase) + 12.0*math.Cos(phase*0.45)
		if i == count-10 || i == count-9 {
			cpu += 28.0
		}
		cpu = math.Max(4, math.Min(98, cpu))
		memPct := 52.0 + 10.0*math.Sin(phase*0.5) + float64(i)*0.12
		memPct = math.Max(18, math.Min(94, memPct))
		diskPct := 58.0 + float64(i)*0.08
		if diskPct > 92 {
			diskPct = 92
		}
		load1 := math.Max(0.15, (cpu/100.0)*4.8+0.4*math.Sin(phase*0.7))
		out = append(out, storage.SSHMetricRecord{
			TimestampMs: now.Add(-time.Duration(count-1-i) * 30 * time.Second).UnixMilli(),
			HostID:      hostID,
			CPUPercent:  cpu,
			MemUsedMB:   int64(float64(memTotal) * memPct / 100.0),
			MemTotalMB:  memTotal,
			Load1:       load1,
			DiskPercent: diskPct,
		})
	}
	return out
}

// --- Systemd 服务与 journalctl 异步运维（SSH Inspect 抽屉内嵌） ---

func (a *Module) systemdUnitsForHost(hostID string) []sshcore.RemoteSystemdUnit {
	if hostID == "" || a.systemdHostID != hostID {
		return nil
	}
	return a.systemdUnits
}

func (a *Module) ensureSystemdUnitsLoaded(hostID string) {
	if hostID == "" {
		return
	}
	if a.systemdHostID == hostID && (a.systemdLoading || len(a.systemdUnits) > 0) {
		return
	}
	a.refreshSystemdUnitsAsync(hostID)
}

func (a *Module) refreshSystemdUnitsAsync(hostID string) {
	if hostID == "" || a.sshWS == nil {
		return
	}
	a.systemdHostID = hostID
	a.systemdErr = ""
	if a.isDemo() {
		a.systemdLoading = false
		if a.sshWS.inspectDrawer.Snap != nil && a.sshWS.inspectDrawer.Snap.HostID == hostID {
			a.systemdUnits = append([]sshcore.RemoteSystemdUnit(nil), a.sshWS.inspectDrawer.Snap.Services...)
		}
		return
	}
	lease, ok := a.sshWS.pool.GetActiveLease(hostID)
	if !ok {
		a.systemdLoading = false
		a.systemdErr = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	a.systemdReqSeq++
	reqSeq := a.systemdReqSeq
	a.systemdLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		units, err := sshcore.FetchSystemdUnits(ctx, lease)
		a.updateUI(func() {
			if a.systemdReqSeq != reqSeq || a.systemdHostID != hostID {
				return
			}
			a.systemdLoading = false
			if err != nil {
				a.systemdErr = i18n.FormatError(err)
				return
			}
			a.systemdUnits = units
			a.systemdErr = ""
		})
	}()
}

func (a *Module) confirmSystemdServiceAction(hostID, hostName, unit, action string) {
	a.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_sftp_systemd_confirm_title"),
		Message:      i18n.Tf("t_sftp_systemd_confirm_desc", i18n.Args{"action": action, "unit": unit, "host": hostName}),
		Details:      fmt.Sprintf("systemctl %s -- %s", action, unit),
		ConfirmLabel: i18n.Tf("t_sftp_systemd_confirm_btn", i18n.Args{"action": action}),
		Danger:       action == "stop" || action == "restart",
		OnConfirm: func() {
			a.runSystemdServiceActionAsync(hostID, unit, action)
		},
	})
}

func (a *Module) runSystemdServiceActionAsync(hostID, unit, action string) {
	if hostID == "" || unit == "" || a.sshWS == nil {
		return
	}
	if a.isDemo() {
		updateSlice := func(list []sshcore.RemoteSystemdUnit) {
			for i := range list {
				if list[i].Unit == unit {
					if action == "stop" {
						list[i].Active = "inactive"
						list[i].Sub = "dead"
					} else {
						list[i].Active = "active"
						list[i].Sub = "running"
					}
				}
			}
		}
		if a.sshWS.inspectDrawer.Snap != nil && a.sshWS.inspectDrawer.Snap.HostID == hostID {
			updateSlice(a.sshWS.inspectDrawer.Snap.Services)
		}
		updateSlice(a.systemdUnits)
		a.pushToast(i18n.T("t_sftp_systemd_action_ok"), fmt.Sprintf("%s %s", action, unit), "success")
		return
	}
	lease, ok := a.sshWS.pool.GetActiveLease(hostID)
	if !ok {
		a.pushToast(i18n.T("t_ssh_inspect_action_failed"), i18n.T("t_ssh_sftp_err_not_connected"), "warning")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := sshcore.RunSystemctlAction(ctx, lease, unit, action)
		a.updateUI(func() {
			if err != nil {
				a.pushToast(i18n.T("t_ssh_inspect_action_failed"), i18n.FormatError(err), "error")
				return
			}
			a.pushToast(i18n.T("t_sftp_systemd_action_ok"), fmt.Sprintf("%s %s", action, unit), "success")
			a.refreshSystemdUnitsAsync(hostID)
			a.refreshSSHInspectAsync(hostID)
		})
	}()
}

func (a *Module) fetchSystemdJournalAsync(hostID, unit string, lines int) {
	if hostID == "" || unit == "" || a.sshWS == nil {
		return
	}
	if lines <= 0 {
		lines = 100
	}
	a.journalOpen = true
	a.journalHostID = hostID
	a.journalUnit = unit
	a.journalErr = ""

	if a.isDemo() {
		a.journalLoading = false
		ts := time.Now().Format("Dec 04 15:04:05")
		a.journalLogs = strings.Join([]string{
			fmt.Sprintf("%s prod-gpu-01 systemd[1]: Started %s.", ts, unit),
			fmt.Sprintf("%s prod-gpu-01 %s[1842]: Listening on 127.0.0.1:8000 (workers=4)", ts, strings.TrimSuffix(unit, ".service")),
			fmt.Sprintf("%s prod-gpu-01 %s[1842]: Health check passed (200 OK, latency=4.2ms)", ts, strings.TrimSuffix(unit, ".service")),
		}, "\n")
		return
	}

	lease, ok := a.sshWS.pool.GetActiveLease(hostID)
	if !ok {
		a.journalLoading = false
		a.journalErr = i18n.T("t_ssh_sftp_err_not_connected")
		return
	}
	a.journalReqSeq++
	reqSeq := a.journalReqSeq
	a.journalLoading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		logs, err := sshcore.FetchJournalLogs(ctx, lease, unit, lines)
		a.updateUI(func() {
			if a.journalReqSeq != reqSeq || a.journalHostID != hostID || a.journalUnit != unit {
				return
			}
			a.journalLoading = false
			if err != nil {
				a.journalErr = i18n.FormatError(err)
				if logs != "" {
					a.journalLogs = logs
				}
				return
			}
			a.journalLogs = logs
		})
	}()
}
