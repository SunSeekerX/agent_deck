package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/quickstart/model_fetch"
	"agent_deck/internal/modules/quickstart/relay_dir"
	"github.com/egoist/mygo/ui"
)

// renderQuickstartModule 渲染 5 步新手快速引导主视图（严格全量走 i18n，零裸写中文）
func (m *Module) renderQuickstartModule(c *ui.Context, p uikit.Palette) {
	m.initQuickstartWorkspace()
	m.reconcileQuickstartEndpointEdits()
	qs := &m.state

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().Padding(14, 18, 24, 18).Gap(12).Children(func() {
			// 页头与顶部快捷入口
			ui.Row(c).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
				ui.Column(c).Grow(1).MinWidth(240).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
						ui.Icon(c, uikit.IconSparkle).Size(17, 17).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_quickstart_title")).FontSize(p.FS(16.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					})
					ui.Text(c, i18n.T("t_quickstart_subtitle")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
				})
				if uikit.RenderPillButton(c, p, "qs-import-uri", uikit.IconLink, i18n.T("t_quickstart_btn_import_uri"), false) {
					qs.ImportModal.Open = true
					qs.ImportModal.ErrMsg = ""
				}
				if uikit.RenderPillButton(c, p, "qs-sync-dir", uikit.IconGlobe, i18n.T("t_quickstart_btn_sync_dir"), false) {
					qs.SyncModal.Open = true
					qs.SyncModal.ErrMsg = ""
					if qs.SyncModal.FeedURLDraft == "" {
						qs.SyncModal.FeedURLDraft = m.cfg().RelayDir.FeedURL
					}
				}
				protoLbl := i18n.T("t_quickstart_btn_reg_proto")
				if qs.ProtocolRegDone {
					protoLbl = i18n.T("t_quickstart_btn_proto_ready")
				}
				if uikit.RenderPillButton(c, p, "qs-reg-proto", uikit.IconShield, protoLbl, qs.ProtocolRegDone) {
					m.registerAgentDeckProtocolAction()
				}
			})

			// 5 步横向导航进度条
			m.renderQuickstartStepper(c, p)

			// 当前步骤主内容区
			switch qs.Step {
			case 1:
				m.renderQuickstartStep1(c, p)
			case 2:
				m.renderQuickstartStep2(c, p)
			case 3:
				m.renderQuickstartStep3(c, p)
			case 4:
				m.renderQuickstartStep4(c, p)
			default:
				m.renderQuickstartStep5(c, p)
			}

			// 底部步骤切换条
			m.renderQuickstartFooterNav(c, p)
		})
	})
}

func (m *Module) renderQuickstartStepper(c *ui.Context, p uikit.Palette) {
	qs := &m.state
	steps := []struct {
		num      int
		labelKey string
	}{
		{1, "t_quickstart_step1_short"},
		{2, "t_quickstart_step2_short"},
		{3, "t_quickstart_step3_short"},
		{4, "t_quickstart_step4_short"},
		{5, "t_quickstart_step5_short"},
	}

	ui.Row(c).FillWidth().Padding(2, 2).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
		for idx, st := range steps {
			stCopy := st
			active := qs.Step == stCopy.num
			done := qs.Step > stCopy.num
			btn := ui.ButtonBase(c.Key(fmt.Sprintf("qs-step-%d", stCopy.num))).MinHeight(34).
				Padding(6, 12).Radius(9).AlignItems(ui.Center).Gap(7).Shrink(0).
				Cursor(ui.CursorPointer).Label(i18n.T(stCopy.labelKey))
			if active {
				btn.Background(p.AccentSoft)
			} else if btn.Hovered() {
				btn.Background(p.SurfaceSub)
			}
			btn.Children(func() {
				numBg := p.SurfaceSub
				numFg := p.TextMuted
				if active {
					numBg = p.Accent
					numFg = p.AccentText
				} else if done {
					numBg = p.SuccessSoft
					numFg = p.Success
				}
				ui.Box(c).Size(22, 22).Radius(99).Background(numBg).Center().Shrink(0).Children(func() {
					if done {
						ui.Icon(c, uikit.IconCheck).Size(11.5, 11.5).TextColor(numFg)
					} else {
						ui.Text(c, fmt.Sprintf("%d", stCopy.num)).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(numFg).SingleLine()
					}
				})
				fg := p.TextMuted
				fw := 500
				if active {
					fg = p.Accent
					fw = 700
				} else if done {
					fg = p.Text
					fw = 600
				}
				ui.Text(c, i18n.T(stCopy.labelKey)).FontSize(p.FS(12.5)).FontWeight(p.FW(fw)).TextColor(fg).SingleLine()
			})
			if btn.Clicked() {
				qs.Step = stCopy.num
				if stCopy.num == 2 && !qs.DoctorScanned && !qs.DoctorBusy {
					m.runQuickstartDoctorAsync(true)
				}
			}
			if idx < len(steps)-1 {
				lineCol := p.Divider
				if qs.Step > stCopy.num {
					lineCol = p.Success.Alpha(0.45)
				}
				ui.Box(c).Grow(1).MinWidth(14).Height(1.5).Radius(99).Background(lineCol)
			}
		}
	})
}

func (m *Module) renderQuickstartStep1(c *ui.Context, p uikit.Palette) {
	qs := &m.state
	card := ui.Column(c).FillWidth().Padding(14, 16).Gap(12)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, i18n.T("t_quickstart_step1_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_quickstart_step1_desc")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
		})

		// 目标客户端分类筛选 + 实时检索
		ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(210).Shrink(0).Children(func() {
				uikit.RenderStyledInput(c, p, "qs-target-search", &qs.TargetSearch, i18n.T("t_quickstart_target_search_ph"), i18n.T("t_quickstart_target_search_ph"), false)
			})
			cats := []struct {
				id  string
				key string
			}{
				{"all", "t_quickstart_cat_all"},
				{"featured", "t_quickstart_cat_featured"},
				{"cli", "t_quickstart_cat_cli"},
				{"desktop", "t_quickstart_cat_desktop"},
				{"ide", "t_quickstart_cat_ide"},
			}
			activeCat := qs.TargetCategory
			if activeCat == "" {
				activeCat = "all"
			}
			for _, cat := range cats {
				cCopy := cat
				lbl := i18n.Tf(cCopy.key, i18n.Args{"count": m.quickstartTargetCategoryCount(cCopy.id)})
				if uikit.RenderToggleChip(c, p, "qs-tcat-"+cCopy.id, lbl, activeCat == cCopy.id) {
					qs.TargetCategory = cCopy.id
				}
			}
		})

		// 目标客户端卡片网格（41 款全生态客户端，带官方品牌图标；超过 12 项启用内滚动）
		targets := m.quickstartFilteredTargets()
		renderGrid := func() {
			if len(targets) == 0 {
				ui.Row(c).FillWidth().Padding(14, 14).Radius(9).Background(p.SurfaceSub).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Icon(c, uikit.IconSearch).Size(15, 15).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, i18n.T("t_quickstart_target_empty")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
				})
				return
			}
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Stretch).Children(func() {
				for _, tgt := range targets {
					tCopy := tgt
					selected := qs.TargetID == tCopy.ID
					tile := ui.ButtonBase(c.Key("qs-tgt-"+tCopy.ID)).Grow(1).MinWidth(220).MinHeight(82).
						Padding(9, 12).Radius(10).Justify(ui.Start).AlignItems(ui.Start).
						Cursor(ui.CursorPointer).Label(i18n.T(tCopy.TitleKey))
					if selected {
						tile.Background(p.AccentSoft).Border(1.5, p.Accent)
					} else if tile.Hovered() {
						tile.Background(p.CardHover)
					} else {
						tile.Background(p.SurfaceSub)
					}
					tile.Children(func() {
						ui.Column(c).FillWidth().Gap(5).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
								renderQuickstartTargetIcon(c, p, tCopy.ID, 28)
								fg := p.Text
								if selected {
									fg = p.Accent
								}
								ui.Text(c, i18n.T(tCopy.TitleKey)).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
								renderQuickstartTargetBadge(c, p, tCopy)
							})
							ui.Text(c, i18n.T(tCopy.DescKey)).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).MaxLines(2)
						})
					})
					if tile.Clicked() {
						m.setQuickstartTarget(tCopy.ID)
					}
				}
			})
		}
		if len(targets) > 12 {
			ui.Scroll(c).MaxHeight(284).Children(renderGrid)
		} else {
			renderGrid()
		}

		// 目标运行环境选择（带官方系统/发行版大图标卡片，仅展示支持安全本地/WSL 落盘的环境）
		ui.Box(c).Height(1).FillWidth().Background(p.Divider)
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.Text(c, i18n.T("t_quickstart_env_label")).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
			envs := m.quickstartSelectableEnvs()
			ui.Row(c).FillWidth().Gap(10).Wrap().AlignItems(ui.Stretch).Children(func() {
				for _, e := range envs {
					eCopy := e
					active := qs.EnvID == eCopy.ID || (qs.EnvID == "" && eCopy.IsPrimary)
					m.renderQuickstartEnvCard(c, p, eCopy, active, func() {
						m.setQuickstartEnv(eCopy)
					})
				}
			})
		})

		// Claude Code / 通用模式附带 VS Code 插件同步开关
		if qs.TargetID == "claude" || qs.TargetID == "universal" {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
				if uikit.RenderToggleChip(c, p, "qs-vscode-sync", i18n.T("t_quickstart_sync_vscode_plugin"), qs.SyncVSCodePlugin) {
					qs.SyncVSCodePlugin = !qs.SyncVSCodePlugin
				}
				ui.Text(c, i18n.T("t_quickstart_sync_vscode_hint")).FontSize(p.FS(11.5)).TextColor(p.TextMuted)
			})
		}
	})
}

func renderQuickstartTargetBadge(c *ui.Context, p uikit.Palette, t quickstartTargetMeta) {
	switch t.BadgeKind {
	case "recommended":
		uikit.RenderBadge(c, p, p.Card, p.Accent, i18n.T("t_onboarding_recommended"))
	case "desktop":
		uikit.RenderBadge(c, p, p.Card, p.TextSecondary, i18n.T("t_quickstart_badge_desktop"))
	case "ide":
		uikit.RenderBadge(c, p, p.Card, p.TextSecondary, i18n.T("t_quickstart_badge_ide"))
	case "extension":
		uikit.RenderBadge(c, p, p.Card, p.TextSecondary, i18n.T("t_quickstart_badge_extension"))
	case "manual":
		uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_manual"))
	}
}

func renderQuickstartTargetIcon(c *ui.Context, p uikit.Palette, targetID string, boxSize float32) {
	id := strings.ToLower(strings.TrimSpace(targetID))
	switch id {
	case "codex_desktop":
		uikit.RenderAgentIcon(c, p, "codex", boxSize)
	case "universal":
		radius := max(float32(6), boxSize*0.26)
		ui.Box(c).Size(boxSize, boxSize).Radius(radius).Background(p.AccentSoft).Center().Shrink(0).Children(func() {
			ui.Icon(c, uikit.IconLayers).Size(boxSize*0.58, boxSize*0.58).TextColor(p.Accent)
		})
	default:
		uikit.RenderAgentIcon(c, p, id, boxSize)
	}
}

func (m *Module) renderQuickstartEnvCard(c *ui.Context, p uikit.Palette, env envscan.Environment, active bool, onClick func()) {
	card := ui.ButtonBase(c.Key("qs-env-"+env.ID)).Grow(1).MinWidth(215).MinHeight(58).
		Padding(10, 12).Radius(10).AlignItems(ui.Center).Justify(ui.Start).Gap(10).
		Cursor(ui.CursorPointer).Label(env.Label)
	if active {
		card.Background(p.AccentSoft).Border(1.5, p.Accent)
	} else if card.Hovered() {
		card.Background(p.CardHover)
	} else {
		card.Background(p.SurfaceSub)
	}

	fg := p.Text
	iconTint := p.TextSecondary
	iconBg := p.SurfaceSub
	if active {
		fg = p.Accent
		iconTint = p.Accent
		iconBg = p.Card
	}
	sub := strings.TrimSpace(env.HomeDir)
	if env.Kind == envscan.KindSSH && strings.TrimSpace(env.SSHHost) != "" {
		sub = env.SSHHost
	} else if sub == "" && env.OSPrettyName != "" {
		sub = env.OSPrettyName
	}

	card.Children(func() {
		ui.Box(c).Size(36, 36).Radius(9).Background(iconBg).Center().Shrink(0).Children(func() {
			if env.Kind == envscan.KindSSH {
				ui.Icon(c, uikit.IconSSH).Size(20, 20).TextColor(iconTint).Shrink(0)
			} else {
				uikit.RenderOSIcon(c, p, m.resolveEnvOSFamily(env.ID, env.Label), 22, iconTint)
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, env.Label).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
				if active {
					ui.Icon(c, uikit.IconCheck).Size(14, 14).TextColor(p.Accent).Shrink(0)
				}
			})
			if sub != "" {
				ui.Text(c, uikit.TruncateText(sub, 34)).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
			}
		})
	})
	if card.Clicked() && onClick != nil {
		onClick()
	}
}

func (m *Module) renderQuickstartStep2(c *ui.Context, p uikit.Palette) {
	qs := &m.state
	dr := qs.Doctor

	card := ui.Column(c).FillWidth().Padding(14, 16).Gap(12)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
				ui.Text(c, i18n.T("t_quickstart_step2_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_quickstart_step2_desc")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
			})
			if envDoc, ok := m.envDoctor(); ok {
				if uikit.RenderPillButton(c, p, "qs-open-env-doctor", uikit.IconEnv, i18n.T("t_env_tab_preflight"), false) {
					envDoc.OpenAgentDoctor(qs.TargetID)
				}
			}
			if uikit.RenderPillButton(c, p, "qs-doc-rescan", uikit.IconRefresh, i18n.T("t_quickstart_btn_rescan"), false) {
				m.runQuickstartDoctorAsync(true)
			}
			if dr.SafeFixCount > 0 {
				if uikit.RenderPrimaryAction(c, p, "qs-doc-fix-all", uikit.IconBolt, i18n.Tf("t_quickstart_btn_fix_all_safe", i18n.Args{"count": dr.SafeFixCount})) {
					m.fixAllSafeQuickstartIssuesAsync()
				}
			}
		})

		if qs.DoctorBusy || qs.DoctorFixing {
			uikit.RenderBusyLoadingCard(c, p, "qs-doctor-busy", i18n.T("t_quickstart_doctor_scanning"), i18n.T("t_quickstart_step2_desc"), "", "", false, 0, "", nil)
		}

		// 体检条目列表
		if len(dr.Checks) == 0 && !qs.DoctorBusy {
			ui.Row(c).Padding(12, 14).Radius(9).Background(p.SurfaceSub).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Icon(c, uikit.IconShield).Size(15, 15).TextColor(p.Accent).Shrink(0)
				ui.Text(c, i18n.T("t_quickstart_doctor_click_scan")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
			})
		} else {
			ui.Column(c).Gap(6).Children(func() {
				for idx, chk := range dr.Checks {
					cCopy := chk
					stBg := p.SuccessSoft
					stFg := p.Success
					stLbl := i18n.T("t_quickstart_status_ok")
					row := ui.Row(c.Key(fmt.Sprintf("qs-chk-%d-%s", idx, cCopy.ID))).FillWidth().Padding(10, 12).Radius(9).
						Background(p.SurfaceSub).AlignItems(ui.Center).Gap(10).Wrap()
					switch cCopy.Severity {
					case doctorError:
						stBg = p.DangerSoft
						stFg = p.Danger
						stLbl = i18n.T("t_quickstart_status_error")
						row.Border(1, p.Danger.Alpha(0.35))
					case doctorWarn:
						stBg = p.WarningSoft
						stFg = p.Warning
						stLbl = i18n.T("t_quickstart_status_warn")
						row.Border(1, p.Warning.Alpha(0.35))
					}
					row.Children(func() {
						uikit.RenderBadge(c, p, stBg, stFg, stLbl)
						ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
								ui.Text(c, cCopy.Title).FontSize(p.FS(12.5)).FontWeight(p.FW(600)).TextColor(p.Text)
								if cCopy.RequiresUAC {
									uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_uac"))
								}
							})
							ui.Text(c, cCopy.Detail).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
						})
						if cCopy.FixKind != fixNone && cCopy.FixKind != fixCleanEnvConflicts {
							btnLbl := cCopy.FixLabel
							if btnLbl == "" {
								btnLbl = i18n.T("t_quickstart_btn_fix_item")
							}
							if uikit.RenderPillButton(c, p, fmt.Sprintf("qs-fix-%d-%s", idx, cCopy.ID), uikit.IconBolt, btnLbl, false) {
								m.applyQuickstartDoctorFixAsync(cCopy)
							}
						}
					})
				}
			})
		}

		// 若检出相关环境变量，支持逐项勾选清理 / 保留或永久忽略（严格遵循写前透明与尊重用户自配）
		if len(dr.Conflicts) > 0 {
			selectedList := m.selectedQuickstartConflicts()
			selCount := len(selectedList)
			selNeedsUAC := false
			for _, sc := range selectedList {
				if sc.RequiresUAC {
					selNeedsUAC = true
					break
				}
			}
			ui.Column(c).FillWidth().Padding(11, 13).Radius(10).Background(p.SurfaceSub).Gap(8).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_quickstart_conflicts_preview_title")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1).MinWidth(200)
					if len(dr.Conflicts) > 1 {
						if selCount < len(dr.Conflicts) {
							if uikit.RenderPillButton(c, p, "qs-cf-all", uikit.IconCheck, i18n.T("t_quickstart_conflicts_select_all"), false) {
								m.setAllQuickstartConflictsSelected(true)
							}
						}
						if selCount > 0 {
							if uikit.RenderPillButton(c, p, "qs-cf-none", nil, i18n.T("t_quickstart_conflicts_keep_all"), false) {
								m.setAllQuickstartConflictsSelected(false)
							}
						}
					}
					if selCount > 0 {
						if selNeedsUAC {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_uac"))
						}
						if uikit.RenderPrimaryAction(c, p, "qs-clean-sel-env", uikit.IconBolt, i18n.Tf("t_quickstart_btn_clean_selected", i18n.Args{"count": selCount})) {
							m.cleanSelectedQuickstartConflictsAsync()
						}
					}
				})
				ui.Column(c).FillWidth().Gap(5).Children(func() {
					for idx, cf := range dr.Conflicts {
						cfCopy := cf
						checked := m.isQuickstartConflictSelected(cfCopy)
						ui.Row(c.Key(fmt.Sprintf("qs-cf-row-%d-%s", idx, cfCopy.Name))).FillWidth().Padding(7, 10).Radius(8).
							Background(p.Card).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
							chipLbl := i18n.T("t_quickstart_conflict_keep")
							if checked {
								chipLbl = i18n.T("t_quickstart_conflict_will_clean")
							}
							if uikit.RenderToggleChip(c, p, fmt.Sprintf("qs-cf-sel-%d-%s", idx, cfCopy.Name), chipLbl, checked) {
								m.toggleQuickstartConflict(cfCopy)
							}
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, string(cfCopy.Scope))
							if cfCopy.IsPreference {
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_quickstart_conflict_tag_pref"))
							} else {
								uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_conflict_tag_risk"))
							}
							if cfCopy.RequiresUAC {
								uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_uac"))
							}
							ui.Text(c, cfCopy.Name+" = "+cfCopy.MaskedValue).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Grow(1).MinWidth(180).Direction(ui.LeftToRight)
							if uikit.RenderPillButton(c, p, fmt.Sprintf("qs-cf-ign-%d-%s", idx, cfCopy.Name), uikit.IconCheck, i18n.T("t_quickstart_conflict_btn_ignore"), false) {
								m.ignoreQuickstartEnvVar(cfCopy.Name)
							}
						})
					}
				})
			})
		}

		// 已永久忽略的环境变量支持随时一键恢复检测
		ignoredVars := m.cfg().IgnoredDoctorEnvVars
		if len(ignoredVars) > 0 {
			ui.Row(c).FillWidth().Padding(9, 12).Radius(9).Background(p.SurfaceSub).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Text(c, i18n.T("t_quickstart_conflicts_ignored_title")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				for idx, name := range ignoredVars {
					nCopy := name
					if uikit.RenderPillButton(c, p, fmt.Sprintf("qs-cf-unign-%d-%s", idx, nCopy), uikit.IconRefresh, i18n.Tf("t_quickstart_conflict_btn_restore", i18n.Args{"name": nCopy}), false) {
						m.unignoreQuickstartEnvVar(nCopy)
					}
				}
			})
		}
	})
}

func (m *Module) renderQuickstartStep3(c *ui.Context, p uikit.Palette) {
	qs := &m.state
	env := m.quickstartActiveEnv()
	meta := m.quickstartTargetMetaByID(qs.TargetID)
	installed, version, loc := m.quickstartTargetInstallStatus()
	plan := buildRecommendedInstallPlan(qs.TargetID, env, qs.PreferChinaMirror)

	card := ui.Column(c).FillWidth().Padding(14, 16).Gap(12)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
				ui.Text(c, i18n.T("t_quickstart_step3_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_quickstart_step3_desc")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
			})
			if uikit.RenderPillButton(c, p, "qs-recheck-inst", uikit.IconRefresh, i18n.T("t_quickstart_btn_recheck"), false) {
				m.runQuickstartDoctorAsync(false)
				if agentPort, ok := m.agentRuntime(); ok {
					agentPort.RefreshAgents()
				} else if m.host != nil {
					m.host.RefreshAll()
				}
			}
		})

		// 当前安装状态卡
		stBg := p.WarningSoft
		stFg := p.Warning
		stText := i18n.T("t_quickstart_not_installed")
		if installed {
			stBg = p.SuccessSoft
			stFg = p.Success
			stText = i18n.T("t_quickstart_installed")
		}
		ui.Row(c).FillWidth().Padding(11, 14).Radius(10).Background(p.SurfaceSub).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
			renderQuickstartTargetIcon(c, p, qs.TargetID, 32)
			uikit.RenderBadge(c, p, stBg, stFg, stText)
			ui.Column(c).Grow(1).MinWidth(200).Gap(2).Children(func() {
				title := i18n.T(meta.TitleKey)
				if version != "" {
					title += " · " + version
				}
				ui.Text(c, title).FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
				if loc != "" {
					ui.Text(c, loc).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight)
				}
			})
			if !plan.IsDesktop {
				if uikit.RenderToggleChip(c, p, "qs-mirror-cn", i18n.T("t_quickstart_use_cn_mirror"), qs.PreferChinaMirror) {
					qs.PreferChinaMirror = !qs.PreferChinaMirror
					qs.MirrorTouched = true
				}
			}
		})

		// 推荐安装命令区
		if plan.InstallCmd != "" {
			ui.Column(c).FillWidth().Padding(11, 13).Radius(9).Background(p.SurfaceSub).Border(1, p.Border).Gap(8).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Text(c, i18n.T("t_quickstart_install_cmd_label")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
					if plan.UsesMirror {
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_quickstart_mirror_cn"))
					}
					ui.Spacer(c)
					uikit.RenderCopyPillButton(c, p, "qs-inst-copy", i18n.T("t_common_copy"), i18n.T("t_quickstart_install_cmd_label"), plan.InstallCmd, m.copyTextToClipboard)
				})
				ui.Box(c).FillWidth().Padding(8, 10).Radius(7).Background(p.Card).Border(1, p.Border).Children(func() {
					ui.Text(c, plan.InstallCmd).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
				})
				ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
					if uikit.RenderPrimaryAction(c, p, "qs-run-install", uikit.IconTerminal, i18n.T("t_quickstart_btn_install_terminal")) {
						m.runQuickstartTerminalCommand(i18n.T(meta.TitleKey), plan.InstallCmd)
					}
					if installed && plan.UpgradeCmd != "" {
						if uikit.RenderPillButton(c, p, "qs-run-upgrade", uikit.IconDownload, i18n.T("t_quickstart_btn_upgrade_terminal"), false) {
							m.runQuickstartTerminalCommand(i18n.T(meta.TitleKey), plan.UpgradeCmd)
						}
					}
					if plan.StoreURL != "" {
						if uikit.RenderPillButton(c, p, "qs-open-store", uikit.IconExternalLink, i18n.T("t_quickstart_btn_open_store"), false) {
							m.openExternalURL(i18n.T(meta.TitleKey), plan.StoreURL)
						}
					}
					if plan.DownloadURL != "" {
						if uikit.RenderPillButton(c, p, "qs-open-dl", uikit.IconGlobe, i18n.T("t_quickstart_btn_open_download"), false) {
							m.openExternalURL(i18n.T(meta.TitleKey), plan.DownloadURL)
						}
					}
				})
			})
		} else if plan.DownloadURL != "" {
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				if uikit.RenderPrimaryAction(c, p, "qs-open-dl-only", uikit.IconExternalLink, i18n.T("t_quickstart_btn_open_download")) {
					m.openExternalURL(i18n.T(meta.TitleKey), plan.DownloadURL)
				}
			})
		}

		// 若为桌面版特别提示
		if qs.TargetID == "codex_desktop" {
			ui.Text(c, i18n.T("t_quickstart_codex_desktop_note")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
		} else if qs.TargetID == "claude_desktop" {
			ui.Text(c, i18n.T("t_quickstart_claude_desktop_note")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
		}
	})
}

func (m *Module) renderQuickstartStep4(c *ui.Context, p uikit.Palette) {
	qs := &m.state

	// 1. 内置精选主流中转站目录卡片
	dirCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
	uikit.StyleCard(dirCard, p, false, false).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
				ui.Text(c, i18n.T("t_quickstart_relaydir_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_quickstart_relaydir_clean_note")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
			})
			if gw, ok := m.gatewayRuntime(); ok && gw.Running() && strings.TrimSpace(gw.Addr()) != "" {
				if uikit.RenderPillButton(c, p, "qs-use-local-gw", uikit.IconGateway, i18n.T("t_gateway_copy_addr"), false) {
					m.useLocalGatewayEndpoint()
				}
			}
			if qs.SelectedRelayID != "" {
				probeLbl := i18n.T("t_quickstart_btn_probe_lines")
				if qs.LineProbing {
					probeLbl = i18n.T("t_quickstart_probing")
				}
				if uikit.RenderPillButton(c, p, "qs-probe-lines", uikit.IconNetwork, probeLbl, false) {
					m.probeQuickstartRelayLinesAsync()
				}
			}
			if uikit.RenderPillButton(c, p, "qs-dir-manage", uikit.IconDownload, i18n.T("t_quickstart_btn_sync_dir"), false) {
				qs.SyncModal.Open = true
				qs.SyncModal.ErrMsg = ""
			}
		})

		// 搜索 + 分类筛选
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Column(c).Width(220).Shrink(0).Children(func() {
				uikit.RenderStyledInput(c, p, "qs-relay-search", &qs.RelaySearch, i18n.T("t_quickstart_relay_search_placeholder"), i18n.T("t_quickstart_relay_search_placeholder"), false)
			})
			cats := []struct {
				id  string
				key string
			}{
				{"", "t_relaydir_cat_all"},
				{string(relaydir.TierFeaturedEcosystem), "t_relaydir_cat_ecosystem"},
				{string(relaydir.TierRelayVerified), "t_relaydir_cat_verified"},
				{string(relaydir.TierCNCloud), "t_relaydir_cat_cn_cloud"},
				{string(relaydir.TierOfficial), "t_relaydir_cat_official"},
				{"self_hosted", "t_relaydir_cat_self_hosted"},
				{string(relaydir.TierCommunity), "t_relaydir_cat_community"},
			}
			for _, cat := range cats {
				cCopy := cat
				if uikit.RenderToggleChip(c, p, "qs-rcat-"+cCopy.id, i18n.T(cCopy.key), qs.RelayTierFilter == cCopy.id) {
					qs.RelayTierFilter = cCopy.id
				}
			}
		})

		// 站点卡片列表（带官方 Favicon 图标，默认展示完整 3 行并支持内滚动）
		entries := m.quickstartFilteredRelays()
		ui.Scroll(c).MaxHeight(382).Children(func() {
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Stretch).Children(func() {
				for _, e := range entries {
					eCopy := e
					selected := qs.SelectedRelayID == eCopy.ID
					box := ui.Column(c.Key("qs-rel-"+eCopy.ID)).Grow(1).MinWidth(244).Padding(9, 11).Radius(10).Gap(5)
					if selected {
						box.Background(p.AccentSoft).Border(1.5, p.Accent)
					} else {
						box.Background(p.SurfaceSub)
					}
					box.Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
							m.renderRelayIcon(c, p, eCopy, 28)
							fg := p.Text
							if selected {
								fg = p.Accent
							}
							ui.Text(c, eCopy.Name).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(fg).Grow(1).MinWidth(0).SingleLine()
							uikit.RenderBadge(c, p, p.Card, p.TextSecondary, relayTierLabel(eCopy))
							if eCopy.IsSponsor {
								uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_relaydir_badge_sponsor"))
							}
						})
						if desc := eCopy.EffectiveDescription(m.effectiveLocale()); desc != "" {
							ui.Text(c, desc).FontSize(p.FS(11)).TextColor(p.TextSecondary).MaxLines(2)
						}
						ui.Spacer(c)
						ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
							selLbl := i18n.T("t_quickstart_btn_select_relay")
							if selected {
								selLbl = i18n.T("t_quickstart_btn_selected")
							}
							if uikit.RenderPillButton(c, p, "qs-sel-"+eCopy.ID, uikit.IconCheck, selLbl, selected) {
								m.selectQuickstartRelay(eCopy)
							}
							if eCopy.APIKeyURL != "" || eCopy.Homepage != "" {
								urlTarget := eCopy.APIKeyURL
								if urlTarget == "" {
									urlTarget = eCopy.Homepage
								}
								if uikit.RenderPillButton(c, p, "qs-key-"+eCopy.ID, uikit.IconExternalLink, i18n.T("t_quickstart_btn_get_key"), false) {
									m.openExternalURL(eCopy.Name, urlTarget)
								}
							}
						})
					})
				}
			})
		})

		// 若存在线路测速结果，展示可一键切换的延迟胶囊
		if len(qs.LineResults) > 0 {
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("t_quickstart_lines_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
				for idx, lr := range qs.LineResults {
					lCopy := lr
					lbl := fmt.Sprintf("%s · %dms", uikit.TruncateText(lCopy.URL, 36), lCopy.LatencyMs)
					if !lCopy.Reachable {
						lbl = uikit.TruncateText(lCopy.URL, 30) + " · " + i18n.T("t_quickstart_line_timeout")
					}
					if uikit.RenderToggleChip(c, p, fmt.Sprintf("qs-line-%d", idx), lbl, strings.EqualFold(qs.BaseURL, lCopy.URL)) {
						m.applyQuickstartSelectedLineURL(lCopy.URL)
					}
				}
			})
		}
	})

	// 2. Endpoint + API Key + 实时拉取模型与余额/分组识别卡片
	formCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
	uikit.StyleCard(formCard, p, false, false).Children(func() {
		ui.Text(c, i18n.T("t_quickstart_key_section_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text)

		ui.Row(c).Gap(10).Wrap().AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).MinWidth(260).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_quickstart_field_base_url"), "")
				uikit.RenderStyledInput(c, p, "qs-base-url", &qs.BaseURL, "https://...", i18n.T("t_quickstart_field_base_url"), false)
			})
			ui.Column(c).Grow(1).MinWidth(260).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_quickstart_field_api_key"), "")
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						uikit.RenderStyledInput(c, p, "qs-api-key", &qs.APIKey, "sk-...", i18n.T("t_quickstart_field_api_key"), !qs.ShowAPIKey)
					})
					visLbl := i18n.T("t_heatmap_btn_show_token")
					if qs.ShowAPIKey {
						visLbl = i18n.T("t_heatmap_btn_hide_token")
					}
					if uikit.RenderPillButton(c, p, "qs-key-vis", uikit.IconEye, visLbl, false) {
						qs.ShowAPIKey = !qs.ShowAPIKey
					}
				})
			})
			fetchLbl := i18n.T("t_quickstart_btn_fetch_models")
			if qs.FetchingModels {
				fetchLbl = i18n.T("t_quickstart_fetching_models")
			}
			if uikit.RenderPrimaryAction(c, p, "qs-fetch-models", uikit.IconSparkle, fetchLbl) {
				m.fetchQuickstartModelsAndInspectAsync()
			}
		})
		m.reconcileQuickstartEndpointEdits()

		// 模型拉取失败时醒目展示错误原因卡片
		if qs.FetchErr != "" {
			ui.Row(c).FillWidth().Padding(9, 12).Gap(8).Radius(9).AlignItems(ui.Center).
				Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.38)).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(15, 15).TextColor(p.Danger).Shrink(0)
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, i18n.T("t_quickstart_models_fetch_failed")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Danger)
					ui.Text(c, qs.FetchErr).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
				})
				if uikit.RenderPillButton(c, p, "qs-fetch-err-dismiss", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
					qs.FetchErr = ""
				}
			})
		}

		// 若查到余额、分组或国内加速专线，实时展示
		if qs.InspectResult != nil && (qs.InspectResult.Balance.Supported || len(qs.InspectResult.Groups) > 0 || quickstartInspectHasAccRoute(qs.InspectResult)) {
			ins := qs.InspectResult
			balStr := formatBalanceDisplay(ins.Balance)
			hasAcc := quickstartInspectHasAccRoute(ins)
			ui.Column(c).FillWidth().Padding(10, 12).Radius(9).Background(p.SuccessSoft).Border(1, p.Success.Alpha(0.35)).Gap(6).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					uikit.RenderBadge(c, p, p.Card, p.Success, string(ins.Adapter))
					if balStr != "" {
						ui.Text(c, i18n.Tf("t_quickstart_inspect_balance", i18n.Args{"balance": balStr})).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
					}
					if ins.Balance.ExpireAt != "" {
						ui.Text(c, i18n.Tf("t_quickstart_inspect_expires", i18n.Args{"date": ins.Balance.ExpireAt})).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
					}
					if ins.Balance.InvalidReason != "" {
						ui.Text(c, ins.Balance.InvalidReason).FontSize(p.FS(11.5)).TextColor(p.Warning)
					}
					if hasAcc {
						ui.Spacer(c)
						if uikit.RenderToggleChip(c, p, "qs-acc-route", i18n.T("t_quickstart_acc_route_chip"), qs.UseAccRoute) {
							m.toggleQuickstartAccRoute()
						}
					}
				})
				if len(ins.Groups) > 0 {
					ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_quickstart_inspect_groups")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
						if ins.UnifiedBaseURL != "" || ins.UnifiedAccURL != "" {
							if uikit.RenderToggleChip(c, p, "qs-grp-common", i18n.T("t_quickstart_group_unified"), qs.SelectedGroup == "" || qs.SelectedGroup == "common") {
								ep := quickstartGroupEndpointURL(ins, "common", qs.TargetID, qs.UseAccRoute)
								m.applyQuickstartGroupURL("common", ep)
							}
						}
						for _, grp := range ins.Groups {
							gCopy := grp
							// Claude Desktop 3P 严格自动跳过仅限 Claude Code 的分组
							if qs.TargetID == "claude_desktop" && gCopy.ClaudeCodeOnly {
								continue
							}
							lbl := gCopy.Name
							if lbl == "" {
								lbl = gCopy.ID
							}
							if uikit.RenderToggleChip(c, p, "qs-grp-"+gCopy.ID, lbl, qs.SelectedGroup == gCopy.ID) {
								chosenEP := quickstartGroupEndpointURL(ins, gCopy.ID, qs.TargetID, qs.UseAccRoute)
								m.applyQuickstartGroupURL(gCopy.ID, chosenEP)
							}
						}
					})
				}
			})
		}

		// 模型选择区（实时模型胶囊 + 手填自定义模型）
		ui.Row(c).Gap(10).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(220).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_quickstart_field_model"), "")
				uikit.RenderStyledInput(c, p, "qs-model-inp", &qs.Model, "claude-sonnet-4-5-20250929", i18n.T("t_quickstart_field_model"), false)
			})
			if qs.TargetID == "claude" || qs.TargetID == "vscode_claude" || qs.TargetID == "crush" || qs.TargetID == "kilocode" || qs.TargetID == "universal" {
				ui.Column(c).Grow(1).MinWidth(220).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_quickstart_field_fast_model"), "")
					uikit.RenderStyledInput(c, p, "qs-fast-model-inp", &qs.FastModel, "claude-haiku-4-5-20251001", i18n.T("t_quickstart_field_fast_model"), false)
				})
			}
			if qs.TargetID == "universal" {
				ui.Column(c).Grow(1).MinWidth(200).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_quickstart_field_codex_model"), "")
					uikit.RenderStyledInput(c, p, "qs-codex-model-inp", &qs.CodexModel, "gpt-5.4", i18n.T("t_quickstart_field_codex_model"), false)
				})
				ui.Column(c).Grow(1).MinWidth(200).Gap(4).Children(func() {
					uikit.RenderFieldLabel(c, p, i18n.T("t_quickstart_field_gemini_model"), "")
					uikit.RenderStyledInput(c, p, "qs-gemini-model-inp", &qs.GeminiModel, "gemini-2.5-pro", i18n.T("t_quickstart_field_gemini_model"), false)
				})
			}
		})

		if qs.FetchResult != nil && (len(qs.FetchResult.Models) > 0 || qs.FetchResult.FilteredNonChat > 0) {
			ui.Column(c).Gap(6).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
					ui.Text(c, i18n.Tf("t_quickstart_fetched_models_count", i18n.Args{"count": len(qs.FetchResult.Models)})).
						FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary)
					ui.Column(c).Width(200).Shrink(0).Children(func() {
						uikit.RenderStyledInput(c, p, "qs-model-filter", &qs.ModelSearch, i18n.T("t_quickstart_model_filter_placeholder"), i18n.T("t_quickstart_model_filter_placeholder"), false)
					})
					nonChatLbl := i18n.T("t_quickstart_include_non_chat")
					if !qs.IncludeNonChat && qs.FetchResult.FilteredNonChat > 0 {
						nonChatLbl = i18n.Tf("t_quickstart_include_non_chat_count", i18n.Args{"count": qs.FetchResult.FilteredNonChat})
					}
					if uikit.RenderToggleChip(c, p, "qs-inc-nonchat", nonChatLbl, qs.IncludeNonChat) {
						qs.IncludeNonChat = !qs.IncludeNonChat
						if strings.TrimSpace(qs.BaseURL) != "" && strings.TrimSpace(qs.APIKey) != "" {
							m.fetchQuickstartModelsAndInspectAsync()
						}
					}
				})
				q := strings.ToLower(strings.TrimSpace(qs.ModelSearch))
				matchedModels := make([]modelfetch.ModelInfo, 0, len(qs.FetchResult.Models))
				for _, modInfo := range qs.FetchResult.Models {
					if q != "" && !strings.Contains(strings.ToLower(modInfo.ID), q) {
						continue
					}
					matchedModels = append(matchedModels, modInfo)
				}
				limit := len(matchedModels)
				if !qs.ModelsExpanded && limit > 24 {
					limit = 24
				}
				ui.Row(c).Gap(6).Wrap().Children(func() {
					for i := 0; i < limit; i++ {
						mCopy := matchedModels[i]
						if uikit.RenderToggleChip(c, p, "qs-m-"+mCopy.ID, mCopy.ID, qs.Model == mCopy.ID) {
							qs.Model = mCopy.ID
						}
					}
					if len(matchedModels) > 24 {
						if !qs.ModelsExpanded {
							if uikit.RenderPillButton(c, p, "qs-m-expand", uikit.IconChevronDown, i18n.Tf("t_quickstart_models_expand_all", i18n.Args{"count": len(matchedModels) - 24}), false) {
								qs.ModelsExpanded = true
							}
						} else {
							if uikit.RenderPillButton(c, p, "qs-m-collapse", uikit.IconArrowUp, i18n.T("t_quickstart_models_collapse"), false) {
								qs.ModelsExpanded = false
							}
						}
					}
				})
			})
		}

		// 可折叠高级配置项 + 一键复制分享链接
		advLbl := i18n.T("t_quickstart_btn_show_advanced")
		if qs.ShowAdvanced {
			advLbl = i18n.T("t_quickstart_btn_hide_advanced")
		}
		ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
			if uikit.RenderPillButton(c, p, "qs-adv-toggle", uikit.IconSliders, advLbl, qs.ShowAdvanced) {
				qs.ShowAdvanced = !qs.ShowAdvanced
			}
			if strings.TrimSpace(qs.BaseURL) != "" {
				if uikit.RenderPillButton(c, p, "qs-copy-share", uikit.IconLink, i18n.T("t_quickstart_btn_copy_share_link"), false) {
					m.copyQuickstartShareLink()
				}
			}
		})
		if qs.ShowAdvanced {
			ui.Column(c).FillWidth().Padding(10, 12).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).Gap(8).Children(func() {
				if qs.TargetID == "claude" || qs.TargetID == "vscode_claude" || qs.TargetID == "universal" {
					ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_quickstart_adv_claude_auth")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
						if uikit.RenderToggleChip(c, p, "qs-auth-tok", "ANTHROPIC_AUTH_TOKEN", qs.ClaudeAuthMode != "api_key") {
							qs.ClaudeAuthMode = "auth_token"
						}
						if uikit.RenderToggleChip(c, p, "qs-auth-key", "ANTHROPIC_API_KEY", qs.ClaudeAuthMode == "api_key") {
							qs.ClaudeAuthMode = "api_key"
						}
						if uikit.RenderToggleChip(c, p, "qs-no-1m", i18n.T("t_quickstart_adv_disable_1m"), qs.DisableClaude1M) {
							qs.DisableClaude1M = !qs.DisableClaude1M
						}
					})
				}
				if qs.TargetID == "codex" || qs.TargetID == "codex_desktop" || qs.TargetID == "universal" {
					ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, i18n.T("t_quickstart_adv_codex_reasoning")).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text)
						for _, ef := range []string{"low", "medium", "high"} {
							efCopy := ef
							if uikit.RenderToggleChip(c, p, "qs-ef-"+efCopy, efCopy, qs.CodexReasoning == efCopy) {
								qs.CodexReasoning = efCopy
							}
						}
					})
				}
			})
		}
	})
	m.reconcileQuickstartEndpointEdits()
}

func (m *Module) renderQuickstartStep5(c *ui.Context, p uikit.Palette) {
	qs := &m.state
	req := m.buildQuickstartApplyRequest()
	paths := registry.PreviewQuickstartTargetPaths(req)
	guide := registry.BuildQuickstartManualGuide(req)

	card := ui.Column(c).FillWidth().Padding(14, 16).Gap(12)
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, i18n.T("t_quickstart_step5_title")).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
			ui.Text(c, i18n.T("t_quickstart_step5_desc")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
		})

		// 配置摘要预览
		ui.Column(c).FillWidth().Padding(12, 14).Radius(10).Background(p.SurfaceSub).Gap(7).Children(func() {
			ui.Row(c).Gap(10).Wrap().AlignItems(ui.Center).Children(func() {
				renderQuickstartTargetIcon(c, p, qs.TargetID, 26)
				ui.Text(c, i18n.T("t_quickstart_summary_target")+": "+i18n.T(m.quickstartTargetMetaByID(qs.TargetID).TitleKey)).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
				ui.Text(c, i18n.T("t_quickstart_field_model")+": "+qs.Model).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Accent).Direction(ui.LeftToRight)
			})
			if qs.TargetID == "universal" {
				ui.Text(c, "Claude: "+req.ClaudeBaseURL).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
				ui.Text(c, "Codex: "+req.CodexBaseURL).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
				ui.Text(c, "Gemini: "+req.GeminiBaseURL).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
			} else {
				ui.Text(c, i18n.T("t_quickstart_field_base_url")+": "+req.BaseURL).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
			}
			ui.Text(c, i18n.T("t_quickstart_field_api_key")+": "+uikit.MaskSecret(qs.APIKey)).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
			ui.Box(c).Height(1).FillWidth().Background(p.Divider)

			if guide.IsManualOnly {
				ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_quickstart_badge_manual"))
					ui.Text(c, i18n.T("t_quickstart_manual_section_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
				})
				if guide.MenuPath != "" {
					ui.Text(c, i18n.T("t_quickstart_manual_menu_label")+": "+guide.MenuPath).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				}
				renderManualCopyRow := func(key, label, displayVal, copyVal string) {
					ui.Row(c).FillWidth().Padding(7, 10).Radius(8).Background(p.Card).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Text(c, label).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.TextSecondary).MinWidth(110)
						ui.Text(c, displayVal).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Grow(1).MinWidth(180).Direction(ui.LeftToRight)
						uikit.RenderCopyPillButton(c, p, key, i18n.T("t_common_copy"), label, copyVal, m.copyTextToClipboard)
					})
				}
				if guide.BaseURL != "" {
					renderManualCopyRow("qs-man-url", i18n.T("t_quickstart_field_base_url"), guide.BaseURL, guide.BaseURL)
				}
				if strings.TrimSpace(qs.APIKey) != "" {
					renderManualCopyRow("qs-man-key", i18n.T("t_quickstart_field_api_key"), uikit.MaskSecret(qs.APIKey), strings.TrimSpace(qs.APIKey))
				}
				if guide.Model != "" {
					renderManualCopyRow("qs-man-model", i18n.T("t_quickstart_field_model"), guide.Model, guide.Model)
				}
				if guide.EnvSnippet != "" {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, i18n.T("t_quickstart_manual_env_label")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
						uikit.RenderCopyPillButton(c, p, "qs-man-env", i18n.T("t_common_copy"), i18n.T("t_quickstart_manual_env_label"), guide.EnvSnippet, m.copyTextToClipboard)
					})
					ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.Card).Children(func() {
						ui.Text(c, guide.EnvSnippet).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
					})
				}
			} else {
				ui.Text(c, i18n.T("t_quickstart_files_to_write")).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text)
				for _, fp := range paths {
					ui.Text(c, fp).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextSecondary).Direction(ui.LeftToRight)
				}
				if guide.EnvSnippet != "" {
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, i18n.T("t_quickstart_manual_extra_label")+": "+guide.MenuPath).FontSize(p.FS(11.5)).FontWeight(p.FW(600)).TextColor(p.Text).Grow(1)
						uikit.RenderCopyPillButton(c, p, "qs-ext-env", i18n.T("t_common_copy"), i18n.T("t_quickstart_manual_extra_label"), guide.EnvSnippet, m.copyTextToClipboard)
					})
					ui.Box(c).FillWidth().Padding(8, 10).Radius(8).Background(p.Card).Children(func() {
						ui.Text(c, guide.EnvSnippet).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.Text).Direction(ui.LeftToRight)
					})
				}
			}
		})

		// 主操作按钮组：安全落盘（文件型客户端） + 连通探活 + Claude Desktop 1P 还原
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			probeLbl := i18n.T("t_quickstart_btn_probe_conn")
			if qs.Probing {
				probeLbl = i18n.T("t_quickstart_probing")
			}
			if !guide.IsManualOnly {
				saveLbl := i18n.T("t_quickstart_btn_save_config")
				if qs.Saving {
					saveLbl = i18n.T("t_quickstart_saving")
				}
				if uikit.RenderPrimaryAction(c, p, "qs-save-cfg", uikit.IconCheck, saveLbl) {
					m.applyQuickstartConfigAsync()
				}
				if uikit.RenderPillButton(c, p, "qs-probe-conn", uikit.IconBolt, probeLbl, false) {
					m.probeQuickstartConnectionAsync()
				}
			} else {
				if uikit.RenderPrimaryAction(c, p, "qs-probe-conn", uikit.IconBolt, probeLbl) {
					m.probeQuickstartConnectionAsync()
				}
			}
			if qs.TargetID == "claude_desktop" {
				if uikit.RenderPillButton(c, p, "qs-cd-1p", uikit.IconHistory, i18n.T("t_quickstart_btn_restore_1p"), false) {
					m.restoreClaudeDesktop1PAsync()
				}
			}
		})

		if qs.SaveErr != "" {
			ui.Box(c).FillWidth().Padding(9, 12).Radius(8).Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.35)).Children(func() {
				ui.Text(c, qs.SaveErr).FontSize(p.FS(12)).TextColor(p.Danger)
			})
		}
		if qs.SaveResult != nil {
			ui.Column(c).FillWidth().Padding(10, 12).Radius(8).Background(p.SuccessSoft).Border(1, p.Success.Alpha(0.35)).Gap(3).Children(func() {
				ui.Text(c, i18n.Tf("t_quickstart_save_ok_desc", i18n.Args{"count": len(qs.SaveResult.WrittenPaths)})).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Success)
				if qs.SaveResult.ReloadHint != "" {
					ui.Text(c, qs.SaveResult.ReloadHint).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				}
			})
		}
		if qs.ReloadPlan != nil && qs.ReloadPlan.RequiredBlockingCount() > 0 {
			planCopy := *qs.ReloadPlan
			ui.Row(c).FillWidth().Padding(10, 12).Radius(8).Gap(10).AlignItems(ui.Center).Wrap().
				Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.45)).Children(func() {
				ui.Icon(c, uikit.IconAlert).Size(15, 15).TextColor(p.Warning).Shrink(0)
				ui.Text(c, i18n.Tf("t_client_reload_banner_title", i18n.Args{"count": planCopy.RequiredBlockingCount()})).
					FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Warning).Grow(1)
				if uikit.RenderPrimaryAction(c, p, "qs-manage-reload", uikit.IconRefresh, i18n.T("t_client_reload_banner_btn_manage")) {
					if reloadPort, ok := host.UseService[registry.ClientReloadPort](m.host); ok && reloadPort != nil {
						reloadPort.PromptClientReload(planCopy)
					}
				}
			})
		}
		if qs.ProbeResult != nil {
			pr := *qs.ProbeResult
			bg, fg := p.WarningSoft, p.Warning
			if pr.OK {
				bg, fg = p.SuccessSoft, p.Success
			} else if pr.Category == modelfetch.ProbeAuth || pr.Category == modelfetch.ProbeQuota {
				bg, fg = p.DangerSoft, p.Danger
			}
			ui.Box(c).FillWidth().Padding(10, 12).Radius(8).Background(bg).Border(1, fg.Alpha(0.35)).Children(func() {
				ui.Text(c, localizeProbeDiagnosis(pr)).FontSize(p.FS(12)).TextColor(fg)
			})
		}

		// 一键启动区
		ui.Box(c).Height(1).FillWidth().Background(p.Divider)
		ui.Row(c).Gap(10).Wrap().AlignItems(ui.End).Children(func() {
			ui.Column(c).Grow(1).MinWidth(260).Gap(4).Children(func() {
				uikit.RenderFieldLabel(c, p, i18n.T("t_quickstart_field_workdir"), "")
				uikit.RenderStyledInput(c, p, "qs-workdir-inp", &qs.LaunchWorkDir, m.quickstartActiveEnv().HomeDir, i18n.T("t_quickstart_field_workdir"), false)
			})
			if uikit.RenderPrimaryAction(c, p, "qs-launch-now", uikit.IconPlay, i18n.T("t_quickstart_btn_launch_now")) {
				m.launchQuickstartTarget()
			}
			if uikit.RenderPillButton(c, p, "qs-go-agents", uikit.IconAgents, i18n.T("t_quickstart_btn_open_agents"), false) {
				if m.host != nil {
					m.host.Navigate(host.ModuleAgents, nil)
				}
			}
		})
	})
}

func (m *Module) renderQuickstartFooterNav(c *ui.Context, p uikit.Palette) {
	qs := &m.state
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		if qs.Step > 1 {
			if uikit.RenderPillButton(c, p, "qs-prev", nil, i18n.T("t_quickstart_btn_prev"), false) {
				qs.Step--
			}
		}
		ui.Spacer(c)
		if qs.Step < 5 {
			if uikit.RenderPrimaryAction(c, p, "qs-next", uikit.IconChevronRight, i18n.T("t_quickstart_btn_next")) {
				qs.Step++
				if qs.Step == 2 && !qs.DoctorScanned && !qs.DoctorBusy {
					m.runQuickstartDoctorAsync(true)
				}
			}
		}
	})
}

func relayTierLabel(e relaydir.RelayEntry) string {
	if e.IsTemplate {
		return i18n.T("t_relaydir_cat_self_hosted")
	}
	switch e.Tier {
	case relaydir.TierFeaturedEcosystem:
		return i18n.T("t_relaydir_cat_ecosystem")
	case relaydir.TierRelayVerified:
		return i18n.T("t_relaydir_cat_verified")
	case relaydir.TierCNCloud:
		return i18n.T("t_relaydir_cat_cn_cloud")
	case relaydir.TierOfficial:
		return i18n.T("t_relaydir_cat_official")
	default:
		return i18n.T("t_relaydir_cat_community")
	}
}

func (m *Module) renderQuickstartSyncModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("qs-sync-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(37).Children(func() {
			sm := &m.state.SyncModal
			if !sm.Open {
				return
			}
			back := ui.Box(c.Key("qs-sync-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() && !sm.Busy {
				sm.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("qs-sync-panel")).Selectable().Width(m.coreModalWidth(c, 580, 40)).MaxHeight(680).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_relaydir_sync_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
						ui.Icon(c, uikit.IconGlobe).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_relaydir_sync_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "qs-sync-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) && !sm.Busy {
							sm.Open = false
						}
					})
					ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
						ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
							feedURL := m.cfg().RelayDir.FeedURL
							if m.relayDir != nil {
								st := m.relayDir.Status(feedURL)
								ui.Row(c).Gap(8).Wrap().Children(func() {
									uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_relaydir_status_total", i18n.Args{"count": st.TotalCount}))
									uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_relaydir_status_builtin", i18n.Args{"count": st.BuiltinCount}))
									if st.OnlineCount > 0 {
										uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_relaydir_status_online", i18n.Args{"count": st.OnlineCount}))
									}
								})
							}
							uikit.RenderFieldLabel(c, p, i18n.T("t_relaydir_feed_url_label"), "")
							uikit.RenderStyledInput(c, p, "qs-sync-feed", &sm.FeedURLDraft, "https://.../manifest.json", i18n.T("t_relaydir_feed_url_label"), false)
							ui.Row(c).Gap(8).Wrap().Children(func() {
								syncLbl := i18n.T("t_relaydir_btn_sync_now")
								if sm.Busy {
									syncLbl = i18n.T("t_quickstart_probing")
								}
								if uikit.RenderPrimaryAction(c, p, "qs-sync-go", uikit.IconRefresh, syncLbl) && !sm.Busy {
									m.syncRelayDirectoryOnlineAsync()
								}
								if m.relayDir != nil && m.relayDir.Status(feedURL).OnlineCount > 0 {
									if uikit.RenderPillButton(c, p, "qs-sync-clear", uikit.IconTrash, i18n.T("t_relaydir_btn_clear_online"), false) {
										_ = m.relayDir.ClearOnline()
										sm.StatusMsg = i18n.T("t_relaydir_online_cleared")
									}
								}
							})

							ui.Box(c).Height(1).FillWidth().Background(p.Divider)
							formTitle := i18n.T("t_relaydir_custom_title")
							submitLbl := i18n.T("t_relaydir_btn_add_custom")
							submitIco := uikit.IconPlus
							if strings.TrimSpace(sm.EditID) != "" {
								formTitle = i18n.T("t_relaydir_custom_edit_title")
								submitLbl = i18n.T("t_relaydir_btn_save_custom")
								submitIco = uikit.IconCheck
							}
							ui.Text(c, formTitle).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).TextColor(p.Text)
							ui.Row(c).Gap(8).Wrap().Children(func() {
								ui.Column(c).Grow(1).MinWidth(180).Children(func() {
									uikit.RenderStyledInput(c, p, "qs-add-name", &sm.AddName, i18n.T("t_relaydir_custom_name_ph"), i18n.T("t_relaydir_custom_name_ph"), false)
								})
								ui.Column(c).Grow(1).MinWidth(220).Children(func() {
									uikit.RenderStyledInput(c, p, "qs-add-url", &sm.AddBaseURL, "https://api.example.com/v1", i18n.T("t_quickstart_field_base_url"), false)
								})
							})
							uikit.RenderStyledInput(c, p, "qs-add-home", &sm.AddHomepage, i18n.T("t_relaydir_custom_homepage_ph"), i18n.T("t_relaydir_custom_homepage_ph"), false)
							ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
								if uikit.RenderPillButton(c, p, "qs-add-submit", submitIco, submitLbl, strings.TrimSpace(sm.EditID) != "") {
									m.addCustomUserRelayEntry()
								}
								if strings.TrimSpace(sm.EditID) != "" {
									if uikit.RenderPillButton(c, p, "qs-add-cancel-edit", uikit.IconClose, i18n.T("t_modals_action_cancel"), false) {
										m.cancelEditCustomUserRelay()
									}
								}
							})
							if sm.StatusMsg != "" {
								ui.Text(c, sm.StatusMsg).FontSize(p.FS(11.5)).TextColor(p.Success)
							}
							if sm.ErrMsg != "" {
								ui.Text(c, sm.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
							}

							// 已保存的用户自定义中转列表（支持编辑 / 删除）
							userEntries := m.userCustomRelayEntries()
							if len(userEntries) > 0 {
								ui.Box(c).Height(1).FillWidth().Background(p.Divider)
								ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Text(c, i18n.T("t_relaydir_custom_list_title")).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.Text)
									uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, fmt.Sprintf("%d", len(userEntries)))
								})
								ui.Column(c).Gap(6).Children(func() {
									for _, ue := range userEntries {
										uCopy := ue
										isEditing := sm.EditID == uCopy.ID
										rowBg := p.SurfaceSub
										rowBorder := p.Border
										if isEditing {
											rowBg = p.AccentSoft
											rowBorder = p.AccentBorder
										}
										ui.Row(c.Key("qs-uentry-"+uCopy.ID)).FillWidth().Padding(8, 10).Gap(8).Radius(8).
											AlignItems(ui.Center).Background(rowBg).Border(1, rowBorder).Children(func() {
											ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
												ui.Text(c, uCopy.Name).FontSize(p.FS(12)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine()
												ui.Text(c, firstNonEmpty(primaryEndpointOfRelay(uCopy), uCopy.Homepage, "-")).
													FontSize(p.FS(10.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
											})
											if uikit.RenderPillButton(c, p, "qs-ued-"+uCopy.ID, uikit.IconEdit, i18n.T("t_relaydir_btn_edit_custom"), isEditing) {
												m.startEditCustomUserRelay(uCopy)
											}
											if uikit.RenderPillButton(c, p, "qs-udel-"+uCopy.ID, uikit.IconTrash, i18n.T("t_relaydir_btn_delete_custom"), false) {
												m.deleteCustomUserRelayEntry(uCopy)
											}
										})
									}
								})
							}
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderQuickstartImportModal(c *ui.Context, p uikit.Palette) {
	ui.Overlay(c, func() {
		ui.Box(c.Key("qs-imp-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(37).Children(func() {
			im := &m.state.ImportModal
			if !im.Open {
				return
			}
			back := ui.Box(c.Key("qs-imp-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				im.Open = false
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("qs-imp-panel")).Selectable().Width(m.coreModalWidth(c, 540, 40)).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_quickstart_import_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).
						BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
						ui.Icon(c, uikit.IconLink).Size(16, 16).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_quickstart_import_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if uikit.RenderIconButton(c, p, "qs-imp-close", uikit.IconClose, i18n.T("t_modals_action_close"), false) {
							im.Open = false
						}
					})
					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Text(c, i18n.T("t_quickstart_import_desc")).FontSize(p.FS(12)).TextColor(p.TextSecondary)
						uikit.RenderStyledInput(c, p, "qs-imp-uri-inp", &im.RawURI, "agentdeck://v1/import?... / ccswitch://v1/import?...", i18n.T("t_quickstart_import_title"), false)
						if im.ErrMsg != "" {
							ui.Text(c, im.ErrMsg).FontSize(p.FS(11.5)).TextColor(p.Danger)
						}
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "qs-imp-cancel", nil, i18n.T("t_accounts_action_cancel"), false) {
							im.Open = false
						}
						if uikit.RenderPrimaryAction(c, p, "qs-imp-apply", uikit.IconCheck, i18n.T("t_quickstart_import_apply")) {
							m.applyImportURIInUI(im.RawURI, false)
						}
					})
				})
			})
		})
	})
}
