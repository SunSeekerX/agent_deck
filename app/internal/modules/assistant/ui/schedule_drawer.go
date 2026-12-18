package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

var (
	scheduleRepeatOrder = []string{"daily", "weekdays", "weekly", "monthly"}
	scheduleChannels    = []assistant.Channel{assistant.Draft, assistant.Webhook, assistant.WeCom, assistant.Feishu, assistant.DingTalk, assistant.SMTP}
)

type schedDrawerBodyKey struct {
	rev        uint64
	editMode   string
	selectedID string
	historyIdx int
	repeat     string
	day        string
	channel    assistant.Channel
	auto       bool
	saving     bool
	taskCount  int
}

func (m *Module) openScheduleDrawer() {
	m.flushDebouncedSettingsSave()
	uikit.BatchUI(func() {
		m.settingsDrawerOpen = false
		m.setupDrawerOpen = false
		m.schedDrawerOpen = true
		m.drawerRev.Bump()
	})
}

func (m *Module) clearScheduleSecrets() {
	m.schedSMTPPassword = ""
	m.schedWebhookSecret = ""
}

func (m *Module) closeScheduleDrawer() {
	uikit.BatchUI(func() {
		m.schedDrawerOpen = false
		m.schedEditMode = ""
		m.schedEditProposal = nil
		m.clearScheduleSecrets()
		m.drawerRev.Bump()
	})
}

func (m *Module) openScheduleDrawerTask(taskID string) {
	m.flushDebouncedSettingsSave()
	uikit.BatchUI(func() {
		m.settingsDrawerOpen = false
		m.setupDrawerOpen = false
		m.schedDrawerOpen = true
		m.schedEditMode = ""
		m.schedSelectedID = taskID
		m.schedHistoryIdx = -1
		m.drawerRev.Bump()
	})
}

func (m *Module) prefillScheduleForm(plan assistant.Schedule, instruction string) {
	m.schedTools = scheduleToolSelection{serial: m.schedTools.serial + 1}
	if m.schedEditMode == "edit" {
		m.schedTools.selected = slices.Clone(m.schedEditTask.Request.ScheduledTools)
	}
	now := time.Now()
	m.schedRepeat = "weekly"
	m.schedClock = "17:00"
	m.schedDay = strconv.Itoa(int(now.Weekday()))
	if !plan.Valid() && instruction != "" {
		plan, _ = assistant.SuggestedSchedule(instruction)
	}
	if plan.Valid() {
		m.schedRepeat = plan.Repeat
		m.schedClock = fmt.Sprintf("%02d:%02d", plan.Hour, plan.Minute)
		m.schedDay = strconv.Itoa(plan.Day)
	}
}

func (m *Module) openScheduleDrawerForReply(turnID string) {
	t, err := m.currentChat().AsTask(turnID)
	if err != nil {
		m.report(err)
		return
	}
	m.flushDebouncedSettingsSave()
	uikit.BatchUI(func() {
		m.settingsDrawerOpen = false
		m.setupDrawerOpen = false
		m.schedDrawerOpen = true
		m.schedSelectedID = ""
		m.schedEditMode = "promote"
		t.Request = m.scheduleExecution(t.Request)
		m.schedEditTask = t
		m.schedEditProposal = nil
		m.schedChannel = assistant.Draft
		m.schedAuto = false
		m.prefillScheduleForm(t.Schedule, t.Request.Instruction)
		m.drawerRev.Bump()
	})
}

func (m *Module) openScheduleDrawerForProposal(threadID, turnID, stepID string, prop assistant.ScheduleProposal) {
	cp := prop
	m.flushDebouncedSettingsSave()
	uikit.BatchUI(func() {
		m.settingsDrawerOpen = false
		m.setupDrawerOpen = false
		m.schedDrawerOpen = true
		m.schedSelectedID = ""
		m.schedEditMode = "proposal"
		m.schedEditProposal = &cp
		m.schedEditThreadID = threadID
		m.schedEditTurnID = turnID
		m.schedEditStepID = stepID
		m.schedChannel = prop.DeliveryChannel
		m.schedAddress = prop.DeliveryAddress
		m.schedSMTPServer = prop.DeliveryServer
		m.schedSMTPAccount = prop.DeliveryAccount
		m.clearScheduleSecrets()
		m.schedAuto = false
		m.prefillScheduleForm(prop.Schedule(), prop.Instruction)
		m.drawerRev.Bump()
	})
}

func (m *Module) openScheduleDrawerForEdit(t assistant.Task) {
	m.flushDebouncedSettingsSave()
	uikit.BatchUI(func() {
		m.settingsDrawerOpen = false
		m.setupDrawerOpen = false
		m.schedDrawerOpen = true
		m.schedEditMode = "edit"
		m.schedEditTask = t
		m.schedEditProposal = nil
		m.schedChannel = t.Request.Delivery.Channel
		m.schedAuto = t.Automatic
		m.prefillScheduleForm(t.Schedule, t.Request.Instruction)
		m.drawerRev.Bump()
	})
}

func (m *Module) openScheduleDrawerManual() {
	m.flushDebouncedSettingsSave()
	uikit.BatchUI(func() {
		m.settingsDrawerOpen = false
		m.setupDrawerOpen = false
		m.schedDrawerOpen = true
		m.schedSelectedID = ""
		m.schedEditMode = "manual"
		m.schedEditProposal = nil
		m.schedManualInstr = ""
		m.schedManualEngine = strings.TrimSpace(m.chatDraft.Engine)
		m.schedManualReviewer = strings.TrimSpace(m.chatDraft.Reviewer)
		if m.schedManualEngine == "" {
			m.schedManualEngine = m.defaultModelID()
		}
		m.schedChannel = assistant.Draft
		m.schedAddress = ""
		m.schedSMTPServer = ""
		m.schedSMTPAccount = ""
		m.clearScheduleSecrets()
		m.schedAuto = false
		m.prefillScheduleForm(assistant.Schedule{Repeat: "weekdays", Hour: 17, Minute: 30}, "")
		m.drawerRev.Bump()
	})
}

func drawerWidthAttr(c *ui.Context, want float32) s.Attr {
	if c == nil {
		return s.Width(want)
	}
	sz := c.Size()
	return s.Width(func() float32 {
		winW := sz.Get().Width
		if winW > 0 && winW-24 < want {
			return max(float32(340), winW-24)
		}
		return want
	})
}

// renderScheduleDrawer renders the Order 32 right slide-out Schedules & Tasks Drawer.
func (m *Module) renderScheduleDrawer(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.drawerRev.Track()
		return m.schedDrawerOpen
	}, func() {
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("as-sched", uikit.DialogMaskLockOptions{
				Busy: func() bool {
					m.drawerRev.Track()
					return m.saving
				},
				OnClose: uikit.Action(m.closeScheduleDrawer),
			})
			back := ui.Box().Key("as-sched-back").Style(
				s.Position(s.Absolute),
				s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
				s.Background(p.Backdrop),
				s.ZIndex(32),
				uikit.BackdropMotion,
			)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 32)

			panelBg := p.Drawer
			if panelBg.A == 0 {
				panelBg = p.Card
			}

			panel := ui.Column().Key("as-sched-panel").Role(ui.RoleDialog).Label(tr("drawer_schedules")).Selectable().Style(
				s.Position(s.Absolute),
				s.Top(uikit.OverlaySafeTop(c)),
				s.Bottom(uikit.DialogMaskHintReserve),
				s.InsetEnd(0),
				drawerWidthAttr(c, 500),
				s.ZIndex(33),
				s.Background(panelBg),
				s.BorderColor(p.Border),
				s.BorderWidth(s.Pad(1, 0, 1, 1).Logical()),
				s.Radius(12, 0, 0, 12),
				s.Shadow(s.BoxShadow{X: -6, Y: 0, Blur: 22, Spread: 0, Color: p.ShadowDrawer}),
				m.drawerMotion(),
			)
			mask.BindPanel(panel)
			panel.Children(func() {
				// Drawer header.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(12, 16),
					s.Gap(8),
					s.Align(s.Center),
					s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(p.Divider),
					s.NoShrink(true),
				).Children(func() {
					ui.Icon(uikit.IconClock).Style(uikit.SizeAttr(15, 15), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(tr("drawer_schedules")).Style(
						s.FontSize(p.FS(14)),
						s.FontWeight(s.Weight(p.FW(700))),
						s.TextColor(p.Text),
						s.Grow(1),
						s.SingleLine(true),
					)
					uikit.RenderPillButton(p, "as_sched_new_btn", uikit.IconPlus, tr("drawer_manual_new"), false, m.openScheduleDrawerManual)
					uikit.RenderIconButton(p, "as_sched_close", uikit.IconClose, tr("drawer_close"), false, m.closeScheduleDrawer)
				})

				// Scrollable drawer body.
				sv := ui.ScrollView().Key("as-sched-scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				uikit.AttachResponsiveWheelScroll(sv, nil)
				sv.Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(14, 16, 22, 16), s.Gap(12)).Children(func() {
						ui.DynamicOn(func() schedDrawerBodyKey {
							m.drawerRev.Track()
							return schedDrawerBodyKey{
								rev:        m.drawerRev.Peek(),
								editMode:   m.schedEditMode,
								selectedID: m.schedSelectedID,
								historyIdx: m.schedHistoryIdx,
								repeat:     m.schedRepeat,
								day:        m.schedDay,
								channel:    m.schedChannel,
								auto:       m.schedAuto,
								saving:     m.saving,
								taskCount:  len(m.state.Tasks),
							}
						}, func(dk schedDrawerBodyKey) {
							if dk.editMode != "" {
								m.renderScheduleEditor(p)
								return
							}
							if dk.selectedID != "" {
								if t, ok := m.selectedTask(); ok {
									m.renderScheduleTaskDetail(p, t)
									return
								}
							}
							m.renderScheduleTaskList(p)
						})
					})
				})

				// Clean low-noise drawer footer: autostart shortcut.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(10, 16),
					s.Gap(8),
					s.Align(s.Center),
					s.BorderWidth(1, 0, 0, 0),
					s.BorderColor(p.Divider),
					s.NoShrink(true),
				).Children(func() {
					uikit.RenderPillButton(p, "as_sched_autostart", uikit.IconSettings, i18n.T("t_shell_autostart_label"), false, func() {
						m.closeScheduleDrawer()
						if m.h != nil {
							m.h.Navigate(host.ModuleSettings, "desktop")
						}
					})
					ui.Spacer()
				})
			})
		})
	})
}

func (m *Module) renderScheduleEditor(p uikit.Palette) {
	ui.Column().Key("as_sched_editor").Style(
		s.Width(s.Fill),
		s.Padding(12, 14),
		s.Gap(10),
		s.Radius(12),
		s.Background(p.SurfaceSub),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
	).Children(func() {
		// Editor header.
		titleStr := tr("arrange")
		switch m.schedEditMode {
		case "manual":
			titleStr = tr("drawer_manual_new")
		case "proposal":
			if m.schedEditProposal != nil && m.schedEditProposal.Title != "" {
				titleStr = m.schedEditProposal.Title
			}
		case "promote", "edit":
			titleStr = taskTitle(m.schedEditTask)
		}
		ui.Text(titleStr).Style(
			s.FontSize(p.FS(13.5)),
			s.FontWeight(s.Weight(p.FW(700))),
			s.TextColor(p.Text),
		)

		// Instruction input for manual creation.
		if m.schedEditMode == "manual" {
			uikit.RenderFieldLabel(p, tr("chat_task"), "")
			ui.Box().Style(
				s.Width(s.Fill),
				s.Height(p.FS(72)),
				s.Padding(8, 10),
				s.Radius(9),
				s.Background(p.Input),
				s.BorderWidth(1),
				s.BorderColor(p.Border),
				s.Overflow(s.Clip),
			).Children(func() {
				ui.TextAreaBase(uikit.BindString(&m.schedManualInstr)).
					Placeholder(tr("placeholder")).
					Key("as_sched_manual_instr").
					Label(tr("placeholder")).
					Style(s.Width(s.Fill), s.Height(s.Fill), s.FontSize(p.FS(12.5)), s.TextColor(p.Text))
			})
		}

		// Frequency segmented control (daily / weekdays / weekly / monthly).
		repeatIdx := 0
		for i, r := range scheduleRepeatOrder {
			if r == m.schedRepeat {
				repeatIdx = i
				break
			}
		}
		repeatSig := ui.NewSignal(repeatIdx)
		firstRep := true
		ui.Watch(repeatSig.Get, func(idx, _ int) {
			if firstRep {
				firstRep = false
				return
			}
			if idx >= 0 && idx < len(scheduleRepeatOrder) && m.schedRepeat != scheduleRepeatOrder[idx] {
				m.schedRepeat = scheduleRepeatOrder[idx]
				if m.schedRepeat == "monthly" && m.schedDay == "0" {
					m.schedDay = "1"
				}
				m.drawerRev.Bump()
			}
		})
		uikit.RenderSegmented(p, repeatSig, tr("daily"), tr("weekdays"), tr("weekly"), tr("monthly")).Key("as_sched_repeat_seg")

		// Weekday chips or day-of-month input.
		if m.schedRepeat == "weekly" {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
				for _, d := range []int{1, 2, 3, 4, 5, 6, 0} {
					dayKey := strconv.Itoa(d)
					uikit.RenderToggleChip(p, "as_wd_"+dayKey, tr("day_"+dayKey), m.schedDay == dayKey, func() {
						m.schedDay = dayKey
						m.drawerRev.Bump()
					})
				}
			})
		} else if m.schedRepeat == "monthly" {
			uikit.RenderFieldLabel(p, tr("monthday"), "")
			uikit.RenderStyledInput(p, "as_sched_mday", &m.schedDay, tr("monthday"), tr("monthday"), false)
		}

		// Local time HH:MM input.
		uikit.RenderFieldLabel(p, tr("time"), "HH:MM")
		uikit.RenderStyledInput(p, "as_sched_clock", &m.schedClock, "HH:MM", tr("time"), false)

		if m.schedEditMode == "proposal" && m.schedEditProposal != nil {
			scope := scheduleProposalScope(*m.schedEditProposal)
			scope.headerLines = append(scope.headerLines, permissionLabel(m.effectivePermMode()))
			m.renderScopeSummaryBox(p, "sched_editor_prop_"+m.schedEditStepID, scope)
		} else {
			var t assistant.Task
			if m.schedEditMode == "promote" || m.schedEditMode == "edit" {
				t = m.schedEditTask
			} else {
				t.Request.WorkDir = m.chatDraft.WorkDir
				t.Request.PlanMode = m.planMode
				t.Request.PermissionMode = m.effectivePermMode()
				t.Request.Engine = m.schedManualEngine
				t.Request.Delivery.Channel = m.schedChannel
			}
			if src := m.source(t.Request.Engine); src.ID != "" && !src.CLI {
				if t.Current.ModelLabel == "" {
					t.Current.ModelLabel = src.Label
				}
				if t.Current.ModelTarget == "" {
					t.Current.ModelTarget = src.Target
				}
			} else if m.schedEditMode == "manual" {
				// Surface unavailability explicitly instead of showing a stale model while saving another.
				t.Current.ModelLabel = tr("error_source")
				t.Current.ModelTarget = ""
			}
			t.Request.ScheduledTools = m.schedTools.selected
			scope := taskAuthorizedScope(t, t.Current)
			if m.schedEditMode == "manual" && m.schedManualReviewer != "" {
				reviewer := m.source(m.schedManualReviewer)
				scope.headerLines = append(scope.headerLines, tr("reviewer_menu")+" · "+firstNonEmpty(sourceTooltip(reviewer), tr("error_source")))
			}
			m.renderScopeSummaryBox(p, "sched_editor_"+m.schedEditMode, scope)
		}
		m.renderScheduledTools(p)

		// Optional delivery channel & credentials for manual creation and external proposal confirmation.
		if m.schedEditMode == "manual" || (m.schedEditMode == "proposal" && m.schedChannel != assistant.Draft) {
			uikit.RenderFieldLabel(p, tr("delivery"), "")
			if m.schedEditMode == "manual" {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
					for _, ch := range scheduleChannels {
						chCopy := ch
						uikit.RenderToggleChip(p, "as_sch_ch_"+string(chCopy), channelName(chCopy), m.schedChannel == chCopy, func() {
							m.schedChannel = chCopy
							m.drawerRev.Bump()
						})
					}
				})
			} else {
				uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, channelName(m.schedChannel))
			}

			switch m.schedChannel {
			case assistant.SMTP:
				uikit.RenderFieldLabel(p, tr("recipient"), "")
				uikit.RenderStyledInputDynamicPassword(p, "as_sched_addr", &m.schedAddress, tr("recipient"), tr("recipient"), func() bool {
					m.drawerRev.Track()
					return m.privacyMask() && strings.TrimSpace(m.schedAddress) != ""
				})
				uikit.RenderFieldLabel(p, tr("smtp_server"), "")
				uikit.RenderStyledInputDynamicPassword(p, "as_sched_smtp_server", &m.schedSMTPServer, tr("smtp_server"), tr("smtp_server"), func() bool {
					m.drawerRev.Track()
					return m.privacyMask() && strings.TrimSpace(m.schedSMTPServer) != ""
				})
				uikit.RenderFieldLabel(p, tr("smtp_account"), "")
				uikit.RenderStyledInputDynamicPassword(p, "as_sched_smtp_account", &m.schedSMTPAccount, tr("smtp_account"), tr("smtp_account"), func() bool {
					m.drawerRev.Track()
					return m.privacyMask() && strings.TrimSpace(m.schedSMTPAccount) != ""
				})
				uikit.RenderFieldLabel(p, tr("password"), "")
				uikit.RenderStyledInput(p, "as_sched_smtp_password", &m.schedSMTPPassword, tr("password"), tr("password"), true)
			case assistant.Feishu, assistant.DingTalk:
				uikit.RenderFieldLabel(p, tr("hook_url"), "")
				uikit.RenderStyledInput(p, "as_sched_addr", &m.schedAddress, tr("hook_url"), tr("hook_url"), true)
				uikit.RenderFieldLabel(p, tr("sign"), "")
				uikit.RenderStyledInput(p, "as_sched_secret", &m.schedWebhookSecret, tr("sign"), tr("sign"), true)
			case assistant.Webhook, assistant.WeCom:
				uikit.RenderFieldLabel(p, tr("hook_url"), "")
				uikit.RenderStyledInput(p, "as_sched_addr", &m.schedAddress, tr("hook_url"), tr("hook_url"), true)
			}
		}

		// Automatic execution toggle for existing external-delivery tasks.
		if m.schedEditMode == "edit" && m.schedEditTask.Request.Delivery.Channel != assistant.Draft {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				uikit.RenderToggleChip(p, "as_sched_auto", tr("automatic"), m.schedAuto, func() {
					m.schedAuto = !m.schedAuto
					m.drawerRev.Bump()
				})
			})
		}

		// Save / Cancel row.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
			uikit.RenderPillButton(p, "as_sched_cancel", uikit.IconClose, tr("back"), false, func() {
				m.schedEditMode = ""
				m.schedEditProposal = nil
				m.clearScheduleSecrets()
				m.drawerRev.Bump()
			})
			ui.Spacer()
			uikit.RenderPrimaryAction(p, "as_sched_save", uikit.IconCheck, tr("save"), m.saveScheduleEditor)
		})
	})
}

func (m *Module) saveScheduleEditor() {
	at, err := time.Parse("15:04", strings.TrimSpace(m.schedClock))
	day := 1
	if m.schedRepeat == "weekly" || m.schedRepeat == "monthly" {
		var dayErr error
		day, dayErr = strconv.Atoi(strings.TrimSpace(m.schedDay))
		if dayErr != nil {
			m.report(assistant.ErrInput)
			return
		}
	}
	plan := assistant.Schedule{
		Repeat: m.schedRepeat,
		Hour:   at.Hour(),
		Minute: at.Minute(),
		Day:    day,
	}
	if err != nil || !plan.Valid() {
		m.report(assistant.ErrInput)
		return
	}

	delivery := assistant.Delivery{
		Channel:  m.schedChannel,
		Address:  strings.TrimSpace(m.schedAddress),
		Server:   strings.TrimSpace(m.schedSMTPServer),
		Account:  strings.TrimSpace(m.schedSMTPAccount),
		Password: m.schedSMTPPassword,
		Secret:   m.schedWebhookSecret,
	}

	switch m.schedEditMode {
	case "promote":
		m.clearScheduleSecrets()
		m.scheduleReply(m.schedEditTask, plan)
	case "proposal":
		var overrideDel *assistant.Delivery
		if delivery.Channel != assistant.Draft {
			delCopy := delivery
			overrideDel = &delCopy
		}
		m.clearScheduleSecrets()
		m.confirmScheduleProposalWithDelivery(m.schedEditThreadID, m.schedEditTurnID, m.schedEditStepID, &plan, overrideDel)
	case "edit":
		t := m.schedEditTask
		chosen := slices.Clone(m.schedTools.selected)
		m.clearScheduleSecrets()
		m.do(assistant.Command{
			ScheduledTools: &chosen,
			ID:             t.ID,
			RunID:          t.Current.ID,
			Op:             assistant.Repeat,
			Plan:           plan,
			Automatic:      m.schedAuto,
		})
	case "manual":
		instr := strings.TrimSpace(m.schedManualInstr)
		if instr == "" {
			m.report(assistant.ErrInput)
			return
		}
		prop := assistant.ScheduleProposal{
			Title:            uikit.TruncateText(instr, 48),
			Instruction:      instr,
			Repeat:           plan.Repeat,
			Hour:             plan.Hour,
			Minute:           plan.Minute,
			Day:              plan.Day,
			DeliveryChannel:  delivery.Channel,
			DeliveryAddress:  delivery.Address,
			DeliveryServer:   delivery.Server,
			DeliveryAccount:  delivery.Account,
			DeliveryPassword: delivery.Password,
			DeliverySecret:   delivery.Secret,
		}
		m.clearScheduleSecrets()
		m.createManualSchedule(prop, plan)
	}
}

func (m *Module) renderScheduleTaskList(p uikit.Palette) {
	if len(m.state.Tasks) == 0 {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(28, 16),
			s.Align(s.Center),
			s.Gap(10),
			s.Radius(12),
			s.Background(p.SurfaceSub.Alpha(0.70)),
			s.BorderWidth(1),
			s.BorderColor(p.Divider),
		).Children(func() {
			ui.Icon(uikit.IconClock).Style(uikit.SizeAttr(24, 24), s.TextColor(p.TextMuted))
			ui.Text(tr("drawer_empty")).Style(
				s.FontSize(p.FS(12)),
				s.TextColor(p.TextSecondary),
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

		ui.Column().Key("as_dtask_"+t.ID).Selectable().Style(
			s.Width(s.Fill),
			s.Padding(10, 12),
			s.Gap(7),
			s.Radius(10),
			s.Background(p.SurfaceSub.Alpha(0.82)),
			s.BorderWidth(1),
			s.BorderColor(p.Border),
		).Children(func() {
			// Row 1: Title + Status badge.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(taskTitle(t)).Style(
					s.FontSize(p.FS(12.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Text),
					s.Grow(1),
					s.MinWidth(0),
					s.SingleLine(true),
				)
				uikit.RenderTinyTag(p, bg, fg, phaseLabel(r.Phase))
			})

			// Row 2: Schedule summary + last run time.
			var metaParts []string
			if t.Schedule.Valid() {
				metaParts = append(metaParts, formatScheduleBadge(t.Schedule))
				if t.Paused {
					metaParts = append(metaParts, tr("paused"))
				} else if !t.Next.IsZero() {
					metaParts = append(metaParts, tr("next")+" "+uikit.FormatShortTime(t.Next.UnixMilli(), time.Local))
				}
			}
			if r.ActiveTool != "" {
				metaParts = append(metaParts, r.ActiveTool)
			}
			if !r.Started.IsZero() {
				metaParts = append(metaParts, uikit.FormatShortTime(r.Started.UnixMilli(), time.Local))
			}
			ui.Text(strings.Join(metaParts, " · ")).Style(
				s.FontSize(p.FS(11)),
				s.FontFeatures("tnum"),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)

			// Row 3: Compact 1-click actions.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
				renderTurnActionPill(p, "as_dt_view_"+t.ID, uikit.IconEye, tr("view"), func() {
					m.schedSelectedID = t.ID
					m.schedHistoryIdx = -1
					m.drawerRev.Bump()
				})
				if r.Phase.Busy() {
					if r.Phase != assistant.Applying && r.Phase != assistant.Reversing {
						uikit.RenderDangerAction(p, "as_dt_stop_"+t.ID, uikit.IconStop, tr("stop"), func() { cmd(assistant.Stop) })
					}
				} else {
					if r.Phase != assistant.Review && r.Phase != assistant.Uncertain {
						renderTurnActionPill(p, "as_dt_run_"+t.ID, uikit.IconPlay, tr("drawer_run_now"), func() { cmd(assistant.StartNow) })
					}
					if t.Schedule.Valid() {
						if !t.Paused {
							renderTurnActionPill(p, "as_dt_pause_"+t.ID, uikit.IconPause, tr("pause"), func() { cmd(assistant.Pause) })
						} else if r.Phase != assistant.Interrupted && r.Phase != assistant.Uncertain {
							renderTurnActionPill(p, "as_dt_resume_"+t.ID, uikit.IconPlay, tr("resume"), func() { cmd(assistant.Resume) })
						}
					}
					if r.Phase == assistant.Done && len(r.Changes) > 0 {
						renderTurnActionPill(p, "as_dt_undo_"+t.ID, uikit.IconHistory, tr("undo"), func() { cmd(assistant.Undo) })
					}
					if r.Phase != assistant.Interrupted && r.Phase != assistant.Uncertain {
						renderTurnActionPill(p, "as_dt_edit_"+t.ID, uikit.IconEdit, tr("arrange"), func() {
							m.openScheduleDrawerForEdit(t)
						})
					}
					if r.Phase != assistant.Uncertain {
						renderTurnActionPill(p, "as_dt_del_"+t.ID, uikit.IconTrash, tr("forget"), func() {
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
}

func (m *Module) renderScheduleTaskDetail(p uikit.Palette, t assistant.Task) {
	r := t.Current
	active := m.schedHistoryIdx < 0 || m.schedHistoryIdx >= len(t.History)
	if !active {
		r = t.History[m.schedHistoryIdx]
	}
	cmd := func(op assistant.Operation) {
		m.do(assistant.Command{ID: t.ID, RunID: t.Current.ID, Op: op})
	}
	bg, fg := phaseColors(p, r.Phase)

	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		uikit.RenderPillButton(p, "as_det_back", uikit.IconChevronLeft, tr("back"), false, func() {
			m.schedSelectedID = ""
			m.schedHistoryIdx = -1
			m.drawerRev.Bump()
		})
		ui.Spacer()
		uikit.RenderBadge(p, bg, fg, phaseLabel(r.Phase))
	})

	ui.Text(taskTitle(t)).Selectable().Style(
		s.FontSize(p.FS(14)),
		s.FontWeight(s.Weight(p.FW(700))),
		s.TextColor(p.Text),
	)

	meta := uikit.FormatDateTime(r.Started, time.Local)
	if t.Schedule.Valid() {
		meta += " · " + formatScheduleBadge(t.Schedule)
		if t.Paused {
			meta += " · " + tr("paused")
		} else if !t.Next.IsZero() {
			meta += " · " + tr("next") + " " + uikit.FormatShortTime(t.Next.UnixMilli(), time.Local)
		}
	}
	ui.Text(meta).Style(s.FontSize(p.FS(11.5)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted))

	// Dedicated Authorized Scope summary (Delivery / WorkDir / Paths / Web / Planned Moves).
	if scope := taskAuthorizedScope(t, r); !scope.empty() {
		m.renderScopeSummaryBox(p, "task_"+t.ID+"_"+r.ID, scope)
	}

	if r.Error != "" {
		uikit.RenderStripBanner(p, "as_det_err", p.DangerSoft, p.Danger.Alpha(0.35), p.Danger, uikit.IconAlert, receiptErrorText(r))
	}
	if active && r.Phase == assistant.Uncertain {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(tr("uncertain")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Warning), s.Grow(1))
			uikit.RenderPillButton(p, "as_det_ack", uikit.IconCheck, tr("ack"), false, func() { cmd(assistant.ConfirmOutcome) })
		})
	}
	if active && r.Phase == assistant.Review {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			uikit.RenderPrimaryAction(p, "as_det_approve", uikit.IconCheck, tr("approve"), func() { cmd(assistant.Approve) })
			uikit.RenderPillButton(p, "as_det_skip", uikit.IconClose, tr("skip"), false, func() { cmd(assistant.Reject) })
		})
	}

	if strings.TrimSpace(r.Result) != "" {
		ui.Column().Selectable().Style(
			s.Width(s.Fill),
			s.Padding(12, 14),
			s.Gap(8),
			s.Radius(10),
			s.Background(p.SurfaceSub.Alpha(0.78)),
			s.BorderWidth(1),
			s.BorderColor(p.Border),
		).Children(func() {
			markdown.View(r.Result, m.markdownOptions(p)).Key("as_det_md_" + r.ID)
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				renderTurnActionPill(p, "as_det_cp", uikit.IconCopy, tr("copy"), func() {
					m.h.CopyToClipboard(r.Result)
					m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("copied"), Kind: "success"})
				})
				renderTurnActionPill(p, "as_det_exp", uikit.IconDownload, tr("export_md"), func() {
					m.exportLocal("markdown", taskTitle(t), r.Result, time.Time{})
				})
			})
		})
	}

	// Control actions row.
	if active && !r.Phase.Busy() && r.Phase != assistant.Uncertain {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
			if r.Phase != assistant.Review {
				uikit.RenderPillButton(p, "as_det_run", uikit.IconPlay, tr("drawer_run_now"), false, func() { cmd(assistant.StartNow) })
			}
			if t.Schedule.Valid() {
				if !t.Paused {
					uikit.RenderPillButton(p, "as_det_pause", uikit.IconPause, tr("pause"), false, func() { cmd(assistant.Pause) })
				} else if r.Phase != assistant.Interrupted {
					uikit.RenderPillButton(p, "as_det_resume", uikit.IconPlay, tr("resume"), false, func() { cmd(assistant.Resume) })
				}
				uikit.RenderPillButton(p, "as_det_unset", uikit.IconClose, tr("unset"), false, func() { cmd(assistant.Unset) })
			}
			if r.Phase == assistant.Done && len(r.Changes) > 0 {
				uikit.RenderPillButton(p, "as_det_undo", uikit.IconHistory, tr("undo"), false, func() { cmd(assistant.Undo) })
			}
			if r.Phase != assistant.Interrupted {
				uikit.RenderPillButton(p, "as_det_edit", uikit.IconEdit, tr("arrange"), false, func() {
					m.openScheduleDrawerForEdit(t)
				})
			}
		})
	}

	// Past execution receipts switcher.
	if len(t.History) > 0 {
		uikit.RenderFieldLabel(p, tr("history"), "")
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
			uikit.RenderToggleChip(p, "as_hist_cur", tr("current"), active, func() {
				m.schedHistoryIdx = -1
				m.drawerRev.Bump()
			})
			for i, past := range t.History {
				idx := i
				uikit.RenderToggleChip(p, fmt.Sprintf("as_hist_%d", idx), uikit.FormatShortTime(past.Started.UnixMilli(), time.Local), m.schedHistoryIdx == idx, func() {
					m.schedHistoryIdx = idx
					m.drawerRev.Bump()
				})
			}
		})
	}
}

func phaseColors(p uikit.Palette, ph assistant.Phase) (bg, fg s.Color) {
	switch ph {
	case assistant.Done:
		return p.SuccessSoft, p.Success
	case assistant.Failed, assistant.Uncertain:
		return p.DangerSoft, p.Danger
	case assistant.Review, assistant.Grace, assistant.Interrupted:
		return p.WarningSoft, p.Warning
	case assistant.Canceled, assistant.Undone:
		return p.SurfaceSub, p.TextMuted
	default:
		return p.AccentSoft, p.Accent
	}
}

func taskAuthorizedScope(t assistant.Task, r assistant.Receipt) scopeSummary {
	var sum scopeSummary
	del := t.Request.Delivery
	delLine := tr("delivery") + ": " + channelName(del.Channel)
	if dest := strings.TrimSpace(del.Destination()); dest != "" {
		delLine += " · " + dest
	}
	if del.Channel == assistant.SMTP {
		if srv := strings.TrimSpace(del.Server); srv != "" {
			delLine += " · " + srv
		}
		if acc := strings.TrimSpace(del.Account); acc != "" {
			delLine += " · " + acc
		}
	}
	sum.headerLines = append(sum.headerLines, delLine)
	if e := strings.TrimSpace(t.Request.Engine); e != "" || r.ModelLabel != "" {
		mdlLine := tr("model") + " · " + firstNonEmpty(r.ModelLabel, e)
		if len(r.Services) > 0 {
			for _, hit := range r.Services {
				mdlLine += "\n" + serviceHitLine(hit)
			}
		} else if tgt := strings.TrimSpace(r.ModelTarget); tgt != "" {
			mdlLine += " · " + tgt
		}
		sum.headerLines = append(sum.headerLines, mdlLine)
	}
	if t.Request.PlanMode {
		sum.headerLines = append(sum.headerLines, tr("dsh_plan_active"))
	} else if t.Request.Chat || t.Request.UseHarness || t.Request.PermissionMode != "" {
		sum.headerLines = append(sum.headerLines, permissionLabel(t.Request.PermissionMode))
	}
	if len(t.Request.Prior) > 0 {
		sum.headerLines = append(sum.headerLines, tr("chat_history")+" · "+i18n.Tf("t_assistant_ctx_turns", i18n.Args{"count": len(t.Request.Prior)}))
	}
	if r.ActiveTool != "" {
		sum.headerLines = append(sum.headerLines, tr("schedule_tools")+" · "+r.ActiveTool)
	}
	for _, g := range t.Request.ScheduledTools {
		sum.headerLines = append(sum.headerLines, tr("schedule_tools")+" · "+scheduledToolLabel(g))
	}

	if wd := cleanFullScopePath(t.Request.WorkDir); wd != "" {
		sum.headerLines = append(sum.headerLines, tr("workdir")+": "+wd)
	}
	for _, raw := range t.Request.Paths {
		if pth := cleanFullScopePath(raw); pth != "" {
			sum.files = append(sum.files, pth)
		}
	}
	for _, raw := range t.Request.ImagePaths {
		if pth := cleanFullScopePath(raw); pth != "" {
			sum.files = append(sum.files, pth)
		}
	}
	if webURL := strings.TrimSpace(t.Request.Web.URL); webURL != "" {
		webLine := tr("web") + ": " + webURL
		if lnk := strings.TrimSpace(t.Request.Web.Link); lnk != "" {
			webLine += " · " + tr("link") + ": " + lnk
		}
		sum.headerLines = append(sum.headerLines, webLine)
	}
	if fieldLines := nonEmptyTrimmedLines(t.Request.Web.Fields); len(fieldLines) > 0 {
		sum.formFields = append(sum.formFields, fieldLines...)
	}
	if act := strings.TrimSpace(r.FormAction); act != "" {
		sum.headerLines = append(sum.headerLines, tr("submit")+": "+act)
	}
	for _, mv := range r.Changes {
		sum.moves = append(sum.moves, mv.Name+" -> "+mv.Destination)
	}
	return sum
}
