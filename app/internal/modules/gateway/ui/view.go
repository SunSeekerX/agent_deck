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
	"agent_deck/internal/modules/gateway"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderGatewayModule(c *ui.Context, p uikit.Palette) {
	m.ensureGatewayHourlyLoaded(false)
	m.ensureGatewayOAuthPoolWired()
	cfg := m.cfg()
	running := m.Running()
	addr := m.Addr()

	ui.Column(c).Grow(1).MinHeight(0).Padding(12, 16).Gap(12).Children(func() {
		// 顶部网关总控横幅
		gwBanner := ui.Row(c).Selectable().FillWidth().Padding(12, 14).Gap(12).AlignItems(ui.Center).Wrap()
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
			ui.Box(c).Size(10, 10).Radius(99).Background(dotCol).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(240).Gap(2).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_gateway_header_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					uikit.RenderBadge(c, p, statusBg, statusFg, statusTxt)
					ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
						uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, "http://"+addr)
					})
					if cfg.Gateway.RequireAuth {
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_gateway_badge_auth_enabled"))
					} else if cfg.IsGatewayExposedAddr() {
						uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_gateway_badge_exposed_unauth"))
					}
					uikit.RenderCopyIconButton(c, p, "gw-copy-addr", i18n.T("t_gateway_copy_addr"), "http://"+addr, m.copyToClipboard)
				})
				ui.Text(c, i18n.T("t_gateway_header_subtitle")).
					FontSize(p.FS(11.5)).TextColor(p.TextSecondary).SingleLine()
			})

			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
				if running {
					if uikit.RenderDangerAction(c, p, "gw-stop", uikit.IconStop, i18n.T("t_gateway_btn_stop")) {
						m.ToggleGateway()
					}
				} else {
					if uikit.RenderPrimaryAction(c, p, "gw-start", uikit.IconPlay, i18n.T("t_gateway_btn_start")) {
						m.ToggleGateway()
					}
				}
				if uikit.RenderPillButton(c, p, "gw-test-mdl", uikit.IconBolt, i18n.T("t_quickstart_btn_fetch_models"), false) {
					m.OpenModelTestModal("")
				}
				if uikit.RenderPrimaryAction(c, p, "gw-add-up", uikit.IconPlus, i18n.T("t_gateway_btn_add_upstream")) {
					m.OpenUpstreamModal(-1)
				}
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
		ui.Row(c).Gap(10).Children(func() {
			uikit.RenderMetricTile(c, p, i18n.T("t_gateway_metric_total_requests"), fmt.Sprintf("%d", st.TotalRequests),
				i18n.Tf("t_gateway_metric_ok_fail", i18n.Args{"ok": st.SuccessRequests, "fail": st.FailedRequests}), p.Accent)
			uikit.RenderMetricTile(c, p, i18n.T("t_gateway_metric_success_rate"), successRate, i18n.T("t_gateway_metric_failover_hint"), p.Success)
			uikit.RenderMetricTile(c, p, i18n.T("t_gateway_metric_avg_latency"), avgLat, latSub, p.Cyan)
			uikit.RenderMetricTile(c, p, i18n.T("t_gateway_metric_total_tokens"), uikit.FormatTokens(st.TotalInputTokens+st.TotalOutputTokens),
				i18n.Tf("t_gateway_metric_in_out_tokens", i18n.Args{"in": uikit.FormatTokens(st.TotalInputTokens), "out": uikit.FormatTokens(st.TotalOutputTokens)}), p.Accent)
		})

		// 24h 小时级请求量与异常原生 GPU 柱状趋势图
		m.renderGatewayHourlyChartCard(c, p)

		// DuckDB 2.0 按 Agent / 模型多维消耗摘要条与 Parquet 冷归档入口
		if len(m.gwByAgent) > 0 || len(m.gwByModel) > 0 {
			aggBar := ui.Row(c).Selectable().FillWidth().Padding(7, 12).Gap(8).AlignItems(ui.Center).Wrap()
			uikit.StyleCard(aggBar, p, false, false).Children(func() {
				uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, i18n.T("t_gateway_analytics_badge"))
				for _, item := range m.gwByAgent[:min(len(m.gwByAgent), 3)] {
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_gateway_analytics_agent_item", i18n.Args{
						"key":    item.Key,
						"count":  item.Requests,
						"tokens": uikit.FormatTokens(item.InputTokens + item.OutputTokens),
					}))
				}
				for _, item := range m.gwByModel[:min(len(m.gwByModel), 2)] {
					uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, fmt.Sprintf("%s · %.0fms", item.Key, item.AvgLatencyMs))
				}
				ui.Spacer(c)
				if uikit.RenderPillButton(c, p, "gw-archive-pq", uikit.IconDownload, i18n.T("t_gateway_btn_archive_parquet"), false) {
					m.archiveAnalyticsAsync()
				}
			})
		}

		// 子页签
		ui.Row(c).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
			ui.Segmented(c.Key("gw-subtab"), &m.gatewayTab,
				i18n.Tf("t_gateway_tab_upstreams", i18n.Args{"count": len(cfg.Gateway.Upstreams)}),
				i18n.T("t_gateway_tab_matrix"),
				i18n.Tf("t_gateway_tab_logs", i18n.Args{"count": len(m.gatewayLogs)}),
			)
			ui.Spacer(c)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("t_gateway_switch_failover")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				failover := cfg.Gateway.EnableFailover
				if ui.Switch(c.Key("gw-failover"), &failover).Label(i18n.T("t_gateway_switch_failover_a11y")).Changed() {
					m.updateConfig(func(cf *appcfg.Config) {
						cf.Gateway.EnableFailover = failover
					})
					m.Reload()
					m.saveConfigAsync()
				}
			})
		})

		switch m.gatewayTab {
		case 0:
			m.renderGatewayUpstreamsTab(c, p)
		case 1:
			m.renderGatewayAgentMatrixTab(c, p)
		case 2:
			m.renderGatewayLogsTab(c, p)
		}
	})
}

func (m *Module) renderGatewayUpstreamsTab(c *ui.Context, p uikit.Palette) {
	healthMap := map[string]gateway.UpstreamHealth{}
	for _, h := range m.gwHealth {
		healthMap[h.UpstreamID] = h
	}
	upstreams := append([]appcfg.GatewayUpstream(nil), m.cfg().Gateway.Upstreams...)

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Gap(10).Padding(0, 2, 14, 0).Children(func() {
			if len(upstreams) == 0 {
				emptyCard := ui.Column(c).FillWidth().Padding(18, 16).Center().Gap(8)
				uikit.StyleCard(emptyCard, p, false, false).Children(func() {
					ui.Icon(c, uikit.IconGateway).Size(26, 26).TextColor(p.TextMuted)
					ui.Text(c, i18n.T("t_gateway_upstreams_empty_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(600)).TextColor(p.Text)
					ui.Text(c, i18n.T("t_gateway_upstreams_empty_hint")).FontSize(p.FS(12)).TextColor(p.TextMuted)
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
				upCard := ui.Column(c.Key("up-"+upCopy.ID)).Selectable().FillWidth().Padding(10, 14).Gap(8)
				uikit.StyleCard(upCard, p, false, upCard.Hovered()).Children(func() {
					ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
						uikit.RenderAgentIcon(c, p, uikit.BrandIDForProtocol(upCopy.Protocol), 28)
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("P%d", upCopy.Priority))
						if upCopy.Weight > 0 {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("W%d", upCopy.Weight))
						}
						ui.Column(c).Grow(1).MinWidth(200).Gap(2).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
								ui.Text(c, upCopy.Name).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, protocolLabel(upCopy.Protocol))
								if upCopy.DefaultModel != "" {
									uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, upCopy.DefaultModel)
								}
								if strings.TrimSpace(upCopy.AgentScope) != "" {
									uikit.RenderBadge(c, p, p.PurpleSoft, p.Purple, shortAgentName(strings.TrimSpace(upCopy.AgentScope)))
								}
							})
							maskedKey := i18n.T("t_gateway_key_unset")
							if strings.TrimSpace(upCopy.APIKey) != "" {
								maskedKey = uikit.MaskSecret(upCopy.APIKey)
							}
							ui.Text(c, upCopy.BaseURL+" · Key "+maskedKey).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
						})

						if hasHealth {
							if !tripped {
								uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_gateway_health_ok", i18n.Args{"ms": h.LastLatencyMs}))
							} else {
								uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.Tf("t_gateway_health_tripped", i18n.Args{"count": h.ConsecutiveFailures}))
							}
						}

						enabled := upCopy.Enabled
						if ui.Switch(c.Key("up-en-"+upCopy.ID), &enabled).Label(i18n.Tf("t_gateway_switch_enable_upstream_a11y", i18n.Args{"name": upCopy.Name})).Changed() {
							m.updateConfig(func(cf *appcfg.Config) {
								if idxCopy < len(cf.Gateway.Upstreams) && cf.Gateway.Upstreams[idxCopy].ID == upCopy.ID {
									cf.Gateway.Upstreams[idxCopy].Enabled = enabled
								}
							})
							m.Reload()
							m.saveConfigAsync()
						}
						if uikit.RenderPillButton(c, p, "up-tst-"+upCopy.ID, uikit.IconBolt, i18n.T("t_quickstart_btn_fetch_models"), false) {
							m.OpenModelTestModal(upCopy.ID)
						}
						if uikit.RenderPillButton(c, p, "up-ed-"+upCopy.ID, uikit.IconEdit, i18n.T("t_gateway_btn_edit"), false) {
							m.OpenUpstreamModal(idxCopy)
						}
						if uikit.RenderPillButton(c, p, "up-del-"+upCopy.ID, uikit.IconTrash, i18n.T("t_gateway_pro_btn_delete"), false) {
							m.updateConfig(func(cf *appcfg.Config) {
								if idxCopy < len(cf.Gateway.Upstreams) && cf.Gateway.Upstreams[idxCopy].ID == upCopy.ID {
									cf.Gateway.Upstreams = append(cf.Gateway.Upstreams[:idxCopy], cf.Gateway.Upstreams[idxCopy+1:]...)
								}
							})
							m.Reload()
							m.saveConfigAsync()
							return
						}
					})

					if tripped || lastErr != "" {
						ui.Row(c).FillWidth().Padding(7, 10).Gap(8).Radius(7).
							Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Icon(c, uikit.IconAlert).Size(13, 13).TextColor(p.Danger).Shrink(0)
							if !h.OpenUntil.IsZero() {
								if rem := time.Until(h.OpenUntil); rem > 0 {
									uikit.RenderBadge(c, p, p.Danger, p.AccentText, i18n.Tf("t_gateway_breaker_cooldown", i18n.Args{"sec": int(math.Ceil(rem.Seconds()))}))
								}
							}
							errText := lastErr
							if errText == "" {
								errText = i18n.Tf("t_gateway_breaker_failures_hint", i18n.Args{"count": h.ConsecutiveFailures})
							}
							errEl := ui.Text(c, errText).Selectable().FontSize(p.FS(11)).TextColor(p.Danger).Grow(1).MinWidth(140)
							if lastErr != "" {
								errEl.Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight)
							}
							if uikit.RenderPillButton(c, p, "up-rst-"+upCopy.ID, uikit.IconRefresh, i18n.T("t_gateway_btn_reset_breaker"), true) {
								m.resetUpstreamCircuitBreaker(upCopy.ID, upCopy.Name)
							}
						})
					}
				})
			}

			// 全局精确模型路由配置卡（ModelRoutes: request_model -> upstream_id）
			m.renderGatewayModelRoutesCard(c, p)

			// 显式 OAuth 多账号轮转池配置卡（严格默认关闭）
			m.renderGatewayOAuthPoolCard(c, p)
		})
	})
}

func (m *Module) renderGatewayAgentMatrixTab(c *ui.Context, p uikit.Palette) {
	var targets []registry.DiscoveredAgent
	for _, ag := range m.discoveredAgents() {
		if agentSupportsGatewayMatrix(ag) {
			targets = append(targets, ag)
		}
	}
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Gap(8).Padding(0, 2, 12, 0).Children(func() {
			for _, ag := range targets {
				agCopy := ag
				curMode := string(m.gatewayModeForAgent(agCopy))
				mxRow := ui.Row(c.Key("gwmx-"+ag.Key)).Selectable().FillWidth().Padding(10, 14).Gap(10).AlignItems(ui.Center).Wrap()
				uikit.StyleCard(mxRow, p, false, mxRow.Hovered()).Children(func() {
					uikit.RenderAgentIcon(c, p, agCopy.Spec.ID, 30)
					ui.Column(c).Width(178).Shrink(0).Gap(2).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, agCopy.Spec.Name).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
						})
						ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
							ui.Text(c, agCopy.Env.Label).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
							uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, protocolLabel(agCopy.Spec.Protocol))
						})
					})
					proxyURL := m.gatewayProxyURLForAgent(agCopy)
					ui.Row(c).Grow(1).MinWidth(180).AlignItems(ui.Center).Gap(4).Children(func() {
						ui.Text(c, i18n.T("t_gateway_matrix_endpoint_prefix")).FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0).SingleLine()
						ui.Text(c, proxyURL).
							FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).Grow(1).SingleLine()
						uikit.RenderCopyIconButton(c, p, "gwmx-cp-"+agCopy.Key, i18n.T("t_gateway_copy_proxy_endpoint"), proxyURL, m.copyToClipboard)
					})

					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
						for _, modeItem := range []struct {
							id    appcfg.RouteMode
							label string
						}{
							{appcfg.RouteDirect, i18n.T("t_gateway_mode_direct")},
							{appcfg.RouteRouting, i18n.T("t_gateway_mode_routing")},
							{appcfg.RouteAggregation, i18n.T("t_gateway_mode_aggregation")},
						} {
							if uikit.RenderToggleChip(c, p, fmt.Sprintf("mx-%s-%s", agCopy.Key, modeItem.id), modeItem.label, curMode == string(modeItem.id)) {
								m.applyAgentGatewayMode(agCopy, modeItem.id)
							}
						}
					})
				})
			}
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

func (m *Module) renderGatewayLogsTab(c *ui.Context, p uikit.Palette) {
	ui.Column(c).Grow(1).MinHeight(0).Gap(8).Children(func() {
		// 请求体脱敏调试抓包面板（LogBodies 开关 + 最近 50 条样本预览/复制/清空）
		m.renderGatewayLogBodiesCard(c, p)

		if len(m.gatewayLogs) == 0 {
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, i18n.T("t_gateway_logs_empty")).FontSize(p.FS(13)).TextColor(p.TextMuted)
			})
			return
		}

		agentSet := map[string]bool{}
		for _, row := range m.gatewayLogs {
			agentSet[gatewayLogAgentKey(row.AgentID)] = true
		}
		agentIDs := make([]string, 0, len(agentSet))
		for id := range agentSet {
			agentIDs = append(agentIDs, id)
		}
		sort.Strings(agentIDs)

		q := strings.ToLower(strings.TrimSpace(m.gwLogQuery))
		filtered := make([]model.GatewayLogRow, 0, len(m.gatewayLogs))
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
			filtered = append(filtered, row)
		}

		// 实时流水筛选工具条：关键词 / 仅失败 / Agent 维度
		filterBar := ui.Row(c).FillWidth().Padding(8, 10).Gap(8).AlignItems(ui.Center).Wrap().Shrink(0)
		uikit.StyleCard(filterBar, p, false, false).Children(func() {
			ui.Row(c).Width(240).Height(28).Padding(0, 8).Gap(6).Radius(7).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconSearch).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
				ui.TextInputBase(c.Key("gwl-search"), &m.gwLogQuery).Grow(1).MinWidth(0).
					FontSize(p.FS(11.5)).TextColor(p.Text).
					Placeholder(i18n.T("t_gateway_logs_search_ph")).Label(i18n.T("t_gateway_logs_search_ph"))
				if m.gwLogQuery != "" {
					if uikit.RenderIconButton(c, p, "gwl-search-clr", uikit.IconClose, i18n.T("t_common_close"), false) {
						m.gwLogQuery = ""
					}
				}
			})
			if uikit.RenderToggleChip(c, p, "gwl-errs-only", i18n.T("t_gateway_logs_filter_errors"), m.gwLogErrorsOnly) {
				m.gwLogErrorsOnly = !m.gwLogErrorsOnly
			}
			if uikit.RenderToggleChip(c, p, "gwl-ag-all", i18n.T("t_gateway_logs_filter_all_agents"), m.gwLogAgentFilter == "" || m.gwLogAgentFilter == "all") {
				m.gwLogAgentFilter = "all"
			}
			for _, agID := range agentIDs {
				idCopy := agID
				lbl := shortAgentName(idCopy)
				if uikit.RenderToggleChip(c, p, "gwl-ag-"+idCopy, lbl, m.gwLogAgentFilter == idCopy) {
					if m.gwLogAgentFilter == idCopy {
						m.gwLogAgentFilter = "all"
					} else {
						m.gwLogAgentFilter = idCopy
					}
				}
			}
			ui.Spacer(c)
			uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d/%d", len(filtered), len(m.gatewayLogs)))
		})

		if len(filtered) == 0 {
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, i18n.T("t_gateway_logs_filter_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
			})
			return
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Gap(6).Padding(0, 2, 12, 0).Children(func() {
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

					card := ui.Column(c.Key("gwl-" + rowKey)).Selectable().FillWidth().Gap(0)
					uikit.StyleCard(card, p, expanded, card.Hovered()).Children(func() {
						hdr := ui.ButtonBase(c.Key("gwl-hdr-"+rowKey)).FillWidth().Padding(8, 12).Gap(10).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(firstNonEmpty(rowCopy.UpstreamModel, rowCopy.RequestModel, rowCopy.AgentID))
						hdr.Children(func() {
							chev := uikit.IconChevronRight
							if expanded {
								chev = uikit.IconChevronDown
							}
							ui.Icon(c, chev).Size(11.5, 11.5).TextColor(p.TextMuted).Shrink(0)
							ui.Text(c, m.formatShortTime(rowCopy.Timestamp)).Width(74).Shrink(0).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight)
							uikit.RenderBadge(c, p, statusBg, statusFg, fmt.Sprintf("%d", rowCopy.StatusCode))
							ui.Row(c).Width(118).Shrink(0).AlignItems(ui.Center).Gap(6).Children(func() {
								if rowCopy.AgentID != "" {
									uikit.RenderAgentIcon(c, p, gatewayLogAgentKey(rowCopy.AgentID), 18)
								}
								ui.Text(c, firstNonEmpty(rowCopy.AgentID, "direct")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
							})
							ui.Text(c, rowCopy.SourceProtocol+" -> "+rowCopy.TargetProtocol).Width(200).Shrink(0).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
							ui.Text(c, firstNonEmpty(rowCopy.UpstreamModel, rowCopy.RequestModel)).Grow(1).MinWidth(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
							if strings.TrimSpace(rowCopy.ErrorMsg) != "" {
								ui.Icon(c, uikit.IconAlert).Size(12.5, 12.5).TextColor(p.Danger).Shrink(0)
							}
							ui.Textf(c, "%dms", rowCopy.LatencyMs).Width(62).Shrink(0).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.Cyan).Direction(ui.LeftToRight)
							ui.Text(c, uikit.FormatTokens(rowCopy.InputTokens)+"/"+uikit.FormatTokens(rowCopy.OutputTokens)).Width(88).Shrink(0).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.Accent).Direction(ui.LeftToRight)
						})
						if hdr.Clicked() {
							if expanded {
								m.gwExpandedLogKey = ""
							} else {
								m.gwExpandedLogKey = rowKey
							}
						}

						if expanded {
							ui.Box(c).Height(1).FillWidth().Background(p.Divider)
							ui.Column(c).FillWidth().Padding(10, 14).Gap(8).Background(p.SurfaceSub.Alpha(0.65)).Children(func() {
								ui.Row(c).FillWidth().Gap(14).Wrap().AlignItems(ui.Center).Children(func() {
									renderGatewayLogKV(c, p, i18n.T("t_gateway_logs_detail_protocol"),
										firstNonEmpty(rowCopy.SourceProtocol, "-")+" -> "+firstNonEmpty(rowCopy.TargetProtocol, "-"), true)
									renderGatewayLogKV(c, p, i18n.T("t_gateway_logs_detail_model"),
										firstNonEmpty(rowCopy.RequestModel, "-")+" -> "+firstNonEmpty(rowCopy.UpstreamModel, rowCopy.RequestModel, "-"), true)
									renderGatewayLogKV(c, p, i18n.T("t_gateway_logs_detail_upstream"),
										firstNonEmpty(rowCopy.UpstreamName, "-"), false)
									renderGatewayLogKV(c, p, i18n.T("t_gateway_logs_detail_mode"),
										firstNonEmpty(rowCopy.RouteMode, "-"), true)
								})

								ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
									ui.Text(c, i18n.T("t_gateway_logs_detail_tokens")).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)
									uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_gateway_logs_tok_in", i18n.Args{"count": uikit.FormatTokens(rowCopy.InputTokens)}))
									uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, i18n.Tf("t_gateway_logs_tok_out", i18n.Args{"count": uikit.FormatTokens(rowCopy.OutputTokens)}))
									uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_gateway_logs_tok_cache_read", i18n.Args{"count": uikit.FormatTokens(rowCopy.CacheReadTokens)}))
									uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_gateway_logs_tok_cache_write", i18n.Args{"count": uikit.FormatTokens(rowCopy.CacheWriteTokens)}))
									uikit.RenderBadge(c, p, p.PurpleSoft, p.Purple, i18n.Tf("t_gateway_logs_tok_reasoning", i18n.Args{"count": uikit.FormatTokens(rowCopy.ReasoningTokens)}))
								})

								if errMsg := strings.TrimSpace(rowCopy.ErrorMsg); errMsg != "" {
									ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(7).
										Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).Children(func() {
										ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
											ui.Icon(c, uikit.IconAlert).Size(12.5, 12.5).TextColor(p.Danger).Shrink(0)
											ui.Text(c, i18n.T("t_gateway_logs_detail_error")).FontSize(p.FS(11)).FontWeight(p.FW(700)).TextColor(p.Danger).Grow(1)
											if uikit.RenderPillButton(c, p, "gwl-cperr-"+rowKey, uikit.IconCopy, i18n.T("t_gateway_logs_copy_error"), false) {
												m.copyToClipboard(i18n.T("t_gateway_logs_detail_error"), errMsg)
											}
										})
										ui.Text(c, errMsg).Selectable().Font(p.Mono()).FontWeight(p.MonoWeight()).
											FontSize(p.FS(11)).TextColor(p.Danger).Direction(ui.LeftToRight)
									})
								}
							})
						}
					})
				}
			})
		})
	})
}

func renderGatewayLogKV(c *ui.Context, p uikit.Palette, label, val string, monoLTR bool) {
	ui.Row(c).AlignItems(ui.Center).Gap(5).Shrink(0).Children(func() {
		ui.Text(c, label).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
		valEl := ui.Text(c, val).Selectable().FontSize(p.FS(11)).TextColor(p.Text).SingleLine()
		if monoLTR {
			valEl.Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight)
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

func (m *Module) renderGatewayHourlyChartCard(c *ui.Context, p uikit.Palette) {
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

	card := ui.Column(c.Key("gw-hourly-card")).FillWidth().Padding(10, 14).Gap(6).Shrink(0)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconMonitor).Size(13.5, 13.5).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_gateway_hourly_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()

			if m.gwHourlyHoverIdx >= 0 && m.gwHourlyHoverIdx < len(slots) {
				hs := slots[m.gwHourlyHoverIdx]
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
				uikit.RenderBadge(c, p, bg, fg, hoverTxt)
			} else if totalReqs > 0 {
				sumTxt := i18n.Tf("t_gateway_hourly_summary", i18n.Args{
					"reqs":   totalReqs,
					"errs":   totalFails,
					"tokens": uikit.FormatTokens(totalToks),
					"ms":     avgLat,
				})
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, sumTxt)
			} else {
				ui.Text(c, i18n.T("t_gateway_hourly_empty")).FontSize(p.FS(11)).TextColor(p.TextMuted)
			}

			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "gw-hourly-ref", uikit.IconRefresh, i18n.T("t_gateway_hourly_refresh"), false) {
				m.ensureGatewayHourlyLoaded(true)
			}
		})

		slotsSnap := append([]storage.HourlyBucket(nil), slots...)
		hoverIdx := m.gwHourlyHoverIdx
		gridCol := p.Divider.Alpha(0.7)
		okCol := p.Accent
		okHoverCol := p.Cyan
		errCol := p.Danger
		stubCol := p.Border.Alpha(0.65)
		hoverBg := p.Accent.Alpha(0.10)

		chartBox := ui.Box(c.Key("gw-hourly-canvas")).FillWidth().Height(66).Direction(ui.LeftToRight)
		if chartBox.Hovered() {
			if px, _, ok := chartBox.PointerPosition(); ok {
				bw := chartBox.Bounds().W
				if bw > 16 {
					idx := int(((px - 4) / (bw - 8)) * float32(len(slots)))
					if idx < 0 {
						idx = 0
					}
					if idx >= len(slots) {
						idx = len(slots) - 1
					}
					m.gwHourlyHoverIdx = idx
				}
			}
		} else if m.gwHourlyHoverIdx != -1 {
			m.gwHourlyHoverIdx = -1
		}

		chartBox.Draw(func(pt *ui.Painter, r ui.Rect) {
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

		ui.Row(c).FillWidth().Direction(ui.LeftToRight).AlignItems(ui.Center).Children(func() {
			tickIndices := []int{0, 6, 12, 18, 23}
			for ti, idx := range tickIndices {
				if ti > 0 {
					ui.Spacer(c)
				}
				lbl := time.UnixMilli(slots[idx].HourBucketMs).Format("15:04")
				ui.Text(c, lbl).FontSize(p.FS(9.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
					FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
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
