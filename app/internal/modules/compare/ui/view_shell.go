package ui

import (
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderCompareModule(p uikit.Palette) {
	m.registerTabShortcuts()
	st := m.ensureState()
	extDragOver := ui.NewSignal(false)
	root := ui.Column().Key("cmp-root").Style(
		s.Grow(1), s.MinWidth(0), s.MinHeight(0), uikit.PageEnterMotion,
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if extDragOver.Get() {
				return p.Accent
			}
			return s.Transparent
		}),
	)
	root.OnFileDragOver(extDragOver.Set)
	root.OnFileDrop(func(dropped []string) {
		extDragOver.Set(false)
		if len(dropped) > 0 {
			m.handleExternalFileDrop(dropped)
		}
	})
	root.Children(func() {
		// Compact single-row session tab strip + core toolbar actions (zero redundant giant header).
		m.renderSessionTabBar(p)

		// Main content area routed by active tab vs Home view (never include tab.Loading here so inputs stay focused!).
		ui.DynamicOn(func() string {
			m.shellRev.Track()
			tab := m.activeTab()
			if st.ShowHome || tab == nil {
				return "home"
			}
			return fmt.Sprintf("tab:%s:%s", tab.ID, tab.Kind)
		}, func(routeKey string) {
			if routeKey == "home" {
				m.renderHomeView(p)
				return
			}
			tab := m.activeTab()
			if tab == nil {
				m.renderHomeView(p)
				return
			}
			ui.Column().Key("cmp-body-"+tab.ID).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), uikit.PageEnterMotion).Children(func() {
				switch tab.Kind {
				case compare.SessionFolder, compare.SessionFolderSync, compare.SessionFolderMerge:
					m.renderFolderSessionView(p, tab)
				case compare.SessionText, compare.SessionPatch:
					m.renderTextSessionView(p, tab)
				case compare.SessionTextMerge:
					m.renderTextMergeSessionView(p, tab)
				case compare.SessionTable:
					m.renderTableSessionView(p, tab)
				case compare.SessionHex:
					m.renderHexSessionView(p, tab)
				case compare.SessionPicture:
					m.renderPictureSessionView(p, tab)
				case compare.SessionMP3, compare.SessionVersion, compare.SessionRegistry:
					m.renderStructuredSessionView(p, tab)
				default:
					m.renderTextSessionView(p, tab)
				}
			})
		})

		// Compact bottom status bar.
		m.renderCompareStatusBar(p)
	})
}

func (m *Module) renderSessionTabBar(p uikit.Palette) {
	st := m.ensureState()
	ui.Row().Key("cmp-tabbar").Unselectable().Style(
		s.Height(36), s.NoShrink(true), s.Padding(0, 10), s.Gap(4),
		s.Align(s.Center), s.Background(p.Card),
		s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0),
	).Children(func() {
		// Home button
		ui.DynamicOn(func() bool {
			m.shellRev.Track()
			return st.ShowHome || st.ActiveTabID == ""
		}, func(isHome bool) {
			uikit.RenderPillButton(p, "cmp-home-btn", uikit.IconGrid, i18n.T("t_compare_tab_home"), isHome, func() {
				st.ShowHome = true
				m.shellRev.Bump()
			})
		})

		// Open session tabs strip
		ui.ScrollView().Style(s.Grow(1), s.MinWidth(0), s.Height(30), s.Direction(s.Horizontal), s.Gap(3), s.Align(s.Center), s.Overflow(s.ScrollX)).Children(func() {
			ui.DynamicOn(func() string {
				m.shellRev.Track()
				var sb strings.Builder
				sb.WriteString(st.ActiveTabID)
				sb.WriteByte('|')
				if st.ShowHome {
					sb.WriteByte('H')
				}
				for _, t := range st.Tabs {
					sb.WriteByte(',')
					sb.WriteString(t.ID)
					sb.WriteByte(':')
					sb.WriteString(t.Title)
					if t.DirtyLeft || t.DirtyRight || t.DirtyOut {
						sb.WriteByte('*')
					}
					if t.Loading {
						sb.WriteByte('~')
					}
				}
				return sb.String()
			}, func(_ string) {
				for _, tab := range st.Tabs {
					t := tab
					active := !st.ShowHome && st.ActiveTabID == t.ID
					bg := p.SurfaceSub.Alpha(0.55)
					fg := p.TextSecondary
					bd := s.Transparent
					if active {
						bg = p.AccentSoft
						fg = p.Accent
						bd = p.AccentBorder.Alpha(0.55)
					}
					item := ui.Row().Key("cmp-tab-"+t.ID).Style(
						s.Height(26), s.Padding(0, 6, 0, 8), s.Radius(p.ControlRadius),
						s.Align(s.Center), s.Gap(5), s.MaxWidth(210), s.NoShrink(true),
						s.Background(bg), s.BorderWidth(1), s.BorderColor(bd),
						s.Hover(s.Background(p.CardHover)), uikit.ControlMotion,
					)
					item.Children(func() {
						clickBtn := ui.ButtonBase().Key("cmp-tab-sel-"+t.ID).Style(
							s.Align(s.Center), s.Gap(5), s.Grow(1), s.MinWidth(0), s.Cursor(s.CursorPointer),
						).Label(t.Title)
						clickBtn.Children(func() {
							if t.Loading {
								uikit.RenderLoadingDots("tab-"+t.ID, p.Accent, 2.5)
							} else {
								ui.Icon(sessionKindIcon(t.Kind)).Style(uikit.SizeAttr(12, 12), s.TextColor(fg), s.NoShrink(true))
							}
							lbl := t.Title
							if t.DirtyLeft || t.DirtyRight || t.DirtyOut {
								lbl = "• " + lbl
							}
							ui.Text(lbl).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(fg), s.SingleLine(true), s.Shrink(1))
						})
						clickBtn.OnClick(m.shellRev.Action(func() {
							st.ShowHome = false
							st.ActiveTabID = t.ID
							m.contentRev.Bump()
						}))

						closeBtn := ui.ButtonBase().Key("cmp-tab-x-"+t.ID).Style(
							uikit.SizeAttr(16, 16), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
							s.Cursor(s.CursorPointer), s.Hover(s.Background(p.DangerSoft)),
						).Label(i18n.T("t_common_close"))
						closeBtn.Children(func() {
							ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(9.5, 9.5), s.TextColor(p.TextMuted))
						})
						closeBtn.OnClick(func() { m.closeTab(t.ID) })
					})
				}
			})
		})

		// Stable right-side global toolbar actions (never inside hover-gated ui.Show).
		newOpenSig := ui.NewSignal(false)
		newBtn := ui.ButtonBase().Key("cmp-new-menu").Style(
			s.Height(26), s.Padding(0, 9), s.Radius(p.ControlRadius),
			s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder.Alpha(0.55)),
			s.Align(s.Center), s.Gap(4), s.Cursor(s.CursorPointer), s.NoShrink(true), uikit.ControlMotion,
		).Label(i18n.T("t_compare_btn_new"))
		newBtn.Children(func() {
			ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent))
			ui.Text(i18n.T("t_compare_btn_new")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
		})
		newBtn.PopoverMenuButton(func(menu *ui.Menu) {
			for _, kind := range compare.AllSessionKinds() {
				k := kind
				menu.Item(sessionKindDisplayName(k)).Icon(uikit.MenuIconForSVG(sessionKindIcon(k))).OnClick(func() {
					m.openNewTab(k, "", "", "", "")
				})
			}
			menu.Separator()
			menu.Item(i18n.T("t_compare_clipboard_title")).Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).OnClick(func() {
				m.openClipboardCompare("")
			})
		}, ui.PopoverMenuButtonOptions{Open: newOpenSig})

		uikit.RenderPillButton(p, "cmp-tb-rules", uikit.IconSliders, i18n.T("t_compare_btn_rules"), false, func() {
			m.openRulesModal()
		})
		uikit.RenderPillButton(p, "cmp-tb-report", uikit.IconReport, i18n.T("t_compare_btn_report"), false, func() {
			m.openReportModal()
		})
		uikit.RenderPillButton(p, "cmp-tb-script", uikit.IconScript, i18n.T("t_compare_btn_script"), false, func() {
			m.openScriptModal()
		})
		uikit.RenderPillButton(p, "cmp-tb-save-sess", uikit.IconSave, i18n.T("t_compare_btn_save_session"), false, func() {
			m.openSaveSessionModal()
		})
	})
}

func (m *Module) renderCompareStatusBar(p uikit.Palette) {
	ui.Row().Key("cmp-statusbar").Unselectable().Style(
		s.Height(24), s.NoShrink(true), s.Padding(0, 10), s.Gap(12),
		s.Align(s.Center), s.Background(p.Card),
		s.BorderColor(p.Divider), s.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		ui.Text(func() string {
			m.shellRev.Track()
			m.contentRev.Track()
			tab := m.activeTab()
			if tab == nil {
				st := m.ensureState()
				return i18n.Tf("t_compare_home_status", i18n.Args{
					"saved":  len(st.Store.Saved),
					"recent": len(st.Store.Recent),
					"tabs":   len(st.Tabs),
				})
			}
			if tab.ErrorMsg != "" {
				return tab.ErrorMsg
			}
			if tab.StatusMsg != "" {
				return tab.StatusMsg
			}
			return sessionKindDisplayName(tab.Kind)
		}).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true))

		ui.Text(func() string {
			m.shellRev.Track()
			st := m.ensureState()
			if st.PendingLeftPath != "" {
				return i18n.Tf("t_compare_pending_left_bar", i18n.Args{"path": shortEndpointBase(st.PendingLeftPath)})
			}
			return ""
		}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Accent), s.SingleLine(true))
	})
}

// renderEndpointInputRow renders a compact side endpoint input + direct drag-drop + browse + SFTP + swap + busy Compare/Cancel bar + live loading strip.
func (m *Module) renderEndpointInputRow(p uikit.Palette, tab *compareTab, pickDir bool, showBaseOut bool) {
	renderPathInput := func(key, label, placeholder string, sig *ui.Signal[string], field *string, hostID *string, side string) {
		ui.Watch(sig.Get, func(v, _ string) {
			if v == *field {
				return
			}
			if side == "output" {
				*field = v
				return
			}
			if tab.SyncRunning || tab.dirty() {
				sig.Set(*field)
				if !tab.SyncRunning {
					m.changePath(tab, side, []string{v}, "", false)
				}
				return
			}
			*field = v
			if hostID != nil && (strings.Contains(v, "://") || len(v) > 1 && v[1] == 58) {
				*hostID = ""
			}
			m.clearLoadedInputs(tab)
			m.invalidate(tab)
		})
		dropOver := ui.NewSignal(false)
		rowWrap := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center))
		handleDrop := func(dropped []string) {
			dropOver.Set(false)
			if len(dropped) > 0 {
				m.handleSideFileDrop(tab, side, dropped)
			}
		}
		rowWrap.OnFileDragOver(dropOver.Set)
		rowWrap.OnFileDrop(handleDrop)
		rowWrap.Children(func() {
			ui.Text(label).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.NoShrink(true))
			box := ui.Row().Style(
				s.Grow(1), s.MinWidth(0), s.Height(28), s.Padding(0, 7), s.Align(s.Center), s.Gap(4),
				s.Radius(p.ControlRadius), s.BorderWidth(1),
				s.Background(func() s.Color {
					if dropOver.Get() {
						return p.AccentSoft
					}
					return p.Input
				}),
				s.BorderColor(func() s.Color {
					if dropOver.Get() {
						return p.Accent
					}
					return p.Border
				}),
			)
			box.OnFileDragOver(dropOver.Set)
			box.OnFileDrop(handleDrop)
			box.Children(func() {
				if hostID != nil {
					ui.DynamicOn(func() string { m.contentRev.Track(); return *hostID }, func(id string) {
						if id != "" {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, "SFTP · "+id)
						}
					})
				}
				inp := ui.TextInputBase(sig).Placeholder(placeholder)
				inp.Key(key).Label(label).Direction(ui.LeftToRight).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text))
				inp.OnFileDragOver(dropOver.Set)
				inp.OnFileDrop(handleDrop)
				inp.OnSubmit(func() { m.runTabCompare(tab) })
			})

			// Native OS file/folder picker
			browseBtn := ui.ButtonBase().Key(key+"-browse").Style(
				s.Height(28), s.Padding(0, 7), s.Radius(p.ControlRadius),
				s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
				s.Hover(s.Background(p.CardHover)), s.Align(s.Center), s.Gap(3),
				s.Cursor(s.CursorPointer), s.NoShrink(true), uikit.ControlMotion,
			).Label(i18n.T("t_compare_btn_browse"))
			browseBtn.Children(func() {
				ui.Icon(uikit.IconFolderOpen).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.TextSecondary))
				ui.Text(i18n.T("t_compare_btn_browse")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
			})
			browseBtn.OnClick(func() {
				m.browsePathAsync(tab, side, pickDir)
			})

			if hostID != nil {
				sftpBtn := ui.ButtonBase().Key(key+"-sftp").Style(
					s.Height(28), s.Padding(0, 7), s.Radius(p.ControlRadius),
					s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
					s.Hover(s.Background(p.CardHover)), s.Align(s.Center), s.Gap(3),
					s.Cursor(s.CursorPointer), s.NoShrink(true), uikit.ControlMotion,
				).Label("SFTP")
				sftpBtn.Children(func() {
					ui.Icon(uikit.IconSFTP).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.TextSecondary))
					ui.Text("SFTP").Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
				})
				sftpBtn.OnClick(func() {
					m.openSFTPPickerModal(side)
				})
			}
		})
	}

	ui.Column().Style(s.Padding(6, 10), s.Gap(5), s.NoShrink(true), s.Background(p.Card.Alpha(0.65)), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			renderPathInput("cmp-lpath-"+tab.ID, i18n.T("t_compare_side_left"), i18n.T("t_compare_drop_path_ph"), tab.leftSig(), &tab.LeftPath, &tab.LeftHostID, "left")
			uikit.RenderPillButton(p, "cmp-swap-"+tab.ID, uikit.IconSwitch, i18n.T("t_compare_btn_swap"), false, func() {
				m.swapSides(tab)
			})
			renderPathInput("cmp-rpath-"+tab.ID, i18n.T("t_compare_side_right"), i18n.T("t_compare_drop_path_ph"), tab.rightSig(), &tab.RightPath, &tab.RightHostID, "right")

			// Reactive Compare / Busy+Cancel action buttons
			ui.DynamicOn(func() bool {
				m.contentRev.Track()
				return tab.Loading
			}, func(loading bool) {
				if loading {
					ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						busy := ui.Row().Key("cmp-busy-"+tab.ID).Style(
							s.Height(28), s.Padding(0, 10), s.Radius(p.ControlRadius),
							s.Background(p.AccentSoft), s.BorderWidth(1), s.BorderColor(p.AccentBorder),
							s.Align(s.Center), s.Gap(6), s.NoShrink(true),
						)
						busy.Children(func() {
							uikit.RenderLoadingDots("go-"+tab.ID, p.Accent, 3)
							ui.Text(i18n.T("t_compare_status_running")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.SingleLine(true))
						})
						uikit.RenderPillButton(p, "cmp-cancel-"+tab.ID, uikit.IconClose, i18n.T("t_common_cancel"), false, func() {
							m.cancelTabCompare(tab)
						})
					})
					return
				}
				uikit.RenderPrimaryAction(p, "cmp-go-"+tab.ID, uikit.IconRefresh, i18n.T("t_compare_btn_compare"), func() {
					m.runTabCompare(tab)
				})
			})
		})
		if showBaseOut {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				renderPathInput("cmp-bpath-"+tab.ID, i18n.T("t_compare_side_base"), i18n.T("t_compare_base_placeholder"), tab.baseSig(), &tab.BasePath, nil, "base")
				renderPathInput("cmp-opath-"+tab.ID, i18n.T("t_compare_side_output"), i18n.T("t_compare_output_placeholder"), tab.outputSig(), &tab.OutputPath, nil, "output")
			})
		}
	})

	// Unmistakable live GPU progress strip whenever background scan/compare is active.
	m.renderCompareLoadingStrip(p, tab)
}

func (m *Module) renderTabLoadingViewport(p uikit.Palette, tab *compareTab) {
	detail := tab.LoadingDetail
	if detail == "" {
		detail = i18n.T("t_compare_status_running")
	}
	metrics := ""
	if tab.LoadingLeft > 0 || tab.LoadingRight > 0 {
		metrics = i18n.Tf("t_compare_progress_scanning", i18n.Args{
			"left":  tab.LoadingLeft,
			"right": tab.LoadingRight,
		})
	}
	det := tab.LoadingStage == "comparing" && tab.LoadingTotal > 0
	var pct float32
	if det {
		pct = float32(tab.LoadingDone) * 100 / float32(tab.LoadingTotal)
	}
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(24, 32)).Children(func() {
		ui.Box().Style(s.Width(460), s.MaxWidth(560)).Children(func() {
			uikit.RenderBusyLoadingCard(
				p,
				"cmp-vp-"+tab.ID,
				i18n.T("t_compare_loading_title"),
				detail,
				compare.SafeLabel(tab.LeftPath)+"  ↔  "+compare.SafeLabel(tab.RightPath),
				metrics,
				det,
				pct,
				i18n.T("t_common_cancel"),
				func() { m.cancelTabCompare(tab) },
			)
		})
	})
}

// renderDualPaneEmptyDropCanvas renders side-by-side Left & Right drag-and-drop panes before results load.
func (m *Module) renderDualPaneEmptyDropCanvas(p uikit.Palette, tab *compareTab, pickDir bool, icon *ui.SVG, extraAction func()) {
	renderDropSide := func(side, titleKey, dropHintKey, currentPath string) {
		over := ui.NewSignal(false)
		pane := ui.Column().Key("cmp-edrop-"+tab.ID+"-"+side).Style(
			s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Padding(20, 20), s.Gap(10),
			s.Align(s.Center), s.Justify(s.Center), s.Radius(p.CardRadius),
			s.BorderWidth(1),
			s.Background(func() s.Color {
				if over.Get() {
					return p.AccentSoft.Alpha(0.7)
				}
				return p.Card.Alpha(0.55)
			}),
			s.BorderColor(func() s.Color {
				if over.Get() {
					return p.Accent
				}
				return p.Divider
			}),
		)
		pane.OnFileDragOver(over.Set)
		pane.OnFileDrop(func(dropped []string) {
			over.Set(false)
			if len(dropped) > 0 {
				m.handleSideFileDrop(tab, side, dropped)
			}
		})
		pane.Children(func() {
			ui.Box().Style(uikit.SizeAttr(42, 42), s.Radius(12), s.Background(p.AccentSoft), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Icon(icon).Style(uikit.SizeAttr(20, 20), s.TextColor(p.Accent))
			})
			ui.Text(i18n.T(titleKey)).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
			if strings.TrimSpace(currentPath) != "" {
				uikit.RenderBadge(p, p.SuccessSoft, p.Success, shortEndpointBase(currentPath))
				ui.Text(currentPath).Direction(ui.LeftToRight).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.TextSecondary))
			} else {
				ui.Text(i18n.T(dropHintKey)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
			}
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				uikit.RenderPillButton(p, "edrop-br-"+tab.ID+"-"+side, uikit.IconFolderOpen, i18n.T("t_compare_btn_browse"), false, func() {
					m.browsePathAsync(tab, side, pickDir)
				})
				if side == "left" && extraAction != nil {
					extraAction()
				}
			})
		})
	}

	ui.Row().Key("cmp-edual-"+tab.ID).Style(s.Grow(1), s.MinHeight(0), s.Padding(12, 12), s.Gap(10)).Children(func() {
		renderDropSide("left", "t_compare_pane_left_title", "t_compare_drop_left_hint", tab.LeftPath)
		ui.Column().Style(s.Width(44), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
			ui.Icon(uikit.IconCompare).Style(uikit.SizeAttr(18, 18), s.TextColor(p.TextMuted))
		})
		renderDropSide("right", "t_compare_pane_right_title", "t_compare_drop_right_hint", tab.RightPath)
	})
}

func (m *Module) renderCompareLoadingStrip(p uikit.Palette, tab *compareTab) {
	ui.DynamicOn(func() string {
		m.contentRev.Track()
		if !tab.Loading {
			return "idle"
		}
		return fmt.Sprintf("busy|%d|%s|%d|%d|%d|%d|%s", int64(time.Since(tab.LoadingStarted)/time.Second), tab.LoadingStage, tab.LoadingLeft, tab.LoadingRight, tab.LoadingDone, tab.LoadingTotal, tab.LoadingDetail)
	}, func(stateKey string) {
		if stateKey == "idle" {
			return
		}
		ui.Column().Key("cmp-loadstrip-"+tab.ID).Unselectable().Style(
			s.NoShrink(true), s.Padding(6, 12), s.Gap(5),
			s.Background(p.AccentSoft.Alpha(0.55)),
			s.BorderColor(p.AccentBorder.Alpha(0.45)), s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				uikit.RenderLoadingDots("strip-"+tab.ID, p.Accent, 3.2)
				detail := tab.LoadingDetail
				if detail == "" {
					detail = i18n.T("t_compare_status_running")
				}
				ui.Text(detail).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
				if !tab.LoadingStarted.IsZero() {
					elap := time.Since(tab.LoadingStarted).Seconds()
					uikit.RenderBadge(p, p.Card, p.TextSecondary, fmt.Sprintf("%.1fs", elap))
				}
				uikit.RenderPillButton(p, "cmp-strip-cancel-"+tab.ID, uikit.IconClose, i18n.T("t_common_cancel"), false, func() {
					m.cancelTabCompare(tab)
				})
			})
			if tab.LoadingStage == "comparing" && tab.LoadingTotal > 0 {
				pct := float32(tab.LoadingDone) * 100 / float32(tab.LoadingTotal)

				if pct > 100 {
					pct = 100
				}
				ui.Box().Style(s.Width(s.Fill), s.Height(3.5), s.Radius(99), s.Background(p.SurfaceSub), s.Overflow(s.Clip)).Direction(ui.LeftToRight).Children(func() {
					ui.Box().Style(s.Width(s.Percent(pct)), s.Height(s.Fill), s.Radius(99), s.Background(p.Accent))
				})
			} else {
				uikit.RenderIndeterminateBar(p, "strip-bar-"+tab.ID, p.Accent, 3.5)
			}
		})
	})
}

func (m *Module) browsePathAsync(tab *compareTab, side string, pickDir bool) {
	if tab == nil || m.isDemo() {
		return
	}
	go func() {
		opts := mygo.OpenDialogOptions{
			Title:     i18n.T("t_compare_btn_browse"),
			Directory: pickDir,
		}
		paths, err := mygo.Dialog.Open(opts)
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := strings.TrimSpace(paths[0])
		if chosen == "" {
			return
		}
		m.updateUI(func() {
			m.changePath(tab, side, []string{chosen}, "", true)
		})
	}()
}

func statusPaletteColors(p uikit.Palette, st compare.DiffStatus) (bg, fg s.Color) {
	switch st {
	case compare.StatusDiff, compare.StatusConflict:
		return p.DangerSoft, p.Danger
	case compare.StatusLeftNewer, compare.StatusLeftChanged:
		return p.WarningSoft, p.Warning
	case compare.StatusRightNewer, compare.StatusRightChanged:
		return p.AccentSoft, p.Accent
	case compare.StatusLeftOnly:
		return p.SuccessSoft, p.Success
	case compare.StatusRightOnly:
		return p.PurpleSoft, p.Purple
	case compare.StatusBothChanged:
		return p.SuccessSoft, p.Success
	case compare.StatusUnimportant:
		return p.SurfaceSub, p.TextMuted
	default:
		return s.Transparent, p.TextSecondary
	}
}

func statusShortLabel(st compare.DiffStatus) string {
	switch st {
	case compare.StatusSame:
		return i18n.T("t_compare_st_same")
	case compare.StatusDiff:
		return i18n.T("t_compare_st_diff")
	case compare.StatusUnimportant:
		return i18n.T("t_compare_st_unimportant")
	case compare.StatusLeftNewer:
		return i18n.T("t_compare_st_left_newer")
	case compare.StatusRightNewer:
		return i18n.T("t_compare_st_right_newer")
	case compare.StatusLeftOnly:
		return i18n.T("t_compare_st_left_only")
	case compare.StatusRightOnly:
		return i18n.T("t_compare_st_right_only")
	case compare.StatusConflict:
		return i18n.T("t_compare_st_conflict")
	case compare.StatusLeftChanged:
		return i18n.T("t_compare_st_left_changed")
	case compare.StatusRightChanged:
		return i18n.T("t_compare_st_right_changed")
	case compare.StatusBothChanged:
		return i18n.T("t_compare_st_both_changed")
	default:
		return string(st)
	}
}
