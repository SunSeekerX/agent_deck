package ui

import (
	termemu "agent_deck/internal/drivers/terminal/emu"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/uikit"
	sshcore "agent_deck/internal/drivers/ssh"
	termkit "agent_deck/internal/drivers/terminal/kit"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/egoist/mygo/ui"
)

func TestPrioritizedSSHCommandHistoryWindowThenHostThenGlobal(t *testing.T) {
	t.Parallel()

	tab := &sshTerminalTab{
		ID:     "tab-1",
		HostID: "host-a",
		Title:  "Prod-A",
	}
	recordTabWindowHistory(tab, "journalctl -u api -n 50")
	recordTabWindowHistory(tab, "systemctl status api")

	global := []sshcore.CommandHistoryEntry{
		{ID: "h1", HostID: "host-b", HostIDs: []string{"host-b"}, HostName: "Prod-B", Command: "docker ps"},
		{ID: "h2", HostID: "host-a", HostIDs: []string{"host-a"}, HostName: "Prod-A", Command: "systemctl status api"}, // dup of window
		{ID: "h3", HostID: "host-b", HostIDs: []string{"host-b", "host-a"}, HostName: "Prod-B", Command: "df -h"},      // used on both A and B
		{ID: "h4", HostID: "host-b", HostIDs: []string{"host-b"}, HostName: "Prod-B", Command: "export API_KEY=sk-1234567890abcdef"},
	}

	rows := prioritizedSSHCommandHistory(tab, global)
	if len(rows) != 4 {
		t.Fatalf("rows len = %d, want 4 (%+v)", len(rows), rows)
	}
	if rows[0].Tier != "window" || rows[0].Command != "systemctl status api" {
		t.Fatalf("rows[0] = %+v, want newest window command", rows[0])
	}
	if rows[1].Tier != "window" || rows[1].Command != "journalctl -u api -n 50" {
		t.Fatalf("rows[1] = %+v, want older window command", rows[1])
	}
	if rows[2].Tier != "host" || rows[2].Command != "df -h" {
		t.Fatalf("rows[2] = %+v, want same-host command retained even after host-b reuse", rows[2])
	}
	if rows[3].Tier != "global" || rows[3].Command != "docker ps" {
		t.Fatalf("rows[3] = %+v, want cross-host command", rows[3])
	}

	// 模糊匹配：gsta 应命中 git status 且维持三层优先排序
	recordTabWindowHistory(tab, "git status -sb")
	fuzzyRows := filterAndRankSSHCommandHistory(tab, append(global, sshcore.CommandHistoryEntry{
		ID: "h5", HostID: "host-b", HostIDs: []string{"host-b"}, HostName: "Prod-B", Command: "git status --porcelain",
	}), "gsta")
	if len(fuzzyRows) < 2 || fuzzyRows[0].Command != "git status -sb" || fuzzyRows[0].Tier != "window" {
		t.Fatalf("fuzzy gsta ranking = %+v", fuzzyRows)
	}
}

func TestSSHStorePerHostHistoryOwnershipAndTabPersistence(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "ssh_test.db")
	st, err := sshcore.OpenStore(dbPath)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer func() { _ = st.Close() }()

	// 同一命令先后在主机 A 与主机 B 使用，A 主机归属绝不得被 B 覆盖
	if err := st.RecordCommandHistory("host-a", "Prod-A", "uptime"); err != nil {
		t.Fatalf("RecordCommandHistory host-a: %v", err)
	}
	if err := st.RecordCommandHistory("host-b", "Prod-B", "uptime"); err != nil {
		t.Fatalf("RecordCommandHistory host-b: %v", err)
	}
	list, err := st.ListCommandHistory(20)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListCommandHistory: len=%d err=%v", len(list), err)
	}
	if !sshEntryBelongsToHost(list[0], "host-a") || !sshEntryBelongsToHost(list[0], "host-b") {
		t.Fatalf("expected both host-a and host-b ownership preserved, got HostIDs=%#v", list[0].HostIDs)
	}
	hostAList, err := st.ListHostCommandHistory("host-a", 20)
	if err != nil || len(hostAList) != 1 || hostAList[0].Command != "uptime" {
		t.Fatalf("ListHostCommandHistory(host-a) = %+v err=%v", hostAList, err)
	}

	// 标签页窗口历史持久化与重建恢复
	wantTabCmds := []string{"systemctl status nginx", "tail -n 100 /var/log/syslog"}
	if err := st.SaveTabCommandHistory("host:host-a", wantTabCmds); err != nil {
		t.Fatalf("SaveTabCommandHistory: %v", err)
	}
	gotTabCmds, err := st.LoadTabCommandHistory("host:host-a")
	if err != nil || !reflect.DeepEqual(gotTabCmds, wantTabCmds) {
		t.Fatalf("LoadTabCommandHistory = %#v err=%v, want %#v", gotTabCmds, err, wantTabCmds)
	}
}

type recordingSSHStream struct {
	mu      sync.Mutex
	writes  []string
	closed  chan struct{}
	closeOp sync.Once
}

func newRecordingSSHStream() *recordingSSHStream {
	return &recordingSSHStream{closed: make(chan struct{})}
}

func (s *recordingSSHStream) Read(_ []byte) (int, error) {
	<-s.closed
	return 0, io.EOF
}

func (s *recordingSSHStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.writes = append(s.writes, string(p))
	s.mu.Unlock()
	return len(p), nil
}

func (s *recordingSSHStream) Close() error {
	s.closeOp.Do(func() { close(s.closed) })
	return nil
}

func (s *recordingSSHStream) Resize(_, _ int) error { return nil }
func (s *recordingSSHStream) Wait() error           { <-s.closed; return nil }

func (s *recordingSSHStream) Joined() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.writes, "")
}

func (s *recordingSSHStream) Reset() {
	s.mu.Lock()
	s.writes = nil
	s.mu.Unlock()
}

func TestSSHKeyActionUnboundAndPaletteEnterVsShiftEnter(t *testing.T) {
	h := newStubSSHHost(false)
	h.queueUI = true
	h.dataDir = t.TempDir()
	mod := New()
	if err := mod.Init(h); err != nil {
		t.Fatalf("Init: %v", err)
	}
	h.DrainUI()
	t.Cleanup(func() {
		_ = mod.Shutdown(context.Background())
		h.DrainUI()
	})

	// 1. KeyActionUnbound 显式解绑 Ctrl+Shift+H 后不得打开面板
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.Keybindings = []appcfg.TerminalKeybinding{
			{Keys: "ctrl+shift+h", Action: termkit.KeyActionUnbound},
		}
	})
	w := newTerminalWidgetState()
	tab := &sshTerminalTab{ID: "tab-unbound", HostID: "host-u", Title: "Host-U", Connected: true, widget: w}
	handled := mod.handleTerminalKeyDown(tab, ui.KeyEvent{Key: ui.KeyH, Mods: ui.Ctrl | ui.Shift})
	if handled || mod.sshWS.paletteModal.Open {
		t.Fatalf("unbound Ctrl+Shift+H in SSH must pass through without opening palette (handled=%v open=%v)", handled, mod.sshWS.paletteModal.Open)
	}

	// 2. 验证 SSH 历史面板 Enter 仅回填（无回车）、Shift+Enter 立即执行（附带回车）
	recStream := newPipeTermStream()
	tab.session = mod.newBoundTermSession(tab, recStream)
	t.Cleanup(func() { _ = tab.session.Close() })
	recordTabWindowHistory(tab, "git status -sb")
	mod.sshWS.tabs[tab.ID] = tab
	mod.sshWS.focusedTabID = tab.ID
	feedSSHHistoryPrompt(t, mod, tab, recStream)
	mod.openSSHCommandHistoryPalette()
	if !mod.sshWS.paletteModal.Open || mod.sshWS.paletteModal.TargetTabID != tab.ID {
		t.Fatalf("palette modal state mismatch: %+v", mod.sshWS.paletteModal)
	}

	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		mod.renderSSHCommandPaletteModal(pDark)
	}, 1100, 720)
	tt.Frame()

	// 普通 Enter 应仅回填（不含 \r）并关闭弹窗
	recStream.mu.Lock()
	recStream.written.Reset()
	recStream.mu.Unlock()
	tt.KeyPress(0, ui.KeyEnter)
	tt.Frame()
	waitSSHHistoryText(recStream)
	for deadline := time.Now().Add(time.Second); mod.sshWS.paletteModal.Sending && time.Now().Before(deadline); {
		h.DrainUI()
		time.Sleep(time.Millisecond)
	}
	if mod.sshWS.paletteModal.Open {
		t.Fatalf("expected SSH palette modal to close after Enter")
	}
	if got := waitSSHHistoryText(recStream); got != "git status -sb" {
		t.Fatalf("SSH palette Enter wrote %q, want exact backfill without CR", got)
	}

	// 重新打开后 Shift+Enter 应发送正文+\r 并关闭弹窗
	recStream.mu.Lock()
	recStream.written.Reset()
	recStream.mu.Unlock()
	tab.inputLineBuf = ""
	feedSSHHistoryPrompt(t, mod, tab, recStream)
	mod.openSSHCommandHistoryPalette()
	mod.bumpModal()
	tt.Frame()
	tt.KeyPress(ui.Shift, ui.KeyEnter)
	tt.Frame()
	waitSSHHistoryText(recStream)
	for deadline := time.Now().Add(time.Second); mod.sshWS.paletteModal.Sending && time.Now().Before(deadline); {
		h.DrainUI()
		time.Sleep(time.Millisecond)
	}
	if mod.sshWS.paletteModal.Open {
		t.Fatalf("expected SSH palette modal to close after Shift+Enter")
	}
	if got := waitSSHHistoryText(recStream); got != "git status -sb\r" {
		t.Fatalf("SSH palette Shift+Enter wrote %q, want %q", got, "git status -sb\r")
	}

	// 3. 原目标标签关闭后绝不串发到另一活跃标签
	recOther := newRecordingSSHStream()
	otherTab := &sshTerminalTab{ID: "tab-other", HostID: "host-o", Title: "Host-Other", Connected: true, widget: newTerminalWidgetState()}
	otherTab.session = mod.newBoundTermSession(otherTab, recOther)
	t.Cleanup(func() { _ = otherTab.session.Close() })
	mod.sshWS.tabs[otherTab.ID] = otherTab
	mod.openSSHCommandHistoryPalette()
	// 关闭原目标 tab 并把焦点切到 otherTab
	delete(mod.sshWS.tabs, tab.ID)
	mod.sshWS.focusedTabID = otherTab.ID
	mod.bumpModal()
	tt.Frame()
	recOther.Reset()
	tt.KeyPress(ui.Shift, ui.KeyEnter)
	tt.Frame()
	time.Sleep(20 * time.Millisecond)
	if got := recOther.Joined(); got != "" {
		t.Fatalf("closed SSH target tab leaked bytes to sibling tab: %q", got)
	}
}

func waitSSHHistoryText(stream *pipeTermStream) string {
	deadline := time.Now().Add(2 * time.Second)
	for stream.writtenString() == "" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	return stream.writtenString()
}
func feedSSHHistoryPrompt(t *testing.T, mod *Module, tab *sshTerminalTab, stream *pipeTermStream) {
	t.Helper()
	stream.feed("\r\nreview@host:~$ ")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if mod.sshHistoryPrompt(sshInputTarget{tab: tab, session: tab.session}) != (termemu.HistoryPrompt{}) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("empty prompt not ready")
}

func TestSSHHistoryRequiresOriginalIdleSession(t *testing.T) {
	for _, kind := range []string{"broadcast", "password", "dirty", "confirm", "reconnect", "stale", "scroll", "filter", "unbound"} {
		t.Run(kind, func(t *testing.T) {
			h := newStubSSHHost(false)
			h.queueUI = true
			h.dataDir = t.TempDir()
			m := New()
			if err := m.Init(h); err != nil {
				t.Fatal(err)
			}
			h.DrainUI()
			defer func() { _ = m.Shutdown(context.Background()); h.DrainUI() }()
			ws := m.sshWS
			newTab := func(id string) (*sshTerminalTab, *pipeTermStream) {
				tab := &sshTerminalTab{ID: id, HostID: "host", Title: id, Connected: true, widget: newTerminalWidgetState()}
				stream := newPipeTermStream()
				tab.session = m.newBoundTermSession(tab, stream)
				ws.tabs[id] = tab
				feedSSHHistoryPrompt(t, m, tab, stream)
				return tab, stream
			}
			a, src := newTab("a")
			b, other := newTab("b")
			ws.focusedTabID = b.ID
			ws.broadcastEnabled = true
			ws.broadcastAll = true
			if kind == "unbound" {
				ws.broadcastEnabled = false
				h.cfg.Terminal.Keybindings = []appcfg.TerminalKeybinding{{Keys: "ctrl+shift+h", Action: termkit.KeyActionUnbound}}
				m.handleTerminalKeyDown(a, ui.KeyEvent{Key: ui.KeyH, Mods: ui.Ctrl | ui.Shift})
				if ws.paletteModal.Open || waitSSHHistoryText(src) != "\x08" {
					t.Fatal("unbound key not dispatched to shell")
				}
				return
			}
			recordTabWindowHistory(a, "echo original")
			if kind == "scroll" {
				for i := 1; i <= 66; i++ {
					recordTabWindowHistory(a, fmt.Sprintf("echo row %d", i))
				}
			}
			if kind == "confirm" {
				m.sshCfg.DangerGuardMode = "all"
				recordTabWindowHistory(a, "echo 'drop schema'")
			}
			if kind == "dirty" {
				a.inputLineBuf = "existing"
			}
			m.handleTerminalKeyDown(a, ui.KeyEvent{Key: ui.KeyH, Mods: ui.Ctrl | ui.Shift})
			if ws.paletteModal.TargetTabID != a.ID {
				t.Fatal("wrong tab chosen")
			}
			tt := ui.NewTester(func() { m.renderSSHCommandPaletteModal(uikit.PaletteFor(true)) }, 1100, 720)
			tt.Frame()
			tt.Frame()
			switch kind {
			case "password":
				src.feed("\r\nPassword: ")
			case "reconnect":
				a.ConnectSeq++
			case "stale":
				a.windowCmdHistory = []string{"echo changed"}
				m.bumpModal()
				tt.Frame()
				tt.Frame()
				if !tt.HasExactText("echo changed") || tt.HasExactText("echo original") {
					t.Fatal("same-size refresh failed")
				}
			case "filter":
				ws.paletteModal.Filter = "hosts"
				m.bumpModal()
				tt.Frame()
			case "scroll":
				tt.KeyPress(0, ui.KeyUp)
				tt.Frame()
				tt.Frame()
				tt.Frame()
				if _, ok := tt.Find("echo original"); !ok || ws.paletteModal.SelectedIdx != 66 {
					t.Fatal("keyboard selection not scrolled into view")
				}
			}
			tt.KeyPress(ui.Shift, ui.KeyEnter)
			tt.Frame()
			if kind == "confirm" {
				if !ws.dangerModal.Open {
					t.Fatal("danger confirmation missing")
				}
				a.inputLineBuf = "changed"
				m.confirmDangerGuard()
			}
			if kind == "broadcast" || kind == "scroll" || kind == "stale" {
				want := "echo original\r"
				if kind == "stale" {
					want = "echo changed\r"
				}
				if got := waitSSHHistoryText(src); got != want {
					t.Fatalf("got %q", got)
				}
			} else {
				time.Sleep(30 * time.Millisecond)
				if src.writtenString() != "" || !ws.paletteModal.Open {
					t.Fatal("unsafe history action accepted")
				}
			}
			if other.writtenString() != "" {
				t.Fatal("history was broadcast")
			}
			if len(b.windowCmdHistory) > 0 {
				t.Fatal("sibling tab received window history")
			}
		})
	}
}

func TestSSHHistoryPerHostIndependentOfGlobalLimit(t *testing.T) {
	h := newStubSSHHost(false)
	h.queueUI = true
	h.dataDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Shutdown(context.Background()); h.DrainUI() }()
	ws := m.sshWS
	a := &sshTerminalTab{ID: "one", HostID: "host", Title: "one"}
	b := &sshTerminalTab{ID: "two", HostID: "host", Title: "two"}
	ws.tabs[a.ID] = a
	ws.tabs[b.ID] = b
	for i := 0; i < 28; i++ {
		m.recordSSHCommandHistory(a, fmt.Sprintf("echo sample-%02d", i))
	}
	ws.waitHistoryWrites()
	if len(a.windowCmdHistory) != 28 || len(b.windowCmdHistory) != 0 {
		t.Fatal("same-host tabs shared window history")
	}
	if got, err := ws.store.ListHostCommandHistory("host", 200); err != nil || len(got) != 28 {
		t.Fatalf("stored=%d err=%v", len(got), err)
	}
	for i := 0; i < 202; i++ {
		if err := ws.store.RecordCommandHistory("other", "other", fmt.Sprintf("echo foreign-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	ws.cmdHistory, _ = ws.store.ListCommandHistory(200)
	m.openSSHCommandPaletteFor(b, "history")
	for deadline := time.Now().Add(2 * time.Second); len(ws.paletteModal.HostEntries) == 0 && time.Now().Before(deadline); {
		h.DrainUI()
		time.Sleep(time.Millisecond)
	}
	rows := m.paletteHistoryRows()
	if len(rows) < 28 || rows[0].Tier != "host" || rows[27].Tier != "host" || len(b.windowCmdHistory) != 0 {
		t.Fatal("host tier truncated or promoted into another tab")
	}
	a.ConnectSeq++
	m.openSSHCommandPaletteFor(a, "history")
	rows = m.paletteHistoryRows()
	if len(rows) < 28 || rows[0].Tier != "window" || rows[0].Command != "echo sample-27" {
		t.Fatal("reconnect lost original window history")
	}
}

func TestSSHStickyLifecycleReconnectOutputSyncAndCustomKeybindingPriority(t *testing.T) {
	h := newStubSSHHost(false)
	h.queueUI = true
	h.dataDir = t.TempDir()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatal(err)
	}
	h.DrainUI()
	t.Cleanup(func() {
		_ = m.Shutdown(context.Background())
		h.DrainUI()
	})

	// 1. Mount real terminal pane BEFORE session is attached (tab.session == nil, #4).
	w := newTerminalWidgetState()
	tab := &sshTerminalTab{ID: "tab-sticky-life", HostID: "h1", Title: "Prod", widget: w}
	pDark := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		m.renderNativeTerminalPane(pDark, tab)
	}, 640, 220)
	defer tt.Close()
	tt.Frame()
	if tt.HasText("npm run dev") {
		t.Fatal("sticky bar should not render before session connects")
	}

	// 2. Attach first session and emit output via real stream -> OnDirty must sync sticky bar automatically (#4, #5).
	stream1 := newPipeTermStream()
	sess1 := m.newBoundTermSession(tab, stream1)
	defer sess1.Close()
	tab.session = sess1
	tab.Connected = true
	m.sshWS.tabs[tab.ID] = tab
	m.syncTerminalVisibility()
	sess1.SetVisible(true)

	baseRev1 := sess1.Snapshot().Revision
	stream1.feed("root@prod:~# npm run dev")
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		h.DrainUI()
		if sess1.Snapshot().Revision > baseRev1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	revBefore := w.stickyRev.Peek()
	sess1.SendKey(uv.KeyPressEvent{Code: uv.KeyEnter})
	stream1.feed("\r\n" + strings.Repeat("vite serving...\r\n", 45))
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		h.DrainUI()
		if w.stickyRev.Peek() > revBefore {
			break
		}
		time.Sleep(time.Millisecond)
	}
	h.DrainUI()
	tt.Frame()
	if !tt.HasText("npm run dev") {
		t.Fatal("expected sticky bar to appear automatically on continuous output after deferred connection")
	}

	// 3. Reconnect replaces tab.session with sess2 -> sticky overlay must switch to sess2, never stay stuck on sess1 (#4).
	stream2 := newPipeTermStream()
	sess2 := m.newBoundTermSession(tab, stream2)
	defer sess2.Close()
	tab.session = sess2
	m.syncTerminalVisibility()
	sess2.SetVisible(true)
	h.DrainUI()
	tt.Frame()
	if tt.HasText("npm run dev") {
		t.Fatal("sticky bar stayed bound to old session after reconnect")
	}
	baseRev2 := sess2.Snapshot().Revision
	stream2.feed("root@prod:~# docker compose logs -f")
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		h.DrainUI()
		if sess2.Snapshot().Revision > baseRev2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	revBefore2 := w.stickyRev.Peek()
	sess2.SendKey(uv.KeyPressEvent{Code: uv.KeyEnter})
	stream2.feed("\r\n" + strings.Repeat("api ready\r\n", 45))
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		h.DrainUI()
		if w.stickyRev.Peek() > revBefore2 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	h.DrainUI()
	tt.Frame()
	if !tt.HasText("docker compose logs -f") {
		t.Fatal("expected sticky bar to display new session command after reconnect")
	}

	// 4. Custom keybinding (including explicit unbound) on Ctrl+Up must take precedence over anchor jump (#10).
	h.UpdateConfig(func(c *appcfg.Config) {
		c.Terminal.Keybindings = []appcfg.TerminalKeybinding{
			{Keys: "ctrl+up", Action: termkit.KeyActionUnbound},
		}
	})
	if sess2.ScrollOffset() != 0 {
		t.Fatalf("expected sess2 at bottom before Ctrl+Up test, offset=%d", sess2.ScrollOffset())
	}
	_ = m.handleTerminalKeyDown(tab, ui.KeyEvent{Key: ui.KeyUp, Mods: ui.Ctrl})
	if sess2.ScrollOffset() != 0 {
		t.Fatalf("unbound Ctrl+Up was intercepted by anchor jump! offset=%d", sess2.ScrollOffset())
	}
}
