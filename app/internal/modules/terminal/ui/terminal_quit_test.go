package ui

import "testing"

func TestTerminalQuitCount(t *testing.T) {
	m := &Module{}
	live := func() *terminalSession {
		return &terminalSession{Panes: map[string]*terminalPane{"a": {Running: true}}}
	}
	s := live()
	s.Panes["split"] = &terminalPane{Running: true}
	s.Panes["old"] = &terminalPane{Running: true, Exited: true}
	s.Panes["lazy"] = &terminalPane{}
	m.ws.Sessions = []*terminalSession{s, nil}
	m.ws.ServiceSessions = []*terminalSession{live()}
	m.ws.Quake.Session = live()
	m.ws.TearOutWindows = map[string]*tearOutWindowEntry{"other": {Session: live()}, "same": {Session: s}}
	if n := m.RunningTerminalCount(); n != 5 {
		t.Fatalf("active panes %d", n)
	}
}
