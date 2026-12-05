package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// renderTerminalModule 渲染带可折叠垂直项目分组侧边栏的原生 GPU 终端指挥塔
func (m *Module) renderTerminalModule(c *ui.Context, p uikit.Palette) {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}

	cfg := m.cfg()
	if cfg.Terminal.SidebarCollapsed {
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			m.renderTerminalMainArea(c, p)
		})
		return
	}

	sideW := cfg.Terminal.SidebarWidth
	if sideW < 210 || sideW > 400 {
		sideW = 268
	}
	split := ui.Split(c.Key("term-ws-split"), &sideW,
		func() { m.renderTerminalVerticalSidebar(c, p) },
		func() { m.renderTerminalMainArea(c, p) },
	).SplitLimits(ui.SplitLimits{
		FirstMin:  210,
		FirstMax:  400,
		SecondMin: 360,
	}).SplitReset(268).Grow(1).MinHeight(0)
	if split.Changed() || sideW != cfg.Terminal.SidebarWidth {
		w := sideW
		m.updateCfg(func(ac *appcfg.Config) {
			ac.Terminal.SidebarWidth = w
		})
		if split.Changed() {
			m.saveConfigAsync()
		}
	}
}

// renderTerminalVerticalSidebar 渲染项目分组垂直侧边栏：状态雷达提醒、项目下并发 Agent 对话、紧凑服务状态灯与最近归档区
func (m *Module) renderTerminalVerticalSidebar(c *ui.Context, p uikit.Palette) {
	ui.Column(c).Unselectable().Fill().Background(p.Rail).Children(func() {
		ui.Row(c).Height(38).Shrink(0).Padding(0, 8, 0, 10).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("t_terminal_sidebar_title")).FontSize(12).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
			if total := len(m.ws.Sessions); total > 0 {
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d/%d", m.activeTerminalCount(), total))
			}
			ui.Spacer(c)

			if m.renderCompactIconBtn(c, p, "term-new-def", uikit.IconPlus, i18n.T("t_termcmd_action_new_task_tip"), false) {
				m.OpenNewTaskModal(m.activeTerminalProjectID(), false)
			}

			if m.renderCompactIconBtn(c, p, "term-new-proj", uikit.IconFolderPlus, i18n.T("t_termcmd_action_new_proj_group"), false) {
				m.OpenProjectModal("")
			}

			profBtn := ui.ButtonBase(c.Key("term-new-menu")).Size(24, 24).Radius(6).Center().
				Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_action_pick_profile_tip"))
			if profBtn.Hovered() {
				profBtn.Background(p.SurfaceSub)
			}
			profBtn.Children(func() {
				ui.Icon(c, uikit.IconChevronDown).Size(12.5, 12.5).TextColor(p.TextSecondary)
			})
			profBtn.Menu(func(menu *ui.Menu) {
				m.buildProfileLaunchMenu(menu, false, 0)
			})

			if m.renderCompactIconBtn(c, p, "term-collapse-side", uikit.IconSidebar, i18n.T("t_terminal_action_collapse_sidebar_tip"), false) {
				m.updateCfg(func(ac *appcfg.Config) {
					ac.Terminal.SidebarCollapsed = true
				})
				m.saveConfigAsync()
			}
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)

		if attn := m.AttentionTerminalCount(); attn > 0 {
			ui.Row(c).Padding(7, 8, 0, 8).Shrink(0).Children(func() {
				banner := ui.ButtonBase(c.Key("term-radar-jump")).FillWidth().Height(30).Padding(0, 9).Radius(8).
					Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.45)).
					Justify(ui.Start).AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(i18n.T("t_termcmd_radar_banner_label"))
				if banner.Hovered() {
					banner.Background(p.Warning.Alpha(0.22))
				}
				banner.Children(func() {
					ui.Icon(c, uikit.IconBell).Size(12.5, 12.5).TextColor(p.Warning).Shrink(0)
					ui.Text(c, i18n.Tf("t_termcmd_radar_banner_count", i18n.Args{"count": attn})).FontSize(11.5).FontWeight(p.FW(700)).TextColor(p.Warning).Grow(1).SingleLine()
					ui.Box(c).Padding(1, 5).Radius(5).Background(p.Card.Alpha(0.75)).Shrink(0).Children(func() {
						ui.Text(c, "Alt+N").FontSize(9.5).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.Warning).SingleLine()
					})
				})
				if banner.Clicked() {
					m.JumpToNextAttentionTerminal()
				}
			})
		}

		ui.Row(c).Padding(7, 8, 6, 8).Shrink(0).Children(func() {
			ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).Radius(7).
				Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconSearch).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
				ui.TextInputBase(c.Key("term-side-filter"), &m.ws.SearchFilter).
					Grow(1).MinWidth(0).FontSize(11.5).TextColor(p.Text).
					Placeholder(i18n.T("t_termcmd_sidebar_filter_placeholder")).Label(i18n.T("t_terminal_sidebar_filter_label"))
				if m.ws.SearchFilter != "" {
					clr := ui.ButtonBase(c.Key("term-side-filter-clr")).Size(16, 16).Radius(99).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_action_clear_filter"))
					if clr.Hovered() {
						clr.Background(p.SurfaceSub)
					}
					clr.Children(func() {
						ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted)
					})
					if clr.Clicked() {
						m.ws.SearchFilter = ""
					}
				}
			})
		})

		q := m.effectiveTerminalSearchQuery()
		filteredSess := m.filteredTerminalSessions()
		filteredArcs := m.filteredArchivedConversations(q)

		byProj := make(map[string][]*terminalSession)
		var ungrouped []*terminalSession
		projExists := make(map[string]bool, len(m.ws.Workspaces))
		for _, w := range m.ws.Workspaces {
			projExists[w.ID] = true
		}
		for _, s := range filteredSess {
			if s.ProjectID != "" && projExists[s.ProjectID] {
				byProj[s.ProjectID] = append(byProj[s.ProjectID], s)
			} else {
				ungrouped = append(ungrouped, s)
			}
		}

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(2, 8, 10, 8).Gap(8).Children(func() {
				var pending sessionCardActions
				renderedAny := false

				for i := range m.ws.Workspaces {
					proj := m.ws.Workspaces[i]
					projSess := byProj[proj.ID]
					projMatch := q == "" ||
						strings.Contains(strings.ToLower(proj.Name+" "+proj.WindowsDir+" "+proj.WSLDir), q) ||
						len(projSess) > 0 ||
						projectHasMatchingService(proj, q)
					if !projMatch {
						continue
					}
					renderedAny = true
					m.renderTerminalProjectGroup(c, p, proj, projSess, q, &pending)
				}

				if len(ungrouped) > 0 {
					renderedAny = true
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						if len(m.ws.Workspaces) > 0 {
							ui.Row(c).Padding(2, 4).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, i18n.T("t_termcmd_sidebar_ungrouped")).FontSize(10.5).FontWeight(p.FW(700)).TextColor(p.TextMuted).Grow(1).SingleLine()
								ui.Textf(c, "%d", len(ungrouped)).FontSize(10).FontFeatures("tnum").TextColor(p.TextMuted)
							})
						}
						for _, sess := range ungrouped {
							m.renderTerminalSessionCard(c, p, sess, &pending)
						}
					})
				}

				if !renderedAny && len(filteredArcs) == 0 {
					ui.Column(c).FillWidth().Padding(20, 12).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, uikit.IconTerminal).Size(24, 24).TextColor(p.TextMuted)
						emptyTitle := i18n.T("t_terminal_sidebar_empty_title")
						if q != "" {
							emptyTitle = i18n.T("t_terminal_sidebar_empty_filtered")
						}
						ui.Text(c, emptyTitle).FontSize(12).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
						ui.Text(c, i18n.T("t_termcmd_sidebar_empty_hint")).FontSize(11).TextColor(p.TextMuted)
						if q == "" {
							if uikit.RenderPillButton(c, p, "side-empty-new-proj", uikit.IconFolderPlus, i18n.T("t_termcmd_action_new_proj_group"), false) {
								m.OpenProjectModal("")
							}
						}
					})
				}

				if len(m.ws.Archives) > 0 {
					m.renderTerminalArchiveSidebarSection(c, p, filteredArcs, q != "")
				}

				m.applyPendingSessionCardActions(pending)
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Divider)
		ui.Row(c).Height(32).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			wtCount := 0
			for _, prof := range m.ws.Profiles {
				if prof.Source == "wt" {
					wtCount++
				}
			}
			syncText := i18n.Tn("t_terminal_sidebar_profiles_count", len(m.ws.Profiles), nil)
			if wtCount > 0 {
				syncText = i18n.Tn("t_terminal_sidebar_wt_synced_count", len(m.ws.Profiles), nil)
			}
			ui.Text(c, syncText).FontSize(10.5).TextColor(p.TextMuted).Grow(1).SingleLine()

			if exited := m.exitedTerminalCount(); exited > 0 {
				clrBtn := ui.ButtonBase(c.Key("term-clean-exited")).Height(22).Padding(0, 6).Radius(5).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_action_clean_exited_tip"))
				if clrBtn.Hovered() {
					clrBtn.Background(p.SurfaceSub)
				}
				clrBtn.Children(func() {
					ui.Text(c, i18n.Tf("t_terminal_action_clean_exited_count", i18n.Args{"count": exited})).FontSize(10.5).TextColor(p.TextSecondary).SingleLine()
				})
				if clrBtn.Clicked() {
					m.closeExitedTerminalSessions()
				}
			}

			if m.renderCompactIconBtn(c, p, "term-sync-wt", uikit.IconRefresh, i18n.T("t_terminal_action_reload_wt_tip"), false) {
				m.refreshTerminalProfiles()
				m.toast(
					i18n.T("t_terminal_toast_profiles_refreshed"),
					i18n.Tn("t_terminal_toast_profiles_found", len(m.ws.Profiles), nil),
					"success",
				)
			}
		})
	})
}

type sessionCardActions struct {
	closeID        string
	archiveID      string
	pinID          string
	popWTID        string
	restartID      string
	splitHID       string
	splitVID       string
	toggleGridID   string
	assignSessID   string
	assignProjID   string
	openVSCodeSess string
}

func (m *Module) applyPendingSessionCardActions(act sessionCardActions) {
	if act.pinID != "" {
		m.TogglePinTerminalSession(act.pinID)
	}
	if act.toggleGridID != "" {
		m.ToggleSessionInGrid(act.toggleGridID)
	}
	if act.assignSessID != "" {
		if s := m.findTerminalSession(act.assignSessID); s != nil {
			s.ProjectID = act.assignProjID
		}
	}
	if act.splitHID != "" {
		m.SelectTerminalSession(act.splitHID)
		if err := m.SplitActiveTerminalPane(termkit.SplitHorizontal, ""); err != nil {
			m.toast(i18n.T("t_terminal_toast_split_h_failed"), i18n.FormatError(err), "error")
		}
	}
	if act.splitVID != "" {
		m.SelectTerminalSession(act.splitVID)
		if err := m.SplitActiveTerminalPane(termkit.SplitVertical, ""); err != nil {
			m.toast(i18n.T("t_terminal_toast_split_v_failed"), i18n.FormatError(err), "error")
		}
	}
	if act.openVSCodeSess != "" {
		if s := m.findTerminalSession(act.openVSCodeSess); s != nil {
			m.SelectTerminalSession(s.ID)
			_ = m.OpenActiveTerminalInVSCode()
		}
	}
	if act.popWTID != "" {
		if s := m.findTerminalSession(act.popWTID); s != nil {
			if err := m.OpenPaneInExternalWT(s, s.activePane(), ""); err != nil {
				m.toast(i18n.T("t_terminal_toast_open_wt_failed"), i18n.FormatError(err), "error")
			} else {
				m.toast(i18n.T("t_terminal_toast_opened_ext_wt"), s.displayTitle(), "success")
			}
		}
	}
	if act.restartID != "" {
		if s := m.findTerminalSession(act.restartID); s != nil && s.activePane() != nil {
			if err := m.RestartTerminalPane(s.ID, s.activePane().ID); err != nil {
				m.toast(i18n.T("t_terminal_toast_restart_failed"), i18n.FormatError(err), "error")
			}
		}
	}
	if act.archiveID != "" {
		m.ArchiveTerminalSession(act.archiveID)
	}
	if act.closeID != "" {
		m.CloseTerminalSession(act.closeID)
	}
}

func (m *Module) renderTerminalProjectGroup(c *ui.Context, p uikit.Palette, proj termkit.ProjectWorkspace, sessions []*terminalSession, q string, pending *sessionCardActions) {
	runSvc, totalSvc := m.projectServiceStats(proj)
	attnInProj := 0
	for _, s := range sessions {
		if m.hasVisibleTerminalAlert(s) {
			attnInProj++
		}
	}

	ui.Column(c.Key("tproj-" + proj.ID)).FillWidth().Gap(4).Children(func() {
		hdr := ui.Row(c.Key("tproj-hdr-"+proj.ID)).FillWidth().Height(28).Padding(0, 4).Gap(4).
			Radius(6).AlignItems(ui.Center)
		if hdr.Hovered() {
			hdr.Background(p.SurfaceSub.Alpha(0.7))
		}
		hdr.Children(func() {
			chevIcon := uikit.IconChevronDown
			if proj.Collapsed {
				chevIcon = uikit.IconChevronRight
			}
			tog := ui.ButtonBase(c.Key("tproj-tog-"+proj.ID)).Grow(1).MinWidth(0).Height(24).Padding(0, 2).Radius(5).
				Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(proj.Name)
			tog.Children(func() {
				ui.Icon(c, chevIcon).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
				ui.Icon(c, uikit.IconFolder).Size(12, 12).TextColor(p.Accent).Shrink(0)
				ui.Text(c, proj.Name).FontSize(11.5).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
				if attnInProj > 0 {
					ui.Box(c).Size(6.5, 6.5).Radius(99).Background(p.Warning).Shrink(0)
				}
				if len(sessions) > 0 {
					ui.Textf(c, "%d", len(sessions)).FontSize(10).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0)
				}
			})
			if tog.Clicked() {
				m.ToggleProjectCollapsed(proj.ID)
			}

			if m.renderMiniPaneBtn(c, p, "padd-"+proj.ID, uikit.IconPlus, i18n.T("t_termcmd_action_new_task_in_proj_tip")) {
				m.OpenNewTaskModal(proj.ID, false)
			}
			if m.renderMiniPaneBtn(c, p, "pvsc-"+proj.ID, uikit.IconCode, i18n.T("t_termcmd_action_open_vscode_proj_tip")) {
				_ = m.OpenProjectInVSCode(proj)
			}
			moreBtn := ui.ButtonBase(c.Key("pmore-"+proj.ID)).Size(20, 20).Radius(5).Center().
				Cursor(ui.CursorPointer).Label(i18n.T("t_termcmd_proj_actions_label"))
			if moreBtn.Hovered() {
				moreBtn.Background(p.SurfaceSub)
			}
			moreBtn.Children(func() {
				ui.Icon(c, uikit.IconMore).Size(11.5, 11.5).TextColor(p.TextMuted)
			})
			moreBtn.Menu(func(menu *ui.Menu) {
				if menu.Item(i18n.T("t_termcmd_proj_menu_new_task")).Chosen() {
					m.OpenNewTaskModal(proj.ID, false)
				}
				if menu.Item(i18n.T("t_termcmd_proj_menu_batch")).Chosen() {
					m.OpenNewTaskModal(proj.ID, true)
				}
				if menu.Item(i18n.T("t_termcmd_proj_menu_open_vscode")).Chosen() {
					_ = m.OpenProjectInVSCode(proj)
				}
				menu.Separator()
				if menu.Item(i18n.T("t_termcmd_proj_menu_add_svc")).Chosen() {
					m.OpenServiceModal(proj.ID, "")
				}
				if totalSvc > 0 {
					if menu.Item(i18n.T("t_termcmd_proj_menu_start_all_svc")).Chosen() {
						m.StartAllProjectServices(proj.ID)
					}
					if runSvc > 0 {
						if menu.Item(i18n.T("t_termcmd_proj_menu_stop_all_svc")).Chosen() {
							m.StopAllProjectServices(proj.ID)
						}
					}
				}
				menu.Separator()
				if menu.Item(i18n.T("t_termcmd_proj_menu_edit")).Chosen() {
					m.OpenProjectModal(proj.ID)
				}
				if menu.Item(i18n.T("t_termcmd_proj_menu_delete")).Chosen() {
					m.DeleteProjectWorkspace(proj.ID)
				}
			})
		})

		if proj.Collapsed && q == "" {
			return
		}

		if len(sessions) > 0 {
			ui.Column(c).FillWidth().Padding(0, 0, 0, 4).Gap(4).Children(func() {
				for _, sess := range sessions {
					m.renderTerminalSessionCard(c, p, sess, pending)
				}
			})
		}

		if totalSvc > 0 {
			ui.Column(c).FillWidth().Padding(4, 6, 4, 8).Gap(2).Radius(7).
				Background(p.SurfaceSub.Alpha(0.55)).Border(1, p.Border.Alpha(0.55)).Children(func() {
				ui.Row(c).FillWidth().Height(20).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconBottomPanel).Size(10.5, 10.5).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, i18n.Tf("t_termcmd_svc_header_count", i18n.Args{"running": runSvc, "total": totalSvc})).FontSize(10).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.TextMuted).Grow(1).SingleLine()
					if runSvc < totalSvc {
						if m.renderMicroSvcBtn(c, p, "svcall-run-"+proj.ID, uikit.IconPlay, p.Success, i18n.T("t_termcmd_svc_start_all_tip")) {
							m.StartAllProjectServices(proj.ID)
						}
					}
					if runSvc > 0 {
						if m.renderMicroSvcBtn(c, p, "svcall-stop-"+proj.ID, uikit.IconStop, p.Danger, i18n.T("t_termcmd_svc_stop_all_tip")) {
							m.StopAllProjectServices(proj.ID)
						}
					}
					if m.renderMicroSvcBtn(c, p, "svcadd-"+proj.ID, uikit.IconPlus, p.TextMuted, i18n.T("t_termcmd_svc_add_tip")) {
						m.OpenServiceModal(proj.ID, "")
					}
				})

				for _, svc := range proj.Services {
					sp := svc
					if q != "" && !strings.Contains(strings.ToLower(proj.Name+" "+sp.Name+" "+sp.Command), q) && len(sessions) == 0 {
						continue
					}
					svcSess := m.findServiceSession(proj.ID, sp.ID)
					running := svcSess != nil && svcSess.hasRunningPane()
					isViewing := running && m.ws.ServiceDrawerOpen && m.ws.ActiveServiceSessID == svcSess.ID

					row := ui.ButtonBase(c.Key("psvc-"+proj.ID+"-"+sp.ID)).FillWidth().Height(24).Padding(0, 5).Radius(5).
						Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(sp.Name)
					if isViewing {
						row.Background(p.CardSelected).Border(1, p.AccentBorder.Alpha(0.7))
					} else if row.Hovered() {
						row.Background(p.CardHover)
					}

					var toggledAction bool
					row.Children(func() {
						dotCol := p.TextMuted
						if running {
							dotCol = p.Success
						} else if svcSess != nil && svcSess.activePane() != nil && svcSess.activePane().ExitCode != 0 {
							dotCol = p.Danger
						}
						ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
						fg := p.TextSecondary
						if running {
							fg = p.Text
						}
						ui.Text(c, sp.Name).FontSize(11).FontWeight(p.FW(500)).TextColor(fg).Grow(1).SingleLine()

						if running {
							if m.renderMicroSvcBtn(c, p, "svcrst-"+sp.ID, uikit.IconRefresh, p.TextMuted, i18n.T("t_termcmd_svc_restart_tip")) {
								toggledAction = true
								m.StartProjectServiceAsync(proj.ID, sp.ID, true)
							}
							if m.renderMicroSvcBtn(c, p, "svcstp-"+sp.ID, uikit.IconStop, p.Danger, i18n.T("t_termcmd_svc_stop_tip")) {
								toggledAction = true
								m.StopProjectService(proj.ID, sp.ID)
							}
						} else {
							if m.renderMicroSvcBtn(c, p, "svcstr-"+sp.ID, uikit.IconPlay, p.Success, i18n.T("t_termcmd_svc_start_tip")) {
								toggledAction = true
								m.FocusServiceInDrawer(proj.ID, sp.ID)
							}
						}
					})
					if row.Clicked() && !toggledAction {
						m.FocusServiceInDrawer(proj.ID, sp.ID)
					}
					row.ContextMenu(func(menu *ui.Menu) {
						if menu.Item(i18n.T("t_termcmd_svc_menu_view_logs")).Chosen() {
							m.FocusServiceInDrawer(proj.ID, sp.ID)
						}
						if running {
							if menu.Item(i18n.T("t_termcmd_svc_menu_restart")).Chosen() {
								m.StartProjectServiceAsync(proj.ID, sp.ID, true)
							}
							if menu.Item(i18n.T("t_termcmd_svc_menu_stop")).Chosen() {
								m.StopProjectService(proj.ID, sp.ID)
							}
						} else {
							if menu.Item(i18n.T("t_termcmd_svc_menu_start")).Chosen() {
								m.FocusServiceInDrawer(proj.ID, sp.ID)
							}
						}
						menu.Separator()
						if menu.Item(i18n.T("t_termcmd_svc_menu_edit")).Chosen() {
							m.OpenServiceModal(proj.ID, sp.ID)
						}
						if menu.Item(i18n.T("t_termcmd_svc_menu_delete")).Chosen() {
							m.DeleteProjectService(proj.ID, sp.ID)
						}
					})
				}
			})
		}
	})
}

func (m *Module) renderMicroSvcBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, col ui.Color, tip string) bool {
	btn := ui.ButtonBase(c.Key("msvc-"+key)).Size(18, 18).Radius(4).Center().
		Cursor(ui.CursorPointer).Label(tip)
	if btn.Hovered() {
		btn.Background(p.SurfaceSub)
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(9.5, 9.5).TextColor(col)
	})
	return btn.Clicked()
}

func (m *Module) renderTerminalSessionCard(c *ui.Context, p uikit.Palette, s *terminalSession, pending *sessionCardActions) {
	active := s.ID == m.ws.ActiveSessionID
	running := s.hasRunningPane()
	paneCount := s.paneCount()
	ap := s.activePane()
	title := s.displayTitle()
	dirText := shortenTerminalDir(ap)
	inGrid := m.ws.GridMode && m.IsSessionInGrid(s.ID)

	hasAlert := m.hasVisibleTerminalAlert(s)
	card := ui.ButtonBase(c.Key("tsess-"+s.ID)).FillWidth().Padding(6, 7).Radius(8).
		Justify(ui.Start).AlignItems(ui.Stretch).Cursor(ui.CursorPointer).Label(title)
	if active {
		card.Background(p.CardSelected).Border(1.2, p.Accent).Shadow(0, 1, 3, 0, p.ShadowCard)
	} else if card.Hovered() {
		card.Background(p.CardHover).Border(1, p.Border)
	} else if hasAlert {
		card.Background(p.Card).Border(1, p.Warning.Alpha(0.5))
	} else {
		card.Background(p.Card).Border(1, p.Border.Alpha(0.65))
	}

	hovered := card.Hovered()
	subClicked := false
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Stretch).Children(func() {
			barCol := ui.Transparent
			if active {
				barCol = p.Accent
			} else if hasAlert {
				barCol = p.Warning
			} else if inGrid {
				barCol = p.Cyan
			}
			ui.Box(c).Width(2.5).Radius(2).Background(barCol).Shrink(0)

			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
					dotCol := p.TextMuted
					switch {
					case hasAlert:
						dotCol = p.Warning
					case running && s.Activity == "working":
						dotCol = p.Success
					case running:
						dotCol = p.Success.Alpha(0.75)
					case ap != nil && ap.ExitCode != 0:
						dotCol = p.Danger
					}
					ui.Box(c).Size(6.5, 6.5).Radius(99).Background(dotCol).Shrink(0)

					if s.AgentID != "" && s.AgentID != "shell" {
						preset := termkit.FindAgentPreset(s.AgentID)
						if preset.BrandIconID != "" {
							uikit.RenderAgentIcon(c, p, preset.BrandIconID, 14)
						}
					}

					if s.Pinned {
						ui.Icon(c, uikit.IconPin).Size(10, 10).TextColor(p.Accent).Shrink(0)
					}

					if m.ws.RenamingSessionID == s.ID {
						inp := ui.TextInputBase(c.Key("tsess-rename-"+s.ID), &m.ws.RenameDraft).
							Bind(&m.ws.RenameInput).Grow(1).MinWidth(0).FontSize(12).TextColor(p.Text).Label(i18n.T("t_terminal_action_rename_session"))
						if inp.Shortcut(0, ui.KeyEnter) {
							s.CustomTitle = strings.TrimSpace(m.ws.RenameDraft)
							m.ws.RenamingSessionID = ""
						}
						if inp.Shortcut(0, ui.KeyEscape) {
							m.ws.RenamingSessionID = ""
						}
					} else {
						fw := 500
						fg := p.TextSecondary
						if active || hasAlert {
							fw = 600
							fg = p.Text
						}
						ui.Text(c, title).FontSize(11.5).FontWeight(p.FW(fw)).TextColor(fg).Grow(1).SingleLine()
					}

					if !hovered && m.ws.RenamingSessionID != s.ID {
						if paneCount > 1 {
							ui.Box(c).Padding(0, 5).Radius(99).Background(p.AccentSoft).Shrink(0).Children(func() {
								ui.Text(c, i18n.Tn("t_terminal_pane_count_badge", paneCount, nil)).FontSize(9.5).FontWeight(p.FW(600)).FontFeatures("tnum").TextColor(p.Accent).SingleLine()
							})
						} else if hasAlert {
							renderGentleAlertTag(c, p)
						} else if running && s.Activity == "working" {
							ui.Box(c).Padding(0, 5).Radius(99).Background(p.SuccessSoft).Shrink(0).Children(func() {
								ui.Text(c, i18n.T("t_termcmd_badge_working")).FontSize(9.5).FontWeight(p.FW(600)).TextColor(p.Success).SingleLine()
							})
						}
					}

					if hovered && m.ws.RenamingSessionID != s.ID {
						arcBtn := ui.ButtonBase(c.Key("tsess-arc-"+s.ID)).Size(19, 19).Radius(5).Center().
							Cursor(ui.CursorPointer).Label(i18n.T("t_termcmd_action_archive_tip"))
						if arcBtn.Hovered() {
							arcBtn.Background(p.SuccessSoft)
						}
						arcBtn.Children(func() {
							ic := p.TextMuted
							if arcBtn.Hovered() {
								ic = p.Success
							}
							ui.Icon(c, uikit.IconCheck).Size(10.5, 10.5).TextColor(ic)
						})
						if arcBtn.Clicked() {
							subClicked = true
							pending.archiveID = s.ID
						}

						extBtn := ui.ButtonBase(c.Key("tsess-wt-"+s.ID)).Size(19, 19).Radius(5).Center().
							Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_action_open_ext_wt_tip"))
						if extBtn.Hovered() {
							extBtn.Background(p.SurfaceSub)
						}
						extBtn.Children(func() {
							ui.Icon(c, uikit.IconExternalLink).Size(10.5, 10.5).TextColor(p.TextMuted)
						})
						if extBtn.Clicked() {
							subClicked = true
							pending.popWTID = s.ID
						}

						clsBtn := ui.ButtonBase(c.Key("tsess-cls-"+s.ID)).Size(19, 19).Radius(5).Center().
							Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_action_close_session"))
						if clsBtn.Hovered() {
							clsBtn.Background(p.DangerSoft)
						}
						clsBtn.Children(func() {
							ic := p.TextMuted
							if clsBtn.Hovered() {
								ic = p.Danger
							}
							ui.Icon(c, uikit.IconClose).Size(10.5, 10.5).TextColor(ic)
						})
						if clsBtn.Clicked() {
							subClicked = true
							pending.closeID = s.ID
						}
					}
				})

				ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
					osFam := s.Profile.OSFamily
					if ap != nil && ap.Spec.OSFamily != "" {
						osFam = ap.Spec.OSFamily
					}
					uikit.RenderOSIcon(c, p, firstNonEmpty(osFam, "windows11"), 10.5, p.TextMuted)
					if hasAlert && s.AttentionReason != "" {
						ui.Text(c, s.AttentionReason).FontSize(10).FontWeight(p.FW(600)).TextColor(p.Warning).Grow(1).SingleLine()
					} else {
						ui.Text(c, firstNonEmpty(s.Profile.Name, i18n.T("t_terminal_default_title"))).FontSize(10).FontWeight(p.FW(500)).TextColor(p.TextMuted).SingleLine().Shrink(0)
						if dirText != "" {
							ui.Text(c, "·").FontSize(10).TextColor(p.TextMuted).Shrink(0)
							ui.Text(c, dirText).FontSize(10).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
						}
					}
				})
			})
		})
	})

	if card.Clicked() && !subClicked && m.ws.RenamingSessionID != s.ID {
		m.SelectTerminalSession(s.ID)
	}

	card.ContextMenu(func(menu *ui.Menu) {
		if menu.Item(i18n.T("t_terminal_menu_rename_session")).Chosen() {
			m.ws.RenamingSessionID = s.ID
			m.ws.RenameDraft = s.displayTitle()
			m.ws.RenameInput.SelectAll()
		}
		pinLabel := i18n.T("t_terminal_menu_pin_top")
		if s.Pinned {
			pinLabel = i18n.T("t_terminal_menu_unpin")
		}
		if menu.Item(pinLabel).Chosen() {
			pending.pinID = s.ID
		}
		gridLabel := i18n.T("t_termcmd_menu_add_grid")
		if m.IsSessionInGrid(s.ID) {
			gridLabel = i18n.T("t_termcmd_menu_remove_grid")
		}
		if menu.Item(gridLabel).Chosen() {
			pending.toggleGridID = s.ID
		}
		if len(m.ws.Workspaces) > 0 {
			menu.Submenu(i18n.T("t_termcmd_menu_move_to_proj"), func(sub *ui.Menu) {
				for _, w := range m.ws.Workspaces {
					if sub.Item(w.Name).Checked(s.ProjectID == w.ID).Chosen() {
						pending.assignSessID = s.ID
						pending.assignProjID = w.ID
					}
				}
				if s.ProjectID != "" {
					sub.Separator()
					if sub.Item(i18n.T("t_termcmd_menu_move_ungrouped")).Chosen() {
						pending.assignSessID = s.ID
						pending.assignProjID = ""
					}
				}
			})
		}
		menu.Separator()
		if menu.Item(i18n.T("t_termcmd_menu_archive")).Chosen() {
			pending.archiveID = s.ID
		}
		if menu.Item(i18n.T("t_termcmd_menu_open_vscode_dir")).Chosen() {
			pending.openVSCodeSess = s.ID
		}
		menu.Separator()
		if menu.Item(i18n.T("t_terminal_menu_split_h")).Shortcut(ui.Alt|ui.Shift, ui.KeyEqual).Chosen() {
			pending.splitHID = s.ID
		}
		if menu.Item(i18n.T("t_terminal_menu_split_v")).Shortcut(ui.Alt|ui.Shift, ui.KeyMinus).Chosen() {
			pending.splitVID = s.ID
		}
		menu.Separator()
		if menu.Item(i18n.T("t_terminal_menu_open_ext_wt")).Chosen() {
			pending.popWTID = s.ID
		}
		if menu.Item(i18n.T("t_terminal_menu_restart_pane")).Chosen() {
			pending.restartID = s.ID
		}
		menu.Separator()
		if menu.Item(i18n.T("t_terminal_menu_close_session")).Chosen() {
			pending.closeID = s.ID
		}
	})
}

func (m *Module) renderTerminalArchiveSidebarSection(c *ui.Context, p uikit.Palette, arcs []termkit.ArchivedConversation, searching bool) {
	expanded := m.ws.ArchivesExpanded || searching
	ui.Column(c.Key("term-archive-sec")).FillWidth().Gap(4).Padding(4, 0, 0, 0).Children(func() {
		ui.Box(c).Height(1).FillWidth().Background(p.Divider.Alpha(0.75))
		hdr := ui.ButtonBase(c.Key("term-arc-toggle")).FillWidth().Height(26).Padding(0, 4).Radius(6).
			Justify(ui.Start).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(i18n.T("t_termcmd_archive_section_title"))
		if hdr.Hovered() {
			hdr.Background(p.SurfaceSub.Alpha(0.7))
		}
		hdr.Children(func() {
			chev := uikit.IconChevronRight
			if expanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(c, chev).Size(11, 11).TextColor(p.TextMuted).Shrink(0)
			ui.Icon(c, uikit.IconArchive).Size(11.5, 11.5).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, i18n.T("t_termcmd_archive_section_title")).FontSize(11).FontWeight(p.FW(700)).TextColor(p.TextSecondary).Grow(1).SingleLine()
			ui.Textf(c, "%d", len(arcs)).FontSize(10).FontFeatures("tnum").TextColor(p.TextMuted).Shrink(0)
		})
		if hdr.Clicked() {
			m.ws.ArchivesExpanded = !m.ws.ArchivesExpanded
		}

		if !expanded {
			return
		}
		if len(arcs) == 0 {
			ui.Text(c, i18n.T("t_termcmd_archive_empty_match")).FontSize(10.5).TextColor(p.TextMuted).Padding(2, 8)
			return
		}

		limit := len(arcs)
		if limit > 15 {
			limit = 15
		}
		for i := 0; i < limit; i++ {
			arc := arcs[i]
			row := ui.ButtonBase(c.Key("tarc-"+arc.ID)).FillWidth().Padding(5, 7).Radius(7).
				Justify(ui.Start).AlignItems(ui.Stretch).Cursor(ui.CursorPointer).Label(arc.Title)
			if row.Hovered() {
				row.Background(p.CardHover).Border(1, p.Border)
			} else {
				row.Background(p.Card.Alpha(0.65)).Border(1, p.Border.Alpha(0.4))
			}
			reopenClicked := false
			row.Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						if arc.AgentID != "" && arc.AgentID != "shell" {
							preset := termkit.FindAgentPreset(arc.AgentID)
							if preset.BrandIconID != "" {
								uikit.RenderAgentIcon(c, p, preset.BrandIconID, 12)
							}
						}
						ui.Text(c, arc.Title).FontSize(11).FontWeight(p.FW(500)).TextColor(p.TextSecondary).Grow(1).SingleLine()
						if row.Hovered() {
							if m.renderMicroSvcBtn(c, p, "arcre-"+arc.ID, uikit.IconPlay, p.Accent, i18n.T("t_termcmd_archive_reopen_tip")) {
								reopenClicked = true
								m.ReopenArchivedConversationAsync(arc)
							}
						}
					})
					subText := firstNonEmpty(arc.SummaryLine, arc.WorkDir, arc.ProjectName)
					if subText != "" {
						ui.Text(c, subText).FontSize(10).TextColor(p.TextMuted).SingleLine()
					}
				})
			})
			if row.Clicked() && !reopenClicked {
				m.OpenArchiveViewer(arc)
			}
			row.ContextMenu(func(menu *ui.Menu) {
				if menu.Item(i18n.T("t_termcmd_archive_menu_view")).Chosen() {
					m.OpenArchiveViewer(arc)
				}
				if menu.Item(i18n.T("t_termcmd_archive_menu_reopen")).Chosen() {
					m.ReopenArchivedConversationAsync(arc)
				}
				menu.Separator()
				if menu.Item(i18n.T("t_termcmd_archive_menu_delete")).Chosen() {
					m.DeleteArchivedConversation(arc.ID)
				}
			})
		}
	})
}

func (m *Module) effectiveTerminalSearchQuery() string {
	q := strings.ToLower(strings.TrimSpace(m.ws.SearchFilter))
	if q == "" && m.activeModule() == host.ModuleTerminal {
		q = strings.ToLower(strings.TrimSpace(m.hostQuery()))
	}
	return q
}

func projectHasMatchingService(proj termkit.ProjectWorkspace, q string) bool {
	if q == "" {
		return false
	}
	for _, s := range proj.Services {
		if strings.Contains(strings.ToLower(s.Name+" "+s.Command+" "+s.WorkDir), q) {
			return true
		}
	}
	return false
}

func (m *Module) filteredArchivedConversations(q string) []termkit.ArchivedConversation {
	if q == "" {
		return m.ws.Archives
	}
	out := make([]termkit.ArchivedConversation, 0, len(m.ws.Archives))
	for _, arc := range m.ws.Archives {
		hay := strings.ToLower(arc.Title + " " + arc.ProjectName + " " + arc.AgentName + " " + arc.WorkDir + " " + arc.SummaryLine + " " + arc.Transcript)
		if strings.Contains(hay, q) {
			out = append(out, arc)
		}
	}
	return out
}

func (m *Module) filteredTerminalSessions() []*terminalSession {
	q := m.effectiveTerminalSearchQuery()
	if q == "" {
		return m.ws.Sessions
	}
	out := make([]*terminalSession, 0, len(m.ws.Sessions))
	for _, s := range m.ws.Sessions {
		ap := s.activePane()
		projName := ""
		if proj, _ := m.findProjectWorkspace(s.ProjectID); proj != nil {
			projName = proj.Name
		}
		hay := strings.ToLower(s.displayTitle() + " " + projName + " " + s.AgentID + " " + s.Profile.Name + " " + s.Profile.Distro + " " + ap.currentDir())
		if strings.Contains(hay, q) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) exitedTerminalCount() int {
	n := 0
	for _, s := range m.ws.Sessions {
		if !s.hasRunningPane() {
			n++
		}
	}
	return n
}

func (m *Module) closeExitedTerminalSessions() {
	var ids []string
	for _, s := range m.ws.Sessions {
		if !s.hasRunningPane() {
			ids = append(ids, s.ID)
		}
	}
	for _, id := range ids {
		m.CloseTerminalSession(id)
	}
}

// renderTerminalMainArea 渲染右侧终端指挥塔主工作区（工具栏 + 查找条 + 单屏/2×2监工网格 + 可折叠底部服务抽屉）
func (m *Module) renderTerminalMainArea(c *ui.Context, p uikit.Palette) {
	sess := m.activeTerminalSession()
	if sess == nil && !m.ws.ServiceDrawerOpen {
		m.renderTerminalEmptyState(c, p)
		return
	}

	cfg := m.cfg()
	renderTopWorkspace := func() {
		if sess == nil {
			m.renderTerminalEmptyState(c, p)
			return
		}
		ap := sess.activePane()

		ui.Column(c).Fill().Background(p.Canvas).Children(func() {
			ui.Row(c).Unselectable().Height(38).Shrink(0).Padding(0, 10).Gap(5).
				Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
				if cfg.Terminal.SidebarCollapsed {
					if m.renderCompactIconBtn(c, p, "term-expand-side", uikit.IconSidebar, i18n.T("t_terminal_action_expand_sidebar_tip"), false) {
						m.updateCfg(func(ac *appcfg.Config) {
							ac.Terminal.SidebarCollapsed = false
						})
						m.saveConfigAsync()
					}
				}

				focusTip := i18n.T("t_terminal_action_focus_enter_tip")
				if m.ws.InFocusMode {
					focusTip = i18n.T("t_terminal_action_focus_exit_tip")
				}
				if m.renderCompactIconBtn(c, p, "term-focus-mode", uikit.IconFocus, focusTip, m.ws.InFocusMode) {
					m.ToggleTerminalFocusMode()
				}

				ui.Row(c).Grow(1).MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
					if m.ws.GridMode {
						gridCount := len(m.resolvedGridSessions())
						ui.Icon(c, uikit.IconGrid).Size(13.5, 13.5).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.Tf("t_termcmd_grid_banner_title", i18n.Args{"count": gridCount})).FontSize(12.5).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
						ui.Box(c).Padding(1, 6).Radius(5).Background(p.SurfaceSub).Shrink(0).Children(func() {
							ui.Text(c, i18n.T("t_termcmd_grid_exit_hint")).FontSize(10).TextColor(p.TextMuted).SingleLine()
						})
					} else {
						osFam := sess.Profile.OSFamily
						if ap != nil && ap.Spec.OSFamily != "" {
							osFam = ap.Spec.OSFamily
						}
						uikit.RenderOSIcon(c, p, firstNonEmpty(osFam, "windows11"), 13.5, p.Accent)
						ui.Text(c, sess.displayTitle()).FontSize(12.5).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()

						if ap != nil {
							if dir := ap.currentDir(); dir != "" {
								dirBtn := ui.ButtonBase(c.Key("term-cur-dir")).Height(22).Padding(0, 7).Radius(6).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_action_copy_dir_tip")).Shrink(1).MinWidth(0)
								if dirBtn.Hovered() {
									dirBtn.Background(p.SurfaceSub)
								}
								dirBtn.Children(func() {
									ui.Text(c, dir).FontSize(11).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).SingleLine()
								})
								if dirBtn.Clicked() {
									m.copyToClipboard(c, dir)
									m.toast(i18n.T("t_terminal_toast_dir_copied"), dir, "info")
								}
								dirBtn.ContextMenu(func(menu *ui.Menu) {
									if menu.Item(i18n.T("t_terminal_menu_copy_dir")).Chosen() {
										m.copyToClipboard(c, dir)
										m.toast(i18n.T("t_terminal_toast_dir_copied"), dir, "info")
									}
									if menu.Item(i18n.T("t_termcmd_menu_open_vscode")).Chosen() {
										_ = m.OpenActiveTerminalInVSCode()
									}
									if menu.Item(i18n.T("t_terminal_menu_open_in_explorer")).Disabled(ap.Spec.IsWSL).Chosen() {
										_ = registry.OpenInExplorer(dir)
									}
								})
							}
						}
					}
				})

				gridLabel := i18n.T("t_termcmd_action_grid_mode")
				if m.ws.GridMode {
					gridLabel = i18n.T("t_termcmd_action_single_mode")
				}
				if uikit.RenderPillButton(c, p, "term-grid-toggle", uikit.IconGrid, gridLabel, m.ws.GridMode) {
					m.ToggleTerminalGridMode()
				}

				runSvc := m.runningServiceCount()
				totSvc := m.totalConfiguredServiceCount()
				svcLabel := i18n.T("t_termcmd_action_svc_drawer")
				if totSvc > 0 {
					svcLabel = i18n.Tf("t_termcmd_action_svc_drawer_count", i18n.Args{"running": runSvc, "total": totSvc})
				} else if runSvc > 0 {
					svcLabel = i18n.Tf("t_termcmd_action_svc_drawer_running", i18n.Args{"running": runSvc})
				}
				if uikit.RenderPillButton(c, p, "term-svc-drawer-toggle", uikit.IconBottomPanel, svcLabel, m.ws.ServiceDrawerOpen) {
					m.ToggleServiceDrawer()
				}

				if uikit.RenderPillButton(c, p, "term-cmdguide-drawer", uikit.IconBook, i18n.T("t_cmdguide_btn_drawer_short"), m.isCommandGuideDrawerOpen()) {
					m.toggleCommandGuideDrawer()
				}

				if m.renderCompactIconBtn(c, p, "term-open-vscode", uikit.IconCode, i18n.T("t_termcmd_action_open_vscode_dir_tip"), false) {
					_ = m.OpenActiveTerminalInVSCode()
				}

				if !m.ws.GridMode {
					if m.renderCompactIconBtn(c, p, "term-archive-active", uikit.IconArchive, i18n.T("t_termcmd_action_archive_active_tip"), false) {
						m.ArchiveTerminalSession(sess.ID)
					}
					if m.renderCompactIconBtn(c, p, "term-split-h", uikit.IconSplitH, i18n.T("t_terminal_action_split_h_tip"), false) {
						if err := m.SplitActiveTerminalPane(termkit.SplitHorizontal, ""); err != nil {
							m.toast(i18n.T("t_terminal_toast_split_h_failed"), i18n.FormatError(err), "error")
						}
					}
					if m.renderCompactIconBtn(c, p, "term-split-v", uikit.IconSplitV, i18n.T("t_terminal_action_split_v_tip"), false) {
						if err := m.SplitActiveTerminalPane(termkit.SplitVertical, ""); err != nil {
							m.toast(i18n.T("t_terminal_toast_split_v_failed"), i18n.FormatError(err), "error")
						}
					}
					if m.renderCompactIconBtn(c, p, "term-find-btn", uikit.IconSearch, i18n.T("t_terminal_action_find_tip"), sess.SearchOpen) {
						sess.SearchOpen = !sess.SearchOpen
						if sess.SearchOpen {
							sess.SearchInput.SelectAll()
						} else if ap != nil && ap.Term != nil {
							ap.Term.EndSearch()
							ap.ViewHandle.Focus()
						}
					}
				}

				if m.renderCompactIconBtn(c, p, "term-style-drawer", uikit.IconPalette, i18n.T("t_terminal_appearance_open_tip"), m.ws.Appearance.Open) {
					if m.ws.Appearance.Open {
						m.ws.Appearance.Open = false
					} else {
						m.OpenTerminalAppearanceDrawer(0)
					}
				}

				wtBtn := ui.ButtonBase(c.Key("term-open-wt")).Height(26).Padding(0, 8).Radius(6).
					AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_menu_open_ext_wt")).Shrink(0)
				if wtBtn.Hovered() {
					wtBtn.Background(p.AccentSoft).Border(1, p.AccentBorder)
				} else {
					wtBtn.Background(p.SurfaceSub).Border(1, p.Border)
				}
				wtBtn.Children(func() {
					fg := p.TextSecondary
					if wtBtn.Hovered() {
						fg = p.Accent
					}
					ui.Icon(c, uikit.IconExternalLink).Size(12, 12).TextColor(fg).Shrink(0)
					ui.Text(c, i18n.T("t_terminal_action_ext_wt_short")).FontSize(11).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
				})
				if wtBtn.Clicked() {
					if err := m.OpenPaneInExternalWT(sess, ap, ""); err != nil {
						m.toast(i18n.T("t_terminal_toast_pop_wt_failed"), i18n.FormatError(err), "error")
					} else {
						m.toast(i18n.T("t_terminal_toast_opened_ext_wt"), sess.displayTitle(), "success")
					}
				}

				moreBtn := ui.ButtonBase(c.Key("term-more-menu")).Size(26, 26).Radius(6).Center().
					Cursor(ui.CursorPointer).Label(i18n.T("t_terminal_action_more_tip"))
				if moreBtn.Hovered() {
					moreBtn.Background(p.SurfaceSub)
				}
				moreBtn.Children(func() {
					ui.Icon(c, uikit.IconMore).Size(13.5, 13.5).TextColor(p.TextSecondary)
				})
				moreBtn.Menu(func(menu *ui.Menu) {
					if menu.Item(i18n.T("t_termcmd_action_batch_split_ellipsis")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyB).Chosen() {
						m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
					}
					if menu.Item(i18n.T("t_termcmd_menu_open_vscode_dir")).Chosen() {
						_ = m.OpenActiveTerminalInVSCode()
					}
					menu.Separator()
					menu.Submenu(i18n.T("t_terminal_menu_split_h_profile"), func(sub *ui.Menu) {
						m.buildProfileLaunchMenu(sub, true, termkit.SplitHorizontal)
					})
					menu.Submenu(i18n.T("t_terminal_menu_split_v_profile"), func(sub *ui.Menu) {
						m.buildProfileLaunchMenu(sub, true, termkit.SplitVertical)
					})
					menu.Separator()
					if menu.Item(i18n.T("t_terminal_menu_ext_wt_split_h")).Chosen() {
						_ = m.OpenPaneInExternalWT(sess, ap, "horizontal")
					}
					if menu.Item(i18n.T("t_terminal_menu_ext_wt_split_v")).Chosen() {
						_ = m.OpenPaneInExternalWT(sess, ap, "vertical")
					}
					menu.Separator()
					if menu.Item(i18n.T("t_terminal_menu_clear_screen")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyK).Chosen() {
						if ap != nil && ap.Term != nil {
							ap.clearTerminalScreen()
						}
					}
					if menu.Item(i18n.T("t_terminal_menu_restart_pane")).Chosen() {
						if ap != nil {
							if err := m.RestartTerminalPane(sess.ID, ap.ID); err != nil {
								m.toast(i18n.T("t_terminal_toast_restart_failed"), i18n.FormatError(err), "error")
							}
						}
					}
					if menu.Item(i18n.T("t_termcmd_menu_archive")).Chosen() {
						m.ArchiveTerminalSession(sess.ID)
					}
					if sess.paneCount() > 1 {
						if menu.Item(i18n.T("t_terminal_menu_close_pane")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyW).Chosen() {
							if ap != nil {
								m.CloseNativeTerminalPane(sess.ID, ap.ID)
							}
						}
					}
					if menu.Item(i18n.T("t_terminal_menu_close_whole_session")).Chosen() {
						m.CloseTerminalSession(sess.ID)
					}
				})
			})

			m.renderLocalTerminalParityBar(c, p, sess)

			if !m.ws.GridMode && sess.SearchOpen {
				m.renderTerminalSearchBar(c, p, sess, ap)
			}

			ui.Box(c).Grow(1).MinHeight(0).FillWidth().Clip().Children(func() {
				if m.ws.GridMode {
					m.renderTerminalMonitorGrid(c, p)
				} else if sess.Root != nil {
					m.renderTerminalSplitNode(c, p, sess, sess.Root)
				}
			})
		})
	}

	if !m.ws.ServiceDrawerOpen {
		renderTopWorkspace()
		return
	}

	drawerPct := cfg.Terminal.ServiceDrawerPercent
	if drawerPct < 18 || drawerPct > 65 {
		drawerPct = 34
	}
	vSplit := ui.SplitVerticalPercent(
		c.Key("term-svc-drawer-split"),
		&drawerPct,
		renderTopWorkspace,
		func() { m.renderTerminalServiceDrawer(c, p) },
	).SplitSecond().SplitLimits(ui.SplitLimits{
		FirstMin:  180,
		SecondMin: 130,
	}).SplitReset(34).Grow(1).MinHeight(0).FillWidth()
	if vSplit.Changed() || drawerPct != cfg.Terminal.ServiceDrawerPercent {
		pct := drawerPct
		m.updateCfg(func(ac *appcfg.Config) {
			ac.Terminal.ServiceDrawerPercent = pct
		})
		if vSplit.Changed() {
			m.saveConfigAsync()
		}
	}
}

func (m *Module) renderTerminalSearchBar(c *ui.Context, p uikit.Palette, sess *terminalSession, ap *terminalPane) {
	ui.Row(c.Key("term-search-bar-"+sess.ID)).Height(36).Shrink(0).Padding(0, 12).Gap(8).
		Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, uikit.IconSearch).Size(13, 13).TextColor(p.Accent).Shrink(0)

		prev := sess.SearchQuery
		inp := ui.TextInputBase(c.Key("term-find-inp-"+sess.ID), &sess.SearchQuery).
			Bind(&sess.SearchInput).Grow(1).MaxWidth(340).FontSize(12).TextColor(p.Text).
			Placeholder(i18n.T("t_terminal_search_placeholder")).Label(i18n.T("t_terminal_search_label"))
		if sess.SearchQuery != prev && ap != nil && ap.Term != nil {
			ap.Term.Search(sess.SearchQuery)
		}
		if inp.Shortcut(0, ui.KeyEnter) && ap != nil && ap.Term != nil {
			ap.Term.SearchNext()
		}
		if inp.Shortcut(ui.Shift, ui.KeyEnter) && ap != nil && ap.Term != nil {
			ap.Term.SearchPrevious()
		}
		if inp.Shortcut(0, ui.KeyEscape) {
			sess.SearchOpen = false
			if ap != nil && ap.Term != nil {
				ap.Term.EndSearch()
				ap.ViewHandle.Focus()
			}
		}

		if ap != nil && sess.SearchQuery != "" {
			st := ap.SearchStatus
			txt := i18n.T("t_terminal_search_no_match")
			if st.Total > 0 {
				txt = fmt.Sprintf("%d / %d", st.Selected, st.Total)
			} else if st.Searching {
				txt = i18n.T("t_terminal_search_searching")
			}
			ui.Text(c, txt).FontSize(11).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
		}

		if uikit.RenderPillButton(c, p, "tfind-prev", nil, i18n.T("t_terminal_search_prev"), false) && ap != nil && ap.Term != nil {
			ap.Term.SearchPrevious()
		}
		if uikit.RenderPillButton(c, p, "tfind-next", nil, i18n.T("t_terminal_search_next"), false) && ap != nil && ap.Term != nil {
			ap.Term.SearchNext()
		}
		ui.Spacer(c)
		if m.renderCompactIconBtn(c, p, "tfind-close", uikit.IconClose, i18n.T("t_terminal_search_close_tip"), false) {
			sess.SearchOpen = false
			if ap != nil && ap.Term != nil {
				ap.Term.EndSearch()
				ap.ViewHandle.Focus()
			}
		}
	})
}

func (m *Module) renderTerminalSplitNode(c *ui.Context, p uikit.Palette, sess *terminalSession, node *termkit.SplitNode) {
	if node == nil {
		return
	}
	if node.IsLeaf() {
		pane := sess.Panes[node.PaneID]
		if pane == nil {
			return
		}
		m.renderTerminalPaneView(c, p, sess, pane, sess.paneCount() > 1)
		return
	}

	if node.Ratio < 15 || node.Ratio > 85 {
		node.Ratio = 50
	}
	key := fmt.Sprintf("tsplit-%s-%p", sess.ID, node)
	firstFn := func() { m.renderTerminalSplitNode(c, p, sess, node.First) }
	secondFn := func() { m.renderTerminalSplitNode(c, p, sess, node.Second) }

	if node.Axis == termkit.SplitHorizontal {
		ui.SplitPercent(c.Key(key), &node.Ratio, firstFn, secondFn).
			SplitLimits(ui.SplitLimits{FirstMin: 180, SecondMin: 180}).
			SplitReset(50).Fill()
	} else {
		ui.SplitVerticalPercent(c.Key(key), &node.Ratio, firstFn, secondFn).
			SplitLimits(ui.SplitLimits{FirstMin: 110, SecondMin: 110}).
			SplitReset(50).Fill()
	}
}

func (m *Module) renderTerminalPaneView(c *ui.Context, p uikit.Palette, sess *terminalSession, pane *terminalPane, multiPane bool) {
	isActive := sess.ActivePaneID == pane.ID
	borderCol := ui.Transparent
	if multiPane {
		if isActive {
			borderCol = p.AccentBorder
		} else {
			borderCol = p.Divider
		}
	}

	box := ui.Column(c.Key("tpane-" + pane.ID)).Fill().Clip()
	if multiPane {
		box.Border(1, borderCol)
	}
	if box.Pressed() && !isActive {
		sess.ActivePaneID = pane.ID
	}

	box.Children(func() {
		if multiPane {
			hdrBg := p.SurfaceSub
			if isActive {
				hdrBg = p.CardSelected
			}
			ui.Row(c).Unselectable().Height(26).Shrink(0).Padding(0, 8).Gap(6).
				Background(hdrBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
				dotCol := p.TextMuted
				if pane.Running && !pane.Exited {
					dotCol = p.Success
				}
				if isActive {
					dotCol = p.Accent
				}
				ui.Box(c).Size(6, 6).Radius(99).Background(dotCol).Shrink(0)
				ui.Text(c, pane.displayTitle()).FontSize(11).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
				if dir := shortenTerminalDir(pane); dir != "" {
					ui.Text(c, "·").FontSize(10.5).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, dir).FontSize(10.5).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).TextColor(p.TextMuted).Grow(1).SingleLine()
				} else {
					ui.Spacer(c)
				}

				if m.renderMiniPaneBtn(c, p, "pwt-"+pane.ID, uikit.IconExternalLink, i18n.T("t_terminal_pane_open_ext_wt_tip")) {
					_ = m.OpenPaneInExternalWT(sess, pane, "")
				}
				if m.renderMiniPaneBtn(c, p, "pcls-"+pane.ID, uikit.IconClose, i18n.T("t_terminal_pane_close_tip")) {
					m.CloseNativeTerminalPane(sess.ID, pane.ID)
				}
			})
		}

		if pane.Exited {
			ui.Row(c).Unselectable().Height(30).Shrink(0).Padding(0, 10).Gap(8).
				Background(p.WarningSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Warning.Alpha(0.3)).AlignItems(ui.Center).Children(func() {
				msg := i18n.Tf("t_terminal_pane_exited_with_code", i18n.Args{"code": pane.ExitCode})
				if pane.ErrorMsg != "" {
					msg = i18n.Tf("t_terminal_pane_start_failed", i18n.Args{"err": pane.ErrorMsg})
				}
				ui.Text(c, msg).FontSize(11.5).FontWeight(p.FW(500)).TextColor(p.Warning).Grow(1).SingleLine()
				if !sess.IsService {
					if uikit.RenderPillButton(c, p, "parc-exit-"+pane.ID, uikit.IconArchive, i18n.T("t_termcmd_action_archive_short"), false) {
						m.ArchiveTerminalSession(sess.ID)
					}
				}
				if uikit.RenderPillButton(c, p, "prestart-"+pane.ID, uikit.IconRefresh, i18n.T("t_terminal_action_restart"), false) {
					if err := m.RestartTerminalPane(sess.ID, pane.ID); err != nil {
						m.toast(i18n.T("t_terminal_toast_restart_failed_short"), i18n.FormatError(err), "error")
					}
				}
				if uikit.RenderPillButton(c, p, "pclose-exit-"+pane.ID, uikit.IconClose, i18n.T("t_terminal_action_close"), false) {
					m.CloseNativeTerminalPane(sess.ID, pane.ID)
				}
			})
		}

		if pane.Term != nil {
			tv := terminal.View(c.Key("tview-"+pane.ID), pane.Term).Bind(&pane.ViewHandle).Direction(ui.LeftToRight).Grow(1).MinHeight(0).FillWidth()
			if tv.Focused() {
				m.ws.ActiveSessionID = sess.ID
				sess.ActivePaneID = pane.ID
				m.MarkSessionSeen(sess)
			}
			return
		}

		m.renderDemoTerminalCanvas(c, p, pane)
	})
}

func (m *Module) renderDemoTerminalCanvas(c *ui.Context, p uikit.Palette, pane *terminalPane) {
	lightTh, darkTh := m.resolveTerminalThemes()
	th := lightTh
	if p.Dark {
		th = darkTh
	}
	fontSize := m.cfg().Terminal.FontSize
	if fontSize < 10 || fontSize > 24 {
		fontSize = 13.5
	}
	ui.Column(c).Selectable().Direction(ui.LeftToRight).Grow(1).MinHeight(0).FillWidth().Padding(14, 16).Gap(6).
		Background(th.Background).Children(func() {
		for i, line := range pane.DemoLines {
			fg := th.Foreground
			if i == 0 {
				fg = p.Accent
			} else if strings.HasPrefix(line, "$ ") || strings.HasPrefix(line, "PS ") {
				fg = p.Success
			} else if strings.Contains(line, "[Ready]") {
				fg = p.Warning
			}
			ui.Text(c, line).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).FontSize(fontSize).TextColor(fg)
		}
		if pane.ErrorMsg != "" {
			ui.Text(c, i18n.Tf("t_terminal_demo_error_line", i18n.Args{"err": pane.ErrorMsg})).Font(p.Mono()).FontWeight(p.MonoWeight()).Direction(ui.LeftToRight).FontSize(12).TextColor(p.Danger)
		}
	})
}

func (m *Module) renderTerminalEmptyState(c *ui.Context, p uikit.Palette) {
	cfg := m.cfg()
	ui.Column(c).Fill().Background(p.Canvas).Children(func() {
		ui.Row(c).Unselectable().Height(38).Shrink(0).Padding(0, 12).Gap(6).
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			if cfg.Terminal.SidebarCollapsed {
				if m.renderCompactIconBtn(c, p, "empty-expand-side", uikit.IconSidebar, i18n.T("t_terminal_action_expand_sidebar_tip"), false) {
					m.updateCfg(func(ac *appcfg.Config) {
						ac.Terminal.SidebarCollapsed = false
					})
					m.saveConfigAsync()
				}
			}
			if m.renderCompactIconBtn(c, p, "empty-focus-mode", uikit.IconFocus, i18n.T("t_terminal_action_toggle_focus_tip"), m.ws.InFocusMode) {
				m.ToggleTerminalFocusMode()
			}
			ui.Text(c, i18n.T("t_terminal_empty_header")).FontSize(12.5).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Spacer(c)
			if uikit.RenderPillButton(c, p, "empty-svc-drawer", uikit.IconBottomPanel, i18n.T("t_termcmd_action_svc_drawer"), m.ws.ServiceDrawerOpen) {
				m.ToggleServiceDrawer()
			}
			if uikit.RenderPillButton(c, p, "empty-open-appearance", uikit.IconPalette, i18n.T("t_terminal_empty_appearance_btn"), m.ws.Appearance.Open) {
				m.OpenTerminalAppearanceDrawer(0)
			}
			if uikit.RenderPillButton(c, p, "empty-open-wt", uikit.IconExternalLink, i18n.T("t_terminal_empty_open_ext_wt_btn"), false) {
				if err := m.launchExternalTerminal(host.TerminalLaunchRequest{ForceExternal: true}); err != nil {
					m.toast(i18n.T("t_terminal_toast_open_wt_failed"), i18n.FormatError(err), "error")
				}
			}
		})

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(28, 28).Gap(18).AlignItems(ui.Center).Children(func() {
				ui.Column(c).MaxWidth(700).FillWidth().Gap(16).Children(func() {
					ui.Column(c).Padding(18, 20).Radius(12).Gap(8).
						Background(p.Card).Border(1, p.Border).Shadow(0, 2, 10, 0, p.ShadowCard).Children(func() {
						ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(36, 36).Radius(9).Background(p.AccentSoft).Border(1, p.AccentBorder).Center().Children(func() {
								ui.Icon(c, uikit.IconTerminal).Size(18, 18).TextColor(p.Accent)
							})
							ui.Column(c).Grow(1).Gap(2).Children(func() {
								ui.Text(c, i18n.T("t_terminal_empty_hero_title")).FontSize(15).FontWeight(p.FW(700)).TextColor(p.Text)
								ui.Text(c, i18n.T("t_terminal_empty_hero_desc")).FontSize(12).TextColor(p.TextSecondary)
							})
						})

						ui.Row(c).Gap(8).Padding(4, 0, 0, 0).Wrap().Children(func() {
							if uikit.RenderPrimaryAction(c, p, "empty-new-task", uikit.IconBolt, i18n.T("t_termcmd_action_quick_launch_task")) {
								m.OpenNewTaskModal(m.activeTerminalProjectID(), false)
							}
							if uikit.RenderPillButton(c, p, "empty-batch-task", uikit.IconLayers, i18n.T("t_termcmd_action_batch_split"), false) {
								m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
							}
							if uikit.RenderPillButton(c, p, "empty-new-proj", uikit.IconFolderPlus, i18n.T("t_termcmd_action_new_proj_group"), false) {
								m.OpenProjectModal("")
							}
							if uikit.RenderPillButton(c, p, "empty-ext-wt", uikit.IconExternalLink, i18n.T("t_terminal_empty_ext_wt_btn"), false) {
								_ = m.launchExternalTerminal(host.TerminalLaunchRequest{ForceExternal: true})
							}
						})
					})

					ui.Column(c).Gap(8).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, i18n.T("t_terminal_empty_profiles_heading")).FontSize(12).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
							if uikit.RenderPillButton(c, p, "empty-rescan-wt", uikit.IconRefresh, i18n.T("t_terminal_action_resync"), false) {
								m.refreshTerminalProfiles()
							}
						})

						ui.Row(c).Gap(8).Wrap().Children(func() {
							for _, prof := range m.ws.Profiles {
								pr := prof
								btn := ui.ButtonBase(c.Key("quick-prof-"+pr.ID)).Width(216).Padding(10, 12).Radius(9).
									Justify(ui.Start).AlignItems(ui.Center).Gap(9).Cursor(ui.CursorPointer).Label(pr.Name)
								if btn.Hovered() {
									btn.Background(p.CardHover).Border(1, p.AccentBorder).Shadow(0, 2, 8, 0, p.ShadowHover)
								} else {
									btn.Background(p.Card).Border(1, p.Border)
								}
								btn.Children(func() {
									uikit.RenderOSIcon(c, p, firstNonEmpty(pr.OSFamily, "windows11"), 16, p.Accent)
									ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
											ui.Text(c, pr.Name).FontSize(12.5).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
											if pr.IsDefault {
												uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_terminal_badge_default"))
											}
										})
										srcTag := i18n.T("t_terminal_profile_source_builtin")
										switch pr.Source {
										case "wt":
											srcTag = "Windows Terminal"
										case "wsl":
											srcTag = i18n.T("t_terminal_profile_source_wsl")
										}
										ui.Text(c, srcTag).FontSize(10.5).TextColor(p.TextMuted).SingleLine()
									})
								})
								if btn.Clicked() {
									if _, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{ProfileID: pr.ID}); err != nil {
										m.toast(i18n.T("t_terminal_toast_start_failed"), i18n.FormatError(err), "error")
									}
								}
							}
						})
					})

					ui.Row(c).Padding(10, 14).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Gap(12).Wrap().Children(func() {
						ui.Text(c, i18n.T("t_termcmd_shortcut_next_attn")).FontSize(11).TextColor(p.TextSecondary)
						ui.Text(c, i18n.T("t_termcmd_shortcut_grid")).FontSize(11).TextColor(p.TextSecondary)
						ui.Text(c, i18n.T("t_termcmd_shortcut_svc_drawer")).FontSize(11).TextColor(p.TextSecondary)
						ui.Text(c, i18n.T("t_termcmd_shortcut_batch")).FontSize(11).TextColor(p.TextSecondary)
						ui.Text(c, i18n.T("t_terminal_shortcut_split_h")).FontSize(11).TextColor(p.TextSecondary)
						ui.Text(c, i18n.T("t_terminal_shortcut_find")).FontSize(11).TextColor(p.TextSecondary)
					})
				})
			})
		})
	})
}

func (m *Module) buildProfileLaunchMenu(menu *ui.Menu, split bool, axis termkit.SplitAxis) {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	if !split {
		if menu.Item(i18n.T("t_termcmd_menu_quick_agent_task")).Chosen() {
			m.OpenNewTaskModal(m.activeTerminalProjectID(), false)
		}
		if menu.Item(i18n.T("t_termcmd_action_batch_split_ellipsis")).Shortcut(ui.Ctrl|ui.Shift, ui.KeyB).Chosen() {
			m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
		}
		menu.Separator()
	}
	for _, prof := range m.ws.Profiles {
		pr := prof
		label := pr.Name
		if pr.IsDefault {
			label = i18n.Tf("t_terminal_menu_profile_default_suffix", i18n.Args{"name": pr.Name})
		}
		if menu.Item(label).ID("prof-" + pr.ID).Chosen() {
			var err error
			if split {
				err = m.SplitActiveTerminalPane(axis, pr.ID)
			} else {
				_, err = m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{ProfileID: pr.ID})
			}
			if err != nil {
				m.toast(i18n.T("t_terminal_toast_start_failed"), i18n.FormatError(err), "error")
			}
		}
	}
	if !split {
		menu.Separator()
		if menu.Item(i18n.T("t_terminal_menu_open_ext_wt")).Chosen() {
			if err := m.launchExternalTerminal(host.TerminalLaunchRequest{ForceExternal: true}); err != nil {
				m.toast(i18n.T("t_terminal_toast_launch_ext_wt_failed"), i18n.FormatError(err), "error")
			}
		}
		if menu.Item(i18n.T("t_terminal_menu_resync_wt")).Chosen() {
			m.refreshTerminalProfiles()
			m.toast(i18n.T("t_terminal_toast_resynced"), i18n.Tn("t_terminal_toast_profiles_found_short", len(m.ws.Profiles), nil), "info")
		}
	}
}

func renderGentleAlertTag(c *ui.Context, p uikit.Palette) {
	ui.Row(c).Height(18).Padding(0, 6).Gap(3).Radius(99).
		Background(p.WarningSoft.Alpha(0.78)).Border(1, p.Warning.Alpha(0.38)).
		AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, uikit.IconBell).Size(9.5, 9.5).TextColor(p.Warning).Shrink(0)
		ui.Text(c, i18n.T("t_term_alert_badge_short")).FontSize(p.FS(9.5)).FontWeight(p.FW(600)).TextColor(p.Warning).SingleLine()
	})
}

func (m *Module) renderCompactIconBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, tip string, active bool) bool {
	btn := ui.ButtonBase(c.Key("cib-"+key)).Size(26, 26).Radius(6).Center().
		Cursor(ui.CursorPointer).Label(tip)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.SurfaceSub)
	}
	col := p.TextSecondary
	if active {
		col = p.Accent
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(13.5, 13.5).TextColor(col)
	})
	return btn.Clicked()
}

func (m *Module) renderMiniPaneBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, tip string) bool {
	btn := ui.ButtonBase(c.Key("mpb-"+key)).Size(20, 20).Radius(5).Center().
		Cursor(ui.CursorPointer).Label(tip)
	if btn.Hovered() {
		btn.Background(p.SurfaceSub)
	}
	btn.Children(func() {
		ui.Icon(c, icon).Size(11, 11).TextColor(p.TextMuted)
	})
	return btn.Clicked()
}

func shortenTerminalDir(pane *terminalPane) string {
	if pane == nil {
		return ""
	}
	dir := strings.TrimSpace(pane.currentDir())
	if dir == "" || dir == "~" {
		return dir
	}
	trimmed := strings.TrimRight(dir, `/\`)
	if trimmed == "" {
		return dir
	}
	if idx := strings.LastIndexAny(trimmed, `/\`); idx >= 0 && idx+1 < len(trimmed) {
		return trimmed[idx+1:]
	}
	return filepath.Base(trimmed)
}
