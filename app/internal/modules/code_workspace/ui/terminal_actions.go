package ui

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	termtheme "agent_deck/internal/drivers/terminal/theme"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	embeddedReadOnlyToastCooldown = 1500 * time.Millisecond
	embeddedMissingCmdCooldown    = 10 * time.Second
)

// --- Task 1: Embedded Terminal Floating Search (Windows Terminal-Style) ---

func (m *Module) openEmbeddedTerminalSearch(sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	sess.ensureSearchSignals()
	sess.SearchOpen.Set(true)
	q := sess.SearchQuery.Peek()
	if ap := sess.activePane(); ap != nil && ap.Term != nil {
		if q != "" {
			ap.Term.Search(q)
			sess.SearchStatus.Set(ap.Term.SearchStatus())
		} else {
			sess.SearchStatus.Set(terminal.SearchStatus{})
		}
	}
	if sess.SearchInput != nil && sess.SearchInput.Valid() {
		sess.SearchInput.Focus()
		sess.SearchInput.SetTextSelection(0, math.MaxInt)
	}
}

func (m *Module) closeEmbeddedTerminalSearch(sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	sess.ensureSearchSignals()
	sess.SearchOpen.Set(false)
	sess.SearchStatus.Set(terminal.SearchStatus{})
	for _, pane := range sess.Panes {
		if pane != nil {
			pane.SearchStatus = terminal.SearchStatus{}
			if pane.Term != nil {
				pane.Term.EndSearch()
			}
		}
	}
	if ap := sess.activePane(); ap != nil && ap.ViewHandle.Valid() {
		ap.ViewHandle.Focus()
	}
}

func (m *Module) toggleEmbeddedTerminalSearch(sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	if sess.isSearchOpen() {
		m.closeEmbeddedTerminalSearch(sess)
		return
	}
	m.openEmbeddedTerminalSearch(sess)
}

func (m *Module) applyEmbeddedTerminalSearchQuery(sess *embeddedTermSession, q string) {
	if sess == nil {
		return
	}
	sess.ensureSearchSignals()
	ap := sess.activePane()
	if ap == nil || ap.Term == nil {
		if q == "" {
			sess.SearchStatus.Set(terminal.SearchStatus{})
		}
		return
	}
	if q == "" {
		ap.Term.EndSearch()
		ap.SearchStatus = terminal.SearchStatus{}
		sess.SearchStatus.Set(terminal.SearchStatus{})
		return
	}
	if sess.SearchOpen.Peek() {
		ap.Term.Search(q)
		st := ap.Term.SearchStatus()
		ap.SearchStatus = st
		sess.SearchStatus.Set(st)
	}
}

func (m *Module) renderEmbeddedTerminalFloatingFind(p uikit.Palette, sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	sess.ensureSearchSignals()
	card := uikit.RenderFloatingFindOverlay(p, uikit.FloatingFindBarProps{
		Key:         "cws-tfind-" + sess.ID,
		Query:       sess.SearchQuery,
		InputRef:    &sess.SearchInput,
		Placeholder: i18n.T("t_terminal_search_placeholder"),
		AriaLabel:   i18n.T("t_terminal_search_label"),
		StatusText: func() string {
			q := sess.SearchQuery.Get()
			if q == "" {
				return ""
			}
			st := sess.SearchStatus.Get()
			if st.Total > 0 {
				return fmt.Sprintf("%d / %d", st.Selected, st.Total)
			}
			if st.Searching {
				return i18n.T("t_terminal_search_searching")
			}
			return i18n.T("t_codews_find_no_match")
		},
		StatusIsEmpty: func() bool {
			q := sess.SearchQuery.Get()
			if q == "" {
				return false
			}
			st := sess.SearchStatus.Get()
			return st.Total == 0 && !st.Searching
		},
		PrevLabel:   i18n.T("t_codews_find_prev"),
		NextLabel:   i18n.T("t_codews_find_next"),
		CloseTip:    i18n.T("t_common_close_esc"),
		TopOffset:   8,
		RightOffset: 18,
		OnNext: func() {
			if ap := sess.activePane(); ap != nil && ap.Term != nil {
				if q := sess.SearchQuery.Peek(); q != "" {
					ap.Term.Search(q)
					ap.Term.SearchNext()
					st := ap.Term.SearchStatus()
					ap.SearchStatus = st
					sess.SearchStatus.Set(st)
				}
			}
		},
		OnPrev: func() {
			if ap := sess.activePane(); ap != nil && ap.Term != nil {
				if q := sess.SearchQuery.Peek(); q != "" {
					ap.Term.Search(q)
					ap.Term.SearchPrevious()
					st := ap.Term.SearchStatus()
					ap.SearchStatus = st
					sess.SearchStatus.Set(st)
				}
			}
		},
		OnClose: func() {
			m.closeEmbeddedTerminalSearch(sess)
		},
	})
	card.OnKey(func(k ui.KeyEvent) bool {
		if (k.Mods == ui.Ctrl || k.Mods == ui.Cmd) && k.Key == ui.KeyF {
			if sess.SearchInput != nil && sess.SearchInput.Valid() {
				sess.SearchInput.Focus()
				sess.SearchInput.SetTextSelection(0, math.MaxInt)
			}
			return true
		}
		return false
	})
	if sess.SearchInput != nil && sess.SearchInput.Valid() && sess.SearchQuery.Peek() != "" {
		sess.SearchInput.SetTextSelection(0, math.MaxInt)
	}
}

// --- Task 2: Close-on-Exit Policy, Taskbar Progress, Read-Only & OSC Status Badges ---

func shouldAutoCloseOnExit(mode string, exitCode int, startFailed bool) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "always":
		return true
	case "graceful":
		return exitCode == 0
	case "automatic":
		return exitCode == 0 && !startFailed
	default: // "never"
		return false
	}
}

func formatEmbeddedExitBanner(mode string, exitCode int) string {
	if shouldAutoCloseOnExit(mode, exitCode, false) {
		return ""
	}
	if exitCode == 0 {
		return "\r\n\x1b[2m[" + i18n.Tf("t_term_exit_banner_ok", i18n.Args{"code": exitCode}) + "]\x1b[0m\r\n"
	}
	return "\r\n\x1b[33m[" + i18n.Tf("t_term_exit_banner_err", i18n.Args{"code": exitCode}) + "]\x1b[0m\r\n"
}

func (m *Module) syncWorkspaceTaskbarProgress() {
	wc, ok := host.UseService[host.WindowControlPort](m.host)
	if !ok || wc == nil {
		return
	}
	var reports []termkit.ProgressReport
	for _, sess := range m.term.Sessions {
		if sess == nil {
			continue
		}
		for _, pane := range sess.Panes {
			if pane == nil || !pane.Running || pane.Exited {
				continue
			}
			if pane.Progress.State != termkit.ProgressCleared {
				reports = append(reports, pane.Progress)
			}
		}
	}
	agg := termkit.AggregateTaskbarProgress(reports)
	wc.SetTaskbarProgress(int(agg.State), agg.Percent)
}

func (m *Module) notifyReadOnlyBlocked(pane *embeddedTermPane) {
	if pane == nil {
		return
	}
	now := time.Now()
	if !pane.LastReadOnlyToastAt.IsZero() && now.Sub(pane.LastReadOnlyToastAt) < embeddedReadOnlyToastCooldown {
		return
	}
	pane.LastReadOnlyToastAt = now
	m.toast(i18n.T("t_term_act_readonly_on"), i18n.T("t_term_act_readonly_blocked"), "warning")
}

func (m *Module) toggleEmbeddedPaneReadOnly(pane *embeddedTermPane) {
	if pane == nil {
		return
	}
	pane.ReadOnly = !pane.ReadOnly
	if pane.ReconnectConn != nil {
		pane.ReconnectConn.SetReadOnly(pane.ReadOnly)
	}
}

func (m *Module) onTerminalMissingCommand(pane *embeddedTermPane, cmd string) {
	if pane == nil || strings.TrimSpace(cmd) == "" {
		return
	}
	now := time.Now()
	if !pane.LastMissingCmdAt.IsZero() && now.Sub(pane.LastMissingCmdAt) < embeddedMissingCmdCooldown {
		return
	}
	pane.LastMissingCmdAt = now
	m.toast(
		i18n.T("t_terminal_default_title"),
		i18n.Tf("t_term_act_quickfix_hint", i18n.Args{"cmd": strings.TrimSpace(cmd)}),
		"info",
	)
}

func (m *Module) renderPaneProgressBadge(p uikit.Palette, prog termkit.ProgressReport) {
	if prog.State == termkit.ProgressCleared {
		return
	}
	bg, fg := p.AccentSoft, p.Accent
	label := i18n.Tf("t_term_badge_progress", i18n.Args{"percent": prog.Percent})
	switch prog.State {
	case termkit.ProgressError:
		bg, fg = p.DangerSoft, p.Danger
	case termkit.ProgressPaused:
		bg, fg = p.WarningSoft, p.Warning
	case termkit.ProgressIndeterminate:
		label = "..."
	}
	uikit.RenderTinyTag(p, bg, fg, label)
}

func (m *Module) renderPaneStatusBadges(p uikit.Palette, pane *embeddedTermPane) {
	if pane == nil {
		return
	}
	if pane.Progress.State != termkit.ProgressCleared {
		m.renderPaneProgressBadge(p, pane.Progress)
	}
	if pane.ReadOnly {
		uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_term_badge_readonly"))
	}
	if pane.Exited {
		if pane.ExitCode != 0 {
			uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.Tf("t_term_badge_exit_err", i18n.Args{"code": pane.ExitCode}))
		} else {
			uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_term_badge_exit_ok"))
		}
		return
	}
	if pane.HasLastCmdExit && pane.LastCmdExitCode != 0 {
		uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.Tf("t_term_badge_exit_err", i18n.Args{"code": pane.LastCmdExitCode}))
	}
}

// renderSessionStatusBadges renders aggregated progress, read-only, and exit code tags for session card headers.
func (m *Module) renderSessionStatusBadges(p uikit.Palette, sess *embeddedTermSession) {
	if sess == nil {
		return
	}
	var reports []termkit.ProgressReport
	anyRO := false
	for _, pane := range sess.Panes {
		if pane == nil {
			continue
		}
		if pane.ReadOnly {
			anyRO = true
		}
		if pane.Running && !pane.Exited && pane.Progress.State != termkit.ProgressCleared {
			reports = append(reports, pane.Progress)
		}
	}
	if len(reports) > 0 {
		m.renderPaneProgressBadge(p, termkit.AggregateTaskbarProgress(reports))
	}
	if anyRO {
		uikit.RenderTinyTag(p, p.WarningSoft, p.Warning, i18n.T("t_term_badge_readonly"))
	}
	if ap := sess.activePane(); ap != nil {
		if ap.Exited {
			if ap.ExitCode != 0 {
				uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.Tf("t_term_badge_exit_err", i18n.Args{"code": ap.ExitCode}))
			} else {
				uikit.RenderTinyTag(p, p.SurfaceSub, p.TextMuted, i18n.T("t_term_badge_exit_ok"))
			}
		} else if ap.HasLastCmdExit && ap.LastCmdExitCode != 0 {
			uikit.RenderTinyTag(p, p.DangerSoft, p.Danger, i18n.Tf("t_term_badge_exit_err", i18n.Args{"code": ap.LastCmdExitCode}))
		}
	}
}

// --- Task 4: High-Frequency Pane Operations, Shaders & Unfocused Dimming ---

func (m *Module) openEmbeddedPaneCWD(pane *embeddedTermPane) {
	dir := ""
	if pane != nil {
		dir = strings.TrimSpace(pane.currentDir())
	}
	if dir == "" {
		dir = strings.TrimSpace(m.activeWorkingDir())
	}
	if dir == "" {
		return
	}
	target := dir
	if strings.HasPrefix(target, "/") {
		distro := ""
		if pane != nil {
			distro = firstNonEmpty(pane.Spec.Distro, pane.Profile.Distro, pane.Env.Distro)
		}
		if unc := termkit.WSLUnixToUNCPath(distro, target); unc != "" {
			target = unc
		}
	}
	if m.isDemo() || m.disableDesktop() {
		m.toast(i18n.T("t_terminal_toast_revealed_in_explorer"), target, "info")
		return
	}
	if err := registry.OpenInExplorer(target); err != nil {
		m.toast(i18n.T("t_common_open_dir_failed"), i18n.FormatError(err), "error")
		return
	}
	m.toast(i18n.T("t_terminal_toast_revealed_in_explorer"), target, "success")
}

func (m *Module) exportEmbeddedPaneBuffer(pane *embeddedTermPane) {
	if pane == nil {
		return
	}
	raw := ""
	if pane.Term != nil {
		raw = pane.Term.Text()
	} else if len(pane.DemoLines) > 0 {
		raw = strings.Join(pane.DemoLines, "\n")
	}
	cleaned := termkit.TrimTerminalCopyText(raw)
	if cleaned == "" {
		m.toast(i18n.T("t_term_act_export_buf"), i18n.T("t_terminal_copy_all_empty"), "info")
		return
	}
	defDir := strings.TrimSpace(m.activeWorkingDir())
	if defDir == "" || strings.HasPrefix(defDir, "/") {
		defDir = m.dataDir()
	}
	if defDir == "" {
		defDir = os.TempDir()
	}
	stem := sanitizeExportStem(pane.displayTitle())
	defName := fmt.Sprintf("terminal_%s_%s.txt", stem, time.Now().Format("20060102_150405"))
	defPath := filepath.Join(defDir, defName)

	if m.disableDesktop() || m.isDemo() {
		if err := os.WriteFile(defPath, []byte(cleaned+"\n"), 0o644); err != nil {
			m.toast(i18n.Tf("t_common_op_failed", i18n.Args{"op": i18n.T("t_term_act_export_buf")}), i18n.FormatError(err), "error")
			return
		}
		m.toast(i18n.T("t_term_act_export_buf"), i18n.Tf("t_term_act_export_ok", i18n.Args{"path": defPath}), "success")
		return
	}

	parent := m.window()
	title := i18n.T("t_term_act_export_buf")
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:            parent,
			Title:             title,
			DefaultPath:       defPath,
			Filters:           []mygo.FileFilter{{Name: "Text (*.txt)", Extensions: []string{"txt", "log"}}},
			CreateDirectories: true,
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			return
		}
		if werr := os.WriteFile(dst, []byte(cleaned+"\n"), 0o644); werr != nil {
			m.updateUI(func() {
				m.toast(i18n.Tf("t_common_op_failed", i18n.Args{"op": title}), i18n.FormatError(werr), "error")
			})
			return
		}
		m.updateUI(func() {
			m.toast(title, i18n.Tf("t_term_act_export_ok", i18n.Args{"path": dst}), "success")
		})
	}()
}

func sanitizeExportStem(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else if b.Len() > 0 && b.String()[b.Len()-1] != '_' {
			b.WriteByte('_')
		}
		if b.Len() >= 28 {
			break
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "session"
	}
	return out
}

func colorToHex(col s.Color) string {
	return fmt.Sprintf("#%02X%02X%02X", col.R, col.G, col.B)
}

func (m *Module) copyEmbeddedPaneRichText(pane *embeddedTermPane) {
	c := ui.Current()
	if pane == nil {
		return
	}
	var ansi string
	if pane.Term != nil {
		if hist := pane.Term.History(); len(hist) > 0 {
			ansi = string(hist)
		} else if snap := pane.Term.Snapshot(); len(snap) > 0 {
			ansi = string(snap)
		} else {
			ansi = pane.Term.Text()
		}
	} else if len(pane.DemoLines) > 0 {
		ansi = strings.Join(pane.DemoLines, "\n")
	}
	plain := termkit.TrimTerminalCopyText(uikit.StripANSI(ansi))
	if plain == "" {
		m.toast(i18n.T("t_term_act_copy_html"), i18n.T("t_terminal_copy_all_empty"), "info")
		return
	}
	lightTh, darkTh := m.resolveTerminalThemes()
	th := termtheme.Active(lightTh, darkTh, m.cachedThemeDark)
	font := m.resolveTerminalFont()

	wroteRich := false
	if c != nil && !m.disableDesktop() {
		wroteRich = uikit.WriteRichClipboard(
			c.Clipboard(),
			ansi,
			font.Family,
			font.Size,
			colorToHex(th.Foreground),
			colorToHex(th.Background),
		)
	}
	if !wroteRich {
		m.copyToClipboard(plain)
	}
	m.toast(i18n.T("t_common_copied"), i18n.T("t_term_act_copy_html_ok"), "success")
}

func (m *Module) copyEmbeddedPaneLastOutput(pane *embeddedTermPane) {
	if pane == nil || pane.CommandHistory == nil {
		m.toast(i18n.T("t_term_act_copy_last_output"), i18n.T("t_terminal_copy_all_empty"), "info")
		return
	}
	out := termkit.TrimTerminalCopyText(pane.CommandHistory.LastCommandOutput())
	if out == "" {
		m.toast(i18n.T("t_term_act_copy_last_output"), i18n.T("t_terminal_copy_all_empty"), "info")
		return
	}
	m.copyToClipboard(out)
	lines := strings.Count(out, "\n") + 1
	m.toast(
		i18n.T("t_common_copied"),
		i18n.Tf("t_terminal_copy_all_toast", i18n.Args{"lines": lines}),
		"success",
	)
}

func (m *Module) swapEmbeddedPaneNext(sess *embeddedTermSession, paneID string) bool {
	if sess == nil || sess.Root == nil || sess.paneCount() <= 1 {
		return false
	}
	nextID := sess.Root.AdjacentPane(paneID, 1)
	if nextID == "" || nextID == paneID {
		return false
	}
	return sess.Root.SwapPane(paneID, nextID)
}

func (m *Module) flipEmbeddedSplitOrientation(sess *embeddedTermSession, paneID string) bool {
	if sess == nil || sess.Root == nil || sess.paneCount() <= 1 {
		return false
	}
	return sess.Root.ToggleSplitOrientation(paneID)
}

func (m *Module) closeOtherEmbeddedPanes(sess *embeddedTermSession, keepPaneID string) {
	if sess == nil || sess.Root == nil || sess.paneCount() <= 1 {
		return
	}
	nextRoot, removed := sess.Root.CloseOtherPanes(keepPaneID)
	if len(removed) == 0 {
		return
	}
	for _, id := range removed {
		if pane := sess.Panes[id]; pane != nil {
			if pane.Term != nil {
				_ = pane.Term.Close()
				pane.Term = nil
			}
			delete(sess.Panes, id)
		}
	}
	sess.Root = nextRoot
	sess.setActivePaneID(keepPaneID)
	if kp := sess.Panes[keepPaneID]; kp != nil {
		kp.ViewHandle.Focus()
	}
	m.syncWorkspaceTaskbarProgress()
}

func (m *Module) setTerminalShaderPreset(preset string) {
	norm := strings.ToLower(strings.TrimSpace(preset))
	switch norm {
	case "retro_crt", "soft_glow":
	default:
		norm = "none"
	}
	m.updateConfig(func(cfg *appcfg.Config) {
		cfg.Terminal.ShaderPreset = norm
	})
	m.saveAppConfigAsync()
}

func (m *Module) cycleTerminalShaderPreset() {
	switch m.cfg().Terminal.NormalizedShaderPreset() {
	case "none":
		m.setTerminalShaderPreset("retro_crt")
	case "retro_crt":
		m.setTerminalShaderPreset("soft_glow")
	default:
		m.setTerminalShaderPreset("none")
	}
}

func (m *Module) shouldDimEmbeddedPane(sess *embeddedTermSession, pane *embeddedTermPane, multiPane bool) bool {
	if pane == nil || sess == nil || !m.cfg().Terminal.UnfocusedDimEnabled() {
		return false
	}
	if pane.ViewHandle.Valid() && pane.ViewHandle.Focused() {
		return false
	}
	if multiPane && sess.ActivePaneID != pane.ID {
		return true
	}
	if len(m.term.Sessions) > 1 && m.codeWS.ActiveTermID != "" && sess.ID != m.codeWS.ActiveTermID {
		return true
	}
	return false
}

func (m *Module) renderEmbeddedPaneToolbar(p uikit.Palette, sess *embeddedTermSession, pane *embeddedTermPane, multiPane, isActive bool) {
	hdrBg := p.SurfaceSub
	if isActive {
		hdrBg = p.CardSelected
	}

	ui.Row().Key("tpane-hdr-"+pane.ID).Unselectable().Style(s.Height(26), s.NoShrink(true), s.Padding(0, 8), s.Gap(5), s.Background(hdrBg), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		dotCol := p.TextMuted
		if pane.Running && !pane.Exited {
			dotCol = p.Success
		}
		if isActive && pane.Running && !pane.Exited {
			dotCol = p.Accent
		}

		ui.Box().Style(uikit.SizeAttr(6, 6), s.Radius(99), s.Background(dotCol), s.NoShrink(true))
		if multiPane {
			ui.Text(func() string {
				m.termRev.Track()
				return pane.displayTitle()
			}).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true))
			ui.Show(func() bool {
				m.termRev.Track()
				return shortenTerminalDir(pane) != ""
			}, func() {
				ui.Text("·").Style(s.FontSize(p.FS(10)), s.TextColor(p.TextMuted), s.NoShrink(true))
			})
		}

		ui.Text(func() string {
			m.termRev.Track()
			return shortenTerminalDir(pane)
		}).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.FontWeight(s.Weight(p.MonoWeight())), s.TextColor(p.TextMuted), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)

		m.renderPaneStatusBadges(p, pane)

		renderCompactPaneActionBtn(p, "phist-"+pane.ID, uikit.IconHistory, i18n.T("t_term_hist_btn_short"), func() {
			sess.setActivePaneID(pane.ID)
			m.OpenEmbeddedCommandHistoryModal(sess, pane)
		})

		renderCompactPaneActionBtn(p, "pfind-"+pane.ID, uikit.IconSearch, i18n.T("t_common_search"), func() {
			sess.setActivePaneID(pane.ID)
			m.toggleEmbeddedTerminalSearch(sess)
		})

		roLabel := i18n.T("t_term_act_readonly")
		if pane.ReadOnly {
			roLabel = i18n.T("t_term_act_readonly_on")
		}
		renderCompactPaneToggleBtn(p, "pro-"+pane.ID, uikit.IconShield, roLabel, pane.ReadOnly, func() {
			m.toggleEmbeddedPaneReadOnly(pane)
		})

		renderCompactPaneActionBtn(p, "pre-"+pane.ID, uikit.IconRefresh, i18n.T("t_term_btn_restart_keep"), func() {
			if err := m.restartTerminalPane(sess.ID, pane.ID); err != nil {
				m.toast(i18n.T("t_terminal_toast_restart_failed_short"), i18n.FormatError(err), "error")
			}
		})

		actBtn := ui.ButtonBase().Key("pact-"+pane.ID).Style(
			s.Height(20), s.Padding(0, 6), s.Radius(5),
			s.Background(p.Canvas.Alpha(0.7)), s.BorderWidth(1), s.BorderColor(p.Border.Alpha(0.8)),
			s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong)),
			s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
		).Label(i18n.T("t_software_col_actions"))
		actBtn.Children(func() {

			ui.Icon(uikit.IconMore).Style(uikit.SizeAttr(10, 10), s.TextColor(p.TextSecondary), s.NoShrink(true))

			ui.Text(i18n.T("t_software_col_actions")).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary), s.SingleLine(true))
		})
		actBtn.Menu(func(menu *ui.Menu) {
			menu.Item(i18n.T("t_term_hist_title")).Icon(uikit.MenuIconForSVG(uikit.IconHistory)).Shortcut(ui.Ctrl|ui.Shift, ui.KeyH).OnClick(uikit.Action(func() {
				sess.setActivePaneID(pane.ID)
				m.OpenEmbeddedCommandHistoryModal(sess, pane)
			}))
			menu.Item(i18n.T("t_term_act_open_cwd")).Icon(uikit.MenuIconForSVG(uikit.IconFolderOpen)).OnClick(uikit.Action(func() {
				m.openEmbeddedPaneCWD(pane)
			}))
			menu.Item(i18n.T("t_term_act_export_buf")).Icon(uikit.MenuIconForSVG(uikit.IconDownload)).OnClick(uikit.Action(func() {
				m.exportEmbeddedPaneBuffer(pane)
			}))
			menu.Item(i18n.T("t_term_act_copy_html")).Icon(uikit.MenuIconForSVG(uikit.IconClipboard)).OnClick(uikit.Action(func() {
				m.copyEmbeddedPaneRichText(pane)
			}))
			menu.Item(i18n.T("t_terminal_copy_all_short")).Icon(uikit.MenuIconForSVG(uikit.IconCopy)).OnClick(uikit.Action(func() {
				m.copyEmbeddedPaneAllText(pane)
			}))
			if pane.CommandHistory != nil && pane.CommandHistory.HasLastCommandOutput() {
				menu.Item(i18n.T("t_term_act_copy_last_output")).Icon(uikit.MenuIconForSVG(uikit.IconTerminal)).OnClick(uikit.Action(func() {
					m.copyEmbeddedPaneLastOutput(pane)
				}))
			}
			menu.Item(i18n.T("t_term_act_paste_image_path")).Icon(uikit.MenuIconForSVG(uikit.IconImage)).Disabled(pane.ReadOnly).OnClick(uikit.Action(func() {
				m.pasteEmbeddedTerminalClipboardImageChoosePath(pane)
			}))

			menu.Separator()
			menu.Item(i18n.T("t_terminal_action_clear")).Icon(uikit.MenuIconForSVG(uikit.IconEraser)).OnClick(uikit.Action(func() {
				pane.clearTerminalScreen()
			}))
			menu.Item(i18n.T("t_term_act_clear_scrollback")).Icon(uikit.MenuIconForSVG(uikit.IconTrash)).OnClick(uikit.Action(func() {
				pane.clearTerminalScrollback()
			}))
			menu.Item(roLabel).Icon(uikit.MenuIconForSVG(uikit.IconShield)).Checked(pane.ReadOnly).OnClick(uikit.Action(func() {
				m.toggleEmbeddedPaneReadOnly(pane)
			}))
			menu.Item(i18n.T("t_term_btn_restart_keep")).Icon(uikit.MenuIconForSVG(uikit.IconRefresh)).OnClick(uikit.Action(func() {
				if err := m.restartTerminalPane(sess.ID, pane.ID); err != nil {
					m.toast(i18n.T("t_terminal_toast_restart_failed_short"), i18n.FormatError(err), "error")
				}
			}))

			menu.Separator()
			menu.Item(i18n.T("t_terminal_action_split_h_tip")).Icon(uikit.MenuIconForSVG(uikit.IconSplitH)).OnClick(uikit.Action(func() {
				m.splitEmbeddedOrDockPane(sess, pane, termkit.SplitHorizontal)
			}))
			menu.Item(i18n.T("t_terminal_action_split_v_tip")).Icon(uikit.MenuIconForSVG(uikit.IconSplitV)).OnClick(uikit.Action(func() {
				m.splitEmbeddedOrDockPane(sess, pane, termkit.SplitVertical)
			}))
			menu.Submenu(i18n.T("t_terminal_menu_split_h_profile"), func(sub *ui.Menu) {
				m.buildTerminalEnvAgentMenu(sub, func(target, agentID string) {
					m.splitEmbeddedOrDockPaneWithTarget(sess, pane, termkit.SplitHorizontal, target, agentID)
				})
			}).Icon(uikit.MenuIconForSVG(uikit.IconSplitH))
			menu.Submenu(i18n.T("t_terminal_menu_split_v_profile"), func(sub *ui.Menu) {
				m.buildTerminalEnvAgentMenu(sub, func(target, agentID string) {
					m.splitEmbeddedOrDockPaneWithTarget(sess, pane, termkit.SplitVertical, target, agentID)
				})
			}).Icon(uikit.MenuIconForSVG(uikit.IconSplitV))
			if multiPane {
				menu.Item(i18n.T("t_term_act_swap_pane")).Icon(uikit.MenuIconForSVG(uikit.IconSwitch)).OnClick(uikit.Action(func() {
					m.swapEmbeddedPaneNext(sess, pane.ID)
				}))
				menu.Item(i18n.T("t_term_act_flip_split")).Icon(uikit.MenuIconForSVG(uikit.IconLayers)).OnClick(uikit.Action(func() {
					m.flipEmbeddedSplitOrientation(sess, pane.ID)
				}))
				menu.Item(i18n.T("t_term_act_close_others")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).OnClick(uikit.Action(func() {
					m.closeOtherEmbeddedPanes(sess, pane.ID)
				}))
			}

			menu.Separator()
			curShader := m.cfg().Terminal.NormalizedShaderPreset()
			menu.Submenu(i18n.T("t_term_act_shader_toggle"), func(sub *ui.Menu) {
				sub.Item(i18n.T("t_term_cfg_shader_none")).Radio(curShader == "none").OnClick(uikit.Action(func() {
					m.setTerminalShaderPreset("none")
				}))
				sub.Item(i18n.T("t_term_cfg_shader_crt")).Radio(curShader == "retro_crt").OnClick(uikit.Action(func() {
					m.setTerminalShaderPreset("retro_crt")
				}))
				sub.Item(i18n.T("t_term_cfg_shader_glow")).Radio(curShader == "soft_glow").OnClick(uikit.Action(func() {
					m.setTerminalShaderPreset("soft_glow")
				}))
			}).Icon(uikit.MenuIconForSVG(uikit.IconSparkle))

			menu.Item(i18n.T("t_terminal_action_ext_wt_short")).Icon(uikit.MenuIconForSVG(uikit.IconExternalLink)).OnClick(uikit.Action(func() {
				_ = m.openPaneInExternalWT(sess, pane, "")
			}))

			if multiPane {
				menu.Separator()
				menu.Item(i18n.T("t_terminal_action_close")).Icon(uikit.MenuIconForSVG(uikit.IconClose)).Danger().OnClick(uikit.Action(func() {
					m.closeNativeTerminalPane(sess.ID, pane.ID)
					m.syncCardTabGroups()
					m.ensureDockSynced()
				}))
			}
		})

		if multiPane {
			renderMiniPaneBtn(p, "pcls-"+pane.ID, uikit.IconClose, i18n.T("t_terminal_pane_close_tip"), func() {
				m.closeNativeTerminalPane(sess.ID, pane.ID)
				m.syncCardTabGroups()
				m.ensureDockSynced()
			})
		}
	})
}

func renderCompactPaneToggleBtn(p uikit.Palette, key string, icon *ui.SVG, label string, active bool, onClick func()) ui.Element {
	bg := p.Canvas.Alpha(0.7)
	border := p.Border.Alpha(0.8)
	hoverStyle := s.Hover(s.Background(p.SurfaceSub), s.BorderColor(p.BorderStrong))
	fg := p.TextSecondary
	if active {
		bg = p.WarningSoft
		border = p.Warning.Alpha(0.55)
		hoverStyle = s.Of()
		fg = p.Warning
	}
	btn := ui.ButtonBase().Key("cptb-"+key).Style(
		s.Height(20), s.Padding(0, 6), s.Radius(5),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border), hoverStyle,
		s.Align(s.Center), s.Gap(3), s.Cursor(s.CursorPointer), s.NoShrink(true),
	).Label(label)
	btn.Children(func() {

		if icon != nil {

			ui.Icon(icon).Style(uikit.SizeAttr(10, 10), s.TextColor(fg), s.NoShrink(true))
		}

		ui.Text(label).Style(s.FontSize(p.FS(10)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
	})
	if onClick != nil {
		btn.OnClick(uikit.Action(onClick))
	}
	return btn
}

// --- Task 5: Markdown Code Block Play / Paste Handlers ---

// handleMarkdownCodePaste pastes a Markdown fenced code block into the active workspace terminal without Enter.
// When no active workspace terminal exists, it publishes host.TerminalPasteRequestEvent as a fallback.
func (m *Module) handleMarkdownCodePaste(code string) {
	trimmed := strings.TrimRight(code, "\r\n")
	if strings.TrimSpace(trimmed) == "" {
		return
	}
	if sess := m.workspaceActiveTerminalSession(); sess != nil {
		if pane := sess.activePane(); pane != nil {
			if pane.ReadOnly {
				m.notifyReadOnlyBlocked(pane)
				return
			}
			if pane.Term != nil {
				m.handleEmbeddedTerminalPasteText(sess.ID, pane, trimmed)
				return
			}
			if m.isDemo() || m.disableDesktop() {
				pane.DemoLines = append(pane.DemoLines, "$ "+strings.TrimSpace(trimmed))
				return
			}
		}
	}
	if m.host != nil && m.host.Events() != nil {
		uistore.Publish(m.host.Events(), host.TerminalPasteRequestEvent{Text: trimmed})
	}
}

// handleMarkdownCodeRun launches a new terminal in the active workspace project directory to execute code.
func (m *Module) handleMarkdownCodeRun(code string) {
	cmd := strings.TrimSpace(code)
	if cmd == "" {
		return
	}
	folder := m.activeCodeFolder()
	workDir := strings.TrimSpace(m.activeWorkingDir())
	if workDir == "" {
		if tab := m.activeCodeTab(); tab != nil && strings.TrimSpace(tab.Path) != "" {
			workDir = filepath.Dir(tab.Path)
		}
	}
	if workDir == "" && folder != nil {
		workDir = folder.Path
	}
	if m.codeWS.Data.LayoutMode == codews.LayoutCodeOnly {
		m.setWorkspaceLayoutMode(codews.LayoutBento)
	}
	_ = m.launchWorkspaceTerminalCustom(folder, workDir, "shell", cmd, "", "", false, "")
}

func (m *Module) embeddedClipboardTempBaseDir() string {
	if d := strings.TrimSpace(m.dataDir()); d != "" {
		return filepath.Join(d, "tmp")
	}
	return ""
}

func (m *Module) pasteEmbeddedTerminalClipboardImageTemp(pane *embeddedTermPane, pngBytes []byte) bool {
	if pane == nil || pane.Term == nil || !termkit.IsValidPNG(pngBytes) {
		return false
	}
	if pane.ReadOnly {
		m.notifyReadOnlyBlocked(pane)
		return true
	}
	payload := append([]byte(nil), pngBytes...)
	baseDir := m.embeddedClipboardTempBaseDir()
	finish := func(savedPath string, err error) {
		if err != nil {
			m.toast(i18n.T("t_term_toast_paste_image_failed"), err.Error(), "error")
			return
		}
		if pane.Term == nil || pane.Exited || pane.ReadOnly {
			return
		}
		if m.warnCMDPathPaste([]string{savedPath}, pane.Spec) {
			return
		}
		if formatted := termkit.FormatPathsForLaunchSpec([]string{savedPath}, pane.Spec); formatted != "" {
			pane.Term.Paste(formatted)
			m.toast(i18n.T("t_term_toast_pasted_image_path"), filepath.Base(savedPath), "info")
		}
	}
	if !m.shouldRunWorkspaceIOAsync() {
		savedPath, err := termkit.SaveClipboardImageToTemp(baseDir, payload, time.Now())
		finish(savedPath, err)
		return true
	}
	go func() {
		savedPath, err := termkit.SaveClipboardImageToTemp(baseDir, payload, time.Now())
		m.updateUI(func() { finish(savedPath, err) })
	}()
	return true
}

func (m *Module) saveAndPasteClipboardImageToPane(pane *embeddedTermPane, dst string, pngBytes []byte) error {
	if pane == nil {
		return fmt.Errorf("terminal pane unavailable")
	}
	if pane.ReadOnly {
		m.notifyReadOnlyBlocked(pane)
		return nil
	}
	cleanDst := filepath.Clean(strings.TrimSpace(dst))
	if cleanDst == "" || cleanDst == "." {
		return nil
	}
	if filepath.Ext(cleanDst) == "" {
		cleanDst += ".png"
	}
	if err := termkit.SaveClipboardImageAtomic(cleanDst, pngBytes); err != nil {
		return err
	}
	if !m.warnCMDPathPaste([]string{cleanDst}, pane.Spec) {
		if formatted := termkit.FormatPathsForLaunchSpec([]string{cleanDst}, pane.Spec); formatted != "" {
			if pane.Term != nil {
				pane.Term.Paste(formatted)
				pane.requestFocus()
			} else if m.isDemo() || m.disableDesktop() {
				pane.DemoLines = append(pane.DemoLines, formatted)
			}
		}
	}
	parentDir := filepath.Dir(cleanDst)
	for _, f := range m.codeWS.Data.Folders {
		if equalPath(parentDir, f.Path) || pathWithinDir(parentDir, f.Path) {
			m.invalidateTreeDirAndReload(parentDir)
			m.sidebarRev.Bump()
			break
		}
	}
	m.toast(i18n.T("t_term_toast_pasted_image_path"), filepath.Base(cleanDst), "success")
	return nil
}

func (m *Module) pasteEmbeddedTerminalClipboardImageChoosePath(pane *embeddedTermPane) {
	if pane == nil {
		return
	}
	if pane.ReadOnly {
		m.notifyReadOnlyBlocked(pane)
		return
	}
	var pngBytes []byte
	if payload, ok := m.readClipboardImage(ui.Current()); ok {
		if converted, okPNG := termkit.ClipboardImagePayloadToPNG(payload); okPNG {
			pngBytes = converted
		}
	}
	if !termkit.IsValidPNG(pngBytes) {
		m.toast(i18n.T("t_term_toast_clipboard_no_image"), "", "info")
		return
	}
	if m.isDemo() {
		m.toast(i18n.T("t_demo_mode_title"), termkit.DefaultClipboardImageFilename(time.Now()), "info")
		return
	}
	defaultDir := termkit.ResolveDialogDefaultDirForTerminal(pane.currentDir(), pane.Spec.IsWSL, pane.Spec.Distro)
	if defaultDir == "" {
		defaultDir = strings.TrimSpace(m.activeWorkingDir())
	}
	defaultName := termkit.DefaultClipboardImageFilename(time.Now())
	defaultPath := defaultName
	if defaultDir != "" {
		defaultPath = filepath.Join(defaultDir, defaultName)
	}
	if m.disableDesktop() {
		return
	}
	payload := append([]byte(nil), pngBytes...)
	win := m.window()
	title := i18n.T("t_term_dialog_save_clipboard_image")
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:            win,
			Title:             title,
			DefaultPath:       defaultPath,
			Filters:           []mygo.FileFilter{{Name: "PNG", Extensions: []string{"png"}}},
			CreateDirectories: true,
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			return
		}
		cleanDst := filepath.Clean(strings.TrimSpace(dst))
		if filepath.Ext(cleanDst) == "" {
			cleanDst += ".png"
		}
		saveErr := termkit.SaveClipboardImageAtomic(cleanDst, payload)
		m.updateUI(func() {
			if saveErr != nil {
				m.toast(i18n.T("t_term_toast_paste_image_failed"), saveErr.Error(), "error")
				return
			}
			if pane.ReadOnly {
				m.notifyReadOnlyBlocked(pane)
				return
			}
			if !m.warnCMDPathPaste([]string{cleanDst}, pane.Spec) {
				if formatted := termkit.FormatPathsForLaunchSpec([]string{cleanDst}, pane.Spec); formatted != "" && pane.Term != nil {
					pane.Term.Paste(formatted)
					pane.requestFocus()
				}
			}
			parentDir := filepath.Dir(cleanDst)
			for _, f := range m.codeWS.Data.Folders {
				if equalPath(parentDir, f.Path) || pathWithinDir(parentDir, f.Path) {
					m.invalidateTreeDirAndReload(parentDir)
					m.sidebarRev.Bump()
					break
				}
			}
			m.toast(i18n.T("t_term_toast_pasted_image_path"), filepath.Base(cleanDst), "success")
		})
	}()
}

func scrollEmbeddedTermToBottom(term *terminal.Terminal) {
	if term == nil {
		return
	}
	term.EndSearch()
	term.ScrollToBottom()
}

func (m *Module) jumpEmbeddedPaneCommandBlock(pane *embeddedTermPane, up bool) bool {
	if pane == nil || pane.Term == nil {
		return false
	}
	direction := 1
	if up {
		direction = -1
	}
	return pane.Term.JumpPrompt(direction)
}
