package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/cmd_guide"
	"github.com/egoist/mygo/ui"
)

// renderCommandsModule 渲染「命令与教程」全功能工作台主视图（严格全量走 i18n，零裸写中文）。
func (m *Module) renderCommandsModule(c *ui.Context, p uikit.Palette) {
	m.initState()
	ws := &m.state

	q := ""
	if m.host != nil && m.host.ActiveModule() == host.ModuleCommands {
		q = strings.TrimSpace(m.host.Query())
	}

	ui.Column(c).Fill().MinHeight(0).Children(func() {
		// 顶部标题与 4 大子页签切换条
		ui.Column(c).FillWidth().Padding(12, 18, 10, 18).Gap(9).Background(p.Card).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Shrink(0).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
				ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
						ui.Icon(c, uikit.IconBook).Size(16.5, 16.5).TextColor(p.Accent).Shrink(0)
						ui.Text(c, i18n.T("t_cmdguide_title")).FontSize(p.FS(16)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
						uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.Tf("t_cmdguide_badge_total", i18n.Args{
							"agents": len(cmdguide.CoreAgentIDs),
							"count":  cmdguide.TotalCommandCount(),
						}))
					})
					ui.Text(c, i18n.T("t_cmdguide_subtitle")).FontSize(p.FS(11.5)).TextColor(p.TextSecondary)
				})

				if uikit.RenderPillButton(c, p, "cg-new-snip-top", uikit.IconPlus, i18n.T("t_cmdguide_btn_new_snippet"), false) {
					m.OpenSnippetModal("", "", "", ws.SelectedAgentID, cmdguide.KindSlash)
				}
				if uikit.RenderPrimaryAction(c, p, "cg-open-drawer-top", uikit.IconTerminal, i18n.T("t_cmdguide_btn_open_drawer")) {
					m.OpenCommandGuideDrawer(ws.SelectedAgentID)
				}
			})

			// 4 个主子页签（高频常用命令已按实战频率置顶排序）
			tabs := []struct {
				id       int
				icon     *ui.SVG
				labelKey string
				badge    string
			}{
				{cmdGuideTabMatrix, uikit.IconGrid, "t_cmdguide_tab_matrix", fmt.Sprintf("%d", len(cmdguide.Matrix()))},
				{cmdGuideTabReference, uikit.IconBook, "t_cmdguide_tab_reference", fmt.Sprintf("%d", cmdguide.TotalCommandCount())},
				{cmdGuideTabPlaybooks, uikit.IconSparkle, "t_cmdguide_tab_playbooks", fmt.Sprintf("%d", len(cmdguide.Playbooks()))},
				{cmdGuideTabSnippets, uikit.IconTag, "t_cmdguide_tab_snippets", fmt.Sprintf("%d", len(ws.Snippets))},
			}
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for _, tb := range tabs {
					tbCopy := tb
					active := ws.Tab == tbCopy.id
					lbl := i18n.T(tbCopy.labelKey)
					if tbCopy.badge != "" {
						lbl = lbl + " (" + tbCopy.badge + ")"
					}
					if uikit.RenderPillButton(c, p, fmt.Sprintf("cg-tab-%d", tbCopy.id), tbCopy.icon, lbl, active) {
						ws.Tab = tbCopy.id
					}
				}
				if q != "" {
					ui.Spacer(c)
					if uikit.RenderPillButton(c, p, "cg-clear-q", uikit.IconClose, i18n.Tf("t_cmdguide_clear_search", i18n.Args{"query": uikit.TruncateText(q, 18)}), false) {
						if m.host != nil {
							m.host.SetQuery("")
						}
					}
				}
			})
		})

		// 主内容滚动区
		switch ws.Tab {
		case cmdGuideTabMatrix:
			m.renderCmdGuideMatrixTab(c, p, q)
		case cmdGuideTabReference:
			m.renderCmdGuideReferenceTab(c, p, q)
		case cmdGuideTabPlaybooks:
			m.renderCmdGuidePlaybooksTab(c, p, q)
		default:
			m.renderCmdGuideSnippetsTab(c, p, q)
		}
	})
}

// --- Tab 0: 跨 Agent 命令对照矩阵 (Rosetta Stone) ---

func (m *Module) renderCmdGuideMatrixTab(c *ui.Context, p uikit.Palette, query string) {
	ws := &m.state
	agents := m.orderedCmdGuideAgents()
	installed := m.installedCmdGuideAgentSet()

	var catFilter cmdguide.CommandCategory
	if ws.MatrixCatFilter != "" && ws.MatrixCatFilter != "all" {
		catFilter = cmdguide.CommandCategory(ws.MatrixCatFilter)
	}
	rows := cmdguide.FilterMatrix(cmdguide.Matrix(), ws.MatrixHotOnly, catFilter, query, i18n.T)

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().FillWidth().Padding(14, 18, 24, 18).Gap(10).Children(func() {
			// 高频筛选与意图分类筛选行
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				if uikit.RenderToggleChip(c, p, "mx-hot-only", i18n.T("t_cmdguide_filter_hot_only"), ws.MatrixHotOnly) {
					ws.MatrixHotOnly = !ws.MatrixHotOnly
				}
				ui.Box(c).Width(1).Height(16).Background(p.Divider)
				if uikit.RenderToggleChip(c, p, "mx-cat-all", i18n.T("t_common_all"), ws.MatrixCatFilter == "all") {
					ws.MatrixCatFilter = "all"
				}
				for _, cat := range cmdguide.AllCategories {
					catCopy := cat
					if uikit.RenderToggleChip(c, p, "mx-cat-"+string(catCopy), cmdGuideCategoryLabel(catCopy), ws.MatrixCatFilter == string(catCopy)) {
						ws.MatrixCatFilter = string(catCopy)
					}
				}
				ui.Spacer(c)
				ui.Text(c, i18n.T("t_cmdguide_matrix_hint")).FontSize(p.FS(11)).TextColor(p.TextMuted)
			})

			if len(rows) == 0 {
				m.renderCmdGuideEmptyState(c, p, i18n.T("t_cmdguide_empty_search"))
				return
			}

			for _, row := range rows {
				rowCopy := row
				card := ui.Column(c.Key("mx-row-"+rowCopy.ID)).FillWidth().Padding(11, 14).Gap(8)
				uikit.StyleCard(card, p, false, false).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Text(c, i18n.T(rowCopy.IntentKey)).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text)
						if rowCopy.Hot {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_hot"))
						}
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, cmdGuideCategoryLabel(rowCopy.Category))
						ui.Text(c, i18n.T(rowCopy.DescKey)).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Grow(1)
					})

					// 8 大 Agent 同义命令卡片网格（已安装主力优先置前并高亮边）
					ui.Row(c).FillWidth().Gap(7).Wrap().Children(func() {
						for _, ag := range agents {
							agCopy := ag
							cell := rowCopy.Cells[agCopy.ID]
							isInst := installed[agCopy.ID]
							cellBg := p.SurfaceSub
							cellBorder := p.Border
							if isInst {
								cellBg = p.Card
								cellBorder = p.AccentBorder.Alpha(0.55)
							}
							if cell.Risk == cmdguide.RiskDanger {
								cellBorder = p.Danger.Alpha(0.45)
							}
							box := ui.Column(c.Key("mx-cell-"+rowCopy.ID+"-"+agCopy.ID)).MinWidth(210).Grow(1).Padding(7, 9).Gap(5).
								Radius(8).Background(cellBg).Border(1, cellBorder)
							box.Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(5).Children(func() {
									uikit.RenderAgentIcon(c, p, agCopy.BrandIconID, 14)
									ui.Text(c, agCopy.ShortName).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
									if isInst {
										ui.Box(c).Size(6, 6).Radius(99).Background(p.Success).Shrink(0)
									}
									ui.Spacer(c)
									if cell.Risk == cmdguide.RiskDanger {
										uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_cmdguide_risk_danger"))
									}
								})
								primaryCmd := firstMatrixActionCommand(cell.Command)
								if primaryCmd == "" {
									ui.Text(c, i18n.T("t_cmdguide_matrix_none")).FontSize(p.FS(11)).TextColor(p.TextMuted).SingleLine()
								} else {
									ui.Text(c, cell.Command).FontSize(p.FS(11.5)).Font(p.Mono()).FontWeight(p.MonoWeight()).
										TextColor(p.Accent).Direction(ui.LeftToRight).SingleLine()

									ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
										if m.renderCompactCmdBtn(c, p, "mx-paste-"+rowCopy.ID+"-"+agCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true) {
											m.TriggerCommandAction(c, "paste", agCopy.ShortName+" · "+i18n.T(rowCopy.IntentKey), primaryCmd, agCopy.ID, "")
										}
										if m.renderCompactCmdBtn(c, p, "mx-copy-"+rowCopy.ID+"-"+agCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false) {
											m.TriggerCommandAction(c, "copy", agCopy.ShortName, primaryCmd, agCopy.ID, "")
										}
									})
								}
							})
						}
					})
				})
			}
		})
	})
}

func firstMatrixActionCommand(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.Index(s, " / "); idx > 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

// --- Tab 1: 官方分 Agent 命令大全 ---

func (m *Module) renderCmdGuideReferenceTab(c *ui.Context, p uikit.Palette, query string) {
	ws := &m.state
	agents := m.orderedCmdGuideAgents()
	installed := m.installedCmdGuideAgentSet()

	guide, ok := cmdguide.FindGuide(ws.SelectedAgentID)
	if !ok && len(agents) > 0 {
		guide = agents[0]
		ws.SelectedAgentID = guide.ID
	}

	var kindF cmdguide.CommandKind
	if ws.KindFilter != "" && ws.KindFilter != "all" {
		kindF = cmdguide.CommandKind(ws.KindFilter)
	}
	var catF cmdguide.CommandCategory
	if ws.CatFilter != "" && ws.CatFilter != "all" {
		catF = cmdguide.CommandCategory(ws.CatFilter)
	}
	filtered := cmdguide.FilterCommands(guide.Commands, ws.HotOnly, kindF, catF, query, i18n.T)

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().FillWidth().Padding(14, 18, 24, 18).Gap(12).Children(func() {
			// Agent 切换栏（带品牌图标与已安装绿点）
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for _, ag := range agents {
					agCopy := ag
					active := agCopy.ID == guide.ID
					btn := ui.ButtonBase(c.Key("cg-ag-"+agCopy.ID)).MinHeight(30).Padding(4, 10).Radius(p.ControlRadius).
						AlignItems(ui.Center).Gap(6).Cursor(ui.CursorPointer).Label(agCopy.Name).Shrink(0)
					if active {
						btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
					} else if btn.Hovered() {
						btn.Background(p.CardHover).Border(1, p.BorderStrong)
					} else {
						btn.Background(p.Card).Border(1, p.Border)
					}
					btn.Children(func() {
						uikit.RenderAgentIcon(c, p, agCopy.BrandIconID, 14)
						fg := p.TextSecondary
						fw := 500
						if active {
							fg = p.Accent
							fw = 700
						}
						ui.Text(c, agCopy.ShortName).FontSize(p.FS(12)).FontWeight(p.FW(fw)).TextColor(fg).SingleLine()
						if installed[agCopy.ID] {
							ui.Box(c).Size(6, 6).Radius(99).Background(p.Success).Shrink(0)
						}
					})
					if btn.Clicked() {
						ws.SelectedAgentID = agCopy.ID
					}
				}
			})

			// Agent 概览头卡（适用版本 + 官方文档直达 + 启动命令预览）
			hdr := ui.Row(c).FillWidth().Padding(11, 14).Gap(10).AlignItems(ui.Center).Wrap()
			uikit.StyleCard(hdr, p, false, false).Children(func() {
				uikit.RenderAgentIcon(c, p, guide.BrandIconID, 24)
				ui.Column(c).Grow(1).MinWidth(220).Gap(2).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
						ui.Text(c, guide.Name).FontSize(p.FS(14.5)).FontWeight(p.FW(700)).TextColor(p.Text)
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, "CLI: "+guide.CLI)
						uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.Tf("t_cmdguide_verified_ver", i18n.Args{"ver": guide.VerifiedVersion}))
						if installed[guide.ID] {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_status_installed"))
						}
					})
					ui.Text(c, i18n.T(guide.SummaryKey)).FontSize(p.FS(12)).TextColor(p.TextSecondary)
				})
				if uikit.RenderPillButton(c, p, "cg-launch-"+guide.ID, uikit.IconPlay, i18n.Tf("t_cmdguide_btn_launch_cli", i18n.Args{"cli": guide.CLI}), true) {
					m.TriggerCommandActionWithKind(c, "run", guide.Name, guide.CLI, guide.ID, "", cmdguide.KindCLI)
				}
				if guide.DocsURL != "" {
					if uikit.RenderPillButton(c, p, "cg-docs-"+guide.ID, uikit.IconExternalLink, i18n.T("t_cmdguide_btn_official_docs"), false) {
						_ = registry.OpenURL(guide.DocsURL)
					}
				}
			})

			// 高频筛选 + 形态筛选 + 分类筛选
			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				if uikit.RenderToggleChip(c, p, "cg-hot-only", i18n.T("t_cmdguide_filter_hot_only"), ws.HotOnly) {
					ws.HotOnly = !ws.HotOnly
				}
				ui.Box(c).Width(1).Height(16).Background(p.Divider)
				for _, kf := range []struct {
					val string
					lbl string
				}{
					{"all", i18n.T("t_common_all")},
					{string(cmdguide.KindSlash), i18n.T("t_cmdguide_kind_slash")},
					{string(cmdguide.KindCLI), i18n.T("t_cmdguide_kind_cli")},
					{string(cmdguide.KindPrefix), i18n.T("t_cmdguide_kind_prefix")},
				} {
					kfCopy := kf
					if uikit.RenderToggleChip(c, p, "cg-kf-"+kfCopy.val, kfCopy.lbl, ws.KindFilter == kfCopy.val) {
						ws.KindFilter = kfCopy.val
					}
				}
				ui.Box(c).Width(1).Height(16).Background(p.Divider)
				if uikit.RenderToggleChip(c, p, "cg-cf-all", i18n.T("t_cmdguide_cat_all"), ws.CatFilter == "all") {
					ws.CatFilter = "all"
				}
				for _, cat := range cmdguide.AllCategories {
					catCopy := cat
					if uikit.RenderToggleChip(c, p, "cg-cf-"+string(catCopy), cmdGuideCategoryLabel(catCopy), ws.CatFilter == string(catCopy)) {
						ws.CatFilter = string(catCopy)
					}
				}
			})

			// 命令列表卡片
			if len(filtered) == 0 {
				m.renderCmdGuideEmptyState(c, p, i18n.T("t_cmdguide_empty_search"))
			} else {
				ui.Column(c).FillWidth().Gap(7).Children(func() {
					for _, entry := range filtered {
						m.renderCommandCard(c, p, entry)
					}
				})
			}

			// 快捷键速查卡片
			if len(guide.Shortcuts) > 0 && query == "" {
				scCard := ui.Column(c).FillWidth().Padding(12, 14).Gap(8)
				uikit.StyleCard(scCard, p, false, false).Children(func() {
					ui.Text(c, i18n.Tf("t_cmdguide_shortcuts_title", i18n.Args{"agent": guide.Name})).
						FontSize(p.FS(13)).FontWeight(p.FW(700)).TextColor(p.Text)
					ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
						for idx, sc := range guide.Shortcuts {
							ui.Row(c.Key(fmt.Sprintf("sc-%s-%d", guide.ID, idx))).MinWidth(230).Grow(1).Padding(7, 10).Gap(8).
								Radius(8).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Padding(2, 7).Radius(5).Background(p.Card).Border(1, p.BorderStrong).Shrink(0).Children(func() {
									ui.Text(c, sc.Keys).FontSize(p.FS(11)).Font(p.Mono()).FontWeight(p.FW(700)).
										TextColor(p.Text).Direction(ui.LeftToRight).SingleLine()
								})
								ui.Text(c, i18n.T(sc.DescKey)).FontSize(p.FS(11.5)).TextColor(p.TextSecondary).Grow(1)
							})
						}
					})
				})
			}
		})
	})
}

func (m *Module) renderCommandCard(c *ui.Context, p uikit.Palette, entry cmdguide.CommandEntry) {
	card := ui.Row(c.Key("cmd-card-"+entry.ID)).FillWidth().Padding(10, 12).Gap(10).AlignItems(ui.Center).Wrap()
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Column(c).Grow(1).MinWidth(260).Gap(4).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
				ui.Box(c).Padding(2, 8).Radius(6).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
					ui.Text(c, entry.Command).FontSize(p.FS(12.5)).Font(p.Mono()).FontWeight(p.FW(700)).
						TextColor(p.Accent).Direction(ui.LeftToRight).SingleLine()
				})
				if entry.Hot {
					uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_hot"))
				}
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, cmdGuideKindLabel(entry.Kind))
				uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, cmdGuideCategoryLabel(entry.Category))
				if entry.Risk == cmdguide.RiskDanger {
					uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.T("t_cmdguide_risk_danger"))
				} else if entry.Risk == cmdguide.RiskConfig {
					uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_cmdguide_risk_config"))
				}
			})
			ui.Text(c, i18n.T(entry.DescKey)).FontSize(p.FS(12)).TextColor(p.Text)
			if entry.Example != "" && entry.Example != entry.Command {
				ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
					ui.Text(c, i18n.T("t_cmdguide_example_label")).FontSize(p.FS(11)).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, entry.Example).FontSize(p.FS(11)).Font(p.Mono()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
				})
			}
		})

		actionCmd := entry.Command
		if entry.Example != "" && strings.Contains(entry.Example, "{{") {
			actionCmd = entry.Example
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
			if uikit.RenderPillButton(c, p, "cmd-paste-"+entry.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true) {
				m.TriggerCommandActionWithKind(c, "paste", entry.Command, actionCmd, entry.AgentID, "", entry.Kind)
			}
			if entry.Kind == cmdguide.KindCLI {
				if uikit.RenderPillButton(c, p, "cmd-run-"+entry.ID, uikit.IconPlay, i18n.T("t_cmdguide_btn_run_new"), false) {
					m.TriggerCommandActionWithKind(c, "run", entry.Command, actionCmd, entry.AgentID, "", entry.Kind)
				}
			}
			if uikit.RenderPillButton(c, p, "cmd-copy-"+entry.ID, uikit.IconCopy, i18n.T("t_common_copy"), false) {
				m.TriggerCommandActionWithKind(c, "copy", entry.Command, actionCmd, entry.AgentID, "", entry.Kind)
			}
			if uikit.RenderPillButton(c, p, "cmd-save-"+entry.ID, uikit.IconTag, i18n.T("t_cmdguide_btn_pin_snippet"), false) {
				m.OpenSnippetModal("", cmdGuideAgentDisplayName(entry.AgentID)+" · "+entry.Command, actionCmd, entry.AgentID, entry.Kind)
			}
		})
	})
}

// --- Tab 2: 场景实战教程 (Playbooks) ---

func (m *Module) renderCmdGuidePlaybooksTab(c *ui.Context, p uikit.Palette, query string) {
	ws := &m.state
	pbs := cmdguide.Playbooks()
	q := strings.ToLower(strings.TrimSpace(query))

	filtered := make([]cmdguide.Playbook, 0, len(pbs))
	for _, pb := range pbs {
		if q == "" {
			filtered = append(filtered, pb)
			continue
		}
		hay := strings.ToLower(i18n.T(pb.TitleKey) + " " + i18n.T(pb.SummaryKey) + " " + strings.Join(pb.TargetAgents, " "))
		for _, st := range pb.Steps {
			hay += " " + strings.ToLower(st.Command+" "+i18n.T(st.TitleKey)+" "+i18n.T(st.DescKey))
		}
		if strings.Contains(hay, q) {
			filtered = append(filtered, pb)
		}
	}

	if len(filtered) == 0 {
		m.renderCmdGuideEmptyState(c, p, i18n.T("t_cmdguide_empty_search"))
		return
	}

	activePB := filtered[0]
	for _, pb := range filtered {
		if pb.ID == ws.SelectedPlaybookID {
			activePB = pb
			break
		}
	}
	ws.SelectedPlaybookID = activePB.ID

	ui.Row(c).Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Children(func() {
		// 左侧实战教程列表
		ui.Column(c).Width(280).Shrink(0).FillHeight().MinHeight(0).Background(p.Rail).
			BorderEndWidth(1).BorderColor(p.Divider).Children(func() {
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(12, 12).Gap(7).Children(func() {
					for _, pb := range filtered {
						pbCopy := pb
						selected := pbCopy.ID == activePB.ID
						btn := ui.ButtonBase(c.Key("pb-item-"+pbCopy.ID)).FillWidth().Padding(10, 11).Radius(9).
							Cursor(ui.CursorPointer).Label(i18n.T(pbCopy.TitleKey))
						if selected {
							btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
						} else if btn.Hovered() {
							btn.Background(p.CardHover).Border(1, p.BorderStrong)
						} else {
							btn.Background(p.Card).Border(1, p.Border)
						}
						btn.Children(func() {
							ui.Column(c).FillWidth().Gap(4).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
									ui.Text(c, i18n.T(pbCopy.TitleKey)).FontSize(p.FS(12.5)).FontWeight(p.FW(700)).
										TextColor(p.Text).Grow(1)
								})
								ui.Text(c, i18n.T(pbCopy.SummaryKey)).FontSize(p.FS(11)).TextColor(p.TextSecondary)
								ui.Row(c).AlignItems(ui.Center).Gap(5).Wrap().Children(func() {
									m.renderPlaybookLevelBadge(c, p, pbCopy.Level)
									ui.Text(c, i18n.Tf("t_cmdguide_pb_steps_count", i18n.Args{"count": len(pbCopy.Steps)})).
										FontSize(p.FS(10.5)).TextColor(p.TextMuted)
								})
							})
						})
						if btn.Clicked() {
							ws.SelectedPlaybookID = pbCopy.ID
						}
					}
				})
			})
		})

		// 右侧可执行步骤详情
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().MinHeight(0).Children(func() {
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Selectable().FillWidth().Padding(14, 18, 24, 18).Gap(12).Children(func() {
					hdr := ui.Column(c).FillWidth().Padding(14, 16).Gap(8)
					uikit.StyleCard(hdr, p, false, false).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
							m.renderPlaybookLevelBadge(c, p, activePB.Level)
							ui.Text(c, i18n.T(activePB.TitleKey)).FontSize(p.FS(15.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
							if activePB.LinkModuleID != "" && activePB.LinkActionKey != "" {
								if uikit.RenderPillButton(c, p, "pb-link-"+activePB.ID, uikit.IconExternalLink, i18n.T(activePB.LinkActionKey), true) {
									if m.host != nil {
										m.host.Navigate(host.ModuleID(activePB.LinkModuleID), nil)
									}
								}
							}
						})
						ui.Text(c, i18n.T(activePB.SummaryKey)).FontSize(p.FS(12.5)).TextColor(p.TextSecondary)
						ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
							ui.Text(c, i18n.T("t_cmdguide_pb_target_agents")).FontSize(p.FS(11)).TextColor(p.TextMuted)
							for _, agID := range activePB.TargetAgents {
								if g, ok := cmdguide.FindGuide(agID); ok {
									ui.Row(c).Padding(2, 7).Gap(4).Radius(99).Background(p.SurfaceSub).AlignItems(ui.Center).Children(func() {
										uikit.RenderAgentIcon(c, p, g.BrandIconID, 12)
										ui.Text(c, g.ShortName).FontSize(p.FS(11)).TextColor(p.TextSecondary).SingleLine()
									})
								}
							}
						})
					})

					for idx, st := range activePB.Steps {
						stCopy := st
						stepCard := ui.Column(c.Key("pb-step-"+activePB.ID+"-"+stCopy.ID)).FillWidth().Padding(13, 15).Gap(8)
						uikit.StyleCard(stepCard, p, false, false).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
								ui.Box(c).Size(24, 24).Radius(99).Background(p.Accent).Center().Shrink(0).Children(func() {
									ui.Text(c, fmt.Sprintf("%d", idx+1)).FontSize(p.FS(12)).FontWeight(p.FW(700)).TextColor(p.AccentText).SingleLine()
								})
								ui.Text(c, i18n.T(stCopy.TitleKey)).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
								if stCopy.AgentID != "" {
									if g, ok := cmdguide.FindGuide(stCopy.AgentID); ok {
										uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, g.ShortName)
									}
								}
							})
							ui.Text(c, i18n.T(stCopy.DescKey)).FontSize(p.FS(12)).TextColor(p.TextSecondary)

							if stCopy.Command != "" {
								ui.Row(c).FillWidth().Padding(8, 10).Gap(8).Radius(8).Background(p.SurfaceSub).Border(1, p.Border).AlignItems(ui.Center).Wrap().Children(func() {
									ui.Text(c, stCopy.Command).FontSize(p.FS(12)).Font(p.Mono()).FontWeight(p.FW(600)).
										TextColor(p.Accent).Direction(ui.LeftToRight).Grow(1)
									if uikit.RenderPillButton(c, p, "pb-paste-"+stCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true) {
										m.TriggerCommandActionWithKind(c, "paste", i18n.T(stCopy.TitleKey), stCopy.Command, stCopy.AgentID, "", stCopy.Kind)
									}
									if stCopy.Kind == cmdguide.KindCLI {
										if uikit.RenderPillButton(c, p, "pb-run-"+stCopy.ID, uikit.IconPlay, i18n.T("t_cmdguide_btn_run_new"), false) {
											m.TriggerCommandActionWithKind(c, "run", i18n.T(stCopy.TitleKey), stCopy.Command, stCopy.AgentID, "", stCopy.Kind)
										}
									}
									if uikit.RenderPillButton(c, p, "pb-copy-"+stCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false) {
										m.TriggerCommandActionWithKind(c, "copy", i18n.T(stCopy.TitleKey), stCopy.Command, stCopy.AgentID, "", stCopy.Kind)
									}
								})
							}

							if stCopy.TipKey != "" {
								ui.Row(c).FillWidth().Padding(7, 10).Gap(6).Radius(7).Background(p.AccentSoft.Alpha(0.55)).AlignItems(ui.Center).Children(func() {
									ui.Icon(c, uikit.IconSparkle).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
									ui.Text(c, i18n.T(stCopy.TipKey)).FontSize(p.FS(11.5)).TextColor(p.Text).Grow(1)
								})
							}
						})
					}
				})
			})
		})
	})
}

func (m *Module) renderPlaybookLevelBadge(c *ui.Context, p uikit.Palette, level string) {
	switch level {
	case "beginner":
		uikit.RenderBadge(c, p, p.SuccessSoft, p.Success, i18n.T("t_cmdguide_level_beginner"))
	case "advanced":
		uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.T("t_cmdguide_level_advanced"))
	default:
		uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_level_workflow"))
	}
}

// --- Tab 3: 我的常用模板 (Snippets & Prompt Templates) ---

func (m *Module) renderCmdGuideSnippetsTab(c *ui.Context, p uikit.Palette, query string) {
	ws := &m.state
	q := strings.ToLower(strings.TrimSpace(query))

	// 收集可用分组
	groupSeen := map[string]bool{}
	var groups []string
	for _, s := range ws.Snippets {
		g := firstNonEmpty(s.Group, "custom")
		if !groupSeen[g] {
			groupSeen[g] = true
			groups = append(groups, g)
		}
	}

	filtered := make([]cmdguide.Snippet, 0, len(ws.Snippets))
	for _, s := range ws.Snippets {
		g := firstNonEmpty(s.Group, "custom")
		if ws.SnippetGroupFilter != "all" && g != ws.SnippetGroupFilter {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.Title+" "+s.Content+" "+s.AgentID+" "+g), q) {
			continue
		}
		filtered = append(filtered, s)
	}

	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Selectable().FillWidth().Padding(14, 18, 24, 18).Gap(10).Children(func() {
			if ws.SnippetsLoadFailed {
				ui.Row(c.Key("sn-load-err-banner")).FillWidth().Padding(9, 12).Gap(8).Radius(8).
					Background(p.DangerSoft).Border(1, p.Danger.Alpha(0.45)).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(15, 15).TextColor(p.Danger).Shrink(0)
					ui.Text(c, i18n.Tf("t_cmdguide_banner_load_failed", i18n.Args{"err": ws.SnippetsErr})).
						FontSize(p.FS(12)).TextColor(p.Danger).Grow(1)
					if uikit.RenderPillButton(c, p, "sn-reload-btn", uikit.IconRefresh, i18n.T("t_cmdguide_btn_reload_snippets"), false) {
						m.reloadCmdSnippets()
					}
				})
			} else if !m.isDemo() && !m.writable() {
				ui.Row(c.Key("sn-ro-banner")).FillWidth().Padding(8, 12).Gap(8).Radius(8).
					Background(p.WarningSoft).Border(1, p.Warning.Alpha(0.4)).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, uikit.IconAlert).Size(14, 14).TextColor(p.Warning).Shrink(0)
					ui.Text(c, i18n.T("t_cmdguide_banner_readonly")).FontSize(p.FS(11.5)).TextColor(p.Warning).Grow(1)
				})
			}

			ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				if uikit.RenderToggleChip(c, p, "sn-grp-all", i18n.T("t_common_all"), ws.SnippetGroupFilter == "all") {
					ws.SnippetGroupFilter = "all"
				}
				for _, grp := range groups {
					grpCopy := grp
					if uikit.RenderToggleChip(c, p, "sn-grp-"+grpCopy, grpCopy, ws.SnippetGroupFilter == grpCopy) {
						ws.SnippetGroupFilter = grpCopy
					}
				}
				ui.Spacer(c)
				if uikit.RenderPrimaryAction(c, p, "sn-add-main", uikit.IconPlus, i18n.T("t_cmdguide_btn_new_snippet")) {
					m.OpenSnippetModal("", "", "", "", cmdguide.KindPrompt)
				}
			})

			if len(filtered) == 0 {
				m.renderCmdGuideEmptyState(c, p, i18n.T("t_cmdguide_snippets_empty"))
				return
			}

			for _, sn := range filtered {
				snCopy := sn
				vars := cmdguide.ExtractPlaceholders(snCopy.Content)
				card := ui.Column(c.Key("sn-card-"+snCopy.ID)).FillWidth().Padding(11, 14).Gap(7)
				uikit.StyleCard(card, p, snCopy.Pinned, false).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
						if snCopy.AgentID != "" {
							if g, ok := cmdguide.FindGuide(snCopy.AgentID); ok {
								uikit.RenderAgentIcon(c, p, g.BrandIconID, 14)
								uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, g.ShortName)
							}
						} else {
							uikit.RenderBadge(c, p, p.SurfaceSub, p.TextSecondary, i18n.T("t_cmdguide_agent_universal"))
						}
						ui.Text(c, snCopy.Title).FontSize(p.FS(13.5)).FontWeight(p.FW(700)).TextColor(p.Text).Grow(1)
						if snCopy.Pinned {
							uikit.RenderBadge(c, p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_pinned"))
						}
						if len(vars) > 0 {
							uikit.RenderBadge(c, p, p.WarningSoft, p.Warning, i18n.Tf("t_cmdguide_badge_vars", i18n.Args{"count": len(vars)}))
						}
						uikit.RenderBadge(c, p, p.SurfaceSub, p.TextMuted, firstNonEmpty(snCopy.Group, "custom"))
					})

					ui.Box(c).FillWidth().Padding(8, 10).Radius(7).Background(p.SurfaceSub).Border(1, p.Border).Children(func() {
						ui.Text(c, snCopy.Content).FontSize(p.FS(12)).Font(p.Mono()).TextColor(p.Text).Direction(ui.LeftToRight)
					})

					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						if uikit.RenderPillButton(c, p, "sn-paste-"+snCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true) {
							m.TriggerCommandActionWithKind(c, "paste", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
						}
						if snCopy.Kind == cmdguide.KindCLI || snCopy.Kind == cmdguide.KindShell {
							if uikit.RenderPillButton(c, p, "sn-run-"+snCopy.ID, uikit.IconPlay, i18n.T("t_cmdguide_btn_run_new"), false) {
								m.TriggerCommandActionWithKind(c, "run", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
							}
						}
						if uikit.RenderPillButton(c, p, "sn-copy-"+snCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false) {
							m.TriggerCommandActionWithKind(c, "copy", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
						}
						ui.Spacer(c)
						pinLbl := i18n.T("t_cmdguide_btn_pin")
						if snCopy.Pinned {
							pinLbl = i18n.T("t_cmdguide_btn_unpin")
						}
						if uikit.RenderPillButton(c, p, "sn-pin-"+snCopy.ID, uikit.IconSparkle, pinLbl, snCopy.Pinned) {
							m.toggleSnippetPin(snCopy.ID)
						}
						if uikit.RenderPillButton(c, p, "sn-edit-"+snCopy.ID, uikit.IconEdit, i18n.T("t_agents_action_edit"), false) {
							m.OpenSnippetModal(snCopy.ID, "", "", "", "")
						}
						if uikit.RenderPillButton(c, p, "sn-del-"+snCopy.ID, uikit.IconTrash, i18n.T("t_profiles_action_delete"), false) {
							m.deleteSnippet(snCopy.ID)
						}
					})
				})
			}
		})
	})
}

func (m *Module) renderCmdGuideEmptyState(c *ui.Context, p uikit.Palette, msg string) {
	box := ui.Column(c).FillWidth().Padding(28, 20).Gap(8).AlignItems(ui.Center)
	uikit.StyleCard(box, p, false, false).Children(func() {
		ui.Icon(c, uikit.IconSearch).Size(24, 24).TextColor(p.TextMuted)
		ui.Text(c, msg).FontSize(p.FS(12.5)).TextColor(p.TextSecondary)
	})
}

// renderCompactCmdBtn 紧凑文字操作按钮（遵循「一律带清晰简短文字标签」规范）。
func (m *Module) renderCompactCmdBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, label string, accent bool) bool {
	btn := ui.ButtonBase(c.Key("ccb-"+key)).Height(24).Padding(0, 8).Radius(6).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if accent {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.CardHover).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	if accent {
		fg = p.Accent
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(11, 11).TextColor(fg).Shrink(0)
		}
		ui.Text(c, label).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
	})
	return btn.Clicked()
}
