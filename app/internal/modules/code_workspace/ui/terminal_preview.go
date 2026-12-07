package ui

import (
	"bytes"
	"os"
	"strings"
	"sync"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"github.com/egoist/mygo/plugins/terminal"
)

const terminalPreviewBytes = 4096

var (
	seqBracketedPasteOn  = []byte("\x1b[?2004h")
	seqBracketedPasteOff = []byte("\x1b[?2004l")
)

type embeddedPTYAttachConfig struct {
	SessionGUID       string
	ProfileID         string
	ExtraEnv          map[string]string
	ReloadEnv         bool
	IsWSL             bool
	ResolveDir        func() string
	FormatExitBanner  func(exitCode int) string
	OnProcessExit     func(exitCode int)
	OnReadOnlyBlocked func()
	StreamCallbacks   termkit.StreamCallbacks
	CommandHistory    *termkit.CommandHistoryRing
}

// terminalOutputPreview retains only the rolling tail of PTY output so preview cost is O(1).
type terminalOutputPreview struct {
	mu   sync.Mutex
	tail []byte
}

func (p *terminalOutputPreview) Write(data []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(data) >= terminalPreviewBytes {
		p.tail = append(p.tail[:0], data[len(data)-terminalPreviewBytes:]...)
		return
	}
	if excess := len(p.tail) + len(data) - terminalPreviewBytes; excess > 0 {
		copy(p.tail, p.tail[excess:])
		p.tail = p.tail[:len(p.tail)-excess]
	}
	p.tail = append(p.tail, data...)
}

func (p *terminalOutputPreview) Text() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	start := 0
	for start < len(p.tail) && p.tail[start]&0xc0 == 0x80 {
		start++
	}
	return string(p.tail[start:])
}

func (p *embeddedTermPane) clearTerminalScreen() bool {
	if p == nil || p.Term == nil || !p.Term.ClearScreen() {
		return false
	}
	if p.ScrollbarTracker != nil {
		p.ScrollbarTracker.ObserveClearScreen()
	}
	if p.ClearConsole != nil {
		p.ClearConsole()
	}
	return true
}

func (p *embeddedTermPane) clearTerminalScrollback() bool {
	if p == nil || p.Term == nil {
		return false
	}
	if p.ScrollbarTracker != nil {
		p.ScrollbarTracker.ObserveClear()
	}
	p.Term.ClearScrollback()
	return true
}

func (p *embeddedTermPane) updateBracketedPasteMode(chunk []byte) {
	if p == nil || len(chunk) == 0 {
		return
	}
	onIdx := bytes.LastIndex(chunk, seqBracketedPasteOn)
	offIdx := bytes.LastIndex(chunk, seqBracketedPasteOff)
	if onIdx < 0 && offIdx < 0 {
		return
	}
	p.bracketedPaste.Store(onIdx > offIdx)
}

func (p *embeddedTermPane) isBracketedPasteActive() bool {
	if p == nil {
		return false
	}
	return p.bracketedPaste.Load()
}

// buildEmbeddedPTYEnv builds a deduplicated environment block with optional 4-layer Windows Registry reload,
// TERM/COLORTERM defaults, and WT_SESSION/WT_PROFILE_ID/WSLENV injection.
func buildEmbeddedPTYEnv(specEnv []string, sessionGUID, profileID string, extra map[string]string, reloadEnv bool) []string {
	var base []string
	if reloadEnv {
		base = termkit.RegenerateWindowsEnvironment()
	} else {
		base = os.Environ()
	}
	base = ensureDefaultTermEnv(base)
	if len(specEnv) > 0 {
		base = append(base, specEnv...)
	}
	return termkit.InjectTerminalSessionEnv(base, sessionGUID, profileID, extra)
}

func ensureDefaultTermEnv(env []string) []string {
	hasTerm := false
	hasColorTerm := false
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok {
			if strings.EqualFold(k, "TERM") {
				hasTerm = true
			} else if strings.EqualFold(k, "COLORTERM") {
				hasColorTerm = true
			}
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

func attachTerminalNotifySniffer(opts *terminal.Options, onNotify func(title, body string)) {
	if opts == nil || opts.Conn == nil || onNotify == nil {
		return
	}
	opts.Conn = termkit.WrapNotifySniffConn(opts.Conn, onNotify)
}
