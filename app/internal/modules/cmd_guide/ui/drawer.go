package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/cmd_guide"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const defaultTopBarHeight = 46

func effectiveTopBarHeight(bar ui.TitleBar) float32 {
	h := float32(defaultTopBarHeight)
	if bar.Height > h {
		h = bar.Height
	}
	if bar.Bottom > h {
		h = bar.Bottom
	}
	return h
}

func (m *Module) drawerMotion() s.Attr {
	if m.host != nil && m.host.IsRTL() {
		return uikit.DrawerMotionRTL
	}
	return uikit.DrawerMotion
}

func (m *Module) modalWidthFor(winW, cjkW, nonCJKDelta float32) float32 {
	w := cjkW
	if m.host != nil && !m.host.IsCJK() {
		w += nonCJKDelta
	}
	if winW > 0 && winW-32 < w {
		w = max(float32(300), winW-32)
	}
	return w
}

func (m *Module) modalWidthAttr(cjkW, nonCJKDelta float32) s.Attr {
	c := ui.Current()
	if c == nil {
		return s.Width(m.modalWidthFor(0, cjkW, nonCJKDelta))
	}
	size := c.Size()
	return s.Width(func() float32 {
		return m.modalWidthFor(size.Get().Width, cjkW, nonCJKDelta)
	})
}

// renderCommandGuideDrawer 渲染终端/工作台右侧伴随命令速查抽屉（Ctrl+Shift+/），自动感知当前活跃终端 Agent 并一键安全填入。
func (m *Module) renderCommandGuideDrawer(p uikit.Palette) {
	m.trackMountedView()
	c := ui.Current()
	ui.Show(func() bool {
		m.drawerRev.Track()
		return m.state.DrawerOpen
	}, func() {
		ui.Overlay(func() {
			m.initState()
			ws := &m.state

			back := ui.Box().Key("cgd-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(26)).Style(uikit.BackdropMotion)
			back.OnClick(uikit.Action(func() {
				ws.DrawerOpen = false
				m.drawerRev.Bump()
			}))

			topAttr := s.Top(float32(defaultTopBarHeight) + 8)
			widthAttr := s.Width(float32(470))
			if c != nil {
				tb := c.TitleBar()
				sz := c.Size()
				topAttr = s.Top(func() float32 {
					return effectiveTopBarHeight(tb.Get()) + 8
				})
				widthAttr = s.Width(func() float32 {
					winW := sz.Get().Width
					dw := float32(470)
					if winW > 0 && winW-24 < dw {
						dw = max(float32(340), winW-24)
					}
					return dw
				})
			}

			searchSig := ui.NewSignal(ws.DrawerSearch)
			ui.Watch(searchSig.Get, func(v, _ string) {
				if ws.DrawerSearch != v {
					ws.DrawerSearch = v
				}
			})
			ui.Watch(func() uint64 {
				m.drawerRev.Track()
				return m.drawerRev.Peek() ^ uikit.UIRev().Peek()
			}, func(_, _ uint64) {
				if searchSig.Peek() != ws.DrawerSearch {
					searchSig.Set(ws.DrawerSearch)
				}
			})

			panel := ui.Column().Key("cgd-panel").Selectable().Style(
				s.Position(s.Absolute),
				topAttr,
				s.InsetEnd(10),
				s.Bottom(10),
				widthAttr,
				s.Overflow(s.Clip),
				s.ZIndex(27),
				m.drawerMotion(),
			).Modal().Role(ui.RoleDialog).Label(i18n.T("t_cmdguide_drawer_title"))
				uikit.StyleFloatingPanel(panel, p, 14, true)

				panel.Children(func() {
					// 抽屉头：标题 + 当前终端感知徽标 + 打开完整页 + 关闭
					ui.Row().Style(s.Width(s.Fill), s.Padding(11, 14), s.Gap(8), s.Align(s.Center), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconBook).Style(uikit.SizeAttr(15.5, 15.5), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(i18n.T("t_cmdguide_drawer_title")).Style(s.FontSize(p.FS(13.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
							ui.Text(func() string {
								m.drawerRev.Track()
								activeCtx := m.resolveActiveTerminalContext()
								if activeCtx.HasActive {
									targetLabel := firstNonEmpty(activeCtx.Title, cmdGuideAgentDisplayName(activeCtx.AgentID), i18n.T("t_nav_module_terminal"))
									return i18n.Tf("t_cmdguide_drawer_active_term", i18n.Args{"target": targetLabel})
								}
								return i18n.T("t_cmdguide_drawer_no_active_term")
							}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
						})
						m.renderCompactCmdBtn(p, "cgd-open-full", uikit.IconExternalLink, i18n.T("t_cmdguide_btn_full_page"), false, func() {
							ws.DrawerOpen = false
							ws.SelectedAgentID = ws.DrawerAgentID
							m.drawerRev.Bump()
							m.bodyRev.Bump()
							if m.host != nil {
								m.host.Navigate(host.ModuleCommands, nil)
							}
						})
						uikit.RenderIconButton(p, "cgd-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							ws.DrawerOpen = false
							m.drawerRev.Bump()
						})
					})

					// 搜索框 + 3 个紧凑子页签（搜索框常驻不随过滤重挂，避免丢焦点）
					ui.Column().Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(7), s.Background(p.Card), s.BorderColor(p.Divider), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
								box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
								uikit.StyleInputBox(box, p, false)
								box.Children(func() {
									ui.TextInputBase(searchSig).
										Placeholder(i18n.T("t_cmdguide_drawer_search_ph")).
										Key("cgd-search").
										Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text)).
										Label(i18n.T("t_cmdguide_drawer_search_ph"))
								})
							})
							ui.Show(func() bool { return searchSig.Get() != "" }, func() {
								m.renderCompactCmdBtn(p, "cgd-clear-s", uikit.IconClose, i18n.T("t_common_clear"), false, func() {
									ws.DrawerSearch = ""
									searchSig.Set("")
									uikit.MarkScopedUpdate()
								})
							})
						})
						type drawerTabsKey struct {
							tab    int
							locale string
						}
						ui.DynamicOn(func() drawerTabsKey {
							m.drawerRev.Track()
							return drawerTabsKey{tab: ws.DrawerTab, locale: i18n.Active()}
						}, func(tk drawerTabsKey) {
							ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true)).Children(func() {
								for _, tb := range []struct {
									id       int
									labelKey string
								}{
									{0, "t_cmdguide_drawer_tab_agent"},
									{1, "t_cmdguide_drawer_tab_matrix"},
									{2, "t_cmdguide_drawer_tab_snippets"},
								} {
									tbCopy := tb
									uikit.RenderToggleChip(p, fmt.Sprintf("cgd-t-%d", tbCopy.id), i18n.T(tbCopy.labelKey), tk.tab == tbCopy.id, func() {
										ws.DrawerTab = tbCopy.id
										m.drawerRev.Bump()
									})
								}
							})
						})
					})

					// 抽屉主体滚动容器外置（只挂载一次，防止点选/筛选/搜索/后台刷新重置滚动位置）
					type drawerBodyKey struct {
						tab         int
						agentID     string
						hotOnly     bool
						query       string
						agentsRev   uint64
						activeEnv   string
						snippetsRev uint64
						projRev     uint64
						activeCWD   string
						loadFailed  bool
						writable    bool
						locale      string
					}
					ui.ScrollView().Key("cgd-body-scroll").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
						ui.Column().Selectable().Style(s.Width(s.Fill), s.Padding(10, 12, 18, 12), s.Gap(8)).Children(func() {
							ui.DynamicOn(func() drawerBodyKey {
								m.drawerRev.Track()
								return drawerBodyKey{
									tab:         ws.DrawerTab,
									agentID:     ws.DrawerAgentID,
									hotOnly:     ws.DrawerHotOnly,
									query:       searchSig.Get(),
									agentsRev:   ws.agentsEventRev,
									activeEnv:   m.activeEnvCacheKey(),
									snippetsRev: ws.snippetsRev,
									projRev:     ws.projectSnippetsRev,
									activeCWD:   m.activeTerminalCWD(),
									loadFailed:  ws.SnippetsLoadFailed,
									writable:    m.isDemo() || m.writable(),
									locale:      i18n.Active(),
								}
							}, func(k drawerBodyKey) {
								m.renderCmdGuideDrawerBody(p, k.query)
							})
						})
					})
				})
		})
	})
}

func (m *Module) renderCmdGuideDrawerBody(p uikit.Palette, rawQuery string) {
	ws := &m.state
	q := strings.TrimSpace(rawQuery)

	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		switch ws.DrawerTab {
		case 0:
			// 高频筛选 + Agent 速切芯片
			agents := m.orderedCmdGuideAgents()
			guide, ok := cmdguide.FindGuide(ws.DrawerAgentID)
			if !ok && len(agents) > 0 {
				guide = agents[0]
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Wrap(true), s.Align(s.Center)).Children(func() {
				uikit.RenderToggleChip(p, "cgd-hot-only", i18n.T("t_cmdguide_filter_hot_only"), ws.DrawerHotOnly, func() {
					ws.DrawerHotOnly = !ws.DrawerHotOnly
					m.drawerRev.Bump()
				})

				ui.Box().Style(s.Width(1), s.Height(14), s.Background(p.Divider))
				for _, ag := range agents {
					agCopy := ag
					uikit.RenderToggleChip(p, "cgd-ag-"+agCopy.ID, agCopy.ShortName, guide.ID == agCopy.ID, func() {
						ws.DrawerAgentID = agCopy.ID
						m.drawerRev.Bump()
					})
				}
			})
			hasProjectSnippets := m.renderDrawerProjectSnippetsSection(p, q)
			list := m.cachedFilterCommands(true, guide, ws.DrawerHotOnly, "", "", q)
			if len(list) == 0 {
				if !hasProjectSnippets {
					ui.Text(i18n.T("t_cmdguide_empty_search")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted), s.Padding(16, 4))
				}
				return
			}
			for _, entry := range list {
				eCopy := entry
				actionCmd := eCopy.Command
				if eCopy.Example != "" && strings.Contains(eCopy.Example, "{{") {
					actionCmd = eCopy.Example
				}

				row := ui.Column().Key("cgd-cmd-"+eCopy.ID).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(4), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border))
				row.Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(eCopy.Command).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Accent), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
						if eCopy.Hot {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_hot"))
						}
						uikit.RenderBadge(p, p.SurfaceSub, p.TextMuted, cmdGuideKindLabel(eCopy.Kind))
						if eCopy.Risk == cmdguide.RiskDanger {
							uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_cmdguide_risk_danger"))
						}
					})

					ui.Text(i18n.T(eCopy.DescKey)).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextSecondary))
					ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center)).Children(func() {
						m.renderCompactCmdBtn(p, "cgd-p-"+eCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true, func() {
							m.TriggerCommandActionWithKind("paste", eCopy.Command, actionCmd, eCopy.AgentID, "", eCopy.Kind)
						})
						if eCopy.Kind == cmdguide.KindCLI {
							m.renderCompactCmdBtn(p, "cgd-r-"+eCopy.ID, uikit.IconPlay, i18n.T("t_cmdguide_btn_run_new"), false, func() {
								m.TriggerCommandActionWithKind("run", eCopy.Command, actionCmd, eCopy.AgentID, "", eCopy.Kind)
							})
						}
						m.renderCompactCmdBtn(p, "cgd-c-"+eCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
							m.TriggerCommandActionWithKind("copy", eCopy.Command, actionCmd, eCopy.AgentID, "", eCopy.Kind)
						})
					})
				})
			}

		case 1:
			// 紧凑跨 Agent 对照视图（按真实使用频率置顶常用意图）
			rows := m.cachedFilterMatrix(true, false, "", q)
			agents := m.orderedCmdGuideAgents()
			showAgents := agents
			if len(showAgents) > 4 {
				showAgents = showAgents[:4]
			}
			for _, r := range rows {
				rCopy := r

				box := ui.Column().Key("cgd-mx-"+rCopy.ID).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border))
				box.Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(i18n.T(rCopy.IntentKey)).Style(s.FontSize(p.FS(12.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
						if rCopy.Hot {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_hot"))
						}
					})
					for _, ag := range showAgents {
						agCopy := ag
						cell := rCopy.Cells[agCopy.ID]
						cmd := firstMatrixActionCommand(cell.Command)
						ui.Row().Key("cgd-mxc-"+rCopy.ID+"-"+agCopy.ID).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
							ui.Text(agCopy.ShortName).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextMuted), s.Width(74), s.NoShrink(true), s.SingleLine(true))
							if cmd == "" {
								ui.Text(i18n.T("t_cmdguide_matrix_none")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted), s.Grow(1), s.SingleLine(true))
							} else {
								ui.Text(cell.Command).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Accent), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
								m.renderCompactCmdBtn(p, "cgd-mxp-"+rCopy.ID+"-"+agCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), false, func() {
									m.TriggerCommandAction("paste", agCopy.ShortName, cmd, agCopy.ID, "")
								})
							}
						})
					}
				})
			}

		default:
			// 当前项目目录向上发现的 .wt.json / .deck_snippets.json 片段区
			m.renderDrawerProjectSnippetsSection(p, q)

			// 我的常用模板
			if ws.SnippetsLoadFailed {
				ui.Row().Key("cgd-sn-err").Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Radius(8), s.Background(p.DangerSoft), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.45)), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text(i18n.Tf("t_cmdguide_banner_load_failed", i18n.Args{"err": ws.SnippetsErr})).
						Style(s.FontSize(p.FS(11)), s.TextColor(p.Danger), s.Grow(1))
					m.renderCompactCmdBtn(p, "cgd-sn-reload", uikit.IconRefresh, i18n.T("t_cmdguide_btn_reload_snippets"), false, func() {
						m.reloadCmdSnippets()
					})
				})
			} else if !m.isDemo() && !m.writable() {
				ui.Row().Key("cgd-sn-ro").Style(s.Width(s.Fill), s.Padding(7, 10), s.Gap(6), s.Radius(8), s.Background(p.WarningSoft), s.BorderWidth(1), s.BorderColor(p.Warning.Alpha(0.4)), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("t_cmdguide_banner_readonly")).Style(s.FontSize(p.FS(11)), s.TextColor(p.Warning), s.Grow(1))
				})
			}
			filteredSnippets := m.cachedFilterSnippets(true, "all", q)
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				ui.Text(i18n.Tf("t_cmdguide_drawer_snippets_count", i18n.Args{"count": len(filteredSnippets)})).
					Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.Grow(1))
				m.renderCompactCmdBtn(p, "cgd-new-snip", uikit.IconPlus, i18n.T("t_cmdguide_btn_new_snippet"), true, func() {
					m.OpenSnippetModal("", "", "", ws.DrawerAgentID, cmdguide.KindPrompt)
				})
			})
			for _, sn := range filteredSnippets {
				snCopy := sn

				box := ui.Column().Key("cgd-sn-"+snCopy.ID).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(5), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border))
				box.Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Text(snCopy.Title).Style(s.FontSize(p.FS(12)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
						if snCopy.Pinned {
							uikit.RenderBadge(p, p.AccentSoft, p.Accent, i18n.T("t_cmdguide_badge_pinned"))
						}
					})

					ui.Text(uikit.TruncateText(snCopy.Content, 90)).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Accent), s.SingleLine(true)).Direction(ui.LeftToRight)
					ui.Row().Style(s.Gap(5)).Children(func() {
						m.renderCompactCmdBtn(p, "cgd-snp-"+snCopy.ID, uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true, func() {
							m.TriggerCommandActionWithKind("paste", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
						})
						m.renderCompactCmdBtn(p, "cgd-snc-"+snCopy.ID, uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
							m.TriggerCommandActionWithKind("copy", snCopy.Title, snCopy.Content, snCopy.AgentID, snCopy.ID, snCopy.Kind)
						})
					})
				})
			}
		}
	})
}

func (m *Module) renderDrawerProjectSnippetsSection(p uikit.Palette, query string) bool {
	cwd, discovered := m.discoverActiveProjectSnippets()
	if len(discovered) == 0 {
		return false
	}
	matched := m.cachedFilterProjectSnippets(cwd, discovered, query)
	if len(matched) == 0 {
		return false
	}

	ui.Column().Key("cgd-proj-snippets").Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(6), s.Radius(9), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.AccentBorder.Alpha(0.65))).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {

			ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))

			ui.Text(i18n.T("t_term_act_project_snippets")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
			uikit.RenderBadge(p, p.AccentSoft, p.Accent, fmt.Sprintf("%d", len(matched)))
			ui.Spacer()

			if base := filepath.Base(strings.TrimRight(cwd, `/\`)); base != "" && base != "." {

				ui.Text(base).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
			}
		})

		for i, ps := range matched {
			psCopy := ps
			cleanCmd := strings.TrimRight(psCopy.Input, "\r\n")

			row := ui.Column().Key(fmt.Sprintf("cgd-ps-%d-%s", i, psCopy.Name)).Style(s.Width(s.Fill), s.Padding(7, 9), s.Gap(4), s.Radius(7), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.Border))
			row.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {

					ui.Text(psCopy.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true))
					if src := filepath.Base(psCopy.SourcePath); src != "" && src != "." {
						uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, src)
					}
				})
				if psCopy.Description != "" {

					ui.Text(psCopy.Description).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextSecondary))
				}

				ui.Text(uikit.TruncateText(strings.Join(strings.Fields(cleanCmd), " "), 90)).
					Style(s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Accent), s.SingleLine(true)).Direction(ui.LeftToRight)
				ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
					m.renderCompactCmdBtn(p, fmt.Sprintf("cgd-psp-%d", i), uikit.IconTerminal, i18n.T("t_cmdguide_btn_paste"), true, func() {
						m.pasteProjectSnippetIntoTerminal(psCopy)
					})
					m.renderCompactCmdBtn(p, fmt.Sprintf("cgd-psc-%d", i), uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
						m.TriggerCommandActionWithKind("copy", psCopy.Name, cleanCmd, "", "", cmdguide.KindShell)
					})
				})
			})
		}
	})
	return true
}

func (m *Module) renderSnippetEditModal(p uikit.Palette) {
	m.trackMountedView()
	ws := &m.state
	ui.Show(func() bool {
		m.modalRev.Track()
		return ws.SnippetModalOpen
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("cg-snm", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					m.closeSnippetModal()
				}),
			})
			back := ui.Box().Key("cg-snm-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(36)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 36)

			title := i18n.T("t_cmdguide_modal_snippet_new")
			if ws.SnippetEditID != "" {
				title = i18n.T("t_cmdguide_modal_snippet_edit")
			}

			ui.Column().Key("cg-snm-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(37), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cg-snm-panel").Selectable().Style(m.modalWidthAttr(520, 40), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(title)
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center)).Children(func() {
							ui.Text(title).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "cg-snm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								m.closeSnippetModal()
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							ui.DynamicOn(func() string {
								m.modalRev.Track()
								return ws.SnippetModalErr
							}, func(errText string) {
								if errText != "" {
									ui.Text(errText).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
								}
							})
							ui.Column().Style(s.Gap(4)).Children(func() {
								ui.Text(i18n.T("t_cmdguide_field_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
								uikit.RenderStyledInput(p, "cg-snm-title", &ws.SnippetTitleDraft, i18n.T("t_cmdguide_field_title_ph"), i18n.T("t_cmdguide_field_title"), false)
							})

							ui.Column().Style(s.Gap(4)).Children(func() {
								ui.Text(i18n.T("t_cmdguide_field_content")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
								ui.TextAreaBase(uikit.BindString(&ws.SnippetContentDraft)).
									Placeholder(i18n.T("t_cmdguide_field_content_ph")).
									Key("cg-snm-content").
									Style(s.Width(s.Fill), s.Height(110), s.Padding(8, 10), s.Radius(8), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Font(p.Mono()), s.FontSize(p.FS(12)), s.TextColor(p.Text)).
									Direction(ui.LeftToRight).
									Label(i18n.T("t_cmdguide_field_content"))
								ui.Text(i18n.T("t_cmdguide_field_vars_hint")).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.TextMuted))
							})

							ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
								ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
									ui.Text(i18n.T("t_cmdguide_field_group")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
									uikit.RenderStyledInput(p, "cg-snm-group", &ws.SnippetGroupDraft, "agent / git / dev / review", i18n.T("t_cmdguide_field_group"), false)
								})
								ui.Column().Style(s.Grow(1), s.Gap(4)).Children(func() {
									ui.Text(i18n.T("t_cmdguide_field_kind")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
									type snippetKindKey struct {
										kind   string
										locale string
									}
									ui.DynamicOn(func() snippetKindKey {
										m.modalRev.Track()
										return snippetKindKey{kind: ws.SnippetKindDraft, locale: i18n.Active()}
									}, func(kk snippetKindKey) {
										ui.Row().Style(s.Gap(4), s.Wrap(true)).Children(func() {
											for _, kd := range []cmdguide.CommandKind{cmdguide.KindSlash, cmdguide.KindCLI, cmdguide.KindPrompt, cmdguide.KindShell} {
												kdCopy := kd
												uikit.RenderToggleChip(p, "cg-snm-k-"+string(kdCopy), cmdGuideKindLabel(kdCopy), kk.kind == string(kdCopy), func() {
													ws.SnippetKindDraft = string(kdCopy)
													m.modalRev.Bump()
												})
											}
										})
									})
								})
							})

							ui.Column().Style(s.Gap(4)).Children(func() {
								ui.Text(i18n.T("t_cmdguide_field_agent")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
								type snippetAgentKey struct {
									agent  string
									locale string
								}
								ui.DynamicOn(func() snippetAgentKey {
									m.modalRev.Track()
									return snippetAgentKey{agent: ws.SnippetAgentDraft, locale: i18n.Active()}
								}, func(ak snippetAgentKey) {
									ui.Row().Style(s.Gap(5), s.Wrap(true)).Children(func() {
										uikit.RenderToggleChip(p, "cg-snm-ag-all", i18n.T("t_cmdguide_agent_universal"), ak.agent == "", func() {
											ws.SnippetAgentDraft = ""
											m.modalRev.Bump()
										})
										for _, g := range cmdguide.Catalog() {
											gCopy := g
											uikit.RenderToggleChip(p, "cg-snm-ag-"+gCopy.ID, gCopy.ShortName, ak.agent == gCopy.ID, func() {
												ws.SnippetAgentDraft = gCopy.ID
												m.modalRev.Bump()
											})
										}
									})
								})
							})

							type snippetPinKey struct {
								pinned bool
								locale string
							}
							ui.DynamicOn(func() snippetPinKey {
								m.modalRev.Track()
								return snippetPinKey{pinned: ws.SnippetPinnedDraft, locale: i18n.Active()}
							}, func(pk snippetPinKey) {
								ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
									uikit.RenderToggleChip(p, "cg-snm-pin", i18n.T("t_cmdguide_btn_pin"), pk.pinned, func() {
										ws.SnippetPinnedDraft = !ws.SnippetPinnedDraft
										m.modalRev.Bump()
									})
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "cg-snm-cancel", nil, i18n.T("t_modals_action_close"), false, func() {
								m.closeSnippetModal()
							})
							uikit.RenderPrimaryAction(p, "cg-snm-save", uikit.IconCheck, i18n.T("t_common_save"), func() {
								m.saveSnippetFromModal()
							})
						})
					})
				})
		})
	})
}

func (m *Module) renderPlaceholderFillModal(p uikit.Palette) {
	m.trackMountedView()
	ws := &m.state
	ui.Show(func() bool {
		m.modalRev.Track()
		return ws.FillModalOpen
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			if ws.FillValues == nil {
				ws.FillValues = map[string]string{}
			}

			mask := uikit.NewDialogMaskLock("cg-flm", uikit.DialogMaskLockOptions{
				OnClose: uikit.Action(func() {
					ws.FillModalOpen = false
					m.modalRev.Bump()
				}),
			})
			back := ui.Box().Key("cg-flm-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(37)).Style(uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 37)

			previewRev := ui.NewSignal(uint64(0))

			ui.Column().Key("cg-flm-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(38), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("cg-flm-panel").Selectable().Style(m.modalWidthAttr(480, 40), s.Overflow(s.Clip)).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_cmdguide_modal_fill_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)
					panel.Children(func() {
						ui.Row().Style(s.Padding(12, 16), s.Align(s.Center)).Children(func() {
							ui.Text(i18n.T("t_cmdguide_modal_fill_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.Grow(1))
							uikit.RenderIconButton(p, "cg-flm-close", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
								ws.FillModalOpen = false
								m.modalRev.Bump()
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
							for _, v := range ws.FillVars {
								vCopy := v
								valSig := ui.NewSignal(ws.FillValues[vCopy])
								ui.Watch(valSig.Get, func(val, _ string) {
									if ws.FillValues == nil {
										ws.FillValues = map[string]string{}
									}
									ws.FillValues[vCopy] = val
									previewRev.Set(previewRev.Peek() + 1)
								})
								ui.Column().Style(s.Gap(3)).Children(func() {
									ui.Text(vCopy).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
									box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
									uikit.StyleInputBox(box, p, false)
									box.Children(func() {
										ui.TextInputBase(valSig).
											Placeholder("{{" + vCopy + "}}").
											OnSubmit(uikit.Action(func() {
												m.executeFilledCommand(ws.FillMode)
											})).
											Key("cg-flm-v-" + vCopy).
											Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12.5)), s.TextColor(p.Text)).
											Label("{{" + vCopy + "}}")
									})
								})
							}

							ui.DynamicOn(func() string {
								m.modalRev.Track()
								return ws.FillError
							}, func(errText string) {
								if errText != "" {
									ui.Text(errText).Style(s.FontSize(p.FS(12)), s.TextColor(p.Danger))
								}
							})
							ui.Column().Style(s.Gap(3)).Children(func() {
								ui.Text(i18n.T("t_cmdguide_modal_fill_preview")).Style(s.FontSize(p.FS(11)), s.TextColor(p.TextMuted))
								ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(7), s.Background(p.SurfaceSub), s.BorderWidth(1), s.BorderColor(p.Border)).Children(func() {
									ui.Text(func() string {
										_ = previewRev.Get()
										m.modalRev.Track()
										return m.fillPreviewForModal()
									}).Style(s.FontSize(p.FS(12)), s.Font(p.Mono()), s.TextColor(p.Accent)).Direction(ui.LeftToRight)
								})
							})
						})

						ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

						ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
							uikit.RenderPillButton(p, "cg-flm-copy", uikit.IconCopy, i18n.T("t_common_copy"), false, func() {
								m.executeFilledCommand("copy")
							})

							ui.Spacer()
							uikit.RenderPillButton(p, "cg-flm-cancel", nil, i18n.T("t_modals_action_close"), false, func() {
								ws.FillModalOpen = false
								m.modalRev.Bump()
							})

							actLbl := i18n.T("t_cmdguide_btn_paste")
							actIcon := uikit.IconTerminal
							if ws.FillMode == "run" {
								actLbl = i18n.T("t_cmdguide_btn_run_new")
								actIcon = uikit.IconPlay
							}
							uikit.RenderPrimaryAction(p, "cg-flm-go", actIcon, actLbl, func() {
								m.executeFilledCommand(ws.FillMode)
							})
						})
					})
				})
		})
	})
}
