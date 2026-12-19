package ui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agentrpc"
	"agent_deck/internal/kit/i18n"
	reviewloop "agent_deck/internal/modules/review_loop"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type mainShellKey struct {
	taskID string
	exists bool
	locale string
}

type headerKey struct {
	taskID       string
	status       reviewloop.TaskStatus
	title        string
	branch       string
	pausedBranch string
	worktreePath string
	devEnv       string
	revEnv       string
	devModel     string
	devEffort    string
	reviewModel  string
	reviewEffort string
	autoLoop     bool
	round        int
	maxRounds    int
	useWorktree  bool
	approvedFP   string
	drawerOpen   bool
	locale       string
}

type committedTimelineKey struct {
	taskID         string
	turnsLen       int
	lastTurnID     string
	collapseSerial uint64
	locale         string
}

type liveTurnKey struct {
	taskID    string
	status    reviewloop.TaskStatus
	text      string
	thinking  string
	toolLabel string
	locale    string
}

type interactionCardKey struct {
	taskID     string
	reqID      string
	queueCount int
	rev        uint64
	locale     string
}

type composerSyncKey struct {
	taskID string
	serial uint64
}

type composerFooterKey struct {
	taskID  string
	status  reviewloop.TaskStatus
	lastErr string
	locale  string
}

type emptyEnvKey struct {
	rev      uint64
	envCount int
	rtCount  int
	locale   string
}

// RenderMain renders the main orchestration workspace (empty state or active task timeline + drawer).
func (m *Module) RenderMain(p uikit.Palette) {
	ui.Column().Key("rl_main_root").Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Background(p.Canvas),
		uikit.PageEnterMotion,
	).Children(func() {
		ui.DynamicOn(func() mainShellKey {
			m.mainRev.Track()
			exists := false
			if m.selectedTaskID != "" {
				_, exists = m.selectedSnapshot(m.selectedTaskID)
			}
			return mainShellKey{
				taskID: m.selectedTaskID,
				exists: exists,
				locale: i18n.Active(),
			}
		}, func(k mainShellKey) {
			if !k.exists || k.taskID == "" {
				m.renderEmptyWorkspace(p)
				return
			}
			m.renderActiveWorkspace(p, k.taskID)
		})
	})
}

func (m *Module) renderEmptyWorkspace(p uikit.Palette) {
	ui.Column().Key("rl_empty_state").Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Padding(24),
		s.Gap(14),
	).Children(func() {
		ui.Box().Style(
			uikit.SizeAttr(44, 44),
			s.Radius(12),
			s.Background(p.AccentSoft),
			s.BorderWidth(1),
			s.BorderColor(p.AccentBorder.Alpha(0.45)),
			s.Align(s.Center),
			s.Justify(s.Center),
		).Children(func() {
			ui.Icon(uikit.IconGitBranch).Style(uikit.SizeAttr(20, 20), s.TextColor(p.Accent))
		})

		ui.Text(i18n.T("t_rl_empty_title")).Style(
			s.FontSize(p.FS(17)),
			s.FontWeight(s.Weight(p.FW(700))),
			s.TextColor(p.Text),
		)

		ui.Text(i18n.T("t_rl_empty_hint")).Style(
			s.FontSize(p.FS(12.5)),
			s.TextColor(p.TextSecondary),
			s.MaxWidth(p.FS(520)),
		)

		// Discovered cross-OS / multi-WSL runtime pills.
		ui.DynamicOn(func() emptyEnvKey {
			m.railRev.Track()
			eng := m.eng()
			if eng == nil {
				return emptyEnvKey{locale: i18n.Active()}
			}
			return emptyEnvKey{
				rev:      eng.StructRevision(),
				envCount: len(eng.Environments()),
				rtCount:  len(eng.Runtimes()),
				locale:   i18n.Active(),
			}
		}, func(_ emptyEnvKey) {
			eng := m.eng()
			if eng == nil {
				return
			}
			envs := eng.Environments()
			if len(envs) == 0 {
				return
			}
			ui.Row().Style(
				s.MaxWidth(p.FS(620)),
				s.Wrap(true),
				s.Justify(s.Center),
				s.Align(s.Center),
				s.Gap(6),
			).Children(func() {
				for _, env := range envs {
					hasAGY := m.envHasRuntime(agentrpc.HarnessAGY, env.ID)
					hasCodex := m.envHasRuntime(agentrpc.HarnessCodex, env.ID)
					ui.Row().Key("rl_empty_env_"+env.ID).Style(
						s.Padding(4, 9),
						s.Radius(p.ChipRadius),
						s.Background(p.Card),
						s.BorderWidth(1),
						s.BorderColor(p.Border),
						s.Align(s.Center),
						s.Gap(6),
					).Direction(ui.LeftToRight).Children(func() {
						ui.Icon(uikit.IconEnv).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.TextSecondary), s.NoShrink(true))
						ui.Text(displayEnvLabel(env)).Style(
							s.FontSize(p.FS(11)),
							s.FontWeight(s.Weight(p.FW(600))),
							s.TextColor(p.Text),
							s.SingleLine(true),
						)
						renderRuntimeDotPill(p, "AGY", hasAGY)
						renderRuntimeDotPill(p, "Codex", hasCodex)
					})
				}
			})
		})

		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Wrap(true), s.Justify(s.Center), s.Padding(4, 0, 0, 0)).Children(func() {
			uikit.RenderPrimaryAction(p, "rl_empty_new_task", uikit.IconPlus, i18n.T("t_rl_new_task"), func() {
				m.openCreateTaskModal()
			})
			uikit.RenderPillButton(p, "rl_empty_packs", uikit.IconPackage, i18n.T("t_rl_context_packs"), false, func() {
				m.openContextPacksModal()
			})
			uikit.RenderPillButton(p, "rl_empty_hooks", uikit.IconLink, i18n.T("t_rl_btn_hooks_settings"), false, func() {
				m.openHooksModal()
			})
		})
	})
}

func renderRuntimeDotPill(p uikit.Palette, name string, available bool) {
	dotCol := p.TextMuted.Alpha(0.45)
	fg := p.TextMuted
	bg := p.SurfaceSub
	if available {
		dotCol = p.Success
		fg = p.Success
		bg = p.SuccessSoft
	}
	ui.Row().Style(
		s.Padding(1, 5),
		s.Radius(99),
		s.Background(bg),
		s.Align(s.Center),
		s.Gap(3.5),
		s.NoShrink(true),
	).Children(func() {
		ui.Box().Style(uikit.SizeAttr(5, 5), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
		ui.Text(name).Style(
			s.FontSize(p.FS(9.5)),
			s.FontWeight(s.Weight(p.FW(600))),
			s.TextColor(fg),
			s.SingleLine(true),
		)
	})
}

func (m *Module) renderActiveWorkspace(p uikit.Palette, taskID string) {
	ui.Row().Key("rl_active_row_"+taskID).Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
	).Children(func() {
		// Center Timeline + Composer column.
		ui.Column().Style(
			s.Grow(1),
			s.Height(s.Fill),
			s.MinWidth(0),
			s.MinHeight(0),
		).Children(func() {
			m.renderTaskHeaderBar(p, taskID)
			m.renderTaskTimeline(p, taskID)
			m.renderTaskComposer(p, taskID)
		})

		// Right Collapsible Findings & Diff Drawer.
		ui.Show(func() bool {
			m.diffRev.Track()
			return m.drawerOpen
		}, func() {
			m.renderRightDrawer(p, taskID)
		})
	})
}

func (m *Module) renderTaskHeaderBar(p uikit.Palette, taskID string) {
	ui.DynamicOn(func() headerKey {
		m.mainRev.Track()
		m.diffRev.Track()
		snap, ok := m.selectedSnapshot(taskID)
		if !ok {
			return headerKey{taskID: taskID, locale: i18n.Active()}
		}
		t := snap.Task
		return headerKey{
			taskID:       t.ID,
			status:       t.Status,
			title:        t.Title,
			branch:       t.Branch,
			pausedBranch: t.PausedBranch,
			worktreePath: t.WorktreePath,
			devEnv:       firstNonEmptyStr(t.DevEnvLabel, t.DevEnvID),
			revEnv:       firstNonEmptyStr(t.ReviewEnvLabel, t.ReviewEnvID),
			devModel:     t.DevModel,
			devEffort:    t.DevEffort,
			reviewModel:  t.ReviewModel,
			reviewEffort: t.ReviewEffort,
			autoLoop:     t.AutoReviewLoop,
			round:        t.CurrentRound,
			maxRounds:    reviewloop.ClampMaxRounds(t.MaxRounds),
			useWorktree:  t.UseWorktree,
			approvedFP:   t.ApprovedFingerprint,
			drawerOpen:   m.drawerOpen,
			locale:       i18n.Active(),
		}
	}, func(k headerKey) {
		snap, ok := m.selectedSnapshot(k.taskID)
		if !ok {
			return
		}
		task := snap.Task
		stBg, stFg := statusColors(p, k.status)

		ui.Column().Key("rl_hdr_"+k.taskID).Style(
			s.Width(s.Fill),
			s.Padding(5, 10),
			s.Gap(4),
			s.Background(p.SurfaceSub.Alpha(0.55)),
			s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(p.Divider),
			s.NoShrink(true),
		).Children(func() {
			// Row 1: Compact status, title, branch, and merged AGY/Codex runtime+model pills.
			ui.Row().Style(
				s.Width(s.Fill),
				s.Gap(6),
				s.Align(s.Center),
				s.Wrap(true),
			).Children(func() {
				uikit.RenderBadge(p, stBg, stFg, statusLabel(k.status))

				ui.Text(k.title).Style(
					s.FontSize(p.FS(12.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Text),
					s.MaxWidth(p.FS(220)),
					s.SingleLine(true),
				)

				if branchLbl := firstNonEmptyStr(k.branch, k.pausedBranch); branchLbl != "" {
					ui.Row().Style(
						s.Padding(1.5, 6),
						s.Radius(5),
						s.Background(p.Card),
						s.BorderWidth(1),
						s.BorderColor(p.Border),
						s.Align(s.Center),
						s.Gap(3.5),
						s.NoShrink(true),
					).Direction(ui.LeftToRight).Children(func() {
						ui.Icon(uikit.IconGitBranch).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
						ui.Text(branchLbl).Style(
							s.FontSize(p.FS(10)),
							s.Font(p.Mono()),
							s.FontWeight(s.Weight(p.MonoWeight())),
							s.TextColor(p.TextSecondary),
							s.SingleLine(true),
						)
					})
				}

				if devPill := formatCombinedEngineTag(agentrpc.HarnessAGY, "AGY", k.devModel, k.devEffort, k.devEnv); devPill != "" {
					uikit.RenderTinyTag(p, p.AccentSoft.Alpha(0.75), p.Accent, devPill)
				}
				if revPill := formatCombinedEngineTag(agentrpc.HarnessCodex, "Codex", k.reviewModel, k.reviewEffort, k.revEnv); revPill != "" {
					uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, revPill)
				}
				if k.round > 0 {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_rl_round_badge", i18n.Args{
						"round": k.round,
						"max":   k.maxRounds,
					}))
				}
			})

			// Row 2: Single-row compact action bar (all buttons carry clear text labels).
			ui.Row().Style(
				s.Width(s.Fill),
				s.Gap(5),
				s.Align(s.Center),
				s.Wrap(true),
			).Children(func() {
				uikit.RenderToggleChip(p, "rl_auto_loop", i18n.T("t_rl_btn_auto_loop"), k.autoLoop, func() {
					m.toggleAutoReviewLoop(k.taskID, !k.autoLoop)
				})

				if k.status == reviewloop.StatusPaused {
					uikit.RenderPrimaryAction(p, "rl_resume_wt", uikit.IconPlay, i18n.T("t_rl_btn_resume_wt"), func() {
						m.resumeTaskWorktreeAsync(k.taskID)
					})
				} else if k.useWorktree && k.worktreePath != "" && k.status != reviewloop.StatusMerged {
					uikit.RenderPillButton(p, "rl_pause_wt", uikit.IconPause, i18n.T("t_rl_btn_pause_wt"), false, func() {
						m.pauseTaskWorktreeConfirm(task)
					})
				}

				canStartReview := k.status != reviewloop.StatusDeveloping &&
					k.status != reviewloop.StatusFixing &&
					k.status != reviewloop.StatusAwaitingInput &&
					k.status != reviewloop.StatusReviewing &&
					k.status != reviewloop.StatusPaused &&
					k.status != reviewloop.StatusMerged
				if canStartReview {
					if k.status == reviewloop.StatusAwaitingReview {
						uikit.RenderPrimaryAction(p, "rl_codex_review", uikit.IconShield, i18n.T("t_rl_btn_codex_review"), func() {
							m.triggerCodexReviewAsync(k.taskID)
						})
					} else {
						uikit.RenderPillButton(p, "rl_codex_review", uikit.IconShield, i18n.T("t_rl_btn_codex_review"), false, func() {
							m.triggerCodexReviewAsync(k.taskID)
						})
					}
				}

				uikit.RenderPillButton(p, "rl_diff_drawer", uikit.IconDiff, i18n.T("t_rl_btn_diff_drawer"), k.drawerOpen, func() {
					m.toggleDrawer(k.taskID)
				})

				if k.useWorktree && k.worktreePath != "" && k.status == reviewloop.StatusReadyToMerge && k.approvedFP != "" {
					uikit.RenderPrimaryAction(p, "rl_safe_merge", uikit.IconMerge, i18n.T("t_rl_btn_merge"), func() {
						m.safeMergeTaskAsync(k.taskID)
					})
				}

				if k.status == reviewloop.StatusBlocked429 {
					uikit.RenderDangerAction(p, "rl_handoff_429", uikit.IconBolt, i18n.T("t_rl_btn_handoff_429"), func() {
						m.handoffFreshDevAsync(k.taskID)
					})
				}

				if k.status != reviewloop.StatusPaused {
					uikit.RenderPillButton(p, "rl_open_term", uikit.IconTerminal, i18n.T("t_rl_btn_open_terminal"), false, func() {
						m.openTaskInTerminal(task)
					})
				}

				ui.Spacer()

				uikit.RenderDangerAction(p, "rl_del_task", uikit.IconTrash, i18n.T("t_rl_btn_delete_task"), func() {
					m.deleteTaskConfirm(task)
				})
			})
		})
	})
}

func formatCombinedEngineTag(harness agentrpc.HarnessKind, prefix, modelID, effort, envLabel string) string {
	core := formatModelEffortChip(harness, prefix, modelID, effort)
	envLabel = strings.TrimSpace(envLabel)
	if core != "" && envLabel != "" {
		return core + " @ " + envLabel
	}
	if core != "" {
		return core
	}
	if envLabel != "" {
		return prefix + " @ " + envLabel
	}
	return ""
}

func (m *Module) renderTaskTimeline(p uikit.Palette, taskID string) {
	mdOpts := m.markdownOptions(p)

	sv := ui.ScrollView().Key("rl_timeline_scroll_" + taskID).Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
	)
	uikit.AttachResponsiveWheelScroll(sv, m.timelineScroll)

	sv.Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Align(s.Center),
			s.Padding(12, 16, 16, 16),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.MaxWidth(p.FS(860)),
				s.MinWidth(0),
				s.Gap(10),
			).Children(func() {
				// 1. Committed turns (subscribes to mainRev, NOT liveRev).
				ui.DynamicOn(func() committedTimelineKey {
					m.mainRev.Track()
					snap, ok := m.selectedSnapshot(taskID)
					if !ok {
						return committedTimelineKey{taskID: taskID, locale: i18n.Active()}
					}
					lastID := ""
					if n := len(snap.Turns); n > 0 {
						lastID = snap.Turns[n-1].ID
					}
					return committedTimelineKey{
						taskID:         taskID,
						turnsLen:       len(snap.Turns),
						lastTurnID:     lastID,
						collapseSerial: m.collapseSerial,
						locale:         i18n.Active(),
					}
				}, func(k committedTimelineKey) {
					snap, ok := m.selectedSnapshot(k.taskID)
					if !ok {
						return
					}
					for _, tr := range snap.Turns {
						m.renderCommittedTurn(p, snap.Task, tr, mdOpts)
					}
				})

				// 2. Live streaming block (subscribes ONLY to liveRev; pure RAM eng.LiveState, zero DB).
				ui.DynamicOn(func() liveTurnKey {
					m.liveRev.Track()
					eng := m.eng()
					if eng == nil {
						return liveTurnKey{taskID: taskID, locale: i18n.Active()}
					}
					var status reviewloop.TaskStatus
					if snap, ok := m.selectedSnapshot(taskID); ok {
						status = snap.Task.Status
					}
					text, thinking, tool := eng.LiveState(taskID)
					return liveTurnKey{
						taskID:    taskID,
						status:    status,
						text:      text,
						thinking:  thinking,
						toolLabel: tool,
						locale:    i18n.Active(),
					}
				}, func(k liveTurnKey) {
					active := reviewloop.IsQuietWorking(k.status) ||
						k.text != "" ||
						k.thinking != "" ||
						k.toolLabel != ""
					if !active {
						return
					}
					m.renderLiveStreamingTurn(p, k.taskID, k.status, k.text, k.thinking, k.toolLabel, mdOpts)
				})

				// 3. Inline structured interaction card (approval / single- or multi-question).
				ui.DynamicOn(func() interactionCardKey {
					m.mainRev.Track()
					snap, ok := m.selectedSnapshot(taskID)
					if !ok || snap.PendingInteraction == nil {
						if m.interactionReqID != "" {
							m.interactionReqID = ""
							m.interactionSelected = make(map[string]bool)
							m.interactionFreeText = ""
							m.interactionAnswers = make(map[string]agentrpc.InteractionAnswer)
						}
						return interactionCardKey{taskID: taskID, locale: i18n.Active()}
					}
					reqID := snap.PendingInteraction.Request.ID
					if m.interactionReqID != reqID {
						m.interactionReqID = reqID
						m.interactionSelected = make(map[string]bool)
						m.interactionFreeText = ""
						m.interactionAnswers = make(map[string]agentrpc.InteractionAnswer)
					}
					return interactionCardKey{
						taskID:     taskID,
						reqID:      reqID,
						queueCount: snap.PendingQueueCount,
						rev:        m.interactionRev,
						locale:     i18n.Active(),
					}
				}, func(k interactionCardKey) {
					if k.reqID == "" {
						return
					}
					snap, ok := m.selectedSnapshot(k.taskID)
					if !ok || snap.PendingInteraction == nil {
						return
					}
					m.renderInlineInteractionCard(p, k.taskID, snap.PendingInteraction, snap.PendingQueueCount)
				})
			})
		})
	})
}

func (m *Module) renderCommittedTurn(p uikit.Palette, task reviewloop.Task, tr reviewloop.TurnEntry, mdOpts *markdown.Options) {
	switch tr.Kind {
	case reviewloop.TurnKindThinking:
		m.renderCollapsibleTurnCard(p, tr, i18n.T("t_rl_thinking_label"), tr.Title, p.PurpleSoft, p.Purple, uikit.IconSparkle)
		return
	case reviewloop.TurnKindTool:
		m.renderCollapsibleTurnCard(p, tr, i18n.T("t_rl_tool_label"), tr.Title, p.SurfaceSub, p.TextSecondary, uikit.IconCode)
		return
	case reviewloop.TurnKindCheckpoint:
		m.renderCheckpointPill(p, tr)
		return
	case reviewloop.TurnKindReviewSummary:
		m.renderReviewSummaryBanner(p, task, tr, mdOpts)
		return
	case reviewloop.TurnKindHandoff:
		m.renderCollapsibleTurnCard(p, tr, i18n.T("t_rl_btn_handoff_429"), tr.Title, p.WarningSoft, p.Warning, uikit.IconBolt)
		return
	case reviewloop.TurnKindError:
		m.renderErrorTurnBanner(p, tr)
		return
	case reviewloop.TurnKindInteraction:
		m.renderInteractionRecordPill(p, tr)
		return
	}

	if tr.Role == reviewloop.RoleUser {
		m.renderUserTurnStrip(p, tr)
		return
	}

	// Standard AGY / Codex / System message or plan card.
	roleLabel, badgeBg, badgeFg := rolePresentation(p, tr.Role)
	card := ui.Column().Key("rl_turn_"+tr.ID).Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Padding(10, 14),
		s.Gap(6),
	)
	uikit.StyleCard(card, p, false, false)
	card.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
			uikit.RenderTinyTag(p, badgeBg, badgeFg, roleLabel)
			if tr.Title != "" {
				ui.Text(tr.Title).Style(
					s.FontSize(p.FS(11.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Text),
					s.SingleLine(true),
				)
			}
			ui.Spacer()
			if !tr.CreatedAt.IsZero() {
				ui.Text(uikit.FormatShortTime(tr.CreatedAt.UnixMilli(), time.Local)).Style(
					s.FontSize(p.FS(10)),
					s.FontFeatures("tnum"),
					s.TextColor(p.TextMuted),
					s.SingleLine(true),
				)
			}
		})
		if strings.TrimSpace(tr.Content) != "" {
			markdown.View(tr.Content, mdOpts).Key("rl_md_" + tr.ID)
		}
	})
}

func (m *Module) renderUserTurnStrip(p uikit.Palette, tr reviewloop.TurnEntry) {
	ui.Row().Key("rl_turn_"+tr.ID).Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(8),
		s.Overflow(s.Clip),
		s.Align(s.Stretch),
		s.Background(p.AccentSoft.Alpha(0.48)),
		s.BorderWidth(1),
		s.BorderColor(p.AccentBorder.Alpha(0.28)),
	).Children(func() {
		ui.Box().Style(s.Width(3), s.Background(p.Accent), s.NoShrink(true))
		ui.Column().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(8, 12),
			s.Gap(4),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text(i18n.T("t_rl_role_user")).Style(
					s.FontSize(p.FS(11)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Accent),
					s.SingleLine(true),
				)
				if !tr.CreatedAt.IsZero() {
					ui.Text(uikit.FormatShortTime(tr.CreatedAt.UnixMilli(), time.Local)).Style(
						s.FontSize(p.FS(10)),
						s.FontFeatures("tnum"),
						s.TextColor(p.TextMuted),
						s.SingleLine(true),
					)
				}
			})
			ui.Text(tr.Content).Style(
				s.FontSize(p.FS(12.5)),
				s.TextColor(p.Text),
			)
		})
	})
}

func (m *Module) renderCollapsibleTurnCard(
	p uikit.Palette,
	tr reviewloop.TurnEntry,
	kindLabel, title string,
	badgeBg, badgeFg s.Color,
	icon *ui.SVG,
) {
	expanded := m.expandedTurns[tr.ID]
	ui.Column().Key("rl_turn_"+tr.ID).Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(8),
		s.Background(p.SurfaceSub.Alpha(0.65)),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.Overflow(s.Clip),
	).Children(func() {
		hdr := ui.Row().Key("rl_turn_hdr_"+tr.ID).Style(
			s.Width(s.Fill),
			s.Padding(6, 10),
			s.Align(s.Center),
			s.Gap(6),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(p.CardHover.Alpha(0.65))),
			uikit.ControlMotion,
		)
		hdr.OnClick(uikit.Action(func() {
			m.expandedTurns[tr.ID] = !expanded
			m.collapseSerial++
			m.mainRev.Bump()
		}))
		hdr.Children(func() {
			chev := uikit.IconChevronRight
			if expanded {
				chev = uikit.IconChevronDown
			}
			ui.Icon(chev).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
			if icon != nil {
				ui.Icon(icon).Style(uikit.SizeAttr(12, 12), s.TextColor(badgeFg), s.NoShrink(true))
			}
			uikit.RenderTinyTag(p, badgeBg, badgeFg, kindLabel)
			if title != "" {
				ui.Text(title).Style(
					s.FontSize(p.FS(11.5)),
					s.Font(p.Mono()),
					s.FontWeight(s.Weight(p.MonoWeight())),
					s.TextColor(p.TextSecondary),
					s.Grow(1),
					s.MinWidth(0),
					s.SingleLine(true),
				).Direction(ui.LeftToRight)
			} else {
				ui.Text(uikit.TruncateText(strings.ReplaceAll(tr.Content, "\n", " "), 72)).Style(
					s.FontSize(p.FS(11)),
					s.TextColor(p.TextMuted),
					s.Grow(1),
					s.MinWidth(0),
					s.SingleLine(true),
				)
			}
		})

		if expanded && strings.TrimSpace(tr.Content) != "" {
			ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))
			ui.Box().Style(
				s.Width(s.Fill),
				s.Padding(8, 12),
				s.Background(p.CodeBg),
			).Children(func() {
				ui.Text(tr.Content).Style(
					s.FontSize(p.FS(11)),
					s.Font(p.Mono()),
					s.FontWeight(s.Weight(p.MonoWeight())),
					s.TextColor(p.TextSecondary),
				)
			})
		}
	})
}

func (m *Module) renderCheckpointPill(p uikit.Palette, tr reviewloop.TurnEntry) {
	ui.Row().Key("rl_turn_"+tr.ID).Selectable().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Gap(8),
		s.Padding(2, 0),
	).Children(func() {
		ui.Box().Style(s.Grow(1), s.Height(1), s.Background(p.Divider))
		ui.Row().Style(
			s.Padding(3, 9),
			s.Radius(99),
			s.Background(p.SurfaceSub),
			s.BorderWidth(1),
			s.BorderColor(p.Border),
			s.Align(s.Center),
			s.Gap(5),
			s.NoShrink(true),
		).Children(func() {
			ui.Icon(uikit.IconSnapshot).Style(uikit.SizeAttr(11, 11), s.TextColor(p.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("t_rl_checkpoint_label")).Style(
				s.FontSize(p.FS(10.5)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(p.TextSecondary),
				s.SingleLine(true),
			)
			if detail := firstNonEmptyStr(tr.Content, tr.Title); detail != "" {
				ui.Text(uikit.TruncateText(detail, 48)).Style(
					s.FontSize(p.FS(10)),
					s.Font(p.Mono()),
					s.FontWeight(s.Weight(p.MonoWeight())),
					s.TextColor(p.TextMuted),
					s.SingleLine(true),
				).Direction(ui.LeftToRight)
			}
		})
		ui.Box().Style(s.Grow(1), s.Height(1), s.Background(p.Divider))
	})
}

func (m *Module) renderReviewSummaryBanner(p uikit.Palette, task reviewloop.Task, tr reviewloop.TurnEntry, mdOpts *markdown.Options) {
	var meta struct {
		RoundNo      int    `json:"roundNo"`
		Verdict      string `json:"verdict"`
		FindingCount int    `json:"findingCount"`
	}
	if tr.MetaJSON != "" {
		_ = json.Unmarshal([]byte(tr.MetaJSON), &meta)
	}
	vLabel, vBg, vFg := verdictBadge(p, meta.Verdict)

	ui.Row().Key("rl_turn_"+tr.ID).Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(9),
		s.Overflow(s.Clip),
		s.Align(s.Stretch),
		s.Background(p.Card),
		s.BorderWidth(1),
		s.BorderColor(vFg.Alpha(0.35)),
	).Children(func() {
		ui.Box().Style(s.Width(3.5), s.Background(vFg), s.NoShrink(true))
		ui.Column().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(10, 14),
			s.Gap(6),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(13, 13), s.TextColor(vFg), s.NoShrink(true))
				uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, i18n.T("t_rl_role_codex"))
				if meta.RoundNo > 0 {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_rl_round_badge", i18n.Args{
						"round": meta.RoundNo,
						"max":   reviewloop.ClampMaxRounds(task.MaxRounds),
					}))
				}
				uikit.RenderBadge(p, vBg, vFg, vLabel)
				ui.Spacer()
				uikit.RenderPillButton(p, "rl_open_findings_"+tr.ID, uikit.IconDiff, i18n.T("t_rl_drawer_findings"), false, func() {
					if meta.RoundNo > 0 {
						m.selectedRound = meta.RoundNo
					}
					m.openDrawerTab(task.ID, 0)
				})
			})
			if strings.TrimSpace(tr.Content) != "" {
				markdown.View(tr.Content, mdOpts).Key("rl_rev_md_" + tr.ID)
			}
		})
	})
}

func (m *Module) renderInteractionRecordPill(p uikit.Palette, tr reviewloop.TurnEntry) {
	roleLbl, bg, fg := rolePresentation(p, tr.Role)
	ui.Row().Key("rl_turn_"+tr.ID).Selectable().Style(
		s.Width(s.Fill),
		s.Padding(6, 10),
		s.Radius(7),
		s.Background(p.SurfaceSub.Alpha(0.55)),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.Align(s.Center),
		s.Gap(6),
		s.Wrap(true),
	).Children(func() {
		uikit.RenderTinyTag(p, bg, fg, roleLbl)
		if tr.Title != "" {
			ui.Text(tr.Title).Style(
				s.FontSize(p.FS(11)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(p.Text),
			)
		}
		if tr.Content != "" {
			ui.Text(tr.Content).Style(
				s.FontSize(p.FS(11)),
				s.TextColor(p.TextSecondary),
			)
		}
	})
}

func (m *Module) renderErrorTurnBanner(p uikit.Palette, tr reviewloop.TurnEntry) {
	ui.Row().Key("rl_turn_"+tr.ID).Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(8),
		s.Overflow(s.Clip),
		s.Align(s.Stretch),
		s.Background(p.DangerSoft),
		s.BorderWidth(1),
		s.BorderColor(p.Danger.Alpha(0.35)),
	).Children(func() {
		ui.Box().Style(s.Width(3), s.Background(p.Danger), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(8, 12), s.Gap(4)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
				ui.Text(firstNonEmptyStr(tr.Title, i18n.T("t_rl_status_error"))).Style(
					s.FontSize(p.FS(11.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Danger),
				)
			})
			if tr.Content != "" {
				ui.Text(tr.Content).Style(
					s.FontSize(p.FS(11.5)),
					s.Font(p.Mono()),
					s.FontWeight(s.Weight(p.MonoWeight())),
					s.TextColor(p.Text),
				)
			}
		})
	})
}

func (m *Module) renderLiveStreamingTurn(
	p uikit.Palette,
	taskID string,
	status reviewloop.TaskStatus,
	streamingText, streamingThinking, streamingTool string,
	mdOpts *markdown.Options,
) {
	role := reviewloop.RoleAGY
	if status == reviewloop.StatusReviewing {
		role = reviewloop.RoleCodex
	}
	roleLabel, badgeBg, badgeFg := rolePresentation(p, role)

	card := ui.Column().Key("rl_live_card_"+taskID).Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Padding(10, 14),
		s.Gap(8),
	)
	uikit.StyleCard(card, p, false, false)
	card.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			uikit.RenderTinyTag(p, badgeBg, badgeFg, roleLabel)
			uikit.RenderLoadingDots("rl-live-"+taskID, badgeFg, 3.5)
			ui.Text(statusLabel(status)).Style(
				s.FontSize(p.FS(11)),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)
			if streamingTool != "" {
				ui.Row().Style(
					s.Padding(2, 7),
					s.Radius(6),
					s.Background(p.SurfaceSub),
					s.Align(s.Center),
					s.Gap(4),
				).Direction(ui.LeftToRight).Children(func() {
					ui.Icon(uikit.IconCode).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
					ui.Text(streamingTool).Style(
						s.FontSize(p.FS(10.5)),
						s.Font(p.Mono()),
						s.FontWeight(s.Weight(p.MonoWeight())),
						s.TextColor(p.TextSecondary),
						s.SingleLine(true),
					)
				})
			}
		})

		if strings.TrimSpace(streamingThinking) != "" {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(7, 10),
				s.Radius(7),
				s.Background(p.PurpleSoft.Alpha(0.55)),
				s.Gap(3),
			).Children(func() {
				ui.Text(i18n.T("t_rl_thinking_label")).Style(
					s.FontSize(p.FS(10.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Purple),
				)
				ui.Text(streamingThinking).Style(
					s.FontSize(p.FS(11.5)),
					s.TextColor(p.TextSecondary),
				)
			})
		}

		if strings.TrimSpace(streamingText) != "" {
			markdown.View(streamingText, mdOpts).Key("rl_live_md_" + taskID)
		}
	})
}

func (m *Module) renderInlineInteractionCard(p uikit.Palette, taskID string, active *reviewloop.ActiveInteraction, queueCount int) {
	req := active.Request
	isApproval := req.Kind == agentrpc.InteractionApproval
	isMultiQuestion := !isApproval && len(req.Questions) > 1
	accentCol := p.Accent
	accentSoft := p.AccentSoft
	headerText := i18n.T("t_rl_interaction_question")
	if isApproval {
		accentCol = p.Warning
		accentSoft = p.WarningSoft
		headerText = i18n.T("t_rl_interaction_approval")
	}

	ui.Row().Key("rl_inter_"+req.ID).Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(10),
		s.Overflow(s.Clip),
		s.Align(s.Stretch),
		s.Background(p.Card),
		s.BorderWidth(1),
		s.BorderColor(accentCol.Alpha(0.50)),
	).Children(func() {
		ui.Box().Style(s.Width(3.5), s.Background(accentCol), s.NoShrink(true))
		ui.Column().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(12, 14),
			s.Gap(9),
		).Children(func() {
			// Card header.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
				uikit.RenderBadge(p, accentSoft, accentCol, headerText)
				if req.ToolName != "" {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, req.ToolName)
				}
				if queueCount > 1 {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.Tf("t_rl_pending_queue_badge", i18n.Args{
						"count": queueCount - 1,
					}))
				}
			})

			if req.Title != "" && !isMultiQuestion {
				ui.Text(req.Title).Style(
					s.FontSize(p.FS(13)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Text),
				)
			}
			if req.Description != "" && !isMultiQuestion {
				ui.Text(req.Description).Style(
					s.FontSize(p.FS(12)),
					s.TextColor(p.TextSecondary),
				)
			}
			if req.Warning != "" {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(6, 10),
					s.Radius(7),
					s.Background(p.WarningSoft),
					s.Align(s.Center),
					s.Gap(6),
				).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Warning), s.NoShrink(true))
					ui.Text(req.Warning).Style(
						s.FontSize(p.FS(11.5)),
						s.TextColor(p.Warning),
					)
				})
			}

			if isMultiQuestion {
				// Render EVERY question vertically with its own header/question, option chips, and optional free-text field.
				ui.Column().Style(s.Width(s.Fill), s.Gap(9)).Children(func() {
					for qi, q := range req.Questions {
						curQ := q
						qid := firstNonEmptyStr(curQ.ID, fmt.Sprintf("q%d", qi+1))
						curAns := m.interactionAnswers[qid]

						ui.Column().Key("rl_iq_"+req.ID+"_"+qid).Style(
							s.Width(s.Fill),
							s.Padding(9, 11),
							s.Radius(8),
							s.Background(p.SurfaceSub.Alpha(0.50)),
							s.BorderWidth(1),
							s.BorderColor(p.Border),
							s.Gap(6),
						).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
								uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fmt.Sprintf("%d/%d", qi+1, len(req.Questions)))
								if curQ.Header != "" {
									ui.Text(curQ.Header).Style(
										s.FontSize(p.FS(12)),
										s.FontWeight(s.Weight(p.FW(600))),
										s.TextColor(p.Text),
									)
								}
							})
							if curQ.Question != "" {
								ui.Text(curQ.Question).Style(
									s.FontSize(p.FS(12)),
									s.TextColor(p.TextSecondary),
								)
							}

							if len(curQ.Options) > 0 {
								ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
									for _, opt := range curQ.Options {
										curOpt := opt
										sel := isAnswerOptionSelected(curAns, curOpt.ID, curQ.MultiSelect)
										attrs := []s.Attr{
											s.MinHeight(28),
											s.Padding(5, 10),
											s.Radius(p.ControlRadius),
											s.Align(s.Center),
											s.Gap(6),
											s.Cursor(s.CursorPointer),
											s.BorderWidth(1),
											uikit.ControlMotion,
										}
										if sel {
											attrs = append(attrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
										} else {
											attrs = append(attrs,
												s.Background(p.Card),
												s.BorderColor(p.Border),
												s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
											)
										}
										optLbl := firstNonEmptyStr(curOpt.Label, curOpt.ID)
										btn := ui.ButtonBase().Key("rl_qopt_"+req.ID+"_"+qid+"_"+curOpt.ID).Style(attrs...).Label(optLbl)
										if curOpt.Description != "" {
											btn.Tooltip(curOpt.Description)
										}
										btn.Children(func() {
											ui.Column().Style(s.MinWidth(0), s.Gap(1)).Children(func() {
												ui.Text(optLbl).Style(
													s.FontSize(p.FS(11.5)),
													s.FontWeight(s.Weight(p.FW(600))),
													s.TextColor(p.Text),
												)
												if curOpt.Description != "" {
													ui.Text(curOpt.Description).Style(
														s.FontSize(p.FS(10.5)),
														s.TextColor(p.TextSecondary),
													)
												}
											})
											if sel {
												ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
											}
										})
										btn.OnClick(uikit.Action(func() {
											if m.interactionAnswers == nil {
												m.interactionAnswers = make(map[string]agentrpc.InteractionAnswer)
											}
											ans := m.interactionAnswers[qid]
											if curQ.MultiSelect {
												ans.OptionIDs = toggleStringSlice(ans.OptionIDs, curOpt.ID)
												ans.OptionID = ""
											} else {
												ans.OptionID = curOpt.ID
												ans.OptionIDs = nil
											}
											m.interactionAnswers[qid] = ans
											m.interactionRev++
											m.mainRev.Bump()
										}))
									}
								})
							}

							if curQ.AllowFreeText || len(curQ.Options) == 0 {
								qTextSig := ui.NewSignal(curAns.Text)
								firstSync := true
								ui.Watch(qTextSig.Get, func(v, _ string) {
									if firstSync {
										firstSync = false
										return
									}
									if m.interactionAnswers == nil {
										m.interactionAnswers = make(map[string]agentrpc.InteractionAnswer)
									}
									ans := m.interactionAnswers[qid]
									ans.Text = v
									m.interactionAnswers[qid] = ans
								})
								ph := i18n.T("t_rl_interaction_other_hint")
								box := ui.Row().Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(4, 9), s.Align(s.Center))
								uikit.StyleInputBox(box, p, false)
								box.Children(func() {
									ui.TextInputBase(qTextSig).Placeholder(ph).
										Key("rl_qtext_"+req.ID+"_"+qid).
										Label(firstNonEmptyStr(curQ.Header, curQ.Question, ph)).
										Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(12)), s.TextColor(p.Text))
								})
							}
						})
					}
				})
			} else {
				// Clickable option buttons (single question or approval).
				if len(req.Options) > 0 {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						for _, opt := range req.Options {
							curOpt := opt
							sel := m.interactionSelected[curOpt.ID]
							attrs := []s.Attr{
								s.Width(s.Fill),
								s.Padding(8, 11),
								s.Radius(p.ControlRadius),
								s.Align(s.Center),
								s.Gap(8),
								s.Cursor(s.CursorPointer),
								s.BorderWidth(1),
								uikit.ControlMotion,
							}
							if sel {
								attrs = append(attrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
							} else {
								attrs = append(attrs,
									s.Background(p.SurfaceSub.Alpha(0.70)),
									s.BorderColor(p.Border),
									s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
								)
							}
							btn := ui.ButtonBase().Key("rl_opt_"+req.ID+"_"+curOpt.ID).Style(attrs...).Label(firstNonEmptyStr(curOpt.Label, curOpt.ID))
							btn.Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									ui.Text(firstNonEmptyStr(curOpt.Label, curOpt.ID)).Style(
										s.FontSize(p.FS(12)),
										s.FontWeight(s.Weight(p.FW(600))),
										s.TextColor(p.Text),
									)
									if curOpt.Description != "" {
										ui.Text(curOpt.Description).Style(
											s.FontSize(p.FS(11)),
											s.TextColor(p.TextSecondary),
										)
									}
								})
								if sel {
									ui.Icon(uikit.IconCheck).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Accent), s.NoShrink(true))
								}
							})
							btn.OnClick(uikit.Action(func() {
								if isApproval && !req.MultiSelect && !req.AllowFreeText {
									approved := curOpt.Kind != "reject_once"
									m.replyInteractionAsync(taskID, req.ID, agentrpc.InteractionReply{
										RequestID: req.ID,
										OptionID:  curOpt.ID,
										Approved:  approved,
									})
									return
								}
								if req.MultiSelect {
									if m.interactionSelected[curOpt.ID] {
										delete(m.interactionSelected, curOpt.ID)
									} else {
										m.interactionSelected[curOpt.ID] = true
									}
								} else {
									m.interactionSelected = map[string]bool{curOpt.ID: true}
								}
								m.interactionRev++
								m.mainRev.Bump()
							}))
						}
					})
				}

				// Optional free-text input.
				if req.AllowFreeText || (!isApproval && len(req.Options) == 0) {
					uikit.RenderStyledInput(
						p,
						"rl_inter_text_"+req.ID,
						&m.interactionFreeText,
						i18n.T("t_rl_interaction_other_hint"),
						i18n.T("t_rl_interaction_other_hint"),
						false,
					)
				}
			}

			// Action footer buttons.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
				ui.Spacer()
				if isApproval {
					uikit.RenderDangerAction(p, "rl_inter_reject_"+req.ID, uikit.IconClose, i18n.T("t_rl_btn_reject"), func() {
						optID := findOptionByKind(req.Options, "reject_once")
						m.replyInteractionAsync(taskID, req.ID, agentrpc.InteractionReply{
							RequestID: req.ID,
							OptionID:  optID,
							Text:      strings.TrimSpace(m.interactionFreeText),
							Approved:  false,
						})
					})
					uikit.RenderPrimaryAction(p, "rl_inter_approve_"+req.ID, uikit.IconCheck, i18n.T("t_rl_btn_approve"), func() {
						optID := firstSelectedOption(req.Options, m.interactionSelected)
						if optID == "" {
							optID = findOptionByKind(req.Options, "allow_once")
						}
						m.replyInteractionAsync(taskID, req.ID, agentrpc.InteractionReply{
							RequestID: req.ID,
							OptionID:  optID,
							Text:      strings.TrimSpace(m.interactionFreeText),
							Approved:  true,
						})
					})
				} else if isMultiQuestion {
					uikit.RenderPrimaryAction(p, "rl_inter_submit_"+req.ID, uikit.IconCheck, i18n.T("t_rl_btn_submit_answer"), func() {
						answersCopy := make(map[string]agentrpc.InteractionAnswer, len(req.Questions))
						var firstAns agentrpc.InteractionAnswer
						for qi, q := range req.Questions {
							qid := firstNonEmptyStr(q.ID, fmt.Sprintf("q%d", qi+1))
							raw := m.interactionAnswers[qid]
							copied := agentrpc.InteractionAnswer{
								OptionID:  raw.OptionID,
								OptionIDs: append([]string(nil), raw.OptionIDs...),
								Text:      strings.TrimSpace(raw.Text),
							}
							if len(copied.OptionIDs) == 1 && copied.OptionID == "" {
								copied.OptionID = copied.OptionIDs[0]
							}
							answersCopy[qid] = copied
							if qi == 0 {
								firstAns = copied
							}
						}
						reply := agentrpc.InteractionReply{
							RequestID: req.ID,
							OptionID:  firstAns.OptionID,
							OptionIDs: append([]string(nil), firstAns.OptionIDs...),
							Text:      firstAns.Text,
							Approved:  true,
							Answers:   answersCopy,
						}
						m.replyInteractionAsync(taskID, req.ID, reply)
					})
				} else {
					uikit.RenderPrimaryAction(p, "rl_inter_submit_"+req.ID, uikit.IconCheck, i18n.T("t_rl_btn_submit_answer"), func() {
						var selectedIDs []string
						for _, opt := range req.Options {
							if m.interactionSelected[opt.ID] {
								selectedIDs = append(selectedIDs, opt.ID)
							}
						}
						reply := agentrpc.InteractionReply{
							RequestID: req.ID,
							Text:      strings.TrimSpace(m.interactionFreeText),
							Approved:  true,
						}
						if len(selectedIDs) == 1 {
							reply.OptionID = selectedIDs[0]
						} else if len(selectedIDs) > 1 {
							reply.OptionIDs = selectedIDs
						}
						if len(req.Questions) == 1 {
							qid := firstNonEmptyStr(req.Questions[0].ID, "q1")
							reply.Answers = map[string]agentrpc.InteractionAnswer{
								qid: {
									OptionID:  reply.OptionID,
									OptionIDs: append([]string(nil), reply.OptionIDs...),
									Text:      reply.Text,
								},
							}
						}
						m.replyInteractionAsync(taskID, req.ID, reply)
					})
				}
			})
		})
	})
}

func (m *Module) renderTaskComposer(p uikit.Palette, taskID string) {
	compSig := ui.NewSignal(m.composerText)
	firstSync := true
	ui.Watch(compSig.Get, func(v, _ string) {
		if firstSync {
			firstSync = false
			return
		}
		m.composerText = v
		m.composerDrafts[taskID] = v
	})
	ui.Watch(func() composerSyncKey {
		m.mainRev.Track()
		return composerSyncKey{taskID: m.selectedTaskID, serial: m.composerSyncSerial}
	}, func(_ composerSyncKey, _ composerSyncKey) {
		if compSig.Peek() != m.composerText {
			compSig.Set(m.composerText)
		}
	})

	ui.Column().Key("rl_composer_wrap_"+taskID).Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Padding(8, 16, 12, 16),
		s.NoShrink(true),
	).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.MaxWidth(p.FS(860)),
			s.MinWidth(0),
			s.Background(p.Card),
			s.BorderWidth(1),
			s.BorderColor(p.Border),
			s.Hover(s.BorderColor(p.BorderStrong)),
			s.Radius(14),
			s.Overflow(s.Clip),
			s.Padding(10, 12),
			s.Gap(8),
			s.Shadow(s.BoxShadow{X: 0, Y: 3, Blur: 12, Color: p.ShadowCard}),
		).Children(func() {
			ph := i18n.T("t_rl_composer_placeholder")
			ta := ui.TextAreaBase(compSig).Placeholder(ph)
			ta.OnTextKey(func(k ui.TextKey) bool {
				if ta.Composing() || k.Key != ui.KeyEnter || k.Mods != 0 {
					return false
				}
				m.composerText = k.Text()
				if strings.TrimSpace(m.composerText) == "" {
					return true
				}
				snap, ok := m.selectedSnapshot(taskID)
				if !ok ||
					snap.Task.Status == reviewloop.StatusMerged ||
					snap.Task.Status == reviewloop.StatusPaused ||
					snap.Task.Status == reviewloop.StatusReviewing {
					return true
				}
				steer := snap.Task.Status == reviewloop.StatusDeveloping || snap.Task.Status == reviewloop.StatusFixing
				m.sendComposerAsync(taskID, steer)
				return true
			})
			ta.Key("rl_composer_input_"+taskID).Label(ph).Style(
				s.Width(s.Fill),
				s.Height(p.FS(54)),
				s.FontSize(p.FS(12.5)),
				s.TextColor(p.Text),
			)

			// Composer action bar.
			ui.DynamicOn(func() composerFooterKey {
				m.mainRev.Track()
				snap, ok := m.selectedSnapshot(taskID)
				if !ok {
					return composerFooterKey{taskID: taskID, locale: i18n.Active()}
				}
				return composerFooterKey{
					taskID:  taskID,
					status:  snap.Task.Status,
					lastErr: snap.Task.LastError,
					locale:  i18n.Active(),
				}
			}, func(k composerFooterKey) {
				busy := reviewloop.IsQuietWorking(k.status)
				canSteer := k.status == reviewloop.StatusDeveloping || k.status == reviewloop.StatusFixing

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					if k.lastErr != "" {
						ui.Text(uikit.TruncateText(k.lastErr, 90)).Style(
							s.FontSize(p.FS(10.5)),
							s.TextColor(p.Danger),
							s.Grow(1),
							s.MinWidth(0),
							s.SingleLine(true),
						)
					} else {
						ui.Spacer()
					}

					if busy {
						if canSteer {
							steerBtn := uikit.RenderPillButton(p, "rl_steer", uikit.IconBolt, i18n.T("t_rl_btn_steer"), false, func() {
								m.sendComposerAsync(k.taskID, true)
							})
							steerBtn.Style(s.Radius(99))
						}
						stopBtn := uikit.RenderDangerAction(p, "rl_stop", uikit.IconStop, i18n.T("t_rl_btn_stop"), func() {
							m.cancelActiveAsync(k.taskID)
						})
						stopBtn.Style(s.Radius(99))
					} else if k.status == reviewloop.StatusPaused {
						resumeBtn := uikit.RenderPrimaryAction(p, "rl_comp_resume", uikit.IconPlay, i18n.T("t_rl_btn_resume_wt"), func() {
							m.resumeTaskWorktreeAsync(k.taskID)
						})
						resumeBtn.Style(s.Radius(99))
					} else if k.status != reviewloop.StatusMerged {
						sendBtn := uikit.RenderPrimaryAction(p, "rl_send", uikit.IconArrowUp, i18n.T("t_rl_btn_send"), func() {
							m.sendComposerAsync(k.taskID, false)
						})
						sendBtn.Style(s.Radius(99))
					}
				})
			})
		})
	})
}

func rolePresentation(p uikit.Palette, role string) (label string, bg, fg s.Color) {
	switch role {
	case reviewloop.RoleUser:
		return i18n.T("t_rl_role_user"), p.AccentSoft, p.Accent
	case reviewloop.RoleCodex:
		return i18n.T("t_rl_role_codex"), p.PurpleSoft, p.Purple
	case reviewloop.RoleSystem:
		return i18n.T("t_rl_role_system"), p.SurfaceSub, p.TextSecondary
	default:
		return i18n.T("t_rl_role_agy"), p.CyanSoft, p.Cyan
	}
}

func findOptionByKind(options []agentrpc.InteractionOption, kind string) string {
	for _, opt := range options {
		if opt.Kind == kind {
			return opt.ID
		}
	}
	return ""
}

func firstSelectedOption(options []agentrpc.InteractionOption, sel map[string]bool) string {
	for _, opt := range options {
		if sel[opt.ID] {
			return opt.ID
		}
	}
	return ""
}

func isAnswerOptionSelected(ans agentrpc.InteractionAnswer, optID string, multiSelect bool) bool {
	if multiSelect {
		for _, id := range ans.OptionIDs {
			if id == optID {
				return true
			}
		}
	}
	return ans.OptionID == optID
}

func toggleStringSlice(items []string, target string) []string {
	out := make([]string, 0, len(items)+1)
	found := false
	for _, item := range items {
		if item == target {
			found = true
			continue
		}
		out = append(out, item)
	}
	if !found {
		out = append(out, target)
	}
	return out
}

func formatModelEffortChip(harness agentrpc.HarnessKind, prefix, model, effort string) string {
	m := strings.TrimSpace(model)
	e := strings.TrimSpace(effort)
	opts := agentrpc.DefaultModelOptions(harness)
	display := m
	if display == "" && len(opts) > 0 {
		display = firstNonEmptyStr(opts[0].Name, opts[0].ID)
		if e == "" && len(opts[0].Efforts) > 0 {
			e = defaultEffortForChoices(opts[0].Efforts)
		}
	} else if display != "" {
		for _, opt := range opts {
			if strings.EqualFold(opt.ID, display) {
				display = firstNonEmptyStr(opt.Name, opt.ID)
				break
			}
		}
	}
	if display == "" {
		return ""
	}
	if e != "" {
		return prefix + " · " + display + " (" + e + ")"
	}
	return prefix + " · " + display
}
