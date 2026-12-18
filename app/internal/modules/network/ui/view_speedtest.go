package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo/style"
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

type speedGaugeKey struct {
	running   bool
	phase     netcheck.SpeedPhase
	mbpsTenth int
	locale    string
}

type speedChartKey struct {
	running       bool
	samplesLen    int
	lastMbpsTenth int
	lastPhase     netcheck.SpeedPhase
}

type speedDualKey struct {
	has         bool
	groupID     string
	createdNs   int64
	privacyMask bool
	locale      string
}

type speedHistoryKey struct {
	ver    uint64
	count  int
	locale string
}

type speedMetricsSnapshot struct {
	pingMs, minPingMs, jitterMs float64
	downMbps, peakDownMbps      float64
	upMbps, peakUpMbps          float64
	downBytes, upBytes          int64
	serverEdge, clientIP        string
	supportsUp                  bool
	samples                     []netcheck.SpeedSample
}

func (m *Module) currentSpeedMetrics() speedMetricsSnapshot {
	sw := &m.speedWS
	snap := speedMetricsSnapshot{supportsUp: true}
	if n, ok := netcheck.FindSpeedNode(sw.NodeID); ok {
		snap.supportsUp = n.SupportsUpload
	} else if sw.NodeID == "custom" {
		snap.supportsUp = false
	}
	if sw.Running {
		snap.pingMs = sw.Live.PingMs
		snap.minPingMs = sw.Live.MinPingMs
		snap.jitterMs = sw.Live.JitterMs
		snap.downMbps = sw.Live.DownloadMbps
		snap.peakDownMbps = sw.Live.PeakDownMbps
		snap.upMbps = sw.Live.UploadMbps
		snap.peakUpMbps = sw.Live.PeakUpMbps
		snap.downBytes = sw.Live.DownloadedBytes
		snap.upBytes = sw.Live.UploadedBytes
		snap.serverEdge = sw.Live.ServerEdge
		snap.clientIP = sw.Live.ClientIP
		snap.samples = sw.Live.Samples
	} else if sw.LastResult != nil {
		lr := sw.LastResult
		snap.pingMs = lr.PingMs
		snap.minPingMs = lr.MinPingMs
		snap.jitterMs = lr.JitterMs
		snap.downMbps = lr.DownloadMbps
		snap.peakDownMbps = lr.PeakDownMbps
		snap.upMbps = lr.UploadMbps
		snap.peakUpMbps = lr.PeakUpMbps
		snap.downBytes = lr.DownloadedBytes
		snap.upBytes = lr.UploadedBytes
		snap.serverEdge = lr.ServerEdge
		snap.clientIP = lr.ClientIP
		snap.supportsUp = lr.SupportsUpload
		snap.samples = lr.Samples
		if len(snap.samples) == 0 {
			snap.samples = sw.Live.Samples
		}
	}
	return snap
}

func (m *Module) renderSpeedTestTab(p uikit.Palette) {
	sw := &m.speedWS
	nodes := netcheck.BuiltinSpeedNodes()

	ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(style.Gap(10), style.Padding(0, 2, 16, 0)).Children(func() {
			// 1. 测速节点、档位与操作控制卡（外壳稳定挂载一次）
			ui.Column().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(8), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				// 节点选择行
				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_speedtest_label_node")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.NoShrink(true))
					ui.DynamicOn(func() struct {
						nodeID string
						locale string
					} {
						m.speedRev.Track()
						return struct {
							nodeID string
							locale string
						}{nodeID: sw.NodeID, locale: m.effectiveLocale()}
					}, func(k struct {
						nodeID string
						locale string
					}) {
						for _, n := range nodes {
							nodeItem := n
							nodeName := speedNodeDisplayName(nodeItem.ID, nodeItem.Name)
							lbl := nodeName
							if nodeItem.SupportsUpload {
								lbl = i18n.Tf("t_speedtest_node_duplex_label", i18n.Args{"name": nodeName})
							}
							uikit.RenderToggleChip(p, "spn-"+nodeItem.ID, lbl, k.nodeID == nodeItem.ID, func() {
								if !sw.Running {
									sw.NodeID = nodeItem.ID
									m.speedRev.Bump()
								} else {
									uikit.MarkScopedUpdate()
								}
							})
						}
						uikit.RenderToggleChip(p, "spn-custom", i18n.T("t_speedtest_node_custom"), k.nodeID == "custom", func() {
							if !sw.Running {
								sw.NodeID = "custom"
								m.speedRev.Bump()
							} else {
								uikit.MarkScopedUpdate()
							}
						})
					})
				})

				// 自定义测速直链输入行（独立挂载，输入不掉焦点）
				ui.Show(func() bool {
					m.speedRev.Track()
					return sw.NodeID == "custom"
				}, func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Text(i18n.T("t_speedtest_label_custom_url")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.NoShrink(true))

						box := ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(28), style.Padding(0, 9), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.BorderAccent), style.Align(style.Center)).Direction(ui.LeftToRight)
						box.Children(func() {
							urlSig := bindSyncedStringOn(&m.speedRev, &sw.CustomURL)
							ui.TextInputBase(urlSig).
								Placeholder(i18n.T("t_speedtest_custom_url_placeholder")).
								Password(func() bool {
									m.speedRev.Track()
									return m.privacyMask() && privacy.IsPrivateEndpoint(sw.CustomURL)
								}).
								OnSubmit(uikit.Action(func() {
									if !sw.Running {
										m.StartSpeedTestAsync()
									} else {
										uikit.MarkScopedUpdate()
									}
								})).
								Key("sp-custom-url").
								Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Text)).
								Label(i18n.T("t_speedtest_custom_url_a11y"))
						})
					})
				})

				// 档位切换 + 主操作按钮行
				ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_speedtest_label_preset")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.NoShrink(true))
					ui.DynamicOn(func() struct {
						preset netcheck.SpeedPreset
						locale string
					} {
						m.speedRev.Track()
						return struct {
							preset netcheck.SpeedPreset
							locale string
						}{preset: sw.Preset, locale: m.effectiveLocale()}
					}, func(k struct {
						preset netcheck.SpeedPreset
						locale string
					}) {
						for _, pr := range netcheck.AllSpeedPresets {
							prVal := pr
							uikit.RenderToggleChip(p, "spp-"+string(prVal), speedPresetLabel(prVal), k.preset == prVal, func() {
								if !sw.Running {
									sw.Preset = prVal
									m.speedRev.Bump()
								} else {
									uikit.MarkScopedUpdate()
								}
							})
						}
					})

					ui.Text(func() string {
						m.speedRev.Track()
						return speedPresetHint(sw.Preset)
					}).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true))

					ui.Spacer()

					ui.DynamicOn(func() struct {
						running bool
						hasDual bool
						hasLast bool
						locale  string
					} {
						m.speedRev.Track()
						return struct {
							running bool
							hasDual bool
							hasLast bool
							locale  string
						}{
							running: sw.Running,
							hasDual: sw.DualResult != nil,
							hasLast: sw.LastResult != nil,
							locale:  m.effectiveLocale(),
						}
					}, func(k struct {
						running bool
						hasDual bool
						hasLast bool
						locale  string
					}) {
						if k.running {
							uikit.RenderDangerAction(p, "sp-stop", uikit.IconStop, i18n.T("t_speedtest_btn_stop"), func() {
								m.CancelSpeedTest()
							})
						} else {
							uikit.RenderPillButton(p, "sp-dual", uikit.IconSwitch, i18n.T("t_speedtest_btn_dual"), true, func() {
								m.StartDualSpeedTestAsync()
							})

							if k.hasDual {
								uikit.RenderPillButton(p, "sp-copy-dual", uikit.IconCopy, i18n.T("t_speedtest_btn_copy_dual"), false, func() {
									if sw.DualResult != nil {
										m.copyTextToClipboard(i18n.T("t_speedtest_copy_dual_report"), m.maskReportText(netcheck.FormatDualSpeedReport(*sw.DualResult)))
									}
								})
							} else if k.hasLast {
								uikit.RenderPillButton(p, "sp-copy-one", uikit.IconCopy, i18n.T("t_speedtest_btn_copy_report"), false, func() {
									if sw.LastResult != nil {
										m.copyTextToClipboard(i18n.T("t_speedtest_copy_single_report"), m.maskReportText(netcheck.FormatSpeedReport(*sw.LastResult)))
									}
								})
							}
						}
					})
				})
			})

			// 2. 次世代科技测速驾驶舱（静态外壳 + 零重建 HUD 指标与进度条 + 紧致语义键仪表/波形）
			m.renderSpeedCockpitCard(p)

			// 3. 直连 vs 代理双测对比面板（存在双测结果时自动展示）
			ui.DynamicOn(func() speedDualKey {
				m.speedRev.Track()
				if sw.DualResult == nil {
					return speedDualKey{locale: m.effectiveLocale()}
				}
				return speedDualKey{
					has:         true,
					groupID:     sw.DualResult.GroupID,
					createdNs:   sw.DualResult.CreatedAt.UnixNano(),
					privacyMask: m.privacyMask(),
					locale:      m.effectiveLocale(),
				}
			}, func(k speedDualKey) {
				if k.has && sw.DualResult != nil {
					m.renderDualComparisonCard(p, *sw.DualResult)
				}
			})

			// 4. DuckDB 2.0 LTS 持久化测速历史表（仅历史版本变化时重建）
			ui.DynamicOn(func() speedHistoryKey {
				m.speedRev.Track()
				return speedHistoryKey{
					ver:    sw.HistoryVer,
					count:  len(sw.History),
					locale: m.effectiveLocale(),
				}
			}, func(_ speedHistoryKey) {
				m.renderSpeedHistoryCard(p)
			})
		})
	})
}

func (m *Module) renderSpeedCockpitCard(p uikit.Palette) {
	sw := &m.speedWS

	ui.Column().Style(
		style.Width(style.Fill), style.Padding(12, 14), style.Gap(10), style.Radius(12),
		style.Background(p.Card), style.BorderWidth(1),
		style.BorderColor(func() style.Color {
			m.speedRev.Track()
			if sw.Running {
				return p.BorderAccent
			}
			return p.Border
		}),
		style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: 0, Color: p.ShadowCard}),
	).Children(func() {
		// 驾驶舱顶部状态栏（零重建：状态徽章与 Edge/IP/Traffic 标签均通过 Show + Text(fn) 更新）
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Cyan), style.NoShrink(true))
			ui.Text(i18n.T("t_speedtest_cockpit_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))

			ui.Show(func() bool {
				m.speedRev.Track()
				return sw.Running || sw.StageLabel != ""
			}, func() {
				ui.Row().Style(
					style.Padding(3, 8), style.Radius(99), style.Align(style.Center), style.NoShrink(true),
					style.Background(func() style.Color {
						m.speedRev.Track()
						if sw.Running {
							return p.AccentSoft
						}
						if sw.Phase == netcheck.PhaseError {
							return p.DangerSoft
						}
						if sw.Phase == netcheck.PhaseCanceled {
							return p.WarningSoft
						}
						return p.SuccessSoft
					}),
				).Children(func() {
					ui.Text(func() string {
						m.speedRev.Track()
						if sw.Running {
							return firstNonEmpty(sw.StageLabel, i18n.T("t_speedtest_status_running"))
						}
						return sw.StageLabel
					}).Style(
						style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.SingleLine(true),
						style.TextColor(func() style.Color {
							m.speedRev.Track()
							if sw.Running {
								return p.Accent
							}
							if sw.Phase == netcheck.PhaseError {
								return p.Danger
							}
							if sw.Phase == netcheck.PhaseCanceled {
								return p.Warning
							}
							return p.Success
						}),
					)
				})
			})

			ui.Spacer()

			ui.Show(func() bool {
				m.speedRev.Track()
				return m.currentSpeedMetrics().serverEdge != ""
			}, func() {
				ui.Row().Direction(ui.LeftToRight).Style(style.Padding(2, 6), style.Radius(5), style.Background(p.CyanSoft), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						m.speedRev.Track()
						return i18n.Tf("t_speedtest_tag_edge", i18n.Args{"edge": m.currentSpeedMetrics().serverEdge})
					}).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Cyan), style.SingleLine(true))
				})
			})

			ui.Show(func() bool {
				m.speedRev.Track()
				return m.currentSpeedMetrics().clientIP != ""
			}, func() {
				ui.Row().Direction(ui.LeftToRight).Style(style.Padding(2, 6), style.Radius(5), style.Background(p.SurfaceSub), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						m.speedRev.Track()
						ipDisp := m.currentSpeedMetrics().clientIP
						if m.privacyMask() {
							ipDisp = netcheck.MaskIPPrivacy(ipDisp)
						}
						return i18n.Tf("t_speedtest_tag_ip", i18n.Args{"ip": ipDisp})
					}).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
			})

			ui.Show(func() bool {
				m.speedRev.Track()
				snap := m.currentSpeedMetrics()
				return snap.downBytes > 0 || snap.upBytes > 0
			}, func() {
				ui.Row().Style(style.Padding(2, 6), style.Radius(5), style.Background(p.SurfaceSub), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						m.speedRev.Track()
						snap := m.currentSpeedMetrics()
						totalMB := float64(snap.downBytes+snap.upBytes) / (1 << 20)
						return i18n.Tf("t_speedtest_tag_traffic", i18n.Args{"mb": fmt.Sprintf("%.1f", totalMB)})
					}).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
				})
			})
		})

		ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(p.Border))

		// 主双栏驾驶舱区
		ui.Row().Style(style.Width(style.Fill), style.Gap(14), style.Align(style.Stretch)).Children(func() {
			// 左侧：240° 赛博矢量测速仪表盘（紧致语义键，仅读数/阶段变化时更新仪表）
			ui.Column().Style(style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				ui.DynamicOn(func() speedGaugeKey {
					m.speedRev.Track()
					snap := m.currentSpeedMetrics()
					gaugePhase := sw.Phase
					gaugeMbps := 0.0
					if sw.Running {
						gaugeMbps = sw.CurrentMbps
						if gaugePhase == netcheck.PhaseDownload && gaugeMbps <= 0 {
							gaugeMbps = snap.downMbps
						} else if gaugePhase == netcheck.PhaseUpload && gaugeMbps <= 0 {
							gaugeMbps = snap.upMbps
						}
					} else if sw.LastResult != nil {
						gaugePhase = sw.LastResult.Phase
						gaugeMbps = snap.downMbps
					}
					return speedGaugeKey{
						running:   sw.Running,
						phase:     gaugePhase,
						mbpsTenth: int(gaugeMbps*10 + 0.5),
						locale:    m.effectiveLocale(),
					}
				}, func(k speedGaugeKey) {
					uikit.RenderSpeedometerGauge(p, float64(k.mbpsTenth)/10.0, uikit.SpeedPhase(k.phase), k.running, uikit.Action(m.StartSpeedTestAsync), uikit.Action(m.CancelSpeedTest))
				})
			})

			// 中间极细分隔线
			ui.Box().Style(style.Width(1), style.Height(256), style.AlignSelf(style.Center), style.Background(p.Border), style.NoShrink(true))

			// 右侧：2x2 零重建 HUD 遥测卡片 + 实时平滑面积波形图
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(10), style.Justify(style.SpaceBetween)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						m.renderReactiveCockpitHUDTile(p, i18n.T("t_speedtest_hud_ping_title"),
							func() string {
								m.speedRev.Track()
								if snap := m.currentSpeedMetrics(); snap.pingMs > 0 {
									return fmt.Sprintf("%.1f ms", snap.pingMs)
								}
								return "--"
							},
							func() string {
								m.speedRev.Track()
								if snap := m.currentSpeedMetrics(); snap.pingMs > 0 {
									return i18n.Tf("t_speedtest_hud_min_ping", i18n.Args{"ms": fmt.Sprintf("%.1f", snap.minPingMs)})
								}
								return i18n.T("t_speedtest_hud_waiting")
							},
							p.Accent, nil,
						)
						m.renderReactiveCockpitHUDTile(p, i18n.T("t_speedtest_hud_jitter_title"),
							func() string {
								m.speedRev.Track()
								if snap := m.currentSpeedMetrics(); snap.pingMs > 0 {
									return fmt.Sprintf("%.1f ms", snap.jitterMs)
								}
								return "--"
							},
							func() string {
								m.speedRev.Track()
								snap := m.currentSpeedMetrics()
								if snap.pingMs <= 0 {
									return i18n.T("t_speedtest_hud_jitter_default")
								}
								if snap.jitterMs < 5 {
									return i18n.T("t_speedtest_hud_jitter_great")
								}
								if snap.jitterMs < 20 {
									return i18n.T("t_speedtest_hud_jitter_good")
								}
								return i18n.T("t_speedtest_hud_jitter_high")
							},
							p.Cyan, nil,
						)
					})
					ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
						m.renderReactiveCockpitHUDTile(p, i18n.T("t_speedtest_hud_down_title"),
							func() string {
								m.speedRev.Track()
								if snap := m.currentSpeedMetrics(); snap.downMbps > 0 {
									return fmt.Sprintf("%.1f Mbps", snap.downMbps)
								}
								return "--"
							},
							func() string {
								m.speedRev.Track()
								if snap := m.currentSpeedMetrics(); snap.downMbps > 0 {
									return i18n.Tf("t_speedtest_hud_throughput_sub", i18n.Args{
										"mbs":  fmt.Sprintf("%.1f", snap.downMbps/8.0),
										"peak": fmt.Sprintf("%.1f", snap.peakDownMbps),
									})
								}
								return i18n.T("t_speedtest_hud_down_default")
							},
							p.Success, nil,
						)
						m.renderReactiveCockpitHUDTile(p, i18n.T("t_speedtest_hud_up_title"),
							func() string {
								m.speedRev.Track()
								snap := m.currentSpeedMetrics()
								if snap.supportsUp && snap.upMbps > 0 {
									return fmt.Sprintf("%.1f Mbps", snap.upMbps)
								}
								return "--"
							},
							func() string {
								m.speedRev.Track()
								snap := m.currentSpeedMetrics()
								if !snap.supportsUp {
									return i18n.T("t_speedtest_hud_up_unsupported")
								}
								if snap.upMbps > 0 {
									return i18n.Tf("t_speedtest_hud_throughput_sub", i18n.Args{
										"mbs":  fmt.Sprintf("%.1f", snap.upMbps/8.0),
										"peak": fmt.Sprintf("%.1f", snap.peakUpMbps),
									})
								}
								return i18n.T("t_speedtest_hud_up_default")
							},
							p.Purple,
							func() style.Color {
								m.speedRev.Track()
								if m.currentSpeedMetrics().supportsUp {
									return p.Purple
								}
								return p.TextMuted
							},
						)
					})
				})

				// 实时面积遥测波形区（标题/量程/进度条零重建，仅波形画布紧致绑定样本键）
				ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
						ui.Text(i18n.T("t_speedtest_chart_title")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
						ui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
							ui.Box().Style(uikit.SizeAttr(7, 7), style.Radius(99), style.Background(style.Hex("#10B981")))
							ui.Text(i18n.T("t_speedtest_chart_legend_down")).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted))
						})
						ui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
							ui.Box().Style(uikit.SizeAttr(7, 7), style.Radius(99), style.Background(style.Hex("#A855F7")))
							ui.Text(i18n.T("t_speedtest_chart_legend_up")).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted))
						})

						ui.Text(func() string {
							m.speedRev.Track()
							maxMbps := 20.0
							for _, smp := range m.currentSpeedMetrics().samples {
								if smp.Mbps > maxMbps {
									maxMbps = smp.Mbps
								}
							}
							return i18n.Tf("t_speedtest_chart_scale", i18n.Args{"mbps": fmt.Sprintf("%.0f", uikit.NiceChartMax(maxMbps))})
						}).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
						ui.Spacer()

						ui.Show(func() bool {
							m.speedRev.Track()
							return sw.Running
						}, func() {
							ui.Box().Style(style.Width(72), style.Height(5), style.Radius(99), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip), style.NoShrink(true)).Children(func() {
								ui.Box().Style(style.Width(func() style.Length {
									m.speedRev.Track()
									return style.Percent(uikit.Clamp01Float32(sw.Progress) * 100)
								}), style.Height(style.Fill), style.Radius(99), style.Background(p.Accent))
							})
							ui.Text(func() string {
								m.speedRev.Track()
								return fmt.Sprintf("%d%%", int(uikit.Clamp01Float32(sw.Progress)*100))
							}).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Accent)).Direction(ui.LeftToRight)
						})
					})

					ui.DynamicOn(func() speedChartKey {
						m.speedRev.Track()
						samples := m.currentSpeedMetrics().samples
						k := speedChartKey{running: sw.Running, samplesLen: len(samples)}
						if n := len(samples); n > 0 {
							k.lastMbpsTenth = int(samples[n-1].Mbps*10 + 0.5)
							k.lastPhase = samples[n-1].Phase
						}
						return k
					}, func(k speedChartKey) {
						conv := sw.convertedChartSamples(m.currentSpeedMetrics().samples)
						uikit.RenderSpeedAreaChart(p, conv, k.running)
					})
				})
			})
		})
	})
}

func (m *Module) renderReactiveCockpitHUDTile(p uikit.Palette, title string, valueFn, subFn func() string, staticAccent style.Color, accentFn func() style.Color) {
	ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Padding(8, 10), style.Gap(9), style.Radius(9), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
		// 左侧赛博霓虹竖光条
		bgAttr := style.Background(staticAccent)
		if accentFn != nil {
			bgAttr = style.Background(accentFn)
		}
		ui.Box().Style(style.Width(3), style.Height(32), style.Radius(99), bgAttr, style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
			ui.Text(title).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.SingleLine(true))
			ui.Text(valueFn).Style(style.FontSize(p.FS(16)), style.FontWeight(style.Weight(p.MonoFW(700))), style.Font(p.Mono()), style.FontFeatures("tnum"), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
			ui.Text(subFn).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true))
		})
	})
}

func (m *Module) renderDualComparisonCard(p uikit.Palette, comp netcheck.DualSpeedComparison) {
	nodeLabel := speedNodeDisplayName(comp.Direct.NodeID, comp.NodeName)

	ui.Column().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(8), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.BorderAccent), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconSwitch).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))

			ui.Text(i18n.T("t_speedtest_dual_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			uikit.RenderBadge(p, p.AccentSoft, p.Accent, nodeLabel)
			if comp.Direct.DownloadMbps > 0 && comp.Proxy.DownloadMbps > 0 {
				ratio := comp.Proxy.DownloadMbps / comp.Direct.DownloadMbps
				if ratio >= 1.05 {
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_speedtest_dual_proxy_faster", i18n.Args{"ratio": fmt.Sprintf("%.2f", ratio)}))
				} else if ratio <= 0.95 {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_speedtest_dual_direct_faster", i18n.Args{"ratio": fmt.Sprintf("%.2f", 1.0/ratio)}))
				} else {
					uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_speedtest_dual_similar_speed"))
				}
			}
			if comp.Direct.PingMs > 0 && comp.Proxy.PingMs > 0 {
				diff := comp.Direct.PingMs - comp.Proxy.PingMs
				if diff > 5 {
					uikit.RenderBadge(p, p.CyanSoft, p.Cyan, i18n.Tf("t_speedtest_dual_proxy_lower_ping", i18n.Args{"ms": fmt.Sprintf("%.0f", diff)}))
				} else if diff < -5 {
					uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_speedtest_dual_direct_lower_ping", i18n.Args{"ms": fmt.Sprintf("%.0f", -diff)}))
				}
			}
			ui.Spacer()
			uikit.RenderIconButton(p, "dual-close", uikit.IconClose, i18n.T("t_speedtest_dual_close_tip"), false, func() {
				m.speedWS.DualResult = nil
				m.speedRev.Bump()
			})

		})

		ui.Row().Style(style.Gap(10)).Children(func() {
			m.renderDualSideBox(p, i18n.T("t_speedtest_dual_direct_channel"), comp.Direct, p.SurfaceSub, p.TextSecondary)
			proxyTitle := i18n.T("t_speedtest_dual_proxy_channel")
			if safeProxy := m.maskEndpoint(redactProxyForDisplay(comp.Proxy.EffectiveProxy)); safeProxy != "" {
				proxyTitle = i18n.Tf("t_speedtest_dual_proxy_channel_addr", i18n.Args{"proxy": safeProxy})
			}
			m.renderDualSideBox(p, proxyTitle, comp.Proxy, p.AccentSoft, p.Accent)
		})
	})
}

func (m *Module) renderDualSideBox(p uikit.Palette, title string, r netcheck.SpeedResult, bg style.Color, accent style.Color) {

	ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Padding(9, 12), style.Gap(5), style.Radius(9), style.Background(bg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {

			ui.Text(title).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(accent), style.Grow(1), style.SingleLine(true))
			if r.ServerEdge != "" {
				ui.Box().Direction(ui.LeftToRight).Style(style.NoShrink(true)).Children(func() {
					uikit.RenderTinyTag(p, p.Card, p.TextSecondary, r.ServerEdge)
				})
			}
		})
		if r.Phase != netcheck.PhaseDone && r.ErrorMsg != "" {

			ui.Text(r.ErrorMsg).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger))
			return
		}
		ui.Row().Style(style.Gap(14), style.Wrap(true)).Children(func() {

			ui.Text(i18n.Tf("t_speedtest_dual_ping_jitter", i18n.Args{
				"ping":   fmt.Sprintf("%.1f", r.PingMs),
				"jitter": fmt.Sprintf("%.1f", r.JitterMs),
			})).Style(style.FontSize(p.FS(11.5)), style.FontFeatures("tnum"), style.TextColor(p.Text))

			ui.Text(i18n.Tf("t_speedtest_dual_down_metric", i18n.Args{
				"mbps": fmt.Sprintf("%.1f", r.DownloadMbps),
				"mbs":  fmt.Sprintf("%.1f", r.DownloadMbps/8.0),
			})).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Success))
			if r.SupportsUpload && r.UploadMbps > 0 {

				ui.Text(i18n.Tf("t_speedtest_dual_up_metric", i18n.Args{"mbps": fmt.Sprintf("%.1f", r.UploadMbps)})).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Purple))
			}
		})
	})
}

func (m *Module) renderSpeedHistoryCard(p uikit.Palette) {
	hist := m.speedWS.History

	ui.Column().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(8), style.Radius(11), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))

			ui.Text(i18n.T("t_speedtest_history_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
			uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_speedtest_history_count_badge", i18n.Args{"count": len(hist)}))
			ui.Spacer()
			if len(hist) > 0 {
				uikit.RenderPillButton(p, "sph-clear", uikit.IconTrash, i18n.T("t_speedtest_btn_clear_history"), false, func() {
					m.RequestClearSpeedHistory()
				})

			}
		})

		if len(hist) == 0 {
			ui.Row().Style(style.Padding(14, 0), style.Align(style.Center), style.Justify(style.Center)).Children(func() {

				ui.Text(i18n.T("t_speedtest_history_empty")).
					Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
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

			ui.Row().Key(fmt.Sprintf("sph-%d-%d", rec.ID, idx)).Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(10), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
				// 时间与节点

				ui.Column().Style(style.Width(m.kvLabelWidth(154, 174)), style.NoShrink(true), style.Gap(1)).Children(func() {

					ui.Text(speedNodeDisplayName(rec.NodeID, rec.NodeName)).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))

					ui.Text(m.formatShortTime(rec.TimestampMs)+" · "+speedPresetLabel(rec.Preset)).
						Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
				})

				// 通道标签（代理 / 直连）
				if rec.EffectiveProxy != "" {
					uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_speedtest_tag_proxy"))
				} else {
					uikit.RenderTinyTag(p, p.Card, p.TextSecondary, i18n.T("t_speedtest_tag_direct"))
				}
				if rec.DualGroupID != "" {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_speedtest_tag_dual"))
				}

				// Ping / 抖动

				ui.Textf("%.0fms / ±%.0f", rec.PingMs, rec.JitterMs).Style(style.Width(88), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)

				// 下行速率 + 直观比例条
				ui.Column().Style(style.Grow(1), style.MinWidth(110), style.Gap(3)).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(6)).Direction(ui.LeftToRight).Children(func() {

						ui.Textf("↓ %.1f Mbps", rec.DownloadMbps).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.FontFeatures("tnum"), style.TextColor(p.Success), style.SingleLine(true))

						ui.Textf("(%.1f MB/s)", rec.DownloadMbps/8.0).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
					})
					barFrac := float32(rec.DownloadMbps / maxHistDown)
					if barFrac < 0.05 {
						barFrac = 0.05
					}
					if barFrac > 1 {
						barFrac = 1
					}

					ui.Box().Style(style.Width(style.Fill), style.Height(4), style.Radius(99), style.Background(p.Card), style.Overflow(style.Clip)).Children(func() {

						ui.Box().Style(style.Width(style.Percent(barFrac*100)), style.Height(style.Fill), style.Radius(99), style.Background(p.Success))
					})
				})

				// 上行速率
				upTxt := "↑ --"
				upCol := p.TextMuted
				if rec.UploadMbps > 0 {
					upTxt = fmt.Sprintf("↑ %.1f Mbps", rec.UploadMbps)
					upCol = p.Purple
				}

				ui.Text(upTxt).Style(style.Width(92), style.NoShrink(true), style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(upCol), style.SingleLine(true)).Direction(ui.LeftToRight)

				// 复制与删除（延迟格式化测速报告：仅在点击按钮时才调用 FormatSpeedReport，避免每帧全量构造字符串）
				renderLazyCopyIconButton(p, fmt.Sprintf("sph-cp-%d-%d", rec.ID, idx), i18n.T("t_speedtest_copy_single_report"), func() string {
					return m.maskReportText(netcheck.FormatSpeedReport(rec))
				}, m.copyTextToClipboard)
				uikit.RenderIconButton(p, fmt.Sprintf("sph-del-%d-%d", rec.ID, idx), uikit.IconTrash, i18n.T("t_speedtest_btn_delete_record_tip"), false, func() {
					m.DeleteSpeedRecordAsync(rec.ID, idx)
				})

			})
		}
	})
}

// renderLazyCopyIconButton renders a compact copy icon button matching uikit.RenderCopyIconButton
// while computing the clipboard payload lazily ONLY on button click (zero per-frame report formatting).
func renderLazyCopyIconButton(p uikit.Palette, key, label string, buildValue func() string, onCopy func(label, value string)) ui.Element {
	hovered := ui.NewSignal(false)
	btn := ui.ButtonBase().Key("cp-"+key).
		Style(
			uikit.SizeAttr(22, 22), style.Radius(5), style.Align(style.Center), style.Justify(style.Center),
			style.Cursor(style.CursorPointer), style.NoShrink(true),
			style.Hover(style.Background(p.AccentSoft)),
		).
		Label(i18n.Tf("t_common_copy_item", i18n.Args{"item": label})).
		OnHover(hovered.Set)
	btn.Children(func() {
		ui.Icon(uikit.IconCopy).Style(
			uikit.SizeAttr(11.5, 11.5),
			style.TextColor(func() style.Color {
				if hovered.Get() {
					return p.Accent
				}
				return p.TextMuted
			}),
		)
	})
	btn.OnClick(uikit.Action(func() {
		if buildValue != nil && onCopy != nil {
			if val := strings.TrimSpace(buildValue()); val != "" {
				onCopy(label, val)
			}
		}
	}))
	return btn
}
