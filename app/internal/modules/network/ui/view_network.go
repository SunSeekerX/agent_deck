package ui

import (
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo/ui"
)

func (m *Module) orderedNetworkCategories() []netcheck.Category {
	if i18n.PreferChineseRegion(m.effectiveLocale()) {
		return []netcheck.Category{
			netcheck.CatDomestic,
			netcheck.CatGlobal,
			netcheck.CatRegistry,
			netcheck.CatAIAPI,
			netcheck.CatAgentSite,
		}
	}
	return []netcheck.Category{
		netcheck.CatGlobal,
		netcheck.CatAIAPI,
		netcheck.CatAgentSite,
		netcheck.CatRegistry,
		netcheck.CatDomestic,
	}
}

func networkCategoryLabel(cat netcheck.Category) string {
	return i18n.Lookup("t_network_cat_"+string(cat), netcheck.CategoryLabel(cat))
}

func networkTargetName(t netcheck.ProbeTarget) string {
	return i18n.Lookup("t_net_target_"+strings.ReplaceAll(t.ID, "-", "_")+"_name", t.Name)
}

func networkTargetDesc(t netcheck.ProbeTarget) string {
	return i18n.Lookup("t_net_target_"+strings.ReplaceAll(t.ID, "-", "_")+"_desc", t.Description)
}

func (m *Module) renderNetworkModule(c *ui.Context, p uikit.Palette) {
	rep := m.netReport

	ui.Column(c).Grow(1).MinHeight(0).Padding(12, 16).Gap(10).Children(func() {
		// 顶部共享控制条：5 项子页签切换（连通性诊断 / 带宽测速 / 端口与进程 / Hosts 方案 / 系统代理与工具箱）
		ui.Row(c).Selectable().FillWidth().Padding(9, 13).Gap(8).Radius(11).AlignItems(ui.Center).Wrap().
			Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Shrink(0).Children(func() {
			if uikit.RenderPillButton(c, p, "net-tab-diag", uikit.IconNetwork, i18n.T("t_network_tab_diag"), m.netTab == 0) {
				m.netTab = 0
			}
			speedTabLabel := i18n.T("t_network_tab_speed")
			if m.speedWS.Running {
				speedTabLabel = i18n.Tf("t_network_tab_speed_running", i18n.Args{"mbps": fmt.Sprintf("%.0f", m.speedWS.CurrentMbps)})
			} else if len(m.speedWS.History) > 0 {
				speedTabLabel = i18n.Tf("t_network_tab_speed_count", i18n.Args{"count": len(m.speedWS.History)})
			}
			if uikit.RenderPillButton(c, p, "net-tab-speed", uikit.IconBolt, speedTabLabel, m.netTab == 1) {
				m.netTab = 1
			}

			portsTabLabel := i18n.T("t_sysnet_tab_ports")
			if st := m.sysNetUI; st != nil && st.PortsLoaded && len(st.Ports) > 0 {
				portsTabLabel = i18n.Tf("t_sysnet_tab_ports_count", i18n.Args{"count": len(st.Ports)})
			}
			if uikit.RenderPillButton(c, p, "net-tab-ports", uikit.IconMonitor, portsTabLabel, m.netTab == 2) {
				m.netTab = 2
				m.ensureSysNetPortsLoaded(false)
			}

			hostsTabLabel := i18n.T("t_sysnet_tab_hosts")
			if st := m.sysNetUI; st != nil && len(st.HostsConflicts) > 0 {
				hostsTabLabel = i18n.Tf("t_sysnet_tab_hosts_conflict", i18n.Args{"count": len(st.HostsConflicts)})
			}
			if uikit.RenderPillButton(c, p, "net-tab-hosts", uikit.IconFile, hostsTabLabel, m.netTab == 3) {
				m.netTab = 3
				m.ensureSysNetHostsLoaded(false)
			}

			if uikit.RenderPillButton(c, p, "net-tab-sysnet-tools", uikit.IconSliders, i18n.T("t_sysnet_tab_proxy_tools"), m.netTab == 4) {
				m.netTab = 4
				m.ensureSysNetToolsLoaded(false)
			}

			if m.netTab == 0 || m.netTab == 1 {
				ui.Box(c).Width(1).Height(18).Background(p.Divider).Shrink(0)

				// 共享代理模式切换芯片（连通性诊断与带宽测速共用同一代理上下文）
				modes := []struct {
					mode  netcheck.ProxyMode
					label string
				}{
					{netcheck.ProxyAuto, i18n.T("t_network_proxy_auto")},
					{netcheck.ProxyDirect, i18n.T("t_network_proxy_direct")},
					{netcheck.ProxyCustom, i18n.T("t_network_proxy_custom")},
				}
				for _, modeItem := range modes {
					if uikit.RenderToggleChip(c, p, "netm-"+string(modeItem.mode), modeItem.label, m.netMode == modeItem.mode) {
						m.SetNetworkProxyMode(modeItem.mode)
					}
				}
				if m.netMode == netcheck.ProxyCustom {
					box := ui.Row(c).Width(215).Height(26).Padding(0, 8).Radius(7).
						Background(p.Input).Border(1, p.BorderAccent).AlignItems(ui.Center).Direction(ui.LeftToRight)
					box.Children(func() {
						inp := ui.TextInputBase(c.Key("net-custom-proxy"), &m.netCustomProxy).
							Grow(1).MinWidth(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
							Placeholder(i18n.T("t_network_proxy_custom_placeholder")).Label(i18n.T("t_network_proxy_custom_a11y"))
						if m.netTab == 0 && inp.Shortcut(0, ui.KeyEnter) {
							m.RunNetworkCheckAsync(false, true)
						}
					})
				}

				ui.Spacer(c)

				if m.netTab == 0 {
					if m.netRunning {
						if uikit.RenderDangerAction(c, p, "net-stop", uikit.IconStop, i18n.T("t_network_btn_stop")) {
							m.CancelNetworkCheck()
						}
					} else {
						if uikit.RenderPrimaryAction(c, p, "net-run-all", uikit.IconNetwork, i18n.T("t_network_btn_run_all")) {
							m.RunNetworkCheckAsync(false, true)
						}
						if uikit.RenderPillButton(c, p, "net-run-agents", uikit.IconGlobe, i18n.T("t_network_btn_run_agents"), false) {
							m.RunNetworkCheckAsync(true, true)
						}
					}
					if len(rep.Results) > 0 {
						if uikit.RenderPillButton(c, p, "net-copy-rep", uikit.IconCopy, i18n.T("t_network_btn_copy_report"), false) {
							m.copyTextToClipboard(i18n.T("t_network_copy_report_label"), netcheck.FormatReport(rep))
						}
					}
				} else {
					proxyTag := i18n.T("t_network_channel_direct")
					if m.netMode == netcheck.ProxyCustom && strings.TrimSpace(m.netCustomProxy) != "" {
						proxyTag = i18n.Tf("t_network_channel_custom_proxy", i18n.Args{"proxy": redactProxyForDisplay(strings.TrimSpace(m.netCustomProxy))})
					} else if m.netMode == netcheck.ProxyAuto && rep.EffectiveProxy != "" {
						proxyTag = i18n.Tf("t_network_channel_auto_proxy", i18n.Args{"proxy": redactProxyForDisplay(rep.EffectiveProxy)})
					}
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, proxyTag)
				}
			}
		})

		switch m.netTab {
		case 1:
			m.renderSpeedTestTab(c, p)
			return
		case 2:
			m.renderSysNetPortsTab(c, p)
			return
		case 3:
			m.renderSysNetHostsTab(c, p)
			return
		case 4:
			m.renderSysNetToolsTab(c, p)
			return
		}

		sum := netcheck.LocalizedSummary(rep)
		cats := m.orderedNetworkCategories()

		q := ""
		if m.host != nil && m.host.ActiveModule() == host.ModuleNetwork {
			q = strings.ToLower(strings.TrimSpace(m.host.Query()))
		}

		rawFiltered := make([]netcheck.ProbeResult, 0, len(rep.Results))
		for _, item := range rep.Results {
			if m.netCatFilter != "all" && string(item.Target.Category) != m.netCatFilter {
				continue
			}
			switch m.netStatusFilter {
			case "fail":
				if item.Reachable || item.Status == netcheck.StatusPending || item.Status == netcheck.StatusRunning {
					continue
				}
			case "ok":
				if !item.Reachable {
					continue
				}
			}
			if q != "" {
				tName := networkTargetName(item.Target)
				tDesc := networkTargetDesc(item.Target)
				catLbl := networkCategoryLabel(item.Target.Category)
				locStatus := netcheck.LocalizedResultStatus(item)
				locErrKind := netcheck.LocalizedResultErrorKind(item)
				hay := strings.ToLower(tName + " " + tDesc + " " + item.Target.Name + " " + item.Target.Description + " " +
					item.Target.URL + " " + item.Target.AgentID + " " + locStatus + " " + locErrKind + " " +
					item.ResolvedIP + " " + catLbl + " " + netcheck.CategoryLabel(item.Target.Category))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			rawFiltered = append(rawFiltered, item)
		}

		// 按当前语言地域优先顺序重排分组结果（自定义探测置顶）
		filtered := make([]netcheck.ProbeResult, 0, len(rawFiltered))
		for _, item := range rawFiltered {
			if item.Target.Category == netcheck.CatCustom {
				filtered = append(filtered, item)
			}
		}
		seenCat := make(map[netcheck.Category]bool, len(cats)+1)
		seenCat[netcheck.CatCustom] = true
		for _, cat := range cats {
			seenCat[cat] = true
			for _, item := range rawFiltered {
				if item.Target.Category == cat {
					filtered = append(filtered, item)
				}
			}
		}
		for _, item := range rawFiltered {
			if !seenCat[item.Target.Category] {
				filtered = append(filtered, item)
			}
		}

		// 1. 连通性诊断标题、快照时效标记与并发检测实时进度条
		ui.Row(c).Selectable().FillWidth().Padding(0, 2).Gap(8).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
			ui.Icon(c, uikit.IconNetwork).Size(15, 15).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_network_diag_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Shrink(0)
			if m.netSnapshotCached && !m.netSnapshotAt.IsZero() {
				tStr := m.formatNetworkSnapshotTime(m.netSnapshotAt)
				if m.netRunning {
					uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_network_snapshot_refreshing", i18n.Args{"time": tStr}))
				} else {
					uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_network_snapshot_cached", i18n.Args{"time": tStr}))
				}
			} else if !rep.FinishedAt.IsZero() && !m.netRunning {
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_network_snapshot_updated", i18n.Args{"time": m.formatNetworkSnapshotTime(rep.FinishedAt)}))
			}
		})

		// 1.2 自定义域名 / URL 即时单点测速栏
		m.renderNetworkCustomProbeBar(c, p)

		if m.netRunning {
			total := m.netTotal
			if total <= 0 {
				total = 1
			}
			prog := float32(m.netDone) / float32(total)
			if prog < 0.08 {
				prog = 0.08
			}
			pbar := ui.Row(c.Key("net-prog-row")).FillWidth().Padding(7, 12).Gap(10).Radius(9).
				Background(p.AccentSoft).Border(1, p.AccentBorder).AlignItems(ui.Center).Shrink(0)
			anim := pbar.Animate("net-prog", prog, 180*time.Millisecond)
			pbar.Children(func() {
				ui.Box(c).Size(6.5, 6.5).Radius(99).Background(p.Accent).Shrink(0)
				ui.Text(c, i18n.Tf("t_network_progress_scanning", i18n.Args{
					"done":   m.netDone,
					"total":  m.netTotal,
					"target": firstNonEmpty(m.netCurrentLabel, i18n.T("t_network_progress_probing")),
				})).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Accent).Grow(1).SingleLine()
				const trackW = float32(140)
				fillW := trackW * uikit.Clamp01Float32(anim)
				if fillW < 10 {
					fillW = 10
				}
				ui.Box(c).Width(trackW).Height(6).Radius(99).Background(p.Card).Border(1, p.AccentBorder).Clip().Shrink(0).Children(func() {
					ui.Box(c).Width(fillW).FillHeight().Radius(99).Background(p.Accent)
				})
			})
		}

		// 2. 智能诊断结论横幅（含代理来源与国内外出口 IP）
		if sum.Total > 0 {
			bannerBg, bannerBorder, bannerFg := p.SuccessSoft, p.Success.Alpha(0.32), p.Success
			if sum.Pending > 0 && sum.Failed == 0 {
				bannerBg, bannerBorder, bannerFg = p.AccentSoft, p.AccentBorder, p.Accent
			} else if sum.Failed > 0 && sum.Reachable == 0 {
				bannerBg, bannerBorder, bannerFg = p.DangerSoft, p.Danger.Alpha(0.35), p.Danger
			} else if sum.Failed > 0 {
				bannerBg, bannerBorder, bannerFg = p.WarningSoft, p.Warning.Alpha(0.35), p.Warning
			}
			ui.Row(c).Selectable().FillWidth().Padding(9, 13).Gap(10).Radius(10).
				Background(bannerBg).Border(1, bannerBorder).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
				ui.Box(c).Size(8, 8).Radius(99).Background(bannerFg).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
					ui.Text(c, sum.Headline).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
					ui.Text(c, sum.Advice).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
				})
				// 出口 IP 精简摘要
				if rep.ExitIP.DomesticIP != "" || rep.ExitIP.GlobalIP != "" {
					ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Direction(ui.LeftToRight).Children(func() {
						if rep.ExitIP.DomesticIP != "" {
							dip := rep.ExitIP.DomesticIP
							if m.privacyMask() {
								dip = netcheck.MaskIPPrivacy(dip)
							}
							uikit.RenderBadge(c, p, p.Card, p.TextSecondary, i18n.Tf("t_network_exit_ip_domestic", i18n.Args{"ip": dip}))
						}
						if rep.ExitIP.GlobalIP != "" {
							gip := rep.ExitIP.GlobalIP
							if m.privacyMask() {
								gip = netcheck.MaskIPPrivacy(gip)
							}
							lbl := i18n.Tf("t_network_exit_ip_global", i18n.Args{"ip": gip})
							if rep.ExitIP.GlobalLoc != "" {
								lbl = i18n.Tf("t_network_exit_ip_global_loc", i18n.Args{"ip": gip, "loc": rep.ExitIP.GlobalLoc})
							}
							uikit.RenderBadge(c, p, p.Card, p.Cyan, lbl)
						}
					})
				}
			})
		}

		// 2. 分组与状态筛选栏
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Shrink(0).Children(func() {
			if uikit.RenderToggleChip(c, p, "netc-all", i18n.Tf("t_network_filter_all_groups", i18n.Args{"count": len(rep.Results)}), m.netCatFilter == "all") {
				m.netCatFilter = "all"
			}
			for _, cat := range cats {
				cs := sum.ByCategory[cat]
				lbl := networkCategoryLabel(cat)
				if cs.Total > 0 {
					lbl = fmt.Sprintf("%s (%d/%d)", lbl, cs.Reachable, cs.Total)
				}
				if uikit.RenderToggleChip(c, p, "netc-"+string(cat), lbl, m.netCatFilter == string(cat)) {
					m.netCatFilter = string(cat)
				}
			}
			ui.Spacer(c)
			if uikit.RenderToggleChip(c, p, "nets-all", i18n.T("t_network_filter_all_status"), m.netStatusFilter == "all") {
				m.netStatusFilter = "all"
			}
			if uikit.RenderToggleChip(c, p, "nets-fail", i18n.Tf("t_network_filter_fail_only", i18n.Args{"count": sum.Failed}), m.netStatusFilter == "fail") {
				m.netStatusFilter = "fail"
			}
			if uikit.RenderToggleChip(c, p, "nets-ok", i18n.Tf("t_network_filter_ok_only", i18n.Args{"count": sum.Reachable}), m.netStatusFilter == "ok") {
				m.netStatusFilter = "ok"
			}
		})

		// 3. 高密度节点检测明细列表
		if len(filtered) == 0 {
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				ui.Icon(c, uikit.IconNetwork).Size(28, 28).TextColor(p.TextMuted)
				if len(rep.Results) == 0 {
					ui.Text(c, i18n.T("t_network_empty_not_run")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
				} else {
					ui.Text(c, i18n.T("t_network_empty_no_match")).FontSize(p.FS(13)).FontWeight(p.FW(600)).TextColor(p.Text)
					if uikit.RenderPillButton(c, p, "net-reset-f", uikit.IconRefresh, i18n.T("t_network_btn_show_all"), false) {
						m.netCatFilter = "all"
						m.netStatusFilter = "all"
						if m.host != nil {
							m.host.SetQuery("")
						}
					}
				}
			})
			return
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Selectable().Gap(6).Padding(0, 2, 14, 0).Children(func() {
				for _, item := range filtered {
					m.renderNetworkResultRow(c, p, item)
				}
			})
		})
	})
}

func (m *Module) formatNetworkSnapshotTime(t time.Time) string {
	loc := m.effectiveTimeLocation()
	lt := t.In(loc)
	now := time.Now().In(loc)
	if lt.Year() == now.Year() && lt.YearDay() == now.YearDay() {
		return lt.Format("15:04:05")
	}
	return lt.Format("01-02 15:04")
}

func (m *Module) renderNetworkResultRow(c *ui.Context, p uikit.Palette, item netcheck.ProbeResult) {
	targetName := networkTargetName(item.Target)
	targetDesc := networkTargetDesc(item.Target)
	catLabel := networkCategoryLabel(item.Target.Category)
	isPending := item.Status == netcheck.StatusPending || item.Status == netcheck.StatusRunning

	statusBg, statusFg := p.SuccessSoft, p.Success
	switch item.Status {
	case netcheck.StatusRunning:
		statusBg, statusFg = p.AccentSoft, p.Accent
	case netcheck.StatusPending:
		statusBg, statusFg = p.SurfaceSub, p.TextMuted
	case netcheck.StatusOK:
		if item.TotalMs > 1200 {
			statusBg, statusFg = p.WarningSoft, p.Warning
		}
	case netcheck.StatusAuthOK:
		statusBg, statusFg = p.CyanSoft, p.Cyan
	case netcheck.StatusWarn:
		statusBg, statusFg = p.WarningSoft, p.Warning
	default:
		statusBg, statusFg = p.DangerSoft, p.Danger
	}

	row := ui.Row(c.Key("netr-"+item.Target.ID)).FillWidth().Padding(8, 12).Gap(10).Radius(9).
		AlignItems(ui.Center).Background(p.Card).Border(1, p.Border)
	if row.Hovered() {
		row.Background(p.CardHover).Border(1, p.BorderStrong)
	}
	row.Children(func() {
		ui.Box(c).Size(7.5, 7.5).Radius(99).Background(statusFg).Shrink(0)
		m.renderNetTargetIcon(c, p, item.Target, 24)

		// 名称与分组
		ui.Column(c).Width(m.kvLabelWidth(152, 168)).Shrink(0).Gap(1).Children(func() {
			ui.Text(c, targetName).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
			ui.Text(c, catLabel).FontSize(p.FS(10)).TextColor(p.TextMuted).SingleLine()
		})

		// 明文可点击 URL + 错误详情/解析 IP
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
				urlBtn := ui.ButtonBase(c.Key("netu-"+item.Target.ID)).Grow(1).MinWidth(0).Height(20).Padding(0, 3).Radius(4).
					Justify(ui.Start).AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).
					Label(i18n.Tf("t_network_row_open_url_a11y", i18n.Args{"name": targetName, "url": item.Target.URL}))
				if urlBtn.Hovered() {
					urlBtn.Background(p.AccentSoft)
				}
				urlBtn.Children(func() {
					ui.Text(c, item.Target.URL).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Accent).Direction(ui.LeftToRight).Grow(1).SingleLine()
					ui.Icon(c, uikit.IconExternalLink).Size(9.5, 9.5).TextColor(p.Accent).Shrink(0)
				})
				if urlBtn.Clicked() {
					m.openExternalURL(targetName, item.Target.URL)
				}
				uikit.RenderCopyIconButton(c, p, "netucp-"+item.Target.ID, i18n.Tf("t_network_copy_link_label", i18n.Args{"name": targetName}), item.Target.URL, m.copyTextToClipboard)
			})
			errDetail := netcheck.LocalizedResultErrorDetail(item)
			if item.Status == netcheck.StatusRunning {
				ui.Text(c, i18n.T("t_network_row_probing_detail")).FontSize(p.FS(10.5)).TextColor(p.Accent).SingleLine()
			} else if !isPending && !item.Reachable && errDetail != "" {
				ui.Text(c, errDetail).FontSize(p.FS(10.5)).TextColor(p.Danger).SingleLine()
			} else if item.TotalMs > 0 || item.ResolvedIP != "" {
				meta := fmt.Sprintf("DNS %dms · TCP %dms · TLS %dms", item.DNSms, item.TCPms, item.TLSms)
				if item.ResolvedIP != "" {
					ipDisp := item.ResolvedIP
					if m.privacyMask() {
						ipDisp = netcheck.MaskIPPrivacy(ipDisp)
					}
					meta += " · IP " + ipDisp
				}
				ui.Text(c, meta).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			} else if targetDesc != "" {
				ui.Text(c, targetDesc).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
			}
		})

		// 耗时与状态徽章（按当前语言动态生成，确保历史缓存快照切换语言后即时刷新）
		latText := fmt.Sprintf("%dms", item.TotalMs)
		statusText := netcheck.LocalizedResultStatus(item)
		if item.Status == netcheck.StatusRunning {
			latText = "..."
		} else if item.Status == netcheck.StatusPending {
			latText = "--"
		} else if !item.Reachable {
			latText = "FAIL"
		}
		ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
			uikit.RenderBadge(c, p, statusBg, statusFg, latText)
		})
		uikit.RenderBadge(c, p, p.SurfaceSub, statusFg, statusText)

		// 单点重测按钮
		if uikit.RenderIconButton(c, p, "net-re-"+item.Target.ID, uikit.IconRefresh, i18n.Tf("t_network_btn_retest_tip", i18n.Args{"name": targetName}), false) {
			m.ProbeSingleNetworkTargetAsync(item.Target)
		}
	})
}

// renderNetworkCustomProbeBar 渲染连通性诊断顶部自定义域名/URL 即时单点测速输入栏与分层耗时结果卡
func (m *Module) renderNetworkCustomProbeBar(c *ui.Context, p uikit.Palette) {
	ui.Column(c).Selectable().FillWidth().Padding(8, 12).Gap(7).Radius(10).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 2, 0, p.ShadowCard).Shrink(0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(5).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconGlobe).Size(13.5, 13.5).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_network_custom_probe_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
			})
			box := ui.Row(c).Grow(1).MinWidth(220).Height(29).Padding(0, 9).Radius(7).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
			box.Children(func() {
				inp := ui.TextInputBase(c.Key("net-custom-url"), &m.netCustomURL).
					Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
					Placeholder(i18n.T("t_network_custom_probe_placeholder")).Label(i18n.T("t_network_custom_probe_title"))
				if inp.Shortcut(0, ui.KeyEnter) && !m.netCustomRunning {
					m.ProbeCustomURLAsync(m.netCustomURL)
				}
			})
			probeLbl := i18n.T("t_network_custom_probe_btn")
			if m.netCustomRunning {
				probeLbl = i18n.T("t_network_custom_probing")
			}
			if uikit.RenderPrimaryAction(c, p, "net-custom-probe-go", uikit.IconBolt, probeLbl) && !m.netCustomRunning {
				m.ProbeCustomURLAsync(m.netCustomURL)
			}
			if m.netCustomResult != nil {
				if uikit.RenderPillButton(c, p, "net-custom-clear", uikit.IconClose, i18n.T("t_common_clear"), false) {
					m.netCustomResult = nil
				}
			}
		})

		if m.netCustomRunning {
			ui.Row(c).FillWidth().Padding(6, 10).Gap(7).Radius(7).Background(p.AccentSoft).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6.5, 6.5).Radius(99).Background(p.Accent).Shrink(0)
				ui.Text(c, i18n.Tf("t_network_custom_probing_target", i18n.Args{"target": strings.TrimSpace(m.netCustomURL)})).
					FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
			})
		} else if res := m.netCustomResult; res != nil {
			bg, fg := p.SuccessSoft, p.Success
			if !res.Reachable {
				bg, fg = p.DangerSoft, p.Danger
			} else if res.Status == netcheck.StatusWarn || res.TotalMs > 1200 {
				bg, fg = p.WarningSoft, p.Warning
			} else if res.Status == netcheck.StatusAuthOK {
				bg, fg = p.CyanSoft, p.Cyan
			}
			ui.Column(c).FillWidth().Padding(7, 10).Gap(5).Radius(8).
				Background(bg).Border(1, fg.Alpha(0.32)).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
					ui.Box(c).Size(7, 7).Radius(99).Background(fg).Shrink(0)
					ui.Text(c, firstNonEmpty(res.Target.URL, res.Target.Name)).
						FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
					uikit.RenderBadge(c, p, p.Card, fg, netcheck.LocalizedResultStatus(*res))
					latText := fmt.Sprintf("%dms", res.TotalMs)
					if !res.Reachable {
						latText = "FAIL"
					}
					ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
						uikit.RenderBadge(c, p, p.Card, fg, latText)
					})
				})
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Wrap().Direction(ui.LeftToRight).Children(func() {
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, fmt.Sprintf("DNS %dms", res.DNSms))
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, fmt.Sprintf("TCP %dms", res.TCPms))
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, fmt.Sprintf("TLS %dms", res.TLSms))
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, fmt.Sprintf("TTFB %dms", res.TTFBms))
					uikit.RenderTinyTag(c, p, p.Card, p.Accent, fmt.Sprintf("Total %dms", res.TotalMs))
					if res.ResolvedIP != "" {
						ipDisp := res.ResolvedIP
						if m.privacyMask() {
							ipDisp = netcheck.MaskIPPrivacy(ipDisp)
						}
						uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, "IP "+ipDisp)
					}
					if res.ViaProxy != "" {
						uikit.RenderTinyTag(c, p, p.Card, p.Cyan, "Proxy "+redactProxyForDisplay(res.ViaProxy))
					}
				})
				if !res.Reachable {
					if errDetail := netcheck.LocalizedResultErrorDetail(*res); errDetail != "" {
						ui.Text(c, errDetail).FontSize(p.FS(11)).TextColor(p.Danger)
					}
				}
			})
		}
	})
}
