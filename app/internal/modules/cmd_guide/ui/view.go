package ui

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/cmd_guide"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Module) activeMainQuery() string {
	if m.host != nil && m.host.ActiveModule() == host.ModuleCommands {
		return strings.TrimSpace(m.host.Query())
	}
	return ""
}

func (m *Module) effectiveSelectedAgentID() string {
	ws := &m.state
	if _, ok := cmdguide.FindGuide(ws.SelectedAgentID); ok {
		return ws.SelectedAgentID
	}
	agents := m.orderedCmdGuideAgents()
	if len(agents) > 0 {
		return agents[0].ID
	}
	return ws.SelectedAgentID
}

// renderCommandsModule 渲染「命令与教程」全功能工作台主视图（严格全量走 i18n，零裸写中文）。
func (m *Module) renderCommandsModule(p uikit.Palette) {
	m.trackMountedView()
	m.initState()
	ws := &m.state

	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
		// 顶部标题与 4 大子页签切换条（外壳常驻，按语言与页签细粒度更新）
		ui.Column().Style(style.Width(style.Fill), style.Padding(12, 18, 10, 18), style.Gap(9), style.Background(p.Card), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.DynamicOn(func() string {
				m.tabRev.Track()
				return i18n.Active()
			}, func(_ string) {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(220), style.Gap(2)).Children(func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(7)).Children(func() {
							ui.Icon(uikit.IconBook).Style(uikit.SizeAttr(16.5, 16.5), style.TextColor(p.Accent), style.NoShrink(true))
							ui.Text(i18n.T("t_cmdguide_title")).Style(style.FontSize(p.FS(16)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.Tf("t_cmdguide_badge_total", i18n.Args{
								"agents": len(cmdguide.CoreAgentIDs),
								"count":  cmdguide.TotalCommandCount(),
							}))
						})
						ui.Text(i18n.T("t_cmdguide_subtitle")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary))
					})

					uikit.RenderPillButton(p, "cg-new-snip-top", uikit.IconPlus, i18n.T("t_cmdguide_btn_new_snippet"), false, func() {
						m.OpenSnippetModal("", "", "", ws.SelectedAgentID, cmdguide.KindSlash)
					})

					uikit.RenderPrimaryAction(p, "cg-open-drawer-top", uikit.IconTerminal, i18n.T("t_cmdguide_btn_open_drawer"), func() {
						m.OpenCommandGuideDrawer(ws.SelectedAgentID)
					})
				})
			})

			// 4 个主子页签（高频常用命令已按实战频率置顶排序）
			type cgTabBarKey struct {
				tab          int
				snippetCount int
				query        string
				locale       string
			}
			ui.DynamicOn(func() cgTabBarKey {
				m.tabRev.Track()
				uikit.TrackQuery()
				return cgTabBarKey{
					tab:          ws.Tab,
					snippetCount: len(ws.Snippets),
					query:        m.activeMainQuery(),
					locale:       i18n.Active(),
				}
			}, func(k cgTabBarKey) {
				tabs := []struct {
					id       int
					icon     *ui.SVG
					labelKey string
					badge    string
				}{
					{cmdGuideTabMatrix, uikit.IconGrid, "t_cmdguide_tab_matrix", fmt.Sprintf("%d", len(cmdguide.Matrix()))},
					{cmdGuideTabReference, uikit.IconBook, "t_cmdguide_tab_reference", fmt.Sprintf("%d", cmdguide.TotalCommandCount())},
					{cmdGuideTabPlaybooks, uikit.IconSparkle, "t_cmdguide_tab_playbooks", fmt.Sprintf("%d", len(cmdguide.Playbooks()))},
					{cmdGuideTabSnippets, uikit.IconTag, "t_cmdguide_tab_snippets", fmt.Sprintf("%d", k.snippetCount)},
				}
				ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
					for _, tb := range tabs {
						tbCopy := tb
						active := k.tab == tbCopy.id
						lbl := i18n.T(tbCopy.labelKey)
						if tbCopy.badge != "" {
							lbl = lbl + " (" + tbCopy.badge + ")"
						}
						uikit.RenderPillButton(p, fmt.Sprintf("cg-tab-%d", tbCopy.id), tbCopy.icon, lbl, active, func() {
							ws.Tab = tbCopy.id
							m.tabRev.Bump()
						})
					}
					if k.query != "" {
						ui.Spacer()
						uikit.RenderPillButton(p, "cg-clear-q", uikit.IconClose, i18n.Tf("t_cmdguide_clear_search", i18n.Args{"query": uikit.TruncateText(k.query, 18)}), false, func() {
							if m.host != nil {
								m.host.SetQuery("")
							}
						})
					}
				})
			})
		})

		// 主内容区：按 (tab, locale) 挂载各子页签的 ScrollView，避免筛选/点选重置滚动位置
		type cgTabSlotKey struct {
			tab    int
			locale string
		}
		ui.DynamicOn(func() cgTabSlotKey {
			m.tabRev.Track()
			return cgTabSlotKey{tab: ws.Tab, locale: i18n.Active()}
		}, func(k cgTabSlotKey) {
			switch k.tab {
			case cmdGuideTabMatrix:
				m.renderCmdGuideMatrixTab(p)
			case cmdGuideTabReference:
				m.renderCmdGuideReferenceTab(p)
			case cmdGuideTabPlaybooks:
				m.renderCmdGuidePlaybooksTab(p)
			default:
				m.renderCmdGuideSnippetsTab(p)
			}
		})
	})
}

// --- Tab 0: 跨 Agent 命令对照矩阵 (Rosetta Stone) ---

func (m *Module) renderCmdGuideMatrixTab(p uikit.Palette) {
	ws := &m.state

	ui.ScrollView().Key("cg-matrix-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(14, 18, 24, 18), style.Gap(10)).Children(func() {
			// 高频筛选与意图分类筛选行
			type matrixFilterBarKey struct {
				hotOnly bool
				cat     string
				locale  string
			}
			ui.DynamicOn(func() matrixFilterBarKey {
				m.bodyRev.Track()
				return matrixFilterBarKey{
					hotOnly: ws.MatrixHotOnly,
					cat:     ws.MatrixCatFilter,
					locale:  i18n.Active(),
				}
			}, func(fk matrixFilterBarKey) {
				ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
					uikit.RenderToggleChip(p, "mx-hot-only", i18n.T("t_cmdguide_filter_hot_only"), fk.hotOnly, func() {
						ws.MatrixHotOnly = !ws.MatrixHotOnly
						m.bodyRev.Bump()
					})

					ui.Box().Style(style.Width(1), style.Height(16), style.Background(p.Divider))
					uikit.RenderToggleChip(p, "mx-cat-all", i18n.T("t_common_all"), fk.cat == "all", func() {
						ws.MatrixCatFilter = "all"
						m.bodyRev.Bump()
					})

					for _, cat := range cmdguide.AllCategories {
						catCopy := cat
						uikit.RenderToggleChip(p, "mx-cat-"+string(catCopy), cmdGuideCategoryLabel(catCopy), fk.cat == string(catCopy), func() {
							ws.MatrixCatFilter = string(catCopy)
							m.bodyRev.Bump()
						})
					}
					ui.Spacer()
					ui.Text(i18n.T("t_cmdguide_matrix_hint")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
				})
			})

			type matrixRowsKey struct {
				hotOnly   bool
				cat       string
				query     string
				agentsRev uint64
				activeEnv string
				locale    string
			}
			ui.DynamicOn(func() matrixRowsKey {
				m.bodyRev.Track()
				uikit.TrackQuery()
				return matrixRowsKey{
					hotOnly:   ws.MatrixHotOnly,
					cat:       ws.MatrixCatFilter,
					query:     m.activeMainQuery(),
					agentsRev: ws.agentsEventRev,
					activeEnv: m.activeEnvCacheKey(),
					locale:    i18n.Active(),
				}
			}, func(rk matrixRowsKey) {
				agents := m.orderedCmdGuideAgents()
				installed := m.installedCmdGuideAgentSet()
				rows := m.cachedFilterMatrix(false, rk.hotOnly, rk.cat, rk.query)

				if len(rows) == 0 {
					m.renderCmdGuideEmptyState(p, i18n.T("t_cmdguide_empty_search"))
					return
				}

				ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
					for _, row := range rows {
						rowCopy := row
						card := ui.Column().Key("mx-row-"+rowCopy.ID).Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(8))
						uikit.StyleCard(card, p, false, false).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
								ui.Text(i18n.T(rowCopy.IntentKey)).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
								if rowCopy.Hot {
									uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_hot"))
								}
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, cmdGuideCategoryLabel(rowCopy.Category))
								ui.Text(i18n.T(rowCopy.DescKey)).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.Grow(1))
							})

							// 8 大 Agent 同义命令卡片网格（已安装主力优先置前并高亮边）
							ui.Row().Style(style.Width(style.Fill), style.Gap(7), style.Wrap(true)).Children(func() {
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

									box := ui.Column().Key("mx-cell-"+rowCopy.ID+"-"+agCopy.ID).Style(style.MinWidth(210), style.Grow(1), style.Padding(7, 9), style.Gap(5), style.Radius(8), style.Background(cellBg), style.BorderWidth(1), style.BorderColor(cellBorder))
									box.Children(func() {
										ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(5)).Children(func() {
											uikit.RenderAgentIcon(p, agCopy.BrandIconID, 14)
											ui.Text(agCopy.ShortName).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true))
											if isInst {
												ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(p.Success), style.NoShrink(true))
											}
											ui.Spacer()
											if cell.Risk == cmdguide.RiskDanger {
												uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_cmdguide_risk_danger"))
											}
										})
										primaryCmd := firstMatrixActionCommand(cell.Command)
										if primaryCmd == "" {
											ui.Text(i18n.T("t_cmdguide_matrix_none")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.SingleLine(true))
										} else {
											ui.Text(cell.Command).Style(style.FontSize(p.FS(11.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.TextColor(p.Accent), style.SingleLine(true)).Direction(ui.LeftToRight)

											ui.Row().Style(style.Width(style.Fill), style.Gap(5), style.Align(style.Center)).Children(func() {
												m.renderCompactCmdBtn(p, "mx-paste-"+rowCopy.ID+"-"+agCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true, func() {
													m.TriggerCommandAction("paste", agCopy.ShortName+" · "+i18n.T(rowCopy.IntentKey), primaryCmd, agCopy.ID, "")
												})
												m.renderCompactCmdBtn(p, "mx-copy-"+rowCopy.ID+"-"+agCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
													m.TriggerCommandAction("copy", agCopy.ShortName, primaryCmd, agCopy.ID, "")
												})
											})
										}
									})
								}
							})
						})
					}
				})
			})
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

func (m *Module) renderCmdGuideReferenceTab(p uikit.Palette) {
	ws := &m.state

	ui.ScrollView().Key("cg-ref-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(14, 18, 24, 18), style.Gap(12)).Children(func() {
			// Agent 切换栏与概览头卡
			type refAgentKey struct {
				agentID   string
				agentsRev uint64
				activeEnv string
				locale    string
			}
			ui.DynamicOn(func() refAgentKey {
				m.bodyRev.Track()
				return refAgentKey{
					agentID:   m.effectiveSelectedAgentID(),
					agentsRev: ws.agentsEventRev,
					activeEnv: m.activeEnvCacheKey(),
					locale:    i18n.Active(),
				}
			}, func(ak refAgentKey) {
				agents := m.orderedCmdGuideAgents()
				installed := m.installedCmdGuideAgentSet()
				guide, ok := cmdguide.FindGuide(ak.agentID)
				if !ok && len(agents) > 0 {
					guide = agents[0]
				}

				ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
					// Agent 切换栏（带品牌图标与已安装绿点）
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
						for _, ag := range agents {
							agCopy := ag
							active := agCopy.ID == guide.ID
							bg, border := p.Card, p.Border
							hoverBg, hoverBorder := p.CardHover, p.BorderStrong
							if active {
								bg, border = p.AccentSoft, p.AccentBorder
								hoverBg, hoverBorder = p.AccentSoft, p.AccentBorder
							}

							btn := ui.ButtonBase().Key("cg-ag-"+agCopy.ID).Style(
								style.MinHeight(30),
								style.Padding(4, 10),
								style.Radius(p.ControlRadius),
								style.Background(bg),
								style.BorderWidth(1),
								style.BorderColor(border),
								style.Hover(style.Background(hoverBg), style.BorderColor(hoverBorder)),
								style.Align(style.Center),
								style.Gap(6),
								style.Cursor(style.CursorPointer),
								style.NoShrink(true),
							).Label(agCopy.Name)
							btn.Children(func() {
								uikit.RenderAgentIcon(p, agCopy.BrandIconID, 14)
								fg := p.TextSecondary
								fw := 500
								if active {
									fg = p.Accent
									fw = 700
								}
								ui.Text(agCopy.ShortName).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(fw))), style.TextColor(fg), style.SingleLine(true))
								if installed[agCopy.ID] {
									ui.Box().Style(uikit.SizeAttr(6, 6), style.Radius(99), style.Background(p.Success), style.NoShrink(true))
								}
							})
							btn.OnClick(uikit.Action(func() {
								ws.SelectedAgentID = agCopy.ID
								m.bodyRev.Bump()
							}))
						}
					})

					// Agent 概览头卡（适用版本 + 官方文档直达 + 启动命令预览）
					hdr := ui.Row().Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(10), style.Align(style.Center), style.Wrap(true))
					uikit.StyleCard(hdr, p, false, false).Children(func() {
						uikit.RenderAgentIcon(p, guide.BrandIconID, 24)
						ui.Column().Style(style.Grow(1), style.MinWidth(220), style.Gap(2)).Children(func() {
							ui.Row().Style(style.Align(style.Center), style.Gap(7), style.Wrap(true)).Children(func() {
								ui.Text(guide.Name).Style(style.FontSize(p.FS(14.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
								uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, "CLI: "+guide.CLI)
								uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.Tf("t_cmdguide_verified_ver", i18n.Args{"ver": guide.VerifiedVersion}))
								if installed[guide.ID] {
									uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_status_installed"))
								}
							})
							ui.Text(i18n.T(guide.SummaryKey)).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))
						})
						uikit.RenderPillButton(p, "cg-launch-"+guide.ID, uikit.IconPlay, i18n.Tf("t_cmdguide_btn_launch_cli", i18n.Args{"cli": guide.CLI}), true, func() {
							m.TriggerCommandActionWithKind("run", guide.Name, guide.CLI, guide.ID, "", cmdguide.KindCLI)
						})
						if guide.DocsURL != "" {
							uikit.RenderPillButton(p, "cg-docs-"+guide.ID, uikit.IconExternalLink, i18n.T("t_cmdguide_btn_official_docs"), false, func() {
								_ = registry.OpenURL(guide.DocsURL)
							})
						}
					})
				})
			})

			// 高频筛选 + 形态筛选 + 分类筛选
			type refFilterBarKey struct {
				hotOnly bool
				kind    string
				cat     string
				locale  string
			}
			ui.DynamicOn(func() refFilterBarKey {
				m.bodyRev.Track()
				return refFilterBarKey{
					hotOnly: ws.HotOnly,
					kind:    ws.KindFilter,
					cat:     ws.CatFilter,
					locale:  i18n.Active(),
				}
			}, func(fk refFilterBarKey) {
				ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
					uikit.RenderToggleChip(p, "cg-hot-only", i18n.T("t_cmdguide_filter_hot_only"), fk.hotOnly, func() {
						ws.HotOnly = !ws.HotOnly
						m.bodyRev.Bump()
					})

					ui.Box().Style(style.Width(1), style.Height(16), style.Background(p.Divider))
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
						uikit.RenderToggleChip(p, "cg-kf-"+kfCopy.val, kfCopy.lbl, fk.kind == kfCopy.val, func() {
							ws.KindFilter = kfCopy.val
							m.bodyRev.Bump()
						})
					}

					ui.Box().Style(style.Width(1), style.Height(16), style.Background(p.Divider))
					uikit.RenderToggleChip(p, "cg-cf-all", i18n.T("t_cmdguide_cat_all"), fk.cat == "all", func() {
						ws.CatFilter = "all"
						m.bodyRev.Bump()
					})

					for _, cat := range cmdguide.AllCategories {
						catCopy := cat
						uikit.RenderToggleChip(p, "cg-cf-"+string(catCopy), cmdGuideCategoryLabel(catCopy), fk.cat == string(catCopy), func() {
							ws.CatFilter = string(catCopy)
							m.bodyRev.Bump()
						})
					}
				})
			})

			// 命令列表卡片与快捷键速查卡片
			type refListKey struct {
				agentID string
				hotOnly bool
				kind    string
				cat     string
				query   string
				locale  string
			}
			ui.DynamicOn(func() refListKey {
				m.bodyRev.Track()
				uikit.TrackQuery()
				return refListKey{
					agentID: m.effectiveSelectedAgentID(),
					hotOnly: ws.HotOnly,
					kind:    ws.KindFilter,
					cat:     ws.CatFilter,
					query:   m.activeMainQuery(),
					locale:  i18n.Active(),
				}
			}, func(lk refListKey) {
				guide, ok := cmdguide.FindGuide(lk.agentID)
				if !ok {
					agents := m.orderedCmdGuideAgents()
					if len(agents) > 0 {
						guide = agents[0]
					}
				}
				filtered := m.cachedFilterCommands(false, guide, lk.hotOnly, lk.kind, lk.cat, lk.query)

				ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
					if len(filtered) == 0 {
						m.renderCmdGuideEmptyState(p, i18n.T("t_cmdguide_empty_search"))
					} else {
						ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
							for _, entry := range filtered {
								m.renderCommandCard(p, entry)
							}
						})
					}

					if len(guide.Shortcuts) > 0 && lk.query == "" {
						scCard := ui.Column().Style(style.Width(style.Fill), style.Padding(12, 14), style.Gap(8))
						uikit.StyleCard(scCard, p, false, false).Children(func() {
							ui.Text(i18n.Tf("t_cmdguide_shortcuts_title", i18n.Args{"agent": guide.Name})).
								Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text))
							ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Wrap(true)).Children(func() {
								for idx, sc := range guide.Shortcuts {
									ui.Row().Key(fmt.Sprintf("sc-%s-%d", guide.ID, idx)).Style(style.MinWidth(230), style.Grow(1), style.Padding(7, 10), style.Gap(8), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
										ui.Box().Style(style.Padding(2, 7), style.Radius(5), style.Background(p.Card), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.NoShrink(true)).Children(func() {
											ui.Text(sc.Keys).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
										})
										ui.Text(i18n.T(sc.DescKey)).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary), style.Grow(1))
									})
								}
							})
						})
					}
				})
			})
		})
	})
}

func (m *Module) renderCommandCard(p uikit.Palette, entry cmdguide.CommandEntry) {
	card := ui.Row().Key("cmd-card-"+entry.ID).Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(10), style.Align(style.Center), style.Wrap(true))
	uikit.StyleCard(card, p, false, false).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(260), style.Gap(4)).Children(func() {
			ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {

				ui.Box().Style(style.Padding(2, 8), style.Radius(6), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {

					ui.Text(entry.Command).Style(style.FontSize(p.FS(12.5)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Accent), style.SingleLine(true)).Direction(ui.LeftToRight)
				})
				if entry.Hot {
					uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_hot"))
				}
				uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, cmdGuideKindLabel(entry.Kind))
				uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, cmdGuideCategoryLabel(entry.Category))
				if entry.Risk == cmdguide.RiskDanger {
					uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_cmdguide_risk_danger"))
				} else if entry.Risk == cmdguide.RiskConfig {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_cmdguide_risk_config"))
				}
			})

			ui.Text(i18n.T(entry.DescKey)).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text))
			if entry.Example != "" && entry.Example != entry.Command {
				ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {

					ui.Text(i18n.T("t_cmdguide_example_label")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted), style.NoShrink(true))

					ui.Text(entry.Example).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.TextSecondary), style.SingleLine(true)).Direction(ui.LeftToRight)
				})
			}
		})

		actionCmd := entry.Command
		if entry.Example != "" && strings.Contains(entry.Example, "{{") {
			actionCmd = entry.Example
		}
		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true), style.NoShrink(true)).Children(func() {
			uikit.RenderPillButton(p, "cmd-paste-"+entry.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true, func() {
				m.TriggerCommandActionWithKind("paste", entry.Command, actionCmd, entry.AgentID, "", entry.Kind)
			})

			if entry.Kind == cmdguide.KindCLI {
				uikit.RenderPillButton(p, "cmd-run-"+entry.ID, uikit.IconPlay, i18n.T("t_cmdguide_btn_run_new"), false, func() {
					m.TriggerCommandActionWithKind("run", entry.Command, actionCmd, entry.AgentID, "", entry.Kind)
				})

			}
			uikit.RenderPillButton(p, "cmd-copy-"+entry.ID, uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
				m.TriggerCommandActionWithKind("copy", entry.Command, actionCmd, entry.AgentID, "", entry.Kind)
			})

			uikit.RenderPillButton(p, "cmd-save-"+entry.ID, uikit.IconTag, i18n.T("t_cmdguide_btn_pin_snippet"), false, func() {
				m.OpenSnippetModal("", cmdGuideAgentDisplayName(entry.AgentID)+" · "+entry.Command, actionCmd, entry.AgentID, entry.Kind)
			})

		})
	})
}

// --- Tab 2: 场景实战教程 (Playbooks) ---

func (m *Module) resolveActivePlaybook(filtered []cmdguide.Playbook) (cmdguide.Playbook, bool) {
	if len(filtered) == 0 {
		return cmdguide.Playbook{}, false
	}
	for _, pb := range filtered {
		if pb.ID == m.state.SelectedPlaybookID {
			return pb, true
		}
	}
	return filtered[0], true
}

func (m *Module) renderCmdGuidePlaybooksTab(p uikit.Palette) {
	ws := &m.state

	type pbViewKey struct {
		selectedID string
		query      string
		locale     string
	}
	readPBKey := func() pbViewKey {
		m.bodyRev.Track()
		uikit.TrackQuery()
		return pbViewKey{
			selectedID: ws.SelectedPlaybookID,
			query:      m.activeMainQuery(),
			locale:     i18n.Active(),
		}
	}

	ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Align(style.Stretch)).Children(func() {
		// 左侧实战教程列表（ScrollView 外置，切换教程不重置左侧滚动位置）
		ui.Column().Style(
			style.Width(280),
			style.NoShrink(true),
			style.Height(style.Fill),
			style.MinHeight(0),
			style.Background(p.Rail),
			style.BorderColor(p.Divider),
			style.BorderWidth(style.Pad(0, 1, 0, 0).Logical()),
		).Children(func() {
			ui.ScrollView().Key("cg-pb-list-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(12, 12), style.Gap(7)).Children(func() {
					ui.DynamicOn(readPBKey, func(k pbViewKey) {
						filtered := m.cachedFilterPlaybooks(k.query)
						activePB, hasActive := m.resolveActivePlaybook(filtered)
						if !hasActive {
							ui.Text(i18n.T("t_cmdguide_empty_search")).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextMuted), style.Padding(12, 4))
							return
						}
						ui.Column().Style(style.Width(style.Fill), style.Gap(7)).Children(func() {
							for _, pb := range filtered {
								pbCopy := pb
								selected := pbCopy.ID == activePB.ID
								bg, border := p.Card, p.Border
								hoverBg, hoverBorder := p.CardHover, p.BorderStrong
								if selected {
									bg, border = p.AccentSoft, p.AccentBorder
									hoverBg, hoverBorder = p.AccentSoft, p.AccentBorder
								}
								btn := ui.ButtonBase().Key("pb-item-"+pbCopy.ID).Style(
									style.Width(style.Fill),
									style.Padding(10, 11),
									style.Radius(9),
									style.Background(bg),
									style.BorderWidth(1),
									style.BorderColor(border),
									style.Hover(style.Background(hoverBg), style.BorderColor(hoverBorder)),
									style.Cursor(style.CursorPointer),
								).Label(i18n.T(pbCopy.TitleKey))
								btn.Children(func() {
									ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
										ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
											ui.Text(i18n.T(pbCopy.TitleKey)).Style(style.FontSize(p.FS(12.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
										})
										ui.Text(i18n.T(pbCopy.SummaryKey)).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary))
										ui.Row().Style(style.Align(style.Center), style.Gap(5), style.Wrap(true)).Children(func() {
											m.renderPlaybookLevelBadge(p, pbCopy.Level)
											ui.Text(i18n.Tf("t_cmdguide_pb_steps_count", i18n.Args{"count": len(pbCopy.Steps)})).
												Style(style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted))
										})
									})
								})
								btn.OnClick(uikit.Action(func() {
									ws.SelectedPlaybookID = pbCopy.ID
									m.bodyRev.Bump()
								}))
							}
						})
					})
				})
			})
		})

		// 右侧可执行步骤详情（ScrollView 外置，后台更新不重置滚动）
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.MinHeight(0)).Children(func() {
			ui.ScrollView().Key("cg-pb-detail-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(14, 18, 24, 18), style.Gap(12)).Children(func() {
					ui.DynamicOn(readPBKey, func(k pbViewKey) {
						filtered := m.cachedFilterPlaybooks(k.query)
						activePB, hasActive := m.resolveActivePlaybook(filtered)
						if !hasActive {
							m.renderCmdGuideEmptyState(p, i18n.T("t_cmdguide_empty_search"))
							return
						}
						ui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
							hdr := ui.Column().Style(style.Width(style.Fill), style.Padding(14, 16), style.Gap(8))
							uikit.StyleCard(hdr, p, false, false).Children(func() {
								ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
									m.renderPlaybookLevelBadge(p, activePB.Level)
									ui.Text(i18n.T(activePB.TitleKey)).Style(style.FontSize(p.FS(15.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
									if activePB.LinkModuleID != "" && activePB.LinkActionKey != "" {
										uikit.RenderPillButton(p, "pb-link-"+activePB.ID, uikit.IconExternalLink, i18n.T(activePB.LinkActionKey), true, func() {
											if m.host != nil {
												m.host.Navigate(host.ModuleID(activePB.LinkModuleID), nil)
											}
										})
									}
								})
								ui.Text(i18n.T(activePB.SummaryKey)).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextSecondary))
								ui.Row().Style(style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
									ui.Text(i18n.T("t_cmdguide_pb_target_agents")).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextMuted))
									for _, agID := range activePB.TargetAgents {
										if g, ok := cmdguide.FindGuide(agID); ok {
											ui.Row().Style(style.Padding(2, 7), style.Gap(4), style.Radius(99), style.Background(p.SurfaceSub), style.Align(style.Center)).Children(func() {
												uikit.RenderAgentIcon(p, g.BrandIconID, 12)
												ui.Text(g.ShortName).Style(style.FontSize(p.FS(11)), style.TextColor(p.TextSecondary), style.SingleLine(true))
											})
										}
									}
								})
							})

							for idx, st := range activePB.Steps {
								stCopy := st
								stepCard := ui.Column().Key("pb-step-"+activePB.ID+"-"+stCopy.ID).Style(style.Width(style.Fill), style.Padding(13, 15), style.Gap(8))
								uikit.StyleCard(stepCard, p, false, false).Children(func() {
									ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
										ui.Box().Style(uikit.SizeAttr(24, 24), style.Radius(99), style.Background(p.Accent), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
											ui.Textf("%d", idx+1).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.AccentText), style.SingleLine(true))
										})
										ui.Text(i18n.T(stCopy.TitleKey)).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
										if stCopy.AgentID != "" {
											if g, ok := cmdguide.FindGuide(stCopy.AgentID); ok {
												uikit.RenderBadge(p, p.AccentSoft, p.Accent, g.ShortName)
											}
										}
									})
									ui.Text(i18n.T(stCopy.DescKey)).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))

									if stCopy.Command != "" {
										ui.Row().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(8), style.Radius(8), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Wrap(true)).Children(func() {
											ui.Text(stCopy.Command).Style(style.FontSize(p.FS(12)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.Grow(1)).Direction(ui.LeftToRight)
											uikit.RenderPillButton(p, "pb-paste-"+stCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true, func() {
												m.TriggerCommandActionWithKind("paste", i18n.T(stCopy.TitleKey), stCopy.Command, stCopy.AgentID, "", stCopy.Kind)
											})
											if stCopy.Kind == cmdguide.KindCLI {
												uikit.RenderPillButton(p, "pb-run-"+stCopy.ID, uikit.IconPlay, i18n.T("t_cmdguide_btn_run_new"), false, func() {
													m.TriggerCommandActionWithKind("run", i18n.T(stCopy.TitleKey), stCopy.Command, stCopy.AgentID, "", stCopy.Kind)
												})
											}
											uikit.RenderPillButton(p, "pb-copy-"+stCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
												m.TriggerCommandActionWithKind("copy", i18n.T(stCopy.TitleKey), stCopy.Command, stCopy.AgentID, "", stCopy.Kind)
											})
										})
									}

									if stCopy.TipKey != "" {
										ui.Row().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(6), style.Radius(7), style.Background(p.AccentSoft.Alpha(0.55)), style.Align(style.Center)).Children(func() {
											ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Accent), style.NoShrink(true))
											ui.Text(i18n.T(stCopy.TipKey)).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1))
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

func (m *Module) renderPlaybookLevelBadge(p uikit.Palette, level string) {
	switch level {
	case "beginner":
		uikit.RenderBadge(p, p.SuccessSoft, p.Success, i18n.T("t_cmdguide_level_beginner"))
	case "advanced":
		uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.T("t_cmdguide_level_advanced"))
	default:
		uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_level_workflow"))
	}
}

// --- Tab 3: 我的常用模板 (Snippets & Prompt Templates) ---

func (m *Module) renderCmdGuideSnippetsTab(p uikit.Palette) {
	ws := &m.state

	ui.ScrollView().Key("cg-snip-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Selectable().Style(style.Width(style.Fill), style.Padding(14, 18, 24, 18), style.Gap(10)).Children(func() {
			type snippetsTabKey struct {
				snippetsRev uint64
				count       int
				loadFailed  bool
				errText     string
				writable    bool
				group       string
				query       string
				locale      string
			}
			ui.DynamicOn(func() snippetsTabKey {
				m.bodyRev.Track()
				uikit.TrackQuery()
				return snippetsTabKey{
					snippetsRev: ws.snippetsRev,
					count:       len(ws.Snippets),
					loadFailed:  ws.SnippetsLoadFailed,
					errText:     ws.SnippetsErr,
					writable:    m.isDemo() || m.writable(),
					group:       ws.SnippetGroupFilter,
					query:       m.activeMainQuery(),
					locale:      i18n.Active(),
				}
			}, func(k snippetsTabKey) {
				groups := m.cachedSnippetGroups()
				filtered := m.cachedFilterSnippets(false, k.group, k.query)

				ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
					if k.loadFailed {
						ui.Row().Key("sn-load-err-banner").Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(8), style.Radius(8), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.45)), style.Align(style.Center), style.Wrap(true)).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Danger), style.NoShrink(true))
							ui.Text(i18n.Tf("t_cmdguide_banner_load_failed", i18n.Args{"err": k.errText})).
								Style(style.FontSize(p.FS(12)), style.TextColor(p.Danger), style.Grow(1))
							uikit.RenderPillButton(p, "sn-reload-btn", uikit.IconRefresh, i18n.T("t_cmdguide_btn_reload_snippets"), false, func() {
								m.reloadCmdSnippets()
							})
						})
					} else if !k.writable {
						ui.Row().Key("sn-ro-banner").Style(style.Width(style.Fill), style.Padding(8, 12), style.Gap(8), style.Radius(8), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.4)), style.Align(style.Center)).Children(func() {
							ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(14, 14), style.TextColor(p.Warning), style.NoShrink(true))
							ui.Text(i18n.T("t_cmdguide_banner_readonly")).Style(style.FontSize(p.FS(11.5)), style.TextColor(p.Warning), style.Grow(1))
						})
					}

					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
						uikit.RenderToggleChip(p, "sn-grp-all", i18n.T("t_common_all"), k.group == "all", func() {
							ws.SnippetGroupFilter = "all"
							m.bodyRev.Bump()
						})
						for _, grp := range groups {
							grpCopy := grp
							uikit.RenderToggleChip(p, "sn-grp-"+grpCopy, grpCopy, k.group == grpCopy, func() {
								ws.SnippetGroupFilter = grpCopy
								m.bodyRev.Bump()
							})
						}
						ui.Spacer()
						uikit.RenderPrimaryAction(p, "sn-add-main", uikit.IconPlus, i18n.T("t_cmdguide_btn_new_snippet"), func() {
							m.OpenSnippetModal("", "", "", "", cmdguide.KindPrompt)
						})
					})

					if len(filtered) == 0 {
						m.renderCmdGuideEmptyState(p, i18n.T("t_cmdguide_snippets_empty"))
						return
					}

					for _, sn := range filtered {
						snCopy := sn
						vars := cmdguide.ExtractPlaceholders(snCopy.Content)
						card := ui.Column().Key("sn-card-"+snCopy.ID).Style(style.Width(style.Fill), style.Padding(11, 14), style.Gap(7))
						uikit.StyleCard(card, p, snCopy.Pinned, false).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
								if snCopy.AgentID != "" {
									if g, ok := cmdguide.FindGuide(snCopy.AgentID); ok {
										uikit.RenderAgentIcon(p, g.BrandIconID, 14)
										uikit.RenderBadge(p, p.AccentSoft, p.Accent, g.ShortName)
									}
								} else {
									uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.T("t_cmdguide_agent_universal"))
								}

								ui.Text(snCopy.Title).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1))
								if snCopy.Pinned {
									uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_pinned"))
								}
								if len(vars) > 0 {
									uikit.RenderBadge(p, p.WarningSoft, p.Warning, i18n.Tf("t_cmdguide_badge_vars", i18n.Args{"count": len(vars)}))
								}
								uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, firstNonEmpty(snCopy.Group, "custom"))
							})

							ui.Box().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(7), style.Background(p.SurfaceSub), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
								ui.Text(snCopy.Content).Style(style.FontSize(p.FS(12)), style.Font(p.Mono()), style.TextColor(p.Text)).Direction(ui.LeftToRight)
							})

							ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
								uikit.RenderPillButton(p, "sn-paste-"+snCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true, func() {
									m.TriggerCommandActionWithKind("paste", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
								})
								if snCopy.Kind == cmdguide.KindCLI || snCopy.Kind == cmdguide.KindShell {
									uikit.RenderPillButton(p, "sn-run-"+snCopy.ID, uikit.IconPlay, i18n.T("t_cmdguide_btn_run_new"), false, func() {
										m.TriggerCommandActionWithKind("run", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
									})
								}
								uikit.RenderPillButton(p, "sn-copy-"+snCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
									m.TriggerCommandActionWithKind("copy", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
								})
								ui.Spacer()
								pinLbl := i18n.T("t_cmdguide_btn_pin")
								if snCopy.Pinned {
									pinLbl = i18n.T("t_cmdguide_btn_unpin")
								}
								uikit.RenderPillButton(p, "sn-pin-"+snCopy.ID, uikit.IconSparkle, pinLbl, snCopy.Pinned, func() {
									m.toggleSnippetPin(snCopy.ID)
								})
								uikit.RenderPillButton(p, "sn-edit-"+snCopy.ID, uikit.IconEdit, i18n.T("t_agents_action_edit"), false, func() {
									m.OpenSnippetModal(snCopy.ID, "", "", "", "")
								})
								uikit.RenderPillButton(p, "sn-del-"+snCopy.ID, uikit.IconTrash, i18n.T("t_profiles_action_delete"), false, func() {
									m.deleteSnippet(snCopy.ID)
								})
							})
						})
					}
				})
			})
		})
	})
}

func (m *Module) renderCmdGuideEmptyState(p uikit.Palette, msg string) {
	box := ui.Column().Style(style.Width(style.Fill), style.Padding(28, 20), style.Gap(8), style.Align(style.Center))
	uikit.StyleCard(box, p, false, false).Children(func() {

		ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(24, 24), style.TextColor(p.TextMuted))

		ui.Text(msg).Style(style.FontSize(p.FS(12.5)), style.TextColor(p.TextSecondary))
	})
}

// renderCompactCmdBtn 紧凑文字操作按钮（遵循「一律带清晰简短文字标签」规范）。
func (m *Module) renderCompactCmdBtn(p uikit.Palette, key string, icon *ui.SVG, label string, accent bool, onClick func()) {
	bg, border := p.Card, p.Border
	hoverBg, hoverBorder := p.CardHover, p.BorderStrong
	fg := p.TextSecondary
	if accent {
		bg, border = p.AccentSoft, p.AccentBorder
		hoverBg, hoverBorder = p.AccentSoft, p.AccentBorder
		fg = p.Accent
	}
	btn := ui.ButtonBase().Key("ccb-"+key).Style(
		style.Height(24),
		style.Padding(0, 8),
		style.Radius(6),
		style.Background(bg),
		style.BorderWidth(1),
		style.BorderColor(border),
		style.Hover(style.Background(hoverBg), style.BorderColor(hoverBorder)),
		style.Align(style.Center),
		style.Gap(4),
		style.Cursor(style.CursorPointer),
		style.NoShrink(true),
	).Label(label)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(11, 11), style.TextColor(fg), style.NoShrink(true))
		}
		ui.Text(label).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(fg), style.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
}
