package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo/ui"
)

// localTermRecorder 托管本地原生终端的实时日志录制器（基于 termemu.SessionLogger）
type localTermRecorder struct {
	mu       sync.Mutex
	logger   *termemu.SessionLogger
	logPath  string
	started  time.Time
	stopCh   chan struct{}
	stopped  bool
	lastSnap string
	buf      strings.Builder
}

func (r *localTermRecorder) snapshotTranscript() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

type localTermSearchMatch struct {
	LineNo int
	Text   string
}

type localTermDangerConfirmState struct {
	Open      bool
	SessionID string
	RuleID    string
	Pattern   string
	Command   string
	AutoEnter bool
}

type localTermParityState struct {
	DangerGuardEnabled bool

	Recorders   map[string]*localTermRecorder
	LastLogPath map[string]string

	SnippetOpen      bool
	SnippetFilter    string
	ActiveSnippetID  string
	SnippetParamVals map[string]string
	SnippetAutoEnter bool

	OutputSearchOpen   bool
	OutputSearchQuery  string
	OutputSearchSessID string
	OutputSearchLen    int
	OutputMatches      []localTermSearchMatch
	OutputMatchIdx     int

	SafePasteOpen      bool
	SafePasteDraft     string
	SafePasteAutoEnter bool

	DangerConfirm localTermDangerConfirmState
}

func (m *Module) ensureLocalParity() *localTermParityState {
	lp := &m.ws.LocalParity
	if lp.Recorders == nil {
		lp.Recorders = map[string]*localTermRecorder{}
		lp.DangerGuardEnabled = true
	}
	if lp.LastLogPath == nil {
		lp.LastLogPath = map[string]string{}
	}
	return lp
}

func (m *Module) localTerminalSnippets() []sshcore.QuickSnippet {
	return []sshcore.QuickSnippet{
		{ID: "loc-sn-git", Name: "Git Status & Log", Category: "git", Command: "git status -sb && git log -n {{count:5}} --oneline"},
		{ID: "loc-sn-port", Name: "Check Port", Category: "net", Command: "netstat -ano | findstr :{{port:8080}}"},
		{ID: "loc-sn-go-test", Name: "Go Package Test", Category: "dev", Command: "go test -v ./{{pkg:...}} -run {{pattern:.}}"},
		{ID: "loc-sn-docker", Name: "Docker Logs", Category: "ops", Command: "docker logs --tail={{lines:100}} -f {{container:app}}"},
	}
}

func captureLocalPaneRawText(pane *terminalPane) string {
	if pane == nil {
		return ""
	}
	if pane.Term != nil {
		if txt := pane.Term.Text(); strings.TrimSpace(txt) != "" {
			return txt
		}
		if pane.OutputPreview != nil {
			return pane.OutputPreview.Text()
		}
	}
	if len(pane.DemoLines) > 0 {
		return strings.Join(pane.DemoLines, "\n")
	}
	return ""
}

func diffTerminalSnapshot(prev, curr string) string {
	if curr == "" || curr == prev {
		return ""
	}
	if prev == "" {
		return curr
	}
	if strings.HasPrefix(curr, prev) {
		return curr[len(prev):]
	}
	prevLines := strings.Split(strings.ReplaceAll(prev, "\r\n", "\n"), "\n")
	currLines := strings.Split(strings.ReplaceAll(curr, "\r\n", "\n"), "\n")
	maxOverlap := min(len(prevLines), len(currLines))
	for k := maxOverlap; k > 0; k-- {
		match := true
		for i := 0; i < k; i++ {
			if prevLines[len(prevLines)-k+i] != currLines[i] {
				match = false
				break
			}
		}
		if match {
			if k >= len(currLines) {
				return ""
			}
			return "\n" + strings.Join(currLines[k:], "\n")
		}
	}
	return "\n" + curr
}

func (m *Module) toggleLocalTermRecording(sess *terminalSession) {
	if sess == nil {
		return
	}
	lp := m.ensureLocalParity()

	if rec, ok := lp.Recorders[sess.ID]; ok && rec != nil {
		m.stopLocalTermRecording(sess)
		return
	}

	safeName := strings.NewReplacer("/", "_", `\`, "_", ":", "_", " ", "_", "*", "_", "?", "_").Replace(firstNonEmpty(sess.displayTitle(), sess.ID))
	if len(safeName) > 40 {
		safeName = safeName[:40]
	}
	fileName := fmt.Sprintf("%s_%s.log", safeName, time.Now().Format("20060102_150405"))
	dataDir := ""
	if m.host != nil {
		dataDir = m.host.DataDir()
	}
	logDir := filepath.Join(dataDir, "logs", "terminal")
	logPath := filepath.Join(logDir, fileName)

	if m.isDemo() {
		rec := &localTermRecorder{
			logPath: logPath,
			started: time.Now(),
			stopCh:  make(chan struct{}),
		}
		snap := captureLocalPaneRawText(sess.activePane())
		rec.lastSnap = snap
		rec.buf.WriteString(snap)
		lp.Recorders[sess.ID] = rec
		lp.LastLogPath[sess.ID] = logPath
		m.toast(i18n.T("t_term_parity_rec_started"), fileName, "info")
		return
	}

	header := fmt.Sprintf("AgentDeck Local Terminal Session Log | title=%s | started=%s", sess.displayTitle(), time.Now().Format(time.RFC3339))
	logger, err := termemu.OpenSessionLogger(logPath, header)
	if err != nil {
		m.toast(i18n.T("t_term_parity_rec_failed"), i18n.FormatError(err), "error")
		return
	}

	initial := captureLocalPaneRawText(sess.activePane())
	rec := &localTermRecorder{
		logger:   logger,
		logPath:  logger.Path(),
		started:  time.Now(),
		stopCh:   make(chan struct{}),
		lastSnap: initial,
	}
	if initial != "" {
		rec.buf.WriteString(initial)
		logger.WriteRaw([]byte(initial + "\n"))
	}
	lp.Recorders[sess.ID] = rec
	lp.LastLogPath[sess.ID] = logger.Path()
	m.toast(i18n.T("t_term_parity_rec_started"), fileName, "info")

	stopCh := m.stopCh
	go func(session *terminalSession, r *localTermRecorder) {
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		snapCh := make(chan string, 1)
		for {
			select {
			case <-r.stopCh:
				return
			case <-stopCh:
				r.mu.Lock()
				if r.logger != nil {
					_ = r.logger.Close()
					r.logger = nil
				}
				r.stopped = true
				r.mu.Unlock()
				return
			case <-ticker.C:
				m.updateUI(func() {
					curr := captureLocalPaneRawText(session.activePane())
					select {
					case snapCh <- curr:
					default:
					}
				})
			case curr := <-snapCh:
				r.mu.Lock()
				if r.stopped {
					r.mu.Unlock()
					return
				}
				delta := diffTerminalSnapshot(r.lastSnap, curr)
				if delta != "" {
					r.lastSnap = curr
					if r.buf.Len() < 512*1024 {
						r.buf.WriteString(delta)
					}
					if r.logger != nil {
						r.logger.WriteRaw([]byte(delta))
					}
				}
				r.mu.Unlock()
			}
		}
	}(sess, rec)
}

func (m *Module) stopLocalTermRecording(sess *terminalSession) {
	if sess == nil {
		return
	}
	lp := m.ensureLocalParity()
	rec, ok := lp.Recorders[sess.ID]
	if !ok || rec == nil {
		return
	}
	delete(lp.Recorders, sess.ID)
	logPath := rec.logPath
	lp.LastLogPath[sess.ID] = logPath

	rec.mu.Lock()
	if !rec.stopped {
		rec.stopped = true
		close(rec.stopCh)
	}
	if curr := captureLocalPaneRawText(sess.activePane()); curr != "" {
		if delta := diffTerminalSnapshot(rec.lastSnap, curr); delta != "" {
			if rec.buf.Len() < 512*1024 {
				rec.buf.WriteString(delta)
			}
			if rec.logger != nil {
				rec.logger.WriteRaw([]byte(delta))
			}
		}
	}
	if rec.logger != nil {
		_ = rec.logger.Close()
		rec.logger = nil
	}
	rec.mu.Unlock()

	m.toast(i18n.T("t_term_parity_rec_stopped"), filepath.Base(logPath), "success")
}

func (m *Module) stopAllLocalTermRecordings() {
	lp := &m.ws.LocalParity
	for id, rec := range lp.Recorders {
		if rec == nil {
			continue
		}
		rec.mu.Lock()
		if !rec.stopped {
			rec.stopped = true
			close(rec.stopCh)
		}
		if rec.logger != nil {
			_ = rec.logger.Close()
			rec.logger = nil
		}
		rec.mu.Unlock()
		delete(lp.Recorders, id)
	}
}

func detectLocalDangerousCommand(cmd string) (ruleID, pattern string, matched bool) {
	if m, ok := sshcore.DetectDangerousCommand(cmd); ok {
		return m.RuleID, m.Pattern, true
	}
	low := strings.ToLower(strings.TrimSpace(cmd))
	extraPatterns := []struct {
		id  string
		sub string
	}{
		{"git-reset-hard", "git reset --hard"},
		{"git-clean-fdx", "git clean -fdx"},
		{"sql-drop-table", "drop table"},
		{"sql-drop-database", "drop database"},
		{"rm-rf", "rm -rf"},
		{"ps-remove-force", "remove-item -recurse -force"},
		{"cmd-del-force", "del /f /s /q"},
	}
	for _, ep := range extraPatterns {
		if strings.Contains(low, ep.sub) {
			return ep.id, ep.sub, true
		}
	}
	return "", "", false
}

func (m *Module) sendTextToLocalTerminalGuarded(sess *terminalSession, cmd string, autoEnter bool) {
	if sess == nil || strings.TrimSpace(cmd) == "" {
		return
	}
	lp := m.ensureLocalParity()
	if lp.DangerGuardEnabled {
		if ruleID, pat, danger := detectLocalDangerousCommand(cmd); danger {
			lp.DangerConfirm = localTermDangerConfirmState{
				Open:      true,
				SessionID: sess.ID,
				RuleID:    ruleID,
				Pattern:   pat,
				Command:   cmd,
				AutoEnter: autoEnter,
			}
			return
		}
	}
	m.sendTextToLocalTerminalDirect(sess, cmd, autoEnter)
}

func (m *Module) sendTextToLocalTerminalDirect(sess *terminalSession, cmd string, autoEnter bool) {
	if sess == nil || cmd == "" {
		return
	}
	ap := sess.activePane()
	if ap == nil {
		return
	}
	payload := cmd
	if autoEnter && !strings.HasSuffix(payload, "\r") && !strings.HasSuffix(payload, "\n") {
		payload += "\r"
	}
	if ap.Term != nil {
		ap.Term.Paste(payload)
		ap.ViewHandle.Focus()
	} else {
		ap.DemoLines = append(ap.DemoLines, "$ "+strings.TrimSpace(cmd))
	}
	m.toast(i18n.T("t_term_parity_sent_title"), uikit.TruncateText(strings.TrimSpace(cmd), 68), "success")
}

func (m *Module) refreshLocalOutputSearchMatches(sess *terminalSession, ap *terminalPane) {
	lp := m.ensureLocalParity()
	q := strings.ToLower(strings.TrimSpace(lp.OutputSearchQuery))
	if sess == nil || q == "" {
		lp.OutputMatches = nil
		lp.OutputMatchIdx = 0
		lp.OutputSearchLen = 0
		return
	}

	var combined strings.Builder
	if rec := lp.Recorders[sess.ID]; rec != nil {
		if t := rec.snapshotTranscript(); t != "" {
			combined.WriteString(t)
			combined.WriteByte('\n')
		}
	}
	if raw := captureLocalPaneRawText(ap); raw != "" {
		combined.WriteString(raw)
	}
	rawText := combined.String()
	if lp.OutputSearchSessID == sess.ID && lp.OutputSearchLen == len(rawText) && len(lp.OutputMatches) > 0 {
		return
	}
	lp.OutputSearchSessID = sess.ID
	lp.OutputSearchLen = len(rawText)

	cleaned, _ := termkit.CleanTerminalTranscript(rawText, 2000, 256*1024)
	lines := strings.Split(strings.ReplaceAll(cleaned, "\r\n", "\n"), "\n")
	matches := make([]localTermSearchMatch, 0, 32)
	for i, ln := range lines {
		if strings.Contains(strings.ToLower(ln), q) {
			matches = append(matches, localTermSearchMatch{
				LineNo: i + 1,
				Text:   strings.TrimSpace(ln),
			})
			if len(matches) >= 200 {
				break
			}
		}
	}
	lp.OutputMatches = matches
	if len(matches) == 0 {
		lp.OutputMatchIdx = 0
	} else if lp.OutputMatchIdx >= len(matches) {
		lp.OutputMatchIdx = len(matches) - 1
	}
}

func renderTermTinyBtn(c *ui.Context, p uikit.Palette, key string, icon *ui.SVG, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key("ttb-"+key)).Height(22).Padding(0, 7).Radius(5).
		AlignItems(ui.Center).Gap(4).Cursor(ui.CursorPointer).Label(label).Shrink(0)
	if active {
		btn.Background(p.AccentSoft).Border(1, p.AccentBorder)
	} else if btn.Hovered() {
		btn.Background(p.CardHover).Border(1, p.BorderStrong)
	} else {
		btn.Background(p.Card).Border(1, p.Border)
	}
	fg := p.TextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(10.5, 10.5).TextColor(fg).Shrink(0)
		}
		if label != "" {
			ui.Text(c, label).FontSize(p.FS(10.5)).FontWeight(p.FW(600)).TextColor(fg).SingleLine()
		}
	})
	return btn.Clicked()
}

// renderLocalTerminalParityBar 在本地原生终端指挥塔顶部渲染 4 项 SSH 对齐能力条（录制 / 快捷片段 / 高危护栏 / 输出检索）
func (m *Module) renderLocalTerminalParityBar(c *ui.Context, p uikit.Palette, activeSess *terminalSession) {
	if activeSess == nil {
		return
	}
	ap := activeSess.activePane()
	lp := m.ensureLocalParity()
	rec := lp.Recorders[activeSess.ID]
	isRecording := rec != nil
	lastLog := lp.LastLogPath[activeSess.ID]

	ui.Row(c.Key("term-parity-bar-"+activeSess.ID)).Unselectable().Height(31).Shrink(0).Padding(0, 10).Gap(6).
		Background(p.SurfaceSub).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
		recLbl := i18n.T("t_term_parity_btn_record")
		recIcon := uikit.IconPlay
		if isRecording {
			recLbl = i18n.T("t_term_parity_btn_stop_rec")
			recIcon = uikit.IconStop
		}
		if renderTermTinyBtn(c, p, "loc-rec", recIcon, recLbl, isRecording) {
			m.toggleLocalTermRecording(activeSess)
		}
		if isRecording {
			ui.Row(c).Padding(2, 6).Radius(99).Gap(4).Background(p.DangerSoft).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Box(c).Size(5.5, 5.5).Radius(99).Background(p.Danger).Shrink(0)
				ui.Text(c, i18n.T("t_term_parity_rec_live")).FontSize(p.FS(9.5)).FontWeight(p.FW(700)).TextColor(p.Danger).SingleLine()
			})
		}
		if lastLog != "" {
			if renderTermTinyBtn(c, p, "loc-open-log", uikit.IconFolder, i18n.T("t_term_parity_btn_open_log"), false) {
				if m.isDemo() {
					m.toast(i18n.T("t_term_parity_btn_open_log"), lastLog, "info")
				} else {
					_ = registry.OpenInExplorer(lastLog)
				}
			}
		}

		if renderTermTinyBtn(c, p, "loc-snippets", uikit.IconBolt, i18n.T("t_term_parity_btn_snippets"), lp.SnippetOpen) {
			lp.SnippetOpen = !lp.SnippetOpen
		}

		guardLbl := i18n.T("t_term_parity_btn_guard_on")
		if !lp.DangerGuardEnabled {
			guardLbl = i18n.T("t_term_parity_btn_guard_off")
		}
		if renderTermTinyBtn(c, p, "loc-guard", uikit.IconShield, guardLbl, lp.DangerGuardEnabled) {
			lp.DangerGuardEnabled = !lp.DangerGuardEnabled
		}
		if renderTermTinyBtn(c, p, "loc-safe-paste", uikit.IconCopy, i18n.T("t_term_parity_btn_safe_paste"), lp.SafePasteOpen) {
			lp.SafePasteOpen = !lp.SafePasteOpen
		}

		if renderTermTinyBtn(c, p, "loc-out-search", uikit.IconSearch, i18n.T("t_term_parity_btn_output_search"), lp.OutputSearchOpen) {
			lp.OutputSearchOpen = !lp.OutputSearchOpen
			if !lp.OutputSearchOpen && ap != nil && ap.Term != nil {
				ap.Term.EndSearch()
			}
		}

		ui.Spacer(c)
		if isRecording && rec != nil {
			ui.Text(c, filepath.Base(rec.logPath)).FontSize(p.FS(10)).Font(p.Mono()).TextColor(p.TextMuted).Direction(ui.LeftToRight).SingleLine()
		}
	})

	if lp.SafePasteOpen {
		m.renderLocalSafePasteBar(c, p, activeSess)
	}
	if lp.OutputSearchOpen {
		m.renderLocalOutputSearchPanel(c, p, activeSess, ap)
	}
	if lp.SnippetOpen {
		m.renderLocalSnippetDrawer(c, p, activeSess)
	}
}

func (m *Module) renderLocalSafePasteBar(c *ui.Context, p uikit.Palette, sess *terminalSession) {
	lp := m.ensureLocalParity()
	_, pat, isDanger := detectLocalDangerousCommand(lp.SafePasteDraft)
	borderCol := p.Border
	if isDanger && lp.DangerGuardEnabled {
		borderCol = p.Danger.Alpha(0.65)
	}
	ui.Row(c.Key("loc-safe-paste-bar-"+sess.ID)).Height(36).Shrink(0).Padding(0, 10).Gap(6).
		Background(p.Card).BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, uikit.IconShield).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
		box := ui.Row(c).Grow(1).MinWidth(0).Height(25).Padding(0, 8).Radius(6).Background(p.Input).Border(1, borderCol).AlignItems(ui.Center)
		box.Children(func() {
			inp := ui.TextInputBase(c.Key("loc-sp-input-"+sess.ID), &lp.SafePasteDraft).Grow(1).MinWidth(0).
				FontSize(p.FS(11.5)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Text).
				Placeholder(i18n.T("t_term_parity_safe_paste_placeholder")).Label(i18n.T("t_term_parity_btn_safe_paste"))
			if inp.Shortcut(0, ui.KeyEnter) && strings.TrimSpace(lp.SafePasteDraft) != "" {
				cmd := lp.SafePasteDraft
				lp.SafePasteDraft = ""
				m.sendTextToLocalTerminalGuarded(sess, cmd, lp.SafePasteAutoEnter)
			}
			if inp.Shortcut(0, ui.KeyEscape) {
				lp.SafePasteOpen = false
			}
		})
		if isDanger && lp.DangerGuardEnabled {
			uikit.RenderBadge(c, p, p.DangerSoft, p.Danger, i18n.Tf("t_term_parity_danger_badge", i18n.Args{"rule": pat}))
		}
		if uikit.RenderToggleChip(c, p, "loc-sp-enter", i18n.T("t_term_parity_snippets_auto_enter"), lp.SafePasteAutoEnter) {
			lp.SafePasteAutoEnter = !lp.SafePasteAutoEnter
		}
		if uikit.RenderPrimaryAction(c, p, "loc-sp-send", uikit.IconPlay, i18n.T("t_term_parity_snippets_send")) && strings.TrimSpace(lp.SafePasteDraft) != "" {
			cmd := lp.SafePasteDraft
			lp.SafePasteDraft = ""
			m.sendTextToLocalTerminalGuarded(sess, cmd, lp.SafePasteAutoEnter)
		}
		if m.renderCompactIconBtn(c, p, "loc-sp-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
			lp.SafePasteOpen = false
		}
	})
}

func (m *Module) renderLocalOutputSearchPanel(c *ui.Context, p uikit.Palette, sess *terminalSession, ap *terminalPane) {
	lp := m.ensureLocalParity()
	ui.Column(c.Key("loc-out-search-panel")).FillWidth().Shrink(0).Background(p.Card).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).Children(func() {
		ui.Row(c).Height(34).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, uikit.IconSearch).Size(12.5, 12.5).TextColor(p.Accent).Shrink(0)
			prevQ := lp.OutputSearchQuery
			inpBox := ui.Row(c).Width(260).Height(24).Padding(0, 7).Radius(6).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center)
			inpBox.Children(func() {
				inp := ui.TextInputBase(c.Key("loc-out-q-"+sess.ID), &lp.OutputSearchQuery).Grow(1).MinWidth(0).
					FontSize(p.FS(11.5)).TextColor(p.Text).
					Placeholder(i18n.T("t_term_parity_search_placeholder")).Label(i18n.T("t_term_parity_search_placeholder"))
				if inp.Shortcut(0, ui.KeyEnter) && len(lp.OutputMatches) > 0 {
					lp.OutputMatchIdx = (lp.OutputMatchIdx + 1) % len(lp.OutputMatches)
					if ap != nil && ap.Term != nil {
						ap.Term.SearchNext()
					}
				}
				if inp.Shortcut(0, ui.KeyEscape) {
					lp.OutputSearchOpen = false
					if ap != nil && ap.Term != nil {
						ap.Term.EndSearch()
					}
				}
			})
			if lp.OutputSearchQuery != prevQ {
				lp.OutputSearchLen = -1
				if ap != nil && ap.Term != nil {
					if strings.TrimSpace(lp.OutputSearchQuery) != "" {
						ap.Term.Search(lp.OutputSearchQuery)
					} else {
						ap.Term.EndSearch()
					}
				}
			}
			m.refreshLocalOutputSearchMatches(sess, ap)

			if renderTermTinyBtn(c, p, "loc-out-refresh", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false) {
				lp.OutputSearchLen = -1
				m.refreshLocalOutputSearchMatches(sess, ap)
			}

			matchCnt := len(lp.OutputMatches)
			if strings.TrimSpace(lp.OutputSearchQuery) != "" {
				statTxt := i18n.T("t_terminal_search_no_match")
				if matchCnt > 0 {
					statTxt = fmt.Sprintf("%d / %d", lp.OutputMatchIdx+1, matchCnt)
				}
				ui.Text(c, statTxt).FontSize(p.FS(11)).FontFeatures("tnum").TextColor(p.TextSecondary).SingleLine()
			}
			if renderTermTinyBtn(c, p, "loc-out-prev", uikit.IconChevronLeft, i18n.T("t_terminal_search_prev"), false) && matchCnt > 0 {
				lp.OutputMatchIdx = (lp.OutputMatchIdx - 1 + matchCnt) % matchCnt
				if ap != nil && ap.Term != nil {
					ap.Term.SearchPrevious()
				}
			}
			if renderTermTinyBtn(c, p, "loc-out-next", uikit.IconChevronRight, i18n.T("t_terminal_search_next"), false) && matchCnt > 0 {
				lp.OutputMatchIdx = (lp.OutputMatchIdx + 1) % matchCnt
				if ap != nil && ap.Term != nil {
					ap.Term.SearchNext()
				}
			}
			if matchCnt > 0 && lp.OutputMatchIdx < matchCnt {
				cur := lp.OutputMatches[lp.OutputMatchIdx]
				if renderTermTinyBtn(c, p, "loc-out-copy", uikit.IconCopy, i18n.T("t_ssh_action_copy_short"), false) {
					m.copyToClipboard(c, cur.Text)
					m.toast(i18n.T("t_terminal_toast_copied_selection"), uikit.TruncateText(cur.Text, 64), "info")
				}
			}
			ui.Spacer(c)
			if m.renderCompactIconBtn(c, p, "loc-out-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
				lp.OutputSearchOpen = false
				if ap != nil && ap.Term != nil {
					ap.Term.EndSearch()
				}
			}
		})

		if len(lp.OutputMatches) > 0 {
			ui.Scroll(c.Key("loc-out-list")).FillWidth().MaxHeight(92).Background(p.CodeBg).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 8).Gap(2).Children(func() {
					start := max(0, lp.OutputMatchIdx-2)
					end := min(len(lp.OutputMatches), start+8)
					for idx := start; idx < end; idx++ {
						item := lp.OutputMatches[idx]
						curIdx := idx
						active := idx == lp.OutputMatchIdx
						row := ui.ButtonBase(c.Key(fmt.Sprintf("loc-om-%d", idx))).FillWidth().Height(22).Padding(0, 6).Radius(4).
							Justify(ui.Start).AlignItems(ui.Center).Gap(8).Cursor(ui.CursorPointer).Label(item.Text)
						if active {
							row.Background(p.AccentSoft)
						} else if row.Hovered() {
							row.Background(p.CardHover)
						}
						row.Children(func() {
							ui.Textf(c, "L%d", item.LineNo).Width(42).FontSize(p.FS(10)).Font(p.Mono()).FontFeatures("tnum").TextColor(p.Accent).Direction(ui.LeftToRight).SingleLine()
							ui.Text(c, item.Text).FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.Text).Direction(ui.LeftToRight).Grow(1).SingleLine()
						})
						if row.Clicked() {
							lp.OutputMatchIdx = curIdx
							m.copyToClipboard(c, item.Text)
						}
					}
				})
			})
		}
	})
}

func (m *Module) renderLocalSnippetDrawer(c *ui.Context, p uikit.Palette, sess *terminalSession) {
	lp := m.ensureLocalParity()
	snippets := m.localTerminalSnippets()

	ui.Column(c.Key("loc-snippet-drawer")).FillWidth().Shrink(0).MaxHeight(220).
		Background(p.Drawer).BorderWidth(0, 0, 1, 0).BorderColor(p.BorderStrong).Children(func() {
		ui.Row(c).Unselectable().Height(30).Padding(0, 10).Gap(6).Background(p.Card).
			BorderWidth(0, 0, 1, 0).BorderColor(p.Divider).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, uikit.IconBolt).Size(12, 12).TextColor(p.Accent).Shrink(0)
			ui.Text(c, i18n.T("t_term_parity_snippets_title")).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
			ui.Row(c).Width(180).Height(22).Padding(0, 6).Radius(5).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
				ui.TextInputBase(c.Key("loc-sn-filter"), &lp.SnippetFilter).Grow(1).MinWidth(0).
					FontSize(p.FS(10.5)).TextColor(p.Text).
					Placeholder(i18n.T("t_term_parity_snippets_filter")).Label(i18n.T("t_term_parity_snippets_filter"))
			})
			if uikit.RenderToggleChip(c, p, "loc-sn-enter", i18n.T("t_term_parity_snippets_auto_enter"), lp.SnippetAutoEnter) {
				lp.SnippetAutoEnter = !lp.SnippetAutoEnter
			}
			ui.Spacer(c)
			if m.renderCompactIconBtn(c, p, "loc-sn-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
				lp.SnippetOpen = false
			}
		})

		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Padding(6, 10).Gap(10).Children(func() {
			ui.Scroll(c.Key("loc-sn-list")).Grow(1).MinWidth(0).MaxHeight(170).Children(func() {
				ui.Column(c).FillWidth().Gap(4).Children(func() {
					q := strings.ToLower(strings.TrimSpace(lp.SnippetFilter))
					for _, sn := range snippets {
						snCopy := sn
						if q != "" && !strings.Contains(strings.ToLower(snCopy.Name+" "+snCopy.Category+" "+snCopy.Command), q) {
							continue
						}
						selected := lp.ActiveSnippetID == snCopy.ID
						params := sshcore.ParseSnippetParams(snCopy.Command)
						rowBg := p.Card
						rowBorder := p.Border
						if selected {
							rowBg = p.AccentSoft
							rowBorder = p.AccentBorder
						}
						ui.Row(c.Key("loc-sn-"+snCopy.ID)).FillWidth().Height(28).Padding(0, 8).Gap(6).
							Radius(6).Background(rowBg).Border(1, rowBorder).AlignItems(ui.Center).Children(func() {
							ui.Text(c, snCopy.Name).Width(130).FontSize(p.FS(11)).FontWeight(p.FW(600)).TextColor(p.Text).SingleLine().Shrink(0)
							ui.Text(c, snCopy.Command).FontSize(p.FS(10.5)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.TextSecondary).Grow(1).MinWidth(0).SingleLine()
							if len(params) > 0 {
								if renderTermTinyBtn(c, p, "sn-cfg-"+snCopy.ID, uikit.IconSliders, i18n.Tf("t_term_parity_snippets_params_btn", i18n.Args{"count": len(params)}), selected) {
									lp.ActiveSnippetID = snCopy.ID
									lp.SnippetParamVals = map[string]string{}
									for _, pm := range params {
										lp.SnippetParamVals[pm.Name] = pm.DefaultValue
									}
								}
							} else {
								if renderTermTinyBtn(c, p, "sn-send-"+snCopy.ID, uikit.IconPlay, i18n.T("t_term_parity_snippets_send"), true) {
									m.sendTextToLocalTerminalGuarded(sess, snCopy.Command, lp.SnippetAutoEnter)
								}
							}
						})
					}
				})
			})

			var activeSn *sshcore.QuickSnippet
			for i := range snippets {
				if snippets[i].ID == lp.ActiveSnippetID {
					activeSn = &snippets[i]
					break
				}
			}
			if activeSn != nil {
				params := sshcore.ParseSnippetParams(activeSn.Command)
				if len(params) > 0 {
					if lp.SnippetParamVals == nil {
						lp.SnippetParamVals = map[string]string{}
					}
					ui.Column(c.Key("loc-sn-params")).Width(320).Shrink(0).Padding(8, 10).Gap(6).Radius(8).
						Background(p.Card).Border(1, p.AccentBorder).Children(func() {
						ui.Text(c, activeSn.Name).FontSize(p.FS(11.5)).FontWeight(p.FW(700)).TextColor(p.Text).SingleLine()
						for _, pm := range params {
							pmName := pm.Name
							val := lp.SnippetParamVals[pmName]
							ui.Row(c.Key("loc-snp-"+pmName)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, pmName).Width(84).FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.TextSecondary).Direction(ui.LeftToRight).SingleLine()
								box := ui.Row(c).Grow(1).MinWidth(0).Height(24).Padding(0, 6).Radius(5).Background(p.Input).Border(1, p.Border).AlignItems(ui.Center)
								box.Children(func() {
									ui.TextInputBase(c.Key("loc-snpi-"+activeSn.ID+"-"+pmName), &val).Grow(1).MinWidth(0).
										FontSize(p.FS(11)).Font(p.Mono()).Direction(ui.LeftToRight).TextColor(p.Text).
										Placeholder(pm.DefaultValue).Label(pmName)
								})
								lp.SnippetParamVals[pmName] = val
							})
						}
						rendered := sshcore.RenderSnippetTemplate(activeSn.Command, lp.SnippetParamVals)
						ui.Box(c).FillWidth().Padding(5, 7).Radius(5).Background(p.CodeBg).Direction(ui.LeftToRight).Children(func() {
							ui.Text(c, rendered).FontSize(p.FS(10.5)).Font(p.Mono()).TextColor(p.Cyan).Direction(ui.LeftToRight).SingleLine()
						})
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Spacer(c)
							if renderTermTinyBtn(c, p, "loc-snp-paste", uikit.IconCopy, i18n.T("t_term_parity_snippets_paste"), false) {
								m.sendTextToLocalTerminalGuarded(sess, rendered, false)
							}
							if uikit.RenderPrimaryAction(c, p, "loc-snp-run", uikit.IconPlay, i18n.T("t_term_parity_snippets_send")) {
								m.sendTextToLocalTerminalGuarded(sess, rendered, lp.SnippetAutoEnter)
							}
						})
					})
				}
			}
		})
	})
}

func (m *Module) renderLocalDangerConfirmModal(c *ui.Context, p uikit.Palette) {
	lp := m.ensureLocalParity()
	dm := &lp.DangerConfirm
	ui.Overlay(c, func() {
		ui.Box(c.Key("loc-danger-layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough().ZIndex(46).Children(func() {
			if !dm.Open {
				return
			}
			back := ui.Box(c.Key("loc-danger-back")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
				Background(p.Backdrop).ZIndex(1).Transition(uikit.BackdropMotion)
			if back.Clicked() {
				dm.Open = false
			}
			winW, _ := c.Size()
			modalW := float32(470)
			if winW > 0 && winW-40 < modalW {
				modalW = max(float32(320), winW-40)
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().ZIndex(2).PassThrough().Children(func() {
				panel := ui.Column(c.Key("loc-danger-panel")).Width(modalW).
					Clip().Modal().Role(ui.RoleDialog).Label(i18n.T("t_term_parity_danger_title")).Transition(uikit.ModalMotion)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row(c).Unselectable().Padding(12, 16).Gap(8).AlignItems(ui.Center).
						Background(p.DangerSoft).BorderWidth(0, 0, 1, 0).BorderColor(p.Danger.Alpha(0.35)).Children(func() {
						ui.Icon(c, uikit.IconShield).Size(16, 16).TextColor(p.Danger).Shrink(0)
						ui.Text(c, i18n.T("t_term_parity_danger_title")).FontSize(p.FS(14)).FontWeight(p.FW(700)).TextColor(p.Danger).Grow(1).SingleLine()
						if uikit.RenderIconButton(c, p, "loc-dng-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false) {
							dm.Open = false
						}
					})
					ui.Column(c).Padding(14, 16).Gap(10).Children(func() {
						ui.Text(c, i18n.Tf("t_term_parity_danger_desc", i18n.Args{"rule": firstNonEmpty(dm.Pattern, dm.RuleID)})).
							FontSize(p.FS(12)).TextColor(p.TextSecondary)
						ui.Box(c).Selectable().FillWidth().Padding(9, 10).Radius(8).Background(p.CodeBg).Border(1, p.Danger.Alpha(0.4)).Direction(ui.LeftToRight).Children(func() {
							ui.Text(c, dm.Command).FontSize(p.FS(11.5)).Font(p.Mono()).TextColor(p.Danger).Direction(ui.LeftToRight)
						})
					})
					ui.Box(c).Height(1).FillWidth().Background(p.Divider)
					ui.Row(c).Unselectable().Padding(10, 16).Gap(8).AlignItems(ui.Center).Background(p.Card).Children(func() {
						ui.Spacer(c)
						if uikit.RenderPillButton(c, p, "loc-dng-cancel", nil, i18n.T("t_common_cancel"), false) {
							dm.Open = false
						}
						if uikit.RenderDangerAction(c, p, "loc-dng-confirm", uikit.IconPlay, i18n.T("t_term_parity_danger_confirm")) {
							sess := m.findTerminalSession(dm.SessionID)
							if sess == nil {
								sess = m.activeTerminalSession()
							}
							cmd, autoEnter := dm.Command, dm.AutoEnter
							dm.Open = false
							m.sendTextToLocalTerminalDirect(sess, cmd, autoEnter)
						}
					})
				})
			})
		})
	})
}
