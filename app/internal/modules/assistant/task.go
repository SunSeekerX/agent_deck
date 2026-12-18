// Package assistant owns user-approved jobs and their delivery receipts.
// Model output is always data. A model cannot change the job's authority.
package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"agent_deck/internal/drivers/protocols/inference"
)

type Phase string

const (
	Queued      Phase = "queued"
	Collecting  Phase = "collecting"
	Writing     Phase = "writing"
	Checking    Phase = "checking"
	Review      Phase = "review"
	Grace       Phase = "grace"
	Applying    Phase = "applying"
	Done        Phase = "done"
	Canceled    Phase = "canceled"
	Failed      Phase = "failed"
	Interrupted Phase = "interrupted"
	Uncertain   Phase = "uncertain"
	Reversing   Phase = "reversing"
	Undone      Phase = "undone"
)

func (p Phase) Busy() bool {
	switch p {
	case Queued, Collecting, Writing, Checking, Grace, Applying, Reversing:
		return true
	}
	return false
}

type Channel string

const (
	Draft    Channel = ""
	Organize Channel = "organize"
	Submit   Channel = "submit"
	Webhook  Channel = "webhook"
	WeCom    Channel = "wecom"
	Feishu   Channel = "feishu"
	DingTalk Channel = "dingtalk"
	SMTP     Channel = "smtp"
)

type Delivery struct {
	Channel  Channel
	Address  string // Complete webhook URL, or a single email recipient.
	Server   string // SMTP host:port, TLS required.
	Account  string
	Password string
	Secret   string // Optional Feishu / DingTalk signing key.
}

type Web struct {
	URL    string
	Link   string // Exact visible link text, one navigation.
	Fields string // One name=value per line. Filled by the user only.
}

// Prior contains only completed, visible turns, never credentials, file contents
// or delivery instructions. Tasks promoted from chat own a fixed copy.
type Exchange struct{ Question, Reply string }

type Request struct {
	ScheduledTools      []ScheduledTool `json:",omitempty"`
	followUpID          string
	OriginReply         string // A link for status display only. No permission is inherited.
	OriginProposalID    string `json:",omitempty"` // Idempotency key for schedule proposal confirmation.
	Prior               []Exchange
	Chat                bool
	UseHarness          bool `json:",omitempty"` // Explicitly execute scheduled/service task through native Agent Harness.
	AllowModelSwitch    bool `json:"-"`          // Explicit caller opt-in to switch Engine on an existing conversation.
	Instruction         string
	Paths               []string
	ImagePaths          []string `json:",omitempty"`
	Web                 Web
	Engine              string
	Reviewer            string
	Language            string
	Delivery            Delivery
	WorkDir             string           `json:",omitempty"`
	PermissionMode      PermissionMode   `json:",omitempty"`
	Reasoning           ReasoningLevel   `json:",omitempty"`
	AllowCLIDelegate    bool             `json:",omitempty"`
	PlanMode            bool             `json:",omitempty"`
	SkillSlug           string           `json:",omitempty"`
	SkillContent        string           `json:"-"`
	DisableAutoCompact  bool             `json:",omitempty"`
	DisableProjectRules bool             `json:",omitempty"`
	DisableMemory       bool             `json:",omitempty"`
	DisableMCPBridge    bool             `json:",omitempty"`
	DisableHooks        bool             `json:",omitempty"`
	SystemPrompt        string           `json:",omitempty"`
	MaxSteps            int              `json:",omitempty"`
	ContextTurns        int              `json:",omitempty"`
	DisabledToolGroups  []string         `json:",omitempty"`
	DisabledTools       []string         `json:",omitempty"`
	CustomTools         []CustomToolSpec `json:",omitempty"`
}

// WithExecution applies today's execution choices without copying an unrelated
// draft, changing the destination model or granting a model switch.
func (q Request) WithExecution(current Request) Request {
	q.PermissionMode = current.PermissionMode
	q.WorkDir = strings.TrimSpace(current.WorkDir)
	q.Reviewer = strings.TrimSpace(current.Reviewer)
	q.Reasoning = current.Reasoning
	q.PlanMode = current.PlanMode
	q.AllowCLIDelegate = current.AllowCLIDelegate
	q.DisableAutoCompact = current.DisableAutoCompact
	q.DisableProjectRules = current.DisableProjectRules
	q.DisableMemory = current.DisableMemory
	q.DisableMCPBridge = current.DisableMCPBridge
	q.DisableHooks = current.DisableHooks
	q.SystemPrompt = current.SystemPrompt
	q.MaxSteps = current.MaxSteps
	q.ContextTurns = current.ContextTurns
	q.DisabledToolGroups = slices.Clone(current.DisabledToolGroups)
	q.DisabledTools = slices.Clone(current.DisabledTools)
	q.CustomTools = cloneCustomTools(current.CustomTools)
	q.ScheduledTools = slices.Clone(current.ScheduledTools)
	return q
}
func (q Request) clone() Request {
	q.Paths = slices.Clone(q.Paths)
	q.ImagePaths = slices.Clone(q.ImagePaths)
	q.Prior = slices.Clone(q.Prior)
	q.DisabledToolGroups = slices.Clone(q.DisabledToolGroups)
	q.DisabledTools = slices.Clone(q.DisabledTools)
	q.CustomTools = cloneCustomTools(q.CustomTools)
	q.ScheduledTools = slices.Clone(q.ScheduledTools)
	return q
}

type Schedule struct {
	Repeat       string // daily, weekdays, weekly, monthly
	Hour, Minute int
	Day          int // weekday (0..6) or day of month
}

func (s Schedule) Valid() bool {
	if s.Hour < 0 || s.Hour > 23 || s.Minute < 0 || s.Minute > 59 {
		return false
	}
	switch s.Repeat {
	case "daily", "weekdays":
		return true
	case "weekly":
		return s.Day >= 0 && s.Day <= 6
	case "monthly":
		return s.Day >= 1 && s.Day <= 31
	}
	return false
}

// Next uses local civil dates, including short months and DST transitions.
func (s Schedule) Next(after time.Time) time.Time { return s.occurrence(after, 1) }
func (s Schedule) latest(at time.Time) time.Time  { return s.occurrence(at, -1) }
func (s Schedule) occurrence(at time.Time, dir int) time.Time {
	if !s.Valid() {
		return time.Time{}
	}
	loc := at.Location()
	noon := time.Date(at.Year(), at.Month(), at.Day(), 12, 0, 0, 0, loc)
	for n := 0; n < 64; n++ {
		day := noon.AddDate(0, 0, n*dir)
		y, m, d := day.Date()
		switch s.Repeat {
		case "weekdays":
			if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
				continue
			}
		case "weekly":
			if int(day.Weekday()) != s.Day {
				continue
			}
		case "monthly":
			if d != min(s.Day, time.Date(y, m+1, 0, 12, 0, 0, 0, loc).Day()) {
				continue
			}
		}
		t := time.Date(y, m, d, s.Hour, s.Minute, 0, 0, loc)
		if t.Hour() != s.Hour || t.Minute() != s.Minute {
			continue
		}
		if (dir > 0 && t.After(at)) || (dir < 0 && !t.After(at)) {
			return t
		}
	}
	return time.Time{}
}

type Move struct {
	Name, Destination string
	Digest            string
	Size              int64
}
type Receipt struct {
	ActiveTool                   string `json:",omitempty"`
	ID                           string
	Scheduled, Started, Finished time.Time
	Phase                        Phase
	Error                        string
	Result                       string
	Evidence                     []string
	Changes                      []Move
	PageHash                     string
	FormAction, FormHash         string
	Unchanged                    bool
	Calls                        int
	Tokens                       int64
	Log                          []Event
	Thinking                     string       `json:",omitempty"`
	Steps                        []AgentStep  `json:",omitempty"`
	InputTokens                  int64        `json:",omitempty"`
	OutputTokens                 int64        `json:",omitempty"`
	CacheReadTokens              int64        `json:",omitempty"`
	ReasoningTokens              int64        `json:",omitempty"`
	LastPromptTokens             int64        `json:",omitempty"`
	LastOutputTokens             int64        `json:",omitempty"`
	SubagentInputTokens          int64        `json:",omitempty"`
	SubagentOutputTokens         int64        `json:",omitempty"`
	SubagentCostUSD              float64      `json:",omitempty"`
	SubagentCacheReadTokens      int64        `json:",omitempty"`
	SteeredMessages              []string     `json:",omitempty"`
	ModelLabel                   string       `json:",omitempty"`
	ModelTarget                  string       `json:",omitempty"`
	SourceRevoked                bool         `json:",omitempty"`
	Services                     []ServiceHit `json:",omitempty"`
	Partial                      bool         `json:",omitempty"`
}

func (r Receipt) clone() Receipt {
	r.Services = slices.Clone(r.Services)
	r.Evidence = slices.Clone(r.Evidence)
	r.Changes = slices.Clone(r.Changes)
	r.Log = slices.Clone(r.Log)
	r.Steps = cloneSteps(r.Steps)
	r.SteeredMessages = slices.Clone(r.SteeredMessages)
	return r
}

type Event struct {
	At     time.Time
	Phase  Phase
	Detail string
}

type Task struct {
	PendingConfirmation bool `json:",omitempty"`
	ID                  string
	Request             Request
	Schedule            Schedule
	Next                time.Time
	Paused              bool
	Automatic           bool
	AuthorizedForm      string // Form destination and schema approved for future runs.
	Created             time.Time
	Current             Receipt
	History             []Receipt
}

func (t Task) clone() Task {
	t.Request = t.Request.clone()
	t.Current = t.Current.clone()
	t.History = slices.Clone(t.History)
	for i := range t.History {
		t.History[i] = t.History[i].clone()
	}
	return t
}

func (t *Task) transition(p Phase, detail string, now time.Time) {
	r := &t.Current
	r.Phase = p
	r.Log = append(r.Log, Event{now, p, detail})
	if len(r.Log) > 64 {
		r.Log = slices.Clone(r.Log[len(r.Log)-64:])
	}
	if !p.Busy() && p != Review {
		r.Finished = now
	} else {
		r.Finished = time.Time{}
	}
}

func (t *Task) begin(id string, due, now time.Time) {
	if t.Current.ID != "" {
		t.History = append([]Receipt{t.Current}, t.History[:min(len(t.History), 9)]...)
	}
	t.Current = Receipt{ID: id, Scheduled: due, Started: now}
	t.transition(Queued, "", now)
}

func digest(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// SourceOrigin classifies where a model source comes from without storing credentials.
type SourceOrigin string

const (
	SourceOriginGateway    SourceOrigin = "gateway"
	SourceOriginLocalAgent SourceOrigin = "local_agent"
	SourceOriginProfile    SourceOrigin = "profile"
	SourceOriginCustom     SourceOrigin = "custom"
	SourceOriginCLI        SourceOrigin = "cli"
)

// Source IDs pin the chosen engine, model and endpoint. Never silently
// substitute another provider on a scheduled run.
type Source struct {
	ID, Label, Target string
	Origin            SourceOrigin
	Provider          string
	ModelName         string
	Protocol          string
	AuthHint          string // "gateway_token" | "api_key" | "auth_token" | "local"
	CLI               bool
	Generate          func(context.Context, string, string) (Answer, error)
	Converse          func(context.Context, string, []Exchange, string) (Answer, error)
	Stream            func(ctx context.Context, system string, history []Exchange, user string, onDelta func(string)) (Answer, error)
	RunTurn           func(ctx context.Context, req inference.TurnRequest, cb inference.TurnCallbacks) (inference.TurnResponse, error)
}

// Host extracts compact host[:port] labels from Target without paths or secrets.
// Gateway chains ("http://127.0.0.1:18787 → https://a.com, https://b.com") keep their arrow structure.
func (s Source) Host() string {
	return CompactTargetHost(s.Target)
}

// CompactTargetHost strips http(s):// schemes from a sanitized model Target string
// while preserving non-root URL paths so distinct relay routes on the same host remain distinguishable.
func CompactTargetHost(target string) string {
	raw := strings.TrimSpace(target)
	if raw == "" {
		return ""
	}
	formatSingle := func(item string) string {
		item = strings.TrimSpace(item)
		if item == "" {
			return ""
		}
		if u, err := url.Parse(item); err == nil && u.Host != "" {
			p := strings.TrimRight(u.EscapedPath(), "/")
			if p == "" || p == "/" {
				return u.Host
			}
			return u.Host + p
		}
		return ""
	}
	formatList := func(part string) string {
		chunks := strings.Split(part, ", ")
		out := make([]string, 0, len(chunks))
		for _, ch := range chunks {
			if h := formatSingle(ch); h != "" {
				out = append(out, h)
			}
		}
		return strings.Join(out, ", ")
	}
	if left, right, ok := strings.Cut(raw, " → "); ok {
		l := formatList(left)
		r := formatList(right)
		switch {
		case l != "" && r != "":
			return l + " → " + r
		case r != "":
			return r
		default:
			return l
		}
	}
	return formatList(raw)
}

// CompactTargetForWidth fits CompactTargetHost(target) into maxRunes while preserving
// the host and trailing path segment so same-host relay paths stay distinguishable.
func CompactTargetForWidth(target string, maxRunes int) string {
	full := CompactTargetHost(target)
	if full == "" || maxRunes <= 0 {
		return full
	}
	runes := []rune(full)
	if len(runes) <= maxRunes {
		return full
	}
	// Preserve trailing path segment for single host/path endpoints when possible.
	if !strings.Contains(full, " → ") && !strings.Contains(full, ", ") {
		if slash := strings.IndexByte(full, '/'); slash > 0 {
			hostPart := full[:slash]
			pathPart := full[slash:]
			lastSlash := strings.LastIndexByte(pathPart, '/')
			tail := pathPart
			if lastSlash > 0 {
				tail = pathPart[lastSlash:]
				// Keep the identifying tenant when the last segment is only a version.
				if len(tail) <= 5 && strings.HasPrefix(tail, "/v") {
					first, _, _ := strings.Cut(pathPart[1:], "/")
					tail = "/" + first + tail
				}
			}
			// Try "host/…/tail" when it fits cleanly.
			candidate := hostPart + "/…" + tail
			if len([]rune(candidate)) <= maxRunes {
				return candidate
			}
			// Otherwise keep as much of host + ellipsis + trailing suffix as fits.
			tailRunes := []rune(tail)
			if len(tailRunes) > maxRunes/2 {
				tailRunes = tailRunes[len(tailRunes)-maxRunes/2:]
			}
			prefixBudget := maxRunes - len(tailRunes) - 1
			if prefixBudget >= 4 {
				hostRunes := []rune(hostPart)
				if len(hostRunes) > prefixBudget {
					hostRunes = hostRunes[:prefixBudget]
				}
				return string(hostRunes) + "…" + string(tailRunes)
			}
		}
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

type Answer struct {
	Text             string
	Tokens           int64
	ResolvedTarget   string
	ResolvedUpstream string
}
type Fault string

func (e Fault) Error() string { return string(e) }

const (
	ErrInput        Fault = "input"
	ErrSource       Fault = "source"
	ErrScope        Fault = "scope"
	ErrLimit        Fault = "limit"
	ErrModel        Fault = "model"
	ErrDocument     Fault = "document"
	ErrWeb          Fault = "web"
	ErrFile         Fault = "file"
	ErrTarget       Fault = "target"
	ErrSend         Fault = "send"
	ErrBusy         Fault = "busy"
	ErrStore        Fault = "store"
	ErrInvalid      Fault = "invalid"
	ErrTimeout      Fault = "timeout"
	ErrBrowser      Fault = "browser"
	ErrCLI          Fault = "cli"
	ErrConflict     Fault = "conflict"
	ErrModelChanged Fault = "model_changed"
)

func failure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return string(ErrTimeout)
	}
	var f Fault
	if errors.As(err, &f) {
		return string(f)
	}
	return string(ErrInvalid)
}
func validRecipient(s string) bool {
	if strings.ContainsAny(s, "\r\n") || s == "" {
		return false
	}
	a, e := mail.ParseAddress(s)
	return e == nil && a.Address == s
}

func (q Request) Validate() error {
	if err := validateScheduleGrants(q); err != nil {
		return err
	}
	if len(q.OriginReply) > 64 || len(q.OriginProposalID) > 256 {
		return ErrLimit
	}
	if len(q.Language) > 64 || len(q.Engine) > 256 || len(q.Reviewer) > 256 || len(q.Delivery.Server) > 255 || len(q.Delivery.Account) > 320 {
		return ErrLimit
	}
	if len(q.Paths) > 24 || len(q.ImagePaths) > MaxRequestImages || len(q.Instruction) > 24000 || !utf8.ValidString(q.Instruction) {
		return ErrLimit
	}
	if len(q.SystemPrompt) > MaxSystemPromptBytes || !utf8.ValidString(q.SystemPrompt) || strings.IndexByte(q.SystemPrompt, 0) >= 0 {
		return ErrLimit
	}
	if len(q.SkillSlug) > 128 || !utf8.ValidString(q.SkillSlug) || strings.IndexByte(q.SkillSlug, 0) >= 0 {
		return ErrLimit
	}
	if len(q.SkillContent) > maxSkillBodyBytes || !utf8.ValidString(q.SkillContent) || strings.IndexByte(q.SkillContent, 0) >= 0 {
		return ErrLimit
	}
	if (q.MaxSteps < 0 && q.MaxSteps != MaxStepsUnlimited) || q.MaxSteps > MaxAllowedSteps {
		return ErrLimit
	}
	if (q.ContextTurns < 0 && q.ContextTurns != ContextTurnsUnlimited) || q.ContextTurns > MaxContextTurns {
		return ErrLimit
	}
	if q.ContextTurns == ContextTurnsUnlimited {
		if len(q.Prior) > maxStoredTurns {
			return ErrLimit
		}
	} else if len(q.Prior) > effectiveContextTurns(q.ContextTurns) {
		return ErrLimit
	}
	if len(q.DisabledToolGroups) > 16 || len(q.DisabledTools) > 32 || len(q.CustomTools) > MaxCustomTools {
		return ErrLimit
	}
	for _, g := range q.DisabledToolGroups {
		if !isKnownToolGroup(strings.ToLower(strings.TrimSpace(g))) {
			return ErrInput
		}
	}
	for _, name := range q.DisabledTools {
		if !isBuiltinToolName(strings.ToLower(strings.TrimSpace(name))) {
			return ErrInput
		}
	}
	if len(q.CustomTools) > 0 {
		seenTools := make(map[string]bool, len(q.CustomTools))
		for _, ct := range q.CustomTools {
			if err := ValidateCustomTool(ct); err != nil {
				return ErrInput
			}
			if seenTools[ct.Name] {
				return ErrInput
			}
			seenTools[ct.Name] = true
		}
	}
	maxPriorBytes := MaxContextBytes
	if q.ContextTurns == ContextTurnsUnlimited {
		maxPriorBytes = MaxFullContextBytes
	}
	size := 0
	for _, pair := range q.Prior {
		size += len(pair.Question) + len(pair.Reply)
		if pair.Question == "" || pair.Reply == "" || !utf8.ValidString(pair.Question) || !utf8.ValidString(pair.Reply) || size > maxPriorBytes {
			return ErrLimit
		}
	}
	for _, p := range q.Paths {
		if !filepath.IsAbs(p) || len(p) > 4096 {
			return ErrScope
		}
	}
	for _, img := range q.ImagePaths {
		if !filepath.IsAbs(img) || len(img) > 4096 || !utf8.ValidString(img) || strings.IndexByte(img, 0) >= 0 {
			return ErrScope
		}
	}
	if q.WorkDir != "" && (!filepath.IsAbs(q.WorkDir) || len(q.WorkDir) > 4096 || strings.IndexByte(q.WorkDir, 0) >= 0) {
		return ErrScope
	}
	if !q.PermissionMode.Valid() || !q.Reasoning.Valid() {
		return ErrInput
	}
	d := q.Delivery
	if d.Channel == Organize {
		if len(q.Paths) != 1 || q.Web != (Web{}) {
			return ErrInput
		}
		return nil
	}
	if strings.TrimSpace(q.Instruction) == "" || q.Engine == "" {
		return ErrInput
	}
	if len(q.Web.URL) > 8192 || len(q.Web.Fields) > 16384 || len(q.Web.Link) > 512 || len(d.Address) > 8192 || len(d.Secret) > 4096 || len(d.Password) > 4096 {
		return ErrLimit
	}
	if q.Web != (Web{}) {
		if _, err := publicURL(q.Web.URL); err != nil {
			return ErrWeb
		}
		if _, err := q.Web.values(); err != nil {
			return err
		}
	}
	switch d.Channel {
	case Draft:
	case Submit:
		u, e := publicURL(q.Web.URL)
		if e != nil || u.Scheme != "https" || strings.TrimSpace(q.Web.Fields) == "" || q.Web.Link != "" {
			return ErrInput
		}
	case SMTP:
		if !validRecipient(d.Address) || !validRecipient(d.Account) || d.Password == "" {
			return ErrTarget
		}
		if _, _, err := smtpEndpoint(d.Server); err != nil {
			return err
		}
	case Webhook, WeCom, Feishu, DingTalk:
		u, e := publicURL(d.Address)
		if e != nil || u.Scheme != "https" || !d.allows(u) {
			return ErrTarget
		}
	default:
		return ErrTarget
	}
	return nil
}

// Redact URL query strings, robot keys and credentials on history and errors.
func (d Delivery) Destination() string {
	if d.Channel == SMTP {
		return d.Address
	}
	if d.Address == "" {
		return ""
	}
	if u, err := url.Parse(d.Address); err == nil && u.Host != "" {
		return fmt.Sprintf("%s · %s", u.Host, digest([]byte(d.Address))[:8])
	}
	return ""
}
