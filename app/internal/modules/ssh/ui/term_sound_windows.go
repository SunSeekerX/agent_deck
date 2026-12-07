//go:build windows

package ui

import termkit "agent_deck/internal/drivers/terminal/kit"

// playGentleTerminalChime delegates bell playback to the shared termkit audio driver
// (honoring custom WAV paths when provided and falling back to the built-in gentle chime).
func playGentleTerminalChime(customWAVs ...string) {
	if len(customWAVs) > 0 {
		termkit.PlayBellSound(customWAVs)
		return
	}
	termkit.PlayGentleChime()
}
