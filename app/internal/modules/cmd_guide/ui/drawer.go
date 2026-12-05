package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/cmd_guide"
	"github.com/egoist/mygo/ui"
)

const defaultTopBarHeight = 46

func effectiveTopBarHeight(bar ui.TitleBar) float32 {
	h := float32(defaultTopBarHeight)
	if bar.Height > h {
		h = bar.Height
	}
	if bar.Bottom > h {
		h = bar.Bottom
	}
	return h
}

func (m *Module) drawerTransition() ui.ElementTransition {
	if m.host != nil && m.host.IsRTL() {
		return uikit.DrawerMotionRTL
	}
	return uikit.DrawerMotion
}

func (m *Module) modalWidth(c *ui.Context, cjkW, nonCJKDelta float32) float32 {
	w := cjkW
	if m.host != nil && !m.host.IsCJK() {
		w += nonCJKDelta
	}
	winW, _ := c.Size()
	if winW > 0 && winW-32 < w {
		w = max(float32(300), winW-32)
	}
	return w
}

// renderCommandGuideDrawer 渲染终端/工作台右侧伴随命令速查抽屉（Ctrl+Shift+/），自动感知当前活跃终端 Agent 并一键安全填入。
func (m *Module) renderCommandGuideDrawer(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cmdguide-drawer-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(26).Children(func() {
			if !m.state.DrawerOpen {
				return
			}
			m.initState()
			ws := &m.state

			back := ui.Box(c.Key("cgd-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				ws.DrawerOpen = false
			}

			topOffset := effectiveTopBarHeight(c.TitleBar()) + 8
			winW, _ := c.Size()
			dw := float32(470)
			if winW > 0 && winW-24 < dw {
				dw = max(float32(340), winW-24)
			}

			panel := ui.Column(c.Key("cgd-panel")).Absolute().Top(topOffset).End(10).Bottom(10).Width(dw).
				Clip().ZIndex(2).Transition(m.drawerTransition()).
				Modal().Role(ui.RoleDialog).Label(i18n.T("t_cmdguide_drawer_title"))
			uikit.StyleFloatingPanel(panel, p, 14, true)

			panel.Children(func() {
				// 抽屉头：标题 + 当前终端感知徽标 + 打开完整页 + 关闭
				ui.Row(c).FillWidth().Padding(11, 14).Gap(8).AlignItems(ui.Center).Background(p.Card).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
					ui.Icon(c, uikit.IconBook).Size(15.5, 15.5).TextColor(p.Accent).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, i18n.T("t_cmdguide_drawer_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
						activeCtx := m.resolveActiveTerminalContext()
						subText := i18n.T("t_cmdguide_drawer_no_active_term")
						if activeCtx.HasActive {
							targetLabel := firstNonEmpty(activeCtx.Title, cmdGuideAgentDisplayName(activeCtx.AgentID), i18n.T("t_nav_module_terminal"))
							subText = i18n.Tf("t_cmdguide_drawer_active_term", i18n.Args{"target": targetLabel})
						}
						ui.Text(c, subText).FontSize(p.FS(10.5)).TextColor(p.TextMuted).SingleLine()
					})
					if m.renderCompactCmdBtn(c, p, "cgd-open-full", uikit.IconExternalLink, i18n.T("t_cmdguide_btn_full_page"), false) {
						ws.DrawerOpen = false
						ws.SelectedAgentID = ws.DrawerAgentID
						if m.host != nil {
							m.host.Navigate(host.ModuleCommands, nil)
						}
					}
					if uikit.RenderIconButton(c, p, "cgd-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
						ws.DrawerOpen = false
					}
				})

				// 搜索框 + 3 个紧凑子页签
				ui.Column(c).FillWidth().Padding(9, 12).Gap(7).Background(p.Card).
					BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Children(func() {
							uikit.RenderStyledInput(c, p, "cgd-search", &ws.DrawerSearch, i18n.T("t_cmdguide_drawer_search_ph"), i18n.T("t_cmdguide_drawer_search_ph"), false)
						})
						if ws.DrawerSearch != "" {
							if m.renderCompactCmdBtn(c, p, "cgd-clear-s", uikit.IconClose, i18n.T("t_common_clear"), false) {
								ws.DrawerSearch = ""
							}
						}
					})
					ui.Row(c).FillWidth().Gap(5).Wrap().Children(func() {
						for _, tb := range []struct {
							id       int
							labelKey string
						}{
							{0, "t_cmdguide_drawer_tab_agent"},
							{1, "t_cmdguide_drawer_tab_matrix"},
							{2, "t_cmdguide_drawer_tab_snippets"},
						} {
							tbCopy := tb
							if uikit.RenderToggleChip(c, p, fmt.Sprintf("cgd-t-%d", tbCopy.id), i18n.T(tbCopy.labelKey), ws.DrawerTab == tbCopy.id) {
								ws.DrawerTab = tbCopy.id
							}
						}
					})
				})

				// 抽屉主体滚动内容
				m.renderCmdGuideDrawerBody(c, p)
			})
		})
	})
}

func (m *Module) renderCmdGuideDrawerBody(c *ui.Context, p uikit.Palette) {
	ws := &m.state
	q := strings.TrimSpace(ws.DrawerSearch)
	qLow := strings.ToLower(q)

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().FillWidth().Padding(10, 12, 18, 12).Gap(8).Children(func() {
			switch ws.DrawerTab {
			case 0:
				// 高频筛选 + Agent 速切芯片
				agents := m.orderedCmdGuideAgents()
				ui.Row(c).FillWidth().Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
					if uikit.RenderToggleChip(c, p, "cgd-hot-only", i18n.T("t_cmdguide_filter_hot_only"), ws.DrawerHotOnly) {
						ws.DrawerHotOnly = !ws.DrawerHotOnly
					}
					ui.Box(c).Width(1).Height(14).Background(p.Divider)
					for _, ag := range agents {
						agCopy := ag
						if uikit.RenderToggleChip(c, p, "cgd-ag-"+agCopy.ID, agCopy.ShortName, ws.DrawerAgentID == agCopy.ID) {
							ws.DrawerAgentID = agCopy.ID
						}
					}
				})
				guide, ok := cmdguide.FindGuide(ws.DrawerAgentID)
				if !ok && len(agents) > 0 {
					guide = agents[0]
					ws.DrawerAgentID = guide.ID
				}
				list := cmdguide.FilterCommands(guide.Commands, ws.DrawerHotOnly, "", "", q, i18n.T)
				if len(list) == 0 {
					ui.Text(c, i18n.T("t_cmdguide_empty_search")).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(16, 4)
					return
				}
				for _, entry := range list {
					eCopy := entry
					actionCmd := eCopy.Command
					if eCopy.Example != "" && strings.Contains(eCopy.Example, "{{") {
						actionCmd = eCopy.Example
					}
					row := ui.Column(c.Key("cgd-cmd-"+eCopy.ID)).FillWidth().Padding(8, 10).Gap(4).
						Radius(8).Background(p.Card).Border(1, p.Border)
					row.Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, eCopy.Command).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.FW(700)).
								TextColor(p.Accent).Direction(ui.LeftToRight).Grow(1).SingleLine()
							if eCopy.Hot {
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_hot"))
							}
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, cmdGuideKindLabel(eCopy.Kind))
							if eCopy.Risk == cmdguide.RiskDanger {
								uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_cmdguide_risk_danger"))
							}
						})
						ui.Text(c, i18n.T(eCopy.DescKey)).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
						ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
							if m.renderCompactCmdBtn(c, p, "cgd-p-"+eCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true) {
								m.TriggerCommandActionWithKind(c, "paste", eCopy.Command, actionCmd, eCopy.AgentID, "", eCopy.Kind)
							}
							if eCopy.Kind == cmdguide.KindCLI {
								if m.renderCompactCmdBtn(c, p, "cgd-r-"+eCopy.ID, uikit.IconPlay, i18n.T("t_cmdguide_btn_run_new"), false) {
									m.TriggerCommandActionWithKind(c, "run", eCopy.Command, actionCmd, eCopy.AgentID, "", eCopy.Kind)
								}
							}
							if m.renderCompactCmdBtn(c, p, "cgd-c-"+eCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false) {
								m.TriggerCommandActionWithKind(c, "copy", eCopy.Command, actionCmd, eCopy.AgentID, "", eCopy.Kind)
							}
						})
					})
				}

			case 1:
				// 紧凑跨 Agent 对照视图（按真实使用频率置顶常用意图）
				rows := cmdguide.FilterMatrix(cmdguide.Matrix(), false, "", q, i18n.T)
				agents := m.orderedCmdGuideAgents()
				showAgents := agents
				if len(showAgents) > 4 {
					showAgents = showAgents[:4]
				}
				for _, r := range rows {
					rCopy := r
					box := ui.Column(c.Key("cgd-mx-"+rCopy.ID)).FillWidth().Padding(8, 10).Gap(5).
						Radius(8).Background(p.Card).Border(1, p.Border)
					box.Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, i18n.T(rCopy.IntentKey)).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
							if rCopy.Hot {
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_hot"))
							}
						})
						for _, ag := range showAgents {
							agCopy := ag
							cell := rCopy.Cells[agCopy.ID]
							cmd := firstMatrixActionCommand(cell.Command)
							ui.Row(c.Key("cgd-mxc-" + rCopy.ID + "-" + agCopy.ID)).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Text(c, agCopy.ShortName).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Width(74).Shrink(0).SingleLine()
								if cmd == "" {
									ui.Text(c, i18n.T("t_cmdguide_matrix_none")).FontSize(p.FS(11)).TextColor(p.TextMuted).Grow(1).SingleLine()
								} else {
									ui.Text(c, cell.Command).FontSize(p.FS(11.5)).Font(p.Mono()).TextColor(p.Accent).Direction(ui.LeftToRight).Grow(1).SingleLine()
									if m.renderCompactCmdBtn(c, p, "cgd-mxp-"+rCopy.ID+"-"+agCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), false) {
										m.TriggerCommandAction(c, "paste", agCopy.ShortName, cmd, agCopy.ID, "")
									}
								}
							})
						}
					})
				}

			default:
				// 我的常用模板
				if ws.SnippetsLoadFailed {
					ui.Row(c.Key("cgd-sn-err")).FillWidth().Padding(8, 10).Gap(6).Radius(8).
						Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.45)).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, i18n.Tf("t_cmdguide_banner_load_failed", i18n.Args{"err": ws.SnippetsErr})).
							FontSize(p.FS(11)).TextColor(p.Danger).Grow(1)
						if m.renderCompactCmdBtn(c, p, "cgd-sn-reload", uikit.IconRefresh, i18n.T("t_cmdguide_btn_reload_snippets"), false) {
							m.reloadCmdSnippets()
						}
					})
				} else if !m.isDemo() && !m.writable() {
					ui.Row(c.Key("cgd-sn-ro")).FillWidth().Padding(7, 10).Gap(6).Radius(8).
						Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.4)).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_cmdguide_banner_readonly")).FontSize(p.FS(11)).TextColor(p.Warning).Grow(1)
					})
				}
				ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.Tf("t_cmdguide_drawer_snippets_count", i18n.Args{"count": len(ws.Snippets)})).
						FontSize(p.FS(11.5)).TextColor(p.TextMuted).Grow(1)
					if m.renderCompactCmdBtn(c, p, "cgd-new-snip", uikit.IconPlus, i18n.T("t_cmdguide_btn_new_snippet"), true) {
						m.OpenSnippetModal("", "", "", ws.DrawerAgentID, cmdguide.KindPrompt)
					}
				})
				for _, sn := range ws.Snippets {
					snCopy := sn
					if qLow != "" && !strings.Contains(strings.ToLower(snCopy.Title+" "+snCopy.Content+" "+snCopy.AgentID), qLow) {
						continue
					}
					box := ui.Column(c.Key("cgd-sn-"+snCopy.ID)).FillWidth().Padding(8, 10).Gap(5).
						Radius(8).Background(p.Card).Border(1, p.Border)
					box.Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
							ui.Text(c, snCopy.Title).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
							if snCopy.Pinned {
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_pinned"))
							}
						})
						ui.Text(c, uikit.TruncateText(snCopy.Content, 90)).FontSize(p.FS(11.5)).Font(p.Mono()).
							TextColor(p.Accent).Direction(ui.LeftToRight).SingleLine()
						ui.Row(c).Gap(5).Children(func() {
							if m.renderCompactCmdBtn(c, p, "cgd-snp-"+snCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true) {
								m.TriggerCommandActionWithKind(c, "paste", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
							}
							if m.renderCompactCmdBtn(c, p, "cgd-snc-"+snCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false) {
								m.TriggerCommandActionWithKind(c, "copy", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
							}
						})
					})
				}
			}
		})
	})
}

func (m *Module) renderSnippetEditModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cg-snip-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(36).Children(func() {
			ws := &m.state
			if !ws.SnippetModalOpen {
				return
			}
			back := ui.Box(c.Key("cg-snm-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.closeSnippetModal()
			}

			title := i18n.T("t_cmdguide_modal_snippet_new")
			if ws.SnippetEditID != "" {
				title = i18n.T("t_cmdguide_modal_snippet_edit")
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cg-snm-panel")).Width(m.modalWidth(c, 520, 40)).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "cg-snm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							m.closeSnippetModal()
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						if ws.SnippetModalErr != "" {
							ui.Text(c, ws.SnippetModalErr).FontSize(p.FS(12)).TextColor(p.Danger)
						}
						ui.Column(c).Gap(4).Children(func() {
							ui.Text(c, i18n.T("t_cmdguide_field_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
							uikit.RenderStyledInput(c, p, "cg-snm-title", &ws.SnippetTitleDraft, i18n.T("t_cmdguide_field_title_ph"), i18n.T("t_cmdguide_field_title"), false)
						})

						ui.Column(c).Gap(4).Children(func() {
							ui.Text(c, i18n.T("t_cmdguide_field_content")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
							ui.TextAreaBase(c.Key("cg-snm-content"), &ws.SnippetContentDraft).
								FillWidth().Height(110).Padding(8, 10).Radius(8).
								Background(p.Input).Border(1, p.Border).
								Font(p.Mono()).FontSize(p.FS(12)).TextColor(p.Text).
								Direction(ui.LeftToRight).
								Placeholder(i18n.T("t_cmdguide_field_content_ph")).
								Label(i18n.T("t_cmdguide_field_content"))
							ui.Text(c, i18n.T("t_cmdguide_field_vars_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
						})

						ui.Row(c).FillWidth().Gap(10).Children(func() {
							ui.Column(c).Grow(1).Gap(4).Children(func() {
								ui.Text(c, i18n.T("t_cmdguide_field_group")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
								uikit.RenderStyledInput(c, p, "cg-snm-group", &ws.SnippetGroupDraft, "agent / git / dev / review", i18n.T("t_cmdguide_field_group"), false)
							})
							ui.Column(c).Grow(1).Gap(4).Children(func() {
								ui.Text(c, i18n.T("t_cmdguide_field_kind")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
								ui.Row(c).Gap(4).Wrap().Children(func() {
									for _, kd := range []cmdguide.CommandKind{cmdguide.KindSlash, cmdguide.KindCLI, cmdguide.KindPrompt, cmdguide.KindShell} {
										kdCopy := kd
										if uikit.RenderToggleChip(c, p, "cg-snm-k-"+string(kdCopy), cmdGuideKindLabel(kdCopy), ws.SnippetKindDraft == string(kdCopy)) {
											ws.SnippetKindDraft = string(kdCopy)
										}
									}
								})
							})
						})

						ui.Column(c).Gap(4).Children(func() {
							ui.Text(c, i18n.T("t_cmdguide_field_agent")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
							ui.Row(c).Gap(5).Wrap().Children(func() {
								if uikit.RenderToggleChip(c, p, "cg-snm-ag-all", i18n.T("t_cmdguide_agent_universal"), ws.SnippetAgentDraft == "") {
									ws.SnippetAgentDraft = ""
								}
								for _, g := range cmdguide.Catalog() {
									gCopy := g
									if uikit.RenderToggleChip(c, p, "cg-snm-ag-"+gCopy.ID, gCopy.ShortName, ws.SnippetAgentDraft == gCopy.ID) {
										ws.SnippetAgentDraft = gCopy.ID
									}
								}
							})
						})

						ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
							if uikit.RenderToggleChip(c, p, "cg-snm-pin", i18n.T("t_cmdguide_btn_pin"), ws.SnippetPinnedDraft) {
								ws.SnippetPinnedDraft = !ws.SnippetPinnedDraft
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "cg-snm-cancel", nil, i18n.T("t_modals_action_close"), false) {
							m.closeSnippetModal()
						}
						if uikit.RenderPrimaryAction(c, p, "cg-snm-save", uikit.IconCheck, i18n.T("t_common_save")) {
							m.saveSnippetFromModal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderPlaceholderFillModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cg-fill-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(37).Children(func() {
			ws := &m.state
			if !ws.FillModalOpen {
				return
			}
			if ws.FillValues == nil {
				ws.FillValues = map[string]string{}
			}
			back := ui.Box(c.Key("cg-flm-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				ws.FillModalOpen = false
			}

			preview := m.fillPreviewForModal()

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cg-flm-panel")).Width(m.modalWidth(c, 480, 40)).Clip().
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_cmdguide_modal_fill_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_cmdguide_modal_fill_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "cg-flm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							ws.FillModalOpen = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						for _, v := range ws.FillVars {
							vCopy := v
							cur := ws.FillValues[vCopy]
							ui.Column(c).Gap(3).Children(func() {
								ui.Text(c, vCopy).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
								uikit.RenderStyledInput(c, p, "cg-flm-v-"+vCopy, &cur, "{{"+vCopy+"}}", vCopy, false)
								ws.FillValues[vCopy] = cur
							})
						}
						if ws.FillError != "" {
							ui.Text(c, ws.FillError).FontSize(p.FS(12)).TextColor(p.Danger)
						}
						ui.Column(c).Gap(3).Children(func() {
							ui.Text(c, i18n.T("t_cmdguide_modal_fill_preview")).FontSize(p.FS(11)).TextColor(p.TextMuted)
							ui.Box(c).FillWidth().Padding(8, 10).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								ui.Text(c, preview).FontSize(p.FS(12)).Font(p.Mono()).TextColor(p.Accent).Direction(ui.LeftToRight)
							})
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						if uikit.RenderPillButton(c, p, "cg-flm-copy", uikit.IconCopy, i18n.T("t_common_copy"), false) {
							m.executeFilledCommand(c, "copy")
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "cg-flm-cancel", nil, i18n.T("t_modals_action_close"), false) {
							ws.FillModalOpen = false
						}
						actLbl := i18n.T("t_cmdguide_btn_paste")
						actIcon := uikit.IconTerminal
						if ws.FillMode == "run" {
							actLbl = i18n.T("t_cmdguide_btn_run_new")
							actIcon = uikit.IconPlay
						}
						if uikit.RenderPrimaryAction(c, p, "cg-flm-go", actIcon, actLbl) {
							m.executeFilledCommand(c, ws.FillMode)
						}
					})
				})
			})
		})
	})
}
