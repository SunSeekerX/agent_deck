package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
)

func TestTerminalSessionRestoreAndUndoPreserveWindowHistory(t *testing.T) {
	stateRoot := t.TempDir()
	cfg := appcfg.DefaultConfig()
	cfg.Terminal.SessionRestoreMode = "layout_and_content"

	testProfiles := []termkit.Profile{
		{
			ID:        "test-plain-pwsh",
			Name:      "PowerShell 7",
			Source:    "builtin",
			Kind:      "windows",
			Program:   "pwsh.exe",
			Args:      []string{"-NoLogo"},
			IsDefault: true,
			Elevate:   false,
		},
	}

	makeMod := func(autoRestore bool) (*Module, *stubHostContext) {
		h := newStubHost(false)
		h.dataDir = stateRoot
		h.cfgPath = filepath.Join(stateRoot, "config", "config.toml")
		h.cfg = cfg
		h.cfg.Terminal.DefaultProfileID = "test-plain-pwsh"
		if !autoRestore {
			h.cfg.Terminal.SessionRestoreMode = "off"
		}
		m := New()
		if err := m.Init(h); err != nil {
			t.Fatalf("Init: %v", err)
		}
		m.ws.Profiles = append([]termkit.Profile(nil), testProfiles...)
		m.RegisterOverlays(h.Overlays())
		t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
		return m, h
	}

	m1, h1 := makeMod(false)
	h1.cfg.Terminal.SessionRestoreMode = "layout_and_content"
	sess, err := m1.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:     "Window-A",
		ProfileID: "test-plain-pwsh",
		WorkDir:   `D:\code\ssx\agent_deck`,
		Env:       envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
	})
	if err != nil || sess == nil {
		t.Fatalf("OpenEmbeddedTerminal: %v", err)
	}
	ap := sess.activePane()
	ap.HistoryRing.RecordExplicitCommand("go test ./internal/drivers/terminal/kit", nil)
	ap.HistoryRing.RecordExplicitCommand("git status -sb", nil)
	// 敏感命令与前导空格不得落盘
	ap.HistoryRing.RecordExplicitCommand(" export SECRET=123", nil)
	ap.HistoryRing.RecordExplicitCommand("export OPENAI_API_KEY=sk-1234567890abcdef", nil)

	// 提权窗口不得落盘历史命令
	elevSess, err := m1.OpenEmbeddedTerminal(host.TerminalLaunchRequest{
		Title:     "Elevated-Win",
		ProfileID: "test-plain-pwsh",
		WorkDir:   `D:\code\ssx\agent_deck`,
		Env:       envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
	})
	if err != nil || elevSess == nil {
		t.Fatalf("OpenEmbeddedTerminal elevated: %v", err)
	}
	elevPane := elevSess.activePane()
	elevPane.Elevated = true
	elevPane.HistoryRing.RecordExplicitCommand("bcdedit /enum", nil)

	if err := m1.saveTerminalSessionStateSync(); err != nil {
		t.Fatalf("saveTerminalSessionStateSync: %v", err)
	}

	// 模拟进程重启后恢复（含懒占位与激活恢复；使用隔离测试 Profile 避免受宿主机 WT settings.json 污染）
	m2, h2 := makeMod(false)
	h2.cfg.Terminal.SessionRestoreMode = "layout_and_content"
	m2.restorePersistedTerminalSessions()
	if len(m2.ws.Sessions) != 2 {
		t.Fatalf("restored sessions = %d, want 2", len(m2.ws.Sessions))
	}
	var restoredNormal, restoredElev *terminalSession
	for _, s := range m2.ws.Sessions {
		switch s.displayTitle() {
		case "Window-A":
			restoredNormal = s
		case "Elevated-Win":
			restoredElev = s
		}
	}
	if restoredNormal == nil || restoredElev == nil {
		t.Fatalf("restored sessions missing expected titles: normal=%v elev=%v", restoredNormal != nil, restoredElev != nil)
	}
	restoredPane := restoredNormal.activePane()
	if restoredPane == nil || restoredPane.HistoryRing == nil {
		t.Fatalf("restored pane missing HistoryRing")
	}
	got := restoredPane.HistoryRing.ExportSafeCommands(termkit.MaxWindowCommandHistory)
	want := []string{"go test ./internal/drivers/terminal/kit", "git status -sb"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restored window history = %#v, want %#v", got, want)
	}
	if elevHist := restoredElev.activePane().HistoryRing.ExportSafeCommands(termkit.MaxWindowCommandHistory); len(elevHist) != 0 {
		t.Fatalf("elevated window history must stay empty, got %#v", elevHist)
	}

	// 验证撤销关闭栈（Ctrl+Shift+T）同样保留本窗口历史
	m2.CloseTerminalSession(restoredNormal.ID)
	if !m2.RestoreLastClosedTerminal() {
		t.Fatalf("expected RestoreLastClosedTerminal to succeed")
	}
	var undoSess *terminalSession
	for _, s := range m2.ws.Sessions {
		if s.displayTitle() == "Window-A" {
			undoSess = s
			break
		}
	}
	if undoSess == nil {
		t.Fatalf("undo-restored Window-A session not found")
	}
	undoPane := undoSess.activePane()
	gotUndo := undoPane.HistoryRing.ExportSafeCommands(termkit.MaxWindowCommandHistory)
	if !reflect.DeepEqual(gotUndo, want) {
		t.Fatalf("undo-closed window history = %#v, want %#v", gotUndo, want)
	}

	// 验证打开历史弹窗后，本窗口历史状态绑定正确
	m2.OpenCommandHistoryModal(undoSess, undoPane)
	if !m2.ws.CommandHistory.Open || m2.ws.CommandHistory.PaneID != undoPane.ID {
		t.Fatalf("command history modal state mismatch: %+v", m2.ws.CommandHistory)
	}
	m2.CloseCommandHistoryModal()
	if m2.ws.CommandHistory.Open {
		t.Fatalf("expected command history modal closed")
	}
}

type recordingTermConn struct {
	mu      sync.Mutex
	writes  [][]byte
	closed  chan struct{}
	closeOp sync.Once
}

func newRecordingTermConn() *recordingTermConn {
	return &recordingTermConn{closed: make(chan struct{})}
}

func (c *recordingTermConn) Read(p []byte) (int, error) {
	<-c.closed
	return 0, io.EOF
}

func (c *recordingTermConn) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	c.mu.Lock()
	c.writes = append(c.writes, cp)
	c.mu.Unlock()
	return len(p), nil
}

func (c *recordingTermConn) Close() error {
	c.closeOp.Do(func() { close(c.closed) })
	return nil
}

func (c *recordingTermConn) WaitString(wantSubstr string, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for {
		s := c.String()
		if wantSubstr == "" || strings.Contains(s, wantSubstr) {
			return s
		}
		if time.Now().After(deadline) {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (c *recordingTermConn) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	for _, w := range c.writes {
		b.Write(w)
	}
	return b.String()
}

func (c *recordingTermConn) Reset() {
	c.mu.Lock()
	c.writes = nil
	c.mu.Unlock()
}

func TestTerminalHistorySafetyGuardsConcurrencyAndRestoreMode(t *testing.T) {
	stateRoot := t.TempDir()
	projDir := t.TempDir()
	h := newStubHost(false)
	h.dataDir = stateRoot
	h.cfgPath = filepath.Join(stateRoot, "config", "config.toml")
	h.cfg = appcfg.DefaultConfig()
	h.cfg.Terminal.SessionRestoreMode = "layout_and_content"
	h.cfg.Terminal.DefaultProfileID = "test-plain-pwsh"

	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	m.ws.Profiles = []termkit.Profile{
		{ID: "test-plain-pwsh", Name: "PowerShell 7", Source: "builtin", Kind: "windows", Program: "pwsh.exe", IsDefault: true},
	}
	m.RegisterOverlays(h.Overlays())
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })

	sess1, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "Win-1", ProfileID: "test-plain-pwsh", WorkDir: projDir})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal 1: %v", err)
	}
	sess2, err := m.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "Win-2", ProfileID: "test-plain-pwsh", WorkDir: projDir})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal 2: %v", err)
	}
	p1 := sess1.activePane()
	p2 := sess2.activePane()

	// 1. 8 协程并发首次记录命令（验证 -race 零竞态且 8/8 全部保留）
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			m.recordTerminalCommandToStore(p1, termkit.CommandMark{Command: fmt.Sprintf("parallel-cmd-%d", idx)})
		}(i)
	}
	wg.Wait()
	if got := m.ensureCommandHistoryStore().DirEntries(p1.currentDir()); len(got) != 8 {
		t.Fatalf("concurrent store entries = %d, want 8 (dir=%q)", len(got), p1.currentDir())
	}

	// 2. 原目标窗格消失后绝不串发到另一活跃窗格（P1-2，真实记录连接字节校验）
	recConn := newRecordingTermConn()
	p2Term, err := terminal.New(terminal.Options{Conn: recConn, NoExitMessage: true})
	if err != nil {
		t.Fatalf("terminal.New recording conn: %v", err)
	}
	p2.Term = p2Term
	callbacks := make(chan func(), 64)
	h.updateUI = func(f func()) { callbacks <- f }
	flushHistory := func() {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for m.ws.CommandHistory.Sending {
			select {
			case f := <-callbacks:
				f()
			case <-timeout:
				t.Fatal("history completion timeout")
			}
		}
		if m.ws.CommandHistory.Open {
			t.Fatal("history input did not complete")
		}
	}
	p2.Running = true
	p2.Exited = false
	m.OpenCommandHistoryModal(sess1, p1)
	m.CloseTerminalSession(sess1.ID)
	m.applyCommandHistorySelection("echo should_not_cross_pane", true)
	time.Sleep(30 * time.Millisecond)
	if m.ws.PasteConfirm.Open || m.ws.LocalParity.DangerConfirm.Open {
		t.Fatalf("selection for closed pane should abort cleanly without opening prompts")
	}
	if got := recConn.String(); got != "" {
		t.Fatalf("closed pane selection leaked bytes to other pane: %q", got)
	}

	// 2b. 单行 Enter 仅回填绝不附带回车
	recConn.Reset()
	p2Term.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a"))
	m.OpenCommandHistoryModal(sess2, p2)
	m.applyCommandHistorySelection("git status -sb", false)
	flushHistory()
	if got := recConn.WaitString("git status -sb", 500*time.Millisecond); got != "git status -sb" {
		t.Fatalf("single-line Enter sent %q, want exact backfill without CR", got)
	}

	// 3. 普通 Enter 回填多行命令在未开启 Bracketed Paste 时必须触发 PasteConfirm 且写入 0 字节（P1-1）
	recConn.Reset()
	p2Term.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a"))
	m.OpenCommandHistoryModal(sess2, p2)
	p2.bracketedMode.Store(false)
	p2.kittyPasteMode.Store(false)
	m.applyCommandHistorySelection("echo first\necho second", false)
	time.Sleep(30 * time.Millisecond)
	if !m.ws.PasteConfirm.Open || m.ws.PasteConfirm.PaneID != p2.ID {
		t.Fatalf("multiline Enter without bracketed paste must open PasteConfirm modal, got %+v", m.ws.PasteConfirm)
	}
	if got := recConn.String(); got != "" {
		t.Fatalf("multiline Enter without bracketed paste must write 0 bytes before confirm, got %q", got)
	}
	m.closePasteConfirmModal()

	// 3b. Kitty 5522 模式下 Shift+Enter 必须走单次同步 Send(cmd+\r) 杜绝回车抢跑（附2）
	recConn.Reset()
	p2.kittyPasteMode.Store(true)
	p2Term.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a"))
	m.OpenCommandHistoryModal(sess2, p2)
	m.applyCommandHistorySelection("echo kitty_ordered", true)
	flushHistory()
	if got := recConn.WaitString("echo kitty_ordered\r", 500*time.Millisecond); got != "echo kitty_ordered\r" {
		t.Fatalf("Kitty 5522 Shift+Enter sent %q, want ordered %q", got, "echo kitty_ordered\r")
	}
	p2.kittyPasteMode.Store(false)

	// 4. 高危命令 Shift+Enter 必须走 DangerConfirm 且在确认前写入 0 字节（附1）
	recConn.Reset()
	lp := m.ensureLocalParity()
	lp.DangerGuardEnabled = true
	p2Term.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a"))
	m.OpenCommandHistoryModal(sess2, p2)
	m.applyCommandHistorySelection("rm -rf /tmp/demo_target", true)
	time.Sleep(30 * time.Millisecond)
	if !lp.DangerConfirm.Open || lp.DangerConfirm.PaneID != p2.ID || !lp.DangerConfirm.StrictTarget {
		t.Fatalf("dangerous Shift+Enter must open strict DangerConfirm, got %+v", lp.DangerConfirm)
	}
	if got := recConn.String(); got != "" {
		t.Fatalf("dangerous Shift+Enter must write 0 bytes before confirm, got %q", got)
	}
	lp.DangerConfirm.Open = false

	// 5. extractPersistedPaneBuffer 必须剥离 buf_*.vt 中的 OSC 633;E 敏感文本（P1-8）
	p2.OutputPreview = m.newOutputPreview()
	p2.OutputPreview.Write([]byte("prompt> \x1b]633;E;export API_KEY='top_secret_vt'\x07output_line\r\n"))
	vtBytes := extractPersistedPaneBuffer(p2, false)
	if strings.Contains(string(vtBytes), "top_secret_vt") || strings.Contains(string(vtBytes), "633;E;") {
		t.Fatalf("extractPersistedPaneBuffer leaked OSC 633;E into VT buffer: %q", string(vtBytes))
	}

	// 6. 「仅恢复布局（layout）」模式不得落盘 RecentCommands 或目录历史文件（P2-16）
	layoutRoot := t.TempDir()
	hLayout := newStubHost(false)
	hLayout.dataDir = layoutRoot
	hLayout.cfgPath = filepath.Join(layoutRoot, "config", "config.toml")
	hLayout.cfg = appcfg.DefaultConfig()
	hLayout.cfg.Terminal.SessionRestoreMode = "layout"
	hLayout.cfg.Terminal.DefaultProfileID = "test-plain-pwsh"
	mLayout := New()
	if err := mLayout.Init(hLayout); err != nil {
		t.Fatalf("mLayout.Init: %v", err)
	}
	mLayout.ws.Profiles = []termkit.Profile{
		{ID: "test-plain-pwsh", Name: "PowerShell 7", Source: "builtin", Kind: "windows", Program: "pwsh.exe", IsDefault: true},
	}
	t.Cleanup(func() { _ = mLayout.Shutdown(context.Background()) })
	sL, err := mLayout.OpenEmbeddedTerminal(host.TerminalLaunchRequest{Title: "LayoutOnly", ProfileID: "test-plain-pwsh", WorkDir: `D:\code\layout`})
	if err != nil {
		t.Fatalf("OpenEmbeddedTerminal layout: %v", err)
	}
	sL.activePane().HistoryRing.RecordExplicitCommand("echo layout_only_cmd", nil)
	mLayout.recordTerminalCommandToStore(sL.activePane(), termkit.CommandMark{Command: "echo layout_only_cmd"})
	if err := mLayout.saveTerminalSessionStateSync(); err != nil {
		t.Fatalf("saveTerminalSessionStateSync layout: %v", err)
	}
	loaded, err := mLayout.terminalSessionStateStore().LoadLayout()
	if err != nil || len(loaded.Sessions) != 1 {
		t.Fatalf("LoadLayout layout-only: len=%d err=%v", len(loaded.Sessions), err)
	}
	if len(loaded.Sessions[0].Panes[0].RecentCommands) != 0 {
		t.Fatalf("layout-only mode must persist 0 RecentCommands, got %#v", loaded.Sessions[0].Panes[0].RecentCommands)
	}
	if _, statErr := os.Stat(filepath.Join(layoutRoot, "state", "terminal_command_history.json")); !os.IsNotExist(statErr) {
		t.Fatalf("layout-only mode must not create terminal_command_history.json (err=%v)", statErr)
	}
}

func TestHistoryOnlyAtOriginalEmptyPrompt(t *testing.T) {
	m, h := newIsolatedTerminalModule(t, false)
	defer m.Shutdown(context.Background())
	updates := make(chan func(), 10)
	h.updateUI = func(fn func()) { updates <- fn }
	a, b := newRecordingTermConn(), newRecordingTermConn()
	next := newRecordingTermConn()
	conn := termkit.NewReconnectableConn(termkit.ReconnectableOptions{InitialConn: a, Spawn: func(_, _ int) (io.ReadWriteCloser, func() int, error) { return next, nil, nil }})
	other := termkit.NewReconnectableConn(termkit.ReconnectableOptions{InitialConn: b})
	defer other.Close()
	tm, err := terminal.New(terminal.Options{Conn: &broadcastInputConn{inner: conn, targets: func() []*termkit.ReconnectableConn { return []*termkit.ReconnectableConn{other} }}, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	p := &terminalPane{ID: "p", Term: tm, Running: true, Conn: conn}
	s := &terminalSession{ID: "s", ActivePaneID: p.ID, Root: termkit.NewLeaf(p.ID), Panes: map[string]*terminalPane{p.ID: p}}
	m.ws.Sessions = []*terminalSession{s}
	m.ws.ActiveSessionID = s.ID
	prompt := func() { tm.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a")) }
	blocked := func() {
		t.Helper()
		if !m.ws.CommandHistory.Open || m.ws.CommandHistory.Sending || a.String() != "" || b.String() != "" || next.String() != "" {
			t.Fatal("unsafe selection was submitted or could not be copied")
		}
	}
	m.OpenCommandHistoryModal(s, p)
	m.applyCommandHistorySelection("echo noPrompt", true)
	blocked()
	prompt()
	m.OpenCommandHistoryModal(s, p)
	tm.Feed([]byte("echo already typing"))
	m.applyCommandHistorySelection("echo unsafe", true)
	blocked()
	prompt()
	m.OpenCommandHistoryModal(s, p)
	m.applyCommandHistorySelection("echo before\x03after", false)
	blocked()
	s.Panes[p.ID] = &terminalPane{ID: p.ID, Term: tm, Running: true}
	m.applyCommandHistorySelection("echo replacement", true)
	blocked()
	s.Panes[p.ID] = p
	for _, mode := range []string{"2004", "5522"} {
		prompt()
		modes := []byte("\x1b[?" + mode + "l\x1b[?" + mode + "s\x1b[?" + mode + "h\x1b[?" + mode + "r")
		p.trackBracketedPaste(modes)
		tm.Feed(modes)
		m.OpenCommandHistoryModal(s, p)
		m.applyCommandHistorySelection("echo first\necho second", false)
		if !m.ws.PasteConfirm.Open {
			t.Fatalf("missing confirmation for restored mode %s", mode)
		}
		blocked()
		prompt()
		m.confirmPasteModal(true)
		blocked()
	}
	prompt()
	tm.Feed([]byte("\x1b[?2004h"))
	m.OpenCommandHistoryModal(s, p)
	m.applyCommandHistorySelection("echo first\necho second", false)
	select {
	case f := <-updates:
		f()
	case <-time.After(2 * time.Second):
		t.Fatal("unicast timeout")
	}
	if a.String() != "\x1b[200~echo first\recho second\x1b[201~" || b.String() != "" {
		t.Fatalf("source=%q sibling=%q", a.String(), b.String())
	}
	a.Reset()
	m.OpenCommandHistoryModal(s, p)
	m.applyCommandHistorySelection("echo twice", true)
	blocked()
	prompt()
	m.OpenCommandHistoryModal(s, p)
	if err := conn.Restart(); err != nil {
		t.Fatal(err)
	}
	m.applyCommandHistorySelection("echo restarted", true)
	blocked()
}

func TestHistorySaveFailureAndRecovery(t *testing.T) {
	m, h := newIsolatedTerminalModule(t, false)
	defer m.Shutdown(context.Background())
	h.cfg.Terminal.SessionRestoreMode = "layout_and_content"
	m.refreshHistoryPolicy()
	store := m.ensureCommandHistoryStore()
	store.Record("D:\\test", "pwsh", termkit.CommandMark{Command: "echo real"}, false)
	if err := os.MkdirAll(store.Path(), 0700); err != nil {
		t.Fatal(err)
	}
	blocker := m.BeforeQuit(false)
	if blocker == nil || blocker.RetrySave == nil {
		t.Fatal("save failure ignored")
	}
	if err := os.Remove(store.Path()); err != nil {
		t.Fatal(err)
	}
	if err := blocker.RetrySave(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(store.Path()); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryPreviewDoesNotRetainTruncatedOSC(t *testing.T) {
	for _, term := range []string{"\a", "\x1b\\"} {
		p := &terminalPane{OutputPreview: &terminalOutputPreview{}}
		p.OutputPreview.Write([]byte(strings.Repeat("k", termkit.DefaultMaxPaneBufferBytes+1)))
		for _, part := range []string{"\x1b]63", "3;E;echo " + strings.Repeat("a", 4050), " TOKEN=EXAMPLE_VALUE", term[:1], term[1:] + "\x1b]133;C\a\r\n" + strings.Repeat("Z", 140)} {
			p.OutputPreview.Write([]byte(part))
		}
		raw := string(extractPersistedPaneBuffer(p, true))
		if strings.Contains(raw, "EXAMPLE_VALUE") || !strings.HasSuffix(raw, strings.Repeat("Z", 140)) {
			t.Fatalf("invalid preview length=%d", len(raw))
		}
	}
}

func TestHistorySessionSaveOverlap(t *testing.T) {
	m, h := newIsolatedTerminalModule(t, false)
	defer m.Shutdown(context.Background())
	h.cfg.Terminal.SessionRestoreMode = "layout_and_content"
	for i := 0; i < 16; i++ {
		p := &terminalPane{ID: fmt.Sprintf("pane%d", i), Running: true, HistoryRing: termkit.NewCommandHistoryRing(200)}
		p.LazyPending = true
		p.LazyFeed = []byte(strings.Repeat("a", 512*1024))
		p.LazyHistory = []string{fmt.Sprintf("echo was_%d", i)}
		s := &terminalSession{ID: fmt.Sprintf("session%d", i), ActivePaneID: p.ID, Root: termkit.NewLeaf(p.ID), Panes: map[string]*terminalPane{p.ID: p}}
		m.ws.Sessions = append(m.ws.Sessions, s)
	}
	m.saveTerminalSessionStateAsync()
	m.ws.Sessions = m.ws.Sessions[:1]
	p := m.ws.Sessions[0].activePane()
	p.LazyFeed = nil
	p.LazyHistory = []string{"echo newer"}
	if err := m.saveTerminalSessionStateSync(); err != nil {
		t.Fatal(err)
	}
	l, err := m.terminalSessionStateStore().LoadLayout()
	if err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(15 * time.Second); m.sessionPersisting.Load() && time.Now().Before(until); {
		time.Sleep(10 * time.Millisecond)
	}
	l, err = m.terminalSessionStateStore().LoadLayout()
	if err != nil {
		t.Fatal(err)
	}
	if m.sessionPersisting.Load() || len(l.Sessions) != 1 || !reflect.DeepEqual(l.Sessions[0].Panes[0].RecentCommands, []string{"echo newer"}) {
		t.Fatal("periodic save replaced newer layout")
	}
}
