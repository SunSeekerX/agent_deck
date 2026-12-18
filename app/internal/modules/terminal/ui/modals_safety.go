package ui

import (
	"fmt"
	"sort"
	"strings"

	"agent_deck/internal/core/uikit"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// pasteConfirmModalState 持有粘贴安全二次确认弹窗状态；关闭时立即清空文本内存。
type pasteConfirmModalState struct {
	HistorySeq             uint64
	Open                   bool
	SessionID              string
	PaneID                 string
	FullText               string
	ClipboardData          transfer.Data
	Preview                string
	Reason                 string // "security" | "multiline" | "large" | "both"
	LineCount              int
	RuneCount              int
	HasUnsafeControl       bool
	HasSuspiciousUnicode   bool
	SuspiciousUnicodeCount int
	RiskWarnings           []string
}

func (s *pasteConfirmModalState) clear() {
	s.Open = false
	s.HistorySeq = 0
	s.SessionID = ""
	s.PaneID = ""
	s.FullText = ""
	s.ClipboardData = transfer.Data{}
	s.Preview = ""
	s.Reason = ""
	s.LineCount = 0
	s.RuneCount = 0
	s.HasUnsafeControl = false
	s.HasSuspiciousUnicode = false
	s.SuspiciousUnicodeCount = 0
	s.RiskWarnings = nil
}

// linkConfirmModalState 持有高风险终端超链接二次确认弹窗状态。
type linkConfirmModalState struct {
	Open       bool
	Pane       *terminalPane
	Validation termkit.LinkValidation
}

func (s *linkConfirmModalState) clear() {
	s.Open = false
	s.Pane = nil
	s.Validation = termkit.LinkValidation{}
}

// keybindConflictModalState 持有终端快捷键冲突确认弹窗状态。
type keybindConflictModalState struct {
	Open           bool
	KeysLabel      string
	ExistingAction string
}

func (s *keybindConflictModalState) clear() {
	s.Open = false
	s.KeysLabel = ""
	s.ExistingAction = ""
}

// mruSwitcherModalState 持有 Ctrl+Tab 最近使用会话视觉切换弹窗状态。
type mruSwitcherModalState struct {
	Open        bool
	SelectedIdx int
	Handle      ui.Element
}

// saveSnippetModalState 持有保存当前项目 .wt.json 快捷片段弹窗状态。
type saveSnippetModalState struct {
	Open        bool
	Dir         string
	Name        string
	Input       string
	Description string
	ErrMsg      string
}

func (s *saveSnippetModalState) clear() {
	s.Open = false
	s.Dir = ""
	s.Name = ""
	s.Input = ""
	s.Description = ""
	s.ErrMsg = ""
}

func (m *Module) openPasteConfirmModal(sessID, paneID string, dec termkit.PasteDecision) {
	m.pasteConfirmSeq++
	m.ws.PasteConfirm = pasteConfirmModalState{
		Open:                   true,
		SessionID:              sessID,
		PaneID:                 paneID,
		FullText:               dec.Text,
		Preview:                dec.Preview,
		Reason:                 dec.Reason,
		LineCount:              dec.LineCount,
		RuneCount:              dec.RuneCount,
		HasUnsafeControl:       dec.HasUnsafeControl,
		HasSuspiciousUnicode:   dec.HasSuspiciousUnicode,
		SuspiciousUnicodeCount: dec.SuspiciousUnicodeCount,
		RiskWarnings:           append([]string(nil), dec.RiskWarnings...),
	}
	m.bumpModal()
}

func (m *Module) closePasteConfirmModal() {
	m.ws.PasteConfirm.clear()
	m.bumpModal()
}

func collapsePasteToSingleLine(text string) string {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	parts := strings.Split(norm, "\n")
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		if t := strings.TrimSpace(part); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	return strings.Join(cleaned, " ")
}

func (m *Module) confirmPasteModal(singleLine bool) {
	st := m.ws.PasteConfirm
	payload := st.FullText
	sessID := st.SessionID
	paneID := st.PaneID
	// 先清空敏感剪贴板内存再派发粘贴
	m.ws.PasteConfirm.clear()
	m.bumpModal()
	if payload == "" {
		return
	}
	if singleLine {
		payload = collapsePasteToSingleLine(payload)
		if payload == "" {
			return
		}
	}
	if st.HistorySeq != 0 {
		if singleLine {
			m.submitHistoryCommand(st.HistorySeq, payload, false)
		} else {
			m.blockedHistoryInput()
		}
		return
	}
	pane := m.findPaneAcrossAllSessions(sessID, paneID)
	if pane == nil && paneID == "" && sessID == "" {
		if sess := m.activeTerminalSession(); sess != nil {
			pane = sess.activePane()
		}
	}
	if pane != nil && pane.Term != nil && !pane.Exited {
		if pane.ReadOnly {
			return
		}
		if !singleLine && pane.kittyPasteMode.Load() && len(st.ClipboardData.Formats()) > 0 {
			pane.Term.PasteData(st.ClipboardData)
			pane.ViewHandle.Focus()
			return
		}
		wire := payload
		if !pane.kittyPasteMode.Load() {
			wire = termkit.NormalizePasteForTerminalInput(wire)
		}
		if wire != "" {
			pane.Term.Paste(wire)
			pane.ViewHandle.Focus()
		}
	}
}

func (m *Module) renderPasteConfirmModal(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.ws.PasteConfirm.Open
	}, func() {
		winW := c.Size().Peek().Width
		modalW := m.kvLabelWidth(540, 580)
		if winW > 0 && winW-32 < modalW {
			modalW = max(float32(340), winW-32)
		}

		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("term-paste-confirm", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("term-paste-confirm-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(47), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 47)

			ui.Box().Key("term-paste-confirm-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(48), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-paste-confirm-card").Selectable().Style(style.Width(modalW), style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 520, 24)), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.6)), style.Shadow(style.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_term_paste_confirm_title"))
				mask.BindPanel(card)

				card.Children(func() {
					ui.Row().Style(style.Height(44), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Warning))
						ui.Text(i18n.T("t_term_paste_confirm_title")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						renderBadgeReactive(p, p.WarningSoft, p.Warning, func() string {
							m.modalRev.Track()
							st := m.ws.PasteConfirm
							return i18n.Tf("t_term_paste_confirm_meta", i18n.Args{
								"lines": st.LineCount,
								"chars": st.RuneCount,
							})
						})
						uikit.RenderIconButton(p, "close-paste-confirm", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
							m.closePasteConfirmModal()
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						ui.Text(func() string {
							m.modalRev.Track()
							switch m.ws.PasteConfirm.Reason {
							case "security":
								return i18n.T("t_term_paste_confirm_security")
							case "both":
								return i18n.T("t_term_paste_confirm_both")
							case "large":
								return i18n.T("t_term_paste_confirm_large")
							default:
								return i18n.T("t_term_paste_confirm_multiline")
							}
						}).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))

						ui.Show(func() bool {
							m.modalRev.Track()
							st := m.ws.PasteConfirm
							return st.HasSuspiciousUnicode || len(st.RiskWarnings) > 0
						}, func() {
							ui.Column().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(4), style.Radius(8), style.Background(p.DangerSoft), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(0.5))).Children(func() {
								ui.Show(func() bool {
									m.modalRev.Track()
									return m.ws.PasteConfirm.HasSuspiciousUnicode
								}, func() {
									ui.Text(func() string {
										m.modalRev.Track()
										return i18n.Tf("t_term_paste_warn_bidi_unicode", i18n.Args{"count": m.ws.PasteConfirm.SuspiciousUnicodeCount})
									}).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Danger))
								})
								ui.Show(func() bool {
									m.modalRev.Track()
									return len(m.ws.PasteConfirm.RiskWarnings) > 0
								}, func() {
									ui.Text(func() string {
										m.modalRev.Track()
										return i18n.Tf("t_term_paste_warn_risk_patterns", i18n.Args{"patterns": strings.Join(m.ws.PasteConfirm.RiskWarnings, ", ")})
									}).Style(style.FontSize(p.FS(11.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Danger))
								})
							})
						})

						ui.ScrollView().Key("term-paste-preview-scroll").Style(style.Width(style.Fill), style.MaxHeight(220), style.Radius(8), style.Background(p.CodeBg), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
							ui.Box().Style(style.Width(style.Fill), style.Padding(10, 12)).Direction(ui.LeftToRight).Children(func() {
								ui.Text(func() string {
									m.modalRev.Track()
									return m.ws.PasteConfirm.Preview
								}).Style(style.Font(p.Mono()), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).Direction(ui.LeftToRight)
							})
						})

						ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "paste-confirm-cancel", nil, i18n.T("t_term_paste_btn_cancel"), false, func() {
								m.closePasteConfirmModal()
							})
							ui.Show(func() bool {
								m.modalRev.Track()
								return m.ws.PasteConfirm.LineCount > 1
							}, func() {
								uikit.RenderPillButton(p, "paste-confirm-single", uikit.IconClipboard, i18n.T("t_term_paste_btn_single_line"), false, func() {
									m.confirmPasteModal(true)
								})
							})
							ui.Show(func() bool { m.modalRev.Track(); return m.ws.PasteConfirm.HistorySeq == 0 }, func() {
								uikit.RenderPrimaryAction(p, "paste-confirm-direct", uikit.IconCheck, i18n.T("t_term_paste_btn_direct"), func() {
									m.confirmPasteModal(false)
								})
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) openLinkConfirmModal(pane *terminalPane, val termkit.LinkValidation) {
	m.linkConfirmSeq++
	m.ws.LinkConfirm = linkConfirmModalState{
		Open:       true,
		Pane:       pane,
		Validation: val,
	}
	m.bumpModal()
}

func (m *Module) renderLinkConfirmModal(p uikit.Palette) {
	c := ui.Current()
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.ws.LinkConfirm.Open
	}, func() {
		winW := c.Size().Peek().Width
		modalW := m.kvLabelWidth(520, 560)
		if winW > 0 && winW-32 < modalW {
			modalW = max(float32(340), winW-32)
		}

		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("term-link-confirm", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("term-link-confirm-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(48), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 48)

			ui.Box().Key("term-link-confirm-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(49), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-link-confirm-card").Selectable().Style(style.Width(modalW), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.65)), style.Shadow(style.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_term_link_confirm_title"))
				mask.BindPanel(card)

				card.Children(func() {
					ui.Row().Style(style.Height(44), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconLink).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Warning))
						ui.Text(i18n.T("t_term_link_confirm_title")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "close-link-confirm", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
							m.ws.LinkConfirm.clear()
							m.bumpModal()
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						ui.Text(func() string {
							m.modalRev.Track()
							st := m.ws.LinkConfirm
							target := firstNonEmpty(st.Validation.Normalized, st.Validation.Raw)
							if st.Validation.ReasonCode == "executable_ext" {
								return i18n.Tf("t_term_link_confirm_exec", i18n.Args{"target": target})
							}
							if st.Validation.ReasonCode == "" && st.Validation.IDNWarning != "" {
								return i18n.Tf("t_term_link_idn_warn", i18n.Args{"punycode": st.Validation.IDNWarning})
							}
							return i18n.Tf("t_term_link_confirm_scheme", i18n.Args{
								"scheme": firstNonEmpty(st.Validation.Scheme, "unknown"),
								"target": target,
							})
						}).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text))

						ui.Show(func() bool {
							m.modalRev.Track()
							val := m.ws.LinkConfirm.Validation
							return val.IDNWarning != "" && val.ReasonCode != ""
						}, func() {
							ui.Row().Style(style.Padding(6, 10), style.Radius(7), style.Background(p.WarningSoft), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.4)), style.Align(style.Center), style.Gap(6)).Children(func() {
								ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Warning), style.NoShrink(true))
								ui.Text(func() string {
									m.modalRev.Track()
									return i18n.Tf("t_term_link_idn_warn", i18n.Args{"punycode": m.ws.LinkConfirm.Validation.IDNWarning})
								}).Style(style.FontSize(p.FS(11)), style.Font(p.Mono()), style.TextColor(p.Warning)).Direction(ui.LeftToRight)
							})
						})

						ui.Box().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(7), style.Background(p.CodeBg), style.BorderWidth(1), style.BorderColor(p.Border)).Direction(ui.LeftToRight).Children(func() {
							ui.Text(func() string {
								m.modalRev.Track()
								st := m.ws.LinkConfirm
								return firstNonEmpty(st.Validation.Normalized, st.Validation.Raw)
							}).Style(style.Font(p.Mono()), style.FontSize(p.FS(11.5)), style.TextColor(p.TextSecondary)).Direction(ui.LeftToRight)
						})

						ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "link-confirm-cancel", nil, i18n.T("t_terminal_action_cancel"), false, func() {
								m.ws.LinkConfirm.clear()
								m.bumpModal()
							})
							uikit.RenderDangerAction(p, "link-confirm-open", uikit.IconExternalLink, i18n.T("t_term_link_btn_open"), func() {
								pane := m.ws.LinkConfirm.Pane
								val := m.ws.LinkConfirm.Validation
								m.ws.LinkConfirm.clear()
								m.bumpModal()
								m.openValidatedTerminalLink(pane, val)
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderKeybindConflictModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.ws.KeybindConflict.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("term-kb-conflict", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("term-kb-conflict-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(49), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 49)

			ui.Box().Key("term-kb-conflict-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(50), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-kb-conflict-card").Selectable().Style(style.Width(460), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.Warning.Alpha(0.6)), style.Shadow(style.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_term_cfg_key_conflict_title"))
				mask.BindPanel(card)

				card.Children(func() {
					ui.Row().Style(style.Height(44), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconKey).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Warning))
						ui.Text(i18n.T("t_term_cfg_key_conflict_title")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "close-kb-conflict", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
							m.ws.KeybindConflict.clear()
							m.bumpModal()
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Column().Style(style.Padding(14, 16), style.Gap(12)).Children(func() {
						ui.Text(func() string {
							m.modalRev.Track()
							st := m.ws.KeybindConflict
							return i18n.Tf("t_term_cfg_key_conflict_msg", i18n.Args{
								"keys":     st.KeysLabel,
								"existing": st.ExistingAction,
							})
						}).Style(style.FontSize(p.FS(12)), style.TextColor(p.Text))

						ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "kb-conflict-cancel", nil, i18n.T("t_terminal_action_cancel"), false, func() {
								m.ws.KeybindConflict.clear()
								m.bumpModal()
							})
							uikit.RenderPrimaryAction(p, "kb-conflict-replace", uikit.IconCheck, i18n.T("t_term_cfg_key_conflict_replace"), func() {
								m.ws.KeybindConflict.clear()
								m.bumpModal()
								m.saveTerminalKeybindingDraftInternal(true)
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) mruSortedSessions() []*terminalSession {
	list := make([]*terminalSession, 0, len(m.ws.Sessions))
	for _, s := range m.ws.Sessions {
		if s != nil {
			list = append(list, s)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].LastActiveAt.Equal(list[j].LastActiveAt) {
			return list[i].CreatedAt.After(list[j].CreatedAt)
		}
		return list[i].LastActiveAt.After(list[j].LastActiveAt)
	})
	return list
}

func (m *Module) openMRUSwitcher(step int) {
	list := m.mruSortedSessions()
	if len(list) == 0 {
		return
	}
	if !m.ws.MRUSwitcher.Open {
		m.ws.MRUSwitcher.Open = true
		if len(list) > 1 {
			m.ws.MRUSwitcher.SelectedIdx = 1
		} else {
			m.ws.MRUSwitcher.SelectedIdx = 0
		}
	} else {
		n := len(list)
		m.ws.MRUSwitcher.SelectedIdx = (m.ws.MRUSwitcher.SelectedIdx + step + n) % n
	}
	if m.ws.MRUSwitcher.Handle.Valid() {
		m.ws.MRUSwitcher.Handle.Focus()
	}
}

func (m *Module) renderMRUSwitcherModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		m.sidebarRev.Track()
		return m.ws.MRUSwitcher.Open && len(m.ws.Sessions) > 0
	}, func() {
		ui.Overlay(func() {
			back := ui.Box().Key("term-mru-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(50), uikit.BackdropMotion)
			back.OnClick(m.modalRev.Action(func() {
				m.ws.MRUSwitcher.Open = false
			}))

			ui.Box().Key("term-mru-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(51), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-mru-card").Selectable().Style(style.Width(460), style.MaxHeight(440), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.AccentBorder), style.Shadow(style.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Focusable().AutoFocus().Ref(&m.ws.MRUSwitcher.Handle).
					Role(ui.RoleDialog).Label(i18n.T("t_term_act_mru_switcher"))

				card.OnKey(func(ev ui.KeyEvent) bool {
					list := m.mruSortedSessions()
					n := len(list)
					if n == 0 {
						m.ws.MRUSwitcher.Open = false
						m.bumpModal()
						return true
					}
					if m.ws.MRUSwitcher.SelectedIdx < 0 || m.ws.MRUSwitcher.SelectedIdx >= n {
						m.ws.MRUSwitcher.SelectedIdx = 0
					}
					switch ev.Key {
					case ui.KeyEscape:
						m.ws.MRUSwitcher.Open = false
						m.bumpModal()
						return true
					case ui.KeyEnter:
						chosen := list[m.ws.MRUSwitcher.SelectedIdx]
						m.ws.MRUSwitcher.Open = false
						m.SelectTerminalSession(chosen.ID)
						m.bumpModal()
						m.bumpSessionsAndChrome()
						return true
					case ui.KeyDown:
						m.ws.MRUSwitcher.SelectedIdx = (m.ws.MRUSwitcher.SelectedIdx + 1) % n
						m.bumpModal()
						return true
					case ui.KeyUp:
						m.ws.MRUSwitcher.SelectedIdx = (m.ws.MRUSwitcher.SelectedIdx - 1 + n) % n
						m.bumpModal()
						return true
					case ui.KeyTab:
						if ev.Mods&ui.Shift != 0 {
							m.ws.MRUSwitcher.SelectedIdx = (m.ws.MRUSwitcher.SelectedIdx - 1 + n) % n
						} else {
							m.ws.MRUSwitcher.SelectedIdx = (m.ws.MRUSwitcher.SelectedIdx + 1) % n
						}
						m.bumpModal()
						return true
					}
					return false
				})

				card.Children(func() {
					ui.Row().Style(style.Height(42), style.Padding(0, 14), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconTerminal).Style(uikit.SizeAttr(14.5, 14.5), style.TextColor(p.Accent))
						ui.Text(i18n.T("t_term_act_mru_switcher")).Style(style.FontSize(p.FS(13)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "close-mru-switcher", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
							m.ws.MRUSwitcher.Open = false
							m.bumpModal()
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					type mruListKey struct {
						sidebarRev uint64
						count      int
						activeID   string
					}
					ui.ScrollView().Key("term-mru-scroll").Style(style.Width(style.Fill), style.MaxHeight(360)).Children(func() {
						ui.DynamicOn(func() mruListKey {
							m.sidebarRev.Track()
							return mruListKey{
								sidebarRev: m.sidebarRev.Peek(),
								count:      len(m.ws.Sessions),
								activeID:   m.ws.ActiveSessionID,
							}
						}, func(_ mruListKey) {
							list := m.mruSortedSessions()
							if len(list) == 0 {
								return
							}
							ui.Column().Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(5)).Children(func() {
								for i, s := range list {
									idx := i
									sess := s
									isSel := func() bool {
										m.modalRev.Track()
										selIdx := m.ws.MRUSwitcher.SelectedIdx
										if selIdx < 0 || selIdx >= len(list) {
											selIdx = 0
										}
										return idx == selIdx
									}
									hovered := ui.NewSignal(false)
									row := ui.ButtonBase().Key(fmt.Sprintf("mru-item-%s", sess.ID)).Style(
										style.Width(style.Fill), style.Padding(8, 10), style.Radius(8),
										style.Justify(style.Start), style.Align(style.Center), style.Gap(8),
										style.Cursor(style.CursorPointer), style.BorderWidth(1),
										style.Background(func() style.Color {
											if isSel() {
												return p.CardSelected
											}
											if hovered.Get() {
												return p.CardHover
											}
											return p.Card
										}),
										style.BorderColor(func() style.Color {
											if isSel() {
												return p.Accent
											}
											if hovered.Get() {
												return p.BorderStrong
											}
											return p.Border
										}),
									).Label(sess.displayTitle())
									row.OnHover(func(in bool) { hovered.Set(in) })
									row.Children(func() {
										dotCol := p.TextMuted
										if tc, ok := parseTabColor(sess.TabColor); ok {
											dotCol = tc
										} else if sess.hasRunningPane() {
											dotCol = p.Success
										}

										ui.Box().Style(uikit.SizeAttr(7, 7), style.Radius(99), style.Background(dotCol), style.NoShrink(true))
										ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
											ui.Text(sess.displayTitle()).Style(style.FontSize(p.FS(12)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))
											if dir := shortenTerminalDir(sess.activePane()); dir != "" {
												ui.Text(dir).Style(style.FontSize(p.FS(10.5)), style.Font(p.Mono()), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
											}
										})
										if sess.ID == m.ws.ActiveSessionID {
											uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, "ACTIVE")
										}
									})
									row.OnClick(uikit.BatchAction(func() {
										m.ws.MRUSwitcher.Open = false
										m.SelectTerminalSession(sess.ID)
									}, &m.modalRev, &m.sidebarRev, &m.mainRev))
								}
							})
						})
					})
				})
			})
		})
	})
}

func (m *Module) openSaveSnippetModal(dir, initialCmd string) {
	m.ws.SaveSnippet = saveSnippetModalState{
		Open:  true,
		Dir:   strings.TrimSpace(dir),
		Input: strings.TrimSpace(initialCmd),
	}
	m.bumpModal()
}

func (m *Module) renderSaveSnippetModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.ws.SaveSnippet.Open
	}, func() {
		st := &m.ws.SaveSnippet
		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("term-save-snip", uikit.DialogMaskLockOptions{
				OnClose: m.modalRev.Action(func() {
					st.clear()
				}),
			})
			back := ui.Box().Key("term-save-snip-backdrop").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(51), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 51)

			ui.Box().Key("term-save-snip-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(52), uikit.ModalMotion).PassThrough(true).Children(func() {
				card := ui.Column().Key("term-save-snip-card").Selectable().Style(style.Width(480), style.Radius(13), style.Background(p.Drawer), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 16, Blur: 40, Spread: 0, Color: p.ShadowDrawer})).
					Modal().Role(ui.RoleDialog).Label(i18n.T("t_term_act_save_snippet"))
				mask.BindPanel(card)

				card.Children(func() {
					ui.Row().Style(style.Height(44), style.Padding(0, 16), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Icon(uikit.IconSave).Style(uikit.SizeAttr(15, 15), style.TextColor(p.Accent))
						ui.Text(i18n.T("t_term_act_save_snippet")).Style(style.FontSize(p.FS(13.5)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "close-save-snip", uikit.IconClose, i18n.T("t_terminal_action_close"), false, func() {
							st.clear()
							m.bumpModal()
						})
					})

					ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Background(p.Divider))

					ui.Column().Style(style.Padding(14, 16), style.Gap(10)).Children(func() {
						if st.Dir != "" {
							ui.Box().Style(style.Width(style.Fill), style.Padding(5, 8), style.Radius(6), style.Background(p.CodeBg)).Direction(ui.LeftToRight).Children(func() {
								ui.Text(st.Dir).Style(style.Font(p.Mono()), style.FontSize(p.FS(10.5)), style.TextColor(p.TextMuted), style.SingleLine(true)).Direction(ui.LeftToRight)
							})
						}

						uikit.RenderFieldLabel(p, i18n.T("t_term_act_project_snippets"), "")
						uikit.RenderStyledInput(p, "save-snip-name", &st.Name, "build / test / deploy", i18n.T("t_term_act_project_snippets"), false)

						uikit.RenderFieldLabel(p, i18n.T("t_terminal_kb_input_label"), "")
						uikit.RenderStyledInput(p, "save-snip-input", &st.Input, "npm run dev", i18n.T("t_terminal_kb_input_label"), false)

						uikit.RenderFieldLabel(p, i18n.T("t_terminal_kb_note_label"), "")
						uikit.RenderStyledInput(p, "save-snip-desc", &st.Description, "", i18n.T("t_terminal_kb_note_label"), false)

						ui.Show(func() bool {
							m.modalRev.Track()
							return st.ErrMsg != ""
						}, func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return st.ErrMsg
							}).Style(style.FontSize(p.FS(11)), style.TextColor(p.Danger))
						})

						ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Spacer()
							uikit.RenderPillButton(p, "save-snip-cancel", nil, i18n.T("t_common_cancel"), false, func() {
								st.clear()
								m.bumpModal()
							})
							uikit.RenderPrimaryAction(p, "save-snip-ok", uikit.IconSave, i18n.T("t_common_save"), func() {
								dir := st.Dir
								if dir == "" {
									dir = m.ActiveTerminalCWD()
								}
								savedPath, err := termkit.SaveProjectSnippet(dir, termkit.ProjectSnippet{
									Name:        strings.TrimSpace(st.Name),
									Input:       st.Input,
									Description: strings.TrimSpace(st.Description),
								})
								if err != nil {
									st.ErrMsg = i18n.FormatError(err)
									m.bumpModal()
								} else {
									st.clear()
									m.bumpModal()
									m.bumpMain()
									m.toast(i18n.T("t_term_act_save_snippet"), i18n.Tf("t_term_act_save_snippet_ok", i18n.Args{"path": savedPath}), "success")
								}
							})
						})
					})
				})
			})
		})
	})
}
