//go:build !windows

package ui

import termkit "agent_deck/internal/drivers/terminal/kit"

// playGentleTerminalChime delegates bell playback to the shared termkit driver (no-op on non-Windows).
func playGentleTerminalChime(customWAVs ...string) {
	if len(customWAVs) > 0 {
		termkit.PlayBellSound(customWAVs)
		return
	}
	termkit.PlayGentleChime()
}
