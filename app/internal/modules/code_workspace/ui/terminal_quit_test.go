package ui

import "testing"

func TestTerminalQuitCount(t *testing.T) {
	m := &Module{}
	s := &embeddedTermSession{Panes: map[string]*embeddedTermPane{"a": {Running: true}, "b": {Running: true}, "old": {Running: true, Exited: true}, "lazy": {}}}
	m.term.Sessions = []*embeddedTermSession{s, nil}
	m.term.TearOutWindows = map[string]*wsTearOutEntry{"same": {Session: s}, "other": {Session: &embeddedTermSession{Panes: map[string]*embeddedTermPane{"c": {Running: true}}}}}
	if n := m.RunningTerminalCount(); n != 3 {
		t.Fatalf("active panes %d", n)
	}
}
