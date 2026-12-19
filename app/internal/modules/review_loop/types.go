package reviewloop

import (
	"time"

	"agent_deck/internal/drivers/agentrpc"
)

// TaskStatus represents the lifecycle state of an AGY×Codex review-loop task.
type TaskStatus string

const (
	StatusPlanning       TaskStatus = "planning"
	StatusDeveloping     TaskStatus = "developing"
	StatusAwaitingInput  TaskStatus = "awaiting_input"
	StatusAwaitingReview TaskStatus = "awaiting_review"
	StatusReviewing      TaskStatus = "reviewing"
	StatusTriage         TaskStatus = "triage"
	StatusFixing         TaskStatus = "fixing"
	StatusReadyToMerge   TaskStatus = "ready_to_merge"
	StatusMerged         TaskStatus = "merged"
	StatusPaused         TaskStatus = "paused"
	StatusBlocked429     TaskStatus = "blocked_429"
	StatusError          TaskStatus = "error"
)

const (
	DefaultDevAgent    = "antigravity_cli"
	DefaultReviewAgent = "codex"
	DefaultMaxRounds   = 3
	MinMaxRounds       = 1
	MaxAllowedRounds   = 5
)

const (
	RoleUser   = "user"
	RoleAGY    = "agy"
	RoleCodex  = "codex"
	RoleSystem = "system"
)

const (
	TurnKindMessage       = "message"
	TurnKindThinking      = "thinking"
	TurnKindTool          = "tool"
	TurnKindPlan          = "plan"
	TurnKindInteraction   = "interaction"
	TurnKindCheckpoint    = "checkpoint"
	TurnKindReviewSummary = "review_summary"
	TurnKindHandoff       = "handoff"
	TurnKindError         = "error"
)

const (
	VerdictApproved         = "approved"
	VerdictChangesRequested = "changes_requested"
	VerdictDisputed         = "disputed"
)

const (
	SeverityP0 = "P0"
	SeverityP1 = "P1"
	SeverityP2 = "P2"
)

const (
	DispositionPending  = "pending"
	DispositionSelected = "selected"
	DispositionIgnored  = "ignored"
	DispositionFixed    = "fixed"
	DispositionVerified = "verified"
)

// ClampMaxRounds normalizes requested max review rounds into [1..5], defaulting to 3 when <= 0.
func ClampMaxRounds(n int) int {
	if n <= 0 {
		return DefaultMaxRounds
	}
	if n < MinMaxRounds {
		return MinMaxRounds
	}
	if n > MaxAllowedRounds {
		return MaxAllowedRounds
	}
	return n
}

// PriorityRank returns the T3 Code inbox urgency score for a status (higher value = higher priority):
// awaiting_input > blocked_429/error > awaiting_review/triage > ready_to_merge > developing/reviewing/fixing > paused > planning > merged.
func PriorityRank(s TaskStatus) int {
	switch s {
	case StatusAwaitingInput:
		return 70
	case StatusBlocked429, StatusError:
		return 60
	case StatusAwaitingReview, StatusTriage:
		return 50
	case StatusReadyToMerge:
		return 40
	case StatusDeveloping, StatusReviewing, StatusFixing:
		return 30
	case StatusPaused:
		return 25
	case StatusPlanning:
		return 20
	case StatusMerged:
		return 10
	default:
		return 0
	}
}

// NeedsAttention reports whether the task currently waits for explicit human triage, reply, merge, or recovery.
func NeedsAttention(s TaskStatus) bool {
	switch s {
	case StatusAwaitingInput,
		StatusAwaitingReview,
		StatusTriage,
		StatusReadyToMerge,
		StatusBlocked429,
		StatusError:
		return true
	default:
		return false
	}
}

// IsQuietWorking reports whether an agent is actively running autonomously so the UI can visually recede it.
func IsQuietWorking(s TaskStatus) bool {
	switch s {
	case StatusDeveloping, StatusReviewing, StatusFixing:
		return true
	default:
		return false
	}
}

// Task stores the persistent state of a cross-OS/multi-WSL AGY×Codex orchestration task.
type Task struct {
	ID                  string     `json:"id"`
	Title               string     `json:"title"`
	ProjectRoot         string     `json:"projectRoot"`
	WorktreePath        string     `json:"worktreePath,omitempty"`
	Branch              string     `json:"branch,omitempty"`
	BaseRef             string     `json:"baseRef,omitempty"`
	BaseSHA             string     `json:"baseSha,omitempty"`
	UseWorktree         bool       `json:"useWorktree"`
	MaterializeDeps     bool       `json:"materializeDeps"`
	PausedBranch        string     `json:"pausedBranch,omitempty"`
	IsExistingBranch    bool       `json:"isExistingBranch,omitempty"`
	DevEnvID            string     `json:"devEnvId"`
	DevEnvLabel         string     `json:"devEnvLabel,omitempty"`
	DevAgent            string     `json:"devAgent"`
	DevModel            string     `json:"devModel,omitempty"`
	DevEffort           string     `json:"devEffort,omitempty"`
	DevSessionID        string     `json:"devSessionId,omitempty"`
	ReviewEnvID         string     `json:"reviewEnvId"`
	ReviewEnvLabel      string     `json:"reviewEnvLabel,omitempty"`
	ReviewAgent         string     `json:"reviewAgent"`
	ReviewModel         string     `json:"reviewModel,omitempty"`
	ReviewEffort        string     `json:"reviewEffort,omitempty"`
	ReviewThreadID      string     `json:"reviewThreadId,omitempty"`
	ContextPackID       string     `json:"contextPackId,omitempty"`
	AutoReviewLoop      bool       `json:"autoReviewLoop"`
	MaxRounds           int        `json:"maxRounds"`
	CurrentRound        int        `json:"currentRound"`
	CheckpointSeq       int        `json:"checkpointSeq,omitempty"`
	Status              TaskStatus `json:"status"`
	LastCheckpointRef   string     `json:"lastCheckpointRef,omitempty"`
	ApprovedFingerprint string     `json:"approvedFingerprint,omitempty"`
	UnreadAttention     bool       `json:"unreadAttention"`
	LastError           string     `json:"lastError,omitempty"`
	CreatedAt           time.Time  `json:"createdAt"`
	UpdatedAt           time.Time  `json:"updatedAt"`
}

// WorkDir returns the effective working directory for this task (worktree when isolated, else project root).
func (t Task) WorkDir() string {
	if t.WorktreePath != "" {
		return t.WorktreePath
	}
	return t.ProjectRoot
}

// TurnEntry represents a single chronological timeline item in a task transcript.
type TurnEntry struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"taskId"`
	Seq       int       `json:"seq"`
	Role      string    `json:"role"` // user | agy | codex | system
	Kind      string    `json:"kind"` // message | thinking | tool | plan | interaction | checkpoint | review_summary | handoff | error
	Title     string    `json:"title,omitempty"`
	Content   string    `json:"content"`
	MetaJSON  string    `json:"metaJson,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// ReviewRound captures one independent read-only Codex review pass over the task diff.
type ReviewRound struct {
	ID           string    `json:"id"`
	TaskID       string    `json:"taskId"`
	RoundNo      int       `json:"roundNo"`
	BeforeRef    string    `json:"beforeRef,omitempty"`
	AfterRef     string    `json:"afterRef,omitempty"`
	Verdict      string    `json:"verdict"` // approved | changes_requested | disputed
	Summary      string    `json:"summary"`
	ScopeFiles   []string  `json:"scopeFiles,omitempty"`
	ResolvedPrev []string  `json:"resolvedPrev,omitempty"`
	RawJSON      string    `json:"rawJson,omitempty"`
	DurationMs   int64     `json:"durationMs"`
	CreatedAt    time.Time `json:"createdAt"`
}

// Finding represents a single actionable review issue reported by Codex.
type Finding struct {
	ID           string `json:"id"`
	TaskID       string `json:"taskId"`
	RoundNo      int    `json:"roundNo"`
	Code         string `json:"code"` // e.g. R1-1
	PrevCode     string `json:"prevCode,omitempty"`
	Severity     string `json:"severity"` // P0 | P1 | P2
	Category     string `json:"category,omitempty"`
	File         string `json:"file"`
	LineStart    int    `json:"lineStart"`
	LineEnd      int    `json:"lineEnd"`
	Title        string `json:"title"`
	TriggerPath  string `json:"triggerPath,omitempty"`
	Evidence     string `json:"evidence,omitempty"`
	SuggestedFix string `json:"suggestedFix,omitempty"`
	Disposition  string `json:"disposition"` // pending | selected | ignored | fixed | verified
	UserNote     string `json:"userNote,omitempty"`
}

// DiffNote stores a human line-anchored annotation to be sent back to AGY on the next fix turn.
type DiffNote struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"taskId"`
	File      string    `json:"file"`
	LineStart int       `json:"lineStart"`
	LineEnd   int       `json:"lineEnd"`
	Body      string    `json:"body"`
	SentAt    time.Time `json:"sentAt,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// ContextPack defines reusable prompt prefixes, reference paths, review rules, and default environments.
type ContextPack struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	ProjectPattern     string    `json:"projectPattern"`
	GoalPrefix         string    `json:"goalPrefix"`
	ReferencePaths     string    `json:"referencePaths"`
	ReviewRules        string    `json:"reviewRules"`
	DefaultDevEnvID    string    `json:"defaultDevEnvId,omitempty"`
	DefaultReviewEnvID string    `json:"defaultReviewEnvId,omitempty"`
	Enabled            bool      `json:"enabled"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

// ActiveInteraction holds a live structured approval/question request waiting for user action.
type ActiveInteraction struct {
	TaskID    string                      `json:"taskId"`
	Role      string                      `json:"role"` // agy | codex
	Request   agentrpc.InteractionRequest `json:"request"`
	CreatedAt time.Time                   `json:"createdAt"`
}

// TaskSnapshot is an immutable UI-ready view model of a task and its live streaming buffers.
type TaskSnapshot struct {
	Task               Task               `json:"task"`
	Turns              []TurnEntry        `json:"turns"`
	Rounds             []ReviewRound      `json:"rounds"`
	Findings           []Finding          `json:"findings"`
	Notes              []DiffNote         `json:"notes"`
	PendingInteraction *ActiveInteraction `json:"pendingInteraction,omitempty"`
	PendingQueueCount  int                `json:"pendingQueueCount,omitempty"`
	StreamingText      string             `json:"streamingText,omitempty"`
	StreamingThinking  string             `json:"streamingThinking,omitempty"`
	StreamingTool      string             `json:"streamingTool,omitempty"`
}

// CreateTaskRequest configures creation of a new review-loop task.
type CreateTaskRequest struct {
	Title          string `json:"title"`
	ProjectRoot    string `json:"projectRoot"`
	BaseRef         string `json:"baseRef,omitempty"`
	Branch          string `json:"branch,omitempty"`
	UseWorktree     bool   `json:"useWorktree"`
	MaterializeDeps *bool  `json:"materializeDeps,omitempty"`
	DevEnvID        string `json:"devEnvId"`
	DevAgent       string `json:"devAgent,omitempty"`
	DevModel       string `json:"devModel,omitempty"`
	DevEffort      string `json:"devEffort,omitempty"`
	ReviewEnvID    string `json:"reviewEnvId"`
	ReviewAgent    string `json:"reviewAgent,omitempty"`
	ReviewModel    string `json:"reviewModel,omitempty"`
	ReviewEffort   string `json:"reviewEffort,omitempty"`
	ContextPackID  string `json:"contextPackId,omitempty"`
	AutoReviewLoop bool   `json:"autoReviewLoop"`
	MaxRounds      int    `json:"maxRounds,omitempty"`
}
