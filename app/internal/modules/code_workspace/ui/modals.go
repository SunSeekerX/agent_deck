package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderWorkspaceImportModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cws-imp-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(37).Children(func() {
			im := &m.codeWS.ImportModal
			if !im.Open {
				return
			}
			back := ui.Box(c.Key("cws-imp-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !im.Committing {
				im.Open = false
			}

			winW, winH := c.Size()
			modalW := m.coreModalWidth(c, 700, 60)
			if winW > 0 && winW-36 < modalW {
				modalW = max(float32(360), winW-36)
			}
			maxH := float32(650)
			if winH > 0 && winH-48 < maxH {
				maxH = max(float32(360), winH-48)
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cws-imp-panel")).Selectable().Width(modalW).MaxHeight(maxH).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_import_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				modalDragOver := panel.FileDragOver()
				if dropped := panel.DroppedFiles(); len(dropped) > 0 {
					m.AddFilesToWorkspaceImportAsync(dropped)
				}

				panel.Children(func() {
					ui.Row(c).Unselectable().Padding(12, 16).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconLayers).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Text(c, i18n.T("t_codews_import_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
							ui.Text(c, i18n.T("t_codews_import_modal_subtitle")).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
						})
						if uikit.RenderIconButton(c, p, "cws-imp-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !im.Committing {
							im.Open = false
						}
					})

					ui.Column(c).Disabled(im.Committing).Padding(12, 16).Gap(10).Grow(1).MinHeight(0).Children(func() {
						dropBg := p.SurfaceSub
						dropBorder := p.Border
						if modalDragOver {
							dropBg = p.AccentSoft
							dropBorder = p.Accent
						}
						dropZone := ui.Column(c.Key("cws-imp-drop")).FillWidth().Padding(10, 12).Gap(7).Radius(9).
							Background(dropBg).Border(1.5, dropBorder).Shrink(0)
						dropZone.Children(func() {
							ui.Row(c).Unselectable().AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
								if uikit.RenderPrimaryAction(c, p, "cws-imp-add-files", uikit.IconUpload, i18n.T("t_codews_import_btn_add_files")) {
									m.BrowseImportWorkspaceFilesAsync()
								}
								if uikit.RenderPillButton(c, p, "cws-imp-add-dirs", uikit.IconFolderPlus, i18n.T("t_codews_import_btn_add_dirs"), false) {
									m.BrowseImportWorkspaceDirsAsync()
								}
								if uikit.RenderToggleChip(c, p, "cws-imp-paste-tgl", i18n.T("t_codews_import_btn_paste"), im.PasteOpen) {
									im.PasteOpen = !im.PasteOpen
								}
								ui.Spacer(c)
								if len(im.Sources) > 0 || len(im.Items) > 0 {
									if uikit.RenderPillButton(c, p, "cws-imp-clear", uikit.IconTrash, i18n.T("t_common_clear"), false) {
										m.ClearWorkspaceImportSources()
									}
								}
							})

							if modalDragOver {
								ui.Text(c, i18n.T("t_codews_import_drop_active")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Accent)
							} else {
								ui.Text(c, i18n.T("t_codews_import_formats_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
							}

							if len(im.Sources) > 0 {
								ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
									for i, src := range im.Sources {
										ui.Row(c.Key(fmt.Sprintf("cws-imp-src-%d", i))).Padding(3, 8).Gap(5).Radius(99).
											Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
											ui.Icon(c, uikit.IconFile).Size(11, 11).TextColor(p.Accent).Shrink(0)
											ui.Text(c, src.Label).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
											uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, m.workspaceFormatLabel(src.Format))
											ui.Textf(c, "(%d)", src.Count).FontSize(p.FS(10)).FontFeatures("tnum").TextColor(p.TextMuted).SingleLine()
										})
									}
								})
							}
						})

						if im.PasteOpen {
							ui.Column(c).FillWidth().Padding(9, 10).Gap(6).Radius(8).
								Background(p.Card).Border(1, p.Border).Shrink(0).Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Text(c, i18n.T("t_codews_import_paste_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).SingleLine()
									if uikit.RenderPrimaryAction(c, p, "cws-imp-parse-paste", uikit.IconSparkle, i18n.T("t_codews_import_btn_parse_paste")) {
										m.ParsePastedWorkspaceImport()
									}
								})
								box := ui.Box(c).FillWidth().Height(76).Padding(6, 8)
								uikit.StyleInputBox(box, p, false)
								box.Children(func() {
									ui.TextInputBase(c.Key("cws-imp-paste-input"), &im.PasteText).Multiline(true).
										Fill().Font(p.Mono()).FontWeight(p.MonoWeight()).FontSize(p.FS(11.5)).TextColor(p.Text).Direction(ui.LeftToRight).
										Placeholder(i18n.T("t_codews_import_paste_placeholder")).Label(i18n.T("t_codews_import_paste_label"))
								})
							})
						}

						if im.ParseErr != "" {
							ui.Row(c).FillWidth().Padding(7, 10).Gap(6).Radius(7).Background(p.DangerSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Icon(c, uikit.IconAlert).Size(13, 13).TextColor(p.Danger).Shrink(0)
								ui.Text(c, im.ParseErr).FontSize(p.FS(11.5)).TextColor(p.Danger).Grow(1)
							})
						}
						if len(im.Warnings) > 0 {
							ui.Row(c).FillWidth().Padding(6, 10).Gap(6).Radius(7).Background(p.WarningSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Icon(c, uikit.IconAlert).Size(12.5, 12.5).TextColor(p.Warning).Shrink(0)
								ui.Text(c, strings.Join(im.Warnings, " | ")).FontSize(p.FS(10.5)).TextColor(p.Warning).Grow(1)
							})
						}
						if im.Parsing {
							ui.Row(c).FillWidth().Padding(6, 10).Gap(6).Radius(7).Background(p.AccentSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Icon(c, uikit.IconRefresh).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
								ui.Text(c, i18n.T("t_codews_import_parsing_busy")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Accent).Grow(1)
							})
						}

						selectedCnt, validCnt, notDirCnt, missingCnt, dupCnt := 0, 0, 0, 0, 0
						for _, it := range im.Items {
							isRegFile := it.Exists && !it.IsDir
							if it.Selected && !isRegFile {
								selectedCnt++
							}
							if it.IsValidDir() {
								validCnt++
							} else if isRegFile {
								notDirCnt++
							} else {
								missingCnt++
							}
							if it.Duplicate {
								dupCnt++
							}
						}

						ui.Column(c).FillWidth().Grow(1).MinHeight(120).Gap(6).Children(func() {
							ui.Row(c).Unselectable().FillWidth().Gap(5).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
								ui.Text(c, i18n.Tf("t_codews_import_preview_summary", i18n.Args{
									"selected": selectedCnt,
									"total":    len(im.Items),
								})).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
								if len(im.Items) > 0 {
									uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_codews_import_stat_valid", i18n.Args{"count": validCnt}))
									if notDirCnt > 0 {
										uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.Tf("t_codews_import_stat_not_dir", i18n.Args{"count": notDirCnt}))
									}
									if missingCnt > 0 {
										uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_codews_import_stat_missing", i18n.Args{"count": missingCnt}))
									}
									if dupCnt > 0 && im.TargetMode == "merge" {
										uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_codews_import_stat_dup", i18n.Args{"count": dupCnt}))
									}
								}
								ui.Spacer(c)
								if len(im.Items) > 0 {
									if uikit.RenderPillButton(c, p, "cws-imp-sel-valid", uikit.IconCheck, i18n.T("t_codews_import_sel_valid"), false) {
										m.SelectWorkspaceImportPreset("valid")
									}
									if uikit.RenderPillButton(c, p, "cws-imp-sel-all", nil, i18n.T("t_codews_import_sel_all"), false) {
										m.SelectWorkspaceImportPreset("all")
									}
									if uikit.RenderPillButton(c, p, "cws-imp-sel-none", nil, i18n.T("t_codews_import_sel_none"), false) {
										m.SelectWorkspaceImportPreset("none")
									}
								}
							})

							if len(im.Items) > 8 {
								ui.Row(c).FillWidth().Height(27).Padding(0, 8).Gap(5).Radius(7).
									Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Icon(c, uikit.IconSearch).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
									ui.TextInputBase(c.Key("cws-imp-filter"), &im.FilterQuery).Grow(1).MinWidth(0).
										FontSize(p.FS(11.5)).TextColor(p.Text).
										Placeholder(i18n.T("t_codews_import_filter_placeholder")).Label(i18n.T("t_codews_import_filter_placeholder"))
								})
							}

							previewBox := ui.Column(c).FillWidth().Grow(1).MinHeight(96).Radius(9).
								Background(p.Canvas).Border(1, p.Border).Clip()
							previewBox.Children(func() {
								if len(im.Items) == 0 {
									ui.Column(c).Fill().Center().Gap(6).Padding(20).Children(func() {
										ui.Icon(c, uikit.IconFolder).Size(24, 24).TextColor(p.TextMuted)
										ui.Text(c, i18n.T("t_codews_import_preview_empty_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text)
										ui.Text(c, i18n.T("t_codews_import_preview_empty_desc")).FontSize(p.FS(11)).TextColor(p.TextMuted)
									})
									return
								}
								if im.FilterQuery != im.LastFilter {
									im.LastFilter = im.FilterQuery
									im.PreviewLimit = defaultImportPreviewPageSize
								}
								limit := im.PreviewLimit
								if limit <= 0 {
									limit = defaultImportPreviewPageSize
									im.PreviewLimit = limit
								}
								q := strings.ToLower(strings.TrimSpace(im.FilterQuery))
								matchedIndices := make([]int, 0, len(im.Items))
								for idx := range im.Items {
									it := &im.Items[idx]
									if q != "" && !strings.Contains(strings.ToLower(it.Name+" "+it.Path), q) {
										continue
									}
									matchedIndices = append(matchedIndices, idx)
								}
								visibleCount := len(matchedIndices)
								if visibleCount > limit {
									visibleCount = limit
								}
								hiddenSelected := 0
								for _, idx := range matchedIndices[visibleCount:] {
									it := im.Items[idx]
									if it.Selected && !(it.Exists && !it.IsDir) {
										hiddenSelected++
									}
								}

								ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
									ui.Column(c).Padding(6).Gap(4).Children(func() {
										for _, idx := range matchedIndices[:visibleCount] {
											it := &im.Items[idx]
											isRegFile := it.Exists && !it.IsDir
											rowBg := p.Card
											rowBorder := p.Border
											if isRegFile {
												rowBorder = p.Danger.Alpha(0.35)
											} else if it.Selected {
												rowBorder = p.AccentBorder
											}
											ui.Row(c.Key("cws-imp-it-"+it.ID)).FillWidth().Padding(6, 9).Gap(8).Radius(7).
												Background(rowBg).Border(1, rowBorder).AlignItems(ui.Center).Children(func() {
												if isRegFile {
													ui.Box(c).Size(16, 16).Radius(4).Background(p.SurfaceSub).Border(1, p.Border).Shrink(0)
													m.renderFileIcon(c, p, it.Name, 15)
												} else {
													if renderWorkspaceCheckbox(c, p, "cws-imp-chk-"+it.ID, it.Selected, it.Name) {
														it.Selected = !it.Selected
													}
													m.renderFolderIcon(c, p, it.Name, true, false, 15)
												}

												aliasBox := ui.Row(c).Width(148).Height(24).Padding(0, 6).Radius(5).
													Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Shrink(0)
												aliasBox.Children(func() {
													ui.TextInputBase(c.Key("cws-imp-nm-"+it.ID), &it.Name).Grow(1).MinWidth(0).
														FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).
														Placeholder(it.OrigName).Label(it.OrigName)
												})

												ui.Text(c, it.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).
													Direction(ui.LeftToRight).Grow(1).MinWidth(0).SingleLine()

												if it.Duplicate && im.TargetMode == "merge" {
													uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, i18n.T("t_codews_import_badge_dup"))
												}
												if it.IsValidDir() {
													uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_codews_import_badge_ok"))
												} else if isRegFile {
													uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_codews_import_badge_not_dir"))
												} else {
													uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_codews_import_badge_missing"))
												}
											})
										}
									})
								})

								if remaining := len(matchedIndices) - visibleCount; remaining > 0 {
									ui.Box(c).Height(1).FillWidth().Background(p.Divider)
									ui.Row(c.Key("cws-imp-more-bar")).Unselectable().FillWidth().Padding(7, 10).Gap(8).
										Background(p.Card).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
										ui.Text(c, i18n.Tf("t_codews_import_more_hidden_fmt", i18n.Args{
											"remaining": remaining,
											"selected":  hiddenSelected,
										})).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).Grow(1)
										if uikit.RenderPillButton(c, p, "cws-imp-load-more", uikit.IconChevronDown, i18n.Tf("t_codews_import_btn_load_more", i18n.Args{"step": defaultImportPreviewPageSize}), false) {
											im.PreviewLimit += defaultImportPreviewPageSize
										}
										if uikit.RenderPillButton(c, p, "cws-imp-show-all", uikit.IconList, i18n.Tf("t_codews_import_btn_show_all", i18n.Args{"total": len(matchedIndices)}), false) {
											im.PreviewLimit = len(matchedIndices)
										}
									})
								}
							})
						})

						ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(9).
							Background(p.Card).Border(1, p.Border).Shrink(0).Children(func() {
							ui.Row(c).Unselectable().AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
								ui.Text(c, i18n.T("t_codews_import_target_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).Shrink(0)
								if uikit.RenderToggleChip(c, p, "cws-imp-mode-merge", i18n.T("t_codews_import_mode_merge"), im.TargetMode != "new") {
									m.SetWorkspaceImportTargetMode("merge")
								}
								if uikit.RenderToggleChip(c, p, "cws-imp-mode-new", i18n.T("t_codews_import_mode_new"), im.TargetMode == "new") {
									m.SetWorkspaceImportTargetMode("new")
								}
							})

							if im.TargetMode != "new" {
								curLabel := m.activeWorkspaceDisplayName()
								curPath := strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
								if curPath == "" {
									curPath = filepath.Join(m.codeWorkspacesDir(), "default"+codews.WorkspaceFileExt)
								}
								ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
									ui.Text(c, i18n.Tf("t_codews_import_merge_target_desc", i18n.Args{
										"name": curLabel,
									})).FontSize(p.FS(11)).TextColor(p.TextSecondary)
									ui.Text(c, curPath).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
								})
							} else {
								ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
									ui.Column(c).Grow(1).MinWidth(180).Gap(3).Children(func() {
										ui.Text(c, i18n.T("t_codews_new_ws_name_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
										uikit.RenderStyledInput(c, p, "cws-imp-new-name", &im.NewWorkspaceName, i18n.T("t_codews_new_ws_name_placeholder"), i18n.T("t_codews_new_ws_name_label"), false)
									})
									ui.Column(c).Grow(1).MinWidth(210).Gap(3).Children(func() {
										ui.Text(c, i18n.T("t_codews_new_ws_location_label")).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
										ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
											previewPath := strings.TrimSpace(im.NewWorkspacePath)
											if previewPath == "" {
												previewPath = filepath.Join("workspaces", codews.SanitizeWorkspaceFileName(firstNonEmpty(im.NewWorkspaceName, "imported_workspace")))
											}
											ui.Row(c).Grow(1).MinWidth(0).Height(32).Padding(0, 8).Radius(7).
												Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
												ui.Text(c, previewPath).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).Grow(1).SingleLine()
											})
											if uikit.RenderPillButton(c, p, "cws-imp-new-pick", uikit.IconFolder, i18n.T("t_codews_btn_choose_path"), false) {
												m.BrowseImportNewWorkspaceSavePathAsync()
											}
											if im.NewWorkspacePath != "" {
												if uikit.RenderPillButton(c, p, "cws-imp-new-reset", uikit.IconRefresh, i18n.T("t_codews_btn_use_managed"), false) {
													im.NewWorkspacePath = ""
												}
											}
										})
									})
								})

								ui.Row(c).Unselectable().Gap(7).AlignItems(ui.Center).Children(func() {
									if renderWorkspaceCheckbox(c, p, "cws-imp-switch-chk", im.SwitchAfterCreate, i18n.T("t_codews_import_switch_after_create")) {
										im.SwitchAfterCreate = !im.SwitchAfterCreate
									}
									ui.Text(c, i18n.T("t_codews_import_switch_after_create")).FontSize(p.FS(11.5)).TextColor(p.Text)
								})
							}
						})
					})

					selectedCnt := 0
					for _, it := range im.Items {
						if it.Selected && !(it.Exists && !it.IsDir) {
							selectedCnt++
						}
					}
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Disabled(im.Committing).Unselectable().Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Shrink(0).Children(func() {
						ui.Text(c, i18n.Tf("t_codews_import_footer_hint", i18n.Args{"count": selectedCnt})).
							FontSize(p.FS(11)).TextColor(p.TextMuted).Grow(1).SingleLine()
						if uikit.RenderPillButton(c, p, "cws-imp-cancel", nil, i18n.T("t_common_cancel"), false) && !im.Committing {
							im.Open = false
						}
						submitLbl := i18n.Tf("t_codews_import_btn_commit_merge", i18n.Args{"count": selectedCnt})
						if im.TargetMode == "new" {
							submitLbl = i18n.Tf("t_codews_import_btn_commit_new", i18n.Args{"count": selectedCnt})
						}
						ui.Box(c).Disabled(im.Committing || im.Parsing).Shrink(0).Children(func() {
							if uikit.RenderPrimaryAction(c, p, "cws-imp-commit", uikit.IconCheck, submitLbl) {
								m.CommitWorkspaceImportAsync()
							}
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderWorkspaceCreateModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cws-new-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(38).Children(func() {
			cm := &m.codeWS.CreateModal
			if !cm.Open {
				return
			}
			back := ui.Box(c.Key("cws-new-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !cm.Busy {
				cm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cws-new-panel")).Selectable().Width(m.coreModalWidth(c, 460, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_create_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Unselectable().Padding(12, 16).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconFolderPlus).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_codews_create_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "cws-new-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !cm.Busy {
							cm.Open = false
						}
					})

					ui.Column(c).Disabled(cm.Busy).Padding(14, 16).Gap(10).Children(func() {
						uikit.RenderFieldLabel(c, p, i18n.T("t_codews_new_ws_name_label"), "")
						uikit.RenderStyledInput(c, p, "cws-new-name", &cm.Name, i18n.T("t_codews_new_ws_name_placeholder"), i18n.T("t_codews_new_ws_name_label"), false)

						uikit.RenderFieldLabel(c, p, i18n.T("t_codews_new_ws_location_label"), "")
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							previewPath := strings.TrimSpace(cm.CustomPath)
							if previewPath == "" {
								previewPath = filepath.Join("workspaces", codews.SanitizeWorkspaceFileName(firstNonEmpty(cm.Name, "workspace")))
							}
							ui.Row(c).Grow(1).MinWidth(0).Height(32).Padding(0, 8).Radius(7).
								Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
								ui.Text(c, previewPath).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).Grow(1).SingleLine()
							})
							if uikit.RenderPillButton(c, p, "cws-new-pick", uikit.IconFolder, i18n.T("t_codews_btn_choose_path"), false) {
								m.BrowseCreateWorkspacePathAsync()
							}
							if cm.CustomPath != "" {
								if uikit.RenderPillButton(c, p, "cws-new-reset", uikit.IconRefresh, i18n.T("t_codews_btn_use_managed"), false) {
									cm.CustomPath = ""
								}
							}
						})

						if len(m.codeWS.Data.Folders) > 0 {
							ui.Row(c).Unselectable().Gap(7).AlignItems(ui.Center).Children(func() {
								if renderWorkspaceCheckbox(c, p, "cws-new-copy-chk", cm.CopyCur, i18n.T("t_codews_create_copy_current")) {
									cm.CopyCur = !cm.CopyCur
								}
								ui.Text(c, i18n.Tf("t_codews_create_copy_current_fmt", i18n.Args{"count": len(m.codeWS.Data.Folders)})).
									FontSize(p.FS(11.5)).TextColor(p.Text)
							})
						}

						if cm.ErrMsg != "" {
							ui.Text(c, cm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Disabled(cm.Busy).Unselectable().Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "cws-new-cancel", nil, i18n.T("t_common_cancel"), false) && !cm.Busy {
							cm.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "cws-new-commit", uikit.IconCheck, i18n.T("t_codews_btn_create_ws")) && !cm.Busy {
							m.CommitCreateWorkspaceModal()
						}
					})
				})
			})
		})
	})
}

func (m *Module) renderWorkspaceRenameFolderModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("cws-ren-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(39).Children(func() {
			rm := &m.codeWS.RenameModal
			if !rm.Open {
				return
			}
			back := ui.Box(c.Key("cws-ren-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				rm.Open = false
			}

			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("cws-ren-panel")).Selectable().Width(m.coreModalWidth(c, 420, 30)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_rename_modal_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {
					ui.Row(c).Unselectable().Padding(12, 16).Gap(8).AlignItems(ui.Center).
						Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconEdit).Size(15, 15).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_codews_rename_modal_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "cws-ren-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							rm.Open = false
						}
					})

					ui.Column(c).Padding(14, 16).Gap(9).Children(func() {
						ui.Text(c, rm.Path).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
						uikit.RenderFieldLabel(c, p, i18n.T("t_codews_rename_alias_label"), i18n.T("t_codews_rename_alias_hint"))
						uikit.RenderStyledInput(c, p, "cws-ren-inp", &rm.Alias, codews.DefaultFolderDisplayName(rm.Path), i18n.T("t_codews_rename_alias_label"), false)
					})

					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Unselectable().Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						if uikit.RenderPillButton(c, p, "cws-ren-reset", uikit.IconRefresh, i18n.T("t_codews_rename_reset_default"), false) {
							rm.Alias = codews.DefaultFolderDisplayName(rm.Path)
						}
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "cws-ren-cancel", nil, i18n.T("t_common_cancel"), false) {
							rm.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "cws-ren-save", uikit.IconCheck, i18n.T("t_common_save")) {
							m.CommitRenameWorkspaceFolderModal()
						}
					})
				})
			})
		})
	})
}
