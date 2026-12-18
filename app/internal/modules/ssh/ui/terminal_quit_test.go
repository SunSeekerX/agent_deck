package ui

import "testing"

func TestTerminalQuitCount(t *testing.T) {
	m := &Module{}
	if n := m.RunningTerminalCount(); n != 0 {
		t.Fatal(n)
	}
	m.sshWS = &sshWorkspaceState{tabs: map[string]*sshTerminalTab{"dial": {Connecting: true}, "live": {Connected: true}, "old": {Connected: true, UserClosed: true}, "gone": {}, "nil": nil}}
	if n := m.RunningTerminalCount(); n != 2 {
		t.Fatalf("active terminals %d", n)
	}
}
