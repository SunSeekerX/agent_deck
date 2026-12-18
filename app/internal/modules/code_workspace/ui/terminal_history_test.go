package ui

import (
	"context"
	"encoding/json"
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
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
	codews "agent_deck/internal/modules/code_workspace"
	"github.com/egoist/mygo/ui"
)

func TestWorkspaceTerminalRestorePreservesWindowHistoryAndRespectsElevated(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.DefaultProfileID = "test-plain-pwsh"
	})
	m.term.Profiles = []termkit.Profile{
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
	folder := codews.WorkspaceFolder{ID: "f-1", Name: "agent_deck", Path: t.TempDir()}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	m.codeWS.Data.ActiveFolderID = folder.ID

	sess := m.launchWorkspaceTerminalCustom(&folder, folder.Path, "shell", "", "DevWin", "win", false, "bottom")
	if sess == nil {
		t.Fatalf("launchWorkspaceTerminalCustom returned nil")
	}
	ap := sess.activePane()
	ap.CommandHistory.RecordExplicitCommand("go test ./internal/modules/code_workspace/...", nil)
	ap.CommandHistory.RecordExplicitCommand("git diff --stat", nil)
	ap.CommandHistory.RecordExplicitCommand("export TOKEN=ghp_1234567890abcdefghij", nil)

	// 提权终端不得持久化命令历史
	elevSess := m.launchWorkspaceTerminalCustom(&folder, folder.Path, "shell", "", "AdminWin", "win", false, "bottom")
	if elevSess == nil {
		t.Fatalf("second launchWorkspaceTerminalCustom returned nil")
	}
	elevPane := elevSess.activePane()
	elevPane.Elevated = true
	elevPane.CommandHistory.RecordExplicitCommand("bcdedit /enum", nil)

	saved, activeMap := m.captureSavedWorkspaceTerminalsWithActive()
	if len(saved) != 2 {
		t.Fatalf("saved terms = %d, want 2", len(saved))
	}

	wantCmds := []string{"go test ./internal/modules/code_workspace/...", "git diff --stat"}
	foundNormal := false
	foundElev := false
	for _, rec := range saved {
		switch rec.Title {
		case "DevWin":
			foundNormal = true
			if !reflect.DeepEqual(rec.RecentCommands, wantCmds) {
				t.Fatalf("normal saved RecentCommands = %#v, want %#v", rec.RecentCommands, wantCmds)
			}
		case "AdminWin":
			foundElev = true
			if len(rec.RecentCommands) != 0 {
				t.Fatalf("elevated saved RecentCommands must be empty, got %#v", rec.RecentCommands)
			}
		}
	}
	if !foundNormal || !foundElev {
		t.Fatalf("missing expected saved records: normal=%v elev=%v", foundNormal, foundElev)
	}

	// 模拟重启恢复（含前台即启 + 后台懒启动 -> materializeLazyPane）
	m.term.Sessions = nil
	m.codeWS.Data.SavedTerminals = saved
	m.codeWS.Data.WorkspaceActiveTerms = activeMap
	m.restoreSavedWorkspaceTerminals()

	var restoredDev *embeddedTermSession
	for _, s := range m.term.Sessions {
		if s != nil && s.displayTitle() == "DevWin" {
			restoredDev = s
			break
		}
	}
	if restoredDev == nil {
		t.Fatalf("restored DevWin session not found")
	}
	rp := restoredDev.activePane()
	if rp == nil || rp.CommandHistory == nil {
		t.Fatalf("restored DevWin missing CommandHistory")
	}
	gotBeforeMat := rp.CommandHistory.ExportSafeCommands(termkit.MaxWindowCommandHistory)
	if !reflect.DeepEqual(gotBeforeMat, wantCmds) {
		t.Fatalf("restored history before materialize = %#v, want %#v", gotBeforeMat, wantCmds)
	}
	if rp.LazyPending {
		if !m.materializeLazyPane(restoredDev, rp) {
			t.Fatalf("materializeLazyPane failed")
		}
		rp = restoredDev.activePane()
		gotAfterMat := rp.CommandHistory.ExportSafeCommands(termkit.MaxWindowCommandHistory)
		if !reflect.DeepEqual(gotAfterMat, wantCmds) {
			t.Fatalf("restored history after materialize = %#v, want %#v", gotAfterMat, wantCmds)
		}
	}

	// 打开历史弹窗验证绑定
	m.OpenEmbeddedCommandHistoryModal(restoredDev, rp)
	if !m.term.CommandHistoryModal.Open || m.term.CommandHistoryModal.PaneID != rp.ID {
		t.Fatalf("embedded history modal mismatch: %+v", m.term.CommandHistoryModal)
	}
	m.CloseEmbeddedCommandHistoryModal()
	if m.term.CommandHistoryModal.Open {
		t.Fatalf("expected embedded history modal closed")
	}
}

type wsRecordingTermConn struct {
	mu      sync.Mutex
	writes  [][]byte
	closed  chan struct{}
	closeOp sync.Once
}

func newWSRecordingTermConn() *wsRecordingTermConn {
	return &wsRecordingTermConn{closed: make(chan struct{})}
}

func (c *wsRecordingTermConn) Read(p []byte) (int, error) {
	<-c.closed
	return 0, io.EOF
}

func (c *wsRecordingTermConn) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	c.mu.Lock()
	c.writes = append(c.writes, cp)
	c.mu.Unlock()
	return len(p), nil
}

func (c *wsRecordingTermConn) Close() error {
	c.closeOp.Do(func() { close(c.closed) })
	return nil
}

func (c *wsRecordingTermConn) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	for _, w := range c.writes {
		b.Write(w)
	}
	return b.String()
}

func (c *wsRecordingTermConn) WaitString(want string, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for {
		s := c.String()
		if want == "" || strings.Contains(s, want) {
			return s
		}
		if time.Now().After(deadline) {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (c *wsRecordingTermConn) Reset() {
	c.mu.Lock()
	c.writes = nil
	c.mu.Unlock()
}

func TestWorkspaceHistoryManualStartSplitProfileUnboundAndRaceGuards(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.SessionRestoreMode = "layout_and_content"
		c.Terminal.DefaultProfileID = "test-pwsh"
	})
	m.term.Profiles = []termkit.Profile{
		{ID: "test-pwsh", Name: "PowerShell 7", Source: "builtin", Kind: "windows", Program: "pwsh.exe", IsDefault: true, Elevate: false},
		{ID: "test-cmd", Name: "Command Prompt", Source: "builtin", Kind: "windows", Program: "cmd.exe", IsDefault: false, Elevate: false},
	}
	folder := codews.WorkspaceFolder{ID: "f-guard", Name: "agent_deck", Path: t.TempDir()}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{folder}
	m.codeWS.Data.ActiveFolderID = folder.ID

	// 1. ManualStartOnly 懒启动窗格仅打开历史面板绝不得自动物化启动（P1-3）
	manualRec := codews.PersistedWorkspaceTerm{
		WorkspaceID:     m.activeWorkspaceScopeKey(),
		FolderID:        folder.ID,
		FolderPath:      folder.Path,
		WorkDir:         folder.Path,
		Title:           "ManualServer",
		AgentID:         "shell",
		Target:          "win",
		ProfileID:       "test-cmd",
		Program:         "cmd.exe",
		Command:         "npm run dev",
		ManualStartOnly: true,
		RecentCommands:  []string{"dir /b"},
	}
	manualSess := m.createLazyWorkspaceSession(&folder, folder.Path, manualRec, "bottom")
	if manualSess == nil || !manualSess.ManualStartOnly {
		t.Fatalf("expected ManualStartOnly lazy session")
	}
	manualPane := manualSess.activePane()
	if manualPane.Profile.ID != "test-cmd" {
		t.Fatalf("expected restored lazy pane to keep exact CMD profile, got %q", manualPane.Profile.ID)
	}
	m.OpenEmbeddedCommandHistoryModal(manualSess, manualPane)
	if !manualSess.ManualStartOnly || !manualPane.LazyPending || manualPane.Running {
		t.Fatalf("opening history modal must NOT start ManualStartOnly pane: manual=%v lazy=%v running=%v",
			manualSess.ManualStartOnly, manualPane.LazyPending, manualPane.Running)
	}
	// 在 ManualStartOnly 窗格上尝试回填/执行同样不得擅自启动
	m.applyEmbeddedCommandHistorySelection("dir /b", false)
	if !m.term.CommandHistoryModal.Open {
		t.Fatal("blocked selection should leave copy available")
	}
	m.CloseEmbeddedCommandHistoryModal()
	if !manualSess.ManualStartOnly || !manualPane.LazyPending || manualPane.Running {
		t.Fatalf("selecting history on ManualStartOnly pane must NOT auto-start it")
	}

	// 2. 多分屏（CMD + PowerShell 双 Profile）保存并恢复全部分屏各自历史与 Profile（P2-14, P2-15）
	m.term.Sessions = nil
	splitSess := m.launchWorkspaceTerminalCustom(&folder, folder.Path, "shell", "", "SplitTerm", "profile:test-cmd", false, "bottom")
	if splitSess == nil {
		t.Fatalf("launchWorkspaceTerminalCustom split failed")
	}
	pLeft := splitSess.activePane()
	pLeft.CommandHistory.RecordExplicitCommand("dir /b", nil)

	pRight, err := m.createTerminalPaneWithSeed(splitSess.ID, m.term.Profiles[0], folder.Path, "", pLeft.Env, "PSRight", termkit.LaunchOptions{}, nil, "", []string{"go test ./..."})
	if err != nil {
		t.Fatalf("create second split pane: %v", err)
	}
	splitSess.Panes[pRight.ID] = pRight
	splitSess.Root = &termkit.SplitNode{Axis: termkit.SplitVertical, Ratio: 0.5, First: termkit.NewLeaf(pLeft.ID), Second: termkit.NewLeaf(pRight.ID)}
	splitSess.ActivePaneID = pRight.ID

	saved, activeMap := m.captureSavedWorkspaceTerminalsWithActive()
	if len(saved) != 1 || len(saved[0].Panes) != 2 {
		t.Fatalf("expected 1 saved session with 2 split panes, got sessions=%d panes=%d", len(saved), func() int {
			if len(saved) > 0 {
				return len(saved[0].Panes)
			}
			return 0
		}())
	}

	m.term.Sessions = nil
	m.codeWS.Data.SavedTerminals = saved
	m.codeWS.Data.WorkspaceActiveTerms = activeMap
	m.restoreSavedWorkspaceTerminals()
	if len(m.term.Sessions) != 1 || len(m.term.Sessions[0].Panes) != 2 {
		t.Fatalf("expected restored 2-pane split session, got sessions=%d panes=%d", len(m.term.Sessions), func() int {
			if len(m.term.Sessions) > 0 {
				return len(m.term.Sessions[0].Panes)
			}
			return 0
		}())
	}
	seenProfs := map[string][]string{}
	for _, rp := range m.term.Sessions[0].Panes {
		seenProfs[rp.Profile.ID] = rp.CommandHistory.ExportSafeCommands(10)
	}
	if !reflect.DeepEqual(seenProfs["test-cmd"], []string{"dir /b"}) || !reflect.DeepEqual(seenProfs["test-pwsh"], []string{"go test ./..."}) {
		t.Fatalf("restored split pane profiles/histories mismatch: %#v", seenProfs)
	}

	// 3. 8 协程并发首次记录命令（-race 零竞态 + 8/8 全部保留，P1-10）
	targetPane := m.term.Sessions[0].activePane()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			m.recordEmbeddedCommandToStore(targetPane, termkit.CommandMark{Command: fmt.Sprintf("ws-par-%d", idx)})
		}(i)
	}
	wg.Wait()
	if got := m.ensureEmbeddedCommandHistoryStore().DirEntries(targetPane.currentDir()); len(got) != 8 {
		t.Fatalf("concurrent embedded history entries = %d, want 8", len(got))
	}

	// 4. KeyActionUnbound 显式解绑 Ctrl+Shift+H 后不得触发历史面板（P2-22）
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.Keybindings = []appcfg.TerminalKeybinding{
			{Keys: "ctrl+shift+h", Action: termkit.KeyActionUnbound},
		}
	})
	if m.handleTerminalPaneKey(m.term.Sessions[0].ID, targetPane.ID, ui.Ctrl|ui.Shift, ui.KeyH) {
		t.Fatalf("unbound Ctrl+Shift+H must pass through (return false)")
	}
	if m.term.CommandHistoryModal.Open {
		t.Fatalf("unbound Ctrl+Shift+H must not open command history modal")
	}

	// 5. 真实记录连接校验：单行回填、多行 PasteConfirm、Kitty 5522 有序执行、高危 Confirm 与原窗格关闭防串发（P1-1, P1-2, 附1, 附2）
	recConn := newWSRecordingTermConn()
	recTerm, err := terminal.New(terminal.Options{Conn: recConn, NoExitMessage: true})
	if err != nil {
		t.Fatalf("terminal.New workspace recording conn: %v", err)
	}
	targetPane.LazyPending = false
	targetPane.Running = true
	targetPane.Exited = false
	targetPane.Term = recTerm
	callbacks := make(chan func(), 64)
	h.updateHook = func(f func()) { callbacks <- f }
	flushHistory := func() {
		t.Helper()
		timeout := time.After(3 * time.Second)
		for m.term.CommandHistoryModal.Sending {
			select {
			case f := <-callbacks:
				f()
			case <-timeout:
				t.Fatal("history completion timeout")
			}
		}
		if m.term.CommandHistoryModal.Open {
			t.Fatal("history input did not complete")
		}
	}
	targetPane.bracketedPaste.Store(false)
	targetPane.kittyPasteMode.Store(false)

	// 5a. 单行 Enter 仅回填无回车
	recTerm.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a"))
	m.OpenEmbeddedCommandHistoryModal(m.term.Sessions[0], targetPane)
	m.applyEmbeddedCommandHistorySelection("go test ./...", false)
	flushHistory()
	if got := recConn.WaitString("go test ./...", 500*time.Millisecond); got != "go test ./..." {
		t.Fatalf("embedded single-line Enter sent %q, want exact backfill without CR", got)
	}

	// 5b. 多行 Enter 无 Bracketed Paste 必须打开 PasteConfirm 且写入 0 字节
	recConn.Reset()
	recTerm.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a"))
	m.OpenEmbeddedCommandHistoryModal(m.term.Sessions[0], targetPane)
	m.applyEmbeddedCommandHistorySelection("echo one\necho two", false)
	time.Sleep(30 * time.Millisecond)
	if !m.term.PasteConfirm.Open || m.term.PasteConfirm.PaneID != targetPane.ID {
		t.Fatalf("embedded multiline Enter must open PasteConfirm, got %+v", m.term.PasteConfirm)
	}
	if got := recConn.String(); got != "" {
		t.Fatalf("embedded multiline Enter must write 0 bytes before confirm, got %q", got)
	}
	m.closePasteConfirmModal()

	// 5c. Kitty 5522 下 Shift+Enter 同步有序写出正文+\r
	recConn.Reset()
	targetPane.kittyPasteMode.Store(true)
	recTerm.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a"))
	m.OpenEmbeddedCommandHistoryModal(m.term.Sessions[0], targetPane)
	m.applyEmbeddedCommandHistorySelection("echo ws_kitty_ok", true)
	flushHistory()
	if got := recConn.WaitString("echo ws_kitty_ok\r", 500*time.Millisecond); got != "echo ws_kitty_ok\r" {
		t.Fatalf("embedded Kitty 5522 Shift+Enter sent %q, want %q", got, "echo ws_kitty_ok\r")
	}
	targetPane.kittyPasteMode.Store(false)

	// 5d. 高危 Shift+Enter 走 host.Confirm 且写入 0 字节
	recConn.Reset()
	h.confirms = nil
	recTerm.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a"))
	m.OpenEmbeddedCommandHistoryModal(m.term.Sessions[0], targetPane)
	m.applyEmbeddedCommandHistorySelection("rm -rf /tmp/demo", true)
	time.Sleep(30 * time.Millisecond)
	if len(h.confirms) != 1 || !h.confirms[0].Danger {
		t.Fatalf("dangerous Shift+Enter in workspace must trigger host danger Confirm, got %+v", h.confirms)
	}
	if got := recConn.String(); got != "" {
		t.Fatalf("dangerous Shift+Enter in workspace must write 0 bytes before confirm, got %q", got)
	}

	// 5e. 原目标窗格消失后绝不串发到另一活跃窗格
	var otherPane *embeddedTermPane
	for _, p := range m.term.Sessions[0].Panes {
		if p.ID != targetPane.ID {
			otherPane = p
			break
		}
	}
	if otherPane != nil {
		recConn.Reset()
		m.OpenEmbeddedCommandHistoryModal(m.term.Sessions[0], otherPane)
		delete(m.term.Sessions[0].Panes, otherPane.ID)
		m.applyEmbeddedCommandHistorySelection("echo no_cross_pane", true)
		time.Sleep(30 * time.Millisecond)
		if got := recConn.String(); got != "" {
			t.Fatalf("closed pane selection leaked bytes to sibling pane: %q", got)
		}
	}

	// 6. 「仅恢复布局」模式不得持久化 RecentCommands 或目录历史文件（P2-16）
	mLayout, hLayout := newTestCodeWSModule(t, false)
	hLayout.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.SessionRestoreMode = "layout"
		c.Terminal.DefaultProfileID = "test-pwsh"
	})
	mLayout.term.Profiles = append([]termkit.Profile(nil), m.term.Profiles...)
	fL := codews.WorkspaceFolder{ID: "f-l", Name: "proj", Path: t.TempDir()}
	mLayout.codeWS.Data.Folders = []codews.WorkspaceFolder{fL}
	mLayout.codeWS.Data.ActiveFolderID = fL.ID
	sL := mLayout.launchWorkspaceTerminalCustom(&fL, fL.Path, "shell", "", "LayoutWin", "profile:test-pwsh", false, "bottom")
	sL.activePane().CommandHistory.RecordExplicitCommand("echo secret_layout", nil)
	mLayout.recordEmbeddedCommandToStore(sL.activePane(), termkit.CommandMark{Command: "echo secret_layout"})
	savedL, _ := mLayout.captureSavedWorkspaceTerminalsWithActive()
	if len(savedL) != 1 || len(savedL[0].RecentCommands) != 0 {
		t.Fatalf("layout-only mode must persist 0 RecentCommands, got %#v", savedL)
	}
	if err := mLayout.saveEmbeddedCommandHistoryStoreSync(); err != nil {
		t.Fatalf("saveEmbeddedCommandHistoryStoreSync: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(hLayout.DataDir(), "state", "workspace_command_history.json")); !os.IsNotExist(statErr) {
		t.Fatalf("layout-only mode must not create workspace_command_history.json (err=%v)", statErr)
	}
}

func TestWorkspaceHistoryRestorePoliciesPerPane(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer m.Shutdown(context.Background())
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.SessionRestoreMode = "layout_and_content"
		c.Terminal.DefaultProfileID = "ps"
	})
	m.term.Profiles = []termkit.Profile{
		{ID: "ps", Kind: "windows", Name: "PowerShell", Program: "pwsh.exe", IsDefault: true},
		{ID: "first", Program: "wsl.exe", Kind: "wsl", Distro: "A"},
		{ID: "second", Program: "wsl.exe", Kind: "wsl", Distro: "B"},
	}
	f := codews.WorkspaceFolder{ID: "local", Name: "repo", Path: t.TempDir()}
	m.codeWS.Data.Folders = []codews.WorkspaceFolder{f}
	m.codeWS.Data.ActiveFolderID = f.ID
	s := m.launchWorkspaceTerminalCustom(&f, f.Path, "shell", "echo running", "local", "profile:ps", false, "bottom")
	if s == nil {
		t.Fatal("session missing")
	}
	a := s.activePane()
	if err := m.splitEmbeddedTerminalPane(s, a, termkit.SplitVertical); err != nil {
		t.Fatal(err)
	}
	b := s.activePane()
	a.LaunchOpts = termkit.LaunchOptions{SanitizeEnv: true, SanitizeAgentID: "sample", StrictWorkDir: true}
	b.Command = "echo stopped"
	b.Exited = true
	b.Running = false
	saved, active := m.captureSavedWorkspaceTerminalsWithActive()
	if len(saved) != 1 || len(saved[0].Panes) != 2 {
		t.Fatalf("missing split: %+v", saved)
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var disk []codews.PersistedWorkspaceTerm
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	m.term.Sessions = nil
	m.codeWS.Data.SavedTerminals = disk
	m.codeWS.Data.WorkspaceActiveTerms = active
	m.restoreSavedWorkspaceTerminals()
	if len(m.term.Sessions) != 1 {
		t.Fatalf("no restored session %+v", m.term.Sessions)
	}
	var running, stopped *embeddedTermPane
	for _, p := range m.term.Sessions[0].Panes {
		switch p.Command {
		case "echo running":
			running = p
		case "echo stopped":
			stopped = p
		}
	}
	if running == nil || !running.Running || running.LazyPending || !running.LaunchOpts.SanitizeEnv || running.LaunchOpts.SanitizeAgentID != "sample" || !running.LaunchOpts.StrictWorkDir {
		t.Fatalf("lost active launch options %#v", running)
	}
	if stopped == nil || stopped.Running || !stopped.ManualStartOnly || !stopped.LazyPending {
		t.Fatalf("unexpected restart %#v", stopped)
	}
	m.materializeLazySession(m.term.Sessions[0])
	if m.term.Sessions[0].Panes[stopped.ID].Running {
		t.Fatal("activation restarted exited task")
	}
	running.Command = "echo --token PRIVATE_EXAMPLE"
	running.Title = running.Command
	stopped.Command = "echo ADMIN_EXAMPLE"
	stopped.Elevated = true
	captured := m.captureSavedWorkspaceTerminals()
	data, _ := json.Marshal(captured)
	if strings.Contains(string(data), "PRIVATE_EXAMPLE") || strings.Contains(string(data), "ADMIN_EXAMPLE") {
		t.Fatal("private launch command persisted")
	}
	h.UpdateConfig(func(c *appcfg.Config) { c.Terminal.SessionRestoreMode = "layout" })
	running.Command = "echo hidden"
	raw, _ = json.Marshal(m.captureSavedWorkspaceTerminals())
	if strings.Contains(string(raw), "echo hidden") {
		t.Fatal("layout persisted startup command")
	}
	old := codews.PersistedWorkspaceTerm{
		WorkspaceID: m.activeWorkspaceScopeKey(), ProfileID: "gone", Program: "wsl.exe", Target: "wsl:B", Command: "echo original",
		RecentCommands: []string{"echo old"}, RestoredTail: []string{"old tail"},
	}
	restore := m.createLazyWorkspaceSession(&f, "/home/review", old, "bottom")
	p := restore.activePane()
	if p.Profile.Distro != "B" || len(p.LazyHistory) != 0 || len(p.LazyRestoreTail) != 0 || p.Command != "" || !p.ManualStartOnly {
		t.Fatal("fallback reused the wrong environment or content")
	}
}

func TestWorkspaceHistoryOldConfirmationCannotFollowReplacement(t *testing.T) {
	m, h := newTestCodeWSModule(t, false)
	defer m.Shutdown(context.Background())
	wire := newWSRecordingTermConn()
	tm, err := terminal.New(terminal.Options{Conn: wire, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	p := &embeddedTermPane{ID: "p", Term: tm, Running: true}
	s := &embeddedTermSession{ID: "s", ActivePaneID: p.ID, Root: termkit.NewLeaf(p.ID), Panes: map[string]*embeddedTermPane{p.ID: p}}
	m.term.Sessions = []*embeddedTermSession{s}
	m.term.ActiveSessionID = s.ID
	for _, cmd := range []string{"echo 'drop  schema'", "echo 'drop database'", "echo 'kubectl delete namespace test'"} {
		h.confirms = nil
		s.Panes[p.ID] = p
		tm.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a"))
		m.OpenEmbeddedCommandHistoryModal(s, p)
		m.applyEmbeddedCommandHistorySelection(cmd, true)
		if len(h.confirms) != 1 {
			t.Fatalf("guard missing for %q", cmd)
		}
		s.Panes[p.ID] = &embeddedTermPane{ID: p.ID, Term: tm, Running: true}
		h.confirms[0].OnConfirm()
		if m.term.CommandHistoryModal.Sending || !m.term.CommandHistoryModal.Open || wire.String() != "" {
			t.Fatal("replaced pane accepted input")
		}
	}
}

func TestWorkspaceHistorySeedCleanupBoundToLaunch(t *testing.T) {
	p := &embeddedTermPane{}
	dir := t.TempDir()
	newSeed := func() string {
		path, _, err := termkit.WriteShellHistorySeedFile(dir, "pwsh", false, "test", []string{"echo seed"})
		if err != nil {
			t.Fatal(err)
		}
		p.setActiveSeedPath(path)
		return path
	}
	first := newSeed()
	cleanup := p.currentSeedCleanup()
	next := newSeed()
	cleanup()
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatal("previous seed retained")
	}
	if _, err := os.Stat(next); err != nil {
		t.Fatal("closing old process removed newer seed")
	}
	if err := os.WriteFile(next+".zsh", []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	p.cleanupActiveSeedFile()
	for _, path := range []string{next, next + ".zsh"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("seed remains")
		}
	}
}
