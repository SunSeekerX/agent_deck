package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/win_tweak"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderCheckbox(p uikit.Palette, key string, checked bool, label string, onClick func()) {
	attrs := []s.Attr{
		uikit.SizeAttr(16, 16),
		s.Radius(4),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
	}
	if checked {
		attrs = append(attrs, s.Background(p.Accent), s.BorderWidth(1), s.BorderColor(p.Accent))
	} else {
		attrs = append(attrs, s.Background(p.Card), s.BorderWidth(1.5), s.BorderColor(p.BorderStrong), s.Hover(s.BorderColor(p.Accent)))
	}
	box := ui.ButtonBase().Key(key).Style(attrs...).Label(label)
	box.Children(func() {
		if checked {
			ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(10, 10), s.TextColor(s.Hex("#FFFFFF")))
		}
	})
	if onClick != nil {
		box.OnClick(uikit.Action(onClick))
	}
}

type wtDefenderKey struct {
	rev        uint64
	loading    bool
	busy       bool
	needsAdmin bool
	snapPath   string
	recCount   int
	exCount    int
	checkedSig uint64
	locale     string
}

type wtStartupKey struct {
	rev         uint64
	query       string
	loading     bool
	busyID      string
	batchBusy   bool
	scopeFilter string
	itemCount   int
	selSig      uint64
	errMsg      string
	snapPath    string
	locale      string
}

// --- 1. Windows 调优 -> Defender 开发者排除加速子页签 ---

func (m *Module) renderWinTweakDefenderTab(p uikit.Palette) {
	st := m.ensureSysOpsUI()
	if !st.DefenderLoaded && !st.DefenderLoading {
		ui.Current().After(0, m.ensureDefenderExclusionsLoaded)
	}
	defKey := func() wtDefenderKey {
		m.defenderRev.Track()
		return wtDefenderKey{
			rev:        m.defenderRev.Peek(),
			loading:    st.DefenderLoading,
			busy:       st.DefenderBusy,
			needsAdmin: st.DefenderState.NeedsAdmin,
			snapPath:   st.DefenderLastSnapPath,
			recCount:   len(st.DefenderRecs),
			exCount:    len(st.DefenderState.Exclusions),
			checkedSig: wtBoolMapSig(st.DefenderChecked),
			locale:     i18n.Active(),
		}
	}

	ui.ScrollView().Key("wt-scroll-defender").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(11), s.Padding(0, 2, 16, 0)).Children(func() {
			// 头部说明与核心操作栏 + NeedsAdmin 提示
			ui.DynamicOn(defKey, func(_ wtDefenderKey) {
				selectedAdd := m.selectedDefenderAddPaths()
				ui.Row().Style(s.Width(s.Fill), s.Padding(11, 15), s.Gap(10), s.Radius(11), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(18, 18), s.TextColor(p.Success), s.NoShrink(true))
					ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
							ui.Text(i18n.T("t_sysops_def_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							if st.DefenderLoading || st.DefenderBusy {
								uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_busy"))
							}
						})
						ui.Text(i18n.T("t_sysops_def_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					})
					ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
						if st.DefenderLastSnapPath != "" {
							uikit.RenderPillButton(p, "def-rollback", uikit.IconHistory, i18n.T("t_sysops_def_btn_rollback"), st.DefenderBusy, func() {
								m.RequestRollbackDefenderExclusions()
							})
						}
						uikit.RenderPillButton(p, "def-refresh", uikit.IconRefresh, i18n.T("t_sysops_def_btn_refresh"), st.DefenderLoading, func() {
							m.RefreshDefenderExclusionsAsync(true)
						})
						uikit.RenderPrimaryAction(p, "def-apply-checked", uikit.IconCheck, i18n.Tf("t_sysops_def_btn_apply_checked", i18n.Args{"count": len(selectedAdd)}), func() {
							m.RequestApplyCheckedDefenderExclusions()
						})
					})
				})

				if st.DefenderState.NeedsAdmin {
					ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(8), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
						ui.Text(i18n.T("t_sysops_def_needs_admin_banner")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
					})
				}
			})

			// 卡片 1：推荐开发者排除目录（自定义输入框持久挂载，不随勾选/刷新失焦）
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 15), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
					ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(i18n.T("t_sysops_def_rec_title")).Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
				})
				ui.Text(i18n.T("t_sysops_def_rec_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))

				// 手动输入/选择自定义目录行（位于 DynamicOn 外部以持久保持焦点）
				draftSig := uikit.BindString(&st.DefenderCustomDraft)
				ui.Watch(func() string {
					m.defenderRev.Track()
					return st.DefenderCustomDraft
				}, func(want, _ string) {
					if draftSig.Peek() != want {
						draftSig.Set(want)
					}
				})
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
					box := ui.Row().Style(s.Grow(1), s.MinWidth(220), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
					box.Children(func() {
						ui.TextInputBase(draftSig).
							Placeholder(i18n.T("t_sysops_def_custom_ph")).Key("def-custom-in").
							Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
							Label(i18n.T("t_sysops_def_custom_ph"))
					})
					uikit.RenderPillButton(p, "def-pick-dir", uikit.IconFolder, i18n.T("t_sysops_def_btn_pick_dir"), false, func() {
						m.PickDefenderCustomDir()
					})
					uikit.RenderPillButton(p, "def-add-custom", uikit.IconPlus, i18n.T("t_sysops_def_btn_add_custom"), false, func() {
						m.AddCustomDefenderCandidate()
					})
				})

				ui.DynamicOn(defKey, func(_ wtDefenderKey) {
					for idx, rec := range st.DefenderRecs {
						item := rec
						rk := fmt.Sprintf("defrec-%d", idx)
						checked := st.DefenderChecked[item.Path]

						ui.Row().Key(rk).Style(s.Width(s.Fill), s.Padding(8, 11), s.Gap(9), s.Radius(8), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
							if !item.AlreadyExcluded {
								renderCheckbox(p, rk+"-chk", checked, item.Path, func() {
									st.DefenderChecked[item.Path] = !checked
									m.defenderRev.Bump()
								})
							} else {
								ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Success), s.NoShrink(true))
							}
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
									ui.Text(item.Path).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(600))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
									if item.AlreadyExcluded {
										uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_sysops_def_badge_excluded"))
									} else if !item.Exists {
										uikit.RenderTinyTag(p, p.Card, p.TextMuted, i18n.T("t_sysops_def_badge_missing"))
									}
								})
								ui.Text(i18n.T(item.ReasonKey)).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
							})
						})
					}
				})
			})

			// 卡片 2：当前已生效 Defender 排除目录列表
			ui.DynamicOn(defKey, func(_ wtDefenderKey) {
				ui.Column().Style(s.Width(s.Fill), s.Padding(12, 15), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
						ui.Icon(uikit.IconList).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Cyan), s.NoShrink(true))
						ui.Text(i18n.Tf("t_sysops_def_current_title", i18n.Args{"count": len(st.DefenderState.Exclusions)})).
							Style(s.FontSize(p.FS(13)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
					})

					if len(st.DefenderState.Exclusions) == 0 {
						ui.Text(i18n.T("t_sysops_def_current_empty")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted))
					} else {
						for idx, exPath := range st.DefenderState.Exclusions {
							ep := exPath
							rk := fmt.Sprintf("defcur-%d", idx)
							ui.Row().Key(rk).Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(8), s.Align(s.Center), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
								ui.Text(ep).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
								uikit.RenderCopyPillButton(p, rk+"-cp", i18n.T("t_env_btn_copy"), ep, ep, m.copyText)
								uikit.RenderDangerAction(p, rk+"-rm", uikit.IconTrash, i18n.T("t_sysops_def_btn_remove"), func() {
									m.RequestRemoveDefenderExclusion(ep)
								})
							})
						}
					}
				})
			})
		})
	})
}

// --- 2. Windows 调优 -> 开机启动项治理子页签 ---

func (m *Module) renderWinTweakStartupTab(p uikit.Palette) {
	st := m.ensureSysOpsUI()
	if !st.StartupLoaded && !st.StartupLoading {
		ui.Current().After(0, m.ensureStartupItemsLoaded)
	}

	ui.ScrollView().Key("wt-scroll-startup").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(10), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.DynamicOn(func() wtStartupKey {
				m.startupRev.Track()
				uikit.TrackQuery()
				return wtStartupKey{
					rev:         m.startupRev.Peek(),
					query:       m.currentWinTweakQuery(),
					loading:     st.StartupLoading,
					busyID:      st.StartupBusyID,
					batchBusy:   st.StartupBatchBusy,
					scopeFilter: st.StartupScopeFilter,
					itemCount:   len(st.StartupItems),
					selSig:      wtSelectionSig(&st.SelectedStartups),
					errMsg:      st.StartupErr,
					snapPath:    st.StartupLastSnapPath,
					locale:      i18n.Active(),
				}
			}, func(k wtStartupKey) {
				lq := strings.ToLower(k.query)
				userCnt, machineCnt := 0, 0
				for _, it := range st.StartupItems {
					if it.Scope == wintweak.StartupScopeMachine {
						machineCnt++
					} else {
						userCnt++
					}
				}

				var filtered []wintweak.StartupItem
				var visibleIDs []string
				for _, it := range st.StartupItems {
					if st.StartupScopeFilter == "user" && it.Scope != wintweak.StartupScopeUser {
						continue
					}
					if st.StartupScopeFilter == "machine" && it.Scope != wintweak.StartupScopeMachine {
						continue
					}
					if lq != "" {
						hay := strings.ToLower(it.Name + " " + it.Command + " " + it.Location)
						if !strings.Contains(hay, lq) {
							continue
						}
					}
					filtered = append(filtered, it)
					visibleIDs = append(visibleIDs, it.ID)
				}

				// 头部控制条与作用域筛选
				ui.Column().Style(s.Width(s.Fill), s.Padding(11, 15), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
						ui.Icon(uikit.IconPlay).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(2)).Children(func() {
							ui.Text(i18n.T("t_sysops_start_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
							ui.Text(i18n.T("t_sysops_start_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
						})
						ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center), s.Wrap(true)).Children(func() {
							if st.StartupLastSnapPath != "" {
								uikit.RenderPillButton(p, "st-undo", uikit.IconHistory, i18n.T("t_sysops_start_btn_undo"), st.StartupBusyID != "", func() {
									m.UndoLastStartupToggleAsync()
								})
							}
							uikit.RenderPillButton(p, "st-refresh", uikit.IconRefresh, i18n.T("t_sysops_start_btn_refresh"), st.StartupLoading, func() {
								m.RefreshStartupItemsAsync(true)
							})
						})
					})

					ui.Row().Style(s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
						filters := []struct{ id, label string }{
							{"all", i18n.Tf("t_sysops_start_filter_all", i18n.Args{"count": len(st.StartupItems)})},
							{"user", i18n.Tf("t_sysops_start_filter_user", i18n.Args{"count": userCnt})},
							{"machine", i18n.Tf("t_sysops_start_filter_machine", i18n.Args{"count": machineCnt})},
						}
						for _, flt := range filters {
							fid := flt.id
							uikit.RenderToggleChip(p, "stf-"+fid, flt.label, st.StartupScopeFilter == fid, func() {
								st.StartupScopeFilter = fid
								m.startupRev.Bump()
							})
						}
						ui.Spacer()
						uikit.RenderSelectAllChip(p, "st-sel-all", &st.SelectedStartups, visibleIDs)
					})
				})

				if st.SelectedStartups.Count() > 0 {
					enCnt, disCnt := 0, 0
					for _, it := range st.StartupItems {
						if !st.SelectedStartups.Has(it.ID) {
							continue
						}
						if it.Enabled {
							enCnt++
						} else {
							disCnt++
						}
					}
					uikit.RenderSelectionBar(p, "st-selbar", &st.SelectedStartups, visibleIDs, func() {
						if enCnt > 0 {
							uikit.RenderDangerAction(p, "st-batch-dis", uikit.IconStop, i18n.Tf("t_sysops_start_btn_batch_disable_n", i18n.Args{"count": enCnt}), func() {
								if !st.StartupBatchBusy {
									m.RequestToggleSelectedStartupItems(false)
								}
							})
						}
						if disCnt > 0 {
							uikit.RenderPrimaryAction(p, "st-batch-en", uikit.IconPlay, i18n.Tf("t_sysops_start_btn_batch_enable_n", i18n.Args{"count": disCnt}), func() {
								if !st.StartupBatchBusy {
									m.RequestToggleSelectedStartupItems(true)
								}
							})
						}
					})
				}

				if st.StartupErr != "" {
					ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Gap(8), s.Radius(8), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.35)), s.Align(s.Center)).Children(func() {
						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Warning), s.NoShrink(true))
						ui.Text(st.StartupErr).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
					})
				}

				if len(filtered) == 0 {
					ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(6)).Children(func() {
						ui.Text(i18n.T("t_sysops_start_empty")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
					})
					return
				}

				for idx, it := range filtered {
					item := it
					rk := fmt.Sprintf("stitem-%d-%s", idx, item.ID)
					busy := st.StartupBusyID == item.ID
					scopeBg, scopeFg, scopeLbl := p.AccentSoft, p.Accent, i18n.T("t_sysops_start_scope_user")
					if item.Scope == wintweak.StartupScopeMachine {
						scopeBg, scopeFg, scopeLbl = p.WarningSoft, p.Warning, i18n.T("t_sysops_start_scope_machine")
					}
					srcLbl := i18n.T("t_sysops_start_src_reg")
					if item.Source == wintweak.StartupSourceStartupFolder {
						srcLbl = i18n.T("t_sysops_start_src_folder")
					}
					statusBg, statusFg, statusLbl := p.SuccessSoft, p.Success, i18n.T("t_sysops_start_status_enabled")
					if !item.Enabled {
						statusBg, statusFg, statusLbl = p.SurfaceSub, p.TextMuted, i18n.T("t_sysops_start_status_disabled")
					}

					checked := st.SelectedStartups.Has(item.ID)
					rowBorder := p.Border
					if checked {
						rowBorder = p.AccentBorder
					}

					ui.Row().Key(rk).Style(s.Width(s.Fill), s.Padding(9, 13), s.Gap(10), s.Radius(10), s.Align(s.Center), s.Wrap(true), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(rowBorder)).Children(func() {
						uikit.RenderCheckbox(p, rk+"-chk", checked, st.StartupBatchBusy, item.Name, func() {
							st.SelectedStartups.Toggle(item.ID)
							m.startupRev.Bump()
						})

						ui.Column().Style(s.Grow(1), s.MinWidth(240), s.Gap(3)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
								ui.Text(item.Name).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text))
								uikit.RenderBadge(p, statusBg, statusFg, statusLbl)
								uikit.RenderTinyTag(p, scopeBg, scopeFg, scopeLbl)
								uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, srcLbl)
							})
							ui.Text(item.Command).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
							ui.Text(item.Location).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
						})

						ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center)).Children(func() {
							if busy {
								uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_btn_applying"))
							} else if item.Enabled {
								uikit.RenderDangerAction(p, rk+"-dis", uikit.IconStop, i18n.T("t_sysops_start_btn_disable"), func() {
									m.RequestToggleStartupItem(item, false)
								})
							} else {
								uikit.RenderPrimaryAction(p, rk+"-en", uikit.IconPlay, i18n.T("t_sysops_start_btn_enable"), func() {
									m.RequestToggleStartupItem(item, true)
								})
							}
						})
					})
				}
			})
		})
	})
}
