package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	chatarena "agent_deck/internal/modules/chat"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

func (m *Module) renderChatModule(p uikit.Palette) {
	st := m.ensureState()

	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		// Top bar: 2 sub-tabs (Multi-Model Arena + Cross-Agent Handoff & Knowledge Extraction)
		ui.Row().Style(s.Padding(10, 16), s.Gap(10), s.Align(s.Center), s.Wrap(true), s.Background(p.TopBar), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			subTabSig := uikit.BindInt(&st.SubTab, func(_ int) {
				m.tabRev.Bump()
			})
			ui.Watch(func() int {
				m.tabRev.Track()
				return st.SubTab
			}, func(v, _ int) {
				if subTabSig.Peek() != v {
					subTabSig.Set(v)
				}
			})
			uikit.RenderSegmented(p, subTabSig,
				i18n.T("t_chat_tab_arena"),
				i18n.T("t_chat_tab_handoff"),
			).Key("chat-subtab")

			badgeMode := func() int {
				m.tabRev.Track()
				if m.isDemo() {
					return 2
				}
				if m.isGatewayRunning() {
					return 1
				}
				return 0
			}
			ui.Box().Style(
				s.Padding(2, 7), s.Radius(99), s.NoShrink(true),
				s.Background(func() s.Color {
					switch badgeMode() {
					case 2:
						return p.PurpleSoft
					case 1:
						return p.SuccessSoft
					default:
						return p.WarningSoft
					}
				}),
			).Children(func() {
				ui.Text(func() string {
					switch badgeMode() {
					case 2:
						return i18n.T("t_chat_badge_demo_stream")
					case 1:
						return i18n.T("t_chat_badge_gw_online")
					default:
						return i18n.T("t_chat_badge_gw_offline")
					}
				}).Style(
					s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.SingleLine(true),
					s.TextColor(func() s.Color {
						switch badgeMode() {
						case 2:
							return p.Purple
						case 1:
							return p.Success
						default:
							return p.Warning
						}
					}),
				)
			})

			ui.Spacer()

			ui.Show(func() bool {
				m.tabRev.Track()
				return st.SubTab == SubTabArena
			}, func() {
				ui.DynamicOn(func() bool {
					m.tabRev.Track()
					m.composerRev.Track()
					return st.SystemPromptExpanded || strings.TrimSpace(st.SystemPrompt) != ""
				}, func(sysActive bool) {
					uikit.RenderPillButton(p, "chat-toggle-sys", uikit.IconSliders, i18n.T("t_chat_arena_btn_sysprompt"), sysActive, func() {
						st.SystemPromptExpanded = !st.SystemPromptExpanded
						m.composerRev.Bump()
						m.tabRev.Bump()
					})
				})

				ui.Show(func() bool {
					m.tabRev.Track()
					m.msgRev.Track()
					return len(st.Columns) < 4 && !st.Running
				}, func() {
					uikit.RenderPillButton(p, "chat-add-col", uikit.IconPlus, i18n.T("t_chat_arena_btn_add_col"), false, func() {
						m.addArenaColumn()
					})
				})
				uikit.RenderPillButton(p, "chat-clear-top", uikit.IconTrash, i18n.T("t_chat_arena_btn_clear"), false, func() {
					m.clearArenaConversation()
				})
			}, func() {
				uikit.RenderPillButton(p, "chat-goto-sess", uikit.IconSessions, i18n.T("t_chat_handoff_btn_goto_sessions"), false, func() {
					if m.host != nil {
						m.host.Navigate(host.ModuleSessions, nil)
					}
				})
			})
		})

		ui.Show(func() bool {
			m.tabRev.Track()
			return st.SubTab == SubTabArena
		}, func() {
			m.renderChatArenaTab(p, st)
		}, func() {
			m.renderChatHandoffTab(p, st)
		})
	})
}

func (m *Module) renderChatArenaTab(p uikit.Palette, st *chatUIState) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		// Collapsible System Prompt panel (kept outside streaming regions to preserve input focus)
		ui.Show(func() bool {
			m.composerRev.Track()
			return st.SystemPromptExpanded
		}, func() {
			prevHasSys := strings.TrimSpace(st.SystemPrompt) != ""
			sysSig := uikit.BindString(&st.SystemPrompt, func(v string) {
				if has := strings.TrimSpace(v) != ""; has != prevHasSys {
					prevHasSys = has
					m.tabRev.Bump()
				}
			})
			ui.Watch(func() string {
				m.composerRev.Track()
				return st.SystemPrompt
			}, func(v, _ string) {
				if sysSig.Peek() != v {
					sysSig.Set(v)
				}
			})
			ui.Column().Key("chat-sys-box").Style(s.Width(s.Fill), s.Padding(10, 16), s.Gap(6), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(i18n.T("t_chat_arena_sysprompt_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
					uikit.RenderPillButton(p, "chat-sys-hide", uikit.IconArrowUp, i18n.T("t_chat_arena_sysprompt_hide"), false, func() {
						st.SystemPromptExpanded = false
						m.composerRev.Bump()
						m.tabRev.Bump()
					})
				})

				ui.Box().Style(s.Width(s.Fill), s.Height(64), s.Padding(7, 10), s.Radius(8), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Children(func() {
					ui.TextAreaBase(sysSig).
						Placeholder(i18n.T("t_chat_arena_sysprompt_placeholder")).
						Key("chat-sys-area").
						Style(s.Width(s.Fill), s.Height(s.Fill), s.FontSize(p.FS(12)), s.TextColor(p.Text)).
						Label(i18n.T("t_chat_arena_sysprompt_label"))
				})
			})
		})

		// Active prompt banner (reactive zero-rebuild text binding)
		ui.Show(func() bool {
			m.composerRev.Track()
			return strings.TrimSpace(st.LastPrompt) != ""
		}, func() {
			ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(8, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_chat_arena_prompt_badge"))

				ui.Text(func() string {
					m.composerRev.Track()
					return uikit.TruncateText(strings.Join(strings.Fields(st.LastPrompt), " "), 180)
				}).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
			})
		})

		// Side-by-side 2-4 concurrent model columns (keyed by column IDs so streaming preserves ScrollView & input focus)
		ui.DynamicOn(func() string {
			m.msgRev.Track()
			var b strings.Builder
			for i, col := range st.Columns {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(col.ID)
			}
			return b.String()
		}, func(_ string) {
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Padding(12, 16), s.Gap(10), s.Align(s.Stretch)).Children(func() {
				for i := range st.Columns {
					m.renderArenaColumnCard(p, st, st.Columns[i].ID)
				}
			})
		})

		// Bottom composer bar (kept outside streaming regions to preserve typing focus)
		ui.Row().Style(s.Width(s.Fill), s.Padding(10, 16), s.Gap(10), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			promptSig := uikit.BindString(&st.PromptDraft)
			ui.Watch(func() string {
				m.composerRev.Track()
				return st.PromptDraft
			}, func(v, _ string) {
				if promptSig.Peek() != v {
					promptSig.Set(v)
				}
			})

			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(68), s.Padding(8, 10), s.Radius(9), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Overflow(s.Clip)).Children(func() {
				ui.TextAreaBase(promptSig).
					Placeholder(i18n.T("t_chat_arena_prompt_placeholder")).
					OnSubmit(uikit.BatchAction(func() {
						if !st.Running {
							m.startArenaComparison()
						}
					}, &m.composerRev)).
					Key("chat-prompt-area").
					Style(s.Width(s.Fill), s.Height(s.Fill), s.FontSize(p.FS(12.5)), s.TextColor(p.Text)).
					Label(i18n.T("t_chat_arena_prompt_aria"))
			})

			ui.Column().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
				ui.Show(func() bool {
					m.composerRev.Track()
					return st.Running
				}, func() {
					uikit.RenderDangerAction(p, "chat-stop", uikit.IconStop, i18n.T("t_chat_arena_btn_stop"), func() {
						m.stopArenaComparison()
					})
				}, func() {
					uikit.RenderPrimaryAction(p, "chat-send", uikit.IconPlay, i18n.T("t_chat_arena_btn_send"), func() {
						m.startArenaComparison()
					})
				})
				uikit.RenderPillButton(p, "chat-clear-btm", uikit.IconTrash, i18n.T("t_chat_arena_btn_clear"), false, func() {
					m.clearArenaConversation()
				})
			})
		})
	})
}

func findArenaColumnByID(st *chatUIState, colID string) (int, *arenaColumnUI) {
	for i := range st.Columns {
		if st.Columns[i].ID == colID {
			return i, &st.Columns[i]
		}
	}
	return -1, nil
}

func (m *Module) renderArenaColumnCard(p uikit.Palette, st *chatUIState, colID string) {
	_, initCol := findArenaColumnByID(st, colID)
	if initCol == nil {
		return
	}

	ui.Column().Key("arena-col-"+colID).Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Radius(11), s.Background(p.Card), s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			m.msgRev.Track()
			_, col := findArenaColumnByID(st, colID)
			if col == nil {
				return p.Border
			}
			if col.Winner {
				return p.Success
			}
			if col.Status == "error" {
				return p.Danger.Alpha(0.65)
			}
			if col.Running {
				return p.AccentBorder
			}
			return p.Border
		}),
		s.Overflow(s.Clip),
	).Children(func() {
		// Column header: status dot + source selector menu + model input + remove button
		ui.Column().Style(s.Width(s.Fill), s.Padding(9, 11), s.Gap(7), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Box().Style(
					uikit.SizeAttr(7, 7), s.Radius(99), s.NoShrink(true),
					s.Background(func() s.Color {
						m.msgRev.Track()
						_, col := findArenaColumnByID(st, colID)
						if col == nil {
							return p.TextMuted
						}
						switch col.Status {
						case "running":
							return p.Accent
						case "done":
							return p.Success
						case "error":
							return p.Danger
						case "canceled":
							return p.Warning
						default:
							return p.TextMuted
						}
					}),
				)

				// Source selector dropdown button (mounted once; menu builds lazily on open)
				srcBtn := ui.ButtonBase().Key("arena-src-"+colID).Style(
					s.Height(24), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.Grow(1), s.MinWidth(0),
					s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
					s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
				).Label(i18n.T("t_chat_arena_source_default"))
				srcBtn.Children(func() {
					ui.Text(func() string {
						m.msgRev.Track()
						_, col := findArenaColumnByID(st, colID)
						if col == nil {
							return i18n.T("t_chat_arena_source_default")
						}
						return firstNonEmpty(col.Label, i18n.T("t_chat_arena_source_default"))
					}).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
					ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
				})
				srcBtn.Menu(func(menu *ui.Menu) {
					sources := m.collectArenaModelSources()
					for _, src := range sources {
						srcCopy := src
						itemLbl := fmt.Sprintf("%s · %s", srcCopy.Label, srcCopy.Model)
						brandID := uikit.BrandIDForProtocol(srcCopy.Protocol)
						ico := uikit.MenuIconForSVG(uikit.IconSparkle)
						if brandID != "" {
							ico = uikit.MenuIconForAgent(brandID)
						}
						menu.Item(itemLbl).Icon(ico).OnClick(m.msgRev.Action(func() {
							if curIdx, _ := findArenaColumnByID(st, colID); curIdx >= 0 {
								m.applyArenaSourceToColumn(curIdx, srcCopy)
							}
						}))
					}
				})

				ui.Show(func() bool {
					m.msgRev.Track()
					_, col := findArenaColumnByID(st, colID)
					return col != nil && col.Winner
				}, func() {
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_chat_arena_badge_winner"))
				})

				ui.Show(func() bool {
					m.msgRev.Track()
					return len(st.Columns) > 2 && !st.Running
				}, func() {
					uikit.RenderPillButton(p, "arena-rm-"+colID, uikit.IconClose, i18n.T("t_chat_arena_btn_remove"), false, func() {
						if curIdx, _ := findArenaColumnByID(st, colID); curIdx >= 0 {
							m.removeArenaColumn(curIdx)
						}
					})
				})
			})

			// Editable Model ID input (kept outside reactive rebuilds so typing never drops focus) + reactive protocol badge
			modelSig := ui.NewSignal(initCol.Model)
			firstModelSync := true
			ui.Watch(modelSig.Get, func(v, _ string) {
				if firstModelSync {
					firstModelSync = false
					return
				}
				if _, col := findArenaColumnByID(st, colID); col != nil {
					col.Model = v
				}
			})
			ui.Watch(func() string {
				m.msgRev.Track()
				if _, col := findArenaColumnByID(st, colID); col != nil {
					return col.Model
				}
				return ""
			}, func(v, _ string) {
				if modelSig.Peek() != v {
					modelSig.Set(v)
				}
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.Padding(0, 8), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight).
					Children(func() {
						ui.TextInputBase(modelSig).
							Placeholder(i18n.T("t_chat_arena_model_placeholder")).
							Key("arena-model-"+colID).
							Style(s.Grow(1), s.MinWidth(0), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).Direction(ui.LeftToRight).
							Label(i18n.T("t_chat_arena_model_aria"))
					})
				ui.Box().Style(s.Padding(1, 5), s.Radius(5), s.Background(p.Card), s.NoShrink(true)).Children(func() {
					ui.Text(func() string {
						m.msgRev.Track()
						_, col := findArenaColumnByID(st, colID)
						if col == nil {
							return ""
						}
						if col.SourceKind == chatarena.SourceGateway {
							return i18n.T("t_chat_arena_via_gateway")
						}
						return protocolLabel(col.Protocol)
					}).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.TextMuted), s.SingleLine(true))
				})
			})
		})

		// Metrics strip (TTFT, Total, Tokens, Est Cost — fine-grained Show + reactive Text)
		ui.Row().Selectable().Style(s.Width(s.Fill), s.Padding(6, 11), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Direction(ui.LeftToRight).Children(func() {
			ui.Show(func() bool {
				m.msgRev.Track()
				_, col := findArenaColumnByID(st, colID)
				return col != nil && col.Running
			}, func() {
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_chat_arena_status_streaming"))
			})

			ui.Show(func() bool {
				m.msgRev.Track()
				_, col := findArenaColumnByID(st, colID)
				return col != nil && (col.TTFTMs > 0 || col.Status == "done")
			}, func() {
				ui.Text(func() string {
					m.msgRev.Track()
					_, col := findArenaColumnByID(st, colID)
					if col == nil {
						return ""
					}
					return i18n.Tf("t_chat_arena_metric_ttft", i18n.Args{"ms": col.TTFTMs})
				}).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.Cyan), s.SingleLine(true))
			})

			ui.Show(func() bool {
				m.msgRev.Track()
				_, col := findArenaColumnByID(st, colID)
				return col != nil && col.TotalMs > 0
			}, func() {
				ui.Text(func() string {
					m.msgRev.Track()
					_, col := findArenaColumnByID(st, colID)
					if col == nil {
						return ""
					}
					return i18n.Tf("t_chat_arena_metric_total", i18n.Args{"ms": col.TotalMs})
				}).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.SingleLine(true))
			})

			ui.Show(func() bool {
				m.msgRev.Track()
				_, col := findArenaColumnByID(st, colID)
				return col != nil && (col.InputTokens > 0 || col.OutputTokens > 0)
			}, func() {
				ui.Text(func() string {
					m.msgRev.Track()
					_, col := findArenaColumnByID(st, colID)
					if col == nil {
						return ""
					}
					return i18n.Tf("t_chat_arena_metric_tokens", i18n.Args{
						"in":  uikit.FormatTokens(col.InputTokens),
						"out": uikit.FormatTokens(col.OutputTokens),
					})
				}).Style(s.FontSize(p.FS(10.5)), s.FontFeatures("tnum"), s.TextColor(p.Accent), s.SingleLine(true))
			})

			ui.Show(func() bool {
				m.msgRev.Track()
				_, col := findArenaColumnByID(st, colID)
				return col != nil && col.EstCostUSD > 0
			}, func() {
				ui.Text(func() string {
					m.msgRev.Track()
					_, col := findArenaColumnByID(st, colID)
					if col == nil {
						return ""
					}
					return fmt.Sprintf("$%.4f", col.EstCostUSD)
				}).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.FontFeatures("tnum"), s.TextColor(p.Success), s.SingleLine(true))
			})

			ui.Show(func() bool {
				m.msgRev.Track()
				_, col := findArenaColumnByID(st, colID)
				return col != nil && col.Status == "idle" && !col.Running
			}, func() {
				ui.Text(i18n.T("t_chat_arena_status_ready")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
			})

			ui.Show(func() bool {
				m.msgRev.Track()
				_, col := findArenaColumnByID(st, colID)
				return col != nil && col.Status == "canceled"
			}, func() {
				uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_chat_arena_status_canceled"))
			})
		})

		// Scrollable Markdown response body (ScrollView stays mounted across streaming flushes)
		ui.ScrollView().Key("arena-body-"+colID).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(8)).Children(func() {
				ui.Show(func() bool {
					m.msgRev.Track()
					_, col := findArenaColumnByID(st, colID)
					return col != nil && col.Error != "" && col.Status == "error"
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(9, 11), s.Gap(6), s.Radius(8), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.35))).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
							ui.Text(i18n.T("t_chat_arena_error_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Danger), s.Grow(1))
							uikit.RenderPillButton(p, "arena-cperr-"+colID, uikit.IconCopy, i18n.T("t_chat_arena_btn_copy_error"), false, func() {
								if _, col := findArenaColumnByID(st, colID); col != nil && col.Error != "" {
									m.copyToClipboard(i18n.T("t_chat_arena_error_title"), col.Error)
								}
								uikit.MarkScopedUpdate()
							})
						})

						ui.Text(func() string {
							m.msgRev.Track()
							if _, col := findArenaColumnByID(st, colID); col != nil {
								return m.maskFreeText(col.Error)
							}
							return ""
						}).Selectable().Style(s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(11)), s.TextColor(p.Danger)).Direction(ui.LeftToRight)
					})
				})

				ui.Show(func() bool {
					m.msgRev.Track()
					_, col := findArenaColumnByID(st, colID)
					return col != nil && col.Content != ""
				}, func() {
					markdown.Stream(
						func() string {
							m.msgRev.Track()
							if _, col := findArenaColumnByID(st, colID); col != nil {
								return col.Content
							}
							return ""
						},
						func() bool {
							m.msgRev.Track()
							if _, col := findArenaColumnByID(st, colID); col != nil {
								return !col.Running
							}
							return true
						},
						m.markdownOptions(p),
					).Key("arena-md-" + colID)
				}, func() {
					ui.Show(func() bool {
						m.msgRev.Track()
						_, col := findArenaColumnByID(st, colID)
						return col != nil && (col.Running || col.Error == "")
					}, func() {
						ui.Text(func() string {
							m.msgRev.Track()
							_, col := findArenaColumnByID(st, colID)
							if col == nil {
								return ""
							}
							if col.Running {
								return i18n.T("t_chat_arena_waiting_first_token")
							}
							return i18n.T("t_chat_arena_col_idle_hint")
						}).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
					})
				})
			})
		})

		// Column footer actions: Copy Reply (static) & Mark Winner (semantic bool DynamicOn)
		ui.Row().Style(s.Width(s.Fill), s.Padding(7, 11), s.Gap(6), s.Align(s.Center), s.Wrap(true), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			uikit.RenderPillButton(p, "arena-cp-"+colID, uikit.IconCopy, i18n.T("t_chat_arena_btn_copy_reply"), false, func() {
				if _, cur := findArenaColumnByID(st, colID); cur == nil || strings.TrimSpace(cur.Content) == "" {
					m.toast(i18n.T("t_chat_arena_copy_empty_title"), "", "info")
				} else {
					m.copyToClipboard(firstNonEmpty(cur.Model, cur.Label), cur.Content)
				}
				uikit.MarkScopedUpdate()
			})

			ui.Spacer()
			ui.DynamicOn(func() bool {
				m.msgRev.Track()
				_, col := findArenaColumnByID(st, colID)
				return col != nil && col.Winner
			}, func(winner bool) {
				winLabel := i18n.T("t_chat_arena_btn_mark_winner")
				if winner {
					winLabel = i18n.T("t_chat_arena_btn_winner_marked")
				}
				uikit.RenderPillButton(p, "arena-win-"+colID, uikit.IconSparkle, winLabel, winner, func() {
					m.markArenaWinner(colID)
				})
			})
		})
	})
}

type handoffSessionListKey struct {
	rev         uint64
	totalLen    int
	firstKey    string
	lastKey     string
	query       string
	selected    string
	privacyMask bool
}

type handoffPkgKey struct {
	present     bool
	sessionID   string
	agentID     string
	title       string
	projDir     string
	files       int
	turns       int
	errors      int
	todos       int
	privacyMask bool
}

type handoffLaunchKey struct {
	target    string
	launching bool
}

type handoffSaveKey struct {
	kind   string
	saving bool
}

func (m *Module) renderChatHandoffTab(p uikit.Palette, st *chatUIState) {
	ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
		// Left sidebar: session picker + handoff metadata + 4 extraction actions
		ui.Column().Style(s.Width(346), s.NoShrink(true), s.Height(s.Fill), s.Background(p.Rail), s.BorderColor(p.Divider), s.BorderWidth(s.Pad(0, 1, 0, 0).Logical())).Children(func() {
			// Session picker header & filter (input stays outside reactive lists so typing filters live without dropping focus)
			ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(7), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(i18n.T("t_chat_handoff_select_session")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
					ui.Show(func() bool {
						m.sidebarRev.Track()
						if sp, ok := m.sessionPort(); ok && sp != nil {
							cur := sp.CurrentDetail()
							return cur != nil && cur.Meta.Key != st.HandoffSessionKey
						}
						return false
					}, func() {
						uikit.RenderPillButton(p, "ho-use-cur", uikit.IconSwitch, i18n.T("t_chat_handoff_use_current"), false, func() {
							if sp, ok := m.sessionPort(); ok && sp != nil {
								if cur := sp.CurrentDetail(); cur != nil {
									m.applyLoadedHandoffDetail(*cur, DraftKindHandoff)
								}
							}
						})
					})
				})

				querySig := uikit.BindString(&st.HandoffSessionQuery, func(_ string) {
					m.sidebarRev.Bump()
				})
				ui.Watch(func() string {
					m.sidebarRev.Track()
					return st.HandoffSessionQuery
				}, func(v, _ string) {
					if querySig.Peek() != v {
						querySig.Set(v)
					}
				})
				ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextMuted), s.NoShrink(true))
					ui.TextInputBase(querySig).
						Placeholder(i18n.T("t_chat_handoff_search_placeholder")).
						Key("ho-sess-search").
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).
						Label(i18n.T("t_chat_handoff_search_placeholder"))
				})
			})

			// Scrollable session list (ScrollView mounted once outside DynamicOn; memoized by semantic snapshot key)
			ui.ScrollView().Key("ho-sess-list").Style(s.Grow(1), s.MinHeight(120), s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Padding(8, 10), s.Gap(5)).Children(func() {
					ui.DynamicOn(func() handoffSessionListKey {
						m.sidebarRev.Track()
						var allSessions []model.SessionMeta
						if sp, ok := m.sessionPort(); ok && sp != nil {
							allSessions = sp.AllSessions()
						}
						k := handoffSessionListKey{
							rev:         st.handoffSessionsRev,
							totalLen:    len(allSessions),
							query:       st.HandoffSessionQuery,
							selected:    st.HandoffSessionKey,
							privacyMask: m.privacyMask(),
						}
						if len(allSessions) > 0 {
							k.firstKey = allSessions[0].Key
							k.lastKey = allSessions[len(allSessions)-1].Key
						}
						return k
					}, func(_ handoffSessionListKey) {
						var allSessions []model.SessionMeta
						if sp, ok := m.sessionPort(); ok && sp != nil {
							allSessions = sp.AllSessions()
						}
						timeLoc := m.cfg().EffectiveLocation()
						filteredSessions := m.filteredHandoffSessions(allSessions, st.HandoffSessionQuery)

						for _, meta := range filteredSessions {
							metaCopy := meta
							sel := st.HandoffSessionKey == metaCopy.Key
							btn := ui.ButtonBase().Key("ho-s-"+metaCopy.Key).Style(s.Width(s.Fill), s.Padding(7, 9), s.Radius(8), s.Cursor(s.CursorPointer)).Label(firstNonEmpty(metaCopy.Title, metaCopy.SessionID))
							uikit.StyleCard(btn, p, sel, false)
							if !sel {
								if p.CardBlurRadius == 0 && p.CardGradTop.A == 0 {
									btn.Style(s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)))
								} else {
									btn.Style(s.Hover(s.BorderColor(p.BorderStrong)))
								}
							}
							btn.Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
										uikit.RenderAgentIcon(p, metaCopy.AgentID, 16)
										ui.Text(firstNonEmpty(metaCopy.Title, metaCopy.SessionID)).
											Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
									})
									ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
										envTag, _ := shortSessionEnvBadge(metaCopy.EnvID, m.maskEnvLabel(metaCopy.EnvLabel))
										uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, envTag)
										ui.Text(uikit.FormatShortTime(metaCopy.LastActiveAt, timeLoc)).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
									})
								})
							})
							btn.OnClick(m.sidebarRev.Action(func() {
								m.LoadSessionForHandoff(metaCopy)
							}))
						}

						if len(filteredSessions) == 0 {
							ui.Text(i18n.T("t_chat_handoff_no_sessions_match")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(12, 6))
						}
					})
				})
			})

			// Bottom fixed card: Extracted metadata + 4 extraction triggers
			ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0)).Children(func() {
				ui.DynamicOn(func() handoffPkgKey {
					m.sidebarRev.Track()
					if st.HandoffPackage == nil {
						return handoffPkgKey{}
					}
					pkg := st.HandoffPackage
					return handoffPkgKey{
						present:     true,
						sessionID:   pkg.SessionID,
						agentID:     pkg.SourceAgentID,
						title:       pkg.Title,
						projDir:     pkg.ProjectDir,
						files:       len(pkg.ModifiedFiles),
						turns:       len(pkg.RecentTurns),
						errors:      len(pkg.Errors),
						todos:       len(pkg.TodoItems),
						privacyMask: m.privacyMask(),
					}
				}, func(k handoffPkgKey) {
					if !k.present || st.HandoffPackage == nil {
						return
					}
					pkg := st.HandoffPackage
					ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
							uikit.RenderAgentIcon(p, pkg.SourceAgentID, 16)
							ui.Text(firstNonEmpty(pkg.Title, pkg.SessionID)).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						})
						if pkg.ProjectDir != "" {
							ui.Text(m.maskPath(pkg.ProjectDir)).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
						}
						ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
							uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_chat_handoff_stat_files", i18n.Args{"count": len(pkg.ModifiedFiles)}))
							uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.Tf("t_chat_handoff_stat_turns", i18n.Args{"count": len(pkg.RecentTurns)}))
							if len(pkg.Errors) > 0 {
								uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.Tf("t_chat_handoff_stat_errors", i18n.Args{"count": len(pkg.Errors)}))
							}
							uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.Tf("t_chat_handoff_stat_todos", i18n.Args{"count": len(pkg.TodoItems)}))
						})
					})
				})

				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					uikit.RenderPrimaryAction(p, "ho-gen-local", uikit.IconBolt, i18n.T("t_chat_handoff_btn_local"), func() {
						m.generateLocalHandoffNow()
					})

					ui.DynamicOn(func() bool {
						m.sidebarRev.Track()
						return st.HandoffRefining
					}, func(refining bool) {
						refineLbl := i18n.T("t_chat_handoff_btn_ai_refine")
						if refining {
							refineLbl = i18n.T("t_chat_handoff_btn_refining")
						}
						uikit.RenderPillButton(p, "ho-ai-refine", uikit.IconSparkle, refineLbl, refining, func() {
							if !st.HandoffRefining {
								m.refineHandoffWithAIAsync()
							}
						})
					})
				})
				ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
					ui.DynamicOn(func() string {
						m.sidebarRev.Track()
						return st.HandoffDraftKind
					}, func(kind string) {
						uikit.RenderPillButton(p, "ho-gen-rule", uikit.IconRules, i18n.T("t_chat_handoff_btn_extract_rule"), kind == DraftKindRule, func() {
							m.generateHandoffRuleOrSkillNow(DraftKindRule)
						})

						uikit.RenderPillButton(p, "ho-gen-skill", uikit.IconBook, i18n.T("t_chat_handoff_btn_extract_skill"), kind == DraftKindSkill, func() {
							m.generateHandoffRuleOrSkillNow(DraftKindSkill)
						})
					})
				})
			})
		})

		// Right panel: Editable Markdown preview + target agent inject & save actions
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			// Draft header toolbar
			ui.Row().Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Box().Style(
					s.Padding(2, 7), s.Radius(99), s.NoShrink(true),
					s.Background(func() s.Color {
						m.handoffRev.Track()
						switch st.HandoffDraftKind {
						case DraftKindRule:
							return p.CyanSoft
						case DraftKindSkill:
							return p.PurpleSoft
						default:
							return p.AccentSoft
						}
					}),
				).Children(func() {
					ui.Text(func() string {
						m.handoffRev.Track()
						switch st.HandoffDraftKind {
						case DraftKindRule:
							return i18n.T("t_chat_handoff_kind_rule")
						case DraftKindSkill:
							return i18n.T("t_chat_handoff_kind_skill")
						default:
							return i18n.T("t_chat_handoff_kind_handoff")
						}
					}).Style(
						s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.SingleLine(true),
						s.TextColor(func() s.Color {
							m.handoffRev.Track()
							switch st.HandoffDraftKind {
							case DraftKindRule:
								return p.Cyan
							case DraftKindSkill:
								return p.Purple
							default:
								return p.Accent
							}
						}),
					)
				})

				ui.Show(func() bool {
					m.handoffRev.Track()
					return st.HandoffFilename != ""
				}, func() {
					ui.Text(func() string {
						m.handoffRev.Track()
						return st.HandoffFilename
					}).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
				})

				ui.DynamicOn(func() int {
					m.handoffRev.Track()
					if st.HandoffLoading {
						return 1
					}
					if st.HandoffRefining {
						return 2
					}
					return 0
				}, func(phase int) {
					switch phase {
					case 1:
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_chat_handoff_loading"))
					case 2:
						uikit.RenderBadge(p, p.PurpleSoft, p.Purple, i18n.T("t_chat_handoff_btn_refining"))
					}
				})

				ui.Spacer()

				// Target Rule File selector when saving as Rule (mounted once; menu builds lazily on open)
				ui.Show(func() bool {
					m.handoffRev.Track()
					return st.HandoffDraftKind != DraftKindSkill && len(m.ruleFiles()) > 0
				}, func() {
					rBtn := ui.ButtonBase().Key("ho-rule-tgt").Style(
						s.Height(26), s.Padding(0, 9), s.Radius(7), s.Align(s.Center), s.Gap(5), s.Cursor(s.CursorPointer), s.NoShrink(true),
						s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
						s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
					).Label(i18n.T("t_chat_handoff_rule_target_default"))
					rBtn.Children(func() {
						ui.Icon(uikit.IconRules).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextSecondary), s.NoShrink(true))
						ui.Text(func() string {
							m.handoffRev.Track()
							rf, ok := m.resolveTargetRuleFileForHandoff()
							ruleLbl := i18n.T("t_chat_handoff_rule_target_default")
							if ok {
								ruleLbl = rf.Title
							}
							return uikit.TruncateText(ruleLbl, 28)
						}).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
						ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
					})
					rBtn.Menu(func(menu *ui.Menu) {
						for _, item := range m.ruleFiles() {
							itemCopy := item
							menu.Item(m.maskEnvLabel(itemCopy.EnvLabel) + " · " + itemCopy.Title).Icon(uikit.MenuIconForSVG(uikit.IconRules)).OnClick(m.handoffRev.Action(func() {
								st.HandoffSaveRuleID = itemCopy.ID
							}))
						}
					})
				})
			})

			// Editable Markdown editor body (keyed by *editor.State identity so unrelated updates never remount editor.View)
			ui.DynamicOn(func() *editor.State {
				m.handoffRev.Track()
				return st.HandoffEditor
			}, func(ed *editor.State) {
				if ed == nil {
					ui.Column().Selectable().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(func() {
						ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(28, 28), s.TextColor(p.TextMuted))
						ui.Text(i18n.T("t_chat_handoff_empty_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
						ui.Text(i18n.T("t_chat_handoff_empty_desc")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
					})
					return
				}
				uikit.AttachEditorFont(ed, p, 0)
				ed.Refresh()
				ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Direction(ui.LeftToRight).Children(func() {
					editor.View(ed).Style(s.Grow(1), s.Width(s.Fill))
				})
			})

			// Bottom Action Bar: target agent chips + Launch Terminal / Copy / Save to Rules or Skills
			ui.Column().Style(s.Width(s.Fill), s.Padding(10, 14), s.Gap(8), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_chat_handoff_target_agent_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.NoShrink(true))
					targets := []struct {
						id     string
						iconID string
						label  string
					}{
						{"claude", "claude", "Claude"},
						{"codex", "codex", "Codex"},
						{"gemini", "gemini", "Gemini"},
						{"opencode", "opencode", "OpenCode"},
						{"agy", "antigravity", "Agy"},
					}
					ui.DynamicOn(func() string {
						m.handoffRev.Track()
						return st.HandoffTargetAgent
					}, func(activeTarget string) {
						for _, t := range targets {
							tgtID := t.id
							uikit.RenderAgentChip(p, "ho-tgt-"+tgtID, t.iconID, t.label, activeTarget == tgtID, func() {
								st.HandoffTargetAgent = tgtID
								m.handoffRev.Bump()
							})
						}
					})
				})

				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.DynamicOn(func() handoffLaunchKey {
						m.handoffRev.Track()
						return handoffLaunchKey{
							target:    st.HandoffTargetAgent,
							launching: st.HandoffLaunching,
						}
					}, func(k handoffLaunchKey) {
						launchLbl := i18n.Tf("t_chat_handoff_btn_launch_term", i18n.Args{"agent": shortAgentName(normalizeHandoffAgentID(k.target))})
						if k.launching {
							launchLbl = i18n.T("t_chat_handoff_btn_launching")
						}
						uikit.RenderPrimaryAction(p, "ho-launch-term", uikit.IconTerminal, launchLbl, func() {
							if !st.HandoffLaunching {
								m.launchHandoffInAgentTerminal(st.HandoffTargetAgent)
							}
						})
					})

					uikit.RenderPillButton(p, "ho-copy-md", uikit.IconCopy, i18n.T("t_chat_handoff_btn_copy_md"), false, func() {
						txt := strings.TrimSpace(m.currentHandoffEditorText())
						if txt == "" {
							m.toast(i18n.T("t_chat_handoff_empty_content_title"), "", "info")
						} else {
							m.copyToClipboard(firstNonEmpty(st.HandoffFilename, "handoff.md"), txt)
						}
						uikit.MarkScopedUpdate()
					})

					ui.DynamicOn(func() handoffSaveKey {
						m.handoffRev.Track()
						return handoffSaveKey{
							kind:   st.HandoffDraftKind,
							saving: st.HandoffSaving,
						}
					}, func(k handoffSaveKey) {
						saveLbl := i18n.T("t_chat_handoff_btn_save_rule")
						saveIcon := uikit.IconRules
						if k.kind == DraftKindSkill {
							saveLbl = i18n.T("t_chat_handoff_btn_save_skill")
							saveIcon = uikit.IconBook
						}
						if k.saving {
							saveLbl = i18n.T("t_chat_handoff_btn_saving")
						}
						uikit.RenderPillButton(p, "ho-save-rs", saveIcon, saveLbl, k.saving, func() {
							if !st.HandoffSaving {
								m.saveHandoffDraftToRulesOrSkillsAsync()
							}
						})
					})

					ui.Show(func() bool {
						m.handoffRev.Track()
						return st.HandoffFilename != ""
					}, func() {
						ui.Spacer()
						ui.Text(func() string {
							m.handoffRev.Track()
							return filepath.Base(st.HandoffFilename)
						}).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
					})
				})
			})
		})
	})
}

func (m *Module) markdownOptions(p uikit.Palette) *markdown.Options {
	st := m.ensureState()
	key := markdownOptionsCacheKey{
		dark:          p.Dark,
		presetID:      p.PresetID,
		locale:        i18n.Active(),
		monoFont:      p.MonoFont,
		fontScale:     p.FontScale,
		fontWeight:    p.FontWeight,
		monoWeight:    p.MonoFontWeight,
		controlRadius: p.ControlRadius,
	}
	if st.mdOptsCache != nil && st.mdOptsKey == key {
		return st.mdOptsCache
	}
	opts := uikit.MarkdownOptions(p, uikit.MarkdownCodeLabels{
		Copy:            i18n.T("t_md_code_copy"),
		Copied:          i18n.T("t_md_code_copied"),
		PasteToTerminal: i18n.T("t_md_code_paste_terminal"),
		RunInTerminal:   i18n.T("t_md_code_run_terminal"),
	}, uikit.MarkdownCodeCallbacks{
		OnPaste: m.pasteMarkdownCodeToTerminal,
		OnRun:   m.runMarkdownCodeInTerminal,
	})
	st.mdOptsKey = key
	st.mdOptsCache = opts
	return opts
}

// splitCompletedMarkdownBlocks splits streaming Markdown at completed top-level
// blank-line boundaries while keeping any open fenced code block (``` or ~~~) intact in tail.
func splitCompletedMarkdownBlocks(content string) (completed []string, tail string) {
	if content == "" {
		return nil, ""
	}
	var (
		inFence    bool
		fenceChar  byte
		fenceLen   int
		blockStart = -1
		blockEnd   = -1
		pos        = 0
		n          = len(content)
	)
	for pos < n {
		lineStart := pos
		nl := strings.IndexByte(content[pos:], '\n')
		var lineEnd, nextPos int
		if nl < 0 {
			lineEnd = n
			nextPos = n
		} else {
			lineEnd = pos + nl
			nextPos = lineEnd + 1
		}
		line := content[lineStart:lineEnd]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}

		if isMarkdownBlankLine(line) {
			if !inFence && blockStart >= 0 {
				completed = append(completed, content[blockStart:blockEnd])
				blockStart = -1
				blockEnd = -1
			}
			pos = nextPos
			continue
		}

		if blockStart < 0 {
			blockStart = lineStart
		}
		blockEnd = lineStart + len(line)

		if !inFence {
			if ch, flen, ok := parseMarkdownFenceOpen(line); ok {
				inFence = true
				fenceChar = ch
				fenceLen = flen
			}
		} else if isMarkdownFenceClose(line, fenceChar, fenceLen) {
			inFence = false
			fenceChar = 0
			fenceLen = 0
		}

		pos = nextPos
	}

	if blockStart >= 0 {
		tail = content[blockStart:n]
	}
	return completed, tail
}

func isMarkdownBlankLine(line string) bool {
	for i := 0; i < len(line); i++ {
		if line[i] != ' ' && line[i] != '\t' {
			return false
		}
	}
	return true
}

func parseMarkdownFenceOpen(line string) (byte, int, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) {
		return 0, 0, false
	}
	ch := line[i]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	j := i
	for j < len(line) && line[j] == ch {
		j++
	}
	flen := j - i
	if flen < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(line[j:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, flen, true
}

func isMarkdownFenceClose(line string, fenceChar byte, fenceLen int) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || line[i] != fenceChar {
		return false
	}
	j := i
	for j < len(line) && line[j] == fenceChar {
		j++
	}
	if j-i < fenceLen {
		return false
	}
	return isMarkdownBlankLine(line[j:])
}

func (m *Module) pasteMarkdownCodeToTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || m.host == nil {
		return
	}
	if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.host.Services()); ok && dp != nil {
		if dp.PasteIntoActiveTerminal(clean) {
			return
		}
	}
	if bus := m.host.Events(); bus != nil {
		uistore.Publish(bus, host.TerminalPasteRequestEvent{Text: clean})
	}
}

func (m *Module) runMarkdownCodeInTerminal(code string) {
	clean := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(clean) == "" || m.host == nil {
		return
	}
	if dp, ok := host.LookupService[host.TerminalCommandDispatchPort](m.host.Services()); ok && dp != nil {
		if dp.RunInNewTerminal(clean) {
			return
		}
	}
	req := host.TerminalLaunchRequest{
		Title:   uikit.TruncateText(strings.Join(strings.Fields(clean), " "), 36),
		Command: clean,
	}
	if tp, ok := host.LookupService[host.TerminalPort](m.host.Services()); ok && tp != nil {
		if err := tp.Open(req); err == nil {
			return
		}
	}
	if tp := m.host.Terminal(); tp != nil {
		_ = tp.Open(req)
	}
}
