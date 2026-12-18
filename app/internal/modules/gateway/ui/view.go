package ui

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/modules/gateway"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type gwStatusKey struct {
	rev         uint64
	statsRev    uint64
	running     bool
	addr        string
	requireAuth bool
	exposed     bool
	totalReqs   int64
	byAgentCnt  int
	byModelCnt  int
	locale      string
	privacyMask bool
}

type gwHourlyKey struct {
	rev       uint64
	statsRev  uint64
	bucketCnt int
	loadedAt  int64
	locale    string
}

type gwSecurityKey struct {
	rev         uint64
	statsRev    uint64
	loopOn      bool
	leakMode    string
	alertCnt    int
	locale      string
	privacyMask bool
}

type gwTabBarKey struct {
	rev         uint64
	listRev     uint64
	tab         int
	upstreamCnt int
	logCnt      int
	locale      string
}

type gwTabSlotKey struct {
	tab    int
	locale string
}

type gwUpstreamsKey struct {
	rev         uint64
	statusRev   uint64
	statsRev    uint64
	upstreamCnt int
	healthCnt   int
	poolEnabled bool
	poolAgCnt   int
	locale      string
	privacyMask bool
}

type gwMatrixKey struct {
	rev         uint64
	statsRev    uint64
	agentCnt    int
	addr        string
	locale      string
	privacyMask bool
}

type gwLogsKey struct {
	rev         uint64
	statusRev   uint64
	filterRev   uint64
	logCnt      int
	query       string
	errorsOnly  bool
	agentFilter string
	expandedKey string
	locale      string
	privacyMask bool
}

func (m *Module) renderGatewayModule(p uikit.Palette) {
	m.ensureGatewayHourlyLoaded(false)
	m.ensureGatewayOAuthPoolWired()

	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Padding(12, 16), style.Gap(12)).Children(func() {
		// 顶部网关总控横幅 + 关键指标条 + DuckDB 聚合条
		ui.DynamicOn(func() gwStatusKey {
			m.statusRev.Track()
			cfg := m.cfg()
			return gwStatusKey{
				rev:         m.statusRev.Peek(),
				statsRev:    m.gwStatsRev.Load(),
				running:     m.Running(),
				addr:        m.Addr(),
				requireAuth: cfg.Gateway.RequireAuth,
				exposed:     cfg.IsGatewayExposedAddr(),
				totalReqs:   m.gatewayStats.TotalRequests,
				byAgentCnt:  len(m.gwByAgent),
				byModelCnt:  len(m.gwByModel),
				locale:      i18n.Active(),
				privacyMask: m.privacyMask(),
			}
		}, func(sk gwStatusKey) {
			cfg := m.cfg()
			running := sk.running
			addr := sk.addr

			gwBanner := ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(12), style.Align(style.Center), style.Wrap(true))
			uikit.StyleCard(gwBanner, p, false, false).Children(func() {
				dotCol := p.TextMuted
				statusTxt := i18n.T("t_gateway_status_stopped")
				statusBg := p.SurfaceSub
				statusFg := p.TextMuted
				if running {
					dotCol = p.Success
					statusTxt = i18n.T("t_gateway_status_running")
					statusBg = p.SuccessSoft
					statusFg = p.Success
				}

				ui.Box().Style(uikit.SizeAttr(9, 9), style.Radius(99), style.Background(dotCol), style.NoShrink(true))
				ui.Row().Style(style.Grow(1), style.MinWidth(200), style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
					uikit.RenderBadge(p, statusBg, statusFg, statusTxt)
					ui.Box().Direction(ui.LeftToRight).Style(style.NoShrink(true)).Children(func() {
						uikit.RenderBadge(p, p.CyanSoft, p.Cyan, m.maskEndpoint("http://"+addr))
					})
					if cfg.Gateway.RequireAuth {
						uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_gateway_badge_auth_enabled"))
					} else if cfg.IsGatewayExposedAddr() {
						uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_gateway_badge_exposed_unauth"))
					}
					uikit.RenderCopyIconButton(p, "gw-copy-addr", i18n.T("t_gateway_copy_addr"), "http://"+addr, m.copyToClipboard)
				})

				ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Wrap(true), style.NoShrink(true)).Children(func() {
					uikit.RenderPrivacyToggleButton(p, "gw-privacy", sk.privacyMask, true, func() {
						m.togglePrivacyMask()
					})
					if running {
						uikit.RenderDangerAction(p, "gw-stop", uikit.IconStop, i18n.T("t_gateway_btn_stop"), func() {
							m.ToggleGateway()
						})
					} else {
						uikit.RenderPrimaryAction(p, "gw-start", uikit.IconPlay, i18n.T("t_gateway_btn_start"), func() {
							m.ToggleGateway()
						})
					}
					uikit.RenderPillButton(p, "gw-test-mdl", uikit.IconBolt, i18n.T("t_quickstart_btn_fetch_models"), false, func() {
						m.OpenModelTestModal("")
					})
					uikit.RenderPrimaryAction(p, "gw-add-up", uikit.IconPlus, i18n.T("t_gateway_btn_add_upstream"), func() {
						m.OpenUpstreamModal(-1)
					})
				})
			})

			// 关键指标条（语义色：蓝数量、绿健康/成功率、青延迟）
			st := m.gatewayStats
			successRate := "-"
			if st.TotalRequests > 0 {
				successRate = fmt.Sprintf("%.1f%%", float64(st.SuccessRequests)*100/float64(st.TotalRequests))
			}
			avgLat := "-"
			latSub := i18n.T("t_gateway_metric_latency_sub_default")
			if st.AvgLatencyMs > 0 {
				avgLat = fmt.Sprintf("%.0f ms", st.AvgLatencyMs)
				if st.P95LatencyMs > 0 {
					latSub = i18n.Tf("t_gateway_metric_latency_percentiles", i18n.Args{
						"p50": fmt.Sprintf("%.0f", st.P50LatencyMs),
						"p95": fmt.Sprintf("%.0f", st.P95LatencyMs),
					})
				}
			}
			ui.Row().Style(style.Gap(10)).Children(func() {
				uikit.RenderMetricTile(p, i18n.T("t_gateway_metric_total_requests"), fmt.Sprintf("%d", st.TotalRequests),
					i18n.Tf("t_gateway_metric_ok_fail", i18n.Args{"ok": st.SuccessRequests, "fail": st.FailedRequests}), p.Accent)
				uikit.RenderMetricTile(p, i18n.T("t_gateway_metric_success_rate"), successRate, i18n.T("t_gateway_metric_failover_hint"), p.Success)
				uikit.RenderMetricTile(p, i18n.T("t_gateway_metric_avg_latency"), avgLat, latSub, p.Cyan)
				uikit.RenderMetricTile(p, i18n.T("t_gateway_metric_total_tokens"), uikit.FormatTokens(st.TotalInputTokens+st.TotalOutputTokens),
					i18n.Tf("t_gateway_metric_in_out_tokens", i18n.Args{"in": uikit.FormatTokens(st.TotalInputTokens), "out": uikit.FormatTokens(st.TotalOutputTokens)}), p.Accent)
			})
		})

		// 24h 小时级请求量与异常原生 GPU 柱状趋势图
		ui.DynamicOn(func() gwHourlyKey {
			m.statusRev.Track()
			return gwHourlyKey{
				rev:       m.statusRev.Peek(),
				statsRev:  m.gwStatsRev.Load(),
				bucketCnt: len(m.gwHourly),
				loadedAt:  m.gwHourlyLoadedAt.UnixMilli(),
				locale:    i18n.Active(),
			}
		}, func(_ gwHourlyKey) {
			m.renderGatewayHourlyChartCard(p)
		})

		// 运行时安全护栏条（防 DoW 死循环、疑似模型降级、第三方中转密钥防泄漏）
		ui.DynamicOn(func() gwSecurityKey {
			m.statusRev.Track()
			cfg := m.cfg()
			alertCnt := 0
			if m.gw != nil {
				alertCnt = len(m.gw.RecentSecurityAlerts(5))
			}
			return gwSecurityKey{
				rev:      m.statusRev.Peek(),
				statsRev: m.gwStatsRev.Load(),
				loopOn:   cfg.Gateway.LoopGuardEnabled,
				leakMode:    cfg.Gateway.RelayLeakGuard,
				alertCnt:    alertCnt,
				locale:      i18n.Active(),
				privacyMask: m.privacyMask(),
			}
		}, func(_ gwSecurityKey) {
			m.renderGatewaySecurityGuardBar(p, m.cfg())
		})

		// DuckDB 2.0 按 Agent / 模型多维消耗摘要条与 Parquet 冷归档入口
		ui.DynamicOn(func() gwStatusKey {
			m.statusRev.Track()
			return gwStatusKey{
				rev:        m.statusRev.Peek(),
				statsRev:   m.gwStatsRev.Load(),
				totalReqs:  m.gatewayStats.TotalRequests,
				byAgentCnt: len(m.gwByAgent),
				byModelCnt: len(m.gwByModel),
				locale:     i18n.Active(),
			}
		}, func(_ gwStatusKey) {
			if len(m.gwByAgent) > 0 || len(m.gwByModel) > 0 {
				aggBar := ui.Row().Selectable().Style(style.Width(style.Fill), style.Padding(7, 12), style.Gap(8), style.Align(style.Center), style.Wrap(true))
				uikit.StyleCard(aggBar, p, false, false).Children(func() {
					uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.T("t_gateway_analytics_badge"))
					for _, item := range m.gwByAgent[:min(len(m.gwByAgent), 3)] {
						uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_gateway_analytics_agent_item", i18n.Args{
							"key":    item.Key,
							"count":  item.Requests,
							"tokens": uikit.FormatTokens(item.InputTokens + item.OutputTokens),
						}))
					}
					for _, item := range m.gwByModel[:min(len(m.gwByModel), 2)] {
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("%s · %.0fms", item.Key, item.AvgLatencyMs))
					}
					ui.Spacer()
					uikit.RenderPillButton(p, "gw-archive-pq", uikit.IconDownload, i18n.T("t_gateway_btn_archive_parquet"), false, func() {
						m.archiveAnalyticsAsync()
					})
				})
			}
		})

		// 子页签与全局容灾开关行（永久挂载一次）
		ui.Row().Style(style.Align(style.Center), style.Gap(10), style.Wrap(true), style.NoShrink(true)).Children(func() {
			ui.DynamicOn(func() gwTabBarKey {
				m.tabRev.Track()
				m.listRev.Track()
				return gwTabBarKey{
					rev:         m.tabRev.Peek(),
					listRev:     m.listRev.Peek(),
					tab:         m.gatewayTab,
					upstreamCnt: len(m.cfg().Gateway.Upstreams),
					logCnt:      len(m.gatewayLogs),
					locale:      i18n.Active(),
				}
			}, func(tk gwTabBarKey) {
				tabSig := uikit.BindInt(&m.gatewayTab, func(int) {
					m.tabRev.Bump()
				})
				uikit.RenderSegmented(p, tabSig,
					i18n.Tf("t_gateway_tab_upstreams", i18n.Args{"count": tk.upstreamCnt}),
					i18n.T("t_gateway_tab_matrix"),
					i18n.Tf("t_gateway_tab_logs", i18n.Args{"count": tk.logCnt}),
				).Key("gw-subtab")
			})

			ui.Spacer()
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text(func() string {
					m.statusRev.Track()
					return i18n.T("t_gateway_switch_failover")
				}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				failoverSig := ui.NewSignal(m.cfg().Gateway.EnableFailover)
				ui.Watch(func() bool {
					m.statusRev.Track()
					return m.cfg().Gateway.EnableFailover
				}, func(v, _ bool) {
					if failoverSig.Peek() != v {
						failoverSig.Set(v)
					}
				})
				ui.Watch(failoverSig.Get, func(v, _ bool) {
					if v == m.cfg().Gateway.EnableFailover {
						return
					}
					m.updateConfig(func(cf *appcfg.Config) {
						cf.Gateway.EnableFailover = v
					})
					m.Reload()
					m.saveConfigAsync()
					m.statusRev.Bump()
				})
				ui.Switch(failoverSig, "").Key("gw-failover").Label(i18n.T("t_gateway_switch_failover_a11y"))
			})
		})

		// 子页签内容区（按 tab 挂载一次，内部 ScrollView 永不重建）
		ui.DynamicOn(func() gwTabSlotKey {
			m.tabRev.Track()
			return gwTabSlotKey{tab: m.gatewayTab, locale: i18n.Active()}
		}, func(sk gwTabSlotKey) {
			switch sk.tab {
			case 0:
				m.renderGatewayUpstreamsTab(p)
			case 1:
				m.renderGatewayAgentMatrixTab(p)
			case 2:
				m.renderGatewayLogsTab(p)
			}
		})
	})
}

func (m *Module) renderGatewayUpstreamsTab(p uikit.Palette) {
	upKey := func() gwUpstreamsKey {
		m.listRev.Track()
		m.statusRev.Track()
		cfg := m.cfg()
		return gwUpstreamsKey{
			rev:         m.listRev.Peek(),
			statusRev:   m.statusRev.Peek(),
			statsRev:    m.gwStatsRev.Load(),
			upstreamCnt: len(cfg.Gateway.Upstreams),
			healthCnt:   len(m.gwHealth),
			poolEnabled: cfg.Gateway.OAuthPoolEnabled,
			poolAgCnt:   len(cfg.Gateway.OAuthPoolAgents),
			locale:      i18n.Active(),
			privacyMask: m.privacyMask(),
		}
	}

	ui.ScrollView().Key("gw-upstreams-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Gap(10), style.Padding(0, 2, 14, 0)).Children(func() {
			ui.DynamicOn(upKey, func(_ gwUpstreamsKey) {
				healthMap := map[string]gateway.UpstreamHealth{}
				for _, h := range m.gwHealth {
					healthMap[h.UpstreamID] = h
				}
				upstreams := append([]appcfg.GatewayUpstream(nil), m.cfg().Gateway.Upstreams...)

				if len(upstreams) == 0 {
					emptyCard := ui.Column().Style(style.Width(style.Fill), style.Padding(18, 16), style.Align(style.Center), style.Justify(style.Center), style.Gap(8))
					uikit.StyleCard(emptyCard, p, false, false).Children(func() {
						ui.Icon(uikit.IconGateway).Style(uikit.SizeAttr(26, 26), style.TextColor(p.TextMuted))
						ui.Text(i18n.T("t_gateway_upstreams_empty_title")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
						ui.Text(i18n.T("t_gateway_upstreams_empty_hint")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted))
					})
				}

				for i, up := range upstreams {
					idxCopy := i
					upCopy := up
					h, hasHealth := healthMap[upCopy.ID]
					tripped := hasHealth && (!h.Healthy || (!h.OpenUntil.IsZero() && time.Now().Before(h.OpenUntil)))
					lastErr := ""
					if hasHealth {
						lastErr = strings.TrimSpace(h.LastError)
					}
					upCard := ui.Column().Key("up-"+upCopy.ID).Selectable().Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(8))
					uikit.StyleCard(upCard, p, false, false).Style(style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong))).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Center), style.Wrap(true)).Children(func() {
							uikit.RenderAgentIcon(p, uikit.BrandIDForProtocol(upCopy.Protocol), 28)
							uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("P%d", upCopy.Priority))
							if upCopy.Weight > 0 {
								uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("W%d", upCopy.Weight))
							}
							ui.Column().Style(style.Grow(1), style.MinWidth(200), style.Gap(2)).Children(func() {
								ui.Row().Style(style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
									ui.Text(m.maskFreeText(upCopy.Name)).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
									uikit.RenderBadge(p, p.AccentSoft, p.Accent, protocolLabel(upCopy.Protocol))
									if upCopy.DefaultModel != "" {
										uikit.RenderBadge(p, p.CyanSoft, p.Cyan, upCopy.DefaultModel)
									}
									if strings.TrimSpace(upCopy.AgentScope) != "" {
										uikit.RenderBadge(p, p.PurpleSoft, p.Purple, shortAgentName(strings.TrimSpace(upCopy.AgentScope)))
									}
									if gateway.IsPlaintextRemoteHTTP(upCopy.BaseURL) {
										uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_gateway_sec_badge_plaintext_http"))
									} else if !gateway.IsOfficialEndpointURL(upCopy.BaseURL) {
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_gateway_sec_badge_third_party"))
									}
								})
								maskedKey := i18n.T("t_gateway_key_unset")
								if strings.TrimSpace(upCopy.APIKey) != "" {
									maskedKey = privacy.MaskSecret(upCopy.APIKey, m.privacyMask())
								}
								ui.Text(m.maskEndpoint(upCopy.BaseURL)+" · Key "+maskedKey).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
							})

							if hasHealth {
								if !tripped {
									uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_gateway_health_ok", i18n.Args{"ms": h.LastLatencyMs}))
								} else {
									uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_gateway_health_tripped", i18n.Args{"count": h.ConsecutiveFailures}))
								}
							}

							enabled := upCopy.Enabled
							enSig := uikit.BindBool(&enabled, func(v bool) {
								m.updateConfig(func(cf *appcfg.Config) {
									if idxCopy < len(cf.Gateway.Upstreams) && cf.Gateway.Upstreams[idxCopy].ID == upCopy.ID {
										cf.Gateway.Upstreams[idxCopy].Enabled = v
									}
								})
								m.Reload()
								m.saveConfigAsync()
								m.listRev.Bump()
							})
							ui.Switch(enSig, "").Key("up-en-" + upCopy.ID).Label(i18n.Tf("t_gateway_switch_enable_upstream_a11y", i18n.Args{"name": m.maskFreeText(upCopy.Name)}))
							uikit.RenderPillButton(p, "up-tst-"+upCopy.ID, uikit.IconBolt, i18n.T("t_quickstart_btn_fetch_models"), false, func() {
								m.OpenModelTestModal(upCopy.ID)
							})
							uikit.RenderPillButton(p, "up-ed-"+upCopy.ID, uikit.IconEdit, i18n.T("t_gateway_btn_edit"), false, func() {
								m.OpenUpstreamModal(idxCopy)
							})
							uikit.RenderPillButton(p, "up-del-"+upCopy.ID, uikit.IconTrash, i18n.T("t_gateway_pro_btn_delete"), false, func() {
								m.updateConfig(func(cf *appcfg.Config) {
									if idxCopy < len(cf.Gateway.Upstreams) && cf.Gateway.Upstreams[idxCopy].ID == upCopy.ID {
										cf.Gateway.Upstreams = append(cf.Gateway.Upstreams[:idxCopy], cf.Gateway.Upstreams[idxCopy+1:]...)
									}
								})
								m.Reload()
								m.saveConfigAsync()
								m.listRev.Bump()
							})
						})

						if tripped || lastErr != "" {
							ui.Row().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(8), style.Radius(7), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35)), style.Align(style.Center), style.Wrap(true)).Children(func() {
								ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Danger), style.NoShrink(true))
								if !h.OpenUntil.IsZero() {
									if rem := time.Until(h.OpenUntil); rem > 0 {
										uikit.RenderBadge(p, p.Danger, p.AccentText, i18n.Tf("t_gateway_breaker_cooldown", i18n.Args{"sec": int(math.Ceil(rem.Seconds()))}))
									}
								}
								errText := m.maskFreeText(lastErr)
								if errText == "" {
									errText = i18n.Tf("t_gateway_breaker_failures_hint", i18n.Args{"count": h.ConsecutiveFailures})
								}
								errAttrs := []style.Attr{style.FontSize(p.FS(11)), style.TextColor(p.Danger), style.Grow(1), style.MinWidth(140)}
								if lastErr != "" {
									errAttrs = append(errAttrs, style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())))
								}
								errEl := ui.Text(errText).Selectable().Style(errAttrs...)
								if lastErr != "" {
									errEl.Direction(ui.LeftToRight)
								}
								uikit.RenderPillButton(p, "up-rst-"+upCopy.ID, uikit.IconRefresh, i18n.T("t_gateway_btn_reset_breaker"), true, func() {
									m.resetUpstreamCircuitBreaker(upCopy.ID, upCopy.Name)
								})
							})
						}
					})
				}
			})

			// 全局精确模型路由配置卡（ModelRoutes: request_model -> upstream_id）
			m.renderGatewayModelRoutesCard(p)

			// 显式 OAuth 多账号轮转池配置卡（严格默认关闭）
			ui.DynamicOn(upKey, func(_ gwUpstreamsKey) {
				m.renderGatewayOAuthPoolCard(p)
			})
		})
	})
}

func (m *Module) renderGatewayAgentMatrixTab(p uikit.Palette) {
	ui.ScrollView().Key("gw-matrix-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Gap(8), style.Padding(0, 2, 12, 0)).Children(func() {
			ui.DynamicOn(func() gwMatrixKey {
				m.listRev.Track()
				m.statusRev.Track()
				return gwMatrixKey{
					rev:      m.listRev.Peek(),
					statsRev: m.gwStatsRev.Load(),
					agentCnt:    len(m.discoveredAgents()),
					addr:        m.Addr(),
					locale:      i18n.Active(),
					privacyMask: m.privacyMask(),
				}
			}, func(_ gwMatrixKey) {
				var targets []registry.DiscoveredAgent
				for _, ag := range m.discoveredAgents() {
					if agentSupportsGatewayMatrix(ag) {
						targets = append(targets, ag)
					}
				}
				for _, ag := range targets {
					agCopy := ag
					curMode := string(m.gatewayModeForAgent(agCopy))
					mxRow := ui.Row().Key("gwmx-"+ag.Key).Selectable().Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(10), style.Align(style.Center), style.Wrap(true))
					uikit.StyleCard(mxRow, p, false, false).Style(style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong))).Children(func() {
						uikit.RenderAgentIcon(p, agCopy.Spec.ID, 30)
						ui.Column().Style(style.Width(178), style.NoShrink(true), style.Gap(2)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Text(agCopy.Spec.Name).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
							})
							ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
								ui.Text(m.maskEnvLabel(agCopy.Env.Label)).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, protocolLabel(agCopy.Spec.Protocol))
							})
						})
						proxyURL := m.gatewayProxyURLForAgent(agCopy)
						ui.Row().Style(style.Grow(1), style.MinWidth(180), style.Align(style.Center), style.Gap(4)).Children(func() {
							ui.Text(i18n.T("t_gateway_matrix_endpoint_prefix")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.NoShrink(true), style.SingleLine(true))
							ui.Text(m.maskEndpoint(proxyURL)).
								Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
							uikit.RenderCopyIconButton(p, "gwmx-cp-"+agCopy.Key, i18n.T("t_gateway_copy_proxy_endpoint"), proxyURL, m.copyToClipboard)
						})
						ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true), style.NoShrink(true)).Children(func() {
							for _, modeItem := range []struct {
								id    appcfg.RouteMode
								label string
							}{
								{appcfg.RouteDirect, i18n.T("t_gateway_mode_direct")},
								{appcfg.RouteRouting, i18n.T("t_gateway_mode_routing")},
								{appcfg.RouteAggregation, i18n.T("t_gateway_mode_aggregation")},
							} {
								md := modeItem.id
								uikit.RenderToggleChip(p, fmt.Sprintf("mx-%s-%s", agCopy.Key, md), modeItem.label, curMode == string(md), func() {
									m.applyAgentGatewayMode(agCopy, md)
								})
							}
						})
					})
				}
			})
		})
	})
}

func gatewayLogAgentKey(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "direct"
	}
	if idx := strings.LastIndexByte(s, ':'); idx >= 0 && idx < len(s)-1 {
		return strings.ToLower(s[idx+1:])
	}
	return strings.ToLower(s)
}

func (m *Module) renderGatewayLogsTab(p uikit.Palette) {
	filterRev := ui.NewSignal(uint64(0))
	bumpFilter := func() { filterRev.Set(filterRev.Peek() + 1) }
	querySig := uikit.BindString(&m.gwLogQuery, func(string) { bumpFilter() })

	filterLogs := func() []model.GatewayLogRow {
		q := strings.ToLower(strings.TrimSpace(m.gwLogQuery))
		out := make([]model.GatewayLogRow, 0, len(m.gatewayLogs))
		for _, row := range m.gatewayLogs {
			isErr := row.StatusCode >= 400 || row.StatusCode == 0 || strings.TrimSpace(row.ErrorMsg) != ""
			if m.gwLogErrorsOnly && !isErr {
				continue
			}
			if m.gwLogAgentFilter != "" && m.gwLogAgentFilter != "all" && gatewayLogAgentKey(row.AgentID) != m.gwLogAgentFilter {
				continue
			}
			if q != "" {
				hay := strings.ToLower(strings.Join([]string{
					row.AgentID, row.RouteMode, row.SourceProtocol, row.TargetProtocol,
					row.UpstreamName, row.RequestModel, row.UpstreamModel, row.ErrorMsg,
					strconv.Itoa(row.StatusCode),
				}, " "))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			out = append(out, row)
		}
		return out
	}

	logsKey := func() gwLogsKey {
		m.listRev.Track()
		m.statusRev.Track()
		fr := filterRev.Get()
		return gwLogsKey{
			rev:         m.listRev.Peek(),
			statusRev:   m.statusRev.Peek(),
			filterRev:   fr,
			logCnt:      len(m.gatewayLogs),
			query:       m.gwLogQuery,
			errorsOnly:  m.gwLogErrorsOnly,
			agentFilter: m.gwLogAgentFilter,
			expandedKey: m.gwExpandedLogKey,
			locale:      i18n.Active(),
			privacyMask: m.privacyMask(),
		}
	}

	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Gap(8)).Children(func() {
		// 请求体脱敏调试抓包面板（LogBodies 开关 + 最近 50 条样本预览/复制/清空）
		m.renderGatewayLogBodiesCard(p)

		// 实时流水筛选工具条（搜索输入框永久挂载不失焦）
		ui.Show(func() bool {
			m.listRev.Track()
			m.statusRev.Track()
			return len(m.gatewayLogs) > 0
		}, func() {
			filterBar := ui.Row().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(8), style.Align(style.Center), style.Wrap(true), style.NoShrink(true))
			uikit.StyleCard(filterBar, p, false, false).Children(func() {
				ui.Row().Style(style.Width(240), style.Height(28), style.Padding(0, 8), style.Gap(6), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
					ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))
					ui.TextInputBase(querySig).
						Placeholder(i18n.T("t_gateway_logs_search_ph")).Key("gwl-search").Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).
						Label(i18n.T("t_gateway_logs_search_ph"))
					ui.Show(func() bool {
						_ = filterRev.Get()
						return m.gwLogQuery != ""
					}, func() {
						uikit.RenderIconButton(p, "gwl-search-clr", uikit.IconClose, i18n.T("t_common_close"), false, func() {
							m.gwLogQuery = ""
							querySig.Set("")
							uikit.MarkScopedUpdate()
						})
					})
				})

				ui.DynamicOn(logsKey, func(_ gwLogsKey) {
					agentSet := map[string]bool{}
					for _, row := range m.gatewayLogs {
						agentSet[gatewayLogAgentKey(row.AgentID)] = true
					}
					agentIDs := make([]string, 0, len(agentSet))
					for id := range agentSet {
						agentIDs = append(agentIDs, id)
					}
					sort.Strings(agentIDs)

					uikit.RenderToggleChip(p, "gwl-errs-only", i18n.T("t_gateway_logs_filter_errors"), m.gwLogErrorsOnly, func() {
						m.gwLogErrorsOnly = !m.gwLogErrorsOnly
						bumpFilter()
						uikit.MarkScopedUpdate()
					})
					uikit.RenderToggleChip(p, "gwl-ag-all", i18n.T("t_gateway_logs_filter_all_agents"), m.gwLogAgentFilter == "" || m.gwLogAgentFilter == "all", func() {
						m.gwLogAgentFilter = "all"
						bumpFilter()
						uikit.MarkScopedUpdate()
					})
					for _, agID := range agentIDs {
						idCopy := agID
						lbl := shortAgentName(idCopy)
						uikit.RenderToggleChip(p, "gwl-ag-"+idCopy, lbl, m.gwLogAgentFilter == idCopy, func() {
							if m.gwLogAgentFilter == idCopy {
								m.gwLogAgentFilter = "all"
							} else {
								m.gwLogAgentFilter = idCopy
							}
							bumpFilter()
							uikit.MarkScopedUpdate()
						})
					}
					ui.Spacer()
					uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d/%d", len(filterLogs()), len(m.gatewayLogs)))
				})
			})
		})

		// 日志列表 ScrollView 永久挂载在 DynamicOn 外部，展开行/新流水到达绝不重置滚动位置
		ui.ScrollView().Key("gw-logs-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Gap(6), style.Padding(0, 2, 12, 0)).Children(func() {
				ui.DynamicOn(logsKey, func(_ gwLogsKey) {
					if len(m.gatewayLogs) == 0 {
						ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(40)).Children(func() {
							ui.Text(i18n.T("t_gateway_logs_empty")).Style(style.FontSize(p.FS(13)), style.TextColor(p.TextMuted))
						})
						return
					}
					filtered := filterLogs()
					if len(filtered) == 0 {
						ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(40)).Children(func() {
							ui.Text(i18n.T("t_gateway_logs_filter_empty")).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextMuted))
						})
						return
					}
					loc := m.cfg().EffectiveLocation()
					for i, row := range filtered {
						rowCopy := row
						rowKey := fmt.Sprintf("%d:%d:%s:%d:%d", rowCopy.ID, rowCopy.Timestamp, rowCopy.AgentID, rowCopy.LatencyMs, i)
						expanded := m.gwExpandedLogKey == rowKey
						isErr := rowCopy.StatusCode >= 400 || rowCopy.StatusCode == 0 || strings.TrimSpace(rowCopy.ErrorMsg) != ""
						statusBg := p.SuccessSoft
						statusFg := p.Success
						if isErr {
							statusBg = p.DangerSoft
							statusFg = p.Danger
						}

						card := ui.Column().Key("gwl-"+rowKey).Selectable().Style(style.Width(style.Fill), style.Gap(0))
						uikit.StyleCard(card, p, expanded, false).Style(style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong))).Children(func() {
							hdr := ui.ButtonBase().Key("gwl-hdr-"+rowKey).Style(style.Width(style.Fill), style.Padding(8, 12), style.Gap(10), style.Align(style.Center), style.Cursor(style.CursorPointer)).Label(firstNonEmpty(rowCopy.UpstreamModel, rowCopy.RequestModel, rowCopy.AgentID))
							hdr.Children(func() {
								chev := uikit.IconChevronRight
								if expanded {
									chev = uikit.IconChevronDown
								}
								ui.Icon(chev).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.TextMuted), style.NoShrink(true))
								ui.Text(uikit.FormatShortTime(rowCopy.Timestamp, loc)).Style(style.Width(74), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
								uikit.RenderBadge(p, statusBg, statusFg, fmt.Sprintf("%d", rowCopy.StatusCode))
								ui.Row().Style(style.Width(118), style.NoShrink(true), style.Align(style.Center), style.Gap(6)).Children(func() {
									if rowCopy.AgentID != "" {
										uikit.RenderAgentIcon(p, gatewayLogAgentKey(rowCopy.AgentID), 18)
									}
									ui.Text(firstNonEmpty(rowCopy.AgentID, "direct")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
								})
								ui.Text(rowCopy.SourceProtocol+" -> "+rowCopy.TargetProtocol).Style(style.Width(200), style.NoShrink(true), style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
								ui.Text(firstNonEmpty(rowCopy.UpstreamModel, rowCopy.RequestModel)).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
								if strings.TrimSpace(rowCopy.ErrorMsg) != "" {
									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Danger), style.NoShrink(true))
								}
								ui.Textf("%dms", rowCopy.LatencyMs).Style(style.Width(62), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.Cyan)).Direction(ui.LeftToRight)
								ui.Text(uikit.FormatTokens(rowCopy.InputTokens)+"/"+uikit.FormatTokens(rowCopy.OutputTokens)).Style(style.Width(88), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.Accent)).Direction(ui.LeftToRight)
							})
							hdr.OnClick(func() {
								if expanded {
									m.gwExpandedLogKey = ""
								} else {
									m.gwExpandedLogKey = rowKey
								}
								bumpFilter()
							})

							if expanded {
								ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
								ui.Column().Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(8), style.Background(p.SurfaceSub.Alpha(0.65))).Children(func() {
									ui.Row().Style(style.Width(style.Fill), style.Gap(14), style.Wrap(true), style.Align(style.Center)).Children(func() {
										renderGatewayLogKV(p, i18n.T("t_gateway_logs_detail_protocol"),
											firstNonEmpty(rowCopy.SourceProtocol, "-")+" -> "+firstNonEmpty(rowCopy.TargetProtocol, "-"), true)
										renderGatewayLogKV(p, i18n.T("t_gateway_logs_detail_model"),
											firstNonEmpty(rowCopy.RequestModel, "-")+" -> "+firstNonEmpty(rowCopy.UpstreamModel, rowCopy.RequestModel, "-"), true)
										renderGatewayLogKV(p, i18n.T("t_gateway_logs_detail_upstream"),
											m.maskFreeText(firstNonEmpty(rowCopy.UpstreamName, "-")), false)
										renderGatewayLogKV(p, i18n.T("t_gateway_logs_detail_mode"),
											firstNonEmpty(rowCopy.RouteMode, "-"), true)
									})
									ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
										ui.Text(i18n.T("t_gateway_logs_detail_tokens")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))
										uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_gateway_logs_tok_in", i18n.Args{"count": uikit.FormatTokens(rowCopy.InputTokens)}))
										uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.Tf("t_gateway_logs_tok_out", i18n.Args{"count": uikit.FormatTokens(rowCopy.OutputTokens)}))
										uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_gateway_logs_tok_cache_read", i18n.Args{"count": uikit.FormatTokens(rowCopy.CacheReadTokens)}))
										uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_gateway_logs_tok_cache_write", i18n.Args{"count": uikit.FormatTokens(rowCopy.CacheWriteTokens)}))
										uikit.RenderBadge(p, p.PurpleSoft, p.Purple, i18n.Tf("t_gateway_logs_tok_reasoning", i18n.Args{"count": uikit.FormatTokens(rowCopy.ReasoningTokens)}))
									})
									if errMsg := strings.TrimSpace(rowCopy.ErrorMsg); errMsg != "" {
										ui.Column().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(5), style.Radius(7), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.35))).Children(func() {
											ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
												ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Danger), style.NoShrink(true))
												ui.Text(i18n.T("t_gateway_logs_detail_error")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Danger), style.Grow(1))
												uikit.RenderPillButton(p, "gwl-cperr-"+rowKey, uikit.IconCopy, i18n.T("t_gateway_logs_copy_error"), false, func() {
													m.copyToClipboard(i18n.T("t_gateway_logs_detail_error"), errMsg)
												})
											})
											ui.Text(m.maskFreeText(errMsg)).Selectable().Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(11)), style.TextColor(p.Danger)).Direction(ui.LeftToRight)
										})
									}
								})
							}
						})
					}
				})
			})
		})
	})
}

func renderGatewayLogKV(p uikit.Palette, label, val string, monoLTR bool) {
	ui.Row().Style(style.Align(style.Center), style.Gap(5), style.NoShrink(true)).Children(func() {

		ui.Text(label).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))

		attrs := []style.Attr{style.FontSize(p.FS(11)), style.TextColor(p.Text), style.SingleLine(true)}
		if monoLTR {
			attrs = append(attrs, style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())))
		}
		valEl := ui.Text(val).Selectable().Style(attrs...)
		if monoLTR {
			valEl.Direction(ui.LeftToRight)
		}
	})
}

func buildGateway24HourSlots(raw []storage.HourlyBucket) []storage.HourlyBucket {
	const totalHours = 24
	nowHour := time.Now().Truncate(time.Hour)
	slots := make([]storage.HourlyBucket, totalHours)
	startHour := nowHour.Add(-time.Duration(totalHours-1) * time.Hour)
	for i := 0; i < totalHours; i++ {
		slots[i].HourBucketMs = startHour.Add(time.Duration(i) * time.Hour).UnixMilli()
	}
	for _, b := range raw {
		if b.HourBucketMs <= 0 {
			continue
		}
		bt := time.UnixMilli(b.HourBucketMs).Truncate(time.Hour)
		diffH := int(bt.Sub(startHour) / time.Hour)
		if diffH < 0 || diffH >= totalHours {
			continue
		}
		prevReqs := slots[diffH].Requests
		slots[diffH].Requests += b.Requests
		slots[diffH].Successes += b.Successes
		slots[diffH].Failures += b.Failures
		slots[diffH].InputTokens += b.InputTokens
		slots[diffH].OutputTokens += b.OutputTokens
		slots[diffH].CacheReadTokens += b.CacheReadTokens
		slots[diffH].CacheWriteTokens += b.CacheWriteTokens
		slots[diffH].ReasoningTokens += b.ReasoningTokens
		if slots[diffH].Requests > 0 {
			weighted := slots[diffH].AvgLatencyMs*float64(prevReqs) + b.AvgLatencyMs*float64(b.Requests)
			slots[diffH].AvgLatencyMs = weighted / float64(slots[diffH].Requests)
		}
	}
	return slots
}

func (m *Module) renderGatewayHourlyChartCard(p uikit.Palette) {
	slots := buildGateway24HourSlots(m.gwHourly)

	var totalReqs, totalFails, totalToks int64
	var weightedLat float64
	var maxReqs int64 = 1
	for _, s := range slots {
		totalReqs += s.Requests
		totalFails += s.Failures
		totalToks += s.InputTokens + s.OutputTokens
		weightedLat += s.AvgLatencyMs * float64(s.Requests)
		if s.Requests > maxReqs {
			maxReqs = s.Requests
		}
	}
	avgLat := int64(0)
	if totalReqs > 0 {
		avgLat = int64(math.Round(weightedLat / float64(totalReqs)))
	}

	hoverSig := ui.NewSignal(m.gwHourlyHoverIdx)

	card := ui.Column().Key("gw-hourly-card").Style(style.Width(style.Fill), style.Padding(10, 14), style.Gap(6), style.NoShrink(true))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(p.Accent), style.NoShrink(true))

			ui.Text(i18n.T("t_gateway_hourly_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))

			ui.DynamicOn(hoverSig.Get, func(hoverIdx int) {
				if hoverIdx >= 0 && hoverIdx < len(slots) {
					hs := slots[hoverIdx]
					hourLbl := time.UnixMilli(hs.HourBucketMs).Format("15:04")
					hoverTxt := i18n.Tf("t_gateway_hourly_hover", i18n.Args{
						"hour":   hourLbl,
						"reqs":   hs.Requests,
						"errs":   hs.Failures,
						"tokens": uikit.FormatTokens(hs.InputTokens + hs.OutputTokens),
						"ms":     int64(math.Round(hs.AvgLatencyMs)),
					})
					bg, fg := p.CyanSoft, p.Cyan
					if hs.Failures > 0 {
						bg, fg = p.DangerSoft, p.Danger
					}
					uikit.RenderBadge(p, bg, fg, hoverTxt)
				} else if totalReqs > 0 {
					sumTxt := i18n.Tf("t_gateway_hourly_summary", i18n.Args{
						"reqs":   totalReqs,
						"errs":   totalFails,
						"tokens": uikit.FormatTokens(totalToks),
						"ms":     avgLat,
					})
					uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, sumTxt)
				} else {

					ui.Text(i18n.T("t_gateway_hourly_empty")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
				}
			})

			ui.Spacer()
			uikit.RenderPillButton(p, "gw-hourly-ref", uikit.IconRefresh, i18n.T("t_gateway_hourly_refresh"), false, func() {
				m.ensureGatewayHourlyLoaded(true)
			})

		})

		slotsSnap := append([]storage.HourlyBucket(nil), slots...)
		gridCol := p.Divider.Alpha(0.7)
		okCol := p.Accent
		okHoverCol := p.Cyan
		errCol := p.Danger
		stubCol := p.Border.Alpha(0.65)
		hoverBg := p.Accent.Alpha(0.10)

		chartBox := ui.Box().Key("gw-hourly-canvas").Style(style.Width(style.Fill), style.Height(66)).Direction(ui.LeftToRight)
		chartBox.OnPointerMove(func(px, _ float32) {
			bw := chartBox.Bounds().W
			if bw > 16 && len(slotsSnap) > 0 {
				idx := int(((px - 4) / (bw - 8)) * float32(len(slotsSnap)))
				if idx < 0 {
					idx = 0
				}
				if idx >= len(slotsSnap) {
					idx = len(slotsSnap) - 1
				}
				if m.gwHourlyHoverIdx != idx {
					m.gwHourlyHoverIdx = idx
					hoverSig.Set(idx)
					chartBox.Repaint()
				}
			}
		})
		chartBox.OnHover(func(in bool) {
			if !in && m.gwHourlyHoverIdx != -1 {
				m.gwHourlyHoverIdx = -1
				hoverSig.Set(-1)
				chartBox.Repaint()
			}
		})

		chartBox.Draw(func(pt *ui.Painter, r ui.Rect) {
			hoverIdx := hoverSig.Peek()
			padX := float32(4)
			padTop := float32(6)
			padBot := float32(4)
			plotW := r.W - padX*2
			plotH := r.H - padTop - padBot
			if plotW <= 8 || plotH <= 8 || len(slotsSnap) == 0 {
				return
			}
			midY := r.Y + padTop + plotH*0.5
			baseY := r.Y + r.H - padBot
			pt.Line(r.X+padX, r.Y+padTop, r.X+r.W-padX, r.Y+padTop, 0.7, gridCol)
			pt.Line(r.X+padX, midY, r.X+r.W-padX, midY, 0.7, gridCol)
			pt.Line(r.X+padX, baseY, r.X+r.W-padX, baseY, 1.0, gridCol)

			slotW := plotW / float32(len(slotsSnap))
			barGap := float32(3)
			if slotW < 10 {
				barGap = 1.5
			}
			barW := max(float32(3), slotW-barGap)

			for i, b := range slotsSnap {
				sx := r.X + padX + float32(i)*slotW
				bx := sx + (slotW-barW)*0.5
				if i == hoverIdx {
					pt.Fill(ui.Rect{X: sx, Y: r.Y + 2, W: slotW, H: r.H - 4}, hoverBg, 4)
				}
				if b.Requests <= 0 {
					pt.Fill(ui.Rect{X: bx, Y: baseY - 2, W: barW, H: 2}, stubCol, 1)
					continue
				}
				totalH := max(float32(4), (float32(b.Requests)/float32(maxReqs))*plotH)
				failH := float32(0)
				if b.Failures > 0 {
					failH = max(float32(3), (float32(b.Failures)/float32(b.Requests))*totalH)
					if failH > totalH {
						failH = totalH
					}
				}
				okH := totalH - failH
				col := okCol
				if i == hoverIdx {
					col = okHoverCol
				}
				if okH > 0.5 {
					pt.Fill(ui.Rect{X: bx, Y: baseY - okH, W: barW, H: okH}, col, 2)
				}
				if failH > 0.5 {
					pt.Fill(ui.Rect{X: bx, Y: baseY - totalH, W: barW, H: failH}, errCol, 2)
				}
			}
		})

		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Direction(ui.LeftToRight).Children(func() {
			tickIndices := []int{0, 6, 12, 18, 23}
			for ti, idx := range tickIndices {
				if ti > 0 {
					ui.Spacer()
				}
				lbl := time.UnixMilli(slots[idx].HourBucketMs).Format("15:04")

				ui.Text(lbl).Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
			}
		})
	})
}

func protocolLabel(proto appcfg.Protocol) string {
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		return "Claude Messages"
	case appcfg.ProtocolOpenAIResponses:
		return "OpenAI Responses"
	case appcfg.ProtocolOpenAIChat:
		return "OpenAI Chat"
	case appcfg.ProtocolGemini:
		return "Google Gemini"
	case appcfg.ProtocolGrokResponses:
		return "Grok Responses"
	default:
		return string(proto)
	}
}

func shortAgentName(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "gemini":
		return "Gemini"
	case "grokbuild", "grok":
		return "Grok"
	case "opencode":
		return "OpenCode"
	case "kiro":
		return "Kiro"
	case "cursor":
		return "Cursor"
	case "antigravity":
		return "Antigravity"
	case "copilot", "vscode_copilot":
		return "Copilot"
	default:
		if spec, ok := registry.FindSpec(id); ok && spec.Name != "" {
			return spec.Name
		}
		return id
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
