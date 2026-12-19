package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	railTabChats       = 0
	railTabSchedules   = 1
	railTabOrchestrate = 2
)

type headerTitleKey struct {
	threadID string
	renaming bool
}

// Render mounts the Native Agent Harness UI:
// - Empty state: ChatGPT-style calm centered greeting + rounded Composer (MaxWidth 780) + quick-start chips.
// - Active thread: ultra-quiet slim header + centered reading column (MaxWidth 820, strictly left-aligned) + bottom rounded Composer.
func (m *Module) Render(p uikit.Palette) {
	ui.Show(func() bool {
		m.drawerRev.Track()
		return m.loadingSettings
	}, func() {
		ui.Text(tr("loading")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted), s.Padding(16))
	}, func() { m.renderChat(p) })
}

func (m *Module) renderChat(p uikit.Palette) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Background(p.Canvas),
		uikit.PageEnterMotion,
	).Children(func() {
		ui.Show(func() bool {
			m.railRev.Track()
			return !m.hideHistory
		}, func() {
			m.renderHistoryRail(p)
		})

		ui.Column().Style(
			s.Grow(1),
			s.Height(s.Fill),
			s.MinWidth(0),
			s.MinHeight(0),
		).Children(func() {
			ui.Show(func() bool {
				m.railRev.Track()
				return m.railTab == railTabOrchestrate && m.orchPane() != nil
			}, func() {
				if orch := m.orchPane(); orch != nil {
					ui.Show(func() bool {
						m.railRev.Track()
						return m.hideHistory
					}, func() {
						ui.Row().Key("as_orch_expand_bar").Style(
							s.Width(s.Fill),
							s.Padding(6, 12, 0, 12),
							s.Gap(6),
							s.Align(s.Center),
							s.NoShrink(true),
						).Children(func() {
							uikit.RenderPillButton(p, "as_orch_expand_rail", uikit.IconSidebar, tr("chat_show"), false, func() {
								m.hideHistory = false
								m.railRev.Bump()
							})
						})
					})
					orch.RenderMain(p)
				}
			}, func() {
				m.renderAlertStrips(p)

				ui.Show(func() bool {
					m.chatRev.Track()
					return m.threadID != ""
				}, func() {
					m.renderActiveThreadView(p)
				}, func() {
					m.renderEmptyStateView(p)
				})
			})
		})
	})
}

func (m *Module) renderEmptyStateView(p uikit.Palette) {
	ui.Column().Key("as_welcome").Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
	).Children(func() {
		// Compact top-left expand rail + new chat ONLY when left rail is collapsed (ZERO second top bar!).
		ui.Show(func() bool {
			m.railRev.Track()
			return m.hideHistory
		}, func() {
			ui.Row().Key("as_empty_rail_bar").Style(
				s.Width(s.Fill),
				s.Padding(8, 16, 0, 16),
				s.Gap(6),
				s.Align(s.Center),
				s.NoShrink(true),
			).Children(func() {
				uikit.RenderPillButton(p, "as_expand_rail", uikit.IconSidebar, tr("chat_show"), false, func() {
					m.hideHistory = false
					m.railRev.Bump()
				})
				uikit.RenderPillButton(p, "as_top_new_chat", uikit.IconPlus, tr("chat_new"), false, m.newChat)
			})
		})

		// Calm vertically balanced centered empty canvas (optical sweet spot, MaxWidth 780).
		ui.Column().Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinWidth(0),
			s.MinHeight(0),
			s.Align(s.Center),
			s.Padding(0, 24),
		).Children(func() {
			ui.Box().Style(s.Grow(2), s.MinHeight(20))

			ui.Column().Key("as_empty_center").Style(
				s.Width(s.Fill),
				s.MaxWidth(p.FS(780)),
				s.Align(s.Center),
				s.Gap(12),
				s.NoShrink(true),
			).Children(func() {
				m.renderWelcomeHeader(p)
				m.renderWelcomeServiceStrip(p)
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
					m.renderComposerPopups(p)
					m.renderComposer(p, true)
				})
				m.renderQuickStartChips(p)
			})

			ui.Box().Style(s.Grow(3), s.MinHeight(28))
		})
	})
}

func (m *Module) renderActiveThreadView(p uikit.Palette) {
	ui.Column().Key("as_active_thread").Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
	).Children(func() {
		m.renderActiveHeader(p)
		m.renderLiveBoardsStrip(p)
		m.renderTranscript(p)

		// Bottom-docked ChatGPT-style rounded Composer aligned with the 820px reading column.
		ui.Column().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.NoShrink(true),
			s.Padding(6, 20, 14, 20),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(p.FS(820))).Children(func() {
				m.renderComposerPopups(p)
				m.renderComposer(p, false)
			})
		})
	})
}

func (m *Module) renderLiveBoardsStrip(p uikit.Palette) {
	ui.DynamicOn(func() string {
		m.chatRev.Track()
		m.liveRev.Track()
		c := m.currentChat()
		if c.ID == "" {
			return ""
		}
		todos := m.activeTodosFor(c)
		tasks := m.activeTeamTasksFor(c)
		if len(todos) == 0 && len(tasks) == 0 {
			return ""
		}
		return c.ID + "|" + strconv.FormatBool(m.todoExpanded) + "|" + strconv.FormatBool(m.teamExpanded) + "|" + todosSignature(todos) + "|" + teamTasksSignature(tasks)
	}, func(sig string) {
		if sig == "" {
			return
		}
		c := m.currentChat()
		todos := m.activeTodosFor(c)
		tasks := m.activeTeamTasksFor(c)
		if len(todos) == 0 && len(tasks) == 0 {
			return
		}
		ui.Column().Key("as_live_boards").Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.NoShrink(true),
			s.Padding(8, 20, 2, 20),
		).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(p.FS(820)), s.Gap(6)).Children(func() {
				if len(todos) > 0 {
					doneCount := 0
					items := make([]uikit.HarnessTodoItem, len(todos))
					for i, it := range todos {
						if it.Status == assistant.TodoCompleted {
							doneCount++
						}
						items[i] = uikit.HarnessTodoItem{
							ID:      it.ID,
							Content: it.Content,
							Status:  string(it.Status),
						}
					}
					exp := m.todoExpanded
					uikit.RenderHarnessTodoBar(p, uikit.HarnessTodoBarProps{
						Key:         c.ID,
						Title:       fmt.Sprintf("%s (%d/%d)", tr("dsh_todo_title"), doneCount, len(todos)),
						Items:       items,
						DefaultOpen: true,
						Expanded:    &exp,
						OnToggle: func(open bool) {
							m.todoExpanded = open
						},
					})
				}
				if len(tasks) > 0 {
					doneCount := 0
					items := make([]uikit.HarnessTeamTask, len(tasks))
					for i, tk := range tasks {
						if tk.Status == assistant.TeamTaskDone {
							doneCount++
						}
						items[i] = uikit.HarnessTeamTask{
							ID:        tk.ID,
							Title:     tk.Title,
							Assignee:  tk.Assignee,
							Status:    string(tk.Status),
							DependsOn: tk.DependsOn,
						}
					}
					exp := m.teamExpanded
					uikit.RenderHarnessTeamCard(p, uikit.HarnessTeamCardProps{
						Key:         c.ID,
						Title:       fmt.Sprintf("%s (%d/%d)", tr("dsh_team_title"), doneCount, len(tasks)),
						Tasks:       items,
						DefaultOpen: true,
						Expanded:    &exp,
						OnToggle: func(open bool) {
							m.teamExpanded = open
						},
					})
				}
			})
		})
	})
}

func (m *Module) activeTodosFor(c assistant.Conversation) []assistant.TodoItem {
	if lv, ok := m.liveTurns[c.ID]; ok && len(lv.Todos) > 0 {
		return lv.Todos
	}
	return c.Todos
}

func (m *Module) activeTeamTasksFor(c assistant.Conversation) []assistant.TeamTask {
	if lv, ok := m.liveTurns[c.ID]; ok && len(lv.TeamTasks) > 0 {
		return lv.TeamTasks
	}
	return c.TeamTasks
}

func todosSignature(items []assistant.TodoItem) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(items) * 24)
	for _, it := range items {
		b.WriteString(it.ID)
		b.WriteByte(':')
		b.WriteString(string(it.Status))
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(len(it.Content)))
		b.WriteByte(';')
	}
	return b.String()
}

func teamTasksSignature(tasks []assistant.TeamTask) string {
	if len(tasks) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(tasks) * 32)
	for _, tk := range tasks {
		b.WriteString(tk.ID)
		b.WriteByte(':')
		b.WriteString(string(tk.Status))
		b.WriteByte(':')
		b.WriteString(tk.Assignee)
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(tk.Revision))
		b.WriteByte(';')
	}
	return b.String()
}

func (m *Module) railTabToChoice(tab int, hasOrch bool) int {
	if !hasOrch {
		if tab == railTabSchedules {
			return 1
		}
		return 0
	}
	switch tab {
	case railTabOrchestrate:
		return 1
	case railTabSchedules:
		return 2
	default:
		return 0
	}
}

func (m *Module) choiceToRailTab(choice int, hasOrch bool) int {
	if !hasOrch {
		if choice == 1 {
			return railTabSchedules
		}
		return railTabChats
	}
	switch choice {
	case 1:
		return railTabOrchestrate
	case 2:
		return railTabSchedules
	default:
		return railTabChats
	}
}

func (m *Module) renderHistoryRail(p uikit.Palette) {
	hasOrch := m.orchPane() != nil
	railTabSig := ui.NewSignal(m.railTabToChoice(m.railTab, hasOrch))
	firstTabSync := true
	ui.Watch(railTabSig.Get, func(v, _ int) {
		if firstTabSync {
			firstTabSync = false
			return
		}
		nextTab := m.choiceToRailTab(v, m.orchPane() != nil)
		if m.railTab != nextTab {
			m.railTab = nextTab
			m.railRev.Bump()
		}
	})
	ui.Watch(func() int {
		m.railRev.Track()
		return m.railTabToChoice(m.railTab, m.orchPane() != nil)
	}, func(v, _ int) {
		if railTabSig.Peek() != v {
			railTabSig.Set(v)
		}
	})

	ui.Column().Key("as_history_rail").Style(
		s.Width(p.FS(220)),
		s.Height(s.Fill),
		s.MinHeight(0),
		s.NoShrink(true),
		s.Background(p.SurfaceSub),
		s.BorderColor(p.Divider),
		s.BorderWidth(s.Pad(0, 1, 0, 0).Logical()),
		s.Padding(8, 8, 8, 8),
		s.Gap(8),
	).Children(func() {
		// Top row: Primary + New Chat + subtle Collapse button.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
			newBtn := uikit.RenderPrimaryAction(p, "as_new_chat", uikit.IconPlus, tr("chat_new"), m.newChat)
			newBtn.Style(s.Grow(1), s.Justify(s.Center), s.MinWidth(0), s.Padding(0, 8))

			hideBtn := ui.ButtonBase().Key("as_collapse_rail").Label(tr("chat_hide")).Style(
				s.MinHeight(28),
				s.Padding(0, 7),
				s.Radius(p.ControlRadius),
				s.Align(s.Center),
				s.Gap(4),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Background(p.Card.Alpha(0.70)),
				s.BorderWidth(1),
				s.BorderColor(p.Border),
				s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
				uikit.ControlMotion,
			)
			hideBtn.Children(func() {
				ui.Icon(uikit.IconSidebar).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextSecondary), s.NoShrink(true))
				ui.Text(tr("chat_hide")).Style(
					s.FontSize(p.FS(11)),
					s.FontWeight(s.Weight(p.FW(500))),
					s.TextColor(p.TextSecondary),
					s.SingleLine(true),
				)
			})
			hideBtn.OnClick(uikit.Action(func() {
				m.hideHistory = true
				m.railRev.Bump()
			}))
		})

		// Segmented rail mode switcher: Chat | [Orchestrate] | Schedules (with count badges when >0).
		ui.DynamicOn(func() string {
			m.railRev.Track()
			orch := m.orchPane()
			if orch == nil {
				return fmt.Sprintf("2|%d", len(m.state.Tasks))
			}
			return fmt.Sprintf("3|%d|%d", orch.AttentionBadgeCount(), len(m.state.Tasks))
		}, func(_ string) {
			orch := m.orchPane()
			schedLabel := tr("drawer_schedules")
			if len(m.state.Tasks) > 0 {
				schedLabel = fmt.Sprintf("%s (%d)", tr("drawer_schedules"), len(m.state.Tasks))
			}
			if orch != nil {
				orchLabel := i18n.T("t_rl_tab_orchestrate")
				if attn := orch.AttentionBadgeCount(); attn > 0 {
					orchLabel = fmt.Sprintf("%s (%d)", orchLabel, attn)
				}
				seg := uikit.RenderSegmented(p, railTabSig, tr("chat"), orchLabel, schedLabel)
				seg.Key("as_rail_tabs").Style(s.Width(s.Fill), s.NoShrink(true))
				for idx, lbl := range []string{tr("chat"), i18n.T("t_rl_tab_orchestrate"), tr("drawer_schedules")} {
					seg.Choice(idx).Label(lbl).Style(
						s.Grow(1),
						s.MinWidth(0),
						s.Justify(s.Center),
						s.MinHeight(24),
						s.Padding(3, 4),
						s.FontSize(p.FS(11)),
					)
				}
				return
			}
			seg := uikit.RenderSegmented(p, railTabSig, tr("chat"), schedLabel)
			seg.Key("as_rail_tabs").Style(s.Width(s.Fill), s.NoShrink(true))
			seg.Choice(0).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Justify(s.Center),
				s.MinHeight(24),
				s.Padding(3, 6),
				s.FontSize(p.FS(11.5)),
			)
			seg.Choice(1).Label(tr("drawer_schedules")).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Justify(s.Center),
				s.MinHeight(24),
				s.Padding(3, 6),
				s.FontSize(p.FS(11.5)),
			)
		})

		// Rail body: Chat history tab | Orchestration inbox tab | compact Schedules manager tab.
		ui.Show(func() bool {
			m.railRev.Track()
			return m.railTab == railTabChats
		}, func() {
			m.renderRailChatsTab(p)
		}, func() {
			ui.Show(func() bool {
				m.railRev.Track()
				return m.railTab == railTabOrchestrate && m.orchPane() != nil
			}, func() {
				if orch := m.orchPane(); orch != nil {
					orch.RenderRail(p)
				}
			}, func() {
				m.renderRailSchedulesTab(p)
			})
		})

		// Rail footer (1px top divider): compact 2-button row — Settings & Model Service.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Gap(6),
			s.Padding(8, 0, 0, 0),
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(p.Divider),
			s.NoShrink(true),
		).Children(func() {
			renderRailFooterBtn := func(key string, icon *ui.SVG, label string, isOpen func() bool, onTap func()) {
				btn := ui.ButtonBase().Key(key).Label(label).Tooltip(label).Style(
					s.Grow(1),
					s.MinWidth(0),
					s.MinHeight(28),
					s.Padding(0, 6),
					s.Radius(p.ControlRadius),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Gap(4.5),
					s.Cursor(s.CursorPointer),
					s.BorderWidth(1),
					s.Background(func() s.Color {
						m.drawerRev.Track()
						if isOpen() {
							return p.AccentSoft
						}
						return p.Card.Alpha(0.76)
					}),
					s.BorderColor(func() s.Color {
						m.drawerRev.Track()
						if isOpen() {
							return p.AccentBorder.Alpha(0.65)
						}
						return p.Border
					}),
					s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
					uikit.ControlMotion,
				)
				btn.Children(func() {
					ui.Icon(icon).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(label).Style(
						s.FontSize(p.FS(11)),
						s.FontWeight(s.Weight(p.FW(500))),
						s.TextColor(p.TextSecondary),
						s.SingleLine(true),
					)
				})
				btn.OnClick(uikit.Action(onTap))
			}

			renderRailFooterBtn("as_rail_settings", uikit.IconSettings, tr("cfg_btn"), func() bool {
				return m.settingsDrawerOpen
			}, m.openSettingsDrawer)
			renderRailFooterBtn("as_rail_setup", uikit.IconSliders, tr("service"), func() bool {
				return m.setupDrawerOpen
			}, m.openSetupDrawer)
		})
	})
}

func (m *Module) renderRailChatsTab(p uikit.Palette) {
	// Stable search input (synced two-way without losing focus).
	searchSig := ui.NewSignal(m.search)
	firstSearchSync := true
	ui.Watch(searchSig.Get, func(v, _ string) {
		if firstSearchSync {
			firstSearchSync = false
			return
		}
		if m.search != v {
			m.search = v
			m.filterChats(true)
		}
	})
	ui.Watch(func() composerTextSyncKey {
		m.railRev.Track()
		return composerTextSyncKey{rev: m.railRev.Peek(), text: m.search}
	}, func(v, _ composerTextSyncKey) {
		if searchSig.Peek() != v.text {
			searchSig.Set(v.text)
		}
	})

	searchBox := ui.Row().Style(
		s.Width(s.Fill),
		s.Height(28),
		s.Align(s.Center),
		s.Gap(6),
		s.Padding(0, 8),
		s.Radius(7),
		s.Background(p.Input),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.NoShrink(true),
	)
	searchBox.Children(func() {
		ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.TextMuted), s.NoShrink(true))
		inp := ui.TextInputBase(searchSig).Placeholder(tr("chat_search"))
		inp.Key("as_chat_search").Label(tr("chat_search")).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.FontSize(p.FS(11.5)),
			s.TextColor(p.Text),
		)
		m.searchInputRef = inp
	})

	ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4, 0, 4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(tr("chat_history")).Style(
			s.FontSize(p.FS(11)),
			s.FontWeight(s.Weight(p.FW(600))),
			s.TextColor(p.TextMuted),
			s.SingleLine(true),
		)
	})

	// Virtualized conversation list (mounted once, never wrapped in DynamicOn).
	ui.Show(func() bool {
		m.railRev.Track()
		return len(m.matched) > 0
	}, func() {
		list := ui.List(func() []assistant.Conversation {
			m.railRev.Track()
			return m.matched
		}, func(c assistant.Conversation) string {
			return c.ID
		}, func(c assistant.Conversation, _ ui.ListRow) {
			m.renderRailRow(p, c)
		}).EstimatedRowHeight(p.FS(50)).KeepOffset(true)
		list.Key("as_threads").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(2))
	}, func() {
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(12, 6), s.Align(s.Start), s.Justify(s.Start), s.Gap(6)).Children(func() {
			ui.Text(func() string {
				m.railRev.Track()
				if strings.TrimSpace(m.search) != "" {
					return tr("chat_none")
				}
				return tr("chat_empty")
			}).Style(
				s.Width(s.Fill),
				s.FontSize(p.FS(11.5)),
				s.TextColor(p.TextMuted),
			)
		})
	})
}

func (m *Module) renderRailSchedulesTab(p uikit.Palette) {
	// + Manual New button opens lightweight Schedule Editor drawer.
	newSchedBtn := ui.ButtonBase().Key("as_rail_sched_new").Label(tr("drawer_manual_new")).Style(
		s.Width(s.Fill),
		s.MinHeight(28),
		s.Padding(0, 8),
		s.Radius(p.ControlRadius),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(5),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Background(p.AccentSoft.Alpha(0.75)),
		s.BorderWidth(1),
		s.BorderColor(p.AccentBorder.Alpha(0.55)),
		s.Hover(s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder)),
		uikit.ControlMotion,
	)
	newSchedBtn.Children(func() {
		ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
		ui.Text(tr("drawer_manual_new")).Style(
			s.FontSize(p.FS(11.5)),
			s.FontWeight(s.Weight(p.FW(600))),
			s.TextColor(p.Accent),
			s.SingleLine(true),
		)
	})
	newSchedBtn.OnClick(uikit.Action(m.openScheduleDrawerManual))

	// Scrollable compact scheduled tasks list.
	sv := ui.ScrollView().Key("as_rail_sched_scroll").Style(
		s.Grow(1),
		s.MinHeight(0),
		s.Width(s.Fill),
	)
	uikit.AttachResponsiveWheelScroll(sv, nil)
	sv.Children(func() {
		ui.DynamicOn(func() string {
			m.railRev.Track()
			return railTasksSignature(m.state.Tasks)
		}, func(_ string) {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(2, 0, 4, 0)).Children(func() {
				if len(m.state.Tasks) == 0 {
					ui.Column().Style(
						s.Width(s.Fill),
						s.Padding(14, 10),
						s.Gap(6),
						s.Radius(8),
						s.Background(p.Card.Alpha(0.65)),
						s.BorderWidth(1),
						s.BorderColor(p.Divider),
					).Children(func() {
						ui.Text(tr("drawer_empty")).Style(
							s.Width(s.Fill),
							s.FontSize(p.FS(11)),
							s.TextColor(p.TextMuted),
						)
					})
					return
				}

				for _, item := range m.state.Tasks {
					t := item
					r := t.Current
					cmd := func(op assistant.Operation) {
						m.do(assistant.Command{ID: t.ID, RunID: r.ID, Op: op})
					}
					bg, fg := phaseColors(p, r.Phase)

					ui.Column().Key("as_rtask_"+t.ID).Style(
						s.Width(s.Fill),
						s.MinWidth(0),
						s.Padding(8, 9),
						s.Gap(5),
						s.Radius(8),
						s.Background(p.Card.Alpha(0.88)),
						s.BorderWidth(1),
						s.BorderColor(p.Border),
					).Children(func() {
						// Row 1: Title + compact status tag.
						ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(4)).Children(func() {
							ui.Text(taskTitle(t)).Style(
								s.FontSize(p.FS(11.5)),
								s.FontWeight(s.Weight(p.FW(600))),
								s.TextColor(p.Text),
								s.Grow(1),
								s.MinWidth(0),
								s.SingleLine(true),
							)
							uikit.RenderTinyTag(p, bg, fg, phaseLabel(r.Phase))
						})

						// Row 2: Schedule summary text.
						var metaParts []string
						if t.Schedule.Valid() {
							metaParts = append(metaParts, formatScheduleBadge(t.Schedule))
							if t.Paused {
								metaParts = append(metaParts, tr("paused"))
							}
						} else if !r.Started.IsZero() {
							metaParts = append(metaParts, uikit.FormatShortTime(r.Started.UnixMilli(), time.Local))
						}
						if len(metaParts) > 0 {
							ui.Text(strings.Join(metaParts, " · ")).Style(
								s.FontSize(p.FS(10.5)),
								s.FontFeatures("tnum"),
								s.TextColor(p.TextMuted),
								s.SingleLine(true),
							)
						}

						// Row 3: Compact 1-click actions (View / Run / Pause-Resume / Delete).
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(3), s.Wrap(true)).Children(func() {
							renderRailMiniAction(p, "as_rt_view_"+t.ID, uikit.IconEye, tr("view"), false, func() {
								m.openScheduleDrawerTask(t.ID)
							})
							if r.Phase.Busy() {
								if r.Phase != assistant.Applying && r.Phase != assistant.Reversing {
									renderRailMiniAction(p, "as_rt_stop_"+t.ID, uikit.IconStop, tr("stop"), true, func() {
										cmd(assistant.Stop)
									})
								}
							} else {
								if r.Phase != assistant.Review && r.Phase != assistant.Uncertain {
									renderRailMiniAction(p, "as_rt_run_"+t.ID, uikit.IconPlay, tr("drawer_run_now"), false, func() {
										cmd(assistant.StartNow)
									})
								}
								if t.Schedule.Valid() {
									if !t.Paused {
										renderRailMiniAction(p, "as_rt_pause_"+t.ID, uikit.IconPause, tr("pause"), false, func() {
											cmd(assistant.Pause)
										})
									} else if r.Phase != assistant.Interrupted && r.Phase != assistant.Uncertain {
										renderRailMiniAction(p, "as_rt_resume_"+t.ID, uikit.IconPlay, tr("resume"), false, func() {
											cmd(assistant.Resume)
										})
									}
								}
								if r.Phase != assistant.Uncertain {
									renderRailMiniAction(p, "as_rt_del_"+t.ID, uikit.IconTrash, tr("forget"), true, func() {
										m.h.Confirm(host.ConfirmSpec{
											Title:        tr("forget"),
											Message:      tr("forget_notice"),
											Details:      taskTitle(t),
											ConfirmLabel: tr("forget"),
											Danger:       true,
											OnConfirm:    func() { cmd(assistant.Forget) },
										})
									})
								}
							}
						})
					})
				}
			})
		})
	})

	// Windows autostart shortcut at bottom of Schedules rail tab.
	autoLbl := i18n.T("t_shell_autostart_label")
	autoBtn := ui.ButtonBase().Key("as_rail_autostart").Label(autoLbl).Tooltip(autoLbl).Style(
		s.Width(s.Fill),
		s.MinHeight(24),
		s.Padding(2, 6),
		s.Radius(6),
		s.Align(s.Center),
		s.Justify(s.Start),
		s.Gap(5),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Background(s.Transparent),
		s.Hover(s.Background(p.CardHover)),
		uikit.ControlMotion,
	)
	autoBtn.Children(func() {
		ui.Icon(uikit.IconSettings).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
		ui.Text(autoLbl).Style(
			s.FontSize(p.FS(10.5)),
			s.TextColor(p.TextMuted),
			s.Grow(1),
			s.MinWidth(0),
			s.SingleLine(true),
		)
	})
	autoBtn.OnClick(uikit.Action(func() {
		if m.h != nil {
			m.h.Navigate(host.ModuleSettings, "desktop")
		}
	}))
}

func renderRailMiniAction(p uikit.Palette, key string, icon *ui.SVG, label string, danger bool, onTap func()) {
	fg := p.TextSecondary
	hoverBg := p.SurfaceSub
	if danger {
		fg = p.Danger
		hoverBg = p.DangerSoft
	}
	btn := ui.ButtonBase().Key(key).Label(label).Style(
		s.MinHeight(20),
		s.Padding(1, 5),
		s.Radius(5),
		s.Align(s.Center),
		s.Gap(3),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Background(s.Transparent),
		s.Hover(s.Background(hoverBg)),
		uikit.ControlMotion,
	)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(10, 10), s.TextColor(fg), s.NoShrink(true))
		}
		ui.Text(label).Style(
			s.FontSize(p.FS(10)),
			s.FontWeight(s.Weight(p.FW(500))),
			s.TextColor(fg),
			s.SingleLine(true),
		)
	})
	if onTap != nil {
		btn.OnClick(uikit.Action(onTap))
	}
}

func railTasksSignature(tasks []assistant.Task) string {
	if len(tasks) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(tasks) * 40)
	for _, t := range tasks {
		b.WriteString(t.ID)
		b.WriteByte(':')
		b.WriteString(string(t.Current.Phase))
		b.WriteByte(':')
		b.WriteString(strconv.FormatBool(t.Paused))
		b.WriteByte(':')
		b.WriteString(t.Schedule.Repeat)
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(t.Schedule.Hour))
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(t.Schedule.Minute))
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(t.Schedule.Day))
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(len(t.Request.Instruction)))
		b.WriteByte(';')
	}
	return b.String()
}

func (m *Module) renderRailRow(p uikit.Palette, initConv assistant.Conversation) {
	convID := initConv.ID
	hovered := ui.NewSignal(false)
	rowMenuOpen := ui.NewSignal(false)

	lookup := func() assistant.Conversation {
		if c, ok := m.chatData.ByID[convID]; ok {
			return c
		}
		return initConv
	}
	isActive := func() bool {
		m.railRev.Track()
		return m.threadID == convID
	}

	rowEl := ui.Row().Key("as_rail_row_"+convID).Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Padding(5, 5, 5, 3),
		s.Gap(5),
		s.Radius(7),
		s.Align(s.Center),
		s.Background(func() s.Color {
			if isActive() {
				return p.AccentSoft.Alpha(0.75)
			}
			if hovered.Get() || rowMenuOpen.Get() {
				return p.CardHover
			}
			return s.Transparent
		}),
		uikit.ControlMotion,
	)
	rowEl.OnHover(func(h bool) {
		hovered.Set(h)
	})

	rowEl.Children(func() {
		// Left active sliding spring indicator.
		ui.Box().Style(s.Width(3), s.Height(20), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Show(isActive, func() {
				ui.Box().Key("as_rail_active_bar").Style(
					s.Width(3),
					s.Height(20),
					s.Radius(99),
					s.Background(p.Accent),
					uikit.NavIndicatorMotion,
				)
			})
		})

		// Main clickable thread body.
		mainBtn := ui.ButtonBase().Key("as_thread_" + convID).Label(func() string {
			m.railRev.Track()
			return lookup().Title
		}).Tooltip(func() string {
			m.railRev.Track()
			c := lookup()
			var parts []string
			if fullModel := m.conversationModelLabel(c); fullModel != "" {
				parts = append(parts, fullModel)
			}
			parts = append(parts, i18n.Tf("t_assistant_ctx_turns", i18n.Args{"count": len(c.Turns)}))
			stats := m.currentContextStats(c)
			if tot := stats.TotalInputTokens + stats.TotalOutputTokens; tot > 0 {
				parts = append(parts, uikit.FormatTokens(tot)+" tok")
			}
			if wd := firstNonEmpty(c.WorkDir, c.Last().Request.WorkDir); wd != "" {
				parts = append(parts, wd)
			}
			return strings.Join(parts, " · ")
		}).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(1, 2),
			s.Align(s.Stretch),
			s.Cursor(s.CursorPointer),
		)
		mainBtn.OnClick(uikit.Action(func() {
			m.selectChat(convID)
		}))
		mainBtn.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.Show(func() bool {
						m.railRev.Track()
						return lookup().Pinned
					}, func() {
						ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(10, 10), s.TextColor(p.Accent), s.NoShrink(true))
					})
					ui.Text(func() string {
						m.railRev.Track()
						return lookup().Title
					}).Style(
						s.Grow(1),
						s.MinWidth(0),
						s.SingleLine(true),
						s.FontSize(p.FS(12)),
						s.FontWeight(func() s.Weight {
							if isActive() {
								return s.Weight(p.FW(600))
							}
							return s.Weight(p.FW(500))
						}),
						s.TextColor(func() s.Color {
							if isActive() {
								return p.Text
							}
							return p.TextSecondary
						}),
					)
				})

				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(5)).Children(func() {
					ui.Text(func() string {
						m.railRev.Track()
						c := lookup()
						var meta []string
						if mdl := shortModelLabel(m.conversationModelLabel(c)); mdl != "" {
							meta = append(meta, mdl)
						}
						meta = append(meta, i18n.Tf("t_assistant_ctx_turns", i18n.Args{"count": len(c.Turns)}))
						rel := uikit.FormatCompactRelativeTimeAt(c.Updated, time.Now())
						if rel == "" {
							rel = uikit.FormatShortTime(c.Updated.UnixMilli(), time.Local)
						}
						if rel != "" {
							meta = append(meta, rel)
						}
						return strings.Join(meta, " · ")
					}).Style(
						s.FontSize(p.FS(10)),
						s.FontFeatures("tnum"),
						s.TextColor(p.TextMuted),
						s.SingleLine(true),
						s.Grow(1),
						s.MinWidth(0),
					)

					// Live busy dots or amber approval/plan/question badge.
					ui.DynamicOn(func() int {
						m.railRev.Track()
						m.liveRev.Track()
						if lv, ok := m.liveTurns[convID]; ok {
							if lv.WaitingApproval || lv.WaitingPlan || lv.WaitingQuestion {
								return 2
							}
							return 1
						}
						if lookup().Last().Reply.Phase.Busy() {
							return 1
						}
						return 0
					}, func(status int) {
						switch status {
						case 2:
							uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, tr("waiting_badge"))
						case 1:
							uikit.RenderLoadingDots("rail-"+convID, p.Accent, 2.5)
						}
					})
				})
			})
		})

		// Hover-gated PopoverMenuButton with openSig keep-alive (prevents menu unmount on mouse-out).
		ui.Show(func() bool {
			return hovered.Get() || rowMenuOpen.Get()
		}, func() {
			moreBtn := ui.ButtonBase().Key("as_rail_more_"+convID).Label(tr("chat_actions")).Style(
				s.MinHeight(20),
				s.Padding(1, 5),
				s.Radius(5),
				s.Align(s.Center),
				s.Gap(3),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.BorderWidth(1),
				s.Background(func() s.Color {
					if rowMenuOpen.Get() {
						return p.AccentSoft
					}
					return p.Card
				}),
				s.BorderColor(func() s.Color {
					if rowMenuOpen.Get() {
						return p.AccentBorder
					}
					return p.Border
				}),
				uikit.ControlMotion,
			)
			moreBtn.Children(func() {
				ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.TextSecondary), s.NoShrink(true))
				ui.Text(tr("chat_actions")).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.TextSecondary), s.SingleLine(true))
			})
			moreBtn.PopoverMenuButton(func(menu *ui.Menu) {
				c := lookup()
				busy := c.Last().Reply.Phase.Busy()
				pinLbl := tr("chat_pin")
				if c.Pinned {
					pinLbl = tr("chat_unpin")
				}
				menu.Item(pinLbl).Icon(uikit.MenuIconForSVG(uikit.IconPin)).Disabled(busy).OnClick(uikit.Action(func() {
					m.pinChat(c)
				}))
				menu.Item(tr("chat_rename")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).Disabled(busy).OnClick(uikit.Action(func() {
					m.selectChat(c.ID)
					m.rename = c.Title
					m.renaming = true
					m.headerRev.Bump()
				}))
				menu.Separator()
				menu.Item(tr("chat_delete")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().Disabled(busy).OnClick(uikit.Action(func() {
					m.deleteChat(c)
				}))
			}, ui.PopoverMenuButtonOptions{Open: rowMenuOpen})
		})
	})
}

// renderActiveHeader renders the ultra-quiet slim single-line header for active conversations
// (title + compact Context Meter pill + More Actions Popover).
func (m *Module) renderActiveHeader(p uikit.Palette) {
	ctxOpenSig := ui.NewSignal(false)
	headerMenuOpen := ui.NewSignal(false)

	ui.Row().Key("as_top_bar").Style(
		s.Width(s.Fill),
		s.MinHeight(36),
		s.Padding(4, 20),
		s.Gap(8),
		s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0),
		s.BorderColor(p.Divider),
		s.NoShrink(true),
	).Children(func() {
		// Expand Rail + New Chat ONLY when left rail is collapsed.
		ui.Show(func() bool {
			m.railRev.Track()
			return m.hideHistory
		}, func() {
			uikit.RenderPillButton(p, "as_expand_rail", uikit.IconSidebar, tr("chat_show"), false, func() {
				m.hideHistory = false
				m.railRev.Bump()
			})
			uikit.RenderPillButton(p, "as_top_new_chat", uikit.IconPlus, tr("chat_new"), false, m.newChat)
		})

		// Clickable active conversation title (or inline rename input when renaming).
		ui.DynamicOn(func() headerTitleKey {
			m.headerRev.Track()
			return headerTitleKey{threadID: m.threadID, renaming: m.renaming}
		}, func(hk headerTitleKey) {
			if hk.threadID == "" {
				ui.Spacer()
				return
			}
			if hk.renaming {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MaxWidth(p.FS(320)), s.MinWidth(120)).Children(func() {
						inp := uikit.RenderStyledInput(p, "as_chat_rename", &m.rename, tr("chat_title"), tr("chat_title"), false)
						inp.OnSubmit(func() {
							m.renameChat(m.currentChat(), m.rename)
						})
					})
					uikit.RenderPrimaryAction(p, "as_save_rename", uikit.IconCheck, tr("save"), func() {
						m.renameChat(m.currentChat(), m.rename)
					})
					uikit.RenderPillButton(p, "as_cancel_rename", uikit.IconClose, tr("back"), false, func() {
						m.renaming = false
						m.headerRev.Bump()
					})
				})
				return
			}

			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(5)).Children(func() {
				titleBtn := ui.ButtonBase().Key("as_header_title_btn").Label(func() string {
					m.headerRev.Track()
					return m.currentChat().Title
				}).Tooltip(tr("chat_rename")).Style(
					s.MinWidth(0),
					s.MaxWidth(p.FS(520)),
					s.Padding(3, 6),
					s.Radius(6),
					s.Align(s.Center),
					s.Justify(s.Start),
					s.Gap(5),
					s.Cursor(s.CursorPointer),
					s.Background(s.Transparent),
					s.Hover(s.Background(p.SurfaceSub)),
					uikit.ControlMotion,
				)
				titleBtn.Children(func() {
					ui.Show(func() bool {
						m.headerRev.Track()
						return m.currentChat().Pinned
					}, func() {
						ui.Icon(uikit.IconPin).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
					})
					ui.Text(func() string {
						m.headerRev.Track()
						return m.currentChat().Title
					}).Style(
						s.FontSize(p.FS(12.5)),
						s.FontWeight(s.Weight(p.FW(600))),
						s.TextColor(p.Text),
						s.SingleLine(true),
						s.MinWidth(0),
					)
				})
				titleBtn.OnClick(uikit.Action(func() {
					c := m.currentChat()
					if c.ID == "" || c.Last().Reply.Phase.Busy() {
						return
					}
					m.rename = c.Title
					m.renaming = true
					m.headerRev.Bump()
				}))
				ui.Spacer()
			})
		})

		// Right-side compact Context Meter Pill + quiet More Actions Popover.
		m.renderContextMeterPill(p, ctxOpenSig)

		moreBtn := composerPill(p, "as_topbar_more", tr("chat_actions"), headerMenuOpen, nil)
		moreBtn.Children(func() {
			ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextSecondary), s.NoShrink(true))
			ui.Text(tr("chat_actions")).Style(
				s.FontSize(p.FS(11.5)),
				s.FontWeight(s.Weight(p.FW(500))),
				s.TextColor(p.TextSecondary),
				s.SingleLine(true),
			)
			ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
		})
		moreBtn.PopoverMenuButton(func(menu *ui.Menu) {
			c := m.currentChat()
			if c.ID == "" {
				return
			}
			busy := c.Last().Reply.Phase.Busy()
			pinLbl := tr("chat_pin")
			if c.Pinned {
				pinLbl = tr("chat_unpin")
			}
			menu.Item(pinLbl).Icon(uikit.MenuIconForSVG(uikit.IconPin)).Disabled(busy).OnClick(uikit.Action(func() {
				m.pinChat(c)
			}))
			menu.Item(tr("chat_rename")).Icon(uikit.MenuIconForSVG(uikit.IconEdit)).Disabled(busy).OnClick(uikit.Action(func() {
				m.rename = c.Title
				m.renaming = true
				m.headerRev.Bump()
			}))
			menu.Item(tr("dsh_fork")).Icon(uikit.MenuIconForSVG(uikit.IconGitBranch)).Disabled(busy || len(c.Turns) == 0).OnClick(uikit.Action(func() {
				m.forkChat(c.ID, "")
			}))
			menu.Item(tr("export")).Icon(uikit.MenuIconForSVG(uikit.IconDownload)).Disabled(len(c.Turns) == 0).OnClick(uikit.Action(func() {
				m.exportLocal("markdown", c.Title, c.ExportMarkdown(), time.Time{})
			}))
			menu.Separator()
			menu.Item(tr("chat_delete")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).Danger().Disabled(busy).OnClick(uikit.Action(func() {
				m.deleteChat(c)
			}))
		}, ui.PopoverMenuButtonOptions{Open: headerMenuOpen})
	})
}

func (m *Module) renderAlertStrips(p uikit.Palette) {
	ui.Show(func() bool {
		m.headerRev.Track()
		m.chatRev.Track()
		m.drawerRev.Track()
		return m.problem != "" || m.settingsCorrupt || m.chatData.Damaged > 0 || m.state.Damaged > 0 || m.chatData.SaveFailed || m.state.SaveFailed
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
			ui.Show(func() bool {
				m.headerRev.Track()
				return m.problem != ""
			}, func() {
				uikit.RenderStripBanner(p, "as_banner_problem", p.DangerSoft, p.Danger.Alpha(0.35), p.Danger, uikit.IconAlert, m.problem)
			})
			ui.Show(func() bool {
				m.headerRev.Track()
				m.drawerRev.Track()
				return m.settingsCorrupt
			}, func() {
				ui.Row().Key("as_banner_cfg_corrupt").Style(
					s.Width(s.Fill),
					s.Padding(6, 16),
					s.Gap(8),
					s.Align(s.Center),
					s.Background(p.WarningSoft),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(p.Warning.Alpha(0.35)),
				).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Warning), s.NoShrink(true))
					ui.Text(tr("cfg_corrupt_notice")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1), s.MinWidth(0))
					uikit.RenderPillButton(p, "as_corrupt_open_cfg", uikit.IconSettings, tr("cfg_title"), false, m.openSettingsDrawer)
					uikit.RenderPillButton(p, "as_corrupt_reset_cfg", uikit.IconRefresh, tr("cfg_reset"), false, m.resetSettingsToDefault)
				})
			})
			ui.Show(func() bool {
				m.headerRev.Track()
				m.chatRev.Track()
				return m.chatData.Damaged > 0 || m.state.Damaged > 0
			}, func() {
				total := m.chatData.Damaged + m.state.Damaged
				uikit.RenderStripBanner(p, "as_banner_damaged", p.WarningSoft, p.Warning.Alpha(0.35), p.Warning, uikit.IconAlert, fmt.Sprintf("%s · %d", tr("damaged"), total))
			})
			ui.Show(func() bool {
				m.headerRev.Track()
				m.chatRev.Track()
				return m.chatData.SaveFailed || m.state.SaveFailed
			}, func() {
				ui.Row().Key("as_banner_save_failed").Style(
					s.Width(s.Fill),
					s.Padding(6, 16),
					s.Gap(8),
					s.Align(s.Center),
					s.Background(p.DangerSoft),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(p.Danger.Alpha(0.35)),
				).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(tr("error_store")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger), s.Grow(1), s.SingleLine(true))
					uikit.RenderPillButton(p, "as_retry_save", uikit.IconRefresh, tr("retry"), false, m.retryAllRecords)
				})
			})
		})
	})
}

func (m *Module) renderWelcomeHeader(p uikit.Palette) {
	ui.Row().Key("as_welcome_hdr").Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(10),
		s.NoShrink(true),
		s.Padding(0, 0, 2, 0),
	).Children(func() {
		ui.Box().Style(
			uikit.SizeAttr(30, 30),
			s.Radius(10),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(p.AccentSoft),
			s.BorderWidth(1),
			s.BorderColor(p.AccentBorder.Alpha(0.55)),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Accent))
		})
		ui.Text(tr("intro")).Style(
			s.FontSize(p.FS(21)),
			s.FontWeight(s.Weight(p.FW(600))),
			s.TextColor(p.Text),
			s.SingleLine(true),
		)
	})
}

func (m *Module) renderQuickStartChips(p uikit.Palette) {
	type quickChip struct {
		key    string
		label  string
		prompt string
		icon   *ui.SVG
	}
	chips := []quickChip{
		{key: "weekly", label: tr("quick_weekly"), prompt: tr("prompt_weekly_report"), icon: uikit.IconRules},
		{key: "code", label: tr("quick_code"), prompt: tr("prompt_code"), icon: uikit.IconCode},
		{key: "web", label: tr("quick_web"), prompt: tr("prompt_track"), icon: uikit.IconGlobe},
		{key: "schedule", label: tr("quick_schedule"), prompt: tr("prompt_schedule"), icon: uikit.IconClock},
	}

	ui.Row().Key("as_quick_chips").Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(8),
		s.Wrap(true),
	).Children(func() {
		for _, ch := range chips {
			chip := ch
			btn := ui.ButtonBase().Key("as_quick_"+chip.key).Label(chip.label).Style(
				s.MinHeight(31),
				s.Padding(5, 13),
				s.Radius(99),
				s.Align(s.Center),
				s.Gap(6),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.Background(p.Card.Alpha(0.88)),
				s.BorderWidth(1),
				s.BorderColor(p.Border),
				s.Hover(s.Background(p.CardHover), s.BorderColor(p.AccentBorder.Alpha(0.55))),
				uikit.ControlMotion,
			)
			btn.Children(func() {
				ui.Icon(chip.icon).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(chip.label).Style(
					s.FontSize(p.FS(12)),
					s.FontWeight(s.Weight(p.FW(500))),
					s.TextColor(p.TextSecondary),
					s.SingleLine(true),
				)
			})
			btn.OnClick(uikit.Action(func() {
				m.chatDraft.Instruction = chip.prompt
				m.composerRev.Bump()
				if m.composerFocus != nil {
					m.composerFocus()
				}
			}))
		}
	})
}

func (m *Module) renderTranscript(p uikit.Palette) {
	// Semantic key is ONLY m.threadID so ui.List never rebuilds during streaming or turn completion.
	ui.DynamicOn(func() string {
		m.chatRev.Track()
		return m.threadID
	}, func(tid string) {
		if tid == "" {
			return
		}
		list := ui.List(func() []assistant.Turn {
			m.chatRev.Track()
			return m.currentChat().Turns
		}, func(t assistant.Turn) string {
			// Stable key: NEVER include Phase so transitions from streaming -> done never flicker!
			return t.Reply.ID
		}, func(t assistant.Turn, _ ui.ListRow) {
			m.turnView(p, t)
		}).EstimatedRowHeight(p.FS(168)).FollowEnd()
		list.Key("as_transcript_"+tid).Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
			s.Gap(14),
			s.Padding(14, 20),
		)
	})
}
