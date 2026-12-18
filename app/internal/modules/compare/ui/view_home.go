package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/compare"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderHomeView(p uikit.Palette) {
	st := m.ensureState()
	ui.Row().Key("cmp-home").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
		// Left sidebar: Saved Sessions & Recent Sessions (Beyond Compare Home Session Tree).
		ui.Column().Style(
			s.Width(272), s.NoShrink(true), s.Padding(10, 10), s.Gap(8),
			s.Background(p.Card.Alpha(0.55)),
			s.BorderColor(p.Divider), s.BorderWidth(0, 1, 0, 0),
		).Children(func() {
			uikit.RenderStyledInput(p, "cmp-home-search", &st.HomeSearch, i18n.T("t_compare_search_sessions"), i18n.T("t_compare_search_sessions"), false).OnChange(func() { m.shellRev.Bump() })

			sv := ui.ScrollView().Key("cmp-home-tree-sv").Style(s.Grow(1), s.MinHeight(0))
			uikit.AttachResponsiveWheelScroll(sv, nil)
			sv.Children(func() {
				ui.Column().Style(s.Gap(10), s.Padding(2, 0)).Children(func() {
					ui.DynamicOn(func() string {
						m.shellRev.Track()
						return fmt.Sprintf("%s|%d|%d", st.HomeSearch, len(st.Store.Saved), len(st.Store.Recent))
					}, func(_ string) {
						q := strings.ToLower(strings.TrimSpace(st.HomeSearch))
						// Saved Sessions
						ui.Text(i18n.T("t_compare_saved_sessions")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted))
						if len(st.Store.Saved) == 0 {
							ui.Text(i18n.T("t_compare_no_saved_sessions")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(4, 2))
						} else {
							for idx, sess := range st.Store.Saved {
								ss := sess
								iCopy := idx
								if q != "" && !strings.Contains(strings.ToLower(ss.Name+ss.Left+ss.Right+ss.Folder), q) {
									continue
								}
								m.renderSessionListItem(p, "sv-"+ss.ID, ss, true, func() {
									st.Store.Saved = append(st.Store.Saved[:iCopy], st.Store.Saved[iCopy+1:]...)
									m.scheduleSaveStore()
									m.shellRev.Bump()
								})
							}
						}

						// Recent Sessions
						ui.Text(i18n.T("t_compare_recent_sessions")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.Margin(6, 0, 0, 0))
						if len(st.Store.Recent) == 0 {
							ui.Text(i18n.T("t_compare_no_recent_sessions")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Padding(4, 2))
						} else {
							limit := min(len(st.Store.Recent), 12)
							for i := 0; i < limit; i++ {
								ss := st.Store.Recent[i]
								if q != "" && !strings.Contains(strings.ToLower(ss.Name+ss.Left+ss.Right), q) {
									continue
								}
								m.renderSessionListItem(p, fmt.Sprintf("rc-%d-%s", i, ss.ID), ss, false, nil)
							}
						}
					})
				})
			})

			// Import Beyond Compare BCSessions.xml button
			uikit.RenderPillButton(p, "cmp-import-bc", uikit.IconUpload, i18n.T("t_compare_btn_import_bc"), false, func() {
				m.importBCSessionsAsync()
			})
		})

		// Right workspace: Quick Compare bar + All 12 Session Launchers + Explorer Shell Integration.
		sv := ui.ScrollView().Key("cmp-home-main-sv").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0))
		uikit.AttachResponsiveWheelScroll(sv, nil)
		sv.Children(func() {
			ui.Column().Style(s.Padding(16, 20), s.Gap(14)).Children(func() {
				// Quick 2-path auto-detect compare bar
				quickCard := ui.Column().Style(s.Padding(12, 14), s.Gap(8))
				uikit.StyleCard(quickCard, p, false, false)
				quickCard.Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(i18n.T("t_compare_quick_launch")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1))
						uikit.RenderPillButton(p, "cmp-home-clip", uikit.IconClipboard, i18n.T("t_compare_clipboard_title"), false, func() {
							m.openClipboardCompare("")
						})
						uikit.RenderPillButton(p, "cmp-home-formats", uikit.IconSliders, i18n.T("t_compare_btn_formats"), false, func() {
							m.openFormatsModal()
						})
						uikit.RenderPillButton(p, "cmp-home-script", uikit.IconScript, i18n.T("t_compare_btn_script"), false, func() {
							m.openScriptModal()
						})
					})
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						renderHomeDropInput := func(key, ph, side string, sig *ui.Signal[string], field *string) {
							mirrorSignalToField(sig, field)
							dropOver := ui.NewSignal(false)
							handleDrop := func(dropped []string) {
								dropOver.Set(false)
								if len(dropped) > 0 {
									m.handleHomeQuickFileDrop(side, dropped)
								}
							}
							wrap := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center))
							wrap.OnFileDragOver(dropOver.Set)
							wrap.OnFileDrop(handleDrop)
							wrap.Children(func() {
								box := ui.Row().Style(
									s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(0, 8), s.Align(s.Center),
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
									inp := ui.TextInputBase(sig).Placeholder(ph)
									inp.Key(key).Label(ph).Direction(ui.LeftToRight).
										Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text))
									inp.OnFileDragOver(dropOver.Set)
									inp.OnFileDrop(handleDrop)
									inp.OnSubmit(func() {
										tab := m.openNewTab(compare.SessionAuto, st.HomeQuickLeft, st.HomeQuickRight, "", "")
										m.runTabCompare(tab)
									})
								})
								bBtn := ui.ButtonBase().Key(key+"-br").Style(
									s.Height(30), s.Padding(0, 7), s.Radius(p.ControlRadius),
									s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border),
									s.Hover(s.Background(p.CardHover)), s.Align(s.Center), s.Gap(3),
									s.Cursor(s.CursorPointer), s.NoShrink(true), uikit.ControlMotion,
								).Label(i18n.T("t_compare_btn_browse"))
								bBtn.Children(func() {
									ui.Icon(uikit.IconFolderOpen).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.TextSecondary))
									ui.Text(i18n.T("t_compare_btn_browse")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary), s.SingleLine(true))
								})
								bBtn.OnClick(func() {
									m.browseHomeQuickPathAsync(side, true)
								})
							})
						}
						renderHomeDropInput("cmp-q-left", i18n.T("t_compare_quick_left_ph"), "left", st.homeQuickLeftSig(), &st.HomeQuickLeft)
						renderHomeDropInput("cmp-q-right", i18n.T("t_compare_quick_right_ph"), "right", st.homeQuickRightSig(), &st.HomeQuickRight)
						uikit.RenderPrimaryAction(p, "cmp-q-go", uikit.IconCompare, i18n.T("t_compare_btn_compare"), func() {
							if strings.TrimSpace(st.HomeQuickLeft) == "" && strings.TrimSpace(st.HomeQuickRight) == "" {
								m.notifyToast(i18n.T("t_compare_need_paths_title"), i18n.T("t_compare_need_paths_desc"), "warning")
								return
							}
							tab := m.openNewTab(compare.SessionAuto, st.HomeQuickLeft, st.HomeQuickRight, "", "")
							m.runTabCompare(tab)
						})
					})
				})

				// All 12 Beyond Compare Pro session launcher cards
				ui.Text(i18n.T("t_compare_new_session_section")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))

				type sessionCardSpec struct {
					kind    compare.SessionKind
					descKey string
					accent  s.Color
				}
				cards := []sessionCardSpec{
					{compare.SessionFolder, "t_compare_desc_folder", p.Accent},
					{compare.SessionFolderMerge, "t_compare_desc_folder_merge", p.Purple},
					{compare.SessionFolderSync, "t_compare_desc_folder_sync", p.Success},
					{compare.SessionText, "t_compare_desc_text", p.Accent},
					{compare.SessionTextMerge, "t_compare_desc_text_merge", p.Purple},
					{compare.SessionTable, "t_compare_desc_table", p.Cyan},
					{compare.SessionHex, "t_compare_desc_hex", p.Warning},
					{compare.SessionPicture, "t_compare_desc_picture", p.Success},
					{compare.SessionMP3, "t_compare_desc_mp3", p.Purple},
					{compare.SessionVersion, "t_compare_desc_version", p.Accent},
					{compare.SessionRegistry, "t_compare_desc_registry", p.Warning},
					{compare.SessionPatch, "t_compare_desc_patch", p.Cyan},
				}

				ui.Row().Style(s.Wrap(true), s.Gap(8)).Children(func() {
					for _, cs := range cards {
						item := cs
						btn := ui.ButtonBase().Key("cmp-card-"+string(item.kind)).Style(
							s.Width(212), s.Padding(10, 12), s.Radius(p.CardRadius),
							s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border),
							s.Hover(s.Background(p.CardHover), s.BorderColor(item.accent.Alpha(0.55))),
							s.Cursor(s.CursorPointer), s.Justify(s.Start), s.Align(s.Start), uikit.ControlMotion,
						).Label(sessionKindDisplayName(item.kind))
						btn.Children(func() {
							ui.Column().Style(s.Gap(5), s.Width(s.Fill)).Children(func() {
								ui.Row().Style(s.Gap(7), s.Align(s.Center)).Children(func() {
									ui.Box().Style(uikit.SizeAttr(26, 26), s.Radius(7), s.Background(item.accent.Alpha(0.14)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
										ui.Icon(sessionKindIcon(item.kind)).Style(uikit.SizeAttr(14, 14), s.TextColor(item.accent))
									})
									ui.Text(sessionKindDisplayName(item.kind)).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true), s.Grow(1))
								})
								ui.Text(i18n.T(item.descKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
							})
						})
						btn.OnClick(func() {
							m.openNewTab(item.kind, "", "", "", "")
						})
					}
				})

				// Windows Explorer Context Menu Integration strip
				ui.DynamicOn(func() bool {
					m.shellRev.Track()
					return st.ExplorerMenu.Installed
				}, func(installed bool) {
					strip := ui.Row().Style(s.Padding(10, 14), s.Gap(10), s.Align(s.Center))
					uikit.StyleCard(strip, p, false, false)
					strip.Children(func() {
						ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(i18n.T("t_compare_shell_ext_title")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
							ui.Text(i18n.T("t_compare_shell_ext_desc")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
						})
						if installed {
							uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_compare_shell_ext_on"))
							uikit.RenderPillButton(p, "cmp-shell-uninst", uikit.IconTrash, i18n.T("t_compare_shell_ext_remove"), false, func() {
								if m.isDemo() {
									return
								}
								if err := compare.UninstallExplorerCompareMenu(); err != nil {
									m.notifyToast(i18n.T("t_compare_op_failed"), err.Error(), "error")
								} else {
									st.ExplorerMenu = compare.QueryExplorerCompareMenu()
									m.notifyToast(i18n.T("t_compare_shell_ext_removed_ok"), "", "success")
									m.shellRev.Bump()
								}
							})
						} else {
							uikit.RenderPrimaryAction(p, "cmp-shell-inst", uikit.IconCheck, i18n.T("t_compare_shell_ext_install"), func() {
								if m.isDemo() {
									return
								}
								err := compare.InstallExplorerCompareMenu("", i18n.T("t_compare_ctx_select_left"), i18n.T("t_compare_ctx_compare_with"))
								if err != nil {
									m.notifyToast(i18n.T("t_compare_op_failed"), err.Error(), "error")
								} else {
									st.ExplorerMenu = compare.QueryExplorerCompareMenu()
									m.notifyToast(i18n.T("t_compare_shell_ext_installed_ok"), "", "success")
									m.shellRev.Bump()
								}
							})
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderSessionListItem(p uikit.Palette, key string, ss compare.SavedSession, canDelete bool, onDelete func()) {
	row := ui.Row().Key(key).Style(
		s.Width(s.Fill), s.Padding(6, 7), s.Radius(p.ControlRadius), s.Gap(6), s.Align(s.Center),
		s.Hover(s.Background(p.CardHover)), uikit.ControlMotion,
	)
	row.Children(func() {
		btn := ui.ButtonBase().Key(key+"-open").Style(
			s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6), s.Cursor(s.CursorPointer), s.Justify(s.Start),
		).Label(ss.Name)
		btn.Children(func() {
			ui.Icon(sessionKindIcon(ss.Kind)).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(ss.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.SingleLine(true))
				sub := shortEndpointBase(ss.Left)
				if ss.Right != "" {
					sub += " ↔ " + shortEndpointBase(ss.Right)
				}
				if ss.Folder != "" {
					sub = "[" + ss.Folder + "] " + sub
				}
				ui.Text(sub).Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.SingleLine(true))
			})
		})
		btn.OnClick(func() { m.openSavedSession(ss) })

		if canDelete && onDelete != nil {
			del := ui.ButtonBase().Key(key+"-del").Style(
				uikit.SizeAttr(20, 20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
				s.Cursor(s.CursorPointer), s.Hover(s.Background(p.DangerSoft)),
			).Label(i18n.T("t_common_delete"))
			del.Children(func() {
				ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted))
			})
			del.OnClick(onDelete)
		}
	})
}

func (m *Module) browseHomeQuickPathAsync(side string, pickDir bool) {
	if m.isDemo() {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:     i18n.T("t_compare_btn_browse"),
			Directory: pickDir,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		chosen := strings.TrimSpace(paths[0])
		if chosen == "" {
			return
		}
		m.updateUI(func() {
			st := m.ensureState()
			if side == "right" {
				st.setHomeQuickRight(chosen)
			} else {
				st.setHomeQuickLeft(chosen)
			}
			m.shellRev.Bump()
		})
	}()
}

func (m *Module) importBCSessionsAsync() {
	if m.isDemo() {
		m.notifyToast(i18n.T("t_compare_import_bc_done"), "Demo: 2", "success")
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title: i18n.T("t_compare_btn_import_bc"),
		})
		if err != nil || len(paths) == 0 {
			return
		}
		imported, err := compare.ImportBCSessionsXML(paths[0])
		m.updateUI(func() {
			if err != nil {
				m.notifyToast(i18n.T("t_compare_op_failed"), err.Error(), "error")
				return
			}
			st := m.ensureState()
			st.Store.Saved = append(imported, st.Store.Saved...)
			m.scheduleSaveStore()
			m.notifyToast(i18n.T("t_compare_import_bc_done"), i18n.Tf("t_compare_import_bc_count", i18n.Args{"count": len(imported)}), "success")
			m.shellRev.Bump()
		})
	}()
}
