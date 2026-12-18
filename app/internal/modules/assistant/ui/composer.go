package ui

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/modules/assistant"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type composerActionKey struct {
	state int // 0=idle, 1=sending, 2=busy
}

type followUpStripKey struct {
	headID   string
	threadID string
	queued   int
	errCode  string
	busy     bool
	preview  string
}

type composerTextSyncKey struct {
	rev  uint64
	text string
}

func (m *Module) renderComposer(p uikit.Palette, empty bool) {
	modelMenuOpen := ui.NewSignal(false)
	permMenuOpen := ui.NewSignal(false)
	reasonMenuOpen := ui.NewSignal(false)
	wdMenuOpen := ui.NewSignal(false)
	attachMenuOpen := ui.NewSignal(false)

	promptSig := ui.NewSignal(m.chatDraft.Instruction)
	firstSync := true
	ui.Watch(promptSig.Get, func(v, _ string) {
		if firstSync {
			firstSync = false
			return
		}
		m.onComposerTextChanged(v)
	})
	ui.Watch(func() composerTextSyncKey {
		m.composerRev.Track()
		return composerTextSyncKey{rev: m.composerRev.Peek(), text: m.chatDraft.Instruction}
	}, func(v, _ composerTextSyncKey) {
		if promptSig.Peek() != v.text {
			promptSig.Set(v.text)
		}
	})

	boxHeight := p.FS(56)
	if empty {
		boxHeight = p.FS(78)
	}

	ui.Column().Key("as_composer_shell").Style(
		s.Width(s.Fill),
		s.MinWidth(0),
		s.NoShrink(true),
		s.Background(p.Card),
		s.BorderWidth(1),
		s.BorderColor(p.Border),
		s.Hover(s.BorderColor(p.BorderStrong)),
		s.Radius(20),
		s.Overflow(s.Clip),
		s.Padding(12, 16, 10, 16),
		s.Gap(8),
		s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 16, Spread: 0, Color: p.ShadowCard}),
		uikit.ControlMotion,
	).Children(func() {
		// Editing-turn banner (only when editing an earlier message).
		ui.Show(func() bool {
			m.composerRev.Track()
			return m.editingTurnID != ""
		}, func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Align(s.Center),
				s.Gap(6),
				s.Padding(4, 10),
				s.Radius(10),
				s.Background(p.AccentSoft.Alpha(0.75)),
				s.BorderWidth(1),
				s.BorderColor(p.AccentBorder.Alpha(0.45)),
			).Children(func() {
				ui.Icon(uikit.IconEdit).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
				ui.Text(tr("edit_resend")).Style(
					s.FontSize(p.FS(11.5)),
					s.FontWeight(s.Weight(p.FW(600))),
					s.TextColor(p.Accent),
					s.Grow(1),
					s.SingleLine(true),
				)
				uikit.RenderIconButton(p, "as_cancel_edit_turn", uikit.IconClose, tr("back"), false, m.cancelEditTurn)
			})
		})

		// Queued & failed follow-up recovery strip (1-click Retry / Clear).
		m.renderFollowUpStrip(p)

		// Active skill chip strip (when user attached a /skill_name).
		m.renderActiveSkillChip(p)

		// Top attachment chips strip (files, folders & multimodal images with remove button).
		ui.Show(func() bool {
			m.composerRev.Track()
			return len(m.chatDraft.Paths) > 0 || len(m.chatDraft.ImagePaths) > 0
		}, func() {
			ui.DynamicOn(func() string {
				m.composerRev.Track()
				return strings.Join(m.chatDraft.Paths, "\x00") + "\x01" + strings.Join(m.chatDraft.ImagePaths, "\x00")
			}, func(_ string) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					for i, rawPath := range m.chatDraft.Paths {
						idx := i
						fullPath := rawPath
						isDir := strings.HasSuffix(fullPath, string(filepath.Separator))
						clean := filepath.Clean(fullPath)
						name := filepath.Base(clean)
						if name == "" || name == "." {
							name = clean
						}
						chip := ui.Row().Key("as_att_"+fullPath).Style(
							s.MinHeight(24),
							s.Padding(2, 6, 2, 8),
							s.Radius(99),
							s.Align(s.Center),
							s.Gap(5),
							s.Background(p.SurfaceSub),
							s.BorderWidth(1),
							s.BorderColor(p.Border),
							s.NoShrink(true),
						)
						chip.Tooltip(clean)
						chip.Children(func() {
							if isDir {
								uikit.RenderFolderIcon(p, uikit.FileIconPackMaterial, name, false, false, 13)
							} else {
								uikit.RenderFileIcon(p, uikit.FileIconPackMaterial, name, 13)
							}
							ui.Text(uikit.TruncateText(name, 24)).Style(
								s.FontSize(p.FS(11)),
								s.FontWeight(s.Weight(p.FW(500))),
								s.TextColor(p.Text),
								s.SingleLine(true),
							)
							rmBtn := ui.ButtonBase().Key("as_att_rm_"+fullPath).Label(tr("remove")).Style(
								uikit.SizeAttr(18, 18),
								s.Radius(99),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(p.DangerSoft)),
							)
							rmBtn.Children(func() {
								ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted))
							})
							rmBtn.OnClick(uikit.Action(func() {
								m.removeAttachment(idx)
							}))
						})
					}

					for i, rawImg := range m.chatDraft.ImagePaths {
						idx := i
						fullPath := rawImg
						clean := filepath.Clean(fullPath)
						name := filepath.Base(clean)
						if name == "" || name == "." {
							name = clean
						}
						chip := ui.Row().Key("as_img_"+fullPath).Style(
							s.MinHeight(24),
							s.Padding(2, 6, 2, 8),
							s.Radius(99),
							s.Align(s.Center),
							s.Gap(5),
							s.Background(p.AccentSoft.Alpha(0.55)),
							s.BorderWidth(1),
							s.BorderColor(p.AccentBorder.Alpha(0.50)),
							s.NoShrink(true),
						)
						chip.Tooltip(clean)
						chip.Children(func() {
							ui.Icon(uikit.IconImage).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
							ui.Text(uikit.TruncateText(name, 22)).Style(
								s.FontSize(p.FS(11)),
								s.FontWeight(s.Weight(p.FW(500))),
								s.TextColor(p.Text),
								s.SingleLine(true),
							)
							rmBtn := ui.ButtonBase().Key("as_img_rm_"+fullPath).Label(tr("remove")).Style(
								uikit.SizeAttr(18, 18),
								s.Radius(99),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Cursor(s.CursorPointer),
								s.Hover(s.Background(p.DangerSoft)),
							)
							rmBtn.Children(func() {
								ui.Icon(uikit.IconClose).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted))
							})
							rmBtn.OnClick(uikit.Action(func() {
								m.removeImageAttachment(idx)
							}))
						})
					}
				})
			})
		})

		// Spacious TextAreaBase honoring SendKey, Slash Palette, @ Mentions, IME, and mid-flight Steer.
		ui.DynamicOn(func() bool {
			m.chatRev.Track()
			return !empty && m.currentChat().Last().Reply.Phase.Busy()
		}, func(busy bool) {
			ph := tr("chat_follow")
			if empty {
				ph = tr("chat_ask")
			} else if busy {
				ph = tr("dsh_steer_hint")
			}
			input := ui.TextAreaBase(promptSig).Placeholder(ph)
			input.OnTextKey(func(k ui.TextKey) bool {
				return m.handleComposerKey(k, input.Composing())
			})
			input.Key("as_chat_input").Label(ph).Style(
				s.Width(s.Fill),
				s.Height(boxHeight),
				s.FontSize(p.FS(13.5)),
				s.TextColor(p.Text),
			)
			m.composerFocus = func() {
				if input != nil && input.Valid() {
					input.Focus()
				}
			}
		})

		// Compact single-row bottom control bar right inside the rounded Composer.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
			// Left quiet Popover pills: Model · Permission · Reasoning · Plan Mode · WorkDir · + Attach.
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(4), s.Wrap(true)).Children(func() {
				m.renderModelSelectorButton(p, modelMenuOpen)
				m.renderPermissionButton(p, permMenuOpen)
				m.renderReasoningButton(p, reasonMenuOpen)
				m.renderPlanModeButton(p)
				m.renderWorkDirButton(p, wdMenuOpen)
				m.renderAttachButton(p, attachMenuOpen)
			})

			// Right Send / Loading / Steer + Follow-Up + Stop actions.
			ui.DynamicOn(func() composerActionKey {
				m.composerRev.Track()
				m.chatRev.Track()
				if m.sending {
					return composerActionKey{state: 1}
				}
				if c := m.currentChat(); c.ID != "" && c.Last().Reply.Phase.Busy() {
					return composerActionKey{state: 2}
				}
				return composerActionKey{state: 0}
			}, func(ak composerActionKey) {
				switch ak.state {
				case 2:
					ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
						steerBtn := uikit.RenderPillButton(p, "as_steer_chat", uikit.IconBolt, tr("dsh_steer_btn"), false, func() {
							m.steerCurrentChat(m.chatDraft.Instruction)
						})
						steerBtn.Style(s.Radius(99), s.MinHeight(28), s.Padding(3, 10))

						followBtn := uikit.RenderPillButton(p, "as_followup_chat", uikit.IconPlus, tr("dsh_followup_btn"), false, func() {
							m.queueFollowUpChat(m.chatDraft)
						})
						followBtn.Style(s.Radius(99), s.MinHeight(28), s.Padding(3, 10))

						stopBtn := uikit.RenderDangerAction(p, "as_stop_chat", uikit.IconStop, tr("stop"), m.stopChat)
						stopBtn.Style(s.Radius(99), s.MinHeight(30), s.Padding(5, 13))
					})
				case 1:
					ui.Row().Style(
						s.MinHeight(30),
						s.Padding(0, 12),
						s.Radius(99),
						s.Align(s.Center),
						s.Gap(6),
						s.Background(p.SurfaceSub),
						s.NoShrink(true),
					).Children(func() {
						uikit.RenderLoadingDots("as-sending", p.Accent, 3)
						ui.Text(tr("loading")).Style(s.FontSize(p.FS(11.5)), s.TextColor(p.TextMuted), s.SingleLine(true))
					})
				default:
					btn := uikit.RenderPrimaryAction(p, "as_send_chat", uikit.IconArrowUp, tr("chat_send"), func() {
						if m.tryExecuteSlashCommand(m.chatDraft.Instruction) {
							return
						}
						m.sendChat(m.chatDraft)
					})
					btn.Style(s.Radius(99), s.MinHeight(30), s.Padding(5, 14))
				}
			})
		})
	})
}

func (m *Module) renderFollowUpStrip(p uikit.Palette) {
	ui.DynamicOn(func() followUpStripKey {
		m.composerRev.Track()
		m.chatRev.Track()
		m.liveRev.Track()
		c := m.currentChat()
		if c.ID == "" {
			return followUpStripKey{}
		}
		queued := m.pendingFollowUpCount(c.ID)
		errCode := m.followUpErrorFor(c.ID)
		if queued == 0 && errCode == "" {
			return followUpStripKey{}
		}
		head := m.chatData.FollowUps[c.ID]
		return followUpStripKey{
			threadID: c.ID,
			queued:   queued,
			errCode:  errCode,
			busy:     c.Last().Reply.Phase.Busy(),
			preview:  head.Instruction, headID: head.ID,
		}
	}, func(fk followUpStripKey) {
		if fk.threadID == "" {
			return
		}
		tid := fk.threadID
		if fk.errCode != "" {
			ui.Row().Key("as_followup_err_"+tid).Selectable().Style(
				s.Width(s.Fill),
				s.MinWidth(0),
				s.Align(s.Center),
				s.Gap(8),
				s.Wrap(true),
				s.Padding(6, 10),
				s.Radius(10),
				s.Background(p.DangerSoft.Alpha(0.85)),
				s.BorderWidth(1),
				s.BorderColor(p.Danger.Alpha(0.40)),
			).Children(func() {
				ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(13, 13), s.TextColor(p.Danger), s.NoShrink(true))
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
						ui.Text(tr("followup_failed")).Style(
							s.FontSize(p.FS(11.5)),
							s.FontWeight(s.Weight(p.FW(600))),
							s.TextColor(p.Danger),
							s.SingleLine(true),
						)
						if fk.queued > 0 {
							uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, fmt.Sprintf("%s (%d)", tr("dsh_followup_queued"), fk.queued))
						}
					})
					if detail := errorCodeText(fk.errCode); detail != "" {
						ui.Text(detail).Style(
							s.Width(s.Fill),
							s.MinWidth(0),
							s.FontSize(p.FS(11)),
							s.TextColor(p.Danger),
						)
					}
					if fk.preview != "" {
						ui.Text(uikit.TruncateText(fk.preview, 84)).Style(
							s.Width(s.Fill),
							s.MinWidth(0),
							s.FontSize(p.FS(11)),
							s.TextColor(p.TextSecondary),
							s.SingleLine(true),
						)
					}
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
					if !fk.busy && fk.queued > 0 {
						retryBtn := uikit.RenderPillButton(p, "as_followup_retry_"+tid, uikit.IconRefresh, tr("followup_retry"), false, func() {
							m.retryFollowUpChat(tid, fk.headID)
						})
						retryBtn.Style(s.MinHeight(24), s.Padding(2, 9))
					}
					clearBtn := uikit.RenderPillButton(p, "as_followup_clear_"+tid, uikit.IconTrash, tr("followup_clear"), false, func() {
						m.clearFollowUpsChat(tid)
					})
					clearBtn.Style(s.MinHeight(24), s.Padding(2, 9))
				})
			})
			return
		}

		ui.Row().Key("as_followup_queue_"+tid).Selectable().Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.Align(s.Center),
			s.Gap(8),
			s.Wrap(true),
			s.Padding(5, 10),
			s.Radius(10),
			s.Background(p.AccentSoft.Alpha(0.55)),
			s.BorderWidth(1),
			s.BorderColor(p.AccentBorder.Alpha(0.45)),
		).Children(func() {
			ui.Icon(uikit.IconClock).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
			uikit.RenderTinyTag(p, p.Card, p.Accent, fmt.Sprintf("%s (%d)", tr("dsh_followup_queued"), fk.queued))
			if fk.preview != "" {
				ui.Text(uikit.TruncateText(fk.preview, 72)).Style(
					s.FontSize(p.FS(11)),
					s.TextColor(p.TextSecondary),
					s.Grow(1),
					s.MinWidth(0),
					s.SingleLine(true),
				)
			} else {
				ui.Spacer()
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
				if !fk.busy {
					retryBtn := uikit.RenderPillButton(p, "as_followup_retry_"+tid, uikit.IconRefresh, tr("followup_retry"), false, func() {
						m.retryFollowUpChat(tid, fk.headID)
					})
					retryBtn.Style(s.MinHeight(24), s.Padding(2, 9))
				}
				clearBtn := uikit.RenderPillButton(p, "as_followup_clear_"+tid, uikit.IconTrash, tr("followup_clear"), false, func() {
					m.clearFollowUpsChat(tid)
				})
				clearBtn.Style(s.MinHeight(24), s.Padding(2, 9))
			})
		})
	})
}

func composerPill(p uikit.Palette, key, ariaLabel string, openSig *ui.Signal[bool], tintFn func() (bg, border s.Color, active bool)) ui.Element {
	return ui.ButtonBase().Key(key).Label(ariaLabel).Style(
		s.MinHeight(26),
		s.Padding(2, 9),
		s.Radius(99),
		s.Align(s.Center),
		s.Gap(4.5),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.BorderWidth(1),
		s.Background(func() s.Color {
			if openSig.Get() {
				return p.AccentSoft
			}
			if tintFn != nil {
				if bg, _, active := tintFn(); active {
					return bg
				}
			}
			return s.Transparent
		}),
		s.BorderColor(func() s.Color {
			if openSig.Get() {
				return p.AccentBorder.Alpha(0.55)
			}
			if tintFn != nil {
				if _, bd, active := tintFn(); active {
					return bd
				}
			}
			return s.Transparent
		}),
		s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.Border)),
		uikit.ControlMotion,
	)
}

func modelBrandID(src assistant.Source) string {
	hay := strings.ToLower(src.Label + " " + src.ID + " " + src.Target)
	switch {
	case strings.Contains(hay, "claude") || strings.Contains(hay, "anthropic"):
		return "claude"
	case strings.Contains(hay, "gpt") || strings.Contains(hay, "openai") || strings.Contains(hay, "codex"):
		return "codex"
	case strings.Contains(hay, "gemini") || strings.Contains(hay, "google"):
		return "gemini"
	case strings.Contains(hay, "grok") || strings.Contains(hay, "xai"):
		return "grokbuild"
	case strings.Contains(hay, "deepseek"):
		return "dsh"
	case strings.Contains(hay, "kiro"):
		return "kiro"
	case strings.Contains(hay, "qwen"):
		return "qwen_code"
	case strings.Contains(hay, "kimi") || strings.Contains(hay, "moonshot"):
		return "kimi"
	case strings.Contains(hay, "minimax"):
		return "mcode"
	default:
		return ""
	}
}

func (m *Module) renderModelSelectorButton(p uikit.Palette, openSig *ui.Signal[bool]) {
	btn := composerPill(p, "as_model_btn", tr("model_select"), openSig, func() (s.Color, s.Color, bool) {
		m.composerRev.Track()
		if strings.TrimSpace(m.chatDraft.Engine) != "" && m.source(m.chatDraft.Engine).ID == "" {
			return p.WarningSoft.Alpha(0.65), p.Warning.Alpha(0.45), true
		}
		return s.Transparent, s.Transparent, false
	})
	btn.Tooltip(func() string {
		m.composerRev.Track()
		src := m.source(m.chatDraft.Engine)
		if src.ID == "" {
			if strings.TrimSpace(m.chatDraft.Engine) != "" {
				return tr("error_source")
			}
			return tr("model_none")
		}
		return m.sourceTooltip(src)
	})
	btn.Children(func() {
		ui.DynamicOn(func() string {
			m.composerRev.Track()
			return modelBrandID(m.source(m.chatDraft.Engine))
		}, func(brandID string) {
			if brandID != "" && uikit.LookupBrandIcon(brandID) != nil {
				uikit.RenderAgentGlyph(p, brandID, 12.5, p.Text)
				return
			}
			ui.Icon(uikit.IconSparkle).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
		})
		ui.Text(func() string {
			m.composerRev.Track()
			src := m.source(m.chatDraft.Engine)
			if src.ID == "" {
				return tr("model_none")
			}
			txt := modelButtonLabel(maskAssistantSource(src, m.privacyMask()))
			if rev := m.source(m.chatDraft.Reviewer); rev.ID != "" {
				txt += " + " + uikit.TruncateText(shortModelName(maskAssistantSource(rev, m.privacyMask())), 10)
			}
			return txt
		}).Style(
			s.FontSize(p.FS(11.5)),
			s.FontWeight(s.Weight(p.FW(600))),
			s.TextColor(p.Text),
			s.MaxWidth(p.FS(236)),
			s.SingleLine(true),
		)
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
	})

	btn.PopoverMenuButton(func(menu *ui.Menu) {
		curEngine := m.chatDraft.Engine
		addGroup := func(header string, list []assistant.Source, needSep *bool) {
			if len(list) == 0 {
				return
			}
			if *needSep {
				menu.Separator()
			}
			*needSep = true
			menu.Item(header).Disabled(true)
			labels := m.sourceMenuLabels(list)
			for idx, item := range list {
				src := item
				lbl := labels[idx]
				menu.Item(lbl).Icon(uikit.MenuIconForSVG(uikit.IconSparkle)).Checked(curEngine == src.ID).OnClick(uikit.Action(func() {
					m.selectModelSource(src.ID)
				}))
			}
		}

		needSep := false
		if len(m.gatewaySources)+len(m.configuredSources)+len(m.customSources)+len(m.localAgentSources) > 0 {
			addGroup(tr("model_group_gateway"), m.gatewaySources, &needSep)
			addGroup(tr("model_group_configured"), m.configuredSources, &needSep)
			addGroup(tr("model_group_custom"), m.customSources, &needSep)
			addGroup(tr("model_group_local_agent"), m.localAgentSources, &needSep)
		} else if fallback := m.nonCLISources(); len(fallback) > 0 {
			addGroup(tr("model_group_configured"), fallback, &needSep)
		} else {
			menu.Item(tr("model_none")).Disabled(true)
			needSep = true
		}

		allModels := m.nonCLISources()
		if len(allModels) > 0 {
			if needSep {
				menu.Separator()
			}
			menu.Submenu(tr("reviewer_menu"), func(sub *ui.Menu) {
				curRev := m.chatDraft.Reviewer
				sub.Item(tr("off")).Checked(curRev == "").OnClick(uikit.Action(func() {
					m.chatDraft.Reviewer = ""
					m.settings.DefaultReviewer = ""
					m.composerRev.Bump()
					m.saveSettingsAsync()
				}))
				sub.Separator()
				labels := m.sourceMenuLabels(allModels)
				for idx, item := range allModels {
					src := item
					sub.Item(labels[idx]).Checked(curRev == src.ID).OnClick(uikit.Action(func() {
						m.chatDraft.Reviewer = src.ID
						m.settings.DefaultReviewer = src.ID
						m.composerRev.Bump()
						m.saveSettingsAsync()
					}))
				}
			})
		}

		menu.Separator()
		menu.Item(tr("service_manage")).Icon(uikit.MenuIconForSVG(uikit.IconSliders)).OnClick(uikit.Action(m.openSetupDrawer))
	}, ui.PopoverMenuButtonOptions{Open: openSig})
}

func permissionLabel(mode assistant.PermissionMode) string {
	switch mode {
	case assistant.PermWriteConfirm:
		return tr("perm_write")
	case assistant.PermSafe:
		return tr("perm_safe")
	default:
		return tr("perm_auto")
	}
}

func (m *Module) renderPermissionButton(p uikit.Palette, openSig *ui.Signal[bool]) {
	permColor := func(mode assistant.PermissionMode) s.Color {
		switch mode {
		case assistant.PermWriteConfirm:
			return p.Warning
		case assistant.PermSafe:
			return p.TextSecondary
		default:
			return p.Success
		}
	}

	btn := composerPill(p, "as_perm_btn", tr("perm_menu"), openSig, func() (s.Color, s.Color, bool) {
		m.composerRev.Track()
		switch m.effectivePermMode() {
		case assistant.PermAuto:
			return p.SuccessSoft.Alpha(0.55), s.Transparent, true
		case assistant.PermWriteConfirm:
			return p.WarningSoft.Alpha(0.55), s.Transparent, true
		default:
			return s.Transparent, s.Transparent, false
		}
	})
	btn.Children(func() {
		ui.Show(func() bool {
			m.composerRev.Track()
			return m.effectivePermMode() == assistant.PermAuto
		}, func() {
			ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(11.5, 11.5), s.NoShrink(true), s.TextColor(p.Success))
		}, func() {
			ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(11.5, 11.5), s.NoShrink(true), s.TextColor(func() s.Color {
				m.composerRev.Track()
				return permColor(m.effectivePermMode())
			}))
		})
		ui.Text(func() string {
			m.composerRev.Track()
			return permissionLabel(m.effectivePermMode())
		}).Style(
			s.FontSize(p.FS(11.5)),
			s.FontWeight(s.Weight(p.FW(600))),
			s.TextColor(func() s.Color {
				m.composerRev.Track()
				return permColor(m.effectivePermMode())
			}),
			s.SingleLine(true),
		)
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
	})

	btn.PopoverMenuButton(func(menu *ui.Menu) {
		cur := m.effectivePermMode()
		modes := []struct {
			mode assistant.PermissionMode
			icon *ui.SVG
		}{
			{assistant.PermAuto, uikit.IconBolt},
			{assistant.PermWriteConfirm, uikit.IconShield},
			{assistant.PermSafe, uikit.IconShield},
		}
		for _, item := range modes {
			md := item.mode
			menu.Item(permissionLabel(md)).Icon(uikit.MenuIconForSVG(item.icon)).Checked(cur == md).OnClick(uikit.Action(func() {
				uikit.BatchUI(func() {
					m.permMode = md
					m.settings.PermissionMode = md
					m.composerRev.Bump()
					m.drawerRev.Bump()
				})
				m.saveSettingsAsync()
			}))
		}
	}, ui.PopoverMenuButtonOptions{Open: openSig})
}

func reasonLabel(lv assistant.ReasoningLevel) string {
	switch lv {
	case assistant.ReasoningOff:
		return tr("reason_off")
	case assistant.ReasoningLow:
		return tr("reason_low")
	case assistant.ReasoningMedium:
		return tr("reason_medium")
	case assistant.ReasoningHigh:
		return tr("reason_high")
	default:
		return tr("reason_auto")
	}
}

func (m *Module) renderReasoningButton(p uikit.Palette, openSig *ui.Signal[bool]) {
	btn := composerPill(p, "as_reason_btn", tr("reason_menu"), openSig, func() (s.Color, s.Color, bool) {
		m.composerRev.Track()
		if m.reasoning == assistant.ReasoningHigh || m.reasoning == assistant.ReasoningMedium {
			return p.PurpleSoft.Alpha(0.55), s.Transparent, true
		}
		return s.Transparent, s.Transparent, false
	})
	btn.Children(func() {
		ui.Icon(uikit.IconLayers).Style(uikit.SizeAttr(11.5, 11.5), s.NoShrink(true), s.TextColor(func() s.Color {
			m.composerRev.Track()
			if m.reasoning == assistant.ReasoningHigh || m.reasoning == assistant.ReasoningMedium {
				return p.Purple
			}
			return p.TextMuted
		}))
		ui.Text(func() string {
			m.composerRev.Track()
			return reasonLabel(m.reasoning)
		}).Style(
			s.FontSize(p.FS(11.5)),
			s.FontWeight(s.Weight(p.FW(500))),
			s.TextColor(p.TextSecondary),
			s.SingleLine(true),
		)
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
	})

	btn.PopoverMenuButton(func(menu *ui.Menu) {
		cur := m.reasoning
		if cur == "" {
			cur = assistant.ReasoningAuto
		}
		for _, lv := range settingsReasonOrder {
			level := lv
			menu.Item(reasonLabel(level)).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).Checked(cur == level).OnClick(uikit.Action(func() {
				uikit.BatchUI(func() {
					m.reasoning = level
					m.settings.Reasoning = level
					m.composerRev.Bump()
					m.drawerRev.Bump()
				})
				m.saveSettingsAsync()
			}))
		}
	}, ui.PopoverMenuButtonOptions{Open: openSig})
}

func (m *Module) renderWorkDirButton(p uikit.Palette, openSig *ui.Signal[bool]) {
	btn := composerPill(p, "as_composer_workdir", tr("workdir"), openSig, func() (s.Color, s.Color, bool) {
		m.composerRev.Track()
		if strings.TrimSpace(m.chatDraft.WorkDir) != "" {
			return p.AccentSoft.Alpha(0.50), s.Transparent, true
		}
		return s.Transparent, s.Transparent, false
	})
	btn.Tooltip(func() string {
		m.composerRev.Track()
		wd := strings.TrimSpace(m.chatDraft.WorkDir)
		if wd == "" {
			return tr("workdir_pick")
		}
		return wd
	})
	btn.Children(func() {
		ui.Icon(uikit.IconFolder).Style(uikit.SizeAttr(11.5, 11.5), s.NoShrink(true), s.TextColor(func() s.Color {
			m.composerRev.Track()
			if strings.TrimSpace(m.chatDraft.WorkDir) != "" {
				return p.Accent
			}
			return p.TextMuted
		}))
		ui.Text(func() string {
			m.composerRev.Track()
			wd := strings.TrimSpace(m.chatDraft.WorkDir)
			if wd == "" {
				return tr("workdir")
			}
			base := filepath.Base(wd)
			if base == "" || base == "." || base == string(filepath.Separator) {
				base = wd
			}
			return uikit.TruncateText(base, 12)
		}).Style(
			s.FontSize(p.FS(11.5)),
			s.FontWeight(s.Weight(p.FW(500))),
			s.TextColor(func() s.Color {
				m.composerRev.Track()
				if strings.TrimSpace(m.chatDraft.WorkDir) != "" {
					return p.Text
				}
				return p.TextSecondary
			}),
			s.SingleLine(true),
		)
		ui.Icon(uikit.IconChevronDown).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextMuted), s.NoShrink(true))
	})

	btn.PopoverMenuButton(func(menu *ui.Menu) {
		wd := strings.TrimSpace(m.chatDraft.WorkDir)
		if wd != "" {
			menu.Item(uikit.TruncateText(wd, 48)).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).Disabled(true)
			menu.Separator()
		}
		menu.Item(tr("workdir_pick")).Icon(uikit.MenuIconForSVG(uikit.IconFolder)).OnClick(uikit.Action(func() {
			m.pickWorkDir()
		}))
		if wd != "" {
			menu.Item(tr("workdir_clear")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).OnClick(uikit.Action(func() {
				m.setWorkDir("")
			}))
		}
	}, ui.PopoverMenuButtonOptions{Open: openSig})
}

func (m *Module) renderPlanModeButton(p uikit.Palette) {
	btn := ui.ButtonBase().Key("as_plan_btn").Label(tr("dsh_plan_mode")).Tooltip(tr("dsh_slash_plan")).Style(
		s.MinHeight(26),
		s.Padding(2, 9),
		s.Radius(99),
		s.Align(s.Center),
		s.Gap(4.5),
		s.Cursor(s.CursorPointer),
		s.NoShrink(true),
		s.BorderWidth(1),
		s.Background(func() s.Color {
			m.composerRev.Track()
			if m.planMode {
				return p.PurpleSoft.Alpha(0.75)
			}
			return s.Transparent
		}),
		s.BorderColor(func() s.Color {
			m.composerRev.Track()
			if m.planMode {
				return p.Purple.Alpha(0.50)
			}
			return s.Transparent
		}),
		s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.Border)),
		uikit.ControlMotion,
	)
	btn.Children(func() {
		ui.Icon(uikit.IconRules).Style(uikit.SizeAttr(11.5, 11.5), s.NoShrink(true), s.TextColor(func() s.Color {
			m.composerRev.Track()
			if m.planMode {
				return p.Purple
			}
			return p.TextMuted
		}))
		ui.Text(func() string {
			m.composerRev.Track()
			if m.planMode {
				return tr("dsh_plan_active")
			}
			return tr("dsh_plan_mode")
		}).Style(
			s.FontSize(p.FS(11.5)),
			s.FontWeight(func() s.Weight {
				m.composerRev.Track()
				if m.planMode {
					return s.Weight(p.FW(600))
				}
				return s.Weight(p.FW(500))
			}),
			s.TextColor(func() s.Color {
				m.composerRev.Track()
				if m.planMode {
					return p.Purple
				}
				return p.TextSecondary
			}),
			s.SingleLine(true),
		)
	})
	btn.OnClick(uikit.Action(m.togglePlanMode))
}

func (m *Module) renderAttachButton(p uikit.Palette, openSig *ui.Signal[bool]) {
	btn := composerPill(p, "as_attach_btn", tr("attach"), openSig, func() (s.Color, s.Color, bool) {
		m.composerRev.Track()
		if len(m.chatDraft.Paths) > 0 || len(m.chatDraft.ImagePaths) > 0 {
			return p.AccentSoft.Alpha(0.50), s.Transparent, true
		}
		return s.Transparent, s.Transparent, false
	})
	btn.Children(func() {
		ui.Icon(uikit.IconPlus).Style(uikit.SizeAttr(11.5, 11.5), s.TextColor(p.TextSecondary), s.NoShrink(true))
		ui.Text(func() string {
			m.composerRev.Track()
			if n := len(m.chatDraft.Paths) + len(m.chatDraft.ImagePaths); n > 0 {
				return fmt.Sprintf("%s (%d)", tr("attach"), n)
			}
			return tr("attach")
		}).Style(
			s.FontSize(p.FS(11.5)),
			s.FontWeight(s.Weight(p.FW(500))),
			s.TextColor(p.TextSecondary),
			s.SingleLine(true),
		)
	})

	btn.PopoverMenuButton(func(menu *ui.Menu) {
		menu.Item(tr("files")).Icon(uikit.MenuIconForSVG(uikit.IconFilePlus)).OnClick(uikit.Action(func() {
			m.pick(false)
		}))
		menu.Item(tr("folder")).Icon(uikit.MenuIconForSVG(uikit.IconFolderPlus)).OnClick(uikit.Action(func() {
			m.pick(true)
		}))
		menu.Separator()
		menu.Item(tr("dsh_image_add")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).OnClick(uikit.Action(func() {
			m.pickImages()
		}))
		menu.Item(tr("dsh_image_paste")).Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).OnClick(uikit.Action(func() {
			m.pasteClipboardImage()
		}))
		if len(m.extras) > 0 {
			menu.Separator()
			cliEnabled := m.settings.CLIDelegateEnabled()
			menu.Item(tr("cli_tools")).Icon(uikit.MenuIconForSVG(uikit.IconTerminal)).Checked(cliEnabled).OnClick(uikit.Action(func() {
				next := !cliEnabled
				uikit.BatchUI(func() {
					m.settings.AllowCLIDelegate = next
					m.settings.DisableCLIDelegate = !next
					m.allowCLI = next
					m.composerRev.Bump()
					m.drawerRev.Bump()
				})
				m.saveSettingsAsync()
			}))
		}
	}, ui.PopoverMenuButtonOptions{Open: openSig})
}
