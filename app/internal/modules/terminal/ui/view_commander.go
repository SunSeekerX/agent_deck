package ui

import (
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/git"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// renderTerminalMonitorGrid 渲染 2×2 多 Agent 并发监工网格（同屏最多展示 4 个去重活跃对话）
func (m *Module) renderTerminalMonitorGrid(c *ui.Context, p uikit.Palette) {
	sessions := m.resolvedGridSessions()
	if len(sessions) == 0 {
		ui.Column(c).Fill().Center().Gap(8).Children(func() {
			ui.Icon(c, uikit.IconGrid).Size(24, 24).TextColor(p.TextMuted)
			ui.Text(c, i18n.T("t_termcmd_grid_empty_title")).FontSize(13).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
			if uikit.RenderPrimaryAction(c, p, "grid-empty-batch", uikit.IconLayers, i18n.T("t_termcmd_action_batch_split")) {
				m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
			}
		})
		return
	}

	if m.ws.GridRatioH < 20 || m.ws.GridRatioH > 80 {
		m.ws.GridRatioH = 50
	}
	if m.ws.GridRatioV1 < 20 || m.ws.GridRatioV1 > 80 {
		m.ws.GridRatioV1 = 50
	}
	if m.ws.GridRatioV2 < 20 || m.ws.GridRatioV2 > 80 {
		m.ws.GridRatioV2 = 50
	}

	cellCount := len(sessions)
	switch cellCount {
	case 1:
		m.renderTerminalGridCell(c, p, sessions[0], cellCount)
	case 2:
		ui.SplitPercent(c.Key("tgrid-h2"), &m.ws.GridRatioH,
			func() { m.renderTerminalGridCell(c, p, sessions[0], cellCount) },
			func() { m.renderTerminalGridCell(c, p, sessions[1], cellCount) },
		).SplitLimits(ui.SplitLimits{FirstMin: 220, SecondMin: 220}).SplitReset(50).Fill()
	case 3:
		ui.SplitPercent(c.Key("tgrid-h3"), &m.ws.GridRatioH,
			func() { m.renderTerminalGridCell(c, p, sessions[0], cellCount) },
			func() {
				ui.SplitVerticalPercent(c.Key("tgrid-v3"), &m.ws.GridRatioV2,
					func() { m.renderTerminalGridCell(c, p, sessions[1], cellCount) },
					func() { m.renderTerminalGridCell(c, p, sessions[2], cellCount) },
				).SplitLimits(ui.SplitLimits{FirstMin: 130, SecondMin: 130}).SplitReset(50).Fill()
			},
		).SplitLimits(ui.SplitLimits{FirstMin: 220, SecondMin: 220}).SplitReset(50).Fill()
	default:
		ui.SplitPercent(c.Key("tgrid-h4"), &m.ws.GridRatioH,
			func() {
				ui.SplitVerticalPercent(c.Key("tgrid-v4-l"), &m.ws.GridRatioV1,
					func() { m.renderTerminalGridCell(c, p, sessions[0], cellCount) },
					func() { m.renderTerminalGridCell(c, p, sessions[2], cellCount) },
				).SplitLimits(ui.SplitLimits{FirstMin: 130, SecondMin: 130}).SplitReset(50).Fill()
			},
			func() {
				ui.SplitVerticalPercent(c.Key("tgrid-v4-r"), &m.ws.GridRatioV2,
					func() { m.renderTerminalGridCell(c, p, sessions[1], cellCount) },
					func() { m.renderTerminalGridCell(c, p, sessions[3], cellCount) },
				).SplitLimits(ui.SplitLimits{FirstMin: 130, SecondMin: 130}).SplitReset(50).Fill()
			},
		).SplitLimits(ui.SplitLimits{FirstMin: 220, SecondMin: 220}).SplitReset(50).Fill()
	}
}

func (m *Module) renderTerminalGridCell(c *ui.Context, p uikit.Palette, sess *terminalSession, cellCount int) {
	if sess == nil {
		return
	}
	ap := sess.activePane()
	isActive := m.ws.ActiveSessionID == sess.ID
	running := sess.hasRunningPane()

	hasAlert := m.hasVisibleTerminalAlert(sess)
	borderCol := p.Divider
	hdrBg := p.SurfaceSub
	if isActive {
		borderCol = p.AccentBorder
		hdrBg = p.CardSelected
	} else if hasAlert {
		borderCol = p.Warning.Alpha(0.55)
		hdrBg = p.Card
	}

	cell := ui.Column(c.Key("tgrid-cell-"+sess.ID)).Fill().Border(1, borderCol).Clip()
	if cell.Pressed() {
		m.ws.ActiveSessionID = sess.ID
		m.MarkSessionSeen(sess)
	}

	cell.Children(func() {
		ui.Row(c).Unselectable().Height(28).Shrink(0).Padding(0, 8).Gap(6).
			Background(hdrBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			dotCol := p.TextMuted
			if hasAlert {
				dotCol = p.Warning
			} else if running {
				dotCol = p.Success
			}
			ui.Box(c).Size(6.5, 6.5).Radius(99).Background(dotCol).Shrink(0)

			if sess.AgentID != "" && sess.AgentID != "shell" {
				preset := termkit.FindAgentPreset(sess.AgentID)
				if preset.BrandIconID != "" {
					uikit.RenderAgentIcon(c, p, preset.BrandIconID, 13)
				}
			}

			ui.Text(c, sess.displayTitle()).FontSize(11.5).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()

			m.renderTerminalSessionWorktreeStrip(c, p, sess)

			if hasAlert {
				renderGentleAlertTag(c, p)
			} else if running && sess.Activity == "working" {
				uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_termcmd_badge_working"))
			}

			if m.renderMiniPaneBtn(c, p, "gzoom-"+sess.ID, uikit.IconMaximize, i18n.T("t_termcmd_grid_zoom_tip")) {
				m.FocusSessionFromGrid(sess.ID)
			}
			if m.renderMiniPaneBtn(c, p, "garc-"+sess.ID, uikit.IconCheck, i18n.T("t_termcmd_action_archive_tip")) {
				m.ArchiveTerminalSession(sess.ID)
			}
			if cellCount > 1 {
				if m.renderMiniPaneBtn(c, p, "grem-"+sess.ID, uikit.IconClose, i18n.T("t_termcmd_grid_remove_tip")) {
					m.removeSessionFromGrid(sess.ID)
				}
			}
		})

		if ap == nil {
			ui.Column(c).Grow(1).Center().Children(func() {
				ui.Text(c, i18n.T("t_termcmd_grid_pane_not_ready")).FontSize(11.5).TextColor(p.TextMuted)
			})
			return
		}
		if ap.Term != nil {
			tv := terminal.View(c.Key("tview-"+ap.ID), ap.Term).Bind(&ap.ViewHandle).Direction(ui.LeftToRight).Grow(1).MinHeight(0).FillWidth()
			if tv.Focused() {
				m.ws.ActiveSessionID = sess.ID
				m.MarkSessionSeen(sess)
			}
			return
		}
		m.renderDemoTerminalCanvas(c, p, ap)
	})
}

// renderTerminalServiceDrawer 渲染底部可折叠常驻开发服务抽屉
func (m *Module) renderTerminalServiceDrawer(c *ui.Context, p uikit.Palette) {
	activeSvc := m.activeServiceSession()
	ui.Column(c.Key("term-svc-drawer")).Fill().Background(p.Canvas).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Divider).Children(func() {
		ui.Row(c).Unselectable().Height(33).Shrink(0).Padding(0, 8).Gap(5).
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, uikit.IconBottomPanel).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_termcmd_drawer_title")).FontSize(11.5).FontWeight(p.FW(700)).TextColor(p.Text).Shrink(0).SingleLine()

			var closeSvcID string
			ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Clip().Children(func() {
				for _, s := range m.ws.ServiceSessions {
					svc := s
					sel := activeSvc != nil && activeSvc.ID == svc.ID
					running := svc.hasRunningPane()

					tab := ui.ButtonBase(c.Key("svctab-"+svc.ID)).Height(24).Padding(0, 7).Radius(6).
						AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(svc.AutoTitle).Shrink(0)
					if sel {
						tab.Background(p.CardSelected).Border(1, p.AccentBorder)
					} else if tab.Hovered() {
						tab.Background(p.SurfaceSub).Border(1, p.Border)
					} else {
						tab.Background(p.SurfaceSub.Alpha(0.55)).Border(1, p.Border.Alpha(0.5))
					}

					clsClicked := false
					tab.Children(func() {
						dot := p.TextMuted
						if running {
							dot = p.Success
						} else if ap := svc.activePane(); ap != nil && ap.ExitCode != 0 {
							dot = p.Danger
						}
						ui.Box(c).Size(6, 6).Radius(99).Background(dot).Shrink(0)
						fg := p.TextSecondary
						if sel {
							fg = p.Text
						}
						ui.Text(c, firstNonEmpty(svc.AutoTitle, svc.displayTitle())).FontSize(11).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
						cls := ui.ButtonBase(c.Key("svctab-x-"+svc.ID)).Size(15, 15).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_termcmd_drawer_stop_tab_tip"))
						if cls.Hovered() {
							cls.Background(p.DangerSoft)
						}
						cls.Children(func() {
							ui.Icon(c, uikit.IconClose).Size(9, 9).TextColor(p.TextMuted)
						})
						if cls.Clicked() {
							clsClicked = true
							closeSvcID = svc.ID
						}
					})
					if tab.Clicked() && !clsClicked {
						m.ws.ActiveServiceSessID = svc.ID
						if ap := svc.activePane(); ap != nil {
							ap.ViewHandle.Focus()
						}
					}
				}
			})
			if closeSvcID != "" {
				m.CloseServiceSession(closeSvcID)
			}

			addSvcBtn := ui.ButtonBase(c.Key("svcdrawer-add")).Height(23).Padding(0, 7).Radius(6).
				AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(i18n.T("t_termcmd_drawer_start_tip")).Shrink(0)
			if addSvcBtn.Hovered() {
				addSvcBtn.Background(p.SurfaceSub)
			} else {
				addSvcBtn.Background(p.SurfaceSub.Alpha(0.5)).Border(1, p.Border.Alpha(0.6))
			}
			addSvcBtn.Children(func() {
				ui.Icon(c, uikit.IconPlus).Size(10.5, 10.5).TextColor(p.TextSecondary)
				ui.Text(c, i18n.T("t_termcmd_drawer_start_btn")).FontSize(10.5).FontWeight(p.FW(600)).TextColor(p.TextSecondary).SingleLine()
			})
			addSvcBtn.Menu(func(menu *ui.Menu) {
				hasAny := false
				for _, w := range m.ws.Workspaces {
					proj := w
					for _, sp := range proj.Services {
						hasAny = true
						svc := sp
						running := m.findServiceSession(proj.ID, svc.ID) != nil && m.findServiceSession(proj.ID, svc.ID).hasRunningPane()
						lbl := proj.Name + " · " + svc.Name
						if running {
							lbl += i18n.T("t_termcmd_drawer_menu_running_suffix")
						}
						if menu.Item(lbl).Chosen() {
							m.FocusServiceInDrawer(proj.ID, svc.ID)
						}
					}
				}
				if hasAny {
					menu.Separator()
				}
				if menu.Item(i18n.T("t_termcmd_drawer_add_config_menu")).Chosen() {
					m.OpenServiceModal(m.activeTerminalProjectID(), "")
				}
			})

			if activeSvc != nil {
				ap := activeSvc.activePane()
				if m.renderMiniPaneBtn(c, p, "svcdrawer-rst", uikit.IconRefresh, i18n.T("t_termcmd_drawer_restart_tip")) {
					m.StartProjectServiceAsync(activeSvc.ProjectID, activeSvc.ServiceID, true)
				}
				if m.renderMiniPaneBtn(c, p, "svcdrawer-stop", uikit.IconStop, i18n.T("t_termcmd_drawer_stop_tip")) {
					m.CloseServiceSession(activeSvc.ID)
				}
				if m.renderMiniPaneBtn(c, p, "svcdrawer-wt", uikit.IconExternalLink, i18n.T("t_termcmd_drawer_open_wt_tip")) {
					_ = m.OpenPaneInExternalWT(activeSvc, ap, "")
				}
			}

			if m.renderMiniPaneBtn(c, p, "svcdrawer-hide", uikit.IconClose, i18n.T("t_termcmd_drawer_hide_tip")) {
				m.ws.ServiceDrawerOpen = false
			}
		})

		if activeSvc == nil {
			m.renderEmptyServiceDrawerBody(c, p)
			return
		}
		ap := activeSvc.activePane()
		if ap == nil {
			m.renderEmptyServiceDrawerBody(c, p)
			return
		}
		if ap.Exited {
			ui.Row(c).Unselectable().Height(28).Shrink(0).Padding(0, 10).Gap(8).
				Background(p.WarningSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.3)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.Tf("t_termcmd_drawer_exited_banner", i18n.Args{"code": ap.ExitCode})).FontSize(11).FontWeight(p.FW(600)).TextColor(p.Warning).Grow(1)
				if uikit.RenderPillButton(c, p, "svcexit-rst-"+ap.ID, uikit.IconRefresh, i18n.T("t_termcmd_drawer_restart_btn"), false) {
					m.StartProjectServiceAsync(activeSvc.ProjectID, activeSvc.ServiceID, true)
				}
				if uikit.RenderPillButton(c, p, "svcexit-cls-"+ap.ID, uikit.IconClose, i18n.T("t_termcmd_drawer_close_btn"), false) {
					m.CloseServiceSession(activeSvc.ID)
				}
			})
		}
		if ap.Term != nil {
			terminal.View(c.Key("tview-svc-"+ap.ID), ap.Term).Bind(&ap.ViewHandle).Direction(ui.LeftToRight).Grow(1).MinHeight(0).FillWidth()
			return
		}
		m.renderDemoTerminalCanvas(c, p, ap)
	})
}

func (m *Module) renderEmptyServiceDrawerBody(c *ui.Context, p uikit.Palette) {
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Padding(14, 18).Gap(10).Center().Children(func() {
		ui.Text(c, i18n.T("t_termcmd_drawer_empty_hint")).FontSize(11.5).TextColor(p.TextSecondary)
		ui.Row(c).Gap(8).Wrap().Center().Children(func() {
			for _, w := range m.ws.Workspaces {
				proj := w
				for _, sp := range proj.Services {
					svc := sp
					if uikit.RenderPillButton(c, p, "svcdrawer-qstart-"+proj.ID+"-"+svc.ID, uikit.IconPlay, proj.Name+" · "+svc.Name, false) {
						m.FocusServiceInDrawer(proj.ID, svc.ID)
					}
				}
			}
			if uikit.RenderPillButton(c, p, "svcdrawer-empty-add", uikit.IconPlus, i18n.T("t_termcmd_drawer_add_config"), false) {
				m.OpenServiceModal(m.activeTerminalProjectID(), "")
			}
		})
	})
}

func (m *Module) renderTerminalTaskModal(c *ui.Context, p uikit.Palette) {
	tm := &m.ws.TaskModal
	if !tm.Open {
		return
	}
	winW, _ := c.Size()
	modalW := float32(580)
	if winW > 0 && winW-32 < modalW {
		modalW = max(float32(360), winW-32)
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("term-task-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(38).Children(func() {
			back := ui.Box(c.Key("term-task-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !tm.Launching {
				tm.Open = false
			}

			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().PassThrough().ZIndex(2).Children(func() {
				card := ui.Column(c.Key("term-task-card")).Width(modalW).MaxHeight(720).Radius(13).
					Background(p.Drawer).Border(1, p.BorderStrong).Shadow(0, 16, 40, 0, p.ShadowDrawer).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_termcmd_task_modal_dialog_label")).Transition(uikit.ModalMotion)

				card.Children(func() {
					ui.Row(c).Height(46).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconBolt).Size(15, 15).TextColor(p.Accent)
						ui.Text(c, i18n.T("t_termcmd_task_modal_title")).FontSize(13.5).FontWeight(p.FW(700)).TextColor(p.Text)
						ui.Spacer(c)
						if uikit.RenderToggleChip(c, p, "ttask-mode-single", i18n.T("t_termcmd_task_modal_mode_single"), !tm.BatchMode) && !tm.Launching {
							tm.BatchMode = false
							tm.ErrMsg = ""
						}
						if uikit.RenderToggleChip(c, p, "ttask-mode-batch", i18n.T("t_termcmd_task_modal_mode_batch"), tm.BatchMode) && !tm.Launching {
							tm.BatchMode = true
							tm.AutoGrid = true
							tm.ErrMsg = ""
						}
						if uikit.RenderIconButton(c, p, "close-ttask", uikit.IconClose, i18n.T("t_terminal_action_close"), false) && !tm.Launching {
							tm.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(12).Children(func() {
							ui.Column(c).Gap(6).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_task_modal_proj_label"), i18n.T("t_termcmd_task_modal_proj_hint"))
									ui.Spacer(c)
									if uikit.RenderPillButton(c, p, "ttask-add-proj", uikit.IconFolderPlus, i18n.T("t_termcmd_action_new_proj"), false) {
										m.OpenProjectModal("")
									}
								})
								ui.Row(c).Gap(6).Wrap().Children(func() {
									if uikit.RenderToggleChip(c, p, "ttask-proj-none", i18n.T("t_termcmd_task_modal_proj_none"), tm.ProjectID == "") {
										tm.ProjectID = ""
									}
									for _, w := range m.ws.Workspaces {
										proj := w
										if uikit.RenderToggleChip(c, p, "ttask-proj-"+proj.ID, proj.Name, tm.ProjectID == proj.ID) {
											tm.ProjectID = proj.ID
											tm.ProfileID = m.defaultAgentProfileForProject(proj).ID
										}
									}
								})
							})

							ui.Column(c).Gap(6).Children(func() {
								uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_task_modal_agent_label"), i18n.T("t_termcmd_task_modal_agent_hint"))
								ui.Row(c).Gap(6).Wrap().Children(func() {
									for _, preset := range termkit.BuiltinAgentPresets() {
										pr := preset
										active := strings.EqualFold(tm.AgentID, pr.ID)
										btn := ui.ButtonBase(c.Key("ttask-ag-"+pr.ID)).Height(28).Padding(0, 10).Radius(8).
											AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(pr.Name)
										if active {
											btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
										} else if btn.Hovered() {
											btn.Background(p.CardHover).Border(1, p.BorderStrong)
										} else {
											btn.Background(p.Card).Border(1, p.Border)
										}
										btn.Children(func() {
											if pr.BrandIconID != "" {
												uikit.RenderAgentIcon(c, p, pr.BrandIconID, 14)
											} else {
												ui.Icon(c, uikit.IconTerminal).Size(12.5, 12.5).TextColor(p.TextSecondary)
											}
											fg := p.TextSecondary
											if active {
												fg = p.Accent
											}
											ui.Text(c, pr.ShortLabel).FontSize(11.5).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
										})
										if btn.Clicked() {
											tm.AgentID = pr.ID
										}
									}
								})
							})

							ui.Column(c).Gap(6).Children(func() {
								uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_task_modal_prof_label"), i18n.T("t_termcmd_task_modal_prof_hint"))
								ui.Row(c).Gap(6).Wrap().Children(func() {
									for _, prof := range m.ws.Profiles {
										pr := prof
										if uikit.RenderToggleChip(c, p, "ttask-prof-"+pr.ID, pr.Name, tm.ProfileID == pr.ID) {
											tm.ProfileID = pr.ID
										}
									}
								})
							})

							if !tm.BatchMode {
								ui.Column(c).Gap(6).Children(func() {
									uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_task_modal_title_label"), i18n.T("t_termcmd_task_modal_title_hint"))
									inpBox := ui.Row(c).FillWidth().Height(34).Padding(0, 10).Radius(8).
										Background(p.Input).Border(1, p.Border).AlignItems(ui.Center)
									inpBox.Children(func() {
										inp := ui.TextInputBase(c.Key("ttask-title-inp"), &tm.Title).
											Grow(1).MinWidth(0).FontSize(12.5).TextColor(p.Text).
											Placeholder(i18n.T("t_termcmd_task_modal_title_placeholder")).Label(i18n.T("t_termcmd_task_modal_title_a11y"))
										if inp.Shortcut(0, ui.KeyEnter) {
											_ = m.SubmitTaskModal()
										}
									})
								})
								if !strings.EqualFold(tm.AgentID, "shell") {
									ui.Column(c).Gap(6).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_task_modal_prompt_label"), i18n.T("t_termcmd_task_modal_prompt_hint"))
										ui.Box(c).FillWidth().Height(76).Padding(8, 10).Radius(8).
											Background(p.Input).Border(1, p.Border).Clip().Children(func() {
											ui.TextAreaBase(c.Key("ttask-prompt-area"), &tm.TaskPrompt).
												Fill().FontSize(12).TextColor(p.Text).
												Placeholder(i18n.T("t_termcmd_task_modal_prompt_placeholder")).
												Label(i18n.T("t_termcmd_task_modal_prompt_a11y"))
										})
									})
								}
							} else {
								parsed := termkit.ParseBatchSubtasks(tm.BatchText)
								ui.Column(c).Gap(6).Children(func() {
									ui.Row(c).AlignItems(ui.Center).Children(func() {
										uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_task_modal_batch_label"), i18n.T("t_termcmd_task_modal_batch_hint"))
										ui.Spacer(c)
										if len(parsed) > 0 {
											uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_termcmd_task_modal_batch_badge", i18n.Args{"count": len(parsed)}))
										}
									})
									ui.Box(c).FillWidth().Height(130).Padding(8, 10).Radius(8).
										Background(p.Input).Border(1, p.Border).Clip().Children(func() {
										ui.TextAreaBase(c.Key("ttask-batch-area"), &tm.BatchText).
											Fill().FontSize(12).TextColor(p.Text).
											Placeholder(i18n.T("t_termcmd_task_modal_batch_placeholder")).
											Label(i18n.T("t_termcmd_task_modal_batch_a11y"))
									})
									ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
										ui.Text(c, i18n.T("t_termcmd_task_modal_autogrid_text")).FontSize(12).TextColor(p.Text).Grow(1)
										ui.Switch(c.Key("ttask-autogrid"), &tm.AutoGrid).Label(i18n.T("t_termcmd_task_modal_autogrid_label"))
									})
								})
							}

							ui.Column(c.Key("ttask-wt-card")).FillWidth().Padding(10, 12).Gap(8).Radius(8).
								Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Icon(c, uikit.IconLayers).Size(13.5, 13.5).TextColor(p.Accent).Shrink(0)
									ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
										ui.Text(c, i18n.T("t_termcmd_task_modal_wt_title")).FontSize(12).FontWeight(p.FW(600)).TextColor(p.Text)
										ui.Text(c, i18n.T("t_termcmd_task_modal_wt_hint")).FontSize(10.5).TextColor(p.TextMuted)
									})
									ui.Switch(c.Key("ttask-use-wt"), &tm.UseWorktree).Label(i18n.T("t_termcmd_task_modal_wt_title"))
								})
								if tm.UseWorktree {
									ui.Box(c).Height(1).FillWidth().Background(p.Divider)
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
										ui.Text(c, i18n.T("t_termcmd_task_modal_wt_copy_env")).FontSize(11.5).TextColor(p.TextSecondary).Grow(1)
										ui.Switch(c.Key("ttask-wt-copy-env"), &tm.WorktreeCopyEnv).Label(i18n.T("t_termcmd_task_modal_wt_copy_env"))
									})
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
										ui.Text(c, i18n.T("t_termcmd_task_modal_wt_port_offset")).FontSize(11.5).TextColor(p.TextSecondary).Grow(1)
										ui.Switch(c.Key("ttask-wt-port-off"), &tm.WorktreePortOffset).Label(i18n.T("t_termcmd_task_modal_wt_port_offset"))
									})
								}
							})

							if tm.ErrMsg != "" {
								ui.Text(c, tm.ErrMsg).FontSize(11.5).TextColor(p.Danger)
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Height(48).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						preset := termkit.FindAgentPreset(tm.AgentID)
						previewPrompt := strings.TrimSpace(tm.TaskPrompt)
						if tm.BatchMode {
							if parsed := termkit.ParseBatchSubtasks(tm.BatchText); len(parsed) > 0 {
								previewPrompt = parsed[0]
							}
						}
						isPS := false
						if prof, ok := m.findTerminalProfile(tm.ProfileID); ok {
							isPS = !isWSLTermProfile(prof) && isPowerShellTermProfile(prof)
						}
						cmdHint := firstNonEmpty(
							gitops.BuildAgentPromptCommandForShell(preset.ID, previewPrompt, isPS),
							preset.Command,
							i18n.T("t_termcmd_task_modal_cmd_shell"),
						)
						ui.Text(c, i18n.Tf("t_termcmd_task_modal_cmd_preview", i18n.Args{"cmd": cmdHint})).FontSize(11).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
						if uikit.RenderPillButton(c, p, "ttask-cancel", nil, i18n.T("t_terminal_action_cancel"), false) && !tm.Launching {
							tm.Open = false
						}
						submitLabel := i18n.T("t_termcmd_task_modal_submit_single")
						if tm.Launching {
							submitLabel = i18n.T("t_termcmd_task_modal_launching")
						} else if tm.BatchMode {
							cnt := len(termkit.ParseBatchSubtasks(tm.BatchText))
							if cnt > 0 {
								submitLabel = i18n.Tf("t_termcmd_task_modal_submit_batch_count", i18n.Args{"count": cnt})
							} else {
								submitLabel = i18n.T("t_termcmd_task_modal_submit_batch")
							}
						}
						if uikit.RenderPrimaryAction(c, p, "ttask-submit", uikit.IconBolt, submitLabel) && !tm.Launching {
							_ = m.SubmitTaskModal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderTerminalProjectModal(c *ui.Context, p uikit.Palette) {
	pm := &m.ws.ProjectModal
	if !pm.Open {
		return
	}
	title := i18n.T("t_termcmd_proj_modal_title_new")
	if pm.EditID != "" {
		title = i18n.T("t_termcmd_proj_modal_title_edit")
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("term-proj-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(40).Children(func() {
			back := ui.Box(c.Key("term-proj-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				pm.Open = false
			}

			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().PassThrough().ZIndex(2).Children(func() {
				card := ui.Column(c.Key("term-proj-card")).Width(540).MaxHeight(600).Radius(13).
					Background(p.Drawer).Border(1, p.BorderStrong).Shadow(0, 16, 40, 0, p.ShadowDrawer).
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)

				card.Children(func() {
					ui.Row(c).Height(44).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconFolderPlus).Size(15, 15).TextColor(p.Accent)
						ui.Text(c, title).FontSize(13.5).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "close-tproj", uikit.IconClose, i18n.T("t_terminal_action_close"), false) {
							pm.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_proj_modal_name_label"), i18n.T("t_termcmd_proj_modal_name_hint"))
							uikit.RenderStyledInput(c, p, "tproj-name", &pm.Name, i18n.T("t_termcmd_proj_modal_name_placeholder"), i18n.T("t_termcmd_proj_modal_name_a11y"), false)

							uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_proj_modal_win_dir_label"), i18n.T("t_termcmd_proj_modal_win_dir_hint"))
							prevWinDir := pm.WindowsDir
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Row(c).Grow(1).Height(32).Padding(0, 9).Radius(8).Direction(ui.LeftToRight).
									Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
									ui.TextInputBase(c.Key("tproj-windir"), &pm.WindowsDir).
										Grow(1).MinWidth(0).Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(11.5).Direction(ui.LeftToRight).TextColor(p.Text).
										Placeholder(`D:\code\ssx\my_project`).Label(i18n.T("t_termcmd_proj_modal_win_dir_a11y"))
								})
								if uikit.RenderPillButton(c, p, "tproj-browse", uikit.IconFolder, i18n.T("t_termcmd_proj_modal_browse_btn"), false) {
									m.BrowseProjectDirAsync()
								}
							})
							if pm.WindowsDir != prevWinDir && strings.TrimSpace(pm.WSLDir) == "" {
								if conv, ok := termkit.WindowsToWSLPath(pm.WindowsDir); ok {
									pm.WSLDir = conv
								}
							}

							uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_proj_modal_wsl_dir_label"), i18n.T("t_termcmd_proj_modal_wsl_dir_hint"))
							uikit.RenderStyledInput(c, p, "tproj-wsldir", &pm.WSLDir, i18n.T("t_termcmd_proj_modal_wsl_dir_placeholder"), i18n.T("t_termcmd_proj_modal_wsl_dir_a11y"), false)

							uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_proj_modal_agent_prof_label"), "")
							ui.Row(c).Gap(6).Wrap().Children(func() {
								for _, prof := range m.ws.Profiles {
									pr := prof
									if uikit.RenderToggleChip(c, p, "tproj-agp-"+pr.ID, pr.Name, pm.DefaultAgentProfileID == pr.ID) {
										pm.DefaultAgentProfileID = pr.ID
										if pr.Distro != "" {
											pm.WSLDistro = pr.Distro
										}
									}
								}
							})

							uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_proj_modal_svc_prof_label"), "")
							ui.Row(c).Gap(6).Wrap().Children(func() {
								for _, prof := range m.ws.Profiles {
									pr := prof
									if uikit.RenderToggleChip(c, p, "tproj-svcp-"+pr.ID, pr.Name, pm.DefaultServiceProfileID == pr.ID) {
										pm.DefaultServiceProfileID = pr.ID
									}
								}
							})

							if pm.ErrMsg != "" {
								ui.Text(c, pm.ErrMsg).FontSize(11.5).TextColor(p.Danger)
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Height(46).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "tproj-cancel", nil, i18n.T("t_terminal_action_cancel"), false) {
							pm.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "tproj-save", uikit.IconCheck, i18n.T("t_termcmd_proj_modal_save_btn")) {
							_ = m.SaveProjectFromModal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderTerminalServiceModal(c *ui.Context, p uikit.Palette) {
	sm := &m.ws.ServiceModal
	if !sm.Open {
		return
	}
	title := i18n.T("t_termcmd_svc_modal_title_new")
	if sm.EditID != "" {
		title = i18n.T("t_termcmd_svc_modal_title_edit")
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("term-svc-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(40).Children(func() {
			back := ui.Box(c.Key("term-svc-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				sm.Open = false
			}

			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().PassThrough().ZIndex(2).Children(func() {
				card := ui.Column(c.Key("term-svc-card")).Width(500).MaxHeight(580).Radius(13).
					Background(p.Drawer).Border(1, p.BorderStrong).Shadow(0, 16, 40, 0, p.ShadowDrawer).
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)

				card.Children(func() {
					ui.Row(c).Height(44).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconBottomPanel).Size(15, 15).TextColor(p.Accent)
						ui.Text(c, title).FontSize(13.5).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "close-tsvc", uikit.IconClose, i18n.T("t_terminal_action_close"), false) {
							sm.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_svc_modal_name_label"), i18n.T("t_termcmd_svc_modal_name_hint"))
						uikit.RenderStyledInput(c, p, "tsvc-name", &sm.Name, i18n.T("t_termcmd_svc_modal_name_placeholder"), i18n.T("t_termcmd_svc_modal_name_a11y"), false)

						uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_svc_modal_cmd_label"), i18n.T("t_termcmd_svc_modal_cmd_hint"))
						uikit.RenderStyledInput(c, p, "tsvc-cmd", &sm.Command, "go run . / pnpm dev / uvicorn main:app --reload", i18n.T("t_termcmd_svc_modal_cmd_a11y"), false)

						uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_svc_modal_dir_label"), i18n.T("t_termcmd_svc_modal_dir_hint"))
						uikit.RenderStyledInput(c, p, "tsvc-dir", &sm.WorkDir, i18n.T("t_termcmd_svc_modal_dir_placeholder"), i18n.T("t_termcmd_svc_modal_dir_a11y"), false)

						uikit.RenderFieldLabel(c, p, i18n.T("t_termcmd_svc_modal_prof_label"), "")
						ui.Row(c).Gap(6).Wrap().Children(func() {
							for _, prof := range m.ws.Profiles {
								pr := prof
								if uikit.RenderToggleChip(c, p, "tsvc-prof-"+pr.ID, pr.Name, sm.ProfileID == pr.ID) {
									sm.ProfileID = pr.ID
								}
							}
						})

						ui.Row(c).FillWidth().Padding(8, 10).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, i18n.T("t_termcmd_svc_modal_autostart_label")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
								ui.Text(c, i18n.T("t_termcmd_svc_modal_autostart_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
							})
							ui.Switch(c.Key("tsvc-autostart"), &sm.AutoStart).Label(i18n.T("t_termcmd_svc_modal_autostart_label"))
						})

						if sm.ErrMsg != "" {
							ui.Text(c, sm.ErrMsg).FontSize(11.5).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Height(46).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "tsvc-cancel", nil, i18n.T("t_terminal_action_cancel"), false) {
							sm.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "tsvc-save", uikit.IconCheck, i18n.T("t_termcmd_svc_modal_save_btn")) {
							_ = m.SaveServiceFromModal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderTerminalArchiveModal(c *ui.Context, p uikit.Palette) {
	am := &m.ws.ArchiveViewModal
	if !am.Open {
		return
	}
	arc := am.Item
	winW, _ := c.Size()
	modalW := float32(680)
	if winW > 0 && winW-32 < modalW {
		modalW = max(float32(380), winW-32)
	}

	ui.Overlay(c, func() {
		ui.Box(c.Key("term-arc-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).ZIndex(40).Children(func() {
			back := ui.Box(c.Key("term-arc-backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				am.Open = false
			}

			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().PassThrough().ZIndex(2).Children(func() {
				card := ui.Column(c.Key("term-arc-card")).Width(modalW).MaxHeight(620).Radius(13).
					Background(p.Drawer).Border(1, p.BorderStrong).Shadow(0, 16, 40, 0, p.ShadowDrawer).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_termcmd_archive_dialog_label")).Transition(uikit.ModalMotion)

				card.Children(func() {
					ui.Row(c).Height(46).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconArchive).Size(15, 15).TextColor(p.Accent)
						ui.Text(c, arc.Title).FontSize(13.5).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if arc.ProjectName != "" {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, arc.ProjectName)
						}
						if arc.AgentName != "" {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, arc.AgentName)
						}
						if uikit.RenderIconButton(c, p, "close-tarc", uikit.IconClose, i18n.T("t_terminal_action_close"), false) {
							am.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Row(c).Padding(8, 16).Gap(10).Background(p.SurfaceSub).AlignItems(ui.Center).Wrap().Children(func() {
						if arc.WorkDir != "" {
							ui.Text(c, i18n.Tf("t_termcmd_archive_meta_dir", i18n.Args{"dir": arc.WorkDir})).FontSize(11).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextSecondary)
						}
						if arc.Command != "" {
							ui.Text(c, i18n.Tf("t_termcmd_archive_meta_cmd", i18n.Args{"cmd": arc.Command})).FontSize(11).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted)
						}
						if arc.ArchivedAt != "" {
							ui.Text(c, i18n.Tf("t_termcmd_archive_meta_archived_at", i18n.Args{"time": arc.ArchivedAt})).FontSize(11).TextColor(p.TextMuted)
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)

					ui.Scroll(c).Grow(1).MinHeight(220).MaxHeight(380).Background(p.Input).Children(func() {
						body := strings.TrimSpace(arc.Transcript)
						if body == "" {
							body = i18n.T("t_termcmd_archive_empty_body")
						}
						ui.Column(c).Selectable().FillWidth().Padding(14, 16).Children(func() {
							ui.Text(c, body).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).FontSize(11.5).TextColor(p.Text)
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Height(48).Padding(0, 16).Gap(8).AlignItems(ui.Center).Children(func() {
						if uikit.RenderPillButton(c, p, "tarc-copy", uikit.IconCopy, i18n.T("t_termcmd_archive_copy_btn"), false) {
							m.copyToClipboard(c, arc.Transcript)
							m.toast(i18n.T("t_termcmd_toast_archive_copied"), arc.Title, "info")
						}
						if arc.WorkDir != "" {
							if uikit.RenderPillButton(c, p, "tarc-vsc", uikit.IconCode, i18n.T("t_termcmd_archive_open_vscode_btn"), false) {
								_ = m.launchVSCode(registry.VSCodeOpenOptions{
									Path:   arc.WorkDir,
									IsWSL:  arc.IsWSL,
									Distro: arc.Distro,
								})
							}
						}
						if uikit.RenderPillButton(c, p, "tarc-del", uikit.IconTrash, i18n.T("t_termcmd_archive_delete_btn"), false) {
							m.DeleteArchivedConversation(arc.ID)
						}
						ui.Spacer(c)
						if uikit.RenderPrimaryAction(c, p, "tarc-reopen", uikit.IconPlay, i18n.T("t_termcmd_archive_reopen_btn")) {
							m.ReopenArchivedConversationAsync(arc)
						}
					})
				})
			})
		})
	})
}
