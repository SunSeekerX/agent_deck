//go:build !windows

package main

import (
	"errors"

	termkit "agent_deck/internal/drivers/terminal/kit"
)

func runElevatedTerminalApp(_ termkit.ElevatedLaunchSpec) error {
	return errors.New("elevated terminal window is only supported on Windows")
}
