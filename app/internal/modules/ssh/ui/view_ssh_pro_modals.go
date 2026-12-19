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
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderSSHEnvTierBadge 渲染主机环境等级色标（PROD 红 / STAGING 橙 / DEV 蓝）
func (a *Module) renderSSHEnvTierBadge(p uikit.Palette, tier string) {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "prod":

		ui.Box().Style(s.Padding(0, 4), s.Radius(4), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.45)), s.NoShrink(true)).Children(func() {

			ui.Text("PROD").Style(s.FontSize(p.FS(8.5)), s.FontWeight(s.Weight(p.FW(800))), s.TextColor(p.Danger), s.SingleLine(true)).Direction(ui.LeftToRight)
		})
	case "staging":

		ui.Box().Style(s.Padding(0, 4), s.Radius(4), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.45)), s.NoShrink(true)).Children(func() {

			ui.Text("STG").Style(s.FontSize(p.FS(8.5)), s.FontWeight(s.Weight(p.FW(800))), s.TextColor(p.Warning), s.SingleLine(true)).Direction(ui.LeftToRight)
		})
	case "dev":

		ui.Box().Style(s.Padding(0, 4), s.Radius(4), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.NoShrink(true)).Children(func() {

			ui.Text("DEV").Style(s.FontSize(p.FS(8.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent), s.SingleLine(true)).Direction(ui.LeftToRight)
		})
	}
}

// renderSSHInspectFloatingPanel 渲染底部动态监控栏点击后展开的紧凑深度运维下钻抽屉（进程/端口转隧道/Docker/多盘多卡）
func (a *Module) renderSSHInspectFloatingPanel(p uikit.Palette) {
	ws := a.sshWS
	d := &ws.inspectDrawer
	filterRev := ui.NewSignal[uint64](0)

	resolveHost := func() (string, string) {
		hostID := d.HostID
		if hostID == "" {
			if tab := a.focusedTerminalTab(); tab != nil {
				hostID = tab.HostID
			}
		}
		hostName := hostID
		if h, ok := a.findSSHHost(hostID); ok {
			hostName = h.Name
		}
		return hostID, hostName
	}

	ui.Column().Key("ssh-inspect-drawer").Style(
		s.Height(func() s.Length {
			a.termRev.Track()
			hostID, _ := resolveHost()
			if d.SubTab == 5 && a.journalOpen && a.journalHostID == hostID {
				return s.Px(340)
			}
			return s.Px(262)
		}),
		s.NoShrink(true),
		s.Width(s.Fill),
		s.Background(p.Drawer),
		s.BorderColor(p.BorderStrong),
		s.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		// 顶部标题与 7 子页签切换条（搜索框与按钮稳定驻留防止输入失焦）
		ui.Row().Unselectable().Style(s.Height(34), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(func() string {
				a.termRev.Track()
				_, hostName := resolveHost()
				return hostName
			}).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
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
				stCopy := st
				renderSSHToggleChipReactive(p, fmt.Sprintf("ins-tab-%d", stCopy.idx),
					func() string { return stCopy.label },
					func() bool { a.termRev.Track(); return d.SubTab == stCopy.idx },
					func() {
						hostID, _ := resolveHost()
						d.SubTab = stCopy.idx
						a.bumpTerm()
						if stCopy.idx == 4 {
							a.ensureSSHMetricsHistoryLoaded(hostID, false)
						} else if stCopy.idx == 5 {
							a.ensureSystemdUnitsLoaded(hostID)
						}
					})
			}
			ui.Spacer()

			ui.Show(func() bool { a.termRev.Track(); return d.SubTab == 0 }, func() {
				ui.Row().Style(s.Width(150), s.Height(22), s.Padding(0, 6), s.Radius(5), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
					sig := uikit.BindString(&d.ProcFilter, func(_ string) {
						filterRev.Set(filterRev.Peek() + 1)
					})
					ui.TextInputBase(sig).
						Placeholder(i18n.T("t_ssh_inspect_proc_filter")).
						Key("ins-proc-filter").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.TextColor(p.Text)).
						Label(i18n.T("t_ssh_inspect_proc_filter"))
				})
			})
			ui.Show(func() bool { a.termRev.Track(); return d.SubTab == 5 }, func() {
				ui.Row().Style(s.Width(165), s.Height(22), s.Padding(0, 6), s.Radius(5), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.TextMuted), s.NoShrink(true))
					sig := uikit.BindString(&a.systemdFilter, func(_ string) {
						filterRev.Set(filterRev.Peek() + 1)
					})
					ui.TextInputBase(sig).
						Placeholder(i18n.T("t_sftp_systemd_filter_placeholder")).
						Key("ins-sv-filter").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.TextColor(p.Text)).
						Label(i18n.T("t_sftp_systemd_filter_placeholder"))
				})
			})
			a.renderSSHTinyBtn(p, "ins-refresh", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false, func() {
				hostID, _ := resolveHost()
				if d.SubTab == 4 {
					a.ensureSSHMetricsHistoryLoaded(hostID, true)
				} else if d.SubTab == 5 {
					a.refreshSystemdUnitsAsync(hostID)
					a.refreshSSHInspectAsync(hostID)
				} else {
					a.refreshSSHInspectAsync(hostID)
				}
				a.bumpTerm()
			})
			a.renderMiniActionBtn(p, "ins-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
				d.Open = false
				a.bumpTerm()
			})
		})

		ui.Show(func() bool {
			a.termRev.Track()
			return d.ErrMsg != "" && d.SubTab != 4
		}, func() {
			ui.Row().Style(s.Padding(8, 12), s.Gap(6), s.Background(p.DangerSoft), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Danger), s.NoShrink(true))
				ui.Text(func() string {
					a.termRev.Track()
					return d.ErrMsg
				}).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger), s.Grow(1), s.SingleLine(true))
			})
		})

		// ScrollView 常驻外层，确保切换或后台刷新不会重置滚距
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(func() uint64 {
				a.termRev.Track()
				_ = filterRev.Get()
				hostID, _ := resolveHost()
				h := newSSHHash64()
				h.writeString(hostID)
				h.writeInt(d.SubTab)
				h.writeBool(d.Loading)
				h.writeString(d.ProcFilter)
				if d.Snap != nil {
					h.writeBool(true)
					h.writeString(d.Snap.HostID)
					h.writeInt64(d.Snap.SampledAt.UnixNano())
					h.writeInt(len(d.Snap.Processes))
					h.writeInt(len(d.Snap.Ports))
					h.writeInt(len(d.Snap.Containers))
					h.writeInt(len(d.Snap.Disks))
					h.writeInt(len(d.Snap.GPUs))
					h.writeInt(len(d.Snap.CronJobs))
				}
				if d.SubTab == 4 {
					h.writeString(a.sshHistHostID)
					h.writeBool(a.sshHistLoading)
					h.writeInt(len(a.sshHistRecords))
					h.writeString(a.sshHistErr)
					h.writeInt64(a.sshHistLoadedAt.UnixNano())
				} else if d.SubTab == 5 {
					h.writeString(a.systemdHostID)
					h.writeString(a.systemdFilter)
					h.writeBool(a.systemdLoading)
					h.writeInt(len(a.systemdUnits))
					h.writeString(a.systemdErr)
					h.writeBool(a.journalOpen)
					h.writeString(a.journalHostID)
					h.writeString(a.journalUnit)
					h.writeBool(a.journalLoading)
					h.writeString(a.journalErr)
					h.writeInt(len(a.journalLogs))
				}
				return h.sum()
			}, func(_ uint64) {
				hostID, hostName := resolveHost()
				if d.SubTab == 4 {
					a.ensureSSHMetricsHistoryLoaded(hostID, false)
					a.renderSSHMetricsHistoryTab(p, hostID)
					return
				}
				// 严格校验快照 HostID 与当前抽屉绑定主机一致，防止旧主机数据渲染并触发跨主机误操作
				snap := d.Snap
				if snap != nil && snap.HostID != hostID {
					snap = nil
				}

				if d.Loading && snap == nil {
					ui.Column().Style(s.Width(s.Fill), s.Padding(24), s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T("t_ssh_monbar_sampling")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
					})
					return
				}

				if snap == nil {
					ui.Column().Style(s.Width(s.Fill), s.Padding(24), s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T("t_ssh_monitor_no_data_hint")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
					})
					return
				}
				actionHostID := snap.HostID

				ui.Column().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(4)).Children(func() {
					switch d.SubTab {
					case 0: // 进程 Top
						q := strings.ToLower(strings.TrimSpace(d.ProcFilter))
						ui.Row().Style(s.Padding(2, 6), s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Text("PID").Style(s.Width(52), s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
							ui.Text("USER").Style(s.Width(68), s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
							ui.Text("CPU%").Style(s.Width(48), s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
							ui.Text("MEM").Style(s.Width(64), s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
							ui.Text("COMMAND").Style(s.Grow(1), s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextMuted), s.SingleLine(true))
						})
						for _, pr := range snap.Processes {
							prCopy := pr
							if q != "" && !strings.Contains(strings.ToLower(prCopy.Command+" "+prCopy.User+fmt.Sprintf(" %d", prCopy.PID)), q) {
								continue
							}
							ui.Row().Key(fmt.Sprintf("ins-pr-%d", prCopy.PID)).Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 6), s.Gap(8), s.Radius(5), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
								ui.Textf("%d", prCopy.PID).Style(s.Width(52), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text(prCopy.User).Style(s.Width(68), s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Textf("%.1f%%", prCopy.CPUPct).Style(s.Width(48), s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(sshMetricLevelColor(p, prCopy.CPUPct, p.Accent)), s.SingleLine(true))
								ui.Textf("%.0fM", prCopy.RSSMB).Style(s.Width(64), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text(prCopy.Command).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
								a.renderSSHTinyBtn(p, fmt.Sprintf("kill-%d", prCopy.PID), nil, "TERM", false, func() {
									a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_inspect_kill_confirm_title"),
										Message:      fmt.Sprintf("[%s] %s", hostName, i18n.Tf("t_ssh_inspect_kill_confirm_msg", i18n.Args{"pid": prCopy.PID, "cmd": uikit.TruncateText(prCopy.Command, 60)})),
										ConfirmLabel: "SIGTERM",
										Danger:       true,
										OnConfirm:    func() { a.killRemoteProcessAsync(actionHostID, prCopy.PID, false) },
									})
								})
								a.renderSSHTinyBtn(p, fmt.Sprintf("kill9-%d", prCopy.PID), nil, "KILL", false, func() {
									a.confirm(host.ConfirmSpec{Title: i18n.T("t_ssh_inspect_kill_confirm_title"),
										Message:      fmt.Sprintf("[%s] %s", hostName, i18n.Tf("t_ssh_inspect_kill_confirm_msg", i18n.Args{"pid": prCopy.PID, "cmd": uikit.TruncateText(prCopy.Command, 60)})),
										ConfirmLabel: "SIGKILL -9",
										Danger:       true,
										OnConfirm:    func() { a.killRemoteProcessAsync(actionHostID, prCopy.PID, true) },
									})
								})
							})
						}

					case 1: // 监听端口 + 一键转为本地 -L 转发隧道
						if len(snap.Ports) == 0 {
							ui.Text(i18n.T("t_ssh_inspect_no_ports")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
							return
						}
						for idx, lp := range snap.Ports {
							lpCopy := lp
							ui.Row().Key(fmt.Sprintf("ins-pt-%d-%d", idx, lpCopy.Port)).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(8), s.Radius(6), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, strings.ToUpper(lpCopy.Proto))
								ui.Textf("%s:%d", lpCopy.BindAddr, lpCopy.Port).Style(s.Width(150), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.MonoFW(700))), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
								procTxt := lpCopy.ProcessName
								if lpCopy.PID > 0 {
									procTxt = fmt.Sprintf("%s (PID %d)", firstNonEmpty(lpCopy.ProcessName, "proc"), lpCopy.PID)
								}
								ui.Text(procTxt).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
								a.renderSSHTinyBtn(p, fmt.Sprintf("fwd-pt-%d-%d", idx, lpCopy.Port), uikit.IconTunnel, i18n.T("t_ssh_inspect_forward_port_btn"), true, func() {
									a.quickForwardRemotePort(actionHostID, lpCopy)
								})
							})
						}

					case 2: // Docker 容器
						if len(snap.Containers) == 0 {
							ui.Text(i18n.T("t_ssh_inspect_no_docker")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
							return
						}
						for _, ct := range snap.Containers {
							ctCopy := ct
							running := ctCopy.State == "running"
							ui.Row().Key("ins-dk-"+ctCopy.ID).Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Gap(8), s.Radius(6), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
								dotCol := p.TextMuted
								if running {
									dotCol = p.Success
								}
								ui.Box().Style(uikit.SizeAttr(6.5, 6.5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
								ui.Text(ctCopy.Name).Style(s.Width(130), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text(ctCopy.Image).Style(s.Width(170), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text(firstNonEmpty(ctCopy.Ports, ctCopy.Status)).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
								if running {
									a.renderSSHTinyBtn(p, "dk-exec-"+ctCopy.ID, uikit.IconTerminal, "Exec", false, func() {
										a.sendCommandToHostTerminal(actionHostID, fmt.Sprintf("docker exec -it %s sh -c 'command -v bash >/dev/null && exec bash || exec sh'", ctCopy.Name), true)
									})
									a.renderSSHTinyBtn(p, "dk-log-"+ctCopy.ID, uikit.IconFile, i18n.T("t_ssh_inspect_docker_logs"), false, func() {
										a.sendCommandToHostTerminal(actionHostID, fmt.Sprintf("docker logs -f --tail=120 %s", ctCopy.Name), true)
									})
									a.renderSSHTinyBtn(p, "dk-rst-"+ctCopy.ID, uikit.IconRefresh, i18n.T("t_ssh_inspect_docker_restart"), false, func() {
										a.runRemoteDockerActionAsync(actionHostID, ctCopy.ID, "restart")
									})
									a.renderSSHTinyBtn(p, "dk-stp-"+ctCopy.ID, uikit.IconStop, i18n.T("t_ssh_tunnels_stop_btn"), false, func() {
										a.runRemoteDockerActionAsync(actionHostID, ctCopy.ID, "stop")
									})
								} else {
									a.renderSSHTinyBtn(p, "dk-sta-"+ctCopy.ID, uikit.IconPlay, i18n.T("t_ssh_tunnels_start_btn"), true, func() {
										a.runRemoteDockerActionAsync(actionHostID, ctCopy.ID, "start")
									})
								}
							})
						}

					case 3: // 多盘挂载点 & 多卡 GPU
						ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
								ui.Text(i18n.T("t_ssh_inspect_disks_heading")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextSecondary))
								for _, dk := range snap.Disks {
									ui.Column().Key("ins-dkm-"+dk.Mount).Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(3), s.Radius(6), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Direction(ui.LeftToRight).Children(func() {
											ui.Text(dk.Mount).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.MonoFW(700))), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
											ui.Textf("%.0f/%.0f GB (%d%%)", dk.UsedGB, dk.TotalGB, dk.UsedPct).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.SingleLine(true))
										})
										ui.Box().Style(s.Width(s.Fill), s.Height(4), s.Radius(99), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {
											ui.Box().Style(s.Width(s.Percent(float32(uikit.Clamp01(float64(dk.UsedPct)/100.0)*100))), s.Height(s.Fill), s.Radius(99), s.Background(sshMetricLevelColor(p, float64(dk.UsedPct), p.Accent)))
										})
									})
								}
							})
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(5)).Children(func() {
								ui.Text(i18n.T("t_ssh_inspect_gpus_heading")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.TextSecondary))
								if len(snap.GPUs) == 0 {
									ui.Text(i18n.T("t_ssh_inspect_no_gpus")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
								}
								for _, g := range snap.GPUs {
									vramPct := 0.0
									if g.MemTotalMB > 0 {
										vramPct = float64(g.MemUsedMB) * 100.0 / float64(g.MemTotalMB)
									}
									ui.Column().Key(fmt.Sprintf("ins-gpu-%d", g.Index)).Style(s.Width(s.Fill), s.Padding(6, 8), s.Gap(3), s.Radius(6), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Direction(ui.LeftToRight).Children(func() {
											ui.Textf("GPU %d · %s", g.Index, g.Name).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
											ui.Textf("%d%% · %d°C", g.UtilPct, g.TempC).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(p.Accent), s.SingleLine(true))
										})
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Direction(ui.LeftToRight).Children(func() {
											ui.Box().Style(s.Grow(1), s.Height(4), s.Radius(99), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Children(func() {
												ui.Box().Style(s.Width(s.Percent(float32(uikit.Clamp01(vramPct/100.0)*100))), s.Height(s.Fill), s.Radius(99), s.Background(p.Cyan))
											})
											ui.Textf("%d/%d MiB", g.MemUsedMB, g.MemTotalMB).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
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
							ui.Text(i18n.T("t_sftp_systemd_loading")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
							return
						}
						if a.systemdErr != "" && a.systemdHostID == actionHostID {
							ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Gap(6), s.Radius(6), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
								ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Danger), s.NoShrink(true))
								ui.Text(a.systemdErr).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger), s.Grow(1), s.SingleLine(true))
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
							ui.Text(i18n.T("t_ssh_inspect_no_systemd")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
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
								ui.Row().Key("ins-sv-"+svCopy.Unit).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(7), s.Radius(6), s.Background(rowBg), s.BorderWidth(1), s.BorderColor(rowBorder), s.Align(s.Center)).Children(func() {
									dotCol := p.TextMuted
									if active {
										dotCol = p.Success
									} else if strings.EqualFold(svCopy.Active, "failed") {
										dotCol = p.Danger
									}
									ui.Box().Style(uikit.SizeAttr(6.5, 6.5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
									nameBtn := ui.ButtonBase().Key("sv-pick-"+svCopy.Unit).Style(s.Width(176), s.Height(24), s.Justify(s.Start), s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true)).Label(svCopy.Unit)
									nameBtn.Children(func() {
										ui.Text(svCopy.Unit).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
									})
									nameBtn.OnClick(uikit.Action(func() {
										a.fetchSystemdJournalAsync(actionHostID, svCopy.Unit, 100)
									}))
									uikit.RenderBadge(p, p.SurfaceSub, dotCol, svCopy.Active+"/"+svCopy.Sub)
									ui.Text(svCopy.Description).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
									a.renderSSHTinyBtn(p, "sv-log-"+svCopy.Unit, uikit.IconFile, i18n.T("t_sftp_systemd_btn_logs"), selectedLog, func() {
										a.fetchSystemdJournalAsync(actionHostID, svCopy.Unit, 100)
									})
									if active {
										a.renderSSHTinyBtn(p, "sv-rst-"+svCopy.Unit, uikit.IconRefresh, i18n.T("t_ssh_inspect_docker_restart"), false, func() {
											a.confirmSystemdServiceAction(actionHostID, hostName, svCopy.Unit, "restart")
										})
										a.renderSSHTinyBtn(p, "sv-stp-"+svCopy.Unit, uikit.IconStop, i18n.T("t_ssh_tunnels_stop_btn"), false, func() {
											a.confirmSystemdServiceAction(actionHostID, hostName, svCopy.Unit, "stop")
										})
									} else {
										a.renderSSHTinyBtn(p, "sv-sta-"+svCopy.Unit, uikit.IconPlay, i18n.T("t_ssh_tunnels_start_btn"), true, func() {
											a.confirmSystemdServiceAction(actionHostID, hostName, svCopy.Unit, "start")
										})
									}
								})
							}
						}

						// 内嵌 journalctl 最近 100 行日志查看面板
						if a.journalOpen && a.journalHostID == actionHostID {
							ui.Column().Key("ins-journal-panel").Style(s.Width(s.Fill), s.Margin(6, 0, 0, 0), s.Radius(8), s.Background(p.CodeBg), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Overflow(s.Clip)).Children(func() {
								ui.Row().Unselectable().Style(s.Height(28), s.Padding(0, 10), s.Gap(6), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
									ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
									ui.Text(i18n.Tf("t_sftp_systemd_journal_title", i18n.Args{"unit": a.journalUnit, "lines": 100})).
										Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
									ui.Spacer()
									a.renderSSHTinyBtn(p, "jrn-ref", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false, func() {
										a.fetchSystemdJournalAsync(actionHostID, a.journalUnit, 100)
									})
									a.renderSSHTinyBtn(p, "jrn-follow", uikit.IconTerminal, i18n.T("t_sftp_systemd_journal_follow"), false, func() {
										a.sendCommandToHostTerminal(actionHostID, fmt.Sprintf("journalctl -u %s -n 100 -f", a.journalUnit), true)
									})
									if a.journalLogs != "" {
										a.renderSSHTinyBtn(p, "jrn-copy", uikit.IconCopy, i18n.T("t_ssh_action_copy_short"), false, func() {
											a.copyTextToClipboard(a.journalUnit, a.journalLogs)
										})
									}
									a.renderMiniActionBtn(p, "jrn-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
										a.journalOpen = false
									})
								})
								if a.journalLoading {
									ui.Box().Style(s.Padding(10, 12)).Children(func() {
										ui.Text(i18n.T("t_sftp_systemd_journal_loading")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
									})
								} else if a.journalErr != "" {
									ui.Box().Style(s.Padding(8, 12), s.Background(p.DangerSoft)).Children(func() {
										ui.Text(a.journalErr).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger)).Direction(ui.LeftToRight)
									})
								} else {
									logText := strings.TrimSpace(a.journalLogs)
									if logText == "" {
										logText = i18n.T("t_sftp_systemd_journal_empty")
									}
									ui.ScrollView().Key("jrn-scroll-"+a.journalUnit).Style(s.Width(s.Fill), s.Height(138)).Children(func() {
										ui.Box().Selectable().Style(s.Padding(8, 10), s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
											ui.Text(logText).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
										})
									})
								}
							})
						}

					case 6: // Crontab 定时任务巡检
						if len(snap.CronJobs) == 0 {
							ui.Text(i18n.T("t_ssh_inspect_no_cron")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
							return
						}
						for idx, cj := range snap.CronJobs {
							cjCopy := cj
							ui.Row().Key(fmt.Sprintf("ins-cj-%d", idx)).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(8), s.Radius(6), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
								uikit.RenderBadge(p, p.AccentSoft, p.Accent, cjCopy.Schedule)
								ui.Text(cjCopy.Source).Style(s.Width(110), s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text(cjCopy.Command).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
								a.renderSSHTinyBtn(p, fmt.Sprintf("cj-cp-%d", idx), uikit.IconCopy, i18n.T("t_ssh_action_copy_short"), false, func() {
									a.copyTextToClipboard("cron", cjCopy.Command)
								})
							})
						}
					}
				})
			})
		})
	})
}

// renderSSHMetricsHistoryTab 渲染从 DuckDB ssh_host_metrics 加载的远端主机历史监控趋势（CPU / 内存 / 磁盘 / 负载均值与峰值）
func (a *Module) renderSSHMetricsHistoryTab(p uikit.Palette, hostID string) {

	if a.sshHistLoading && len(a.sshHistRecords) == 0 {
		ui.Column().Style(s.Width(s.Fill), s.Padding(24), s.Align(s.Center)).Children(func() {

			ui.Text(i18n.T("t_ssh_history_loading")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
		})
		return
	}

	if a.sshHistErr != "" && len(a.sshHistRecords) == 0 {

		ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(6), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {

			ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Danger), s.NoShrink(true))

			ui.Text(a.sshHistErr).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger), s.Grow(1))
		})
		return
	}
	recs := a.sshHistRecords

	if len(recs) == 0 || a.sshHistHostID != hostID {
		ui.Column().Style(s.Width(s.Fill), s.Padding(24), s.Align(s.Center)).Children(func() {

			ui.Text(i18n.T("t_ssh_history_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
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

	ui.Column().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {

			ui.Text(i18n.Tf("t_ssh_history_samples_meta", i18n.Args{
				"count": n,
				"from":  fromT.Format(timeFmt),
				"to":    toT.Format(timeFmt),
			})).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))

			if last := recs[n-1]; last.MemTotalMB > 0 {

				ui.Textf("RAM %.1f/%.0f GB", float64(last.MemUsedMB)/1024.0, float64(last.MemTotalMB)/1024.0).
					Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			a.renderSSHHistorySeriesCard(p, "cpu-"+hostID, i18n.T("t_ssh_history_metric_cpu"),
				fmt.Sprintf("%.1f%%", cpuPts[n-1]),
				fmt.Sprintf("%.1f%%", cpuAvg), fmt.Sprintf("%.1f%%", cpuPeak),
				cpuPts, 100.0, sshMetricLevelColor(p, cpuPeak, p.Accent))
			a.renderSSHHistorySeriesCard(p, "mem-"+hostID, i18n.T("t_ssh_history_metric_mem"),
				fmt.Sprintf("%.1f%%", memPts[n-1]),
				fmt.Sprintf("%.1f%%", memAvg), fmt.Sprintf("%.1f%%", memPeak),
				memPts, 100.0, sshMetricLevelColor(p, memPeak, p.Cyan))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			a.renderSSHHistorySeriesCard(p, "disk-"+hostID, i18n.T("t_ssh_history_metric_disk"),
				fmt.Sprintf("%.0f%%", diskPts[n-1]),
				fmt.Sprintf("%.1f%%", diskAvg), fmt.Sprintf("%.0f%%", diskPeak),
				diskPts, 100.0, sshMetricLevelColor(p, diskPeak, p.Warning))
			a.renderSSHHistorySeriesCard(p, "load-"+hostID, i18n.T("t_ssh_history_metric_load"),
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

func (a *Module) renderSSHHistorySeriesCard(p uikit.Palette, key, title, latest, avgStr, peakStr string, vals []float64, maxVal float64, lineCol s.Color) {
	if maxVal <= 0 {
		maxVal = 100
	}
	snap := append([]float64(nil), vals...)
	bgCol := p.Canvas
	if p.Dark {
		bgCol = s.RGBA(15, 23, 42, 0.65)
	}
	gridCol := p.Divider.Alpha(0.75)
	fillCol := lineCol.Alpha(0.18)

	ui.Column().Key("shist-card-"+key).Style(s.Grow(1), s.MinWidth(0), s.Padding(7, 9), s.Gap(5), s.Radius(7), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

			ui.Text(title).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
			ui.Spacer()

			ui.Text(latest).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.FontFeatures("tnum"), s.TextColor(lineCol), s.SingleLine(true)).Direction(ui.LeftToRight)
		})

		ui.Text(i18n.Tf("t_ssh_history_avg_peak", i18n.Args{"avg": avgStr, "peak": peakStr})).
			Style(s.FontSize(p.FS(9.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))

		ui.Box().Key("shist-plot-"+key).Style(s.Width(s.Fill), s.Height(46), s.Radius(5)).Direction(ui.LeftToRight).Draw(func(pt *ui.Painter, r ui.Rect) {
			pt.Fill(r, bgCol, 5)
			pt.Border(r, gridCol, 0.8, 5)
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
func (a *Module) renderSSHKeyVaultModal(p uikit.Palette) {
	ws := a.sshWS
	m := &ws.keyVaultModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(640, 680)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_key_vault_modal", uikit.DialogMaskLockOptions{
			Busy: func() bool {
				a.modalRev.Track()
				return m.Busy || m.Deploying
			},
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshkv-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(34), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 34)
		ui.Column().Key("sshkv-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(ui.Current())), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Padding(10, 16, 14, 16), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(35), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_keyvault_title")

			panel := ui.Column().Key("sshkv-panel").Selectable().Style(s.Width(panelW), s.MaxHeight(uikit.OverlayMaxHeightFunc(ui.Current(), 640, uikit.DialogMaskHintReserve+24)), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), s.Overflow(s.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
				ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center)).Children(func() {

					ui.Icon(uikit.IconKey).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))

					ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_ssh_modal_host_dpapi_badge"))
					uikit.RenderIconButton(p, "sshkv-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
						m.Open = false
					})

				})
				ui.Row().Style(s.Padding(0, 16, 10, 16), s.Gap(6)).Children(func() {
					for _, t := range []struct {
						idx     int
						labelFn func() string
					}{
						{0, func() string {
							a.modalRev.Track()
							return i18n.Tf("t_ssh_keyvault_tab_list", i18n.Args{"count": len(ws.keys)})
						}},
						{1, func() string { return i18n.T("t_ssh_keyvault_tab_generate") }},
						{2, func() string { return i18n.T("t_ssh_keyvault_tab_import") }},
						{3, func() string { return i18n.T("t_ssh_keyvault_tab_known_hosts") }},
					} {
						tc := t
						renderSSHToggleChipReactive(p, fmt.Sprintf("kv-t-%d", tc.idx), tc.labelFn,
							func() bool { a.modalRev.Track(); return m.Tab == tc.idx },
							func() {
								m.Tab = tc.idx
								m.ErrMsg = ""
								if tc.idx == 3 {
									if !m.AppKnownHostsLoaded {
										a.loadAppKnownHosts()
									}
									if !m.KnownHostsLoaded {
										a.loadLocalKnownHosts()
									}
								}
								a.bumpModal()
							})
					}
				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

				ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.DynamicOn(func() uint64 {
						a.modalRev.Track()
						h := newSSHHash64()
						h.writeInt(m.Tab)
						h.writeString(m.ErrMsg)
						h.writeString(m.StatusMsg)
						h.writeInt(len(ws.keys))
						h.writeString(m.DeployHostID)
						h.writeBool(m.Deploying)
						h.writeString(m.NewType)
						h.writeBool(m.Busy)
						h.writeInt(m.KnownHostsSource)
						h.writeBool(m.AppKnownHostsLoaded)
						h.writeUint64(m.AppKnownHostsRev)
						h.writeInt(len(m.AppKnownHosts))
						h.writeString(m.AppKnownHostRemoveAddr)
						h.writeBool(m.KnownHostsLoaded)
						h.writeInt(len(m.KnownHosts))
						h.writeInt(m.KnownHostRemoveLine)
						h.writeString(m.KnownHostConfirmTail)
						return h.sum()
					}, func(_ uint64) {
						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {

							if m.ErrMsg != "" {

								ui.Text(m.ErrMsg).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
							}

							if m.StatusMsg != "" {

								ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(7), s.Background(p.SuccessSoft)).Children(func() {

									ui.Text(m.StatusMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Success))
								})
							}

							switch m.Tab {
							case 0: // 密钥列表 + 一键 ssh-copy-id 部署公钥
								if len(ws.keys) == 0 {
									ui.Column().Style(s.Width(s.Fill), s.Padding(24), s.Gap(8), s.Align(s.Center)).Children(func() {

										ui.Icon(uikit.IconKey).Style(uikit.SizeAttr(26, 26), s.TextColor(p.TextMuted))

										ui.Text(i18n.T("t_ssh_keyvault_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
									})
									return
								}
								if len(ws.hosts) > 0 {

									ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {

										ui.Text(i18n.T("t_ssh_keyvault_deploy_target_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
										ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
											for _, h := range ws.hosts {
												hc := h
												uikit.RenderToggleChip(p, "kv-dh-"+hc.ID, hc.Name, m.DeployHostID == hc.ID, func() {
													m.DeployHostID = hc.ID
												})

											}
										})
									})
								}
								for _, k := range ws.keys {
									kc := k

									ui.Column().Key("kv-item-"+kc.ID).Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(5), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

											ui.Icon(uikit.IconKey).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))

											ui.Text(kc.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
											uikit.RenderBadge(p, p.AccentSoft, p.Accent, strings.ToUpper(kc.KeyType))
										})

										ui.Text(kc.Fingerprint).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
										ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
											a.renderSSHTinyBtn(p, "kv-cp-"+kc.ID, uikit.IconCopy, i18n.T("t_ssh_keyvault_copy_pub"), false, func() {
												a.copyTextToClipboard(kc.Name, kc.PublicKey)
											})
											if m.DeployHostID != "" {
												depLbl := i18n.T("t_ssh_keyvault_deploy_btn")
												if m.Deploying {
													depLbl = i18n.T("t_ssh_keyvault_deploying")
												}
												a.renderSSHTinyBtn(p, "kv-dep-"+kc.ID, uikit.IconUpload, depLbl, true, func() {
													if !m.Deploying {
														a.deployVaultKeyToHostAsync(kc.ID, m.DeployHostID)
													}
												})
											}
											ui.Spacer()
											a.renderSSHTinyBtn(p, "kv-del-"+kc.ID, uikit.IconTrash, i18n.T("t_ssh_action_delete"), false, func() {
												a.deleteVaultKey(kc.ID)
											})
										})
									})
								}

							case 1: // 纯 Go 生成新密钥对
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_keyvault_name_label"), "")
								uikit.RenderStyledInput(p, "kv-gen-name", &m.NewName, "prod-ed25519-2026", i18n.T("t_ssh_keyvault_name_label"), false)
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_keyvault_algo_label"), "")
								ui.Row().Style(s.Gap(6)).Children(func() {
									uikit.RenderToggleChip(p, "kv-alg-ed", "Ed25519 (Recommended)", m.NewType != "rsa", func() {
										m.NewType = "ed25519"
									})

									uikit.RenderToggleChip(p, "kv-alg-rsa", "RSA 3072", m.NewType == "rsa", func() {
										m.NewType = "rsa"
									})

								})
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_passphrase_label"), i18n.T("t_ssh_modal_host_passphrase_hint"))
								uikit.RenderStyledInput(p, "kv-gen-pass", &m.NewPass, "", i18n.T("t_ssh_modal_host_passphrase_a11y"), true)
								ui.Row().Children(func() {
									uikit.RenderPrimaryAction(p, "kv-gen-go", uikit.IconKey, i18n.T("t_ssh_keyvault_gen_submit"), func() {
										if !m.Busy {
											a.generateVaultKey()
										}
									})

								})

							case 2: // 导入本地私钥文件
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_keyvault_name_label"), "")
								uikit.RenderStyledInput(p, "kv-imp-name", &m.ImportName, "company-ops-key", i18n.T("t_ssh_keyvault_name_label"), false)
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_key_label"), "")
								ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
										a.renderSSHLTRInput(p, "kv-imp-path", &m.ImportPath, `~/.ssh/id_ed25519`, i18n.T("t_ssh_modal_host_key_a11y"), false)
									})
									uikit.RenderPillButton(p, "kv-imp-pick", uikit.IconFolder, i18n.T("t_ssh_modal_host_key_pick"), false, func() {
										if !a.isDemo() {
											keyTitle := i18n.T("t_ssh_dialog_pick_key_file")
											go func() {
												paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win(), Title: keyTitle})
												if err == nil && len(paths) > 0 {
													a.updateUI(func() { m.ImportPath = paths[0] })
												}
											}()
										}
									})

								})
								uikit.RenderFieldLabel(p, i18n.T("t_ssh_modal_host_passphrase_label"), "")
								uikit.RenderStyledInput(p, "kv-imp-pass", &m.ImportPass, "", i18n.T("t_ssh_modal_host_passphrase_a11y"), true)
								ui.Row().Children(func() {
									uikit.RenderPrimaryAction(p, "kv-imp-go", uikit.IconDownload, i18n.T("t_ssh_keyvault_imp_submit"), func() {
										if !m.Busy {
											a.importVaultKey()
										}
									})

								})

							case 3: // 双源已知主机指纹管理（AgentDeck 内置 TOFU 数据库 + 本地 ~/.ssh/known_hosts）
								khFilterRev := ui.NewSignal[uint64](0)
								srcSig := uikit.BindInt(&m.KnownHostsSource, func(v int) {
									m.ErrMsg = ""
									m.StatusMsg = ""
									m.AppKnownHostRemoveAddr = ""
									m.KnownHostRemoveLine = 0
									m.KnownHostConfirmTail = ""
									if v == 0 && !m.AppKnownHostsLoaded {
										a.loadAppKnownHosts()
									} else if v == 1 && !m.KnownHostsLoaded {
										a.loadLocalKnownHosts()
									}
									a.bumpModal()
								})
								ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
									uikit.RenderSegmented(p, srcSig,
										i18n.Tf("t_ssh_known_hosts_src_app", i18n.Args{"count": len(m.AppKnownHosts)}),
										i18n.Tf("t_ssh_known_hosts_src_local", i18n.Args{"count": len(m.KnownHosts)}),
									).Key("kv-kh-src")
								})
								if m.KnownHostsSource == 0 {
									ui.Text(i18n.T("t_ssh_known_hosts_app_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
								}
								ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
										a.renderSSHLTRInput(p, "kv-kh-filter", &m.KnownHostFilter, i18n.T("t_ssh_known_hosts_filter_placeholder"), i18n.T("t_ssh_known_hosts_filter_placeholder"), false, func(_ string) {
											khFilterRev.Set(khFilterRev.Peek() + 1)
										})
									})
									uikit.RenderPillButton(p, "kv-kh-ref", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false, func() {
										m.ErrMsg = ""
										if m.KnownHostsSource == 0 {
											a.loadAppKnownHosts()
										} else {
											a.loadLocalKnownHosts()
										}
										a.bumpModal()
									})
								})
								ui.DynamicOn(func() struct {
									rev  uint64
									src  int
									mask bool
								} {
									a.modalRev.Track()
									return struct {
										rev  uint64
										src  int
										mask bool
									}{khFilterRev.Get(), m.KnownHostsSource, a.privacyMask()}
								}, func(k struct {
									rev  uint64
									src  int
									mask bool
								}) {
									fq := strings.ToLower(strings.TrimSpace(m.KnownHostFilter))
									if k.src == 0 {
										if !m.AppKnownHostsLoaded && m.ErrMsg == "" {
											ui.Text(i18n.T("t_common_loading")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
											return
										}
										if len(m.AppKnownHosts) == 0 {
											ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Align(s.Center)).Children(func() {
												ui.Text(i18n.T("t_ssh_known_hosts_app_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
											})
											return
										}
										hostNames := a.buildHostNameByAddrMap()
										for idx, kh := range m.AppKnownHosts {
											kc := kh
											hostName := hostNames[strings.ToLower(kc.HostAddr)]
											if fq != "" && !strings.Contains(strings.ToLower(kc.HostAddr+" "+hostName+" "+kc.KeyType+" "+kc.Fingerprint), fq) {
												continue
											}
											confirming := m.AppKnownHostRemoveAddr == kc.HostAddr
											ui.Column().Key(fmt.Sprintf("kv-akh-%d-%s", idx, kc.HostAddr)).Style(s.Width(s.Fill), s.Padding(9, 11), s.Gap(5), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
												ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
													addrDisp := a.sshHostPrefix(kc.HostAddr) + a.maskSSHEndpoint(kc.HostAddr)
													ui.Text(addrDisp).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
													if hostNameDisp := a.maskFreeText(hostName); hostNameDisp != "" && !strings.EqualFold(hostNameDisp, addrDisp) {
														uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, hostNameDisp)
													}
													if kc.KeyType != "" {
														uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, kc.KeyType)
													}
												})
												ui.Text(kc.Fingerprint).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
												ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
													if kc.AddedAt > 0 {
														ui.Text(i18n.Tf("t_ssh_known_hosts_app_updated_at", i18n.Args{
															"time": time.UnixMilli(kc.AddedAt).Format("2006-01-02 15:04"),
														})).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.NoShrink(true))
													}
													ui.Spacer()
													a.renderSSHTinyBtn(p, fmt.Sprintf("kv-akh-cp-%d", idx), uikit.IconCopy, i18n.T("t_ssh_known_hosts_copy_fp"), false, func() {
														a.copyTextToClipboard(a.maskSSHEndpoint(kc.HostAddr), kc.Fingerprint)
													})
													if !confirming {
														a.renderSSHTinyBtn(p, fmt.Sprintf("kv-akh-rm-%d", idx), uikit.IconRefresh, i18n.T("t_ssh_known_hosts_app_reset_btn"), false, func() {
															m.AppKnownHostRemoveAddr = kc.HostAddr
															m.ErrMsg = ""
															a.bumpModal()
														})
													} else {
														uikit.RenderDangerAction(p, fmt.Sprintf("kv-akh-ok-%d", idx), uikit.IconTrash, i18n.T("t_ssh_known_hosts_app_confirm_reset"), func() {
															a.confirmRemoveAppKnownHost(kc.HostAddr)
														})
														a.renderSSHTinyBtn(p, fmt.Sprintf("kv-akh-can-%d", idx), uikit.IconClose, i18n.T("t_common_cancel"), false, func() {
															m.AppKnownHostRemoveAddr = ""
															a.bumpModal()
														})
													}
												})
											})
										}
										return
									}
									if len(m.KnownHosts) == 0 {
										ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Align(s.Center)).Children(func() {
											ui.Text(i18n.T("t_ssh_known_hosts_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
										})
										return
									}
									for _, kh := range m.KnownHosts {
										kc := kh
										if fq != "" && !strings.Contains(strings.ToLower(kc.HostDisplay+" "+kc.KeyType+" "+kc.Fingerprint), fq) {
											continue
										}
										confirming := m.KnownHostRemoveLine == kc.LineNumber

										ui.Column().Key(fmt.Sprintf("kv-kh-%d", kc.LineNumber)).Style(s.Width(s.Fill), s.Padding(9, 11), s.Gap(5), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
											ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
												hostDisp := kc.HostDisplay
												if !kc.Hashed {
													hostDisp = a.maskSSHEndpoint(hostDisp)
												}
												ui.Text(hostDisp).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
												uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, kc.KeyType)
												if kc.Hashed {
													uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, "HASHED")
												}
												if kc.Marker != "" {
													uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, kc.Marker)
												}
											})

											ui.Text(kc.Fingerprint).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
											ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
												a.renderSSHTinyBtn(p, fmt.Sprintf("kv-kh-cp-%d", kc.LineNumber), uikit.IconCopy, i18n.T("t_ssh_known_hosts_copy_fp"), false, func() {
													lbl := kc.HostDisplay
													if !kc.Hashed {
														lbl = a.maskSSHEndpoint(lbl)
													}
													a.copyTextToClipboard(lbl, kc.Fingerprint)
												})
												if !confirming {
													a.renderSSHTinyBtn(p, fmt.Sprintf("kv-kh-rm-%d", kc.LineNumber), uikit.IconTrash, i18n.T("t_ssh_known_hosts_remove_btn"), false, func() {
														m.KnownHostRemoveLine = kc.LineNumber
														m.KnownHostConfirmTail = ""
														m.ErrMsg = ""
														a.bumpModal()
													})
												} else {
													ui.Box().Style(s.Width(150)).Children(func() {
														a.renderSSHLTRInput(p, fmt.Sprintf("kv-kh-tail-%d", kc.LineNumber), &m.KnownHostConfirmTail, i18n.Tf("t_ssh_known_hosts_tail6_placeholder", i18n.Args{"tail": kc.FingerprintLast6}), i18n.T("t_ssh_known_hosts_remove_btn"), false)
													})
													uikit.RenderDangerAction(p, fmt.Sprintf("kv-kh-ok-%d", kc.LineNumber), uikit.IconTrash, i18n.T("t_ssh_known_hosts_confirm_remove"), func() {
														a.confirmRemoveLocalKnownHost(kc)
														a.bumpModal()
													})
													a.renderSSHTinyBtn(p, fmt.Sprintf("kv-kh-can-%d", kc.LineNumber), uikit.IconClose, i18n.T("t_common_cancel"), false, func() {
														m.KnownHostRemoveLine = 0
														m.KnownHostConfirmTail = ""
														a.bumpModal()
													})
												}
											})
										})
									}
								})
							}
						})
					})
				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
				ui.Row().Style(s.Padding(10, 16)).Children(func() {
					ui.Spacer()
					uikit.RenderPrimaryAction(p, "sshkv-done", uikit.IconCheck, i18n.T("t_ssh_settings_done"), func() {
						m.Open = false
						a.bumpModal()
					})

				})
			})
		})
	})
}

// renderSSHDangerGuardModal 渲染生产环境/广播高危命令二次确认拦截弹窗
func (a *Module) renderSSHDangerGuardModal(p uikit.Palette) {
	m := &a.sshWS.dangerModal
	panelW := a.sshModalWidth(500, 540)
	title := i18n.T("t_ssh_danger_modal_title")
	description := i18n.Tf("t_ssh_danger_modal_desc", i18n.Args{"target": m.TargetSummary})
	cancelLabel, confirmLabel := i18n.T("t_ssh_danger_cancel_btn"), i18n.T("t_ssh_danger_confirm_btn")
	if m.Unverified {
		title = i18n.T("t_ssh_guard_unverified_title")
		description = i18n.Tf("t_ssh_guard_unverified_desc", i18n.Args{"target": m.TargetSummary})
		cancelLabel, confirmLabel = i18n.T("t_ssh_guard_cancel"), i18n.T("t_ssh_guard_send")
	}
	if !m.Open {
		return
	}
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_danger_guard_modal", uikit.DialogMaskLockOptions{
			Strict: true,
		})
		back := ui.Box().Key("sshdg-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(38), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 38)
		ui.Column().Key("sshdg-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(39), uikit.ModalMotion).PassThrough(true).Children(func() {

			panel := ui.Column().Key("sshdg-panel").Selectable().Style(s.Width(panelW), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1.5), s.BorderColor(p.Danger), s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), s.Overflow(s.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {

				ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {

					ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(17, 17), s.TextColor(p.Danger), s.NoShrink(true))

					ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Danger), s.Grow(1))
				})
				ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(300)).Children(func() {
					ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {

						ui.Text(description).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))

						if m.Command != "" {

							ui.Box().Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.4))).Direction(ui.LeftToRight).Children(func() {

								ui.Text(m.Command).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.MonoFW(700))), s.Font(p.Mono()), s.TextColor(p.Danger))
							})
						}

						if m.MatchedPattern != "" {

							ui.Text(i18n.Tf("t_ssh_danger_modal_rule", i18n.Args{"pattern": m.MatchedPattern})).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
						}
					})
				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
				ui.Row().Style(s.Padding(10, 16), s.Gap(8)).Children(func() {
					ui.Spacer()
					uikit.RenderPillButton(p, "sshdg-cancel", uikit.IconClose, cancelLabel, false, func() {
						a.cancelDangerGuard()
					})

					uikit.RenderDangerAction(p, "sshdg-confirm", uikit.IconAlert, confirmLabel, func() {
						a.confirmDangerGuard()
					})

				})
			})
		})
	})
}

// renderSSHCredPromptModal 渲染 SSH 连接缺少凭据或认证失败时的交互式密码 / 私钥口令输入弹窗
func (a *Module) renderSSHCredPromptModal(p uikit.Palette) {
	m := &a.sshWS.credPromptModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(448, 492)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_cred_prompt_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				a.submitCredentialPromptModal(true)
			}),
		})
		back := ui.Box().Key("sshcred-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(39), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 39)
		ui.Column().Key("sshcred-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(40), uikit.ModalMotion).PassThrough(true).Children(func() {
			ui.DynamicOn(func() uint64 {
				a.modalRev.Track()
				return m.Seq
			}, func(seq uint64) {
				isPassphrase := m.Req.Kind == sshcore.CredentialPromptPassphrase
				title := i18n.T("t_ssh_cred_modal_title_password")
				if isPassphrase {
					title = i18n.T("t_ssh_cred_modal_title_passphrase")
				}

				panel := ui.Column().Key(fmt.Sprintf("sshcred-panel-%d", seq)).Selectable().Style(
					s.Width(panelW), s.Radius(13), s.Background(p.Drawer),
					s.BorderWidth(1), s.BorderColor(p.BorderStrong),
					s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(title)
				mask.BindPanel(panel)
				panel.Children(func() {
					// 顶栏
					ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconKey).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						if m.Req.IsJumpHost {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_ssh_cred_jump_badge"))
						}
						uikit.RenderIconButton(p, "sshcred-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							a.submitCredentialPromptModal(true)
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
						// 目标主机摘要卡片
						ui.Column().Style(
							s.Width(s.Fill), s.Padding(8, 11), s.Gap(3), s.Radius(8),
							s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
						).Children(func() {
							hostTitle := firstNonEmpty(m.Req.HostName, m.Req.Endpoint)
							ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
								ui.Text(hostTitle).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							})
							if m.Req.Endpoint != "" && m.Req.Endpoint != hostTitle {
								ui.Text(m.Req.Endpoint).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
							}
							if isPassphrase && strings.TrimSpace(m.Req.KeyLabel) != "" {
								ui.Text(i18n.Tf("t_ssh_cred_key_label", i18n.Args{"key": m.Req.KeyLabel})).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Accent), s.SingleLine(true)).Direction(ui.LeftToRight)
							}
						})

						// 认证失败或空输入行内提示
						ui.DynamicOn(func() string {
							a.modalRev.Track()
							return m.ErrMsg
						}, func(errMsg string) {
							if errMsg == "" {
								return
							}
							ui.Row().Key("sshcred-err").Style(
								s.Width(s.Fill), s.Padding(7, 10), s.Gap(7), s.Radius(7),
								s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35)),
								s.Align(s.Center),
							).Children(func() {
								ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
								ui.Text(errMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
							})
						})

						// 用户名输入框（密码认证模式支持直接修正用户名）
						if !isPassphrase {
							uikit.RenderFieldLabel(p, i18n.T("t_ssh_cred_user_label"), "")
							a.renderSSHLTRInput(p, fmt.Sprintf("sshcred-user-%d", seq), &m.Username, "root", i18n.T("t_ssh_cred_user_label"), false)
						}

						// 密码 / 私钥口令输入框（自动聚焦 + 回车直连 + 显示/隐藏明文切换）
						secLabel := i18n.T("t_ssh_cred_password_label")
						secPh := i18n.T("t_ssh_cred_password_ph")
						if isPassphrase {
							secLabel = i18n.T("t_ssh_cred_passphrase_label")
							secPh = i18n.T("t_ssh_cred_passphrase_ph")
						}
						uikit.RenderFieldLabel(p, secLabel, "")
						ui.DynamicOn(func() bool {
							a.modalRev.Track()
							return m.ShowSecret
						}, func(show bool) {
							box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(34), s.Padding(3, 6, 3, 9), s.Gap(6), s.Align(s.Center)).Direction(ui.LeftToRight)
							uikit.StyleInputBox(box, p, false)
							box.Children(func() {
								inp := ui.TextInputBase(uikit.BindString(&m.Secret, func(v string) {
									if m.ErrMsg != "" && v != "" {
										m.ErrMsg = ""
										a.bumpModal()
									}
								})).
									Placeholder(secPh).
									Password(!show).
									OnSubmit(uikit.Action(func() {
										a.submitCredentialPromptModal(false)
									}))
								inp.Key(fmt.Sprintf("sshcred-sec-%d-%v", seq, show)).
									AutoFocus().
									Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
									Direction(ui.LeftToRight).
									Label(secLabel)

								visLbl := i18n.T("t_ssh_cred_show_secret")
								if show {
									visLbl = i18n.T("t_ssh_cred_hide_secret")
								}
								visBtn := ui.ButtonBase().Key("sshcred-toggle-vis").Style(
									s.Height(24), s.Padding(0, 7), s.Radius(5), s.Align(s.Center), s.Gap(4),
									s.Cursor(s.CursorPointer), s.NoShrink(true),
									s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
									s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
								).Label(visLbl)
								visBtn.Children(func() {
									ui.Icon(uikit.IconEye).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextSecondary), s.NoShrink(true))
									ui.Text(visLbl).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.SingleLine(true))
								})
								visBtn.OnClick(uikit.Action(func() {
									m.ShowSecret = !m.ShowSecret
									a.bumpModal()
								}))
							})
						})

						// 可选：记住密码 / 更新已保存密码（仅持久化主机且可写时展示，登录成功后加密落盘）
						if m.Req.CanSave && !a.isDemo() && a.isWritable() {
							saveLbl := i18n.T("t_ssh_cred_save_password")
							if isPassphrase {
								if m.Req.HadSavedSecret {
									saveLbl = i18n.T("t_ssh_cred_update_passphrase")
								} else {
									saveLbl = i18n.T("t_ssh_cred_save_passphrase")
								}
							} else if m.Req.HadSavedSecret {
								saveLbl = i18n.T("t_ssh_cred_update_password")
							}
							ui.DynamicOn(func() bool {
								a.modalRev.Track()
								return m.Save
							}, func(checked bool) {
								saveRow := ui.ButtonBase().Key("sshcred-save-row").Style(
									s.Width(s.Fill), s.MinHeight(28), s.Padding(4, 6), s.Radius(7),
									s.Justify(s.Start), s.Align(s.Center), s.Gap(8),
									s.Cursor(s.CursorPointer), s.Hover(s.Background(p.SurfaceSub)),
								).Label(saveLbl)
								saveRow.Children(func() {
									cbAttrs := []s.Attr{
										s.Width(17), s.Height(17), s.Radius(4.5),
										s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
										s.BorderWidth(1),
									}
									if checked {
										cbAttrs = append(cbAttrs, s.Background(p.Accent), s.BorderColor(p.Accent))
									} else {
										cbAttrs = append(cbAttrs, s.Background(p.Canvas), s.BorderColor(p.BorderStrong))
									}
									ui.Box().Style(cbAttrs...).Children(func() {
										if checked {
											ui.Icon(uikit.IconCheck).Style(s.Width(11), s.Height(11), s.TextColor(p.AccentText))
										}
									})
									ui.Text(saveLbl).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary), s.Grow(1))
								})
								saveRow.OnClick(uikit.Action(func() {
									m.Save = !m.Save
									a.bumpModal()
								}))
							})
						}
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
					ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T("t_ssh_cred_enter_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
						uikit.RenderPillButton(p, "sshcred-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
							a.submitCredentialPromptModal(true)
						})
						uikit.RenderPrimaryAction(p, "sshcred-ok", uikit.IconCheck, i18n.T("t_ssh_cred_submit_btn"), func() {
							a.submitCredentialPromptModal(false)
						})
					})
				})
			})
		})
	})
}

// renderSSHChallengeModal 渲染实时交互式 2FA / OTP / PAM 动态验证弹窗
func (a *Module) renderSSHChallengeModal(p uikit.Palette) {
	m := &a.sshWS.challengeModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(440, 480)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_challenge_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				a.submitChallengeModal(true)
			}),
		})
		back := ui.Box().Key("ssh2fa-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(38), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 38)
		ui.Column().Key("ssh2fa-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(39), uikit.ModalMotion).PassThrough(true).Children(func() {

			panel := ui.Column().Key("ssh2fa-panel").Selectable().Style(s.Width(panelW), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), s.Overflow(s.Clip)).
				Modal().Role(ui.RoleDialog).Label(i18n.T("t_ssh_2fa_modal_title"))
			mask.BindPanel(panel)
			panel.Children(func() {
				ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center)).Children(func() {

					ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))

					ui.Text(i18n.T("t_ssh_2fa_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
				ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {

					ui.Text(m.Req.Endpoint).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Accent)).Direction(ui.LeftToRight)

					if strings.TrimSpace(m.Req.Instruction) != "" {

						ui.Text(m.Req.Instruction).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					}
					for i, q := range m.Req.Questions {
						if i >= len(m.Answers) {
							break
						}
						masked := i < len(m.Req.Echos) && !m.Req.Echos[i]
						uikit.RenderFieldLabel(p, strings.TrimSpace(q), "")
						box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center)).Direction(ui.LeftToRight)
						uikit.StyleInputBox(box, p, false)
						idx := i
						box.Children(func() {
							inp := ui.TextInputBase(uikit.BindString(&m.Answers[idx])).
								Password(masked).
								OnSubmit(uikit.Action(func() {
									a.submitChallengeModal(false)
								}))
							inp.Key(fmt.Sprintf("ssh2fa-q-%d", idx)).
								Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
								Direction(ui.LeftToRight).
								Label(q)
							if idx == 0 {
								inp.AutoFocus()
							}
						})
					}
				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
				ui.Row().Style(s.Padding(10, 16), s.Gap(8)).Children(func() {
					ui.Spacer()
					uikit.RenderPillButton(p, "ssh2fa-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
						a.submitChallengeModal(true)
					})

					uikit.RenderPrimaryAction(p, "ssh2fa-ok", uikit.IconCheck, i18n.T("t_ssh_2fa_submit_btn"), func() {
						a.submitChallengeModal(false)
					})

				})
			})
		})
	})
}

// renderSSHHostKeyConfirmModal 渲染未知主机首次连接或已记录主机公钥指纹变更的 SHA-256 核验弹窗
func (a *Module) renderSSHHostKeyConfirmModal(p uikit.Palette) {
	m := &a.sshWS.hostKeyModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(520, 560)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_host_key_modal", uikit.DialogMaskLockOptions{
			Strict: true,
		})
		back := ui.Box().Key("sshhk-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(38), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 38)
		ui.Column().Key("sshhk-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(ui.Current())), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Padding(10, 16, 14, 16), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(39), uikit.ModalMotion).PassThrough(true).Children(func() {
			titleFn := func() string {
				a.modalRev.Track()
				if m.Req.Changed {
					return i18n.T("t_ssh_hostkey_changed_modal_title")
				}
				return i18n.T("t_ssh_hostkey_modal_title")
			}
			panel := ui.Column().Key("sshhk-panel").Selectable().Style(s.Width(panelW), s.MaxHeight(uikit.OverlayMaxHeightFunc(ui.Current(), 600, uikit.DialogMaskHintReserve+24)), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), s.Overflow(s.Clip)).
				Modal().Role(ui.RoleDialog).Label(titleFn)
			mask.BindPanel(panel)
			panel.Children(func() {
				ui.DynamicOn(func() uint64 {
					a.modalRev.Track()
					h := newSSHHash64()
					h.writeBool(m.Req.Changed)
					h.writeBool(m.Req.IsJumpHost)
					h.writeString(m.Req.HostName)
					h.writeString(m.Req.HostAddr)
					h.writeString(m.Req.KeyType)
					h.writeString(m.Req.Fingerprint)
					h.writeString(m.Req.OldKeyType)
					h.writeString(m.Req.OldFingerprint)
					h.writeInt(len(m.Queue))
					h.writeBool(a.privacyMask())
					return h.sum()
				}, func(_ uint64) {
					req := m.Req
					queueRem := len(m.Queue)
					targetDisp := a.formatHostKeyDisplay(req.HostName, req.HostAddr)
					hostBadge := a.formatHostKeyBadgeName(req.HostName, req.HostAddr)
					copyLabel := a.maskSSHEndpoint(req.HostAddr)
					headerIcon := uikit.IconShield
					headerColor := p.Warning
					modalTitle := i18n.T("t_ssh_hostkey_modal_title")
					if req.Changed {
						headerIcon = uikit.IconAlert
						headerColor = p.Danger
						modalTitle = i18n.T("t_ssh_hostkey_changed_modal_title")
					}

					ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(headerIcon).Style(uikit.SizeAttr(16, 16), s.TextColor(headerColor), s.NoShrink(true))
						ui.Text(modalTitle).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						if hostBadge != "" {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, hostBadge)
						}
						if req.IsJumpHost {
							uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_ssh_hostkey_jump_badge"))
						}
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
					ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
						if req.Changed {
							ui.Row().Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(8), s.Radius(8), s.Background(p.DangerSoft), s.BorderColor(p.Danger), s.BorderWidth(0, 0, 0, 3)).Children(func() {
								ui.Text(i18n.Tf("t_ssh_hostkey_changed_modal_desc", i18n.Args{"host": targetDisp})).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text), s.Grow(1))
							})
							// 原记录指纹（旧）
							ui.Column().Key("sshhk-old-box").Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(4), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
									uikit.RenderTinyTag(p, p.Card, p.TextMuted, i18n.T("t_ssh_hostkey_old_label"))
									if req.OldKeyType != "" {
										uikit.RenderTinyTag(p, p.Card, p.TextSecondary, req.OldKeyType)
									}
									ui.Spacer()
									a.renderSSHTinyBtn(p, "sshhk-cp-old", uikit.IconCopy, i18n.T("t_ssh_known_hosts_copy_fp"), false, func() {
										a.copyTextToClipboard(copyLabel, req.OldFingerprint)
									})
								})
								ui.Text(req.OldFingerprint).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
							})
							// 本次远端指纹（新）
							ui.Column().Key("sshhk-new-box").Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(4), s.Radius(8), s.Background(p.DangerSoft), s.BorderColor(p.Danger), s.BorderWidth(0, 0, 0, 3)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
									uikit.RenderTinyTag(p, p.Danger, p.AccentText, i18n.T("t_ssh_hostkey_new_label"))
									if req.KeyType != "" {
										uikit.RenderTinyTag(p, p.Card, p.Danger, req.KeyType)
									}
									ui.Spacer()
									a.renderSSHTinyBtn(p, "sshhk-cp-new", uikit.IconCopy, i18n.T("t_ssh_known_hosts_copy_fp"), false, func() {
										a.copyTextToClipboard(copyLabel, req.Fingerprint)
									})
								})
								ui.Text(req.Fingerprint).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(p.Text)).Direction(ui.LeftToRight)
							})
						} else {
							ui.Text(i18n.Tf("t_ssh_hostkey_modal_desc", i18n.Args{"host": targetDisp})).Style(s.FontSize(p.FS(12)), s.TextColor(p.Text))
							ui.Column().Key("sshhk-fp-box").Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(5), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, req.KeyType)
									ui.Spacer()
									a.renderSSHTinyBtn(p, "sshhk-cp-fp", uikit.IconCopy, i18n.T("t_ssh_known_hosts_copy_fp"), false, func() {
										a.copyTextToClipboard(copyLabel, req.Fingerprint)
									})
								})
								ui.Text(req.Fingerprint).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).Direction(ui.LeftToRight)
							})
						}
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
					ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
						if queueRem > 0 {
							ui.Text(i18n.Tf("t_ssh_hostkey_queue_more", i18n.Args{"count": queueRem})).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
						}
						ui.Spacer()
						uikit.RenderPillButton(p, "sshhk-reject", nil, i18n.T("t_ssh_hostkey_reject_btn"), false, func() {
							a.submitHostKeyConfirmModal(false)
						})
						if req.Changed {
							uikit.RenderDangerAction(p, "sshhk-trust", uikit.IconShield, i18n.T("t_ssh_hostkey_update_trust_btn"), func() {
								a.submitHostKeyConfirmModal(true)
							})
						} else {
							uikit.RenderPrimaryAction(p, "sshhk-trust", uikit.IconCheck, i18n.T("t_ssh_hostkey_trust_btn"), func() {
								a.submitHostKeyConfirmModal(true)
							})
						}
					})
				})
			})
		})
	})
}

// renderSSHSnippetParamModal 渲染参数化快捷命令片段的实时填参执行浮窗
func (a *Module) renderSSHSnippetParamModal(p uikit.Palette) {
	m := &a.sshWS.snippetParamModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(480, 520)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_snippet_param_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sshsp-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(36), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 36)
		ui.Column().Key("sshsp-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {

			panel := ui.Column().Key("sshsp-panel").Selectable().Style(s.Width(panelW), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), s.Overflow(s.Clip)).
				Modal().Role(ui.RoleDialog).Label(m.Snippet.Name)
			mask.BindPanel(panel)
			panel.Children(func() {
				ui.Row().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center)).Children(func() {

					ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))

					ui.Text(m.Snippet.Name).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
					uikit.RenderIconButton(p, "sshsp-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
						m.Open = false
					})

				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
				previewRev := ui.NewSignal[uint64](0)
				ui.Column().Style(s.Padding(14, 16), s.Gap(9)).Children(func() {
					for _, pr := range m.Params {
						prCopy := pr
						val := m.Values[prCopy.Name]
						uikit.RenderFieldLabel(p, prCopy.Name, "")
						a.renderSSHLTRInput(p, "sshsp-p-"+prCopy.Name, &val, prCopy.DefaultValue, prCopy.Name, false, func(v string) {
							if m.Values == nil {
								m.Values = map[string]string{}
							}
							m.Values[prCopy.Name] = v
							previewRev.Set(previewRev.Peek() + 1)
						})
					}
					uikit.RenderFieldLabel(p, i18n.T("t_ssh_snip_param_preview"), "")

					ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(7), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Direction(ui.LeftToRight).Children(func() {
						ui.Text(func() string {
							previewRev.Get()
							return sshcore.RenderSnippetTemplate(m.Snippet.Command, m.Values)
						}).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Accent))
					})
				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
				ui.Row().Style(s.Padding(10, 16), s.Gap(8)).Children(func() {
					ui.Spacer()
					uikit.RenderPillButton(p, "sshsp-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
						m.Open = false
					})

					uikit.RenderPrimaryAction(p, "sshsp-run", uikit.IconPlay, i18n.T("t_ssh_snip_param_run"), func() {
						a.commitSnippetParamModal()
					})

				})
			})
		})
	})
}

// renderSSHCommandPaletteModal 渲染 Ctrl+Shift+P 全局 SSH 命令/主机/跨主机历史快速检索面板
func (a *Module) renderSSHCommandPaletteModal(p uikit.Palette) {
	ui.DynamicOn(func() uint64 {
		a.modalRev.Track()
		if !a.sshWS.paletteModal.Open {
			return 0
		}
		return a.sshWS.paletteModal.Seq
	}, func(_ uint64) { a.renderSSHCommandPaletteContent(p) })
}
func (a *Module) renderSSHCommandPaletteContent(p uikit.Palette) {
	ws := a.sshWS
	m := &ws.paletteModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(580, 620)
	queryRev := ui.NewSignal[uint64](0)
	seq := m.Seq
	selected := ui.NewSignal(m.SelectedCommand)
	var list *ui.ListElement[sshPrioritizedHistoryRow, string]
	rows := ui.NewMemoFunc(func() []sshPrioritizedHistoryRow {
		a.modalRev.Track()
		_ = queryRev.Get()
		return a.paletteHistoryRows()
	}, func(x, y []sshPrioritizedHistoryRow) bool {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i] != y[i] {
				return false
			}
		}
		return true
	})
	resetSelection := func() {
		m.SelectedIdx = 0
		m.SelectedCommand = ""
		selected.Set("")
		if list != nil && list.Valid() {
			list.ScrollTo(0, s.Start)
		}
		queryRev.Set(queryRev.Peek() + 1)
	}
	selectIndex := func(items []sshPrioritizedHistoryRow, idx int) {
		if idx < 0 || idx >= len(items) {
			return
		}
		m.SelectedIdx = idx
		m.SelectedCommand = items[idx].Command
		selected.Set(m.SelectedCommand)
		if list != nil && list.Valid() {
			bounds := ui.Untrack(func() [2]int { l, h := list.Visible(); return [2]int{l, h} })
			if idx < bounds[0] || idx >= bounds[1] {
				list.ScrollTo(idx, s.Center)
			}
		}
	}
	renderHistoryRow := func(hiCopy sshPrioritizedHistoryRow, _ ui.ListRow) {
		row := ui.Row().Key("pal-hi-"+hiCopy.ID).Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Gap(7), s.Background(func() s.Color {
			if selected.Get() == hiCopy.Command {
				return p.CardSelected
			}
			return s.Color{}
		}), s.BorderWidth(1), s.BorderColor(func() s.Color {
			if selected.Get() == hiCopy.Command {
				return p.AccentBorder
			}
			return s.Color{}
		}), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.CardHover)))
		row.OnClick(uikit.Action(func() { a.applySSHHistorySelection(seq, hiCopy.Command, false, false) }))
		row.Children(func() {
			ui.Box().Style(uikit.SizeAttr(3, 16), s.Radius(2), s.Background(func() s.Color {
				if selected.Get() == hiCopy.Command {
					return p.Accent
				}
				return s.Color{}
			}), s.NoShrink(true))
			ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.TextMuted), s.NoShrink(true))
			switch hiCopy.Tier {
			case "window":
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_term_hist_badge_window"))
			case "host":
				uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_term_hist_badge_host"))
			default:
				if hiCopy.HostName != "" {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, hiCopy.HostName)
				}
			}
			ui.Text(hiCopy.Command).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)
			uikit.RenderPillButton(p, "pal-hi-copy-"+hiCopy.ID, nil, i18n.T("t_term_hist_btn_copy"), false, func() { a.copyTextToClipboard(i18n.T("t_term_hist_title"), hiCopy.Command) })
			runBtn := ui.ButtonBase().Key("pal-hi-run-"+hiCopy.ID).Style(
				s.Height(20), s.Padding(0, 6), s.Radius(4),
				s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder),
				s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
			).Label(i18n.T("t_term_hist_btn_run"))
			runBtn.Children(func() {
				ui.Text(i18n.T("t_term_hist_btn_run")).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
			})
			runBtn.OnClick(uikit.Action(func() { a.applySSHHistorySelection(seq, hiCopy.Command, true, false) }))
		})
	}
	ui.Overlay(func() {
		back := ui.Box().Key("sshpal-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(36), uikit.BackdropMotion)
		back.OnClick(uikit.Action(func() {
			m.Open = false
		}))
		ui.Column().Key("sshpal-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {

			panel := ui.Column().Key("sshpal-panel").Selectable().Style(s.Width(panelW), s.MaxHeight(540), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), s.Overflow(s.Clip)).
				Modal().Role(ui.RoleDialog).Label(i18n.T("t_ssh_palette_title"))
			panel.Children(func() {
				ui.Row().Style(s.Padding(10, 14), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
					qSig := uikit.BindString(&m.Query, func(_ string) {
						resetSelection()
					})
					computeHistoryRows := func() []sshPrioritizedHistoryRow { return ui.Untrack(rows.Get) }
					submitPaletteSelection := func(execute bool) {
						trimmed := strings.TrimSpace(m.Query)
						if strings.HasPrefix(trimmed, "#") {
							aiPrompt := strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
							m.Open = false
							a.bumpModal()
							a.openSSHAICommandGenModal(a.paletteTargetTab(), aiPrompt)
							return
						}
						if m.Filter == "history" || m.Filter == "all" {
							rows := computeHistoryRows()
							if len(rows) > 0 {
								idx := m.SelectedIdx
								if idx < 0 || idx >= len(rows) {
									idx = 0
								}
								if rows[idx].Command != m.SelectedCommand {
									return
								}
								a.applySSHHistorySelection(seq, rows[idx].Command, execute, false)
							}
						}
					}
					inp := ui.TextInputBase(qSig).
						Placeholder(i18n.T("t_ssh_palette_placeholder")).
						OnSubmit(uikit.Action(func() {
							submitPaletteSelection(false)
						})).
						OnTextKey(func(k ui.TextKey) bool {
							switch k.Key {
							case ui.KeyEscape:
								uikit.Action(func() {
									m.Open = false
									a.bumpModal()
								})()
								return true
							case ui.KeyDown:
								uikit.Action(func() {
									rows := computeHistoryRows()
									if len(rows) > 0 {
										selectIndex(rows, (m.SelectedIdx+1)%len(rows))
									}
								})()
								return true
							case ui.KeyUp:
								uikit.Action(func() {
									rows := computeHistoryRows()
									if len(rows) > 0 {
										selectIndex(rows, (m.SelectedIdx-1+len(rows))%len(rows))
									}
								})()
								return true
							case ui.KeyEnter:
								if k.Mods & ^ui.Shift != 0 {
									return true
								}
								execute := (k.Mods & ui.Shift) != 0
								uikit.Action(func() {
									submitPaletteSelection(execute)
								})()
								return true
							}
							return false
						})
					inp.Key("sshpal-q").AutoFocus().Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(13)), s.TextColor(p.Text)).Label(i18n.T("t_ssh_palette_title"))
					uikit.RenderIconButton(p, "sshpal-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
						m.Open = false
						a.bumpModal()
					})
				})
				ui.Row().Style(s.Padding(0, 14, 8, 14), s.Gap(5), s.Wrap(true)).Children(func() {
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
						fCopy := f
						renderSSHToggleChipReactive(p, "pal-f-"+fCopy.id,
							func() string { return fCopy.label },
							func() bool { a.modalRev.Track(); return m.Filter == fCopy.id },
							func() {
								m.Filter = fCopy.id
								resetSelection()
								a.bumpModal()
							})
					}
				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

				ui.Show(func() bool { return len(rows.Get()) > 0 }, func() {
					list = ui.List(func() []sshPrioritizedHistoryRow {
						items := rows.Get()
						if len(items) > 0 {
							idx := 0
							for i, hi := range items {
								if hi.Command == m.SelectedCommand {
									idx = i
									break
								}
							}
							if m.SelectedCommand != items[idx].Command || m.SelectedIdx != idx {
								selectIndex(items, idx)
							}
						}
						return items
					}, func(hi sshPrioritizedHistoryRow) string {
						return hi.Tier + "\x00" + hi.ID + "\x00" + hi.HostName + "\x00" + hi.Command
					}, renderHistoryRow)
					list.RowHeight(32).Key("sshpal-history").Style(s.Width(s.Fill), s.Height(func() float32 {
						limit := 12
						if m.Filter == "all" {
							limit = 4
						}
						return float32(min(limit, len(rows.Get())) * 32)
					}), s.NoShrink(true))
				})
				ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.DynamicOn(func() uint64 {
						a.modalRev.Track()
						a.treeRev.Track()
						_ = queryRev.Get()
						h := newSSHHash64()
						h.writeString(strings.TrimSpace(m.Query))
						h.writeString(m.Filter)
						h.writeInt(len(ws.hosts))
						h.writeInt(len(ws.snippets))
						h.writeInt(len(ws.macros))
						h.writeString(ws.logSearchQuery)
						h.writeInt(len(ws.logSearchHits))
						h.writeBool(a.privacyMask())
						return h.sum()
					}, func(_ uint64) {
						rawQuery := strings.TrimSpace(m.Query)
						q := strings.ToLower(rawQuery)
						ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(4)).Children(func() {
							// 0. 以 # 开头的自然语言请求直达 AI 命令生成副驾
							if strings.HasPrefix(rawQuery, "#") {
								aiPrompt := strings.TrimSpace(strings.TrimPrefix(rawQuery, "#"))
								aiRow := ui.ButtonBase().Key("pal-ai-gen").Style(s.Width(s.Fill), s.Height(34), s.Padding(0, 10), s.Radius(7), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Justify(s.Start), s.Align(s.Center), s.Gap(7), s.Cursor(s.CursorPointer)).Label(i18n.T("t_ssh_ai_mode_generate"))
								aiRow.Children(func() {
									ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
									ui.Text(i18n.T("t_ssh_ai_mode_generate")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent), s.SingleLine(true))
									ui.Text(aiPrompt).Style(s.FontSize(p.FS(11)), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
								})
								aiRow.OnClick(uikit.Action(func() {
									m.Open = false
									a.openSSHAICommandGenModal(a.focusedTerminalTab(), aiPrompt)
								}))
							}
							// 1. 主机秒连
							if m.Filter == "all" || m.Filter == "hosts" {
								for _, h := range ws.hosts {
									hc := h
									if q != "" && !strings.Contains(strings.ToLower(hc.Name+" "+hc.Host+" "+hc.User), q) {
										continue
									}
									row := ui.ButtonBase().Key("pal-h-"+hc.ID).Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(7), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.CardHover))).Label(hc.Name)
									row.Children(func() {
										ui.Icon(uikit.IconSSH).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))
										if hc.EnvTier != "" {
											a.renderSSHEnvTierBadge(p, hc.EnvTier)
										}
										ui.Text(hc.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
										ui.Text(a.maskSSHEndpoint(hc.EndpointLabel())).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
										ui.Text(i18n.T("t_ssh_host_menu_connect")).Style(s.FontSize(p.FS(10)), s.TextColor(p.Accent), s.SingleLine(true))
									})
									row.OnClick(uikit.Action(func() {
										m.Open = false
										a.ConnectSSHHost(hc, "", "")
									}))
								}
							}
							// 2. 快捷命令（含参数化模板）
							if m.Filter == "all" || m.Filter == "snippets" {
								for _, sn := range ws.snippets {
									snCopy := sn
									if q != "" && !strings.Contains(strings.ToLower(snCopy.Name+" "+snCopy.Command), q) {
										continue
									}
									row := ui.ButtonBase().Key("pal-s-"+snCopy.ID).Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(7), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.CardHover))).Label(snCopy.Name)
									row.Children(func() {
										ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Warning), s.NoShrink(true))
										ui.Text(snCopy.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
										ui.Text(snCopy.Command).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
									})
									row.OnClick(uikit.Action(func() {
										m.Open = false
										a.executeSnippet(snCopy, ws.broadcastEnabled)
									}))
								}
							}
							// 4. 运维宏回放
							if m.Filter == "all" || m.Filter == "macros" {
								for _, mc := range ws.macros {
									mcCopy := mc
									if q != "" && !strings.Contains(strings.ToLower(mcCopy.Name+" "+mcCopy.Description), q) {
										continue
									}
									row := ui.ButtonBase().Key("pal-mc-"+mcCopy.ID).Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(7), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.CardHover))).Label(mcCopy.Name)
									row.Children(func() {
										ui.Icon(uikit.IconPlay).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
										ui.Text(mcCopy.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
										ui.Text(mcCopy.Description).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
									})
									row.OnClick(uikit.Action(func() {
										m.Open = false
										a.runMacroOnTab(a.focusedTerminalTab(), mcCopy)
									}))
								}
							}
							// 5. FTS5 归档历史 SSH 日志全文搜索
							if m.Filter == "logs" || (m.Filter == "all" && len(rawQuery) >= 2 && !strings.HasPrefix(rawQuery, "#")) {
								if ws.logSearchQuery != rawQuery {
									a.searchSSHLogsInFTS(rawQuery)
								}
								for _, lh := range ws.logSearchHits {
									lhCopy := lh
									row := ui.ButtonBase().Key("pal-log-"+lhCopy.Key).Style(s.Width(s.Fill), s.Height(32), s.Padding(0, 8), s.Radius(6), s.Justify(s.Start), s.Align(s.Center), s.Gap(7), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.CardHover))).Label(lhCopy.Title)
									row.Children(func() {
										ui.Icon(uikit.IconArchive).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Cyan), s.NoShrink(true))
										ui.Text(lhCopy.Title).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
										ui.Text(lhCopy.Summary).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
									})
									row.OnClick(uikit.Action(func() {
										a.touchSSHVaultActivity()
										a.copyTextToClipboard(lhCopy.Title, lhCopy.Summary)
									}))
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
func (a *Module) renderSSHSFTPOpModal(p uikit.Palette) {
	m := &a.sshWS.sftpOpModal
	if !m.Open {
		return
	}
	panelW := a.sshModalWidth(410, 446)
	ui.Overlay(func() {
		mask := uikit.NewDialogMaskLock("ssh_sftp_op_modal", uikit.DialogMaskLockOptions{
			OnClose: a.modalRev.Action(func() {
				m.Open = false
			}),
		})
		back := ui.Box().Key("sftpop-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(36), uikit.BackdropMotion)
		mask.BindBackdrop(back)
		mask.RenderHint(p, 36)
		ui.Column().Key("sftpop-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
			title := i18n.T("t_ssh_sftp_menu_rename")
			if m.Kind == "chmod" {
				title = i18n.T("t_ssh_sftp_menu_chmod")
			} else if m.Kind == "newfile" {
				title = i18n.T("t_ssh_sftp_new_file_btn")
			}

			panel := ui.Column().Key("sftpop-panel").Selectable().Style(s.Width(panelW), s.Radius(13), s.Background(p.Drawer), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 14, Blur: 38, Spread: 0, Color: p.ShadowDrawer}), s.Overflow(s.Clip)).
				Modal().Role(ui.RoleDialog).Label(title)
			mask.BindPanel(panel)
			panel.Children(func() {
				ui.Row().Style(s.Padding(12, 16), s.Align(s.Center)).Children(func() {

					ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
					uikit.RenderIconButton(p, "sftpop-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
						m.Open = false
					})

				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
				ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {

					if m.ErrMsg != "" {

						ui.Text(m.ErrMsg).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
					}
					switch m.Kind {
					case "chmod":

						ui.Text(m.TargetPath).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
						ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
							for _, oct := range []string{"755", "644", "600", "700", "775"} {
								uikit.RenderToggleChip(p, "chm-"+oct, oct, m.ModeOctal == oct, func() {
									m.ModeOctal = oct
								})

							}
						})
						a.renderSSHLTRInput(p, "sftpop-oct", &m.ModeOctal, "755", "chmod", false)
					default:
						a.renderSSHLTRInput(p, "sftpop-name", &m.InputText, "config.yaml", title, false)
					}
				})

				ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
				ui.Row().Style(s.Padding(10, 16), s.Gap(8)).Children(func() {
					ui.Spacer()
					uikit.RenderPillButton(p, "sftpop-cancel", nil, i18n.T("t_ssh_action_cancel"), false, func() {
						m.Open = false
					})

					uikit.RenderPrimaryAction(p, "sftpop-ok", uikit.IconCheck, i18n.T("t_ssh_settings_done"), func() {
						a.commitSFTPOpModal()
					})

				})
			})
		})
	})
}
