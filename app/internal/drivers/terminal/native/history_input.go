package terminal

import (
	"strings"

	termkit "agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/drivers/terminal/native/internal/vt"
)

type historyConnection interface {
	InputGeneration() uint64
	InputVersion() uint64
	WriteHistory(uint64, func() []byte) bool
}

// HistoryInput binds one operation to the empty prompt observed on opening the picker.
type HistoryInput struct {
	term                         *Terminal
	cmd                          *termkit.CmdLineInputTracker
	rootPID                      func() int
	generation, prompt, inputSeq uint64
	inputVersion                 uint64
}

func (t *Terminal) HistoryInput(cmd *termkit.CmdLineInputTracker, rootPID func() int) HistoryInput {
	if t == nil {
		return HistoryInput{}
	}
	in := HistoryInput{term: t, cmd: cmd, rootPID: rootPID, generation: 1}
	if c, ok := t.src.(historyConnection); ok {
		in.generation = c.InputGeneration()
		in.inputVersion = c.InputVersion()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.in.mu.Lock()
	defer t.in.mu.Unlock()
	in.inputSeq = t.in.userSeq
	if cmd != nil {
		in.prompt = cmd.PromptID()
	} else if t.prompt.empty && t.prompt.inputSeq == in.inputSeq {
		in.prompt = t.prompt.inputID
	}
	if !in.readyLocked() {
		return HistoryInput{}
	}
	return in
}

func (in HistoryInput) readyLocked() bool {
	t := in.term
	if in.prompt == 0 || in.generation == 0 || t.term == nil || t.closed || t.in.closed || t.term.AltScreen() || t.in.userSeq != in.inputSeq {
		return false
	}
	if c, ok := t.src.(historyConnection); ok {
		if c.InputVersion() != in.inputVersion || c.InputGeneration() != in.generation {
			return false
		}
		if in.cmd == nil && (in.inputVersion != t.prompt.inputVersion || in.generation != t.prompt.generation) {
			return false
		}
	}
	if in.cmd != nil {
		return in.cmd.PromptID() == in.prompt
	}
	return t.prompt.empty && t.prompt.state == 0 && t.prompt.inputID == in.prompt && t.prompt.inputSeq == in.inputSeq
}

func (in HistoryInput) Ready(t *Terminal) bool {
	if t == nil || t != in.term {
		return false
	}
	if c, ok := t.src.(historyConnection); ok && c.InputGeneration() != in.generation {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.in.mu.Lock()
	defer t.in.mu.Unlock()
	return in.readyLocked()
}

func (in HistoryInput) Bracketed() bool {
	t := in.term
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.term != nil && t.term.Mode(vt.ModeBracketedPaste)
}

// Send goes through the terminal's ordered input queue. A changed prompt, a
// replacement PTY or loss of bracketed paste cancels the write at dispatch.
func (in HistoryInput) Send(command string, execute bool, done func(bool)) bool {
	t := in.term
	if t == nil || termkit.IsSensitiveCommand(command) || strings.ContainsRune(command, '\t') {
		return false
	}
	prepare := func() []byte {
		if in.rootPID != nil && termkit.ProcessHasActiveChild(in.rootPID()) {
			return nil
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		t.in.mu.Lock()
		defer t.in.mu.Unlock()
		if !in.readyLocked() {
			return nil
		}
		wire := termkit.NormalizePasteForTerminalInput(command)
		wire = strings.TrimRight(wire, "\r\n")
		if wire == "" {
			return nil
		}
		multi := strings.ContainsAny(wire, "\r\n")
		if !execute || multi {
			if t.term.Mode(vt.ModeBracketedPaste) {
				wire = "\x1b[200~" + wire + "\x1b[201~"
			} else if multi {
				return nil
			}
		}
		if execute {
			wire += "\r"
		}
		t.in.userSeq++
		return []byte(wire)
	}
	t.in.mu.Lock()
	defer t.in.mu.Unlock()
	if t.in.closed || t.in.userSeq != in.inputSeq {
		return false
	}
	t.in.init()
	t.in.queue = append(t.in.queue, queued{cancel: func() {
		if done != nil {
			done(false)
		}
	}, done: func() {
		ok := false
		if c, bound := t.src.(historyConnection); bound {
			ok = c.WriteHistory(in.generation, prepare)
		} else if data := prepare(); len(data) > 0 && t.src != nil {
			n, err := t.src.Write(data)
			ok = err == nil && n == len(data)
		}
		if done != nil {
			done(ok)
		}
	}})
	t.in.cond.Signal()
	return true
}
