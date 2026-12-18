package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	codews "agent_deck/internal/modules/code_workspace"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) renderWorkspaceImportModal(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.codeWS.ImportModal.Open
	}, func() {
		ui.Overlay(func() {
			dragOverSig := ui.NewSignal(false)
			filterRev := ui.NewSignal[uint64](0)
			im := &m.codeWS.ImportModal

			mask := uikit.NewDialogMaskLock("cws-imp", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return im.Committing
				},
				OnClose: uikit.Action(func() {
					im.Open = false
					m.bumpOverlayVisibility()
				}),
			})
			back := ui.Box().Key("cws-imp-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(37), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 37)

			winSz := c.Size().Peek()
			winW := winSz.Width
			modalW := m.coreModalWidth(700, 60)
			if winW > 0 && winW-36 < modalW {
				modalW = max(float32(360), winW-36)
			}

			ui.Column().Key("cws-imp-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(38), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-imp-panel").Selectable().Style(s.Width(modalW), s.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 650, 24)), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_import_modal_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.OnFileDragOver(func(over bool) {
					dragOverSig.Set(over)
				}).OnFileDrop(func(files []string) {
					dragOverSig.Set(false)
					if len(files) > 0 {
						m.AddFilesToWorkspaceImportAsync(files)
						m.modalRev.Bump()
					}
				})

				panel.Children(func() {
					ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {

							ui.Text(i18n.T("t_codews_import_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))

							ui.Text(i18n.T("t_codews_import_modal_subtitle")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.SingleLine(true))
						})
						uikit.RenderIconButton(p, "cws-imp-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !im.Committing {
								im.Open = false
								m.bumpOverlayVisibility()
							}
						})

					})

					ui.Column().Disabled(func() bool {
						m.modalRev.Track()
						return im.Committing
					}).Style(s.Padding(12, 16), s.Gap(10), s.Grow(1), s.MinHeight(0)).Children(func() {
						dropZone := ui.Column().Key("cws-imp-drop").Style(
							s.Width(s.Fill), s.Padding(10, 12), s.Gap(7), s.Radius(9),
							s.Background(func() s.Color {
								if dragOverSig.Get() {
									return p.AccentSoft
								}
								return p.SurfaceSub
							}),
							s.BorderWidth(1.5),
							s.BorderColor(func() s.Color {
								if dragOverSig.Get() {
									return p.Accent
								}
								return p.Border
							}),
							s.NoShrink(true),
						)
						dropZone.Children(func() {
							type impDropToolbarKey struct {
								pasteOpen bool
								hasAny    bool
								locale    string
							}
							ui.DynamicOn(func() impDropToolbarKey {
								m.modalRev.Track()
								return impDropToolbarKey{
									pasteOpen: im.PasteOpen,
									hasAny:    len(im.Sources) > 0 || len(im.Items) > 0,
									locale:    i18n.Active(),
								}
							}, func(tk impDropToolbarKey) {
								ui.Row().Unselectable().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
									uikit.RenderPrimaryAction(p, "cws-imp-add-files", uikit.IconUpload, i18n.T("t_codews_import_btn_add_files"), func() {
										m.BrowseImportWorkspaceFilesAsync()
									})

									uikit.RenderPillButton(p, "cws-imp-add-dirs", uikit.IconFolderPlus, i18n.T("t_codews_import_btn_add_dirs"), false, func() {
										m.BrowseImportWorkspaceDirsAsync()
									})

									uikit.RenderToggleChip(p, "cws-imp-paste-tgl", i18n.T("t_codews_import_btn_paste"), tk.pasteOpen, func() {
										im.PasteOpen = !im.PasteOpen
										m.modalRev.Bump()
									})

									ui.Spacer()
									if tk.hasAny {
										uikit.RenderPillButton(p, "cws-imp-clear", uikit.IconTrash, i18n.T("t_common_clear"), false, func() {
											m.ClearWorkspaceImportSources()
										})

									}
								})
							})

							ui.Show(dragOverSig.Get, func() {
								ui.Text(i18n.T("t_codews_import_drop_active")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent))
							}, func() {
								ui.Text(i18n.T("t_codews_import_formats_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
							})

							type impSourcesKey struct {
								count  int
								hash   uint64
								locale string
							}
							ui.DynamicOn(func() impSourcesKey {
								m.modalRev.Track()
								var h uint64 = 14695981039346656037
								for _, src := range im.Sources {
									for i := 0; i < len(src.Label); i++ {
										h ^= uint64(src.Label[i])
										h *= 1099511628211
									}
									h ^= uint64(len(src.Format))
									h *= 1099511628211
									for i := 0; i < len(src.Format); i++ {
										h ^= uint64(src.Format[i])
										h *= 1099511628211
									}
									h ^= uint64(src.Count)
									h *= 1099511628211
								}
								return impSourcesKey{count: len(im.Sources), hash: h, locale: i18n.Active()}
							}, func(sk impSourcesKey) {
								if sk.count > 0 {
									ui.Row().Style(s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
										for i, src := range im.Sources {

											ui.Row().Key(fmt.Sprintf("cws-imp-src-%d", i)).Style(s.Padding(3, 8), s.Gap(5), s.Radius(99), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.NoShrink(true)).Children(func() {

												ui.Icon(uikit.IconFile).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))

												ui.Text(src.Label).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
												uikit.RenderBadge(p, p.AccentSoft, p.Accent, m.workspaceFormatLabel(src.Format))

												ui.Textf("(%d)", src.Count).Style(s.FontSize(p.FS(10)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.SingleLine(true))
											})
										}
									})
								}
							})
						})

						ui.Show(func() bool {
							m.modalRev.Track()
							return im.PasteOpen
						}, func() {

							ui.Column().Style(s.Width(s.Fill), s.Padding(9, 10), s.Gap(6), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.NoShrink(true)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {

									ui.Text(i18n.T("t_codews_import_paste_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
									uikit.RenderPrimaryAction(p, "cws-imp-parse-paste", uikit.IconSparkle, i18n.T("t_codews_import_btn_parse_paste"), func() {
										m.ParsePastedWorkspaceImport()
									})

								})
								box := ui.Box().Style(s.Width(s.Fill), s.Height(76), s.Padding(6, 8))
								uikit.StyleInputBox(box, p, false)
								box.Children(func() {
									ui.TextAreaBase(uikit.BindString(&im.PasteText)).
										Placeholder(i18n.T("t_codews_import_paste_placeholder")).Key("cws-imp-paste-input").
										Style(s.Width(s.Fill), s.Height(s.Fill), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).Direction(ui.LeftToRight).
										Label(i18n.T("t_codews_import_paste_label"))
								})
							})
						})

						type impBannerKey struct {
							parseErr  string
							warnCount int
							warnHash  uint64
							parsing   bool
							locale    string
						}
						ui.DynamicOn(func() impBannerKey {
							m.modalRev.Track()
							var wh uint64 = 14695981039346656037
							for _, w := range im.Warnings {
								for i := 0; i < len(w); i++ {
									wh ^= uint64(w[i])
									wh *= 1099511628211
								}
								wh ^= 0xff
								wh *= 1099511628211
							}
							return impBannerKey{
								parseErr:  im.ParseErr,
								warnCount: len(im.Warnings),
								warnHash:  wh,
								parsing:   im.Parsing,
								locale:    i18n.Active(),
							}
						}, func(bk impBannerKey) {
							if bk.parseErr != "" {

								ui.Row().Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(6), s.Radius(7), s.Background(p.DangerSoft), s.Align(s.Center), s.NoShrink(true)).Children(func() {

									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))

									ui.Text(bk.parseErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1))
								})
							}

							if bk.warnCount > 0 {

								ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Radius(7), s.Background(p.WarningSoft), s.Align(s.Center), s.NoShrink(true)).Children(func() {

									ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Warning), s.NoShrink(true))

									ui.Text(strings.Join(im.Warnings, " | ")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Warning), s.Grow(1))
								})
							}

							if bk.parsing {

								ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(6), s.Radius(7), s.Background(p.AccentSoft), s.Align(s.Center), s.NoShrink(true)).Children(func() {

									ui.Icon(uikit.IconRefresh).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))

									ui.Text(i18n.T("t_codews_import_parsing_busy")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Accent), s.Grow(1))
								})
							}
						})

						ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(120), s.Gap(6)).Children(func() {
							type impSummaryKey struct {
								total    int
								selected int
								valid    int
								notDir   int
								missing  int
								dup      int
								isMerge  bool
								locale   string
							}
							ui.DynamicOn(func() impSummaryKey {
								m.modalRev.Track()
								k := impSummaryKey{
									total:   len(im.Items),
									isMerge: im.TargetMode == "merge",
									locale:  i18n.Active(),
								}
								for _, it := range im.Items {
									isRegFile := it.Exists && !it.IsDir
									if it.Selected && !isRegFile {
										k.selected++
									}
									if it.IsValidDir() {
										k.valid++
									} else if isRegFile {
										k.notDir++
									} else {
										k.missing++
									}
									if it.Duplicate {
										k.dup++
									}
								}
								return k
							}, func(sk impSummaryKey) {
								ui.Row().Unselectable().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {

									ui.Text(i18n.Tf("t_codews_import_preview_summary", i18n.Args{
										"selected": sk.selected,
										"total":    sk.total,
									})).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
									if sk.total > 0 {
										uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_codews_import_stat_valid", i18n.Args{"count": sk.valid}))
										if sk.notDir > 0 {
											uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_codews_import_stat_not_dir", i18n.Args{"count": sk.notDir}))
										}
										if sk.missing > 0 {
											uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_codews_import_stat_missing", i18n.Args{"count": sk.missing}))
										}
										if sk.dup > 0 && sk.isMerge {
											uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_codews_import_stat_dup", i18n.Args{"count": sk.dup}))
										}
									}
									ui.Spacer()
									if sk.total > 0 {
										uikit.RenderPillButton(p, "cws-imp-sel-valid", uikit.IconCheck, i18n.T("t_codews_import_sel_valid"), false, func() {
											m.SelectWorkspaceImportPreset("valid")
										})

										uikit.RenderPillButton(p, "cws-imp-sel-all", nil, i18n.T("t_codews_import_sel_all"), false, func() {
											m.SelectWorkspaceImportPreset("all")
										})

										uikit.RenderPillButton(p, "cws-imp-sel-none", nil, i18n.T("t_codews_import_sel_none"), false, func() {
											m.SelectWorkspaceImportPreset("none")
										})

									}
								})
							})

							ui.Show(func() bool {
								m.modalRev.Track()
								return len(im.Items) > 8
							}, func() {
								ui.Row().Style(s.Width(s.Fill), s.Height(27), s.Padding(0, 8), s.Gap(5), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.NoShrink(true)).Children(func() {

									ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextMuted), s.NoShrink(true))
									ui.TextInputBase(uikit.BindString(&im.FilterQuery, func(string) {
										filterRev.Set(filterRev.Peek() + 1)
									})).
										Placeholder(i18n.T("t_codews_import_filter_placeholder")).Key("cws-imp-filter").Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.TextColor(p.Text)).
										Label(i18n.T("t_codews_import_filter_placeholder"))
								})
							})

							previewBox := ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(96), s.Radius(9), s.Background(p.Canvas), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip))
							previewBox.Children(func() {
								ui.Show(func() bool {
									m.modalRev.Track()
									return len(im.Items) == 0
								}, func() {
									ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(20)).Children(func() {

										ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))

										ui.Text(i18n.T("t_codews_import_preview_empty_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))

										ui.Text(i18n.T("t_codews_import_preview_empty_desc")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
									})
								}, func() {
									computeMatches := func() ([]int, int) {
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
										matched := make([]int, 0, len(im.Items))
										for idx := range im.Items {
											it := &im.Items[idx]
											if q != "" && !strings.Contains(strings.ToLower(it.Name+" "+it.Path), q) {
												continue
											}
											matched = append(matched, idx)
										}
										vis := len(matched)
										if vis > limit {
											vis = limit
										}
										return matched, vis
									}

									// ScrollView mounted outside DynamicOn so toggling checkboxes or updating badges never resets scrollY.
									ui.ScrollView().Key("cws-imp-preview-scr").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
										ui.Column().Style(s.Padding(6), s.Gap(4)).Children(func() {
											type impPreviewListKey struct {
												filter  string
												limit   int
												isMerge bool
												count   int
												hash    uint64
												locale  string
											}
											ui.DynamicOn(func() impPreviewListKey {
												m.modalRev.Track()
												_ = filterRev.Get()
												matched, vis := computeMatches()
												var h uint64 = 14695981039346656037
												for _, idx := range matched[:vis] {
													it := &im.Items[idx]
													for i := 0; i < len(it.ID); i++ {
														h ^= uint64(it.ID[i])
														h *= 1099511628211
													}
													var flags uint64
													if it.Exists {
														flags |= 1
													}
													if it.IsDir {
														flags |= 2
													}
													if it.Duplicate {
														flags |= 4
													}
													h ^= flags
													h *= 1099511628211
												}
												return impPreviewListKey{
													filter:  strings.ToLower(strings.TrimSpace(im.FilterQuery)),
													limit:   im.PreviewLimit,
													isMerge: im.TargetMode == "merge",
													count:   vis,
													hash:    h,
													locale:  i18n.Active(),
												}
											}, func(pk impPreviewListKey) {
												matched, vis := computeMatches()
												for _, idx := range matched[:vis] {
													itemIdx := idx
													it := &im.Items[itemIdx]
													isRegFile := it.Exists && !it.IsDir
													itemID := it.ID

													ui.Row().Key("cws-imp-it-"+itemID).Style(
														s.Width(s.Fill), s.Padding(6, 9), s.Gap(8), s.Radius(7), s.Background(p.Card), s.BorderWidth(1),
														s.BorderColor(func() s.Color {
															m.modalRev.Track()
															if isRegFile {
																return p.Danger.Alpha(0.35)
															}
															if itemIdx < len(im.Items) && im.Items[itemIdx].ID == itemID && im.Items[itemIdx].Selected {
																return p.AccentBorder
															}
															return p.Border
														}),
														s.Align(s.Center),
													).Children(func() {
														if isRegFile {

															ui.Box().Style(uikit.SizeAttr(16, 16), s.Radius(4), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.NoShrink(true))
															m.renderFileIcon(p, it.Name, 15)
														} else {
															ui.DynamicOn(func() bool {
																m.modalRev.Track()
																return itemIdx < len(im.Items) && im.Items[itemIdx].ID == itemID && im.Items[itemIdx].Selected
															}, func(checked bool) {
																renderWorkspaceCheckbox(p, "cws-imp-chk-"+itemID, checked, it.Name, func() {
																	if itemIdx < len(im.Items) && im.Items[itemIdx].ID == itemID {
																		im.Items[itemIdx].Selected = !im.Items[itemIdx].Selected
																		m.modalRev.Bump()
																	}
																})
															})
															m.renderFolderIcon(p, it.Name, true, false, 15)
														}

														aliasBox := ui.Row().Style(s.Width(148), s.Height(24), s.Padding(0, 6), s.Radius(5), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center), s.NoShrink(true))
														aliasBox.Children(func() {
															ui.TextInputBase(uikit.BindString(&it.Name)).
																Placeholder(it.OrigName).Key("cws-imp-nm-"+itemID).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(
																p.FW(600))), s.TextColor(p.Text)).
																Label(it.OrigName)
														})

														ui.Text(it.Path).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)

														if it.Duplicate && pk.isMerge {
															uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, i18n.T("t_codews_import_badge_dup"))
														}
														if it.IsValidDir() {
															uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_codews_import_badge_ok"))
														} else if isRegFile {
															uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_codews_import_badge_not_dir"))
														} else {
															uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_codews_import_badge_missing"))
														}
													})
												}
											})
										})
									})

									type impMoreBarKey struct {
										remaining      int
										hiddenSelected int
										totalMatched   int
										locale         string
									}
									ui.DynamicOn(func() impMoreBarKey {
										m.modalRev.Track()
										_ = filterRev.Get()
										matched, vis := computeMatches()
										rem := len(matched) - vis
										if rem <= 0 {
											return impMoreBarKey{}
										}
										hiddenSel := 0
										for _, idx := range matched[vis:] {
											it := im.Items[idx]
											if it.Selected && !(it.Exists && !it.IsDir) {
												hiddenSel++
											}
										}
										return impMoreBarKey{
											remaining:      rem,
											hiddenSelected: hiddenSel,
											totalMatched:   len(matched),
											locale:         i18n.Active(),
										}
									}, func(mk impMoreBarKey) {
										if mk.remaining <= 0 {
											return
										}

										ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

										ui.Row().Key("cws-imp-more-bar").Unselectable().Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Background(p.Card), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {

											ui.Text(i18n.Tf("t_codews_import_more_hidden_fmt", i18n.Args{
												"remaining": mk.remaining,
												"selected":  mk.hiddenSelected,
											})).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.Grow(1))
											uikit.RenderPillButton(p, "cws-imp-load-more", uikit.IconChevronDown, i18n.Tf("t_codews_import_btn_load_more", i18n.Args{"step": defaultImportPreviewPageSize}), false, func() {
												im.PreviewLimit += defaultImportPreviewPageSize
												m.modalRev.Bump()
											})

											uikit.RenderPillButton(p, "cws-imp-show-all", uikit.IconList, i18n.Tf("t_codews_import_btn_show_all", i18n.Args{"total": mk.totalMatched}), false, func() {
												im.PreviewLimit = mk.totalMatched
												m.modalRev.Bump()
											})

										})
									})
								})
							})
						})

						newNameRev := ui.NewSignal[uint64](0)
						type impTargetKey struct {
							isNew         bool
							curLabel      string
							curPath       string
							hasCustomPath bool
							switchAfter   bool
							locale        string
						}
						ui.DynamicOn(func() impTargetKey {
							m.modalRev.Track()
							k := impTargetKey{
								isNew:         im.TargetMode == "new",
								hasCustomPath: im.NewWorkspacePath != "",
								switchAfter:   im.SwitchAfterCreate,
								locale:        i18n.Active(),
							}
							if !k.isNew {
								k.curLabel = m.activeWorkspaceDisplayName()
								k.curPath = strings.TrimSpace(m.codeWS.Data.ActiveWorkspaceFile)
								if k.curPath == "" {
									k.curPath = filepath.Join(m.codeWorkspacesDir(), "default"+codews.WorkspaceFileExt)
								}
							}
							return k
						}, func(tk impTargetKey) {
							ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.NoShrink(true)).Children(func() {
								ui.Row().Unselectable().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

									ui.Text(i18n.T("t_codews_import_target_label")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.NoShrink(true))
									uikit.RenderToggleChip(p, "cws-imp-mode-merge", i18n.T("t_codews_import_mode_merge"), !tk.isNew, func() {
										m.SetWorkspaceImportTargetMode("merge")
									})

									uikit.RenderToggleChip(p, "cws-imp-mode-new", i18n.T("t_codews_import_mode_new"), tk.isNew, func() {
										m.SetWorkspaceImportTargetMode("new")
									})

								})

								if !tk.isNew {
									ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {

										ui.Text(i18n.Tf("t_codews_import_merge_target_desc", i18n.Args{
											"name": tk.curLabel,
										})).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))

										ui.Text(tk.curPath).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
									})
								} else {
									ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
										ui.Column().Style(s.Grow(1), s.MinWidth(180), s.Gap(3)).Children(func() {

											ui.Text(i18n.T("t_codews_new_ws_name_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
											inp := uikit.RenderStyledInput(p, "cws-imp-new-name", &im.NewWorkspaceName, i18n.T("t_codews_new_ws_name_placeholder"), i18n.T("t_codews_new_ws_name_label"), false)
											inp.OnChange(func() { newNameRev.Set(newNameRev.Peek() + 1) })
										})
										ui.Column().Style(s.Grow(1), s.MinWidth(210), s.Gap(3)).Children(func() {

											ui.Text(i18n.T("t_codews_new_ws_location_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
											ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {

												ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(32), s.Padding(0, 8), s.Radius(7), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {

													ui.Text(func() string {
														m.modalRev.Track()
														_ = newNameRev.Get()
														previewPath := strings.TrimSpace(im.NewWorkspacePath)
														if previewPath == "" {
															previewPath = filepath.Join("workspaces", codews.SanitizeWorkspaceFileName(firstNonEmpty(im.NewWorkspaceName, "imported_workspace")))
														}
														return previewPath
													}).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
												})
												uikit.RenderPillButton(p, "cws-imp-new-pick", uikit.IconFolder, i18n.T("t_codews_btn_choose_path"), false, func() {
													m.BrowseImportNewWorkspaceSavePathAsync()
												})

												if tk.hasCustomPath {
													uikit.RenderPillButton(p, "cws-imp-new-reset", uikit.IconRefresh, i18n.T("t_codews_btn_use_managed"), false, func() {
														im.NewWorkspacePath = ""
														m.modalRev.Bump()
													})

												}
											})
										})
									})

									ui.Row().Unselectable().Style(s.Gap(7), s.Align(s.Center)).Children(func() {
										renderWorkspaceCheckbox(p, "cws-imp-switch-chk", tk.switchAfter, i18n.T("t_codews_import_switch_after_create"), func() {
											im.SwitchAfterCreate = !im.SwitchAfterCreate
											m.modalRev.Bump()
										})

										ui.Text(i18n.T("t_codews_import_switch_after_create")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
									})
								}
							})
						})
					})

					type impFooterKey struct {
						selectedCnt int
						isNew       bool
						committing  bool
						parsing     bool
						locale      string
					}
					ui.DynamicOn(func() impFooterKey {
						m.modalRev.Track()
						selectedCnt := 0
						for _, it := range im.Items {
							if it.Selected && !(it.Exists && !it.IsDir) {
								selectedCnt++
							}
						}
						return impFooterKey{
							selectedCnt: selectedCnt,
							isNew:       im.TargetMode == "new",
							committing:  im.Committing,
							parsing:     im.Parsing,
							locale:      i18n.Active(),
						}
					}, func(fk impFooterKey) {
						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.Row().Disabled(fk.committing).Unselectable().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.NoShrink(true)).Children(func() {

							ui.Text(i18n.Tf("t_codews_import_footer_hint", i18n.Args{"count": fk.selectedCnt})).
								Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
							uikit.RenderPillButton(p, "cws-imp-cancel", nil, i18n.T("t_common_cancel"), false, func() {
								if !im.Committing {
									im.Open = false
									m.bumpOverlayVisibility()
								}
							})

							submitLbl := i18n.Tf("t_codews_import_btn_commit_merge", i18n.Args{"count": fk.selectedCnt})
							if fk.isNew {
								submitLbl = i18n.Tf("t_codews_import_btn_commit_new", i18n.Args{"count": fk.selectedCnt})
							}
							ui.Box().Disabled(fk.committing || fk.parsing).Style(s.NoShrink(true)).Children(func() {
								uikit.RenderPrimaryAction(p, "cws-imp-commit", uikit.IconCheck, submitLbl, func() {
									m.CommitWorkspaceImportAsync()
								})

							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderWorkspaceCreateModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.codeWS.CreateModal.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			cm := &m.codeWS.CreateModal
			nameRev := ui.NewSignal[uint64](0)

			mask := uikit.NewDialogMaskLock("cws-new", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.modalRev.Track()
					return cm.Busy
				},
				OnClose: uikit.Action(func() {
					cm.Open = false
					m.bumpOverlayVisibility()
				}),
			})
			back := ui.Box().Key("cws-new-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(38), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 38)

			ui.Column().Key("cws-new-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(39), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-new-panel").Selectable().Style(s.Width(m.coreModalWidth(460, 40)), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_create_modal_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {

					ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(uikit.IconFolderPlus).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))

						ui.Text(i18n.T("t_codews_create_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "cws-new-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							if !cm.Busy {
								cm.Open = false
								m.bumpOverlayVisibility()
							}
						})

					})

					ui.Column().Disabled(func() bool {
						m.modalRev.Track()
						return cm.Busy
					}).Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
						uikit.RenderFieldLabel(p, i18n.T("t_codews_new_ws_name_label"), "")
						nameInp := uikit.RenderStyledInput(p, "cws-new-name", &cm.Name, i18n.T("t_codews_new_ws_name_placeholder"), i18n.T("t_codews_new_ws_name_label"), false)
						nameInp.OnChange(func() { nameRev.Set(nameRev.Peek() + 1) })

						uikit.RenderFieldLabel(p, i18n.T("t_codews_new_ws_location_label"), "")
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {

							ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(32), s.Padding(0, 8), s.Radius(7), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {

								ui.Text(func() string {
									m.modalRev.Track()
									_ = nameRev.Get()
									previewPath := strings.TrimSpace(cm.CustomPath)
									if previewPath == "" {
										previewPath = filepath.Join("workspaces", codews.SanitizeWorkspaceFileName(firstNonEmpty(cm.Name, "workspace")))
									}
									return previewPath
								}).Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
							})
							uikit.RenderPillButton(p, "cws-new-pick", uikit.IconFolder, i18n.T("t_codews_btn_choose_path"), false, func() {
								m.BrowseCreateWorkspacePathAsync()
							})

							ui.Show(func() bool {
								m.modalRev.Track()
								return cm.CustomPath != ""
							}, func() {
								uikit.RenderPillButton(p, "cws-new-reset", uikit.IconRefresh, i18n.T("t_codews_btn_use_managed"), false, func() {
									cm.CustomPath = ""
									m.modalRev.Bump()
								})
							})
						})

						type createCopyKey struct {
							folderCount int
							copyCur     bool
							locale      string
						}
						ui.DynamicOn(func() createCopyKey {
							m.modalRev.Track()
							return createCopyKey{
								folderCount: len(m.codeWS.Data.Folders),
								copyCur:     cm.CopyCur,
								locale:      i18n.Active(),
							}
						}, func(ck createCopyKey) {
							if ck.folderCount > 0 {
								ui.Row().Unselectable().Style(s.Gap(7), s.Align(s.Center)).Children(func() {
									renderWorkspaceCheckbox(p, "cws-new-copy-chk", ck.copyCur, i18n.T("t_codews_create_copy_current"), func() {
										cm.CopyCur = !cm.CopyCur
										m.modalRev.Bump()
									})

									ui.Text(i18n.Tf("t_codews_create_copy_current_fmt", i18n.Args{"count": ck.folderCount})).
										Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
								})
							}
						})

						ui.Show(func() bool {
							m.modalRev.Track()
							return cm.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return cm.ErrMsg
							}).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Row().Disabled(func() bool {
						m.modalRev.Track()
						return cm.Busy
					}).Unselectable().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "cws-new-cancel", nil, i18n.T("t_common_cancel"), false, func() {
							if !cm.Busy {
								cm.Open = false
								m.bumpOverlayVisibility()
							}
						})

						uikit.RenderPrimaryAction(p, "cws-new-commit", uikit.IconCheck, i18n.T("t_codews_btn_create_ws"), func() {
							if !cm.Busy {
								m.CommitCreateWorkspaceModal()
							}
						})

					})
				})
			})
		})
	})
}

func (m *Module) renderWorkspaceRenameFolderModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.codeWS.RenameModal.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			rm := &m.codeWS.RenameModal

			mask := uikit.NewDialogMaskLock("cws-ren", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					rm.Open = false
					m.bumpOverlayVisibility()
				}),
			})
			back := ui.Box().Key("cws-ren-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(39), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 39)

			ui.Column().Key("cws-ren-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(40), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-ren-panel").Selectable().Style(s.Width(m.coreModalWidth(420, 30)), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_codews_rename_modal_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)

				panel.Children(func() {

					ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(uikit.IconEdit).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))

						ui.Text(i18n.T("t_codews_rename_modal_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "cws-ren-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							rm.Open = false
							m.bumpOverlayVisibility()
						})

					})

					ui.Column().Style(s.Padding(14, 16), s.Gap(9)).Children(func() {

						ui.Text(rm.Path).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
						uikit.RenderFieldLabel(p, i18n.T("t_codews_rename_alias_label"), i18n.T("t_codews_rename_alias_hint"))
						uikit.RenderStyledInput(p, "cws-ren-inp", &rm.Alias, codews.DefaultFolderDisplayName(rm.Path), i18n.T("t_codews_rename_alias_label"), false)
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Row().Unselectable().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
						uikit.RenderPillButton(p, "cws-ren-reset", uikit.IconRefresh, i18n.T("t_codews_rename_reset_default"), false, func() {
							rm.Alias = codews.DefaultFolderDisplayName(rm.Path)
							m.modalRev.Bump()
						})

						ui.Spacer()
						uikit.RenderPillButton(p, "cws-ren-cancel", nil, i18n.T("t_common_cancel"), false, func() {
							rm.Open = false
							m.bumpOverlayVisibility()
						})

						uikit.RenderPrimaryAction(p, "cws-ren-save", uikit.IconCheck, i18n.T("t_common_save"), func() {
							m.CommitRenameWorkspaceFolderModal()
						})

					})
				})
			})
		})
	})
}
