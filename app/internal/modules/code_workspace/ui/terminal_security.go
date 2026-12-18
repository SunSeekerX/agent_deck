package ui

import (
	"os"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// terminalPasteConfirmState holds pending paste safety confirmation modal state.
// Closing the modal always clears PendingText and Preview from memory.
type terminalPasteConfirmState struct {
	HistorySeq       uint64
	Open             bool
	SessionID        string
	PaneID           string
	PendingText      string
	ClipboardData    transfer.Data
	Preview          string
	Reason           string
	LineCount        int
	RuneCount        int
	HasUnsafeControl bool
	IsMultiLine      bool
}

// terminalLinkConfirmState holds pending link security confirmation modal state.
type terminalLinkConfirmState struct {
	Open        bool
	SessionID   string
	PaneID      string
	Target      string
	Normalized  string
	Scheme      string
	IsLocalPath bool
	ReasonCode  string
	IDNWarning  string
}

func (m *Module) terminalPastePolicy() termkit.PastePolicy {
	cfg := m.cfg()
	return termkit.PastePolicy{
		TrimPaste:      cfg.Terminal.TrimPasteEnabled(),
		MultiLineWarn:  cfg.Terminal.NormalizedMultiLinePasteWarn(),
		LargePasteWarn: cfg.Terminal.LargePasteWarnEnabled(),
		LargeThreshold: termkit.DefaultLargePasteThresholdRunes,
	}
}

// handleEmbeddedTerminalOnPaste 统一处理内嵌终端剪贴板粘贴：
// 非 Kitty 5522 模式下对纯文件或双格式（文件+匹配路径文本）剪贴板做目标环境路径转换与转义；
// Kitty 5522 模式下保留原始多格式 transfer.Data（含 text/uri-list 与 text/plain）直通给终端应用。
func (m *Module) handleEmbeddedTerminalOnPaste(sessID string, pane *embeddedTermPane, d transfer.Data) bool {
	if pane == nil {
		return false
	}
	if pane.ReadOnly {
		m.notifyReadOnlyBlocked(pane)
		return true
	}
	files, _ := d.Files()
	txt, txtErr := d.Read(transfer.Text)
	kittyMode := pane.kittyPasteMode.Load()
	if !kittyMode && len(files) > 0 && pane.Term != nil && (txtErr != nil || len(txt) == 0 || termkit.ClipboardTextMatchesFiles(string(txt), files)) {
		if m.warnCMDPathPaste(files, pane.Spec) {
			return true
		}
		if formatted := termkit.FormatPathsForLaunchSpec(files, pane.Spec); formatted != "" {
			pane.Term.Paste(formatted)
			return true
		}
	}
	if txtErr == nil && len(txt) > 0 {
		if kittyMode {
			return m.handleEmbeddedTerminalKittyPaste(sessID, pane, d)
		}
		return m.handleEmbeddedTerminalClipboardPaste(sessID, pane, string(txt))
	}
	if !kittyMode && pane.Term != nil {
		if pngBytes, err := d.Read(transfer.PNG); err == nil && termkit.IsValidPNG(pngBytes) {
			return m.pasteEmbeddedTerminalClipboardImageTemp(pane, pngBytes)
		}
		if !m.disableDesktop() {
			if payload, ok := termkit.ReadNativeClipboardImage(); ok {
				if pngBytes, okPNG := termkit.ClipboardImagePayloadToPNG(payload); okPNG {
					return m.pasteEmbeddedTerminalClipboardImageTemp(pane, pngBytes)
				}
			}
		}
	}
	return false
}

// handleEmbeddedTerminalKittyPaste guards clipboard pastes when Kitty paste-events mode (5522) is active.
// Returning false lets MyGo offer the full unmodified transfer.Data (preserving text/plain LF & other MIME formats).
func (m *Module) handleEmbeddedTerminalKittyPaste(sessID string, pane *embeddedTermPane, data transfer.Data) bool {
	if pane == nil {
		return false
	}
	if pane.ReadOnly {
		m.notifyReadOnlyBlocked(pane)
		return true
	}
	raw, _ := data.Read(transfer.Text)
	decision := termkit.EvaluatePasteSafety(string(raw), true, m.terminalPastePolicy())
	if decision.HasUnsafeControl {
		m.toast(i18n.T("t_term_paste_confirm_title"), i18n.T("t_term_paste_stripped_notice"), "info")
	}
	if decision.NeedsConfirm {
		m.openPasteConfirmModal(sessID, pane.ID, decision)
		if !decision.HasUnsafeControl {
			snapshot, err := data.Materialize(data.Formats())
			if err != nil {
				m.closePasteConfirmModal()
				m.toast(i18n.T("t_term_paste_confirm_title"), err.Error(), "error")
				return true
			}
			m.term.PasteConfirm.ClipboardData = snapshot
		}
		return true
	}
	if decision.HasUnsafeControl && pane.Term != nil {
		if decision.Text != "" {
			pane.Term.Paste(decision.Text)
			pane.ViewHandle.Focus()
		}
		return true
	}
	return false
}

// handleEmbeddedTerminalPasteText sends the validated clipboard snapshot through the terminal input stream.
func (m *Module) handleEmbeddedTerminalPasteText(sessID string, pane *embeddedTermPane, raw string) bool {
	if pane == nil {
		return false
	}
	if pane.ReadOnly {
		m.notifyReadOnlyBlocked(pane)
		return true
	}

	decision := termkit.EvaluatePasteSafety(raw, pane.isBracketedPasteActive(), m.terminalPastePolicy())
	if decision.HasUnsafeControl {
		m.toast(i18n.T("t_term_paste_confirm_title"), i18n.T("t_term_paste_stripped_notice"), "info")
	}

	if decision.NeedsConfirm {
		m.openPasteConfirmModal(sessID, pane.ID, decision)
		return true
	}

	if decision.Text == "" {
		return true
	}

	if pane.Term != nil {
		payload := decision.Text
		if !pane.kittyPasteMode.Load() {
			payload = termkit.NormalizePasteForTerminalInput(payload)
		}
		if payload != "" {
			pane.Term.Paste(payload)
			pane.ViewHandle.Focus()
		}
		return true
	}

	if m.isDemo() || m.disableDesktop() {
		pane.DemoLines = append(pane.DemoLines, "$ "+strings.TrimSpace(decision.Text))
		return true
	}
	return true
}

func (m *Module) openPasteConfirmModal(sessID, paneID string, decision termkit.PasteDecision) {
	m.term.PasteConfirm = terminalPasteConfirmState{
		Open:             true,
		SessionID:        sessID,
		PaneID:           paneID,
		PendingText:      decision.Text,
		Preview:          decision.Preview,
		Reason:           decision.Reason,
		LineCount:        decision.LineCount,
		RuneCount:        decision.RuneCount,
		HasUnsafeControl: decision.HasUnsafeControl,
		IsMultiLine:      decision.IsMultiLine,
	}
	m.bumpOverlayVisibility(&m.termRev)
}

func (m *Module) closePasteConfirmModal() {
	wasOpen := m.term.PasteConfirm.Open
	m.term.PasteConfirm = terminalPasteConfirmState{}
	if wasOpen {
		m.bumpOverlayVisibility(&m.termRev)
	}
}

func (m *Module) confirmPasteModal(singleLine bool) {
	st := m.term.PasteConfirm
	m.closePasteConfirmModal()
	if !st.Open || st.PendingText == "" {
		return
	}
	text := st.PendingText
	if singleLine {
		text = collapsePasteToSingleLine(text)
	}
	if text == "" {
		return
	}
	if st.HistorySeq != 0 {
		if singleLine {
			m.submitHistoryCommand(st.HistorySeq, text, false)
		} else {
			m.blockedHistoryInput()
		}
		return
	}
	sess := m.findTerminalSession(st.SessionID)
	if sess == nil {
		return
	}
	pane := sess.Panes[st.PaneID]
	if pane == nil && st.PaneID == "" {
		pane = sess.activePane()
	}
	if pane == nil || pane.Exited {
		return
	}
	if pane.ReadOnly {
		m.notifyReadOnlyBlocked(pane)
		return
	}
	if pane.Term != nil {
		if !singleLine && pane.kittyPasteMode.Load() && len(st.ClipboardData.Formats()) > 0 {
			pane.Term.PasteData(st.ClipboardData)
			pane.ViewHandle.Focus()
			return
		}
		payload := text
		if !pane.kittyPasteMode.Load() {
			payload = termkit.NormalizePasteForTerminalInput(payload)
		}
		if payload != "" {
			pane.Term.Paste(payload)
			pane.ViewHandle.Focus()
		}
		return
	}
	if m.isDemo() || m.disableDesktop() {
		pane.DemoLines = append(pane.DemoLines, "$ "+strings.TrimSpace(text))
	}
}

// collapsePasteToSingleLine flattens CRLF/CR/LF line breaks into single spaces without trailing newlines.
func collapsePasteToSingleLine(text string) string {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	lines := strings.Split(norm, "\n")
	parts := make([]string, 0, len(lines))
	for _, ln := range lines {
		tr := strings.TrimSpace(ln)
		if tr != "" {
			parts = append(parts, tr)
		}
	}
	return strings.Join(parts, " ")
}

func (m *Module) renderTerminalPasteConfirmModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.term.PasteConfirm.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("cws-tpaste", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("cws-tpaste-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(46), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 46)

			ui.Column().Key("cws-tpaste-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(47), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-tpaste-panel").Selectable().Style(style.Width(m.coreModalWidth(520, 48)), style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 460, 24)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_term_paste_confirm_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {

					ui.Row().Unselectable().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Warning), style.NoShrink(true))

						ui.Text(i18n.T("t_term_paste_confirm_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						type pasteMetaKey struct {
							lines  int
							chars  int
							locale string
						}
						ui.DynamicOn(func() pasteMetaKey {
							m.modalRev.Track()
							st := m.term.PasteConfirm
							return pasteMetaKey{lines: st.LineCount, chars: st.RuneCount, locale: i18n.Active()}
						}, func(mk pasteMetaKey) {
							uikit.RenderBadge(p, p.SurfaceSub, p.TextSecondary, i18n.Tf("t_term_paste_confirm_meta", i18n.Args{
								"lines": mk.lines,
								"chars": mk.chars,
							}))
						})
						uikit.RenderIconButton(p, "cws-tpaste-x", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							m.closePasteConfirmModal()
						})

					})

					ui.Column().Style(style.Padding(12, 16), style.Gap(10), style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.Text(func() string {
							m.modalRev.Track()
							reasonKey := "t_term_paste_confirm_multiline"
							switch m.term.PasteConfirm.Reason {
							case "both":
								reasonKey = "t_term_paste_confirm_both"
							case "large":
								reasonKey = "t_term_paste_confirm_large"
							}
							return i18n.T(reasonKey)
						}).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))

						ui.Show(func() bool {
							m.modalRev.Track()
							return m.term.PasteConfirm.HasUnsafeControl
						}, func() {
							ui.Row().Style(style.Width(style.Fill), style.Padding(6, 10), style.Gap(6), style.Radius(7), style.Background(p.WarningSoft), style.Align(style.Center), style.NoShrink(true)).Children(func() {

								ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Warning), style.NoShrink(true))

								ui.Text(i18n.T("t_term_paste_stripped_notice")).Style(style.FontSize(p.FS(11)), style.TextColor(p.Warning), style.Grow(1))
							})
						})

						ui.ScrollView().Key("cws-tpaste-preview-scr").Style(style.Width(style.Fill), style.MaxHeight(200), style.Radius(8), style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.Border)).Children(func() {
							ui.Column().Style(style.Padding(10, 12)).Children(func() {

								ui.Text(func() string {
									m.modalRev.Track()
									return m.term.PasteConfirm.Preview
								}).Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(11.5)), style.TextColor(p.Text)).Direction(ui.LeftToRight)
							})
						})
					})

					ui.Row().Unselectable().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Justify(style.End), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(1, 0, 0, 0)).Children(func() {
						uikit.RenderPillButton(p, "cws-tpaste-cancel", nil, i18n.T("t_term_paste_btn_cancel"), false, func() {
							m.closePasteConfirmModal()
						})

						ui.Show(func() bool {
							m.modalRev.Track()
							return m.term.PasteConfirm.IsMultiLine
						}, func() {
							uikit.RenderPillButton(p, "cws-tpaste-single", uikit.IconCode, i18n.T("t_term_paste_btn_single_line"), false, func() {
								m.confirmPasteModal(true)
							})
						})
						ui.Show(func() bool { m.modalRev.Track(); return m.term.PasteConfirm.HistorySeq == 0 }, func() {
							uikit.RenderPrimaryAction(p, "cws-tpaste-direct", uikit.IconClipboard, i18n.T("t_term_paste_btn_direct"), func() {
								m.confirmPasteModal(false)
							})
						})

					})
				})
			})
		})
	})
}

// handleTerminalLinkOpen enforces termkit.ValidateTerminalLink before opening external URLs or local files.
func (m *Module) handleTerminalLinkOpen(pane *embeddedTermPane, raw string) bool {
	link := strings.TrimSpace(raw)
	if link == "" {
		return false
	}

	validateTarget := link
	hasLineSuffix := false
	if !strings.Contains(link, "://") {
		if pathPart, line, _ := termkit.ParsePathLineCol(link); line > 0 && pathPart != "" && pathPart != link {
			validateTarget = pathPart
			hasLineSuffix = true
		}
	}

	val := termkit.ValidateTerminalLink(validateTarget, m.cfg().Terminal.EffectiveSafeURISchemes(), "")
	switch val.Risk {
	case termkit.LinkBlocked:
		if val.ReasonCode == "remote_unc" {
			m.toast(
				i18n.T("t_term_link_confirm_title"),
				i18n.Tf("t_term_link_blocked_unc", i18n.Args{"target": firstNonEmpty(val.Normalized, link)}),
				"warning",
			)
		} else {
			m.toast(i18n.T("t_term_link_confirm_title"), i18n.T("t_term_link_blocked_unsafe"), "warning")
		}
		return true

	case termkit.LinkNeedsConfirm:
		if hasLineSuffix {
			val.Raw = link
		}
		m.openLinkConfirmModal(pane, val)
		return true
	}

	if !val.IsLocalPath {
		if val.IDNWarning != "" {
			m.openLinkConfirmModal(pane, val)
			return true
		}
		return false
	}

	target := link
	if !hasLineSuffix && val.Normalized != "" {
		target = val.Normalized
	}
	return m.openValidatedLocalTerminalPath(pane, target)
}

func (m *Module) openValidatedLocalTerminalPath(pane *embeddedTermPane, rawPath string) bool {
	pathPart, line, col := termkit.ParsePathLineCol(rawPath)
	if pathPart == "" || strings.HasPrefix(pathPart, "-") || strings.ContainsAny(pathPart, "\x00\r\n") {
		return false
	}

	isWSL := pane != nil && pane.Spec.IsWSL
	distro := ""
	base := ""
	if pane != nil {
		distro = pane.Spec.Distro
		base = strings.TrimSpace(pane.currentDir())
	}

	resolved := pathPart
	if strings.HasPrefix(resolved, "/") {
		isWSL = true
	} else if !filepath.IsAbs(resolved) && !strings.HasPrefix(resolved, `\\`) {
		if strings.HasPrefix(base, "/") {
			isWSL = true
			cleanRel := strings.TrimPrefix(strings.ReplaceAll(resolved, `\`, "/"), "./")
			resolved = strings.TrimRight(base, "/") + "/" + cleanRel
		} else if base != "" {
			resolved = filepath.Join(base, resolved)
		}
	}
	if strings.ContainsAny(resolved, "\x00\r\n") || strings.HasPrefix(resolved, "-") {
		return false
	}

	checkPath := resolved
	if isWSL && strings.HasPrefix(resolved, "/") {
		checkPath = termkit.WSLUnixToUNCPath(distro, resolved)
		if checkPath == "" {
			return true
		}
	}
	// Collect candidate paths so relative compiler/test error paths resolve cleanly across
	// active working directory and all workspace roots even when the shell cwd differs.
	candidates := make([]string, 0, 4)
	seenCand := map[string]struct{}{}
	addCand := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		k := strings.ToLower(filepath.Clean(p))
		if _, ok := seenCand[k]; ok {
			return
		}
		seenCand[k] = struct{}{}
		candidates = append(candidates, p)
	}
	addCand(checkPath)
	if !filepath.IsAbs(pathPart) && !strings.HasPrefix(pathPart, "/") && !strings.HasPrefix(pathPart, `\\`) {
		cleanRel := strings.TrimPrefix(strings.ReplaceAll(pathPart, `\`, "/"), "./")
		if wd := strings.TrimSpace(m.activeWorkingDir()); wd != "" {
			addCand(filepath.Join(wd, filepath.FromSlash(cleanRel)))
		}
		for _, f := range m.codeWS.Data.Folders {
			if strings.TrimSpace(f.Path) != "" {
				addCand(filepath.Join(f.Path, filepath.FromSlash(cleanRel)))
			}
		}
	}

	statFn := m.term.StatPath
	if statFn == nil {
		statFn = os.Stat
	}
	go func() {
		found := ""
		for _, cand := range candidates {
			if info, err := statFn(cand); err == nil && (info == nil || !info.IsDir()) {
				found = cand
				break
			}
		}
		if found == "" {
			return
		}
		m.updateUI(func() {
			m.JumpToLocation(found, line, col)
		})
	}()
	return true
}

func (m *Module) openLinkConfirmModal(pane *embeddedTermPane, val termkit.LinkValidation) {
	paneID := ""
	sessID := ""
	if pane != nil {
		paneID = pane.ID
		for _, s := range m.term.Sessions {
			if s != nil && s.Panes[pane.ID] == pane {
				sessID = s.ID
				break
			}
		}
	}
	m.term.LinkConfirm = terminalLinkConfirmState{
		Open:        true,
		SessionID:   sessID,
		PaneID:      paneID,
		Target:      val.Raw,
		Normalized:  firstNonEmpty(val.Normalized, val.Raw),
		Scheme:      val.Scheme,
		IsLocalPath: val.IsLocalPath,
		ReasonCode:  val.ReasonCode,
		IDNWarning:  val.IDNWarning,
	}
	m.bumpOverlayVisibility(&m.termRev)
}

func (m *Module) closeLinkConfirmModal() {
	wasOpen := m.term.LinkConfirm.Open
	m.term.LinkConfirm = terminalLinkConfirmState{}
	if wasOpen {
		m.bumpOverlayVisibility(&m.termRev)
	}
}

func (m *Module) confirmLinkModal() {
	st := m.term.LinkConfirm
	m.closeLinkConfirmModal()
	if !st.Open || strings.TrimSpace(st.Normalized) == "" {
		return
	}
	var pane *embeddedTermPane
	if sess := m.findTerminalSession(st.SessionID); sess != nil {
		pane = sess.Panes[st.PaneID]
	}
	if st.IsLocalPath {
		if !m.openValidatedLocalTerminalPath(pane, st.Normalized) && !m.disableDesktop() {
			_ = registry.OpenInExplorer(st.Normalized)
		}
		return
	}
	m.openExternalTerminalLink(st.Normalized)
}

func (m *Module) openExternalTerminalLink(target string) {
	if m.disableDesktop() || m.isDemo() {
		return
	}
	if c := m.focusContext; c != nil {
		c.OpenURL(target)
		return
	}
	_ = registry.OpenURL(target)
}

func (m *Module) renderTerminalLinkConfirmModal(p uikit.Palette) {
	ui.Show(func() bool {
		m.modalRev.Track()
		return m.term.LinkConfirm.Open
	}, func() {
		ui.Overlay(func() {
			c := ui.Current()
			mask := uikit.NewDialogMaskLock("cws-tlink", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("cws-tlink-back").Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Background(p.Backdrop), style.ZIndex(47), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 47)

			ui.Column().Key("cws-tlink-wrap").Style(style.Position(style.Absolute), style.Left(0), style.Top(uikit.OverlaySafeTop(c)), style.Right(0), style.Bottom(uikit.DialogMaskHintReserve), style.Align(style.Center), style.Justify(style.Center), style.ZIndex(48), uikit.ModalMotion).PassThrough(true).Children(func() {

				panel := ui.Column().Key("cws-tlink-panel").Selectable().Style(style.Width(m.coreModalWidth(500, 44)), style.MaxHeight(uikit.OverlayMaxHeightLockedFunc(c, 360, 24)), style.Overflow(style.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_term_link_confirm_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 12, false)

				panel.Children(func() {

					ui.Row().Unselectable().Style(style.Padding(12, 16), style.Gap(8), style.Align(style.Center), style.Background(p.Card), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(0, 0, 1, 0)).Children(func() {

						ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(16, 16), style.TextColor(p.Warning), style.NoShrink(true))

						ui.Text(i18n.T("t_term_link_confirm_title")).Style(style.FontSize(p.FS(14)), style.FontWeight(style.Weight(p.FW(700))), style.TextColor(p.Text), style.Grow(1), style.SingleLine(true))
						uikit.RenderIconButton(p, "cws-tlink-x", uikit.IconClose, i18n.T("t_modals_action_close"), false, func() {
							m.closeLinkConfirmModal()
						})

					})

					ui.Column().Style(style.Padding(12, 16), style.Gap(10), style.Grow(1), style.MinHeight(0)).Children(func() {
						ui.Text(func() string {
							m.modalRev.Track()
							st := m.term.LinkConfirm
							var desc string
							switch st.ReasonCode {
							case "executable_ext":
								desc = i18n.Tf("t_term_link_confirm_exec", i18n.Args{"target": st.Normalized})
							default:
								scheme := firstNonEmpty(st.Scheme, "unknown")
								desc = i18n.Tf("t_term_link_confirm_scheme", i18n.Args{
									"scheme": scheme,
									"target": st.Normalized,
								})
							}
							if st.ReasonCode == "" && st.IDNWarning != "" {
								desc = i18n.Tf("t_term_link_idn_warn", i18n.Args{"punycode": st.IDNWarning})
							}
							return desc
						}).Style(style.FontSize(p.FS(12)), style.TextColor(p.TextSecondary))

						ui.Show(func() bool {
							m.modalRev.Track()
							st := m.term.LinkConfirm
							return st.IDNWarning != "" && st.ReasonCode != ""
						}, func() {
							ui.Row().Style(style.Width(style.Fill), style.Padding(6, 10), style.Gap(6), style.Radius(7), style.Background(p.WarningSoft), style.Align(style.Center), style.NoShrink(true)).Children(func() {

								ui.Icon(uikit.IconAlert).Style(uikit.SizeAttr(12.5, 12.5), style.TextColor(p.Warning), style.NoShrink(true))

								ui.Text(func() string {
									m.modalRev.Track()
									return i18n.Tf("t_term_link_idn_warn", i18n.Args{"punycode": m.term.LinkConfirm.IDNWarning})
								}).Style(style.FontSize(p.FS(11)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Warning), style.Grow(1))
							})
						})

						ui.Row().Style(style.Width(style.Fill), style.Padding(8, 10), style.Radius(7), style.Background(p.Canvas), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Gap(6)).Children(func() {

							ui.Icon(uikit.IconLink).Style(uikit.SizeAttr(12, 12), style.TextColor(p.Accent), style.NoShrink(true))

							ui.Text(func() string {
								m.modalRev.Track()
								return m.term.LinkConfirm.Normalized
							}).Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(11.5)), style.TextColor(p.Text), style.Grow(1)).Direction(ui.LeftToRight)
						})
					})

					ui.Row().Unselectable().Style(style.Padding(10, 16), style.Gap(8), style.Align(style.Center), style.Justify(style.End), style.Background(p.SurfaceSub), style.BorderColor(p.Divider), style.NoShrink(true), style.BorderWidth(1, 0, 0, 0)).Children(func() {
						uikit.RenderPillButton(p, "cws-tlink-cancel", nil, i18n.T("t_common_cancel"), false, func() {
							m.closeLinkConfirmModal()
						})

						uikit.RenderDangerAction(p, "cws-tlink-open", uikit.IconExternalLink, i18n.T("t_term_link_btn_open"), func() {
							m.confirmLinkModal()
						})

					})
				})
			})
		})
	})
}

// renderHoveredLinkOverlay renders a non-interactive bottom preview bar for Ctrl/Cmd-hovered terminal links.
func (m *Module) renderHoveredLinkOverlay(p uikit.Palette, paneID, display, idnWarn string) {
	if strings.TrimSpace(display) == "" {
		return
	}

	bar := ui.Row().Key("tlink-hover-"+paneID).Style(style.Position(style.Absolute), style.Left(8), style.Bottom(6), style.MaxWidth(style.Percent(90)), style.Padding(4, 9), style.Gap(6), style.Radius(6), style.Align(style.Center), style.ZIndex(8), style.Background(p.Card.Alpha(0.95)), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: 0, Color: p.ShadowCard})).PassThrough(true)

	bar.Children(func() {

		ui.Icon(uikit.IconLink).Style(uikit.SizeAttr(11, 11), style.TextColor(p.Accent), style.NoShrink(true))

		ui.Text(display).Style(style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoWeight())), style.FontSize(p.FS(10.5)), style.TextColor(p.Text), style.SingleLine(true)).Direction(ui.LeftToRight)
		if idnWarn != "" {
			uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.Tf("t_term_link_idn_warn", i18n.Args{"punycode": idnWarn}))
		}
	})
}
