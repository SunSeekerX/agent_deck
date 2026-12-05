//go:build !windows

package ui

import "github.com/egoist/mygo/plugins/terminal"

func attachTerminalOutputPreview(opts *terminal.Options, pane *terminalPane) {}
