package terminal

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	termkit "agent_deck/internal/drivers/terminal/kit"
)

// Ghostty's C API preserves prompts by default. zsh instead redraws the
// whole prompt on SIGWINCH; the final C leaves the initial screen unmarked.
const promptRedraw = "\x1b]133;A;redraw=1\a\x1b]133;C\a"

func zshEnvironment(env []string) ([]string, string, error) {
	dir, err := os.MkdirTemp("", "mygo-zsh-")
	if err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(filepath.Join(dir, ".zshenv"), []byte(zshIntegration), 0o600); err != nil {
		os.RemoveAll(dir)
		return nil, "", err
	}
	clean := make([]string, 0, len(env)+1)
	var original string
	var hadOriginal bool
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "ZDOTDIR="); ok {
			original, hadOriginal = value, true
		} else if !strings.HasPrefix(entry, "MYGO_TERMINAL_ZDOTDIR=") {
			clean = append(clean, entry)
		}
	}
	if hadOriginal {
		clean = append(clean, "MYGO_TERMINAL_ZDOTDIR="+original)
	}
	return append(clean, "ZDOTDIR="+dir), dir, nil
}

// Restore ZDOTDIR before sourcing any user configuration. Install hooks at
// the first precmd, after startup files and prompt themes have loaded. P10k
// emits its own markers when asked, including asynchronous prompt updates.
const zshIntegration = `if (( ${+MYGO_TERMINAL_ZDOTDIR} )); then
  export ZDOTDIR=$MYGO_TERMINAL_ZDOTDIR
  unset MYGO_TERMINAL_ZDOTDIR
else
  unset ZDOTDIR
fi
[[ ! -r ${ZDOTDIR-$HOME}/.zshenv ]] || source -- "${ZDOTDIR-$HOME}/.zshenv"
[[ -o interactive ]] || return

typeset -gi __p9k_force_term_shell_integration=1

_mygo_mark_prompt() {
  local code=$?
  emulate -L zsh
  if ! zle; then
    printf '\e]133;D;%d\a' $code
  fi
  [[ -o promptpercent ]] || return
  local start=$'%{\e]133;A;cl=line;redraw=1\a%}' input=$'%{\e]133;B\a%}'
  local continuation=$'%{\e]133;P;k=s\a%}'
  if [[ $PS1 != *$'\e]133;'* ]]; then
    PS1=$start${PS1//$'\n'/$'\n'$continuation}$input
  fi
  [[ $PS2 == *$'\e]133;'* ]] || PS2=$continuation$PS2$input
}
_mygo_command_start() {
  printf '\e]133;C\a'
}
_mygo_install_marks() {
  emulate -L zsh
  autoload -Uz add-zsh-hook
  add-zsh-hook -d precmd _mygo_install_marks
  add-zsh-hook precmd _mygo_mark_prompt
  add-zsh-hook preexec _mygo_command_start
  _mygo_mark_prompt
}
typeset -ga precmd_functions
precmd_functions+=(_mygo_install_marks)
`

// Track only OSC 133, across read boundaries. Other control strings are
// opaque and OSC payloads are bounded; a TUI's text must not mark a prompt.
type promptTracker struct {
	state                    byte
	body                     []byte
	length                   int
	atPrompt                 bool
	inputID, inputSeq        uint64
	inputVersion, generation uint64
	empty                    bool
}

func (p *promptTracker) feed(data []byte) {
	for _, b := range data {
		if b == 0x18 || b == 0x1a { // CAN / SUB
			p.state, p.length = 0, 0
			p.body = p.body[:0]
			continue
		}
		switch p.state {
		case 0:
			if b == 0x1b {
				p.state = 1
			} else if b >= 0x20 || b == '\n' || b == '\r' || b == '\t' {
				p.empty = false
			}
		case 6: // CSI
			if b >= 0x40 && b <= 0x7e {
				p.state = 0
			} else if b == 0x1b {
				p.state = 1
			}
		case 1:
			p.escape(b)
		case 2:
			p.length++
			switch b {
			case 7:
				p.finish()
				p.state = 0
			case 0x1b:
				p.state = 3
			default:
				if p.length <= 64 {
					p.body = append(p.body, b)
				}
			}
		case 3:
			if b == '\\' {
				p.finish()
				p.state = 0
			} else {
				p.escape(b) // ESC aborted the previous OSC.
			}
		case 4:
			if b == 0x1b {
				p.state = 5
			}
		case 5:
			if b == '\\' {
				p.state = 0
			} else if b != 0x1b {
				p.state = 4
			}
		}
	}
}

func (p *promptTracker) escape(b byte) {
	p.state = 0
	switch b {
	case '[':
		p.state = 6
	case ']':
		p.state, p.length, p.body = 2, 0, p.body[:0]
	case 'P', '_', '^', 'X': // DCS, APC, PM, SOS
		p.state = 4
	case 'c': // RIS
		p.empty = false
		p.atPrompt = false
	case 0x1b:
		p.state = 1
	}
}

func (p *promptTracker) finish() {
	if p.length > 64 {
		return
	}
	mark, ok := strings.CutPrefix(string(p.body), "133;")
	if !ok || mark == "" || len(mark) > 1 && mark[1] != ';' {
		return
	}
	p.empty = mark[0] == 'B'
	if p.empty {
		p.inputID++
	}
	switch mark[0] {
	case 'A', 'B', 'I', 'N', 'P':
		p.atPrompt = true
	case 'C', 'D':
		p.atPrompt = false
	}
}

const maxOSC633CommandBytes = 12288

var osc633Marker = []byte("\x1b]633;E;")

// osc633Parser streams raw PTY bytes to the VT parser while synchronizing
// OSC 633;E explicit command reports immediately before the subsequent OSC 133;C.
type osc633Parser struct {
	state    uint8 // 0=ground, 1=in633E, 2=in633E_sawESC
	tail     [7]byte
	tailLen  int
	buf      []byte
	overflow bool
}

func (o *osc633Parser) write(data []byte, writeVT func([]byte), onExplicit func(cmd string, suppressed bool)) {
	if len(data) == 0 {
		return
	}
	if o.state == 0 && o.tailLen == 0 && !bytes.Contains(data, osc633Marker) && !bytes.ContainsRune(data[max(0, len(data)-7):], 0x1b) {
		writeVT(data)
		return
	}
	segStart := 0
	i := 0
	for i < len(data) {
		switch o.state {
		case 0:
			// Check cross-chunk prefix match if a previous chunk ended with a partial "\x1b]633;E;".
			if o.tailLen > 0 {
				need := len(osc633Marker) - o.tailLen
				matched := 0
				for matched < need && i+matched < len(data) && data[i+matched] == osc633Marker[o.tailLen+matched] {
					matched++
				}
				if matched == need {
					i += matched
					o.tailLen = 0
					o.state = 1
					o.buf = o.buf[:0]
					o.overflow = false
					continue
				}
				if i+matched == len(data) {
					// Still a partial prefix spanning multiple tiny chunks.
					copy(o.tail[o.tailLen:], data[i:i+matched])
					o.tailLen += matched
					writeVT(data[segStart:])
					return
				}
				o.tailLen = 0
			}
			idx := bytes.Index(data[i:], osc633Marker)
			if idx >= 0 {
				end := i + idx + len(osc633Marker)
				i = end
				o.state = 1
				o.buf = o.buf[:0]
				o.overflow = false
				continue
			}
			// Record any trailing partial "\x1b]633;E;" prefix at the end of this chunk.
			rem := data[i:]
			maxPrefix := min(len(rem), len(osc633Marker)-1)
			for plen := maxPrefix; plen >= 1; plen-- {
				if bytes.Equal(rem[len(rem)-plen:], osc633Marker[:plen]) {
					o.tailLen = copy(o.tail[:], rem[len(rem)-plen:])
					break
				}
			}
			writeVT(data[segStart:])
			return

		case 1:
			b := data[i]
			i++
			switch b {
			case 0x07: // BEL terminator
				writeVT(data[segStart:i])
				segStart = i
				o.emit(onExplicit)
				o.state = 0
			case 0x1b:
				o.state = 2
			case 0x18, 0x1a: // CAN / SUB aborts OSC
				o.state = 0
				o.buf = o.buf[:0]
				o.overflow = false
			default:
				if len(o.buf) < maxOSC633CommandBytes {
					o.buf = append(o.buf, b)
				} else {
					o.overflow = true
				}
			}

		case 2:
			b := data[i]
			i++
			if b == '\\' { // ST terminator
				writeVT(data[segStart:i])
				segStart = i
				o.emit(onExplicit)
				o.state = 0
			} else {
				o.state = 0
				o.buf = o.buf[:0]
				o.overflow = false
			}
		}
	}
	if segStart < len(data) {
		writeVT(data[segStart:])
	}
}

func (o *osc633Parser) emit(onExplicit func(cmd string, suppressed bool)) {
	if onExplicit == nil {
		return
	}
	if o.overflow {
		onExplicit("", true)
		return
	}
	payload := o.buf
	if semi := bytes.IndexByte(payload, ';'); semi >= 0 {
		payload = payload[:semi]
	}
	if len(payload) == 0 {
		onExplicit("", true)
		return
	}
	cmd := termkit.UnescapeOSC633Value(payload)
	// 空值或带前导空白（遵循 HISTCONTROL=ignorespace 隐私约定）均标记为 suppressed，禁止捕获原始屏幕回显。
	if strings.TrimSpace(cmd) == "" || strings.TrimLeftFunc(cmd, func(r rune) bool { return r == ' ' || r == '\t' }) != cmd {
		onExplicit("", true)
		return
	}
	onExplicit(cmd, false)
}
