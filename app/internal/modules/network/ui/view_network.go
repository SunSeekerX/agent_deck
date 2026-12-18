package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/modules/network"
	s "github.com/egoist/mygo/style"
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

type netTopBarKey struct {
	tab            int
	mode           netcheck.ProxyMode
	ipAuditRunning bool
	ipAuditSentCN  int
	traceRunning   bool
	speedRunning   bool
	speedHistCount int
	portsCount     int
	hostsConflicts int
	privacyMask    bool
	locale         string
}

type netDiagSnapKey struct {
	cached   bool
	running  bool
	snapAtNs int64
	finAtNs  int64
	locale   string
}

type netDiagActionsKey struct {
	running    bool
	hasResults bool
	locale     string
}

type netExitAuditKey struct {
	loaded        bool
	running       bool
	expanded      bool
	checkedNs     int64
	domIP         string
	glbIP         string
	glbColo       string
	aiLen         int
	dnsLeak       string
	cnSendStatus  netcheck.CNSendStatus
	ytRegion      string
	googleRegion  string
	googleCaptcha bool
	exitSplit     bool
	geoSrcLen     int
	tunName       string
	ipv4          bool
	ipv6          bool
	http2         bool
	tlsVer        string
	fakeIP        bool
	proxyKey      string
	privacyMask   bool
	locale        string
}

type netSummaryBannerKey struct {
	headline    string
	advice      string
	total       int
	reachable   int
	failed      int
	pending     int
	domIP       string
	glbIP       string
	glbLoc      string
	privacyMask bool
	locale      string
}

type netFilterBarKey struct {
	groups       [5][2]int
	catFilter    string
	statusFilter string
	resultsLen   int
	failed       int
	reachable    int
	locale       string
}

type netDiagListKey struct {
	empty       bool
	hasResults  bool
	privacyMask bool
	locale      string
}

type netCustomProbeResKey struct {
	running      bool
	url          string
	hasRes       bool
	resReachable bool
	resTarget    string
	resStatus    netcheck.ProbeStatus
	resTotalMs   int64
	resErr       string
	resChecked   int64
	privacyMask  bool
	locale       string
}

func (m *Module) renderNetworkModule(p uikit.Palette) {
	m.reconcileProxyContext()

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Padding(8, 14), s.Gap(7)).Children(func() {
		// 顶部共享控制条：7 项子页签切换（连通性诊断 / IP送中体检 / 链路地图 / 带宽测速 / 端口与进程 / Hosts 方案 / 系统代理与工具箱）
		ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(7, 11), s.Gap(6), s.Radius(10), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(func() netTopBarKey {
				m.tabRev.Track()
				traceRunning := m.mapWS != nil && m.mapWS.TraceRunning
				ipAuditRunning := false
				ipAuditSentCN := 0
				if ipSt := m.ipAuditUI; ipSt != nil {
					ipAuditRunning = ipSt.Running || ipSt.hasActiveSingles()
					sum := m.ipAuditSummary(ipSt)
					ipAuditSentCN = sum.SentCN + sum.Suspected + sum.GeoCN
				}
				portsCount := 0
				hostsConflicts := 0
				if st := m.sysNetUI; st != nil {
					if st.PortsLoaded {
						portsCount = len(st.Ports)
					}
					hostsConflicts = len(st.HostsConflicts)
				}
				return netTopBarKey{
					tab:            m.netTab,
					mode:           m.netMode,
					ipAuditRunning: ipAuditRunning,
					ipAuditSentCN:  ipAuditSentCN,
					traceRunning:   traceRunning,
					speedRunning:   m.speedWS.Running,
					speedHistCount: len(m.speedWS.History),
					portsCount:     portsCount,
					hostsConflicts: hostsConflicts,
					privacyMask:    m.privacyMask(),
					locale:         m.effectiveLocale(),
				}
			}, func(k netTopBarKey) {
				uikit.RenderPillButton(p, "net-tab-diag", uikit.IconNetwork, i18n.T("t_network_tab_diag"), k.tab == netTabDiag, func() {
					m.setActiveTab(netTabDiag)
				})

				ipTabLabel := i18n.T("t_network_tab_ip_audit")
				if k.ipAuditRunning {
					ipTabLabel = i18n.T("t_network_tab_ip_audit_running")
				} else if k.ipAuditSentCN > 0 {
					ipTabLabel = i18n.Tf("t_network_tab_ip_audit_alert", i18n.Args{"count": k.ipAuditSentCN})
				}
				uikit.RenderPillButton(p, "net-tab-ip-audit", uikit.IconShield, ipTabLabel, k.tab == netTabIPAudit, func() {
					m.setActiveTab(netTabIPAudit)
				})

				mapTabLabel := i18n.T("t_network_tab_map")
				if k.traceRunning {
					mapTabLabel = i18n.T("t_network_tab_map_tracing")
				}
				uikit.RenderPillButton(p, "net-tab-map", uikit.IconGlobe, mapTabLabel, k.tab == netTabMap, func() {
					m.setActiveTab(netTabMap)
				})

				if k.speedRunning {
					ui.DynamicOn(func() int {
						m.speedRev.Track()
						return int(m.speedWS.CurrentMbps + 0.5)
					}, func(mbps int) {
						speedTabLabel := i18n.Tf("t_network_tab_speed_running", i18n.Args{"mbps": fmt.Sprintf("%d", mbps)})
						uikit.RenderPillButton(p, "net-tab-speed", uikit.IconBolt, speedTabLabel, k.tab == netTabSpeed, func() {
							m.setActiveTab(netTabSpeed)
						})
					})
				} else {
					speedTabLabel := i18n.T("t_network_tab_speed")
					if k.speedHistCount > 0 {
						speedTabLabel = i18n.Tf("t_network_tab_speed_count", i18n.Args{"count": k.speedHistCount})
					}
					uikit.RenderPillButton(p, "net-tab-speed", uikit.IconBolt, speedTabLabel, k.tab == netTabSpeed, func() {
						m.setActiveTab(netTabSpeed)
					})
				}

				portsTabLabel := i18n.T("t_sysnet_tab_ports")
				if k.portsCount > 0 {
					portsTabLabel = i18n.Tf("t_sysnet_tab_ports_count", i18n.Args{"count": k.portsCount})
				}
				uikit.RenderPillButton(p, "net-tab-ports", uikit.IconMonitor, portsTabLabel, k.tab == netTabPorts, func() {
					m.setActiveTab(netTabPorts)
				})

				hostsTabLabel := i18n.T("t_sysnet_tab_hosts")
				if k.hostsConflicts > 0 {
					hostsTabLabel = i18n.Tf("t_sysnet_tab_hosts_conflict", i18n.Args{"count": k.hostsConflicts})
				}
				uikit.RenderPillButton(p, "net-tab-hosts", uikit.IconFile, hostsTabLabel, k.tab == netTabHosts, func() {
					m.setActiveTab(netTabHosts)
				})

				uikit.RenderPillButton(p, "net-tab-sysnet-tools", uikit.IconSliders, i18n.T("t_sysnet_tab_proxy_tools"), k.tab == netTabTools, func() {
					m.setActiveTab(netTabTools)
				})

				if k.tab == netTabDiag || k.tab == netTabIPAudit || k.tab == netTabMap || k.tab == netTabSpeed {
					ui.Box().Style(s.Width(1), s.Height(18), s.Background(p.Divider), s.NoShrink(true))

					// 共享代理模式切换芯片（连通性诊断、IP 体检、链路地图与带宽测速共用同一代理上下文）
					modes := []struct {
						mode  netcheck.ProxyMode
						label string
					}{
						{netcheck.ProxyAuto, i18n.T("t_network_proxy_auto")},
						{netcheck.ProxyDirect, i18n.T("t_network_proxy_direct")},
						{netcheck.ProxyCustom, i18n.T("t_network_proxy_custom")},
					}
					for _, modeItem := range modes {
						modeVal := modeItem.mode
						uikit.RenderToggleChip(p, "netm-"+string(modeVal), modeItem.label, k.mode == modeVal, func() {
							m.SetNetworkProxyMode(modeVal)
						})
					}
				}
			})

			ui.Show(func() bool {
				m.tabRev.Track()
				return (m.netTab == netTabDiag || m.netTab == netTabIPAudit || m.netTab == netTabMap || m.netTab == netTabSpeed) && m.netMode == netcheck.ProxyCustom
			}, func() {
				box := ui.Row().Style(s.Width(215), s.Height(26), s.Padding(0, 8), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.BorderAccent), s.Align(s.Center)).Direction(ui.LeftToRight)
				box.Children(func() {
					proxySig := bindSyncedStringOn(&m.tabRev, &m.netCustomProxy, func(_ string) {
						m.customProxyEdited()
					})
					ui.TextInputBase(proxySig).
						Placeholder(i18n.T("t_network_proxy_custom_placeholder")).
						Password(func() bool {
							m.tabRev.Track()
							v := proxySig.Get()
							return m.privacyMask() && privacy.IsPrivateEndpoint(v)
						}).
						OnSubmit(uikit.Action(func() {
							if m.netTab == netTabDiag {
								m.RunNetworkCheckAsync(false, true)
							}
							m.RefreshExitAuditAsync()
						})).
						Key("net-custom-proxy").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
						Label(i18n.T("t_network_proxy_custom_a11y"))
				})
			})

			ui.Show(func() bool {
				m.tabRev.Track()
				return m.netTab == netTabDiag || m.netTab == netTabIPAudit || m.netTab == netTabMap || m.netTab == netTabSpeed
			}, func() {
				ui.Spacer()
				ui.Row().Style(s.Padding(3, 8), s.Radius(99), s.Background(p.SurfaceSub), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						m.tabRev.Track()
						m.probeRev.Track()
						rep := m.netReport
						if m.netMode == netcheck.ProxyCustom && strings.TrimSpace(m.netCustomProxy) != "" {
							clean := netcheck.SanitizeAuditURL(m.netCustomProxy)
							return i18n.Tf("t_network_channel_custom_proxy", i18n.Args{"proxy": m.maskEndpoint(clean)})
						}
						if m.netMode == netcheck.ProxyAuto {
							autoProxy := rep.EffectiveProxy
							if m.autoProxyKnown {
								autoProxy = m.lastAutoProxy
							}
							if autoProxy != "" {
								clean := netcheck.SanitizeAuditURL(autoProxy)
								return i18n.Tf("t_network_channel_auto_proxy", i18n.Args{"proxy": m.maskEndpoint(clean)})
							}
						}
						return i18n.T("t_network_channel_direct")
					}).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.SingleLine(true))
				})
			})

			ui.DynamicOn(func() struct {
				mask   bool
				locale string
			} {
				m.tabRev.Track()
				return struct {
					mask   bool
					locale string
				}{m.privacyMask(), m.effectiveLocale()}
			}, func(pk struct {
				mask   bool
				locale string
			}) {
				uikit.RenderPrivacyToggleButton(p, "net-privacy", pk.mask, true, m.togglePrivacyMask)
			})
		})

		// 按子页签索引挂载对应工作区（仅在 m.netTab 真正切换时重建，保护地图画布、代码编辑器与搜索输入框稳定不掉焦点）
		ui.DynamicOn(func() int {
			m.tabRev.Track()
			return m.netTab
		}, func(tab int) {
			switch tab {
			case netTabIPAudit:
				m.renderIPAuditTab(p)
			case netTabMap:
				m.renderRouteMapTab(p)
			case netTabSpeed:
				m.renderSpeedTestTab(p)
			case netTabPorts:
				m.renderSysNetPortsTab(p)
			case netTabHosts:
				m.renderSysNetHostsTab(p)
			case netTabTools:
				m.renderSysNetToolsTab(p)
			default:
				m.renderNetworkDiagTab(p)
			}
		})
	})
}

func (m *Module) renderNetworkDiagTab(p uikit.Palette) {
	if m.isDemo() {
		m.EnsureExitAuditLoaded(false)
	}

	// 1. 连通性诊断标题、快照时效标记与核心操作按钮行（外壳稳定挂载一次）
	ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(0, 2), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
		ui.Icon(uikit.IconNetwork).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
		ui.Text(i18n.T("t_network_diag_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.NoShrink(true))

		ui.DynamicOn(func() netDiagSnapKey {
			m.probeRev.Track()
			return netDiagSnapKey{
				cached:   m.netSnapshotCached,
				running:  m.netRunning,
				snapAtNs: m.netSnapshotAt.UnixNano(),
				finAtNs:  m.netReport.FinishedAt.UnixNano(),
				locale:   m.effectiveLocale(),
			}
		}, func(k netDiagSnapKey) {
			if k.cached && !m.netSnapshotAt.IsZero() {
				tStr := m.formatNetworkSnapshotTime(m.netSnapshotAt)
				if k.running {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_network_snapshot_refreshing", i18n.Args{"time": tStr}))
				} else {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_network_snapshot_cached", i18n.Args{"time": tStr}))
				}
			} else if !m.netReport.FinishedAt.IsZero() && !k.running {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_network_snapshot_updated", i18n.Args{"time": m.formatNetworkSnapshotTime(m.netReport.FinishedAt)}))
			}
		})

		ui.Spacer()

		ui.DynamicOn(func() netDiagActionsKey {
			m.probeRev.Track()
			return netDiagActionsKey{
				running:    m.netRunning,
				hasResults: len(m.netReport.Results) > 0,
				locale:     m.effectiveLocale(),
			}
		}, func(k netDiagActionsKey) {
			if k.running {
				uikit.RenderDangerAction(p, "net-stop", uikit.IconStop, i18n.T("t_network_btn_stop"), func() {
					m.CancelNetworkCheck()
				})
			} else {
				uikit.RenderPrimaryAction(p, "net-run-all", uikit.IconNetwork, i18n.T("t_network_btn_run_all"), func() {
					m.RunNetworkCheckAsync(false, true)
				})

				uikit.RenderPillButton(p, "net-run-agents", uikit.IconGlobe, i18n.T("t_network_btn_run_agents"), false, func() {
					m.RunNetworkCheckAsync(true, true)
				})
			}
			if k.hasResults {
				uikit.RenderPillButton(p, "net-copy-rep", uikit.IconCopy, i18n.T("t_network_btn_copy_report"), false, func() {
					m.copyTextToClipboard(i18n.T("t_network_copy_report_label"), m.maskReportText(netcheck.FormatReport(m.netReport)))
				})
			}
		})
	})

	// 1.2 自定义域名 / URL 即时单点测速栏
	m.renderNetworkCustomProbeBar(p)

	// 1.3 网络出口画像、DNS 泄漏与 AI 服务地区可用性体检卡（细粒度语义键，不影响列表与滚动位置）
	ui.DynamicOn(func() netExitAuditKey {
		m.mapRev.Track()
		m.probeRev.Track()
		ms := m.ensureRouteMapUI()
		aud := ms.ExitAudit
		return netExitAuditKey{
			loaded:        ms.ExitAuditLoaded,
			running:       ms.ExitAuditRunning,
			expanded:      ms.ExitAuditExpanded,
			checkedNs:     aud.CheckedAt.UnixNano(),
			domIP:         aud.DomesticExit.IP,
			glbIP:         aud.GlobalExit.IP,
			glbColo:       aud.GlobalColo,
			aiLen:         len(aud.AIServices),
			dnsLeak:       aud.DNSLeakStatus,
			cnSendStatus:  aud.CNSendStatus,
			ytRegion:      aud.YouTubeRegionCode,
			googleRegion:  aud.GoogleRegionCode,
			googleCaptcha: aud.GoogleCaptcha,
			exitSplit:     aud.ExitSplit,
			geoSrcLen:     len(aud.GlobalGeoSources),
			tunName:       aud.TUNName,
			ipv4:          aud.IPv4Ready,
			ipv6:          aud.IPv6Ready,
			http2:         aud.HTTP2Supported,
			tlsVer:        aud.TLSVersion,
			fakeIP:        aud.FakeIPDetected,
			proxyKey:      ms.ExitAuditProxyKey,
			privacyMask:   m.privacyMask(),
			locale:        m.effectiveLocale(),
		}
	}, func(_ netExitAuditKey) {
		m.renderNetworkExitAuditCard(p)
	})

	// 1.4 实时探测进度条（零重建：进度文案与进度条宽度纯函数绑定）
	ui.Show(func() bool {
		m.probeRev.Track()
		return m.netRunning
	}, func() {
		const trackW = float32(140)
		pbar := ui.Row().Key("net-prog-row").Style(s.Width(s.Fill), s.Padding(7, 12), s.Gap(10), s.Radius(9), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Align(s.Center), s.NoShrink(true))
		pbar.Children(func() {
			ui.Box().Style(uikit.SizeAttr(6.5, 6.5), s.Radius(99), s.Background(p.Accent), s.NoShrink(true))
			ui.Text(func() string {
				m.probeRev.Track()
				lbl := firstNonEmpty(m.netCurrentLabel, i18n.T("t_network_progress_probing"))
				if m.privacyMask() {
					lbl = privacy.MaskFreeText(lbl)
				}
				return i18n.Tf("t_network_progress_scanning", i18n.Args{
					"done":   m.netDone,
					"total":  m.netTotal,
					"target": lbl,
				})
			}).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.Grow(1), s.SingleLine(true))

			ui.Box().Style(s.Width(trackW), s.Height(6), s.Radius(99), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Overflow(s.Clip), s.NoShrink(true)).Children(func() {
				ui.Box().Style(s.Width(func() s.Length {
					m.probeRev.Track()
					total := m.netTotal
					if total <= 0 {
						total = 1
					}
					prog := float32(m.netDone) / float32(total)
					if prog < 0.08 {
						prog = 0.08
					}
					return s.Percent(uikit.Clamp01Float32(prog) * 100)
				}), s.Height(s.Fill), s.Radius(99), s.Background(p.Accent))
			})
		})
	})

	// 2. 智能诊断结论横幅（含代理来源与国内外出口 IP）
	ui.DynamicOn(func() netSummaryBannerKey {
		m.probeRev.Track()
		rep := m.netReport
		sum := m.localizedReportSummary(rep)
		return netSummaryBannerKey{
			headline:    sum.Headline,
			advice:      sum.Advice,
			total:       sum.Total,
			reachable:   sum.Reachable,
			failed:      sum.Failed,
			pending:     sum.Pending,
			domIP:       rep.ExitIP.DomesticIP,
			glbIP:       rep.ExitIP.GlobalIP,
			glbLoc:      rep.ExitIP.GlobalLoc,
			privacyMask: m.privacyMask(),
			locale:      m.effectiveLocale(),
		}
	}, func(k netSummaryBannerKey) {
		if k.total == 0 {
			return
		}
		rep := m.netReport
		sum := m.localizedReportSummary(rep)
		bannerBg, bannerBorder, bannerFg := p.SuccessSoft, p.Success.Alpha(0.32), p.Success
		if sum.Pending > 0 && sum.Failed == 0 {
			bannerBg, bannerBorder, bannerFg = p.AccentSoft, p.AccentBorder, p.Accent
		} else if sum.Failed > 0 && sum.Reachable == 0 {
			bannerBg, bannerBorder, bannerFg = p.DangerSoft, p.Danger.Alpha(0.35), p.Danger
		} else if sum.Failed > 0 {
			bannerBg, bannerBorder, bannerFg = p.WarningSoft, p.Warning.Alpha(0.35), p.Warning
		}

		ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(9, 13), s.Gap(10), s.Radius(10), s.Background(bannerBg), s.BorderWidth(1), s.BorderColor(bannerBorder), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
			ui.Box().Style(uikit.SizeAttr(8, 8), s.Radius(99), s.Background(bannerFg), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(2)).Children(func() {
				ui.Text(sum.Headline).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
				ui.Text(sum.Advice).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
			})
			// 出口 IP 精简摘要
			if rep.ExitIP.DomesticIP != "" || rep.ExitIP.GlobalIP != "" {
				ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center)).Direction(ui.LeftToRight).Children(func() {
					if rep.ExitIP.DomesticIP != "" {
						dip := rep.ExitIP.DomesticIP
						if m.privacyMask() {
							dip = netcheck.MaskIPPrivacy(dip)
						}
						uikit.RenderBadge(p, p.Card, p.TextSecondary, i18n.Tf("t_network_exit_ip_domestic", i18n.Args{"ip": dip}))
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
						uikit.RenderBadge(p, p.Card, p.Cyan, lbl)
					}
				})
			}
		})
	})

	// 2. 分组与状态筛选栏
	ui.DynamicOn(func() netFilterBarKey {
		m.probeRev.Track()
		rep := m.netReport
		sum := m.localizedReportSummary(rep)
		key := netFilterBarKey{
			catFilter:    m.netCatFilter,
			statusFilter: m.netStatusFilter,
			resultsLen:   len(rep.Results),
			failed:       sum.Failed,
			reachable:    sum.Reachable,
			locale:       m.effectiveLocale(),
		}
		for i, cat := range m.orderedNetworkCategories() {
			group := sum.ByCategory[cat]
			key.groups[i] = [2]int{group.Reachable, group.Total}
		}
		return key
	}, func(k netFilterBarKey) {
		cats := m.orderedNetworkCategories()
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.NoShrink(true)).Children(func() {
			uikit.RenderToggleChip(p, "netc-all", i18n.Tf("t_network_filter_all_groups", i18n.Args{"count": k.resultsLen}), k.catFilter == "all", func() {
				m.netCatFilter = "all"
				m.probeRev.Bump()
			})

			for i, cat := range cats {
				catVal := cat
				counts := k.groups[i]
				lbl := networkCategoryLabel(catVal)
				if counts[1] > 0 {
					lbl = fmt.Sprintf("%s (%d/%d)", lbl, counts[0], counts[1])
				}
				uikit.RenderToggleChip(p, "netc-"+string(catVal), lbl, k.catFilter == string(catVal), func() {
					m.netCatFilter = string(catVal)
					m.probeRev.Bump()
				})
			}
			ui.Spacer()
			uikit.RenderToggleChip(p, "nets-all", i18n.T("t_network_filter_all_status"), k.statusFilter == "all", func() {
				m.netStatusFilter = "all"
				m.probeRev.Bump()
			})

			uikit.RenderToggleChip(p, "nets-fail", i18n.Tf("t_network_filter_fail_only", i18n.Args{"count": k.failed}), k.statusFilter == "fail", func() {
				m.netStatusFilter = "fail"
				m.probeRev.Bump()
			})

			uikit.RenderToggleChip(p, "nets-ok", i18n.Tf("t_network_filter_ok_only", i18n.Args{"count": k.reachable}), k.statusFilter == "ok", func() {
				m.netStatusFilter = "ok"
				m.probeRev.Bump()
			})
		})
	})

	// 列表仅绑定稳定目标 ID 切片；流式探测回包时行框架与按钮/图标零重建，仅局部刷新变化行的状态与耗时。
	resultIDs := ui.NewMemoFunc(func() []string {
		m.probeRev.Track()
		uikit.TrackQuery()
		q := ""
		if m.host != nil && m.host.ActiveModule() == host.ModuleNetwork {
			q = strings.ToLower(strings.TrimSpace(m.host.Query()))
		}
		ordered := m.filteredOrderedResults(m.netReport, q)
		ids := make([]string, len(ordered))
		for i, item := range ordered {
			ids[i] = item.Target.ID
		}
		return ids
	}, slices.Equal)
	ui.DynamicOn(func() netDiagListKey {
		m.probeRev.Track()
		return netDiagListKey{
			empty:       len(resultIDs.Get()) == 0,
			hasResults:  len(m.netReport.Results) > 0,
			privacyMask: m.privacyMask(),
			locale:      m.effectiveLocale(),
		}
	}, func(k netDiagListKey) {
		if k.empty {
			ui.Column().Style(s.Width(s.Fill), s.Padding(36, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
				ui.Icon(uikit.IconNetwork).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
				if !k.hasResults {
					ui.Text(i18n.T("t_network_empty_not_run")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
				} else {
					ui.Text(i18n.T("t_network_empty_no_match")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					uikit.RenderPillButton(p, "net-reset-f", uikit.IconRefresh, i18n.T("t_network_btn_show_all"), false, func() {
						m.netCatFilter = "all"
						m.netStatusFilter = "all"
						if m.host != nil {
							m.host.SetQuery("")
						}
						m.probeRev.Bump()
					})
				}
			})
			return
		}
		list := ui.List(resultIDs, func(id string) string { return id }, func(id string, row ui.ListRow) {
			row.Element().Selectable()
			if item, ok := m.probeResultByID(id); ok {
				m.renderNetworkResultRow(p, item)
			}
		})
		list.EstimatedRowHeight(66).Key("net-results").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(0, 2, 8, 0))
	})
}

func probeRowStatusColors(p uikit.Palette, item netcheck.ProbeResult) (s.Color, s.Color) {
	switch item.Status {
	case netcheck.StatusRunning:
		return p.AccentSoft, p.Accent
	case netcheck.StatusPending:
		return p.SurfaceSub, p.TextMuted
	case netcheck.StatusOK:
		if item.TotalMs > 1200 {
			return p.WarningSoft, p.Warning
		}
		return p.SuccessSoft, p.Success
	case netcheck.StatusAuthOK:
		return p.CyanSoft, p.Cyan
	case netcheck.StatusWarn:
		return p.WarningSoft, p.Warning
	default:
		return p.DangerSoft, p.Danger
	}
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

func (m *Module) renderNetworkResultRow(p uikit.Palette, initial netcheck.ProbeResult) {
	target := initial.Target
	targetID := target.ID
	catLabel := networkCategoryLabel(target.Category)
	curTarget := func() netcheck.ProbeTarget {
		if cur, ok := m.probeResultByID(targetID); ok {
			return cur.Target
		}
		return target
	}

	type rowTargetKey struct {
		name    string
		url     string
		privacy bool
		locale  string
	}
	type rowDynKey struct {
		status    netcheck.ProbeStatus
		reachable bool
		totalMs   int64
		dnsMs     int64
		tcpMs     int64
		tlsMs     int64
		ttfbMs    int64
		ip        string
		httpCode  int
		errKind   string
		errMsg    string
		desc      string
		privacy   bool
		locale    string
	}
	readRowDyn := func() (rowDynKey, netcheck.ProbeResult) {
		m.probeRev.Track()
		cur, ok := m.probeResultByID(targetID)
		if !ok {
			cur = initial
		}
		return rowDynKey{
			status:    cur.Status,
			reachable: cur.Reachable,
			totalMs:   cur.TotalMs,
			dnsMs:     cur.DNSms,
			tcpMs:     cur.TCPms,
			tlsMs:     cur.TLSms,
			ttfbMs:    cur.TTFBms,
			ip:        cur.ResolvedIP,
			httpCode:  cur.StatusCode,
			errKind:   cur.ErrorKind,
			errMsg:    cur.ErrorDetail,
			desc:      networkTargetDesc(cur.Target),
			privacy:   m.privacyMask(),
			locale:    m.effectiveLocale(),
		}, cur
	}

	row := ui.Row().Key("netr-"+targetID).Style(
		s.Width(s.Fill), s.Margin(0, 0, 6, 0), s.Padding(8, 12), s.Gap(10), s.Radius(9), s.Align(s.Center),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
	)
	row.Children(func() {
		ui.Box().Style(uikit.SizeAttr(7.5, 7.5), s.Radius(99), s.Background(func() s.Color {
			_, cur := readRowDyn()
			_, fg := probeRowStatusColors(p, cur)
			return fg
		}), s.NoShrink(true))
		m.renderNetTargetIcon(p, target, 24)

		// 名称与分组（支持同一主机切换自定义路径或隐私打码热更新）
		ui.Column().Style(s.Width(m.kvLabelWidth(152, 168)), s.NoShrink(true), s.Gap(1)).Children(func() {
			ui.Text(func() string {
				m.probeRev.Track()
				return m.displayTargetName(curTarget())
			}).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
			ui.Text(catLabel).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))
		})

		// 可点击 URL（严格遵守隐私掩码与最新目标 URL）+ 局部增量刷新状态详情/瀑布条
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.DynamicOn(func() rowTargetKey {
				m.probeRev.Track()
				tg := curTarget()
				return rowTargetKey{
					name:    m.displayTargetName(tg),
					url:     m.displayProbeURL(tg.URL),
					privacy: m.privacyMask(),
					locale:  m.effectiveLocale(),
				}
			}, func(tk rowTargetKey) {
				ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
					urlBtn := ui.ButtonBase().Key("netu-"+targetID).Style(
						s.Grow(1), s.MinWidth(0), s.Height(20), s.Padding(0, 3), s.Radius(4),
						s.Justify(s.Start), s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(p.AccentSoft)),
					).
						Label(i18n.Tf("t_network_row_open_url_a11y", i18n.Args{"name": tk.name, "url": tk.url}))
					urlBtn.Children(func() {
						ui.Text(tk.url).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Accent), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
						ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(9.5, 9.5), s.TextColor(p.Accent), s.NoShrink(true))
					})
					urlBtn.OnClick(uikit.Action(func() {
						tg := curTarget()
						m.openExternalURL(m.displayTargetName(tg), tg.URL)
					}))
					renderLazyCopyIconButton(p, "netucp-"+targetID, i18n.Tf("t_network_copy_link_label", i18n.Args{"name": tk.name}), func() string {
						return m.displayProbeURL(curTarget().URL)
					}, m.copyTextToClipboard)
				})
			})
			ui.DynamicOn(func() rowDynKey {
				k, _ := readRowDyn()
				return k
			}, func(k rowDynKey) {
				cur, ok := m.probeResultByID(targetID)
				if !ok {
					cur = initial
				}
				isPending := cur.Status == netcheck.StatusPending || cur.Status == netcheck.StatusRunning
				errDetail := m.displayProbeErrorDetail(cur)
				if cur.Status == netcheck.StatusRunning {
					ui.Text(i18n.T("t_network_row_probing_detail")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Accent), s.SingleLine(true))
				} else if !isPending && !cur.Reachable && errDetail != "" {
					ui.Text(errDetail).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger), s.SingleLine(true))
				} else if cur.TotalMs > 0 || cur.ResolvedIP != "" {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
						renderProbeTimingWaterfall(p, "wf-"+targetID, cur.DNSms, cur.TCPms, cur.TLSms, cur.TTFBms, cur.TotalMs)
						meta := fmt.Sprintf("DNS %dms · TCP %dms · TLS %dms", cur.DNSms, cur.TCPms, cur.TLSms)
						if cur.ResolvedIP != "" {
							ipDisp := cur.ResolvedIP
							if m.privacyMask() {
								ipDisp = netcheck.MaskIPPrivacy(ipDisp)
							}
							meta += " · IP " + ipDisp
						}
						ui.Text(meta).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
					})
				} else if k.desc != "" {
					ui.Text(k.desc).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
				}
			})
		})

		// 耗时与状态徽章（单行增量刷新）
		ui.DynamicOn(func() rowDynKey {
			k, _ := readRowDyn()
			return k
		}, func(_ rowDynKey) {
			cur, ok := m.probeResultByID(targetID)
			if !ok {
				cur = initial
			}
			statusBg, statusFg := probeRowStatusColors(p, cur)
			latText := fmt.Sprintf("%dms", cur.TotalMs)
			statusText := netcheck.LocalizedResultStatus(cur)
			if cur.Status == netcheck.StatusRunning {
				latText = "..."
			} else if cur.Status == netcheck.StatusPending {
				latText = "--"
			} else if !cur.Reachable {
				latText = "FAIL"
			}
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
					uikit.RenderBadge(p, statusBg, statusFg, latText)
				})
				uikit.RenderBadge(p, p.SurfaceSub, statusFg, statusText)
			})
		})

		// 跨工具一键钻取联动与单点重测（点击时动态读取当前最新目标，杜绝同主机不同路径捕获旧闭包）
		ui.Row().Style(s.Gap(4), s.NoShrink(true), s.Align(s.Center)).Children(func() {
			uikit.RenderPillButton(p, "net-tr-"+targetID, uikit.IconTunnel, i18n.T("t_netmap_action_trace"), false, func() {
				m.JumpToTraceTarget(curTarget().URL)
			})

			uikit.RenderPillButton(p, "net-dns-"+targetID, nil, i18n.T("t_netmap_action_dns"), false, func() {
				m.JumpToDNSCompare(curTarget().URL)
			})

			uikit.RenderPillButton(p, "net-tls-"+targetID, nil, i18n.T("t_netmap_action_tls"), false, func() {
				m.JumpToTLSInspect(curTarget().URL)
			})

			uikit.RenderPillButton(p, "net-re-"+targetID, uikit.IconRefresh, i18n.T("t_network_btn_retest_short"), false, func() {
				m.ProbeSingleNetworkTargetAsync(curTarget())
			})
		})
	})
}

// renderNetworkCustomProbeBar 渲染连通性诊断顶部自定义域名/URL 即时单点测速输入栏与分层耗时结果卡
func (m *Module) renderNetworkCustomProbeBar(p uikit.Palette) {

	ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(7), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {

				ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Accent), s.NoShrink(true))

				ui.Text(i18n.T("t_network_custom_probe_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
			})

			box := ui.Row().Style(s.Grow(1), s.MinWidth(220), s.Height(29), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				urlSig := bindSyncedStringOn(&m.probeRev, &m.netCustomURL)
				ui.TextInputBase(urlSig).
					Placeholder(i18n.T("t_network_custom_probe_placeholder")).
					Password(func() bool {
						m.probeRev.Track()
						return m.privacyMask() && isPrivateProbeURL(urlSig.Get())
					}).
					OnSubmit(uikit.Action(func() {
						m.ProbeCustomURLAsync(m.netCustomURL)
					})).
					Key("net-custom-url").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_network_custom_probe_title"))
			})
			ui.DynamicOn(func() struct {
				running bool
				hasRes  bool
				locale  string
			} {
				m.probeRev.Track()
				return struct {
					running bool
					hasRes  bool
					locale  string
				}{running: m.netCustomRunning, hasRes: m.netCustomResult != nil, locale: m.effectiveLocale()}
			}, func(k struct {
				running bool
				hasRes  bool
				locale  string
			}) {
				probeLbl := i18n.T("t_network_custom_probe_btn")
				if k.running {
					probeLbl = i18n.T("t_network_custom_probing")
				}
				uikit.RenderPrimaryAction(p, "net-custom-probe-go", uikit.IconBolt, probeLbl, func() {
					m.ProbeCustomURLAsync(m.netCustomURL)
				})

				if k.hasRes {
					uikit.RenderPillButton(p, "net-custom-clear", uikit.IconClose, i18n.T("t_common_clear"), false, func() {
						m.netCustomResult = nil
						m.probeRev.Bump()
					})
				}
			})
		})

		ui.DynamicOn(func() netCustomProbeResKey {
			m.probeRev.Track()
			k := netCustomProbeResKey{
				running:     m.netCustomRunning,
				privacyMask: m.privacyMask(),
				locale:      m.effectiveLocale(),
			}
			if k.running {
				k.url = m.displayProbeURL(strings.TrimSpace(m.netCustomURL))
			}
			if res := m.netCustomResult; res != nil {
				k.hasRes = true
				k.resReachable = res.Reachable
				k.resTarget = m.displayProbeURL(firstNonEmpty(res.Target.URL, res.Target.Name))
				k.resStatus = res.Status
				k.resTotalMs = res.TotalMs
				k.resErr = m.displayProbeErrorDetail(*res)
				k.resChecked = res.CheckedAt.UnixNano()
			}
			return k
		}, func(k netCustomProbeResKey) {
			if k.running {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.AccentSoft), s.Align(s.Center)).Children(func() {
					ui.Box().Style(uikit.SizeAttr(6.5, 6.5), s.Radius(99), s.Background(p.Accent), s.NoShrink(true))
					ui.Text(i18n.Tf("t_network_custom_probing_target", i18n.Args{"target": k.url})).
						Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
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

				ui.Column().Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(5), s.Radius(8), s.Background(bg), s.BorderWidth(1), s.BorderColor(fg.Alpha(0.32))).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
						ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(99), s.Background(fg), s.NoShrink(true))
						ui.Text(k.resTarget).
							Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
						uikit.RenderBadge(p, p.Card, fg, netcheck.LocalizedResultStatus(*res))
						latText := fmt.Sprintf("%dms", res.TotalMs)
						if !res.Reachable {
							latText = "FAIL"
						}
						ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
							uikit.RenderBadge(p, p.Card, fg, latText)
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
						uikit.RenderTinyTag(p, p.Card, p.TextSecondary, fmt.Sprintf("DNS %dms", res.DNSms))
						uikit.RenderTinyTag(p, p.Card, p.TextSecondary, fmt.Sprintf("TCP %dms", res.TCPms))
						uikit.RenderTinyTag(p, p.Card, p.TextSecondary, fmt.Sprintf("TLS %dms", res.TLSms))
						uikit.RenderTinyTag(p, p.Card, p.TextSecondary, fmt.Sprintf("TTFB %dms", res.TTFBms))
						uikit.RenderTinyTag(p, p.Card, p.Accent, fmt.Sprintf("Total %dms", res.TotalMs))
						if res.ResolvedIP != "" {
							ipDisp := res.ResolvedIP
							if m.privacyMask() {
								ipDisp = netcheck.MaskIPPrivacy(ipDisp)
							}
							uikit.RenderTinyTag(p, p.Card, p.TextMuted, "IP "+ipDisp)
						}
						if res.ViaProxy != "" {
							uikit.RenderTinyTag(p, p.Card, p.Cyan, "Proxy "+m.maskEndpoint(redactProxyForDisplay(res.ViaProxy)))
						}
						ui.Spacer()
						if isUsableTargetIP(*res) {
							resolvedIP := res.ResolvedIP
							uikit.RenderPillButton(p, "net-custom-ipaudit", uikit.IconShield, i18n.T("t_netip_action_audit_ip"), false, func() {
								m.JumpToIPAudit(resolvedIP)
							})
						}
						uikit.RenderPillButton(p, "net-custom-trace", uikit.IconTunnel, i18n.T("t_netmap_action_trace"), false, func() {
							m.JumpToTraceTarget(firstNonEmpty(res.Target.URL, m.netCustomURL))
						})
					})
					if !res.Reachable {
						if errDetail := m.displayProbeErrorDetail(*res); errDetail != "" {
							ui.Text(errDetail).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger))
						}
					}
				})
			}
		})
	})
}

// renderProbeTimingWaterfall 渲染原生 GPU 彩色分段耗时瀑布条（DNS 天蓝 / TCP 靛蓝 / TLS 紫 / TTFB 翠绿）
func renderProbeTimingWaterfall(p uikit.Palette, key string, dnsMs, tcpMs, tlsMs, ttfbMs, totalMs int64) {

	ui.Box().Key(key).Style(s.Width(84), s.Height(7), s.Radius(99), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip), s.NoShrink(true)).
		Draw(func(pt *ui.Painter, r ui.Rect) {
			if r.W <= 2 || r.H <= 2 {
				return
			}
			waitMs := ttfbMs - dnsMs - tcpMs - tlsMs
			if waitMs < 0 {
				waitMs = totalMs - dnsMs - tcpMs - tlsMs
			}
			if waitMs < 0 {
				waitMs = 0
			}
			sum := dnsMs + tcpMs + tlsMs + waitMs
			if sum <= 0 {
				sum = max(int64(1), totalMs)
				waitMs = sum
			}
			segs := []struct {
				ms  int64
				col s.Color
			}{
				{dnsMs, s.Hex("#0EA5E9")},  // DNS Sky
				{tcpMs, s.Hex("#6366F1")},  // TCP Indigo
				{tlsMs, s.Hex("#A855F7")},  // TLS Purple
				{waitMs, s.Hex("#10B981")}, // TTFB / Server Emerald
			}
			curX := r.X
			endX := r.X + r.W
			for _, seg := range segs {
				if seg.ms <= 0 || curX >= endX {
					continue
				}
				w := r.W * float32(seg.ms) / float32(sum)
				if w < 2.5 {
					w = 2.5
				}
				if curX+w > endX {
					w = endX - curX
				}
				pt.Fill(ui.Rect{X: curX, Y: r.Y, W: w, H: r.H}, seg.col, 0)
				curX += w
			}
		})
}

// renderNetworkExitAuditCard 渲染「网络出口画像、双栈协议栈、DNS 泄漏与 5 大 AI 服务地区可用性体检卡」
func (m *Module) renderNetworkExitAuditCard(p uikit.Palette) {
	ms := m.ensureRouteMapUI()
	aud := ms.ExitAudit

	ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(7, 11), s.Gap(7), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.NoShrink(true)).Children(func() {
		// 标题栏 + 双栈/隐私快速徽章 + 刷新/展开操作
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Cyan), s.NoShrink(true))

			ui.Text(i18n.T("t_netexit_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.NoShrink(true))

			// 协议栈与隐私快捷状态徽章
			if ms.ExitAuditLoaded {
				if aud.IPv4Ready {
					uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, "IPv4")
				}
				if aud.IPv6Ready {
					uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "IPv6")
				} else {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_netexit_ipv6_off"))
				}
				if aud.HTTP2Supported {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, "HTTP/2")
				}
				if aud.TLSVersion != "" {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, aud.TLSVersion)
				}
				if aud.TUNDetected {
					tunLbl := "TUN"
					if aud.TUNName != "" {
						tunLbl = "TUN · " + uikit.TruncateText(aud.TUNName, 12)
					}
					uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, tunLbl)
				}
				if aud.FakeIPDetected {
					uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, "Fake-IP")
				}
				switch aud.DNSLeakStatus {
				case "safe":
					uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_netexit_dns_safe"))
				case "possible_leak":
					uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_netexit_dns_leak"))
				case "unverified":
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_netexit_dns_unverified"))
				case "direct":
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_netexit_dns_direct"))
				}
				if aud.CNSendStatus != "" {
					cnBg, cnFg := cnSendStatusColors(p, aud.CNSendStatus)
					cnLbl := localizedCNSendStatus(aud.CNSendStatus)
					if aud.YouTubeRegionCode != "" {
						cnLbl += " · YouTube " + aud.YouTubeRegionCode
					}
					if aud.GoogleRegionCode != "" {
						cnLbl += " · Google " + aud.GoogleRegionCode
					}
					uikit.RenderTinyTag(p, cnBg, cnFg, cnLbl)
				}
				if aud.ExitSplit {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_netip_badge_exit_split"))
				}
				if aud.GoogleCaptcha {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_netip_badge_captcha"))
				}
			}

			ui.Spacer()

			uikit.RenderPillButton(p, "net-exit-ip-audit", uikit.IconShield, i18n.T("t_netip_btn_open_batch"), false, m.openExitIPAudit)

			uikit.RenderPillButton(p, "net-exit-open-map", uikit.IconGlobe, i18n.T("t_netexit_btn_open_map"), false, func() {
				m.setRouteMapMode(mapModeTopology)
				m.setActiveTab(netTabMap)
			})

			refLbl := i18n.T("t_netexit_btn_refresh")
			if ms.ExitAuditRunning {
				refLbl = i18n.T("t_netexit_btn_checking")
			}
			uikit.RenderPillButton(p, "net-exit-refresh", uikit.IconRefresh, refLbl, false, func() {
				if !ms.ExitAuditRunning {
					m.RefreshExitAuditAsync()
				}
			})

			togLbl := i18n.T("t_netexit_btn_collapse")
			if !ms.ExitAuditExpanded {
				togLbl = i18n.T("t_netexit_btn_expand")
			}
			uikit.RenderPillButton(p, "net-exit-toggle", nil, togLbl, false, func() {
				ms.ExitAuditExpanded = !ms.ExitAuditExpanded
				m.mapRev.Bump()
				m.probeRev.Bump()
			})

		})

		if !ms.ExitAuditExpanded {
			return
		}

		if ms.ExitAuditRunning && !ms.ExitAuditLoaded {

			ui.Text(i18n.T("t_netexit_loading")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Accent))
			return
		}

		// 国内外双出口画像双栏卡
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
			m.renderExitGeoSubCard(p, i18n.T("t_netexit_domestic_label"), aud.DomesticExit, "", nil, "", false, p.Accent)
			m.renderExitGeoSubCard(p, i18n.T("t_netexit_global_label"), aud.GlobalExit, aud.GlobalColo, aud.GlobalGeoSources, aud.GlobalExit.CountryCode, aud.CNSendStatus == netcheck.CNSendNativeCN, p.Cyan)
		})

		if len(aud.AIServices) > 0 {

			ui.Text(i18n.T("t_netexit_ai_unlock_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				for _, svc := range aud.AIServices {
					renderAIServiceAudit(p, svc)
				}
			})
		}
	})
}

func renderAIServiceAudit(p uikit.Palette, svc netcheck.AIServiceAccess) {
	bg, fg, connection := p.DangerSoft, p.Danger, i18n.T("t_netexit_ai_status_fail")
	switch svc.Status {
	case "reachable":
		bg, fg, connection = p.SuccessSoft, p.Success, i18n.T("t_netexit_ai_status_reachable")
	case "blocked":
		connection = i18n.T("t_netexit_ai_status_blocked")
	case "rate_limited":
		bg, fg, connection = p.WarningSoft, p.Warning, i18n.T("t_netexit_ai_status_rate_limited")
	}
	regionBg, regionFg, region := p.SurfaceSub, p.TextMuted, i18n.T("t_netexit_ai_region_unverified")
	if svc.RegionStatus == "blocked" {
		regionBg, regionFg, region = p.WarningSoft, p.Warning, i18n.T("t_netexit_ai_status_region")
	}

	ui.Column().Style(s.Grow(1), s.MinWidth(160), s.Padding(7, 9), s.Gap(5), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {

			ui.Text(svc.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
			if svc.StatusCode > 0 {

				ui.Textf("HTTP %d", svc.StatusCode).Style(s.FontSize(p.FS(9.5)), s.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {

			ui.Text(i18n.T("t_netexit_ai_connectivity")).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextSecondary))
			uikit.RenderTinyTag(p, bg, fg, connection)
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {

			ui.Text(i18n.T("t_netexit_ai_region_check")).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextSecondary))
			uikit.RenderTinyTag(p, regionBg, regionFg, region)
		})
	})
}

func (m *Module) renderExitGeoSubCard(p uikit.Palette, title string, geo netcheck.GeoPoint, colo string, sources []netcheck.GeoSourceVerdict, consensusCC string, isNativeCN bool, accent s.Color) {
	ipDisp := "--"
	if geo.IP != "" {
		ipDisp = geo.IP
		if m.privacyMask() {
			ipDisp = netcheck.MaskIPPrivacy(ipDisp)
		}
	}

	ui.Column().Style(s.Grow(1), s.MinWidth(250), s.Padding(7, 10), s.Gap(4), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

			ui.Text(title).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))

			ui.Text(ipDisp).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(accent), s.SingleLine(true)).Direction(ui.LeftToRight)
			if colo != "" {
				uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "Edge "+colo)
			}
			if geo.NetworkType != "" {
				uikit.RenderTinyTag(p, p.Card, p.TextMuted, localizedNetworkTypeLabel(geo.NetworkType))
			}
		})
		metaParts := make([]string, 0, 3)
		if loc := geo.ShortLocation(); loc != "" {
			metaParts = append(metaParts, loc)
		}
		if geo.ASN != "" {
			metaParts = append(metaParts, geo.ASN)
		}
		if org := firstNonEmpty(geo.RouteTag, geo.Org, geo.ISP); org != "" {
			metaParts = append(metaParts, uikit.TruncateText(org, 34))
		}
		metaLine := i18n.T("t_netexit_unknown_geo")
		if len(metaParts) > 0 {
			metaLine = strings.Join(metaParts, " · ")
		}

		ui.Text(metaLine).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
		if len(sources) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
				for _, src := range sources {
					renderGeoSourceChip(p, src, consensusCC, isNativeCN)
				}
			})
		}
	})
}

func localizedNetworkTypeLabel(netType string) string {
	switch netType {
	case "residential":
		return i18n.T("t_netexit_type_residential")
	case "datacenter":
		return i18n.T("t_netexit_type_datacenter")
	case "cdn":
		return i18n.T("t_netexit_type_cdn")
	case "backbone":
		return i18n.T("t_netexit_type_backbone")
	case "proxy":
		return i18n.T("t_netexit_type_proxy")
	default:
		return i18n.T("t_netexit_type_local")
	}
}
