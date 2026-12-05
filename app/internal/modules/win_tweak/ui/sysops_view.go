package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/win_tweak"
	"github.com/egoist/mygo/ui"
)

func renderCheckbox(c *ui.Context, p uikit.Palette, key string, checked bool, label string) bool {
	box := ui.ButtonBase(c.Key(key)).Size(16, 16).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).Label(label)
	if checked {
		box.Background(p.Accent).Border(1, p.Accent)
	} else if box.Hovered() {
		box.Background(p.Card).Border(1.5, p.Accent)
	} else {
		box.Background(p.Card).Border(1.5, p.BorderStrong)
	}
	box.Children(func() {
		if checked {
			ui.Icon(c, uikit.IconCheck).Size(10, 10).TextColor(ui.Hex("#FFFFFF"))
		}
	})
	return box.Clicked()
}

// --- 1. Windows 调优 -> Defender 开发者排除加速子页签 ---

func (m *Module) renderWinTweakDefenderTab(c *ui.Context, p uikit.Palette) {
	m.ensureDefenderExclusionsLoaded()
	st := m.ensureSysOpsUI()
	selectedAdd := m.selectedDefenderAddPaths()

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(11).Padding(0, 2, 16, 0).Children(func() {
			// 头部说明与核心操作栏
			ui.Row(c).FillWidth().Padding(11, 15).Gap(10).Radius(11).AlignItems(ui.Center).Wrap().
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Icon(c, uikit.IconShield).Size(18, 18).TextColor(p.Success).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
						ui.Text(c, i18n.T("t_sysops_def_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
						if st.DefenderLoading || st.DefenderBusy {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_busy"))
						}
					})
					ui.Text(c, i18n.T("t_sysops_def_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				})
				ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
					if st.DefenderLastSnapPath != "" {
						if uikit.RenderPillButton(c, p, "def-rollback", uikit.IconHistory, i18n.T("t_sysops_def_btn_rollback"), st.DefenderBusy) {
							m.RequestRollbackDefenderExclusions()
						}
					}
					if uikit.RenderPillButton(c, p, "def-refresh", uikit.IconRefresh, i18n.T("t_sysops_def_btn_refresh"), st.DefenderLoading) {
						m.RefreshDefenderExclusionsAsync(true)
					}
					if uikit.RenderPrimaryAction(c, p, "def-apply-checked", uikit.IconCheck, i18n.Tf("t_sysops_def_btn_apply_checked", i18n.Args{"count": len(selectedAdd)})) {
						m.RequestApplyCheckedDefenderExclusions()
					}
				})
			})

			if st.DefenderState.NeedsAdmin {
				ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Radius(8).
					Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
					ui.Text(c, i18n.T("t_sysops_def_needs_admin_banner")).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
				})
			}

			// 卡片 1：推荐开发者排除目录（勾选 + 自定义添加）
			ui.Column(c).FillWidth().Padding(12, 15).Gap(8).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
					ui.Icon(c, uikit.IconSparkle).Size(14, 14).TextColor(p.Accent).Shrink(0)
					ui.Text(c, i18n.T("t_sysops_def_rec_title")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
				})
				ui.Text(c, i18n.T("t_sysops_def_rec_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)

				// 手动输入/选择自定义目录行
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					box := ui.Row(c).Grow(1).MinWidth(220).Height(30).Padding(0, 9).Radius(7).
						Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
					box.Children(func() {
						ui.TextInputBase(c.Key("def-custom-in"), &st.DefenderCustomDraft).
							Grow(1).MinWidth(0).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
							Placeholder(i18n.T("t_sysops_def_custom_ph")).Label(i18n.T("t_sysops_def_custom_ph"))
					})
					if uikit.RenderPillButton(c, p, "def-pick-dir", uikit.IconFolder, i18n.T("t_sysops_def_btn_pick_dir"), false) {
						m.PickDefenderCustomDir()
					}
					if uikit.RenderPillButton(c, p, "def-add-custom", uikit.IconPlus, i18n.T("t_sysops_def_btn_add_custom"), false) {
						m.AddCustomDefenderCandidate()
					}
				})

				for idx, rec := range st.DefenderRecs {
					item := rec
					rk := fmt.Sprintf("defrec-%d", idx)
					checked := st.DefenderChecked[item.Path]
					ui.Row(c.Key(rk)).FillWidth().Padding(8, 11).Gap(9).Radius(8).AlignItems(ui.Center).
						Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						if !item.AlreadyExcluded {
							if renderCheckbox(c, p, rk+"-chk", checked, item.Path) {
								st.DefenderChecked[item.Path] = !checked
							}
						} else {
							ui.Icon(c, uikit.IconCheck).Size(15, 15).TextColor(p.Success).Shrink(0)
						}
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
								ui.Text(c, item.Path).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(600)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
								if item.AlreadyExcluded {
									uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_sysops_def_badge_excluded"))
								} else if !item.Exists {
									uikit.RenderTinyTag(c, p, p.Card, p.TextMuted, i18n.T("t_sysops_def_badge_missing"))
								}
							})
							ui.Text(c, i18n.T(item.ReasonKey)).FontSize(p.FS(11)).TextColor(p.TextSecondary)
						})
					})
				}
			})

			// 卡片 2：当前已生效 Defender 排除目录列表（支持单项确认移除）
			ui.Column(c).FillWidth().Padding(12, 15).Gap(8).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
					ui.Icon(c, uikit.IconList).Size(14, 14).TextColor(p.Cyan).Shrink(0)
					ui.Text(c, i18n.Tf("t_sysops_def_current_title", i18n.Args{"count": len(st.DefenderState.Exclusions)})).
						FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
				})
				if len(st.DefenderState.Exclusions) == 0 {
					ui.Text(c, i18n.T("t_sysops_def_current_empty")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
				} else {
					for idx, exPath := range st.DefenderState.Exclusions {
						ep := exPath
						rk := fmt.Sprintf("defcur-%d", idx)
						ui.Row(c.Key(rk)).FillWidth().Padding(7, 10).Gap(8).Radius(8).AlignItems(ui.Center).
							Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
							ui.Text(c, ep).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
							uikit.RenderCopyPillButton(c, p, rk+"-cp", i18n.T("t_env_btn_copy"), ep, ep, m.copyText)
							if uikit.RenderDangerAction(c, p, rk+"-rm", uikit.IconTrash, i18n.T("t_sysops_def_btn_remove")) {
								m.RequestRemoveDefenderExclusion(ep)
							}
						})
					}
				}
			})
		})
	})
}

// --- 2. Windows 调优 -> 开机启动项治理子页签 ---

func (m *Module) renderWinTweakStartupTab(c *ui.Context, p uikit.Palette, q string) {
	m.ensureStartupItemsLoaded()
	st := m.ensureSysOpsUI()
	lq := strings.ToLower(strings.TrimSpace(q))

	userCnt, machineCnt := 0, 0
	for _, it := range st.StartupItems {
		if it.Scope == wintweak.StartupScopeMachine {
			machineCnt++
		} else {
			userCnt++
		}
	}

	var filtered []wintweak.StartupItem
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
	}

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(10).Padding(0, 2, 16, 0).Children(func() {
			// 头部控制条与作用域筛选
			ui.Column(c).FillWidth().Padding(11, 15).Gap(8).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
					ui.Icon(c, uikit.IconPlay).Size(16, 16).TextColor(p.Accent).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(200).Gap(2).Children(func() {
						ui.Text(c, i18n.T("t_sysops_start_title")).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
						ui.Text(c, i18n.T("t_sysops_start_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
					})
					ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
						if st.StartupLastSnapPath != "" {
							if uikit.RenderPillButton(c, p, "st-undo", uikit.IconHistory, i18n.T("t_sysops_start_btn_undo"), st.StartupBusyID != "") {
								m.UndoLastStartupToggleAsync()
							}
						}
						if uikit.RenderPillButton(c, p, "st-refresh", uikit.IconRefresh, i18n.T("t_sysops_start_btn_refresh"), st.StartupLoading) {
							m.RefreshStartupItemsAsync(true)
						}
					})
				})

				ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
					filters := []struct{ id, label string }{
						{"all", i18n.Tf("t_sysops_start_filter_all", i18n.Args{"count": len(st.StartupItems)})},
						{"user", i18n.Tf("t_sysops_start_filter_user", i18n.Args{"count": userCnt})},
						{"machine", i18n.Tf("t_sysops_start_filter_machine", i18n.Args{"count": machineCnt})},
					}
					for _, flt := range filters {
						if uikit.RenderToggleChip(c, p, "stf-"+flt.id, flt.label, st.StartupScopeFilter == flt.id) {
							st.StartupScopeFilter = flt.id
						}
					}
				})
			})

			if st.StartupErr != "" {
				ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Radius(8).
					Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
					ui.Text(c, st.StartupErr).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
				})
			}

			if len(filtered) == 0 {
				ui.Column(c).Center().Padding(32).Gap(6).Children(func() {
					ui.Text(c, i18n.T("t_sysops_start_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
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

				ui.Row(c.Key(rk)).FillWidth().Padding(9, 13).Gap(10).Radius(10).AlignItems(ui.Center).Wrap().
					Background(p.Card).Border(1, p.Border).Children(func() {
					ui.Column(c).Grow(1).MinWidth(240).Gap(3).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
							ui.Text(c, item.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
							uikit.RenderBadge(c, p, statusBg, statusFg, statusLbl)
							uikit.RenderTinyTag(c, p, scopeBg, scopeFg, scopeLbl)
							uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, srcLbl)
						})
						ui.Text(c, item.Command).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
						ui.Text(c, item.Location).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
					})

					ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
						if busy {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_wintweak_ui_btn_applying"))
						} else if item.Enabled {
							if uikit.RenderDangerAction(c, p, rk+"-dis", uikit.IconStop, i18n.T("t_sysops_start_btn_disable")) {
								m.RequestToggleStartupItem(item, false)
							}
						} else {
							if uikit.RenderPrimaryAction(c, p, rk+"-en", uikit.IconPlay, i18n.T("t_sysops_start_btn_enable")) {
								m.RequestToggleStartupItem(item, true)
							}
						}
					})
				})
			}
		})
	})
}
