package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/terminal/kit"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderTerminalModule 渲染原生 GPU 终端（默认展开纯终端会话侧栏，可选收起为顶部标签页或开启项目分组）
func (m *Module) renderTerminalModule(p uikit.Palette) {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}

	ui.DynamicOn(func() bool {
		m.sidebarRev.Track()
		m.mainRev.Track()
		return m.cfg().Terminal.ShowSidebar
	}, func(showSidebar bool) {
		if !showSidebar {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
				m.renderTerminalMainArea(p)
			})
			return
		}

		cfg := m.cfg()
		sideW := cfg.Terminal.SidebarWidth
		if sideW < 210 || sideW > 400 {
			sideW = 268
		}
		sideWSig := uikit.BindFloat32(&sideW, func(w float32) {
			m.updateCfg(func(ac *appcfg.Config) {
				ac.Terminal.SidebarWidth = w
			})
			m.saveConfigAsync()
		})
		ui.Split(sideWSig,
			func() { m.renderTerminalVerticalSidebar(p) },
			func() { m.renderTerminalMainArea(p) },
		).Limits(ui.SplitLimits{
			FirstMin:  210,
			FirstMax:  400,
			SecondMin: 360,
		}).Reset(268).Key("term-ws-split").Style(style.Grow(1), style.MinHeight(0))
	})
}

func (m *Module) searchFilterSignal() *ui.Signal[string] {
	if m.ws.searchFilterSig == nil {
		m.ws.searchFilterSig = ui.NewSignal(m.ws.SearchFilter)
	}
	return m.ws.searchFilterSig
}

// renderTerminalVerticalSidebar 渲染终端会话垂直侧栏：默认纯会话列表+搜索+归档，可选开启项目分组视图
func (m *Module) renderTerminalVerticalSidebar(p uikit.Palette) {
	filterSig := m.searchFilterSignal()
	if filterSig.Peek() != m.ws.SearchFilter {
		filterSig.Set(m.ws.SearchFilter)
	}

	ui.Column().Unselectable().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Rail)).Children(func() {
		ui.Row().Style(style.Height(38), style.NoShrink(true), style.Padding(0, 8, 0, 10), style.Gap(4), style.Align(style.Center)).Children(func() {
			ui.Text(i18n.T("t_terminal_sidebar_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
			ui.Show(func() bool {
				m.sidebarRev.Track()
				return len(m.ws.Sessions) > 0
			}, func() {
				renderBadgeReactive(p, p.SurfaceSub, p.TextSecondary, func() string {
					m.sidebarRev.Track()
					return fmt.Sprintf("%d/%d", m.activeTerminalCount(), len(m.ws.Sessions))
				})
			})
			ui.Spacer()

			newBtn := ui.ButtonBase().Key("cib-term-new-def").Style(
				uikit.SizeAttr(26, 26), style.Radius(6), style.Align(style.Center), style.Justify(style.Center),
				style.Cursor(style.CursorPointer), style.Hover(style.Background(p.SurfaceSub)),
			).Label(i18n.T("t_terminal_action_new_default_tip"))
			newBtn.Children(func() {
				ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(p.TextSecondary))
			})
			newBtn.OnFileDrop(func(files []string) {
				m.openTerminalForDroppedFiles(files)
				m.bumpSessionsAndChrome()
			})
			newBtn.OnClick(func() {
				m.openDefaultTerminalSession()
			})

			ui.Show(func() bool {
				m.sidebarRev.Track()
				return m.cfg().Terminal.SidebarShowGroups
			}, func() {
				m.renderCompactIconBtn(p, "term-new-proj", uikit.IconFolderPlus, i18n.T("t_termcmd_action_new_proj_group"), false, func() {
					m.OpenProjectModal("")
					m.bumpModal()
				})
			})

			profBtn := ui.ButtonBase().Key("term-new-menu").Style(
				uikit.SizeAttr(24, 24), style.Radius(6), style.Align(style.Center), style.Justify(style.Center),
				style.Cursor(style.CursorPointer), style.Hover(style.Background(p.SurfaceSub)),
			).Label(i18n.T("t_terminal_action_pick_profile_tip"))
			profBtn.Children(func() {
				ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.TextSecondary))
			})
			profBtn.Menu(func(menu *ui.Menu) {
				m.buildProfileLaunchMenu(menu, p, false, 0)
			})

			m.renderCompactIconBtn(p, "term-collapse-side", uikit.IconSidebar, i18n.T("t_terminal_action_collapse_sidebar_tip"), false, func() {
				m.updateCfg(func(ac *appcfg.Config) {
					ac.Terminal.ShowSidebar = false
					ac.Terminal.SidebarCollapsed = true
					ac.Terminal.SidebarPrefSet = true
				})
				m.saveConfigAsync()
				m.bumpSidebar()
				m.bumpMain()
			})
		})

		ui.Show(func() bool {
			m.sidebarRev.Track()
			return m.AttentionTerminalCount() > 0
		}, func() {
			ui.Row().Style(style.Padding(7, 8, 0, 8), style.NoShrink(true)).Children(func() {
				banner := ui.ButtonBase().Key("term-radar-jump").Style(
					style.Width(style.Fill), style.Height(30), style.Padding(0, 9), style.Radius(8),
					style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.45)),
					style.Justify(style.Start), style.Align(style.Center), style.Gap(7), style.Cursor(style.CursorPointer),
					style.Hover(style.Background(p.Warning.Alpha(0.22))),
				).Label(i18n.T("t_termcmd_radar_banner_label"))
				banner.Children(func() {
					ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Warning), style.NoShrink(true))
					ui.Text(func() string {
						m.sidebarRev.Track()
						return i18n.Tf("t_termcmd_radar_banner_count", i18n.Args{"count": m.AttentionTerminalCount()})
					}).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Warning), style.Grow(1), style.SingleLine(true))
					ui.Box().Style(style.Padding(1, 5), style.Radius(5), style.Background(p.Card.Alpha(0.75)), style.NoShrink(true)).Children(func() {
						ui.Text("Alt+N").Style(style.FontSize(p.FS(9.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.Warning), style.SingleLine(true))
					})
				})
				banner.OnClick(uikit.BatchAction(func() {
					m.JumpToNextAttentionTerminal()
				}, &m.sidebarRev, &m.mainRev))
			})
		})

		ui.Row().Style(style.Padding(7, 8, 6, 8), style.Gap(5), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(28), style.Padding(0, 8), style.Gap(6), style.Radius(7), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
				ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), style.TextColor(p.TextMuted), style.NoShrink(true))

				firstFilter := true
				ui.Watch(filterSig.Get, func(v, _ string) {
					if firstFilter {
						firstFilter = false
						return
					}
					if m.ws.SearchFilter != v {
						m.ws.SearchFilter = v
						m.bumpSidebar()
					}
				})

				ui.TextInputBase(filterSig).
					Placeholder(func() string {
						m.sidebarRev.Track()
						if m.cfg().Terminal.SidebarShowGroups {
							return i18n.T("t_termcmd_sidebar_filter_placeholder")
						}
						return i18n.T("t_terminal_sidebar_filter_placeholder")
					}).
					Key("term-side-filter").
					Label(i18n.T("t_terminal_sidebar_filter_label")).
					Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(11.5)), style.TextColor(p.Text))

				ui.Show(func() bool { return filterSig.Get() != "" }, func() {
					clr := ui.ButtonBase().Key("term-side-filter-clr").Style(
						uikit.SizeAttr(16, 16), style.Radius(99), style.Align(style.Center), style.Justify(style.Center),
						style.Cursor(style.CursorPointer), style.Hover(style.Background(p.SurfaceSub)),
					).Label(i18n.T("t_terminal_action_clear_filter"))
					clr.Children(func() {
						ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), style.TextColor(p.TextMuted))
					})
					clr.OnClick(func() {
						m.ws.SearchFilter = ""
						filterSig.Set("")
						m.bumpSidebar()
					})
				})
			})

			ui.DynamicOn(func() bool {
				m.sidebarRev.Track()
				return m.cfg().Terminal.SidebarShowGroups
			}, func(showGroups bool) {
				bg, fg := p.SurfaceSub.Alpha(0.75), p.TextSecondary
				if showGroups {
					bg, fg = p.AccentSoft, p.Accent
				}
				grpBtn := ui.ButtonBase().Key("term-toggle-groups").Style(
					style.Height(28), style.Padding(0, 7), style.Radius(7),
					style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
					style.Background(bg),
					style.Hover(style.Background(p.CardHover)),
				).Label(i18n.T("t_terminal_sidebar_groups_tip"))
				grpBtn.Children(func() {
					ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(11, 11), style.TextColor(fg), style.NoShrink(true))
					ui.Text(i18n.T("t_terminal_sidebar_groups_short")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(fg), style.SingleLine(true))
				})
				grpBtn.OnClick(func() {
					m.updateCfg(func(ac *appcfg.Config) {
						ac.Terminal.SidebarShowGroups = !ac.Terminal.SidebarShowGroups
					})
					m.saveConfigAsync()
					m.bumpSidebar()
					m.bumpMain()
				})
			})
		})

		type sidebarListKey struct {
			listHash         uint64
			svcHash          uint64
			query            string
			activeID         string
			renamingID       string
			sessCount        int
			wsCount          int
			arcCount         int
			arcRev           uint64
			archivesExpanded bool
			gridMode         bool
			svcDrawerOpen    bool
			activeSvcID      string
			showGroups       bool
		}
		ui.ScrollView().Key("term-side-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.DynamicOn(func() sidebarListKey {
				m.sidebarRev.Track()
				m.cmdRev.Track()
				uikit.TrackQuery()
				showGroups := m.cfg().Terminal.SidebarShowGroups
				renaming := m.ws.RenamingSessionID
				if renaming == "" {
					m.ws.renameSelectedForID = ""
				}
				svcH := uint64(0)
				if showGroups && renaming == "" {
					svcH = m.serviceSessionsStateHash()
				}
				wsCount := 0
				if showGroups {
					wsCount = len(m.ws.Workspaces)
				}
				return sidebarListKey{
					listHash:         m.terminalSidebarListHash(renaming != "", showGroups),
					svcHash:          svcH,
					query:            m.effectiveTerminalSearchQuery(),
					activeID:         m.ws.ActiveSessionID,
					renamingID:       renaming,
					sessCount:        len(m.ws.Sessions),
					wsCount:          wsCount,
					arcCount:         len(m.ws.Archives),
					arcRev:           m.ws.archivesRev,
					archivesExpanded: m.ws.ArchivesExpanded,
					gridMode:         m.ws.GridMode,
					svcDrawerOpen:    m.ws.ServiceDrawerOpen,
					activeSvcID:      m.ws.ActiveServiceSessID,
					showGroups:       showGroups,
				}
			}, func(k sidebarListKey) {
				q := m.effectiveTerminalSearchQuery()
				filteredSess := m.filteredTerminalSessions()
				filteredArcs := m.filteredArchivedConversations(q)

				ui.Column().Style(style.Width(style.Fill), style.Padding(2, 8, 10, 8), style.Gap(8)).Children(func() {
					renderedAny := false

					if k.showGroups {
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
							m.renderTerminalProjectGroup(p, proj, projSess, q)
						}

						if len(ungrouped) > 0 {
							renderedAny = true
							ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
								if len(m.ws.Workspaces) > 0 {
									ui.Row().Style(style.Padding(2, 4), style.Gap(6), style.Align(style.Center)).Children(func() {
										ui.Text(i18n.T("t_termcmd_sidebar_ungrouped")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))
										ui.Textf("%d", len(ungrouped)).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
									})
								}
								for _, sess := range ungrouped {
									m.renderTerminalSessionCard(p, sess)
								}
							})
						}
					} else if len(filteredSess) > 0 {
						renderedAny = true
						ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
							for _, sess := range filteredSess {
								m.renderTerminalSessionCard(p, sess)
							}
						})
					}

					if !renderedAny && len(filteredArcs) == 0 {
						ui.Column().Style(style.Width(style.Fill), style.Padding(20, 12), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(24, 24), style.TextColor(p.TextMuted))
							emptyTitle := i18n.T("t_terminal_sidebar_empty_title")
							if q != "" {
								emptyTitle = i18n.T("t_terminal_sidebar_empty_filtered")
							}
							ui.Text(emptyTitle).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
							if k.showGroups {
								ui.Text(i18n.T("t_termcmd_sidebar_empty_hint")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
								if q == "" {
									uikit.RenderPillButton(p, "side-empty-new-proj", uikit.IconFolderPlus, i18n.T("t_termcmd_action_new_proj_group"), false, func() {
										m.OpenProjectModal("")
										m.bumpModal()
									})
								}
							} else {
								ui.Text(i18n.T("t_terminal_sidebar_empty_hint")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
								if q == "" {
									uikit.RenderPillButton(p, "side-empty-new-term", uikit.IconPlus, i18n.T("t_terminal_tab_new_short"), false, func() {
										m.openDefaultTerminalSession()
									})
								}
							}
						})
					}

					if len(m.ws.Archives) > 0 {
						m.renderTerminalArchiveSidebarSection(p, filteredArcs, q != "")
					}
				})
			})
		})

		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
		ui.Row().Style(style.Height(32), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Text(func() string {
				m.sidebarRev.Track()
				wtCount := 0
				for _, prof := range m.ws.Profiles {
					if prof.Source == "wt" {
						wtCount++
					}
				}
				if wtCount > 0 {
					return i18n.Tn("t_terminal_sidebar_wt_synced_count", len(m.ws.Profiles), nil)
				}
				return i18n.Tn("t_terminal_sidebar_profiles_count", len(m.ws.Profiles), nil)
			}).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))

			ui.Show(func() bool {
				m.sidebarRev.Track()
				return m.exitedTerminalCount() > 0
			}, func() {
				clrBtn := ui.ButtonBase().Key("term-clean-exited").Style(
					style.Height(22), style.Padding(0, 6), style.Radius(5), style.Align(style.Center),
					style.Cursor(style.CursorPointer), style.Hover(style.Background(p.SurfaceSub)),
				).Label(i18n.T("t_terminal_action_clean_exited_tip"))
				clrBtn.Children(func() {
					ui.Text(func() string {
						m.sidebarRev.Track()
						return i18n.Tf("t_terminal_action_clean_exited_count", i18n.Args{"count": m.exitedTerminalCount()})
					}).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
				clrBtn.OnClick(func() {
					m.closeExitedTerminalSessions()
					m.bumpSessionsAndChrome()
				})
			})

			m.renderCompactIconBtn(p, "term-sync-wt", uikit.IconRefresh, i18n.T("t_terminal_action_reload_wt_tip"), false, func() {
				m.refreshTerminalProfiles()
				m.bumpSidebar()
				m.bumpMain()
				m.toast(
					i18n.T("t_terminal_toast_profiles_refreshed"),
					i18n.Tn("t_terminal_toast_profiles_found", len(m.ws.Profiles), nil),
					"success",
				)
			})
		})
	})
}

func (m *Module) openTerminalForDroppedFiles(files []string) {
	if len(files) == 0 {
		return
	}
	target := strings.TrimSpace(files[0])
	if target == "" {
		return
	}
	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		target = filepath.Dir(target)
	}
	if _, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{WorkDir: target}); err != nil {
		m.toast(i18n.T("t_terminal_toast_start_failed"), i18n.FormatError(err), "error")
	}
}

func (m *Module) renderTerminalProjectGroup(p uikit.Palette, proj termkit.ProjectWorkspace, sessions []*terminalSession, q string) {
	runSvc, totalSvc := m.projectServiceStats(proj)
	attnInProj := 0
	for _, s := range sessions {
		if m.hasVisibleTerminalAlert(s) {
			attnInProj++
		}
	}

	ui.Column().Key("tproj-"+proj.ID).Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
		hdr := ui.Row().Key("tproj-hdr-"+proj.ID).Style(
			style.Width(style.Fill), style.Height(28), style.Padding(0, 4), style.Gap(4), style.Radius(6), style.Align(style.Center),
			style.Hover(style.Background(p.SurfaceSub.Alpha(0.7))),
		)
		hdr.Children(func() {
			chevIcon := uikit.IconChevronDown
			if proj.Collapsed {
				chevIcon = uikit.IconChevronRight
			}
			tog := ui.ButtonBase().Key("tproj-tog-"+proj.ID).Style(style.Grow(1), style.MinWidth(0), style.Height(24), style.Padding(0, 2), style.Radius(5), style.Justify(style.Start), style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer)).Label(proj.Name)
			tog.Children(func() {
				ui.Icon(chevIcon).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(12, 12), style.TextColor(p.Accent), style.NoShrink(true))
				ui.Text(proj.Name).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
				if attnInProj > 0 {
					ui.Box().Style(uikit.SizeAttr(6.5, 6.5), style.Radius(99), style.Background(p.Warning), style.NoShrink(true))
				}
				if len(sessions) > 0 {
					ui.Textf("%d", len(sessions)).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
				}
			})
			tog.OnClick(uikit.Action(func() {
				m.ToggleProjectCollapsed(proj.ID)
			}))

			m.renderMiniPaneBtn(p, "padd-"+proj.ID, uikit.IconPlus, i18n.T("t_termcmd_action_new_task_in_proj_tip"), func() {
				m.OpenNewTaskModal(proj.ID, false)
			})
			m.renderMiniPaneBtn(p, "pvsc-"+proj.ID, uikit.IconCode, i18n.T("t_termcmd_action_open_vscode_proj_tip"), func() {
				_ = m.OpenProjectInVSCode(proj)
			})
			moreBtn := ui.ButtonBase().Key("pmore-"+proj.ID).Style(
				uikit.SizeAttr(20, 20), style.Radius(5), style.Align(style.Center), style.Justify(style.Center),
				style.Cursor(style.CursorPointer), style.Hover(style.Background(p.SurfaceSub)),
			).Label(i18n.T("t_termcmd_proj_actions_label"))
			moreBtn.Children(func() {
				ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.TextMuted))
			})
			moreBtn.Menu(func(menu *ui.Menu) {
				menu.Item(i18n.T("t_termcmd_proj_menu_new_task")).Icon(uikit.MenuIconForSVG(uikit.IconBolt)).IconColor(p.Accent).OnClick(uikit.Action(func() {
					m.OpenNewTaskModal(proj.ID, false)
				}))
				menu.Item(i18n.T("t_termcmd_proj_menu_batch")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).OnClick(uikit.Action(func() {
					m.OpenNewTaskModal(proj.ID, true)
				}))
				menu.Item(i18n.T("t_termcmd_proj_menu_open_vscode")).Icon(uikit.MenuIconForTool("vscode")).OnClick(uikit.Action(func() {
					_ = m.OpenProjectInVSCode(proj)
				}))
				menu.Separator()
				menu.Item(i18n.T("t_termcmd_proj_menu_add_svc")).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(uikit.Action(func() {
					m.OpenServiceModal(proj.ID, "")
				}))
				if totalSvc > 0 {
					menu.Item(i18n.T("t_termcmd_proj_menu_start_all_svc")).Icon(uikit.MenuIconForSVG(uikit.IconPlay)).IconColor(p.Success).OnClick(uikit.Action(func() {
						m.StartAllProjectServices(proj.ID)
					}))
					if runSvc > 0 {
						menu.Item(i18n.T("t_termcmd_proj_menu_stop_all_svc")).Icon(uikit.MenuIconForSVG(uikit.IconStop)).Danger().OnClick(uikit.Action(func() {
							m.StopAllProjectServices(proj.ID)
						}))
					}
				}
				menu.Separator()
				menu.Item(i18n.T("t_termcmd_proj_menu_edit")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
					m.OpenProjectModal(proj.ID)
				}))
				menu.Item(i18n.T("t_termcmd_proj_menu_delete")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
					m.DeleteProjectWorkspace(proj.ID)
				}))
			})
		})

		if proj.Collapsed && q == "" {
			return
		}

		if len(sessions) > 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(0, 0, 0, 4), style.Gap(4)).Children(func() {
				for _, sess := range sessions {
					m.renderTerminalSessionCard(p, sess)
				}
			})
		}

		if totalSvc > 0 {
			ui.Column().Style(style.Width(style.Fill), style.Padding(4, 6, 4, 8), style.Gap(2), style.Radius(7), style.Background(p.SurfaceSub.Alpha(0.55)), style.BorderWidth(1), style.BorderColor(p.Border.Alpha(0.55))).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Height(20), style.Gap(4), style.Align(style.Center)).Children(func() {
					ui.Icon(uikit.IconBottomPanel).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.TextMuted), style.NoShrink(true))
					ui.Text(i18n.Tf("t_termcmd_svc_header_count", i18n.Args{"running": runSvc, "total": totalSvc})).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))
					if runSvc < totalSvc {
						m.renderMicroSvcBtn(p, "svcall-run-"+proj.ID, uikit.IconPlay, p.Success, i18n.T("t_termcmd_svc_start_all_tip"), func() {
							m.StartAllProjectServices(proj.ID)
						})
					}
					if runSvc > 0 {
						m.renderMicroSvcBtn(p, "svcall-stop-"+proj.ID, uikit.IconStop, p.Danger, i18n.T("t_termcmd_svc_stop_all_tip"), func() {
							m.StopAllProjectServices(proj.ID)
						})
					}
					m.renderMicroSvcBtn(p, "svcadd-"+proj.ID, uikit.IconPlus, p.TextMuted, i18n.T("t_termcmd_svc_add_tip"), func() {
						m.OpenServiceModal(proj.ID, "")
					})
				})

				for _, svc := range proj.Services {
					sp := svc
					if q != "" && !strings.Contains(strings.ToLower(proj.Name+" "+sp.Name+" "+sp.Command), q) && len(sessions) == 0 {
						continue
					}
					svcSess := m.findServiceSession(proj.ID, sp.ID)
					running := svcSess != nil && svcSess.hasRunningPane()
					isViewing := running && m.ws.ServiceDrawerOpen && m.ws.ActiveServiceSessID == svcSess.ID

					rowAttrs := []style.Attr{
						style.Width(style.Fill), style.Height(24), style.Padding(0, 5), style.Radius(5),
						style.Justify(style.Start), style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer),
					}
					if isViewing {
						rowAttrs = append(rowAttrs, style.Background(p.CardSelected), style.BorderWidth(1), style.BorderColor(p.AccentBorder.Alpha(0.7)))
					} else {
						rowAttrs = append(rowAttrs, style.Hover(style.Background(p.CardHover)))
					}
					row := ui.ButtonBase().Key("psvc-"+proj.ID+"-"+sp.ID).Style(rowAttrs...).Label(sp.Name)

					row.Children(func() {
						dotCol := p.TextMuted
						if running {
							dotCol = p.Success
						} else if svcSess != nil && svcSess.activePane() != nil && svcSess.activePane().ExitCode != 0 {
							dotCol = p.Danger
						}

						ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(dotCol), style.NoShrink(true))
						fg := p.TextSecondary
						if running {
							fg = p.Text
						}

						ui.Text(sp.Name).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(fg), style.Grow(1), style.SingleLine(true))

						if running {
							m.renderMicroSvcBtn(p, "svcrst-"+sp.ID, uikit.IconRefresh, p.TextMuted, i18n.T("t_termcmd_svc_restart_tip"), func() {
								m.StartProjectServiceAsync(proj.ID, sp.ID, true)
							})
							m.renderMicroSvcBtn(p, "svcstp-"+sp.ID, uikit.IconStop, p.Danger, i18n.T("t_termcmd_svc_stop_tip"), func() {
								m.StopProjectService(proj.ID, sp.ID)
							})
						} else {
							m.renderMicroSvcBtn(p, "svcstr-"+sp.ID, uikit.IconPlay, p.Success, i18n.T("t_termcmd_svc_start_tip"), func() {
								m.FocusServiceInDrawer(proj.ID, sp.ID)
							})
						}
					})
					row.OnClick(uikit.Action(func() {
						m.FocusServiceInDrawer(proj.ID, sp.ID)
					}))
					row.ContextMenu(func(menu *ui.Menu) {
						menu.Item(i18n.T("t_termcmd_svc_menu_view_logs")).Icon(uikit.MenuIconForSVG(uikit.IconBottomPanel)).OnClick(uikit.Action(func() {
							m.FocusServiceInDrawer(proj.ID, sp.ID)
						}))
						if running {
							menu.Item(i18n.T("t_termcmd_svc_menu_restart")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(uikit.Action(func() {
								m.StartProjectServiceAsync(proj.ID, sp.ID, true)
							}))
							menu.Item(i18n.T("t_termcmd_svc_menu_stop")).Icon(uikit.MenuIconForSVG(uikit.IconStop)).Danger().OnClick(uikit.Action(func() {
								m.StopProjectService(proj.ID, sp.ID)
							}))
						} else {
							menu.Item(i18n.T("t_termcmd_svc_menu_start")).Icon(uikit.MenuIconForSVG(uikit.IconPlay)).IconColor(p.Success).OnClick(uikit.Action(func() {
								m.FocusServiceInDrawer(proj.ID, sp.ID)
							}))
						}
						menu.Separator()
						menu.Item(i18n.T("t_termcmd_svc_menu_edit")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.Action(func() {
							m.OpenServiceModal(proj.ID, sp.ID)
						}))
						menu.Item(i18n.T("t_termcmd_svc_menu_delete")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
							m.DeleteProjectService(proj.ID, sp.ID)
						}))
					})
				}
			})
		}
	})
}

func (m *Module) renderMicroSvcBtn(p uikit.Palette, key string, icon *ui.SVG, col style.Color, tip string, onClick ...func()) ui.Element {
	btn := ui.ButtonBase().Key("msvc-"+key).Style(
		uikit.SizeAttr(18, 18), style.Radius(4), style.Align(style.Center), style.Justify(style.Center),
		style.Cursor(style.CursorPointer), style.Hover(style.Background(p.SurfaceSub)),
	).Label(tip)
	btn.Children(func() {
		ui.Icon(icon).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(col))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}

func (m *Module) renderTerminalSessionCard(p uikit.Palette, s *terminalSession) {
	active := s.ID == m.ws.ActiveSessionID
	title := s.displayTitle()
	inGrid := m.ws.GridMode && m.IsSessionInGrid(s.ID)
	hasAlert := m.hasVisibleTerminalAlert(s)

	cardAttrs := []style.Attr{
		style.Width(style.Fill), style.Padding(6, 7), style.Radius(8),
		style.Justify(style.Start), style.Align(style.Stretch), style.Cursor(style.CursorPointer),
	}
	if active {
		cardAttrs = append(cardAttrs,
			style.Background(p.CardSelected),
			style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard}),
		)
	} else if hasAlert {
		cardAttrs = append(cardAttrs,
			style.Background(p.WarningSoft.Alpha(0.55)),
			style.Hover(style.Background(p.CardHover)),
		)
	} else {
		cardAttrs = append(cardAttrs,
			style.Background(p.Card.Alpha(0.55)),
			style.Hover(style.Background(p.CardHover)),
		)
	}
	card := ui.ButtonBase().Key("tsess-"+s.ID).Group().Style(cardAttrs...).Label(title)
	cardHoverBg := p.CardHover
	if active {
		cardHoverBg = p.CardSelected
	}
	card.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 2 {
			m.CloseTerminalSession(s.ID)
			m.bumpSessionsAndChrome()
		}
	})

	card.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Stretch)).Children(func() {
			barCol := style.Transparent
			if tc, ok := parseTabColor(s.TabColor); ok {
				barCol = tc
			} else if active {
				barCol = p.Accent
			} else if hasAlert {
				barCol = p.Warning
			} else if inGrid {
				barCol = p.Cyan
			}
			ui.Box().Style(style.Width(3), style.Radius(2), style.Background(barCol), style.NoShrink(true))

			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.MinHeight(19), style.Gap(5), style.Align(style.Center)).Children(func() {
					ui.DynamicOn(func() int {
						m.sidebarRev.Track()
						curAp := s.activePane()
						switch {
						case m.hasVisibleTerminalAlert(s):
							return 1
						case s.hasRunningPane() && s.Activity == "working":
							return 2
						case s.hasRunningPane():
							return 3
						case curAp != nil && curAp.ExitCode != 0:
							return 4
						default:
							return 0
						}
					}, func(dotState int) {
						dotCol := p.TextMuted
						switch dotState {
						case 1:
							dotCol = p.Warning
						case 2:
							dotCol = p.Success
						case 3:
							dotCol = p.Success.Alpha(0.75)
						case 4:
							dotCol = p.Danger
						}
						ui.Box().Style(uikit.SizeAttr(6.5, 6.5), style.Radius(99), style.Background(dotCol), style.NoShrink(true))
					})

					if s.AgentID != "" && s.AgentID != "shell" {
						preset := termkit.FindAgentPreset(s.AgentID)
						if preset.BrandIconID != "" {
							uikit.RenderAgentIcon(p, preset.BrandIconID, 14)
						}
					}

					if s.Pinned {
						ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(10, 10), style.TextColor(p.Accent), style.NoShrink(true))
					}

					if m.ws.RenamingSessionID == s.ID {
						renameSig := uikit.BindString(&m.ws.RenameDraft)
						inp := ui.TextInputBase(renameSig).
							OnSubmit(uikit.BatchAction(func() {
								s.CustomTitle = strings.TrimSpace(m.ws.RenameDraft)
								m.ws.RenamingSessionID = ""
								m.ws.renameSelectedForID = ""
							}, &m.sidebarRev, &m.mainRev)).
							OnTextKey(func(k ui.TextKey) bool {
								if k.Key == ui.KeyEscape {
									m.ws.RenamingSessionID = ""
									m.ws.renameSelectedForID = ""
									m.bumpSidebar()
									return true
								}
								return false
							})
						m.ws.RenameInput = inp
						inp.Key("tsess-rename-"+s.ID).AutoFocus().Label(i18n.T("t_terminal_action_rename_session")).Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12)), style.TextColor(p.Text))
						if m.ws.RenameDraft != "" && m.ws.renameSelectedForID != s.ID {
							m.ws.renameSelectedForID = s.ID
							inp.SetTextSelection(0, utf8.RuneCountInString(m.ws.RenameDraft))
						}
					} else {
						fw := 500
						fg := p.TextSecondary
						if active || hasAlert {
							fw = 600
							fg = p.Text
						}
						ui.Text(func() string {
							m.sidebarRev.Track()
							return s.displayTitle()
						}).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.Grow(1), style.SingleLine(true))
					}

					if m.ws.RenamingSessionID != s.ID {
						ui.Row().Style(style.Align(style.Center), style.NoShrink(true), style.GroupHover(style.Invisible(true))).Children(func() {
							type sessBadgeKey struct {
								progState  termkit.ProgressState
								progPct    int
								readOnly   bool
								broadcast  bool
								hasCmdExit bool
								cmdExit    int
								paneCount  int
								hasAlert   bool
								working    bool
							}
							ui.DynamicOn(func() sessBadgeKey {
								m.sidebarRev.Track()
								curAp := s.activePane()
								k := sessBadgeKey{
									broadcast: s.Broadcast,
									paneCount: s.paneCount(),
									hasAlert:  m.hasVisibleTerminalAlert(s),
									working:   s.hasRunningPane() && s.Activity == "working",
								}
								if curAp != nil {
									k.progState = curAp.Progress.State
									k.progPct = curAp.Progress.Percent
									k.readOnly = curAp.ReadOnly
									k.hasCmdExit = curAp.HasLastCmdExit
									k.cmdExit = curAp.LastCmdExit
								}
								return k
							}, func(bk sessBadgeKey) {
								if bk.progState != termkit.ProgressCleared {
									progBg := p.AccentSoft
									progFg := p.Accent
									if bk.progState == termkit.ProgressError {
										progBg = p.DangerSoft
										progFg = p.Danger
									} else if bk.progState == termkit.ProgressPaused {
										progBg = p.WarningSoft
										progFg = p.Warning
									}
									uikit.RenderTinyTag(p, progBg, progFg, i18n.Tf("t_term_badge_progress", i18n.Args{"percent": bk.progPct}))
								} else if bk.readOnly {
									uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_term_badge_readonly"))
								} else if bk.broadcast {
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_term_badge_broadcast"))
								} else if bk.hasCmdExit && bk.cmdExit != 0 {
									uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.Tf("t_term_badge_exit_err", i18n.Args{"code": bk.cmdExit}))
								} else if bk.paneCount > 1 {
									ui.Box().Style(style.Padding(0, 5), style.Radius(99), style.Background(p.AccentSoft), style.NoShrink(true)).Children(func() {
										ui.Text(i18n.Tn("t_terminal_pane_count_badge", bk.paneCount, nil)).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Accent), style.SingleLine(true))
									})
								} else if bk.hasAlert {
									renderGentleAlertTag(p)
								} else if bk.working {
									ui.Box().Style(style.Padding(0, 5), style.Radius(99), style.Background(p.SuccessSoft), style.NoShrink(true)).Children(func() {
										ui.Text(i18n.T("t_termcmd_badge_working")).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Success), style.SingleLine(true))
									})
								}
							})
						})

						ui.Row().Style(style.Position(style.Absolute), style.InsetEnd(0), style.Top(0), style.Bottom(0), style.Align(style.Center), style.Gap(2), style.Padding(0, 0, 0, 6), style.Radius(5), style.Background(cardHoverBg), style.Invisible(true), style.GroupHover(style.Invisible(false))).Children(func() {
							arcBtn := ui.ButtonBase().Key("tsess-arc-"+s.ID).Style(
								uikit.SizeAttr(19, 19), style.Radius(5), style.Align(style.Center), style.Justify(style.Center),
								style.Cursor(style.CursorPointer), style.Hover(style.Background(p.SuccessSoft)),
							).Label(i18n.T("t_termcmd_action_archive_tip"))
							arcBtn.Children(func() {
								ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.TextMuted), style.Hover(style.TextColor(p.Success)))
							})
							arcBtn.OnClick(uikit.Action(func() {
								m.ArchiveTerminalSession(s.ID)
							}))

							extBtn := ui.ButtonBase().Key("tsess-wt-"+s.ID).Style(
								uikit.SizeAttr(19, 19), style.Radius(5), style.Align(style.Center), style.Justify(style.Center),
								style.Cursor(style.CursorPointer), style.Hover(style.Background(p.SurfaceSub)),
							).Label(i18n.T("t_terminal_action_open_ext_wt_tip"))
							extBtn.Children(func() {
								ui.Icon(uikit.IconExternalLink).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.TextMuted))
							})
							extBtn.OnClick(uikit.Action(func() {
								if err := m.OpenPaneInExternalWT(s, s.activePane(), ""); err != nil {
									m.toast(i18n.T("t_terminal_toast_open_wt_failed"), i18n.FormatError(err), "error")
								} else {
									m.toast(i18n.T("t_terminal_toast_opened_ext_wt"), s.displayTitle(), "success")
								}
							}))

							clsBtn := ui.ButtonBase().Key("tsess-cls-"+s.ID).Style(
								uikit.SizeAttr(19, 19), style.Radius(5), style.Align(style.Center), style.Justify(style.Center),
								style.Cursor(style.CursorPointer), style.Hover(style.Background(p.DangerSoft)),
							).Label(i18n.T("t_terminal_action_close_session"))
							clsBtn.Children(func() {
								ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.TextMuted), style.Hover(style.TextColor(p.Danger)))
							})
							clsBtn.OnClick(uikit.Action(func() {
								m.CloseTerminalSession(s.ID)
							}))
						})
					}
				})

				type sessSubKey struct {
					osFam     string
					hasAlert  bool
					attn      string
					profName  string
					dirText   string
				}
				ui.DynamicOn(func() sessSubKey {
					m.sidebarRev.Track()
					curAp := s.activePane()
					osFam := s.Profile.OSFamily
					if curAp != nil && curAp.Spec.OSFamily != "" {
						osFam = curAp.Spec.OSFamily
					}
					return sessSubKey{
						osFam:    osFam,
						hasAlert: m.hasVisibleTerminalAlert(s),
						attn:     s.AttentionReason,
						profName: s.Profile.Name,
						dirText:  shortenTerminalDir(curAp),
					}
				}, func(sk sessSubKey) {
					ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
						uikit.RenderOSIcon(p, firstNonEmpty(sk.osFam, "windows11"), 10.5, p.TextMuted)

						if sk.hasAlert && sk.attn != "" {
							ui.Text(sk.attn).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning), style.Grow(1), style.SingleLine(true))
						} else {
							ui.Text(firstNonEmpty(sk.profName, i18n.T("t_terminal_default_title"))).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
							if sk.dirText != "" {
								ui.Text("·").Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted), style.NoShrink(true))
								ui.Text(sk.dirText).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)
							}
						}
					})
				})
			})
		})
	})

	card.OnClick(uikit.Action(func() {
		if m.ws.RenamingSessionID != s.ID {
			m.SelectTerminalSession(s.ID)
		}
	}))

	card.ContextMenu(func(menu *ui.Menu) {
		m.buildTerminalSessionContextMenu(menu, p, s)
	})
}

func (m *Module) buildTerminalSessionContextMenu(menu *ui.Menu, p uikit.Palette, s *terminalSession) {
	if s == nil {
		return
	}
	ap := s.activePane()
	menu.Item(i18n.T("t_terminal_menu_rename_session")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).OnClick(uikit.BatchAction(func() {
		m.ws.RenamingSessionID = s.ID
		m.ws.RenameDraft = s.displayTitle()
		m.ws.renameSelectedForID = ""
	}, &m.sidebarRev, &m.mainRev))
	pinLabel := i18n.T("t_terminal_menu_pin_top")
	if s.Pinned {
		pinLabel = i18n.T("t_terminal_menu_unpin")
	}
	pinIt := menu.Item(pinLabel).Icon(uikit.MenuIconForSVG(uikit.IconPin))
	if s.Pinned {
		pinIt.IconColor(p.Accent)
	}
	pinIt.OnClick(uikit.BatchAction(func() {
		m.TogglePinTerminalSession(s.ID)
	}, &m.sidebarRev, &m.mainRev))
	gridLabel := i18n.T("t_termcmd_menu_add_grid")
	if m.IsSessionInGrid(s.ID) {
		gridLabel = i18n.T("t_termcmd_menu_remove_grid")
	}
	menu.Item(gridLabel).Icon(uikit.MenuIconForSVG(uikit.IconGrid)).OnClick(uikit.BatchAction(func() {
		m.ToggleSessionInGrid(s.ID)
	}, &m.sidebarRev, &m.mainRev))
	if m.cfg().Terminal.SidebarShowGroups && len(m.ws.Workspaces) > 0 {
		menu.Submenu(i18n.T("t_termcmd_menu_move_to_proj"), func(sub *ui.Menu) {
			for _, w := range m.ws.Workspaces {
				projID := w.ID
				sub.Item(w.Name).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).Checked(s.ProjectID == projID).OnClick(uikit.BatchAction(func() {
					s.ProjectID = projID
				}, &m.sidebarRev, &m.mainRev))
			}
			if s.ProjectID != "" {
				sub.Separator()
				sub.Item(i18n.T("t_termcmd_menu_move_ungrouped")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(uikit.BatchAction(func() {
					s.ProjectID = ""
				}, &m.sidebarRev, &m.mainRev))
			}
		}).Icon(uikit.MenuIconForSVG(uikit.IconFolder))
	}
	menu.Item(i18n.T("t_term_act_tear_out")).Icon(uikit.MenuIconForSVG(uikit.IconMonitor)).OnClick(func() {
		_ = m.TearOutSession(s.ID)
	})
	menu.Separator()
	menu.Item(i18n.T("t_termcmd_menu_archive")).Icon(uikit.MenuIconForSVG(uikit.IconArchive)).OnClick(func() {
		m.ArchiveTerminalSession(s.ID)
		m.bumpSessionsAndChrome()
	})
	menu.Item(i18n.T("t_termcmd_menu_open_vscode_dir")).Icon(uikit.MenuIconForTool("vscode")).OnClick(func() {
		m.SelectTerminalSession(s.ID)
		_ = m.OpenActiveTerminalInVSCode()
		m.bumpSessionsAndChrome()
	})
	menu.Item(i18n.T("t_term_act_paste_image_path")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).Disabled(ap == nil || ap.ReadOnly).OnClick(func() {
		m.SelectTerminalSession(s.ID)
		m.pasteTerminalClipboardImageChoosePath(ap)
	})
	menu.Separator()
	menu.Item(i18n.T("t_terminal_menu_split_h")).Icon(uikit.MenuIconForSVG(uikit.IconSplitH)).Shortcut(ui.Alt|ui.Shift, ui.KeyEqual).OnClick(func() {
		m.SelectTerminalSession(s.ID)
		if err := m.SplitActiveTerminalPane(termkit.SplitHorizontal, ""); err != nil {
			m.toast(i18n.T("t_terminal_toast_split_h_failed"), i18n.FormatError(err), "error")
		}
		m.bumpSessionsAndChrome()
	})
	menu.Item(i18n.T("t_terminal_menu_split_v")).Icon(uikit.MenuIconForSVG(uikit.IconSplitV)).Shortcut(ui.Alt|ui.Shift, ui.KeyMinus).OnClick(func() {
		m.SelectTerminalSession(s.ID)
		if err := m.SplitActiveTerminalPane(termkit.SplitVertical, ""); err != nil {
			m.toast(i18n.T("t_terminal_toast_split_v_failed"), i18n.FormatError(err), "error")
		}
		m.bumpSessionsAndChrome()
	})
	menu.Submenu(i18n.T("t_terminal_menu_split_h_profile"), func(sub *ui.Menu) {
		m.buildProfileLaunchMenuForSession(sub, p, s.ID, termkit.SplitHorizontal)
	}).Icon(uikit.MenuIconForSVG(uikit.IconSplitH))
	menu.Submenu(i18n.T("t_terminal_menu_split_v_profile"), func(sub *ui.Menu) {
		m.buildProfileLaunchMenuForSession(sub, p, s.ID, termkit.SplitVertical)
	}).Icon(uikit.MenuIconForSVG(uikit.IconSplitV))
	menu.Separator()
	menu.Item(i18n.T("t_terminal_menu_open_ext_wt")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(func() {
		if err := m.OpenPaneInExternalWT(s, s.activePane(), ""); err != nil {
			m.toast(i18n.T("t_terminal_toast_open_wt_failed"), i18n.FormatError(err), "error")
		} else {
			m.toast(i18n.T("t_terminal_toast_opened_ext_wt"), s.displayTitle(), "success")
		}
	})
	menu.Item(i18n.T("t_terminal_menu_restart_pane")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(func() {
		if curPane := s.activePane(); curPane != nil {
			if err := m.RestartTerminalPaneInPlace(s.ID, curPane.ID); err != nil {
				m.toast(i18n.T("t_terminal_toast_restart_failed"), i18n.FormatError(err), "error")
			}
			m.bumpSessionsAndChrome()
		}
	})
	menu.Separator()
	menu.Submenu(i18n.T("t_term_act_tab_color"), func(sub *ui.Menu) {
		for _, preset := range tabColorPresets {
			hex := preset.Hex
			sub.Item(preset.Name).Checked(strings.EqualFold(s.TabColor, hex)).OnClick(uikit.BatchAction(func() {
				m.SetSessionTabColor(s, hex)
			}, &m.sidebarRev, &m.mainRev))
		}
		if s.TabColor != "" {
			sub.Separator()
			sub.Item(i18n.T("t_term_act_tab_color_clear")).OnClick(uikit.BatchAction(func() {
				m.SetSessionTabColor(s, "")
			}, &m.sidebarRev, &m.mainRev))
		}
	}).Icon(uikit.MenuIconForSVG(uikit.IconPalette))
	menu.Item(i18n.T("t_term_act_duplicate_session")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(func() {
		if _, err := m.DuplicateActiveSession(s); err != nil {
			m.toast(i18n.T("t_terminal_toast_new_failed"), i18n.FormatError(err), "error")
		}
		m.bumpSessionsAndChrome()
	})
	menu.Item(i18n.T("t_term_act_tear_out")).Icon(uikit.MenuIconForSVG(uikit.IconMonitor)).OnClick(func() {
		if err := m.TearOutSession(s.ID); err != nil {
			m.toast(i18n.T("t_term_act_tear_out"), i18n.FormatError(err), "error")
		}
		m.bumpSessionsAndChrome()
	})
	roMenuLbl := i18n.T("t_term_act_readonly")
	if ap != nil && ap.ReadOnly {
		roMenuLbl = i18n.T("t_term_act_readonly_on")
	}
	menu.Item(roMenuLbl).Icon(uikit.MenuIconForSVG(uikit.IconShield)).OnClick(uikit.BatchAction(func() {
		m.ToggleActivePaneReadOnly(s, s.activePane())
	}, &m.sidebarRev, &m.mainRev))
	bcMenuLbl := i18n.T("t_term_act_broadcast")
	if s.Broadcast {
		bcMenuLbl = i18n.T("t_term_act_broadcast_on")
	}
	menu.Item(bcMenuLbl).Icon(uikit.MenuIconForSVG(uikit.IconBroadcast)).OnClick(uikit.BatchAction(func() {
		m.ToggleSessionBroadcast(s)
	}, &m.sidebarRev, &m.mainRev))
	menu.Item(i18n.T("t_term_act_debug_tap")).Icon(uikit.MenuIconForSVG(uikit.IconCode)).OnClick(func() {
		m.SelectTerminalSession(s.ID)
		m.ToggleDebugTapForActive()
		m.bumpMain()
	})
	menu.Separator()
	if len(m.ws.Sessions) > 1 {
		menu.Item(i18n.T("t_term_act_close_others")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).OnClick(func() {
			m.CloseOtherTerminalSessions(s.ID)
			m.bumpSessionsAndChrome()
		})
	}
	menu.Item(i18n.T("t_terminal_menu_close_session")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(func() {
		m.CloseTerminalSession(s.ID)
		m.bumpSessionsAndChrome()
	})
}

func (m *Module) renderTerminalArchiveSidebarSection(p uikit.Palette, arcs []termkit.ArchivedConversation, searching bool) {
	expanded := m.ws.ArchivesExpanded || searching
	ui.Column().Key("term-archive-sec").Style(style.Width(style.Fill), style.Gap(4), style.Padding(4, 0, 0, 0)).Children(func() {
		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider.Alpha(0.75)))
		hdr := ui.ButtonBase().Key("term-arc-toggle").Style(
			style.Width(style.Fill), style.Height(26), style.Padding(0, 4), style.Radius(6),
			style.Justify(style.Start), style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer),
			style.Hover(style.Background(p.SurfaceSub.Alpha(0.7))),
		).Label(i18n.T("t_termcmd_archive_section_title"))
		hdr.Children(func() {
			chev := uikit.IconChevronRight
			if expanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(chev).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Icon(uikit.IconArchive).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Text(i18n.T("t_termcmd_archive_section_title")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true))
			ui.Textf("%d", len(arcs)).Style(style.FontSize(p.FS(10)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
		})
		hdr.OnClick(uikit.Action(func() {
			m.ws.ArchivesExpanded = !m.ws.ArchivesExpanded
		}))

		if !expanded {
			return
		}
		if len(arcs) == 0 {
			ui.Text(i18n.T("t_termcmd_archive_empty_match")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.Padding(2, 8))
			return
		}

		limit := len(arcs)
		if limit > 15 {
			limit = 15
		}
		for i := 0; i < limit; i++ {
			arc := arcs[i]
			row := ui.ButtonBase().Key("tarc-"+arc.ID).Group().Style(
				style.Width(style.Fill), style.Padding(5, 7), style.Radius(7),
				style.Justify(style.Start), style.Align(style.Stretch), style.Cursor(style.CursorPointer),
				style.Background(p.Card.Alpha(0.65)), style.BorderWidth(1), style.BorderColor(p.Border.Alpha(0.4)),
				style.Hover(style.Background(p.CardHover), style.BorderColor(p.Border)),
			).Label(arc.Title)
			row.Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
						if arc.AgentID != "" && arc.AgentID != "shell" {
							preset := termkit.FindAgentPreset(arc.AgentID)
							if preset.BrandIconID != "" {
								uikit.RenderAgentIcon(p, preset.BrandIconID, 12)
							}
						}

						ui.Text(arc.Title).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(p.TextSecondary), style.Grow(1), style.SingleLine(true))
						ui.Row().Style(style.Position(style.Absolute), style.InsetEnd(0), style.Top(0), style.Bottom(0), style.Align(style.Center), style.Padding(0, 0, 0, 6), style.Radius(5), style.Background(p.CardHover), style.Invisible(true), style.GroupHover(style.Invisible(false))).Children(func() {
							m.renderMicroSvcBtn(p, "arcre-"+arc.ID, uikit.IconPlay, p.Accent, i18n.T("t_termcmd_archive_reopen_tip"), func() {
								m.ReopenArchivedConversationAsync(arc)
							})
						})
					})
					subText := firstNonEmpty(arc.SummaryLine, m.maskPath(arc.WorkDir), arc.ProjectName)
					if subText != "" {
						ui.Text(subText).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted), style.SingleLine(true))
					}
				})
			})
			row.OnClick(m.modalRev.Action(func() {
				m.OpenArchiveViewer(arc)
			}))
			row.ContextMenu(func(menu *ui.Menu) {
				menu.Item(i18n.T("t_termcmd_archive_menu_view")).Icon(uikit.MenuIconForSVG(uikit.IconEye)).OnClick(uikit.Action(func() {
					m.OpenArchiveViewer(arc)
				}))
				menu.Item(i18n.T("t_termcmd_archive_menu_reopen")).Icon(uikit.MenuIconForSVG(uikit.IconPlay)).IconColor(p.Accent).OnClick(uikit.Action(func() {
					m.ReopenArchivedConversationAsync(arc)
				}))
				menu.Separator()
				menu.Item(i18n.T("t_termcmd_archive_menu_delete")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(uikit.Action(func() {
					m.DeleteArchivedConversation(arc.ID)
				}))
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

func (m *Module) bumpArchivesRev() {
	m.ws.archivesRev++
	m.ws.archivesBlobCacheValid = false
	m.ws.archivesSearchBlobs = nil
	m.ws.archivesFilterCacheValid = false
	m.ws.archivesFilterCacheOut = nil
}

func (m *Module) archivesSliceHead() *termkit.ArchivedConversation {
	if len(m.ws.Archives) == 0 {
		return nil
	}
	return &m.ws.Archives[0]
}

func buildArchiveSearchBlob(arc termkit.ArchivedConversation) string {
	total := len(arc.Title) + len(arc.ProjectName) + len(arc.AgentName) + len(arc.WorkDir) + len(arc.SummaryLine) + len(arc.Transcript) + 5
	var b strings.Builder
	b.Grow(total)
	b.WriteString(arc.Title)
	b.WriteByte(' ')
	b.WriteString(arc.ProjectName)
	b.WriteByte(' ')
	b.WriteString(arc.AgentName)
	b.WriteByte(' ')
	b.WriteString(arc.WorkDir)
	b.WriteByte(' ')
	b.WriteString(arc.SummaryLine)
	b.WriteByte(' ')
	b.WriteString(arc.Transcript)
	return strings.ToLower(b.String())
}

func (m *Module) ensureArchiveSearchBlobsLocked(head *termkit.ArchivedConversation) []string {
	n := len(m.ws.Archives)
	if m.ws.archivesBlobCacheValid &&
		m.ws.archivesBlobCacheRev == m.ws.archivesRev &&
		m.ws.archivesBlobCacheLen == n &&
		m.ws.archivesBlobCacheHead == head &&
		len(m.ws.archivesSearchBlobs) == n {
		return m.ws.archivesSearchBlobs
	}
	blobs := make([]string, n)
	for i := range m.ws.Archives {
		blobs[i] = buildArchiveSearchBlob(m.ws.Archives[i])
	}
	m.ws.archivesSearchBlobs = blobs
	m.ws.archivesBlobCacheRev = m.ws.archivesRev
	m.ws.archivesBlobCacheLen = n
	m.ws.archivesBlobCacheHead = head
	m.ws.archivesBlobCacheValid = true
	return blobs
}

func (m *Module) filteredArchivedConversations(q string) []termkit.ArchivedConversation {
	if q == "" {
		return m.ws.Archives
	}
	n := len(m.ws.Archives)
	if n == 0 {
		return nil
	}
	head := m.archivesSliceHead()
	if m.ws.archivesFilterCacheValid &&
		m.ws.archivesFilterCacheRev == m.ws.archivesRev &&
		m.ws.archivesFilterCacheLen == n &&
		m.ws.archivesFilterCacheHead == head &&
		m.ws.archivesFilterCacheQ == q {
		return m.ws.archivesFilterCacheOut
	}
	blobs := m.ensureArchiveSearchBlobsLocked(head)
	out := make([]termkit.ArchivedConversation, 0, n)
	for i, arc := range m.ws.Archives {
		if strings.Contains(blobs[i], q) {
			out = append(out, arc)
		}
	}
	m.ws.archivesFilterCacheRev = m.ws.archivesRev
	m.ws.archivesFilterCacheLen = n
	m.ws.archivesFilterCacheHead = head
	m.ws.archivesFilterCacheQ = q
	m.ws.archivesFilterCacheOut = out
	m.ws.archivesFilterCacheValid = true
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

func (m *Module) openDefaultTerminalSession() {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	def := m.defaultTerminalProfile()
	if _, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{ProfileID: def.ID}); err != nil {
		m.toast(i18n.T("t_terminal_toast_start_failed"), i18n.FormatError(err), "error")
	}
	m.bumpSessionsAndChrome()
}

func (m *Module) shouldShowLocalParityBar(sess *terminalSession) bool {
	if sess == nil {
		return false
	}
	lp := &m.ws.LocalParity
	if lp.ToolbarOpen || lp.SnippetOpen || lp.OutputSearchOpen || lp.SafePasteOpen || lp.WatchOpen {
		return true
	}
	if lp.Recorders[sess.ID] != nil || lp.LastLogPath[sess.ID] != "" {
		return true
	}
	if lp.WatchActive[sess.ID] != nil {
		return true
	}
	if ap := sess.activePane(); ap != nil && ap.ReadOnly {
		return true
	}
	return false
}

func (m *Module) terminalSidebarListHash(renamingActive, showGroups bool) uint64 {
	var h uint64 = 14695981039346656037
	mixByte := func(b byte) {
		h ^= uint64(b)
		h *= 1099511628211
	}
	mixStr := func(v string) {
		for i := 0; i < len(v); i++ {
			mixByte(v[i])
		}
		mixByte(0xff)
	}
	mixInt := func(v int) {
		u := uint64(v)
		for i := 0; i < 8; i++ {
			mixByte(byte(u >> (i * 8)))
		}
	}
	mixBool := func(b bool) {
		if b {
			mixByte(1)
		} else {
			mixByte(0)
		}
	}
	mixBool(showGroups)
	if showGroups {
		mixInt(len(m.ws.Workspaces))
		for i := range m.ws.Workspaces {
			w := &m.ws.Workspaces[i]
			mixStr(w.ID)
			mixStr(w.Name)
			mixStr(w.WindowsDir)
			mixStr(w.WSLDir)
			mixStr(w.WSLDistro)
			mixBool(w.Collapsed)
			mixInt(len(w.Services))
			for _, svc := range w.Services {
				mixStr(svc.ID)
				mixStr(svc.Name)
				mixStr(svc.Command)
			}
		}
	}
	filtered := m.filteredTerminalSessions()
	mixInt(len(filtered))
	for _, s := range filtered {
		if s == nil {
			continue
		}
		mixStr(s.ID)
		mixStr(s.ProjectID)
		mixBool(s.Pinned)
		mixStr(s.TabColor)
		mixStr(s.AgentID)
		mixBool(m.ws.GridMode && m.IsSessionInGrid(s.ID))
		// 仅在非重命名态把告警态纳入外层列表键，重命名进行中绝不因后台状态刷新重建重命名输入框（卡片内点/徽标仍细粒度实时刷新）。
		if !renamingActive {
			mixBool(m.hasVisibleTerminalAlert(s))
		}
	}
	return h
}

type terminalTopTabSig struct {
	missing   bool
	active    bool
	title     string
	tabColor  string
	agentID   string
	osFam     string
	pinned    bool
	running   bool
	hasAlert  bool
	paneCount int
	exitCode  int
	renaming  bool
}

func (m *Module) sidebarOwnsSessionRename(s *terminalSession) bool {
	tc := m.cfg().Terminal
	if s == nil || !tc.ShowSidebar {
		return false
	}
	q := m.effectiveTerminalSearchQuery()
	if q != "" {
		matched := false
		for _, item := range m.filteredTerminalSessions() {
			if item != nil && item.ID == s.ID {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if tc.SidebarShowGroups && q == "" && s.ProjectID != "" {
		for _, w := range m.ws.Workspaces {
			if w.ID == s.ProjectID {
				if w.Collapsed {
					return false
				}
				break
			}
		}
	}
	return true
}

func (m *Module) computeTerminalTopTabSig(sessID string) terminalTopTabSig {
	m.sidebarRev.Track()
	m.mainRev.Track()
	s := m.findTerminalSession(sessID)
	if s == nil {
		return terminalTopTabSig{missing: true}
	}
	renaming := m.ws.RenamingSessionID == s.ID && !m.sidebarOwnsSessionRename(s)
	if m.ws.RenamingSessionID == "" {
		m.ws.renameSelectedForID = ""
	}
	ap := s.activePane()
	osFam := s.Profile.OSFamily
	exitCode := 0
	if ap != nil {
		if ap.Spec.OSFamily != "" {
			osFam = ap.Spec.OSFamily
		}
		exitCode = ap.ExitCode
	}
	sig := terminalTopTabSig{
		active:    s.ID == m.ws.ActiveSessionID && !m.ws.GridMode,
		tabColor:  s.TabColor,
		agentID:   s.AgentID,
		osFam:     firstNonEmpty(osFam, "windows11"),
		pinned:    s.Pinned,
		paneCount: s.paneCount(),
		renaming:  renaming,
	}
	// 重命名态屏蔽后台标题/运行态刷新，避免重建输入框丢失选区与输入进度
	if !renaming {
		sig.title = s.displayTitle()
		sig.running = s.hasRunningPane()
		sig.hasAlert = m.hasVisibleTerminalAlert(s)
		sig.exitCode = exitCode
	}
	return sig
}

func (m *Module) renderTerminalTopTabItem(p uikit.Palette, sessID string) {
	hovered := ui.NewSignal(false)
	tabBtn := ui.ButtonBase().Key("ttab-"+sessID).Style(
		style.Height(28), style.Padding(0, 6), style.Radius(7),
		style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer),
		style.Shrink(1), style.MinWidth(60), style.MaxWidth(196), style.BorderWidth(1),
		style.Background(func() style.Color {
			m.sidebarRev.Track()
			m.mainRev.Track()
			s := m.findTerminalSession(sessID)
			if s == nil {
				return style.Transparent
			}
			if s.ID == m.ws.ActiveSessionID && !m.ws.GridMode {
				return p.AccentSoft
			}
			if hovered.Get() {
				return p.SurfaceSub
			}
			if m.hasVisibleTerminalAlert(s) {
				return p.WarningSoft.Alpha(0.55)
			}
			return style.Transparent
		}),
		style.BorderColor(func() style.Color {
			m.sidebarRev.Track()
			m.mainRev.Track()
			s := m.findTerminalSession(sessID)
			if s == nil {
				return style.Transparent
			}
			if s.ID == m.ws.ActiveSessionID && !m.ws.GridMode {
				return p.AccentBorder.Alpha(0.5)
			}
			if m.hasVisibleTerminalAlert(s) {
				return p.Warning.Alpha(0.45)
			}
			return style.Transparent
		}),
	).Label(func() string {
		m.sidebarRev.Track()
		m.mainRev.Track()
		if s := m.findTerminalSession(sessID); s != nil {
			return s.displayTitle()
		}
		return sessID
	})
	tabBtn.OnHover(func(in bool) { hovered.Set(in) })
	{
		tabCtx := ui.Current()
		draggingOut := false
		tabBtn.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button == 2 {
					m.CloseTerminalSession(sessID)
					m.bumpSessionsAndChrome()
					return
				}
				if ev.Button == 0 && ev.Clicks == 1 && m.ws.RenamingSessionID != sessID {
					draggingOut = true
				}
			case ui.PointerMove:
				if draggingOut && tabCtx != nil {
					sz := tabCtx.Size().Peek()
					const margin = float32(28)
					if sz.Width > 0 && sz.Height > 0 &&
						(ev.Window.X < -margin || ev.Window.Y < -margin || ev.Window.X > sz.Width+margin || ev.Window.Y > sz.Height+margin) {
						draggingOut = false
						_ = m.TearOutSessionAtCursor(sessID)
					}
				}
			case ui.PointerRelease:
				draggingOut = false
			}
		})
	}
	tabBtn.OnClick(func() {
		if m.ws.RenamingSessionID != sessID {
			if m.ws.GridMode {
				m.ws.GridMode = false
			}
			m.SelectTerminalSession(sessID)
			m.bumpSessionsAndChrome()
		}
	})
	tabBtn.ContextMenu(func(menu *ui.Menu) {
		if s := m.findTerminalSession(sessID); s != nil {
			m.buildTerminalSessionContextMenu(menu, p, s)
		}
	})
	tabBtn.Children(func() {
		ui.DynamicOn(func() terminalTopTabSig {
			return m.computeTerminalTopTabSig(sessID)
		}, func(sig terminalTopTabSig) {
			if sig.missing {
				return
			}
			s := m.findTerminalSession(sessID)
			if s == nil {
				return
			}
			if tc, ok := parseTabColor(sig.tabColor); ok {
				ui.Box().Style(uikit.SizeAttr(3, 13), style.Radius(99), style.Background(tc), style.NoShrink(true))
			}

			dotCol := p.TextMuted
			switch {
			case sig.hasAlert:
				dotCol = p.Warning
			case sig.running:
				dotCol = p.Success
			case sig.exitCode != 0:
				dotCol = p.Danger
			}
			ui.Box().Style(uikit.SizeAttr(5.5, 5.5), style.Radius(99), style.Background(dotCol), style.NoShrink(true))

			if sig.agentID != "" && sig.agentID != "shell" {
				if preset := termkit.FindAgentPreset(sig.agentID); preset.BrandIconID != "" {
					uikit.RenderAgentIcon(p, preset.BrandIconID, 12.5)
				}
			} else {
				icoCol := p.TextMuted
				if sig.active {
					icoCol = p.Accent
				}
				uikit.RenderOSIcon(p, sig.osFam, 11.5, icoCol)
			}

			if sig.pinned {
				ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.Accent), style.NoShrink(true))
			}

			if sig.renaming {
				renameSig := uikit.BindString(&m.ws.RenameDraft)
				inp := ui.TextInputBase(renameSig).
					OnSubmit(uikit.BatchAction(func() {
						if cur := m.findTerminalSession(sessID); cur != nil {
							cur.CustomTitle = strings.TrimSpace(m.ws.RenameDraft)
						}
						m.ws.RenamingSessionID = ""
						m.ws.renameSelectedForID = ""
					}, &m.sidebarRev, &m.mainRev)).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape {
							m.ws.RenamingSessionID = ""
							m.ws.renameSelectedForID = ""
							m.bumpSessionsAndChrome()
							return true
						}
						return false
					})
				m.ws.RenameInput = inp
				inp.Key("ttab-rename-"+sessID).AutoFocus().Label(i18n.T("t_terminal_action_rename_session")).Style(style.Width(104), style.FontSize(p.FS(11.5)), style.TextColor(p.Text))
				if m.ws.RenameDraft != "" && m.ws.renameSelectedForID != sessID {
					m.ws.renameSelectedForID = sessID
					inp.SetTextSelection(0, utf8.RuneCountInString(m.ws.RenameDraft))
				}
			} else {
				fg := p.TextSecondary
				fw := 500
				if sig.active {
					fg = p.Text
					fw = 600
				}
				ui.Text(sig.title).Style(
					style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(fw))),
					style.TextColor(fg), style.Grow(1), style.MinWidth(0), style.SingleLine(true),
				)
			}

			if sig.paneCount > 1 {
				ui.Box().Style(style.Padding(0, 4), style.Radius(99), style.Background(p.Card), style.NoShrink(true)).Children(func() {
					ui.Textf("%d", sig.paneCount).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(600))), style.FontFeatures("tnum"), style.TextColor(p.Accent), style.SingleLine(true))
				})
			}

			clsBtn := ui.ButtonBase().Key("ttab-cls-"+sessID).Style(
				uikit.SizeAttr(16, 16), style.Radius(4), style.Align(style.Center), style.Justify(style.Center),
				style.Cursor(style.CursorPointer), style.NoShrink(true),
				style.Hover(style.Background(p.DangerSoft)),
			).Label(i18n.T("t_terminal_action_close_session"))
			clsBtn.Children(func() {
				ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.TextMuted), style.Hover(style.TextColor(p.Danger)))
			})
			clsBtn.OnClick(func() {
				m.CloseTerminalSession(sessID)
				m.bumpSessionsAndChrome()
			})
		})
	})
}

func (m *Module) renderTerminalTopTabBar(p uikit.Palette) {
	sessionIDs := func() []string {
		m.sidebarRev.Track()
		m.mainRev.Track()
		ids := make([]string, 0, len(m.ws.Sessions))
		for _, s := range m.ws.Sessions {
			if s != nil {
				ids = append(ids, s.ID)
			}
		}
		return ids
	}

	ui.Row().Key("term-top-tabbar").Unselectable().Style(
		style.Height(38), style.NoShrink(true), style.Padding(0, 8), style.Gap(5),
		style.Background(p.Card), style.BorderColor(p.Divider), style.Align(style.Center),
		style.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		// 左侧：标签区（弹性缩放 + 超出最小宽度后横向滚动）与固定不裁切的「+ 新建 / ▾」按钮组
		ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(4), style.Align(style.Center)).Children(func() {
			ui.Show(func() bool {
				m.sidebarRev.Track()
				m.mainRev.Track()
				return len(m.ws.Sessions) == 0
			}, func() {
				ui.Row().Style(style.Padding(0, 4), style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(i18n.T("t_nav_module_terminal")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
				})
			})

			ui.Show(func() bool {
				m.sidebarRev.Track()
				m.mainRev.Track()
				return len(m.ws.Sessions) > 0
			}, func() {
				tabScroll := ui.NewScrollState()
				ui.ScrollView().Key("term-tabs-scroll").TrackScroll(tabScroll).Style(
					style.Direction(style.Horizontal), style.Overflow(style.ScrollX),
					style.Shrink(1), style.MinWidth(0), style.Height(34), style.Align(style.Center),
				).OnScroll(func(ev ui.ScrollEvent) bool {
					if ev.DX == 0 && ev.DY != 0 && tabScroll.MaxX() > 0 {
						next := max(float32(0), min(tabScroll.MaxX(), tabScroll.X()+ev.DY))
						tabScroll.ScrollTo(next, 0)
						return true
					}
					return false
				}).Children(func() {
					ui.Row().Key("term-tabs-row").Style(
						style.Height(34), style.Gap(3), style.Align(style.Center),
					).Children(func() {
						ui.For(sessionIDs, func(id string) string { return id }, func(sessID string) {
							m.renderTerminalTopTabItem(p, sessID)
						})
					})
				})
			})

			// 「+ 新建」默认 Shell + 「▾」选择环境始终保持在标签栏可见区域内，绝不被多标签挤出视口
			ui.Row().Key("term-tab-new-group").Style(style.Gap(2), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				newBtn := ui.ButtonBase().Key("term-tab-new").Style(
					style.Height(26), style.Padding(0, 8), style.Radius(6),
					style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
					style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border),
					style.Hover(style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder)),
				).Label(i18n.T("t_terminal_action_new_default_tip"))
				newBtn.Children(func() {
					ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(i18n.T("t_terminal_tab_new_short")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
				})
				newBtn.OnFileDrop(func(files []string) {
					m.openTerminalForDroppedFiles(files)
					m.bumpSessionsAndChrome()
				})
				newBtn.OnClick(func() {
					m.openDefaultTerminalSession()
				})

				pickBtn := ui.ButtonBase().Key("term-tab-new-menu").Style(
					uikit.SizeAttr(24, 26), style.Radius(6), style.Align(style.Center), style.Justify(style.Center),
					style.Cursor(style.CursorPointer), style.NoShrink(true),
					style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border),
					style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)),
				).Label(i18n.T("t_terminal_action_pick_profile_tip"))
				pickBtn.Children(func() {
					ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.TextSecondary))
				})
				pickBtn.Menu(func(menu *ui.Menu) {
					m.buildProfileLaunchMenu(menu, p, false, 0)
				})
			})

			ui.Show(func() bool {
				m.mainRev.Track()
				return m.ws.GridMode
			}, func() {
				uikit.RenderPillButton(p, "term-grid-exit", uikit.IconGrid, i18n.T("t_termcmd_action_single_mode"), true, func() {
					m.ToggleTerminalGridMode()
					m.bumpSidebar()
					m.bumpMain()
				})
			})
		})

		// 右侧精简文字标签控制组：查找 / 分屏 / 外观 / 侧栏 / 更多（进阶工作流全收纳在侧栏与更多菜单内）
		ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Show(func() bool {
				m.mainRev.Track()
				m.sidebarRev.Track()
				return m.activeTerminalSession() != nil && !m.ws.GridMode
			}, func() {
				renderTermTinyBtnReactive(p, "term-find-btn",
					func() *ui.SVG { return uikit.IconSearch },
					func() string { return i18n.T("t_terminal_tab_find_short") },
					func() bool {
						m.mainRev.Track()
						if cur := m.activeTerminalSession(); cur != nil {
							return cur.searchOpenSignal().Get()
						}
						return false
					},
					func() {
						if cur := m.activeTerminalSession(); cur != nil {
							if cur.SearchOpen {
								m.closeSessionSearch(cur)
							} else {
								m.openSessionSearch(cur)
							}
						}
						uikit.MarkScopedUpdate()
					})

				// 分屏组合按钮：左半一键默认左右分屏，右半 ▾ 可选上下分屏、任意 Windows/WSL/SSH 环境分屏与布局微调
				ui.Row().Key("term-split-grp").Style(
					style.Height(24), style.Radius(6), style.Align(style.Center), style.Overflow(style.Clip), style.NoShrink(true),
					style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border),
				).Children(func() {
					splitDefaultBtn := ui.ButtonBase().Key("term-split-default").Style(
						style.Height(22), style.Padding(0, 6, 0, 7),
						style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
						style.Hover(style.Background(p.CardHover)),
					).Label(i18n.T("t_terminal_tab_split_short"))
					splitDefaultBtn.Children(func() {
						ui.Icon(uikit.IconSplitH).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextSecondary), style.NoShrink(true))
						ui.Text(i18n.T("t_terminal_tab_split_short")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
					})
					splitDefaultBtn.OnClick(func() {
						if err := m.SplitActiveTerminalPane(termkit.SplitHorizontal, ""); err != nil {
							m.toast(i18n.T("t_terminal_toast_split_h_failed"), i18n.FormatError(err), "error")
						}
						m.bumpSessionsAndChrome()
					})

					ui.Box().Style(style.Width(1), style.Height(13), style.Background(p.Divider), style.NoShrink(true))

					splitBtn := ui.ButtonBase().Key("term-split-menu").Style(
						style.Height(22), style.Padding(0, 5),
						style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer), style.NoShrink(true),
						style.Hover(style.Background(p.CardHover)),
					).Label(i18n.T("t_codews_dock_split_env_aria"))
					splitBtn.Children(func() {
						ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.TextMuted), style.NoShrink(true))
					})
					splitBtn.Menu(func(menu *ui.Menu) {
						sess := m.activeTerminalSession()
						if sess == nil {
							return
						}
						menu.Item(i18n.T("t_terminal_menu_split_h")).Icon(uikit.MenuIconForSVG(uikit.IconSplitH)).Shortcut(ui.Alt|ui.Shift, ui.KeyEqual).OnClick(func() {
							if err := m.SplitActiveTerminalPane(termkit.SplitHorizontal, ""); err != nil {
								m.toast(i18n.T("t_terminal_toast_split_h_failed"), i18n.FormatError(err), "error")
							}
							m.bumpSessionsAndChrome()
						})
						menu.Item(i18n.T("t_terminal_menu_split_v")).Icon(uikit.MenuIconForSVG(uikit.IconSplitV)).Shortcut(ui.Alt|ui.Shift, ui.KeyMinus).OnClick(func() {
							if err := m.SplitActiveTerminalPane(termkit.SplitVertical, ""); err != nil {
								m.toast(i18n.T("t_terminal_toast_split_v_failed"), i18n.FormatError(err), "error")
							}
							m.bumpSessionsAndChrome()
						})
						menu.Separator()
						menu.Submenu(i18n.T("t_terminal_menu_split_h_profile"), func(sub *ui.Menu) {
							m.buildProfileLaunchMenu(sub, p, true, termkit.SplitHorizontal)
						}).Icon(uikit.MenuIconForSVG(uikit.IconSplitH))
						menu.Submenu(i18n.T("t_terminal_menu_split_v_profile"), func(sub *ui.Menu) {
							m.buildProfileLaunchMenu(sub, p, true, termkit.SplitVertical)
						}).Icon(uikit.MenuIconForSVG(uikit.IconSplitV))
						if sess.paneCount() > 1 {
							menu.Separator()
							zoomLbl := i18n.T("t_term_act_zoom")
							if sess.ZoomedPaneID != "" {
								zoomLbl = i18n.T("t_term_act_unzoom")
							}
							menu.Item(zoomLbl).Icon(uikit.MenuIconForSVG(uikit.IconMaximize)).OnClick(m.mainRev.Action(func() {
								m.ToggleActivePaneZoom(sess)
							}))
							menu.Item(i18n.T("t_term_act_flip_split")).Icon(uikit.MenuIconForSVG(uikit.IconSwitch)).OnClick(m.mainRev.Action(func() {
								m.FlipActiveSplitOrientation(sess)
							}))
							menu.Item(i18n.T("t_term_act_swap_pane")).Icon(uikit.MenuIconForSVG(uikit.IconSwitch)).OnClick(m.mainRev.Action(func() {
								m.SwapActivePaneWithDirection(sess, "")
							}))
							menu.Item(i18n.T("t_term_act_move_pane_new")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(func() {
								_ = m.MoveActivePaneToNewTab(sess)
								m.bumpSessionsAndChrome()
							})
						}
						menu.Separator()
						menu.Item(i18n.T("t_term_act_duplicate_session")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(func() {
							_, _ = m.DuplicateActiveSession(sess)
							m.bumpSessionsAndChrome()
						})
					})
				})
			})

			ui.Show(func() bool {
				m.mainRev.Track()
				m.sidebarRev.Track()
				return m.activeTerminalSession() != nil && !m.ws.GridMode
			}, func() {
				renderTermTinyBtn(p, "term-float-btn", uikit.IconExternalLink, i18n.T("t_terminal_tab_float_short"), false, func() {
					if cur := m.activeTerminalSession(); cur != nil {
						_ = m.TearOutSession(cur.ID)
					}
				})
			})

			ui.Show(func() bool {
				m.tearoutRev.Track()
				m.mainRev.Track()
				return len(m.ws.TearOutWindows) > 0
			}, func() {
				fltBtn := ui.ButtonBase().Key("term-floating-list").Style(
					style.Height(24), style.Padding(0, 7), style.Radius(6),
					style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
					style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder),
					style.Hover(style.Background(p.CardHover)),
				).Label(i18n.T("t_term_act_tear_out"))
				fltBtn.Children(func() {
					ui.Icon(uikit.IconMonitor).Style(uikit.SizeAttr(11, 11), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(func() string {
						m.tearoutRev.Track()
						m.mainRev.Track()
						return i18n.Tf("t_term_floating_count_badge", i18n.Args{"count": len(m.ws.TearOutWindows)})
					}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
				})
				fltBtn.Menu(func(menu *ui.Menu) {
					for _, tid := range m.sortedTearOutIDs() {
						idCopy := tid
						title := idCopy
						if entry := m.ws.TearOutWindows[idCopy]; entry != nil && entry.Session != nil {
							title = entry.Session.displayTitle()
						}
						menu.Item(title).Icon(uikit.MenuIconForSVG(uikit.IconMonitor)).OnClick(func() {
							m.FocusTearOutWindow(idCopy)
						})
					}
					menu.Separator()
					menu.Item(i18n.T("t_term_reattach_all")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).OnClick(func() {
						m.ReattachAllTearOutSessions()
					})
				})
			})

			renderTermTinyBtnReactive(p, "term-style-drawer",
				func() *ui.SVG { return uikit.IconPalette },
				func() string { return i18n.T("t_terminal_tab_appearance_short") },
				func() bool {
					m.appearRev.Track()
					return m.ws.Appearance.Open
				},
				func() {
					if m.ws.Appearance.Open {
						m.ws.Appearance.Open = false
						m.bumpAppear()
						m.bumpMain()
					} else {
						m.OpenTerminalAppearanceDrawer(0)
						m.bumpAppear()
						m.bumpMain()
					}
				})

			renderTermTinyBtnReactive(p, "term-toggle-side",
				func() *ui.SVG { return uikit.IconSidebar },
				func() string { return i18n.T("t_terminal_tab_sidebar_short") },
				func() bool {
					m.sidebarRev.Track()
					m.mainRev.Track()
					return m.cfg().Terminal.ShowSidebar
				},
				func() {
					next := !m.cfg().Terminal.ShowSidebar
					m.updateCfg(func(ac *appcfg.Config) {
						ac.Terminal.ShowSidebar = next
						ac.Terminal.SidebarCollapsed = !next
						ac.Terminal.SidebarPrefSet = true
					})
					m.saveConfigAsync()
					m.bumpSidebar()
					m.bumpMain()
				})

			moreBtn := ui.ButtonBase().Key("term-more-menu").Style(
				style.Height(24), style.Padding(0, 7), style.Radius(6),
				style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
				style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border),
				style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)),
			).Label(i18n.T("t_terminal_tab_more_short"))
			moreBtn.Children(func() {
				ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(11.5, 11.5), style.TextColor(p.TextSecondary), style.NoShrink(true))
				ui.Text(i18n.T("t_terminal_tab_more_short")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
			})
			moreBtn.Menu(func(menu *ui.Menu) {
				sess := m.activeTerminalSession()
				lp := m.ensureLocalParity()
				if sess != nil {
					ap := sess.activePane()
					if ap != nil {
						if dir := ap.currentDir(); dir != "" {
							menu.Item(i18n.T("t_terminal_menu_copy_dir")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(func() {
								m.copyToClipboard(dir)
								m.toast(i18n.T("t_terminal_toast_dir_copied"), m.maskPath(dir), "info")
							})
						}
					}
					menu.Item(i18n.T("t_term_act_open_cwd")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(func() {
						m.OpenActivePaneCWD(ap)
					})
					menu.Item(i18n.T("t_termcmd_menu_open_vscode_dir")).Icon(uikit.MenuIconForTool("vscode")).OnClick(func() {
						_ = m.OpenActiveTerminalInVSCode()
					})
					menu.Separator()
					menu.Item(i18n.T("t_terminal_menu_parity_toolbar")).Icon(uikit.MenuIconForSVG(uikit.IconSliders)).Checked(lp.ToolbarOpen).OnClick(func() {
						lp.ToolbarOpen = !lp.ToolbarOpen
						m.bumpMain()
					})
					menu.Item(i18n.T("t_cmdguide_btn_drawer_short")).Icon(uikit.MenuIconForSVG(uikit.IconBook)).Checked(m.isCommandGuideDrawerOpen()).OnClick(func() {
						m.toggleCommandGuideDrawer()
						m.bumpMain()
					})
					menu.Separator()
					menu.Item(i18n.T("t_terminal_copy_all_short")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).Shortcut(ui.Ctrl|ui.Shift, ui.KeyA).OnClick(func() {
						m.copyTerminalPaneAllText(ap)
					})
					menu.Item(i18n.T("t_term_act_copy_html")).Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).OnClick(func() {
						m.CopyActivePaneRichText(ap)
					})
					menu.Item(i18n.T("t_term_act_copy_ansi")).Icon(uikit.MenuIconForSVG(uikit.IconCode)).OnClick(func() {
						m.CopyActivePaneANSI(ap)
					})
					menu.Item(i18n.T("t_term_act_copy_last_output")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(func() {
						m.CopyLastCommandOutput(ap)
					})
					menu.Item(i18n.T("t_term_act_export_buf")).Icon(uikit.MenuIconForSVG(uikit.IconSave)).OnClick(func() {
						m.ExportActivePaneBuffer(ap)
					})
					menu.Item(i18n.T("t_term_act_paste_image_path")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).Disabled(ap == nil || ap.ReadOnly).OnClick(func() {
						m.pasteTerminalClipboardImageChoosePath(ap)
					})
					menu.Separator()
					menu.Item(i18n.T("t_terminal_menu_open_ext_wt")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(func() {
						if err := m.OpenPaneInExternalWT(sess, ap, ""); err != nil {
							m.toast(i18n.T("t_terminal_toast_pop_wt_failed"), i18n.FormatError(err), "error")
						} else {
							m.toast(i18n.T("t_terminal_toast_opened_ext_wt"), sess.displayTitle(), "success")
						}
					})
					menu.Item(i18n.T("t_terminal_menu_ext_wt_split_h")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(func() {
						_ = m.OpenPaneInExternalWT(sess, ap, "horizontal")
					})
					menu.Item(i18n.T("t_terminal_menu_ext_wt_split_v")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(func() {
						_ = m.OpenPaneInExternalWT(sess, ap, "vertical")
					})
					menu.Item(i18n.T("t_term_act_tear_out")).Icon(uikit.MenuIconForSVG(uikit.IconMonitor)).OnClick(func() {
						_ = m.TearOutSession(sess.ID)
					})
					menu.Item(i18n.T("t_term_hist_title")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).Shortcut(ui.Ctrl|ui.Shift, ui.KeyH).OnClick(func() {
						m.OpenCommandHistoryModal(sess, ap)
					})
					menu.Item(i18n.T("t_term_act_mru_switcher")).Icon(uikit.MenuIconForSVG(uikit.IconList)).OnClick(m.modalRev.Action(func() {
						m.openMRUSwitcher(1)
					}))
					if m.ClosedTerminalHistoryCount() > 0 {
						menu.Item(i18n.T("t_term_btn_undo_closed")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).Shortcut(ui.Ctrl|ui.Shift, ui.KeyT).OnClick(func() {
							m.RestoreLastClosedTerminalWithToast()
							m.bumpSessionsAndChrome()
						})
					}
					menu.Separator()
					menu.Item(i18n.T("t_terminal_menu_clear_screen")).Icon(uikit.MenuIconForSVG(uikit.IconEraser)).Shortcut(ui.Ctrl|ui.Shift, ui.KeyK).OnClick(func() {
						if ap != nil && ap.Term != nil {
							ap.clearTerminalScreen()
						}
					})
					menu.Item(i18n.T("t_term_act_clear_scrollback")).Icon(uikit.MenuIconForSVG(uikit.IconEraser)).OnClick(func() {
						m.ClearActivePaneScrollback(ap)
					})
					menu.Item(i18n.T("t_term_btn_restart_keep")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(func() {
						if ap != nil {
							if err := m.RestartTerminalPaneInPlace(sess.ID, ap.ID); err != nil {
								m.toast(i18n.T("t_terminal_toast_restart_failed"), i18n.FormatError(err), "error")
							}
							m.bumpSessionsAndChrome()
						}
					})
					menu.Item(i18n.T("t_terminal_menu_restart_pane")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(func() {
						if ap != nil {
							if err := m.RestartTerminalPane(sess.ID, ap.ID); err != nil {
								m.toast(i18n.T("t_terminal_toast_restart_failed"), i18n.FormatError(err), "error")
							}
							m.bumpSessionsAndChrome()
						}
					})
					menu.Separator()
				} else {
					menu.Item(i18n.T("t_terminal_menu_open_ext_wt")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(func() {
						if err := m.launchExternalTerminal(host.TerminalLaunchRequest{ForceExternal: true}); err != nil {
							m.toast(i18n.T("t_terminal_toast_open_wt_failed"), i18n.FormatError(err), "error")
						}
					})
					menu.Item(i18n.T("t_terminal_menu_resync_wt")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(func() {
						m.refreshTerminalProfiles()
						m.bumpSidebar()
						m.bumpMain()
					})
					menu.Separator()
				}

				menu.Item(i18n.T("t_term_act_shader_toggle")).Icon(uikit.MenuIconForSVG(uikit.IconSparkle)).OnClick(func() {
					m.CycleTerminalShader()
				})
				menu.Item(i18n.T("t_terminal_menu_focus_mode")).Icon(uikit.MenuIconForSVG(uikit.IconFocus)).Checked(m.ws.InFocusMode).OnClick(func() {
					m.ToggleTerminalFocusMode()
					m.bumpMain()
				})
				if wc, ok := host.UseService[host.WindowControlPort](m.host); ok && wc != nil {
					menu.Item(i18n.T("t_term_act_always_on_top")).Icon(uikit.MenuIconForSVG(uikit.IconPin)).Checked(wc.IsAlwaysOnTop()).OnClick(func() {
						wc.SetAlwaysOnTop(!wc.IsAlwaysOnTop())
					})
					menu.Item(i18n.T("t_term_act_fullscreen")).Icon(uikit.MenuIconForSVG(uikit.IconMaximize)).Checked(wc.IsFullScreen()).OnClick(func() {
						wc.ToggleFullScreen()
					})
				}

				// 进阶工作流（按需开启，不打扰日常纯粹终端使用）
				menu.Separator()
				menu.Submenu(i18n.T("t_terminal_menu_advanced_workflows"), func(sub *ui.Menu) {
					sub.Item(i18n.T("t_termcmd_menu_quick_agent_task")).Icon(uikit.MenuIconForSVG(uikit.IconBolt)).IconColor(p.Accent).OnClick(m.modalRev.Action(func() {
						m.OpenNewTaskModal(m.activeTerminalProjectID(), false)
					}))
					sub.Item(i18n.T("t_termcmd_action_batch_split_ellipsis")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Shortcut(ui.Ctrl|ui.Shift, ui.KeyB).OnClick(m.modalRev.Action(func() {
						m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
					}))
					sub.Item(i18n.T("t_terminal_sidebar_groups_toggle")).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).Checked(m.cfg().Terminal.SidebarShowGroups).OnClick(func() {
						next := !m.cfg().Terminal.SidebarShowGroups
						m.updateCfg(func(ac *appcfg.Config) {
							ac.Terminal.SidebarShowGroups = next
							if next {
								ac.Terminal.ShowSidebar = true
								ac.Terminal.SidebarCollapsed = false
								ac.Terminal.SidebarPrefSet = true
							}
						})
						m.saveConfigAsync()
						m.bumpSidebar()
						m.bumpMain()
					})
					sub.Item(i18n.T("t_termcmd_action_new_proj_group")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).OnClick(m.modalRev.Action(func() {
						m.OpenProjectModal("")
					}))
					sub.Separator()
					sub.Item(i18n.T("t_termcmd_action_grid_mode")).Icon(uikit.MenuIconForSVG(uikit.IconGrid)).Checked(m.ws.GridMode).OnClick(func() {
						m.ToggleTerminalGridMode()
						m.bumpSidebar()
						m.bumpMain()
					})
					sub.Item(i18n.T("t_termcmd_action_svc_drawer")).Icon(uikit.MenuIconForSVG(uikit.IconBottomPanel)).Checked(m.ws.ServiceDrawerOpen).OnClick(func() {
						m.ToggleServiceDrawer()
						m.bumpServicesAndChrome()
					})
					if sess != nil {
						sub.Separator()
						sub.Item(i18n.T("t_termcmd_menu_archive")).Icon(uikit.MenuIconForSVG(uikit.IconArchive)).OnClick(func() {
							m.ArchiveTerminalSession(sess.ID)
							m.bumpSessionsAndChrome()
						})
					}
				}).Icon(uikit.MenuIconForSVG(uikit.IconLayers))

				if sess != nil {
					ap := sess.activePane()
					menu.Separator()
					if sess.paneCount() > 1 {
						menu.Item(i18n.T("t_terminal_menu_close_pane")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().Shortcut(ui.Ctrl|ui.Shift, ui.KeyW).OnClick(func() {
							if ap != nil {
								m.CloseNativeTerminalPane(sess.ID, ap.ID)
								m.bumpSessionsAndChrome()
							}
						})
						menu.Item(i18n.T("t_term_act_close_others")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(func() {
							m.CloseOtherPanesInSession(sess)
							m.bumpSessionsAndChrome()
						})
					}
					menu.Item(i18n.T("t_terminal_menu_close_whole_session")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().OnClick(func() {
						m.CloseTerminalSession(sess.ID)
						m.bumpSessionsAndChrome()
					})
				}
			})
		})
	})
}

// renderTerminalMainArea 渲染原生终端主区域（统一顶部标签栏 + 空态快捷启动 / 单屏与分屏终端视口 + 按需工具条与底部服务抽屉）
func (m *Module) renderTerminalMainArea(p uikit.Palette) {
	type mainLayoutKey struct {
		drawerOpen bool
	}

	renderTopWorkspace := func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.Canvas)).Children(func() {
			m.renderTerminalTopTabBar(p)

			ui.DynamicOn(func() bool {
				m.mainRev.Track()
				m.sidebarRev.Track()
				return m.activeTerminalSession() != nil
			}, func(hasSess bool) {
				if !hasSess {
					m.renderTerminalEmptyState(p)
					return
				}

				ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
					ui.Shortcut(ui.Ctrl, ui.KeyF, func() {
						if m.ws.GridMode || m.isTerminalCtrlFUnbound() {
							return
						}
						if m.host != nil && m.host.Overlays() != nil && m.host.Overlays().HasBlockingModal() {
							return
						}
						if cur := m.activeTerminalSession(); cur != nil {
							m.openSessionSearch(cur)
						}
					})

					type parityBarKey struct {
						sessID string
						show   bool
					}
					ui.DynamicOn(func() parityBarKey {
						m.mainRev.Track()
						m.sidebarRev.Track()
						cur := m.activeTerminalSession()
						if cur == nil {
							return parityBarKey{}
						}
						return parityBarKey{
							sessID: cur.ID,
							show:   m.shouldShowLocalParityBar(cur),
						}
					}, func(k parityBarKey) {
						if !k.show || k.sessID == "" {
							return
						}
						if cur := m.findTerminalSession(k.sessID); cur != nil {
							m.renderLocalTerminalParityBar(p, cur)
						}
					})

					ui.Box().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Overflow(style.Clip)).Children(func() {
						ui.DynamicOn(func() string {
							m.mainRev.Track()
							m.sidebarRev.Track()
							m.appearRev.Track()
							if m.ws.GridMode {
								return "grid:" + m.terminalGridTreeKey(p.Dark)
							}
							cur := m.activeTerminalSession()
							if cur == nil {
								return "empty"
							}
							return "sess:" + m.terminalSessionTreeKey(cur, p.Dark)
						}, func(key string) {
							if strings.HasPrefix(key, "grid:") {
								m.renderTerminalMonitorGrid(p)
								return
							}
							cur := m.activeTerminalSession()
							if cur == nil {
								return
							}
							if cur.ZoomedPaneID != "" && cur.Panes[cur.ZoomedPaneID] != nil {
								m.renderTerminalPaneView(p, cur, cur.Panes[cur.ZoomedPaneID], true)
							} else if cur.Root != nil {
								m.renderTerminalSplitNode(p, cur, cur.Root)
							}
						})

						// 悬浮查找卡位于视口 Box 顶层（终端视图之后），打开/关闭绝不改变终端视口尺寸
						ui.DynamicOn(func() string {
							m.mainRev.Track()
							m.sidebarRev.Track()
							if m.ws.GridMode {
								return ""
							}
							cur := m.activeTerminalSession()
							if cur == nil {
								return ""
							}
							return cur.ID
						}, func(sessID string) {
							if sessID == "" {
								return
							}
							if cur := m.findTerminalSession(sessID); cur != nil {
								m.renderSessionFloatingFindOverlay(p, cur, "main")
							}
						})
					})
				})
			})
		})
	}

	ui.DynamicOn(func() mainLayoutKey {
		m.cmdRev.Track()
		return mainLayoutKey{
			drawerOpen: m.ws.ServiceDrawerOpen,
		}
	}, func(k mainLayoutKey) {
		if !k.drawerOpen {
			renderTopWorkspace()
			return
		}

		cfg := m.cfg()
		drawerPct := cfg.Terminal.ServiceDrawerPercent
		if !(drawerPct > 0) {
			drawerPct = 34
		} else if drawerPct < 1 {
			drawerPct = 1
		} else if drawerPct > 99 {
			drawerPct = 99
		}
		drawerPctSig := uikit.BindFloat32(&drawerPct, func(pct float32) {
			m.updateCfg(func(ac *appcfg.Config) {
				ac.Terminal.ServiceDrawerPercent = pct
			})
			m.saveConfigAsync()
		})
		ui.SplitVerticalPercent(
			drawerPctSig,
			renderTopWorkspace,
			func() { m.renderTerminalServiceDrawer(p) },
		).Second().Limits(ui.SplitLimits{
			FirstMin:  160,
			SecondMin: 88,
		}).Reset(34).Key("term-svc-drawer-split").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
	})
}

func (m *Module) terminalVisualMountFingerprint(dark bool) string {
	tc := m.cfg().Terminal
	return fmt.Sprintf("d=%t|sh=%s|bg=%s|st=%s|bo=%.2f|sbm=%s|sbw=%d|sbs=%s|sbt=%s",
		dark,
		tc.NormalizedShaderPreset(),
		tc.BackgroundImagePath,
		tc.NormalizedBackgroundImageStretch(),
		tc.EffectiveBackgroundImageOpacity(),
		tc.NormalizedScrollbarMode(),
		tc.EffectiveScrollbarWidth(),
		tc.NormalizedScrollbarStyle(),
		tc.NormalizedScrollbarTrack(),
	)
}

func appendSplitTreeKey(b *strings.Builder, sess *terminalSession, node *termkit.SplitNode) {
	if node == nil {
		b.WriteString("nil;")
		return
	}
	if node.IsLeaf() {
		b.WriteString("L:")
		b.WriteString(node.PaneID)
		if p := sess.Panes[node.PaneID]; p != nil {
			fmt.Fprintf(b, "@%p:%t;", p.Term, p.LazyPending)
		} else {
			b.WriteString("@nil;")
		}
		return
	}
	fmt.Fprintf(b, "S:%d:%p(", node.Axis, node)
	appendSplitTreeKey(b, sess, node.First)
	b.WriteByte(',')
	appendSplitTreeKey(b, sess, node.Second)
	b.WriteString(");")
}

func (m *Module) terminalSessionTreeKey(sess *terminalSession, dark bool) string {
	if sess == nil {
		return "nil"
	}
	var b strings.Builder
	b.Grow(160)
	b.WriteString(sess.ID)
	b.WriteByte('|')
	b.WriteString(sess.ZoomedPaneID)
	b.WriteByte('|')
	if sess.ZoomedPaneID != "" {
		if zp := sess.Panes[sess.ZoomedPaneID]; zp != nil {
			fmt.Fprintf(&b, "Z:%s@%p:%t|", zp.ID, zp.Term, zp.LazyPending)
		}
	} else {
		appendSplitTreeKey(&b, sess, sess.Root)
	}
	b.WriteString(m.terminalVisualMountFingerprint(dark))
	return b.String()
}

func (m *Module) terminalGridTreeKey(dark bool) string {
	sessions := m.resolvedGridSessions()
	var b strings.Builder
	b.Grow(160)
	fmt.Fprintf(&b, "n=%d|", len(sessions))
	for _, s := range sessions {
		if s == nil {
			continue
		}
		b.WriteString(s.ID)
		if ap := s.activePane(); ap != nil {
			fmt.Fprintf(&b, ":%s@%p;", ap.ID, ap.Term)
		} else {
			b.WriteString(":nil;")
		}
	}
	b.WriteString(m.terminalVisualMountFingerprint(dark))
	return b.String()
}

// renderSessionFloatingFindOverlay 在终端视口右上角渲染 Windows Terminal 风格悬浮查找卡（不挤压终端视口尺寸）。
func (m *Module) renderSessionFloatingFindOverlay(p uikit.Palette, sess *terminalSession, keyPrefix string) {
	if sess == nil {
		return
	}
	openSig := sess.searchOpenSignal()
	qSig := sess.searchQuerySignal()
	stSig := sess.searchStatusSignal()

	ui.Show(openSig, func() {
		firstWatch := true
		ui.Watch(qSig.Get, func(q, _ string) {
			if firstWatch {
				firstWatch = false
				return
			}
			sess.SearchQuery = q
			m.syncSessionSearchToActivePane(sess)
		})

		statusText := func() string {
			q := qSig.Get()
			if q == "" {
				return ""
			}
			st := stSig.Get()
			if st.Total > 0 {
				return i18n.Tf("t_codews_find_count", i18n.Args{"cur": st.Selected, "total": st.Total})
			}
			if st.Searching {
				return i18n.T("t_terminal_search_searching")
			}
			return i18n.T("t_codews_find_no_match")
		}
		statusIsEmpty := func() bool {
			q := qSig.Get()
			if q == "" {
				return false
			}
			st := stSig.Get()
			return st.Total == 0 && !st.Searching
		}

		card := uikit.RenderFloatingFindOverlay(p, uikit.FloatingFindBarProps{
			Key:           keyPrefix + "-" + sess.ID,
			Query:         qSig,
			InputRef:      &sess.SearchInput,
			Placeholder:   i18n.T("t_terminal_search_placeholder"),
			AriaLabel:     i18n.T("t_terminal_search_label"),
			StatusText:    statusText,
			StatusIsEmpty: statusIsEmpty,
			PrevLabel:     i18n.T("t_codews_find_prev"),
			NextLabel:     i18n.T("t_codews_find_next"),
			CloseTip:      i18n.T("t_common_close_esc"),
			TopOffset:     8,
			RightOffset:   18,
			ZIndex:        18,
			OnPrev: func() {
				if ap := sess.activePane(); ap != nil && ap.Term != nil {
					if q := qSig.Peek(); q != "" {
						ap.Term.Search(q)
						ap.Term.SearchPrevious()
						st := ap.Term.SearchStatus()
						ap.setSearchStatus(st)
						stSig.Set(st)
					}
				}
			},
			OnNext: func() {
				if ap := sess.activePane(); ap != nil && ap.Term != nil {
					if q := qSig.Peek(); q != "" {
						ap.Term.Search(q)
						ap.Term.SearchNext()
						st := ap.Term.SearchStatus()
						ap.setSearchStatus(st)
						stSig.Set(st)
					}
				}
			},
			OnClose: func() {
				m.closeSessionSearch(sess)
			},
		})
		card.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods == ui.Ctrl && k.Key == ui.KeyF {
				m.focusAndSelectSessionSearch(sess)
				return true
			}
			return false
		})
		if sess.SearchInput != nil {
			if q := qSig.Peek(); q != "" {
				sess.SearchInput.SetTextSelection(0, utf8.RuneCountInString(q))
			}
		}
	})
}

func (m *Module) renderTerminalSplitNode(p uikit.Palette, sess *terminalSession, node *termkit.SplitNode) {
	if node == nil {
		return
	}
	if node.IsLeaf() {
		pane := sess.Panes[node.PaneID]
		if pane == nil {
			return
		}
		m.renderTerminalPaneView(p, sess, pane, sess.paneCount() > 1)
		return
	}

	if node.Ratio < 15 || node.Ratio > 85 {
		node.Ratio = 50
	}
	key := fmt.Sprintf("tsplit-%s-%p", sess.ID, node)
	ratioSig := uikit.BindFloat32(&node.Ratio)
	firstFn := func() { m.renderTerminalSplitNode(p, sess, node.First) }
	secondFn := func() { m.renderTerminalSplitNode(p, sess, node.Second) }

	if node.Axis == termkit.SplitHorizontal {
		ui.SplitPercent(ratioSig, firstFn, secondFn).
			Limits(ui.SplitLimits{FirstMin: 180, SecondMin: 180}).
			Reset(50).Key(key).Style(style.Width(style.Fill), style.Height(style.Fill))
	} else {
		ui.SplitVerticalPercent(ratioSig, firstFn, secondFn).
			Limits(ui.SplitLimits{FirstMin: 110, SecondMin: 110}).
			Reset(50).Key(key).Style(style.Width(style.Fill), style.Height(style.Fill))
	}
}

func (m *Module) renderTerminalPaneView(p uikit.Palette, sess *terminalSession, pane *terminalPane, multiPane bool) {
	cfg := m.cfg()

	boxAttrs := []style.Attr{
		style.Width(style.Fill),
		style.Height(style.Fill),
		style.Background(func() style.Color {
			m.appearRev.Track()
			m.mainRev.Track()
			return m.activeTerminalBackground(p.Dark)
		}),
		style.Overflow(style.Clip),
	}
	if multiPane {
		boxAttrs = append(boxAttrs,
			style.BorderWidth(1.5),
			style.BorderColor(func() style.Color {
				m.mainRev.Track()
				if sess.ActivePaneID == pane.ID {
					return p.Accent
				}
				return p.Divider
			}),
		)
	}

	box := ui.Column().Key("tpane-"+pane.ID).Style(boxAttrs...)
	box.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerPress {
			return
		}
		changed := false
		if sess.ActivePaneID != pane.ID {
			recordPaneFocusMRU(sess, sess.ActivePaneID)
			sess.ActivePaneID = pane.ID
			recordPaneFocusMRU(sess, pane.ID)
			m.syncSessionSearchToActivePane(sess)
			changed = true
		}
		if pane.Term != nil && pane.ViewHandle.Valid() {
			pane.ViewHandle.Focus()
		}
		if changed {
			m.bumpMain()
			m.bumpQuake()
			m.bumpTearout()
		}
	})

	box.Children(func() {
		if multiPane {
			ui.Row().Unselectable().Style(
				style.Height(26), style.NoShrink(true), style.Padding(0, 8), style.Gap(6),
				style.Background(func() style.Color {
					m.mainRev.Track()
					if sess.ActivePaneID == pane.ID {
						return p.CardSelected
					}
					return p.SurfaceSub
				}),
				style.BorderColor(p.Divider), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0),
			).Children(func() {
				ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(func() style.Color {
					m.mainRev.Track()
					if sess.ActivePaneID == pane.ID {
						return p.Accent
					}
					if pane.Running && !pane.Exited {
						return p.Success
					}
					return p.TextMuted
				}), style.NoShrink(true))

				ui.Text(func() string {
					m.mainRev.Track()
					return pane.displayTitle()
				}).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))

				type paneBadgesKey struct {
					elevated    bool
					readOnly    bool
					broadcast   bool
					zoomed      bool
					progState   termkit.ProgressState
					progPercent int
					hasLastExit bool
					lastExit    int
				}
				ui.DynamicOn(func() paneBadgesKey {
					m.mainRev.Track()
					return paneBadgesKey{
						elevated:    pane.Elevated,
						readOnly:    pane.ReadOnly,
						broadcast:   sess.Broadcast && !pane.IsDebugTap,
						zoomed:      sess.ZoomedPaneID == pane.ID,
						progState:   pane.Progress.State,
						progPercent: pane.Progress.Percent,
						hasLastExit: pane.HasLastCmdExit,
						lastExit:    pane.LastCmdExit,
					}
				}, func(k paneBadgesKey) {
					if k.elevated {
						uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_term_badge_admin"))
					}
					if k.readOnly {
						uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_term_badge_readonly"))
					}
					if k.broadcast {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_term_badge_broadcast"))
					}
					if k.zoomed {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_term_badge_zoom"))
					}
					if k.progState != termkit.ProgressCleared {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.Tf("t_term_badge_progress", i18n.Args{"percent": k.progPercent}))
					} else if k.hasLastExit {
						if k.lastExit == 0 {
							uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_term_badge_exit_ok"))
						} else {
							uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.Tf("t_term_badge_exit_err", i18n.Args{"code": k.lastExit}))
						}
					}
				})

				ui.Show(func() bool {
					m.mainRev.Track()
					return shortenTerminalDir(pane) != ""
				}, func() {
					ui.Text("·").Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.NoShrink(true))
				})
				ui.Text(func() string {
					m.mainRev.Track()
					return shortenTerminalDir(pane)
				}).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)

				m.renderMiniPaneBtn(p, "pcopy-"+pane.ID, uikit.IconCopy, i18n.T("t_terminal_copy_all_short"), func() {
					m.copyTerminalPaneAllText(pane)
					uikit.MarkScopedUpdate()
				})
				m.renderMiniPaneBtn(p, "pwt-"+pane.ID, uikit.IconExternalLink, i18n.T("t_terminal_pane_open_ext_wt_tip"), func() {
					_ = m.OpenPaneInExternalWT(sess, pane, "")
					uikit.MarkScopedUpdate()
				})
				m.renderMiniPaneBtn(p, "pcls-"+pane.ID, uikit.IconClose, i18n.T("t_terminal_pane_close_tip"), func() {
					m.CloseNativeTerminalPane(sess.ID, pane.ID)
					m.bumpSessionsAndChrome()
				})
			})
		}

		ui.Show(func() bool {
			m.mainRev.Track()
			return pane.Exited
		}, func() {
			ui.Row().Unselectable().Style(style.Height(30), style.NoShrink(true), style.Padding(0, 10), style.Gap(8), style.Background(p.WarningSoft), style.BorderColor(p.Warning.Alpha(0.3)), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Text(func() string {
					m.mainRev.Track()
					if pane.ErrorMsg != "" {
						return i18n.Tf("t_terminal_pane_start_failed", i18n.Args{"err": pane.ErrorMsg})
					}
					return i18n.Tf("t_terminal_pane_exited_with_code", i18n.Args{"code": pane.ExitCode})
				}).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(500))), style.TextColor(p.Warning), style.Grow(1), style.SingleLine(true))
				if !sess.IsService {
					uikit.RenderPillButton(p, "parc-exit-"+pane.ID, uikit.IconArchive, i18n.T("t_termcmd_action_archive_short"), false, func() {
						m.ArchiveTerminalSession(sess.ID)
						m.bumpSessionsAndChrome()
					})
				}
				if pane.Conn != nil && !pane.IsDebugTap {
					uikit.RenderPrimaryAction(p, "prestart-keep-"+pane.ID, uikit.IconRefresh, i18n.T("t_term_btn_restart_keep"), func() {
						if err := m.RestartTerminalPaneInPlace(sess.ID, pane.ID); err != nil {
							m.toast(i18n.T("t_terminal_toast_restart_failed_short"), i18n.FormatError(err), "error")
						}
						m.bumpSessionsAndChrome()
					})
				}
				uikit.RenderPillButton(p, "prestart-"+pane.ID, uikit.IconRefresh, i18n.T("t_terminal_action_restart"), false, func() {
					if err := m.RestartTerminalPane(sess.ID, pane.ID); err != nil {
						m.toast(i18n.T("t_terminal_toast_restart_failed_short"), i18n.FormatError(err), "error")
					}
					m.bumpSessionsAndChrome()
				})
				uikit.RenderPillButton(p, "pclose-exit-"+pane.ID, uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
					m.CloseNativeTerminalPane(sess.ID, pane.ID)
					m.bumpSessionsAndChrome()
				})
			})
		})

		if pane.Term != nil {
			viewport := ui.Box().Key("tvwrap-"+pane.ID).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Overflow(style.Clip))
			viewport.Children(func() {
				if bmp := m.resolveTerminalBackgroundImage(); bmp != nil {
					ui.Image(bmp).
						Fit(resolveBackgroundImageFit(cfg.Terminal.NormalizedBackgroundImageStretch())).
						Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Opacity(cfg.Terminal.EffectiveBackgroundImageOpacity())).
						PassThrough(true)
				}

				termHost := ui.Box().Key("tvfx-"+pane.ID).Style(style.Width(style.Fill), style.Height(style.Fill))
				if eff := uikit.TerminalShaderEffect(cfg.Terminal.NormalizedShaderPreset()); eff != nil {
					termHost.Effect(eff)
				}
				termHost.Children(func() {
					termtheme.RenderTerminalViewWithMount(
						"tview-"+pane.ID, pane.Term, &pane.ViewHandle,
						cfg.Terminal, m.activeTerminalForeground(p.Dark), p.Dark,
						pane.ScrollbarTracker, &m.scrollbarThemeCache, nil,
						func(tv ui.Element) {
							if pane.PendingFocus {
								pane.PendingFocus = false
								tv.AutoFocus()
							}
							firstFocus := true
							ui.Watch(tv.Focused, func(focused, _ bool) {
								if firstFocus {
									firstFocus = false
									return
								}
								if !focused {
									return
								}
								changed := false
								if !sess.TornOut && m.ws.Quake.Session != sess && m.ws.ActiveSessionID != sess.ID {
									m.ws.ActiveSessionID = sess.ID
									changed = true
								}
								if sess.ActivePaneID != pane.ID {
									recordPaneFocusMRU(sess, sess.ActivePaneID)
									sess.ActivePaneID = pane.ID
									recordPaneFocusMRU(sess, pane.ID)
									m.syncSessionSearchToActivePane(sess)
									changed = true
								}
								if sess.NeedsAttention {
									changed = true
								}
								m.MarkSessionSeen(sess)
								if changed {
									m.bumpSessionsAndChrome()
								}
							})
						},
					)
				})

				// 多分屏失焦柔和暗化遮罩
				ui.Show(func() bool {
					m.mainRev.Track()
					m.appearRev.Track()
					return multiPane && sess.ActivePaneID != pane.ID && m.cfg().Terminal.UnfocusedDimEnabled()
				}, func() {
					dimCol := style.RGBA(8, 12, 20, 48)
					if !p.Dark {
						dimCol = style.RGBA(240, 244, 250, 62)
					}
					ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(dimCol)).PassThrough(true)
				})

				// 220ms 柔和视觉响铃闪光
				ui.Show(func() bool {
					m.mainRev.Track()
					return !pane.BellFlashUntil.IsZero() && time.Now().Before(pane.BellFlashUntil)
				}, func() {
					ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Warning.Alpha(0.14))).PassThrough(true)
				})

				// 分屏/窗口调整 Cols×Rows 浮层
				type paneResizeKey struct {
					visible bool
					cols    int
					rows    int
				}
				ui.DynamicOn(func() paneResizeKey {
					m.mainRev.Track()
					cols, rows := pane.Term.Size()
					if cols <= 0 || rows <= 0 {
						return paneResizeKey{}
					}
					if pane.LastCols > 0 && pane.LastRows > 0 && (cols != pane.LastCols || rows != pane.LastRows) {
						pane.ResizedAt = time.Now()
					}
					pane.LastCols = cols
					pane.LastRows = rows
					if !pane.ResizedAt.IsZero() && time.Since(pane.ResizedAt) < 900*time.Millisecond {
						return paneResizeKey{visible: true, cols: cols, rows: rows}
					}
					return paneResizeKey{}
				}, func(k paneResizeKey) {
					if !k.visible {
						return
					}
					ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(9)).PassThrough(true).Children(func() {
						ui.Box().Style(style.Padding(5, 11), style.Radius(8), style.Background(p.Drawer.Alpha(0.92)), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Shadow(style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: 0, Color: p.ShadowCard})).Children(func() {
							ui.Text(i18n.Tf("t_term_resize_overlay", i18n.Args{"cols": k.cols, "rows": k.rows})).
								Style(style.Font(p.Mono()), style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.MonoFW(700))), style.TextColor(p.Text), style.SingleLine(true))
						})
					})
				})

				// 底部悬浮超链接预览条
				ui.DynamicOn(pane.hoverLinkSignal().Get, func(rawLink string) {
					if rawLink == "" {
						return
					}
					disp, idnWarn := termkit.FormatHoverLinkPreview(rawLink)
					if disp == "" {
						return
					}
					ui.Row().Style(style.Position(style.Absolute), style.Left(8), style.Bottom(8), style.MaxWidth(640), style.Padding(4, 9), style.Gap(6), style.Radius(7), style.Background(p.Drawer.Alpha(0.95)), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: 0, Color: p.ShadowCard}), style.Align(style.Center), style.ZIndex(10)).PassThrough(true).Children(func() {
						ui.Icon(uikit.IconLink).Style(uikit.SizeAttr(11, 11), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(disp).Style(style.Font(p.Mono()), style.FontSize(p.FS(10.5)), style.TextColor(p.Text), style.Shrink(1), style.SingleLine(true)).Direction(ui.LeftToRight)
						if idnWarn != "" {
							uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.Tf("t_term_link_idn_warn", i18n.Args{"punycode": idnWarn}))
						}
					})
				})
			})
			return
		}

		if pane.LazyPending {
			ui.Column().Key("tlazy-ph-"+pane.ID).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(18, 22), style.Gap(10), style.Align(style.Center), style.Justify(style.Center), style.Background(m.activeTerminalBackground(p.Dark))).Children(func() {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_term_lazy_badge"))
				ui.Text(pane.displayTitle()).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
				if dir := pane.currentDir(); dir != "" {
					ui.Text(m.maskPath(dir)).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
				}
				ui.Text(i18n.T("t_term_lazy_standby_desc")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
				uikit.RenderPrimaryAction(p, "tlazy-go-"+pane.ID, uikit.IconPlay, i18n.T("t_term_lazy_start_btn"), func() {
					m.materializeLazyTerminalPane(sess, pane)
				})
			})
			return
		}

		m.renderDemoTerminalCanvas(p, pane)
	})
}

func (m *Module) copyTerminalPaneAllText(pane *terminalPane) {
	if pane == nil {
		return
	}
	raw := ""
	if pane.Term != nil {
		raw = pane.Term.Text()
	} else if len(pane.DemoLines) > 0 {
		raw = strings.Join(pane.DemoLines, "\n")
	}
	cleaned := termkit.TrimTerminalCopyText(raw)
	if cleaned == "" {
		m.toast(i18n.T("t_terminal_copy_all_short"), i18n.T("t_terminal_copy_all_empty"), "info")
		return
	}
	m.copyToClipboard(cleaned)
	lines := strings.Count(cleaned, "\n") + 1
	m.toast(
		i18n.T("t_common_copied"),
		i18n.Tf("t_terminal_copy_all_toast", i18n.Args{"lines": lines}),
		"success",
	)
}

func (m *Module) renderDemoTerminalCanvas(p uikit.Palette, pane *terminalPane) {
	lightTh, darkTh := m.resolveTerminalThemes()
	th := lightTh
	if p.Dark {
		th = darkTh
	}
	fontSize := m.cfg().Terminal.FontSize
	if fontSize < 10 || fontSize > 24 {
		fontSize = appcfg.DefaultTerminalFontSize
	}

	ui.Column().Selectable().Direction(ui.LeftToRight).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(14, 16), style.Gap(6), style.Background(th.Background)).Children(func() {

		for i, line := range pane.DemoLines {
			fg := th.Foreground
			if i == 0 {
				fg = p.Accent
			} else if strings.HasPrefix(line, "$ ") || strings.HasPrefix(line, "PS ") {
				fg = p.Success
			} else if strings.Contains(line, "[Ready]") {
				fg = p.Warning
			}

			ui.Text(line).Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(fontSize), style.TextColor(fg)).Direction(ui.LeftToRight)
		}

		if pane.ErrorMsg != "" {

			ui.Text(i18n.Tf("t_terminal_demo_error_line", i18n.Args{"err": pane.ErrorMsg})).Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(12)), style.TextColor(p.Danger)).Direction(ui.LeftToRight)
		}
	})
}

func (m *Module) renderTerminalEmptyState(p uikit.Palette) {
	ui.ScrollView().Key("term-empty-scroll").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(28, 28), style.Gap(18), style.Align(style.Center)).Children(func() {
			ui.Column().Style(style.MaxWidth(720), style.Width(style.Fill), style.Gap(16)).Children(func() {
				heroCard := ui.Column().Key("empty-hero-drop").Style(style.Padding(18, 20), style.Radius(12), style.Gap(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 10, Spread: 0, Color: p.ShadowCard}))
				heroCard.OnFileDrop(func(files []string) {
					m.openTerminalForDroppedFiles(files)
					m.bumpSessionsAndChrome()
				})
				heroCard.Children(func() {
					ui.Row().Style(style.Gap(10), style.Align(style.Center)).Children(func() {
						ui.Box().Style(uikit.SizeAttr(36, 36), style.Radius(9), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
							ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(18, 18), style.TextColor(p.Accent))
						})
						ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
							ui.Text(i18n.T("t_nav_module_terminal")).Style(style.FontSize(p.FS(15)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
							ui.Text(i18n.T("t_terminal_pure_empty_desc")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
						})
					})

					ui.Row().Style(style.Gap(8), style.Padding(4, 0, 0, 0), style.Wrap(true)).Children(func() {
						defProf := m.defaultTerminalProfile()
						defLbl := i18n.Tf("t_terminal_empty_new_default_btn", i18n.Args{"profile": firstNonEmpty(defProf.Name, "PowerShell")})
						uikit.RenderPrimaryAction(p, "empty-new-default", uikit.IconPlus, defLbl, func() {
							m.openDefaultTerminalSession()
						})
						uikit.RenderPillButton(p, "empty-ext-wt", uikit.IconExternalLink, i18n.T("t_terminal_empty_ext_wt_btn"), false, func() {
							if err := m.launchExternalTerminal(host.TerminalLaunchRequest{ForceExternal: true}); err != nil {
								m.toast(i18n.T("t_terminal_toast_open_wt_failed"), i18n.FormatError(err), "error")
							}
							uikit.MarkScopedUpdate()
						})
						renderPillButtonReactive(p, "empty-open-appearance", uikit.IconPalette,
							func() string { return i18n.T("t_terminal_empty_appearance_btn") },
							func() bool {
								m.appearRev.Track()
								return m.ws.Appearance.Open
							},
							func() {
								m.OpenTerminalAppearanceDrawer(0)
								m.bumpAppear()
								m.bumpMain()
							})
					})
				})

				ui.Column().Style(style.Gap(8)).Children(func() {
					ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
						ui.Text(i18n.T("t_terminal_empty_profiles_heading")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
						uikit.RenderPillButton(p, "empty-rescan-wt", uikit.IconRefresh, i18n.T("t_terminal_action_resync"), false, func() {
							m.refreshTerminalProfiles()
							m.bumpSidebar()
							m.bumpMain()
						})
					})

					type emptyProfilesKey struct {
						count   int
						firstID string
						lastID  string
					}
					ui.DynamicOn(func() emptyProfilesKey {
						m.sidebarRev.Track()
						m.mainRev.Track()
						n := len(m.ws.Profiles)
						if n == 0 {
							return emptyProfilesKey{}
						}
						return emptyProfilesKey{
							count:   n,
							firstID: m.ws.Profiles[0].ID,
							lastID:  m.ws.Profiles[n-1].ID,
						}
					}, func(_ emptyProfilesKey) {
						ui.Row().Style(style.Gap(8), style.Wrap(true)).Children(func() {
							for _, prof := range m.ws.Profiles {
								pr := prof
								btn := ui.ButtonBase().Key("quick-prof-"+pr.ID).Style(
									style.Width(216), style.Padding(10, 12), style.Radius(9),
									style.Justify(style.Start), style.Align(style.Center), style.Gap(9), style.Cursor(style.CursorPointer),
									style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border),
									style.Hover(
										style.Background(p.CardHover),
										style.BorderColor(p.AccentBorder),
										style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: 0, Color: p.ShadowHover}),
									),
								).Label(pr.Name)
								btn.Children(func() {
									uikit.RenderOSIcon(p, firstNonEmpty(pr.OSFamily, "windows11"), 16, p.Accent)
									ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
										ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
											ui.Text(pr.Name).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
											if pr.IsDefault {
												uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_terminal_badge_default"))
											}
										})
										ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
											srcTag := i18n.T("t_terminal_profile_source_builtin")
											switch pr.Source {
											case "wt":
												srcTag = "Windows Terminal"
											case "wt_fragment":
												srcTag = "WT Fragment"
											case "vs":
												srcTag = "Visual Studio"
											case "ssh_config":
												srcTag = "OpenSSH"
											case "wsl":
												srcTag = i18n.T("t_terminal_profile_source_wsl")
											}

											ui.Text(srcTag).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true))
											renderTermTinyBtn(p, "prof-admin-"+pr.ID, uikit.IconShield, i18n.T("t_term_act_run_admin"), false, func() {
												m.LaunchProfileElevated(pr, "")
												uikit.MarkScopedUpdate()
											})
										})
									})
								})
								btn.OnClick(func() {
									if _, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{ProfileID: pr.ID}); err != nil {
										m.toast(i18n.T("t_terminal_toast_start_failed"), i18n.FormatError(err), "error")
									}
									m.bumpSessionsAndChrome()
								})
							}
						})
					})
				})

				ui.Row().Style(style.Padding(10, 14), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Gap(12), style.Wrap(true)).Children(func() {
					ui.Text(i18n.T("t_terminal_shortcut_new_tab")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
					ui.Text(i18n.T("t_terminal_shortcut_split_h")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
					ui.Text(i18n.T("t_terminal_shortcut_split_v")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
					ui.Text(i18n.T("t_terminal_shortcut_find")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
					ui.Text(i18n.T("t_terminal_shortcut_close_pane")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
				})
			})
		})
	})
}

func (m *Module) buildProfileLaunchMenuForSession(menu *ui.Menu, p uikit.Palette, sessID string, axis termkit.SplitAxis) {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	for _, prof := range m.ws.Profiles {
		pr := prof
		label := pr.Name
		if pr.IsDefault {
			label = i18n.Tf("t_terminal_menu_profile_default_suffix", i18n.Args{"name": pr.Name})
		}
		ico := uikit.MenuIconForShellProfile(pr.Kind, pr.Name, pr.Program, pr.OSFamily)
		menu.Item(label).ID("sprof-" + pr.ID).Icon(ico).OnClick(func() {
			if sessID != "" {
				m.SelectTerminalSession(sessID)
			}
			if err := m.SplitActiveTerminalPane(axis, pr.ID); err != nil {
				m.toast(i18n.T("t_terminal_toast_start_failed"), i18n.FormatError(err), "error")
			}
			m.bumpSessionsAndChrome()
		})
	}
}

func (m *Module) buildProfileLaunchMenu(menu *ui.Menu, p uikit.Palette, split bool, axis termkit.SplitAxis) {
	if len(m.ws.Profiles) == 0 {
		m.refreshTerminalProfiles()
	}
	for _, prof := range m.ws.Profiles {
		pr := prof
		label := pr.Name
		if pr.IsDefault {
			label = i18n.Tf("t_terminal_menu_profile_default_suffix", i18n.Args{"name": pr.Name})
		}
		ico := uikit.MenuIconForShellProfile(pr.Kind, pr.Name, pr.Program, pr.OSFamily)
		menu.Item(label).ID("prof-" + pr.ID).Icon(ico).OnClick(func() {
			var err error
			if split {
				err = m.SplitActiveTerminalPane(axis, pr.ID)
			} else {
				_, err = m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{ProfileID: pr.ID})
			}
			if err != nil {
				m.toast(i18n.T("t_terminal_toast_start_failed"), i18n.FormatError(err), "error")
			}
			m.bumpSessionsAndChrome()
		})
	}
	if !split {
		menu.Separator()
		menu.Submenu(i18n.T("t_term_act_run_admin"), func(sub *ui.Menu) {
			for _, prof := range m.ws.Profiles {
				pr := prof
				ico := uikit.MenuIconForShellProfile(pr.Kind, pr.Name, pr.Program, pr.OSFamily)
				sub.Item(pr.Name).ID("prof-admin-" + pr.ID).Icon(ico).OnClick(func() {
					m.LaunchProfileElevated(pr, "")
				})
			}
		}).Icon(uikit.MenuIconForSVG(uikit.IconShield))
		menu.Item(i18n.T("t_terminal_menu_open_ext_wt")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(func() {
			if err := m.launchExternalTerminal(host.TerminalLaunchRequest{ForceExternal: true}); err != nil {
				m.toast(i18n.T("t_terminal_toast_launch_ext_wt_failed"), i18n.FormatError(err), "error")
			}
		})
		menu.Item(i18n.T("t_terminal_menu_resync_wt")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(func() {
			m.refreshTerminalProfiles()
			m.bumpSidebar()
			m.bumpMain()
			m.toast(i18n.T("t_terminal_toast_resynced"), i18n.Tn("t_terminal_toast_profiles_found_short", len(m.ws.Profiles), nil), "info")
		})
		menu.Separator()
		menu.Item(i18n.T("t_termcmd_menu_quick_agent_task")).Icon(uikit.MenuIconForSVG(uikit.IconBolt)).IconColor(p.Accent).OnClick(m.modalRev.Action(func() {
			m.OpenNewTaskModal(m.activeTerminalProjectID(), false)
		}))
		menu.Item(i18n.T("t_termcmd_action_batch_split_ellipsis")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Shortcut(ui.Ctrl|ui.Shift, ui.KeyB).OnClick(m.modalRev.Action(func() {
			m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
		}))
	}
}

func renderGentleAlertTag(p uikit.Palette) {

	ui.Row().Style(style.Height(18), style.Padding(0, 6), style.Gap(3), style.Radius(99), style.Background(p.WarningSoft.Alpha(0.78)), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.38)), style.Align(style.Center), style.NoShrink(true)).Children(func() {

		ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.Warning), style.NoShrink(true))

		ui.Text(i18n.T("t_term_alert_badge_short")).Style(style.FontSize(p.FS(9.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning), style.SingleLine(true))
	})
}

func (m *Module) renderCompactIconBtn(p uikit.Palette, key string, icon *ui.SVG, tip string, active bool, onClick ...func()) ui.Element {
	attrs := []style.Attr{
		uikit.SizeAttr(26, 26), style.Radius(6), style.Align(style.Center), style.Justify(style.Center),
		style.Cursor(style.CursorPointer),
	}
	if active {
		attrs = append(attrs, style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder))
	} else {
		attrs = append(attrs, style.Hover(style.Background(p.SurfaceSub)))
	}
	btn := ui.ButtonBase().Key("cib-"+key).Style(attrs...).Label(tip)
	col := p.TextSecondary
	if active {
		col = p.Accent
	}
	btn.Children(func() {
		ui.Icon(icon).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(col))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}

func (m *Module) renderMiniPaneBtn(p uikit.Palette, key string, icon *ui.SVG, tip string, onClick ...func()) ui.Element {
	btn := ui.ButtonBase().Key("mpb-"+key).Style(
		uikit.SizeAttr(20, 20), style.Radius(5), style.Align(style.Center), style.Justify(style.Center),
		style.Cursor(style.CursorPointer), style.Hover(style.Background(p.SurfaceSub)),
	).Label(tip)
	btn.Children(func() {
		ui.Icon(icon).Style(uikit.SizeAttr(11, 11), style.TextColor(p.TextMuted))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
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
