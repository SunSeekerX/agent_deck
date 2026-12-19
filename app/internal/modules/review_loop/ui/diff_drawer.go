package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	gitops "agent_deck/internal/drivers/git"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	reviewloop "agent_deck/internal/modules/review_loop"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type drawerFindingsKey struct {
	taskID         string
	engRev         uint64
	selectedRound  int
	noteFormSerial uint64
	locale         string
}

type drawerDiffToolbarKey struct {
	taskID  string
	engRev  uint64
	fromRef string
	toRef   string
	file    string
	viewer  *editor.DiffState
	layout  editor.DiffLayout
	wrap    bool
	loading bool
	locale  string
}

type drawerDiffBodyKey struct {
	taskID       string
	fromRef      string
	toRef        string
	loading      bool
	errMsg       string
	fileLoading  bool
	fileErr      string
	fileCount    int
	selectedFile string
	viewer       *editor.DiffState
	layout       editor.DiffLayout
	wrap         bool
	locale       string
}

func (m *Module) renderRightDrawer(p uikit.Palette, taskID string) {
	tabSig := ui.NewSignal(m.drawerTab)
	firstSync := true
	ui.Watch(tabSig.Get, func(v, _ int) {
		if firstSync {
			firstSync = false
			return
		}
		if m.drawerTab != v {
			m.drawerTab = v
			m.diffRev.Bump()
			if v == 1 && m.diffNeedsReload(taskID) {
				m.loadTaskDiffAsync(taskID, false)
			}
		}
	})
	ui.Watch(func() int {
		m.diffRev.Track()
		return m.drawerTab
	}, func(v, _ int) {
		if tabSig.Peek() != v {
			tabSig.Set(v)
		}
	})

	ui.Column().Key("rl_right_drawer_"+taskID).Style(
		s.Width(p.FS(460)),
		s.Height(s.Fill),
		s.MinHeight(0),
		s.NoShrink(true),
		s.Background(p.SurfaceSub),
		s.BorderColor(p.Divider),
		s.BorderWidth(0, 0, 0, 1),
	).Children(func() {
		// Top segmented tab switcher (Findings | Code Diff) + Close button.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(8, 10),
			s.Gap(8),
			s.Align(s.Center),
			s.BorderColor(p.Divider),
			s.BorderWidth(0, 0, 1, 0),
			s.NoShrink(true),
		).Children(func() {
			seg := uikit.RenderSegmented(
				p,
				tabSig,
				i18n.T("t_rl_drawer_findings"),
				i18n.T("t_rl_drawer_diff"),
			)
			seg.Key("rl_drawer_tabs").Style(s.Grow(1), s.MinWidth(0))
			for i := 0; i < 2; i++ {
				seg.Choice(i).Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Center))
			}

			uikit.RenderIconButton(p, "rl_drawer_close", uikit.IconClose, i18n.T("t_rl_btn_close"), false, func() {
				m.drawerOpen = false
				uikit.BatchUI(func() {
					m.mainRev.Bump()
					m.diffRev.Bump()
				})
			})
		})

		// Drawer body: Tab 0 Findings | Tab 1 Code Diff.
		ui.Show(func() bool {
			m.diffRev.Track()
			return m.drawerTab == 0
		}, func() {
			m.renderFindingsTab(p, taskID)
		}, func() {
			m.renderDiffTab(p, taskID)
		})
	})
}

func (m *Module) renderFindingsTab(p uikit.Palette, taskID string) {
	ui.Column().Key("rl_findings_tab_"+taskID).Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.Background(p.Canvas),
	).Children(func() {
		ui.DynamicOn(func() drawerFindingsKey {
			m.diffRev.Track()
			m.mainRev.Track()
			var engRev uint64
			if eng := m.eng(); eng != nil {
				engRev = eng.StructRevision()
			}
			return drawerFindingsKey{
				taskID:         taskID,
				engRev:         engRev,
				selectedRound:  m.selectedRound,
				noteFormSerial: m.noteFormSerial,
				locale:         i18n.Active(),
			}
		}, func(k drawerFindingsKey) {
			snap, ok := m.selectedSnapshot(k.taskID)
			if !ok {
				return
			}

			activeRoundNo := k.selectedRound
			var activeRound *reviewloop.ReviewRound
			if len(snap.Rounds) > 0 {
				if activeRoundNo <= 0 {
					activeRoundNo = snap.Rounds[len(snap.Rounds)-1].RoundNo
				}
				for i := range snap.Rounds {
					if snap.Rounds[i].RoundNo == activeRoundNo {
						activeRound = &snap.Rounds[i]
						break
					}
				}
				if activeRound == nil {
					activeRound = &snap.Rounds[len(snap.Rounds)-1]
					activeRoundNo = activeRound.RoundNo
				}
			}

			// Count total selected findings (across all rounds) + unsent manual notes for sticky footer.
			selectedFindingsCount := 0
			for _, f := range snap.Findings {
				if f.Disposition == reviewloop.DispositionSelected {
					selectedFindingsCount++
				}
			}
			var unsentNotes []reviewloop.DiffNote
			for _, n := range snap.Notes {
				if n.SentAt.IsZero() {
					unsentNotes = append(unsentNotes, n)
				}
			}
			totalDispatch := selectedFindingsCount + len(unsentNotes)

			// Round selector chips + verdict summary banner.
			if len(snap.Rounds) > 0 {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(8, 10),
					s.Gap(6),
					s.Background(p.SurfaceSub.Alpha(0.60)),
					s.BorderColor(p.Divider),
					s.BorderWidth(0, 0, 1, 0),
					s.NoShrink(true),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
						for _, rd := range snap.Rounds {
							rno := rd.RoundNo
							lbl := fmt.Sprintf("R%d", rno)
							uikit.RenderToggleChip(p, fmt.Sprintf("rl_rd_%d", rno), lbl, rno == activeRoundNo, func() {
								m.selectedRound = rno
								m.diffRev.Bump()
							})
						}
						ui.Spacer()
						if activeRound != nil {
							vLbl, vBg, vFg := verdictBadge(p, activeRound.Verdict)
							uikit.RenderBadge(p, vBg, vFg, vLbl)
						}
					})
					if activeRound != nil && strings.TrimSpace(activeRound.Summary) != "" {
						ui.Text(activeRound.Summary).Selectable().Style(
							s.FontSize(p.FS(11.5)),
							s.TextColor(p.TextSecondary),
						)
					}
				})
			}

			// Scrollable findings + human diff notes list.
			sv := ui.ScrollView().Key("rl_findings_scroll_" + k.taskID).Style(
				s.Width(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
			)
			uikit.AttachResponsiveWheelScroll(sv, nil)
			sv.Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(8)).Children(func() {
					// Filter findings for activeRoundNo (or all if no rounds recorded yet) grouped by P0 -> P1 -> P2.
					var roundFindings []reviewloop.Finding
					for _, f := range snap.Findings {
						if activeRoundNo == 0 || f.RoundNo == activeRoundNo {
							roundFindings = append(roundFindings, f)
						}
					}

					if len(roundFindings) == 0 {
						ui.Column().Style(
							s.Width(s.Fill),
							s.Padding(16, 8),
							s.Align(s.Center),
						).Children(func() {
							ui.Text(i18n.T("t_rl_findings_empty")).Style(
								s.FontSize(p.FS(11.5)),
								s.TextColor(p.TextMuted),
							)
						})
					} else {
						for _, sev := range []string{reviewloop.SeverityP0, reviewloop.SeverityP1, reviewloop.SeverityP2} {
							for _, f := range roundFindings {
								if normalizeFindingSev(f.Severity) != sev {
									continue
								}
								m.renderFindingCard(p, snap.Task, f)
							}
						}
					}

					// Human Diff Notes section.
					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider), s.Margin(4, 0))
					ui.Text(i18n.Tf("t_rl_human_notes_title", i18n.Args{"count": len(unsentNotes)})).Style(
						s.FontSize(p.FS(11.5)),
						s.FontWeight(s.Weight(p.FW(600))),
						s.TextColor(p.Text),
					)

					for _, note := range unsentNotes {
						curNote := note
						ui.Row().Key("rl_note_"+curNote.ID).Selectable().Style(
							s.Width(s.Fill),
							s.Padding(7, 9),
							s.Radius(7),
							s.Background(p.Card),
							s.BorderWidth(1),
							s.BorderColor(p.Border),
							s.Align(s.Center),
							s.Gap(6),
						).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text(formatFindingLocation(curNote.File, curNote.LineStart, curNote.LineEnd)).Style(
									s.FontSize(p.FS(10.5)),
									s.Font(p.Mono()),
									s.FontWeight(s.Weight(p.MonoFW(600))),
									s.TextColor(p.Accent),
									s.SingleLine(true),
								).Direction(ui.LeftToRight)
								ui.Text(curNote.Body).Style(
									s.FontSize(p.FS(11.5)),
									s.TextColor(p.Text),
								)
							})
							uikit.RenderPillButton(p, "rl_del_note_"+curNote.ID, nil, i18n.T("t_rl_btn_delete_task"), false, func() {
								m.deleteDiffNote(k.taskID, curNote.ID)
							})
						})
					}

					// Inline add human diff note form.
					ui.Column().Key(fmt.Sprintf("rl_note_form_%d", k.noteFormSerial)).Style(
						s.Width(s.Fill),
						s.Padding(8, 10),
						s.Gap(6),
						s.Radius(8),
						s.Background(p.Card),
						s.BorderWidth(1),
						s.BorderColor(p.Border),
					).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
								uikit.RenderStyledInput(
									p,
									fmt.Sprintf("rl_nf_file_%d", k.noteFormSerial),
									&m.noteFile,
									i18n.T("t_rl_note_file_ph"),
									i18n.T("t_rl_note_file_ph"),
									false,
								)
							})
							ui.Box().Style(s.Width(p.FS(72)), s.NoShrink(true)).Children(func() {
								uikit.RenderStyledInput(
									p,
									fmt.Sprintf("rl_nf_line_%d", k.noteFormSerial),
									&m.noteLine,
									i18n.T("t_rl_note_line_ph"),
									i18n.T("t_rl_note_line_ph"),
									false,
								)
							})
						})
						uikit.RenderStyledInput(
							p,
							fmt.Sprintf("rl_nf_body_%d", k.noteFormSerial),
							&m.noteBody,
							i18n.T("t_rl_note_body_ph"),
							i18n.T("t_rl_note_body_ph"),
							false,
						)
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "rl_add_note_btn", uikit.IconPlus, i18n.T("t_rl_btn_add_note"), false, func() {
								m.addDiffNote(k.taskID)
							})
						})
					})
				})
			})

			// Sticky bottom action bar: Send Selected ({count}) Fixes to AGY.
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(8, 10),
				s.Background(p.Card),
				s.BorderColor(p.Divider),
				s.BorderWidth(1, 0, 0, 0),
				s.NoShrink(true),
			).Children(func() {
				label := i18n.Tf("t_rl_btn_send_fixes", i18n.Args{"count": totalDispatch})
				canSendFixes := totalDispatch > 0 &&
					snap.Task.Status != reviewloop.StatusMerged &&
					snap.Task.Status != reviewloop.StatusPaused &&
					snap.Task.Status != reviewloop.StatusReviewing
				if canSendFixes {
					btn := uikit.RenderPrimaryAction(p, "rl_send_fixes_btn", uikit.IconArrowUp, label, func() {
						m.sendSelectedFixesAsync(k.taskID)
					})
					btn.Style(s.Width(s.Fill), s.Justify(s.Center))
				} else {
					btn := uikit.RenderPillButton(p, "rl_send_fixes_disabled", uikit.IconArrowUp, label, false)
					btn.Style(s.Width(s.Fill), s.Justify(s.Center), s.Opacity(0.55))
				}
			})
		})
	})
}

func (m *Module) renderFindingCard(p uikit.Palette, task reviewloop.Task, f reviewloop.Finding) {
	sevBg, sevFg := severityColors(p, f.Severity)
	isSelected := f.Disposition == reviewloop.DispositionSelected
	isIgnored := f.Disposition == reviewloop.DispositionIgnored
	isMuted := isIgnored || f.Disposition == reviewloop.DispositionVerified

	attrs := []s.Attr{
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(8),
		s.Overflow(s.Clip),
		s.Align(s.Stretch),
		s.Background(p.Card),
		s.BorderWidth(1),
	}
	if isSelected {
		attrs = append(attrs, s.BorderColor(p.AccentBorder))
	} else {
		attrs = append(attrs, s.BorderColor(p.Border))
	}
	if isMuted {
		attrs = append(attrs, s.Opacity(0.62))
	}

	ui.Row().Key("rl_finding_"+f.ID).Selectable().Style(attrs...).Children(func() {
		ui.Box().Style(s.Width(3), s.Background(sevFg), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(8, 10), s.Gap(5)).Children(func() {
			// Header: Severity + Code + clickable file:line.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5), s.Wrap(true)).Children(func() {
				uikit.RenderTinyTag(p, sevBg, sevFg, normalizeFindingSev(f.Severity))
				if f.Code != "" {
					uikit.RenderTinyTag(p, p.SurfaceSub, p.TextSecondary, f.Code)
				}
				if loc := formatFindingLocation(f.File, f.LineStart, f.LineEnd); loc != "" {
					locBtn := ui.ButtonBase().Key("rl_floc_"+f.ID).Label(loc).Style(
						s.Padding(1, 5),
						s.Radius(4),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(p.AccentSoft)),
					).Direction(ui.LeftToRight)
					locBtn.Children(func() {
						ui.Text(loc).Style(
							s.FontSize(p.FS(10.5)),
							s.Font(p.Mono()),
							s.FontWeight(s.Weight(p.MonoFW(600))),
							s.TextColor(p.Accent),
							s.SingleLine(true),
						)
					})
					locBtn.OnClick(uikit.Action(func() {
						m.noteFile = f.File
						if f.LineStart > 0 {
							m.noteLine = fmt.Sprintf("%d", f.LineStart)
						}
						m.noteFormSerial++
						m.jumpToTaskFile(task, f.File, f.LineStart)
						m.diffRev.Bump()
					}))
				}
			})

			if f.Title != "" {
				ui.Text(f.Title).Style(
					s.FontSize(p.FS(12)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Text),
				)
			}
			if f.TriggerPath != "" {
				ui.Text(f.TriggerPath).Style(
					s.FontSize(p.FS(11)),
					s.TextColor(p.TextSecondary),
				)
			}
			if f.Evidence != "" {
				ui.Box().Style(
					s.Width(s.Fill),
					s.Padding(5, 8),
					s.Radius(6),
					s.Background(p.CodeBg),
				).Children(func() {
					ui.Text(f.Evidence).Style(
						s.FontSize(p.FS(10.5)),
						s.Font(p.Mono()),
						s.FontWeight(s.Weight(p.MonoWeight())),
						s.TextColor(p.TextSecondary),
					)
				})
			}
			if f.SuggestedFix != "" {
				ui.Box().Style(
					s.Width(s.Fill),
					s.Padding(5, 8),
					s.Radius(6),
					s.Background(p.AccentSoft.Alpha(0.35)),
				).Children(func() {
					ui.Text(f.SuggestedFix).Style(
						s.FontSize(p.FS(11)),
						s.TextColor(p.Text),
					)
				})
			}

			// Action buttons row: Select/Selected & Ignore.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Padding(2, 0, 0, 0)).Children(func() {
				selLbl := i18n.T("t_rl_btn_select")
				if isSelected {
					selLbl = i18n.T("t_rl_btn_selected")
				}
				uikit.RenderPillButton(p, "rl_sel_"+f.ID, uikit.IconCheck, selLbl, isSelected, func() {
					m.toggleFindingSelection(task.ID, f.ID)
				})
				uikit.RenderPillButton(p, "rl_ign_"+f.ID, uikit.IconClose, i18n.T("t_rl_btn_ignore"), isIgnored, func() {
					m.ignoreFinding(task.ID, f.ID)
				})
			})
		})
	})
}

func (m *Module) renderDiffTab(p uikit.Palette, taskID string) {
	ui.Column().Key("rl_diff_tab_"+taskID).Style(
		s.Width(s.Fill),
		s.Grow(1),
		s.MinHeight(0),
		s.Background(p.Canvas),
	).Children(func() {
		// Checkpoint Diff Scope Selector + compact diff toolbar.
		ui.DynamicOn(func() drawerDiffToolbarKey {
			m.diffRev.Track()
			m.mainRev.Track()
			var engRev uint64
			if eng := m.eng(); eng != nil {
				engRev = eng.StructRevision()
			}
			return drawerDiffToolbarKey{
				taskID:  taskID,
				engRev:  engRev,
				fromRef: m.diffFromRef,
				toRef:   m.diffToRef,
				file:    m.diffSelectedFile,
				viewer:  m.diffViewer,
				layout:  m.diffLayout,
				wrap:    m.diffSoftWrap,
				loading: m.diffLoading,
				locale:  i18n.Active(),
			}
		}, func(k drawerDiffToolbarKey) {
			var (
				task        reviewloop.Task
				hasTask     bool
				checkpoints []string
			)
			if snap, ok := m.selectedSnapshot(k.taskID); ok {
				task = snap.Task
				hasTask = true
				checkpoints = taskCheckpointsFromSnapshot(snap)
			}

			ui.Column().Unselectable().Style(
				s.Width(s.Fill),
				s.Background(p.SurfaceSub.Alpha(0.60)),
				s.BorderColor(p.Divider),
				s.BorderWidth(0, 0, 1, 0),
				s.NoShrink(true),
			).Children(func() {
				// Row 1: Checkpoint Diff Scope Selector + Rollback Snapshot button.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(6, 10, 4, 10),
					s.Gap(5),
					s.Wrap(true),
					s.Align(s.Center),
				).Children(func() {
					isBase := k.fromRef == "" && k.toRef == ""
					uikit.RenderToggleChip(p, "rl_scope_base", i18n.T("t_rl_diff_scope_base"), isBase, func() {
						m.setDiffScope(k.taskID, "", "")
					})

					if hasTask && len(checkpoints) > 0 {
						baseRef := firstNonEmptyStr(task.BaseSHA, task.BaseRef, "HEAD")
						for i, cpRef := range checkpoints {
							curRef := cpRef
							curTag := shortCheckpointLabel(curRef)
							activeSingle := k.fromRef == baseRef && k.toRef == curRef
							uikit.RenderToggleChip(p, fmt.Sprintf("rl_scope_cp_%d", i), curTag, activeSingle, func() {
								m.setDiffScope(k.taskID, baseRef, curRef)
							})
							if i > 0 {
								prevRef := checkpoints[i-1]
								prevTag := shortCheckpointLabel(prevRef)
								activePair := k.fromRef == prevRef && k.toRef == curRef
								pairLbl := i18n.Tf("t_rl_diff_scope_ckpt", i18n.Args{
									"from": prevTag,
									"to":   curTag,
								})
								uikit.RenderToggleChip(p, fmt.Sprintf("rl_scope_pair_%d", i), pairLbl, activePair, func() {
									m.setDiffScope(k.taskID, prevRef, curRef)
								})
							}
						}
					}

					if hasTask &&
						task.UseWorktree &&
						task.WorktreePath != "" &&
						task.Status != reviewloop.StatusMerged &&
						task.Status != reviewloop.StatusPaused &&
						strings.HasPrefix(k.toRef, "refs/agent_deck/checkpoints/") {
						ui.Spacer()
						uikit.RenderDangerAction(p, "rl_diff_rollback", uikit.IconHistory, i18n.T("t_rl_btn_rollback_ckpt"), func() {
							m.rollbackCheckpointConfirm(task, k.toRef)
						})
					}
				})

				// Row 2: Diff viewer controls + Note This File action.
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(4, 10, 6, 10),
					s.Gap(5),
					s.Wrap(true),
					s.Align(s.Center),
				).Children(func() {
					uikit.RenderPillButton(p, "rl_diff_refresh", uikit.IconRefresh, i18n.T("t_rl_btn_refresh_diff"), false, func() {
						m.loadTaskDiffAsync(k.taskID, true)
					})

					if k.file != "" {
						uikit.RenderPillButton(p, "rl_diff_note_file", uikit.IconEdit, i18n.T("t_rl_btn_note_this_file"), false, func() {
							m.noteFile = k.file
							m.noteLine = ""
							m.noteFormSerial++
							m.drawerTab = 0
							m.diffRev.Bump()
						})
					}

					uikit.RenderToggleChip(p, "rl_diff_split", i18n.T("t_git_review_layout_split"), k.layout == editor.DiffSplit, func() {
						m.diffLayout = editor.DiffSplit
						if m.diffViewer != nil {
							m.diffViewer.Layout = editor.DiffSplit
						}
						m.diffRev.Bump()
					})
					uikit.RenderToggleChip(p, "rl_diff_unified", i18n.T("t_git_review_layout_unified"), k.layout == editor.DiffUnified, func() {
						m.diffLayout = editor.DiffUnified
						if m.diffViewer != nil {
							m.diffViewer.Layout = editor.DiffUnified
						}
						m.diffRev.Bump()
					})
					uikit.RenderToggleChip(p, "rl_diff_wrap", i18n.T("t_git_review_soft_wrap"), k.wrap, func() {
						m.diffSoftWrap = !m.diffSoftWrap
						if m.diffViewer != nil {
							m.diffViewer.Wrap = m.diffSoftWrap
						}
						m.diffRev.Bump()
					})

					if k.viewer != nil {
						uikit.RenderDiffHunkNav(k.viewer, p, "rl-diff")
					}
				})
			})
		})

		// File selector chips + native DiffView body.
		ui.DynamicOn(func() drawerDiffBodyKey {
			m.diffRev.Track()
			return drawerDiffBodyKey{
				taskID:       taskID,
				fromRef:      m.diffFromRef,
				toRef:        m.diffToRef,
				loading:      m.diffLoading,
				errMsg:       m.diffErr,
				fileLoading:  m.diffFileLoading,
				fileErr:      m.diffFileErr,
				fileCount:    len(m.diffSummary.Files),
				selectedFile: m.diffSelectedFile,
				viewer:       m.diffViewer,
				layout:       m.diffLayout,
				wrap:         m.diffSoftWrap,
				locale:       i18n.Active(),
			}
		}, func(k drawerDiffBodyKey) {
			if k.loading {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
					uikit.RenderLoadingDots("rl-diff-loading", p.Accent, 4)
				})
				return
			}
			if k.errMsg != "" {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(6)).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(20, 20), s.TextColor(p.Danger))
					ui.Text(k.errMsg).Selectable().Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
				})
				return
			}
			if k.fileCount == 0 && strings.TrimSpace(m.diffSummary.Patch) == "" {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(6)).Children(func() {
					ui.Icon(uikit.IconDiff).Style(uikit.SizeAttr(22, 22), s.TextColor(p.TextMuted))
					ui.Text(i18n.T("t_rl_diff_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
				})
				return
			}

			// Compact file selector chips strip.
			if k.fileCount > 0 {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(6, 10),
					s.Gap(5),
					s.Wrap(true),
					s.Background(p.SurfaceSub.Alpha(0.35)),
					s.BorderColor(p.Divider),
					s.BorderWidth(0, 0, 1, 0),
					s.NoShrink(true),
				).Children(func() {
					for _, f := range m.diffSummary.Files {
						curFile := f
						active := curFile.Path == k.selectedFile
						stCol := diffFileStatusColor(p, curFile.Status)
						attrs := []s.Attr{
							s.MinHeight(24),
							s.Padding(2, 7),
							s.Radius(p.ChipRadius),
							s.Align(s.Center),
							s.Gap(4),
							s.Cursor(s.CursorPointer),
							s.BorderWidth(1),
							uikit.ControlMotion,
						}
						if active {
							attrs = append(attrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
						} else {
							attrs = append(attrs,
								s.Background(p.Card.Alpha(0.80)),
								s.BorderColor(p.Border),
								s.Hover(s.Background(p.CardHover)),
							)
						}
						btn := ui.ButtonBase().Key("rl_df_"+curFile.Path).Label(curFile.Path).Tooltip(curFile.Path).Style(attrs...).Direction(ui.LeftToRight)
						btn.Children(func() {
							ui.Text(curFile.Status).Style(
								s.FontSize(p.FS(10)),
								s.Font(p.Mono()),
								s.FontWeight(s.Weight(p.MonoFW(700))),
								s.TextColor(stCol),
								s.SingleLine(true),
							)
							ui.Text(filepath.Base(curFile.Path)).Style(
								s.FontSize(p.FS(10.5)),
								s.Font(p.Mono()),
								s.FontWeight(s.Weight(p.MonoWeight())),
								s.TextColor(p.Text),
								s.SingleLine(true),
							)
							if curFile.Additions > 0 {
								ui.Textf("+%d", curFile.Additions).Style(
									s.FontSize(p.FS(9.5)),
									s.FontFeatures("tnum"),
									s.TextColor(p.Success),
									s.SingleLine(true),
								)
							}
							if curFile.Deletions > 0 {
								ui.Textf("-%d", curFile.Deletions).Style(
									s.FontSize(p.FS(9.5)),
									s.FontFeatures("tnum"),
									s.TextColor(p.Danger),
									s.SingleLine(true),
								)
							}
						})
						btn.OnClick(uikit.Action(func() {
							m.selectDiffFileAsync(k.taskID, curFile.Path)
						}))
					}
				})
			}

			// Diff viewer body.
			if k.fileLoading {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
					uikit.RenderLoadingDots("rl-dfile-loading", p.Accent, 4)
				})
				return
			}
			if k.fileErr != "" {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(6)).Children(func() {
					ui.Text(k.fileErr).Selectable().Style(s.FontSize(p.FS(11.5)), s.TextColor(p.Danger))
				})
				return
			}
			if k.viewer == nil {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(16)).Children(func() {
					ui.Text(i18n.T("t_rl_diff_empty")).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
				})
				return
			}

			k.viewer.Layout = k.layout
			k.viewer.Wrap = k.wrap
			uikit.RenderDiffWithMinimap(k.viewer, p, uikit.DiffMinimapOptions{
				Key:        "rl-diff-view-" + k.selectedFile,
				FontOffset: -0.5,
			})
		})
	})
}

func (m *Module) setDiffScope(taskID, fromRef, toRef string) {
	if m.diffFromRef == fromRef && m.diffToRef == toRef && !m.diffNeedsReload(taskID) {
		return
	}
	m.diffFromRef = fromRef
	m.diffToRef = toRef
	m.diffLoaded = false
	m.diffLoadedStructRev = 0
	m.diffViewer = nil
	m.diffRev.Bump()
	m.loadTaskDiffAsync(taskID, true)
}

func (m *Module) loadTaskDiffAsync(taskID string, force bool) {
	if taskID == "" {
		return
	}
	if !force && !m.diffNeedsReload(taskID) {
		return
	}
	eng := m.eng()
	if eng == nil {
		return
	}
	fromRef := m.diffFromRef
	toRef := m.diffToRef
	reqStructRev := eng.StructRevision()
	m.diffLoading = true
	m.diffErr = ""
	m.diffTaskID = taskID
	m.diffRev.Bump()

	type diffLoadRes struct {
		summary gitops.BaseDiffSummary
		err     error
	}
	uistore.RunLatest(
		&m.diffRunner,
		m.ctx,
		m.updateUI,
		func(ctx context.Context) diffLoadRes {
			runCtx, cancel := context.WithTimeout(ctx, gitops.DefaultCommandTimeout)
			defer cancel()
			sum, err := eng.LoadTaskDiff(runCtx, taskID, fromRef, toRef)
			return diffLoadRes{summary: sum, err: err}
		},
		func(res diffLoadRes) {
			if m.selectedTaskID != taskID || m.diffFromRef != fromRef || m.diffToRef != toRef {
				return
			}
			m.diffLoading = false
			if res.err != nil {
				m.diffErr = res.err.Error()
				m.diffLoaded = false
				m.diffLoadedStructRev = 0
				m.diffViewer = nil
				m.diffRev.Bump()
				return
			}
			m.diffErr = ""
			m.diffSummary = res.summary
			m.diffLoaded = true
			m.diffLoadedStructRev = reqStructRev
			if curEng := m.eng(); curEng != nil && curEng.StructRevision() != reqStructRev {
				m.diffLoaded = false
				if m.drawerOpen && m.drawerTab == 1 {
					m.loadTaskDiffAsync(taskID, true)
					return
				}
			}
			if len(res.summary.Files) == 0 {
				m.diffSelectedFile = ""
				m.diffViewer = nil
				m.diffRev.Bump()
				return
			}
			nextFile := m.diffSelectedFile
			found := false
			for _, f := range res.summary.Files {
				if f.Path == nextFile {
					found = true
					break
				}
			}
			if !found {
				nextFile = res.summary.Files[0].Path
			}
			m.diffRev.Bump()
			m.selectDiffFileAsync(taskID, nextFile)
		},
	)
}

func (m *Module) selectDiffFileAsync(taskID, relPath string) {
	if taskID == "" || relPath == "" {
		return
	}
	snap, ok := m.selectedSnapshot(taskID)
	if !ok {
		return
	}
	task := snap.Task
	workDir := task.WorkDir()
	fullPatch := m.diffSummary.Patch
	summaryBaseSHA := m.diffSummary.BaseSHA
	fromRef := strings.TrimSpace(m.diffFromRef)
	toRef := strings.TrimSpace(m.diffToRef)
	scopeFrom := m.diffFromRef
	scopeTo := m.diffToRef

	m.diffSelectedFile = relPath
	m.diffFileLoading = true
	m.diffFileErr = ""
	m.diffRev.Bump()

	type fileDiffRes struct {
		oldText string
		newText string
		err     error
	}
	uistore.RunLatest(
		&m.fileDiffRunner,
		m.ctx,
		m.updateUI,
		func(ctx context.Context) fileDiffRes {
			runCtx, cancel := context.WithTimeout(ctx, gitops.DefaultCommandTimeout)
			defer cancel()

			var (
				oldTxt string
				newTxt string
				oldErr error
				newErr error
			)
			switch {
			case fromRef != "" && toRef != "":
				// Checkpoint pair (or explicit ref pair): read BOTH sides via git show.
				oldTxt, _, oldErr = gitops.ReadFileAtRef(runCtx, workDir, fromRef, relPath)
				newTxt, _, newErr = gitops.ReadFileAtRef(runCtx, workDir, toRef, relPath)
			case toRef != "":
				// Single checkpoint vs base: read old from base ref/SHA and new from checkpoint ref.
				baseRefOrSHA := resolveBaseDiffRef(runCtx, task, summaryBaseSHA)
				oldTxt, _, oldErr = gitops.ReadFileAtRef(runCtx, workDir, baseRefOrSHA, relPath)
				newTxt, _, newErr = gitops.ReadFileAtRef(runCtx, workDir, toRef, relPath)
			default:
				// Base -> Current working tree: read old via git show and new from disk with symlink guard.
				baseRefOrSHA := resolveBaseDiffRef(runCtx, task, summaryBaseSHA)
				oldTxt, _, oldErr = gitops.ReadFileAtRef(runCtx, workDir, baseRefOrSHA, relPath)
				newTxt, newErr = readWorkingTreeFileForDiff(workDir, relPath)
			}

			if oldErr == nil && newErr == nil {
				return fileDiffRes{
					oldText: normalizeDiffViewerText(oldTxt),
					newText: normalizeDiffViewerText(newTxt),
				}
			}
			// Only fall back to patch extraction if ReadFileAtRef or working-tree read failed.
			if pOld, pNew, ok := extractFileFromUnifiedPatch(fullPatch, relPath); ok {
				return fileDiffRes{oldText: pOld, newText: pNew}
			}
			if oldErr != nil {
				return fileDiffRes{err: oldErr}
			}
			return fileDiffRes{err: newErr}
		},
		func(res fileDiffRes) {
			if m.selectedTaskID != taskID || m.diffSelectedFile != relPath || m.diffFromRef != scopeFrom || m.diffToRef != scopeTo {
				return
			}
			m.diffFileLoading = false
			if res.err != nil {
				m.diffFileErr = res.err.Error()
				m.diffViewer = nil
				m.diffRev.Bump()
				return
			}
			m.diffFileErr = ""
			oldBuf := editor.NewBuffer(res.oldText)
			newBuf := editor.NewBuffer(res.newText)
			lang := editor.LanguageForText(filepath.Base(relPath), firstNonEmptyStr(res.newText, res.oldText))
			if lang != nil {
				oldBuf.SetLanguage(lang)
				newBuf.SetLanguage(lang)
			}
			m.diffViewer = &editor.DiffState{
				Old:      oldBuf,
				New:      newBuf,
				Layout:   m.diffLayout,
				Editable: false,
				Wrap:     m.diffSoftWrap,
			}
			m.diffRev.Bump()
		},
	)
}

func resolveBaseDiffRef(ctx context.Context, task reviewloop.Task, summaryBaseSHA string) string {
	if !task.UseWorktree && strings.TrimSpace(task.BaseSHA) != "" {
		return strings.TrimSpace(task.BaseSHA)
	}
	if sha, err := gitops.MergeBase(ctx, task.WorkDir(), task.BaseRef); err == nil && strings.TrimSpace(sha) != "" {
		return strings.TrimSpace(sha)
	}
	return firstNonEmptyStr(summaryBaseSHA, task.BaseSHA, task.BaseRef, "HEAD")
}

func readWorkingTreeFileForDiff(workDir, relPath string) (string, error) {
	cleanRel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/"), "./")
	if cleanRel == "" || strings.HasPrefix(cleanRel, "/") || (len(cleanRel) >= 2 && cleanRel[1] == ':') {
		return "", fmt.Errorf("invalid relative path: %q", relPath)
	}
	for _, seg := range strings.Split(cleanRel, "/") {
		if seg == ".." {
			return "", fmt.Errorf("invalid relative path: %q", relPath)
		}
	}
	absPath := filepath.Join(workDir, filepath.FromSlash(cleanRel))
	info, err := os.Lstat(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// Symlink guard: never follow symlinks to read external targets.
		target, lerr := os.Readlink(absPath)
		if lerr != nil {
			return "", lerr
		}
		return target, nil
	}
	if !info.Mode().IsRegular() {
		return "", nil
	}
	const maxViewerFileBytes = 2 << 20
	if info.Size() > maxViewerFileBytes {
		return "", fmt.Errorf("file too large for diff preview (%d bytes)", info.Size())
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return "", err
	}
	return normalizeDiffViewerText(string(raw)), nil
}

func normalizeDiffViewerText(raw string) string {
	sampleLen := min(len(raw), 8192)
	if strings.IndexByte(raw[:sampleLen], 0) >= 0 {
		return ""
	}
	return strings.ReplaceAll(raw, "\r\n", "\n")
}

func taskCheckpointsFromSnapshot(snap reviewloop.TaskSnapshot) []string {
	const ckptPrefix = "refs/agent_deck/checkpoints/"
	seen := make(map[string]struct{})
	var refs []string
	addRef := func(ref string) {
		r := strings.TrimSpace(ref)
		if r == "" {
			return
		}
		if _, dup := seen[r]; dup {
			return
		}
		seen[r] = struct{}{}
		refs = append(refs, r)
	}
	for _, rd := range snap.Rounds {
		if strings.HasPrefix(strings.TrimSpace(rd.BeforeRef), ckptPrefix) {
			addRef(rd.BeforeRef)
		}
		if strings.TrimSpace(rd.AfterRef) != "" {
			addRef(rd.AfterRef)
		}
	}
	for _, tr := range snap.Turns {
		if tr.Kind == reviewloop.TurnKindCheckpoint && strings.HasPrefix(strings.TrimSpace(tr.Title), ckptPrefix) {
			addRef(tr.Title)
		}
	}
	if strings.TrimSpace(snap.Task.LastCheckpointRef) != "" {
		addRef(snap.Task.LastCheckpointRef)
	}
	return refs
}

func normalizeFindingSev(sev string) string {
	switch strings.ToUpper(strings.TrimSpace(sev)) {
	case reviewloop.SeverityP0:
		return reviewloop.SeverityP0
	case reviewloop.SeverityP1:
		return reviewloop.SeverityP1
	default:
		return reviewloop.SeverityP2
	}
}

func diffFileStatusColor(p uikit.Palette, st string) s.Color {
	switch st {
	case "A", "?":
		return p.Success
	case "D":
		return p.Danger
	case "R":
		return p.Purple
	default:
		return p.Warning
	}
}

// extractFileFromUnifiedPatch reconstructs old and new text sides for relPath from a multi-file git unified patch.
func extractFileFromUnifiedPatch(patch, relPath string) (oldText, newText string, ok bool) {
	if strings.TrimSpace(patch) == "" || strings.TrimSpace(relPath) == "" {
		return "", "", false
	}
	want := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), `\`, "/"), "./")
	normalized := strings.ReplaceAll(patch, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	inSection := false
	inHunk := false
	var oldLines, newLines []string

	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			if inSection {
				break
			}
			if matchesDiffHeader(line, want) {
				inSection = true
				inHunk = false
			}
			continue
		}
		if !inSection {
			continue
		}
		if strings.HasPrefix(line, "@@ ") {
			inHunk = true
			continue
		}
		if !inHunk {
			if strings.HasPrefix(line, "Binary files ") {
				return line, line, true
			}
			continue
		}
		if strings.HasPrefix(line, `\ No newline`) {
			continue
		}
		if len(line) == 0 {
			oldLines = append(oldLines, "")
			newLines = append(newLines, "")
			continue
		}
		switch line[0] {
		case ' ':
			oldLines = append(oldLines, line[1:])
			newLines = append(newLines, line[1:])
		case '-':
			oldLines = append(oldLines, line[1:])
		case '+':
			newLines = append(newLines, line[1:])
		}
	}

	if !inSection {
		return "", "", false
	}
	return strings.Join(oldLines, "\n"), strings.Join(newLines, "\n"), true
}

func matchesDiffHeader(header, wantPath string) bool {
	rest := strings.TrimPrefix(header, "diff --git ")
	return strings.HasSuffix(rest, " b/"+wantPath) ||
		strings.Contains(rest, "a/"+wantPath+" b/") ||
		strings.HasSuffix(rest, ` "b/`+wantPath+`"`)
}
