package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agentrpc"
	"agent_deck/internal/kit/i18n"
	reviewloop "agent_deck/internal/modules/review_loop"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type railEnvKey struct {
	rev       uint64
	envCount  int
	rtCount   int
	locale    string
}

type railListKey struct {
	rev        uint64
	selectedID string
	locale     string
}

// RenderRail renders the orchestration task inbox inside the left rail of Chat mode.
func (m *Module) RenderRail(p uikit.Palette) {
	ui.Column().Key("rl_rail_root").Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinWidth(0),
		s.MinHeight(0),
		s.Gap(7),
	).Children(func() {
		// Compact top action rows: + New Task, plus Context Packs & Terminal Hooks.
		ui.Column().Style(
			s.Width(s.Fill),
			s.Gap(5),
			s.NoShrink(true),
		).Children(func() {
			newBtn := uikit.RenderPrimaryAction(p, "rl_rail_new", uikit.IconPlus, i18n.T("t_rl_new_task"), func() {
				m.openCreateTaskModal()
			})
			newBtn.Style(s.Width(s.Fill), s.Justify(s.Center), s.MinHeight(27), s.Padding(3, 7))

			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Gap(5),
			).Children(func() {
				packBtn := uikit.RenderPillButton(p, "rl_rail_packs", uikit.IconPackage, i18n.T("t_rl_context_packs"), false, func() {
					m.openContextPacksModal()
				})
				packBtn.Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Center), s.MinHeight(25), s.Padding(3, 6))

				hooksBtn := uikit.RenderPillButton(p, "rl_rail_hooks", uikit.IconLink, i18n.T("t_rl_btn_hooks_settings"), false, func() {
					m.openHooksModal()
				})
				hooksBtn.Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Center), s.MinHeight(25), s.Padding(3, 6))
			})
		})

		// Multi-environment summary indicator (Windows + WSL distros).
		ui.DynamicOn(func() railEnvKey {
			m.railRev.Track()
			eng := m.eng()
			if eng == nil {
				return railEnvKey{locale: i18n.Active()}
			}
			return railEnvKey{
				rev:      eng.StructRevision(),
				envCount: len(eng.Environments()),
				rtCount:  len(eng.Runtimes()),
				locale:   i18n.Active(),
			}
		}, func(k railEnvKey) {
			eng := m.eng()
			if eng == nil {
				return
			}
			envs := eng.Environments()
			var tipParts []string
			for _, env := range envs {
				lbl := displayEnvLabel(env)
				agyMark := "-"
				if m.envHasRuntime(agentrpc.HarnessAGY, env.ID) {
					agyMark = "AGY"
				}
				codexMark := "-"
				if m.envHasRuntime(agentrpc.HarnessCodex, env.ID) {
					codexMark = "Codex"
				}
				tipParts = append(tipParts, fmt.Sprintf("%s [%s / %s]", lbl, agyMark, codexMark))
			}

			chip := ui.Row().Key("rl_rail_env_chip").Style(
				s.Width(s.Fill),
				s.MinHeight(24),
				s.Padding(3, 8),
				s.Radius(p.ChipRadius),
				s.Background(p.Card.Alpha(0.72)),
				s.BorderWidth(1),
				s.BorderColor(p.Border),
				s.Align(s.Center),
				s.Gap(5),
				s.NoShrink(true),
			)
			if len(tipParts) > 0 {
				chip.Tooltip(strings.Join(tipParts, "\n"))
			}
			chip.Children(func() {
				ui.Icon(uikit.IconEnv).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(i18n.Tf("t_rl_env_summary", i18n.Args{"count": k.envCount})).Style(
					s.FontSize(p.FS(10.5)),
					s.FontWeight(s.Weight(p.FW(500))),
					s.TextColor(p.TextSecondary),
					s.Grow(1),
					s.MinWidth(0),
					s.SingleLine(true),
				)
			})
		})

		// Scrollable priority-sorted task list.
		sv := ui.ScrollView().Key("rl_rail_scroll").Style(
			s.Width(s.Fill),
			s.Grow(1),
			s.MinHeight(0),
		)
		uikit.AttachResponsiveWheelScroll(sv, nil)
		sv.Children(func() {
			ui.DynamicOn(func() railListKey {
				m.railRev.Track()
				var rev uint64
				if eng := m.eng(); eng != nil {
					rev = eng.StructRevision()
				}
				return railListKey{
					rev:        rev,
					selectedID: m.selectedTaskID,
					locale:     i18n.Active(),
				}
			}, func(k railListKey) {
				tasks := m.cachedRailTasks()
				if len(tasks) == 0 {
					ui.Column().Style(
						s.Width(s.Fill),
						s.Padding(18, 8),
						s.Align(s.Center),
						s.Gap(4),
					).Children(func() {
						ui.Text(i18n.T("t_rl_no_tasks")).Style(
							s.FontSize(p.FS(11.5)),
							s.TextColor(p.TextMuted),
						)
					})
					return
				}

				ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, 0, 4, 0)).Children(func() {
					for _, t := range tasks {
						m.renderRailTaskRow(p, t, t.ID == k.selectedID)
					}
				})
			})
		})
	})
}

func (m *Module) renderRailTaskRow(p uikit.Palette, task reviewloop.Task, selected bool) {
	quiet := reviewloop.IsQuietWorking(task.Status)
	_, stFg := statusColors(p, task.Status)
	sev := m.taskSeverityCounts(task.ID)

	attrs := []s.Attr{
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(p.ControlRadius),
		s.Overflow(s.Clip),
		s.Align(s.Stretch),
		s.Cursor(s.CursorPointer),
		s.BorderWidth(1),
		uikit.ControlMotion,
	}
	if selected {
		attrs = append(attrs,
			s.Background(p.Card),
			s.BorderColor(p.AccentBorder.Alpha(0.55)),
		)
	} else {
		attrs = append(attrs,
			s.Background(s.Transparent),
			s.BorderColor(s.Transparent),
			s.Hover(s.Background(p.CardHover.Alpha(0.85)), s.BorderColor(p.Border)),
		)
	}
	if quiet && !selected {
		attrs = append(attrs, s.Opacity(0.74))
	}

	row := ui.Row().Key("rl_task_" + task.ID).Style(attrs...)
	row.OnClick(uikit.Action(func() {
		m.selectTask(task.ID)
	}))

	row.Children(func() {
		// Active left accent bar.
		barCol := s.Transparent
		if selected {
			barCol = p.Accent
		} else if reviewloop.NeedsAttention(task.Status) {
			barCol = stFg.Alpha(0.65)
		}
		ui.Box().Style(s.Width(3), s.Background(barCol), s.NoShrink(true))

		ui.Column().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(6, 7),
			s.Gap(3),
		).Children(func() {
			// Line 1: urgency dot + title + unread dot.
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(5)).Children(func() {
				if quiet {
					uikit.RenderLoadingDots("rl-q-"+task.ID, stFg, 3)
				} else {
					ui.Box().Style(
						uikit.SizeAttr(7, 7),
						s.Radius(99),
						s.Background(stFg),
						s.NoShrink(true),
					)
				}
				titleCol := p.Text
				if quiet && !selected {
					titleCol = p.TextSecondary
				}
				ui.Text(task.Title).Style(
					s.FontSize(p.FS(11.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(titleCol),
					s.Grow(1),
					s.MinWidth(0),
					s.SingleLine(true),
				)
				if task.UnreadAttention && !selected {
					ui.Box().Style(
						uikit.SizeAttr(6, 6),
						s.Radius(99),
						s.Background(p.Accent),
						s.NoShrink(true),
					)
				}
			})

			// Line 2: compact branch/worktree & DevEnv -> ReviewEnv mono subtitle.
			branchText := firstNonEmptyStr(task.Branch, task.PausedBranch)
			if branchText == "" {
				branchText = filepath.Base(strings.TrimRight(task.ProjectRoot, `/\`))
			}
			devLbl := firstNonEmptyStr(task.DevEnvLabel, task.DevEnvID)
			revLbl := firstNonEmptyStr(task.ReviewEnvLabel, task.ReviewEnvID)
			envLine := devLbl
			if revLbl != "" && revLbl != devLbl {
				envLine = devLbl + " -> " + revLbl
			}
			subLine := branchText
			if envLine != "" {
				subLine = branchText + " · " + envLine
			}
			ui.Text(subLine).Style(
				s.FontSize(p.FS(9.5)),
				s.Font(p.Mono()),
				s.FontWeight(s.Weight(p.MonoWeight())),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			).Direction(ui.LeftToRight)

			// Line 3: compact status tag + round badge + P0/P1/P2 finding count pills.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
				stBg, stText := statusColors(p, task.Status)
				uikit.RenderTinyTag(p, stBg, stText, statusLabel(task.Status))
				if task.CurrentRound > 0 {
					roundStr := i18n.Tf("t_rl_round_badge", i18n.Args{
						"round": task.CurrentRound,
						"max":   reviewloop.ClampMaxRounds(task.MaxRounds),
					})
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, roundStr)
				}
				if sev[0] > 0 {
					uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, fmt.Sprintf("P0:%d", sev[0]))
				}
				if sev[1] > 0 {
					uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, fmt.Sprintf("P1:%d", sev[1]))
				}
				if sev[2] > 0 {
					uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, fmt.Sprintf("P2:%d", sev[2]))
				}
			})
		})
	})
}
