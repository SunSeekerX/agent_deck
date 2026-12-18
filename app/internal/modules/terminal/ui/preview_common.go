package ui

import (
	"io"
	"os"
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
	OnInputWrite        func(b []byte, rootPID int)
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
	if p.cmdTracker != nil {
		p.cmdTracker.NoteOutput(chunk)
	}
}

func (p *terminalPane) resetPasteModes() {
	if p == nil {
		return
	}
	p.cmdTracker.Reset()
	p.pasteModes.Reset()
	p.bracketedMode.Store(false)
	p.kittyPasteMode.Store(false)
}

func (p *terminalPane) setActiveSeedPath(path string) {
	if p == nil {
		return
	}
	p.seedMu.Lock()
	prev := p.activeSeedPath
	p.activeSeedPath = path
	p.seedMu.Unlock()
	if prev != "" && prev != path {
		_ = os.Remove(prev)
		_ = os.Remove(prev + ".zsh")
	}
}

func (p *terminalPane) currentSeedCleanup() func() {
	if p == nil {
		return nil
	}
	p.seedMu.Lock()
	path := p.activeSeedPath
	p.seedMu.Unlock()
	if path == "" {
		return nil
	}
	return func() { p.cleanupSeedFile(path) }
}

func (p *terminalPane) cleanupActiveSeedFile() { p.cleanupSeedFile("") }
func (p *terminalPane) cleanupSeedFile(expected string) {
	if p == nil {
		return
	}
	p.seedMu.Lock()
	prev := p.activeSeedPath
	if expected != "" && prev != expected {
		p.seedMu.Unlock()
		return
	}
	p.activeSeedPath = ""
	p.seedMu.Unlock()
	if prev != "" {
		_ = os.Remove(prev)
		_ = os.Remove(prev + ".zsh")
	}
}

func (b *broadcastInputConn) InputGeneration() uint64 { return b.inner.InputGeneration() }
func (b *broadcastInputConn) WriteHistory(generation uint64, prepare func() []byte) bool {
	return b.inner.WriteHistory(generation, prepare)
}

func (b *broadcastInputConn) InputVersion() uint64 { return b.inner.InputVersion() }
