//go:build !windows

package ui

import "agent_deck/internal/drivers/terminal/native"

func attachTerminalManagedConn(_ *terminal.Options, _ *terminalPane, _ managedConnConfig) {}
