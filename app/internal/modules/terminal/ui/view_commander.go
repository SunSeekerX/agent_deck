package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/git"
	"agent_deck/internal/drivers/terminal/kit"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderTerminalMonitorGrid 渲染 2×2 多 Agent 并发监工网格（同屏最多展示 4 个去重活跃对话）
func (m *Module) renderTerminalMonitorGrid(p uikit.Palette) {
	sessions := m.resolvedGridSessions()

	if len(sessions) == 0 {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Gap(8)).Children(func() {

			ui.Icon(uikit.IconGrid).Style(uikit.SizeAttr(24, 24), style.TextColor(p.TextMuted))

			ui.Text(i18n.T("t_termcmd_grid_empty_title")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary))
			uikit.RenderPrimaryAction(p, "grid-empty-batch", uikit.IconLayers, i18n.T("t_termcmd_action_batch_split"), func() {
				m.OpenNewTaskModal(m.activeTerminalProjectID(), true)
			})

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
	ratioHSig := uikit.BindFloat32(&m.ws.GridRatioH)
	ratioV1Sig := uikit.BindFloat32(&m.ws.GridRatioV1)
	ratioV2Sig := uikit.BindFloat32(&m.ws.GridRatioV2)

	switch cellCount {
	case 1:
		m.renderTerminalGridCell(p, sessions[0], cellCount)
	case 2:
		ui.SplitPercent(ratioHSig,
			func() { m.renderTerminalGridCell(p, sessions[0], cellCount) },
			func() { m.renderTerminalGridCell(p, sessions[1], cellCount) },
		).Limits(ui.SplitLimits{FirstMin: 220, SecondMin: 220}).Reset(50).Key("tgrid-h2").Style(style.Width(style.Fill), style.Height(style.Fill))
	case 3:
		ui.SplitPercent(ratioHSig,
			func() { m.renderTerminalGridCell(p, sessions[0], cellCount) },
			func() {
				ui.SplitVerticalPercent(ratioV2Sig,
					func() { m.renderTerminalGridCell(p, sessions[1], cellCount) },
					func() { m.renderTerminalGridCell(p, sessions[2], cellCount) },
				).Limits(ui.SplitLimits{FirstMin: 130, SecondMin: 130}).Reset(50).Key("tgrid-v3").Style(style.Width(style.Fill), style.Height(style.Fill))
			},
		).Limits(ui.SplitLimits{FirstMin: 220, SecondMin: 220}).Reset(50).Key("tgrid-h3").Style(style.Width(style.Fill), style.Height(style.Fill))
	default:
		ui.SplitPercent(ratioHSig,
			func() {
				ui.SplitVerticalPercent(ratioV1Sig,
					func() { m.renderTerminalGridCell(p, sessions[0], cellCount) },
					func() { m.renderTerminalGridCell(p, sessions[2], cellCount) },
				).Limits(ui.SplitLimits{FirstMin: 130, SecondMin: 130}).Reset(50).Key("tgrid-v4-l").Style(style.Width(style.Fill), style.Height(style.Fill))
			},
			func() {
				ui.SplitVerticalPercent(ratioV2Sig,
					func() { m.renderTerminalGridCell(p, sessions[1], cellCount) },
					func() { m.renderTerminalGridCell(p, sessions[3], cellCount) },
				).Limits(ui.SplitLimits{FirstMin: 130, SecondMin: 130}).Reset(50).Key("tgrid-v4-r").Style(style.Width(style.Fill), style.Height(style.Fill))
			},
		).Limits(ui.SplitLimits{FirstMin: 220, SecondMin: 220}).Reset(50).Key("tgrid-h4").Style(style.Width(style.Fill), style.Height(style.Fill))
	}
}

func (m *Module) renderTerminalGridCell(p uikit.Palette, sess *terminalSession, cellCount int) {
	if sess == nil {
		return
	}
	ap := sess.activePane()

	cell := ui.Column().Key("tgrid-cell-"+sess.ID).Style(
		style.Width(style.Fill), style.Height(style.Fill),
		style.Background(func() style.Color {
			m.appearRev.Track()
			m.mainRev.Track()
			return m.activeTerminalBackground(p.Dark)
		}),
		style.BorderWidth(1),
		style.BorderColor(func() style.Color {
			m.mainRev.Track()
			m.sidebarRev.Track()
			if m.ws.ActiveSessionID == sess.ID {
				return p.AccentBorder
			}
			if m.hasVisibleTerminalAlert(sess) {
				return p.Warning.Alpha(0.55)
			}
			return p.Divider
		}),
		style.Overflow(style.Clip),
	)
	cell.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerPress {
			return
		}
		changed := m.ws.ActiveSessionID != sess.ID || sess.NeedsAttention
		m.ws.ActiveSessionID = sess.ID
		m.MarkSessionSeen(sess)
		if curAP := sess.activePane(); curAP != nil && curAP.Term != nil && curAP.ViewHandle.Valid() {
			curAP.ViewHandle.Focus()
		}
		if changed {
			m.bumpSessionsAndChrome()
		}
	})

	cell.Children(func() {
		ui.Row().Unselectable().Style(
			style.Height(28), style.NoShrink(true), style.Padding(0, 8), style.Gap(6),
			style.Background(func() style.Color {
				m.mainRev.Track()
				m.sidebarRev.Track()
				if m.ws.ActiveSessionID == sess.ID {
					return p.CardSelected
				}
				if m.hasVisibleTerminalAlert(sess) {
					return p.Card
				}
				return p.SurfaceSub
			}),
			style.BorderColor(p.Divider), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Box().Style(uikit.SizeAttr(6.5, 6.5), style.Radius(99), style.Background(func() style.Color {
				m.mainRev.Track()
				m.sidebarRev.Track()
				if m.hasVisibleTerminalAlert(sess) {
					return p.Warning
				}
				if sess.hasRunningPane() {
					return p.Success
				}
				return p.TextMuted
			}), style.NoShrink(true))

			if sess.AgentID != "" && sess.AgentID != "shell" {
				preset := termkit.FindAgentPreset(sess.AgentID)
				if preset.BrandIconID != "" {
					uikit.RenderAgentIcon(p, preset.BrandIconID, 13)
				}
			}

			ui.Text(func() string {
				m.mainRev.Track()
				m.sidebarRev.Track()
				return sess.displayTitle()
			}).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))

			type gridHdrStatusKey struct {
				wtBranch string
				wtPort   int
				hasAlert bool
				working  bool
			}
			ui.DynamicOn(func() gridHdrStatusKey {
				m.mainRev.Track()
				m.sidebarRev.Track()
				wt, ok := m.sessionWorktreeInfo(sess)
				k := gridHdrStatusKey{
					hasAlert: m.hasVisibleTerminalAlert(sess),
					working:  sess.hasRunningPane() && sess.Activity == "working",
				}
				if ok {
					k.wtBranch = wt.WorktreeBranch
					k.wtPort = wt.AssignedPort
				}
				return k
			}, func(k gridHdrStatusKey) {
				m.renderTerminalSessionWorktreeStrip(p, sess)
				if k.hasAlert {
					renderGentleAlertTag(p)
				} else if k.working {
					uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_termcmd_badge_working"))
				}
			})

			ui.Show(func() bool {
				m.mainRev.Track()
				return sess.activePane() != nil
			}, func() {
				m.renderMiniPaneBtn(p, "gcopy-"+sess.ID, uikit.IconCopy, i18n.T("t_terminal_copy_all_short"), func() {
					m.copyTerminalPaneAllText(sess.activePane())
					uikit.MarkScopedUpdate()
				})
			})
			m.renderMiniPaneBtn(p, "gzoom-"+sess.ID, uikit.IconMaximize, i18n.T("t_termcmd_grid_zoom_tip"), func() {
				m.FocusSessionFromGrid(sess.ID)
				m.bumpSessionsAndChrome()
			})
			m.renderMiniPaneBtn(p, "garc-"+sess.ID, uikit.IconCheck, i18n.T("t_termcmd_action_archive_tip"), func() {
				m.ArchiveTerminalSession(sess.ID)
				m.bumpSessionsAndChrome()
			})
			if cellCount > 1 {
				m.renderMiniPaneBtn(p, "grem-"+sess.ID, uikit.IconClose, i18n.T("t_termcmd_grid_remove_tip"), func() {
					m.removeSessionFromGrid(sess.ID)
					m.bumpSidebar()
					m.bumpMain()
				})
			}
		})

		if ap == nil {
			ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
				ui.Text(i18n.T("t_termcmd_grid_pane_not_ready")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextMuted))
			})
			return
		}
		if ap.Term != nil {
			termtheme.RenderTerminalViewWithMount(
				"tview-"+ap.ID, ap.Term, &ap.ViewHandle,
				m.cfg().Terminal, m.activeTerminalForeground(p.Dark), p.Dark,
				ap.ScrollbarTracker, &m.scrollbarThemeCache,
				func(host ui.Element) {
					host.Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
				},
				func(tv ui.Element) {
					firstFocus := true
					ui.Watch(tv.Focused, func(focused, _ bool) {
						if firstFocus {
							firstFocus = false
							return
						}
						if !focused {
							return
						}
						changed := m.ws.ActiveSessionID != sess.ID || sess.NeedsAttention
						m.ws.ActiveSessionID = sess.ID
						m.MarkSessionSeen(sess)
						if changed {
							m.bumpSessionsAndChrome()
						}
					})
				},
			)
			return
		}
		m.renderDemoTerminalCanvas(p, ap)
	})
}

// renderTerminalServiceDrawer 渲染底部可折叠常驻开发服务抽屉
func (m *Module) renderTerminalServiceDrawer(p uikit.Palette) {
	ui.Column().Key("term-svc-drawer").Style(
		style.Width(style.Fill), style.Height(style.Fill),
		style.Background(func() style.Color {
			m.appearRev.Track()
			m.cmdRev.Track()
			return m.activeTerminalBackground(p.Dark)
		}),
		style.BorderColor(p.Divider), style.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		ui.Row().Unselectable().Style(style.Height(33), style.NoShrink(true), style.Padding(0, 8), style.Gap(5), style.Background(p.Card), style.BorderColor(p.Divider), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(uikit.IconBottomPanel).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Text(i18n.T("t_termcmd_drawer_title")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.NoShrink(true), style.SingleLine(true))

			type svcTabsKey struct {
				svcHash     uint64
				activeSvcID string
				svcCount    int
			}
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(4), style.Align(style.Center), style.Overflow(style.Clip)).Children(func() {
				ui.DynamicOn(func() svcTabsKey {
					m.cmdRev.Track()
					return svcTabsKey{
						svcHash:     m.serviceSessionsStateHash(),
						activeSvcID: m.ws.ActiveServiceSessID,
						svcCount:    len(m.ws.ServiceSessions),
					}
				}, func(_ svcTabsKey) {
					activeSvc := m.activeServiceSession()
					for _, s := range m.ws.ServiceSessions {
						svc := s
						sel := activeSvc != nil && activeSvc.ID == svc.ID
						running := svc.hasRunningPane()

						tabAttrs := []style.Attr{
							style.Height(24), style.Padding(0, 7), style.Radius(6),
							style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer),
							style.NoShrink(true), style.BorderWidth(1),
						}
						if sel {
							tabAttrs = append(tabAttrs, style.Background(p.CardSelected), style.BorderColor(p.AccentBorder))
						} else {
							tabAttrs = append(tabAttrs,
								style.Background(p.SurfaceSub.Alpha(0.55)), style.BorderColor(p.Border.Alpha(0.5)),
								style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.Border)),
							)
						}
						tab := ui.ButtonBase().Key("svctab-"+svc.ID).Style(tabAttrs...).Label(svc.AutoTitle)
						tab.Children(func() {
							dot := p.TextMuted
							if running {
								dot = p.Success
							} else if ap := svc.activePane(); ap != nil && ap.ExitCode != 0 {
								dot = p.Danger
							}

							ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(dot), style.NoShrink(true))
							fg := p.TextSecondary
							if sel {
								fg = p.Text
							}

							ui.Text(firstNonEmpty(svc.AutoTitle, svc.displayTitle())).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(fg), style.SingleLine(true))
							cls := ui.ButtonBase().Key("svctab-x-"+svc.ID).Style(
								uikit.SizeAttr(15, 15), style.Radius(4), style.Align(style.Center), style.Justify(style.Center),
								style.Cursor(style.CursorPointer), style.Hover(style.Background(p.DangerSoft)),
							).Label(i18n.T("t_termcmd_drawer_stop_tab_tip"))
							cls.Children(func() {
								ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9, 9), style.TextColor(p.TextMuted))
							})
							cls.OnClick(func() {
								m.CloseServiceSession(svc.ID)
								m.bumpServicesAndChrome()
							})
						})
						tab.OnClick(uikit.BatchAction(func() {
							m.ws.ActiveServiceSessID = svc.ID
							if ap := svc.activePane(); ap != nil && ap.ViewHandle.Valid() {
								ap.ViewHandle.Focus()
							}
						}, &m.cmdRev, &m.sidebarRev))
					}
				})
			})

			addSvcBtn := ui.ButtonBase().Key("svcdrawer-add").Style(
				style.Height(23), style.Padding(0, 7), style.Radius(6), style.Align(style.Center),
				style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
				style.Background(p.SurfaceSub.Alpha(0.5)), style.BorderWidth(1), style.BorderColor(p.Border.Alpha(0.6)),
				style.Hover(style.Background(p.SurfaceSub)),
			).Label(i18n.T("t_termcmd_drawer_start_tip"))
			addSvcBtn.Children(func() {
				ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.TextSecondary))
				ui.Text(i18n.T("t_termcmd_drawer_start_btn")).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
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
						it := menu.Item(lbl).Icon(uikit.MenuIconForSVG(uikit.IconPlay))
						if running {
							it.IconColor(p.Success)
						}
						it.OnClick(func() {
							m.FocusServiceInDrawer(proj.ID, svc.ID)
							m.bumpServicesAndChrome()
						})
					}
				}
				if hasAny {
					menu.Separator()
				}
				menu.Item(i18n.T("t_termcmd_drawer_add_config_menu")).Icon(uikit.MenuIconForSVG(uikit.IconPlus)).OnClick(m.modalRev.Action(func() {
					m.OpenServiceModal(m.activeTerminalProjectID(), "")
				}))
			})

			ui.Show(func() bool {
				m.cmdRev.Track()
				return m.activeServiceSession() != nil
			}, func() {
				m.renderMiniPaneBtn(p, "svcdrawer-copy", uikit.IconCopy, i18n.T("t_terminal_copy_all_short"), func() {
					if cur := m.activeServiceSession(); cur != nil {
						m.copyTerminalPaneAllText(cur.activePane())
					}
					uikit.MarkScopedUpdate()
				})
				m.renderMiniPaneBtn(p, "svcdrawer-rst", uikit.IconRefresh, i18n.T("t_termcmd_drawer_restart_tip"), func() {
					if cur := m.activeServiceSession(); cur != nil {
						m.StartProjectServiceAsync(cur.ProjectID, cur.ServiceID, true)
						m.bumpServicesAndChrome()
					}
				})
				m.renderMiniPaneBtn(p, "svcdrawer-stop", uikit.IconStop, i18n.T("t_termcmd_drawer_stop_tip"), func() {
					if cur := m.activeServiceSession(); cur != nil {
						m.CloseServiceSession(cur.ID)
						m.bumpServicesAndChrome()
					}
				})
				m.renderMiniPaneBtn(p, "svcdrawer-wt", uikit.IconExternalLink, i18n.T("t_termcmd_drawer_open_wt_tip"), func() {
					if cur := m.activeServiceSession(); cur != nil {
						_ = m.OpenPaneInExternalWT(cur, cur.activePane(), "")
					}
					uikit.MarkScopedUpdate()
				})
			})

			m.renderMiniPaneBtn(p, "svcdrawer-hide", uikit.IconClose, i18n.T("t_termcmd_drawer_hide_tip"), func() {
				m.ws.ServiceDrawerOpen = false
				m.bumpServicesAndChrome()
			})
		})

		ui.Show(func() bool {
			m.cmdRev.Track()
			activeSvc := m.activeServiceSession()
			if activeSvc == nil {
				return false
			}
			ap := activeSvc.activePane()
			return ap != nil && ap.Exited
		}, func() {
			ui.Row().Unselectable().Style(style.Height(28), style.NoShrink(true), style.Padding(0, 10), style.Gap(8), style.Background(p.WarningSoft), style.BorderColor(p.Warning.Alpha(0.3)), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Text(func() string {
					m.cmdRev.Track()
					if activeSvc := m.activeServiceSession(); activeSvc != nil {
						if ap := activeSvc.activePane(); ap != nil {
							return i18n.Tf("t_termcmd_drawer_exited_banner", i18n.Args{"code": ap.ExitCode})
						}
					}
					return ""
				}).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning), style.Grow(1))
				uikit.RenderPillButton(p, "svcexit-rst", uikit.IconRefresh, i18n.T("t_termcmd_drawer_restart_btn"), false, func() {
					if activeSvc := m.activeServiceSession(); activeSvc != nil {
						m.StartProjectServiceAsync(activeSvc.ProjectID, activeSvc.ServiceID, true)
						m.bumpServicesAndChrome()
					}
				})
				uikit.RenderPillButton(p, "svcexit-cls", uikit.IconClose, i18n.T("t_termcmd_drawer_close_btn"), false, func() {
					if activeSvc := m.activeServiceSession(); activeSvc != nil {
						m.CloseServiceSession(activeSvc.ID)
						m.bumpServicesAndChrome()
					}
				})
			})
		})

		ui.DynamicOn(func() string {
			m.cmdRev.Track()
			m.appearRev.Track()
			activeSvc := m.activeServiceSession()
			if activeSvc == nil {
				return "empty"
			}
			ap := activeSvc.activePane()
			if ap == nil {
				return "empty"
			}
			return fmt.Sprintf("svc:%s:%s@%p|%s", activeSvc.ID, ap.ID, ap.Term, m.terminalVisualMountFingerprint(p.Dark))
		}, func(key string) {
			if key == "empty" {
				type emptySvcKey struct {
					wsCount  int
					totalSvc int
				}
				ui.DynamicOn(func() emptySvcKey {
					m.cmdRev.Track()
					m.sidebarRev.Track()
					return emptySvcKey{
						wsCount:  len(m.ws.Workspaces),
						totalSvc: m.totalConfiguredServiceCount(),
					}
				}, func(_ emptySvcKey) {
					m.renderEmptyServiceDrawerBody(p)
				})
				return
			}
			activeSvc := m.activeServiceSession()
			if activeSvc == nil {
				return
			}
			ap := activeSvc.activePane()
			if ap == nil {
				return
			}
			if ap.Term != nil {
				svcBox := ui.Column().Key("tview-svc-wrap-"+ap.ID).Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Background(m.activeTerminalBackground(p.Dark)))
				svcBox.OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerPress && ap.ViewHandle.Valid() {
						ap.ViewHandle.Focus()
					}
				})
				svcBox.Children(func() {
					termtheme.RenderTerminalView(
						"tview-svc-"+ap.ID, ap.Term, &ap.ViewHandle,
						m.cfg().Terminal, m.activeTerminalForeground(p.Dark), p.Dark,
						ap.ScrollbarTracker, &m.scrollbarThemeCache,
						func(host ui.Element) {
							host.Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
						},
					)
				})
				return
			}
			m.renderDemoTerminalCanvas(p, ap)
		})
	})
}

func (m *Module) renderEmptyServiceDrawerBody(p uikit.Palette) {
	ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(14, 18), style.Gap(10), style.Align(style.Center), style.Justify(style.Center)).Children(func() {

		ui.Text(i18n.T("t_termcmd_drawer_empty_hint")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
		ui.Row().Style(style.Gap(8), style.Wrap(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			for _, w := range m.ws.Workspaces {
				proj := w
				for _, sp := range proj.Services {
					svc := sp
					uikit.RenderPillButton(p, "svcdrawer-qstart-"+proj.ID+"-"+svc.ID, uikit.IconPlay, proj.Name+" · "+svc.Name, false, func() {
						m.FocusServiceInDrawer(proj.ID, svc.ID)
					})

				}
			}
			uikit.RenderPillButton(p, "svcdrawer-empty-add", uikit.IconPlus, i18n.T("t_termcmd_drawer_add_config"), false, func() {
				m.OpenServiceModal(m.activeTerminalProjectID(), "")
			})

		})
	})
}

func (m *Module) renderTerminalTaskModal(p uikit.Palette) {
	c := ui.Current()
	tm := &m.ws.TaskModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return tm.Open
	}, func() {
		winW := c.Size().Peek().Width
		modalW := float32(580)
		if winW > 0 && winW-32 < modalW {
			modalW = max(float32(360), winW-32)
		}
		draftRev := ui.NewSignal[uint64](0)
		bumpDraft := func() { draftRev.Set(draftRev.Peek() + 1) }

		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("term-task", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return tm.Launching
				},
				OnClose: m.modalRev.Action(func() {
					tm.Open = false
				}),
			})
			back := ui.Box().Key("term-task-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(38), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 38)

			ui.Box().Key("term-task-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Padding(10, 16, 14, 16), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(39), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-task-card").Selectable().Style(style.Width(modalW), style.MaxWidth(style.Percent(100)), style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 720, 24)), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_termcmd_task_modal_dialog_label"))
				mask.BindPanel(card)

					card.Children(func() {
						ui.Row().Style(style.Height(46), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent))
							ui.Text(i18n.T("t_termcmd_task_modal_title")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
							ui.Spacer()
							renderToggleChipReactive(p, "ttask-mode-single",
								func() string { return i18n.T("t_termcmd_task_modal_mode_single") },
								func() bool {
									m.modalRev.Track()
									return !tm.BatchMode
								},
								func() {
									if !tm.Launching {
										tm.BatchMode = false
										tm.ErrMsg = ""
										m.bumpModal()
									}
								})
							renderToggleChipReactive(p, "ttask-mode-batch",
								func() string { return i18n.T("t_termcmd_task_modal_mode_batch") },
								func() bool {
									m.modalRev.Track()
									return tm.BatchMode
								},
								func() {
									if !tm.Launching {
										tm.BatchMode = true
										tm.AutoGrid = true
										tm.ErrMsg = ""
										m.bumpModal()
									}
								})
							uikit.RenderIconButton(p, "close-ttask", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
								if !tm.Launching {
									tm.Open = false
									m.bumpModal()
								}
							})
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

						ui.ScrollView().Key("term-task-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
							ui.Column().Style(style.Padding(14, 16), style.Gap(12)).Children(func() {
								ui.Column().Style(style.Gap(6)).Children(func() {
									ui.Row().Style(style.Align(style.Center)).Children(func() {
										uikit.RenderFieldLabel(p, i18n.T("t_termcmd_task_modal_proj_label"), i18n.T("t_termcmd_task_modal_proj_hint"))
										ui.Spacer()
										uikit.RenderPillButton(p, "ttask-add-proj", uikit.IconFolderPlus, i18n.T("t_termcmd_action_new_proj"), false, func() {
											m.OpenProjectModal("")
											m.bumpModal()
										})
									})
									type taskProjKey struct {
										projectID string
										wsCount   int
									}
									ui.DynamicOn(func() taskProjKey {
										m.modalRev.Track()
										m.sidebarRev.Track()
										return taskProjKey{projectID: tm.ProjectID, wsCount: len(m.ws.Workspaces)}
									}, func(_ taskProjKey) {
										ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
											uikit.RenderToggleChip(p, "ttask-proj-none", i18n.T("t_termcmd_task_modal_proj_none"), tm.ProjectID == "", func() {
												tm.ProjectID = ""
												m.bumpModal()
											})
											for _, w := range m.ws.Workspaces {
												proj := w
												uikit.RenderToggleChip(p, "ttask-proj-"+proj.ID, proj.Name, tm.ProjectID == proj.ID, func() {
													tm.ProjectID = proj.ID
													tm.ProfileID = m.defaultAgentProfileForProject(proj).ID
													m.bumpModal()
												})
											}
										})
									})
								})

								ui.Column().Style(style.Gap(6)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_termcmd_task_modal_agent_label"), i18n.T("t_termcmd_task_modal_agent_hint"))
									ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
										for _, preset := range termkit.BuiltinAgentPresets() {
											pr := preset
											isAct := func() bool {
												m.modalRev.Track()
												return strings.EqualFold(tm.AgentID, pr.ID)
											}
											hovered := ui.NewSignal(false)
											btn := ui.ButtonBase().Key("ttask-ag-"+pr.ID).Style(
												style.Height(28), style.Padding(0, 10), style.Radius(8),
												style.Align(style.Center), style.Gap(6), style.Cursor(style.CursorPointer),
												style.BorderWidth(1),
												style.Background(func() style.Color {
													if isAct() {
														return p.AccentSoft
													}
													if hovered.Get() {
														return p.CardHover
													}
													return p.Card
												}),
												style.BorderColor(func() style.Color {
													if isAct() {
														return p.AccentBorder
													}
													if hovered.Get() {
														return p.BorderStrong
													}
													return p.Border
												}),
											).Label(pr.Name)
											btn.OnHover(func(in bool) { hovered.Set(in) })
											btn.Children(func() {
												if pr.BrandIconID != "" {
													uikit.RenderAgentIcon(p, pr.BrandIconID, 14)
												} else {
													ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.TextSecondary))
												}
												ui.Text(pr.ShortLabel).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(func() style.Color {
													if isAct() {
														return p.Accent
													}
													return p.TextSecondary
												}), style.SingleLine(true))
											})
											btn.OnClick(m.modalRev.Action(func() {
												tm.AgentID = pr.ID
											}))
										}
									})
								})

								ui.Column().Style(style.Gap(6)).Children(func() {
									uikit.RenderFieldLabel(p, i18n.T("t_termcmd_task_modal_prof_label"), i18n.T("t_termcmd_task_modal_prof_hint"))
									type taskProfKey struct {
										profileID string
										profCount int
									}
									ui.DynamicOn(func() taskProfKey {
										m.modalRev.Track()
										m.sidebarRev.Track()
										return taskProfKey{profileID: tm.ProfileID, profCount: len(m.ws.Profiles)}
									}, func(_ taskProfKey) {
										ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
											for _, prof := range m.ws.Profiles {
												pr := prof
												renderTermProfileChip(p, "ttask-prof-"+pr.ID, pr, tm.ProfileID == pr.ID, func() {
													tm.ProfileID = pr.ID
													m.bumpModal()
												})
											}
										})
									})
								})

								type taskFormMode struct {
									batch   bool
									isShell bool
								}
								ui.DynamicOn(func() taskFormMode {
									m.modalRev.Track()
									return taskFormMode{batch: tm.BatchMode, isShell: strings.EqualFold(tm.AgentID, "shell")}
								}, func(fm taskFormMode) {
									if !fm.batch {
										ui.Column().Style(style.Gap(6)).Children(func() {
											uikit.RenderFieldLabel(p, i18n.T("t_termcmd_task_modal_title_label"), i18n.T("t_termcmd_task_modal_title_hint"))
											inpBox := ui.Row().Style(style.Width(style.Fill), style.Height(34), style.Padding(0, 10), style.Radius(8), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center))
											inpBox.Children(func() {
												ui.TextInputBase(uikit.BindString(&tm.Title)).
													Placeholder(i18n.T("t_termcmd_task_modal_title_placeholder")).
													OnSubmit(func() {
														_ = m.SubmitTaskModal()
														m.bumpModal()
														m.bumpSessionsAndChrome()
													}).
													Key("ttask-title-inp").
													Label(i18n.T("t_termcmd_task_modal_title_a11y")).
													Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
											})
										})
										if !fm.isShell {
											ui.Column().Style(style.Gap(6)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_termcmd_task_modal_prompt_label"), i18n.T("t_termcmd_task_modal_prompt_hint"))
												ui.Box().Style(style.Width(style.Fill), style.Height(76), style.Padding(8, 10), style.Radius(8), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(func() {
													ui.TextAreaBase(uikit.BindString(&tm.TaskPrompt, func(string) { bumpDraft() })).
														Placeholder(i18n.T("t_termcmd_task_modal_prompt_placeholder")).
														Key("ttask-prompt-area").
														Label(i18n.T("t_termcmd_task_modal_prompt_a11y")).
														Style(style.Width(style.Fill), style.Height(style.Fill), style.FontSize(p.FS(12)), style.TextColor(p.Text))
												})
											})
										}
									} else {
										ui.Column().Style(style.Gap(6)).Children(func() {
											ui.Row().Style(style.Align(style.Center)).Children(func() {
												uikit.RenderFieldLabel(p, i18n.T("t_termcmd_task_modal_batch_label"), i18n.T("t_termcmd_task_modal_batch_hint"))
												ui.Spacer()
												ui.Show(func() bool {
													draftRev.Get()
													return len(termkit.ParseBatchSubtasks(tm.BatchText)) > 0
												}, func() {
													renderBadgeReactive(p, p.AccentSoft, p.Accent, func() string {
														draftRev.Get()
														return i18n.Tf("t_termcmd_task_modal_batch_badge", i18n.Args{"count": len(termkit.ParseBatchSubtasks(tm.BatchText))})
													})
												})
											})

											ui.Box().Style(style.Width(style.Fill), style.Height(130), style.Padding(8, 10), style.Radius(8), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip)).Children(func() {
												ui.TextAreaBase(uikit.BindString(&tm.BatchText, func(string) { bumpDraft() })).
													Placeholder(i18n.T("t_termcmd_task_modal_batch_placeholder")).
													Key("ttask-batch-area").
													Label(i18n.T("t_termcmd_task_modal_batch_a11y")).
													Style(style.Width(style.Fill), style.Height(style.Fill), style.FontSize(p.FS(12)), style.TextColor(p.Text))
											})
											ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
												ui.Text(i18n.T("t_termcmd_task_modal_autogrid_text")).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text), style.Grow(1))
												ui.Switch(uikit.BindBool(&tm.AutoGrid), "").Key("ttask-autogrid").Label(i18n.T("t_termcmd_task_modal_autogrid_label"))
											})
										})
									}
								})

								ui.Column().Key("ttask-wt-card").Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(8), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
									ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
										ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(p.Accent), style.NoShrink(true))
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
											ui.Text(i18n.T("t_termcmd_task_modal_wt_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
											ui.Text(i18n.T("t_termcmd_task_modal_wt_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
										})
										ui.Switch(uikit.BindBool(&tm.UseWorktree, func(bool) { m.bumpModal() }), "").Key("ttask-use-wt").Label(i18n.T("t_termcmd_task_modal_wt_title"))
									})

									ui.Show(func() bool {
										m.modalRev.Track()
										return tm.UseWorktree
									}, func() {
										ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
										ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
											ui.Text(i18n.T("t_termcmd_task_modal_wt_copy_env")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.Grow(1))
											ui.Switch(uikit.BindBool(&tm.WorktreeCopyEnv), "").Key("ttask-wt-copy-env").Label(i18n.T("t_termcmd_task_modal_wt_copy_env"))
										})
										ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
											ui.Text(i18n.T("t_termcmd_task_modal_wt_port_offset")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.Grow(1))
											ui.Switch(uikit.BindBool(&tm.WorktreePortOffset), "").Key("ttask-wt-port-off").Label(i18n.T("t_termcmd_task_modal_wt_port_offset"))
										})
									})
								})

								ui.Row().Key("ttask-sanitize-card").Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(8), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
									ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(p.Accent), style.NoShrink(true))
									ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
										ui.Text(i18n.T("t_termcmd_task_modal_sanitize_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
										ui.Text(i18n.T("t_termcmd_task_modal_sanitize_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
									})
									ui.Switch(uikit.BindBool(&tm.SanitizeEnv), "").Key("ttask-sanitize-env").Label(i18n.T("t_termcmd_task_modal_sanitize_title"))
								})

								ui.Show(func() bool {
									m.modalRev.Track()
									return tm.ErrMsg != ""
								}, func() {
									ui.Text(func() string {
										m.modalRev.Track()
										return tm.ErrMsg
									}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
								})
							})
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
						ui.Row().Style(style.Height(48), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Text(func() string {
								m.modalRev.Track()
								_ = draftRev.Get()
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
								return i18n.Tf("t_termcmd_task_modal_cmd_preview", i18n.Args{"cmd": cmdHint})
							}).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.Grow(1), style.SingleLine(true)).Direction(ui.LeftToRight)

							uikit.RenderPillButton(p, "ttask-cancel", nil, i18n.T("t_terminal_action_cancel"), false, func() {
								if !tm.Launching {
									tm.Open = false
									m.bumpModal()
								}
							})

							submitLabelFn := func() string {
								m.modalRev.Track()
								_ = draftRev.Get()
								if tm.Launching {
									return i18n.T("t_termcmd_task_modal_launching")
								}
								if tm.BatchMode {
									cnt := len(termkit.ParseBatchSubtasks(tm.BatchText))
									if cnt > 0 {
										return i18n.Tf("t_termcmd_task_modal_submit_batch_count", i18n.Args{"count": cnt})
									}
									return i18n.T("t_termcmd_task_modal_submit_batch")
								}
								return i18n.T("t_termcmd_task_modal_submit_single")
							}
							submitBtn := ui.ButtonBase().Key("pa-ttask-submit").Style(
								style.MinHeight(30), style.Padding(5, 12), style.Align(style.Center),
								style.Gap(6), style.Cursor(style.CursorPointer), style.NoShrink(true),
								uikit.ControlMotion,
							).Label(submitLabelFn)
							uikit.StylePrimaryButton(submitBtn, p, false, false)
							submitBtn.Children(func() {
								ui.Icon(uikit.IconBolt).Style(style.Width(13.5), style.Height(13.5), style.TextColor(p.AccentText), style.NoShrink(true))
								ui.Text(submitLabelFn).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.AccentText), style.SingleLine(true))
							})
							submitBtn.OnClick(func() {
								if !tm.Launching {
									_ = m.SubmitTaskModal()
									m.bumpModal()
									m.bumpSessionsAndChrome()
								}
							})
						})
					})
				})
			})
		})
}

func (m *Module) renderTerminalProjectModal(p uikit.Palette) {
	pm := &m.ws.ProjectModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return pm.Open
	}, func() {
		title := i18n.T("t_termcmd_proj_modal_title_new")
		if pm.EditID != "" {
			title = i18n.T("t_termcmd_proj_modal_title_edit")
		}
		wslSig := uikit.BindString(&pm.WSLDir)

		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("term-proj", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					pm.Open = false
				}),
			})
			back := ui.Box().Key("term-proj-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(40), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 40)

			ui.Box().Key("term-proj-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(41), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-proj-card").Selectable().Style(style.Width(540), style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 600, 24)), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Role(ui.RoleDialog).Label(title)
				mask.BindPanel(card)

					card.Children(func() {
						ui.Row().Style(style.Height(44), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconFolderPlus).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent))
							ui.Text(title).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
							uikit.RenderIconButton(p, "close-tproj", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
								pm.Open = false
								m.bumpModal()
							})
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

						ui.ScrollView().Key("term-proj-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
							ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
								uikit.RenderFieldLabel(p, i18n.T("t_termcmd_proj_modal_name_label"), i18n.T("t_termcmd_proj_modal_name_hint"))
								uikit.RenderStyledInput(p, "tproj-name", &pm.Name, i18n.T("t_termcmd_proj_modal_name_placeholder"), i18n.T("t_termcmd_proj_modal_name_a11y"), false)

								uikit.RenderFieldLabel(p, i18n.T("t_termcmd_proj_modal_win_dir_label"), i18n.T("t_termcmd_proj_modal_win_dir_hint"))
								ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
									ui.Row().Style(style.Grow(1), style.Height(32), style.Padding(0, 9), style.Radius(8), style.Background(p.Input), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Direction(ui.LeftToRight).
										Children(func() {
											winDirSig := uikit.BindString(&pm.WindowsDir, func(v string) {
												if strings.TrimSpace(pm.WSLDir) == "" {
													if conv, ok := termkit.WindowsToWSLPath(v); ok {
														pm.WSLDir = conv
														wslSig.Set(conv)
													}
												}
											})
											// 保持外部目录选择器回写时同步到输入框信号
											ui.Watch(func() [2]string {
												m.modalRev.Track()
												return [2]string{pm.WindowsDir, pm.WSLDir}
											}, func(v, _ [2]string) {
												if winDirSig.Peek() != v[0] {
													winDirSig.Set(v[0])
												}
												if wslSig.Peek() != v[1] {
													wslSig.Set(v[1])
												}
											})
											ui.TextInputBase(winDirSig).
												Placeholder(`D:\code\ssx\my_project`).
												Key("tproj-windir").
												Label(i18n.T("t_termcmd_proj_modal_win_dir_a11y")).
												Style(style.Grow(1), style.MinWidth(0), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).
												Direction(ui.LeftToRight)
										})
									uikit.RenderPillButton(p, "tproj-browse", uikit.IconFolder, i18n.T("t_termcmd_proj_modal_browse_btn"), false, func() {
										m.BrowseProjectDirAsync()
										uikit.MarkScopedUpdate()
									})
								})

								uikit.RenderFieldLabel(p, i18n.T("t_termcmd_proj_modal_wsl_dir_label"), i18n.T("t_termcmd_proj_modal_wsl_dir_hint"))
								wslBox := ui.Row().Style(style.Width(style.Fill), style.MinHeight(32), style.Padding(4, 9), style.Align(style.Center))
								uikit.StyleInputBox(wslBox, p, false)
								wslBox.Children(func() {
									ui.TextInputBase(wslSig).
										Placeholder(i18n.T("t_termcmd_proj_modal_wsl_dir_placeholder")).
										Key("tproj-wsldir").
										Label(i18n.T("t_termcmd_proj_modal_wsl_dir_a11y")).
										Style(style.Grow(1), style.MinWidth(0), style.FontSize(p.FS(12.5)), style.TextColor(p.Text))
								})

								type projProfKey struct {
									agentProfID string
									svcProfID   string
									profCount   int
								}
								ui.DynamicOn(func() projProfKey {
									m.modalRev.Track()
									m.sidebarRev.Track()
									return projProfKey{
										agentProfID: pm.DefaultAgentProfileID,
										svcProfID:   pm.DefaultServiceProfileID,
										profCount:   len(m.ws.Profiles),
									}
								}, func(_ projProfKey) {
									uikit.RenderFieldLabel(p, i18n.T("t_termcmd_proj_modal_agent_prof_label"), "")
									ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
										for _, prof := range m.ws.Profiles {
											pr := prof
											renderTermProfileChip(p, "tproj-agp-"+pr.ID, pr, pm.DefaultAgentProfileID == pr.ID, func() {
												pm.DefaultAgentProfileID = pr.ID
												if pr.Distro != "" {
													pm.WSLDistro = pr.Distro
												}
												m.bumpModal()
											})
										}
									})

									uikit.RenderFieldLabel(p, i18n.T("t_termcmd_proj_modal_svc_prof_label"), "")
									ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
										for _, prof := range m.ws.Profiles {
											pr := prof
											renderTermProfileChip(p, "tproj-svcp-"+pr.ID, pr, pm.DefaultServiceProfileID == pr.ID, func() {
												pm.DefaultServiceProfileID = pr.ID
												m.bumpModal()
											})
										}
									})
								})

								ui.Show(func() bool {
									m.modalRev.Track()
									return pm.ErrMsg != ""
								}, func() {
									ui.Text(func() string {
										m.modalRev.Track()
										return pm.ErrMsg
									}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
								})
							})
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
						ui.Row().Style(style.Height(46), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "tproj-cancel", nil, i18n.T("t_terminal_action_cancel"), false, func() {
								pm.Open = false
								m.bumpModal()
							})
							uikit.RenderPrimaryAction(p, "tproj-save", uikit.IconCheck, i18n.T("t_termcmd_proj_modal_save_btn"), func() {
								_ = m.SaveProjectFromModal()
								m.bumpModal()
								m.bumpSidebar()
								m.bumpCmd()
							})
						})
					})
				})
			})
		})
}

func (m *Module) renderTerminalServiceModal(p uikit.Palette) {
	sm := &m.ws.ServiceModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return sm.Open
	}, func() {
		title := i18n.T("t_termcmd_svc_modal_title_new")
		if sm.EditID != "" {
			title = i18n.T("t_termcmd_svc_modal_title_edit")
		}

		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("term-svc", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					sm.Open = false
				}),
			})
			back := ui.Box().Key("term-svc-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(40), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 40)

			ui.Box().Key("term-svc-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(41), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-svc-card").Selectable().Style(style.Width(500), style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 580, 24)), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Role(ui.RoleDialog).Label(title)
				mask.BindPanel(card)

					card.Children(func() {
						ui.Row().Style(style.Height(44), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconBottomPanel).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent))
							ui.Text(title).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
							uikit.RenderIconButton(p, "close-tsvc", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
								sm.Open = false
								m.bumpModal()
							})
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

						ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
							uikit.RenderFieldLabel(p, i18n.T("t_termcmd_svc_modal_name_label"), i18n.T("t_termcmd_svc_modal_name_hint"))
							uikit.RenderStyledInput(p, "tsvc-name", &sm.Name, i18n.T("t_termcmd_svc_modal_name_placeholder"), i18n.T("t_termcmd_svc_modal_name_a11y"), false)

							uikit.RenderFieldLabel(p, i18n.T("t_termcmd_svc_modal_cmd_label"), i18n.T("t_termcmd_svc_modal_cmd_hint"))
							uikit.RenderStyledInput(p, "tsvc-cmd", &sm.Command, "go run . / pnpm dev / uvicorn main:app --reload", i18n.T("t_termcmd_svc_modal_cmd_a11y"), false)

							uikit.RenderFieldLabel(p, i18n.T("t_termcmd_svc_modal_dir_label"), i18n.T("t_termcmd_svc_modal_dir_hint"))
							uikit.RenderStyledInput(p, "tsvc-dir", &sm.WorkDir, i18n.T("t_termcmd_svc_modal_dir_placeholder"), i18n.T("t_termcmd_svc_modal_dir_a11y"), false)

							type svcProfKey struct {
								profileID string
								profCount int
							}
							ui.DynamicOn(func() svcProfKey {
								m.modalRev.Track()
								m.sidebarRev.Track()
								return svcProfKey{profileID: sm.ProfileID, profCount: len(m.ws.Profiles)}
							}, func(_ svcProfKey) {
								uikit.RenderFieldLabel(p, i18n.T("t_termcmd_svc_modal_prof_label"), "")
								ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
									for _, prof := range m.ws.Profiles {
										pr := prof
										renderTermProfileChip(p, "tsvc-prof-"+pr.ID, pr, sm.ProfileID == pr.ID, func() {
											sm.ProfileID = pr.ID
											m.bumpModal()
										})
									}
								})
							})

							ui.Row().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Gap(8)).Children(func() {
								ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
									ui.Text(i18n.T("t_termcmd_svc_modal_autostart_label")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
									ui.Text(i18n.T("t_termcmd_svc_modal_autostart_hint")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
								})
								ui.Switch(uikit.BindBool(&sm.AutoStart), "").Key("tsvc-autostart").Label(i18n.T("t_termcmd_svc_modal_autostart_label"))
							})

							ui.Show(func() bool {
								m.modalRev.Track()
								return sm.ErrMsg != ""
							}, func() {
								ui.Text(func() string {
									m.modalRev.Track()
									return sm.ErrMsg
								}).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Danger))
							})
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
						ui.Row().Style(style.Height(46), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "tsvc-cancel", nil, i18n.T("t_terminal_action_cancel"), false, func() {
								sm.Open = false
								m.bumpModal()
							})
							uikit.RenderPrimaryAction(p, "tsvc-save", uikit.IconCheck, i18n.T("t_termcmd_svc_modal_save_btn"), func() {
								_ = m.SaveServiceFromModal()
								m.bumpModal()
								m.bumpServicesAndChrome()
							})
						})
					})
				})
			})
		})
}

func (m *Module) renderTerminalArchiveModal(p uikit.Palette) {
	c := ui.Current()
	am := &m.ws.ArchiveViewModal
	ui.Show(func() bool {
		m.modalRev.Track()
		return am.Open
	}, func() {
		winW := c.Size().Peek().Width
		modalW := float32(680)
		if winW > 0 && winW-32 < modalW {
			modalW = max(float32(380), winW-32)
		}

		ui.Overlay(func() {
			back := ui.Box().Key("term-arc-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(40), uikit.BackdropMotion)
			back.OnClick(m.modalRev.Action(func() {
				am.Open = false
			}))

			ui.Box().Key("term-arc-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(41), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-arc-card").Selectable().Style(style.Width(modalW), style.MaxHeight(620), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_termcmd_archive_dialog_label"))

					card.Children(func() {
						ui.Row().Style(style.Height(46), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconArchive).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent))
							ui.Text(func() string {
								m.modalRev.Track()
								return am.Item.Title
							}).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
							ui.Show(func() bool {
								m.modalRev.Track()
								return am.Item.ProjectName != ""
							}, func() {
								renderBadgeReactive(p, p.AccentSoft, p.Accent, func() string {
									m.modalRev.Track()
									return am.Item.ProjectName
								})
							})
							ui.Show(func() bool {
								m.modalRev.Track()
								return am.Item.AgentName != ""
							}, func() {
								renderBadgeReactive(p, p.SurfaceSub, p.TextSecondary, func() string {
									m.modalRev.Track()
									return am.Item.AgentName
								})
							})
							uikit.RenderIconButton(p, "close-tarc", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
								am.Open = false
								m.bumpModal()
							})
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

						ui.Row().Style(style.Padding(8, 16), style.Gap(10), style.Background(p.SurfaceSub), style.Align(style.Center), style.Wrap(true)).Children(func() {
							ui.Show(func() bool {
								m.modalRev.Track()
								return am.Item.WorkDir != ""
							}, func() {
								ui.Text(func() string {
									m.modalRev.Track()
									return i18n.Tf("t_termcmd_archive_meta_dir", i18n.Args{"dir": am.Item.WorkDir})
								}).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
							})
							ui.Show(func() bool {
								m.modalRev.Track()
								return am.Item.Command != ""
							}, func() {
								ui.Text(func() string {
									m.modalRev.Track()
									return i18n.Tf("t_termcmd_archive_meta_cmd", i18n.Args{"cmd": am.Item.Command})
								}).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted)).Direction(ui.LeftToRight)
							})
							ui.Show(func() bool {
								m.modalRev.Track()
								return am.Item.ArchivedAt != ""
							}, func() {
								ui.Text(func() string {
									m.modalRev.Track()
									return i18n.Tf("t_termcmd_archive_meta_archived_at", i18n.Args{"time": am.Item.ArchivedAt})
								}).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
							})
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

						ui.ScrollView().Key("term-arc-scroll").Style(style.Grow(1), style.MinHeight(220), style.MaxHeight(380), style.Background(p.Input)).Children(func() {
							ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(14, 16)).Children(func() {
								ui.Text(func() string {
									m.modalRev.Track()
									body := strings.TrimSpace(am.Item.Transcript)
									if body == "" {
										return i18n.T("t_termcmd_archive_empty_body")
									}
									return body
								}).Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).Direction(ui.LeftToRight)
							})
						})

						ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))
						ui.Row().Style(style.Height(48), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
							uikit.RenderPillButton(p, "tarc-copy", uikit.IconCopy, i18n.T("t_termcmd_archive_copy_btn"), false, func() {
								arc := am.Item
								m.copyToClipboard(arc.Transcript)
								m.toast(i18n.T("t_termcmd_toast_archive_copied"), arc.Title, "info")
								uikit.MarkScopedUpdate()
							})
							ui.Show(func() bool {
								m.modalRev.Track()
								return am.Item.WorkDir != ""
							}, func() {
								uikit.RenderPillButton(p, "tarc-vsc", uikit.IconCode, i18n.T("t_termcmd_archive_open_vscode_btn"), false, func() {
									arc := am.Item
									_ = m.launchVSCode(registry.VSCodeOpenOptions{
										Path:   arc.WorkDir,
										IsWSL:  arc.IsWSL,
										Distro: arc.Distro,
									})
									uikit.MarkScopedUpdate()
								})
							})
							uikit.RenderPillButton(p, "tarc-del", uikit.IconTrash, i18n.T("t_termcmd_archive_delete_btn"), false, func() {
								m.DeleteArchivedConversation(am.Item.ID)
								m.bumpModal()
								m.bumpSidebar()
							})
							ui.Spacer()
							uikit.RenderPrimaryAction(p, "tarc-reopen", uikit.IconPlay, i18n.T("t_termcmd_archive_reopen_btn"), func() {
								m.ReopenArchivedConversationAsync(am.Item)
								m.bumpModal()
								m.bumpSessionsAndChrome()
							})
						})
					})
				})
			})
		})
}

func renderTermProfileChip(p uikit.Palette, key string, pr termkit.Profile, active bool, onClick ...func()) ui.Element {
	attrs := []style.Attr{
		style.Height(28), style.Padding(0, 9), style.Radius(8), style.Align(style.Center),
		style.Gap(6), style.Cursor(style.CursorPointer), style.NoShrink(true), style.BorderWidth(1),
	}
	if active {
		attrs = append(attrs, style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
	} else {
		attrs = append(attrs,
			style.Background(p.Card), style.BorderColor(p.Border),
			style.Hover(style.Background(p.CardHover), style.BorderColor(p.BorderStrong)),
		)
	}
	btn := ui.ButtonBase().Key("tprof-"+key).Style(attrs...).Label(pr.Name)
	fg := p.TextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		uikit.RenderShellProfileIcon(p, pr.Kind, pr.Name, pr.Program, pr.OSFamily, 13, fg)
		ui.Text(pr.Name).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(fg), style.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}
