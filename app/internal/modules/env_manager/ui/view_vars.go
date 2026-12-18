package ui

import (
	"fmt"
	"strings"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/privacy"
	envmgr "agent_deck/internal/modules/env_manager"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type envVarsBarKey struct {
	rev       uint64
	headerRev uint64
	subTab    int
	pathCnt   int
	varCnt    int
	conflict    int
	snapCnt     int
	privacyMask bool
	locale      string
}

type envVarsSlotKey struct {
	subTab int
	envID  string
	locale string
}

type envPathSubKey struct {
	rev         uint64
	headerRev   uint64
	scopeFilter string
	newScope    envmgr.EnvVarScope
	query       string
	pathCnt     int
	selHash     uint64
	privacyMask bool
	locale      string
}

type envVarsListKey struct {
	rev         uint64
	headerRev   uint64
	scopeFilter string
	query       string
	varCnt      int
	selHash     uint64
	revealHash  uint64
	privacyMask bool
	locale      string
}

type envSimpleBodyKey struct {
	rev       uint64
	headerRev uint64
	count     int
	locale    string
}

func envHashBoolMap(mp map[string]bool) uint64 {
	var h uint64
	for k, v := range mp {
		if !v {
			continue
		}
		var kh uint64 = 14695981039346656037
		for i := 0; i < len(k); i++ {
			kh ^= uint64(k[i])
			kh *= 1099511628211
		}
		h ^= kh
	}
	return h
}

// 页签 4：Windows 环境变量全量配置、可视化 PATH 排序清理、命令遮蔽诊断与热刷新工作台
func (m *Module) renderEnvVarsAndPathTab(p uikit.Palette, curEnv envscan.Environment, rep *envmgr.EnvReport) {
	if rep == nil {
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
			ui.Text(i18n.T("t_env_path_empty")).Style(s.FontSize(p.FS(12.5)), s.TextColor(p.TextMuted))
		})
		return
	}

	isWin := curEnv.Kind == envscan.KindWindows

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(9)).Children(func() {
		// 顶部子视图切换条 + 新增/导出操作
		ui.DynamicOn(func() envVarsBarKey {
			m.bodyRev.Track()
			m.headerRev.Track()
			curRep, _ := m.currentEnvReport()
			var pathCnt, varCnt, conflictCnt int
			if curRep != nil {
				pathCnt = len(curRep.WinEnv.PathItems)
				varCnt = len(curRep.WinEnv.Vars)
				for _, sh := range curRep.Shadows {
					if sh.HasConflict {
						conflictCnt++
					}
				}
			}
			return envVarsBarKey{
				rev:       m.bodyRev.Peek(),
				headerRev: m.headerRev.Peek(),
				subTab:    m.ws.VarSubTab,
				pathCnt:   pathCnt,
				varCnt:    varCnt,
				conflict:    conflictCnt,
				snapCnt:     len(m.ws.Snapshots),
				privacyMask: m.privacyMask(),
				locale:      i18n.Active(),
			}
		}, func(bk envVarsBarKey) {
			curRep, _ := m.currentEnvReport()
			var winEnv envmgr.WinEnvState
			if curRep != nil {
				winEnv = curRep.WinEnv
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true), s.NoShrink(true)).Children(func() {
				subTabs := []struct {
					idx   int
					icon  *ui.SVG
					label string
				}{
					{0, uikit.IconLayers, i18n.Tf("t_env_vars_sub_path", i18n.Args{"count": bk.pathCnt})},
					{1, uikit.IconSliders, i18n.Tf("t_env_vars_sub_vars", i18n.Args{"count": bk.varCnt})},
					{2, uikit.IconAlert, i18n.Tf("t_env_vars_sub_shadows", i18n.Args{"count": bk.conflict})},
					{3, uikit.IconHistory, i18n.Tf("t_env_vars_sub_snapshots", i18n.Args{"count": bk.snapCnt})},
				}
				for _, st := range subTabs {
					idx := st.idx
					uikit.RenderToggleChip(p, fmt.Sprintf("evsub-%d", idx), st.label, m.ws.VarSubTab == idx, func() {
						m.relockPrivacy()
						m.ws.VarSubTab = idx
						m.bodyRev.Bump()
					})
				}
				ui.Spacer()
				uikit.RenderPrivacyToggleButton(p, "env-privacy", bk.privacyMask, true, m.togglePrivacyMask)
				if isWin {
					uikit.RenderPillButton(p, "ev-new-var", uikit.IconPlus, i18n.T("t_env_vars_btn_add_var"), true, func() {
						m.OpenNewEnvVarModal(envmgr.ScopeUser)
					})
					uikit.RenderPillButton(p, "ev-export-json", uikit.IconCopy, i18n.T("t_env_vars_btn_export_json"), false, func() {
						exported := envmgr.ExportWinEnvAsJSON(winEnv)
						m.copyToClipboard(i18n.T("t_env_vars_copy_export_title"), exported)
					})
				}
			})
		})

		ui.DynamicOn(func() envVarsSlotKey {
			m.bodyRev.Track()
			return envVarsSlotKey{
				subTab: m.ws.VarSubTab,
				envID:  curEnv.ID,
				locale: i18n.Active(),
			}
		}, func(sk envVarsSlotKey) {
			switch sk.subTab {
			case 0:
				m.renderEnvPathEditorSubTab(p, curEnv)
			case 1:
				m.renderEnvVarsListSubTab(p, curEnv)
			case 2:
				m.renderEnvShadowsSubTab(p, curEnv)
			default:
				m.renderEnvSnapshotsSubTab(p)
			}
		})
	})
}

func (m *Module) renderEnvPathEditorSubTab(p uikit.Palette, curEnv envscan.Environment) {
	isWin := curEnv.Kind == envscan.KindWindows
	pathKey := func() envPathSubKey {
		m.bodyRev.Track()
		m.headerRev.Track()
		uikit.TrackQuery()
		curRep, _ := m.currentEnvReport()
		pathCnt := 0
		if curRep != nil {
			pathCnt = len(curRep.WinEnv.PathItems)
		}
		return envPathSubKey{
			rev:         m.bodyRev.Peek(),
			headerRev:   m.headerRev.Peek(),
			scopeFilter: m.ws.PathScopeFilter,
			newScope:    m.ws.NewPathScope,
			query:       m.moduleQuery(),
			pathCnt:     pathCnt,
			selHash:     envHashBoolMap(m.ws.PathSelected),
			privacyMask: m.privacyMask(),
			locale:      i18n.Active(),
		}
	}

	computePathView := func(q string) (envmgr.WinEnvState, []envmgr.PathItem, int, int, int, int) {
		curRep, _ := m.currentEnvReport()
		var winEnv envmgr.WinEnvState
		if curRep != nil {
			winEnv = curRep.WinEnv
		}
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
		return winEnv, filtered, userInv, userDup, machInv, machDup
	}

	// ScrollView 与新增 PATH 输入栏永久挂载在 DynamicOn 外部
	ui.ScrollView().Key("ev-path-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(10), s.Padding(0, 2, 16, 0)).Children(func() {
			// 健康汇总与一键清理条
			ui.Column().Style(s.Padding(11, 14), s.Gap(8), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
				ui.DynamicOn(pathKey, func(pk envPathSubKey) {
					winEnv, _, userInv, userDup, machInv, machDup := computePathView(pk.query)
					ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
						uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_env_vars_user_path_len", i18n.Args{"len": winEnv.UserPathLen}))
						uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_env_vars_machine_path_len", i18n.Args{"len": winEnv.MachinePathLen}))
						if winEnv.InvalidPathCnt > 0 {
							uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_env_vars_invalid_cnt", i18n.Args{"count": winEnv.InvalidPathCnt}))
						}
						if winEnv.DupPathCnt > 0 {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_env_vars_dup_cnt", i18n.Args{"count": winEnv.DupPathCnt}))
						}
						if winEnv.UserPathLen > 1800 {
							uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_env_vars_path_len_warn"))
						}
						ui.Spacer()
						if isWin && (userInv > 0 || userDup > 0) {
							uikit.RenderPrimaryAction(p, "ev-clean-user", uikit.IconSparkle, i18n.Tf("t_env_vars_btn_clean_user", i18n.Args{"count": userInv + userDup}), func() {
								m.RequestCleanupPath(envmgr.ScopeUser)
							})
						}
						if isWin && (machInv > 0 || machDup > 0) {
							uikit.RenderPillButton(p, "ev-clean-mach", uikit.IconShield, i18n.Tf("t_env_vars_btn_clean_machine", i18n.Args{"count": machInv + machDup}), false, func() {
								m.RequestCleanupPath(envmgr.ScopeMachine)
							})
						}
					})
				})

				// 新增 PATH 条目输入栏（输入框永久挂载不失焦）
				if isWin {
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
						ui.DynamicOn(func() envmgr.EnvVarScope {
							m.bodyRev.Track()
							return m.ws.NewPathScope
						}, func(sc envmgr.EnvVarScope) {
							uikit.RenderToggleChip(p, "evadd-u", i18n.T("t_env_vars_scope_user"), sc == envmgr.ScopeUser, func() {
								m.ws.NewPathScope = envmgr.ScopeUser
								m.bodyRev.Bump()
							})
							uikit.RenderToggleChip(p, "evadd-m", i18n.T("t_env_vars_scope_machine"), sc == envmgr.ScopeMachine, func() {
								m.ws.NewPathScope = envmgr.ScopeMachine
								m.bodyRev.Bump()
							})
						})

						box := ui.Row().Style(s.Grow(1), s.MinWidth(220), s.Height(30), s.Padding(0, 9), s.Radius(7), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
						box.Children(func() {
							ui.TextInputBase(uikit.BindString(&m.ws.NewPathDraft)).
								Placeholder(i18n.T("t_env_vars_add_path_placeholder")).Key("ev-new-path-input").
								Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text)).
								Label(i18n.T("t_env_vars_add_path_aria"))
						})
						uikit.RenderPillButton(p, "ev-add-path-btn", uikit.IconPlus, i18n.T("t_env_vars_btn_append_path"), true, func() {
							m.AddPathEntryAsync(m.ws.NewPathScope, m.ws.NewPathDraft)
						})
					})
				}

				// 筛选栏 + 多选批量删除控制条
				ui.DynamicOn(pathKey, func(pk envPathSubKey) {
					winEnv, filtered, _, _, _, _ := computePathView(pk.query)
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
						chips := []struct{ id, lbl string }{
							{"all", i18n.Tf("t_env_vars_filter_all", i18n.Args{"count": len(winEnv.PathItems)})},
							{"user", i18n.T("t_env_vars_scope_user")},
							{"machine", i18n.T("t_env_vars_scope_machine")},
							{"issues", i18n.Tf("t_env_vars_filter_issues", i18n.Args{"count": winEnv.InvalidPathCnt + winEnv.DupPathCnt})},
						}
						for _, ch := range chips {
							chID := ch.id
							uikit.RenderToggleChip(p, "evpf-"+chID, ch.lbl, m.ws.PathScopeFilter == chID, func() {
								m.ws.PathScopeFilter = chID
								m.bodyRev.Bump()
							})
						}
						ui.Spacer()
						ui.Text(i18n.T("t_env_vars_path_order_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
					})

					if isWin && len(filtered) > 0 {
						issueInFiltered := 0
						for _, it := range filtered {
							if !it.Exists || it.Duplicate {
								issueInFiltered++
							}
						}
						selectedCount := len(m.SelectedPathItems(winEnv))
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
							uikit.RenderPillButton(p, "ev-path-sel-all", uikit.IconCheck, i18n.T("t_env_gpkg_btn_select_all"), false, func() {
								m.SelectPathItems(filtered, false)
								m.bodyRev.Bump()
							})
							if issueInFiltered > 0 {
								uikit.RenderPillButton(p, "ev-path-sel-issues", uikit.IconAlert, i18n.Tf("t_env_vars_btn_select_issues", i18n.Args{"count": issueInFiltered}), false, func() {
									m.SelectPathItems(filtered, true)
									m.bodyRev.Bump()
								})
							}
							if selectedCount > 0 {
								uikit.RenderPillButton(p, "ev-path-sel-clr", uikit.IconClose, i18n.T("t_env_gpkg_btn_clear_sel"), false, func() {
									m.ClearPathSelection()
									m.bodyRev.Bump()
								})
							}
							ui.Spacer()
							if selectedCount > 0 {
								uikit.RenderDangerAction(p, "ev-path-del-sel", uikit.IconTrash, i18n.Tf("t_env_vars_btn_remove_selected_path", i18n.Args{"count": selectedCount}), func() {
									m.RequestDeleteSelectedPathItems()
								})
							}
						})
					}
				})
			})

			// PATH 逐条列表 + 外部终端刷新卡
			ui.DynamicOn(pathKey, func(pk envPathSubKey) {
				winEnv, filtered, _, _, _, _ := computePathView(pk.query)
				idMap := buildPathIdentityLookup(winEnv.PathItems)
				ui.Column().Style(s.Gap(5)).Children(func() {
					if len(filtered) == 0 {
						ui.Text(i18n.T("t_env_vars_no_matching_path")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted), s.Padding(12))
					}
					for idx, it := range filtered {
						selKey := idMap[pathSlotKey(it.Scope, it.Index)].Key
						if selKey == "" {
							selKey = envmgr.PathItemIdentityKey(it.Scope, it.Raw, 0, 1)
						}
						m.renderPathItemRow(p, isWin, it, selKey, idx)
					}
				})

				if isWin && winEnv.PowerShellSync != "" {
					ui.Column().Style(s.Padding(11, 14), s.Gap(7), s.Radius(11), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.ShadowCard})).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(7)).Children(func() {
							ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Cyan), s.NoShrink(true))
							ui.Text(i18n.T("t_env_vars_sync_shell_title")).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderPillButton(p, "ev-test-term", uikit.IconTerminal, i18n.T("t_env_vars_btn_open_fresh_term"), false, func() {
								m.runInstallCommandInTerminal(i18n.T("t_env_vars_fresh_term_title"), "echo PATH synced; where.exe node java python go", curEnv, false)
							})
						})
						ui.Text(i18n.T("t_env_vars_sync_shell_desc")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
						m.renderScriptCopyRow(p, "ps-env-sync", i18n.T("t_env_vars_ps_sync_label"), winEnv.PowerShellSync)
					})
				}
			})
		})
	})
}

func (m *Module) renderPathItemRow(p uikit.Palette, isWin bool, it envmgr.PathItem, selKey string, renderIdx int) {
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

	ui.Row().Key(rk).Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(8), s.Radius(8), s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol), s.Align(s.Center)).Children(func() {
		if isWin {
			cbBg, cbBorder := p.Card, p.BorderStrong
			if checked {
				cbBg, cbBorder = p.Accent, p.Accent
			}
			cb := ui.ButtonBase().Key(rk+"-cb").Style(
				uikit.SizeAttr(18, 18), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Background(cbBg), s.BorderWidth(1), s.BorderColor(cbBorder),
			).Label(it.Raw)
			cb.Children(func() {

				if checked {

					ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(11, 11), s.TextColor(p.AccentText))
				}
			})
			cb.OnClick(m.bodyRev.Action(func() {
				if m.ws.PathSelected == nil {
					m.ws.PathSelected = map[string]bool{}
				}
				if checked {
					delete(m.ws.PathSelected, selKey)
				} else {
					m.ws.PathSelected[selKey] = true
				}
			}))
		}

		ui.Textf("#%d", it.Index+1).Style(s.Width(28), s.NoShrink(true), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted))
		scopeBg, scopeFg, scopeLbl := p.AccentSoft, p.Accent, i18n.T("t_env_vars_scope_user_short")
		if it.Scope == envmgr.ScopeMachine {
			scopeBg, scopeFg, scopeLbl = p.SurfaceSub, p.TextSecondary, i18n.T("t_env_vars_scope_machine_short")
		}
		uikit.RenderTinyTag(p, scopeBg, scopeFg, scopeLbl)

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {

				ui.Text(m.maskPath(it.Raw)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(500))), s.TextColor(p.Text)).Direction(ui.LeftToRight)
				if it.RuntimeHint != "" {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, it.RuntimeHint)
				}
				if !it.Exists {
					uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_env_vars_badge_invalid_dir"))
				}
				if it.Duplicate {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_env_vars_badge_duplicate"))
				}
			})
			if it.Expanded != "" && !strings.EqualFold(it.Expanded, it.Raw) {

				ui.Text("-> "+m.maskPath(it.Expanded)).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})

		ui.Row().Style(s.Gap(4), s.NoShrink(true), s.Align(s.Center)).Children(func() {
			if isWin {
				if it.Index > 0 {
					uikit.RenderIconButton(p, rk+"-top", uikit.IconPin, i18n.T("t_env_vars_tip_move_top"), false, func() {
						m.MovePathItemAsync(it, -9999)
					})

					uikit.RenderIconButton(p, rk+"-up", uikit.IconArrowUp, i18n.T("t_env_vars_tip_move_up"), false, func() {
						m.MovePathItemAsync(it, -1)
					})

				}
				uikit.RenderIconButton(p, rk+"-down", uikit.IconChevronDown, i18n.T("t_env_vars_tip_move_down"), false, func() {
					m.MovePathItemAsync(it, 1)
				})

				if it.Exists {
					uikit.RenderIconButton(p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
						m.openLocalPathInExplorer(it.Expanded)
					})

				}
			}
			uikit.RenderCopyIconButton(p, rk+"-cp", i18n.T("t_env_copy_dir_path"), it.Raw, m.copyToClipboard)
			if isWin {
				uikit.RenderIconButton(p, rk+"-del", uikit.IconTrash, i18n.T("t_env_btn_remove"), false, func() {
					m.RequestDeletePathItem(it)
				})

			}
		})
	})
}

func (m *Module) renderEnvVarsListSubTab(p uikit.Palette, curEnv envscan.Environment) {
	isWin := curEnv.Kind == envscan.KindWindows
	listKey := func() envVarsListKey {
		m.bodyRev.Track()
		m.headerRev.Track()
		uikit.TrackQuery()
		curRep, _ := m.currentEnvReport()
		varCnt := 0
		if curRep != nil {
			varCnt = len(curRep.WinEnv.Vars)
		}
		return envVarsListKey{
			rev:         m.bodyRev.Peek(),
			headerRev:   m.headerRev.Peek(),
			scopeFilter: m.ws.VarScopeFilter,
			query:       m.moduleQuery(),
			varCnt:      varCnt,
			selHash:     envHashBoolMap(m.ws.VarSelected),
			revealHash:  envHashBoolMap(m.ws.RevealedSecrets),
			privacyMask: m.privacyMask(),
			locale:      i18n.Active(),
		}
	}

	computeVars := func(q string) (envmgr.WinEnvState, []envmgr.EnvVarEntry) {
		curRep, _ := m.currentEnvReport()
		var winEnv envmgr.WinEnvState
		if curRep != nil {
			winEnv = curRep.WinEnv
		}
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
		return winEnv, filtered
	}

	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		ui.DynamicOn(listKey, func(lk envVarsListKey) {
			winEnv, filtered := computeVars(lk.query)
			selectedVarCount := len(m.SelectedEnvVars(winEnv))
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
				chips := []struct{ id, lbl string }{
					{"all", i18n.Tf("t_env_vars_filter_all", i18n.Args{"count": len(winEnv.Vars)})},
					{"user", i18n.T("t_env_vars_scope_user")},
					{"machine", i18n.T("t_env_vars_scope_machine")},
				}
				for _, ch := range chips {
					chID := ch.id
					uikit.RenderToggleChip(p, "evvf-"+chID, ch.lbl, m.ws.VarScopeFilter == chID, func() {
						m.ws.VarScopeFilter = chID
						m.bodyRev.Bump()
					})
				}
				if isWin && len(filtered) > 0 {
					uikit.RenderPillButton(p, "ev-var-sel-all", uikit.IconCheck, i18n.T("t_env_gpkg_btn_select_all"), false, func() {
						m.SelectEnvVars(filtered)
						m.bodyRev.Bump()
					})
					if selectedVarCount > 0 {
						uikit.RenderPillButton(p, "ev-var-sel-clr", uikit.IconClose, i18n.T("t_env_gpkg_btn_clear_sel"), false, func() {
							m.ClearEnvVarSelection()
							m.bodyRev.Bump()
						})
					}
				}
				ui.Spacer()
				if isWin && selectedVarCount > 0 {
					uikit.RenderDangerAction(p, "ev-var-del-sel", uikit.IconTrash, i18n.Tf("t_env_vars_btn_delete_selected_vars", i18n.Args{"count": selectedVarCount}), func() {
						m.RequestDeleteSelectedEnvVars()
					})
				}
				ui.Text(i18n.Tf("t_env_tools_showing_count", i18n.Args{"count": len(filtered)})).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))
			})
		})

		ui.ScrollView().Key("ev-vars-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Selectable().Style(s.Gap(5), s.Padding(0, 2, 16, 0)).Children(func() {
				ui.DynamicOn(listKey, func(lk envVarsListKey) {
					_, filtered := computeVars(lk.query)
					if len(filtered) == 0 {
						ui.Text(i18n.T("t_env_vars_no_matching_var")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted), s.Padding(12))
					}
					for idx, v := range filtered {
						m.renderEnvVarRow(p, isWin, v, idx)
					}
				})
			})
		})
	})
}

func (m *Module) renderEnvVarRow(p uikit.Palette, isWin bool, v envmgr.EnvVarEntry, idx int) {
	rk := fmt.Sprintf("evar-%s-%d", v.Scope, idx)
	secKey := string(v.Scope) + ":" + v.Name
	selKey := envVarSelectionKey(v)
	selectable := isWin && !strings.EqualFold(strings.TrimSpace(v.Name), "Path")
	checked := selectable && m.ws.VarSelected[selKey]
	priv := m.privacyMask()
	isSensitive := v.IsSecret || envmgr.IsSensitiveEnvName(v.Name) || privacy.IsSensitiveKeyName(v.Name)
	revealed := m.ws.RevealedSecrets[secKey]
	dispVal := v.Value
	if isSensitive && !revealed {
		if priv {
			dispVal = privacy.MaskPlaceholder
		} else {
			dispVal = envmgr.MaskEnvValue(v.Value)
		}
	} else if !revealed && priv {
		if privacy.IsEndpointKeyName(v.Name) {
			dispVal = privacy.MaskEndpoint(v.Value)
		} else {
			dispVal = m.maskFreeText(v.Value)
		}
	}
	bg := p.Card
	borderCol := p.Border
	if checked {
		bg = p.AccentSoft.Alpha(0.26)
		borderCol = p.AccentBorder
	}

	ui.Row().Key(rk).Style(s.Width(s.Fill), s.Padding(8, 11), s.Gap(10), s.Radius(8), s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol), s.Align(s.Center)).Children(func() {
		if selectable {
			cbBg, cbBorder := p.Card, p.BorderStrong
			if checked {
				cbBg, cbBorder = p.Accent, p.Accent
			}
			cb := ui.ButtonBase().Key(rk+"-cb").Style(
				uikit.SizeAttr(18, 18), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Background(cbBg), s.BorderWidth(1), s.BorderColor(cbBorder),
			).Label(v.Name)
			cb.Children(func() {

				if checked {

					ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(11, 11), s.TextColor(p.AccentText))
				}
			})
			cb.OnClick(m.bodyRev.Action(func() {
				if m.ws.VarSelected == nil {
					m.ws.VarSelected = map[string]bool{}
				}
				if checked {
					delete(m.ws.VarSelected, selKey)
				} else {
					m.ws.VarSelected[selKey] = true
				}
			}))
		}
		scopeBg, scopeFg, scopeLbl := p.AccentSoft, p.Accent, i18n.T("t_env_vars_scope_user_short")
		if v.Scope == envmgr.ScopeMachine {
			scopeBg, scopeFg, scopeLbl = p.SurfaceSub, p.TextSecondary, i18n.T("t_env_vars_scope_machine_short")
		}
		uikit.RenderTinyTag(p, scopeBg, scopeFg, scopeLbl)

		ui.Column().Style(s.Width(210), s.NoShrink(true), s.Gap(2)).Children(func() {

			ui.Text(v.Name).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
			ui.Row().Style(s.Gap(4), s.Wrap(true)).Children(func() {
				if v.RegType == "REG_EXPAND_SZ" {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, "EXPAND")
				}
				if v.OverriddenByUser {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_env_vars_badge_overridden"))
				}
				if v.IsPathLike {
					if v.PathExists {
						uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_env_vars_badge_path_ok"))
					} else {
						uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.T("t_env_vars_badge_invalid_dir"))
					}
				}
			})
		})

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {

			ui.Text(dispVal).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
			if !isSensitive && v.Expanded != "" && !strings.EqualFold(v.Expanded, v.Value) {

				ui.Text("-> "+m.maskFreeText(v.Expanded)).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})

		ui.Row().Style(s.Gap(4), s.NoShrink(true), s.Align(s.Center)).Children(func() {
			if isSensitive {
				uikit.RenderIconButton(p, rk+"-eye", uikit.IconEye, i18n.T("t_env_vars_tip_toggle_secret"), revealed, func() {
					if m.ws.RevealedSecrets == nil {
						m.ws.RevealedSecrets = map[string]bool{}
					}
					if revealed {
						delete(m.ws.RevealedSecrets, secKey)
					} else {
						m.ws.RevealedSecrets[secKey] = true
					}
					m.bodyRev.Bump()
				})
			}
			if isWin && v.IsPathLike && v.PathExists {
				uikit.RenderIconButton(p, rk+"-open", uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
					m.openLocalPathInExplorer(v.Expanded)
				})

			}
			uikit.RenderCopyIconButton(p, rk+"-cp", v.Name, v.Value, m.copyToClipboard)
			if isWin {
				uikit.RenderIconButton(p, rk+"-edit", uikit.IconEdit, i18n.T("t_env_vars_tip_edit"), false, func() {
					m.OpenEditEnvVarModal(v)
				})

				uikit.RenderIconButton(p, rk+"-del", uikit.IconTrash, i18n.T("t_env_btn_remove"), false, func() {
					m.RequestDeleteEnvVar(v)
				})

			}
		})
	})
}

func (m *Module) renderEnvShadowsSubTab(p uikit.Palette, curEnv envscan.Environment) {
	isWin := curEnv.Kind == envscan.KindWindows
	ui.ScrollView().Key("ev-shadows-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(8), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.Row().Style(s.Padding(9, 12), s.Gap(8), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(i18n.T("t_env_shadows_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
			})
			ui.DynamicOn(func() envSimpleBodyKey {
				m.bodyRev.Track()
				m.headerRev.Track()
				curRep, _ := m.currentEnvReport()
				cnt := 0
				if curRep != nil {
					cnt = len(curRep.Shadows)
				}
				return envSimpleBodyKey{rev: m.bodyRev.Peek(), headerRev: m.headerRev.Peek(), count: cnt, locale: i18n.Active()}
			}, func(_ envSimpleBodyKey) {
				curRep, _ := m.currentEnvReport()
				var shadows []envmgr.CommandShadow
				if curRep != nil {
					shadows = curRep.Shadows
				}
				if len(shadows) == 0 {
					ui.Text(i18n.T("t_env_shadows_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted), s.Padding(12))
					return
				}
				for _, sh := range shadows {
					borderCol := p.Border
					if sh.HasConflict {
						borderCol = p.Warning.Alpha(0.45)
					}
					ui.Column().Key("sh-"+sh.Command).Style(s.Width(s.Fill), s.Padding(10, 13), s.Gap(6), s.Radius(10), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(borderCol)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
							ui.Text(sh.Command).Style(s.FontSize(p.FS(13)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoFW(700))), s.TextColor(p.Text)).Direction(ui.LeftToRight)
							if sh.HasConflict {
								uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_env_shadows_conflict_badge", i18n.Args{"count": len(sh.Candidates)}))
							} else {
								uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_env_shadows_single_badge"))
							}
						})
						for idx, cand := range sh.Candidates {
							cPath := cand
							ui.Row().Key(fmt.Sprintf("shc-%s-%d", sh.Command, idx)).Style(s.Width(s.Fill), s.Padding(5, 8), s.Gap(8), s.Radius(7), s.Background(p.SurfaceSub), s.Align(s.Center)).Children(func() {
								if idx == 0 {
									uikit.RenderTinyTag(p, p.SuccessSoft, p.Success, i18n.T("t_env_shadows_rank_active"))
								} else {
									uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.Tf("t_env_shadows_rank_shadowed", i18n.Args{"rank": idx + 1}))
								}
								ui.Text(cPath).Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.Text), s.SingleLine(true)).Direction(ui.LeftToRight)
								if isWin {
									uikit.RenderIconButton(p, fmt.Sprintf("shc-open-%s-%d", sh.Command, idx), uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
										m.openLocalPathInExplorer(cPath)
									})
								}
								uikit.RenderCopyIconButton(p, fmt.Sprintf("shc-cp-%s-%d", sh.Command, idx), sh.Command, cPath, m.copyToClipboard)
							})
						}
					})
				}
			})
		})
	})
}

func (m *Module) renderEnvSnapshotsSubTab(p uikit.Palette) {
	ui.ScrollView().Key("ev-snaps-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(s.Gap(8), s.Padding(0, 2, 16, 0)).Children(func() {
			ui.Row().Style(s.Padding(9, 12), s.Gap(8), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
				ui.Icon(uikit.IconHistory).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(i18n.T("t_env_snapshots_desc")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary), s.Grow(1))
			})
			ui.DynamicOn(func() envSimpleBodyKey {
				m.bodyRev.Track()
				m.headerRev.Track()
				return envSimpleBodyKey{rev: m.bodyRev.Peek(), headerRev: m.headerRev.Peek(), count: len(m.ws.Snapshots), locale: i18n.Active()}
			}, func(_ envSimpleBodyKey) {
				if len(m.ws.Snapshots) == 0 {
					ui.Text(i18n.T("t_env_snapshots_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted), s.Padding(12))
					return
				}
				for idx, snap := range m.ws.Snapshots {
					sn := snap
					ui.Row().Key(fmt.Sprintf("esnap-%d", idx)).Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(10), s.Radius(9), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
								ui.Text(firstNonEmpty(sn.Summary, sn.FileName)).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
								if sn.Scope != "" {
									uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, sn.Scope)
								}
							})
							ui.Text(m.formatDateTime(sn.Timestamp)+" · "+sn.FileName).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
						})
						uikit.RenderIconButton(p, fmt.Sprintf("esnap-open-%d", idx), uikit.IconFolder, i18n.T("t_env_btn_open_folder"), false, func() {
							m.openLocalPathInExplorer(sn.Path)
						})
						uikit.RenderPillButton(p, fmt.Sprintf("esnap-rb-%d", idx), uikit.IconRefresh, i18n.T("t_env_snapshots_btn_restore"), false, func() {
							m.RequestRestoreEnvSnapshot(sn)
						})
					})
				}
			})
		})
	})
}

type envVarModalKey struct {
	open   bool
	isEdit bool
	seq    uint64
	locale string
}

type envVarModalOptsKey struct {
	errMsg  string
	scope   envmgr.EnvVarScope
	regType string
	locale  string
}

// renderEnvVarModal 渲染新增/编辑 Windows 环境变量的模态弹窗（已挂载至宿主 OverlayStack）
func (m *Module) renderEnvVarModal(p uikit.Palette) {
	ui.DynamicOn(func() envVarModalKey {
		m.modalRev.Track()
		if !m.ws.VarModal.Open {
			return envVarModalKey{}
		}
		return envVarModalKey{
			open:   true,
			isEdit: m.ws.VarModal.IsEdit,
			seq:    m.ws.VarModal.OpenSeq,
			locale: i18n.Active(),
		}
	}, func(mk envVarModalKey) {
		if !mk.open {
			return
		}
		c := ui.Current()
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("env_var_modal", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					m.ws.VarModal.Open = false
				}),
			})
			back := ui.Box().Key("envvar-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(32), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 32)
			ui.Column().Key("envvar-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(33), uikit.ModalMotion).PassThrough(true).Children(func() {
				title := i18n.T("t_env_modal_title_add")
				if mk.isEdit {
					title = i18n.T("t_env_modal_title_edit")
				}

				panel := ui.Column().Key("envvar-panel").Selectable().Style(
					s.Width(func() float32 { return m.coreModalWidth(500, 40) }),
					s.Overflow(s.Clip),
				).Modal().Role(ui.RoleDialog).Label(title)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				mask.BindPanel(panel)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center)).Children(func() {
							ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "evm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								m.ws.VarModal.Open = false
								m.modalRev.Bump()
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							ui.DynamicOn(func() envVarModalOptsKey {
								m.modalRev.Track()
								return envVarModalOptsKey{
									errMsg:  m.ws.VarModal.ErrMsg,
									scope:   m.ws.VarModal.Scope,
									regType: m.ws.VarModal.RegType,
									locale:  i18n.Active(),
								}
							}, func(ok envVarModalOptsKey) {
								if ok.errMsg != "" {
									ui.Text(ok.errMsg).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
								}
								ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
									ui.Text(i18n.T("t_env_modal_scope")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
									uikit.RenderToggleChip(p, "evm-sc-u", i18n.T("t_env_vars_scope_user"), ok.scope == envmgr.ScopeUser, func() {
										m.ws.VarModal.Scope = envmgr.ScopeUser
										m.modalRev.Bump()
									})
									uikit.RenderToggleChip(p, "evm-sc-m", i18n.T("t_env_vars_scope_machine"), ok.scope == envmgr.ScopeMachine, func() {
										m.ws.VarModal.Scope = envmgr.ScopeMachine
										m.modalRev.Bump()
									})
									if ok.scope == envmgr.ScopeMachine {
										uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_env_versions_badge_uac"))
									}
								})

								ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
									ui.Text(i18n.T("t_env_modal_regtype")).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text))
									uikit.RenderToggleChip(p, "evm-rt-sz", "REG_SZ", ok.regType != "REG_EXPAND_SZ", func() {
										m.ws.VarModal.RegType = "REG_SZ"
										m.modalRev.Bump()
									})
									uikit.RenderToggleChip(p, "evm-rt-exp", "REG_EXPAND_SZ", ok.regType == "REG_EXPAND_SZ", func() {
										m.ws.VarModal.RegType = "REG_EXPAND_SZ"
										m.modalRev.Bump()
									})
								})
							})

							nameSig := uikit.BindString(&m.ws.VarModal.Name)
							valSig := uikit.BindString(&m.ws.VarModal.Value)
							uikit.RenderFieldLabel(p, i18n.T("t_env_modal_name"), i18n.T("t_env_modal_name_hint"))
							ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInputSigDynamicPassword(p, "evm-name", nameSig, "JAVA_HOME", i18n.T("t_env_modal_name"), func() bool {
									return false
								})
							})

							uikit.RenderFieldLabel(p, i18n.T("t_env_modal_value"), i18n.T("t_env_modal_value_hint"))
							ui.Box().Style(s.Width(s.Fill)).Direction(ui.LeftToRight).Children(func() {
								uikit.RenderStyledInputSigDynamicPassword(p, "evm-val", valSig, `C:\Program Files\Java\jdk-21`, i18n.T("t_env_modal_value"), func() bool {
									m.modalRev.Track()
									name := nameSig.Get()
									val := valSig.Get()
									if !m.privacyMask() || strings.TrimSpace(val) == "" {
										return false
									}
									if envmgr.IsSensitiveEnvName(name) || privacy.IsSensitiveKeyName(name) {
										return true
									}
									if privacy.IsEndpointKeyName(name) && privacy.IsPrivateEndpoint(val) {
										return true
									}
									return privacy.MaskPath(val) != val || privacy.MaskFreeText(val) != val
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Wrap(true)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "evm-cancel", nil, i18n.T("t_modals_action_cancel"), false, func() {
								m.ws.VarModal.Open = false
								m.modalRev.Bump()
							})
							uikit.RenderPrimaryAction(p, "evm-save", uikit.IconCheck, i18n.T("t_env_modal_btn_save"), func() {
								m.commitEnvVarModal()
							})
						})
					})
				})
		})
	})
}
