package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/ssh"
	"agent_deck/internal/drivers/terminal/emu"
	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/fuzzy"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type termLogSink interface {
	WriteRaw(p []byte)
	LastError() error
	Close() error
}

// localTermRecorder 托管本地原生终端的实时日志录制器（优先走 ReconnectableConn 流式零丢行直写，无 Conn 时优雅回退快照轮询）
type localTermRecorder struct {
	mu         sync.Mutex
	detachOnce sync.Once
	logger     termLogSink
	streamPane *terminalPane
	streamConn atomic.Pointer[termkit.ReconnectableConn]
	logPath    string
	started    time.Time
	stopCh     chan struct{}
	stopped    bool
	lastSnap   string
	buf        strings.Builder
}

func (r *localTermRecorder) hasWriteError() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	lg := r.logger
	r.mu.Unlock()
	return lg != nil && lg.LastError() != nil
}

// stop 在 rec.mu 外立即解绑流式日志钩子并等待全部在途输出回调返回，随后再加锁有序落盘关闭记录器，彻底避免 AB-BA 锁反转与高频输出饥饿。
func (r *localTermRecorder) stop(finalSnapshot func() string) {
	if r == nil {
		return
	}
	conn := r.streamConn.Load()
	if conn == nil {
		r.mu.Lock()
		if r.streamPane != nil {
			conn = r.streamPane.Conn
		}
		r.mu.Unlock()
	}

	if conn != nil {
		r.detachOnce.Do(func() {
			conn.SetStreamLogger(nil)
		})
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	wasStream := conn != nil || r.streamPane != nil
	r.streamConn.Store(nil)
	r.streamPane = nil
	if !r.stopped {
		r.stopped = true
		if r.stopCh != nil {
			close(r.stopCh)
		}
		if !wasStream && finalSnapshot != nil {
			if curr := finalSnapshot(); curr != "" {
				if delta := diffTerminalSnapshot(r.lastSnap, curr); delta != "" {
					r.lastSnap = curr
					if r.buf.Len() < 512*1024 {
						r.buf.WriteString(delta)
					}
					if r.logger != nil {
						r.logger.WriteRaw([]byte(delta))
					}
				}
			}
		}
	}
	if r.logger != nil {
		_ = r.logger.Close()
		r.logger = nil
	}
}

type streamRecorderWriter struct {
	rec *localTermRecorder
}

func (w *streamRecorderWriter) Write(p []byte) (int, error) {
	if w == nil || w.rec == nil || len(p) == 0 {
		return len(p), nil
	}
	r := w.rec
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return len(p), nil
	}
	if r.logger != nil {
		r.logger.WriteRaw(p)
	}
	if r.buf.Len() < 512*1024 {
		remain := 512*1024 - r.buf.Len()
		if len(p) > remain {
			r.buf.Write(p[:remain])
		} else {
			r.buf.Write(p)
		}
	}
	return len(p), nil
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
	Open         bool
	SessionID    string
	PaneID       string
	StrictTarget bool
	HistorySeq   uint64
	RuleID       string
	Pattern      string
	Command      string
	AutoEnter    bool
}

type localTermParityState struct {
	ToolbarOpen        bool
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
	OutputSearchInput  *ui.TextInputElement
	OutputSearchSessID string
	OutputSearchLen    int
	OutputMatches      []localTermSearchMatch
	OutputMatchIdx     int

	SafePasteOpen      bool
	SafePasteDraft     string
	SafePasteAutoEnter bool

	WatchOpen       bool
	WatchPattern    string
	WatchSilenceTxt string
	WatchActive     map[string]*localOutputWatchState
	WatchErrMsg     string

	HighlightEngine *termkit.HighlightEngine

	DangerConfirm localTermDangerConfirmState
}

const localOutputWatchID = "local_output_watch"

// localOutputWatchMatcher 维护跨 PTY 读取分块的流式 ANSI 状态机与滚动行缓冲，避免关键词被拆分到两个读取块时漏报
type localOutputWatchMatcher struct {
	mu       sync.Mutex
	re       *regexp.Regexp
	stripper termemu.StreamANSIStripper
	pending  string
}

func newLocalOutputWatchMatcher(re *regexp.Regexp) *localOutputWatchMatcher {
	return &localOutputWatchMatcher{re: re}
}

func (wm *localOutputWatchMatcher) Feed(chunk []byte) (string, bool) {
	if wm == nil || wm.re == nil || len(chunk) == 0 {
		return "", false
	}
	wm.mu.Lock()
	defer wm.mu.Unlock()
	clean := wm.stripper.Feed(chunk)
	if clean == "" {
		return "", false
	}
	wm.pending += clean
	// 先逐行检测已完整到达的行
	for {
		nl := strings.IndexByte(wm.pending, '\n')
		if nl < 0 {
			break
		}
		line := wm.pending[:nl]
		wm.pending = wm.pending[nl+1:]
		if hit := wm.re.FindString(line); hit != "" {
			return hit, true
		}
	}
	// 再立即检测当前尚未换行的增量缓冲（使 "ER"+"ROR" 无需等待换行即可命中）
	if hit := wm.re.FindString(wm.pending); hit != "" {
		return hit, true
	}
	const maxPendingTailBytes = 4096
	if len(wm.pending) > maxPendingTailBytes {
		wm.pending = wm.pending[len(wm.pending)-maxPendingTailBytes:]
	}
	return "", false
}

type localOutputWatchState struct {
	Pattern    string
	SilenceSec int
	Pane       *terminalPane
	StopCh     chan struct{}
	Triggered  atomic.Bool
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
	if lp.WatchActive == nil {
		lp.WatchActive = map[string]*localOutputWatchState{}
		lp.WatchSilenceTxt = "15"
	}
	if lp.HighlightEngine == nil {
		lp.HighlightEngine = termkit.NewHighlightEngine("generic", nil)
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

func captureLocalPaneANSI(pane *terminalPane) string {
	if pane == nil {
		return ""
	}
	if pane.Term != nil {
		if snap := string(pane.Term.Snapshot()); strings.TrimSpace(termemu.StripANSI(snap)) != "" {
			return snap
		}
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
	logger, err := termemu.OpenSessionLoggerWithOptions(logDir, termemu.SessionLogOptions{
		Template:          "{session}_{date}_{time}.log",
		SessionName:       firstNonEmpty(sess.displayTitle(), sess.ID),
		Header:            header,
		MaxSizeMB:         100,
		IncludeTimestamps: true,
		OnWriteError: func(werr error) {
			m.updateUI(func() {
				m.toast(i18n.T("t_term_parity_log_write_failed"), werr.Error(), "error")
			})
		},
	})
	if err != nil {
		m.toast(i18n.T("t_term_parity_rec_failed"), i18n.FormatError(err), "error")
		return
	}

	ap := sess.activePane()
	initial := captureLocalPaneRawText(ap)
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
	var streamConn *termkit.ReconnectableConn
	if ap != nil && ap.Conn != nil {
		rec.streamPane = ap
		rec.streamConn.Store(ap.Conn)
		streamConn = ap.Conn
	}
	lp.Recorders[sess.ID] = rec
	lp.LastLogPath[sess.ID] = logger.Path()
	m.toast(i18n.T("t_term_parity_rec_started"), fileName, "info")

	// 优先挂接 ReconnectableConn 流式旁路直写文件，彻底替代旧 400ms 轮询截屏实现零丢行录制
	if streamConn != nil {
		streamConn.SetStreamLogger(&streamRecorderWriter{rec: rec})
		return
	}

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
				r.stop(nil)
				return
			case <-ticker.C:
				m.updateUI(func() {
					uikit.MarkScopedUpdate()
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

	rec.stop(func() string {
		return captureLocalPaneRawText(sess.activePane())
	})

	m.toast(i18n.T("t_term_parity_rec_stopped"), filepath.Base(logPath), "success")
}

func (m *Module) stopAllLocalTermRecordings() {
	lp := &m.ws.LocalParity
	if len(lp.Recorders) == 0 {
		return
	}
	recs := make([]*localTermRecorder, 0, len(lp.Recorders))
	for id, rec := range lp.Recorders {
		delete(lp.Recorders, id)
		if rec != nil {
			recs = append(recs, rec)
		}
	}
	for _, rec := range recs {
		rec.stop(nil)
	}
}

func detectLocalDangerousCommand(cmd string) (ruleID, pattern string, matched bool) {
	if m, ok := sshcore.DetectDangerousCommand(cmd); ok {
		return m.RuleID, m.Pattern, true
	}
	return termkit.DetectDangerousCommand(cmd)
}

func (m *Module) sendTextToLocalTerminalGuarded(sess *terminalSession, cmd string, autoEnter bool) {
	if sess == nil {
		return
	}
	m.sendTextToLocalPaneGuarded(sess, sess.activePane(), cmd, autoEnter, false)
}

func (m *Module) sendTextToLocalPaneGuarded(sess *terminalSession, pane *terminalPane, cmd string, autoEnter, strictTarget bool) {
	if sess == nil || pane == nil || strings.TrimSpace(cmd) == "" {
		return
	}
	lp := m.ensureLocalParity()
	if lp.DangerGuardEnabled {
		if ruleID, pat, danger := detectLocalDangerousCommand(cmd); danger {
			lp.DangerConfirm = localTermDangerConfirmState{
				Open:         true,
				SessionID:    sess.ID,
				PaneID:       pane.ID,
				StrictTarget: strictTarget,
				RuleID:       ruleID,
				Pattern:      pat,
				Command:      cmd,
				AutoEnter:    autoEnter,
			}
			m.bumpModal()
			return
		}
	}
	m.sendTextToLocalPaneDirect(sess, pane, cmd, autoEnter)
}

func (m *Module) sendTextToLocalTerminalDirect(sess *terminalSession, cmd string, autoEnter bool) {
	if sess == nil {
		return
	}
	m.sendTextToLocalPaneDirect(sess, sess.activePane(), cmd, autoEnter)
}

func (m *Module) sendTextToLocalPaneDirect(sess *terminalSession, ap *terminalPane, cmd string, autoEnter bool) {
	if sess == nil || ap == nil || cmd == "" {
		return
	}
	if ap.ReadOnly {
		m.toast(i18n.T("t_term_badge_readonly"), i18n.T("t_term_act_readonly_blocked"), "warning")
		return
	}
	if ap.Exited || !ap.Running {
		return
	}
	if ap.Term != nil {
		if autoEnter {
			// 执行路径必须保证正文与提交回车严格原子有序，避免 Kitty 5522 异步剪贴板握手导致回车抢跑。
			wire := termkit.NormalizePasteForTerminalInput(cmd)
			if wire == "" {
				return
			}
			wire = strings.TrimRight(wire, "\r\n")
			var seq []byte
			if strings.ContainsRune(wire, '\r') && ap.bracketedMode.Load() {
				clean := strings.ReplaceAll(wire, "\x1b[201~", "")
				seq = make([]byte, 0, len(clean)+16)
				seq = append(seq, "\x1b[200~"...)
				seq = append(seq, clean...)
				seq = append(seq, "\x1b[201~\r"...)
			} else {
				seq = make([]byte, 0, len(wire)+1)
				seq = append(seq, wire...)
				seq = append(seq, '\r')
			}
			ap.Term.Send(seq)
			if ap.ViewHandle.Valid() {
				ap.ViewHandle.Focus()
			}
		} else {
			wire := cmd
			if !ap.kittyPasteMode.Load() {
				wire = termkit.NormalizePasteForTerminalInput(wire)
			}
			if wire != "" {
				ap.Term.Paste(wire)
				if ap.ViewHandle.Valid() {
					ap.ViewHandle.Focus()
				}
			}
		}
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

	cleaned, _ := termkit.CleanTerminalTranscript(rawText, 100000, 32*1024*1024)
	lines := strings.Split(strings.ReplaceAll(cleaned, "\r\n", "\n"), "\n")
	matches := make([]localTermSearchMatch, 0, 32)
	for i, ln := range lines {
		if strings.Contains(strings.ToLower(ln), q) {
			matches = append(matches, localTermSearchMatch{
				LineNo: i + 1,
				Text:   strings.TrimSpace(ln),
			})
			if len(matches) >= 2000 {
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

func renderTermTinyBtn(p uikit.Palette, key string, icon *ui.SVG, label string, active bool, onClick ...func()) ui.Element {
	attrs := []s.Attr{
		s.Height(22), s.Padding(0, 7), s.Radius(5), s.Align(s.Center), s.Gap(4),
		s.Cursor(s.CursorPointer), s.NoShrink(true), s.BorderWidth(1),
	}
	if active {
		attrs = append(attrs, s.Background(p.AccentSoft), s.BorderColor(p.AccentBorder))
	} else {
		attrs = append(attrs,
			s.Background(p.Card), s.BorderColor(p.Border),
			s.Hover(s.Background(p.CardHover), s.BorderColor(p.BorderStrong)),
		)
	}
	btn := ui.ButtonBase().Key("ttb-" + key).Style(attrs...).Label(label)
	fg := p.TextSecondary
	if active {
		fg = p.Accent
	}
	btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(uikit.SizeAttr(10.5, 10.5), s.TextColor(fg), s.NoShrink(true))
		}
		if label != "" {
			ui.Text(label).Style(s.FontSize(p.FS(10.5)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(fg), s.SingleLine(true))
		}
	})
	if len(onClick) > 0 && onClick[0] != nil {
		btn.OnClick(uikit.Action(onClick[0]))
	}
	return btn
}

// renderLocalTerminalParityBar 在本地原生终端指挥塔顶部渲染 4 项 SSH 对齐能力条（录制 / 快捷片段 / 高危护栏 / 输出检索）
func (m *Module) renderLocalTerminalParityBar(p uikit.Palette, activeSess *terminalSession) {
	if activeSess == nil {
		return
	}
	lp := m.ensureLocalParity()

	ui.Row().Key("term-parity-bar-"+activeSess.ID).Unselectable().Style(s.Height(31), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Background(p.SurfaceSub), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		renderTermTinyBtnReactive(p, "loc-rec",
			func() *ui.SVG {
				m.mainRev.Track()
				if lp.Recorders[activeSess.ID] != nil {
					return uikit.IconStop
				}
				return uikit.IconPlay
			},
			func() string {
				m.mainRev.Track()
				if lp.Recorders[activeSess.ID] != nil {
					return i18n.T("t_term_parity_btn_stop_rec")
				}
				return i18n.T("t_term_parity_btn_record")
			},
			func() bool {
				m.mainRev.Track()
				return lp.Recorders[activeSess.ID] != nil
			},
			func() {
				m.toggleLocalTermRecording(activeSess)
				m.bumpMain()
			})

		ui.Show(func() bool {
			m.mainRev.Track()
			return lp.Recorders[activeSess.ID] != nil
		}, func() {
			ui.DynamicOn(func() bool {
				m.mainRev.Track()
				rec := lp.Recorders[activeSess.ID]
				return rec.hasWriteError()
			}, func(failed bool) {
				if failed {
					uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.T("t_term_parity_log_failed_badge"))
					return
				}
				ui.Row().Style(s.Padding(2, 6), s.Radius(99), s.Gap(4), s.Background(p.DangerSoft), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Box().Style(uikit.SizeAttr(5.5, 5.5), s.Radius(99), s.Background(p.Danger), s.NoShrink(true))
					ui.Text(i18n.T("t_term_parity_rec_live")).Style(s.FontSize(p.FS(9.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Danger), s.SingleLine(true))
				})
			})
		})

		ui.Show(func() bool {
			m.mainRev.Track()
			return lp.LastLogPath[activeSess.ID] != ""
		}, func() {
			renderTermTinyBtn(p, "loc-open-log", uikit.IconFolder, i18n.T("t_term_parity_btn_open_log"), false, func() {
				logPath := lp.LastLogPath[activeSess.ID]
				if m.isDemo() {
					m.toast(i18n.T("t_term_parity_btn_open_log"), logPath, "info")
				} else {
					_ = registry.OpenInExplorer(logPath)
				}
				uikit.MarkScopedUpdate()
			})
		})

		renderTermTinyBtnReactive(p, "loc-snippets",
			func() *ui.SVG { return uikit.IconBolt },
			func() string { return i18n.T("t_term_parity_btn_snippets") },
			func() bool {
				m.mainRev.Track()
				return lp.SnippetOpen
			},
			func() {
				lp.SnippetOpen = !lp.SnippetOpen
				m.bumpMain()
			})

		renderTermTinyBtnReactive(p, "loc-guard",
			func() *ui.SVG { return uikit.IconShield },
			func() string {
				m.mainRev.Track()
				if !lp.DangerGuardEnabled {
					return i18n.T("t_term_parity_btn_guard_off")
				}
				return i18n.T("t_term_parity_btn_guard_on")
			},
			func() bool {
				m.mainRev.Track()
				return lp.DangerGuardEnabled
			},
			func() {
				lp.DangerGuardEnabled = !lp.DangerGuardEnabled
				m.bumpMain()
			})

		renderTermTinyBtnReactive(p, "loc-safe-paste",
			func() *ui.SVG { return uikit.IconCopy },
			func() string { return i18n.T("t_term_parity_btn_safe_paste") },
			func() bool {
				m.mainRev.Track()
				return lp.SafePasteOpen
			},
			func() {
				lp.SafePasteOpen = !lp.SafePasteOpen
				m.bumpMain()
			})

		renderTermTinyBtnReactive(p, "loc-cmd-history",
			func() *ui.SVG { return uikit.IconHistory },
			func() string { return i18n.T("t_term_hist_btn_short") },
			func() bool {
				m.modalRev.Track()
				return m.ws.CommandHistory.Open
			},
			func() {
				m.OpenCommandHistoryModal(activeSess, activeSess.activePane())
			})

		renderTermTinyBtnReactive(p, "loc-out-search",
			func() *ui.SVG { return uikit.IconSearch },
			func() string { return i18n.T("t_term_parity_btn_output_search") },
			func() bool {
				m.mainRev.Track()
				return lp.OutputSearchOpen
			},
			func() {
				lp.OutputSearchOpen = !lp.OutputSearchOpen
				if !lp.OutputSearchOpen {
					if curAP := activeSess.activePane(); curAP != nil {
						if curAP.Term != nil {
							curAP.Term.EndSearch()
						}
						if curAP.ViewHandle.Valid() {
							curAP.ViewHandle.Focus()
						}
					}
				} else {
					uikit.FocusAndSelectAllInput(lp.OutputSearchInput)
				}
				m.bumpMain()
			})

		ui.Show(func() bool {
			m.mainRev.Track()
			return activeSess.activePane() != nil
		}, func() {
			renderTermTinyBtnReactive(p, "loc-readonly",
				func() *ui.SVG { return uikit.IconShield },
				func() string {
					m.mainRev.Track()
					if ap := activeSess.activePane(); ap != nil && ap.ReadOnly {
						return i18n.T("t_term_act_readonly_on")
					}
					return i18n.T("t_term_act_readonly")
				},
				func() bool {
					m.mainRev.Track()
					ap := activeSess.activePane()
					return ap != nil && ap.ReadOnly
				},
				func() {
					if ap := activeSess.activePane(); ap != nil {
						m.ToggleActivePaneReadOnly(activeSess, ap)
						m.bumpSidebar()
						m.bumpMain()
					}
				})
		})

		ui.Show(func() bool {
			m.mainRev.Track()
			return activeSess.paneCount() > 1 || activeSess.Broadcast
		}, func() {
			renderTermTinyBtnReactive(p, "loc-broadcast",
				func() *ui.SVG { return uikit.IconBroadcast },
				func() string {
					m.mainRev.Track()
					if activeSess.Broadcast {
						return i18n.T("t_term_act_broadcast_on")
					}
					return i18n.T("t_term_act_broadcast")
				},
				func() bool {
					m.mainRev.Track()
					return activeSess.Broadcast
				},
				func() {
					m.ToggleSessionBroadcast(activeSess)
					m.bumpSidebar()
					m.bumpMain()
				})
		})

		renderTermTinyBtnReactive(p, "loc-debug-tap",
			func() *ui.SVG { return uikit.IconCode },
			func() string { return i18n.T("t_term_act_debug_tap") },
			func() bool {
				m.mainRev.Track()
				ap := activeSess.activePane()
				return ap != nil && (ap.IsDebugTap || ap.DebugTapPaneID != "")
			},
			func() {
				m.ToggleDebugTapForActive()
				m.bumpSidebar()
				m.bumpMain()
			})

		renderTermTinyBtn(p, "loc-ai-diag", uikit.IconSparkle, i18n.T("t_term_act_ai_diagnose"), false, func() {
			m.DiagnoseActivePaneWithAI(activeSess.activePane())
			uikit.MarkScopedUpdate()
		})

		renderTermTinyBtnReactive(p, "loc-watch",
			func() *ui.SVG { return uikit.IconBell },
			func() string {
				m.mainRev.Track()
				if lp.WatchActive[activeSess.ID] != nil {
					return i18n.T("t_term_parity_btn_watch_on")
				}
				return i18n.T("t_term_parity_btn_watch")
			},
			func() bool {
				m.mainRev.Track()
				return lp.WatchOpen || lp.WatchActive[activeSess.ID] != nil
			},
			func() {
				lp.WatchOpen = !lp.WatchOpen
				m.bumpMain()
			})

		renderTermTinyBtn(p, "loc-export-html", uikit.IconDownload, i18n.T("t_term_parity_btn_export_html"), false, func() {
			m.exportActivePaneHTMLAsync(activeSess, activeSess.activePane(), p.Dark)
			uikit.MarkScopedUpdate()
		})

		ui.Show(func() bool {
			m.mainRev.Track()
			m.sidebarRev.Track()
			return m.ClosedTerminalHistoryCount() > 0
		}, func() {
			renderTermTinyBtn(p, "loc-undo-closed", uikit.IconHistory, i18n.T("t_term_btn_undo_closed"), false, func() {
				m.RestoreLastClosedTerminalWithToast()
				m.bumpSessionsAndChrome()
			})
		})

		renderTermTinyBtnReactive(p, "loc-quake",
			func() *ui.SVG { return uikit.IconTerminal },
			func() string { return i18n.T("t_term_act_quake_open") },
			func() bool {
				m.quakeRev.Track()
				return m.ws.Quake.Visible
			},
			func() {
				m.ToggleQuakeTerminal()
			})

		ui.Spacer()

		ui.Show(func() bool {
			m.mainRev.Track()
			return lp.Recorders[activeSess.ID] != nil
		}, func() {
			ui.Text(func() string {
				m.mainRev.Track()
				if rec := lp.Recorders[activeSess.ID]; rec != nil {
					return filepath.Base(rec.logPath)
				}
				return ""
			}).Style(s.FontSize(p.FS(10)), s.Font(p.Mono()), s.TextColor(p.TextMuted), s.SingleLine(true)).Direction(ui.LeftToRight)
		})
	})

	ui.Show(func() bool {
		m.mainRev.Track()
		return lp.SafePasteOpen
	}, func() {
		m.renderLocalSafePasteBar(p, activeSess)
	})
	ui.Show(func() bool {
		m.mainRev.Track()
		return lp.OutputSearchOpen
	}, func() {
		m.renderLocalOutputSearchPanel(p, activeSess)
	})
	ui.Show(func() bool {
		m.mainRev.Track()
		return lp.WatchOpen
	}, func() {
		m.renderLocalOutputWatchBar(p, activeSess)
	})
	ui.Show(func() bool {
		m.mainRev.Track()
		return lp.SnippetOpen
	}, func() {
		m.renderLocalSnippetDrawer(p, activeSess)
	})
}

func (m *Module) exportActivePaneHTMLAsync(sess *terminalSession, pane *terminalPane, darkTheme bool) {
	if sess == nil || pane == nil {
		return
	}
	raw := captureLocalPaneANSI(pane)
	if strings.TrimSpace(termemu.StripANSI(raw)) == "" {
		m.toast(i18n.T("t_term_parity_btn_export_html"), i18n.T("t_term_parity_export_html_empty"), "info")
		return
	}
	title := firstNonEmpty(sess.displayTitle(), sess.ID)
	doc := termkit.ExportTerminalHTML(title, raw, darkTheme)
	if m.isDemo() || m.disableDesktop() {
		m.copyToClipboard(doc)
		m.toast(i18n.T("t_term_parity_btn_export_html"), i18n.T("t_common_copied"), "success")
		return
	}
	var parent *mygo.Window
	if m.host != nil {
		parent = m.host.Window()
	}
	defName := termemu.FormatLogFilename(termemu.SessionLogOptions{
		Template:    "{session}_{date}_{time}.log",
		SessionName: title,
	}, time.Now())
	defName = strings.TrimSuffix(defName, filepath.Ext(defName)) + ".html"
	dlgTitle := i18n.T("t_term_parity_btn_export_html")
	go func() {
		dst, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:            parent,
			Title:             dlgTitle,
			DefaultPath:       defName,
			Filters:           []mygo.FileFilter{{Name: "HTML", Extensions: []string{"html"}}},
			CreateDirectories: true,
		})
		if err != nil || strings.TrimSpace(dst) == "" {
			return
		}
		outPath := dst
		if filepath.Ext(outPath) == "" {
			outPath += ".html"
		}
		werr := os.WriteFile(outPath, []byte(doc), 0o644)
		m.updateUI(func() {
			if werr != nil {
				m.toast(dlgTitle, werr.Error(), "error")
				return
			}
			m.toast(dlgTitle, i18n.Tf("t_term_parity_export_html_ok", i18n.Args{"path": outPath}), "success")
		})
	}()
}

func (m *Module) renderLocalOutputWatchBar(p uikit.Palette, sess *terminalSession) {
	lp := m.ensureLocalParity()

	ui.Row().Key("loc-watch-bar-"+sess.ID).Style(s.Width(s.Fill), s.Padding(5, 10), s.Gap(7), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.Wrap(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Icon(uikit.IconBell).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))
		ui.Text(i18n.T("t_term_parity_watch_pattern_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
		ui.Box().Style(s.Width(200)).Children(func() {
			box := ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Padding(0, 6), s.Radius(5), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				ui.TextInputBase(uikit.BindString(&lp.WatchPattern)).
					Placeholder("ERROR|panic|PASS|Done").
					Key("loc-watch-pat").
					Label(i18n.T("t_term_parity_watch_pattern_label")).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text)).
					Direction(ui.LeftToRight)
			})
		})

		ui.Text(i18n.T("t_term_parity_watch_silence_label")).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.TextSecondary))
		ui.Box().Style(s.Width(58)).Children(func() {
			box := ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Padding(0, 6), s.Radius(5), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Direction(ui.LeftToRight)
			box.Children(func() {
				ui.TextInputBase(uikit.BindString(&lp.WatchSilenceTxt)).
					Placeholder("15").
					Key("loc-watch-sec").
					Label(i18n.T("t_term_parity_watch_silence_label")).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text)).
					Direction(ui.LeftToRight)
			})
		})

		ui.DynamicOn(func() bool {
			m.mainRev.Track()
			return lp.WatchActive[sess.ID] != nil
		}, func(isActive bool) {
			if isActive {
				renderTermTinyBtn(p, "loc-watch-stop", uikit.IconStop, i18n.T("t_term_parity_watch_stop_btn"), true, func() {
					m.stopLocalOutputWatch(sess.ID)
					m.bumpMain()
				})
			} else {
				renderTermTinyBtn(p, "loc-watch-start", uikit.IconPlay, i18n.T("t_term_parity_watch_start_btn"), true, func() {
					m.startLocalOutputWatch(sess, sess.activePane())
					m.bumpMain()
				})
			}
		})
		ui.Show(func() bool {
			m.mainRev.Track()
			return lp.WatchErrMsg != ""
		}, func() {
			ui.Text(func() string {
				m.mainRev.Track()
				return lp.WatchErrMsg
			}).Style(s.FontSize(p.FS(10.5)), s.TextColor(p.Danger))
		})
	})
}

func (m *Module) startLocalOutputWatch(sess *terminalSession, pane *terminalPane) {
	if sess == nil || pane == nil {
		return
	}
	lp := m.ensureLocalParity()
	lp.WatchErrMsg = ""
	pat := strings.TrimSpace(lp.WatchPattern)
	sec, _ := strconv.Atoi(strings.TrimSpace(lp.WatchSilenceTxt))
	if pat == "" && sec <= 0 {
		lp.WatchErrMsg = i18n.T("t_term_parity_watch_err_empty")
		return
	}
	var re *regexp.Regexp
	if pat != "" {
		var err error
		re, err = regexp.Compile(pat)
		if err != nil {
			lp.WatchErrMsg = err.Error()
			return
		}
	}
	m.stopLocalOutputWatch(sess.ID)
	w := &localOutputWatchState{
		Pattern:    pat,
		SilenceSec: sec,
		Pane:       pane,
		StopCh:     make(chan struct{}),
	}
	lp.WatchActive[sess.ID] = w
	sessTitle := firstNonEmpty(sess.displayTitle(), sess.ID)
	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())

	var matcher *localOutputWatchMatcher
	if re != nil {
		matcher = newLocalOutputWatchMatcher(re)
	}
	if pane.Conn != nil {
		// 使用独立命名观察者，严禁覆盖内部主 watcher（如 Bracketed Paste 状态追踪）
		pane.Conn.AddOutputWatcher(localOutputWatchID, func(chunk []byte) {
			lastActivity.Store(time.Now().UnixNano())
			if matcher == nil || w.Triggered.Load() {
				return
			}
			if loc, ok := matcher.Feed(chunk); ok && w.Triggered.CompareAndSwap(false, true) {
				m.updateUI(func() {
					if m.ensureLocalParity().WatchActive[sess.ID] != w {
						return
					}
					m.toast(
						i18n.T("t_term_parity_watch_hit_title"),
						i18n.Tf("t_term_parity_watch_hit_msg", i18n.Args{"session": sessTitle, "match": uikit.TruncateText(loc, 48)}),
						"success",
					)
					m.stopLocalOutputWatch(sess.ID)
				})
			}
		})
	}
	if sec > 0 {
		stopCh := m.stopCh
		go func() {
			ticker := time.NewTicker(1 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-w.StopCh:
					return
				case <-stopCh:
					return
				case <-ticker.C:
					if w.Triggered.Load() {
						return
					}
					idle := time.Since(time.Unix(0, lastActivity.Load()))
					if idle >= time.Duration(sec)*time.Second && w.Triggered.CompareAndSwap(false, true) {
						m.updateUI(func() {
							if m.ensureLocalParity().WatchActive[sess.ID] != w {
								return
							}
							m.toast(
								i18n.T("t_term_parity_watch_silence_title"),
								i18n.Tf("t_term_parity_watch_silence_msg", i18n.Args{"session": sessTitle, "sec": sec}),
								"info",
							)
							m.stopLocalOutputWatch(sess.ID)
						})
						return
					}
				}
			}
		}()
	}
	m.toast(i18n.T("t_term_parity_btn_watch"), i18n.T("t_term_parity_watch_started"), "info")
}

func (m *Module) stopLocalOutputWatch(sessID string) {
	lp := m.ensureLocalParity()
	w := lp.WatchActive[sessID]
	if w == nil {
		return
	}
	delete(lp.WatchActive, sessID)
	close(w.StopCh)
	if w.Pane != nil && w.Pane.Conn != nil {
		w.Pane.Conn.RemoveOutputWatcher(localOutputWatchID)
	}
}

func (m *Module) renderLocalSafePasteBar(p uikit.Palette, sess *terminalSession) {
	lp := m.ensureLocalParity()
	draftSig := uikit.BindString(&lp.SafePasteDraft)
	sendDraft := func() {
		cmd := draftSig.Peek()
		if strings.TrimSpace(cmd) == "" {
			return
		}
		lp.SafePasteDraft = ""
		draftSig.Set("")
		m.sendTextToLocalTerminalGuarded(sess, cmd, lp.SafePasteAutoEnter)
		m.bumpMain()
		m.bumpModal()
	}

	ui.Row().Key("loc-safe-paste-bar-"+sess.ID).Style(s.Height(36), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))

		box := ui.Row().Style(
			s.Grow(1), s.MinWidth(0), s.Height(25), s.Padding(0, 8), s.Radius(6),
			s.Background(p.Input), s.BorderWidth(1),
			s.BorderColor(func() s.Color {
				m.mainRev.Track()
				_, _, isDanger := detectLocalDangerousCommand(draftSig.Get())
				if isDanger && lp.DangerGuardEnabled {
					return p.Danger.Alpha(0.65)
				}
				return p.Border
			}),
			s.Align(s.Center),
		)
		box.Children(func() {
			ui.TextInputBase(draftSig).
				Placeholder(i18n.T("t_term_parity_safe_paste_placeholder")).
				OnSubmit(sendDraft).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEscape {
						lp.SafePasteOpen = false
						m.bumpMain()
						return true
					}
					return false
				}).
				Key("loc-sp-input-"+sess.ID).
				Label(i18n.T("t_term_parity_btn_safe_paste")).
				Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Text)).
				Direction(ui.LeftToRight)
		})

		ui.DynamicOn(func() string {
			m.mainRev.Track()
			if !lp.DangerGuardEnabled {
				return ""
			}
			_, pat, isDanger := detectLocalDangerousCommand(draftSig.Get())
			if !isDanger {
				return ""
			}
			return pat
		}, func(pat string) {
			if pat != "" {
				uikit.RenderBadge(p, p.DangerSoft, p.Danger, i18n.Tf("t_term_parity_danger_badge", i18n.Args{"rule": pat}))
			}
		})

		renderToggleChipReactive(p, "loc-sp-enter",
			func() string { return i18n.T("t_term_parity_snippets_auto_enter") },
			func() bool {
				m.mainRev.Track()
				return lp.SafePasteAutoEnter
			},
			func() {
				lp.SafePasteAutoEnter = !lp.SafePasteAutoEnter
				m.bumpMain()
			})

		uikit.RenderPrimaryAction(p, "loc-sp-send", uikit.IconPlay, i18n.T("t_term_parity_snippets_send"), sendDraft)

		m.renderCompactIconBtn(p, "loc-sp-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
			lp.SafePasteOpen = false
			m.bumpMain()
		})
	})
}

func (m *Module) renderLocalOutputSearchPanel(p uikit.Palette, sess *terminalSession) {
	lp := m.ensureLocalParity()
	resRev := ui.NewSignal[uint64](0)
	bumpResults := func() { resRev.Set(resRev.Peek() + 1) }

	m.refreshLocalOutputSearchMatches(sess, sess.activePane())

	qSig := uikit.BindString(&lp.OutputSearchQuery, func(q string) {
		lp.OutputSearchLen = -1
		ap := sess.activePane()
		if ap != nil && ap.Term != nil {
			if strings.TrimSpace(q) != "" {
				ap.Term.Search(q)
			} else {
				ap.Term.EndSearch()
			}
		}
		m.refreshLocalOutputSearchMatches(sess, ap)
		bumpResults()
	})

	ui.Column().Key("loc-out-search-panel").Style(s.Width(s.Fill), s.NoShrink(true), s.Background(p.Card), s.BorderColor(p.Divider), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(s.Height(34), s.Padding(0, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Icon(uikit.IconSearch).Style(uikit.SizeAttr(12.5, 12.5), s.TextColor(p.Accent), s.NoShrink(true))

			inpBox := ui.Row().Style(s.Width(260), s.Height(24), s.Padding(0, 7), s.Radius(6), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center))
			inpBox.Children(func() {
				var outInp *ui.TextInputElement
				stepMatch := func(delta int) {
					if len(lp.OutputMatches) == 0 {
						return
					}
					n := len(lp.OutputMatches)
					lp.OutputMatchIdx = (lp.OutputMatchIdx + delta%n + n) % n
					if ap := sess.activePane(); ap != nil && ap.Term != nil {
						if delta < 0 {
							ap.Term.SearchPrevious()
						} else {
							ap.Term.SearchNext()
						}
					}
					bumpResults()
				}
				outInp = ui.TextInputBase(qSig).
					Placeholder(i18n.T("t_term_parity_search_placeholder")).
					OnSubmit(func() {
						stepMatch(1)
					}).
					OnTextKey(func(k ui.TextKey) bool {
						if (k.Mods == ui.Ctrl || k.Mods == ui.Cmd) && k.Key == ui.KeyF {
							uikit.FocusAndSelectAllInput(outInp)
							return true
						}
						switch k.Key {
						case ui.KeyEscape:
							lp.OutputSearchOpen = false
							if ap := sess.activePane(); ap != nil {
								if ap.Term != nil {
									ap.Term.EndSearch()
								}
								if ap.ViewHandle.Valid() {
									ap.ViewHandle.Focus()
								}
							}
							m.bumpMain()
							return true
						case ui.KeyEnter:
							if k.Mods&ui.Shift != 0 {
								stepMatch(-1)
							} else {
								stepMatch(1)
							}
							return true
						case ui.KeyF3:
							if k.Mods&ui.Shift != 0 {
								stepMatch(-1)
							} else {
								stepMatch(1)
							}
							return true
						}
						return false
					})
				outInp.Key("loc-out-q-"+sess.ID).
					Label(i18n.T("t_term_parity_search_placeholder")).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11.5)), s.TextColor(p.Text))
				uikit.AutoFocusAndSelectAll(outInp)
				lp.OutputSearchInput = outInp
			})

			renderTermTinyBtn(p, "loc-out-refresh", uikit.IconRefresh, i18n.T("t_ssh_action_refresh"), false, func() {
				lp.OutputSearchLen = -1
				m.refreshLocalOutputSearchMatches(sess, sess.activePane())
				bumpResults()
				uikit.MarkScopedUpdate()
			})

			ui.Show(func() bool {
				m.mainRev.Track()
				_ = resRev.Get()
				return strings.TrimSpace(lp.OutputSearchQuery) != ""
			}, func() {
				ui.Text(func() string {
					m.mainRev.Track()
					_ = resRev.Get()
					matchCnt := len(lp.OutputMatches)
					if matchCnt > 0 {
						return fmt.Sprintf("%d / %d", lp.OutputMatchIdx+1, matchCnt)
					}
					return i18n.T("t_terminal_search_no_match")
				}).Style(s.FontSize(p.FS(11)), s.FontFeatures("tnum"), s.TextColor(p.TextSecondary), s.SingleLine(true))
			})
			renderTermTinyBtn(p, "loc-out-prev", uikit.IconChevronLeft, i18n.T("t_terminal_search_prev"), false, func() {
				if cnt := len(lp.OutputMatches); cnt > 0 {
					lp.OutputMatchIdx = (lp.OutputMatchIdx - 1 + cnt) % cnt
					if ap := sess.activePane(); ap != nil && ap.Term != nil {
						ap.Term.SearchPrevious()
					}
					bumpResults()
				}
				uikit.MarkScopedUpdate()
			})
			renderTermTinyBtn(p, "loc-out-next", uikit.IconChevronRight, i18n.T("t_terminal_search_next"), false, func() {
				if cnt := len(lp.OutputMatches); cnt > 0 {
					lp.OutputMatchIdx = (lp.OutputMatchIdx + 1) % cnt
					if ap := sess.activePane(); ap != nil && ap.Term != nil {
						ap.Term.SearchNext()
					}
					bumpResults()
				}
				uikit.MarkScopedUpdate()
			})
			ui.Show(func() bool {
				m.mainRev.Track()
				_ = resRev.Get()
				return len(lp.OutputMatches) > 0 && lp.OutputMatchIdx < len(lp.OutputMatches)
			}, func() {
				renderTermTinyBtn(p, "loc-out-copy", uikit.IconCopy, i18n.T("t_ssh_action_copy_short"), false, func() {
					if lp.OutputMatchIdx >= 0 && lp.OutputMatchIdx < len(lp.OutputMatches) {
						cur := lp.OutputMatches[lp.OutputMatchIdx]
						m.copyToClipboard(cur.Text)
						m.toast(i18n.T("t_terminal_toast_copied_selection"), uikit.TruncateText(cur.Text, 64), "info")
					}
					uikit.MarkScopedUpdate()
				})
			})

			ui.Spacer()
			m.renderCompactIconBtn(p, "loc-out-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
				lp.OutputSearchOpen = false
				if ap := sess.activePane(); ap != nil && ap.Term != nil {
					ap.Term.EndSearch()
				}
				m.bumpMain()
			})
		})

		ui.Show(func() bool {
			m.mainRev.Track()
			_ = resRev.Get()
			return len(lp.OutputMatches) > 0
		}, func() {
			ui.ScrollView().Key("loc-out-list").Style(s.Width(s.Fill), s.MaxHeight(92), s.Background(p.CodeBg)).Children(func() {
				ui.DynamicOn(func() uint64 {
					return resRev.Get()
				}, func(_ uint64) {
					ui.Column().Style(s.Width(s.Fill), s.Padding(4, 8), s.Gap(2)).Children(func() {
						start := max(0, lp.OutputMatchIdx-2)
						end := min(len(lp.OutputMatches), start+8)
						for idx := start; idx < end; idx++ {
							item := lp.OutputMatches[idx]
							curIdx := idx
							active := idx == lp.OutputMatchIdx
							rowAttrs := []s.Attr{
								s.Width(s.Fill), s.Height(22), s.Padding(0, 6), s.Radius(4),
								s.Justify(s.Start), s.Align(s.Center), s.Gap(8), s.Cursor(s.CursorPointer),
							}
							if active {
								rowAttrs = append(rowAttrs, s.Background(p.AccentSoft))
							} else {
								rowAttrs = append(rowAttrs, s.Hover(s.Background(p.CardHover)))
							}
							row := ui.ButtonBase().Key(fmt.Sprintf("loc-om-%d", idx)).Style(rowAttrs...).Label(item.Text)
							row.Children(func() {
								ui.Textf("L%d", item.LineNo).Style(s.Width(42), s.FontSize(p.FS(10)), s.Font(p.Mono()), s.FontFeatures("tnum"), s.TextColor(p.Accent), s.SingleLine(true)).Direction(ui.LeftToRight)
								renderSemanticHighlightedLine(p, lp.HighlightEngine, item.Text)
							})
							row.OnClick(func() {
								lp.OutputMatchIdx = curIdx
								m.copyToClipboard(item.Text)
								bumpResults()
							})
						}
					})
				})
			})
		})
	})
}

func renderSemanticHighlightedLine(p uikit.Palette, eng *termkit.HighlightEngine, line string) {

	if eng == nil || strings.TrimSpace(line) == "" {

		ui.Text(line).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
		return
	}
	var spanBuf [12]termkit.HighlightSpan
	spans := eng.HighlightLine(line, termkit.HighlightRich, spanBuf[:0])

	if len(spans) == 0 {

		ui.Text(line).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.Grow(1), s.SingleLine(true)).Direction(ui.LeftToRight)
		return
	}
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(0), s.Align(s.Center), s.Overflow(s.Clip)).Direction(ui.LeftToRight).Children(func() {
		pos := 0

		for _, sp := range spans {
			if sp.Start > pos && sp.Start <= len(line) {

				ui.Text(line[pos:sp.Start]).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true)).Direction(ui.LeftToRight)
			}
			end := min(sp.End, len(line))
			if sp.Start >= pos && end > sp.Start {
				col := p.Text
				bold := false
				switch sp.Role {
				case termkit.RoleError:
					col, bold = p.Danger, true
				case termkit.RoleWarning:
					col, bold = p.Warning, true
				case termkit.RoleSuccess:
					col = p.Success
				case termkit.RoleAddress:
					col = p.Accent
				case termkit.RoleURL:
					col = p.Cyan
				case termkit.RoleInterface:
					col = p.Purple
				case termkit.RoleMuted:
					col = p.TextMuted
				}

				attrs := []s.Attr{s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(col), s.SingleLine(true), s.NoShrink(true)}
				if bold {
					attrs = append(attrs, s.FontWeight(s.Weight(p.FW(700))))
				}
				ui.Text(line[sp.Start:end]).Style(attrs...).Direction(ui.LeftToRight)
				pos = end
			}
		}
		if pos < len(line) {

			ui.Text(line[pos:]).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true)).Direction(ui.LeftToRight)
		}
	})
}

type localSnippetRowItem struct {
	Snippet     sshcore.QuickSnippet
	Description string
	IsProject   bool
	SourceFile  string
}

func (m *Module) combinedLocalSnippets(sess *terminalSession) []localSnippetRowItem {
	var out []localSnippetRowItem
	var cwd string
	if sess != nil {
		if ap := sess.activePane(); ap != nil {
			cwd = ap.currentDir()
		}
	}
	if cwd != "" && !m.isDemo() {
		projSnips := termkit.DiscoverProjectSnippets(cwd)
		for idx, ps := range projSnips {
			out = append(out, localSnippetRowItem{
				Snippet: sshcore.QuickSnippet{
					ID:       fmt.Sprintf("proj-sn-%d-%s", idx, strings.ToLower(ps.Name)),
					Name:     ps.Name,
					Category: "project",
					Command:  ps.Input,
				},
				Description: ps.Description,
				IsProject:   true,
				SourceFile:  filepath.Base(ps.SourcePath),
			})
		}
	}
	for _, b := range m.localTerminalSnippets() {
		out = append(out, localSnippetRowItem{Snippet: b})
	}
	return out
}

func renderFuzzyHighlightedLabel(p uikit.Palette, text string, positions []int, width float32) {
	if len(positions) == 0 {

		ui.Text(text).Style(s.Width(width), s.FontSize(p.FS(11)), s.FontWeight(s.Weight(p.FW(600))), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
		return
	}
	spans := fuzzy.HighlightSpans(text, positions)
	ui.Row().Style(s.Width(width), s.NoShrink(true), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
		for _, sp := range spans {
			col := p.Text
			fw := p.FW(600)
			if sp.Matched {
				col = p.Accent
				fw = p.FW(700)
			}

			ui.Text(sp.Text).Style(s.FontSize(p.FS(11)), s.FontWeight(s.Weight(fw)), s.TextColor(col), s.SingleLine(true))
		}
	})
}

func (m *Module) renderLocalSnippetDrawer(p uikit.Palette, sess *terminalSession) {
	lp := m.ensureLocalParity()
	snRev := ui.NewSignal[uint64](0)
	bumpSnippets := func() { snRev.Set(snRev.Peek() + 1) }

	ui.Column().Key("loc-snippet-drawer").Style(s.Width(s.Fill), s.NoShrink(true), s.MaxHeight(220), s.Background(p.Drawer), s.BorderColor(p.BorderStrong), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Unselectable().Style(s.Height(30), s.Padding(0, 10), s.Gap(6), s.Background(p.Card), s.BorderColor(p.Divider), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(uikit.IconBolt).Style(uikit.SizeAttr(12, 12), s.TextColor(p.Accent), s.NoShrink(true))
			ui.Text(i18n.T("t_term_parity_snippets_title")).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))

			ui.Row().Style(s.Width(180), s.Height(22), s.Padding(0, 6), s.Radius(5), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center)).Children(func() {
				ui.TextInputBase(uikit.BindString(&lp.SnippetFilter, func(string) { bumpSnippets() })).
					Placeholder(i18n.T("t_term_parity_snippets_filter")).
					Key("loc-sn-filter").
					Label(i18n.T("t_term_parity_snippets_filter")).
					Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(10.5)), s.TextColor(p.Text))
			})

			renderToggleChipReactive(p, "loc-sn-enter",
				func() string { return i18n.T("t_term_parity_snippets_auto_enter") },
				func() bool {
					m.mainRev.Track()
					return lp.SnippetAutoEnter
				},
				func() {
					lp.SnippetAutoEnter = !lp.SnippetAutoEnter
					m.bumpMain()
				})

			renderTermTinyBtn(p, "loc-sn-save-proj", uikit.IconSave, i18n.T("t_term_act_save_snippet"), false, func() {
				dir := ""
				if sess != nil && sess.activePane() != nil {
					dir = sess.activePane().currentDir()
				}
				m.openSaveSnippetModal(dir, lp.SafePasteDraft)
			})
			ui.Spacer()
			m.renderCompactIconBtn(p, "loc-sn-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
				lp.SnippetOpen = false
				m.bumpMain()
			})
		})

		type snippetListKey struct {
			filter string
			cwd    string
			count  int
		}
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(6, 10), s.Gap(10)).Children(func() {
			ui.ScrollView().Key("loc-sn-list").Style(s.Grow(1), s.MinWidth(0), s.MaxHeight(170)).Children(func() {
				ui.DynamicOn(func() snippetListKey {
					m.mainRev.Track()
					_ = snRev.Get()
					cwd := ""
					if sess != nil && sess.activePane() != nil {
						cwd = sess.activePane().currentDir()
					}
					return snippetListKey{
						filter: strings.TrimSpace(lp.SnippetFilter),
						cwd:    cwd,
						count:  len(m.localTerminalSnippets()),
					}
				}, func(_ snippetListKey) {
					allItems := m.combinedLocalSnippets(sess)
					q := strings.TrimSpace(lp.SnippetFilter)
					type rankedSnippet struct {
						item      localSnippetRowItem
						positions []int
					}
					ranked := make([]rankedSnippet, 0, len(allItems))
					if q == "" {
						for _, it := range allItems {
							ranked = append(ranked, rankedSnippet{item: it})
						}
					} else {
						matches := fuzzy.Rank(q, allItems, func(it localSnippetRowItem) string {
							return it.Snippet.Name + " " + it.Snippet.Category + " " + it.Snippet.Command + " " + it.Description
						})
						for _, mt := range matches {
							var namePos []int
							if nr, ok := fuzzy.Match(q, mt.Item.Snippet.Name); ok {
								namePos = nr.Positions
							}
							ranked = append(ranked, rankedSnippet{item: mt.Item, positions: namePos})
						}
					}

					ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
						for _, rk := range ranked {
							rowItem := rk.item
							snCopy := rowItem.Snippet
							isSelected := func() bool {
								m.mainRev.Track()
								_ = snRev.Get()
								return lp.ActiveSnippetID == snCopy.ID
							}
							params := sshcore.ParseSnippetParams(snCopy.Command)

							ui.Row().Key("loc-sn-"+snCopy.ID).Style(
								s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Gap(6), s.Radius(6),
								s.Background(func() s.Color {
									if isSelected() {
										return p.AccentSoft
									}
									return p.Card
								}),
								s.BorderWidth(1),
								s.BorderColor(func() s.Color {
									if isSelected() {
										return p.AccentBorder
									}
									return p.Border
								}),
								s.Align(s.Center),
							).Children(func() {
								renderFuzzyHighlightedLabel(p, snCopy.Name, rk.positions, 130)
								if rowItem.IsProject {
									uikit.RenderTinyTag(p, p.AccentSoft, p.Accent, firstNonEmpty(rowItem.SourceFile, ".wt.json"))
								}

								ui.Text(snCopy.Command).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).Direction(ui.LeftToRight)
								if len(params) > 0 {
									paramsCopy := params
									renderTermTinyBtnReactive(p, "sn-cfg-"+snCopy.ID,
										func() *ui.SVG { return uikit.IconSliders },
										func() string {
											return i18n.Tf("t_term_parity_snippets_params_btn", i18n.Args{"count": len(paramsCopy)})
										},
										isSelected,
										func() {
											lp.ActiveSnippetID = snCopy.ID
											lp.SnippetParamVals = map[string]string{}
											for _, pm := range paramsCopy {
												lp.SnippetParamVals[pm.Name] = pm.DefaultValue
											}
											bumpSnippets()
											m.bumpMain()
										})
								} else {
									renderTermTinyBtn(p, "sn-send-"+snCopy.ID, uikit.IconPlay, i18n.T("t_term_parity_snippets_send"), true, func() {
										m.sendTextToLocalTerminalGuarded(sess, snCopy.Command, lp.SnippetAutoEnter)
										m.bumpModal()
									})
								}
							})
						}
					})
				})
			})

			ui.DynamicOn(func() string {
				m.mainRev.Track()
				_ = snRev.Get()
				return lp.ActiveSnippetID
			}, func(activeID string) {
				if activeID == "" {
					return
				}
				allItems := m.combinedLocalSnippets(sess)
				var activeSn *sshcore.QuickSnippet
				for i := range allItems {
					if allItems[i].Snippet.ID == activeID {
						sn := allItems[i].Snippet
						activeSn = &sn
						break
					}
				}
				if activeSn == nil {
					return
				}
				snActive := *activeSn
				params := sshcore.ParseSnippetParams(snActive.Command)
				if len(params) == 0 {
					return
				}
				if lp.SnippetParamVals == nil {
					lp.SnippetParamVals = map[string]string{}
				}
				renderedSig := ui.NewSignal(sshcore.RenderSnippetTemplate(snActive.Command, lp.SnippetParamVals))

				ui.Column().Key("loc-sn-params").Style(s.Width(320), s.NoShrink(true), s.Padding(8, 10), s.Gap(6), s.Radius(8), s.Background(p.Card), s.BorderWidth(1), s.BorderColor(p.AccentBorder)).Children(func() {
					ui.Text(snActive.Name).Style(s.FontSize(p.FS(11.5)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Text), s.SingleLine(true))
					for _, pm := range params {
						pmName := pm.Name
						pmDef := pm.DefaultValue
						val := lp.SnippetParamVals[pmName]
						ui.Row().Key("loc-snp-"+pmName).Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text(pmName).Style(s.Width(84), s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.TextSecondary), s.SingleLine(true)).Direction(ui.LeftToRight)
							box := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, 6), s.Radius(5), s.Background(p.Input), s.BorderWidth(1), s.BorderColor(p.Border), s.Align(s.Center))
							box.Children(func() {
								ui.TextInputBase(uikit.BindString(&val, func(v string) {
									lp.SnippetParamVals[pmName] = v
									renderedSig.Set(sshcore.RenderSnippetTemplate(snActive.Command, lp.SnippetParamVals))
								})).
									Placeholder(pmDef).
									Key("loc-snpi-"+snActive.ID+"-"+pmName).
									Label(pmName).
									Style(s.Grow(1), s.MinWidth(0), s.FontSize(p.FS(11)), s.Font(p.Mono()), s.TextColor(p.Text)).
									Direction(ui.LeftToRight)
							})
						})
					}

					ui.Box().Style(s.Width(s.Fill), s.Padding(5, 7), s.Radius(5), s.Background(p.CodeBg)).Direction(ui.LeftToRight).Children(func() {
						ui.Text(renderedSig).Style(s.FontSize(p.FS(10.5)), s.Font(p.Mono()), s.TextColor(p.Cyan), s.SingleLine(true)).Direction(ui.LeftToRight)
					})
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Spacer()
						renderTermTinyBtn(p, "loc-snp-paste", uikit.IconCopy, i18n.T("t_term_parity_snippets_paste"), false, func() {
							m.sendTextToLocalTerminalGuarded(sess, renderedSig.Peek(), false)
							m.bumpModal()
						})
						uikit.RenderPrimaryAction(p, "loc-snp-run", uikit.IconPlay, i18n.T("t_term_parity_snippets_send"), func() {
							m.sendTextToLocalTerminalGuarded(sess, renderedSig.Peek(), lp.SnippetAutoEnter)
							m.bumpModal()
						})
					})
				})
			})
		})
	})
}

func (m *Module) renderLocalDangerConfirmModal(p uikit.Palette) {
	c := ui.Current()
	lp := m.ensureLocalParity()
	dm := &lp.DangerConfirm
	ui.Show(func() bool {
		m.modalRev.Track()
		return dm.Open
	}, func() {
		winW := c.Size().Peek().Width
		modalW := float32(470)
		if winW > 0 && winW-40 < modalW {
			modalW = max(float32(320), winW-40)
		}
		ui.Overlay(func() {
			mask := uikit.NewDialogMaskLock("loc-danger", uikit.DialogMaskLockOptions{
				Strict: true,
			})
			back := ui.Box().Key("loc-danger-back").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.Backdrop), s.ZIndex(46), uikit.BackdropMotion)
			mask.BindBackdrop(back)
			mask.RenderHint(p, 46)

			ui.Column().Key("loc-danger-wrap").Style(s.Position(s.Absolute), s.Left(0), s.Top(uikit.OverlaySafeTop(c)), s.Right(0), s.Bottom(uikit.DialogMaskHintReserve), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(47), uikit.ModalMotion).PassThrough(true).Children(func() {
				panel := ui.Column().Key("loc-danger-panel").Selectable().Style(s.Width(modalW), s.Overflow(s.Clip)).Modal().Role(ui.RoleDialog).Label(i18n.T("t_term_parity_danger_title"))
				mask.BindPanel(panel)
				uikit.StyleFloatingPanel(panel, p, 13, false)
				panel.Children(func() {
					ui.Row().Unselectable().Style(s.Padding(12, 16), s.Gap(8), s.Align(s.Center), s.Background(p.DangerSoft), s.BorderColor(p.Danger.Alpha(0.35)), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Icon(uikit.IconShield).Style(uikit.SizeAttr(16, 16), s.TextColor(p.Danger), s.NoShrink(true))
						ui.Text(i18n.T("t_term_parity_danger_title")).Style(s.FontSize(p.FS(14)), s.FontWeight(s.Weight(p.FW(700))), s.TextColor(p.Danger), s.Grow(1), s.SingleLine(true))
						uikit.RenderIconButton(p, "loc-dng-close", uikit.IconClose, i18n.T("t_ssh_action_close"), false, func() {
							dm.Open = false
							m.bumpModal()
						})
					})
					ui.Column().Style(s.Padding(14, 16), s.Gap(10)).Children(func() {
						ui.Text(func() string {
							m.modalRev.Track()
							return i18n.Tf("t_term_parity_danger_desc", i18n.Args{"rule": firstNonEmpty(dm.Pattern, dm.RuleID)})
						}).Style(s.FontSize(p.FS(12)), s.TextColor(p.TextSecondary))
						ui.Box().Selectable().Style(s.Width(s.Fill), s.Padding(9, 10), s.Radius(8), s.Background(p.CodeBg), s.BorderWidth(1), s.BorderColor(p.Danger.Alpha(0.4))).Direction(ui.LeftToRight).Children(func() {
							ui.Text(func() string {
								m.modalRev.Track()
								return dm.Command
							}).Style(s.FontSize(p.FS(11.5)), s.Font(p.Mono()), s.TextColor(p.Danger)).Direction(ui.LeftToRight)
						})
					})

					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(p.Divider))

					ui.Row().Unselectable().Style(s.Padding(10, 16), s.Gap(8), s.Align(s.Center), s.Background(p.Card)).Children(func() {
						ui.Spacer()
						uikit.RenderPillButton(p, "loc-dng-cancel", nil, i18n.T("t_common_cancel"), false, func() {
							dm.Open = false
							m.bumpModal()
						})
						uikit.RenderDangerAction(p, "loc-dng-confirm", uikit.IconPlay, i18n.T("t_term_parity_danger_confirm"), func() {
							sessID, paneID, strict := dm.SessionID, dm.PaneID, dm.StrictTarget
							cmd, autoEnter := dm.Command, dm.AutoEnter
							dm.Open = false
							m.bumpModal()
							if dm.HistorySeq != 0 {
								m.submitHistoryCommand(dm.HistorySeq, cmd, autoEnter)
								return
							}
							sess, _ := m.findSessionByIDAny(sessID)
							if sess == nil {
								if strict {
									return
								}
								sess = m.activeTerminalSession()
							}
							if sess == nil {
								return
							}
							var pane *terminalPane
							if paneID != "" {
								pane = sess.Panes[paneID]
							}
							if pane == nil {
								if strict {
									return
								}
								pane = sess.activePane()
							}
							m.sendTextToLocalPaneDirect(sess, pane, cmd, autoEnter)
						})
					})
				})
			})
		})
	})
}
