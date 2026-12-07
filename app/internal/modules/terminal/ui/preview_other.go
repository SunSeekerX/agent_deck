//go:build !windows

package ui

import "github.com/egoist/mygo/plugins/terminal"

func attachTerminalManagedConn(_ *terminal.Options, _ *terminalPane, _ managedConnConfig) {}
