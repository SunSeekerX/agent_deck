package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderWorkspaceBentoLayout(c *ui.Context, p uikit.Palette) {
	if m.codeWS.Data.BentoRightSplitPercent < 20 || m.codeWS.Data.BentoRightSplitPercent > 80 {
		m.codeWS.Data.BentoRightSplitPercent = 50
	}
	wslList, winList, activeWSL, activeWin := m.workspaceBentoSlots()

	sp := ui.SplitPercent(
		c.Key("cws-bento-h"),
		&m.codeWS.Data.SplitPercent,
		func() {
			m.renderCodeWorkspaceEditorPane(c, p)
		},
		func() {
			vsp := ui.SplitVerticalPercent(
				c.Key("cws-bento-v"),
				&m.codeWS.Data.BentoRightSplitPercent,
				func() {
					m.renderBentoTerminalSlot(c, p, true, wslList, activeWSL)
				},
				func() {
					m.renderBentoTerminalSlot(c, p, false, winList, activeWin)
				},
			).SplitLimits(ui.SplitLimits{FirstMin: 150, SecondMin: 150}).SplitReset(50).Fill()
			if vsp.Changed() {
				m.saveCodeWorkspaceAsync()
			}
		},
	).SplitLimits(ui.SplitLimits{FirstMin: 280, SecondMin: 320}).SplitReset(50).Grow(1).MinHeight(0).FillWidth()
	if sp.Changed() {
		m.saveCodeWorkspaceAsync()
	}
}

func (m *Module) renderBentoTerminalSlot(c *ui.Context, p uikit.Palette, isWSL bool, list []*embeddedTermSession, active *embeddedTermSession) {
	af := m.activeCodeFolder()
	wslProfs := m.workspaceAvailableWSLProfiles()
	slotKey := "win"
	slotTitle := i18n.T("t_codews_bento_win_slot")
	badgeBg, badgeFg := p.AccentSoft, p.Accent
	wslTarget := ""
	if len(wslProfs) > 0 {
		wslTarget = "wsl:" + wslProfs[0].Distro
	}
	if isWSL {
		slotKey = "wsl"
		slotTitle = i18n.T("t_codews_bento_wsl_slot")
		badgeBg, badgeFg = p.CyanSoft, p.Cyan
	}

	var quickCmds []codews.ProjectQuickCommand
	if !isWSL && af != nil {
		quickCmds = m.ensureQuickCmdsLoaded(af.Path)
	}

	ui.Column(c.Key("bento-slot-" + slotKey)).Fill().MinWidth(0).MinHeight(0).Background(p.Canvas).Children(func() {
		ui.Row(c).Unselectable().Padding(5, 8).Gap(5).AlignItems(ui.Center).Wrap().
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			uikit.RenderTinyTag(c, p, badgeBg, badgeFg, slotTitle)

			if len(list) > 0 {
				var closeID string
				for _, s := range list {
					sCopy := s
					isCur := active != nil && sCopy.ID == active.ID
					hasAlert := m.hasVisibleTerminalAlert(sCopy)
					dotCol := m.workspaceTerminalStatusDot(p, sCopy)
					tbtn := ui.ButtonBase(c.Key("bento-t-"+slotKey+"-"+sCopy.ID)).Height(23).Padding(0, 7).Radius(6).
						AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(sCopy.displayTitle()).Shrink(0)
					if isCur {
						tbtn.Background(p.Accent).Border(1, p.Accent)
					} else if tbtn.Hovered() {
						tbtn.Background(p.SurfaceSub).Border(1, p.BorderStrong)
					} else if hasAlert {
						tbtn.Background(p.Card).Border(1, p.Warning.Alpha(0.5))
					} else {
						tbtn.Background(p.SurfaceSub.Alpha(0.6)).Border(1, p.Border.Alpha(0.6))
					}
					clsHit := false
					tbtn.Children(func() {
						if hasAlert && !isCur {
							ui.Icon(c, uikit.IconBell).Size(9.5, 9.5).TextColor(p.Warning).Shrink(0)
						} else {
							dc := dotCol
							if isCur {
								dc = p.AccentText
								if !sCopy.hasRunningPane() {
									dc = p.AccentText.Alpha(0.55)
								}
							}
							ui.Box(c).Size(5.5, 5.5).Radius(99).Background(dc).Shrink(0)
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
						ui.Text(c, uikit.TruncateText(sCopy.displayTitle(), 18)).FontSize(p.FS(10.5)).FontWeight(p.FW(fw)).TextColor(txtCol).SingleLine()
						cls := ui.ButtonBase(c.Key("bento-tc-"+slotKey+"-"+sCopy.ID)).Size(14, 14).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
						if cls.Hovered() {
							if isCur {
								cls.Background(p.AccentText.Alpha(0.22))
							} else {
								cls.Background(p.DangerSoft)
							}
						}
						clsCol := p.TextMuted
						if isCur {
							clsCol = p.AccentText.Alpha(0.8)
						}
						cls.Children(func() {
							ui.Icon(c, uikit.IconClose).Size(8.5, 8.5).TextColor(clsCol)
						})
						if cls.Clicked() {
							clsHit = true
							closeID = sCopy.ID
						}
					})
					if tbtn.Clicked() && !clsHit {
						if isWSL {
							m.codeWS.ActiveWSLTermID = sCopy.ID
						} else {
							m.codeWS.ActiveWinTermID = sCopy.ID
						}
						m.codeWS.ActiveTermID = sCopy.ID
						m.selectTerminalSession(sCopy.ID)
					}
				}
				if closeID != "" {
					m.closeTerminalSession(closeID)
				}
			}

			ui.Spacer(c)

			if isWSL {
				if len(wslProfs) > 0 {
					addBtn := ui.ButtonBase(c.Key("bento-wsl-add")).Height(23).Padding(0, 7).Radius(6).
						Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label("+ WSL")
					addBtn.Children(func() {
						ui.Icon(c, uikit.IconPlus).Size(10.5, 10.5).TextColor(p.Cyan).Shrink(0)
						ui.Text(c, "+ Agent").FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
					})
					addBtn.Menu(func(menu *ui.Menu) {
						for _, preset := range termkit.BuiltinAgentPresets() {
							pCopy := preset
							if menu.Item("+ " + pCopy.ShortLabel + " (WSL)").Chosen() {
								m.LaunchWorkspaceTerminal(pCopy.ID, "", "", wslTarget, false)
							}
						}
					})
				}
			} else {
				if len(quickCmds) > 0 {
					scBtn := ui.ButtonBase(c.Key("bento-win-scripts")).Height(23).Padding(0, 7).Radius(6).
						Background(p.AccentSoft).Border(1, p.AccentBorder).AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(i18n.T("t_codews_btn_scripts"))
					scBtn.Children(func() {
						ui.Icon(c, uikit.IconPlay).Size(9.5, 9.5).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.Tf("t_codews_btn_scripts_count", i18n.Args{"count": len(quickCmds)})).
							FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Accent).SingleLine()
					})
					scBtn.Menu(func(menu *ui.Menu) {
						for _, qc := range quickCmds {
							qcCopy := qc
							if menu.Item(qcCopy.Label + " (" + qcCopy.Source + ")").Chosen() {
								m.LaunchWorkspaceTerminal("shell", qcCopy.Command, qcCopy.Label, "win", false)
							}
						}
					})
				}
				if uikit.RenderPillButton(c, p, "bento-win-new", uikit.IconPlus, "+ Win", false) {
					m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
				}
			}
		})

		if active == nil {
			ui.Column(c).Selectable().Grow(1).Center().Gap(8).Padding(16).Children(func() {
				ui.Icon(c, uikit.IconTerminal).Size(22, 22).TextColor(badgeFg)
				if isWSL {
					ui.Text(c, i18n.T("t_codews_bento_wsl_empty_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					ui.Text(c, i18n.T("t_codews_bento_wsl_empty_desc")).FontSize(p.FS(11)).TextColor(p.TextMuted)
					ui.Row(c).Gap(6).Wrap().Children(func() {
						tgt := wslTarget
						if uikit.RenderPrimaryAction(c, p, "bento-e-claude", uikit.IconSparkle, "+ Claude") {
							m.LaunchWorkspaceTerminal("claude", "", "", tgt, false)
						}
						if uikit.RenderPillButton(c, p, "bento-e-codex", uikit.IconTerminal, "+ Codex", false) {
							m.LaunchWorkspaceTerminal("codex", "", "", tgt, false)
						}
						if uikit.RenderPillButton(c, p, "bento-e-agy", uikit.IconTerminal, "+ agy", false) {
							m.LaunchWorkspaceTerminal("agy", "", "", tgt, false)
						}
					})
				} else {
					ui.Text(c, i18n.T("t_codews_bento_win_empty_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					ui.Text(c, i18n.T("t_codews_bento_win_empty_desc")).FontSize(p.FS(11)).TextColor(p.TextMuted)
					ui.Row(c).Gap(6).Wrap().Children(func() {
						if uikit.RenderPrimaryAction(c, p, "bento-e-win", uikit.IconTerminal, i18n.T("t_codews_btn_start_win_dev")) {
							m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
						}
						for i, qc := range quickCmds {
							if i >= 2 {
								break
							}
							qcCopy := qc
							if uikit.RenderPillButton(c, p, fmt.Sprintf("bento-e-qc-%d", i), uikit.IconPlay, qcCopy.Label, false) {
								m.LaunchWorkspaceTerminal("shell", qcCopy.Command, qcCopy.Label, "win", false)
							}
						}
					})
				}
			})
			return
		}

		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			if active.Root != nil {
				m.renderTerminalSplitNode(c, p, active, active.Root)
			}
		})
	})
}

func (m *Module) renderWorkspaceStripLayout(c *ui.Context, p uikit.Palette) {
	sessions := m.workspaceFilteredTerminals()
	if len(sessions) == 0 && !m.codeWS.Data.ShowAllTerminals {
		sessions = m.term.Sessions
	}
	wslProfs := m.workspaceAvailableWSLProfiles()
	wslTarget := ""
	if len(wslProfs) > 0 {
		wslTarget = "wsl:" + wslProfs[0].Distro
	}

	ui.Column(c.Key("cws-strip-root")).Grow(1).MinWidth(0).MinHeight(0).Background(p.SurfaceSub).Children(func() {
		ui.Row(c).Unselectable().Padding(6, 10).Gap(6).AlignItems(ui.Center).Wrap().
			Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Text(c, i18n.T("t_codews_strip_rail_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextMuted).Shrink(0)

			codeLbl := i18n.T("t_codews_strip_code_col")
			if tab := m.activeCodeTab(); tab != nil {
				codeLbl = codeLbl + " · " + tab.Name
			}
			if uikit.RenderToggleChip(c, p, "strip-nav-code", codeLbl, m.codeWS.StripFocusKey == "" || m.codeWS.StripFocusKey == "code") {
				m.codeWS.StripFocusKey = "code"
				m.codeWS.StripScrollIntoKey = "code"
			}

			for _, s := range sessions {
				sCopy := s
				focused := m.codeWS.StripFocusKey == sCopy.ID
				hasAlert := m.hasVisibleTerminalAlert(sCopy)
				dot := m.workspaceTerminalStatusDot(p, sCopy)
				chip := ui.ButtonBase(c.Key("strip-nav-"+sCopy.ID)).Height(25).Padding(0, 8).Radius(99).
					AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(sCopy.displayTitle()).Shrink(0)
				if focused {
					chip.Background(p.Accent).Border(1, p.Accent)
				} else if chip.Hovered() {
					chip.Background(p.SurfaceSub).Border(1, p.BorderStrong)
				} else if hasAlert {
					chip.Background(p.Card).Border(1, p.Warning.Alpha(0.5))
				} else {
					chip.Background(p.Canvas).Border(1, p.Border)
				}
				chip.Children(func() {
					if hasAlert && !focused {
						ui.Icon(c, uikit.IconBell).Size(9.5, 9.5).TextColor(p.Warning).Shrink(0)
					} else {
						dc := dot
						if focused {
							dc = p.AccentText
						}
						ui.Box(c).Size(6, 6).Radius(99).Background(dc).Shrink(0)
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
					ui.Text(c, uikit.TruncateText(sCopy.displayTitle(), 20)).FontSize(p.FS(11)).FontWeight(p.FW(fw)).TextColor(fg).SingleLine()
				})
				if chip.Clicked() {
					m.codeWS.StripFocusKey = sCopy.ID
					m.codeWS.StripScrollIntoKey = sCopy.ID
					m.codeWS.ActiveTermID = sCopy.ID
					m.selectTerminalSession(sCopy.ID)
				}
			}

			ui.Spacer(c)

			scopeLbl := i18n.Tf("t_codews_term_scope_proj", i18n.Args{"count": len(m.workspaceFilteredTerminals())})
			if m.codeWS.Data.ShowAllTerminals {
				scopeLbl = i18n.Tf("t_codews_term_scope_all", i18n.Args{"count": len(m.term.Sessions)})
			}
			if uikit.RenderToggleChip(c, p, "strip-scope", scopeLbl, m.codeWS.Data.ShowAllTerminals) {
				m.codeWS.Data.ShowAllTerminals = !m.codeWS.Data.ShowAllTerminals
				m.saveCodeWorkspaceAsync()
			}

			addColBtn := ui.ButtonBase(c.Key("strip-add-col")).Height(26).Padding(0, 9).Radius(6).
				Background(p.Accent).AlignItems(ui.Center).Gap(5).Cursor(ui.CursorPointer).Label(i18n.T("t_codews_strip_add_col"))
			addColBtn.Children(func() {
				ui.Icon(c, uikit.IconPlus).Size(11, 11).TextColor(ui.Hex("#FFFFFF")).Shrink(0)
				ui.Text(c, i18n.T("t_codews_strip_add_col")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(ui.Hex("#FFFFFF")).SingleLine()
			})
			addColBtn.Menu(func(menu *ui.Menu) {
				if menu.Item("+ Windows Shell").Chosen() {
					m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
				}
				if wslTarget != "" {
					for _, preset := range termkit.BuiltinAgentPresets() {
						pCopy := preset
						if menu.Item("+ WSL " + pCopy.ShortLabel).Chosen() {
							m.LaunchWorkspaceTerminal(pCopy.ID, "", "", wslTarget, false)
						}
					}
				}
			})
		})

		ui.ScrollHorizontal(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			ui.Row(c).FillHeight().Padding(10).Gap(10).AlignItems(ui.Stretch).Children(func() {
				codeFocused := m.codeWS.StripFocusKey == "" || m.codeWS.StripFocusKey == "code"
				codeW := m.stripColumnWidthPx("code")
				codeCard := ui.Column(c.Key("strip-col-code")).Width(codeW).Shrink(0).FillHeight().Radius(10).
					Background(p.Canvas).Clip()
				if codeFocused {
					codeCard.Border(1.5, p.Accent)
				} else {
					codeCard.Border(1, p.Border)
				}
				if m.codeWS.StripScrollIntoKey == "code" {
					codeCard.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollCenter, Animation: &ui.Smooth})
					m.codeWS.StripScrollIntoKey = ""
				}
				codeCard.Children(func() {
					m.renderStripColumnHeader(c, p, "code", i18n.T("t_codews_strip_code_col"), "", codeFocused, false, func() {
						m.focusWorkspaceStage("code")
					}, nil)
					m.renderCodeWorkspaceEditorPane(c, p)
				})

				var closeID string
				for _, s := range sessions {
					sCopy := s
					focused := m.codeWS.StripFocusKey == sCopy.ID
					w := m.stripColumnWidthPx(sCopy.ID)
					envTag := "Win"
					if isSessionWSL(sCopy) {
						envTag = "WSL"
					}
					card := ui.Column(c.Key("strip-col-" + sCopy.ID)).Width(w).Shrink(0).FillHeight().Radius(10).
						Background(p.Canvas).Clip()
					hasAlert := m.hasVisibleTerminalAlert(sCopy)
					if focused {
						card.Border(1.5, p.Accent)
					} else if hasAlert {
						card.Border(1.4, p.Warning.Alpha(0.55))
					} else {
						card.Border(1, p.Border)
					}
					if m.codeWS.StripScrollIntoKey == sCopy.ID {
						card.ScrollIntoView(ui.ScrollIntoViewOptions{Inline: ui.ScrollCenter, Animation: &ui.Smooth})
						m.codeWS.StripScrollIntoKey = ""
					}
					card.Children(func() {
						m.renderStripColumnHeader(c, p, sCopy.ID, sCopy.displayTitle(), envTag, focused, hasAlert, func() {
							m.focusWorkspaceStage("term:" + sCopy.ID)
						}, func() {
							closeID = sCopy.ID
						})
						ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
							if sCopy.Root != nil {
								m.renderTerminalSplitNode(c, p, sCopy, sCopy.Root)
							}
						})
					})
				}
				if closeID != "" {
					m.closeTerminalSession(closeID)
				}

				ui.Column(c.Key("strip-col-new")).Width(220).Shrink(0).FillHeight().Radius(10).
					Background(p.Card).Border(1, p.Border).Padding(14).Center().Gap(8).Children(func() {
					ui.Icon(c, uikit.IconPlus).Size(22, 22).TextColor(p.Accent)
					ui.Text(c, i18n.T("t_codews_strip_add_col")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					ui.Text(c, i18n.T("t_codews_strip_add_col_desc")).FontSize(p.FS(11)).TextColor(p.TextMuted)
					if uikit.RenderPrimaryAction(c, p, "strip-tail-win", uikit.IconTerminal, i18n.T("t_codews_btn_start_win_dev")) {
						m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
					}
					if wslTarget != "" {
						if uikit.RenderPillButton(c, p, "strip-tail-claude", uikit.IconSparkle, "+ WSL Claude", true) {
							m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
						}
						if uikit.RenderPillButton(c, p, "strip-tail-codex", uikit.IconTerminal, "+ WSL Codex", false) {
							m.LaunchWorkspaceTerminal("codex", "", "", wslTarget, false)
						}
					}
				})
			})
		})
	})
}

func (m *Module) renderStripColumnHeader(c *ui.Context, p uikit.Palette, key, title, envTag string, focused, attention bool, onStage func(), onClose func()) {
	bg := p.Card
	curPreset := m.stripColumnWidthPreset(key)
	ui.Row(c).Unselectable().Height(32).Shrink(0).Padding(0, 8).Gap(5).AlignItems(ui.Center).
		Background(bg).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
		if envTag == "WSL" {
			uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, "WSL")
		} else if envTag == "Win" {
			uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, "Win")
		} else {
			if tab := m.activeCodeTab(); tab != nil {
				m.renderFileIcon(c, p, tab.Name, 14)
			} else {
				ui.Icon(c, uikit.IconCode).Size(13, 13).TextColor(p.Accent).Shrink(0)
			}
		}
		ui.Text(c, title).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
		if attention && !focused {
			m.renderGentleAlertTag(c, p)
		}

		for _, wp := range []struct{ id, lblKey string }{
			{"narrow", "t_codews_strip_w_narrow"},
			{"normal", "t_codews_strip_w_normal"},
			{"wide", "t_codews_strip_w_wide"},
		} {
			if uikit.RenderToggleChip(c, p, "sw-"+key+"-"+wp.id, i18n.T(wp.lblKey), curPreset == wp.id) {
				m.codeWS.StripFocusKey = key
				m.setStripColumnWidthPreset(key, wp.id)
			}
		}

		if onStage != nil {
			if uikit.RenderPillButton(c, p, "sfocus-"+key, uikit.IconMaximize, i18n.T("t_codews_layout_stage"), false) {
				onStage()
			}
		}
		if onClose != nil {
			cls := ui.ButtonBase(c.Key("scls-"+key)).Size(20, 20).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
			if cls.Hovered() {
				cls.Background(p.DangerSoft)
			}
			cls.Children(func() {
				ui.Icon(c, uikit.IconClose).Size(10, 10).TextColor(p.TextMuted)
			})
			if cls.Clicked() {
				onClose()
			}
		}
	})
}

func (m *Module) renderWorkspaceStageLayout(c *ui.Context, p uikit.Palette) {
	sessions := m.workspaceFilteredTerminals()
	if len(sessions) == 0 && !m.codeWS.Data.ShowAllTerminals {
		sessions = m.term.Sessions
	}
	wslProfs := m.workspaceAvailableWSLProfiles()
	wslTarget := ""
	if len(wslProfs) > 0 {
		wslTarget = "wsl:" + wslProfs[0].Distro
	}

	var mainStageSess *embeddedTermSession
	if strings.HasPrefix(m.codeWS.StageTarget, "term:") {
		tid := strings.TrimPrefix(m.codeWS.StageTarget, "term:")
		mainStageSess = m.workspaceFindSessionByID(tid)
		if mainStageSess == nil {
			m.codeWS.StageTarget = "code"
		}
	}

	var peekSess *embeddedTermSession
	if m.codeWS.StagePeekTermID != "" {
		cand := m.workspaceFindSessionByID(m.codeWS.StagePeekTermID)
		if cand != nil && (mainStageSess == nil || cand.ID != mainStageSess.ID) {
			peekSess = cand
		} else {
			m.codeWS.StagePeekTermID = ""
		}
	}

	ui.Box(c.Key("cws-stage-box")).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
		ui.Row(c).Fill().MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Background(p.Canvas).Children(func() {
				if mainStageSess == nil {
					m.renderCodeWorkspaceEditorPane(c, p)
				} else {
					envTag := "Win"
					envBg, envFg := p.AccentSoft, p.Accent
					if isSessionWSL(mainStageSess) {
						envTag = "WSL"
						envBg, envFg = p.CyanSoft, p.Cyan
					}
					ui.Row(c).Unselectable().Height(36).Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						uikit.RenderTinyTag(c, p, envBg, envFg, envTag)
						ui.Box(c).Size(6.5, 6.5).Radius(99).Background(m.workspaceTerminalStatusDot(p, mainStageSess)).Shrink(0)
						ui.Text(c, mainStageSess.displayTitle()).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderPillButton(c, p, "stage-back-code", uikit.IconCode, i18n.T("t_codews_btn_back_to_code"), true) {
							m.focusWorkspaceStage("code")
						}
						if uikit.RenderDangerAction(c, p, "stage-close-term", uikit.IconClose, i18n.T("t_common_close")) {
							id := mainStageSess.ID
							m.codeWS.StageTarget = "code"
							m.closeTerminalSession(id)
						}
					})
					ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
						if mainStageSess.Root != nil {
							m.renderTerminalSplitNode(c, p, mainStageSess, mainStageSess.Root)
						}
					})
				}
			})

			if !m.codeWS.Data.StageDockCollapsed {
				ui.Box(c).Width(1).FillHeight().Background(p.Divider)
				ui.Column(c.Key("cws-stage-dock")).Width(268).Shrink(0).FillHeight().Background(p.Rail).Children(func() {
					ui.Row(c).Unselectable().Height(34).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconBroadcast).Size(13, 13).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_codews_stage_dock_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						ui.Textf(c, "%d", len(sessions)).FontSize(p.FS(10.5)).FontFeatures("tnum").TextColor(p.TextMuted)
					})

					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(8).Gap(8).Children(func() {
							onCode := mainStageSess == nil
							codeCard := ui.Column(c.Key("dock-code-card")).FillWidth().Padding(9, 10).Gap(5).Radius(8).Background(p.Card)
							if onCode {
								codeCard.Border(1.5, p.Accent)
							} else {
								codeCard.Border(1, p.Border)
							}
							codeCard.Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
									if tab := m.activeCodeTab(); tab != nil {
										m.renderFileIcon(c, p, tab.Name, 15)
										ui.Text(c, tab.Name).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
									} else {
										ui.Icon(c, uikit.IconCode).Size(14, 14).TextColor(p.Accent).Shrink(0)
										ui.Text(c, i18n.T("t_codews_stage_code_card")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
									}
									if onCode {
										uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_codews_stage_on_stage"))
									}
								})
								ui.Text(c, i18n.Tf("t_codews_stage_tabs_count", i18n.Args{"count": len(m.codeWS.Tabs)})).
									FontSize(p.FS(10.5)).TextColor(p.TextMuted)
								if !onCode {
									if uikit.RenderPillButton(c, p, "dock-swap-code", uikit.IconSwitch, i18n.T("t_codews_btn_swap_stage"), true) {
										m.focusWorkspaceStage("code")
									}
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

								tCard := ui.Column(c.Key("dock-term-"+sCopy.ID)).FillWidth().Padding(9, 10).Gap(6).Radius(8).Background(p.Card)
								hasAlert := m.hasVisibleTerminalAlert(sCopy)
								if isMain {
									tCard.Border(1.5, p.Accent)
								} else if isPeek {
									tCard.Border(1.5, p.Cyan)
								} else if hasAlert {
									tCard.Border(1.4, p.Warning.Alpha(0.55))
								} else {
									tCard.Border(1, p.Border)
								}
								tCard.Children(func() {
									ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
										ui.Box(c).Size(6, 6).Radius(99).Background(dot).Shrink(0)
										uikit.RenderTinyTag(c, p, envBg, envFg, envTag)
										ui.Text(c, uikit.TruncateText(sCopy.displayTitle(), 18)).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
									})

									lines := terminalTailPreviewLines(sCopy, 3)
									ui.Column(c).FillWidth().Padding(6, 7).Gap(2).Radius(6).Background(p.Canvas).Border(1, p.Border).Children(func() {
										if len(lines) == 0 {
											ui.Text(c, i18n.T("t_codews_stage_no_output")).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).SingleLine()
										} else {
											for idx, ln := range lines {
												col := p.TextSecondary
												if idx == len(lines)-1 {
													col = p.Text
												}
												ui.Text(c, ln).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(col).Direction(ui.LeftToRight).SingleLine()
											}
										}
									})

									ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
										if isMain {
											uikit.RenderTinyTag(c, p, p.AccentSoft, p.Accent, i18n.T("t_codews_stage_on_stage"))
											if uikit.RenderPillButton(c, p, "dock-ret-"+sCopy.ID, uikit.IconCode, i18n.T("t_codews_btn_back_to_code"), false) {
												m.focusWorkspaceStage("code")
											}
										} else {
											if uikit.RenderPillButton(c, p, "dock-sw-"+sCopy.ID, uikit.IconSwitch, i18n.T("t_codews_btn_swap_stage"), false) {
												m.focusWorkspaceStage("term:" + sCopy.ID)
											}
											peekLbl := i18n.T("t_codews_btn_quick_peek")
											if isPeek {
												peekLbl = i18n.T("t_codews_btn_hide_peek")
											}
											if uikit.RenderPillButton(c, p, "dock-pk-"+sCopy.ID, uikit.IconEye, peekLbl, isPeek) {
												m.toggleStageQuickPeek(sCopy.ID)
											}
										}
									})
								})
							}
						})
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(7, 8).Gap(5).Wrap().Background(p.Card).Shrink(0).Children(func() {
						if uikit.RenderPillButton(c, p, "dock-new-win", uikit.IconTerminal, "+ Win", false) {
							m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
						}
						if wslTarget != "" {
							if uikit.RenderPillButton(c, p, "dock-new-claude", uikit.IconSparkle, "+ Claude", true) {
								m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
							}
							if uikit.RenderPillButton(c, p, "dock-new-codex", uikit.IconTerminal, "+ Codex", false) {
								m.LaunchWorkspaceTerminal("codex", "", "", wslTarget, false)
							}
						}
					})
				})
			}
		})

		if peekSess != nil {
			rightOffset := float32(12)
			if !m.codeWS.Data.StageDockCollapsed {
				rightOffset = 280
			}
			drawer := ui.Column(c.Key("cws-stage-peek")).Absolute().Top(12).Bottom(12).End(rightOffset).Width(540).
				Clip().ZIndex(12)
			uikit.StyleFloatingPanel(drawer, p, 12, true)
			drawer.Children(func() {
				ui.Row(c).Unselectable().Height(36).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).
					Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
					uikit.RenderTinyTag(c, p, p.CyanSoft, p.Cyan, i18n.T("t_codews_stage_peek_title"))
					ui.Text(c, peekSess.displayTitle()).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
					if uikit.RenderPillButton(c, p, "peek-promote", uikit.IconMaximize, i18n.T("t_codews_btn_promote_stage"), true) {
						m.focusWorkspaceStage("term:" + peekSess.ID)
					}
					if uikit.RenderPillButton(c, p, "peek-close", uikit.IconClose, i18n.T("t_codews_btn_hide_peek"), false) {
						m.codeWS.StagePeekTermID = ""
					}
				})
				ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
					if peekSess.Root != nil {
						m.renderTerminalSplitNode(c, p, peekSess, peekSess.Root)
					}
				})
			})
		}
	})
}

func (m *Module) renderWorkspaceMatrixLayout(c *ui.Context, p uikit.Palette) {
	cells := m.workspaceMatrixSessions()
	wslProfs := m.workspaceAvailableWSLProfiles()
	wslTarget := ""
	if len(wslProfs) > 0 {
		wslTarget = "wsl:" + wslProfs[0].Distro
	}

	runningCnt, attnCnt := 0, 0
	for _, s := range cells {
		if m.hasVisibleTerminalAlert(s) {
			attnCnt++
		}
		if s.hasRunningPane() {
			runningCnt++
		}
	}

	ui.Box(c.Key("cws-matrix-box")).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
		ui.Column(c).Fill().MinWidth(0).MinHeight(0).Background(p.SurfaceSub).Children(func() {
			ui.Row(c).Unselectable().Padding(6, 12).Gap(7).AlignItems(ui.Center).Wrap().
				Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
				ui.Icon(c, uikit.IconGrid).Size(13.5, 13.5).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_codews_matrix_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_codews_matrix_summary", i18n.Args{
					"running":   runningCnt,
					"attention": attnCnt,
				}))
				mScopeLbl := i18n.Tf("t_codews_term_scope_proj", i18n.Args{"count": len(m.workspaceFilteredTerminals())})
				if m.codeWS.Data.ShowAllTerminals {
					mScopeLbl = i18n.Tf("t_codews_term_scope_all", i18n.Args{"count": len(m.term.Sessions)})
				}
				if uikit.RenderToggleChip(c, p, "mat-scope", mScopeLbl, m.codeWS.Data.ShowAllTerminals) {
					m.codeWS.Data.ShowAllTerminals = !m.codeWS.Data.ShowAllTerminals
					m.saveCodeWorkspaceAsync()
				}
				ui.Spacer(c)

				if uikit.RenderToggleChip(c, p, "mat-code-peek", i18n.T("t_codews_matrix_code_peek"), m.codeWS.MatrixCodeDrawerOpen) {
					m.codeWS.MatrixCodeDrawerOpen = !m.codeWS.MatrixCodeDrawerOpen
				}
				if wslTarget != "" {
					if uikit.RenderPillButton(c, p, "mat-add-claude", uikit.IconSparkle, "+ WSL Claude", true) {
						m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
					}
					if uikit.RenderPillButton(c, p, "mat-add-codex", uikit.IconTerminal, "+ WSL Codex", false) {
						m.LaunchWorkspaceTerminal("codex", "", "", wslTarget, false)
					}
				}
				if uikit.RenderPillButton(c, p, "mat-add-win", uikit.IconTerminal, "+ Win Shell", false) {
					m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
				}
			})

			var closeID string
			renderCell := func(slotIdx int) {
				var sess *embeddedTermSession
				if slotIdx < len(cells) {
					sess = cells[slotIdx]
				}
				if sess == nil {
					ui.Column(c.Key(fmt.Sprintf("mat-empty-%d", slotIdx))).Grow(1).MinWidth(0).MinHeight(0).
						Radius(9).Background(p.Card).Border(1, p.Border).Padding(14).Center().Gap(7).Children(func() {
						ui.Icon(c, uikit.IconTerminal).Size(20, 20).TextColor(p.TextMuted)
						ui.Text(c, i18n.T("t_codews_matrix_empty_slot")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
						ui.Text(c, i18n.T("t_codews_matrix_empty_desc")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
						ui.Row(c).Gap(6).Wrap().Children(func() {
							if wslTarget != "" {
								if uikit.RenderPillButton(c, p, fmt.Sprintf("mat-ec-%d", slotIdx), uikit.IconSparkle, "+ WSL Claude", true) {
									m.LaunchWorkspaceTerminal("claude", "", "", wslTarget, false)
								}
							}
							if uikit.RenderPillButton(c, p, fmt.Sprintf("mat-ew-%d", slotIdx), uikit.IconTerminal, "+ Win", false) {
								m.LaunchWorkspaceTerminal("shell", "", "", "win", false)
							}
						})
					})
					return
				}

				sCopy := sess
				envTag := "Win"
				envBg, envFg := p.AccentSoft, p.Accent
				if isSessionWSL(sCopy) {
					envTag = "WSL"
					envBg, envFg = p.CyanSoft, p.Cyan
				}
				headBg := p.Card
				borderCol := p.Border
				borderW := float32(1)
				hasAlert := m.hasVisibleTerminalAlert(sCopy)
				if hasAlert {
					borderCol = p.Warning.Alpha(0.55)
					borderW = 1.4
				}

				ui.Column(c.Key("mat-cell-"+sCopy.ID)).Grow(1).MinWidth(0).MinHeight(0).Radius(9).
					Background(p.Canvas).Border(borderW, borderCol).Clip().Children(func() {
					ui.Row(c).Unselectable().Height(30).Shrink(0).Padding(0, 8).Gap(5).AlignItems(ui.Center).
						Background(headBg).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Box(c).Size(6, 6).Radius(99).Background(m.workspaceTerminalStatusDot(p, sCopy)).Shrink(0)
						uikit.RenderTinyTag(c, p, envBg, envFg, envTag)
						ui.Text(c, sCopy.displayTitle()).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if hasAlert {
							m.renderGentleAlertTag(c, p)
						}
						if uikit.RenderPillButton(c, p, "mat-foc-"+sCopy.ID, uikit.IconMaximize, i18n.T("t_codews_matrix_focus_btn"), hasAlert) {
							m.focusWorkspaceStage("term:" + sCopy.ID)
						}
						cls := ui.ButtonBase(c.Key("mat-cls-"+sCopy.ID)).Size(18, 18).Radius(4).Center().Cursor(ui.CursorPointer).Label(i18n.T("t_common_close"))
						if cls.Hovered() {
							cls.Background(p.DangerSoft)
						}
						cls.Children(func() {
							ui.Icon(c, uikit.IconClose).Size(9.5, 9.5).TextColor(p.TextMuted)
						})
						if cls.Clicked() {
							closeID = sCopy.ID
						}
					})
					ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
						if sCopy.Root != nil {
							m.renderTerminalSplitNode(c, p, sCopy, sCopy.Root)
						}
					})
				})
			}

			ui.Column(c).Grow(1).MinHeight(0).Padding(8).Gap(8).Children(func() {
				ui.Row(c).Grow(1).MinHeight(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
					renderCell(0)
					renderCell(1)
				})
				ui.Row(c).Grow(1).MinHeight(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
					renderCell(2)
					renderCell(3)
				})
			})
			if closeID != "" {
				m.closeTerminalSession(closeID)
			}
		})

		if m.codeWS.MatrixCodeDrawerOpen {
			drawer := ui.Column(c.Key("cws-mat-code-drawer")).Absolute().Top(44).Bottom(10).End(10).Width(560).
				Clip().ZIndex(12)
			uikit.StyleFloatingPanel(drawer, p, 12, true)
			drawer.Children(func() {
				ui.Row(c).Unselectable().Height(34).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).
					Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
					ui.Icon(c, uikit.IconCode).Size(13, 13).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_codews_matrix_code_peek")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
					if uikit.RenderPillButton(c, p, "mat-code-close", uikit.IconClose, i18n.T("t_codews_btn_hide_peek"), false) {
						m.codeWS.MatrixCodeDrawerOpen = false
					}
				})
				m.renderCodeWorkspaceEditorPane(c, p)
			})
		}
	})
}

func (m *Module) workspaceTerminalStatusDot(p uikit.Palette, s *embeddedTermSession) ui.Color {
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
