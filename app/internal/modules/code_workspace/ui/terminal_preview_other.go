//go:build !windows

package ui

import (
	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
)

func attachTerminalOutputPreview(opts *terminal.Options, pane *embeddedTermPane, cfg embeddedPTYAttachConfig) {
	if pane == nil {
		return
	}
	sniffer := termkit.NewTerminalStreamSniffer(cfg.StreamCallbacks)
	if cfg.CommandHistory != nil {
		sniffer.SetCommandHistory(cfg.CommandHistory)
	}
	pane.Sniffer = sniffer
	if opts != nil && opts.Conn != nil {
		rc := termkit.NewReconnectableConn(termkit.ReconnectableOptions{
			InitialConn:       opts.Conn,
			DisableKeepAlive:  false,
			OnProcessExit:     cfg.OnProcessExit,
			FormatExitBanner:  cfg.FormatExitBanner,
			OnReadOnlyBlocked: cfg.OnReadOnlyBlocked,
		})
		rc.SetSniffer(sniffer)
		rc.SetOutputWatcher(func(chunk []byte) {
			pane.updateBracketedPasteMode(chunk)
		})
		opts.Conn = rc
		opts.ShellIntegration = false
		opts.NoExitMessage = true
		pane.ReconnectConn = rc
	}
}
