package ui

import (
	"io"
	"strings"
	"sync/atomic"

	termkit "agent_deck/internal/drivers/terminal/kit"
)

type managedConnConfig struct {
	Command             []string
	Dir                 string
	EnvBuilder          func() []string
	DisableKeepAlive    bool
	OnProcessExit       func(exitCode int)
	FormatExitBanner    func(exitCode int) string
	OnReadOnlyBlocked   func()
	Sniffer             *termkit.TerminalStreamSniffer
	BroadcastTargets    func() []*termkit.ReconnectableConn
	PreviewWriteCounter *atomic.Uint64
}

type broadcastInputConn struct {
	inner   *termkit.ReconnectableConn
	targets func() []*termkit.ReconnectableConn
}

func (b *broadcastInputConn) Read(p []byte) (int, error) {
	if b == nil || b.inner == nil {
		return 0, io.EOF
	}
	return b.inner.Read(p)
}

func (b *broadcastInputConn) Write(p []byte) (int, error) {
	if b == nil || b.inner == nil {
		return 0, io.ErrClosedPipe
	}
	if b.inner.IsReadOnly() {
		return b.inner.Write(p)
	}
	wasExited := b.inner.IsExited()
	n, err := b.inner.Write(p)
	if err == nil && n > 0 && !wasExited && b.targets != nil {
		chunk := p[:n]
		for _, other := range b.targets() {
			if other == nil || other == b.inner || other.IsReadOnly() || other.IsExited() || other.IsClosed() {
				continue
			}
			_, _ = other.Write(chunk)
		}
	}
	return n, err
}

// WriteControlReply keeps terminal protocol responses on their originating connection.
func (b *broadcastInputConn) WriteControlReply(p []byte) error {
	if b == nil || b.inner == nil {
		return io.ErrClosedPipe
	}
	return b.inner.WriteControlReply(p)
}

func (b *broadcastInputConn) Resize(cols, rows int) error {
	if b == nil || b.inner == nil {
		return nil
	}
	return b.inner.Resize(cols, rows)
}

func (b *broadcastInputConn) ResizePixels(cols, rows, cellWidth, cellHeight int) error {
	if b == nil || b.inner == nil {
		return nil
	}
	return b.inner.ResizePixels(cols, rows, cellWidth, cellHeight)
}

func (b *broadcastInputConn) ClearConsole() error {
	if b == nil || b.inner == nil {
		return nil
	}
	return b.inner.ClearConsole()
}

func (b *broadcastInputConn) Close() error {
	if b == nil || b.inner == nil {
		return nil
	}
	return b.inner.Close()
}

func ensureTermColorEnv(env []string) []string {
	hasTerm := false
	hasColorTerm := false
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(k, "TERM") {
			hasTerm = true
		} else if strings.EqualFold(k, "COLORTERM") {
			hasColorTerm = true
		}
	}
	out := make([]string, 0, len(env)+2)
	out = append(out, env...)
	if !hasTerm {
		out = append(out, "TERM=xterm-256color")
	}
	if !hasColorTerm {
		out = append(out, "COLORTERM=truecolor")
	}
	return out
}

func (p *terminalPane) trackBracketedPaste(chunk []byte) {
	if p == nil || len(chunk) == 0 {
		return
	}
	p.pasteModes.Feed(chunk)
	p.bracketedMode.Store(p.pasteModes.BracketedPaste())
	p.kittyPasteMode.Store(p.pasteModes.KittyPasteEvents())
}

func (p *terminalPane) resetPasteModes() {
	if p == nil {
		return
	}
	p.pasteModes.Reset()
	p.bracketedMode.Store(false)
	p.kittyPasteMode.Store(false)
}
