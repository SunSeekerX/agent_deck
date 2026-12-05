package ui

import (
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"fmt"
	"math"
	"strings"
	"time"

	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// renderSSHEnvTierBadge 渲染主机环境等级色标（PROD 红 / STAGING 橙 / DEV 蓝）
func (a *Module) renderSSHEnvTierBadge(c *ui.Context, p uikit.Palette, tier string) {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "prod":
		ui.Box(c).Padding(0, 4).Radius(4).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.45)).Shrink(0).Children(func() {
			ui.Text(c, "PROD").FontSize(p.FS(8.5)).FontWeight(p.FW(800)).Direction(ui.LeftToRight).TextColor(p.Danger).SingleLine()
		})
	case "staging":
		ui.Box(c).Padding(0, 4).Radius(4).Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.45)).Shrink(0).Children(func() {
			ui.Text(c, "STG").FontSize(p.FS(8.5)).FontWeight(p.FW(800)).Direction(ui.LeftToRight).TextColor(p.Warning).SingleLine()
		})
	case "dev":
		ui.Box(c).Padding(0, 4).Radius(4).Background(p.AccentSoft).Border(1, p.AccentBorder).Shrink(0).Children(func() {
			ui.Text(c, "DEV").FontSize(p.FS(8.5)).FontWeight(p.FW(700)).Direction(ui.LeftToRight).TextColor(p.Accent).SingleLine()
		})
	}
}

// renderSSHInspectFloatingPanel 渲染底部动态监控栏点击后展开的紧凑深度运维下钻抽屉（进程/端口转隧道/Docker/多盘多卡）
func (a *Module) renderSSHInspectFloatingPanel(c *ui.Context, p uikit.Palette, tab *sshTerminalTab) {
	ws := a.sshWS
	d := &ws.inspectDrawer
	if !d.Open {
		return
	}
	hostID := d.HostID
	if hostID == "" && tab != nil {
		hostID = tab.HostID
	}
	hostName := hostID
	if h, ok := a.findSSHHost(hostID); ok {
		hostName = h.Name
	}

	if d.SubTab == 4 {
		a.ensureSSHMetricsHistoryLoaded(hostID, false)
	}

	drawerH := float32(262)
	if d.SubTab == 5 && a.journalOpen && a.journalHostID == hostID {
		drawerH = 340
	}

	ui.Column(c.Key("ssh-inspect-drawer")).Height(drawerH).Shrink(0).FillWidth().
		Background(p.Drawer).BorderWidth(1, 0, 0, 0).BorderColor(p.BorderStrong).Children(func() {
		// 顶部标题与 7 子页签切换条（含 DuckDB 历史监控趋势、Systemd 服务与 Crontab）
		ui.Row(c).Unselectable().Height(34).Shrink(0).Padding(0, 10).Gap(6).
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, uikit.IconMonitor).Size(13, 13).TextColor(p.Accent).Shrink(0)
			ui.Text(c, hostName).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine().Shrink(0)
			subTabs := []struct {
				idx   int
				label string
			}{
				{0, i18n.T("t_ssh_inspect_tab_procs")},
				{1, i18n.T("t_ssh_inspect_tab_ports")},
				{2, i18n.T("t_ssh_inspect_tab_docker")},
				{3, i18n.T("t_ssh_inspect_tab_disks_gpu")},
				{4, i18n.T("t_ssh_inspect_tab_history")},
				{5, i18n.T("t_ssh_inspect_tab_systemd")},
				{6, i18n.T("t_ssh_inspect_tab_cron")},
			}
			for _, st := range subTabs {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("ins-tab-%d", st.idx), st.label, d.SubTab == st.idx) {
					d.SubTab = st.idx
					if st.idx == 4 {
						a.ensureSSHMetricsHistoryLoaded(hostID, false)
					} else if st.idx == 5 {
						a.ensureSystemdUnitsLoaded(hostID)
					}
				}
			}
			ui.Spacer(c)
			if d.SubTab == 0 {
				ui.Row(c).Width(150).Height(22).Padding(0, 6).Radius(5).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c.Key("ins-proc-filter"), &d.ProcFilter).Grow(1).MinWidth(0).
						FontSize(p.FS(10.5)).TextColor(p.Text).Placeholder(i18n.T("t_ssh_inspect_proc_filter")).Label(i18n.T("t_ssh_inspect_proc_filter"))
				})
			} else if d.SubTab == 5 {
				ui.Row(c).Width(165).Height(22).Padding(0, 6).Radius(5).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconSearch).Size(10.5, 10.5).TextColor(p.TextMuted).Shrink(0)
					ui.TextInputBase(c.Key("ins-sv-filter"), &a.systemdFilter).Grow(1).MinWidth(0).
						FontSize(p.FS(10.5)).TextColor(p.Text).Placeholder(i18n.T("t_sftp_systemd_filter_placeholder")).Label(i18n.T("t_sftp_systemd_filter_placeholder"))
				})
			}
			if a.renderSSHTinyBtn(c, p, "ins-refresh", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false) {
				if d.SubTab == 4 {
					a.ensureSSHMetricsHistoryLoaded(hostID, true)
				} else if d.SubTab == 5 {
					a.refreshSystemdUnitsAsync(hostID)
					a.refreshSSHInspectAsync(hostID)
				} else {
					a.refreshSSHInspectAsync(hostID)
				}
			}
			if a.renderMiniActionBtn(c, p, "ins-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
				d.Open = false
			}
		})

		if d.ErrMsg != "" && d.SubTab != 4 {
			ui.Row(c).Padding(8, 12).Gap(6).Background(p.DangerSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(12.5, 12.5).TextColor(p.Danger).Shrink(0)
				ui.Text(c, d.ErrMsg).FontSize(p.FS(11)).TextColor(p.Danger).Grow(1).SingleLine()
			})
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			if d.SubTab == 4 {
				a.renderSSHMetricsHistoryTab(c, p, hostID)
				return
			}
			// 严格校验快照 HostID 与当前抽屉绑定主机一致，防止旧主机数据渲染并触发跨主机误操作
			snap := d.Snap
			if snap != nil && snap.HostID != hostID {
				snap = nil
			}
			if d.Loading && snap == nil {
				ui.Column(c).FillWidth().Padding(24).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_ssh_monbar_sampling")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
				})
				return
			}
			if snap == nil {
				ui.Column(c).FillWidth().Padding(24).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_ssh_monitor_no_data_hint")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
				})
				return
			}
			actionHostID := snap.HostID

			ui.Column(c).FillWidth().Padding(8, 12).Gap(4).Children(func() {
				switch d.SubTab {
				case 0: // 进程 Top
					q := strings.ToLower(strings.TrimSpace(d.ProcFilter))
					ui.Row(c).Padding(2, 6).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "PID").Width(52).FontSize(p.FS(10)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
						ui.Text(c, "USER").Width(68).FontSize(p.FS(10)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
						ui.Text(c, "CPU%").Width(48).FontSize(p.FS(10)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
						ui.Text(c, "MEM").Width(64).FontSize(p.FS(10)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
						ui.Text(c, "COMMAND").Grow(1).FontSize(p.FS(10)).FontWeight(p.FW(700)).TextColor(p.TextMuted).SingleLine()
					})
					for _, pr := range snap.Processes {
						prCopy := pr
						if q != "" && !strings.Contains(strings.ToLower(prCopy.Command+" "+prCopy.User+fmt.Sprintf(" %d", prCopy.PID)), q) {
							continue
						}
						ui.Row(c.Key(fmt.Sprintf("ins-pr-%d", prCopy.PID))).FillWidth().Height(26).Padding(0, 6).Gap(8).
							Radius(5).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
							ui.Textf(c, "%d", prCopy.PID).Width(52).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
							ui.Text(c, prCopy.User).Width(68).FontSize(p.FS(10.5)).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
							ui.Textf(c, "%.1f%%", prCopy.CPUPct).Width(48).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(sshMetricLevelColor(p, prCopy.CPUPct, p.Accent)).SingleLine()
							ui.Textf(c, "%.0fM", prCopy.RSSMB).Width(64).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).FontFeatures("tnum").Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
							ui.Text(c, prCopy.Command).Grow(1).MinWidth(0).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
							if a.renderSSHTinyBtn(c, p, fmt.Sprintf("kill-%d", prCopy.PID), nil, "TERM", false) {
								a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_inspect_kill_confirm_title"),
									Message:      fmt.Sprintf("[%s] %s", hostName, i18n.Tf("t_ssh_inspect_kill_confirm_msg", i18n.Args{"pid": prCopy.PID, "cmd": uikit.TruncateText(prCopy.Command, 60)})),
									ConfirmLabel: "SIGTERM",
									Danger:       true,
									OnConfirm:    func() { a.killRemoteProcessAsync(actionHostID, prCopy.PID, false) },
								})
							}
							if a.renderSSHTinyBtn(c, p, fmt.Sprintf("kill9-%d", prCopy.PID), nil, "KILL", false) {
								a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_inspect_kill_confirm_title"),
									Message:      fmt.Sprintf("[%s] %s", hostName, i18n.Tf("t_ssh_inspect_kill_confirm_msg", i18n.Args{"pid": prCopy.PID, "cmd": uikit.TruncateText(prCopy.Command, 60)})),
									ConfirmLabel: "SIGKILL -9",
									Danger:       true,
									OnConfirm:    func() { a.killRemoteProcessAsync(actionHostID, prCopy.PID, true) },
								})
							}
						})
					}

				case 1: // 监听端口 + 一键转为本地 -L 转发隧道
					if len(snap.Ports) == 0 {
						ui.Text(c, i18n.T("t_ssh_inspect_no_ports")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
						return
					}
					for idx, lp := range snap.Ports {
						lpCopy := lp
						ui.Row(c.Key(fmt.Sprintf("ins-pt-%d-%d", idx, lpCopy.Port))).FillWidth().Height(28).Padding(0, 8).Gap(8).
							Radius(6).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, strings.ToUpper(lpCopy.Proto))
							ui.Textf(c, "%s:%d", lpCopy.BindAddr, lpCopy.Port).Width(150).FontSize(p.FS(11)).FontWeight(p.MonoFW(700)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
							procTxt := lpCopy.ProcessName
							if lpCopy.PID > 0 {
								procTxt = fmt.Sprintf("%s (PID %d)", firstNonEmpty(lpCopy.ProcessName, "proc"), lpCopy.PID)
							}
							ui.Text(c, procTxt).Grow(1).MinWidth(0).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
							if a.renderSSHTinyBtn(c, p, fmt.Sprintf("fwd-pt-%d-%d", idx, lpCopy.Port), uikit.IconTunnel, i18n.T("t_ssh_inspect_forward_port_btn"), true) {
								a.quickForwardRemotePort(actionHostID, lpCopy)
							}
						})
					}

				case 2: // Docker 容器
					if len(snap.Containers) == 0 {
						ui.Text(c, i18n.T("t_ssh_inspect_no_docker")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
						return
					}
					for _, ct := range snap.Containers {
						ctCopy := ct
						running := ctCopy.State == "running"
						ui.Row(c.Key("ins-dk-"+ctCopy.ID)).FillWidth().Height(30).Padding(0, 8).Gap(8).
							Radius(6).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
							dotCol := p.TextMuted
							if running {
								dotCol = p.Success
							}
							ui.Box(c).Size(6.5, 6.5).Radius(99).Background(dotCol).Shrink(0)
							ui.Text(c, ctCopy.Name).Width(130).FontSize(p.FS(11)).FontWeight(p.FW(700)).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
							ui.Text(c, ctCopy.Image).Width(170).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
							ui.Text(c, firstNonEmpty(ctCopy.Ports, ctCopy.Status)).Grow(1).MinWidth(0).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
							if running {
								if a.renderSSHTinyBtn(c, p, "dk-exec-"+ctCopy.ID, uikit.IconTerminal, "Exec", false) {
									a.sendCommandToHostTerminal(actionHostID, fmt.Sprintf("docker exec -it %s sh -c 'command -v bash >/dev/null && exec bash || exec sh'", ctCopy.Name), true)
								}
								if a.renderSSHTinyBtn(c, p, "dk-log-"+ctCopy.ID, uikit.IconFile, i18n.T("t_ssh_inspect_docker_logs"), false) {
									a.sendCommandToHostTerminal(actionHostID, fmt.Sprintf("docker logs -f --tail=120 %s", ctCopy.Name), true)
								}
								if a.renderSSHTinyBtn(c, p, "dk-rst-"+ctCopy.ID, uikit.IconRefresh, i18n.T("t_ssh_inspect_docker_restart"), false) {
									a.runRemoteDockerActionAsync(actionHostID, ctCopy.ID, "restart")
								}
								if a.renderSSHTinyBtn(c, p, "dk-stp-"+ctCopy.ID, uikit.IconStop, i18n.T("t_ssh_tunnels_stop_btn"), false) {
									a.runRemoteDockerActionAsync(actionHostID, ctCopy.ID, "stop")
								}
							} else {
								if a.renderSSHTinyBtn(c, p, "dk-sta-"+ctCopy.ID, uikit.IconPlay, i18n.T("t_ssh_tunnels_start_btn"), true) {
									a.runRemoteDockerActionAsync(actionHostID, ctCopy.ID, "start")
								}
							}
						})
					}

				case 3: // 多盘挂载点 & 多卡 GPU
					ui.Row(c).FillWidth().Gap(10).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
							ui.Text(c, i18n.T("t_ssh_inspect_disks_heading")).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.TextSecondary)
							for _, dk := range snap.Disks {
								ui.Column(c.Key("ins-dkm-"+dk.Mount)).FillWidth().Padding(6, 8).Gap(3).Radius(6).Background(p.Card).Border(1, p.Border).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(6).Direction(ui.LeftToRight).Children(func() {
										ui.Text(c, dk.Mount).FontSize(p.FS(11)).FontWeight(p.MonoFW(700)).Font(p.Mono()).TextColor(p.Text).Grow(1).SingleLine()
										ui.Textf(c, "%.0f/%.0f GB (%d%%)", dk.UsedGB, dk.TotalGB, dk.UsedPct).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine()
									})
									ui.Box(c).FillWidth().Height(4).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
										ui.Box(c).WidthPercent(float32(uikit.Clamp01(float64(dk.UsedPct)/100.0) * 100)).FillHeight().Radius(99).Background(sshMetricLevelColor(p, float64(dk.UsedPct), p.Accent))
									})
								})
							}
						})
						ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
							ui.Text(c, i18n.T("t_ssh_inspect_gpus_heading")).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.TextSecondary)
							if len(snap.GPUs) == 0 {
								ui.Text(c, i18n.T("t_ssh_inspect_no_gpus")).FontSize(p.FS(11)).TextColor(p.TextMuted)
							}
							for _, g := range snap.GPUs {
								vramPct := 0.0
								if g.MemTotalMB > 0 {
									vramPct = float64(g.MemUsedMB) * 100.0 / float64(g.MemTotalMB)
								}
								ui.Column(c.Key(fmt.Sprintf("ins-gpu-%d", g.Index))).FillWidth().Padding(6, 8).Gap(3).Radius(6).Background(p.Card).Border(1, p.Border).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(6).Direction(ui.LeftToRight).Children(func() {
										ui.Textf(c, "GPU %d · %s", g.Index, g.Name).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
										ui.Textf(c, "%d%% · %d°C", g.UtilPct, g.TempC).FontSize(p.FS(10)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Accent).SingleLine()
									})
									ui.Row(c).AlignItems(ui.Center).Gap(6).Direction(ui.LeftToRight).Children(func() {
										ui.Box(c).Grow(1).Height(4).Radius(99).Background(p.SurfaceSub).Clip().Children(func() {
											ui.Box(c).WidthPercent(float32(uikit.Clamp01(vramPct/100.0) * 100)).FillHeight().Radius(99).Background(p.Cyan)
										})
										ui.Textf(c, "%d/%d MiB", g.MemUsedMB, g.MemTotalMB).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
									})
								})
							}
						})
					})

				case 5: // Systemd 服务单元巡检、搜索过滤、二次确认启停与 journalctl 最近 100 行日志面板
					units := a.systemdUnitsForHost(actionHostID)
					if len(units) == 0 && snap != nil {
						units = snap.Services
					}
					if a.systemdLoading && len(units) == 0 {
						ui.Text(c, i18n.T("t_sftp_systemd_loading")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
						return
					}
					if a.systemdErr != "" && a.systemdHostID == actionHostID {
						ui.Row(c).FillWidth().Padding(6, 9).Gap(6).Radius(6).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, uikit.IconAlert).Size(12, 12).TextColor(p.Danger).Shrink(0)
							ui.Text(c, a.systemdErr).FontSize(p.FS(10.5)).TextColor(p.Danger).Grow(1).SingleLine()
						})
					}
					q := strings.ToLower(strings.TrimSpace(a.systemdFilter))
					filtered := make([]sshcore.RemoteSystemdUnit, 0, len(units))
					for _, sv := range units {
						if q != "" {
							hay := strings.ToLower(sv.Unit + " " + sv.Active + " " + sv.Sub + " " + sv.Description)
							if !strings.Contains(hay, q) {
								continue
							}
						}
						filtered = append(filtered, sv)
					}
					if len(filtered) == 0 {
						ui.Text(c, i18n.T("t_ssh_inspect_no_systemd")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
					} else {
						for _, sv := range filtered {
							svCopy := sv
							active := strings.EqualFold(svCopy.Active, "active")
							selectedLog := a.journalOpen && a.journalHostID == actionHostID && a.journalUnit == svCopy.Unit
							rowBorder := p.Border
							rowBg := p.Card
							if selectedLog {
								rowBorder = p.AccentBorder
								rowBg = p.AccentSoft.Alpha(0.35)
							}
							ui.Row(c.Key("ins-sv-"+svCopy.Unit)).FillWidth().Height(28).Padding(0, 8).Gap(7).
								Radius(6).Background(rowBg).Border(1, rowBorder).AlignItems(ui.Center).Children(func() {
								dotCol := p.TextMuted
								if active {
									dotCol = p.Success
								} else if strings.EqualFold(svCopy.Active, "failed") {
									dotCol = p.Danger
								}
								ui.Box(c).Size(6.5, 6.5).Radius(99).Background(dotCol).Shrink(0)
								nameBtn := ui.ButtonBase(c.Key("sv-pick-" + svCopy.Unit)).Width(176).Height(24).
									Justify(ui.Start).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(svCopy.Unit).Shrink(0)
								nameBtn.Children(func() {
									ui.Text(c, svCopy.Unit).FontSize(p.FS(11)).FontWeight(p.FW(700)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
								})
								if nameBtn.Clicked() {
									a.fetchSystemdJournalAsync(actionHostID, svCopy.Unit, 100)
								}
								uikit.RenderBadge(c, p, p.SurfaceSub, dotCol, svCopy.Active+"/"+svCopy.Sub)
								ui.Text(c, svCopy.Description).Grow(1).MinWidth(0).FontSize(p.FS(10.5)).TextColor(p.TextSecondary).SingleLine()
								if a.renderSSHTinyBtn(c, p, "sv-log-"+svCopy.Unit, uikit.IconFile, i18n.T("t_sftp_systemd_btn_logs"), selectedLog) {
									a.fetchSystemdJournalAsync(actionHostID, svCopy.Unit, 100)
								}
								if active {
									if a.renderSSHTinyBtn(c, p, "sv-rst-"+svCopy.Unit, uikit.IconRefresh, i18n.T("t_ssh_inspect_docker_restart"), false) {
										a.confirmSystemdServiceAction(actionHostID, hostName, svCopy.Unit, "restart")
									}
									if a.renderSSHTinyBtn(c, p, "sv-stp-"+svCopy.Unit, uikit.IconStop, i18n.T("t_ssh_tunnels_stop_btn"), false) {
										a.confirmSystemdServiceAction(actionHostID, hostName, svCopy.Unit, "stop")
									}
								} else {
									if a.renderSSHTinyBtn(c, p, "sv-sta-"+svCopy.Unit, uikit.IconPlay, i18n.T("t_ssh_tunnels_start_btn"), true) {
										a.confirmSystemdServiceAction(actionHostID, hostName, svCopy.Unit, "start")
									}
								}
							})
						}
					}

					// 内嵌 journalctl 最近 100 行日志查看面板
					if a.journalOpen && a.journalHostID == actionHostID {
						ui.Column(c.Key("ins-journal-panel")).FillWidth().Margin(6, 0, 0, 0).Radius(8).
							Background(p.CodeBg).Border(1, p.BorderStrong).Clip().Children(func() {
							ui.Row(c).Unselectable().Height(28).Padding(0, 10).Gap(6).Background(p.Card).
								BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
								ui.Icon(c, uikit.IconFile).Size(12, 12).TextColor(p.Accent).Shrink(0)
								ui.Text(c, i18n.Tf("t_sftp_systemd_journal_title", i18n.Args{"unit": a.journalUnit, "lines": 100})).
									FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
								ui.Spacer(c)
								if a.renderSSHTinyBtn(c, p, "jrn-ref", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false) {
									a.fetchSystemdJournalAsync(actionHostID, a.journalUnit, 100)
								}
								if a.renderSSHTinyBtn(c, p, "jrn-follow", uikit.IconTerminal, i18n.T("t_sftp_systemd_journal_follow"), false) {
									a.sendCommandToHostTerminal(actionHostID, fmt.Sprintf("journalctl -u %s -n 100 -f", a.journalUnit), true)
								}
								if a.journalLogs != "" {
									if a.renderSSHTinyBtn(c, p, "jrn-copy", uikit.IconCopy, i18n.T("t_ssh_action_copy_short"), false) {
										a.copyTextToClipboard(a.journalUnit, a.journalLogs)
									}
								}
								if a.renderMiniActionBtn(c, p, "jrn-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
									a.journalOpen = false
								}
							})
							if a.journalLoading {
								ui.Box(c).Padding(10, 12).Children(func() {
									ui.Text(c, i18n.T("t_sftp_systemd_journal_loading")).FontSize(p.FS(11)).TextColor(p.TextMuted)
								})
							} else if a.journalErr != "" {
								ui.Box(c).Padding(8, 12).Background(p.DangerSoft).Children(func() {
									ui.Text(c, a.journalErr).FontSize(p.FS(10.5)).TextColor(p.Danger).Direction(ui.LeftToRight)
								})
							} else {
								logText := strings.TrimSpace(a.journalLogs)
								if logText == "" {
									logText = i18n.T("t_sftp_systemd_journal_empty")
								}
								ui.Scroll(c.Key("jrn-scroll-" + a.journalUnit)).FillWidth().Height(138).Children(func() {
									ui.Box(c).Selectable().Padding(8, 10).FillWidth().Direction(ui.LeftToRight).Children(func() {
										ui.Text(c, logText).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
											TextColor(p.TextSecondary).Direction(ui.LeftToRight)
									})
								})
							}
						})
					}

				case 6: // Crontab 定时任务巡检
					if len(snap.CronJobs) == 0 {
						ui.Text(c, i18n.T("t_ssh_inspect_no_cron")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
						return
					}
					for idx, cj := range snap.CronJobs {
						cjCopy := cj
						ui.Row(c.Key(fmt.Sprintf("ins-cj-%d", idx))).FillWidth().Height(28).Padding(0, 8).Gap(8).
							Radius(6).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, cjCopy.Schedule)
							ui.Text(c, cjCopy.Source).Width(110).FontSize(p.FS(10)).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
							ui.Text(c, cjCopy.Command).Grow(1).MinWidth(0).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).SingleLine()
							if a.renderSSHTinyBtn(c, p, fmt.Sprintf("cj-cp-%d", idx), uikit.IconCopy, i18n.T("t_ssh_action_copy_short"), false) {
								a.copyTextToClipboard("cron", cjCopy.Command)
							}
						})
					}
				}
			})
		})
	})
}

// renderSSHMetricsHistoryTab 渲染从 DuckDB ssh_host_metrics 加载的远端主机历史监控趋势（CPU / 内存 / 磁盘 / 负载均值与峰值）
func (a *Module) renderSSHMetricsHistoryTab(c *ui.Context, p uikit.Palette, hostID string) {
	if a.sshHistLoading && len(a.sshHistRecords) == 0 {
		ui.Column(c).FillWidth().Padding(24).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_ssh_history_loading")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
		})
		return
	}
	if a.sshHistErr != "" && len(a.sshHistRecords) == 0 {
		ui.Row(c).FillWidth().Padding(10, 14).Gap(6).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, uikit.IconAlert).Size(12.5, 12.5).TextColor(p.Danger).Shrink(0)
			ui.Text(c, a.sshHistErr).FontSize(p.FS(11)).TextColor(p.Danger).Grow(1)
		})
		return
	}
	recs := a.sshHistRecords
	if len(recs) == 0 || a.sshHistHostID != hostID {
		ui.Column(c).FillWidth().Padding(24).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_ssh_history_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
		})
		return
	}

	n := len(recs)
	cpuPts := make([]float64, n)
	memPts := make([]float64, n)
	diskPts := make([]float64, n)
	loadPts := make([]float64, n)
	for i, r := range recs {
		cpuPts[i] = r.CPUPercent
		if r.MemTotalMB > 0 {
			memPts[i] = float64(r.MemUsedMB) * 100.0 / float64(r.MemTotalMB)
		}
		diskPts[i] = r.DiskPercent
		loadPts[i] = r.Load1
	}

	cpuAvg, cpuPeak := sshSeriesStats(cpuPts)
	memAvg, memPeak := sshSeriesStats(memPts)
	diskAvg, diskPeak := sshSeriesStats(diskPts)
	loadAvg, loadPeak := sshSeriesStats(loadPts)
	loadMax := math.Max(1.0, loadPeak*1.15)

	fromT := time.UnixMilli(recs[0].TimestampMs)
	toT := time.UnixMilli(recs[n-1].TimestampMs)
	timeFmt := "15:04:05"
	if fromT.YearDay() != toT.YearDay() || fromT.Year() != toT.Year() {
		timeFmt = "01-02 15:04"
	}

	ui.Column(c).FillWidth().Padding(8, 12).Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, i18n.Tf("t_ssh_history_samples_meta", i18n.Args{
				"count": n,
				"from":  fromT.Format(timeFmt),
				"to":    toT.Format(timeFmt),
			})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).Grow(1).SingleLine()
			if last := recs[n-1]; last.MemTotalMB > 0 {
				ui.Textf(c, "RAM %.1f/%.0f GB", float64(last.MemUsedMB)/1024.0, float64(last.MemTotalMB)/1024.0).
					FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).FontFeatures("tnum").
					Direction(ui.LeftToRight).TextColor(p.TextSecondary).SingleLine()
			}
		})

		ui.Row(c).FillWidth().Gap(8).Children(func() {
			a.renderSSHHistorySeriesCard(c, p, "cpu-"+hostID, i18n.T("t_ssh_history_metric_cpu"),
				fmt.Sprintf("%.1f%%", cpuPts[n-1]),
				fmt.Sprintf("%.1f%%", cpuAvg), fmt.Sprintf("%.1f%%", cpuPeak),
				cpuPts, 100.0, sshMetricLevelColor(p, cpuPeak, p.Accent))
			a.renderSSHHistorySeriesCard(c, p, "mem-"+hostID, i18n.T("t_ssh_history_metric_mem"),
				fmt.Sprintf("%.1f%%", memPts[n-1]),
				fmt.Sprintf("%.1f%%", memAvg), fmt.Sprintf("%.1f%%", memPeak),
				memPts, 100.0, sshMetricLevelColor(p, memPeak, p.Cyan))
		})
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			a.renderSSHHistorySeriesCard(c, p, "disk-"+hostID, i18n.T("t_ssh_history_metric_disk"),
				fmt.Sprintf("%.0f%%", diskPts[n-1]),
				fmt.Sprintf("%.1f%%", diskAvg), fmt.Sprintf("%.0f%%", diskPeak),
				diskPts, 100.0, sshMetricLevelColor(p, diskPeak, p.Warning))
			a.renderSSHHistorySeriesCard(c, p, "load-"+hostID, i18n.T("t_ssh_history_metric_load"),
				fmt.Sprintf("%.2f", loadPts[n-1]),
				fmt.Sprintf("%.2f", loadAvg), fmt.Sprintf("%.2f", loadPeak),
				loadPts, loadMax, p.Success)
		})
	})
}

func sshSeriesStats(vals []float64) (avg, peak float64) {
	if len(vals) == 0 {
		return 0, 0
	}
	sum := 0.0
	peak = vals[0]
	for _, v := range vals {
		sum += v
		if v > peak {
			peak = v
		}
	}
	return sum / float64(len(vals)), peak
}

func (a *Module) renderSSHHistorySeriesCard(c *ui.Context, p uikit.Palette, key, title, latest, avgStr, peakStr string, vals []float64, maxVal float64, lineCol ui.Color) {
	if maxVal <= 0 {
		maxVal = 100
	}
	snap := append([]float64(nil), vals...)
	bgCol := p.Canvas
	if p.Dark {
		bgCol = ui.RGBA(15, 23, 42, 0.65)
	}
	gridCol := p.Divider.Alpha(0.75)
	fillCol := lineCol.Alpha(0.18)

	ui.Column(c.Key("shist-card-"+key)).Grow(1).MinWidth(0).Padding(7, 9).Gap(5).Radius(7).
		Background(p.Card).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, title).FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
			ui.Spacer(c)
			ui.Text(c, latest).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).FontFeatures("tnum").
				Direction(ui.LeftToRight).TextColor(lineCol).SingleLine()
		})
		ui.Text(c, i18n.Tf("t_ssh_history_avg_peak", i18n.Args{"avg": avgStr, "peak": peakStr})).
			FontSize(p.FS(9.5)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()

		ui.Box(c.Key("shist-plot-" + key)).FillWidth().Height(46).Radius(5).Direction(ui.LeftToRight).Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Fill(r, bgCol, 5)
			pt.Stroke(r, gridCol, 5, 0.8)
			midY := r.Y + r.H*0.5
			pt.Line(r.X+3, midY, r.X+r.W-3, midY, 0.65, gridCol)

			n := len(snap)
			if n == 0 {
				return
			}
			padX := float32(4)
			padY := float32(4)
			plotW := r.W - padX*2
			plotH := r.H - padY*2
			if plotW <= 4 || plotH <= 4 {
				return
			}
			baseY := r.Y + r.H - padY
			pointXY := func(i int) (float32, float32) {
				v := snap[i]
				if v < 0 {
					v = 0
				}
				if v > maxVal {
					v = maxVal
				}
				var x float32
				if n == 1 {
					x = r.X + padX + plotW*0.5
				} else {
					x = r.X + padX + float32(i)*(plotW/float32(n-1))
				}
				y := baseY - float32(v/maxVal)*plotH
				return x, y
			}

			if n == 1 {
				x, y := pointXY(0)
				if h := baseY - y; h > 0.5 {
					pt.Fill(ui.Rect{X: x - 2, Y: y, W: 4, H: h}, fillCol, 1.5)
				}
				pt.Fill(ui.Rect{X: x - 2.2, Y: y - 2.2, W: 4.4, H: 4.4}, lineCol, 99)
				return
			}

			var areaPath ui.Path
			var linePath ui.Path
			x0, y0 := pointXY(0)
			areaPath.MoveTo(x0, baseY).LineTo(x0, y0)
			linePath.MoveTo(x0, y0)
			lx, ly := x0, y0
			for i := 1; i < n; i++ {
				x, y := pointXY(i)
				areaPath.LineTo(x, y)
				linePath.LineTo(x, y)
				lx, ly = x, y
			}
			areaPath.LineTo(lx, baseY).Close()
			pt.FillPath(&areaPath, fillCol)
			pt.StrokePath(&linePath, 1.5, lineCol)
			pt.Fill(ui.Rect{X: lx - 2.2, Y: ly - 2.2, W: 4.4, H: 4.4}, lineCol, 99)
		})
	})
}

// renderSSHKeyVaultModal 渲染 SSH 密钥库管理弹窗（列表/生成 Ed25519·RSA/导入本地私钥/一键 ssh-copy-id 推公钥）
func (a *Module) renderSSHKeyVaultModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.keyVaultModal
	panelW := a.sshModalWidth(c, 640, 680)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-kv-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(34).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshkv-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_keyvault_title")
				panel := ui.Column(c.Key("sshkv-panel")).Width(panelW).MaxHeight(640).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconKey).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_ssh_modal_host_dpapi_badge"))
						if uikit.RenderIconButton(c, p, "sshkv-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Row(c).Padding(0, 16, 10, 16).Gap(6).Children(func() {
						for _, t := range []struct {
							idx   int
							label string
						}{
							{0, i18n.Tf("t_ssh_keyvault_tab_list", i18n.Args{"count": len(ws.keys)})},
							{1, i18n.T("t_ssh_keyvault_tab_generate")},
							{2, i18n.T("t_ssh_keyvault_tab_import")},
						} {
							if uikit.RenderToggleChip(c, p, fmt.Sprintf("kv-t-%d", t.idx), t.label, m.Tab == t.idx) {
								m.Tab = t.idx
								m.ErrMsg = ""
							}
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							if m.ErrMsg != "" {
								ui.Text(c, m.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
							}
							if m.StatusMsg != "" {
								ui.Box(c).FillWidth().Padding(8, 10).Radius(7).Background(p.SuccessSoft).Children(func() {
									ui.Text(c, m.StatusMsg).FontSize(p.FS(11.5)).TextColor(p.Success)
								})
							}

							switch m.Tab {
							case 0: // 密钥列表 + 一键 ssh-copy-id 部署公钥
								if len(ws.keys) == 0 {
									ui.Column(c).FillWidth().Padding(24).Gap(8).AlignItems(ui.Center).Children(func() {
										ui.Icon(c, uikit.IconKey).Size(26, 26).TextColor(p.TextMuted)
										ui.Text(c, i18n.T("t_ssh_keyvault_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted)
									})
									return
								}
								if len(ws.hosts) > 0 {
									ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
										ui.Text(c, i18n.T("t_ssh_keyvault_deploy_target_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
										ui.Row(c).Gap(5).Wrap().Children(func() {
											for _, h := range ws.hosts {
												hc := h
												if uikit.RenderToggleChip(c, p, "kv-dh-"+hc.ID, hc.Name, m.DeployHostID == hc.ID) {
													m.DeployHostID = hc.ID
												}
											}
										})
									})
								}
								for _, k := range ws.keys {
									kc := k
									ui.Column(c.Key("kv-item-"+kc.ID)).FillWidth().Padding(10, 12).Gap(5).Radius(9).Background(p.Card).Border(1, p.Border).Children(func() {
										ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
											ui.Icon(c, uikit.IconKey).Size(13, 13).TextColor(p.Accent).Shrink(0)
											ui.Text(c, kc.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
											uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, strings.ToUpper(kc.KeyType))
										})
										ui.Text(c, kc.Fingerprint).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
										ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
											if a.renderSSHTinyBtn(c, p, "kv-cp-"+kc.ID, uikit.IconCopy, i18n.T("t_ssh_keyvault_copy_pub"), false) {
												a.copyTextToClipboard(kc.Name, kc.PublicKey)
											}
											if m.DeployHostID != "" {
												depLbl := i18n.T("t_ssh_keyvault_deploy_btn")
												if m.Deploying {
													depLbl = i18n.T("t_ssh_keyvault_deploying")
												}
												if a.renderSSHTinyBtn(c, p, "kv-dep-"+kc.ID, uikit.IconUpload, depLbl, true) && !m.Deploying {
													a.deployVaultKeyToHostAsync(kc.ID, m.DeployHostID)
												}
											}
											ui.Spacer(c)
											if a.renderSSHTinyBtn(c, p, "kv-del-"+kc.ID, uikit.IconTrash, i18n.T("t_ssh_action_delete"), false) {
												a.deleteVaultKey(kc.ID)
											}
										})
									})
								}

							case 1: // 纯 Go 生成新密钥对
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_keyvault_name_label"), "")
								uikit.RenderStyledInput(c, p, "kv-gen-name", &m.NewName, "prod-ed25519-2026", i18n.T("t_ssh_keyvault_name_label"), false)
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_keyvault_algo_label"), "")
								ui.Row(c).Gap(6).Children(func() {
									if uikit.RenderToggleChip(c, p, "kv-alg-ed", "Ed25519 (Recommended)", m.NewType != "rsa") {
										m.NewType = "ed25519"
									}
									if uikit.RenderToggleChip(c, p, "kv-alg-rsa", "RSA 3072", m.NewType == "rsa") {
										m.NewType = "rsa"
									}
								})
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_passphrase_label"), i18n.T("t_ssh_modal_host_passphrase_hint"))
								uikit.RenderStyledInput(c, p, "kv-gen-pass", &m.NewPass, "", i18n.T("t_ssh_modal_host_passphrase_a11y"), true)
								ui.Row(c).Children(func() {
									if uikit.RenderPrimaryAction(c, p, "kv-gen-go", uikit.IconKey, i18n.T("t_ssh_keyvault_gen_submit")) && !m.Busy {
										a.generateVaultKey()
									}
								})

							case 2: // 导入本地私钥文件
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_keyvault_name_label"), "")
								uikit.RenderStyledInput(c, p, "kv-imp-name", &m.ImportName, "company-ops-key", i18n.T("t_ssh_keyvault_name_label"), false)
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_key_label"), "")
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Box(c).Grow(1).MinWidth(0).Children(func() {
										a.renderSSHLTRInput(c, p, "kv-imp-path", &m.ImportPath, `~/.ssh/id_ed25519`, i18n.T("t_ssh_modal_host_key_a11y"), false)
									})
									if uikit.RenderPillButton(c, p, "kv-imp-pick", uikit.IconFolder, i18n.T("t_ssh_modal_host_key_pick"), false) && !a.isDemo() {
										keyTitle := i18n.T("t_ssh_dialog_pick_key_file")
										go func() {
											paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win(), Title: keyTitle})
											if err == nil && len(paths) > 0 {
												a.updateUI(func() { m.ImportPath = paths[0] })
											}
										}()
									}
								})
								uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_modal_host_passphrase_label"), "")
								uikit.RenderStyledInput(c, p, "kv-imp-pass", &m.ImportPass, "", i18n.T("t_ssh_modal_host_passphrase_a11y"), true)
								ui.Row(c).Children(func() {
									if uikit.RenderPrimaryAction(c, p, "kv-imp-go", uikit.IconDownload, i18n.T("t_ssh_keyvault_imp_submit")) && !m.Busy {
										a.importVaultKey()
									}
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPrimaryAction(c, p, "sshkv-done", uikit.IconCheck, i18n.T("t_ssh_settings_done")) {
							m.Open = false
						}
					})
				})
			})
		})
	})
}

// renderSSHDangerGuardModal 渲染生产环境/广播高危命令二次确认拦截弹窗
func (a *Module) renderSSHDangerGuardModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.dangerModal
	panelW := a.sshModalWidth(c, 500, 540)
	title := i18n.T("t_ssh_danger_modal_title")
	description := i18n.Tf("t_ssh_danger_modal_desc", i18n.Args{"target": m.TargetSummary})
	cancelLabel, confirmLabel := i18n.T("t_ssh_danger_cancel_btn"), i18n.T("t_ssh_danger_confirm_btn")
	if m.Unverified {
		title = i18n.T("t_ssh_guard_unverified_title")
		description = i18n.Tf("t_ssh_guard_unverified_desc", i18n.Args{"target": m.TargetSummary})
		cancelLabel, confirmLabel = i18n.T("t_ssh_guard_cancel"), i18n.T("t_ssh_guard_send")
	}
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-danger-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(38).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshdg-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				a.cancelDangerGuard()
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sshdg-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1.5, p.Danger).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconShield).Size(17, 17).TextColor(p.Danger).Shrink(0)
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Danger).Grow(1)
					})
					ui.Scroll(c).FillWidth().MaxHeight(300).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							ui.Text(c, description).FontSize(p.FS(12)).TextColor(p.Text)
							if m.Command != "" {
								ui.Box(c).FillWidth().Padding(10, 12).Radius(8).Background(p.SurfaceSub).Border(1, p.Danger.Alpha(0.4)).Direction(ui.LeftToRight).Children(func() {
									ui.Text(c, m.Command).FontSize(p.FS(12)).FontWeight(p.MonoFW(700)).Font(p.Mono()).TextColor(p.Danger)
								})
							}
							if m.MatchedPattern != "" {
								ui.Text(c, i18n.Tf("t_ssh_danger_modal_rule", i18n.Args{"pattern": m.MatchedPattern})).FontSize(p.FS(11)).TextColor(p.TextMuted)
							}
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshdg-cancel", uikit.IconClose, cancelLabel, false) {
							a.cancelDangerGuard()
						}
						if uikit.RenderDangerAction(c, p, "sshdg-confirm", uikit.IconAlert, confirmLabel) {
							a.confirmDangerGuard()
						}
					})
				})
			})
		})
	})
}

// renderSSHChallengeModal 渲染实时交互式 2FA / OTP / PAM 动态验证弹窗
func (a *Module) renderSSHChallengeModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.challengeModal
	panelW := a.sshModalWidth(c, 440, 480)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-2fa-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(38).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("ssh2fa-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				a.submitChallengeModal(true)
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("ssh2fa-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_ssh_2fa_modal_title")).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconShield).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_ssh_2fa_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Text(c, m.Req.Endpoint).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Accent)
						if strings.TrimSpace(m.Req.Instruction) != "" {
							ui.Text(c, m.Req.Instruction).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
						}
						for i, q := range m.Req.Questions {
							if i >= len(m.Answers) {
								break
							}
							masked := i < len(m.Req.Echos) && !m.Req.Echos[i]
							uikit.RenderFieldLabel(c, p, strings.TrimSpace(q), "")
							a.renderSSHLTRInput(c, p, fmt.Sprintf("ssh2fa-q-%d", i), &m.Answers[i], "", q, masked)
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "ssh2fa-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							a.submitChallengeModal(true)
						}
						if uikit.RenderPrimaryAction(c, p, "ssh2fa-ok", uikit.IconCheck, i18n.T("t_ssh_2fa_submit_btn")) {
							a.submitChallengeModal(false)
						}
					})
				})
			})
		})
	})
}

// renderSSHHostKeyConfirmModal 渲染首次连接未知主机 SHA256 指纹人工确认弹窗
func (a *Module) renderSSHHostKeyConfirmModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.hostKeyModal
	panelW := a.sshModalWidth(c, 480, 520)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-hk-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(38).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshhk-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				a.submitHostKeyConfirmModal(false)
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sshhk-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_ssh_hostkey_modal_title")).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconShield).Size(16, 16).TextColor(p.Warning).Shrink(0)
						ui.Text(c, i18n.T("t_ssh_hostkey_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(8).Children(func() {
						ui.Text(c, i18n.Tf("t_ssh_hostkey_modal_desc", i18n.Args{"host": m.Req.HostAddr})).FontSize(p.FS(12)).TextColor(p.Text)
						ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Direction(ui.LeftToRight).Children(func() {
							ui.Text(c, m.Req.KeyType).FontSize(p.FS(11)).FontWeight(p.MonoFW(700)).Font(p.Mono()).TextColor(p.Accent)
							ui.Text(c, m.Req.Fingerprint).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text)
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshhk-reject", nil, i18n.T("t_ssh_hostkey_reject_btn"), false) {
							a.submitHostKeyConfirmModal(false)
						}
						if uikit.RenderPrimaryAction(c, p, "sshhk-trust", uikit.IconCheck, i18n.T("t_ssh_hostkey_trust_btn")) {
							a.submitHostKeyConfirmModal(true)
						}
					})
				})
			})
		})
	})
}

// renderSSHSnippetParamModal 渲染参数化快捷命令片段的实时填参执行浮窗
func (a *Module) renderSSHSnippetParamModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.snippetParamModal
	panelW := a.sshModalWidth(c, 480, 520)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-sp-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshsp-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sshsp-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(m.Snippet.Name).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconBolt).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, m.Snippet.Name).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sshsp-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(9).Children(func() {
						for _, pr := range m.Params {
							val := m.Values[pr.Name]
							uikit.RenderFieldLabel(c, p, pr.Name, "")
							a.renderSSHLTRInput(c, p, "sshsp-p-"+pr.Name, &val, pr.DefaultValue, pr.Name, false)
							m.Values[pr.Name] = val
						}
						preview := sshcore.RenderSnippetTemplate(m.Snippet.Command, m.Values)
						uikit.RenderFieldLabel(c, p, i18n.T("t_ssh_snip_param_preview"), "")
						ui.Box(c).FillWidth().Padding(8, 10).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).Direction(ui.LeftToRight).Children(func() {
							ui.Text(c, preview).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Accent)
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sshsp-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sshsp-run", uikit.IconPlay, i18n.T("t_ssh_snip_param_run")) {
							a.commitSnippetParamModal()
						}
					})
				})
			})
		})
	})
}

// renderSSHCommandPaletteModal 渲染 Ctrl+Shift+P 全局 SSH 命令/主机/跨主机历史快速检索面板
func (a *Module) renderSSHCommandPaletteModal(c *ui.Context, p uikit.Palette) {
	ws := a.sshWS
	m := &ws.paletteModal
	panelW := a.sshModalWidth(c, 580, 620)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-pal-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sshpal-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("sshpal-panel")).Width(panelW).MaxHeight(540).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_ssh_palette_title")).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(10, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconSearch).Size(15, 15).TextColor(p.Accent).Shrink(0)
						inp := ui.TextInputBase(c.Key("sshpal-q"), &m.Query).Grow(1).MinWidth(0).
							FontSize(p.FS(13)).TextColor(p.Text).Placeholder(i18n.T("t_ssh_palette_placeholder")).Label(i18n.T("t_ssh_palette_title"))
						if inp.Shortcut(0, ui.KeyEscape) {
							m.Open = false
						}
						if inp.Shortcut(0, ui.KeyEnter) && strings.HasPrefix(strings.TrimSpace(m.Query), "#") {
							aiPrompt := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.Query), "#"))
							m.Open = false
							a.openSSHAICommandGenModal(a.focusedTerminalTab(), aiPrompt)
						}
						if uikit.RenderIconButton(c, p, "sshpal-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Row(c).Padding(0, 14, 8, 14).Gap(5).Wrap().Children(func() {
						for _, f := range []struct {
							id    string
							label string
						}{
							{"all", i18n.T("t_ssh_palette_filter_all")},
							{"hosts", i18n.T("t_ssh_tab_hosts")},
							{"snippets", i18n.T("t_ssh_snippets_title")},
							{"macros", i18n.T("t_ssh_action_macros")},
							{"history", i18n.T("t_ssh_palette_filter_history")},
							{"logs", i18n.T("t_ssh_palette_filter_logs")},
						} {
							if uikit.RenderToggleChip(c, p, "pal-f-"+f.id, f.label, m.Filter == f.id) {
								m.Filter = f.id
							}
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					rawQuery := strings.TrimSpace(m.Query)
					q := strings.ToLower(rawQuery)
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Children(func() {
							// 0. 以 # 开头的自然语言请求直达 AI 命令生成副驾
							if strings.HasPrefix(rawQuery, "#") {
								aiPrompt := strings.TrimSpace(strings.TrimPrefix(rawQuery, "#"))
								aiRow := ui.ButtonBase(c.Key("pal-ai-gen")).FillWidth().Height(34).Padding(0, 10).Radius(7).
									Background(p.AccentSoft).Border(1, p.AccentBorder).
									Justify(ui.Start).AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(i18n.T("t_ssh_ai_mode_generate"))
								aiRow.Children(func() {
									ui.Icon(c, uikit.IconSparkle).Size(13, 13).TextColor(p.Accent).Shrink(0)
									ui.Text(c, i18n.T("t_ssh_ai_mode_generate")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Accent).SingleLine()
									ui.Text(c, aiPrompt).FontSize(p.FS(11)).TextColor(p.Text).Grow(1).SingleLine()
								})
								if aiRow.Clicked() {
									m.Open = false
									a.openSSHAICommandGenModal(a.focusedTerminalTab(), aiPrompt)
								}
							}
							// 1. 主机秒连
							if m.Filter == "all" || m.Filter == "hosts" {
								for _, h := range ws.hosts {
									hc := h
									if q != "" && !strings.Contains(strings.ToLower(hc.Name+" "+hc.Host+" "+hc.User), q) {
										continue
									}
									row := ui.ButtonBase(c.Key("pal-h-"+hc.ID)).FillWidth().Height(30).Padding(0, 8).Radius(6).
										Justify(ui.Start).AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(hc.Name)
									if row.Hovered() {
										row.Background(p.CardHover)
									}
									row.Children(func() {
										ui.Icon(c, uikit.IconSSH).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
										if hc.EnvTier != "" {
											a.renderSSHEnvTierBadge(c, p, hc.EnvTier)
										}
										ui.Text(c, hc.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
										ui.Text(c, hc.EndpointLabel()).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
										ui.Text(c, i18n.T("t_ssh_host_menu_connect")).FontSize(p.FS(10)).TextColor(p.Accent).SingleLine()
									})
									if row.Clicked() {
										m.Open = false
										a.ConnectSSHHost(hc, "", "")
									}
								}
							}
							// 2. 快捷命令（含参数化模板）
							if m.Filter == "all" || m.Filter == "snippets" {
								for _, sn := range ws.snippets {
									snCopy := sn
									if q != "" && !strings.Contains(strings.ToLower(snCopy.Name+" "+snCopy.Command), q) {
										continue
									}
									row := ui.ButtonBase(c.Key("pal-s-"+snCopy.ID)).FillWidth().Height(30).Padding(0, 8).Radius(6).
										Justify(ui.Start).AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(snCopy.Name)
									if row.Hovered() {
										row.Background(p.CardHover)
									}
									row.Children(func() {
										ui.Icon(c, uikit.IconBolt).Size(12.5, 12.5).TextColor(p.Warning).Shrink(0)
										ui.Text(c, snCopy.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
										ui.Text(c, snCopy.Command).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
									})
									if row.Clicked() {
										m.Open = false
										a.executeSnippet(snCopy, ws.broadcastEnabled)
									}
								}
							}
							// 3. 跨主机历史命令
							if m.Filter == "all" || m.Filter == "history" {
								for _, hi := range ws.cmdHistory {
									hiCopy := hi
									if q != "" && !strings.Contains(strings.ToLower(hiCopy.Command+" "+hiCopy.HostName), q) {
										continue
									}
									row := ui.ButtonBase(c.Key("pal-hi-"+hiCopy.ID)).FillWidth().Height(30).Padding(0, 8).Radius(6).
										Justify(ui.Start).AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(hiCopy.Command)
									if row.Hovered() {
										row.Background(p.CardHover)
									}
									row.Children(func() {
										ui.Icon(c, uikit.IconHistory).Size(12.5, 12.5).TextColor(p.TextMuted).Shrink(0)
										ui.Text(c, hiCopy.Command).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.Text).Grow(1).SingleLine()
										ui.Text(c, hiCopy.HostName).FontSize(p.FS(10)).TextColor(p.TextMuted).SingleLine()
									})
									if row.Clicked() {
										m.Open = false
										a.sendCommandToTerminal(hiCopy.Command, true, ws.broadcastEnabled)
									}
								}
							}
							// 4. 运维宏回放
							if m.Filter == "all" || m.Filter == "macros" {
								for _, mc := range ws.macros {
									mcCopy := mc
									if q != "" && !strings.Contains(strings.ToLower(mcCopy.Name+" "+mcCopy.Description), q) {
										continue
									}
									row := ui.ButtonBase(c.Key("pal-mc-"+mcCopy.ID)).FillWidth().Height(30).Padding(0, 8).Radius(6).
										Justify(ui.Start).AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(mcCopy.Name)
									if row.Hovered() {
										row.Background(p.CardHover)
									}
									row.Children(func() {
										ui.Icon(c, uikit.IconPlay).Size(12, 12).TextColor(p.Accent).Shrink(0)
										ui.Text(c, mcCopy.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
										ui.Text(c, mcCopy.Description).FontSize(p.FS(10.5)).TextColor(p.TextMuted).Grow(1).SingleLine()
									})
									if row.Clicked() {
										m.Open = false
										a.runMacroOnTab(a.focusedTerminalTab(), mcCopy)
									}
								}
							}
							// 5. FTS5 归档历史 SSH 日志全文搜索
							if m.Filter == "logs" || (m.Filter == "all" && len(rawQuery) >= 2 && !strings.HasPrefix(rawQuery, "#")) {
								if ws.logSearchQuery != rawQuery {
									a.searchSSHLogsInFTS(rawQuery)
								}
								for _, lh := range ws.logSearchHits {
									lhCopy := lh
									row := ui.ButtonBase(c.Key("pal-log-"+lhCopy.Key)).FillWidth().Height(32).Padding(0, 8).Radius(6).
										Justify(ui.Start).AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(lhCopy.Title)
									if row.Hovered() {
										row.Background(p.CardHover)
									}
									row.Children(func() {
										ui.Icon(c, uikit.IconArchive).Size(12, 12).TextColor(p.Cyan).Shrink(0)
										ui.Text(c, lhCopy.Title).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
										ui.Text(c, lhCopy.Summary).FontSize(p.FS(10)).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
									})
									if row.Clicked() {
										a.touchSSHVaultActivity()
										a.copyTextToClipboard(lhCopy.Title, lhCopy.Summary)
									}
								}
							}
						})
					})
				})
			})
		})
	})
}

// renderSSHSFTPOpModal 渲染 SFTP 重命名 / 修改权限 chmod / 新建空文件紧凑弹窗
func (a *Module) renderSSHSFTPOpModal(c *ui.Context, p uikit.Palette) {
	m := &a.sshWS.sftpOpModal
	panelW := a.sshModalWidth(c, 410, 446)
	ui.Overlay(c, func() {
		ui.Box(c.Key("ssh-sftpop-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			if !m.Open {
				return
			}
			back := ui.Box(c.Key("sftpop-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(backdropMotion)
			if back.Clicked() {
				m.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_ssh_sftp_menu_rename")
				if m.Kind == "chmod" {
					title = i18n.T("t_ssh_sftp_menu_chmod")
				} else if m.Kind == "newfile" {
					title = i18n.T("t_ssh_sftp_new_file_btn")
				}
				panel := ui.Column(c.Key("sftpop-panel")).Width(panelW).Radius(13).Background(p.Drawer).
					Border(1, p.BorderStrong).Shadow(0, 14, 38, 0, p.ShadowDrawer).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(modalMotion)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "sftpop-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							m.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						if m.ErrMsg != "" {
							ui.Text(c, m.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
						switch m.Kind {
						case "chmod":
							ui.Text(c, m.TargetPath).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
							ui.Row(c).Gap(5).Wrap().Children(func() {
								for _, oct := range []string{"755", "644", "600", "700", "775"} {
									if uikit.RenderToggleChip(c, p, "chm-"+oct, oct, m.ModeOctal == oct) {
										m.ModeOctal = oct
									}
								}
							})
							a.renderSSHLTRInput(c, p, "sftpop-oct", &m.ModeOctal, "755", "chmod", false)
						default:
							a.renderSSHLTRInput(c, p, "sftpop-name", &m.InputText, "config.yaml", title, false)
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "sftpop-cancel", nil, i18n.T("t_ssh_action_cancel"), false) {
							m.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "sftpop-ok", uikit.IconCheck, i18n.T("t_ssh_settings_done")) {
							a.commitSFTPOpModal()
						}
					})
				})
			})
		})
	})
}
