package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/network"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type ipAuditInputStatsKey struct {
	raw    string
	locale string
}

type ipAuditActionsKey struct {
	running    bool
	hasResults bool
	hasInput   bool
	locale     string
}

type ipAuditFilterBarKey struct {
	resultsRev uint64
	resultsLen int
	filter     string
	running    bool
	locale     string
}

type ipAuditListKey struct {
	empty       bool
	hasResults  bool
	privacyMask bool
	locale      string
}

func (m *Module) renderIPAuditTab(p uikit.Palette) {
	st := m.ensureIPAuditUI()

	ui.Column().Key("net-ip-audit-page").Style(s.Grow(1), s.MinHeight(0), s.Gap(9), uikit.PageEnterMotion).Children(func() {
		// 1. 紧凑单/批量输入与控制卡（输入框置于 DynamicOn 外部，键入/粘贴/流式回填绝不失焦）
		ui.Column().Selectable().Style(
			s.Width(s.Fill), s.Padding(10, 13), s.Gap(8), s.Radius(11),
			s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
			s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}), s.NoShrink(true),
		).Children(func() {
			// 1a. 快捷导入与实时解析识别计数条
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				uikit.RenderPillButton(p, "netip-cur-exit", uikit.IconShield, i18n.T("t_netip_btn_check_current"), false, func() {
					m.StartCurrentExitIPAuditAsync()
				})
				uikit.RenderPillButton(p, "netip-imp-exits", uikit.IconGlobe, i18n.T("t_netip_btn_import_exits"), false, func() {
					m.ImportDetectedExitsToIPAudit()
				})
				uikit.RenderPillButton(p, "netip-sample", uikit.IconBolt, i18n.T("t_netip_btn_sample"), false, func() {
					m.FillIPAuditSample()
				})
				uikit.RenderPillButton(p, "netip-clear-in", uikit.IconTrash, i18n.T("t_common_clear"), false, func() {
					st.ImportedInput = ""
					st.RawInput = ""
					m.ipAuditRev.Bump()
				})

				ui.Spacer()

				ui.DynamicOn(func() ipAuditInputStatsKey {
					m.ipAuditRev.Track()
					return ipAuditInputStatsKey{
						raw:    st.RawInput,
						locale: m.effectiveLocale(),
					}
				}, func(k ipAuditInputStatsKey) {
					ps := m.ipAuditParseSummary(k.raw)
					if ps.Total == 0 && ps.Invalid == 0 {
						return
					}
					if ps.Total > 0 {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_netip_parsed_count", i18n.Args{
							"total":   ps.Total,
							"ips":     ps.IPCount,
							"proxies": ps.ProxyCount,
							"domains": ps.DomainCount,
						}))
					}
					if ps.Duplicates > 0 {
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.Tf("t_netip_parsed_dups", i18n.Args{"count": ps.Duplicates}))
					}
					if ps.Invalid > 0 {
						uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.Tf("t_netip_parsed_invalid", i18n.Args{"count": ps.Invalid}))
					}
					if ps.Truncated > 0 {
						uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.Tf("t_netip_parsed_truncated", i18n.Args{"max": netcheck.MaxBatchIPAuditTargets}))
					}
				})
			})

			// 1b. 多行批量输入框（IPv4/IPv6 / 域名 / http:// / socks5:// 代理 URL / 备注）
			ui.Box().Style(
				s.Width(s.Fill), s.Height(92), s.Padding(7, 10), s.Radius(8),
				s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip),
			).Direction(ui.LeftToRight).Children(func() {
				inputSig := bindSyncedStringOn(&m.ipAuditRev, &st.RawInput, func(_ string) {
					st.ImportedInput = ""
					m.ipAuditRev.Bump()
				})
				ui.TextAreaBase(inputSig).
					Placeholder(i18n.T("t_netip_input_placeholder")).
					Key("netip-batch-input").
					Style(
						s.Width(s.Fill), s.Height(s.Fill),
						s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())),
						s.FontSize(p.FS(11.5)), s.TextColor(p.Text),
					).
					Direction(ui.LeftToRight).
					Label(i18n.T("t_netip_input_a11y"))
			})

			// 1c. 单行诚实原理边界提示 + 开始/停止/复制/导出操作组
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_netip_scope_note")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.Grow(1), s.MinWidth(240))

				ui.DynamicOn(func() ipAuditActionsKey {
					m.ipAuditRev.Track()
					return ipAuditActionsKey{
						running:    st.Running,
						hasResults: len(st.Results) > 0,
						hasInput:   strings.TrimSpace(st.RawInput) != "",
						locale:     m.effectiveLocale(),
					}
				}, func(k ipAuditActionsKey) {
					if k.running {
						uikit.RenderDangerAction(p, "netip-stop", uikit.IconStop, i18n.T("t_network_btn_stop"), func() {
							m.StopBatchIPAudit()
						})
					} else {
						uikit.RenderPrimaryAction(p, "netip-run", uikit.IconSearch, i18n.T("t_netip_btn_run"), func() {
							m.StartBatchIPAuditAsync()
						})
					}
					if k.hasResults {
						uikit.RenderPillButton(p, "netip-copy-rep", uikit.IconCopy, i18n.T("t_netip_btn_copy_report"), false, func() {
							m.copyTextToClipboard(i18n.T("t_netip_copy_report_label"), netcheck.FormatIPAuditReport(st.Results, m.privacyMask()))
						})
						uikit.RenderPillButton(p, "netip-copy-csv", uikit.IconFile, i18n.T("t_netip_btn_copy_csv"), false, func() {
							m.copyTextToClipboard(i18n.T("t_netip_copy_csv_label"), netcheck.FormatIPAuditCSV(st.Results, m.privacyMask()))
						})
					}
				})
			})
		})

		// 2. 实时批量检测进度条（零重建：进度文案与进度条宽度纯函数绑定）
		ui.Show(func() bool {
			m.ipAuditRev.Track()
			return st.Running
		}, func() {
			const trackW = float32(150)
			ui.Row().Key("netip-prog-row").Style(
				s.Width(s.Fill), s.Padding(7, 12), s.Gap(10), s.Radius(9),
				s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder),
				s.Align(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Box().Style(uikit.SizeAttr(6.5, 6.5), s.Radius(99), s.Background(p.Accent), s.NoShrink(true))
				ui.Text(func() string {
					m.ipAuditRev.Track()
					targetDisp := formatAuditRowDisplayIP(st.CurrentTarget, m.privacyMask())
					return i18n.Tf("t_netip_progress_checking", i18n.Args{
						"done":   st.Done,
						"total":  st.Total,
						"target": firstNonEmpty(targetDisp, i18n.T("t_network_progress_probing")),
					})
				}).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.Grow(1), s.SingleLine(true))

				ui.Box().Style(s.Width(trackW), s.Height(6), s.Radius(99), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.AccentBorder), s.Overflow(s.Clip), s.NoShrink(true)).Children(func() {
					ui.Box().Style(s.Width(func() s.Length {
						m.ipAuditRev.Track()
						total := st.Total
						if total <= 0 {
							total = 1
						}
						prog := float32(st.Done) / float32(total)
						if prog < 0.08 {
							prog = 0.08
						}
						return s.Percent(uikit.Clamp01Float32(prog) * 100)
					}), s.Height(s.Fill), s.Radius(99), s.Background(p.Accent))
				})
			})
		})

		// 3. 结果筛选芯片与快速搜索栏（搜索框独立稳定挂载）
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true), s.NoShrink(true)).Children(func() {
			searchBox := ui.Row().Style(
				s.Width(210), s.Height(27), s.Padding(0, 8), s.Gap(5), s.Radius(7),
				s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center),
			)
			searchBox.Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.TextMuted), s.NoShrink(true))
				searchSig := bindSyncedStringOn(&m.ipAuditRev, &st.Search, func(_ string) {
					m.ipAuditRev.Bump()
				})
				ui.TextInputBase(searchSig).
					Placeholder(i18n.T("t_netip_search_placeholder")).
					Key("netip-search").
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).
					Label(i18n.T("t_netip_search_a11y"))

				ui.Show(func() bool {
					m.ipAuditRev.Track()
					return st.Search != ""
				}, func() {
					clr := ui.ButtonBase().Key("netip-search-clr").Style(
						uikit.SizeAttr(16, 16), s.Radius(99), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer),
						s.Hover(s.Background(p.SurfaceSub)),
					).Label(i18n.T("t_common_clear"))
					clr.Children(func() {
						ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted))
					})
					clr.OnClick(uikit.Action(func() {
						st.Search = ""
						m.ipAuditRev.Bump()
					}))
				})
			})

			ui.DynamicOn(func() ipAuditFilterBarKey {
				m.ipAuditRev.Track()
				return ipAuditFilterBarKey{
					resultsRev: st.ResultsRev.Value(),
					resultsLen: len(st.Results),
					filter:     st.Filter,
					running:    st.Running,
					locale:     m.effectiveLocale(),
				}
			}, func(k ipAuditFilterBarKey) {
				sum := m.ipAuditSummary(st)
				uikit.RenderToggleChip(p, "netip-f-all", fmt.Sprintf("%s (%d)", i18n.T("t_netip_filter_all"), sum.Total), k.filter == "all", func() {
					st.Filter = "all"
					m.ipAuditRev.Bump()
				})
				if sum.SentCN > 0 || k.filter == string(netcheck.CNSendConfirmed) {
					uikit.RenderToggleChip(p, "netip-f-sent", fmt.Sprintf("%s (%d)", i18n.T("t_netip_status_sent_cn"), sum.SentCN), k.filter == string(netcheck.CNSendConfirmed), func() {
						st.Filter = string(netcheck.CNSendConfirmed)
						m.ipAuditRev.Bump()
					})
				}
				uikit.RenderToggleChip(p, "netip-f-susp", fmt.Sprintf("%s (%d)", i18n.T("t_netip_status_suspected_cn"), sum.Suspected), k.filter == string(netcheck.CNSendSuspected), func() {
					st.Filter = string(netcheck.CNSendSuspected)
					m.ipAuditRev.Bump()
				})
				uikit.RenderToggleChip(p, "netip-f-geocn", fmt.Sprintf("%s (%d)", i18n.T("t_netip_status_geo_cn"), sum.GeoCN), k.filter == string(netcheck.CNSendGeoCN), func() {
					st.Filter = string(netcheck.CNSendGeoCN)
					m.ipAuditRev.Bump()
				})
				uikit.RenderToggleChip(p, "netip-f-bcast", fmt.Sprintf("%s (%d)", i18n.T("t_netip_status_broadcast"), sum.Broadcast), k.filter == string(netcheck.CNSendBroadcast), func() {
					st.Filter = string(netcheck.CNSendBroadcast)
					m.ipAuditRev.Bump()
				})
				uikit.RenderToggleChip(p, "netip-f-clean", fmt.Sprintf("%s (%d)", i18n.T("t_netip_status_clean"), sum.Clean), k.filter == string(netcheck.CNSendClean), func() {
					st.Filter = string(netcheck.CNSendClean)
					m.ipAuditRev.Bump()
				})
				uikit.RenderToggleChip(p, "netip-f-native", fmt.Sprintf("%s (%d)", i18n.T("t_netip_status_native_cn"), sum.NativeCN), k.filter == string(netcheck.CNSendNativeCN), func() {
					st.Filter = string(netcheck.CNSendNativeCN)
					m.ipAuditRev.Bump()
				})
				if sum.Unverified+sum.Private > 0 {
					uikit.RenderToggleChip(p, "netip-f-unv", fmt.Sprintf("%s (%d)", i18n.T("t_netip_status_unverified"), sum.Unverified+sum.Private), k.filter == string(netcheck.CNSendUnverified), func() {
						st.Filter = string(netcheck.CNSendUnverified)
						m.ipAuditRev.Bump()
					})
				}
				if sum.Unverified > 0 && !k.running {
					ui.Spacer()
					uikit.RenderPillButton(p, "netip-retry-fail", uikit.IconRefresh, i18n.Tf("t_netip_btn_retry_failed", i18n.Args{"count": sum.Unverified}), false, func() {
						m.RetryFailedIPAuditsAsync()
					})
				}
			})
		})

		// 4. 虚拟化高密度结果列表（支持 200+ 条批量结果 60/120fps 顺滑滚动，流式更新不丢滚动位置）
		filteredMemo := ui.NewMemoFunc(func() []netcheck.IPAuditResult {
			m.ipAuditRev.Track()
			uikit.TrackQuery()
			globalQ := ""
			if m.host != nil && m.host.ActiveModule() == host.ModuleNetwork {
				globalQ = m.host.Query()
			}
			return m.filteredIPAuditResults(st, globalQ)
		}, func(a, b []netcheck.IPAuditResult) bool {
			return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
		})

		ui.DynamicOn(func() ipAuditListKey {
			m.ipAuditRev.Track()
			return ipAuditListKey{
				empty:       len(filteredMemo.Get()) == 0,
				hasResults:  len(st.Results) > 0,
				privacyMask: m.privacyMask(),
				locale:      m.effectiveLocale(),
			}
		}, func(k ipAuditListKey) {
			if k.empty {
				ui.Column().Style(s.Width(s.Fill), s.Padding(36, 0), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
					ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
					if !k.hasResults {
						ui.Text(i18n.T("t_netip_empty_not_run")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					} else {
						ui.Text(i18n.T("t_netip_empty_no_match")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
						uikit.RenderPillButton(p, "netip-reset-filter", uikit.IconRefresh, i18n.T("t_network_btn_show_all"), false, func() {
							st.Filter = "all"
							st.Search = ""
							if m.host != nil {
								m.host.SetQuery("")
							}
							m.ipAuditRev.Bump()
						})
					}
				})
				return
			}

			list := ui.List(filteredMemo, func(item netcheck.IPAuditResult) string {
				return item.Input.ID
			}, func(item netcheck.IPAuditResult, row ui.ListRow) {
				row.Element().Selectable()
				m.renderIPAuditResultRow(p, item)
			})
			list.EstimatedRowHeight(84).Key("netip-results-list").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(0, 2, 8, 0))
		})
	})
}

func (m *Module) renderIPAuditResultRow(p uikit.Palette, item netcheck.IPAuditResult) {
	statusBg, statusFg := cnSendStatusColors(p, item.Status)
	privacy := m.privacyMask()

	row := ui.Row().Key("netipr-"+item.Input.ID).Style(
		s.Width(s.Fill), s.Margin(0, 0, 6, 0), s.Padding(9, 12), s.Gap(10), s.Radius(9), s.Align(s.Center),
		s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
		s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
	)
	row.Children(func() {
		ui.Box().Style(uikit.SizeAttr(8, 8), s.Radius(99), s.Background(statusFg), s.NoShrink(true))

		// 目标与解析 IP 列
		ui.Column().Style(s.Width(210), s.NoShrink(true), s.Gap(3)).Children(func() {
			primaryText := formatAuditRowDisplayIP(item.ResolvedIP, privacy)
			if primaryText == "" {
				primaryText = formatAuditRowDisplayIP(item.Input.DisplayTarget, privacy)
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
				ui.Text(primaryText).Style(
					s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))),
					s.TextColor(p.Text), s.Grow(1), s.SingleLine(true),
				).Direction(ui.LeftToRight)
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
				if item.LiveMode {
					uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_netip_mode_live"))
				} else {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_netip_mode_db"))
				}
				if safeLbl := formatAuditRowLabel(item.Input.Label, privacy); safeLbl != "" {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, uikit.TruncateText(safeLbl, 20))
				} else if item.ResolvedIP != "" && item.Input.DisplayTarget != "" && item.Input.DisplayTarget != item.ResolvedIP {
					sub := formatAuditRowDisplayIP(item.Input.DisplayTarget, privacy)
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, uikit.TruncateText(sub, 22))
				}
			})
		})

		// 中央结论 + 多源交叉国家码芯片行 + 归属/ASN/原因摘要
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			// 第一行：结论徽章 + 位置/ASN/运营商 + 网络类型/Anycast
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				uikit.RenderBadge(p, statusBg, statusFg, localizedCNSendStatus(item.Status))

				if item.ExitSplit {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_netip_badge_exit_split"))
				}
				if item.YouTubeRegionCode != "" {
					yBg, yFg := p.SuccessSoft, p.Success
					if item.YouTubeRegionCode == "CN" && item.Status != netcheck.CNSendNativeCN {
						yBg, yFg = p.DangerSoft, p.Danger
					} else if item.YouTubeRegionCode == "CN" {
						yBg, yFg = p.SurfaceSub, p.TextSecondary
					}
					uikit.RenderTinyTag(p, yBg, yFg, "YouTube "+item.YouTubeRegionCode)
				}
				if item.GoogleRegionCode != "" {
					gBg, gFg := p.SuccessSoft, p.Success
					if item.GoogleRegionCode == "CN" && item.Status != netcheck.CNSendNativeCN {
						gBg, gFg = p.DangerSoft, p.Danger
					} else if item.GoogleRegionCode == "CN" {
						gBg, gFg = p.SurfaceSub, p.TextSecondary
					}
					uikit.RenderTinyTag(p, gBg, gFg, "Google "+item.GoogleRegionCode)
				}
				if item.GoogleCaptcha {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_netip_badge_captcha"))
				}
				if item.YouTubePremiumOK != nil {
					if *item.YouTubePremiumOK {
						uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_netip_yt_premium_ok"))
					} else {
						uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_netip_yt_premium_no"))
					}
				}
				if item.NetworkType != "" {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, localizedNetworkTypeLabel(item.NetworkType))
				}
				if item.Anycast {
					uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, "Anycast")
				}
				if item.Colo != "" {
					uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "Edge "+formatAuditRowLabel(item.Colo, privacy))
				}
			})

			// 第二行：多源 GeoIP / RIR / 实测国家码横向对比（核心送中排查视角）
			if len(item.Sources) > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Direction(ui.LeftToRight).Children(func() {
					for _, src := range item.Sources {
						renderGeoSourceChip(p, src, item.ConsensusCountry, item.Status == netcheck.CNSendNativeCN)
					}
				})
			}

			// 第三行：位置 + ASN + Org + 结构化原因说明
			metaParts := make([]string, 0, 5)
			if item.City != "" && item.ConsensusCountry != "" {
				metaParts = append(metaParts, formatAuditRowLabel(item.City, privacy)+", "+item.ConsensusCountry)
			} else if item.ConsensusCountry != "" {
				metaParts = append(metaParts, item.ConsensusCountry)
			}
			if item.ASN != "" {
				metaParts = append(metaParts, formatAuditRowLabel(item.ASN, privacy))
			}
			if org := firstNonEmpty(item.RouteTag, item.Org, item.ISP); org != "" {
				metaParts = append(metaParts, uikit.TruncateText(formatAuditRowLabel(org, privacy), 30))
			}
			if item.Status != netcheck.CNSendPending && item.Status != netcheck.CNSendRunning && item.ReasonCode != "" {
				metaParts = append(metaParts, localizedCNSendReason(item.ReasonCode))
			}
			if len(metaParts) > 0 {
				ui.Text(strings.Join(metaParts, " · ")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
			}
		})

		// 右侧耗时 + 操作按钮（全部带文字标签）
		ui.Row().Style(s.Gap(5), s.NoShrink(true), s.Align(s.Center)).Children(func() {
			if item.LatencyMs > 0 && item.Status != netcheck.CNSendRunning && item.Status != netcheck.CNSendPending {
				ui.Box().Direction(ui.LeftToRight).Style(s.NoShrink(true)).Children(func() {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, fmt.Sprintf("%dms", item.LatencyMs))
				})
			}
			if item.ResolvedIP != "" && item.Status != netcheck.CNSendPrivate {
				traceIP := item.ResolvedIP
				uikit.RenderPillButton(p, "netip-tr-"+item.Input.ID, uikit.IconTunnel, i18n.T("t_netmap_action_trace"), false, func() {
					m.JumpToTraceTarget(traceIP)
				})
			}
			uikit.RenderPillButton(p, "netip-cp-"+item.Input.ID, uikit.IconCopy, i18n.T("t_sysnet_btn_copy"), false, func() {
				mask := m.privacyMask()
				m.copyTextToClipboard(formatAuditRowDisplayIP(firstNonEmpty(item.ResolvedIP, item.Input.DisplayTarget), mask), netcheck.FormatIPAuditReport([]netcheck.IPAuditResult{item}, mask))
			})
			rowID := item.Input.ID
			uikit.RenderPillButton(p, "netip-re-"+rowID, uikit.IconRefresh, i18n.T("t_network_btn_retest_short"), false, func() {
				m.RetestSingleIPAuditAsync(rowID)
			})
		})
	})
}

func cnSendStatusColors(p uikit.Palette, status netcheck.CNSendStatus) (bg, fg s.Color) {
	switch status {
	case netcheck.CNSendConfirmed:
		return p.DangerSoft, p.Danger
	case netcheck.CNSendSuspected:
		return p.DangerSoft, p.Danger
	case netcheck.CNSendGeoCN:
		return p.WarningSoft, p.Warning
	case netcheck.CNSendBroadcast:
		return p.PurpleSoft, p.Purple
	case netcheck.CNSendClean:
		return p.SuccessSoft, p.Success
	case netcheck.CNSendNativeCN:
		return p.CyanSoft, p.Cyan
	case netcheck.CNSendRunning:
		return p.AccentSoft, p.Accent
	case netcheck.CNSendPending, netcheck.CNSendPrivate:
		return p.SurfaceSub, p.TextMuted
	default:
		return p.SurfaceSub, p.TextSecondary
	}
}

// renderGeoSourceChip 渲染单个情报源的国家码对比徽标，异常 CN 漂移红/橙高亮、跨区漂移琥珀高亮
func renderGeoSourceChip(p uikit.Palette, src netcheck.GeoSourceVerdict, consensusCC string, isNativeCN bool) {
	bg, fg := p.SurfaceSub, p.TextSecondary
	val := src.CountryCode
	if val == "" && src.Challenge {
		val = "CAPTCHA"
		bg, fg = p.WarningSoft, p.Warning
	} else if val == "" {
		return
	} else if val == "CN" && !isNativeCN {
		if src.LiveProbe {
			bg, fg = p.DangerSoft, p.Danger
		} else {
			bg, fg = p.WarningSoft, p.Warning
		}
	} else if consensusCC != "" && val != consensusCC && val != "EU" && val != "AP" {
		bg, fg = p.PurpleSoft, p.Purple
	} else if src.LiveProbe {
		bg, fg = p.SuccessSoft, p.Success
	}
	uikit.RenderTinyTag(p, bg, fg, src.Label+": "+val)
}
