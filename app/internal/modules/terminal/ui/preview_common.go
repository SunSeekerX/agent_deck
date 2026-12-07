package ui

import (
	"bytes"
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

func (b *broadcastInputConn) Resize(cols, rows int) error {
	if b == nil || b.inner == nil {
		return nil
	}
	return b.inner.Resize(cols, rows)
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

var (
	seqBracketedPasteOn  = []byte("\x1b[?2004h")
	seqBracketedPasteOff = []byte("\x1b[?2004l")
	seqSoftResetDECSTR   = []byte("\x1b[!p")
)

func (p *terminalPane) trackBracketedPaste(chunk []byte) {
	if p == nil || len(chunk) == 0 {
		return
	}
	p.bracketedMu.Lock()
	defer p.bracketedMu.Unlock()

	// 1. Scan chunk directly in-place first: all three target sequences start with a unique
	//    0x1b and cannot overlap, so any full match inside chunk strictly supersedes any
	//    earlier cross-boundary match.
	idxOn, idxOff := -1, -1
	if bytes.IndexByte(chunk, 0x1b) >= 0 {
		idxOn = bytes.LastIndex(chunk, seqBracketedPasteOn)
		idxOff = bytes.LastIndex(chunk, seqBracketedPasteOff)
		if idxReset := bytes.LastIndex(chunk, seqSoftResetDECSTR); idxReset > idxOff {
			idxOff = idxReset
		}
	}
	if idxOn >= 0 || idxOff >= 0 {
		p.bracketedMode.Store(idxOn > idxOff)
	} else if tailLen := int(p.bracketedTailLen); tailLen > 0 {
		// 2. Check the boundary window: up to 8-byte previous tail + up to first 8 bytes of chunk
		//    in a stack [16]byte buffer (max target sequence length is 8 bytes).
		if bytes.IndexByte(p.bracketedTail[:tailLen], 0x1b) >= 0 {
			var boundary [16]byte
			copy(boundary[:tailLen], p.bracketedTail[:tailLen])
			headLen := len(chunk)
			if headLen > 8 {
				headLen = 8
			}
			copy(boundary[tailLen:tailLen+headLen], chunk[:headLen])
			win := boundary[:tailLen+headLen]

			bOn := bytes.LastIndex(win, seqBracketedPasteOn)
			if bOn >= 0 && bOn+len(seqBracketedPasteOn) <= tailLen {
				bOn = -1
			}
			bOff := bytes.LastIndex(win, seqBracketedPasteOff)
			if bOff >= 0 && bOff+len(seqBracketedPasteOff) <= tailLen {
				bOff = -1
			}
			bReset := bytes.LastIndex(win, seqSoftResetDECSTR)
			if bReset >= 0 && bReset+len(seqSoftResetDECSTR) <= tailLen {
				bReset = -1
			}
			if bReset > bOff {
				bOff = bReset
			}
			if bOn >= 0 || bOff >= 0 {
				p.bracketedMode.Store(bOn > bOff)
			}
		}
	}

	// 3. Maintain rolling 8-byte tail in-place with zero heap allocations.
	const keepTail = 8
	if len(chunk) >= keepTail {
		copy(p.bracketedTail[:], chunk[len(chunk)-keepTail:])
		p.bracketedTailLen = keepTail
		return
	}
	tailLen := int(p.bracketedTailLen)
	total := tailLen + len(chunk)
	if total <= keepTail {
		copy(p.bracketedTail[tailLen:], chunk)
		p.bracketedTailLen = uint8(total)
		return
	}
	drop := total - keepTail
	copy(p.bracketedTail[:], p.bracketedTail[drop:tailLen])
	copy(p.bracketedTail[tailLen-drop:], chunk)
	p.bracketedTailLen = keepTail
}
