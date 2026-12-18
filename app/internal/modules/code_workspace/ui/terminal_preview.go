package ui

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native"
)

const terminalPreviewBytes = 4096

type embeddedPTYAttachConfig struct {
	SessionGUID       string
	ProfileID         string
	ExtraEnv          map[string]string
	EnvBuilder        func() []string
	ReloadEnv         bool
	IsWSL             bool
	ResolveDir        func() string
	FormatExitBanner  func(exitCode int) string
	OnProcessExit     func(exitCode int)
	OnReadOnlyBlocked func()
	OnInputWrite      func(b []byte, rootPID int)
	StreamCallbacks   termkit.StreamCallbacks
	CommandHistory    *termkit.CommandHistoryRing
}

// terminalOutputPreview retains only the rolling tail of PTY output so preview cost is O(1).
type terminalOutputPreview struct {
	historyFilter termkit.HistoryPreviewFilter
	mu            sync.Mutex
	tail          []byte
	seq           atomic.Uint64
}

func (p *terminalOutputPreview) Write(data []byte) {
	if len(data) == 0 {
		return
	}
	p.mu.Lock()

	data = p.historyFilter.Feed(data)
	defer p.mu.Unlock()
	if len(data) >= terminalPreviewBytes {
		p.tail = append(p.tail[:0], data[len(data)-terminalPreviewBytes:]...)
		p.seq.Add(1)
		return
	}
	if excess := len(p.tail) + len(data) - terminalPreviewBytes; excess > 0 {
		copy(p.tail, p.tail[excess:])
		p.tail = p.tail[:len(p.tail)-excess]
	}
	p.tail = append(p.tail, data...)
	p.seq.Add(1)
}

func (p *terminalOutputPreview) Seq() uint64 {
	if p == nil {
		return 0
	}
	return p.seq.Load()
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
	p.pasteModes.Feed(chunk)
	p.bracketedPaste.Store(p.pasteModes.BracketedPaste())
	p.kittyPasteMode.Store(p.pasteModes.KittyPasteEvents())
	if p.cmdTracker != nil {
		p.cmdTracker.NoteOutput(chunk)
	}
}

func (p *embeddedTermPane) resetPasteModes() {
	if p == nil {
		return
	}
	p.cmdTracker.Reset()
	p.pasteModes.Reset()
	p.bracketedPaste.Store(false)
	p.kittyPasteMode.Store(false)
}

func (p *embeddedTermPane) setActiveSeedPath(path string) {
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

func (p *embeddedTermPane) currentSeedCleanup() func() {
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

func (p *embeddedTermPane) cleanupActiveSeedFile() { p.cleanupSeedFile("") }
func (p *embeddedTermPane) cleanupSeedFile(expected string) {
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
