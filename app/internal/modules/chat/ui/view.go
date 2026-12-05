package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	chatarena "agent_deck/internal/modules/chat"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

func (m *Module) renderChatModule(c *ui.Context, p uikit.Palette) {
	st := m.ensureState()

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		// Top bar: 2 sub-tabs (Multi-Model Arena + Cross-Agent Handoff & Knowledge Extraction)
		ui.Row(c).Padding(10, 16).Gap(10).AlignItems(ui.Center).Wrap().
			Background(p.TopBar).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Segmented(c.Key("chat-subtab"), &st.SubTab,
				i18n.T("t_chat_tab_arena"),
				i18n.T("t_chat_tab_handoff"),
			)

			if m.isDemo() {
				uikit.RenderBadge(c, p, p.PurpleSoft, p.Purple, i18n.T("t_chat_badge_demo_stream"))
			} else if m.isGatewayRunning() {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_chat_badge_gw_online"))
			} else {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_chat_badge_gw_offline"))
			}

			ui.Spacer(c)

			if st.SubTab == SubTabArena {
				sysActive := st.SystemPromptExpanded || strings.TrimSpace(st.SystemPrompt) != ""
				if uikit.RenderPillButton(c, p, "chat-toggle-sys", uikit.IconSliders, i18n.T("t_chat_arena_btn_sysprompt"), sysActive) {
					st.SystemPromptExpanded = !st.SystemPromptExpanded
				}
				if len(st.Columns) < 4 && !st.Running {
					if uikit.RenderPillButton(c, p, "chat-add-col", uikit.IconPlus, i18n.T("t_chat_arena_btn_add_col"), false) {
						m.addArenaColumn()
					}
				}
				if uikit.RenderPillButton(c, p, "chat-clear-top", uikit.IconTrash, i18n.T("t_chat_arena_btn_clear"), false) {
					m.clearArenaConversation()
				}
			} else {
				if uikit.RenderPillButton(c, p, "chat-goto-sess", uikit.IconSessions, i18n.T("t_chat_handoff_btn_goto_sessions"), false) {
					if m.host != nil {
						m.host.Navigate(host.ModuleSessions, nil)
					}
				}
			}
		})

		if st.SubTab == SubTabArena {
			m.renderChatArenaTab(c, p, st)
		} else {
			m.renderChatHandoffTab(c, p, st)
		}
	})
}

func (m *Module) renderChatArenaTab(c *ui.Context, p uikit.Palette, st *chatUIState) {
	sources := m.collectArenaModelSources()

	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		// Collapsible System Prompt panel
		if st.SystemPromptExpanded {
			ui.Column(c.Key("chat-sys-box")).FillWidth().Padding(10, 16).Gap(6).
				Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, i18n.T("t_chat_arena_sysprompt_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
					if uikit.RenderPillButton(c, p, "chat-sys-hide", uikit.IconArrowUp, i18n.T("t_chat_arena_sysprompt_hide"), false) {
						st.SystemPromptExpanded = false
					}
				})
				ui.Box(c).FillWidth().Height(64).Padding(7, 10).Radius(8).
					Background(p.Input).Border(1, p.Border).Clip().Children(func() {
					ui.TextAreaBase(c.Key("chat-sys-area"), &st.SystemPrompt).
						Fill().FontSize(p.FS(12)).TextColor(p.Text).
						Placeholder(i18n.T("t_chat_arena_sysprompt_placeholder")).
						Label(i18n.T("t_chat_arena_sysprompt_label"))
				})
			})
		}

		// Active prompt banner when a round has been sent
		if strings.TrimSpace(st.LastPrompt) != "" {
			ui.Row(c).Selectable().FillWidth().Padding(8, 16).Gap(8).AlignItems(ui.Center).
				Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_chat_arena_prompt_badge"))
				ui.Text(c, uikit.TruncateText(strings.Join(strings.Fields(st.LastPrompt), " "), 180)).
					FontSize(p.FS(12)).FontWeight(p.FW(500)).TextColor(p.Text).Grow(1).SingleLine()
			})
		}

		// Side-by-side 2-4 concurrent model columns
		removeIdx := -1
		ui.Row(c).Grow(1).MinHeight(0).Padding(12, 16).Gap(10).AlignItems(ui.Stretch).Children(func() {
			for i := range st.Columns {
				if m.renderArenaColumnCard(c, p, st, i, sources) {
					removeIdx = i
				}
			}
		})
		if removeIdx >= 0 {
			m.removeArenaColumn(removeIdx)
		}

		// Bottom composer bar
		ui.Row(c).FillWidth().Padding(10, 16).Gap(10).AlignItems(ui.Center).
			Background(p.Card).BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Height(68).Padding(8, 10).Radius(9).
				Background(p.Input).Border(1, p.BorderStrong).Clip().Children(func() {
				inp := ui.TextAreaBase(c.Key("chat-prompt-area"), &st.PromptDraft).
					Fill().FontSize(p.FS(12.5)).TextColor(p.Text).
					Placeholder(i18n.T("t_chat_arena_prompt_placeholder")).
					Label(i18n.T("t_chat_arena_prompt_aria"))
				if inp.Shortcut(ui.Cmd, ui.KeyEnter) && !st.Running {
					m.startArenaComparison()
				}
			})

			ui.Column(c).Gap(6).Shrink(0).Children(func() {
				if st.Running {
					if uikit.RenderDangerAction(c, p, "chat-stop", uikit.IconStop, i18n.T("t_chat_arena_btn_stop")) {
						m.stopArenaComparison()
					}
				} else {
					if uikit.RenderPrimaryAction(c, p, "chat-send", uikit.IconPlay, i18n.T("t_chat_arena_btn_send")) {
						m.startArenaComparison()
					}
				}
				if uikit.RenderPillButton(c, p, "chat-clear-btm", uikit.IconTrash, i18n.T("t_chat_arena_btn_clear"), false) {
					m.clearArenaConversation()
				}
			})
		})
	})
}

func (m *Module) renderArenaColumnCard(c *ui.Context, p uikit.Palette, st *chatUIState, idx int, sources []arenaModelSource) bool {
	col := &st.Columns[idx]
	removeClicked := false
	borderCol := p.Border
	if col.Winner {
		borderCol = p.Success
	} else if col.Status == "error" {
		borderCol = p.Danger.Alpha(0.65)
	} else if col.Running {
		borderCol = p.AccentBorder
	}

	ui.Column(c.Key("arena-col-"+col.ID)).Grow(1).MinWidth(0).FillHeight().Radius(11).
		Background(p.Card).Border(1, borderCol).Clip().Children(func() {
		// Column header: status dot + source selector menu + model input + remove button
		ui.Column(c).FillWidth().Padding(9, 11).Gap(7).
			Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				dotCol := p.TextMuted
				switch col.Status {
				case "running":
					dotCol = p.Accent
				case "done":
					dotCol = p.Success
				case "error":
					dotCol = p.Danger
				case "canceled":
					dotCol = p.Warning
				}
				ui.Box(c).Size(7, 7).Radius(99).Background(dotCol).Shrink(0)

				// Source selector dropdown button
				srcLabel := firstNonEmpty(col.Label, i18n.T("t_chat_arena_source_default"))
				srcBtn := ui.ButtonBase(c.Key("arena-src-"+col.ID)).Height(24).Padding(0, 8).Radius(6).
					AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(srcLabel).Grow(1).MinWidth(0)
				if srcBtn.Hovered() {
					srcBtn.Background(p.CardHover).Border(1, p.BorderStrong)
				} else {
					srcBtn.Background(p.Card).Border(1, p.Border)
				}
				srcBtn.Children(func() {
					ui.Text(c, srcLabel).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
					ui.Icon(c, uikit.IconChevronDown).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
				})
				srcBtn.Menu(func(menu *ui.Menu) {
					for _, src := range sources {
						srcCopy := src
						itemLbl := fmt.Sprintf("%s · %s", srcCopy.Label, srcCopy.Model)
						if menu.Item(itemLbl).Chosen() {
							m.applyArenaSourceToColumn(idx, srcCopy)
						}
					}
				})

				if col.Winner {
					uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_chat_arena_badge_winner"))
				}
				if len(st.Columns) > 2 && !st.Running {
					if uikit.RenderPillButton(c, p, "arena-rm-"+col.ID, uikit.IconClose, i18n.T("t_chat_arena_btn_remove"), false) {
						removeClicked = true
					}
				}
			})

			// Editable Model ID input + protocol badge
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(6).Direction(ui.LeftToRight).
					Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c.Key("arena-model-"+col.ID), &col.Model).
						Grow(1).MinWidth(0).Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(11.5)).
						Direction(ui.LeftToRight).TextColor(p.Text).
						Placeholder(i18n.T("t_chat_arena_model_placeholder")).
						Label(i18n.T("t_chat_arena_model_aria"))
				})
				protoTxt := protocolLabel(col.Protocol)
				if col.SourceKind == chatarena.SourceGateway {
					protoTxt = i18n.T("t_chat_arena_via_gateway")
				}
				uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, protoTxt)
			})
		})

		// Metrics strip (TTFT, Total, Tokens, Est Cost)
		ui.Row(c).Selectable().FillWidth().Padding(6, 11).Gap(8).AlignItems(ui.Center).Wrap().
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Direction(ui.LeftToRight).Children(func() {
			if col.Running {
				uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_chat_arena_status_streaming"))
			}
			if col.TTFTMs > 0 || col.Status == "done" {
				ui.Text(c, i18n.Tf("t_chat_arena_metric_ttft", i18n.Args{"ms": col.TTFTMs})).
					FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Cyan).SingleLine()
			}
			if col.TotalMs > 0 {
				ui.Text(c, i18n.Tf("t_chat_arena_metric_total", i18n.Args{"ms": col.TotalMs})).
					FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine()
			}
			if col.InputTokens > 0 || col.OutputTokens > 0 {
				ui.Text(c, i18n.Tf("t_chat_arena_metric_tokens", i18n.Args{
					"in":  uikit.FormatTokens(col.InputTokens),
					"out": uikit.FormatTokens(col.OutputTokens),
				})).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.Accent).SingleLine()
			}
			if col.EstCostUSD > 0 {
				ui.Textf(c, "$%.4f", col.EstCostUSD).
					FontSize(p.FS(10.5)).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Success).SingleLine()
			}
			if col.Status == "idle" && !col.Running {
				ui.Text(c, i18n.T("t_chat_arena_status_ready")).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
			}
			if col.Status == "canceled" {
				uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_chat_arena_status_canceled"))
			}
		})

		// Scrollable Markdown response body
		ui.Scroll(c.Key("arena-body-"+col.ID)).Grow(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).Selectable().FillWidth().Padding(12, 14).Gap(8).Children(func() {
				if col.Error != "" && col.Status == "error" {
					ui.Column(c).FillWidth().Padding(9, 11).Gap(6).Radius(8).
						Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Icon(c, uikit.IconAlert).Size(13, 13).TextColor(p.Danger).Shrink(0)
							ui.Text(c, i18n.T("t_chat_arena_error_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Danger).Grow(1)
							if uikit.RenderPillButton(c, p, "arena-cperr-"+col.ID, uikit.IconCopy, i18n.T("t_chat_arena_btn_copy_error"), false) {
								m.copyToClipboard(i18n.T("t_chat_arena_error_title"), col.Error)
							}
						})
						ui.Text(c, col.Error).Selectable().Font(p.Mono()).FontWeight(p.MonoWeight()).
							FontSize(p.FS(11)).TextColor(p.Danger).Direction(ui.LeftToRight)
					})
				}

				if col.Content != "" {
					markdown.View(c, col.Content, nil)
				} else if col.Running {
					ui.Text(c, i18n.T("t_chat_arena_waiting_first_token")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				} else if col.Error == "" {
					ui.Text(c, i18n.T("t_chat_arena_col_idle_hint")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				}
			})
		})

		// Column footer actions: Copy Reply & Mark Winner
		ui.Row(c).FillWidth().Padding(7, 11).Gap(6).AlignItems(ui.Center).Wrap().
			Background(p.SurfaceSub).BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			if uikit.RenderPillButton(c, p, "arena-cp-"+col.ID, uikit.IconCopy, i18n.T("t_chat_arena_btn_copy_reply"), false) {
				if strings.TrimSpace(col.Content) == "" {
					m.toast(i18n.T("t_chat_arena_copy_empty_title"), "", "info")
				} else {
					m.copyToClipboard(firstNonEmpty(col.Model, col.Label), col.Content)
				}
			}
			ui.Spacer(c)
			winLabel := i18n.T("t_chat_arena_btn_mark_winner")
			if col.Winner {
				winLabel = i18n.T("t_chat_arena_btn_winner_marked")
			}
			if uikit.RenderPillButton(c, p, "arena-win-"+col.ID, uikit.IconSparkle, winLabel, col.Winner) {
				m.markArenaWinner(col.ID)
			}
		})
	})
	return removeClicked
}

func (m *Module) renderChatHandoffTab(c *ui.Context, p uikit.Palette, st *chatUIState) {
	var (
		allSessions   []model.SessionMeta
		currentDetail *model.SessionDetail
	)
	if sp, ok := m.sessionPort(); ok && sp != nil {
		allSessions = sp.AllSessions()
		currentDetail = sp.CurrentDetail()
	}
	ruleFiles := m.ruleFiles()
	timeLoc := m.cfg().EffectiveLocation()

	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		// Left sidebar: session picker + handoff metadata + 4 extraction actions
		ui.Column(c).Width(346).Shrink(0).FillHeight().Background(p.Rail).
			BorderEndWidth(1).BorderColor(p.Divider).Children(func() {
			// Session picker header & filter
			ui.Column(c).FillWidth().Padding(10, 12).Gap(7).
				BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_chat_handoff_select_session")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if currentDetail != nil && currentDetail.Meta.Key != st.HandoffSessionKey {
						if uikit.RenderPillButton(c, p, "ho-use-cur", uikit.IconSwitch, i18n.T("t_chat_handoff_use_current"), false) {
							m.applyLoadedHandoffDetail(*currentDetail, DraftKindHandoff)
						}
					}
				})
				ui.Row(c).FillWidth().Height(28).Padding(0, 8).Radius(7).
					Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Gap(6).Children(func() {
					ui.Icon(c, uikit.IconSearch).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
					ui.TextInputBase(c.Key("ho-sess-search"), &st.HandoffSessionQuery).
						Grow(1).MinWidth(0).FontSize(p.FS(11.5)).TextColor(p.Text).
						Placeholder(i18n.T("t_chat_handoff_search_placeholder")).
						Label(i18n.T("t_chat_handoff_search_placeholder"))
				})
			})

			// Scrollable session list
			q := strings.ToLower(strings.TrimSpace(st.HandoffSessionQuery))
			ui.Scroll(c.Key("ho-sess-list")).Grow(1).MinHeight(120).FillWidth().Children(func() {
				ui.Column(c).Padding(8, 10).Gap(5).Children(func() {
					shown := 0
					for _, meta := range allSessions {
						if q != "" {
							hay := strings.ToLower(meta.Title + " " + meta.AgentName + " " + meta.ProjectDir + " " + meta.SessionID)
							if !strings.Contains(hay, q) {
								continue
							}
						}
						metaCopy := meta
						sel := st.HandoffSessionKey == metaCopy.Key
						btn := ui.ButtonBase(c.Key("ho-s-"+metaCopy.Key)).FillWidth().Padding(7, 9).Radius(8).
							Cursor(ui.CursorPointer).Label(firstNonEmpty(metaCopy.Title, metaCopy.SessionID))
						uikit.StyleCard(btn, p, sel, btn.Hovered())
						btn.Children(func() {
							ui.Column(c).FillWidth().Gap(3).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
									uikit.RenderAgentIcon(c, p, metaCopy.AgentID, 16)
									ui.Text(c, firstNonEmpty(metaCopy.Title, metaCopy.SessionID)).
										FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
								})
								ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
									envTag, _ := shortSessionEnvBadge(metaCopy.EnvID, metaCopy.EnvLabel)
									uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, envTag)
									ui.Text(c, uikit.FormatShortTime(metaCopy.LastActiveAt, timeLoc)).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).Grow(1).SingleLine()
								})
							})
						})
						if btn.Clicked() {
							m.LoadSessionForHandoff(metaCopy)
						}
						shown++
						if shown >= 60 {
							break
						}
					}
					if shown == 0 {
						ui.Text(c, i18n.T("t_chat_handoff_no_sessions_match")).FontSize(p.FS(11.5)).TextColor(p.TextMuted).Padding(12, 6)
					}
				})
			})

			// Bottom fixed card: Extracted metadata + 4 extraction triggers
			ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Background(p.Card).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
				if st.HandoffPackage != nil {
					pkg := st.HandoffPackage
					ui.Column(c).FillWidth().Padding(8, 10).Gap(5).Radius(8).
						Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							uikit.RenderAgentIcon(c, p, pkg.SourceAgentID, 16)
							ui.Text(c, firstNonEmpty(pkg.Title, pkg.SessionID)).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						})
						if pkg.ProjectDir != "" {
							ui.Text(c, pkg.ProjectDir).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).
								TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
						}
						ui.Row(c).Gap(5).Wrap().Children(func() {
							uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_chat_handoff_stat_files", i18n.Args{"count": len(pkg.ModifiedFiles)}))
							uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.Tf("t_chat_handoff_stat_turns", i18n.Args{"count": len(pkg.RecentTurns)}))
							if len(pkg.Errors) > 0 {
								uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.Tf("t_chat_handoff_stat_errors", i18n.Args{"count": len(pkg.Errors)}))
							}
							uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_chat_handoff_stat_todos", i18n.Args{"count": len(pkg.TodoItems)}))
						})
					})
				}

				ui.Row(c).Gap(6).Wrap().Children(func() {
					if uikit.RenderPrimaryAction(c, p, "ho-gen-local", uikit.IconBolt, i18n.T("t_chat_handoff_btn_local")) {
						m.generateLocalHandoffNow()
					}
					refineLbl := i18n.T("t_chat_handoff_btn_ai_refine")
					if st.HandoffRefining {
						refineLbl = i18n.T("t_chat_handoff_btn_refining")
					}
					if uikit.RenderPillButton(c, p, "ho-ai-refine", uikit.IconSparkle, refineLbl, st.HandoffRefining) && !st.HandoffRefining {
						m.refineHandoffWithAIAsync()
					}
				})
				ui.Row(c).Gap(6).Wrap().Children(func() {
					if uikit.RenderPillButton(c, p, "ho-gen-rule", uikit.IconRules, i18n.T("t_chat_handoff_btn_extract_rule"), st.HandoffDraftKind == DraftKindRule) {
						m.generateHandoffRuleOrSkillNow(DraftKindRule)
					}
					if uikit.RenderPillButton(c, p, "ho-gen-skill", uikit.IconBook, i18n.T("t_chat_handoff_btn_extract_skill"), st.HandoffDraftKind == DraftKindSkill) {
						m.generateHandoffRuleOrSkillNow(DraftKindSkill)
					}
				})
			})
		})

		// Right panel: Editable Markdown preview + target agent inject & save actions
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			// Draft header toolbar
			ui.Row(c).FillWidth().Padding(10, 14).Gap(8).AlignItems(ui.Center).Wrap().
				Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
				kindLabel := i18n.T("t_chat_handoff_kind_handoff")
				kindBg, kindFg := p.AccentSoft, p.Accent
				switch st.HandoffDraftKind {
				case DraftKindRule:
					kindLabel = i18n.T("t_chat_handoff_kind_rule")
					kindBg, kindFg = p.CyanSoft, p.Cyan
				case DraftKindSkill:
					kindLabel = i18n.T("t_chat_handoff_kind_skill")
					kindBg, kindFg = p.PurpleSoft, p.Purple
				}
				uikit.RenderBadge(c, p, kindBg, kindFg, kindLabel)
				if st.HandoffFilename != "" {
					ui.Text(c, st.HandoffFilename).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoFW(600)).
						TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
				}
				if st.HandoffLoading {
					uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_chat_handoff_loading"))
				} else if st.HandoffRefining {
					uikit.RenderBadge(c, p, p.PurpleSoft, p.Purple, i18n.T("t_chat_handoff_btn_refining"))
				}
				ui.Spacer(c)

				// Target Rule File selector when saving as Rule
				if st.HandoffDraftKind != DraftKindSkill && len(ruleFiles) > 0 {
					rf, ok := m.resolveTargetRuleFileForHandoff()
					ruleLbl := i18n.T("t_chat_handoff_rule_target_default")
					if ok {
						ruleLbl = rf.Title
					}
					rBtn := ui.ButtonBase(c.Key("ho-rule-tgt")).Height(26).Padding(0, 9).Radius(7).
						AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(ruleLbl).Shrink(0)
					if rBtn.Hovered() {
						rBtn.Background(p.CardHover).Border(1, p.BorderStrong)
					} else {
						rBtn.Background(p.SurfaceSub).Border(1, p.Border)
					}
					rBtn.Children(func() {
						ui.Icon(c, uikit.IconRules).Size(12, 12).TextColor(p.TextSecondary).Shrink(0)
						ui.Text(c, uikit.TruncateText(ruleLbl, 28)).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
						ui.Icon(c, uikit.IconChevronDown).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
					})
					rBtn.Menu(func(menu *ui.Menu) {
						for _, item := range ruleFiles {
							itemCopy := item
							if menu.Item(itemCopy.EnvLabel + " · " + itemCopy.Title).Chosen() {
								st.HandoffSaveRuleID = itemCopy.ID
							}
						}
					})
				}
			})

			// Editable Markdown editor body
			if st.HandoffEditor == nil {
				ui.Column(c).Selectable().Grow(1).Center().Padding(24).Gap(8).Children(func() {
					ui.Icon(c, uikit.IconSparkle).Size(28, 28).TextColor(p.TextMuted)
					ui.Text(c, i18n.T("t_chat_handoff_empty_title")).FontSize(p.FS(14)).FontWeight(p.FW(600)).TextColor(p.Text)
					ui.Text(c, i18n.T("t_chat_handoff_empty_desc")).FontSize(p.FS(12)).TextColor(p.TextMuted)
				})
			} else {
				st.HandoffEditor.Font = ui.Font{Family: p.Mono(), Size: p.FS(13), Weight: p.MonoWeight()}
				ui.Column(c).Grow(1).FillWidth().MinHeight(0).Direction(ui.LeftToRight).Children(func() {
					editor.View(c, st.HandoffEditor).Grow(1).FillWidth()
				})
			}

			// Bottom Action Bar: target agent chips + Launch Terminal / Copy / Save to Rules or Skills
			ui.Column(c).FillWidth().Padding(10, 14).Gap(8).Background(p.Card).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_chat_handoff_target_agent_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Shrink(0)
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
					for _, t := range targets {
						if uikit.RenderAgentChip(c, p, "ho-tgt-"+t.id, t.iconID, t.label, st.HandoffTargetAgent == t.id) {
							st.HandoffTargetAgent = t.id
						}
					}
				})

				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					launchLbl := i18n.Tf("t_chat_handoff_btn_launch_term", i18n.Args{"agent": shortAgentName(normalizeHandoffAgentID(st.HandoffTargetAgent))})
					if st.HandoffLaunching {
						launchLbl = i18n.T("t_chat_handoff_btn_launching")
					}
					if uikit.RenderPrimaryAction(c, p, "ho-launch-term", uikit.IconTerminal, launchLbl) && !st.HandoffLaunching {
						m.launchHandoffInAgentTerminal(st.HandoffTargetAgent)
					}

					if uikit.RenderPillButton(c, p, "ho-copy-md", uikit.IconCopy, i18n.T("t_chat_handoff_btn_copy_md"), false) {
						txt := strings.TrimSpace(m.currentHandoffEditorText())
						if txt == "" {
							m.toast(i18n.T("t_chat_handoff_empty_content_title"), "", "info")
						} else {
							m.copyToClipboard(firstNonEmpty(st.HandoffFilename, "handoff.md"), txt)
						}
					}

					saveLbl := i18n.T("t_chat_handoff_btn_save_rule")
					saveIcon := uikit.IconRules
					if st.HandoffDraftKind == DraftKindSkill {
						saveLbl = i18n.T("t_chat_handoff_btn_save_skill")
						saveIcon = uikit.IconBook
					}
					if st.HandoffSaving {
						saveLbl = i18n.T("t_chat_handoff_btn_saving")
					}
					if uikit.RenderPillButton(c, p, "ho-save-rs", saveIcon, saveLbl, st.HandoffSaving) && !st.HandoffSaving {
						m.saveHandoffDraftToRulesOrSkillsAsync()
					}
					if st.HandoffFilename != "" {
						ui.Spacer(c)
						ui.Text(c, filepath.Base(st.HandoffFilename)).FontSize(p.FS(10.5)).Font(p.Mono()).
							TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
					}
				})
			})
		})
	})
}
