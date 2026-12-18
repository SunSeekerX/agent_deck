package ui

import (
	"fmt"
	"net"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/network"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mapSelectedNodeKey struct {
	mode        string
	selectedID  string
	sceneRev    uint64
	reportRev   uint64
	privacyMask bool
	locale      string
}

type mapDetailCardKey struct {
	mode           string
	selectedID     string
	sceneRev       uint64
	reportRev      uint64
	topoFilter     string
	topoGeoLen     int
	liveFilter     string
	liveErr        string
	liveConnsLen   int
	liveGroupsLen  int
	liveGeoLen     int
	liveLastNs     int64
	traceTarget    string
	traceRunning   bool
	traceRounds    int
	traceHopsLen   int
	traceUpdatedNs int64
	traceErr       string
	privacyMask    bool
	locale         string
}

// renderRouteMapTab 渲染「链路地图」独立子页签（三模式切换 + 原生 GPU 世界地图 + 下方实时明细工作区）
func (m *Module) renderRouteMapTab(p uikit.Palette) {
	ms := m.ensureRouteMapUI()
	ms.lastThemeDark = p.Dark
	m.EnsureExitAuditLoaded(false)
	switch ms.Mode {
	case mapModeTopology:
		m.EnsureTopoGeoEnriched(false)
	case mapModeConnections:
		if !ms.LiveLoaded && !ms.LiveScanning {
			m.RefreshLiveConnectionsAsync(false)
		}
	}

	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Width(s.Fill), s.Gap(10), s.Padding(0, 2, 16, 0)).Children(func() {
			// 1. 顶部模式切换与当前模式专属控制条
			m.renderRouteMapControlCard(p, ms)

			// 2. 全宽原生 GPU 全球矢量/点阵链路地图画布（稳定挂载不随常规状态刷新重建）
			m.renderGeoMapCanvas(p, ms, 378)

			// 3. 选中节点快捷钻取条（仅选中节点或场景修订变化时重建）
			ui.DynamicOn(func() mapSelectedNodeKey {
				m.mapRev.Track()
				m.probeRev.Track()
				return mapSelectedNodeKey{
					mode:        ms.Mode,
					selectedID:  ms.SelectedNodeID,
					sceneRev:    ms.sceneDataRev.Value(),
					reportRev:   m.netReportRev.Value(),
					privacyMask: m.privacyMask(),
					locale:      m.effectiveLocale(),
				}
			}, func(k mapSelectedNodeKey) {
				if k.selectedID == "" {
					return
				}
				ms.lastThemeDark = p.Dark
				scene := m.buildGeoMapScene()
				for _, nd := range scene.Nodes {
					if nd.ID == k.selectedID {
						m.renderMapSelectedNodeBar(p, ms, nd)
						break
					}
				}
			})

			// 4. 模式对应的结构化明细面板（MTR 逐跳表 / 连通性全景节点 / 本机实时进程外连）
			ui.DynamicOn(func() mapDetailCardKey {
				m.mapRev.Track()
				m.probeRev.Track()
				return mapDetailCardKey{
					mode:           ms.Mode,
					selectedID:     ms.SelectedNodeID,
					sceneRev:       ms.sceneDataRev.Value(),
					reportRev:      m.netReportRev.Value(),
					topoFilter:     ms.TopoCatFilter,
					topoGeoLen:     len(ms.TopoGeoMap),
					liveFilter:     ms.LiveProcFilter,
					liveErr:        ms.LiveErr,
					liveConnsLen:   len(ms.LiveConns),
					liveGroupsLen:  len(ms.LiveGroups),
					liveGeoLen:     len(ms.LiveGeoMap),
					liveLastNs:     ms.LiveLastAt.UnixNano(),
					traceTarget:    ms.TraceSession.TargetHost,
					traceRunning:   ms.TraceRunning,
					traceRounds:    ms.TraceSession.Rounds,
					traceHopsLen:   len(ms.TraceSession.Hops),
					traceUpdatedNs: ms.TraceSession.UpdatedAt.UnixNano(),
					traceErr:       ms.TraceSession.Error,
					privacyMask:    m.privacyMask(),
					locale:         m.effectiveLocale(),
				}
			}, func(k mapDetailCardKey) {
				switch k.mode {
				case mapModeTopology:
					m.renderMapTopologyDetailCard(p, ms)
				case mapModeConnections:
					m.renderMapConnectionsDetailCard(p, ms)
				default:
					m.renderMapTraceDetailCard(p, ms)
				}
			})
		})
	})
}

func (m *Module) renderRouteMapControlCard(p uikit.Palette, ms *routeMapState) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		// 模式切换行（外框与标题稳定挂载一次）
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Cyan), s.NoShrink(true))
			ui.Text(i18n.T("t_netmap_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.NoShrink(true))
			ui.Box().Style(s.Width(1), s.Height(16), s.Background(p.Divider), s.NoShrink(true))

			ui.DynamicOn(func() struct {
				mode       string
				liveLoaded bool
				liveCnt    int
				locale     string
			} {
				m.mapRev.Track()
				return struct {
					mode       string
					liveLoaded bool
					liveCnt    int
					locale     string
				}{
					mode:       ms.Mode,
					liveLoaded: ms.LiveLoaded,
					liveCnt:    len(ms.LiveConns),
					locale:     m.effectiveLocale(),
				}
			}, func(k struct {
				mode       string
				liveLoaded bool
				liveCnt    int
				locale     string
			}) {
				uikit.RenderPillButton(p, "nm-mode-trace", uikit.IconTunnel, i18n.T("t_netmap_mode_trace"), k.mode == mapModeTrace, func() {
					m.setRouteMapMode(mapModeTrace)
				})

				uikit.RenderPillButton(p, "nm-mode-topo", uikit.IconNetwork, i18n.T("t_netmap_mode_topology"), k.mode == mapModeTopology, func() {
					m.setRouteMapMode(mapModeTopology)
					m.EnsureChecked()
					m.EnsureTopoGeoEnriched(false)
				})

				connLbl := i18n.T("t_netmap_mode_connections")
				if k.liveLoaded && k.liveCnt > 0 {
					connLbl = i18n.Tf("t_netmap_mode_connections_count", i18n.Args{"count": k.liveCnt})
				}
				uikit.RenderPillButton(p, "nm-mode-conns", uikit.IconBroadcast, connLbl, k.mode == mapModeConnections, func() {
					m.setRouteMapMode(mapModeConnections)
					m.RefreshLiveConnectionsAsync(false)
				})
			})

			ui.Spacer()

			ui.Show(func() bool {
				m.mapRev.Track()
				return ms.ExitAudit.GlobalExit.IP != ""
			}, func() {
				ui.Row().Direction(ui.LeftToRight).Style(s.Padding(2, 6), s.Radius(5), s.Background(p.CyanSoft), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						m.mapRev.Track()
						ipDisp := ms.ExitAudit.GlobalExit.IP
						if m.privacyMask() {
							ipDisp = netcheck.MaskIPPrivacy(ipDisp)
						}
						loc := firstNonEmpty(ms.ExitAudit.GlobalExit.ShortLocation(), ms.ExitAudit.GlobalColo)
						tag := ipDisp
						if loc != "" {
							tag = ipDisp + " · " + loc
						}
						return i18n.Tf("t_netmap_exit_badge", i18n.Args{"exit": tag})
					}).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Cyan), s.SingleLine(true))
				})
			})
		})

		// 当前模式专属控制行（仅在模式切换时重建，保证追踪输入框输入不掉焦点）
		ui.DynamicOn(func() string {
			m.mapRev.Track()
			return ms.Mode
		}, func(mode string) {
			switch mode {
			case mapModeTrace:
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
					box := ui.Row().Style(s.Grow(1), s.MinWidth(210), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
					box.Children(func() {
						targetSig := bindSyncedStringOn(&m.mapRev, &ms.TraceTarget, func(_ string) {
							m.mapRev.Bump()
						})
						ui.TextInputBase(targetSig).
							Placeholder(i18n.T("t_netmap_trace_placeholder")).
							OnSubmit(uikit.Action(func() {
								if !ms.TraceRunning {
									m.StartRouteTraceAsync(ms.TraceTarget, ms.TraceContinuous)
								} else {
									uikit.MarkScopedUpdate()
								}
							})).
							Key("nm-trace-input").
							Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
							Label(i18n.T("t_netmap_mode_trace"))
					})

					ui.DynamicOn(func() struct {
						running bool
						hasHops bool
						locale  string
					} {
						m.mapRev.Track()
						return struct {
							running bool
							hasHops bool
							locale  string
						}{
							running: ms.TraceRunning,
							hasHops: len(ms.TraceSession.Hops) > 0,
							locale:  m.effectiveLocale(),
						}
					}, func(k struct {
						running bool
						hasHops bool
						locale  string
					}) {
						if k.running {
							uikit.RenderDangerAction(p, "nm-trace-stop", uikit.IconStop, i18n.T("t_netmap_btn_stop_trace"), func() {
								m.StopRouteTrace()
							})
						} else {
							uikit.RenderPrimaryAction(p, "nm-trace-go", uikit.IconPlay, i18n.T("t_netmap_btn_trace"), func() {
								m.StartRouteTraceAsync(ms.TraceTarget, false)
							})

							uikit.RenderPillButton(p, "nm-mtr-go", uikit.IconMonitor, i18n.T("t_netmap_btn_mtr"), false, func() {
								m.StartRouteTraceAsync(ms.TraceTarget, true)
							})
						}
						if k.hasHops {
							uikit.RenderPillButton(p, "nm-trace-copy", uikit.IconCopy, i18n.T("t_netmap_btn_copy_trace"), false, func() {
								m.copyTextToClipboard(i18n.T("t_netmap_mode_trace"), m.maskReportText(netcheck.FormatRouteTraceReport(ms.TraceSession)))
							})
						}
					})
				})

				// 常用目标一键追踪芯片
				ui.DynamicOn(func() struct {
					target string
					locale string
				} {
					m.mapRev.Track()
					return struct {
						target string
						locale string
					}{target: strings.ToLower(strings.TrimSpace(ms.TraceTarget)), locale: m.effectiveLocale()}
				}, func(k struct {
					target string
					locale string
				}) {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
						for _, pr := range netcheck.BuiltinTracePresets {
							prItem := pr
							active := strings.EqualFold(k.target, prItem.Target)
							uikit.RenderToggleChip(p, "nm-pr-"+prItem.ID, prItem.Label, active, func() {
								ms.TraceTarget = prItem.Target
								m.StartRouteTraceAsync(prItem.Target, false)
							})
						}
					})
				})

			case mapModeTopology:
				ui.DynamicOn(func() struct {
					filter    string
					enriching bool
					locale    string
				} {
					m.mapRev.Track()
					return struct {
						filter    string
						enriching bool
						locale    string
					}{filter: ms.TopoCatFilter, enriching: ms.TopoEnriching, locale: m.effectiveLocale()}
				}, func(k struct {
					filter    string
					enriching bool
					locale    string
				}) {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						uikit.RenderToggleChip(p, "nm-tc-all", i18n.T("t_netmap_filter_all"), k.filter == "all", func() {
							ms.TopoCatFilter = "all"
							m.mapRev.Bump()
						})

						for _, cat := range m.orderedNetworkCategories() {
							catVal := cat
							uikit.RenderToggleChip(p, "nm-tc-"+string(catVal), networkCategoryLabel(catVal), k.filter == string(catVal), func() {
								ms.TopoCatFilter = string(catVal)
								m.mapRev.Bump()
							})
						}
						ui.Spacer()
						if k.enriching {
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_netmap_geo_enriching"))
						}
						uikit.RenderPillButton(p, "nm-topo-refresh", uikit.IconRefresh, i18n.T("t_netmap_btn_refresh_topo"), false, func() {
							m.RunNetworkCheckAsync(false, true)
							m.EnsureTopoGeoEnriched(true)
						})
					})
				})

			case mapModeConnections:
				ui.DynamicOn(func() struct {
					filter      string
					autoRefresh bool
					scanning    bool
					locale      string
				} {
					m.mapRev.Track()
					return struct {
						filter      string
						autoRefresh bool
						scanning    bool
						locale      string
					}{
						filter:      ms.LiveProcFilter,
						autoRefresh: ms.LiveAutoRefresh,
						scanning:    ms.LiveScanning,
						locale:      m.effectiveLocale(),
					}
				}, func(k struct {
					filter      string
					autoRefresh bool
					scanning    bool
					locale      string
				}) {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						filters := []struct {
							id    string
							label string
						}{
							{"all", i18n.T("t_netmap_filter_all")},
							{"ai_agent", i18n.T("t_netmap_conn_cat_ai")},
							{"proxy", i18n.T("t_netmap_conn_cat_proxy")},
							{"node", "Node.js"},
							{"browser", i18n.T("t_netmap_conn_cat_browser")},
						}
						for _, f := range filters {
							fItem := f
							uikit.RenderToggleChip(p, "nm-cf-"+fItem.id, fItem.label, k.filter == fItem.id, func() {
								ms.LiveProcFilter = fItem.id
								m.mapRev.Bump()
							})
						}
						ui.Spacer()
						uikit.RenderToggleChip(p, "nm-live-auto", i18n.T("t_netmap_conn_auto_refresh"), k.autoRefresh, func() {
							ms.LiveAutoRefresh = !ms.LiveAutoRefresh
							m.syncTickNeedFlags()
							m.mapRev.Bump()
						})

						refLbl := i18n.T("t_sysnet_btn_refresh")
						if k.scanning {
							refLbl = i18n.T("t_sysnet_btn_scanning")
						}
						uikit.RenderPrimaryAction(p, "nm-live-refresh", uikit.IconRefresh, refLbl, func() {
							if !ms.LiveScanning {
								m.RefreshLiveConnectionsAsync(true)
							} else {
								uikit.MarkScopedUpdate()
							}
						})
					})
				})
			}
		})
	})
}

func (m *Module) renderMapSelectedNodeBar(p uikit.Palette, ms *routeMapState, nd geoMapNode) {
	privacy := m.privacyMask()
	ipDisp := nd.IP
	if privacy && ipDisp != "" {
		ipDisp = netcheck.MaskIPPrivacy(ipDisp)
	}
	labelDisp := maskTextIfIP(nd.Label, privacy)

	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(10), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Align(s.Center), s.Wrap(true)).Children(func() {

		ui.Box().Style(uikit.SizeAttr(8, 8), s.Radius(99), s.Background(geoStatusColor(p, nd.Status)), s.NoShrink(true))

		ui.Text(labelDisp).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
		if ipDisp != "" {
			ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
				uikit.RenderTinyTag(p, p.Card, p.TextSecondary, ipDisp)
			})
		}
		if nd.Location != "" {
			uikit.RenderTinyTag(p, p.Card, p.TextSecondary, nd.Location)
		}
		if nd.ASN != "" {
			ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
				uikit.RenderTinyTag(p, p.Card, p.Accent, nd.ASN)
			})
		}
		if nd.RouteTag != "" {
			uikit.RenderTinyTag(p, p.Card, p.Cyan, nd.RouteTag)
		}
		if nd.LatencyMs > 0 {
			ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
				uikit.RenderTinyTag(p, p.Card, p.Success, fmt.Sprintf("%.1f ms", nd.LatencyMs))
			})
		}
		ui.Spacer()
		if nd.TraceTarget != "" && ms.Mode != mapModeTrace {
			uikit.RenderPillButton(p, "nm-sel-trace", uikit.IconTunnel, i18n.T("t_netmap_action_trace"), false, func() {
				m.JumpToTraceTarget(nd.TraceTarget)
			})

		}
		if nd.TraceTarget != "" {
			uikit.RenderPillButton(p, "nm-sel-dns", uikit.IconGlobe, i18n.T("t_netmap_action_dns"), false, func() {
				m.JumpToDNSCompare(nd.TraceTarget)
			})

		}
		uikit.RenderPillButton(p, "nm-sel-clear", uikit.IconClose, i18n.T("t_common_clear"), false, func() {
			ms.SelectedNodeID = ""
			m.mapRev.Bump()
		})

	})
}

func (m *Module) renderMapTraceDetailCard(p uikit.Palette, ms *routeMapState) {
	sess := ms.TraceSession

	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		// 标题与会话汇总条
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconTunnel).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Accent), s.NoShrink(true))

			ui.Text(i18n.T("t_netmap_hops_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

			if sess.TargetHost != "" {
				privacy := m.privacyMask()
				hostDisp := maskTextIfIP(sess.TargetHost, privacy)
				ipDisp := sess.TargetIP
				if privacy && ipDisp != "" {
					ipDisp = netcheck.MaskIPPrivacy(ipDisp)
				}
				sameHostIP := ipDisp == hostDisp
				if !sameHostIP && sess.TargetIP != "" {
					if hOnly, _, err := net.SplitHostPort(sess.TargetHost); err == nil && strings.Trim(hOnly, "[]") == sess.TargetIP {
						sameHostIP = true
					}
				}
				tgt := hostDisp
				if ipDisp != "" && !sameHostIP {
					tgt += " (" + ipDisp + ")"
				}
				ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, tgt)
				})
			}
			if sess.PrimaryRoute != "" {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, sess.PrimaryRoute)
			}
			if len(sess.Hops) > 0 {
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_netmap_hops_summary", i18n.Args{
					"hops":   len(sess.Hops),
					"rounds": sess.Rounds,
				}))
			}
			if ms.TraceRunning {
				lbl := i18n.T("t_netmap_status_tracing")
				if ms.TraceContinuous {
					lbl = i18n.T("t_netmap_status_mtr_live")
				}
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, lbl)
			} else if sess.Reached {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_netmap_status_reached"))
			}
		})

		if sess.Error != "" {

			ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(7), s.Radius(8), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {

				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))

				ui.Text(sess.Error).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
			})
		}

		if len(sess.Hops) == 0 {
			ui.Row().Style(s.Width(s.Fill), s.Padding(16, 12), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {

				ui.Text(i18n.T("t_netmap_trace_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
			})
			return
		}

		// 计算最大 RTT 用于行内延迟火花条比例
		maxRTT := 40.0
		for _, h := range sess.Hops {
			if h.WorstMs > maxRTT {
				maxRTT = h.WorstMs
			}
		}

		// 逐跳 MTR 明细表
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {

			for _, hop := range sess.Hops {
				hCopy := hop
				nodeID := fmt.Sprintf("hop-%d", hCopy.TTL)
				sel := ms.SelectedNodeID == nodeID
				bg, borderCol := p.SurfaceSub, p.Border
				var hoverAttr s.Attr
				if sel {
					bg, borderCol = p.CardSelected, p.BorderAccent
				} else {
					hoverAttr = s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong))
				}
				row := ui.Row().Key("nm-hop-"+nodeID).Style(
					s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol), hoverAttr,
				)
				row.Children(func() {
					// 跳数序号
					ttlBg, ttlFg := p.Card, p.TextSecondary
					if hCopy.IsTarget {
						ttlBg, ttlFg = p.SuccessSoft, p.Success
					} else if hCopy.IsProxyHop {
						ttlBg, ttlFg = p.PurpleSoft, p.Purple
					} else if hCopy.LossPct >= 50 {
						ttlBg, ttlFg = p.DangerSoft, p.Danger
					}

					ui.Box().Style(s.Width(34), s.Height(22), s.Radius(6), s.Background(ttlBg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {

						ui.Textf("#%d", hCopy.TTL).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(ttlFg), s.SingleLine(true))
					})

					// IP 与 rDNS
					privacy := m.privacyMask()
					ipText := "*"
					if hCopy.IP != "" {
						ipText = hCopy.IP
						if privacy {
							ipText = netcheck.MaskIPPrivacy(ipText)
						}
					} else if hCopy.Synthetic {
						ipText = firstNonEmpty(hCopy.RouteTag, "--")
					}
					ui.Column().Style(s.Width(175), s.NoShrink(true), s.Gap(1)).Direction(ui.LeftToRight).Children(func() {

						ui.Text(ipText).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.SingleLine(true))
						if hCopy.Hostname != "" && hCopy.Hostname != hCopy.IP {
							hostDisp := maskTextIfIP(hCopy.Hostname, privacy)

							ui.Text(uikit.TruncateText(hostDisp, 26)).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
						}
					})

					// 地理城市 + ASN + 骨干线路标签
					ui.Column().Style(s.Grow(1), s.MinWidth(130), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
							loc := firstNonEmpty(hCopy.Geo.ShortLocation(), "-")

							ui.Text(loc).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.SingleLine(true))
							if hCopy.RouteTag != "" {
								rBg, rFg := routeTagStyle(p, hCopy.RouteTag)
								uikit.RenderTinyTag(p, rBg, rFg, hCopy.RouteTag)
							}
							if hCopy.Geo.ASN != "" {
								ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
									uikit.RenderTinyTag(p, p.Card, p.TextMuted, hCopy.Geo.ASN)
								})
							}
						})
						if hCopy.Geo.Org != "" {

							ui.Text(uikit.TruncateText(hCopy.Geo.Org, 44)).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))
						}
					})

					// 丢包率徽标（逻辑/合成中转节点不伪造 0% 丢包或虚假 RTT）
					if hCopy.Synthetic {
						ui.Box().Style(s.Width(56), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
							uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, i18n.T("t_netmap_hop_synthetic"))
						})
					} else {
						lossBg, lossFg := p.SuccessSoft, p.Success
						if hCopy.LossPct >= 50 {
							lossBg, lossFg = p.DangerSoft, p.Danger
						} else if hCopy.LossPct > 0 {
							lossBg, lossFg = p.WarningSoft, p.Warning
						}
						ui.Box().Style(s.Width(56), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Direction(ui.LeftToRight).Children(func() {
							uikit.RenderTinyTag(p, lossBg, lossFg, fmt.Sprintf("%.0f%%", hCopy.LossPct))
						})
					}

					// 平均 / 最小 / 最大 RTT
					avgTxt, minMaxTxt := "*", "--"
					latCol := p.TextMuted
					if hCopy.Synthetic {
						avgTxt, minMaxTxt = "--", "--"
					} else if hCopy.Received > 0 {
						avgTxt = fmt.Sprintf("%.1f ms", hCopy.AvgMs)
						minMaxTxt = fmt.Sprintf("%.0f / %.0f", hCopy.BestMs, hCopy.WorstMs)
						latCol = geoStatusColor(p, latencyStatus(hCopy.AvgMs, hCopy.LossPct))
					}
					ui.Column().Style(s.Width(84), s.NoShrink(true), s.Align(s.End), s.Gap(1)).Direction(ui.LeftToRight).Children(func() {

						ui.Text(avgTxt).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.FontFeatures("tnum"), s.TextColor(latCol), s.SingleLine(true))

						ui.Text(minMaxTxt).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
					})

					// 行内迷你延迟柱状火花图（最近最多 20 次采样）
					renderHopSparkline(p, nodeID, hCopy.RecentMs, maxRTT)
				})
				row.OnClick(uikit.Action(func() {
					ms.SelectedNodeID = nodeID
					m.mapRev.Bump()
				}))
			}
		})
	})
}

func renderHopSparkline(p uikit.Palette, key string, samples []float64, maxRTT float64) {

	ui.Box().Key("nm-spk-"+key).Style(s.Width(78), s.Height(20), s.Radius(4), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.NoShrink(true)).
		Draw(func(pt *ui.Painter, r ui.Rect) {
			if len(samples) == 0 || r.W <= 4 || r.H <= 4 {
				return
			}
			innerX := r.X + 3
			innerY := r.Y + 3
			innerW := r.W - 6
			innerH := r.H - 6
			n := len(samples)
			gap := float32(1.5)
			barW := (innerW - gap*float32(max(0, n-1))) / float32(n)
			if barW < 2 {
				barW = 2
			}
			if barW > 7 {
				barW = 7
			}
			startX := innerX + innerW - (barW*float32(n) + gap*float32(max(0, n-1)))
			for i, v := range samples {
				bx := startX + float32(i)*(barW+gap)
				if v < 0 {
					pt.Fill(ui.Rect{X: bx, Y: innerY + innerH - 3, W: barW, H: 3}, p.Danger.Alpha(0.8), 1)
					continue
				}
				ratio := float32(v / maxRTT)
				if ratio < 0.14 {
					ratio = 0.14
				}
				if ratio > 1 {
					ratio = 1
				}
				bh := innerH * ratio
				col := p.Success
				if v > 220 {
					col = p.Danger
				} else if v > 120 {
					col = p.Warning
				}
				pt.Fill(ui.Rect{X: bx, Y: innerY + innerH - bh, W: barW, H: bh}, col.Alpha(0.88), 1)
			}
		})
}

func routeTagStyle(p uikit.Palette, tag string) (s.Color, s.Color) {
	switch tag {
	case "CN2 GIA", "CU 9929":
		return p.SuccessSoft, p.Success
	case "CN2", "CMI", "Cloudflare", "Google":
		return p.CyanSoft, p.Cyan
	case "Proxy TUN", "Proxy Exit":
		return p.PurpleSoft, p.Purple
	case "CT 163", "CU 4837":
		return p.WarningSoft, p.Warning
	default:
		return p.AccentSoft, p.Accent
	}
}

func (m *Module) renderMapTopologyDetailCard(p uikit.Palette, ms *routeMapState) {

	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconNetwork).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Accent), s.NoShrink(true))

			ui.Text(i18n.T("t_netmap_topo_list_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

			ui.Text(i18n.T("t_netmap_topo_list_hint")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
		})

		items := make([]netcheck.ProbeResult, 0, len(m.netReport.Results))
		for _, r := range m.netReport.Results {
			if r.Status == netcheck.StatusPending || r.Status == netcheck.StatusRunning {
				continue
			}
			if ms.TopoCatFilter != "all" && string(r.Target.Category) != ms.TopoCatFilter {
				continue
			}
			items = append(items, r)
		}

		if len(items) == 0 {

			ui.Text(i18n.T("t_network_empty_not_run")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted), s.Padding(8, 0))
			return
		}

		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {

			for _, item := range items {
				it := item
				nodeID := "topo-" + it.Target.ID
				sel := ms.SelectedNodeID == nodeID
				usableIP := isUsableTargetIP(it)
				geo := netcheck.BuiltinTargetFallbackGeo(it.Target)
				if usableIP {
					if g, ok := ms.TopoGeoMap[it.ResolvedIP]; ok && g.HasCoords() {
						geo = g
					}
				}

				bg, borderCol := p.SurfaceSub, p.Border
				var hoverAttr s.Attr
				if sel {
					bg, borderCol = p.CardSelected, p.BorderAccent
				} else {
					hoverAttr = s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong))
				}
				row := ui.Row().Key("nm-tp-"+it.Target.ID).Style(
					s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol), hoverAttr,
				)
				row.Children(func() {
					status := "ok"
					if !it.Reachable {
						status = "fail"
					} else if it.TotalMs > 300 || it.Status == netcheck.StatusWarn {
						status = "warn"
					}
					ui.Box().Style(uikit.SizeAttr(7.5, 7.5), s.Radius(99), s.Background(geoStatusColor(p, status)), s.NoShrink(true))

					ui.Text(maskTextIfIP(networkTargetName(it.Target), m.privacyMask())).Style(s.Width(160), s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))

					ipDisp := ""
					if usableIP {
						ipDisp = it.ResolvedIP
						if m.privacyMask() && ipDisp != "" {
							ipDisp = netcheck.MaskIPPrivacy(ipDisp)
						}
					}
					ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
						if geo.ShortLocation() != "" {
							uikit.RenderTinyTag(p, p.Card, p.TextSecondary, geo.ShortLocation())
						}
						if geo.RouteTag != "" {
							rBg, rFg := routeTagStyle(p, geo.RouteTag)
							uikit.RenderTinyTag(p, rBg, rFg, geo.RouteTag)
						}
						if ipDisp != "" {

							ui.Text(ipDisp).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
						}
						if it.ViaProxy != "" {
							uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, i18n.T("t_netmap_via_proxy_tag"))
						}
					})

					latTxt := fmt.Sprintf("%d ms", it.TotalMs)
					if !it.Reachable {
						latTxt = "FAIL"
					}
					ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
						uikit.RenderBadge(p, p.Card, geoStatusColor(p, status), latTxt)
					})
					uikit.RenderPillButton(p, "nm-tp-tr-"+it.Target.ID, uikit.IconTunnel, i18n.T("t_netmap_action_trace"), false, func() {
						m.JumpToTraceTarget(it.Target.URL)
					})

				})
				row.OnClick(uikit.Action(func() {
					ms.SelectedNodeID = nodeID
					m.mapRev.Bump()
				}))
			}
		})
	})
}

func (m *Module) renderMapConnectionsDetailCard(p uikit.Palette, ms *routeMapState) {

	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(9), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconBroadcast).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Purple), s.NoShrink(true))

			ui.Text(i18n.T("t_netmap_conns_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_netmap_conns_summary", i18n.Args{
				"conns": len(ms.LiveConns),
				"procs": len(ms.LiveGroups),
			}))
			if !ms.LiveLastAt.IsZero() {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_sysnet_updated_at", i18n.Args{"time": m.formatNetworkSnapshotTime(ms.LiveLastAt)}))
			}
		})

		if ms.LiveErr != "" {

			ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(7), s.Radius(8), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {

				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))

				ui.Text(ms.LiveErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
			})
		}

		// 进程聚合快选芯片（点击单进程即时聚焦该进程的全球连接弧）

		if len(ms.LiveGroups) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
				limit := min(len(ms.LiveGroups), 12)
				for i := 0; i < limit; i++ {
					grp := ms.LiveGroups[i]
					active := strings.EqualFold(ms.LiveProcFilter, grp.ProcessName)
					lbl := fmt.Sprintf("%s (%d)", grp.ProcessName, grp.PublicConns)
					uikit.RenderToggleChip(p, fmt.Sprintf("nm-pg-%d-%s", i, grp.ProcessName), lbl, active, func() {
						if active {
							ms.LiveProcFilter = "all"
						} else {
							ms.LiveProcFilter = grp.ProcessName
						}
						m.mapRev.Bump()
					})

				}
			})
		}

		filtered := make([]struct {
			proc  string
			pid   int
			ip    string
			port  int
			state string
			cat   string
		}, 0, len(ms.LiveConns))
		for _, conn := range ms.LiveConns {
			if conn.IsPrivate || !matchesLiveConnFilter(conn, ms.LiveProcFilter) {
				continue
			}
			filtered = append(filtered, struct {
				proc  string
				pid   int
				ip    string
				port  int
				state string
				cat   string
			}{
				proc:  firstNonEmpty(conn.ProcessName, "unknown"),
				pid:   conn.PID,
				ip:    conn.RemoteAddr,
				port:  conn.RemotePort,
				state: conn.State,
				cat:   conn.Category,
			})
		}

		if len(filtered) == 0 {

			ui.Text(i18n.T("t_netmap_conns_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted), s.Padding(8, 0))
			return
		}

		limit := min(len(filtered), 60)
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {

			for i := 0; i < limit; i++ {
				rowIt := filtered[i]
				nodeID := "conn-" + rowIt.ip
				sel := ms.SelectedNodeID == nodeID
				geo := ms.LiveGeoMap[rowIt.ip]

				bg, borderCol := p.SurfaceSub, p.Border
				var hoverAttr s.Attr
				if sel {
					bg, borderCol = p.CardSelected, p.BorderAccent
				} else {
					hoverAttr = s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong))
				}
				row := ui.Row().Key(fmt.Sprintf("nm-lc-%d-%s-%d", i, rowIt.ip, rowIt.port)).Style(
					s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Cursor(s.CursorPointer),
					s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol), hoverAttr,
				)
				row.Children(func() {
					dotCol := p.Success
					if rowIt.cat == "proxy" {
						dotCol = p.Purple
					} else if rowIt.cat == "claude" || rowIt.cat == "codex" || rowIt.cat == "ai_agent" {
						dotCol = p.Cyan
					}

					ui.Box().Style(uikit.SizeAttr(7, 7), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
					ui.Column().Style(s.Width(145), s.NoShrink(true), s.Gap(1)).Direction(ui.LeftToRight).Children(func() {

						ui.Text(rowIt.proc).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))

						ui.Textf("PID %d", rowIt.pid).Style(s.FontSize(p.FS(9.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true))
					})

					ipDisp := rowIt.ip
					if m.privacyMask() {
						ipDisp = netcheck.MaskIPPrivacy(ipDisp)
					}

					ui.Textf("%s:%d", ipDisp, rowIt.port).Style(s.Width(160), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Accent), s.SingleLine(true), s.NoShrink(true)).Direction(ui.LeftToRight)

					ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(5), s.Align(s.Center), s.Wrap(true)).Children(func() {
						if geo.ShortLocation() != "" {
							uikit.RenderTinyTag(p, p.Card, p.TextSecondary, geo.ShortLocation())
						}
						if geo.RouteTag != "" {
							rBg, rFg := routeTagStyle(p, geo.RouteTag)
							uikit.RenderTinyTag(p, rBg, rFg, geo.RouteTag)
						}
						if geo.Org != "" {

							ui.Text(uikit.TruncateText(geo.Org, 32)).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
						}
					})

					uikit.RenderPillButton(p, fmt.Sprintf("nm-lc-tr-%d", i), uikit.IconTunnel, i18n.T("t_netmap_action_trace"), false, func() {
						m.JumpToTraceTarget(rowIt.ip)
					})

				})
				row.OnClick(uikit.Action(func() {
					ms.SelectedNodeID = nodeID
					m.mapRev.Bump()
				}))
			}
		})
	})
}
