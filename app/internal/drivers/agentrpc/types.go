package agentrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	envscan "agent_deck/internal/core/env"
)

type HarnessKind string

const (
	HarnessAGY   HarnessKind = "antigravity_cli"
	HarnessCodex HarnessKind = "codex"
)

type InteractionKind string

const (
	InteractionApproval InteractionKind = "approval"
	InteractionQuestion InteractionKind = "question"
)

type InteractionOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Kind        string `json:"kind,omitempty"` // allow_once | reject_once | choice
}

type InteractionQuestionItem struct {
	ID            string              `json:"id"`
	Header        string              `json:"header,omitempty"`
	Question      string              `json:"question"`
	Options       []InteractionOption `json:"options,omitempty"`
	MultiSelect   bool                `json:"multiSelect,omitempty"`
	AllowFreeText bool                `json:"allowFreeText,omitempty"`
}

type InteractionAnswer struct {
	OptionID  string   `json:"optionId,omitempty"`
	OptionIDs []string `json:"optionIds,omitempty"`
	Text      string   `json:"text,omitempty"`
}

type InteractionRequest struct {
	ID            string                `json:"id"`
	Kind          InteractionKind       `json:"kind"`
	Title         string                `json:"title"`
	Description   string                `json:"description,omitempty"`
	ToolName      string                `json:"toolName,omitempty"`
	Warning       string                `json:"warning,omitempty"`
	Options       []InteractionOption   `json:"options,omitempty"`
	Questions     []InteractionQuestionItem `json:"questions,omitempty"`
	MultiSelect   bool                  `json:"multiSelect,omitempty"`
	AllowFreeText bool                  `json:"allowFreeText,omitempty"`
}

type InteractionReply struct {
	RequestID string                       `json:"requestId,omitempty"`
	OptionID  string                       `json:"optionId,omitempty"`
	OptionIDs []string                     `json:"optionIds,omitempty"`
	Text      string                       `json:"text,omitempty"`
	Approved  bool                         `json:"approved,omitempty"`
	Answers   map[string]InteractionAnswer `json:"answers,omitempty"`
}

type EventKind string

const (
	EventSessionReady       EventKind = "session_ready"
	EventTurnStarted        EventKind = "turn_started"
	EventTextDelta          EventKind = "text_delta"
	EventThinkingDelta      EventKind = "thinking_delta"
	EventToolStart          EventKind = "tool_start"
	EventToolUpdate         EventKind = "tool_update"
	EventToolDone           EventKind = "tool_done"
	EventPlanUpdate         EventKind = "plan_update"
	EventInteractionRequest EventKind = "interaction_request"
	EventUsage              EventKind = "usage"
	EventRateLimit          EventKind = "rate_limit"
	EventTurnDone           EventKind = "turn_done"
	EventError              EventKind = "error"
)

type Event struct {
	Kind         EventKind           `json:"kind"`
	TurnID       string              `json:"turnId,omitempty"`
	SessionID    string              `json:"sessionId,omitempty"`
	Text         string              `json:"text,omitempty"`
	ToolID       string              `json:"toolId,omitempty"`
	ToolName     string              `json:"toolName,omitempty"`
	ToolInput    string              `json:"toolInput,omitempty"`
	ToolOutput   string              `json:"toolOutput,omitempty"`
	ToolStatus   string              `json:"toolStatus,omitempty"`
	Interaction  *InteractionRequest `json:"interaction,omitempty"`
	InputTokens  int64               `json:"inputTokens,omitempty"`
	OutputTokens int64               `json:"outputTokens,omitempty"`
	ErrorCode    string              `json:"errorCode,omitempty"`
	ErrorMsg     string              `json:"errorMsg,omitempty"`
	StopReason   string              `json:"stopReason,omitempty"`
	At           time.Time           `json:"at"`
}

type LaunchOptions struct {
	Harness         HarnessKind
	Env             envscan.Environment
	BinaryPath      string
	WorkDir         string
	ResumeSessionID string
	Model           string
	Effort          string
	Mode            string
	ReadOnly        bool
	SystemPrompt    string
	GatewayURL      string
	GatewayWire     string
	GatewayModels   string
	ExtraEnv        map[string]string
}

type PromptOptions struct {
	Text         string
	OutputSchema json.RawMessage
	Steer        bool
}

type DiscoveredRuntime struct {
	Harness    HarnessKind         `json:"harness"`
	Env        envscan.Environment `json:"env"`
	BinaryPath string              `json:"binaryPath"`
	Available  bool                `json:"available"`
}

type SessionClient interface {
	Start(ctx context.Context) (nativeSessionID string, err error)
	SendPrompt(ctx context.Context, opts PromptOptions) (turnID string, err error)
	CancelTurn(ctx context.Context) error
	ReplyInteraction(ctx context.Context, reqID string, reply InteractionReply) error
	Events() <-chan Event
	NativeSessionID() string
	Env() envscan.Environment
	Harness() HarnessKind
	Close() error
}

type AGYTrajectoryDiag struct {
	ConversationID string
	Is429Locked    bool
	QuotaExhausted bool
	LastError      string
	LastResponse   string
}

// OpenSession creates a bidirectional JSON-RPC session client for the requested harness.
// Call Start(ctx) on the returned SessionClient to spawn the subprocess and complete handshake.
func OpenSession(opts LaunchOptions) (SessionClient, error) {
	switch opts.Harness {
	case HarnessAGY:
		return newAGYSession(opts), nil
	case HarnessCodex:
		return newCodexSession(opts), nil
	default:
		return nil, fmt.Errorf("agentrpc: unsupported harness %q", opts.Harness)
	}
}

var knownSlashCommands = map[string]struct{}{
	"goal":        {},
	"plan":        {},
	"review":      {},
	"compact":     {},
	"resume":      {},
	"model":       {},
	"effort":      {},
	"clear":       {},
	"new":         {},
	"reset":       {},
	"help":        {},
	"init":        {},
	"status":      {},
	"exit":        {},
	"quit":        {},
	"undo":        {},
	"rewind":      {},
	"mcp":         {},
	"skills":      {},
	"agents":      {},
	"memory":      {},
	"fast":        {},
	"mode":        {},
	"permissions": {},
	"diff":        {},
	"fork":        {},
	"swarm":       {},
}

// DisarmQuotedSlashCommands inserts a word-joiner (\u2060) immediately after '/'
// for leading or inline known CLI slash command tokens (such as /goal, /plan,
// /review, /compact, /resume, /model, /effort, /clear) while preserving URLs
// and filesystem paths intact.
func DisarmQuotedSlashCommands(text string) string {
	if !strings.ContainsRune(text, '/') {
		return text
	}
	var out strings.Builder
	lastCopied := 0
	for i := 0; i < len(text); i++ {
		if text[i] != '/' {
			continue
		}
		if i > 0 {
			prevRune, _ := utf8.DecodeLastRuneInString(text[:i])
			if !isSlashCommandPrevBoundary(prevRune) {
				continue
			}
		}
		start := i + 1
		end := start
		for end < len(text) && isASCIIWordByte(text[end]) {
			end++
		}
		if end == start {
			continue
		}
		if end < len(text) {
			next := text[end]
			if next == '/' || next == '-' || next == '_' || isASCIIAlphaNum(next) {
				continue
			}
		}
		tokenLower := strings.ToLower(text[start:end])
		if _, ok := knownSlashCommands[tokenLower]; !ok {
			continue
		}
		if out.Len() == 0 {
			out.Grow(len(text) + 16)
		}
		out.WriteString(text[lastCopied : i+1])
		out.WriteString("\u2060")
		lastCopied = i + 1
	}
	if out.Len() == 0 {
		return text
	}
	out.WriteString(text[lastCopied:])
	return out.String()
}

func isSlashCommandPrevBoundary(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '>', '"', '\'', '`', '(', '[', '{', ':', ',', ';', '（', '「', '『', '“', '‘':
		return true
	default:
		return false
	}
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isASCIIWordByte(b byte) bool {
	return isASCIIAlphaNum(b) || b == '_' || b == '-'
}

// eventQueue relays events in strict FIFO order without ever blocking the RPC read loop.
type eventQueue struct {
	mu      sync.Mutex
	items   []Event
	closed  bool
	aborted bool
	wake    chan struct{}
	abort   chan struct{}
	done    chan struct{}
	out     chan Event
}

func newEventQueue() *eventQueue {
	q := &eventQueue{
		wake:  make(chan struct{}, 1),
		abort: make(chan struct{}),
		done:  make(chan struct{}),
		out:   make(chan Event, 64),
	}
	go q.run()
	return q
}

func (q *eventQueue) ch() <-chan Event { return q.out }

func (q *eventQueue) emit(ev Event) {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	q.mu.Lock()
	if q.closed || q.aborted {
		q.mu.Unlock()
		return
	}
	q.items = append(q.items, ev)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// closeAbort immediately stops delivery (preventing goroutine leaks if no consumer drains Events()).
func (q *eventQueue) closeAbort() {
	q.mu.Lock()
	if !q.aborted {
		q.aborted = true
		q.closed = true
		close(q.abort)
	}
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	<-q.done
}

func (q *eventQueue) run() {
	defer close(q.done)
	defer close(q.out)
	for {
		q.mu.Lock()
		if q.aborted {
			q.items = nil
			q.mu.Unlock()
			return
		}
		if len(q.items) == 0 {
			done := q.closed
			q.mu.Unlock()
			if done {
				return
			}
			select {
			case <-q.wake:
				continue
			case <-q.abort:
				return
			}
		}
		ev := q.items[0]
		q.items[0] = Event{}
		q.items = q.items[1:]
		if len(q.items) == 0 {
			q.items = nil
		}
		q.mu.Unlock()

		select {
		case q.out <- ev:
		case <-q.abort:
			return
		}
	}
}

// stderrRing captures the trailing bytes of process stderr without unbounded memory growth.
type stderrRing struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func newStderrRing(limit int) *stderrRing {
	if limit <= 0 {
		limit = 8192
	}
	return &stderrRing{limit: limit}
}

func (r *stderrRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(p)
	if n >= r.limit {
		r.buf = append(r.buf[:0], p[n-r.limit:]...)
		return n, nil
	}
	total := len(r.buf) + n
	if total > r.limit {
		drop := total - r.limit
		copy(r.buf, r.buf[drop:])
		r.buf = r.buf[:len(r.buf)-drop]
	}
	r.buf = append(r.buf, p...)
	return n, nil
}

func (r *stderrRing) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.TrimSpace(string(r.buf))
}

func wslUserFromEnv(env envscan.Environment) string {
	if _, unixHome, ok := envscan.ToWSLUnixPath(env.HomeDir); ok {
		clean := path.Clean(unixHome)
		if clean == "/root" {
			return "root"
		}
		if strings.HasPrefix(clean, "/home/") {
			rest := strings.TrimPrefix(clean, "/home/")
			if idx := strings.IndexByte(rest, '/'); idx >= 0 {
				rest = rest[:idx]
			}
			if rest != "" && rest != "." && rest != ".." {
				return rest
			}
		}
	}
	parts := strings.Split(strings.TrimSpace(env.ID), ":")
	if len(parts) >= 3 && strings.EqualFold(parts[0], "wsl") {
		user := strings.TrimSpace(parts[len(parts)-1])
		if user != "" && !strings.ContainsAny(user, "/\\ \t\r\n") {
			return user
		}
	}
	return ""
}

func isValidEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if i == 0 {
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_') {
				return false
			}
			continue
		}
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

// buildWSLProcessArgs builds the argv passed to wsl.exe for running bin inside env.
// extraEnv entries are applied via /usr/bin/env as literal argv strings (never interpolated into shell code),
// and bin/args are passed via "$@" so arbitrary characters in prompts/config values remain intact.
func buildWSLProcessArgs(env envscan.Environment, unixDir, bin string, args []string, extraEnv map[string]string) ([]string, error) {
	distro := strings.TrimSpace(env.Distro)
	if distro == "" {
		return nil, fmt.Errorf("agentrpc: WSL environment missing distro name")
	}
	if strings.TrimSpace(unixDir) == "" {
		unixDir = "~"
	}
	wslArgs := []string{"-d", distro}
	if user := wslUserFromEnv(env); user != "" {
		wslArgs = append(wslArgs, "-u", user)
	}
	wslArgs = append(wslArgs, "--cd", unixDir, "-e")

	var envPairs []string
	if len(extraEnv) > 0 {
		keys := make([]string, 0, len(extraEnv))
		for k := range extraEnv {
			if isValidEnvKey(k) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := extraEnv[k]
			if strings.ContainsRune(v, '\x00') {
				continue
			}
			envPairs = append(envPairs, k+"="+v)
		}
	}

	execTarget := make([]string, 0, len(envPairs)+len(args)+2)
	if len(envPairs) > 0 {
		execTarget = append(execTarget, "/usr/bin/env")
		execTarget = append(execTarget, envPairs...)
	}
	execTarget = append(execTarget, bin)
	execTarget = append(execTarget, args...)

	if strings.HasPrefix(bin, "/") {
		// Prepend bin's own directory (so nvm node sits on PATH for #!/usr/bin/env node shims)
		// without invoking a login shell that might emit profile text to stdout.
		binDir := path.Dir(bin)
		wslArgs = append(wslArgs,
			"/bin/sh", "-c",
			`export PATH="$1:$HOME/.local/bin:$HOME/.gemini/antigravity-cli/bin:/usr/local/bin:$PATH"; shift; exec "$@"`,
			"_", binDir,
		)
		wslArgs = append(wslArgs, execTarget...)
	} else {
		// Relative command name: use login shell to inherit user's PATH (nvm, cargo, local bin).
		wslArgs = append(wslArgs,
			"/bin/sh", "-lc",
			`export PATH="$HOME/.local/bin:$HOME/.gemini/antigravity-cli/bin:/usr/local/bin:$PATH"; exec "$@"`,
			"_",
		)
		wslArgs = append(wslArgs, execTarget...)
	}
	return wslArgs, nil
}

func effectiveEnv(env envscan.Environment) envscan.Environment {
	if env.Kind != "" {
		return env
	}
	switch runtime.GOOS {
	case "windows":
		env.Kind = envscan.KindWindows
	case "darwin":
		env.Kind = envscan.KindDarwin
	default:
		env.Kind = envscan.KindLinux
	}
	return env
}

func canonicalReqID(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	return string(trimmed)
}

func compactJSONString(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case json.RawMessage:
		tr := bytes.TrimSpace(t)
		if len(tr) == 0 || bytes.Equal(tr, []byte("null")) {
			return ""
		}
		var s string
		if json.Unmarshal(tr, &s) == nil {
			return s
		}
		return string(tr)
	default:
		b, err := json.Marshal(v)
		if err != nil || bytes.Equal(b, []byte("null")) {
			return ""
		}
		return string(b)
	}
}
