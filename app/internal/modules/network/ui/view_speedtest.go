package ui

import (
	"fmt"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo/ui"
)

func speedNodeDisplayName(nodeID, fallback string) string {
	if nodeID == "" || nodeID == "custom" {
		return fallback
	}
	return i18n.Lookup("t_net_speed_node_"+nodeID+"_name", fallback)
}

func speedPresetLabel(pr netcheck.SpeedPreset) string {
	return i18n.Lookup("t_speedtest_preset_"+string(pr)+"_label", netcheck.GetSpeedPresetSpec(pr).Label)
}

func speedPresetHint(pr netcheck.SpeedPreset) string {
	return i18n.Lookup("t_speedtest_preset_"+string(pr)+"_hint", netcheck.GetSpeedPresetSpec(pr).Hint)
}

func (m *Module) renderSpeedTestTab(c *ui.Context, p uikit.Palette) {
	sw := &m.speedWS
	nodes := netcheck.BuiltinSpeedNodes()

	// 计算当前展示的核心仪表指标（运行中取 Live，否则取 LastResult）
	var (
		pingMs, minPingMs, jitterMs float64
		downMbps, peakDownMbps      float64
		upMbps, peakUpMbps          float64
		downBytes, upBytes          int64
		serverEdge, clientIP        string
		supportsUp                  = true
		samples                     []netcheck.SpeedSample
	)
	if n, ok := netcheck.FindSpeedNode(sw.NodeID); ok {
		supportsUp = n.SupportsUpload
	} else if sw.NodeID == "custom" {
		supportsUp = false
	}

	if sw.Running {
		pingMs = sw.Live.PingMs
		minPingMs = sw.Live.MinPingMs
		jitterMs = sw.Live.JitterMs
		downMbps = sw.Live.DownloadMbps
		peakDownMbps = sw.Live.PeakDownMbps
		upMbps = sw.Live.UploadMbps
		peakUpMbps = sw.Live.PeakUpMbps
		downBytes = sw.Live.DownloadedBytes
		upBytes = sw.Live.UploadedBytes
		serverEdge = sw.Live.ServerEdge
		clientIP = sw.Live.ClientIP
		samples = sw.Live.Samples
	} else if sw.LastResult != nil {
		lr := sw.LastResult
		pingMs = lr.PingMs
		minPingMs = lr.MinPingMs
		jitterMs = lr.JitterMs
		downMbps = lr.DownloadMbps
		peakDownMbps = lr.PeakDownMbps
		upMbps = lr.UploadMbps
		peakUpMbps = lr.PeakUpMbps
		downBytes = lr.DownloadedBytes
		upBytes = lr.UploadedBytes
		serverEdge = lr.ServerEdge
		clientIP = lr.ClientIP
		supportsUp = lr.SupportsUpload
		samples = lr.Samples
		if len(samples) == 0 {
			samples = sw.Live.Samples
		}
	}

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(10).Padding(0, 2, 16, 0).Children(func() {
			// 1. 测速节点、档位与操作控制卡
			ui.Column(c).FillWidth().Padding(11, 14).Gap(8).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				// 节点选择行
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_speedtest_label_node")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
					for _, n := range nodes {
						nodeName := speedNodeDisplayName(n.ID, n.Name)
						lbl := nodeName
						if n.SupportsUpload {
							lbl = i18n.Tf("t_speedtest_node_duplex_label", i18n.Args{"name": nodeName})
						}
						if uikit.RenderToggleChip(c, p, "spn-"+n.ID, lbl, sw.NodeID == n.ID) && !sw.Running {
							sw.NodeID = n.ID
						}
					}
					if uikit.RenderToggleChip(c, p, "spn-custom", i18n.T("t_speedtest_node_custom"), sw.NodeID == "custom") && !sw.Running {
						sw.NodeID = "custom"
					}
				})

				// 自定义测速直链输入行
				if sw.NodeID == "custom" {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, i18n.T("t_speedtest_label_custom_url")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
						box := ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 9).Radius(7).
							Background(p.Input).Border(1, p.BorderAccent).AlignItems(ui.Center).Direction(ui.LeftToRight)
						box.Children(func() {
							ui.TextInputBase(c.Key("sp-custom-url"), &sw.CustomURL).
								Grow(1).MinWidth(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
								Placeholder(i18n.T("t_speedtest_custom_url_placeholder")).Label(i18n.T("t_speedtest_custom_url_a11y"))
						})
					})
				}

				// 档位切换 + 主操作按钮行
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_speedtest_label_preset")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
					for _, pr := range netcheck.AllSpeedPresets {
						if uikit.RenderToggleChip(c, p, "spp-"+string(pr), speedPresetLabel(pr), sw.Preset == pr) && !sw.Running {
							sw.Preset = pr
						}
					}
					ui.Text(c, speedPresetHint(sw.Preset)).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()

					ui.Spacer(c)

					if sw.Running {
						if uikit.RenderDangerAction(c, p, "sp-stop", uikit.IconStop, i18n.T("t_speedtest_btn_stop")) {
							m.CancelSpeedTest()
						}
					} else {
						if uikit.RenderPillButton(c, p, "sp-dual", uikit.IconSwitch, i18n.T("t_speedtest_btn_dual"), true) {
							m.StartDualSpeedTestAsync()
						}
						if sw.DualResult != nil {
							if uikit.RenderPillButton(c, p, "sp-copy-dual", uikit.IconCopy, i18n.T("t_speedtest_btn_copy_dual"), false) {
								m.copyTextToClipboard(i18n.T("t_speedtest_copy_dual_report"), netcheck.FormatDualSpeedReport(*sw.DualResult))
							}
						} else if sw.LastResult != nil {
							if uikit.RenderPillButton(c, p, "sp-copy-one", uikit.IconCopy, i18n.T("t_speedtest_btn_copy_report"), false) {
								m.copyTextToClipboard(i18n.T("t_speedtest_copy_single_report"), netcheck.FormatSpeedReport(*sw.LastResult))
							}
						}
					}
				})
			})

			// 2. 次世代科技测速驾驶舱（左：240° 原生 GPU 矢量仪表盘 + GO/STOP；右：2x2 遥测 HUD + 渐变面积曲线）
			m.renderSpeedCockpitCard(c, p, pingMs, minPingMs, jitterMs, downMbps, peakDownMbps, upMbps, peakUpMbps, supportsUp, samples, downBytes, upBytes, serverEdge, clientIP)

			// 3. 直连 vs 代理双测对比面板（存在双测结果时自动展示）
			if sw.DualResult != nil {
				m.renderDualComparisonCard(c, p, *sw.DualResult)
			}

			// 4. DuckDB 2.0 LTS 持久化测速历史表
			m.renderSpeedHistoryCard(c, p)
		})
	})
}

func (m *Module) renderSpeedCockpitCard(
	c *ui.Context, p uikit.Palette,
	pingMs, minPingMs, jitterMs, downMbps, peakDownMbps, upMbps, peakUpMbps float64,
	supportsUp bool, samples []netcheck.SpeedSample, downBytes, upBytes int64,
	serverEdge, clientIP string,
) {
	sw := &m.speedWS

	// 决定仪表盘主指针读数与阶段主题色
	gaugePhase := sw.Phase
	gaugeMbps := 0.0
	if sw.Running {
		gaugeMbps = sw.CurrentMbps
		if gaugePhase == netcheck.PhaseDownload && gaugeMbps <= 0 {
			gaugeMbps = downMbps
		} else if gaugePhase == netcheck.PhaseUpload && gaugeMbps <= 0 {
			gaugeMbps = upMbps
		}
	} else if sw.LastResult != nil {
		gaugePhase = sw.LastResult.Phase
		gaugeMbps = downMbps
	}

	cardBorder := p.Border
	if sw.Running {
		cardBorder = p.BorderAccent
	}

	ui.Column(c).FillWidth().Padding(12, 14).Gap(10).Radius(12).
		Background(p.Card).Border(1, cardBorder).Shadow(0, 2, 8, 0, p.ShadowCard).Children(func() {
		// 驾驶舱顶部状态栏
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconBolt).Size(14, 14).TextColor(p.Cyan).Shrink(0)
			ui.Text(c, i18n.T("t_speedtest_cockpit_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			if sw.Running {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, firstNonEmpty(sw.StageLabel, i18n.T("t_speedtest_status_running")))
			} else if sw.StageLabel != "" {
				bg, fg := p.SuccessSoft, p.Success
				if sw.Phase == netcheck.PhaseError {
					bg, fg = p.DangerSoft, p.Danger
				} else if sw.Phase == netcheck.PhaseCanceled {
					bg, fg = p.WarningSoft, p.Warning
				}
				uikit.RenderBadge(c, p, bg, fg, sw.StageLabel)
			}
			ui.Spacer(c)
			if serverEdge != "" {
				ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
					uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.Tf("t_speedtest_tag_edge", i18n.Args{"edge": serverEdge}))
				})
			}
			if clientIP != "" {
				ipDisp := clientIP
				if m.privacyMask() {
					ipDisp = netcheck.MaskIPPrivacy(ipDisp)
				}
				ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
					uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_speedtest_tag_ip", i18n.Args{"ip": ipDisp}))
				})
			}
			if downBytes > 0 || upBytes > 0 {
				totalMB := float64(downBytes+upBytes) / (1 << 20)
				uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_speedtest_tag_traffic", i18n.Args{"mb": fmt.Sprintf("%.1f", totalMB)}))
			}
		})

		ui.Box(c).FillWidth().Height(1).Background(p.Border)

		// 主双栏驾驶舱区
		ui.Row(c).FillWidth().Gap(14).AlignItems(ui.Stretch).Children(func() {
			// 左侧：240° 赛博矢量测速仪表盘
			ui.Column(c).Shrink(0).Center().Children(func() {
				uikit.RenderSpeedometerGauge(c, p, gaugeMbps, uikit.SpeedPhase(gaugePhase), sw.Running, m.StartSpeedTestAsync, m.CancelSpeedTest)
			})

			// 中间极细分隔线
			ui.Box(c).Width(1).Height(256).AlignSelf(ui.Center).Background(p.Border).Shrink(0)

			// 右侧：2x2 紧凑 HUD 遥测卡片 + 实时平滑面积波形图
			ui.Column(c).Grow(1).MinWidth(0).Gap(10).Justify(ui.SpaceBetween).Children(func() {
				pingVal, pingSub := "--", i18n.T("t_speedtest_hud_waiting")
				if pingMs > 0 {
					pingVal = fmt.Sprintf("%.1f ms", pingMs)
					pingSub = i18n.Tf("t_speedtest_hud_min_ping", i18n.Args{"ms": fmt.Sprintf("%.1f", minPingMs)})
				}
				jitterVal, jitterSub := "--", i18n.T("t_speedtest_hud_jitter_default")
				if pingMs > 0 {
					jitterVal = fmt.Sprintf("%.1f ms", jitterMs)
					if jitterMs < 5 {
						jitterSub = i18n.T("t_speedtest_hud_jitter_great")
					} else if jitterMs < 20 {
						jitterSub = i18n.T("t_speedtest_hud_jitter_good")
					} else {
						jitterSub = i18n.T("t_speedtest_hud_jitter_high")
					}
				}
				downVal, downSub := "--", i18n.T("t_speedtest_hud_down_default")
				if downMbps > 0 {
					downVal = fmt.Sprintf("%.1f Mbps", downMbps)
					downSub = i18n.Tf("t_speedtest_hud_throughput_sub", i18n.Args{
						"mbs":  fmt.Sprintf("%.1f", downMbps/8.0),
						"peak": fmt.Sprintf("%.1f", peakDownMbps),
					})
				}
				upVal, upSub, upCol := "--", i18n.T("t_speedtest_hud_up_unsupported"), p.TextMuted
				if supportsUp {
					upSub = i18n.T("t_speedtest_hud_up_default")
					upCol = p.Purple
					if upMbps > 0 {
						upVal = fmt.Sprintf("%.1f Mbps", upMbps)
						upSub = i18n.Tf("t_speedtest_hud_throughput_sub", i18n.Args{
							"mbs":  fmt.Sprintf("%.1f", upMbps/8.0),
							"peak": fmt.Sprintf("%.1f", peakUpMbps),
						})
					}
				}

				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						m.renderCockpitHUDTile(c, p, i18n.T("t_speedtest_hud_ping_title"), pingVal, pingSub, p.Accent)
						m.renderCockpitHUDTile(c, p, i18n.T("t_speedtest_hud_jitter_title"), jitterVal, jitterSub, p.Cyan)
					})
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						m.renderCockpitHUDTile(c, p, i18n.T("t_speedtest_hud_down_title"), downVal, downSub, p.Success)
						m.renderCockpitHUDTile(c, p, i18n.T("t_speedtest_hud_up_title"), upVal, upSub, upCol)
					})
				})

				// 实时面积遥测波形区
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					maxMbps := 20.0
					for _, s := range samples {
						if s.Mbps > maxMbps {
							maxMbps = s.Mbps
						}
					}
					ui.Row(c).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
						ui.Text(c, i18n.T("t_speedtest_chart_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text)
						ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
							ui.Box(c).Size(7, 7).Radius(99).Background(ui.Hex("#10B981"))
							ui.Text(c, i18n.T("t_speedtest_chart_legend_down")).FontSize(p.FS(10)).TextColor(p.TextMuted)
						})
						ui.Row(c).AlignItems(ui.Center).Gap(4).Children(func() {
							ui.Box(c).Size(7, 7).Radius(99).Background(ui.Hex("#A855F7"))
							ui.Text(c, i18n.T("t_speedtest_chart_legend_up")).FontSize(p.FS(10)).TextColor(p.TextMuted)
						})
						ui.Text(c, i18n.Tf("t_speedtest_chart_scale", i18n.Args{"mbps": fmt.Sprintf("%.0f", uikit.NiceChartMax(maxMbps))})).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).Direction(ui.LeftToRight)
						ui.Spacer(c)
						if sw.Running {
							uikit.RenderCompactSpeedProgress(c, p, sw.Progress)
							ui.Textf(c, "%d%%", int(uikit.Clamp01Float32(sw.Progress)*100)).FontSize(p.FS(10)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Accent).Direction(ui.LeftToRight)
						}
					})
					conv := make([]uikit.SpeedSample, len(samples))
					for i, s := range samples {
						conv[i] = uikit.SpeedSample{Mbps: s.Mbps, Phase: uikit.SpeedPhase(s.Phase)}
					}
					uikit.RenderSpeedAreaChart(c, p, conv, sw.Running)
				})
			})
		})
	})
}

func (m *Module) renderCockpitHUDTile(c *ui.Context, p uikit.Palette, title, value, sub string, accent ui.Color) {
	ui.Row(c).Grow(1).MinWidth(0).Padding(8, 10).Gap(9).Radius(9).
		Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
		// 左侧赛博霓虹竖光条
		ui.Box(c).Width(3).Height(32).Radius(99).Background(accent).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, title).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.TextMuted).SingleLine()
			ui.Text(c, value).FontSize(p.FS(16)).FontWeight(p.MonoFW(700)).Font(p.Mono()).FontFeatures("tnum").TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
			ui.Text(c, sub).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine()
		})
	})
}

func (m *Module) renderDualComparisonCard(c *ui.Context, p uikit.Palette, comp netcheck.DualSpeedComparison) {
	nodeLabel := speedNodeDisplayName(comp.Direct.NodeID, comp.NodeName)
	ui.Column(c).FillWidth().Padding(11, 14).Gap(8).Radius(11).
		Background(p.Card).Border(1, p.BorderAccent).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconSwitch).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_speedtest_dual_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, nodeLabel)
			if comp.Direct.DownloadMbps > 0 && comp.Proxy.DownloadMbps > 0 {
				ratio := comp.Proxy.DownloadMbps / comp.Direct.DownloadMbps
				if ratio >= 1.05 {
					uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_speedtest_dual_proxy_faster", i18n.Args{"ratio": fmt.Sprintf("%.2f", ratio)}))
				} else if ratio <= 0.95 {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_speedtest_dual_direct_faster", i18n.Args{"ratio": fmt.Sprintf("%.2f", 1.0/ratio)}))
				} else {
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_speedtest_dual_similar_speed"))
				}
			}
			if comp.Direct.PingMs > 0 && comp.Proxy.PingMs > 0 {
				diff := comp.Direct.PingMs - comp.Proxy.PingMs
				if diff > 5 {
					uikit.RenderBadge(c, p, p.CyanSoft, p.Cyan, i18n.Tf("t_speedtest_dual_proxy_lower_ping", i18n.Args{"ms": fmt.Sprintf("%.0f", diff)}))
				} else if diff < -5 {
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_speedtest_dual_direct_lower_ping", i18n.Args{"ms": fmt.Sprintf("%.0f", -diff)}))
				}
			}
			ui.Spacer(c)
			if uikit.RenderIconButton(c, p, "dual-close", uikit.IconClose, i18n.T("t_speedtest_dual_close_tip"), false) {
				m.speedWS.DualResult = nil
			}
		})

		ui.Row(c).Gap(10).Children(func() {
			m.renderDualSideBox(c, p, i18n.T("t_speedtest_dual_direct_channel"), comp.Direct, p.SurfaceSub, p.TextSecondary)
			proxyTitle := i18n.T("t_speedtest_dual_proxy_channel")
			if safeProxy := redactProxyForDisplay(comp.Proxy.EffectiveProxy); safeProxy != "" {
				proxyTitle = i18n.Tf("t_speedtest_dual_proxy_channel_addr", i18n.Args{"proxy": safeProxy})
			}
			m.renderDualSideBox(c, p, proxyTitle, comp.Proxy, p.AccentSoft, p.Accent)
		})
	})
}

func (m *Module) renderDualSideBox(c *ui.Context, p uikit.Palette, title string, r netcheck.SpeedResult, bg ui.Color, accent ui.Color) {
	ui.Column(c).Grow(1).MinWidth(0).Padding(9, 12).Gap(5).Radius(9).Background(bg).Border(1, p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, title).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(accent).Grow(1).SingleLine()
			if r.ServerEdge != "" {
				ui.Box(c).Direction(ui.LeftToRight).Shrink(0).Children(func() {
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, r.ServerEdge)
				})
			}
		})
		if r.Phase != netcheck.PhaseDone && r.ErrorMsg != "" {
			ui.Text(c, r.ErrorMsg).FontSize(p.FS(11)).TextColor(p.Danger)
			return
		}
		ui.Row(c).Gap(14).Wrap().Children(func() {
			ui.Text(c, i18n.Tf("t_speedtest_dual_ping_jitter", i18n.Args{
				"ping":   fmt.Sprintf("%.1f", r.PingMs),
				"jitter": fmt.Sprintf("%.1f", r.JitterMs),
			})).FontSize(p.FS(11.5)).FontFeatures("tnum").TextColor(p.Text)
			ui.Text(c, i18n.Tf("t_speedtest_dual_down_metric", i18n.Args{
				"mbps": fmt.Sprintf("%.1f", r.DownloadMbps),
				"mbs":  fmt.Sprintf("%.1f", r.DownloadMbps/8.0),
			})).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Success)
			if r.SupportsUpload && r.UploadMbps > 0 {
				ui.Text(c, i18n.Tf("t_speedtest_dual_up_metric", i18n.Args{"mbps": fmt.Sprintf("%.1f", r.UploadMbps)})).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Purple)
			}
		})
	})
}

func (m *Module) renderSpeedHistoryCard(c *ui.Context, p uikit.Palette) {
	hist := m.speedWS.History
	ui.Column(c).FillWidth().Padding(11, 14).Gap(8).Radius(11).
		Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Icon(c, uikit.IconHistory).Size(14, 14).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_speedtest_history_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_speedtest_history_count_badge", i18n.Args{"count": len(hist)}))
			ui.Spacer(c)
			if len(hist) > 0 {
				if uikit.RenderPillButton(c, p, "sph-clear", uikit.IconTrash, i18n.T("t_speedtest_btn_clear_history"), false) {
					m.RequestClearSpeedHistory()
				}
			}
		})

		if len(hist) == 0 {
			ui.Row(c).Padding(14, 0).Center().Children(func() {
				ui.Text(c, i18n.T("t_speedtest_history_empty")).
					FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			})
			return
		}

		// 计算历史最高下行用于绘制相对带宽柱条
		maxHistDown := 100.0
		for _, r := range hist {
			if r.DownloadMbps > maxHistDown {
				maxHistDown = r.DownloadMbps
			}
		}

		for i, r := range hist {
			idx := i
			rec := r
			ui.Row(c.Key(fmt.Sprintf("sph-%d-%d", rec.ID, idx))).FillWidth().Padding(7, 10).Gap(10).Radius(8).
				Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				// 时间与节点
				ui.Column(c).Width(m.kvLabelWidth(154, 174)).Shrink(0).Gap(1).Children(func() {
					ui.Text(c, speedNodeDisplayName(rec.NodeID, rec.NodeName)).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
					ui.Text(c, m.formatShortTime(rec.TimestampMs)+" · "+speedPresetLabel(rec.Preset)).
						FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
				})

				// 通道标签（代理 / 直连）
				if rec.EffectiveProxy != "" {
					uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.T("t_speedtest_tag_proxy"))
				} else {
					uikit.RenderTinyTag(c, p, p.Card, p.TextSecondary, i18n.T("t_speedtest_tag_direct"))
				}
				if rec.DualGroupID != "" {
					uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_speedtest_tag_dual"))
				}

				// Ping / 抖动
				ui.Textf(c, "%.0fms / ±%.0f", rec.PingMs, rec.JitterMs).Width(88).Shrink(0).
					FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()

				// 下行速率 + 直观比例条
				ui.Column(c).Grow(1).MinWidth(110).Gap(3).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Direction(ui.LeftToRight).Children(func() {
						ui.Textf(c, "↓ %.1f Mbps", rec.DownloadMbps).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).FontFeatures("tnum").TextColor(p.Success).SingleLine()
						ui.Textf(c, "(%.1f MB/s)", rec.DownloadMbps/8.0).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
					})
					barFrac := float32(rec.DownloadMbps / maxHistDown)
					if barFrac < 0.05 {
						barFrac = 0.05
					}
					if barFrac > 1 {
						barFrac = 1
					}
					ui.Box(c).FillWidth().Height(4).Radius(99).Background(p.Card).Clip().Children(func() {
						ui.Box(c).WidthPercent(barFrac * 100).FillHeight().Radius(99).Background(p.Success)
					})
				})

				// 上行速率
				upTxt := "↑ --"
				upCol := p.TextMuted
				if rec.UploadMbps > 0 {
					upTxt = fmt.Sprintf("↑ %.1f Mbps", rec.UploadMbps)
					upCol = p.Purple
				}
				ui.Text(c, upTxt).Width(92).Shrink(0).FontSize(p.FS(11)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(upCol).Direction(ui.LeftToRight).SingleLine()

				// 复制与删除
				uikit.RenderCopyIconButton(c, p, fmt.Sprintf("sph-cp-%d-%d", rec.ID, idx), i18n.T("t_speedtest_copy_single_report"), netcheck.FormatSpeedReport(rec), m.copyTextToClipboard)
				if uikit.RenderIconButton(c, p, fmt.Sprintf("sph-del-%d-%d", rec.ID, idx), uikit.IconTrash, i18n.T("t_speedtest_btn_delete_record_tip"), false) {
					m.DeleteSpeedRecordAsync(rec.ID, idx)
				}
			})
		}
	})
}
