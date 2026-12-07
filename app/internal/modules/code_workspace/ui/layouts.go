package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderWorkspaceBentoLayout(p uikit.Palette) {
	if m.codeWS.Data.BentoRightSplitPercent <= 0 {
		m.codeWS.Data.BentoRightSplitPercent = 50
	} else if m.codeWS.Data.BentoRightSplitPercent < 15 {
		m.codeWS.Data.BentoRightSplitPercent = 15
	} else if m.codeWS.Data.BentoRightSplitPercent > 85 {
		m.codeWS.Data.BentoRightSplitPercent = 85
	}

	ui.SplitPercent(
		uikit.BindFloat32(&m.codeWS.Data.SplitPercent, func(float32) {
			m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceDragSaveDebounce)
		}),
		func() {
			m.renderCodeWorkspaceEditorPane(p)
		},
		func() {
			ui.SplitVerticalPercent(
				uikit.BindFloat32(&m.codeWS.Data.BentoRightSplitPercent, func(float32) {
					m.scheduleCodeWorkspaceSaveDebounced(codeWorkspaceDragSaveDebounce)
				}),
				func() {
					m.renderBentoTerminalSlot(p, true)
				},
				func() {
					m.renderBentoTerminalSlot(p, false)
				},
			).Limits(ui.SplitLimits{FirstMin: 150, SecondMin: 150}).Reset(50).
				Key("cws-bento-v").Style(style.Width(style.Fill), style.Height(style.Fill))
		},
	).Limits(ui.SplitLimits{FirstMin: 280, SecondMin: 320}).Reset(50).
		Key("cws-bento-h").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
}

func (m *Module) renderBentoTerminalSlot(p uikit.Palette, isWSL bool) {
	slotKey := "win"
	slotTitle := i18n.T("t_codews_bento_win_slot")
	badgeBg, badgeFg := p.AccentSoft, p.Accent
	if isWSL {
		slotKey = "wsl"
		slotTitle = i18n.T("t_codews_bento_wsl_slot")
		badgeBg, badgeFg = p.CyanSoft, p.Cyan
	}

	ui.Column().Key("bento-slot-"+slotKey).Style(style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0), style.Background(p.Canvas)).Children(func() {
		type bentoSlotBarKey struct {
			activeID  string
			wslTarget string
			sessHash  uint64
			qcHash    uint64
			locale    string
		}
		ui.DynamicOn(func() bentoSlotBarKey {
			m.termRev.Track()
			_ = m.dockRev.Get()
			_ = m.sidebarRev.Get()
			wslList, winList, activeWSL, activeWin := m.workspaceBentoSlots()
			list, active := winList, activeWin
			if isWSL {
				list, active = wslList, activeWSL
			}
			activeID := ""
			if active != nil {
				activeID = active.ID
			}
			var qcHash uint64
			if !isWSL {
				qcHash = hashQuickCmds(m.activeQuickCommands())
			}
			return bentoSlotBarKey{
				activeID:  activeID,
				wslTarget: firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
				sessHash:  m.hashSessionList(list, activeID),
				qcHash:    qcHash,
				locale:    i18n.Active(),
			}
		}, func(_ bentoSlotBarKey) {
			wslList, winList, activeWSL, activeWin := m.workspaceBentoSlots()
			list, active := winList, activeWin
			if isWSL {
				list, active = wslList, activeWSL
			}
			wslProfs := m.workspaceAvailableWSLProfiles()
			wslTarget := firstWSLDistroTarget(wslProfs)
			var quickCmds []codews.ProjectQuickCommand
			if !isWSL {
				quickCmds = m.activeQuickCommands()
			}

			ui.Row().Unselectable().Style(style.Padding(5, 8), style.Gap(5), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				uikit.RenderTinyTag(p, badgeBg, badgeFg, slotTitle)

				for _, s := range list {
					sCopy := s
					isCur := active != nil && sCopy.ID == active.ID
					hasAlert := m.hasVisibleTerminalAlert(sCopy)
					dotCol := m.workspaceTerminalStatusDot(p, sCopy)

					bgCol := p.SurfaceSub.Alpha(0.6)
					borderCol := p.Border.Alpha(0.6)
					hoverAttr := style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong))
					if isCur {
						bgCol = p.Accent
						borderCol = p.Accent
						hoverAttr = style.Hover(style.Background(p.Accent), style.BorderColor(p.Accent))
					} else if hasAlert {
						bgCol = p.Card
						borderCol = p.Warning.Alpha(0.5)
					}

					tbtn := ui.ButtonBase().Key("bento-t-"+slotKey+"-"+sCopy.ID).Style(
						style.Height(23), style.Padding(0, 7), style.Radius(6),
						style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer), style.NoShrink(true),
						style.Background(bgCol), style.BorderWidth(1), style.BorderColor(borderCol), hoverAttr,
					).Label(sCopy.displayTitle())
					tbtn.Children(func() {
						if hasAlert && !isCur {
							ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.Warning), style.NoShrink(true))
						} else {
							dc := dotCol
							if isCur {
								dc = p.AccentText
								if !sCopy.hasRunningPane() {
									dc = p.AccentText.Alpha(0.55)
								}
							}
							ui.Box().Style(uikit.SizeAttr(5.5, 5.5), style.Radius(99), style.Background(dc), style.NoShrink(true))
						}
						txtCol := p.TextSecondary
						fw := 500
						if isCur {
							txtCol = p.AccentText
							fw = 700
						} else if hasAlert {
							txtCol = p.Text
							fw = 600
						}
						ui.Text(uikit.TruncateText(sCopy.displayTitle(), 18)).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(txtCol), style.SingleLine(true))

						clsHoverBg := p.DangerSoft
						clsCol := p.TextMuted
						if isCur {
							clsHoverBg = p.AccentText.Alpha(0.22)
							clsCol = p.AccentText.Alpha(0.8)
						}
						cls := ui.ButtonBase().Key("bento-tc-"+slotKey+"-"+sCopy.ID).Style(
							uikit.SizeAttr(14, 14), style.Radius(4), style.Align(style.Center),
							style.Justify(style.Center), style.Cursor(style.CursorPointer),
							style.Hover(style.Background(clsHoverBg)),
						).Label(i18n.T("t_common_close"))
						cls.Children(func() {
							ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(8.5, 8.5), style.TextColor(clsCol))
						})
						cls.OnClick(uikit.Action(func() {
							m.closeTerminalSession(sCopy.ID)
						}))
					})
					tbtn.OnClick(uikit.Action(func() {
						if isWSL {
							m.codeWS.ActiveWSLTermID = sCopy.ID
						} else {
							m.codeWS.ActiveWinTermID = sCopy.ID
						}
						m.codeWS.ActiveTermID = sCopy.ID
						m.selectTerminalSession(sCopy.ID)
					}))
				}

				ui.Spacer()

				if isWSL {
					if len(wslProfs) > 0 {
						addBtn := ui.ButtonBase().Key("bento-wsl-add").Style(style.Height(23), style.Padding(0, 7), style.Radius(6), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer)).Label("+ WSL")
						addBtn.Children(func() {
							ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(10.5, 10.5), style.TextColor(p.Cyan), style.NoShrink(true))
							ui.Text("+ Agent").Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
						})
						addBtn.Menu(func(menu *ui.Menu) {
							for _, preset := range termkit.BuiltinAgentPresets() {
								pCopy := preset
								ico := uikit.MenuIconForAgent(firstNonEmpty(pCopy.BrandIconID, pCopy.ID))
								menu.Item("+ " + pCopy.ShortLabel + " (WSL)").Icon(ico).OnClick(uikit.Action(func() {
									m.LaunchWorkspaceTerminal(pCopy.ID, "", "", wslTarget, false)
								}))
							}
						})
					}
				} else {
					if len(quickCmds) > 0 {
						scBtn := ui.ButtonBase().Key("bento-win-scripts").Style(style.Height(23), style.Padding(0, 7), style.Radius(6), style.Background(p.AccentSoft), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Align(style.Center), style.Gap(4), style.Cursor(style.CursorPointer)).Label(i18n.T("t_codews_btn_scripts"))
						scBtn.Children(func() {
							ui.Icon(uikit.IconPlay).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.Accent), style.NoShrink(true))
							ui.Text(i18n.Tf("t_codews_btn_scripts_count", i18n.Args{"count": len(quickCmds)})).
								Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
						})
						scBtn.Menu(func(menu *ui.Menu) {
							for _, qc := range quickCmds {
								qcCopy := qc
								menu.Item(qcCopy.Label + " (" + qcCopy.Source + ")").Icon(uikit.MenuIconForSVG(uikit.IconPlay)).IconColor(p.Accent).OnClick(uikit.Action(func() {
									m.LaunchWorkspaceTerminal("shell", qcCopy.Command, qcCopy.Label, "win", false)
								}))
							}
						})
					}
					renderWorkspaceOSQuickBtn(p, "bento-win-new", "windows11", "+ Win", false, func() {
						m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
					})
				}
			})
		})

		ui.DynamicOn(func() string {
			m.termRev.Track()
			_ = m.dockRev.Get()
			_ = m.sidebarRev.Get()
			_, _, activeWSL, activeWin := m.workspaceBentoSlots()
			active := activeWin
			if isWSL {
				active = activeWSL
			}
			if active == nil {
				return ""
			}
			return active.ID
		}, func(activeID string) {
			if activeID == "" {
				type bentoEmptyKey struct {
					wslTarget string
					qcHash    uint64
					locale    string
				}
				ui.DynamicOn(func() bentoEmptyKey {
					m.termRev.Track()
					_ = m.sidebarRev.Get()
					var qcHash uint64
					if !isWSL {
						qcHash = hashQuickCmds(m.activeQuickCommands())
					}
					return bentoEmptyKey{
						wslTarget: firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
						qcHash:    qcHash,
						locale:    i18n.Active(),
					}
				}, func(ek bentoEmptyKey) {
					wslTarget := ek.wslTarget
					var quickCmds []codews.ProjectQuickCommand
					if !isWSL {
						quickCmds = m.activeQuickCommands()
					}
					ui.Column().Selectable().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(8), style.Padding(16)).Children(func() {
						ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(22, 22), style.TextColor(badgeFg))
						if isWSL {
							ui.Text(i18n.T("t_codews_bento_wsl_empty_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
							ui.Text(i18n.T("t_codews_bento_wsl_empty_desc")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
							ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
								tgt := wslTarget
								renderWorkspaceAgentQuickBtn(p, "bento-e-claude", "claude", "+ Claude", true, func() {
									m.LaunchWorkspaceTerminal("claude", "", "", tgt, false)
								})
								renderWorkspaceAgentQuickBtn(p, "bento-e-codex", "codex", "+ Codex", false, func() {
									m.LaunchWorkspaceTerminal("codex", "", "", tgt, false)
								})
								renderWorkspaceAgentQuickBtn(p, "bento-e-agy", "agy", "+ agy", false, func() {
									m.LaunchWorkspaceTerminal("agy", "", "", tgt, false)
								})
							})
						} else {
							ui.Text(i18n.T("t_codews_bento_win_empty_title")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
							ui.Text(i18n.T("t_codews_bento_win_empty_desc")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
							ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
								renderWorkspaceOSQuickBtn(p, "bento-e-win", "windows11", i18n.T("t_codews_btn_start_win_dev"), true, func() {
									m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
								})
								for i, qc := range quickCmds {
									if i >= 2 {
										break
									}
									qcCopy := qc
									uikit.RenderPillButton(p, fmt.Sprintf("bento-e-qc-%d", i), uikit.IconPlay, qcCopy.Label, false, func() {
										m.LaunchWorkspaceTerminal("shell", qcCopy.Command, qcCopy.Label, "win", false)
									})
								}
							})
						}
					})
				})
				return
			}
			active := m.workspaceFindSessionByID(activeID)
			if active == nil {
				return
			}
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
				m.renderTerminalSplitNode(p, active, active.Root)
			})
		})
	})
}

func (m *Module) stripVisibleSessions() []*embeddedTermSession {
	sessions := m.workspaceFilteredTerminals()
	if len(sessions) == 0 && !m.codeWS.Data.ShowAllTerminals {
		sessions = m.activeWorkspaceSessions()
	}
	return sessions
}

func (m *Module) renderWorkspaceStripLayout(p uikit.Palette) {
	ui.Column().Key("cws-strip-root").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Background(p.SurfaceSub)).Children(func() {
		type stripRailKey struct {
			focusKey      string
			activeTabName string
			showAll       bool
			filtCnt       int
			allCnt        int
			sessHash      uint64
			locale        string
		}
		ui.DynamicOn(func() stripRailKey {
			m.dockRev.Track()
			_ = m.termRev.Get()
			_ = m.editorRev.Get()
			_ = m.sidebarRev.Get()
			sessions := m.stripVisibleSessions()
			return stripRailKey{
				focusKey:      m.codeWS.StripFocusKey,
				activeTabName: m.activeTabDisplayName(),
				showAll:       m.codeWS.Data.ShowAllTerminals,
				filtCnt:       len(m.workspaceFilteredTerminals()),
				allCnt:        len(m.activeWorkspaceSessions()),
				sessHash:      m.hashSessionList(sessions, m.codeWS.StripFocusKey),
				locale:        i18n.Active(),
			}
		}, func(_ stripRailKey) {
			sessions := m.stripVisibleSessions()

			ui.Row().Unselectable().Style(style.Padding(6, 10), style.Gap(6), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Text(i18n.T("t_codews_strip_rail_label")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextMuted), style.NoShrink(true))

				codeLbl := i18n.T("t_codews_strip_code_col")
				if tab := m.activeCodeTab(); tab != nil {
					codeLbl = codeLbl + " · " + tab.Name
				}
				uikit.RenderToggleChip(p, "strip-nav-code", codeLbl, m.codeWS.StripFocusKey == "" || m.codeWS.StripFocusKey == "code", func() {
					m.codeWS.StripFocusKey = "code"
					m.codeWS.StripScrollIntoKey = "code"
					m.dockRev.Bump()
				})

				for _, s := range sessions {
					sCopy := s
					focused := m.codeWS.StripFocusKey == sCopy.ID
					hasAlert := m.hasVisibleTerminalAlert(sCopy)
					dot := m.workspaceTerminalStatusDot(p, sCopy)

					bgCol := p.Canvas
					borderCol := p.Border
					hoverAttr := style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong))
					if focused {
						bgCol = p.Accent
						borderCol = p.Accent
						hoverAttr = style.Hover(style.Background(p.Accent), style.BorderColor(p.Accent))
					} else if hasAlert {
						bgCol = p.Card
						borderCol = p.Warning.Alpha(0.5)
					}

					chip := ui.ButtonBase().Key("strip-nav-"+sCopy.ID).Style(
						style.Height(25), style.Padding(0, 8), style.Radius(99),
						style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer), style.NoShrink(true),
						style.Background(bgCol), style.BorderWidth(1), style.BorderColor(borderCol), hoverAttr,
					).Label(sCopy.displayTitle())
					chip.Children(func() {
						if hasAlert && !focused {
							ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.Warning), style.NoShrink(true))
						} else {
							dc := dot
							if focused {
								dc = p.AccentText
							}
							ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(dc), style.NoShrink(true))
						}
						fg := p.TextSecondary
						fw := 500
						if focused {
							fg = p.AccentText
							fw = 700
						} else if hasAlert {
							fg = p.Text
							fw = 600
						}
						ui.Text(uikit.TruncateText(sCopy.displayTitle(), 20)).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.SingleLine(true))
					})
					chip.OnClick(uikit.Action(func() {
						m.codeWS.StripFocusKey = sCopy.ID
						m.codeWS.StripScrollIntoKey = sCopy.ID
						m.codeWS.ActiveTermID = sCopy.ID
						m.selectTerminalSession(sCopy.ID)
						m.dockRev.Bump()
					}))
				}

				ui.Spacer()

				scopeLbl := i18n.Tf("t_codews_term_scope_proj", i18n.Args{"count": len(m.workspaceFilteredTerminals())})
				if m.codeWS.Data.ShowAllTerminals {
					scopeLbl = i18n.Tf("t_codews_term_scope_all", i18n.Args{"count": len(m.activeWorkspaceSessions())})
				}
				uikit.RenderToggleChip(p, "strip-scope", scopeLbl, m.codeWS.Data.ShowAllTerminals, func() {
					m.codeWS.Data.ShowAllTerminals = !m.codeWS.Data.ShowAllTerminals
					m.saveCodeWorkspaceAsync()
					m.dockRev.Bump()
				})

				addColBtn := ui.ButtonBase().Key("strip-add-col").Style(style.Height(26), style.Padding(0, 9), style.Radius(6), style.Background(p.Accent), style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer)).Label(i18n.T("t_codews_strip_add_col"))
				addColBtn.Children(func() {
					ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(11, 11), style.TextColor(style.Hex("#FFFFFF")), style.NoShrink(true))
					ui.Text(i18n.T("t_codews_strip_add_col")).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(style.Hex("#FFFFFF")), style.SingleLine(true))
				})
				addColBtn.Menu(func(menu *ui.Menu) {
					m.buildTerminalEnvAgentMenu(menu, func(target, agentID string) {
						m.LaunchWorkspaceTerminal(agentID, "", "", target, false)
					})
				})
			})
		})

		ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Children(func() {
			ui.Row().Style(style.Height(style.Fill), style.Padding(10), style.Gap(10), style.Align(style.Stretch)).Children(func() {
				codeCard := ui.Column().Key("strip-col-code").Style(
					style.Width(func() float32 {
						m.dockRev.Track()
						return m.stripColumnWidthPx("code")
					}),
					style.NoShrink(true), style.Height(style.Fill), style.Radius(10),
					style.Background(p.Canvas), style.Overflow(style.Clip),
					style.BorderWidth(func() float32 {
						m.dockRev.Track()
						if m.codeWS.StripFocusKey == "" || m.codeWS.StripFocusKey == "code" {
							return 1.5
						}
						return 1
					}),
					style.BorderColor(func() style.Color {
						m.dockRev.Track()
						if m.codeWS.StripFocusKey == "" || m.codeWS.StripFocusKey == "code" {
							return p.Accent
						}
						return p.Border
					}),
				)
				ui.Effect(func() {
					m.dockRev.Track()
					if m.codeWS.StripScrollIntoKey == "code" {
						m.codeWS.StripScrollIntoKey = ""
						codeCard.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center, Animation: &ui.Smooth})
					}
				})
				codeCard.Children(func() {
					type stripCodeHdrKey struct {
						focused       bool
						widthPreset   string
						activeTabName string
						iconPack      uikit.FileIconPackID
						locale        string
					}
					ui.DynamicOn(func() stripCodeHdrKey {
						m.dockRev.Track()
						_ = m.editorRev.Get()
						return stripCodeHdrKey{
							focused:       m.codeWS.StripFocusKey == "" || m.codeWS.StripFocusKey == "code",
							widthPreset:   m.stripColumnWidthPreset("code"),
							activeTabName: m.activeTabDisplayName(),
							iconPack:      m.effectiveFileIconPack(),
							locale:        i18n.Active(),
						}
					}, func(hk stripCodeHdrKey) {
						m.renderStripColumnHeader(p, "code", i18n.T("t_codews_strip_code_col"), "", hk.focused, false, func() {
							m.focusWorkspaceStage("code")
						}, nil)
					})
					m.renderCodeWorkspaceEditorPane(p)
				})

				ui.For(func() []string {
					m.termRev.Track()
					_ = m.dockRev.Get()
					_ = m.sidebarRev.Get()
					sessions := m.stripVisibleSessions()
					ids := make([]string, 0, len(sessions))
					for _, s := range sessions {
						if s != nil {
							ids = append(ids, s.ID)
						}
					}
					return ids
				}, func(id string) string { return id }, func(sid string) {
					sCopy := m.workspaceFindSessionByID(sid)
					if sCopy == nil {
						return
					}
					card := ui.Column().Key("strip-col-"+sCopy.ID).Style(
						style.Width(func() float32 {
							m.dockRev.Track()
							return m.stripColumnWidthPx(sCopy.ID)
						}),
						style.NoShrink(true), style.Height(style.Fill), style.Radius(10),
						style.Background(p.Canvas), style.Overflow(style.Clip),
						style.BorderWidth(func() float32 {
							m.dockRev.Track()
							_ = m.termRev.Get()
							if m.codeWS.StripFocusKey == sCopy.ID {
								return 1.5
							}
							if m.hasVisibleTerminalAlert(sCopy) {
								return 1.4
							}
							return 1
						}),
						style.BorderColor(func() style.Color {
							m.dockRev.Track()
							_ = m.termRev.Get()
							if m.codeWS.StripFocusKey == sCopy.ID {
								return p.Accent
							}
							if m.hasVisibleTerminalAlert(sCopy) {
								return p.Warning.Alpha(0.55)
							}
							return p.Border
						}),
					)
					ui.Effect(func() {
						m.dockRev.Track()
						if m.codeWS.StripScrollIntoKey == sCopy.ID {
							m.codeWS.StripScrollIntoKey = ""
							card.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center, Animation: &ui.Smooth})
						}
					})
					card.Children(func() {
						type stripTermHdrKey struct {
							focused     bool
							hasAlert    bool
							isWSL       bool
							widthPreset string
							title       string
							badgesHash  uint64
							locale      string
						}
						ui.DynamicOn(func() stripTermHdrKey {
							m.dockRev.Track()
							_ = m.termRev.Get()
							return stripTermHdrKey{
								focused:     m.codeWS.StripFocusKey == sCopy.ID,
								hasAlert:    m.hasVisibleTerminalAlert(sCopy),
								isWSL:       isSessionWSL(sCopy),
								widthPreset: m.stripColumnWidthPreset(sCopy.ID),
								title:       sCopy.displayTitle(),
								badgesHash:  m.hashSessionBadges(sCopy),
								locale:      i18n.Active(),
							}
						}, func(hk stripTermHdrKey) {
							envTag := "Win"
							if hk.isWSL {
								envTag = "WSL"
							}
							m.renderStripColumnHeader(p, sCopy.ID, hk.title, envTag, hk.focused, hk.hasAlert, func() {
								m.focusWorkspaceStage("term:" + sCopy.ID)
							}, func() {
								m.closeTerminalSession(sCopy.ID)
							})
						})
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
							m.renderTerminalSplitNode(p, sCopy, sCopy.Root)
						})
					})
				})

				type stripTailKey struct {
					wslTarget string
					locale    string
				}
				ui.DynamicOn(func() stripTailKey {
					m.termRev.Track()
					return stripTailKey{
						wslTarget: firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
						locale:    i18n.Active(),
					}
				}, func(tk stripTailKey) {
					wslTarget := tk.wslTarget
					ui.Column().Key("strip-col-new").Style(style.Width(220), style.NoShrink(true), style.Height(style.Fill), style.Radius(10), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Padding(14), style.Align(style.Center), style.Justify(style.Center), style.Gap(8)).Children(func() {
						ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(22, 22), style.TextColor(p.Accent))
						ui.Text(i18n.T("t_codews_strip_add_col")).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
						ui.Text(i18n.T("t_codews_strip_add_col_desc")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
						renderWorkspaceOSQuickBtn(p, "strip-tail-win", "windows11", i18n.T("t_codews_btn_start_win_dev"), true, func() {
							m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
						})
						if wslTarget != "" {
							renderWorkspaceAgentQuickBtn(p, "strip-tail-claude", "claude", "+ WSL Claude", true, func() {
								m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
							})
							renderWorkspaceAgentQuickBtn(p, "strip-tail-codex", "codex", "+ WSL Codex", false, func() {
								m.LaunchWorkspaceTerminal("codex", "", "", wslTarget, false)
							})
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderStripColumnHeader(p uikit.Palette, key, title, envTag string, focused, attention bool, onStage func(), onClose func()) {
	bg := p.Card
	curPreset := m.stripColumnWidthPreset(key)

	ui.Row().Unselectable().Style(style.Height(32), style.NoShrink(true), style.Padding(0, 8), style.Gap(5), style.Align(style.Center), style.Background(bg), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		if envTag == "WSL" {
			uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, "WSL")
		} else if envTag == "Win" {
			uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, "Win")
		} else {
			if tab := m.activeCodeTab(); tab != nil {
				m.renderFileIcon(p, tab.Name, 14)
			} else {
				ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
			}
		}

		ui.Text(title).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
		if key != "code" {
			if stSess := m.workspaceFindSessionByID(key); stSess != nil {
				m.renderSessionStatusBadges(p, stSess)
			}
		}
		if attention && !focused {
			m.renderGentleAlertTag(p)
		}

		for _, wp := range []struct{ id, lblKey string }{
			{"narrow", "t_codews_strip_w_narrow"},
			{"normal", "t_codews_strip_w_normal"},
			{"wide", "t_codews_strip_w_wide"},
		} {
			wpID := wp.id
			uikit.RenderToggleChip(p, "sw-"+key+"-"+wpID, i18n.T(wp.lblKey), curPreset == wpID, func() {
				m.codeWS.StripFocusKey = key
				m.setStripColumnWidthPreset(key, wpID)
				m.dockRev.Bump()
			})
		}

		if onStage != nil {
			uikit.RenderPillButton(p, "sfocus-"+key, uikit.IconMaximize, i18n.T("t_codews_layout_stage"), false, func() {
				onStage()
			})
		}

		if onClose != nil {
			cls := ui.ButtonBase().Key("scls-"+key).Style(
				uikit.SizeAttr(20, 20), style.Radius(4), style.Align(style.Center),
				style.Justify(style.Center), style.Cursor(style.CursorPointer),
				style.Hover(style.Background(p.DangerSoft)),
			).Label(i18n.T("t_common_close"))
			cls.Children(func() {
				ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), style.TextColor(p.TextMuted))
			})
			cls.OnClick(uikit.Action(onClose))
		}
	})
}

func (m *Module) resolveStageTargets() (mainStageSess *embeddedTermSession, peekSess *embeddedTermSession) {
	if strings.HasPrefix(m.codeWS.StageTarget, "term:") {
		tid := strings.TrimPrefix(m.codeWS.StageTarget, "term:")
		mainStageSess = m.workspaceFindSessionByID(tid)
		if mainStageSess == nil {
			m.codeWS.StageTarget = "code"
		}
	}
	if m.codeWS.StagePeekTermID != "" {
		cand := m.workspaceFindSessionByID(m.codeWS.StagePeekTermID)
		if cand != nil && (mainStageSess == nil || cand.ID != mainStageSess.ID) {
			peekSess = cand
		} else {
			m.codeWS.StagePeekTermID = ""
		}
	}
	return mainStageSess, peekSess
}

func (m *Module) renderWorkspaceStageLayout(p uikit.Palette) {
	ui.Box().Key("cws-stage-box").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Background(p.Canvas)).Children(func() {
				ui.DynamicOn(func() string {
					m.dockRev.Track()
					_ = m.termRev.Get()
					mainStageSess, _ := m.resolveStageTargets()
					if mainStageSess == nil {
						return "code"
					}
					return "term:" + mainStageSess.ID
				}, func(stageKey string) {
					if stageKey == "code" {
						m.renderCodeWorkspaceEditorPane(p)
						return
					}
					sid := strings.TrimPrefix(stageKey, "term:")
					mainStageSess := m.workspaceFindSessionByID(sid)
					if mainStageSess == nil {
						m.renderCodeWorkspaceEditorPane(p)
						return
					}
					type stageTermHdrKey struct {
						isWSL      bool
						running    bool
						hasAlert   bool
						title      string
						badgesHash uint64
						locale     string
					}
					ui.DynamicOn(func() stageTermHdrKey {
						m.termRev.Track()
						_ = m.dockRev.Get()
						return stageTermHdrKey{
							isWSL:      isSessionWSL(mainStageSess),
							running:    mainStageSess.hasRunningPane(),
							hasAlert:   m.hasVisibleTerminalAlert(mainStageSess),
							title:      mainStageSess.displayTitle(),
							badgesHash: m.hashSessionBadges(mainStageSess),
							locale:     i18n.Active(),
						}
					}, func(hk stageTermHdrKey) {
						envTag := "Win"
						envBg, envFg := p.AccentSoft, p.Accent
						if hk.isWSL {
							envTag = "WSL"
							envBg, envFg = p.CyanSoft, p.Cyan
						}
						ui.Row().Unselectable().Style(style.Height(36), style.NoShrink(true), style.Padding(0, 12), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
							uikit.RenderTinyTag(p, envBg, envFg, envTag)
							ui.Box().Style(uikit.SizeAttr(6.5, 6.5), style.Radius(99), style.Background(m.workspaceTerminalStatusDot(p, mainStageSess)), style.NoShrink(true))
							ui.Text(hk.title).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
							m.renderSessionStatusBadges(p, mainStageSess)
							uikit.RenderPillButton(p, "stage-back-code", uikit.IconCode, i18n.T("t_codews_btn_back_to_code"), true, func() {
								m.focusWorkspaceStage("code")
							})
							uikit.RenderDangerAction(p, "stage-close-term", uikit.IconClose, i18n.T("t_common_close"), func() {
								id := mainStageSess.ID
								m.codeWS.StageTarget = "code"
								m.closeTerminalSession(id)
							})
						})
					})
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
						m.renderTerminalSplitNode(p, mainStageSess, mainStageSess.Root)
					})
				})
			})

			ui.Show(func() bool {
				m.dockRev.Track()
				return !m.codeWS.Data.StageDockCollapsed
			}, func() {
				ui.Box().Style(style.Width(1), style.Height(style.Fill), style.Background(p.Divider))

				ui.Column().Key("cws-stage-dock").Style(style.Width(268), style.NoShrink(true), style.Height(style.Fill), style.Background(p.Rail)).Children(func() {
					ui.Row().Unselectable().Style(style.Height(34), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconBroadcast).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
						ui.Text(i18n.T("t_codews_stage_dock_title")).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						ui.Text(func() string {
							m.termRev.Track()
							_ = m.dockRev.Get()
							_ = m.sidebarRev.Get()
							return fmt.Sprintf("%d", len(m.stripVisibleSessions()))
						}).Style(style.FontSize(p.FS(10.5)), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
					})

					ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
						type stageDockListKey struct {
							mainID        string
							peekID        string
							activeTabName string
							tabCount      int
							listHash      uint64
							iconPack      uikit.FileIconPackID
							locale        string
						}
						ui.DynamicOn(func() stageDockListKey {
							m.dockRev.Track()
							_ = m.termRev.Get()
							_ = m.editorRev.Get()
							_ = m.sidebarRev.Get()
							sessions := m.stripVisibleSessions()
							mainStageSess, peekSess := m.resolveStageTargets()
							mainID, peekID := "", ""
							if mainStageSess != nil {
								mainID = mainStageSess.ID
							}
							if peekSess != nil {
								peekID = peekSess.ID
							}
							h := m.hashSessionList(sessions, mainID)
							h = fnvMixStr(h, peekID)
							for _, s := range sessions {
								if s != nil {
									h = fnvMixStr(h, strings.Join(terminalTailPreviewLines(s, 3), "\n"))
								}
							}
							return stageDockListKey{
								mainID:        mainID,
								peekID:        peekID,
								activeTabName: m.activeTabDisplayName(),
								tabCount:      len(m.codeWS.Tabs),
								listHash:      h,
								iconPack:      m.effectiveFileIconPack(),
								locale:        i18n.Active(),
							}
						}, func(_ stageDockListKey) {
							sessions := m.stripVisibleSessions()
							mainStageSess, peekSess := m.resolveStageTargets()
							ui.Column().Style(style.Padding(8), style.Gap(8)).Children(func() {
								onCode := mainStageSess == nil
								codeBorderW := float32(1)
								codeBorderCol := p.Border
								if onCode {
									codeBorderW = 1.5
									codeBorderCol = p.Accent
								}
								ui.Column().Key("dock-code-card").Style(
									style.Width(style.Fill), style.Padding(9, 10), style.Gap(5),
									style.Radius(8), style.Background(p.Card),
									style.BorderWidth(codeBorderW), style.BorderColor(codeBorderCol),
								).Children(func() {
									ui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
										if tab := m.activeCodeTab(); tab != nil {
											m.renderFileIcon(p, tab.Name, 15)
											ui.Text(tab.Name).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
										} else {
											ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Accent), style.NoShrink(true))
											ui.Text(i18n.T("t_codews_stage_code_card")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
										}
										if onCode {
											uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_codews_stage_on_stage"))
										}
									})
									ui.Text(i18n.Tf("t_codews_stage_tabs_count", i18n.Args{"count": len(m.codeWS.Tabs)})).
										Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
									if !onCode {
										uikit.RenderPillButton(p, "dock-swap-code", uikit.IconSwitch, i18n.T("t_codews_btn_swap_stage"), true, func() {
											m.focusWorkspaceStage("code")
										})
									}
								})

								for _, s := range sessions {
									sCopy := s
									isMain := mainStageSess != nil && mainStageSess.ID == sCopy.ID
									isPeek := peekSess != nil && peekSess.ID == sCopy.ID
									dot := m.workspaceTerminalStatusDot(p, sCopy)
									envTag := "Win"
									envBg, envFg := p.AccentSoft, p.Accent
									if isSessionWSL(sCopy) {
										envTag = "WSL"
										envBg, envFg = p.CyanSoft, p.Cyan
									}
									hasAlert := m.hasVisibleTerminalAlert(sCopy)
									borderW := float32(1)
									borderCol := p.Border
									if isMain {
										borderW = 1.5
										borderCol = p.Accent
									} else if isPeek {
										borderW = 1.5
										borderCol = p.Cyan
									} else if hasAlert {
										borderW = 1.4
										borderCol = p.Warning.Alpha(0.55)
									}
									ui.Column().Key("dock-term-"+sCopy.ID).Style(
										style.Width(style.Fill), style.Padding(9, 10), style.Gap(6),
										style.Radius(8), style.Background(p.Card),
										style.BorderWidth(borderW), style.BorderColor(borderCol),
									).Children(func() {
										ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
											ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(dot), style.NoShrink(true))
											uikit.RenderTinyTag(p, envBg, envFg, envTag)
											ui.Text(uikit.TruncateText(sCopy.displayTitle(), 18)).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
										})

										lines := terminalTailPreviewLines(sCopy, 3)
										ui.Column().Style(style.Width(style.Fill), style.Padding(6, 7), style.Gap(2), style.Radius(6), style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
											if len(lines) == 0 {
												ui.Text(i18n.T("t_codews_stage_no_output")).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.TextMuted), style.SingleLine(true))
											} else {
												for idx, ln := range lines {
													col := p.TextSecondary
													if idx == len(lines)-1 {
														col = p.Text
													}
													ui.Text(ln).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(col), style.SingleLine(true)).Direction(ui.LeftToRight)
												}
											}
										})

										ui.Row().Style(style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
											if isMain {
												uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, i18n.T("t_codews_stage_on_stage"))
												uikit.RenderPillButton(p, "dock-ret-"+sCopy.ID, uikit.IconCode, i18n.T("t_codews_btn_back_to_code"), false, func() {
													m.focusWorkspaceStage("code")
												})
											} else {
												uikit.RenderPillButton(p, "dock-sw-"+sCopy.ID, uikit.IconSwitch, i18n.T("t_codews_btn_swap_stage"), false, func() {
													m.focusWorkspaceStage("term:" + sCopy.ID)
												})
												peekLbl := i18n.T("t_codews_btn_quick_peek")
												if isPeek {
													peekLbl = i18n.T("t_codews_btn_hide_peek")
												}
												uikit.RenderPillButton(p, "dock-pk-"+sCopy.ID, uikit.IconEye, peekLbl, isPeek, func() {
													m.toggleStageQuickPeek(sCopy.ID)
												})
											}
										})
									})
								}
							})
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					type stageDockFooterKey struct {
						wslTarget string
						locale    string
					}
					ui.DynamicOn(func() stageDockFooterKey {
						m.termRev.Track()
						return stageDockFooterKey{
							wslTarget: firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
							locale:    i18n.Active(),
						}
					}, func(fk stageDockFooterKey) {
						wslTarget := fk.wslTarget
						ui.Row().Style(style.Padding(7, 8), style.Gap(5), style.Wrap(true), style.Background(p.Card), style.NoShrink(true)).Children(func() {
							renderWorkspaceOSQuickBtn(p, "dock-new-win", "windows11", "+ Win", false, func() {
								m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
							})
							if wslTarget != "" {
								renderWorkspaceAgentQuickBtn(p, "dock-new-claude", "claude", "+ Claude", true, func() {
									m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
								})
								renderWorkspaceAgentQuickBtn(p, "dock-new-codex", "codex", "+ Codex", false, func() {
									m.LaunchWorkspaceTerminal("codex", "", "", wslTarget, false)
								})
							}
						})
					})
				})
			})
		})

		ui.DynamicOn(func() string {
			m.dockRev.Track()
			_ = m.termRev.Get()
			_, peekSess := m.resolveStageTargets()
			if peekSess == nil {
				return ""
			}
			return peekSess.ID
		}, func(peekID string) {
			if peekID == "" {
				return
			}
			peekSess := m.workspaceFindSessionByID(peekID)
			if peekSess == nil {
				return
			}
			drawer := ui.Column().Key("cws-stage-peek").Style(
				style.Position(style.Absolute), style.Top(12), style.Bottom(12),
				style.InsetEnd(func() float32 {
					m.dockRev.Track()
					if !m.codeWS.Data.StageDockCollapsed {
						return 280
					}
					return 12
				}),
				style.Width(540), style.Overflow(style.Clip), style.ZIndex(12),
			)
			uikit.StyleFloatingPanel(drawer, p, 12, true)
			drawer.Children(func() {
				type stagePeekHdrKey struct {
					title      string
					badgesHash uint64
					locale     string
				}
				ui.DynamicOn(func() stagePeekHdrKey {
					m.termRev.Track()
					_ = m.dockRev.Get()
					return stagePeekHdrKey{
						title:      peekSess.displayTitle(),
						badgesHash: m.hashSessionBadges(peekSess),
						locale:     i18n.Active(),
					}
				}, func(pk stagePeekHdrKey) {
					ui.Row().Unselectable().Style(style.Height(36), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
						uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, i18n.T("t_codews_stage_peek_title"))
						ui.Text(pk.title).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						m.renderSessionStatusBadges(p, peekSess)
						uikit.RenderPillButton(p, "peek-promote", uikit.IconMaximize, i18n.T("t_codews_btn_promote_stage"), true, func() {
							m.focusWorkspaceStage("term:" + peekSess.ID)
						})
						uikit.RenderPillButton(p, "peek-close", uikit.IconClose, i18n.T("t_codews_btn_hide_peek"), false, func() {
							m.codeWS.StagePeekTermID = ""
							m.dockRev.Bump()
						})
					})
				})
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
					m.renderTerminalSplitNode(p, peekSess, peekSess.Root)
				})
			})
		})
	})
}

func (m *Module) renderWorkspaceMatrixLayout(p uikit.Palette) {
	ui.Box().Key("cws-matrix-box").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinWidth(0), style.MinHeight(0), style.Background(p.SurfaceSub)).Children(func() {
			type matrixBarKey struct {
				runningCnt     int
				attnCnt        int
				filtCnt        int
				allCnt         int
				showAll        bool
				codeDrawerOpen bool
				wslTarget      string
				locale         string
			}
			ui.DynamicOn(func() matrixBarKey {
				m.dockRev.Track()
				_ = m.termRev.Get()
				_ = m.sidebarRev.Get()
				cells := m.workspaceMatrixSessions()
				runningCnt, attnCnt := 0, 0
				for _, s := range cells {
					if m.hasVisibleTerminalAlert(s) {
						attnCnt++
					}
					if s.hasRunningPane() {
						runningCnt++
					}
				}
				return matrixBarKey{
					runningCnt:     runningCnt,
					attnCnt:        attnCnt,
					filtCnt:        len(m.workspaceFilteredTerminals()),
					allCnt:         len(m.activeWorkspaceSessions()),
					showAll:        m.codeWS.Data.ShowAllTerminals,
					codeDrawerOpen: m.codeWS.MatrixCodeDrawerOpen,
					wslTarget:      firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
					locale:         i18n.Active(),
				}
			}, func(mk matrixBarKey) {
				wslTarget := mk.wslTarget
				ui.Row().Unselectable().Style(style.Padding(6, 12), style.Gap(7), style.Align(style.Center), style.Wrap(true), style.Background(p.Card), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
					ui.Icon(uikit.IconGrid).Style(uikit.SizeAttr(13.5, 13.5), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(i18n.T("t_codews_matrix_title")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
					uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_codews_matrix_summary", i18n.Args{
						"running":   mk.runningCnt,
						"attention": mk.attnCnt,
					}))
					mScopeLbl := i18n.Tf("t_codews_term_scope_proj", i18n.Args{"count": mk.filtCnt})
					if mk.showAll {
						mScopeLbl = i18n.Tf("t_codews_term_scope_all", i18n.Args{"count": mk.allCnt})
					}
					uikit.RenderToggleChip(p, "mat-scope", mScopeLbl, mk.showAll, func() {
						m.codeWS.Data.ShowAllTerminals = !m.codeWS.Data.ShowAllTerminals
						m.saveCodeWorkspaceAsync()
						m.dockRev.Bump()
					})

					ui.Spacer()

					uikit.RenderToggleChip(p, "mat-code-peek", i18n.T("t_codews_matrix_code_peek"), mk.codeDrawerOpen, func() {
						m.codeWS.MatrixCodeDrawerOpen = !m.codeWS.MatrixCodeDrawerOpen
						m.dockRev.Bump()
					})

					if wslTarget != "" {
						renderWorkspaceAgentQuickBtn(p, "mat-add-claude", "claude", "+ WSL Claude", true, func() {
							m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
						})
						renderWorkspaceAgentQuickBtn(p, "mat-add-codex", "codex", "+ WSL Codex", false, func() {
							m.LaunchWorkspaceTerminal("codex", "", "", wslTarget, false)
						})
					}
					renderWorkspaceOSQuickBtn(p, "mat-add-win", "windows11", "+ Win Shell", false, func() {
						m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
					})
				})
			})

			renderCell := func(slotIdx int) {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
					ui.DynamicOn(func() string {
						m.termRev.Track()
						_ = m.dockRev.Get()
						_ = m.sidebarRev.Get()
						cells := m.workspaceMatrixSessions()
						if slotIdx < len(cells) && cells[slotIdx] != nil {
							return cells[slotIdx].ID
						}
						return ""
					}, func(sessID string) {
						if sessID == "" {
							type matEmptyKey struct {
								wslTarget string
								locale    string
							}
							ui.DynamicOn(func() matEmptyKey {
								m.termRev.Track()
								return matEmptyKey{
									wslTarget: firstWSLDistroTarget(m.workspaceAvailableWSLProfiles()),
									locale:    i18n.Active(),
								}
							}, func(ek matEmptyKey) {
								wslTarget := ek.wslTarget
								ui.Column().Key(fmt.Sprintf("mat-empty-%d", slotIdx)).Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Radius(9), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.Border), style.Padding(14), style.Align(style.Center), style.Justify(style.Center), style.Gap(7)).Children(func() {
									ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(20, 20), style.TextColor(p.TextMuted))
									ui.Text(i18n.T("t_codews_matrix_empty_slot")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text))
									ui.Text(i18n.T("t_codews_matrix_empty_desc")).Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
									ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
										if wslTarget != "" {
											renderWorkspaceAgentQuickBtn(p, fmt.Sprintf("mat-ec-%d", slotIdx), "claude", "+ WSL Claude", true, func() {
												m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
											})
										}
										renderWorkspaceOSQuickBtn(p, fmt.Sprintf("mat-ew-%d", slotIdx), "windows11", "+ Win", false, func() {
											m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
										})
									})
								})
							})
							return
						}

						sCopy := m.workspaceFindSessionByID(sessID)
						if sCopy == nil {
							return
						}
						ui.Column().Key("mat-cell-"+sCopy.ID).Style(
							style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Radius(9),
							style.Background(p.Canvas), style.Overflow(style.Clip),
							style.BorderWidth(func() float32 {
								m.termRev.Track()
								if m.hasVisibleTerminalAlert(sCopy) {
									return 1.4
								}
								return 1
							}),
							style.BorderColor(func() style.Color {
								m.termRev.Track()
								if m.hasVisibleTerminalAlert(sCopy) {
									return p.Warning.Alpha(0.55)
								}
								return p.Border
							}),
						).Children(func() {
							type matCellHdrKey struct {
								isWSL      bool
								running    bool
								hasAlert   bool
								title      string
								badgesHash uint64
								locale     string
							}
							ui.DynamicOn(func() matCellHdrKey {
								m.termRev.Track()
								_ = m.dockRev.Get()
								return matCellHdrKey{
									isWSL:      isSessionWSL(sCopy),
									running:    sCopy.hasRunningPane(),
									hasAlert:   m.hasVisibleTerminalAlert(sCopy),
									title:      sCopy.displayTitle(),
									badgesHash: m.hashSessionBadges(sCopy),
									locale:     i18n.Active(),
								}
							}, func(hk matCellHdrKey) {
								envTag := "Win"
								envBg, envFg := p.AccentSoft, p.Accent
								if hk.isWSL {
									envTag = "WSL"
									envBg, envFg = p.CyanSoft, p.Cyan
								}
								hasAlert := hk.hasAlert
								ui.Row().Unselectable().Style(style.Height(30), style.NoShrink(true), style.Padding(0, 8), style.Gap(5), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
									ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(m.workspaceTerminalStatusDot(p, sCopy)), style.NoShrink(true))
									uikit.RenderTinyTag(p, envBg, envFg, envTag)
									ui.Text(hk.title).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
									m.renderSessionStatusBadges(p, sCopy)
									if hasAlert {
										m.renderGentleAlertTag(p)
									}
									uikit.RenderPillButton(p, "mat-foc-"+sCopy.ID, uikit.IconMaximize, i18n.T("t_codews_matrix_focus_btn"), hasAlert, func() {
										m.focusWorkspaceStage("term:" + sCopy.ID)
									})

									cls := ui.ButtonBase().Key("mat-cls-"+sCopy.ID).Style(
										uikit.SizeAttr(18, 18), style.Radius(4), style.Align(style.Center),
										style.Justify(style.Center), style.Cursor(style.CursorPointer),
										style.Hover(style.Background(p.DangerSoft)),
									).Label(i18n.T("t_common_close"))
									cls.Children(func() {
										ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), style.TextColor(p.TextMuted))
									})
									cls.OnClick(uikit.Action(func() {
										m.closeTerminalSession(sCopy.ID)
									}))
								})
							})
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
								m.renderTerminalSplitNode(p, sCopy, sCopy.Root)
							})
						})
					})
				})
			}

			ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Padding(8), style.Gap(8)).Children(func() {
				ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Gap(8), style.Align(style.Stretch)).Children(func() {
					renderCell(0)
					renderCell(1)
				})
				ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Gap(8), style.Align(style.Stretch)).Children(func() {
					renderCell(2)
					renderCell(3)
				})
			})
		})

		ui.Show(func() bool {
			m.dockRev.Track()
			return m.codeWS.MatrixCodeDrawerOpen
		}, func() {
			drawer := ui.Column().Key("cws-mat-code-drawer").Style(style.Position(style.Absolute), style.Top(44), style.Bottom(10), style.InsetEnd(10), style.Width(560), style.Overflow(style.Clip), style.ZIndex(12))
			uikit.StyleFloatingPanel(drawer, p, 12, true)
			drawer.Children(func() {
				ui.Row().Unselectable().Style(style.Height(34), style.NoShrink(true), style.Padding(0, 10), style.Gap(6), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.BorderWidth(0, 0, 1, 0)).Children(func() {
					ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(13, 13), style.TextColor(p.Accent), style.NoShrink(true))
					ui.Text(i18n.T("t_codews_matrix_code_peek")).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
					uikit.RenderPillButton(p, "mat-code-close", uikit.IconClose, i18n.T("t_codews_btn_hide_peek"), false, func() {
						m.codeWS.MatrixCodeDrawerOpen = false
						m.dockRev.Bump()
					})
				})
				m.renderCodeWorkspaceEditorPane(p)
			})
		})
	})
}

func (m *Module) workspaceTerminalStatusDot(p uikit.Palette, s *embeddedTermSession) style.Color {
	if s == nil {
		return p.TextMuted
	}
	if m.hasVisibleTerminalAlert(s) {
		return p.Warning
	}
	if s.hasRunningPane() {
		return p.Success
	}
	return p.TextMuted
}

func renderWorkspaceOSQuickBtn(p uikit.Palette, key, osFamily, label string, active bool, onClick ...func()) ui.Element {
	bgCol := p.Card
	borderCol := p.Border
	hoverAttr := style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong))
	if active {
		bgCol = p.AccentSoft
		borderCol = p.AccentBorder
		hoverAttr = style.Hover(style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
	}
	btn := ui.ButtonBase().Key("ws-osbtn-"+key).Style(
		style.Height(25), style.Padding(0, 9), style.Radius(6),
		style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Background(bgCol), style.BorderWidth(1), style.BorderColor(borderCol), hoverAttr,
	).Label(label)
	fg := p.TextSecondary
	fw := 500
	if active {
		fg = p.Accent
		fw = 600
	}
	btn.Children(func() {
		uikit.RenderOSIcon(p, osFamily, 12.5, fg)
		ui.Text(label).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}

func renderWorkspaceAgentQuickBtn(p uikit.Palette, key, agentID, label string, active bool, onClick ...func()) ui.Element {
	bgCol := p.Card
	borderCol := p.Border
	hoverAttr := style.Hover(style.Background(p.SurfaceSub), style.BorderColor(p.BorderStrong))
	if active {
		bgCol = p.AccentSoft
		borderCol = p.AccentBorder
		hoverAttr = style.Hover(style.Background(p.AccentSoft), style.BorderColor(p.AccentBorder))
	}
	btn := ui.ButtonBase().Key("ws-agbtn-"+key).Style(
		style.Height(25), style.Padding(0, 9), style.Radius(6),
		style.Align(style.Center), style.Gap(5), style.Cursor(style.CursorPointer), style.NoShrink(true),
		style.Background(bgCol), style.BorderWidth(1), style.BorderColor(borderCol), hoverAttr,
	).Label(label)
	fg := p.TextSecondary
	fw := 500
	if active {
		fg = p.Accent
		fw = 600
	}
	btn.Children(func() {
		uikit.RenderAgentPresetGlyph(p, agentID, "", 12.5, fg)
		ui.Text(label).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.SingleLine(true))
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}
