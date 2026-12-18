package ui

import (
	"fmt"
	"path/filepath"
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

type liveThinkKey struct {
	thinkLen      int
	streaming     bool
	expandDefault bool
}

type committedTurnKey struct {
	phase         assistant.Phase
	resultLen     int
	thinkingLen   int
	stepsSig      string
	steeredCount  int
	partial       bool
	errCode       string
	isLast        bool
	calendarOpen  bool
	expandDefault bool
	privacyMask   bool
}

func (m *Module) turnView(p uikit.Palette, initTurn assistant.Turn) {
	turnID := initTurn.Reply.ID
	mdOpts := m.markdownOptions(p)

	ui.Column().Key("as_turn_wrap_"+turnID).Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Align(s.Center),
	).Children(func() {
		ui.Column().Key("as_turn_"+turnID).Style(
			s.Width(s.Fill),
			s.MaxWidth(p.FS(820)),
			s.MinWidth(0),
			s.Gap(10),
			s.Padding(6, 0),
		).Children(func() {
			// 1. User prompt block (full-width left-aligned document strip with 3px accent bar).
			m.renderUserPromptBlock(p, initTurn)

			// 2. Assistant turn: ONLY the currently streaming turn subscribes to m.liveRev!
			ui.DynamicOn(func() bool {
				m.chatRev.Track()
				cur, ok := m.findTurn(turnID)
				if !ok {
					return false
				}
				return cur.Reply.Phase.Busy() || m.isLiveTurn(turnID)
			}, func(isLive bool) {
				if isLive {
					m.renderLiveAssistantTurn(p, turnID, initTurn, mdOpts)
				} else {
					m.renderCommittedAssistantTurn(p, turnID, initTurn, mdOpts)
				}
			})
		})
	})
}

func (m *Module) renderUserPromptBlock(p uikit.Palette, t assistant.Turn) {
	turnID := t.Reply.ID
	ui.Row().Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Radius(8),
		s.Overflow(s.Clip),
		s.Align(s.Stretch),
		s.Background(p.AccentSoft.Alpha(0.50)),
		s.BorderWidth(1),
		s.BorderColor(p.AccentBorder.Alpha(0.28)),
	).Children(func() {
		// Crisp 3px full-height left accent bar.
		ui.Box().Style(s.Width(3), s.Background(p.Accent), s.NoShrink(true))

		ui.Column().Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(9, 13),
			s.Gap(6),
		).Children(func() {
			// Top micro-row: "Me" label + timestamp + attached file chips + right-side Edit & Resend button.
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
				ui.Text(tr("chat_me")).Style(
					s.FontSize(p.FS(11.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Accent),
					s.SingleLine(true),
					s.NoShrink(true),
				)
				if !t.Reply.Started.IsZero() {
					ui.Text(uikit.FormatShortTime(t.Reply.Started.UnixMilli(), time.Local)).Style(
						s.FontSize(p.FS(10.5)),
						s.FontFeatures("tnum"),
						s.TextColor(p.TextMuted),
						s.SingleLine(true),
						s.NoShrink(true),
					)
				}
				if t.Request.SkillSlug != "" {
					uikit.RenderTinyTag(p, p.PurpleSoft, p.Purple, "/"+t.Request.SkillSlug)
				}
				if len(t.Request.Paths) > 0 {
					for _, raw := range t.Request.Paths {
						isDir := strings.HasSuffix(raw, string(filepath.Separator))
						clean := filepath.Clean(raw)
						name := filepath.Base(clean)
						if name == "" || name == "." {
							name = clean
						}
						chip := ui.Row().Style(
							s.Padding(1, 6),
							s.Radius(5),
							s.Align(s.Center),
							s.Gap(4),
							s.Background(p.Card.Alpha(0.82)),
							s.BorderWidth(1),
							s.BorderColor(p.Border),
							s.NoShrink(true),
						)
						chip.Tooltip(clean)
						chip.Children(func() {
							if isDir {
								uikit.RenderFolderIcon(p, uikit.FileIconPackMaterial, name, false, false, 11.5)
							} else {
								uikit.RenderFileIcon(p, uikit.FileIconPackMaterial, name, 11.5)
							}
							ui.Text(uikit.TruncateText(name, 22)).Style(
								s.FontSize(p.FS(10.5)),
								s.TextColor(p.TextSecondary),
								s.SingleLine(true),
							)
						})
					}
				}
				if len(t.Request.ImagePaths) > 0 {
					for _, rawImg := range t.Request.ImagePaths {
						clean := filepath.Clean(rawImg)
						name := filepath.Base(clean)
						if name == "" || name == "." {
							name = clean
						}
						chip := ui.Row().Style(
							s.Padding(1, 6),
							s.Radius(5),
							s.Align(s.Center),
							s.Gap(4),
							s.Background(p.AccentSoft.Alpha(0.60)),
							s.BorderWidth(1),
							s.BorderColor(p.AccentBorder.Alpha(0.45)),
							s.NoShrink(true),
						)
						chip.Tooltip(clean)
						chip.Children(func() {
							ui.Icon(uikit.IconImage).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(uikit.TruncateText(name, 22)).Style(
								s.FontSize(p.FS(10.5)),
								s.TextColor(p.Text),
								s.SingleLine(true),
							)
						})
					}
				}
				ui.Spacer()
				ui.Show(func() bool {
					m.chatRev.Track()
					return !m.currentChat().Last().Reply.Phase.Busy()
				}, func() {
					btn := ui.ButtonBase().Key("as_edit_turn_"+turnID).Label(tr("edit_resend")).Style(
						s.MinHeight(20),
						s.Padding(1, 7),
						s.Radius(5),
						s.Align(s.Center),
						s.Gap(4),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Background(s.Transparent),
						s.Hover(s.Background(p.Card.Alpha(0.75))),
						uikit.ControlMotion,
					)
					btn.Children(func() {
						ui.Icon(uikit.IconEdit).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.TextMuted), s.NoShrink(true))
						ui.Text(tr("edit_resend")).Style(
							s.FontSize(p.FS(10.5)),
							s.TextColor(p.TextMuted),
							s.SingleLine(true),
						)
					})
					btn.OnClick(uikit.Action(func() {
						if cur, ok := m.findTurn(turnID); ok {
							m.startEditTurn(cur)
						}
					}))
				})
			})

			// Prompt text left-aligned full width.
			ui.Text(t.Request.Instruction).Selectable().Style(
				s.Width(s.Fill),
				s.MinWidth(0),
				s.FontSize(p.FS(13.5)),
				s.FontWeight(s.Weight(p.FW(400))),
				s.TextColor(p.Text),
			)
		})
	})
}

func (m *Module) renderLiveAssistantTurn(p uikit.Palette, turnID string, initTurn assistant.Turn, mdOpts *markdown.Options) {
	threadID := m.threadID

	ui.Column().Key("as_live_turn_"+turnID).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
		// Meta header row (reactive on m.liveRev).
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
			ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
			ui.DynamicOn(func() struct {
				hit         *assistant.ServiceHit
				privacyMask bool
			} {
				m.liveRev.Track()
				m.chatRev.Track()
				var hit *assistant.ServiceHit
				if lv, ok := m.liveStateForTurn(turnID); ok && len(lv.Services) > 0 {
					hit = &lv.Services[0]
				}
				return struct {
					hit         *assistant.ServiceHit
					privacyMask bool
				}{hit: hit, privacyMask: m.privacyMask()}
			}, func(_ struct {
				hit         *assistant.ServiceHit
				privacyMask bool
			}) {
				lv, _ := m.liveStateForTurn(turnID)
				src := m.source(initTurn.Request.Engine)
				m.renderTurnService(p, firstNonEmpty(lv.ModelLabel, initTurn.Reply.ModelLabel, src.Label, tr("name")), firstNonEmpty(initTurn.Reply.ModelTarget, src.Target), src, lv.Services)
			})
			ui.Text(uikit.FormatShortTime(initTurn.Reply.Started.UnixMilli(), time.Local)).Style(
				s.FontSize(p.FS(11)),
				s.FontFeatures("tnum"),
				s.TextColor(p.TextMuted),
				s.SingleLine(true),
			)
			ui.DynamicOn(func() string {
				m.liveRev.Track()
				lv, ok := m.liveStateForTurn(turnID)
				if !ok {
					return "busy"
				}
				if lv.WaitingApproval || lv.WaitingPlan || lv.WaitingQuestion {
					return "waiting"
				}
				return string(lv.Phase)
			}, func(state string) {
				if state == "waiting" {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, tr("waiting_badge"))
					return
				}
				lbl := phaseLabel(assistant.Phase(state))
				if state == "busy" || state == string(assistant.Writing) {
					lbl = tr("chat_thinking")
				}
				uikit.RenderBadge(p, p.AccentSoft, p.Accent, lbl)
			})
			ui.Show(func() bool {
				m.liveRev.Track()
				lv, ok := m.liveStateForTurn(turnID)
				return ok && (lv.Usage.InputTokens+lv.Usage.OutputTokens) > 0
			}, func() {
				ui.Text(func() string {
					m.liveRev.Track()
					lv, _ := m.liveStateForTurn(turnID)
					return uikit.FormatTokens(lv.Usage.InputTokens+lv.Usage.OutputTokens) + " tok"
				}).Style(
					s.FontSize(p.FS(10.5)),
					s.FontFeatures("tnum"),
					s.TextColor(p.TextMuted),
					s.SingleLine(true),
				)
			})
		})

		// Subtle 2px GPU indeterminate shimmer bar while executing (hidden while paused for user input).
		ui.Show(func() bool {
			m.liveRev.Track()
			lv, ok := m.liveStateForTurn(turnID)
			return !ok || (!lv.WaitingApproval && !lv.WaitingPlan && !lv.WaitingQuestion)
		}, func() {
			uikit.RenderIndeterminateBar(p, "as-turn-"+turnID, p.Accent, 2)
		})

		// Live Thinking Card (rebuilds ONLY when thinking length changes, never during answer tokens).
		ui.DynamicOn(func() liveThinkKey {
			m.liveRev.Track()
			lv, ok := m.liveStateForTurn(turnID)
			if !ok {
				return liveThinkKey{}
			}
			return liveThinkKey{
				thinkLen:      len(lv.Thinking),
				streaming:     strings.TrimSpace(lv.Text) == "",
				expandDefault: m.settings.ExpandThinking,
			}
		}, func(tk liveThinkKey) {
			if tk.thinkLen == 0 {
				return
			}
			lv, ok := m.liveStateForTurn(turnID)
			if !ok || strings.TrimSpace(lv.Thinking) == "" {
				return
			}
			title := tr("thinking_title")
			if tk.streaming {
				title = tr("thinking_live")
			}
			open := m.isThinkingExpanded(turnID)
			uikit.RenderHarnessThinkingCard(p, uikit.HarnessThinkingProps{
				Key:       turnID,
				Title:     title,
				Content:   lv.Thinking,
				Streaming: tk.streaming,
				Expanded:  &open,
				OnToggle: func(next bool) {
					if m.thinkOpen == nil {
						m.thinkOpen = make(map[string]bool)
					}
					m.thinkOpen[turnID] = next
				},
			})
		})

		// Live Steered Messages strip (rebuilds ONLY when steered count changes).
		ui.DynamicOn(func() int {
			m.liveRev.Track()
			lv, ok := m.liveStateForTurn(turnID)
			if !ok {
				return 0
			}
			return len(lv.SteeredMessages)
		}, func(count int) {
			if count == 0 {
				return
			}
			lv, ok := m.liveStateForTurn(turnID)
			if !ok || len(lv.SteeredMessages) == 0 {
				return
			}
			m.renderSteeredMessagesStrip(p, "live_"+turnID, lv.SteeredMessages)
		})

		// Live Steps (rebuilds ONLY when step states change, never during answer text streaming).
		ui.DynamicOn(func() string {
			m.liveRev.Track()
			lv, ok := m.liveStateForTurn(turnID)
			if !ok {
				return ""
			}
			return stepsSignature(lv.Steps)
		}, func(sig string) {
			if sig == "" {
				return
			}
			lv, ok := m.liveStateForTurn(turnID)
			if !ok || len(lv.Steps) == 0 {
				return
			}
			m.renderAgentSteps(p, threadID, turnID, lv.Steps, true, initTurn.Request)
		})

		// Live Streaming Markdown answer via incremental markdown.Stream (<=30Hz from 33ms coalescer).
		ui.Show(func() bool {
			m.liveRev.Track()
			return strings.TrimSpace(m.liveTextFor(turnID)) != ""
		}, func() {
			markdown.Stream(
				func() string {
					m.liveRev.Track()
					return m.liveTextFor(turnID)
				},
				func() bool {
					return false
				},
				mdOpts,
			).Key("as_md_live_" + turnID)
		})
	})
}

func (m *Module) renderCommittedAssistantTurn(p uikit.Palette, turnID string, initTurn assistant.Turn, mdOpts *markdown.Options) {
	exportMenuOpen := ui.NewSignal(false)

	ui.DynamicOn(func() committedTurnKey {
		m.chatRev.Track()
		cur, ok := m.findTurn(turnID)
		if !ok {
			cur = initTurn
		}
		r := cur.Reply
		lastID := m.currentChat().Last().Reply.ID
		return committedTurnKey{
			phase:         r.Phase,
			resultLen:     len(r.Result),
			thinkingLen:   len(r.Thinking),
			stepsSig:      stepsSignature(r.Steps),
			steeredCount:  len(r.SteeredMessages),
			partial:       r.Partial,
			errCode:       r.Error,
			isLast:        lastID == turnID,
			calendarOpen:  m.calendarTurn == turnID,
			expandDefault: m.settings.ExpandThinking,
			privacyMask:   m.privacyMask(),
		}
	}, func(ck committedTurnKey) {
		cur, ok := m.findTurn(turnID)
		if !ok {
			cur = initTurn
		}
		r := cur.Reply
		threadID := m.threadID

		ui.Column().Key("as_done_turn_"+turnID).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
			// Meta header: Sparkle + Model badge + Short time + Duration + Tokens.
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
				ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(14, 14), s.TextColor(p.Accent), s.NoShrink(true))
				src := m.source(cur.Request.Engine)
				modelLbl := r.ModelLabel
				if modelLbl == "" {
					if src.Label != "" {
						modelLbl = src.Label
					} else {
						modelLbl = tr("name")
					}
				}
				modelTarget := firstNonEmpty(r.ModelTarget, src.Target)
				m.renderTurnService(p, modelLbl, modelTarget, src, r.Services)
				ui.Text(uikit.FormatShortTime(r.Started.UnixMilli(), time.Local)).Style(
					s.FontSize(p.FS(11)),
					s.FontFeatures("tnum"),
					s.TextColor(p.TextMuted),
					s.SingleLine(true),
				)
				if !r.Finished.IsZero() && !r.Started.IsZero() {
					if dur := r.Finished.Sub(r.Started); dur > 0 {
						ui.Text(formatDurationCompact(dur)).Style(
							s.FontSize(p.FS(10.5)),
							s.FontFeatures("tnum"),
							s.TextColor(p.TextMuted),
							s.SingleLine(true),
						)
					}
				}
				totalTok := r.Tokens
				if totalTok == 0 {
					totalTok = r.InputTokens + r.OutputTokens
				}
				if totalTok > 0 {
					ui.Text(uikit.FormatTokens(totalTok)+" tok").Style(
						s.FontSize(p.FS(10.5)),
						s.FontFeatures("tnum"),
						s.TextColor(p.TextMuted),
						s.SingleLine(true),
					)
				}
				if cur.Request.Reviewer != "" {
					if rev := m.source(cur.Request.Reviewer); rev.Label != "" {
						uikit.RenderTinyTag(p, p.CyanSoft, p.Cyan, tr("reviewer")+" · "+uikit.TruncateText(shortModelName(rev), 20))
					}
				}
			})

			// Collapsible Thinking Card.
			if strings.TrimSpace(r.Thinking) != "" {
				open := m.isThinkingExpanded(turnID)
				uikit.RenderHarnessThinkingCard(p, uikit.HarnessThinkingProps{
					Key:       turnID,
					Title:     tr("thinking_title"),
					Content:   r.Thinking,
					Streaming: false,
					Expanded:  &open,
					OnToggle: func(next bool) {
						if m.thinkOpen == nil {
							m.thinkOpen = make(map[string]bool)
						}
						m.thinkOpen[turnID] = next
					},
				})
			}

			// Persisted Mid-Flight Steered Messages (when user steered during execution).
			if len(r.SteeredMessages) > 0 {
				m.renderSteeredMessagesStrip(p, "done_"+turnID, r.SteeredMessages)
			}

			// Ordered Tool Calls, Subagents & Schedule Proposals.
			if len(r.Steps) > 0 {
				m.renderAgentSteps(p, threadID, turnID, r.Steps, false, initTurn.Request)
			}

			// Rich Markdown Answer.
			if strings.TrimSpace(r.Result) != "" {
				ui.Box().Selectable().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
					markdown.View(r.Result, mdOpts).Key("as_md_" + turnID)
				})
			}

			// Partial stopped / output limit badge.
			if r.Partial {
				lbl := tr("partial_limit")
				if r.Phase == assistant.Canceled || r.Phase == assistant.Interrupted {
					lbl = tr("partial_stopped")
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					uikit.RenderBadge(p, p.WarningSoft, p.Warning, lbl)
				})
			}

			// Error display or non-done status.
			if r.Error != "" {
				ui.Row().Selectable().Style(
					s.Width(s.Fill),
					s.Padding(8, 11),
					s.Gap(7),
					s.Radius(9),
					s.Align(s.Center),
					s.Background(p.DangerSoft),
					s.BorderWidth(1),
					s.BorderColor(p.Danger.Alpha(0.35)),
				).Children(func() {
					ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13.5, 13.5), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text(receiptErrorText(r)).Selectable().Style(
						s.FontSize(p.FS(12)),
						s.TextColor(p.Danger),
						s.Grow(1),
						s.MinWidth(0),
					)
				})
			} else if r.Phase != assistant.Done && strings.TrimSpace(r.Result) == "" {
				ui.Text(phaseLabel(r.Phase)).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextMuted))
			}

			// Clean low-noise action row.
			if strings.TrimSpace(r.Result) != "" || ck.isLast {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true), s.Padding(2, 0, 0, 0)).Children(func() {
					if strings.TrimSpace(r.Result) != "" {
						renderTurnActionPill(p, "as_cp_"+turnID, uikit.IconCopy, tr("chat_copy"), func() {
							m.h.CopyToClipboard(r.Result)
							m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("copied"), Kind: "success"})
						})
					}
					if ck.isLast {
						renderTurnActionPill(p, "as_regen_"+turnID, uikit.IconRefresh, tr("regenerate"), m.regenerateChat)
					}
					if r.Phase == assistant.Done && strings.TrimSpace(r.Result) != "" {
						renderTurnActionPill(p, "as_sched_"+turnID, uikit.IconClock, tr("chat_use"), func() {
							m.openScheduleDrawerForReply(turnID)
						})

						renderTurnActionPill(p, "as_fork_"+turnID, uikit.IconGitBranch, tr("dsh_fork"), func() {
							m.forkChat(threadID, turnID)
						})

						expBtn := ui.ButtonBase().Key("as_export_"+turnID).Label(tr("export")).Style(
							s.MinHeight(24),
							s.Padding(2, 8),
							s.Radius(6),
							s.Align(s.Center),
							s.Gap(4),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
							s.BorderWidth(1),
							s.Background(func() s.Color {
								if exportMenuOpen.Get() {
									return p.AccentSoft
								}
								return s.Transparent
							}),
							s.BorderColor(func() s.Color {
								if exportMenuOpen.Get() {
									return p.AccentBorder.Alpha(0.55)
								}
								return s.Transparent
							}),
							s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.Border)),
							uikit.ControlMotion,
						)
						expBtn.Children(func() {
							ui.Icon(uikit.IconDownload).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.TextSecondary), s.NoShrink(true))
							ui.Text(tr("export")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.TextSecondary), s.SingleLine(true))
							ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
						})
						titleText := uikit.TruncateText(cur.Request.Instruction, 52)
						replyBody := r.Result
						expBtn.PopoverMenuButton(func(menu *ui.Menu) {
							menu.Item(tr("export_md")).Icon(uikit.MenuIconForSVG(uikit.IconFile)).OnClick(uikit.Action(func() {
								m.exportLocal("markdown", titleText, replyBody, time.Time{})
							}))
							menu.Item(tr("mail")).Icon(uikit.MenuIconForSVG(uikit.IconUpload)).OnClick(uikit.Action(func() {
								m.exportLocal("mail", titleText, replyBody, time.Time{})
							}))
							menu.Item(tr("calendar")).Icon(uikit.MenuIconForSVG(uikit.IconClock)).OnClick(uikit.Action(func() {
								m.calendarTime = uikit.FormatDateTime(time.Now().Add(time.Hour), time.Local)[:16]
								m.calendarTurn = turnID
								m.chatRev.Bump()
							}))
							menu.Separator()
							busyNow := m.currentChat().Last().Reply.Phase.Busy()
							menu.Item(tr("dsh_rewind")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).Disabled(busyNow).OnClick(uikit.Action(func() {
								m.rewindChat(threadID, turnID, false)
							}))
							menu.Item(tr("dsh_rewind_files")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).Danger().Disabled(busyNow).OnClick(uikit.Action(func() {
								m.rewindChat(threadID, turnID, true)
							}))
						}, ui.PopoverMenuButtonOptions{Open: exportMenuOpen})
					}
				})
			}

			// Compact inline calendar timestamp picker when requested from Export menu.
			if ck.calendarOpen && strings.TrimSpace(r.Result) != "" {
				titleText := uikit.TruncateText(cur.Request.Instruction, 52)
				replyBody := r.Result
				ui.Row().Key("as_cal_"+turnID).Style(
					s.Width(s.Fill),
					s.Padding(8, 10),
					s.Gap(8),
					s.Align(s.Center),
					s.Wrap(true),
					s.Radius(9),
					s.Background(p.SurfaceSub),
					s.BorderWidth(1),
					s.BorderColor(p.Border),
				).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(170), s.MaxWidth(240)).Children(func() {
						uikit.RenderStyledInput(p, "as_cal_time_"+turnID, &m.calendarTime, "YYYY-MM-DD HH:MM", tr("time"), false)
					})
					uikit.RenderPrimaryAction(p, "as_cal_ok_"+turnID, uikit.IconCheck, tr("calendar"), func() {
						at, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimSpace(m.calendarTime), time.Local)
						if err != nil {
							m.report(assistant.ErrInput)
							return
						}
						m.calendarTurn = ""
						m.chatRev.Bump()
						m.exportLocal("calendar", titleText, replyBody, at)
					})
					uikit.RenderPillButton(p, "as_cal_cancel_"+turnID, uikit.IconClose, tr("back"), false, func() {
						m.calendarTurn = ""
						m.chatRev.Bump()
					})
				})
			}

			// Compact linked scheduled tasks strip (if any tasks originated from this reply).
			m.renderLinkedTaskPills(p, turnID)
		})
	})
}

func (m *Module) renderAgentSteps(p uikit.Palette, threadID, turnID string, steps []assistant.AgentStep, isLive bool, turnRequest assistant.Request) {
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
		for _, item := range steps {
			step := item
			stepKey := turnID + "-" + step.ID

			// 0a. Plan Mode review card (1-click Approve & Execute or Request Revision).
			if step.PlanState != nil {
				ps := *step.PlanState
				approved := ps.Status == assistant.PlanApproved
				awaiting := isLive && !approved && ps.Status == assistant.PlanAwaitingApproval && step.Status == assistant.StepWaitingApproval
				statusTag := tr("card_expired")
				if approved {
					statusTag = tr("dsh_plan_approved")
				} else if awaiting {
					statusTag = tr("waiting_badge")
				}
				uikit.RenderHarnessPlanCard(p, uikit.HarnessPlanProps{
					Key:                 stepKey,
					Title:               firstNonEmpty(ps.Title, tr("dsh_plan_title")),
					StatusTag:           statusTag,
					PlanMarkdown:        ps.Markdown,
					MarkdownOpts:        m.markdownOptions(p),
					AwaitingApproval:    awaiting,
					Approved:            approved,
					ApproveLabel:        tr("dsh_plan_approve"),
					ReviseLabel:         tr("dsh_plan_revise"),
					FeedbackPlaceholder: tr("dsh_plan_feedback"),
					OnApprove: func() {
						m.resolvePlan(threadID, step.ID, assistant.PlanDecision{Approved: true})
					},
					OnRevise: func(feedback string) {
						m.resolvePlan(threadID, step.ID, assistant.PlanDecision{Approved: false, Feedback: feedback})
					},
				})
				continue
			}

			// 0b. Interactive AskUser Question Card (single/multi select + custom input).
			if step.Question != nil {
				uq := *step.Question
				answered := uq.Answered || !isLive || step.Status != assistant.StepWaitingApproval
				answeredText := strings.TrimSpace(uq.Answer)
				if answeredText == "" && len(uq.Selected) > 0 {
					answeredText = strings.Join(uq.Selected, ", ")
				}
				if !uq.Answered && answered {
					answeredText = tr("card_expired")
				}
				uikit.RenderHarnessQuestionCard(p, uikit.HarnessQuestionProps{
					Key:               stepKey,
					Header:            tr("dsh_question_title"),
					Question:          uq.Question,
					Options:           uq.Options,
					MultiSelect:       uq.MultiSelect,
					Answered:          answered,
					AnsweredText:      answeredText,
					CustomPlaceholder: tr("dsh_question_custom"),
					SubmitLabel:       tr("dsh_question_submit"),
					OnSubmit: func(selected []string, custom string) {
						m.resolveQuestion(threadID, step.ID, assistant.QuestionAnswer{
							Answer:   custom,
							Selected: selected,
						})
					},
				})
				continue
			}

			// 1. Schedule proposal card (1-click Confirm / Edit in drawer / Dismiss).
			if step.Kind == "schedule" && step.ScheduleProposal != nil {
				prop := *step.ScheduleProposal
				if !prop.Confirmed {
					if prop.WorkDir == "" {
						prop.WorkDir = turnRequest.WorkDir
					}
					prop.PlanMode = prop.PlanMode || turnRequest.PlanMode || m.planMode
				}
				if prop.Dismissed {
					ui.Row().Key("as_prop_dis_"+stepKey).Style(
						s.Width(s.Fill),
						s.Padding(6, 10),
						s.Gap(6),
						s.Align(s.Center),
						s.Radius(8),
						s.Background(p.SurfaceSub.Alpha(0.70)),
						s.BorderWidth(1),
						s.BorderColor(p.Divider),
					).Children(func() {
						ui.Icon(uikit.IconClock).Style(uikit.SizeAttr(12, 12), s.TextColor(p.TextMuted), s.NoShrink(true))
						ui.Text(firstNonEmpty(prop.Title, tr("schedule_proposal"))).Style(
							s.FontSize(p.FS(11.5)),
							s.TextColor(p.TextMuted),
							s.Grow(1),
							s.SingleLine(true),
						)
						uikit.RenderTinyTag(p, p.Card, p.TextMuted, tr("schedule_dismissed"))
					})
					continue
				}
				scope := scheduleProposalScope(prop)
				if !prop.Confirmed {
					scope.headerLines = append(scope.headerLines, permissionLabel(m.effectivePermMode()))
				}
				chanText := scope.compactSubtitle()
				uikit.RenderHarnessScheduleProposalCard(p, uikit.HarnessScheduleProposalProps{
					Key:          stepKey,
					Title:        firstNonEmpty(prop.Title, tr("schedule_proposal")),
					Summary:      prop.Instruction,
					ScheduleText: formatScheduleBadge(prop.Schedule()),
					ChannelText:  chanText,
					Confirmed:    prop.Confirmed,
					ConfirmedTag: tr("schedule_confirmed"),
					ConfirmLabel: tr("schedule_confirm"),
					EditLabel:    tr("schedule_edit"),
					DismissLabel: tr("schedule_dismiss"),
					OnConfirm: func() {
						m.confirmScheduleProposal(threadID, turnID, step.ID, nil)
					},
					OnEdit: func() {
						m.openScheduleDrawerForProposal(threadID, turnID, step.ID, prop)
					},
					OnDismiss: func() {
						m.dismissScheduleProposal(threadID, turnID, step.ID)
					},
				})
				if !scope.empty() && (!prop.Confirmed || scope.hasOverflow() || len(scope.headerLines) > 1 || strings.TrimSpace(prop.WorkDir) != "" || len(prop.Paths) > 0 || strings.TrimSpace(prop.WebURL) != "" || strings.TrimSpace(prop.WebFields) != "" || strings.TrimSpace(prop.DeliveryServer) != "" || strings.TrimSpace(prop.DeliveryAccount) != "") {
					m.renderScopeSummaryBox(p, "prop_"+stepKey, scope)
				}
				continue
			}

			// 2. Inline Tool Approval card (1-click AllowOnce / AllowSession / Deny).
			if isLive && step.Status == assistant.StepWaitingApproval {
				uikit.RenderHarnessApprovalCard(p, uikit.HarnessApprovalProps{
					Key:               stepKey,
					Title:             tr("approval_title"),
					ActionSummary:     firstNonEmpty(step.ApprovalAction, step.Summary, step.Title, step.ToolName),
					Detail:            firstNonEmpty(step.ApprovalDetail, step.InputJSON),
					DiffText:          step.Diff,
					Danger:            step.ApprovalDanger || step.Risk == assistant.RiskExec || step.Risk == assistant.RiskExternal,
					AllowOnceLabel:    tr("approval_allow_once"),
					AllowSessionLabel: tr("approval_allow_session"),
					DenyLabel:         tr("approval_deny"),
					OnAllowOnce: func() {
						m.resolveApproval(threadID, turnID, step.ID, assistant.ApproveOnce)
					},
					OnAllowSession: func() {
						m.resolveApproval(threadID, turnID, step.ID, assistant.ApproveSession)
					},
					OnDeny: func() {
						m.resolveApproval(threadID, turnID, step.ID, assistant.DenyAction)
					},
				})
				continue
			}

			// 3. Tool / Subagent Execution Card.
			status, statusLbl := mapStepVisuals(step)
			durText := ""
			if step.DurationMs > 0 {
				durText = formatDurationCompact(time.Duration(step.DurationMs) * time.Millisecond)
			}
			outText := step.Output
			if step.Error != "" {
				if outText != "" {
					outText += "\n" + step.Error
				} else {
					outText = step.Error
				}
			}
			open := m.stepOpen[step.ID]
			label := toolKindLabel(step)
			if step.RetainedOperation {
				label = tr("retained_operation")
			}
			props := uikit.HarnessToolProps{
				Key:          stepKey,
				Status:       status,
				KindLabel:    label,
				ToolName:     step.ToolName,
				Summary:      firstNonEmpty(step.Summary, step.Title),
				StatusLabel:  statusLbl,
				DurationText: durText,
				InputText:    step.InputJSON,
				OutputText:   outText,
				DiffText:     step.Diff,
				InputLabel:   tr("tool_input"),
				OutputLabel:  tr("tool_output"),
				CopyLabel:    tr("copy"),
				Expanded:     &open,
				OnToggle: func(next bool) {
					if m.stepOpen == nil {
						m.stepOpen = make(map[string]bool)
					}
					m.stepOpen[step.ID] = next
				},
				OnCopy: func(payload string) {
					m.h.CopyToClipboard(payload)
					m.h.Toast(host.ToastSpec{Title: tr("name"), Description: tr("copied"), Kind: "success"})
				},
			}
			if !isLive && step.CanUndo() {
				props.UndoLabel = tr("tool_undo")
				props.OnUndo = func() {
					m.undoStep(threadID, turnID, step.ID)
				}
			}
			uikit.RenderHarnessToolCard(p, props)

			// Nested parallel subagent workers summary (when spawn_subagent ran workers).
			if len(step.Subagents) > 0 {
				m.renderSubagentWorkers(p, stepKey, step.Subagents)
			}
		}
	})
}

func (m *Module) renderSubagentWorkers(p uikit.Palette, stepKey string, workers []assistant.SubagentRun) {
	ui.Column().Key("as_subw_"+stepKey).Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Padding(6, 10, 6, 14),
		s.Gap(5),
		s.Radius(9),
		s.Background(p.SurfaceSub.Alpha(0.60)),
		s.BorderWidth(0, 0, 0, 2),
		s.BorderColor(p.Cyan.Alpha(0.55)),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Icon(uikit.IconAgents).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.Cyan), s.NoShrink(true))
			ui.Text(fmt.Sprintf("%s (%d)", tr("subagent_workers"), len(workers))).Style(
				s.FontSize(p.FS(10.5)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.FontFeatures("tnum"),
				s.TextColor(p.Cyan),
				s.SingleLine(true),
			)
		})
		for _, w := range workers {
			bg, fg, lbl := subagentStatusStyle(p, w.Status)
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(func() {
				if w.Status == assistant.StepRunning {
					uikit.RenderLoadingDots("sub-"+w.ID, p.Accent, 2.5)
				} else {
					ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(fg), s.NoShrink(true))
				}
				ui.Text(firstNonEmpty(w.Role, w.ID)).Style(
					s.FontSize(p.FS(11.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Text),
					s.SingleLine(true),
					s.NoShrink(true),
				)
				if summary := firstNonEmpty(w.Summary, w.Error); summary != "" {
					ui.Text(uikit.TruncateText(summary, 64)).Style(
						s.FontSize(p.FS(11)),
						s.TextColor(p.TextSecondary),
						s.Grow(1),
						s.MinWidth(0),
						s.SingleLine(true),
					)
				} else {
					ui.Spacer()
				}
				uikit.RenderTinyTag(p, bg, fg, lbl)
				if w.DurationMs > 0 {
					ui.Text(formatDurationCompact(time.Duration(w.DurationMs)*time.Millisecond)).Style(
						s.FontSize(p.FS(10)),
						s.FontFeatures("tnum"),
						s.TextColor(p.TextMuted),
						s.NoShrink(true),
					)
				}
			})
		}
	})
}

func (m *Module) renderLinkedTaskPills(p uikit.Palette, turnID string) {
	ui.DynamicOn(func() string {
		m.drawerRev.Track()
		m.headerRev.Track()
		indices := m.linked[turnID]
		if len(indices) == 0 {
			return ""
		}
		var b strings.Builder
		for _, idx := range indices[:min(3, len(indices))] {
			if idx < len(m.state.Tasks) {
				t := m.state.Tasks[idx]
				b.WriteString(t.ID)
				b.WriteByte(':')
				b.WriteString(string(t.Current.Phase))
				b.WriteByte(':')
				b.WriteString(strconv.FormatBool(t.Paused))
				b.WriteByte(';')
			}
		}
		return b.String()
	}, func(sig string) {
		if sig == "" {
			return
		}
		indices := m.linked[turnID]
		ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.Padding(2, 0, 0, 0)).Children(func() {
			for _, idx := range indices[:min(3, len(indices))] {
				if idx >= len(m.state.Tasks) {
					continue
				}
				t := m.state.Tasks[idx]
				r := t.Current
				cmd := func(op assistant.Operation) {
					m.do(assistant.Command{ID: t.ID, RunID: r.ID, Op: op})
				}
				ui.Row().Key("as_link_task_"+t.ID).Style(
					s.Width(s.Fill),
					s.Padding(6, 10),
					s.Gap(8),
					s.Align(s.Center),
					s.Wrap(true),
					s.Radius(9),
					s.Background(p.SurfaceSub.Alpha(0.85)),
					s.BorderWidth(1),
					s.BorderColor(p.Border),
				).Children(func() {
					ui.Icon(uikit.IconClock).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))
					info := tr("chat_task")
					if t.Schedule.Valid() {
						info = formatScheduleBadge(t.Schedule)
						if t.Paused {
							info += " · " + tr("paused")
						} else if !t.Next.IsZero() {
							info += " · " + tr("next") + " " + uikit.FormatShortTime(t.Next.UnixMilli(), time.Local)
						}
					}
					ui.Text(info).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(500))), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
					if !r.Scheduled.IsZero() || r.Phase != assistant.Done {
						uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, phaseLabel(r.Phase))
					}
					if t.Schedule.Valid() && !r.Phase.Busy() {
						if !t.Paused {
							renderTurnActionPill(p, "as_lkp_"+r.ID, uikit.IconPause, tr("pause"), func() { cmd(assistant.Pause) })
						} else if r.Phase != assistant.Interrupted && r.Phase != assistant.Uncertain {
							renderTurnActionPill(p, "as_lkr_"+r.ID, uikit.IconPlay, tr("resume"), func() { cmd(assistant.Resume) })
						}
					}
					renderTurnActionPill(p, "as_lkv_"+t.ID, uikit.IconEye, tr("view"), func() {
						m.openScheduleDrawerTask(t.ID)
					})
				})
			}
		})
	})
}

func renderTurnActionPill(p uikit.Palette, key string, icon *ui.SVG, label string, onTap func()) {
	btn := ui.ButtonBase().Key(key).Label(label).Style(
		s.MinHeight(24),
		s.Padding(2, 8),
		s.Radius(6),
		s.Align(s.Center),
		s.Gap(4),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.Background(s.Transparent),
		s.BorderWidth(1),
		s.BorderColor(s.Transparent),
		s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.Border)),
		uikit.ControlMotion,
	)
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.TextSecondary), s.NoShrink(true))
		}
		ui.Text(label).Style(
			s.FontSize(p.FS(11)),
			s.FontWeight(s.Weight(p.FW(500))),
			s.TextColor(p.TextSecondary),
			s.SingleLine(true),
		)
	})
	if onTap != nil {
		btn.OnClick(uikit.Action(onTap))
	}
}

func toolKindLabel(step assistant.AgentStep) string {
	switch step.ToolName {
	case "list_dir", "read_file", "write_file", "edit_file", "multi_edit", "read_image", "organize_folder", "export_artifact":
		return tr("tool_kind_file")
	case "search_files", "glob", "memory_search":
		return tr("tool_kind_search")
	case "fetch_web", "web_search", "submit_web_form":
		return tr("tool_kind_web")
	case "run_command", "job_start", "job_list", "job_output", "job_kill":
		return tr("tool_kind_exec")
	case "spawn_subagent", "team_task_create", "team_task_list", "team_task_update":
		return tr("tool_kind_subagent")
	case "propose_schedule", "list_schedules":
		return tr("tool_kind_schedule")
	case "send_notification":
		return tr("tool_kind_notify")
	case "delegate_cli":
		return tr("tool_kind_cli")
	case "memory_read", "memory_write", "use_skill", "enter_plan_mode", "exit_plan_mode", "todo_write", "ask_user_question":
		return tr("tool_kind_file")
	}
	switch step.Kind {
	case "subagent":
		return tr("tool_kind_subagent")
	case "schedule":
		return tr("tool_kind_schedule")
	default:
		return tr("tool_kind_exec")
	}
}

func mapStepVisuals(step assistant.AgentStep) (uikit.HarnessToolStatus, string) {
	switch step.Status {
	case assistant.StepRunning, assistant.StepApproved:
		return uikit.HarnessToolRunning, tr("tool_running")
	case assistant.StepWaitingApproval:
		return uikit.HarnessToolWaiting, tr("tool_waiting")
	case assistant.StepDone:
		if step.Undone {
			return uikit.HarnessToolDenied, tr("tool_undone")
		}
		return uikit.HarnessToolDone, tr("tool_done")
	case assistant.StepError:
		return uikit.HarnessToolError, tr("tool_error")
	case assistant.StepDenied:
		return uikit.HarnessToolDenied, tr("tool_denied")
	default:
		return uikit.HarnessToolDone, tr("tool_done")
	}
}

func subagentStatusStyle(p uikit.Palette, st assistant.StepStatus) (bg, fg s.Color, label string) {
	switch st {
	case assistant.StepRunning:
		return p.AccentSoft, p.Accent, tr("tool_running")
	case assistant.StepError:
		return p.DangerSoft, p.Danger, tr("tool_error")
	case assistant.StepDenied:
		return p.SurfaceSub, p.TextMuted, tr("tool_denied")
	default:
		return p.SuccessSoft, p.Success, tr("tool_done")
	}
}

func stepsSignature(steps []assistant.AgentStep) string {
	if len(steps) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(steps) * 32)
	for _, st := range steps {
		b.WriteString(st.ID)
		b.WriteByte(':')
		b.WriteString(string(st.Status))
		b.WriteByte(':')
		b.WriteString(strconv.FormatBool(st.Undone))
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(len(st.Output)))
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(len(st.Diff)))
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(len(st.Error)))
		if st.ScheduleProposal != nil {
			b.WriteByte(':')
			b.WriteString(strconv.FormatBool(st.ScheduleProposal.Confirmed))
			b.WriteByte(':')
			b.WriteString(strconv.FormatBool(st.ScheduleProposal.Dismissed))
		}
		if st.PlanState != nil {
			b.WriteString(":P=")
			b.WriteString(string(st.PlanState.Status))
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(len(st.PlanState.Markdown)))
		}
		if st.Question != nil {
			b.WriteString(":Q=")
			b.WriteString(strconv.FormatBool(st.Question.Answered))
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(len(st.Question.Answer)))
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(len(st.Question.Selected)))
		}
		for _, sub := range st.Subagents {
			b.WriteByte('/')
			b.WriteString(sub.ID)
			b.WriteByte('=')
			b.WriteString(string(sub.Status))
		}
		b.WriteByte(';')
	}
	return b.String()
}

func formatDurationCompact(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", max(int64(1), d.Milliseconds()))
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	mins := int(d / time.Minute)
	secs := int((d % time.Minute) / time.Second)
	return fmt.Sprintf("%dm%02ds", mins, secs)
}

func (m *Module) renderSteeredMessagesStrip(p uikit.Palette, keyPrefix string, steered []string) {
	if len(steered) == 0 {
		return
	}
	ui.Column().Key("as_steered_"+keyPrefix).Selectable().Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.Padding(6, 10),
		s.Gap(4),
		s.Radius(8),
		s.Background(p.AccentSoft.Alpha(0.32)),
		s.BorderWidth(1),
		s.BorderColor(p.AccentBorder.Alpha(0.38)),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
			ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(11, 11), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(tr("steered_label")).Style(
				s.FontSize(p.FS(10.5)),
				s.FontWeight(s.Weight(p.FW(600))),
				s.TextColor(p.Accent),
				s.SingleLine(true),
			)
		})
		for _, msg := range steered {
			txt := strings.TrimSpace(msg)
			if txt == "" {
				continue
			}
			ui.Text(txt).Selectable().Style(
				s.Width(s.Fill),
				s.MinWidth(0),
				s.FontSize(p.FS(11.5)),
				s.TextColor(p.TextSecondary),
			)
		}
	})
}

func nonEmptyTrimmedLines(raw string) []string {
	var out []string
	for _, ln := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			out = append(out, t)
		}
	}
	return out
}

const (
	scopePreviewMaxFiles  = 4
	scopePreviewMaxFields = 2
	scopePreviewMaxMoves  = 6
)

type scopeSummary struct {
	headerLines []string
	files       []string
	formFields  []string
	moves       []string
}

func (sum scopeSummary) empty() bool {
	return len(sum.headerLines) == 0 && len(sum.files) == 0 && len(sum.formFields) == 0 && len(sum.moves) == 0
}

func (sum scopeSummary) hasOverflow() bool {
	return len(sum.files) > scopePreviewMaxFiles ||
		len(sum.formFields) > scopePreviewMaxFields ||
		len(sum.moves) > scopePreviewMaxMoves
}

func (sum scopeSummary) totalExpandableCount() int {
	total := 0
	if len(sum.files) > scopePreviewMaxFiles {
		total += len(sum.files)
	}
	if len(sum.formFields) > scopePreviewMaxFields {
		total += len(sum.formFields)
	}
	if len(sum.moves) > scopePreviewMaxMoves {
		total += len(sum.moves)
	}
	return total
}

func (sum scopeSummary) compactSubtitle() string {
	var parts []string
	if len(sum.headerLines) > 0 {
		parts = append(parts, sum.headerLines[0])
	}
	if len(sum.files) > 0 {
		parts = append(parts, fmt.Sprintf("%s (%d)", tr("files"), len(sum.files)))
	}
	if len(sum.formFields) > 0 {
		parts = append(parts, fmt.Sprintf("%s (%d)", tr("fields"), len(sum.formFields)))
	}
	if len(sum.moves) > 0 {
		parts = append(parts, fmt.Sprintf("%s (%d)", tr("organize"), len(sum.moves)))
	}
	return strings.Join(parts, " · ")
}

func cleanFullScopePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	hasTrailingSep := strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, "\\")
	clean := filepath.Clean(trimmed)
	if hasTrailingSep && !strings.HasSuffix(clean, string(filepath.Separator)) {
		clean += string(filepath.Separator)
	}
	return clean
}

func scheduleProposalScope(prop assistant.ScheduleProposal) scopeSummary {
	var sum scopeSummary
	if prop.DeliveryChannel != assistant.Draft {
		delPart := tr("delivery") + ": " + channelName(prop.DeliveryChannel)
		if dest := strings.TrimSpace(prop.DeliveryAddress); dest != "" {
			delPart += " · " + dest
		}
		if srv := strings.TrimSpace(prop.DeliveryServer); srv != "" {
			delPart += " · " + srv
		}
		if acc := strings.TrimSpace(prop.DeliveryAccount); acc != "" {
			delPart += " · " + acc
		}
		sum.headerLines = append(sum.headerLines, delPart)
	}
	if prop.PlanMode {
		sum.headerLines = append(sum.headerLines, tr("dsh_plan_active"))
	}
	if wd := cleanFullScopePath(prop.WorkDir); wd != "" {
		sum.headerLines = append(sum.headerLines, tr("workdir")+": "+wd)
	}
	for _, raw := range prop.Paths {
		if pth := cleanFullScopePath(raw); pth != "" {
			sum.files = append(sum.files, pth)
		}
	}
	if webURL := strings.TrimSpace(prop.WebURL); webURL != "" {
		webPart := tr("web") + ": " + webURL
		if lnk := strings.TrimSpace(prop.WebLink); lnk != "" {
			webPart += " · " + tr("link") + ": " + lnk
		}
		sum.headerLines = append(sum.headerLines, webPart)
	}
	if fieldLines := nonEmptyTrimmedLines(prop.WebFields); len(fieldLines) > 0 {
		sum.formFields = append(sum.formFields, fieldLines...)
	}
	return sum
}

func (m *Module) renderScopeSummaryBox(p uikit.Palette, scopeKey string, sum scopeSummary) {
	if sum.empty() {
		return
	}
	overflow := sum.hasOverflow()
	totalExpandable := sum.totalExpandableCount()

	renderMonoLine := func(text string) {
		ui.Text(m.maskFreeText(text)).Selectable().Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.FontSize(p.FS(11)),
			s.Font(p.Mono()),
			s.TextColor(p.TextSecondary),
		).Direction(ui.LeftToRight)
	}

	renderSection := func(label string, items []string, previewMax int, expanded bool) {
		if len(items) == 0 {
			return
		}
		limit := len(items)
		if !expanded && limit > previewMax {
			limit = previewMax
		}
		header := label
		if len(items) > 1 {
			header = fmt.Sprintf("%s (%d)", label, len(items))
		}
		ui.Text(header+":").Selectable().Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.FontSize(p.FS(10.5)),
			s.FontWeight(s.Weight(p.FW(600))),
			s.TextColor(p.TextMuted),
		)
		for _, item := range items[:limit] {
			renderMonoLine("  " + item)
		}
		if !expanded && len(items) > limit {
			renderMonoLine(fmt.Sprintf("  +%d", len(items)-limit))
		}
	}

	ui.DynamicOn(func() struct {
		expanded    bool
		privacyMask bool
	} {
		m.chatRev.Track()
		m.drawerRev.Track()
		return struct {
			expanded    bool
			privacyMask bool
		}{m.expandedScopes[scopeKey], m.privacyMask()}
	}, func(sk struct {
		expanded    bool
		privacyMask bool
	}) {
		expanded := sk.expanded
		ui.Column().Key("as_scope_"+scopeKey).Selectable().Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.Padding(7, 10),
			s.Gap(4),
			s.Radius(8),
			s.Background(p.SurfaceSub.Alpha(0.82)),
			s.BorderWidth(1),
			s.BorderColor(p.Border),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(tr("scope_summary")).Style(
					s.FontSize(p.FS(10.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.TextSecondary),
					s.Grow(1),
					s.MinWidth(0),
					s.SingleLine(true),
				)
				if overflow {
					toggleLabel := i18n.Tf("t_assistant_scope_expand_all", i18n.Args{"count": totalExpandable})
					toggleIcon := uikit.IconChevronRight
					if expanded {
						toggleLabel = tr("scope_collapse")
						toggleIcon = uikit.IconChevronDown
					}
					btn := ui.ButtonBase().Key("as_scope_toggle_"+scopeKey).Label(toggleLabel).Style(
						s.MinHeight(20),
						s.Padding(1, 7),
						s.Radius(5),
						s.Align(s.Center),
						s.Gap(3.5),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
						s.Background(p.Card.Alpha(0.88)),
						s.BorderWidth(1),
						s.BorderColor(p.Border),
						s.Hover(s.Background(p.CardHover), s.BorderColor(p.AccentBorder.Alpha(0.65))),
						uikit.ControlMotion,
					)
					btn.Children(func() {
						ui.Icon(toggleIcon).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(p.Accent), s.NoShrink(true))
						ui.Text(toggleLabel).Style(
							s.FontSize(p.FS(10.5)),
							s.FontWeight(s.Weight(p.FW(600))),
							s.TextColor(p.Accent),
							s.SingleLine(true),
						)
					})
					btn.OnClick(uikit.Action(func() {
						if m.expandedScopes == nil {
							m.expandedScopes = make(map[string]bool)
						}
						m.expandedScopes[scopeKey] = !expanded
						uikit.BatchUI(func() {
							m.chatRev.Bump()
							m.drawerRev.Bump()
						})
					}))
				}
			})

			renderBody := func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(3)).Children(func() {
					for _, ln := range sum.headerLines {
						renderMonoLine(ln)
					}
					renderSection(tr("files"), sum.files, scopePreviewMaxFiles, expanded)
					renderSection(tr("fields"), sum.formFields, scopePreviewMaxFields, expanded)
					renderSection(tr("organize"), sum.moves, scopePreviewMaxMoves, expanded)
				})
			}

			if expanded && overflow {
				sv := ui.ScrollView().Key("as_scope_scroll_"+scopeKey).Style(
					s.Width(s.Fill),
					s.MaxHeight(p.FS(240)),
					s.MinHeight(0),
				)
				uikit.AttachResponsiveWheelScroll(sv, nil)
				sv.Children(renderBody)
			} else {
				renderBody()
			}
		})
	})
}
