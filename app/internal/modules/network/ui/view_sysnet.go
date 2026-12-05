package ui

import (
	"fmt"
	"runtime"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// --- Tab 2: 本机端口与开发进程管理器 ---

func (m *Module) renderSysNetPortsTab(c *ui.Context, p uikit.Palette) {
	m.ensureSysNetPortsLoaded(false)
	st := m.ensureSysNetUI()

	// 聚合筛选计数
	var cntAll, cntWin, cntWSL, cntPub int
	for _, item := range st.Ports {
		cntAll++
		if item.Env == "wsl" {
			cntWSL++
		} else {
			cntWin++
		}
		if item.ExposedPublic {
			cntPub++
		}
	}

	rawQ := strings.TrimSpace(st.PortSearch)
	if rawQ == "" && m.host != nil && m.host.ActiveModule() == host.ModuleNetwork {
		rawQ = strings.TrimSpace(m.host.Query())
	}
	q := strings.ToLower(rawQ)

	filtered := make([]sysnet.ListeningPort, 0, len(st.Ports))
	for _, item := range st.Ports {
		switch st.PortFilter {
		case "windows":
			if item.Env == "wsl" {
				continue
			}
		case "wsl":
			if item.Env != "wsl" {
				continue
			}
		case "public":
			if !item.ExposedPublic {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(fmt.Sprintf("%d :%d %s %s %s %d %s %s %s",
				item.Port, item.Port, item.Protocol, item.Address, item.ProcessName,
				item.PID, item.ExePath, item.Env, item.Distro))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, item)
	}

	ui.Column(c).Grow(1).MinHeight(0).Gap(9).Children(func() {
		// 1. 本机性能与高占用开发进程概览条
		m.renderSysNetPerfStrip(c, p, st)

		// 2. 搜索、筛选与操作控制条
		ui.Column(c).Selectable().FillWidth().Padding(9, 13).Gap(8).Radius(11).
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Shrink(0).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
				// 快速过滤搜索框
				searchBox := ui.Row(c).Grow(1).MinWidth(220).MaxWidth(420).Height(29).Padding(0, 9).Gap(6).Radius(7).
					Background(p.Input).Border(1, p.Border).AlignItems(ui.Center)
				searchBox.Children(func() {
					ui.Icon(c, uikit.IconSearch).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
					ui.TextInputBase(c.Key("sn-port-search"), &st.PortSearch).
						Grow(1).MinWidth(0).FontSize(p.FS(12)).TextColor(p.Text).
						Placeholder(i18n.T("t_sysnet_ports_search_placeholder")).Label(i18n.T("t_sysnet_ports_search_a11y"))
					if st.PortSearch != "" {
						clr := ui.ButtonBase(c.Key("sn-port-search-clr")).Size(18, 18).Radius(99).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_clear"))
						if clr.Hovered() {
							clr.Background(p.SurfaceSub)
						}
						clr.Children(func() {
							ui.Icon(c, uikit.IconClose).Size(10.5, 10.5).TextColor(p.TextMuted)
						})
						if clr.Clicked() {
							st.PortSearch = ""
						}
					}
				})

				if uikit.RenderToggleChip(c, p, "sn-pf-all", i18n.Tf("t_sysnet_ports_filter_all", i18n.Args{"count": cntAll}), st.PortFilter == "all") {
					st.PortFilter = "all"
				}
				if uikit.RenderToggleChip(c, p, "sn-pf-win", i18n.Tf("t_sysnet_ports_filter_win", i18n.Args{"count": cntWin}), st.PortFilter == "windows") {
					st.PortFilter = "windows"
				}
				if uikit.RenderToggleChip(c, p, "sn-pf-wsl", i18n.Tf("t_sysnet_ports_filter_wsl", i18n.Args{"count": cntWSL}), st.PortFilter == "wsl") {
					st.PortFilter = "wsl"
				}
				if uikit.RenderToggleChip(c, p, "sn-pf-pub", i18n.Tf("t_sysnet_ports_filter_public", i18n.Args{"count": cntPub}), st.PortFilter == "public") {
					st.PortFilter = "public"
				}

				ui.Spacer(c)

				if uikit.RenderToggleChip(c, p, "sn-pf-inc-wsl", i18n.T("t_sysnet_ports_toggle_wsl"), st.PortsIncludeWSL) {
					st.PortsIncludeWSL = !st.PortsIncludeWSL
					m.ensureSysNetPortsLoaded(true)
				}
				if !st.PortsScannedAt.IsZero() && !st.PortsScanning {
					uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_sysnet_updated_at", i18n.Args{"time": m.formatNetworkSnapshotTime(st.PortsScannedAt)}))
				}
				refLbl := i18n.T("t_sysnet_btn_refresh")
				if st.PortsScanning {
					refLbl = i18n.T("t_sysnet_btn_scanning")
				}
				if uikit.RenderPrimaryAction(c, p, "sn-ports-refresh", uikit.IconRefresh, refLbl) && !st.PortsScanning {
					m.ensureSysNetPortsLoaded(true)
				}
			})

			if st.PortsErr != "" {
				ui.Row(c).FillWidth().Padding(6, 10).Gap(7).Radius(7).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(13.5, 13.5).TextColor(p.Danger).Shrink(0)
					ui.Text(c, st.PortsErr).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
				})
			}
		})

		// 3. 监听端口高密度明细列表
		if st.PortsScanning && len(st.Ports) == 0 {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Icon(c, uikit.IconMonitor).Size(28, 28).TextColor(p.Accent)
				ui.Text(c, i18n.T("t_sysnet_ports_scanning_empty")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
			})
			return
		}
		if len(filtered) == 0 {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Icon(c, uikit.IconMonitor).Size(28, 28).TextColor(p.TextMuted)
				if len(st.Ports) == 0 {
					ui.Text(c, i18n.T("t_sysnet_ports_empty")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
				} else {
					ui.Text(c, i18n.T("t_sysnet_ports_empty_filtered")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
					if uikit.RenderPillButton(c, p, "sn-ports-reset-filter", uikit.IconRefresh, i18n.T("t_sysnet_ports_btn_reset_filter"), false) {
						st.PortFilter = "all"
						st.PortSearch = ""
					}
				}
			})
			return
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Selectable().Gap(6).Padding(0, 2, 14, 0).Children(func() {
				for idx, port := range filtered {
					m.renderSysNetPortRow(c, p, st, idx, port)
				}
			})
		})
	})
}

func (m *Module) renderSysNetPerfStrip(c *ui.Context, p uikit.Palette, st *sysNetUIState) {
	perf := st.Perf
	ui.Column(c).Selectable().FillWidth().Padding(10, 13).Gap(8).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Shrink(0).Children(func() {
		ui.Row(c).FillWidth().Gap(9).Wrap().Children(func() {
			// 内存占用概览卡
			memCol := p.Accent
			if perf.MemPercent >= 85 {
				memCol = p.Danger
			} else if perf.MemPercent >= 70 {
				memCol = p.Warning
			}
			memVal := "--"
			memSub := i18n.T("t_sysnet_perf_collecting")
			if st.PerfLoaded && perf.MemTotalMB > 0 {
				memVal = fmt.Sprintf("%.0f%%", perf.MemPercent)
				memSub = fmt.Sprintf("%s / %s", formatMemoryMB(perf.MemUsedMB), formatMemoryMB(perf.MemTotalMB))
			}
			m.renderSysNetPerfGaugeBox(c, p, i18n.T("t_sysnet_perf_mem_title"), memVal, memSub, float32(perf.MemPercent/100.0), memCol)

			// CPU 与活跃进程概览卡
			cpuVal := "--"
			cpuSub := i18n.T("t_sysnet_perf_collecting")
			if st.PerfLoaded {
				cpuVal = fmt.Sprintf("%.1f%%", perf.CPUPercent)
				cpuSub = i18n.Tf("t_sysnet_perf_cpu_sub", i18n.Args{
					"cores": perf.CPUCores,
					"procs": perf.TotalProcesses,
				})
			}
			m.renderSysNetPerfGaugeBox(c, p, i18n.T("t_sysnet_perf_cpu_title"), cpuVal, cpuSub, float32(perf.CPUPercent/100.0), p.Cyan)

			// 可选 NVIDIA GPU 显存概览卡
			if st.PerfLoaded && perf.GPU.Available {
				gpuPct := 0.0
				if perf.GPU.TotalMB > 0 {
					gpuPct = (perf.GPU.UsedMB / perf.GPU.TotalMB) * 100.0
				}
				gpuCol := p.Purple
				if gpuPct >= 85 {
					gpuCol = p.Danger
				}
				gpuVal := fmt.Sprintf("%s / %s", formatMemoryMB(perf.GPU.UsedMB), formatMemoryMB(perf.GPU.TotalMB))
				gpuSub := fmt.Sprintf("%s · %.0f%% · %d°C", uikit.TruncateText(perf.GPU.Name, 22), perf.GPU.UtilPercent, perf.GPU.TempC)
				m.renderSysNetPerfGaugeBox(c, p, i18n.T("t_sysnet_perf_gpu_title"), gpuVal, gpuSub, float32(gpuPct/100.0), gpuCol)
			}
		})

		// 高占用开发进程聚合标签栏（点击即快速过滤对应进程端口）
		if len(perf.DevProcesses) > 0 {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_sysnet_perf_dev_procs")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
				limit := len(perf.DevProcesses)
				if limit > 8 {
					limit = 8
				}
				for i := 0; i < limit; i++ {
					dp := perf.DevProcesses[i]
					active := strings.EqualFold(strings.TrimSpace(st.PortSearch), dp.Category)
					chipLbl := fmt.Sprintf("%s ×%d · %s", dp.Name, dp.Count, formatMemoryMB(dp.MemoryMB))
					if uikit.RenderToggleChip(c, p, "sn-dp-"+dp.Category, chipLbl, active) {
						if active {
							st.PortSearch = ""
						} else {
							st.PortSearch = dp.Category
						}
					}
				}
			})
		}
	})
}

func (m *Module) renderSysNetPerfGaugeBox(c *ui.Context, p uikit.Palette, title, value, sub string, ratio float32, accent ui.Color) {
	ui.Column(c).Grow(1).MinWidth(190).Padding(8, 10).Gap(4).Radius(9).
		Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, title).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1).SingleLine()
			ui.Text(c, value).FontSize(p.FS(13)).Font(p.Mono()).FontWeight(p.MonoFW(700)).FontFeatures("tnum").TextColor(accent).Direction(ui.LeftToRight).SingleLine()
		})
		pct := uikit.Clamp01Float32(ratio)
		ui.Box(c).FillWidth().Height(4.5).Radius(99).Background(p.Card).Clip().Children(func() {
			if pct > 0 {
				ui.Box(c).WidthPercent(pct * 100).FillHeight().Radius(99).Background(accent)
			}
		})
		ui.Text(c, sub).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
	})
}

func (m *Module) renderSysNetPortRow(c *ui.Context, p uikit.Palette, st *sysNetUIState, idx int, port sysnet.ListeningPort) {
	rowKey := fmt.Sprintf("sn-port-%d-%s-%d-%d", idx, port.Env, port.Port, port.PID)
	row := ui.Row(c.Key(rowKey)).FillWidth().Padding(8, 12).Gap(10).Radius(9).
		AlignItems(ui.Center).Background(p.Card).Border(1, p.Border)
	if row.Hovered() {
		row.Background(p.CardHover).Border(1, p.BorderStrong)
	}
	row.Children(func() {
		// 端口徽标
		portBg, portFg := p.AccentSoft, p.Accent
		if port.ExposedPublic {
			portBg, portFg = p.WarningSoft, p.Warning
		}
		ui.Box(c).MinWidth(68).Padding(4, 8).Radius(7).Background(portBg).Border(1, portFg.Alpha(0.28)).Center().Shrink(0).Direction(ui.LeftToRight).Children(func() {
			ui.Text(c, fmt.Sprintf(":%d", port.Port)).FontSize(p.FS(12.5)).Font(p.Mono()).FontWeight(p.MonoFW(700)).FontFeatures("tnum").TextColor(portFg).SingleLine()
		})

		// 协议 + 环境 + 暴露状态标签
		ui.Column(c).Width(155).Shrink(0).Gap(3).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, strings.ToUpper(port.Protocol))
				if port.Env == "wsl" {
					envLbl := "WSL"
					if port.Distro != "" {
						envLbl = "WSL · " + uikit.TruncateText(port.Distro, 12)
					}
					uikit.RenderTinyTag(c, p, p.PurpleSoft, p.Purple, envLbl)
				} else {
					uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, "Windows")
				}
			})
			if port.ExposedPublic {
				uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_sysnet_ports_badge_public"))
			} else {
				uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_sysnet_ports_badge_local"))
			}
		})

		// 绑定地址
		bindText := fmt.Sprintf("%s:%d", port.Address, port.Port)
		if strings.Contains(port.Address, ":") {
			bindText = fmt.Sprintf("[%s]:%d", port.Address, port.Port)
		}
		ui.Column(c).Width(150).Shrink(0).Gap(1).Children(func() {
			ui.Text(c, bindText).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).FontFeatures("tnum").TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
			if port.State != "" {
				ui.Text(c, port.State).FontSize(p.FS(10)).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			}
		})

		// 进程名 + PID + 路径
		procName := firstNonEmpty(port.ProcessName, i18n.T("t_sysnet_ports_unknown_proc"))
		ui.Column(c).Grow(1).MinWidth(140).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, procName).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
				ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
					uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("PID %d", port.PID))
				})
			})
			if port.ExePath != "" {
				ui.Text(c, port.ExePath).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			}
		})

		// 操作按钮（全带文字标签）
		ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
			connectAddr := sysnet.BuildConnectAddr(port)
			if uikit.RenderPillButton(c, p, rowKey+"-cp-addr", uikit.IconCopy, i18n.T("t_sysnet_ports_btn_copy_addr"), false) {
				m.copyTextToClipboard(i18n.T("t_sysnet_ports_copy_addr_label"), connectAddr)
			}
			killCmd := sysnet.BuildKillCommand(port)
			if killCmd != "" {
				if uikit.RenderPillButton(c, p, rowKey+"-cp-cmd", uikit.IconTerminal, i18n.T("t_sysnet_ports_btn_copy_cmd"), false) {
					m.copyTextToClipboard(i18n.T("t_sysnet_ports_copy_cmd_label"), killCmd)
				}
			}
			if port.Protected {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_ports_badge_protected"))
			} else {
				killLbl := i18n.T("t_sysnet_ports_btn_kill")
				if st.KillBusyPID == port.PID {
					killLbl = i18n.T("t_sysnet_ports_btn_killing")
				}
				if uikit.RenderDangerAction(c, p, rowKey+"-kill", uikit.IconStop, killLbl) && st.KillBusyPID == 0 {
					m.requestKillListeningPort(port)
				}
			}
		})
	})
}

// --- Tab 3: 可视化 Hosts 方案管理 ---

func (m *Module) renderSysNetHostsTab(c *ui.Context, p uikit.Palette) {
	m.ensureSysNetHostsLoaded(false)
	st := m.ensureSysNetUI()
	st.syncHostsEditorBufferBack()

	enabledCount := 0
	for _, prof := range st.HostsProfiles {
		if prof.Enabled {
			enabledCount++
		}
	}

	ui.Column(c).Grow(1).MinHeight(0).Gap(9).Children(func() {
		// 1. 顶部 Hosts 控制台与一键应用工具栏
		ui.Column(c).Selectable().FillWidth().Padding(9, 13).Gap(7).Radius(11).
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Shrink(0).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
				ui.Icon(c, uikit.IconFile).Size(15, 15).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_sysnet_hosts_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Shrink(0)
				if st.HostsPath != "" {
					ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
						uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, uikit.TruncateText(st.HostsPath, 44))
					})
				}
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_sysnet_hosts_badge_active", i18n.Args{"count": enabledCount}))
				if st.HostsDirty {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_sysnet_hosts_badge_dirty"))
				}
				if len(st.HostsConflicts) > 0 {
					uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.Tf("t_sysnet_hosts_badge_conflicts", i18n.Args{"count": len(st.HostsConflicts)}))
				}
				if !st.HostsLastAppliedAt.IsZero() {
					uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_sysnet_hosts_applied_at", i18n.Args{"time": m.formatNetworkSnapshotTime(st.HostsLastAppliedAt)}))
				}

				ui.Spacer(c)

				if uikit.RenderPillButton(c, p, "sn-hosts-reload", uikit.IconRefresh, i18n.T("t_sysnet_hosts_btn_reload"), false) && !st.HostsLoading {
					m.ensureSysNetHostsLoaded(true)
				}
				if uikit.RenderPillButton(c, p, "sn-hosts-new", uikit.IconPlus, i18n.T("t_sysnet_hosts_btn_new"), st.HostsAddingNew) {
					st.HostsAddingNew = !st.HostsAddingNew
				}
				if uikit.RenderPillButton(c, p, "sn-hosts-flush", uikit.IconBolt, i18n.T("t_sysnet_hosts_btn_flush_dns"), false) {
					m.flushSystemDNSAsync()
				}
				applyLbl := i18n.T("t_sysnet_hosts_btn_apply")
				if st.HostsApplying {
					applyLbl = i18n.T("t_sysnet_hosts_btn_applying")
				}
				if uikit.RenderPrimaryAction(c, p, "sn-hosts-apply", uikit.IconCheck, applyLbl) && !st.HostsApplying {
					m.applyHostsToSystemAsync()
				}
			})

			if st.HostsErr != "" {
				ui.Row(c).FillWidth().Padding(6, 10).Gap(7).Radius(7).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(13.5, 13.5).TextColor(p.Danger).Shrink(0)
					ui.Text(c, st.HostsErr).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
				})
			}
		})

		// 2. 重复域名冲突警示横幅
		if len(st.HostsConflicts) > 0 {
			ui.Column(c).Selectable().FillWidth().Padding(8, 12).Gap(5).Radius(10).
				Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.38)).Shrink(0).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
					ui.Text(c, i18n.Tf("t_sysnet_hosts_conflict_title", i18n.Args{"count": len(st.HostsConflicts)})).
						FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Warning)
				})
				limit := len(st.HostsConflicts)
				if limit > 4 {
					limit = 4
				}
				for i := 0; i < limit; i++ {
					cf := st.HostsConflicts[i]
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Direction(ui.LeftToRight).Children(func() {
						uikit.RenderTinyTag(c, p, p.Card, p.Danger, cf.Hostname)
						ui.Text(c, strings.Join(cf.IPs, " / ")).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.Text)
						ui.Text(c, "("+strings.Join(cf.Sources, ", ")+")").FontSize(p.FS(10.5)).TextColor(p.TextSecondary)
					})
				}
			})
		}

		// 3. 左右双栏（左：系统基线 + 分组开关；右：原生源码编辑区 + 实时解析摘要）
		ui.Row(c).Grow(1).MinHeight(0).FillWidth().Radius(11).Background(p.Card).Border(1, p.Border).
			Shadow(0, 1, 3, 0, p.ShadowCard).Clip().AlignItems(ui.Stretch).Children(func() {
			// 左侧分组列表
			ui.Column(c).Width(280).Shrink(0).FillHeight().Background(p.Rail).
				BorderEndWidth(1).BorderColor(p.Divider).Children(func() {
				if st.HostsAddingNew {
					ui.Column(c).FillWidth().Padding(9, 10).Gap(6).Background(p.SurfaceSub).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Text(c, i18n.T("t_sysnet_hosts_new_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text)
						box := ui.Row(c).FillWidth().Height(28).Padding(0, 8).Radius(6).Background(p.Input).Border(1, p.BorderAccent).AlignItems(ui.Center)
						box.Children(func() {
							inp := ui.TextInputBase(c.Key("sn-hosts-new-name"), &st.HostsNewNameDraft).
								Grow(1).MinWidth(0).FontSize(p.FS(12)).TextColor(p.Text).
								Placeholder(i18n.T("t_sysnet_hosts_new_placeholder")).Label(i18n.T("t_sysnet_hosts_new_title"))
							if inp.Shortcut(0, ui.KeyEnter) {
								m.createNewHostsProfile()
							}
						})
						ui.Row(c).Gap(6).Children(func() {
							if uikit.RenderPrimaryAction(c, p, "sn-hosts-create-ok", uikit.IconCheck, i18n.T("t_sysnet_hosts_btn_create")) {
								m.createNewHostsProfile()
							}
							if uikit.RenderPillButton(c, p, "sn-hosts-create-cancel", nil, i18n.T("t_sysnet_hosts_btn_cancel"), false) {
								st.HostsAddingNew = false
								st.HostsNewNameDraft = ""
							}
						})
					})
				}

				ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
					ui.Column(c).Padding(9, 8).Gap(6).Children(func() {
						// 系统基线只读项
						baseMappings := sysnet.ParseHostsLines(st.HostsSystemBase, "System Hosts", sysNetHostsSystemBaseID)
						baseSel := st.SelectedProfileID == sysNetHostsSystemBaseID
						baseCard := ui.ButtonBase(c.Key("sn-hosts-sys-base")).FillWidth().Padding(9, 10).Radius(8).
							Cursor(ui.CursorPointer).Label(i18n.T("t_sysnet_hosts_sys_base"))
						if baseSel {
							baseCard.Background(p.CardSelected).Border(1, p.BorderAccent)
						} else if baseCard.Hovered() {
							baseCard.Background(p.CardHover).Border(1, p.Border)
						} else {
							baseCard.Background(p.Card).Border(1, p.Border)
						}
						baseCard.Children(func() {
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Icon(c, uikit.IconShield).Size(13, 13).TextColor(p.Cyan).Shrink(0)
									ui.Text(c, i18n.T("t_sysnet_hosts_sys_base")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
									uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_hosts_readonly"))
								})
								ui.Text(c, i18n.Tf("t_sysnet_hosts_entries_count", i18n.Args{"count": len(baseMappings)})).
									FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
							})
						})
						if baseCard.Clicked() {
							m.selectHostsProfile(sysNetHostsSystemBaseID)
						}

						// 分隔标题：自定义分组方案
						ui.Row(c).FillWidth().Padding(6, 4, 2, 4).AlignItems(ui.Center).Children(func() {
							ui.Text(c, i18n.Tf("t_sysnet_hosts_profiles_section", i18n.Args{"count": len(st.HostsProfiles)})).
								FontSize(p.FS(10.5)).FontWeight(p.FW(700)).TextColor(p.TextMuted)
						})

						if len(st.HostsProfiles) == 0 {
							ui.Column(c).FillWidth().Padding(14, 10).Center().Gap(6).Children(func() {
								ui.Text(c, i18n.T("t_sysnet_hosts_empty_profiles")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
							})
						}

						for _, prof := range st.HostsProfiles {
							profCopy := prof
							sel := st.SelectedProfileID == profCopy.ID
							maps := sysnet.ParseHostsLines(profCopy.Content, profCopy.Name, profCopy.ID)

							card := ui.Column(c.Key("sn-hp-card-"+profCopy.ID)).FillWidth().Padding(8, 10).Gap(6).Radius(8)
							if sel {
								card.Background(p.CardSelected).Border(1, p.BorderAccent)
							} else {
								card.Background(p.Card).Border(1, p.Border)
							}
							card.Children(func() {
								titleBtn := ui.ButtonBase(c.Key("sn-hp-sel-"+profCopy.ID)).FillWidth().Padding(1, 0).
									Cursor(ui.CursorPointer).Label(profCopy.Name)
								titleBtn.Children(func() {
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
										dotCol := p.TextMuted
										if profCopy.Enabled {
											dotCol = p.Success
										}
										ui.Box(c).Size(7, 7).Radius(99).Background(dotCol).Shrink(0)
										ui.Text(c, profCopy.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
										uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_sysnet_hosts_entries_count", i18n.Args{"count": len(maps)}))
									})
								})
								if titleBtn.Clicked() {
									m.selectHostsProfile(profCopy.ID)
								}

								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
									toggleLbl := i18n.T("t_sysnet_hosts_state_off")
									if profCopy.Enabled {
										toggleLbl = i18n.T("t_sysnet_hosts_state_on")
									}
									if uikit.RenderToggleChip(c, p, "sn-hp-en-"+profCopy.ID, toggleLbl, profCopy.Enabled) {
										m.toggleHostsProfileEnabled(profCopy.ID)
									}
									ui.Spacer(c)
									if uikit.RenderPillButton(c, p, "sn-hp-del-"+profCopy.ID, uikit.IconTrash, i18n.T("t_sysnet_hosts_btn_delete"), false) {
										m.confirmDeleteHostsProfile(profCopy)
									}
								})
							})
						}
					})
				})
			})

			// 右侧源码编辑区 / 系统基线预览区
			ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				isBase := st.SelectedProfileID == sysNetHostsSystemBaseID
				var activeProf *sysnet.HostsProfile
				if !isBase {
					if idx := st.findHostsProfileIndex(st.SelectedProfileID); idx >= 0 {
						activeProf = &st.HostsProfiles[idx]
					} else {
						isBase = true
					}
				}

				var parsed []sysnet.HostsMapping
				headerTitle := i18n.T("t_sysnet_hosts_sys_base")
				if isBase {
					parsed = sysnet.ParseHostsLines(st.HostsSystemBase, "System Hosts", sysNetHostsSystemBaseID)
				} else {
					headerTitle = activeProf.Name
					parsed = sysnet.ParseHostsLines(activeProf.Content, activeProf.Name, activeProf.ID)
				}

				// 右侧顶部操作头
				ui.Row(c).Selectable().FillWidth().Padding(9, 13).Gap(8).AlignItems(ui.Center).Wrap().
					Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
					ui.Text(c, headerTitle).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					if isBase {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_hosts_readonly"))
					} else if activeProf.Enabled {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_sysnet_hosts_state_on"))
					} else {
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_hosts_state_off"))
					}
					uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_sysnet_hosts_entries_count", i18n.Args{"count": len(parsed)}))

					ui.Spacer(c)

					if !isBase {
						saveLbl := i18n.T("t_sysnet_hosts_btn_save_draft")
						if st.HostsSaving {
							saveLbl = i18n.T("t_sysnet_hosts_btn_saving")
						}
						if uikit.RenderPillButton(c, p, "sn-hosts-save-draft", uikit.IconCheck, saveLbl, st.HostsDirty) && !st.HostsSaving {
							m.saveHostsProfilesAsync(true)
						}
					}
					if uikit.RenderPillButton(c, p, "sn-hosts-copy-merged", uikit.IconCopy, i18n.T("t_sysnet_hosts_btn_copy_merged"), false) {
						merged, _ := sysnet.MergeHostsContent(st.HostsSystemBase, st.HostsProfiles, runtime.GOOS == "windows")
						m.copyTextToClipboard(i18n.T("t_sysnet_hosts_copy_merged_label"), merged)
					}
				})

				// 编辑或只读正文区
				if isBase {
					ui.Row(c).FillWidth().Padding(7, 13).Gap(7).Background(p.SurfaceSub).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconInfo).Size(13, 13).TextColor(p.Cyan).Shrink(0)
						ui.Text(c, i18n.T("t_sysnet_hosts_sys_base_hint")).FontSize(p.FS(11)).TextColor(p.TextSecondary).Grow(1)
					})
					ui.Column(c).Grow(1).MinHeight(0).FillWidth().Background(p.CodeBg).Children(func() {
						ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
							ui.Column(c).Selectable().FillWidth().Padding(12, 14).Direction(ui.LeftToRight).Children(func() {
								baseContent := strings.TrimSpace(st.HostsSystemBase)
								if baseContent == "" {
									baseContent = i18n.T("t_sysnet_hosts_sys_base_empty")
								}
								ui.Text(c, baseContent).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text)
							})
						})
					})
				} else {
					st.syncHostsEditorToSelected(false)
					if st.HostsEditorState != nil {
						st.HostsEditorState.Font = ui.Font{Family: p.Mono(), Size: p.FS(12.5), Weight: p.MonoWeight()}
						ui.Column(c).Grow(1).FillWidth().MinHeight(0).Direction(ui.LeftToRight).Children(func() {
							editor.View(c, st.HostsEditorState).Grow(1).FillWidth()
						})
					}
				}

				// 底部实时解析映射摘要条（高亮冲突域名）
				if len(parsed) > 0 {
					conflictSet := make(map[string]bool, len(st.HostsConflicts))
					for _, cf := range st.HostsConflicts {
						conflictSet[strings.ToLower(cf.Hostname)] = true
					}
					ui.Row(c).Selectable().FillWidth().Padding(7, 12).Gap(6).Wrap().AlignItems(ui.Center).
						Background(p.SurfaceSub).BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Shrink(0).Direction(ui.LeftToRight).Children(func() {
						ui.Text(c, i18n.T("t_sysnet_hosts_parsed_label")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
						limit := len(parsed)
						if limit > 6 {
							limit = 6
						}
						for i := 0; i < limit; i++ {
							mp := parsed[i]
							hasConflict := false
							for _, h := range mp.Hostnames {
								if conflictSet[strings.ToLower(h)] {
									hasConflict = true
									break
								}
							}
							bg, fg := p.Card, p.TextSecondary
							if hasConflict {
								bg, fg = p.DangerSoft, p.Danger
							}
							label := fmt.Sprintf("%s -> %s", mp.IP, uikit.TruncateText(strings.Join(mp.Hostnames, ", "), 36))
							uikit.RenderTinyTag(c, p, bg, fg, label)
						}
						if len(parsed) > limit {
							uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, fmt.Sprintf("+%d", len(parsed)-limit))
						}
					})
				}
			})
		})
	})
}

// --- Tab 4: Windows WinINet 系统代理与高级网络工具箱 ---

func (m *Module) renderSysNetToolsTab(c *ui.Context, p uikit.Palette) {
	m.ensureSysNetToolsLoaded(false)
	st := m.ensureSysNetUI()

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().FillWidth().Gap(10).Padding(0, 2, 16, 0).Children(func() {
			// 上半区：WinINet 系统代理实时读写面板
			m.renderSysNetProxyCard(c, p, st)

			// 下半区：四合一高级网络工具箱（左右响应式分栏）
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Wrap().Children(func() {
				// 左栏：多 DNS 对比解析 + TLS 证书健康体检
				ui.Column(c).Grow(1).MinWidth(380).Gap(10).Children(func() {
					m.renderSysNetDNSCard(c, p, st)
					m.renderSysNetTLSCard(c, p, st)
				})

				// 右栏：连续 TCPing 采样 + 本机网卡与 TUN/WSL 虚拟适配器一览
				ui.Column(c).Grow(1).MinWidth(380).Gap(10).Children(func() {
					m.renderSysNetTCPingCard(c, p, st)
					m.renderSysNetAdaptersCard(c, p, st)
				})
			})
		})
	})
}

func (m *Module) renderSysNetProxyCard(c *ui.Context, p uikit.Palette, st *sysNetUIState) {
	ui.Column(c).FillWidth().Padding(11, 14).Gap(9).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		// 标题栏 + 状态徽章 + 读写按钮
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconSliders).Size(15, 15).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_sysnet_proxy_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			if !st.ProxySupported && st.ProxyLoaded {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_sysnet_proxy_badge_unsupported"))
			} else if st.ProxyEnabled {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_sysnet_proxy_badge_on"))
			} else {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_proxy_badge_off"))
			}
			ui.Text(c, i18n.T("t_sysnet_proxy_instant_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)

			ui.Spacer(c)

			readLbl := i18n.T("t_sysnet_proxy_btn_read")
			if st.ProxyLoading {
				readLbl = i18n.T("t_sysnet_btn_scanning")
			}
			if uikit.RenderPillButton(c, p, "sn-proxy-read", uikit.IconRefresh, readLbl, false) && !st.ProxyLoading {
				m.loadSystemProxyAsync()
			}
			applyLbl := i18n.T("t_sysnet_proxy_btn_apply")
			if st.ProxySaving {
				applyLbl = i18n.T("t_sysnet_proxy_btn_applying")
			}
			if uikit.RenderPrimaryAction(c, p, "sn-proxy-apply", uikit.IconCheck, applyLbl) && !st.ProxySaving {
				m.applySystemProxyAsync()
			}
		})

		// 开关芯片与常见本地代理端口快填预设
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
			if uikit.RenderToggleChip(c, p, "sn-proxy-on", i18n.T("t_sysnet_proxy_state_on"), st.ProxyEnabled) {
				st.ProxyEnabled = true
			}
			if uikit.RenderToggleChip(c, p, "sn-proxy-off", i18n.T("t_sysnet_proxy_state_off"), !st.ProxyEnabled) {
				st.ProxyEnabled = false
			}

			ui.Box(c).Width(1).Height(16).Background(p.Divider).Shrink(0)
			ui.Text(c, i18n.T("t_sysnet_proxy_presets_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)

			presets := []struct {
				id   string
				addr string
				name string
			}{
				{"clash", "127.0.0.1:7890", "Clash 7890"},
				{"verge", "127.0.0.1:7897", "Verge 7897"},
				{"v2ray", "127.0.0.1:10809", "v2rayN 10809"},
				{"socks", "socks=127.0.0.1:10808", "SOCKS 10808"},
			}
			for _, pr := range presets {
				if uikit.RenderToggleChip(c, p, "sn-pp-"+pr.id, pr.name, strings.EqualFold(strings.TrimSpace(st.ProxyServer), pr.addr)) {
					st.ProxyServer = pr.addr
					st.ProxyEnabled = true
					if strings.TrimSpace(st.ProxyOverride) == "" {
						st.ProxyOverride = sysnet.DefaultSystemProxyOverride
					}
				}
			}
			if uikit.RenderPillButton(c, p, "sn-pp-clear", nil, i18n.T("t_sysnet_proxy_preset_clear"), false) {
				st.ProxyEnabled = false
				st.ProxyServer = ""
				st.ProxyPAC = ""
			}
		})

		// 代理服务器与 PAC 地址输入行
		ui.Row(c).FillWidth().Gap(10).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(240).Gap(3).Children(func() {
				ui.Text(c, i18n.T("t_sysnet_proxy_label_server")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
				box := ui.Row(c).FillWidth().Height(30).Padding(0, 9).Radius(7).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
				box.Children(func() {
					ui.TextInputBase(c.Key("sn-proxy-server"), &st.ProxyServer).
						Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
						Placeholder("127.0.0.1:7890").Label(i18n.T("t_sysnet_proxy_label_server"))
				})
			})
			ui.Column(c).Grow(1).MinWidth(240).Gap(3).Children(func() {
				ui.Text(c, i18n.T("t_sysnet_proxy_label_pac")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
				box := ui.Row(c).FillWidth().Height(30).Padding(0, 9).Radius(7).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
				box.Children(func() {
					ui.TextInputBase(c.Key("sn-proxy-pac"), &st.ProxyPAC).
						Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
						Placeholder("http://127.0.0.1:7890/pac").Label(i18n.T("t_sysnet_proxy_label_pac"))
				})
			})
		})

		// 绕过例外地址输入行
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Text(c, i18n.T("t_sysnet_proxy_label_override")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				box := ui.Row(c).Grow(1).MinWidth(260).Height(30).Padding(0, 9).Radius(7).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
				box.Children(func() {
					ui.TextInputBase(c.Key("sn-proxy-override"), &st.ProxyOverride).
						Grow(1).MinWidth(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
						Placeholder(sysnet.DefaultSystemProxyOverride).Label(i18n.T("t_sysnet_proxy_label_override"))
				})
				if uikit.RenderPillButton(c, p, "sn-proxy-def-bypass", nil, i18n.T("t_sysnet_proxy_btn_default_bypass"), false) {
					st.ProxyOverride = sysnet.DefaultSystemProxyOverride
				}
			})
		})

		if st.ProxyErr != "" {
			ui.Row(c).FillWidth().Padding(6, 10).Gap(7).Radius(7).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(13.5, 13.5).TextColor(p.Danger).Shrink(0)
				ui.Text(c, st.ProxyErr).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
			})
		}
	})
}

func (m *Module) renderSysNetDNSCard(c *ui.Context, p uikit.Palette, st *sysNetUIState) {
	ui.Column(c).FillWidth().Padding(11, 14).Gap(8).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconGlobe).Size(14.5, 14.5).TextColor(p.Cyan).Shrink(0)
			ui.Text(c, i18n.T("t_sysnet_dns_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_sysnet_dns_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
		})

		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			box := ui.Row(c).Grow(1).MinWidth(0).Height(30).Padding(0, 9).Radius(7).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
			box.Children(func() {
				inp := ui.TextInputBase(c.Key("sn-dns-domain"), &st.DNSDomain).
					Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
					Placeholder("github.com").Label(i18n.T("t_sysnet_dns_title"))
				if inp.Shortcut(0, ui.KeyEnter) && !st.DNSRunning {
					m.runDNSCompareAsync()
				}
			})
			btnLbl := i18n.T("t_sysnet_dns_btn_run")
			if st.DNSRunning {
				btnLbl = i18n.T("t_sysnet_dns_btn_running")
			}
			if uikit.RenderPrimaryAction(c, p, "sn-dns-go", uikit.IconGlobe, btnLbl) && !st.DNSRunning {
				m.runDNSCompareAsync()
			}
		})

		// 快捷域名芯片
		ui.Row(c).FillWidth().Gap(5).Wrap().Direction(ui.LeftToRight).Children(func() {
			for _, dom := range []string{"github.com", "api.openai.com", "registry.npmjs.org", "claude.ai"} {
				if uikit.RenderToggleChip(c, p, "sn-dns-q-"+dom, dom, strings.EqualFold(strings.TrimSpace(st.DNSDomain), dom)) {
					st.DNSDomain = dom
					m.runDNSCompareAsync()
				}
			}
		})

		if len(st.DNSResults) == 0 {
			ui.Text(c, i18n.T("t_sysnet_dns_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted).Padding(4, 0)
			return
		}

		ui.Column(c).FillWidth().Gap(5).Children(func() {
			for _, r := range st.DNSResults {
				rCopy := r
				serverLbl := rCopy.ServerName
				if rCopy.ServerID == "system" {
					serverLbl = i18n.T("t_sysnet_dns_server_system")
				}
				ui.Row(c.Key("sn-dns-r-"+rCopy.ServerID)).FillWidth().Padding(7, 10).Gap(8).Radius(8).
					Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Width(m.kvLabelWidth(118, 134)).Shrink(0).Gap(1).Children(func() {
						ui.Text(c, serverLbl).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
						if rCopy.ServerAddr != "" {
							ui.Text(c, rCopy.ServerAddr).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
						}
					})

					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Direction(ui.LeftToRight).Children(func() {
						if rCopy.Error != "" {
							ui.Text(c, rCopy.Error).FontSize(p.FS(11)).TextColor(p.Danger).SingleLine()
						} else if len(rCopy.IPs) == 0 {
							ui.Text(c, "--").FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
						} else {
							ui.Text(c, strings.Join(rCopy.IPs, ", ")).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).SingleLine()
						}
					})

					ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
						uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, fmt.Sprintf("%d ms", rCopy.LatencyMs))
					})

					if rCopy.Error != "" {
						uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_sysnet_dns_badge_err"))
					} else if rCopy.Suspicious {
						uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_sysnet_dns_badge_suspicious"))
					} else if rCopy.Differs {
						uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_sysnet_dns_badge_diff"))
					} else {
						uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_sysnet_dns_badge_ok"))
					}

					if len(rCopy.IPs) > 0 {
						if uikit.RenderPillButton(c, p, "sn-dns-cp-"+rCopy.ServerID, uikit.IconCopy, i18n.T("t_sysnet_btn_copy"), false) {
							m.copyTextToClipboard(serverLbl, strings.Join(rCopy.IPs, "\n"))
						}
					}
				})
			}
		})
	})
}

func (m *Module) renderSysNetTCPingCard(c *ui.Context, p uikit.Palette, st *sysNetUIState) {
	ui.Column(c).FillWidth().Padding(11, 14).Gap(8).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconBolt).Size(14.5, 14.5).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_sysnet_tcping_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_sysnet_tcping_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
		})

		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Wrap().Children(func() {
			box := ui.Row(c).Grow(1).MinWidth(160).Height(30).Padding(0, 9).Radius(7).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
			box.Children(func() {
				inp := ui.TextInputBase(c.Key("sn-tcping-target"), &st.TCPingTarget).
					Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
					Placeholder("1.1.1.1:443").Label(i18n.T("t_sysnet_tcping_title"))
				if inp.Shortcut(0, ui.KeyEnter) && !st.TCPingRunning {
					m.startTCPingAsync()
				}
			})
			for _, rnd := range []int{4, 6, 10} {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("sn-tcp-r-%d", rnd), i18n.Tf("t_sysnet_tcping_rounds", i18n.Args{"n": rnd}), st.TCPingRounds == rnd) && !st.TCPingRunning {
					st.TCPingRounds = rnd
				}
			}
			if st.TCPingRunning {
				if uikit.RenderDangerAction(c, p, "sn-tcping-stop", uikit.IconStop, i18n.T("t_sysnet_tcping_btn_stop")) {
					m.stopTCPing()
				}
			} else {
				if uikit.RenderPrimaryAction(c, p, "sn-tcping-start", uikit.IconPlay, i18n.T("t_sysnet_tcping_btn_start")) {
					m.startTCPingAsync()
				}
			}
		})

		if st.TCPingSummary.Sent == 0 {
			ui.Text(c, i18n.T("t_sysnet_tcping_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted).Padding(4, 0)
			return
		}

		// 统计摘要条
		sum := st.TCPingSummary
		lossCol := p.Success
		if sum.LossPct > 0 {
			lossCol = p.Danger
		}
		ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
			m.renderSysNetMiniStat(c, p, i18n.T("t_sysnet_tcping_stat_recv"), fmt.Sprintf("%d/%d", sum.Received, sum.Sent), p.Text)
			m.renderSysNetMiniStat(c, p, i18n.T("t_sysnet_tcping_stat_loss"), fmt.Sprintf("%.0f%%", sum.LossPct), lossCol)
			m.renderSysNetMiniStat(c, p, i18n.T("t_sysnet_tcping_stat_min"), fmt.Sprintf("%.1f ms", sum.MinMs), p.Success)
			m.renderSysNetMiniStat(c, p, i18n.T("t_sysnet_tcping_stat_avg"), fmt.Sprintf("%.1f ms", sum.AvgMs), p.Accent)
			m.renderSysNetMiniStat(c, p, i18n.T("t_sysnet_tcping_stat_max"), fmt.Sprintf("%.1f ms", sum.MaxMs), p.Warning)
		})

		// 逐轮采样延迟条
		maxBarMs := sum.MaxMs
		if maxBarMs < 30 {
			maxBarMs = 30
		}
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			for _, smp := range st.TCPingSamples {
				ui.Row(c.Key(fmt.Sprintf("sn-tcping-s-%d", smp.Seq))).FillWidth().Padding(5, 9).Gap(8).Radius(7).
					Background(p.SurfaceSub).AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
					ui.Text(c, fmt.Sprintf("#%d", smp.Seq)).Width(26).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.TextMuted).Shrink(0)
					if smp.Reachable {
						ratio := uikit.Clamp01Float32(float32(smp.LatencyMs / maxBarMs))
						if ratio < 0.06 {
							ratio = 0.06
						}
						barCol := p.Success
						if smp.LatencyMs > 250 {
							barCol = p.Danger
						} else if smp.LatencyMs > 120 {
							barCol = p.Warning
						}
						ui.Box(c).Grow(1).MinWidth(40).Height(7).Radius(99).Background(p.Card).Clip().Children(func() {
							ui.Box(c).WidthPercent(ratio * 100).FillHeight().Radius(99).Background(barCol)
						})
						ui.Text(c, fmt.Sprintf("%.1f ms", smp.LatencyMs)).Width(66).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(700)).FontFeatures("tnum").TextColor(barCol).Shrink(0)
					} else {
						ui.Text(c, firstNonEmpty(smp.Error, "timeout")).FontSize(p.FS(11)).TextColor(p.Danger).Grow(1).SingleLine()
						uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_sysnet_tcping_fail"))
					}
				})
			}
		})
	})
}

func (m *Module) renderSysNetMiniStat(c *ui.Context, p uikit.Palette, label, value string, fg ui.Color) {
	ui.Column(c).Grow(1).MinWidth(68).Padding(6, 8).Gap(1).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
		ui.Text(c, label).FontSize(p.FS(10)).TextColor(p.TextMuted).SingleLine()
		ui.Text(c, value).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoFW(700)).FontFeatures("tnum").TextColor(fg).Direction(ui.LeftToRight).SingleLine()
	})
}

func (m *Module) renderSysNetTLSCard(c *ui.Context, p uikit.Palette, st *sysNetUIState) {
	ui.Column(c).FillWidth().Padding(11, 14).Gap(8).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconShield).Size(14.5, 14.5).TextColor(p.Success).Shrink(0)
			ui.Text(c, i18n.T("t_sysnet_tls_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_sysnet_tls_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
		})

		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			box := ui.Row(c).Grow(1).MinWidth(0).Height(30).Padding(0, 9).Radius(7).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
			box.Children(func() {
				inp := ui.TextInputBase(c.Key("sn-tls-target"), &st.TLSTarget).
					Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
					Placeholder("api.openai.com:443").Label(i18n.T("t_sysnet_tls_title"))
				if inp.Shortcut(0, ui.KeyEnter) && !st.TLSRunning {
					m.inspectTLSCertAsync()
				}
			})
			btnLbl := i18n.T("t_sysnet_tls_btn_run")
			if st.TLSRunning {
				btnLbl = i18n.T("t_sysnet_tls_btn_running")
			}
			if uikit.RenderPrimaryAction(c, p, "sn-tls-go", uikit.IconShield, btnLbl) && !st.TLSRunning {
				m.inspectTLSCertAsync()
			}
		})

		ui.Row(c).FillWidth().Gap(5).Wrap().Direction(ui.LeftToRight).Children(func() {
			for _, tgt := range []string{"api.openai.com:443", "api.anthropic.com:443", "github.com:443"} {
				if uikit.RenderToggleChip(c, p, "sn-tls-q-"+tgt, tgt, strings.EqualFold(strings.TrimSpace(st.TLSTarget), tgt)) {
					st.TLSTarget = tgt
					m.inspectTLSCertAsync()
				}
			}
		})

		if st.TLSErr != "" {
			ui.Row(c).FillWidth().Padding(6, 10).Gap(7).Radius(7).Background(p.DangerSoft).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(13.5, 13.5).TextColor(p.Danger).Shrink(0)
				ui.Text(c, st.TLSErr).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
			})
			return
		}

		info := st.TLSResult
		if info == nil {
			ui.Text(c, i18n.T("t_sysnet_tls_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted).Padding(4, 0)
			return
		}

		// 证书有效期与验证状态横幅
		statusBg, statusFg := p.SuccessSoft, p.Success
		daysLbl := i18n.Tf("t_sysnet_tls_days_ok", i18n.Args{"days": info.DaysRemaining})
		if info.Expired {
			statusBg, statusFg = p.DangerSoft, p.Danger
			daysLbl = i18n.T("t_sysnet_tls_expired")
		} else if info.ExpiringSoon {
			statusBg, statusFg = p.WarningSoft, p.Warning
			daysLbl = i18n.Tf("t_sysnet_tls_expiring_soon", i18n.Args{"days": info.DaysRemaining})
		}

		ui.Row(c).FillWidth().Padding(7, 10).Gap(7).Radius(8).Background(statusBg).Border(1, statusFg.Alpha(0.32)).AlignItems(ui.Center).Wrap().Children(func() {
			uikit.RenderBadge(c, p, p.Card, statusFg, daysLbl)
			if info.Verified {
				uikit.RenderBadge(c, p, p.Card, p.Success, i18n.T("t_sysnet_tls_verified"))
			} else {
				uikit.RenderBadge(c, p, p.Card, p.Danger, i18n.T("t_sysnet_tls_unverified"))
			}
			ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
				uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, info.TLSVersion)
			})
			ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
				uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, fmt.Sprintf("%d ms", info.HandshakeMs))
			})
		})

		if !info.Verified && info.VerifyError != "" {
			ui.Text(c, info.VerifyError).FontSize(p.FS(11)).TextColor(p.Danger)
		}

		// 证书核心字段详情
		ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
			m.renderSysNetTLSKVRow(c, p, i18n.T("t_sysnet_tls_field_subject"), info.Subject)
			m.renderSysNetTLSKVRow(c, p, i18n.T("t_sysnet_tls_field_issuer"), info.Issuer)
			validRange := fmt.Sprintf("%s  ->  %s", info.NotBefore.Format("2006-01-02"), info.NotAfter.Format("2006-01-02"))
			m.renderSysNetTLSKVRow(c, p, i18n.T("t_sysnet_tls_field_validity"), validRange)
			if info.CipherSuite != "" {
				m.renderSysNetTLSKVRow(c, p, i18n.T("t_sysnet_tls_field_cipher"), info.CipherSuite)
			}
			if len(info.SANs) > 0 {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
					ui.Text(c, i18n.T("t_sysnet_tls_field_sans")).Width(m.kvLabelWidth(82, 112)).FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
					ui.Row(c).Grow(1).MinWidth(0).Gap(4).Wrap().Direction(ui.LeftToRight).Children(func() {
						limit := len(info.SANs)
						if limit > 8 {
							limit = 8
						}
						for i := 0; i < limit; i++ {
							uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, info.SANs[i])
						}
						if len(info.SANs) > limit {
							uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, fmt.Sprintf("+%d", len(info.SANs)-limit))
						}
					})
				})
			}
			if info.Fingerprint != "" {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("t_sysnet_tls_field_sha256")).Width(m.kvLabelWidth(82, 112)).FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, uikit.TruncateText(info.Fingerprint, 44)).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).Grow(1).SingleLine()
					if uikit.RenderPillButton(c, p, "sn-tls-cp-fp", uikit.IconCopy, i18n.T("t_sysnet_btn_copy"), false) {
						m.copyTextToClipboard(i18n.T("t_sysnet_tls_field_sha256"), info.Fingerprint)
					}
				})
			}
		})

		// 证书链摘要
		if len(info.Chain) > 0 {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, i18n.Tf("t_sysnet_tls_chain_title", i18n.Args{"count": len(info.Chain)})).
					FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
				for idx, ce := range info.Chain {
					ui.Row(c.Key(fmt.Sprintf("sn-tls-ch-%d", idx))).FillWidth().Padding(5, 9).Gap(7).Radius(7).
						Background(p.SurfaceSub).AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
						role := "Leaf"
						bg, fg := p.AccentSoft, p.Accent
						if ce.IsCA {
							role = "CA"
							bg, fg = p.SurfaceSub, p.TextSecondary
						}
						uikit.RenderTinyTag(c, p, bg, fg, fmt.Sprintf("#%d %s", idx+1, role))
						ui.Text(c, ce.Subject).FontSize(p.FS(11)).FontWeight(p.FW(500)).TextColor(p.Text).Grow(1).SingleLine()
						ui.Text(c, ce.NotAfter.Format("2006-01-02")).FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.TextMuted).Shrink(0)
					})
				}
			})
		}
	})
}

func (m *Module) renderSysNetTLSKVRow(c *ui.Context, p uikit.Palette, label, value string) {
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).Width(m.kvLabelWidth(82, 112)).FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0).SingleLine()
		ui.Text(c, value).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
	})
}

func (m *Module) renderSysNetAdaptersCard(c *ui.Context, p uikit.Palette, st *sysNetUIState) {
	filtered := make([]sysnet.LocalAdapterInfo, 0, len(st.Adapters))
	for _, ad := range st.Adapters {
		switch st.AdapterFilter {
		case "up":
			if !ad.Up {
				continue
			}
		case "virtual":
			if ad.Kind == sysnet.AdapterPhysical || ad.Kind == sysnet.AdapterLoopback {
				continue
			}
		}
		filtered = append(filtered, ad)
	}

	ui.Column(c).FillWidth().Padding(11, 14).Gap(8).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
			ui.Icon(c, uikit.IconNetwork).Size(14.5, 14.5).TextColor(p.Purple).Shrink(0)
			ui.Text(c, i18n.T("t_sysnet_adapters_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d", len(filtered)))
			ui.Spacer(c)
			refLbl := i18n.T("t_sysnet_btn_refresh")
			if st.AdaptersLoading {
				refLbl = i18n.T("t_sysnet_btn_scanning")
			}
			if uikit.RenderPillButton(c, p, "sn-ad-refresh", uikit.IconRefresh, refLbl, false) && !st.AdaptersLoading {
				m.loadLocalAdaptersAsync()
			}
		})

		ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
			if uikit.RenderToggleChip(c, p, "sn-adf-all", i18n.T("t_sysnet_adapters_filter_all"), st.AdapterFilter == "all") {
				st.AdapterFilter = "all"
			}
			if uikit.RenderToggleChip(c, p, "sn-adf-up", i18n.T("t_sysnet_adapters_filter_up"), st.AdapterFilter == "up") {
				st.AdapterFilter = "up"
			}
			if uikit.RenderToggleChip(c, p, "sn-adf-virt", i18n.T("t_sysnet_adapters_filter_virtual"), st.AdapterFilter == "virtual") {
				st.AdapterFilter = "virtual"
			}
		})

		if len(filtered) == 0 {
			ui.Text(c, i18n.T("t_sysnet_adapters_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted).Padding(4, 0)
			return
		}

		ui.Column(c).FillWidth().Gap(6).Children(func() {
			for idx, ad := range filtered {
				adCopy := ad
				kindBg, kindFg, kindLbl := adapterKindStyle(p, adCopy.Kind, adCopy.KindTag)
				ui.Column(c.Key(fmt.Sprintf("sn-ad-%d-%d", adCopy.Index, idx))).FillWidth().Padding(8, 10).Gap(5).Radius(8).
					Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Children(func() {
						dotCol := p.TextMuted
						if adCopy.Up {
							dotCol = p.Success
						}
						ui.Box(c).Size(7, 7).Radius(99).Background(dotCol).Shrink(0)
						ui.Text(c, adCopy.Name).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
						uikit.RenderTinyTag(c, p, kindBg, kindFg, kindLbl)
						if adCopy.Up {
							uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, "UP")
						} else {
							uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, "DOWN")
						}
					})

					if len(adCopy.IPv4Addrs) > 0 || len(adCopy.IPv6Addrs) > 0 {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Wrap().Direction(ui.LeftToRight).Children(func() {
							for _, ip4 := range adCopy.IPv4Addrs {
								uikit.RenderTinyTag(c, p, p.Card, p.Accent, ip4)
							}
							for _, ip6 := range adCopy.IPv6Addrs {
								uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, uikit.TruncateText(ip6, 32))
							}
							ui.Spacer(c)
							copyTarget := ""
							if len(adCopy.IPv4Addrs) > 0 {
								copyTarget = strings.Split(adCopy.IPv4Addrs[0], "/")[0]
							} else if len(adCopy.IPv6Addrs) > 0 {
								copyTarget = strings.Split(adCopy.IPv6Addrs[0], "/")[0]
							}
							if copyTarget != "" {
								if uikit.RenderPillButton(c, p, fmt.Sprintf("sn-ad-cp-%d-%d", adCopy.Index, idx), uikit.IconCopy, i18n.T("t_sysnet_adapters_btn_copy_ip"), false) {
									m.copyTextToClipboard(adCopy.Name, copyTarget)
								}
							}
						})
					}

					meta := fmt.Sprintf("MTU %d", adCopy.MTU)
					if adCopy.MAC != "" {
						meta = fmt.Sprintf("MAC %s · MTU %d", adCopy.MAC, adCopy.MTU)
					}
					ui.Text(c, meta).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
				})
			}
		})
	})
}

func adapterKindStyle(p uikit.Palette, kind sysnet.AdapterKind, tag string) (ui.Color, ui.Color, string) {
	switch kind {
	case sysnet.AdapterProxyTUN:
		return p.PurpleSoft, p.Purple, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_tun"))
	case sysnet.AdapterVPN:
		return p.CyanSoft, p.Cyan, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_vpn"))
	case sysnet.AdapterWSLHyperV:
		return p.AccentSoft, p.Accent, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_wsl"))
	case sysnet.AdapterDocker:
		return p.WarningSoft, p.Warning, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_docker"))
	case sysnet.AdapterPhysical:
		return p.SuccessSoft, p.Success, i18n.T("t_sysnet_adapter_kind_physical")
	case sysnet.AdapterLoopback:
		return p.Card, p.TextMuted, i18n.T("t_sysnet_adapter_kind_loopback")
	default:
		return p.Card, p.TextSecondary, firstNonEmpty(tag, i18n.T("t_sysnet_adapter_kind_virtual"))
	}
}
