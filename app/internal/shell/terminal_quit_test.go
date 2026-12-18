package shell

import (
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/i18n"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type quitTerminalFeature struct {
	*fakeFeature
	count int
	saves int
}

func (f *quitTerminalFeature) RunningTerminalCount() int { return f.count }
func (f *quitTerminalFeature) BeforeQuit(bool) *host.QuitBlocker {
	f.saves++
	return f.quitBlocker
}

func newTerminalQuitApp(t *testing.T) (*App, *quitTerminalFeature) {
	t.Helper()
	f := &quitTerminalFeature{fakeFeature: &fakeFeature{id: host.ModuleTerminal, meta: host.ModuleMeta{Group: host.GroupTools}}, count: 2}
	a := New(Options{DisableDesktop: true, DisableTrayAndHotKey: true, DataDir: t.TempDir()}, f)
	t.Cleanup(func() { _ = a.Shutdown() })
	return a, f
}

func TestTerminalQuitPromptCancelAndRepeat(t *testing.T) {
	a, f := newTerminalQuitApp(t)
	tt := ui.NewTester(a.View, 1080, 680)
	tt.Frame()
	a.HandleBeforeQuit(&mygo.QuitEvent{})
	a.MarkQuitting(false)
	a.HandleBeforeQuit(&mygo.QuitEvent{})
	tt.Frame()
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if !a.quitModal.Open || a.quitModal.Terminals != 2 || a.quitModal.Busy || a.quitApproved || f.saves != 0 {
		t.Fatalf("unexpected exit prompt %+v saves=%d", a.quitModal, f.saves)
	}
	if err := tt.Click(i18n.T("t_config_exit_keep_open")); err != nil {
		t.Fatal(err)
	}
	if a.quitModal.Open || a.quitApproved || a.approvedTerminalCount != 0 || f.saves != 0 {
		t.Fatal("cancel did not preserve active terminals")
	}
	a.HandleBeforeQuit(&mygo.QuitEvent{})
	a.handleQuitModalEscape()
	if a.quitModal.Open || a.quitApproved || f.saves != 0 {
		t.Fatal("escape must keep the app open")
	}
	a.HandleBeforeQuit(&mygo.QuitEvent{})
	a.HandleWindowClose(&mygo.CloseEvent{})
	if a.quitModal.Open || a.quitApproved || f.saves != 0 {
		t.Fatal("window close bypassed terminal prompt")
	}
	if reads := tt.Untracked(); len(reads) != 0 {
		t.Fatalf("untracked reads %v", reads)
	}
}

func TestTerminalQuitRechecksSessionsAndHonorsBlockers(t *testing.T) {
	a, f := newTerminalQuitApp(t)
	f.quitBlocker = &host.QuitBlocker{WaitOnly: true, Reason: "busy"}
	a.HandleBeforeQuit(&mygo.QuitEvent{})
	f.count++
	a.confirmTerminalQuit()
	if f.saves != 0 || a.quitModal.Terminals != 3 {
		t.Fatal("new terminal was not included in confirmation")
	}
	a.confirmTerminalQuit()
	if f.saves != 1 || !host.HasWaitOnlyBlocker(a.quitModal.Blockers) || a.quitApproved {
		t.Fatal("terminal approval bypassed busy blocker")
	}
	a.cancelPendingQuit()
	a.HandleBeforeQuit(&mygo.QuitEvent{})
	if a.quitModal.Terminals != 3 || f.saves != 1 {
		t.Fatal("approval carried over after cancellation")
	}
}

func TestTerminalQuitAsyncFlushAndPalette(t *testing.T) {
	a, f := newTerminalQuitApp(t)
	var quit int
	a.quitRequestFn = func() { quit++ }
	updates := make(chan func(), 8)
	a.SetUIUpdateHook(func(fn func()) { updates <- fn })
	for _, item := range a.CollectCommandPaletteItems() {
		if item.ID == "act:quit" {
			item.Execute()
		}
	}
	if quit != 1 {
		t.Fatal("missing quit command")
	}
	a.HandleBeforeQuit(&mygo.QuitEvent{})
	a.confirmTerminalQuit()
	if f.saves != 1 || !a.quitModal.Busy {
		t.Fatal("approved quit must save first")
	}
	f.count++
	dispatch := func() {
		t.Helper()
		select {
		case fn := <-updates:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("save did not finish")
		}
	}
	dispatch()
	if a.quitApproved || a.quitModal.Terminals != 3 || quit != 1 {
		t.Fatal("terminal started during flush was not protected")
	}
	a.confirmTerminalQuit()
	dispatch()
	if !a.quitApproved || quit != 2 || f.saves != 2 {
		t.Fatalf("bad exit state quit=%d saves=%d", quit, f.saves)
	}
	a.MarkQuitting(false)
	if a.approvedTerminalCount != 0 || a.quitApproved {
		t.Fatal("veto must reset approvals")
	}
}

func TestTerminalQuitSessionEndAndNoTerminals(t *testing.T) {
	a, f := newTerminalQuitApp(t)
	f.count = 0
	f.quitBlocker = &host.QuitBlocker{HasUnsaved: true, Reason: "draft"}
	a.HandleBeforeQuit(&mygo.QuitEvent{})
	if f.saves != 1 || len(a.quitModal.Blockers) != 1 || a.quitModal.Terminals != 0 {
		t.Fatal("draft blocker changed")
	}
	a.cancelPendingQuit()
	f.count = 1
	a.HandleBeforeQuit(&mygo.QuitEvent{SessionEnding: true})
	if !a.quitApproved || a.quitModal.Open || f.saves != 2 {
		t.Fatal("system shutdown was blocked")
	}
}
