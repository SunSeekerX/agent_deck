package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderSysNetPingCard(p uikit.Palette, st *sysNetUIState) {

	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Cyan), s.NoShrink(true))

			ui.Text(i18n.T("t_sysnet_ping_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

			ui.Text(i18n.T("t_sysnet_ping_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Wrap(true)).Children(func() {

			box := ui.Row().Style(s.Grow(1), s.MinWidth(160), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				pingSig := bindSyncedStringOn(&m.sysnetRev, &st.PingTarget)
				ui.TextInputBase(pingSig).
					Placeholder("1.1.1.1").
					OnSubmit(uikit.Action(func() {
						if !st.PingRunning {
							m.startICMPPingAsync()
						} else {
							uikit.MarkScopedUpdate()
						}
					})).
					Key("sn-ping-target").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_ping_title"))
			})
			ui.DynamicOn(func() struct {
				count   int
				running bool
				locale  string
			} {
				m.sysnetRev.Track()
				return struct {
					count   int
					running bool
					locale  string
				}{count: st.PingCount, running: st.PingRunning, locale: m.effectiveLocale()}
			}, func(k struct {
				count   int
				running bool
				locale  string
			}) {
				for _, cnt := range []int{4, 10, 20} {
					cntVal := cnt
					uikit.RenderToggleChip(p, fmt.Sprintf("sn-ping-c-%d", cntVal), i18n.Tf("t_sysnet_tcping_rounds", i18n.Args{"n": cntVal}), k.count == cntVal, func() {
						if !st.PingRunning {
							st.PingCount = cntVal
							m.sysnetRev.Bump()
						} else {
							uikit.MarkScopedUpdate()
						}
					})
				}
				if k.running {
					uikit.RenderDangerAction(p, "sn-ping-stop", uikit.IconStop, i18n.T("t_sysnet_tcping_btn_stop"), func() {
						m.stopICMPPing()
					})
				} else {
					uikit.RenderPrimaryAction(p, "sn-ping-start", uikit.IconPlay, i18n.T("t_sysnet_ping_btn_start"), func() {
						m.startICMPPingAsync()
					})
				}
			})
		})

		ui.DynamicOn(func() struct {
			ver    uint64
			locale string
		} {
			m.sysnetRev.Track()
			return struct {
				ver    uint64
				locale string
			}{ver: st.PingVer, locale: m.effectiveLocale()}
		}, func(_ struct {
			ver    uint64
			locale string
		}) {
			if st.PingErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(st.PingErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
			}

			if st.PingSummary.Sent == 0 {
				ui.Text(i18n.T("t_sysnet_ping_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(4, 0))
				return
			}

			sum := st.PingSummary
			lossCol := p.Success
			if sum.LossPct > 0 {
				lossCol = p.Danger
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_recv"), fmt.Sprintf("%d/%d", sum.Received, sum.Sent), p.Text)
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_loss"), fmt.Sprintf("%.0f%%", sum.LossPct), lossCol)
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_min"), fmt.Sprintf("%.1f ms", sum.MinMs), p.Success)
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_avg"), fmt.Sprintf("%.1f ms", sum.AvgMs), p.Accent)
				m.renderSysNetMiniStat(p, i18n.T("t_sysnet_tcping_stat_max"), fmt.Sprintf("%.1f ms", sum.MaxMs), p.Warning)
			})

			startIdx := 0
			if len(st.PingReplies) > 10 {
				startIdx = len(st.PingReplies) - 10
			}
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				for _, rep := range st.PingReplies[startIdx:] {
					ui.Row().Key(fmt.Sprintf("sn-ping-r-%d", rep.Seq)).Style(s.Width(s.Fill), s.Padding(5, 9), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Direction(ui.LeftToRight).Children(func() {
						ui.Textf("#%d", rep.Seq).Style(s.Width(28), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
						if rep.Reachable {
							ui.Text(rep.Host).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
							if rep.TTL > 0 {
								uikit.RenderTinyTag(p, p.Card, p.TextMuted, fmt.Sprintf("TTL %d", rep.TTL))
							}
							col := p.Success
							if rep.LatencyMs > 200 {
								col = p.Danger
							} else if rep.LatencyMs > 100 {
								col = p.Warning
							}
							ui.Textf("%.1f ms", rep.LatencyMs).Style(s.Width(66), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.FontFeatures("tnum"), s.TextColor(col), s.NoShrink(true))
						} else {
							ui.Text(i18n.T("t_sysnet_ping_timeout")).Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger), s.Grow(1), s.SingleLine(true))
							uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_sysnet_tcping_fail"))
						}
					})
				}
			})
		})
	})
}

func (m *Module) renderSysNetTracerouteCard(p uikit.Palette, st *sysNetUIState) {

	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconGlobe).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Accent), s.NoShrink(true))

			ui.Text(i18n.T("t_sysnet_trace_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

			ui.Text(i18n.T("t_sysnet_trace_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Wrap(true)).Children(func() {

			box := ui.Row().Style(s.Grow(1), s.MinWidth(160), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				traceSig := bindSyncedStringOn(&m.sysnetRev, &st.TraceTarget)
				ui.TextInputBase(traceSig).
					Placeholder("1.1.1.1").
					OnSubmit(uikit.Action(func() {
						if !st.TraceRunning {
							m.startTracerouteAsync()
						} else {
							uikit.MarkScopedUpdate()
						}
					})).
					Key("sn-trace-target").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_trace_title"))
			})
			ui.DynamicOn(func() struct {
				running bool
				locale  string
			} {
				m.sysnetRev.Track()
				return struct {
					running bool
					locale  string
				}{running: st.TraceRunning, locale: m.effectiveLocale()}
			}, func(k struct {
				running bool
				locale  string
			}) {
				if k.running {
					uikit.RenderDangerAction(p, "sn-trace-stop", uikit.IconStop, i18n.T("t_sysnet_tcping_btn_stop"), func() {
						m.stopTraceroute()
					})
				} else {
					uikit.RenderPrimaryAction(p, "sn-trace-start", uikit.IconPlay, i18n.T("t_sysnet_trace_btn_start"), func() {
						m.startTracerouteAsync()
					})
				}
			})
		})

		ui.DynamicOn(func() struct {
			ver         uint64
			privacyMask bool
			locale      string
		} {
			m.sysnetRev.Track()
			return struct {
				ver         uint64
				privacyMask bool
				locale      string
			}{ver: st.TraceVer, privacyMask: m.privacyMask(), locale: m.effectiveLocale()}
		}, func(_ struct {
			ver         uint64
			privacyMask bool
			locale      string
		}) {
			if st.TraceErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(m.maskReportText(st.TraceErr)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
			}

			if len(st.TraceHops) == 0 {
				ui.Text(i18n.T("t_sysnet_trace_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(4, 0))
				return
			}

			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				for _, hop := range st.TraceHops {
					ui.Row().Key(fmt.Sprintf("sn-hop-%d", hop.Hop)).Style(s.Width(s.Fill), s.Padding(5, 9), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Direction(ui.LeftToRight).Children(func() {
						uikit.RenderTinyTag(p, p.Card, p.TextMuted, fmt.Sprintf("%02d", hop.Hop))
						addrCol := p.Text
						if hop.Timeout {
							addrCol = p.TextMuted
						}
						ui.Text(m.maskReportText(hop.Address)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(addrCol), s.Grow(1), s.SingleLine(true))
						if len(hop.RTTs) > 0 {
							ui.Text(strings.Join(hop.RTTs, " / ")).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.NoShrink(true))
						}
					})
				}
			})
		})
	})
}

func (m *Module) renderSysNetPortCheckCard(p uikit.Palette, st *sysNetUIState) {

	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Success), s.NoShrink(true))

			ui.Text(i18n.T("t_sysnet_portcheck_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

			ui.Text(i18n.T("t_sysnet_portcheck_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Wrap(true)).Children(func() {

			hostBox := ui.Row().Style(s.Width(150), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			hostBox.Children(func() {
				hostSig := bindSyncedStringOn(&m.sysnetRev, &st.PortCheckHost)
				ui.TextInputBase(hostSig).
					Placeholder("127.0.0.1").
					OnSubmit(uikit.Action(func() {
						if !st.PortCheckRunning {
							m.runPortCheckAsync()
						} else {
							uikit.MarkScopedUpdate()
						}
					})).
					Key("sn-pc-host").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_portcheck_host_lbl"))
			})

			specBox := ui.Row().Style(s.Grow(1), s.MinWidth(160), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			specBox.Children(func() {
				specSig := bindSyncedStringOn(&m.sysnetRev, &st.PortCheckSpec, func(_ string) {
					m.sysnetRev.Bump()
				})
				ui.TextInputBase(specSig).
					Placeholder("22,80,443,8000-8005").
					OnSubmit(uikit.Action(func() {
						if !st.PortCheckRunning {
							m.runPortCheckAsync()
						} else {
							uikit.MarkScopedUpdate()
						}
					})).
					Key("sn-pc-spec").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_portcheck_ports_lbl"))
			})
			ui.DynamicOn(func() struct {
				running bool
				locale  string
			} {
				m.sysnetRev.Track()
				return struct {
					running bool
					locale  string
				}{running: st.PortCheckRunning, locale: m.effectiveLocale()}
			}, func(k struct {
				running bool
				locale  string
			}) {
				btnLbl := i18n.T("t_sysnet_portcheck_btn_run")
				if k.running {
					btnLbl = i18n.T("t_sysnet_btn_scanning")
				}
				uikit.RenderPrimaryAction(p, "sn-pc-run", uikit.IconSearch, btnLbl, func() {
					if !st.PortCheckRunning {
						m.runPortCheckAsync()
					} else {
						uikit.MarkScopedUpdate()
					}
				})
			})
		})

		ui.DynamicOn(func() struct {
			ver    uint64
			spec   string
			locale string
		} {
			m.sysnetRev.Track()
			return struct {
				ver    uint64
				spec   string
				locale string
			}{ver: st.PortCheckVer, spec: st.PortCheckSpec, locale: m.effectiveLocale()}
		}, func(k struct {
			ver    uint64
			spec   string
			locale string
		}) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true)).Children(func() {
				presets := []struct {
					id    string
					label string
					spec  string
				}{
					{"web", i18n.T("t_sysnet_portcheck_preset_web"), "22,80,443,3000,8080,8443"},
					{"db", i18n.T("t_sysnet_portcheck_preset_db"), "1433,3306,5432,6379,9000,27017"},
					{"ops", i18n.T("t_sysnet_portcheck_preset_ops"), "22,53,445,3389,5900,6443"},
				}
				for _, pr := range presets {
					prItem := pr
					uikit.RenderToggleChip(p, "sn-pc-p-"+prItem.id, prItem.label, k.spec == prItem.spec, func() {
						st.PortCheckSpec = prItem.spec
						m.sysnetRev.Bump()
					})
				}
			})

			if st.PortCheckErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(st.PortCheckErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
			}

			if len(st.PortCheckResults) == 0 {
				ui.Text(i18n.T("t_sysnet_portcheck_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(4, 0))
				return
			}

			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
				for _, r := range st.PortCheckResults {
					bg, fg, lbl := p.SurfaceSub, p.TextMuted, i18n.T("t_sysnet_portcheck_state_closed")
					switch r.Status {
					case "open":
						bg, fg, lbl = p.SuccessSoft, p.Success, i18n.T("t_sysnet_portcheck_state_open")
					case "filtered":
						bg, fg, lbl = p.WarningSoft, p.Warning, i18n.T("t_sysnet_portcheck_state_filtered")
					}

					ui.Row().Key(fmt.Sprintf("sn-pc-r-%d", r.Port)).Style(s.Padding(5, 9), s.Gap(6), s.Radius(7), s.Background(bg), s.BorderWidth(1), s.BorderColor(fg.Alpha(0.28)), s.Align(s.Center)).Children(func() {
						portTxt := fmt.Sprintf(":%d", r.Port)
						if r.Service != "" {
							portTxt += " " + r.Service
						}
						ui.Text(portTxt).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(fg), s.SingleLine(true))
						ui.Text(lbl).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
						if r.Status == "open" {
							ui.Textf("%.1fms", r.LatencyMs).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.SingleLine(true))
						}
					})
				}
			})
		})
	})
}

func (m *Module) renderSysNetWoLCard(p uikit.Palette, st *sysNetUIState) {

	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {

			ui.Icon(uikit.IconNetwork).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Warning), s.NoShrink(true))

			ui.Text(i18n.T("t_sysnet_wol_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))

			ui.Text(i18n.T("t_sysnet_wol_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Wrap(true)).Children(func() {

			macBox := ui.Row().Style(s.Grow(1), s.MinWidth(160), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			macBox.Children(func() {
				macSig := bindSyncedStringOn(&m.sysnetRev, &st.WoLMAC)
				ui.TextInputBase(macSig).
					Placeholder("AA:BB:CC:DD:EE:FF").
					Password(func() bool {
						m.sysnetRev.Track()
						return m.privacyMask() && strings.TrimSpace(st.WoLMAC) != ""
					}).
					OnSubmit(uikit.Action(func() {
						if !st.WoLSending {
							m.sendWakeOnLANAsync()
						} else {
							uikit.MarkScopedUpdate()
						}
					})).
					Key("sn-wol-mac").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_wol_mac_lbl"))
			})

			bcastBox := ui.Row().Style(s.Width(136), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			bcastBox.Children(func() {
				bcastSig := bindSyncedStringOn(&m.sysnetRev, &st.WoLBroadcast)
				ui.TextInputBase(bcastSig).
					Placeholder("255.255.255.255").
					Key("sn-wol-bcast").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_wol_bcast_lbl"))
			})

			portBox := ui.Row().Style(s.Width(60), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			portBox.Children(func() {
				portSig := bindSyncedStringOn(&m.sysnetRev, &st.WoLPortTxt)
				ui.TextInputBase(portSig).
					Placeholder("9").
					Key("sn-wol-port").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_wol_port_lbl"))
			})
			uikit.RenderPrimaryAction(p, "sn-wol-send", uikit.IconBolt, i18n.T("t_sysnet_wol_btn_send"), func() {
				if !st.WoLSending {
					m.sendWakeOnLANAsync()
				} else {
					uikit.MarkScopedUpdate()
				}
			})
		})

		ui.DynamicOn(func() struct {
			ver    uint64
			err    string
			status string
		} {
			m.sysnetRev.Track()
			return struct {
				ver    uint64
				err    string
				status string
			}{ver: st.WoLVer, err: st.WoLErr, status: st.WoLStatus}
		}, func(k struct {
			ver    uint64
			err    string
			status string
		}) {
			if k.err != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(k.err).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
			} else if k.status != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.SuccessSoft), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Success), s.NoShrink(true))
					ui.Text(k.status).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Success), s.Grow(1))
				})
			}
		})
	})
}

func (m *Module) renderSysNetSubnetCard(p uikit.Palette, st *sysNetUIState) {
	m.ensureSubnetCalculated(st)
	ui.Column().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconSliders).Style(uikit.SizeAttr(14.5, 14.5), s.TextColor(p.Purple), s.NoShrink(true))
			ui.Text(i18n.T("t_sysnet_subnet_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
			ui.Text(i18n.T("t_sysnet_subnet_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center), s.Wrap(true)).Children(func() {
			box := ui.Row().Style(s.Grow(1), s.MinWidth(180), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				subnetSig := bindSyncedStringOn(&m.sysnetRev, &st.SubnetInput, func(_ string) {
					m.ensureSubnetCalculated(st)
					m.sysnetRev.Bump()
				})
				ui.TextInputBase(subnetSig).
					Placeholder("192.168.1.10/24").
					Key("sn-subnet-in").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
					Label(i18n.T("t_sysnet_subnet_title"))
			})
			ui.DynamicOn(func() struct {
				input  string
				locale string
			} {
				m.sysnetRev.Track()
				return struct {
					input  string
					locale string
				}{input: strings.TrimSpace(st.SubnetInput), locale: m.effectiveLocale()}
			}, func(k struct {
				input  string
				locale string
			}) {
				for _, ex := range []string{"192.168.1.10/24", "10.0.0.0/16", "100.64.0.1/22", "fd00::/64"} {
					exVal := ex
					uikit.RenderToggleChip(p, "sn-sub-ex-"+exVal, exVal, k.input == exVal, func() {
						st.SubnetInput = exVal
						m.ensureSubnetCalculated(st)
						m.sysnetRev.Bump()
					})
				}
			})
		})

		ui.DynamicOn(func() struct {
			input  string
			locale string
		} {
			m.sysnetRev.Track()
			return struct {
				input  string
				locale string
			}{input: st.SubnetInput, locale: m.effectiveLocale()}
		}, func(_ struct {
			input  string
			locale string
		}) {
			m.ensureSubnetCalculated(st)
			if st.SubnetErr != "" {
				ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(7), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(st.SubnetErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
				})
				return
			}
			info := st.SubnetResult
			if info == nil {
				return
			}

			ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
				m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_subnet_cidr"), fmt.Sprintf("%s (IPv%d · %s)", info.CIDR, info.Version, info.Scope))
				m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_subnet_network"), info.NetworkAddr)
				if info.Version == 4 {
					m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_subnet_mask"), fmt.Sprintf("%s  (%s)", info.SubnetMask, info.WildcardMask))
					m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_subnet_broadcast"), info.BroadcastAddr)
				}
				m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_subnet_range"), fmt.Sprintf("%s  -  %s", info.FirstUsable, info.LastUsable))
				m.renderSysNetTLSKVRow(p, i18n.T("t_sysnet_subnet_hosts"), fmt.Sprintf("%s / %s", info.UsableHosts, info.TotalHosts))
			})
		})
	})
}
