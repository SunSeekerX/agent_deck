package ui

import (
	"fmt"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
	"github.com/egoist/mygo/ui"
)

// 页签 4：Windows 环境变量全量配置、可视化 PATH 排序清理、命令遮蔽诊断与热刷新工作台
func (m *Module) renderEnvVarsAndPathTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport) {
	if rep == nil {
		ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
			ui.Text(c, i18n.T("t_env_path_empty")).FontSize(p.FS(12.5)).TextColor(p.TextMuted)
		})
		return
	}

	isWin := curEnv.Kind == envscan.KindWindows
	winEnv := rep.WinEnv

	conflictCnt := 0
	for _, sh := range rep.Shadows {
		if sh.HasConflict {
			conflictCnt++
		}
	}

	ui.Column(c).Grow(1).MinHeight(0).Gap(9).Children(func() {
		// 顶部子视图切换条 + 新增/导出操作
		ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Shrink(0).Children(func() {
			subTabs := []struct {
				idx   int
				icon  *ui.SVG
				label string
			}{
				{0, uikit.IconLayers, i18n.Tf("t_env_vars_sub_path", i18n.Args{"count": len(winEnv.PathItems)})},
				{1, uikit.IconSliders, i18n.Tf("t_env_vars_sub_vars", i18n.Args{"count": len(winEnv.Vars)})},
				{2, uikit.IconAlert, i18n.Tf("t_env_vars_sub_shadows", i18n.Args{"count": conflictCnt})},
				{3, uikit.IconHistory, i18n.Tf("t_env_vars_sub_snapshots", i18n.Args{"count": len(m.ws.Snapshots)})},
			}
			for _, st := range subTabs {
				if uikit.RenderToggleChip(c, p, fmt.Sprintf("evsub-%d", st.idx), st.label, m.ws.VarSubTab == st.idx) {
					m.ws.VarSubTab = st.idx
				}
			}
			ui.Spacer(c)
			if isWin {
				if uikit.RenderPillButton(c, p, "ev-new-var", uikit.IconPlus, i18n.T("t_env_vars_btn_add_var"), true) {
					m.OpenNewEnvVarModal(envmgr.ScopeUser)
				}
				if uikit.RenderPillButton(c, p, "ev-export-json", uikit.IconCopy, i18n.T("t_env_vars_btn_export_json"), false) {
					m.copyToClipboard(i18n.T("t_env_vars_copy_export_title"), envmgr.ExportWinEnvAsJSON(winEnv))
				}
			}
		})

		switch m.ws.VarSubTab {
		case 0:
			m.renderEnvPathEditorSubTab(c, p, curEnv, winEnv)
		case 1:
			m.renderEnvVarsListSubTab(c, p, curEnv, winEnv)
		case 2:
			m.renderEnvShadowsSubTab(c, p, curEnv, rep.Shadows)
		default:
			m.renderEnvSnapshotsSubTab(c, p)
		}
	})
}

func (m *Module) renderEnvPathEditorSubTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, winEnv envmgr.WinEnvState) {
	isWin := curEnv.Kind == envscan.KindWindows
	q := m.moduleQuery()

	userInv, userDup, machInv, machDup := 0, 0, 0, 0
	for _, it := range winEnv.PathItems {
		if it.Scope == envmgr.ScopeUser {
			if !it.Exists {
				userInv++
			}
			if it.Duplicate {
				userDup++
			}
		} else {
			if !it.Exists {
				machInv++
			}
			if it.Duplicate {
				machDup++
			}
		}
	}

	filtered := make([]envmgr.PathItem, 0, len(winEnv.PathItems))
	for _, it := range winEnv.PathItems {
		switch m.ws.PathScopeFilter {
		case "user":
			if it.Scope != envmgr.ScopeUser {
				continue
			}
		case "machine":
			if it.Scope != envmgr.ScopeMachine {
				continue
			}
		case "issues":
			if it.Exists && !it.Duplicate {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(it.Raw + " " + it.Expanded + " " + it.RuntimeHint + " " + string(it.Scope))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, it)
	}

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(10).Padding(0, 2, 16, 0).Children(func() {
			// 健康汇总与一键清理条
			ui.Column(c).Padding(11, 14).Gap(8).Radius(11).
				Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_env_vars_user_path_len", i18n.Args{"len": winEnv.UserPathLen}))
					uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_env_vars_machine_path_len", i18n.Args{"len": winEnv.MachinePathLen}))
					if winEnv.InvalidPathCnt > 0 {
						uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.Tf("t_env_vars_invalid_cnt", i18n.Args{"count": winEnv.InvalidPathCnt}))
					}
					if winEnv.DupPathCnt > 0 {
						uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_env_vars_dup_cnt", i18n.Args{"count": winEnv.DupPathCnt}))
					}
					if winEnv.UserPathLen > 1800 {
						uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_env_vars_path_len_warn"))
					}
					ui.Spacer(c)
					if isWin && (userInv > 0 || userDup > 0) {
						if uikit.RenderPrimaryAction(c, p, "ev-clean-user", uikit.IconSparkle, i18n.Tf("t_env_vars_btn_clean_user", i18n.Args{"count": userInv + userDup})) {
							m.RequestCleanupPath(envmgr.ScopeUser)
						}
					}
					if isWin && (machInv > 0 || machDup > 0) {
						if uikit.RenderPillButton(c, p, "ev-clean-mach", uikit.IconShield, i18n.Tf("t_env_vars_btn_clean_machine", i18n.Args{"count": machInv + machDup}), false) {
							m.RequestCleanupPath(envmgr.ScopeMachine)
						}
					}
				})

				// 新增 PATH 条目输入栏
				if isWin {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						if uikit.RenderToggleChip(c, p, "evadd-u", i18n.T("t_env_vars_scope_user"), m.ws.NewPathScope == envmgr.ScopeUser) {
							m.ws.NewPathScope = envmgr.ScopeUser
						}
						if uikit.RenderToggleChip(c, p, "evadd-m", i18n.T("t_env_vars_scope_machine"), m.ws.NewPathScope == envmgr.ScopeMachine) {
							m.ws.NewPathScope = envmgr.ScopeMachine
						}
						box := ui.Row(c).Grow(1).MinWidth(220).Height(30).Padding(0, 9).Radius(7).
							Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Direction(ui.LeftToRight)
						box.Children(func() {
							ui.TextInputBase(c.Key("ev-new-path-input"), &m.ws.NewPathDraft).
								Grow(1).MinWidth(0).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).
								Placeholder(i18n.T("t_env_vars_add_path_placeholder")).Label(i18n.T("t_env_vars_add_path_aria"))
						})
						if uikit.RenderPillButton(c, p, "ev-add-path-btn", uikit.IconPlus, i18n.T("t_env_vars_btn_append_path"), true) {
							m.AddPathEntryAsync(m.ws.NewPathScope, m.ws.NewPathDraft)
						}
					})
				}

				// 筛选栏
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					chips := []struct{ id, lbl string }{
						{"all", i18n.Tf("t_env_vars_filter_all", i18n.Args{"count": len(winEnv.PathItems)})},
						{"user", i18n.T("t_env_vars_scope_user")},
						{"machine", i18n.T("t_env_vars_scope_machine")},
						{"issues", i18n.Tf("t_env_vars_filter_issues", i18n.Args{"count": winEnv.InvalidPathCnt + winEnv.DupPathCnt})},
					}
					for _, ch := range chips {
						if uikit.RenderToggleChip(c, p, "evpf-"+ch.id, ch.lbl, m.ws.PathScopeFilter == ch.id) {
							m.ws.PathScopeFilter = ch.id
						}
					}
					ui.Spacer(c)
					ui.Text(c, i18n.T("t_env_vars_path_order_hint")).FontSize(p.FS(10.5)).TextColor(p.TextMuted)
				})

				// 多选批量删除控制条
				if isWin && len(filtered) > 0 {
					issueInFiltered := 0
					for _, it := range filtered {
						if !it.Exists || it.Duplicate {
							issueInFiltered++
						}
					}
					selectedCount := len(m.SelectedPathItems(winEnv))
					ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						if uikit.RenderPillButton(c, p, "ev-path-sel-all", uikit.IconCheck, i18n.T("t_env_gpkg_btn_select_all"), false) {
							m.SelectPathItems(filtered, false)
						}
						if issueInFiltered > 0 {
							if uikit.RenderPillButton(c, p, "ev-path-sel-issues", uikit.IconAlert, i18n.Tf("t_env_vars_btn_select_issues", i18n.Args{"count": issueInFiltered}), false) {
								m.SelectPathItems(filtered, true)
							}
						}
						if selectedCount > 0 {
							if uikit.RenderPillButton(c, p, "ev-path-sel-clr", uikit.IconClose, i18n.T("t_env_gpkg_btn_clear_sel"), false) {
								m.ClearPathSelection()
							}
						}
						ui.Spacer(c)
						if selectedCount > 0 {
							if uikit.RenderDangerAction(c, p, "ev-path-del-sel", uikit.IconTrash, i18n.Tf("t_env_vars_btn_remove_selected_path", i18n.Args{"count": selectedCount})) {
								m.RequestDeleteSelectedPathItems()
							}
						}
					})
				}
			})

			// PATH 逐条列表（用全量 PathItems 计算稳定身份键，确保筛选/刷新后勾选绝不漂移）
			idMap := buildPathIdentityLookup(winEnv.PathItems)
			ui.Column(c).Gap(5).Children(func() {
				if len(filtered) == 0 {
					ui.Text(c, i18n.T("t_env_vars_no_matching_path")).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(12)
				}
				for idx, it := range filtered {
					selKey := idMap[pathSlotKey(it.Scope, it.Index)].Key
					if selKey == "" {
						selKey = envmgr.PathItemIdentityKey(it.Scope, it.Raw, 0, 1)
					}
					m.renderPathItemRow(c, p, isWin, it, selKey, idx)
				}
			})

			// 外部已打开终端刷新命令卡片
			if isWin && winEnv.PowerShellSync != "" {
				ui.Column(c).Padding(11, 14).Gap(7).Radius(11).
					Background(p.Card).Border(1, p.Border).Shadow(0, 1, 3, 0, p.ShadowCard).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
						ui.Icon(c, uikit.IconTerminal).Size(14, 14).TextColor(p.Cyan).Shrink(0)
						ui.Text(c, i18n.T("t_env_vars_sync_shell_title")).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderPillButton(c, p, "ev-test-term", uikit.IconTerminal, i18n.T("t_env_vars_btn_open_fresh_term"), false) {
							m.runInstallCommandInTerminal(i18n.T("t_env_vars_fresh_term_title"), "echo PATH synced; where.exe node java python go", curEnv, false)
						}
					})
					ui.Text(c, i18n.T("t_env_vars_sync_shell_desc")).FontSize(p.FS(11)).TextColor(p.TextSecondary)
					m.renderScriptCopyRow(c, p, "ps-env-sync", i18n.T("t_env_vars_ps_sync_label"), winEnv.PowerShellSync)
				})
			}
		})
	})
}

func (m *Module) renderPathItemRow(c *ui.Context, p uikit.Palette, isWin bool, it envmgr.PathItem, selKey string, renderIdx int) {
	rk := fmt.Sprintf("pitem-%s-%d-%d", it.Scope, it.Index, renderIdx)
	checked := isWin && m.ws.PathSelected[selKey]
	bg := p.Card
	borderCol := p.Border
	if checked {
		bg = p.AccentSoft.Alpha(0.26)
		borderCol = p.AccentBorder
	} else if !it.Exists {
		bg = p.DangerSoft.Alpha(0.28)
		borderCol = p.Danger.Alpha(0.32)
	} else if it.Duplicate {
		bg = p.WarningSoft.Alpha(0.28)
		borderCol = p.Warning.Alpha(0.32)
	}

	ui.Row(c.Key(rk)).FillWidth().Padding(7, 10).Gap(8).Radius(8).
		Background(bg).Border(1, borderCol).AlignItems(ui.Center).Children(func() {
		if isWin {
			cb := ui.ButtonBase(c.Key(rk+"-cb")).Size(18, 18).Radius(5).Center().Cursor(ui.CursorPointer).Label(it.Raw).Shrink(0)
			if checked {
				cb.Background(p.Accent).Border(1, p.Accent)
			} else {
				cb.Background(p.Card).Border(1, p.BorderStrong)
			}
			cb.Children(func() {
				if checked {
					ui.Icon(c, uikit.IconCheck).Size(11, 11).TextColor(p.AccentText)
				}
			})
			if cb.Clicked() {
				if m.ws.PathSelected == nil {
					m.ws.PathSelected = map[string]bool{}
				}
				if checked {
					delete(m.ws.PathSelected, selKey)
				} else {
					m.ws.PathSelected[selKey] = true
				}
			}
		}
		ui.Textf(c, "#%d", it.Index+1).Width(28).Shrink(0).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted)
		scopeBg, scopeFg, scopeLbl := p.AccentSoft, p.Accent, i18n.T("t_env_vars_scope_user_short")
		if it.Scope == envmgr.ScopeMachine {
			scopeBg, scopeFg, scopeLbl = p.SurfaceSub, p.TextSecondary, i18n.T("t_env_vars_scope_machine_short")
		}
		uikit.RenderTinyTag(c, p, scopeBg, scopeFg, scopeLbl)

		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, it.Raw).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoFW(500)).TextColor(p.Text).Direction(ui.LeftToRight)
				if it.RuntimeHint != "" {
					uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, it.RuntimeHint)
				}
				if !it.Exists {
					uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_env_vars_badge_invalid_dir"))
				}
				if it.Duplicate {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_env_vars_badge_duplicate"))
				}
			})
			if it.Expanded != "" && !strings.EqualFold(it.Expanded, it.Raw) {
				ui.Text(c, "-> "+it.Expanded).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			}
		})

		ui.Row(c).Gap(4).Shrink(0).AlignItems(ui.Center).Children(func() {
			if isWin {
				if it.Index > 0 {
					if uikit.RenderIconButton(c, p, rk+"-top", uikit.IconPin, i18n.T("t_env_vars_tip_move_top"), false) {
						m.MovePathItemAsync(it, -9999)
					}
					if uikit.RenderIconButton(c, p, rk+"-up", uikit.IconArrowUp, i18n.T("t_env_vars_tip_move_up"), false) {
						m.MovePathItemAsync(it, -1)
					}
				}
				if uikit.RenderIconButton(c, p, rk+"-down", uikit.IconChevronDown, i18n.T("t_env_vars_tip_move_down"), false) {
					m.MovePathItemAsync(it, 1)
				}
				if it.Exists {
					if uikit.RenderIconButton(c, p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
						m.openLocalPathInExplorer(it.Expanded)
					}
				}
			}
			uikit.RenderCopyIconButton(c, p, rk+"-cp", i18n.T("t_env_copy_dir_path"), it.Raw, m.copyToClipboard)
			if isWin {
				if uikit.RenderIconButton(c, p, rk+"-del", uikit.IconTrash, i18n.T("t_env_btn_remove"), false) {
					m.RequestDeletePathItem(it)
				}
			}
		})
	})
}

func (m *Module) renderEnvVarsListSubTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, winEnv envmgr.WinEnvState) {
	isWin := curEnv.Kind == envscan.KindWindows
	q := m.moduleQuery()

	filtered := make([]envmgr.EnvVarEntry, 0, len(winEnv.Vars))
	for _, v := range winEnv.Vars {
		if m.ws.VarScopeFilter == "user" && v.Scope != envmgr.ScopeUser {
			continue
		}
		if m.ws.VarScopeFilter == "machine" && v.Scope != envmgr.ScopeMachine {
			continue
		}
		if q != "" {
			hay := strings.ToLower(v.Name + " " + v.Value + " " + v.Expanded)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, v)
	}

	selectedVarCount := len(m.SelectedEnvVars(winEnv))
	ui.Column(c).Grow(1).MinHeight(0).Gap(8).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
			chips := []struct{ id, lbl string }{
				{"all", i18n.Tf("t_env_vars_filter_all", i18n.Args{"count": len(winEnv.Vars)})},
				{"user", i18n.T("t_env_vars_scope_user")},
				{"machine", i18n.T("t_env_vars_scope_machine")},
			}
			for _, ch := range chips {
				if uikit.RenderToggleChip(c, p, "evvf-"+ch.id, ch.lbl, m.ws.VarScopeFilter == ch.id) {
					m.ws.VarScopeFilter = ch.id
				}
			}
			if isWin && len(filtered) > 0 {
				if uikit.RenderPillButton(c, p, "ev-var-sel-all", uikit.IconCheck, i18n.T("t_env_gpkg_btn_select_all"), false) {
					m.SelectEnvVars(filtered)
				}
				if selectedVarCount > 0 {
					if uikit.RenderPillButton(c, p, "ev-var-sel-clr", uikit.IconClose, i18n.T("t_env_gpkg_btn_clear_sel"), false) {
						m.ClearEnvVarSelection()
					}
				}
			}
			ui.Spacer(c)
			if isWin && selectedVarCount > 0 {
				if uikit.RenderDangerAction(c, p, "ev-var-del-sel", uikit.IconTrash, i18n.Tf("t_env_vars_btn_delete_selected_vars", i18n.Args{"count": selectedVarCount})) {
					m.RequestDeleteSelectedEnvVars()
				}
			}
			ui.Text(c, i18n.Tf("t_env_tools_showing_count", i18n.Args{"count": len(filtered)})).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextMuted)
		})

		ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).Selectable().Gap(5).Padding(0, 2, 16, 0).Children(func() {
				if len(filtered) == 0 {
					ui.Text(c, i18n.T("t_env_vars_no_matching_var")).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(12)
				}
				for idx, v := range filtered {
					m.renderEnvVarRow(c, p, isWin, v, idx)
				}
			})
		})
	})
}

func (m *Module) renderEnvVarRow(c *ui.Context, p uikit.Palette, isWin bool, v envmgr.EnvVarEntry, idx int) {
	rk := fmt.Sprintf("evar-%s-%d", v.Scope, idx)
	secKey := string(v.Scope) + ":" + v.Name
	selKey := envVarSelectionKey(v)
	selectable := isWin && !strings.EqualFold(strings.TrimSpace(v.Name), "Path")
	checked := selectable && m.ws.VarSelected[selKey]
	revealed := m.ws.RevealedSecrets[secKey]
	dispVal := v.Value
	if v.IsSecret && !revealed {
		dispVal = envmgr.MaskEnvValue(v.Value)
	}
	bg := p.Card
	borderCol := p.Border
	if checked {
		bg = p.AccentSoft.Alpha(0.26)
		borderCol = p.AccentBorder
	}

	ui.Row(c.Key(rk)).FillWidth().Padding(8, 11).Gap(10).Radius(8).
		Background(bg).Border(1, borderCol).AlignItems(ui.Center).Children(func() {
		if selectable {
			cb := ui.ButtonBase(c.Key(rk+"-cb")).Size(18, 18).Radius(5).Center().Cursor(ui.CursorPointer).Label(v.Name).Shrink(0)
			if checked {
				cb.Background(p.Accent).Border(1, p.Accent)
			} else {
				cb.Background(p.Card).Border(1, p.BorderStrong)
			}
			cb.Children(func() {
				if checked {
					ui.Icon(c, uikit.IconCheck).Size(11, 11).TextColor(p.AccentText)
				}
			})
			if cb.Clicked() {
				if m.ws.VarSelected == nil {
					m.ws.VarSelected = map[string]bool{}
				}
				if checked {
					delete(m.ws.VarSelected, selKey)
				} else {
					m.ws.VarSelected[selKey] = true
				}
			}
		}
		scopeBg, scopeFg, scopeLbl := p.AccentSoft, p.Accent, i18n.T("t_env_vars_scope_user_short")
		if v.Scope == envmgr.ScopeMachine {
			scopeBg, scopeFg, scopeLbl = p.SurfaceSub, p.TextSecondary, i18n.T("t_env_vars_scope_machine_short")
		}
		uikit.RenderTinyTag(c, p, scopeBg, scopeFg, scopeLbl)

		ui.Column(c).Width(210).Shrink(0).Gap(2).Children(func() {
			ui.Text(c, v.Name).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoFW(700)).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
			ui.Row(c).Gap(4).Wrap().Children(func() {
				if v.RegType == "REG_EXPAND_SZ" {
					uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextMuted, "EXPAND")
				}
				if v.OverriddenByUser {
					uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_env_vars_badge_overridden"))
				}
				if v.IsPathLike {
					if v.PathExists {
						uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_vars_badge_path_ok"))
					} else {
						uikit.RenderTinyTag(c, p, p.DangerSoft, p.Danger, i18n.T("t_env_vars_badge_invalid_dir"))
					}
				}
			})
		})

		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, dispVal).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
			if !v.IsSecret && v.Expanded != "" && !strings.EqualFold(v.Expanded, v.Value) {
				ui.Text(c, "-> "+v.Expanded).FontSize(p.FS(10)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			}
		})

		ui.Row(c).Gap(4).Shrink(0).AlignItems(ui.Center).Children(func() {
			if v.IsSecret {
				if uikit.RenderIconButton(c, p, rk+"-eye", uikit.IconEye, i18n.T("t_env_vars_tip_toggle_secret"), revealed) {
					m.ws.RevealedSecrets[secKey] = !revealed
				}
			}
			if isWin && v.IsPathLike && v.PathExists {
				if uikit.RenderIconButton(c, p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
					m.openLocalPathInExplorer(v.Expanded)
				}
			}
			uikit.RenderCopyIconButton(c, p, rk+"-cp", v.Name, v.Value, m.copyToClipboard)
			if isWin {
				if uikit.RenderIconButton(c, p, rk+"-edit", uikit.IconEdit, i18n.T("t_env_vars_tip_edit"), false) {
					m.OpenEditEnvVarModal(v)
				}
				if uikit.RenderIconButton(c, p, rk+"-del", uikit.IconTrash, i18n.T("t_env_btn_remove"), false) {
					m.RequestDeleteEnvVar(v)
				}
			}
		})
	})
}

func (m *Module) renderEnvShadowsSubTab(c *ui.Context, p uikit.Palette, curEnv envscan.Environment, shadows []envmgr.CommandShadow) {
	isWin := curEnv.Kind == envscan.KindWindows
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(8).Padding(0, 2, 16, 0).Children(func() {
			ui.Row(c).Padding(9, 12).Gap(8).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_env_shadows_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Grow(1)
			})
			if len(shadows) == 0 {
				ui.Text(c, i18n.T("t_env_shadows_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(12)
				return
			}
			for _, sh := range shadows {
				borderCol := p.Border
				if sh.HasConflict {
					borderCol = p.Warning.Alpha(0.45)
				}
				ui.Column(c.Key("sh-"+sh.Command)).FillWidth().Padding(10, 13).Gap(6).Radius(10).
					Background(p.Card).Border(1, borderCol).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Text(c, sh.Command).FontSize(p.FS(13)).Font(p.Mono()).FontWeight(p.MonoFW(700)).TextColor(p.Text).Direction(ui.LeftToRight)
						if sh.HasConflict {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_env_shadows_conflict_badge", i18n.Args{"count": len(sh.Candidates)}))
						} else {
							uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_shadows_single_badge"))
						}
					})
					for idx, cand := range sh.Candidates {
						ui.Row(c.Key(fmt.Sprintf("shc-%s-%d", sh.Command, idx))).FillWidth().Padding(5, 8).Gap(8).Radius(7).
							Background(p.SurfaceSub).AlignItems(ui.Center).Children(func() {
							if idx == 0 {
								uikit.RenderTinyTag(c, p, p.SuccessSoft, p.Success, i18n.T("t_env_shadows_rank_active"))
							} else {
								uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_env_shadows_rank_shadowed", i18n.Args{"rank": idx + 1}))
							}
							ui.Text(c, cand).Grow(1).MinWidth(0).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
							if isWin {
								if uikit.RenderIconButton(c, p, fmt.Sprintf("shc-open-%s-%d", sh.Command, idx), uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
									m.openLocalPathInExplorer(cand)
								}
							}
							uikit.RenderCopyIconButton(c, p, fmt.Sprintf("shc-cp-%s-%d", sh.Command, idx), sh.Command, cand, m.copyToClipboard)
						})
					}
				})
			}
		})
	})
}

func (m *Module) renderEnvSnapshotsSubTab(c *ui.Context, p uikit.Palette) {
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Gap(8).Padding(0, 2, 16, 0).Children(func() {
			ui.Row(c).Padding(9, 12).Gap(8).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, uikit.IconHistory).Size(14, 14).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_env_snapshots_desc")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Grow(1)
			})
			if len(m.ws.Snapshots) == 0 {
				ui.Text(c, i18n.T("t_env_snapshots_empty")).FontSize(p.FS(12)).TextColor(p.TextMuted).Padding(12)
				return
			}
			for idx, snap := range m.ws.Snapshots {
				sn := snap
				ui.Row(c.Key(fmt.Sprintf("esnap-%d", idx))).FillWidth().Padding(9, 12).Gap(10).Radius(9).
					Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
							ui.Text(c, firstNonEmpty(sn.Summary, sn.FileName)).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
							if sn.Scope != "" {
								uikit.RenderTinyTag(c, p, p.SurfaceSub, p.TextSecondary, sn.Scope)
							}
						})
						ui.Text(c, m.formatDateTime(sn.Timestamp)+" · "+sn.FileName).FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
					})
					if uikit.RenderIconButton(c, p, fmt.Sprintf("esnap-open-%d", idx), uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false) {
						m.openLocalPathInExplorer(sn.Path)
					}
					if uikit.RenderPillButton(c, p, fmt.Sprintf("esnap-rb-%d", idx), uikit.IconRefresh, i18n.T("t_env_snapshots_btn_restore"), false) {
						m.RequestRestoreEnvSnapshot(sn)
					}
				})
			}
		})
	})
}

// renderEnvVarModal 渲染新增/编辑 Windows 环境变量的模态弹窗（已挂载至宿主 OverlayStack）
func (m *Module) renderEnvVarModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("envvar-modal-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(32).Children(func() {
			if !m.ws.VarModal.Open {
				return
			}
			back := ui.Box(c.Key("envvar-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				m.ws.VarModal.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				title := i18n.T("t_env_modal_title_add")
				if m.ws.VarModal.IsEdit {
					title = i18n.T("t_env_modal_title_edit")
				}
				panel := ui.Column(c.Key("envvar-panel")).Width(m.coreModalWidth(c, 500, 40)).Clip().
					Modal().Role(ui.RoleDialog).Label(title).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "evm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							m.ws.VarModal.Open = false
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						if m.ws.VarModal.ErrMsg != "" {
							ui.Text(c, m.ws.VarModal.ErrMsg).FontSize(p.FS(12)).TextColor(p.Danger)
						}
						ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Text(c, i18n.T("t_env_modal_scope")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
							if uikit.RenderToggleChip(c, p, "evm-sc-u", i18n.T("t_env_vars_scope_user"), m.ws.VarModal.Scope == envmgr.ScopeUser) {
								m.ws.VarModal.Scope = envmgr.ScopeUser
							}
							if uikit.RenderToggleChip(c, p, "evm-sc-m", i18n.T("t_env_vars_scope_machine"), m.ws.VarModal.Scope == envmgr.ScopeMachine) {
								m.ws.VarModal.Scope = envmgr.ScopeMachine
							}
							if m.ws.VarModal.Scope == envmgr.ScopeMachine {
								uikit.RenderTinyTag(c, p, p.WarningSoft, p.Warning, i18n.T("t_env_versions_badge_uac"))
							}
						})

						ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							ui.Text(c, i18n.T("t_env_modal_regtype")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
							if uikit.RenderToggleChip(c, p, "evm-rt-sz", "REG_SZ", m.ws.VarModal.RegType != "REG_EXPAND_SZ") {
								m.ws.VarModal.RegType = "REG_SZ"
							}
							if uikit.RenderToggleChip(c, p, "evm-rt-exp", "REG_EXPAND_SZ", m.ws.VarModal.RegType == "REG_EXPAND_SZ") {
								m.ws.VarModal.RegType = "REG_EXPAND_SZ"
							}
						})

						uikit.RenderFieldLabel(c, p, i18n.T("t_env_modal_name"), i18n.T("t_env_modal_name_hint"))
						ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
							uikit.RenderStyledInput(c, p, "evm-name", &m.ws.VarModal.Name, "JAVA_HOME", i18n.T("t_env_modal_name"), false)
						})

						uikit.RenderFieldLabel(c, p, i18n.T("t_env_modal_value"), i18n.T("t_env_modal_value_hint"))
						ui.Box(c).FillWidth().Direction(ui.LeftToRight).Children(func() {
							uikit.RenderStyledInput(c, p, "evm-val", &m.ws.VarModal.Value, `C:\Program Files\Java\jdk-21`, i18n.T("t_env_modal_value"), false)
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).Wrap().Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "evm-cancel", nil, i18n.T("t_modals_action_cancel"), false) {
							m.ws.VarModal.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "evm-save", uikit.IconCheck, i18n.T("t_env_modal_btn_save")) {
							m.commitEnvVarModal()
						}
					})
				})
			})
		})
	})
}
