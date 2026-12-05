//go:build !windows

package ui

import "github.com/egoist/mygo/plugins/terminal"

func attachTerminalOutputPreview(_ *terminal.Options, _ *embeddedTermPane) {}
