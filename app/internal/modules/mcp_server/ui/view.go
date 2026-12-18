package ui

import (
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	mcpserver "agent_deck/internal/modules/mcp_server"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderPanelCard(p uikit.Palette) {
	st := m.ensureState()
	secRad := max(p.CardRadius-1, 6)

	ui.Column().Key("set-mcpsrv-card").Style(s.Width(s.Fill), s.Gap(9), s.Padding(11, 12), s.Radius(secRad), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
		// 1. Title, live status badge, and enable switch
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconMCP).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.T("t_mcpsrv_card_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))

			ui.Box().Style(
				s.Padding(2, 7), s.Radius(99), s.NoShrink(true),
				s.Background(func() s.Color {
					m.statusRev.Track()
					if m.Running() {
						return p.SuccessSoft
					}
					if st.lastErr != "" {
						return p.DangerSoft
					}
					return p.SurfaceSub
				}),
			).Children(func() {
				ui.Text(func() string {
					m.statusRev.Track()
					if m.Running() {
						addr := firstNonEmpty(st.boundAddr, m.cfg().EffectiveMCPServerAddr())
						return i18n.Tf("t_mcpsrv_status_running", i18n.Args{"addr": addr})
					}
					if st.lastErr != "" {
						return i18n.T("t_mcpsrv_status_error")
					}
					return i18n.T("t_mcpsrv_status_stopped")
				}).Style(
					s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.SingleLine(true),
					s.TextColor(func() s.Color {
						m.statusRev.Track()
						if m.Running() {
							return p.Success
						}
						if st.lastErr != "" {
							return p.Danger
						}
						return p.TextMuted
					}),
				)
			})

			ui.Spacer()

			ui.Text(i18n.T("t_mcpsrv_switch_label")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.SingleLine(true))
			sw := ui.NewSignal(m.cfg().MCPServerEnabled)
			firstSw := true
			ui.Watch(sw.Get, func(v, _ bool) {
				if firstSw {
					firstSw = false
					return
				}
				if v == m.cfg().MCPServerEnabled {
					return
				}
				uikit.BatchUI(func() {
					m.SetEnabled(v)
				})
			})
			ui.Watch(func() bool {
				m.statusRev.Track()
				return m.cfg().MCPServerEnabled
			}, func(want, _ bool) {
				if sw.Peek() != want {
					sw.Set(want)
				}
			})
			ui.Switch(sw, "").Key("set-mcpsrv-enabled").Label(i18n.T("t_mcpsrv_switch_a11y"))
		})

		ui.Text(i18n.T("t_mcpsrv_card_desc")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))

		// 2. Loopback security boundary notice
		ui.Row().Style(s.Width(s.Fill), s.Padding(7, 9), s.Radius(7), s.Gap(6), s.Align(s.Center), s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder)).Children(func() {
			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.T("t_mcpsrv_loopback_notice")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary), s.Grow(1))
		})

		// 3. HTTP loopback listen address editor & validation
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_mcpsrv_addr_label"), appcfg.DefaultMCPServerListenAddr)
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				addrSig := uikit.BindString(&st.listenAddrDraft, func(string) {
					m.statusRev.Bump()
				})
				ui.Watch(func() string {
					m.statusRev.Track()
					return st.listenAddrDraft
				}, func(want, _ string) {
					if addrSig.Peek() != want {
						addrSig.Set(want)
					}
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(180)).Direction(ui.LeftToRight).Children(func() {
					box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
					uikit.StyleInputBox(box, p, false)
					box.Children(func() {
						inp := ui.TextInputBase(addrSig).Placeholder(appcfg.DefaultMCPServerListenAddr)
						inp.Key("set-mcpsrv-addr").Label(i18n.T("t_mcpsrv_addr_a11y")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
					})
				})
				uikit.RenderPillButton(p, "set-mcpsrv-apply", uikit.IconCheck, i18n.T("t_mcpsrv_btn_apply_addr"), false, func() {
					m.ApplyListenAddr()
				})

				ui.Show(func() bool {
					m.statusRev.Track()
					return strings.TrimSpace(st.listenAddrDraft) != appcfg.DefaultMCPServerListenAddr
				}, func() {
					uikit.RenderPillButton(p, "set-mcpsrv-reset", uikit.IconRefresh, i18n.T("t_mcpsrv_btn_reset_addr"), false, func() {
						st.listenAddrDraft = appcfg.DefaultMCPServerListenAddr
						m.ApplyListenAddr()
					})
				})
			})

			ui.Show(func() bool {
				m.statusRev.Track()
				return st.lastErr != ""
			}, func() {
				ui.Text(func() string {
					m.statusRev.Track()
					if m.cfg().PrivacyMask {
						return privacy.MaskFreeText(privacy.MaskPath(st.lastErr))
					}
					return st.lastErr
				}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger))
			})
		})

		// 3b. Optional local Bearer Token (defends against browser cross-origin/local process abuse)
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			uikit.RenderFieldLabel(p, i18n.T("t_mcpsrv_token_label"), i18n.T("t_mcpsrv_token_optional_hint"))
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				tokSig := uikit.BindString(&st.authTokenDraft)
				ui.Watch(func() string {
					m.statusRev.Track()
					return st.authTokenDraft
				}, func(want, _ string) {
					if tokSig.Peek() != want {
						tokSig.Set(want)
					}
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(180)).Direction(ui.LeftToRight).Children(func() {
					box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
					uikit.StyleInputBox(box, p, false)
					box.Children(func() {
						inp := ui.TextInputBase(tokSig).Placeholder(i18n.T("t_mcpsrv_token_placeholder")).Password(true)
						inp.Key("set-mcpsrv-token").Label(i18n.T("t_mcpsrv_token_label")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
					})
				})
				uikit.RenderPillButton(p, "set-mcpsrv-token-save", uikit.IconCheck, i18n.T("t_mcpsrv_btn_save_token"), false, func() {
					m.ApplyAuthToken(st.authTokenDraft)
				})

				uikit.RenderPillButton(p, "set-mcpsrv-token-gen", uikit.IconKey, i18n.T("t_mcpsrv_btn_gen_token"), false, func() {
					m.GenerateAuthToken()
				})

				ui.Show(func() bool {
					m.statusRev.Track()
					return strings.TrimSpace(m.cfg().MCPServerAuthToken) != ""
				}, func() {
					uikit.RenderPillButton(p, "set-mcpsrv-token-clear", uikit.IconClose, i18n.T("t_mcpsrv_btn_clear_token"), false, func() {
						m.ApplyAuthToken("")
					})
				})
			})
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		// 4. One-click index Rules / Skills / personal command snippets into hybrid memory search
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_mcpsrv_index_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
					ui.Show(func() bool {
						m.indexRev.Track()
						return st.lastIndexCount > 0
					}, func() {
						ui.Box().Style(s.Padding(1, 5), s.Radius(5), s.Background(p.SuccessSoft), s.NoShrink(true)).Children(func() {
							ui.Text(func() string {
								m.indexRev.Track()
								return i18n.Tf("t_mcpsrv_index_badge_count", i18n.Args{"count": st.lastIndexCount})
							}).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Success), s.SingleLine(true))
						})
					})
				})

				ui.Text(i18n.T("t_mcpsrv_index_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
			})
			idxBtn := ui.ButtonBase().Key("pb-set-mcpsrv-index").Style(
				s.MinHeight(28),
				s.Padding(4, 10),
				s.Radius(p.ControlRadius),
				s.Align(s.Center),
				s.Gap(5),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.BorderWidth(1),
				s.Background(func() s.Color {
					m.indexRev.Track()
					if st.indexing {
						return p.AccentSoft
					}
					return p.Card
				}),
				s.BorderColor(func() s.Color {
					m.indexRev.Track()
					if st.indexing {
						return p.AccentBorder
					}
					return p.Border
				}),
				s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
			).Label(i18n.T("t_mcpsrv_btn_index_memory")).Disabled(func() bool {
				m.indexRev.Track()
				return st.indexing
			})
			idxBtn.Children(func() {
				fg := func() s.Color {
					m.indexRev.Track()
					if st.indexing {
						return p.AccentActiveFG
					}
					return p.TextSecondary
				}
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(13, 13), s.TextColor(fg), s.NoShrink(true))
				ui.Text(func() string {
					m.indexRev.Track()
					if st.indexing {
						return i18n.T("t_mcpsrv_btn_indexing")
					}
					return i18n.T("t_mcpsrv_btn_index_memory")
				}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fg), s.SingleLine(true))
			})
			idxBtn.OnClick(m.indexRev.Action(func() {
				if !st.indexing {
					m.IndexRulesAndSkillsToSearchAsync()
				}
			}))
		})

		ui.Show(func() bool {
			m.indexRev.Track()
			return st.lastIndexErr != ""
		}, func() {
			ui.Text(func() string {
				m.indexRev.Track()
				m.statusRev.Track()
				if m.cfg().PrivacyMask {
					return privacy.MaskFreeText(privacy.MaskPath(st.lastIndexErr))
				}
				return st.lastIndexErr
			}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger))
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		// 5. Claude / Cursor / Codex MCP client JSON snippet (Stdio / HTTP toggle + copy)
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Text(i18n.T("t_mcpsrv_snippet_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))

				renderModeChip := func(mode, key, label string) {
					chip := ui.ButtonBase().Key("chip-"+key).Style(
						s.MinHeight(25),
						s.Padding(3, 9),
						s.Radius(p.ChipRadius),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.BorderWidth(1),
						s.Background(func() s.Color {
							m.snippetRev.Track()
							if st.snippetMode == mode {
								return p.AccentSoft
							}
							return p.Card
						}),
						s.BorderColor(func() s.Color {
							m.snippetRev.Track()
							if st.snippetMode == mode {
								return p.AccentBorder
							}
							return p.Border
						}),
						s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong)),
					).Label(label)
					chip.Children(func() {
						ui.Text(label).Style(
							s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.SingleLine(true),
							s.TextColor(func() s.Color {
								m.snippetRev.Track()
								if st.snippetMode == mode {
									return p.AccentActiveFG
								}
								return p.TextSecondary
							}),
						)
					})
					chip.OnClick(m.snippetRev.Action(func() {
						st.snippetMode = mode
					}))
				}

				renderModeChip("stdio", "mcpsrv-mode-stdio", i18n.T("t_mcpsrv_snippet_mode_stdio"))
				renderModeChip("http", "mcpsrv-mode-http", i18n.T("t_mcpsrv_snippet_mode_http"))

				uikit.RenderPrimaryAction(p, "set-mcpsrv-copy-json", uikit.IconCopy, i18n.T("t_mcpsrv_btn_copy_config"), func() {
					m.copyToClipboard(i18n.T("t_mcpsrv_copy_config_label"), m.BuildClientJSON(st.snippetMode))
				})
			})

			ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(p.ControlRadius), s.Background(p.CodeBg), s.BorderWidth(1), s.BorderColor(p.Border)).Direction(ui.LeftToRight).Children(func() {
				ui.Text(func() string {
					m.snippetRev.Track()
					m.statusRev.Track()
					return m.DisplayClientJSON(st.snippetMode)
				}).Selectable().Style(s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(11)), s.LineHeight(1.4), s.TextColor(p.Text)).Direction(ui.LeftToRight)
			})
		})

		ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

		// 6. Exposed 6 MCP tools security boundary manifest
		specs := mcpserver.ToolSpecs()
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(i18n.T("t_mcpsrv_tools_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_mcpsrv_tools_count", i18n.Args{"count": len(specs)}))
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				for _, tool := range specs {
					desc := tool.Description
					if k := mcpServerToolDescKey(tool.Name); k != "" {
						desc = i18n.T(k)
					}

					ui.Column().Key("mcpsrv-tool-"+tool.Name).Style(s.Width(s.Fill), s.Padding(7, 9), s.Gap(3), s.Radius(p.ControlRadius), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
							ui.Text(tool.Name).Style(s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.FontSize(p.FS(11)), s.TextColor(p.Accent), s.SingleLine(true)).Direction(ui.LeftToRight)
							if tool.ReadOnly {
								uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_mcpsrv_badge_readonly"))
							} else {
								uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_mcpsrv_badge_local_action"))
							}
						})

						ui.Text(desc).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextSecondary))
					})
				}
			})
		})
	})
}
