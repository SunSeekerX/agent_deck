package assistant

import (
	"maps"
	"slices"
	"time"

	"agent_deck/internal/drivers/protocols/ir"
)

// PermissionMode controls when Harness tools pause for inline user approval.
type PermissionMode string

const (
	PermSafe         PermissionMode = "safe"
	PermWriteConfirm PermissionMode = "write_confirm"
	PermAuto         PermissionMode = "auto"
)

func (m PermissionMode) Effective() PermissionMode {
	if m == "" {
		return PermAuto
	}
	return m
}

func (m PermissionMode) Valid() bool {
	switch m {
	case "", PermSafe, PermWriteConfirm, PermAuto:
		return true
	}
	return false
}

// ReasoningLevel configures model thinking depth for a Harness turn.
type ReasoningLevel string

const (
	ReasoningAuto   ReasoningLevel = "auto"
	ReasoningOff    ReasoningLevel = "off"
	ReasoningLow    ReasoningLevel = "low"
	ReasoningMedium ReasoningLevel = "medium"
	ReasoningHigh   ReasoningLevel = "high"
)

func (r ReasoningLevel) Valid() bool {
	switch r {
	case "", ReasoningAuto, ReasoningOff, ReasoningLow, ReasoningMedium, ReasoningHigh:
		return true
	}
	return false
}

func (r ReasoningLevel) ToIR() *ir.ReasoningConfig {
	switch r {
	case ReasoningOff:
		f := false
		return &ir.ReasoningConfig{Enabled: &f}
	case ReasoningLow:
		t := true
		return &ir.ReasoningConfig{Enabled: &t, Effort: "low", IncludeThoughts: true}
	case ReasoningMedium:
		t := true
		return &ir.ReasoningConfig{Enabled: &t, Effort: "medium", IncludeThoughts: true}
	case ReasoningHigh:
		t := true
		return &ir.ReasoningConfig{Enabled: &t, Effort: "high", IncludeThoughts: true}
	default:
		return nil
	}
}

// RiskLevel classifies the side-effect profile of a Harness tool.
type RiskLevel string

const (
	RiskRead     RiskLevel = "read"
	RiskWrite    RiskLevel = "write"
	RiskExec     RiskLevel = "exec"
	RiskExternal RiskLevel = "external"
)

// StepStatus tracks the lifecycle of an AgentStep or SubagentRun.
type StepStatus string

const (
	StepRunning         StepStatus = "running"
	StepWaitingApproval StepStatus = "waiting_approval"
	StepApproved        StepStatus = "approved"
	StepDenied          StepStatus = "denied"
	StepDone            StepStatus = "done"
	StepError           StepStatus = "error"
)

// ApprovalDecision records the user's inline decision for a pending tool step.
type ApprovalDecision string

const (
	ApproveOnce    ApprovalDecision = "approve_once"
	ApproveSession ApprovalDecision = "approve_session"
	DenyAction     ApprovalDecision = "deny"
)

func (d ApprovalDecision) Valid() bool {
	switch d {
	case ApproveOnce, ApproveSession, DenyAction:
		return true
	}
	return false
}

// SubagentRun captures live progress and result of one parallel read-only subagent.
type SubagentRun struct {
	ID               string     `json:"id"`
	Role             string     `json:"role"`
	Prompt           string     `json:"prompt"`
	Status           StepStatus `json:"status"`
	Summary          string     `json:"summary,omitempty"`
	Output           string     `json:"output,omitempty"`
	Error            string     `json:"error,omitempty"`
	ModelLabel       string     `json:"model_label,omitempty"`
	Steps            int        `json:"steps,omitempty"`
	InputTokens      int64      `json:"input_tokens,omitempty"`
	OutputTokens     int64      `json:"output_tokens,omitempty"`
	CacheReadTokens  int64      `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64      `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int64      `json:"reasoning_tokens,omitempty"`
	EstimatedCostUSD float64    `json:"estimated_cost_usd,omitempty"`
	StartedAt        time.Time  `json:"started_at,omitempty"`
	FinishedAt       time.Time  `json:"finished_at,omitempty"`
	DurationMs       int64      `json:"duration_ms,omitempty"`
}

const (
	OutboundStatusSent      = "sent"
	OutboundStatusUncertain = "uncertain"
)

// OutboundAttempt records a single external side-effect delivery attempt for
// cross-turn duplicate suppression and DeliveryUncertain status propagation.
type OutboundAttempt struct {
	Key      string    `json:"key"`
	ToolName string    `json:"tool_name"`
	Target   string    `json:"target,omitempty"`
	Status   string    `json:"status"` // "sent", "uncertain"
	TurnID   string    `json:"turn_id,omitempty"`
	At       time.Time `json:"at"`
}

// ScheduleProposal represents a user-confirmable recurring job proposed by the Harness.
type ScheduleProposal struct {
	Title            string   `json:"title"`
	Instruction      string   `json:"instruction"`
	Repeat           string   `json:"repeat"`
	Hour             int      `json:"hour"`
	Minute           int      `json:"minute"`
	Day              int      `json:"day,omitempty"`
	Paths            []string `json:"paths,omitempty"`
	WorkDir          string   `json:"work_dir,omitempty"`
	PlanMode         bool     `json:"plan_mode,omitempty"`
	WebURL           string   `json:"web_url,omitempty"`
	WebLink          string   `json:"web_link,omitempty"`
	WebFields        string   `json:"web_fields,omitempty"`
	DeliveryChannel  Channel  `json:"delivery_channel,omitempty"`
	DeliveryAddress  string   `json:"delivery_address,omitempty"`
	DeliveryServer   string   `json:"delivery_server,omitempty"`
	DeliveryAccount  string   `json:"delivery_account,omitempty"`
	DeliverySecret   string   `json:"-"`
	DeliveryPassword string   `json:"-"`
	Confirmed        bool     `json:"confirmed,omitempty"`
	TaskID           string   `json:"task_id,omitempty"`
	Dismissed        bool     `json:"dismissed,omitempty"`
}

func (p ScheduleProposal) Schedule() Schedule {
	return Schedule{Repeat: p.Repeat, Hour: p.Hour, Minute: p.Minute, Day: p.Day}
}

func (p *ScheduleProposal) clone() *ScheduleProposal {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Paths = slices.Clone(p.Paths)
	return &cp
}

// AgentStep records one structured tool call, subagent batch or schedule proposal.
type AgentStep struct {
	ID                  string            `json:"id"`
	CallID              string            `json:"call_id,omitempty"`
	Kind                string            `json:"kind"`
	ToolName            string            `json:"tool_name,omitempty"`
	Title               string            `json:"title,omitempty"`
	Summary             string            `json:"summary,omitempty"`
	InputJSON           string            `json:"input_json,omitempty"`
	Output              string            `json:"output,omitempty"`
	Diff                string            `json:"diff,omitempty"`
	Error               string            `json:"error,omitempty"`
	Risk                RiskLevel         `json:"risk,omitempty"`
	Status              StepStatus        `json:"status"`
	StartedAt           time.Time         `json:"started_at,omitempty"`
	FinishedAt          time.Time         `json:"finished_at,omitempty"`
	DurationMs          int64             `json:"duration_ms,omitempty"`
	RetainedOperation   bool              `json:"retained_operation,omitempty"`
	Undoable            bool              `json:"undoable,omitempty"`
	Undone              bool              `json:"undone,omitempty"`
	UndoBackupPath      string            `json:"undo_backup_path,omitempty"`
	UndoTargetPath      string            `json:"undo_target_path,omitempty"`
	UndoExisted         bool              `json:"undo_existed,omitempty"`
	UndoBeforeSHA256    string            `json:"undo_before_sha256,omitempty"`
	UndoAfterSHA256     string            `json:"undo_after_sha256,omitempty"`
	UndoMoveRoot        string            `json:"undo_move_root,omitempty"`
	UndoMoves           []Move            `json:"undo_moves,omitempty"`
	UndoMoveAfterHashes map[string]string `json:"undo_move_after_hashes,omitempty"` // absolute destination path -> SHA-256 after organize_folder
	DeliveryUncertain   bool              `json:"delivery_uncertain,omitempty"`
	ApprovalAction      string            `json:"approval_action,omitempty"`
	ApprovalDetail      string            `json:"approval_detail,omitempty"`
	ApprovalDanger      bool              `json:"approval_danger,omitempty"`
	SpilledPath         string            `json:"spilled_path,omitempty"`
	Question            *UserQuestion     `json:"question,omitempty"`
	PlanState           *PlanState        `json:"plan_state,omitempty"`
	Subagents           []SubagentRun     `json:"subagents,omitempty"`
	ScheduleProposal    *ScheduleProposal `json:"schedule_proposal,omitempty"`
}

func (s AgentStep) CanUndo() bool {
	return s.Undoable && !s.Undone && (s.Status == StepDone || s.Status == StepError && s.UndoBackupPath != "" && s.UndoAfterSHA256 != "")
}

func (s AgentStep) clone() AgentStep {
	s.UndoMoves = slices.Clone(s.UndoMoves)
	s.UndoMoveAfterHashes = maps.Clone(s.UndoMoveAfterHashes)
	s.Subagents = slices.Clone(s.Subagents)
	s.ScheduleProposal = s.ScheduleProposal.clone()
	if s.Question != nil {
		q := s.Question.Clone()
		s.Question = &q
	}
	if s.PlanState != nil {
		p := s.PlanState.Clone()
		s.PlanState = &p
	}
	return s
}

func cloneSteps(steps []AgentStep) []AgentStep {
	if len(steps) == 0 {
		return nil
	}
	out := make([]AgentStep, len(steps))
	for i := range steps {
		out[i] = steps[i].clone()
	}
	return out
}

func cloneTeamTasks(tasks []TeamTask) []TeamTask {
	if len(tasks) == 0 {
		return nil
	}
	out := make([]TeamTask, len(tasks))
	for i := range tasks {
		out[i] = tasks[i].Clone()
	}
	return out
}

// ContextBreakdownInfo summarizes context utilization along with active rules,
// persistent memory files, MCP server statuses, and discovered skill count.
type ContextBreakdownInfo struct {
	Stats       ContextStats      `json:"stats"`
	RuleSources []RuleSource      `json:"rule_sources,omitempty"`
	MemoryFiles []string          `json:"memory_files,omitempty"`
	MCPStatuses []MCPServerStatus `json:"mcp_statuses,omitempty"`
	SkillsCount int               `json:"skills_count"`
}

// LiveTurnState is an in-memory, zero-disk-I/O snapshot of an active streaming turn.
type LiveTurnState struct {
	ThreadID                string        `json:"thread_id"`
	TurnID                  string        `json:"turn_id"`
	Phase                   Phase         `json:"phase"`
	Thinking                string        `json:"thinking,omitempty"`
	Text                    string        `json:"text,omitempty"`
	Steps                   []AgentStep   `json:"steps,omitempty"`
	Usage                   ir.Usage      `json:"usage"`
	LastPromptTokens        int64         `json:"last_prompt_tokens,omitempty"`
	LastOutputTokens        int64         `json:"last_output_tokens,omitempty"`
	SubagentInputTokens     int64         `json:"subagent_input_tokens,omitempty"`
	SubagentOutputTokens    int64         `json:"subagent_output_tokens,omitempty"`
	SubagentCostUSD         float64       `json:"subagent_cost_usd,omitempty"`
	SubagentCacheReadTokens int64         `json:"subagent_cache_read_tokens,omitempty"`
	Calls                   int           `json:"calls,omitempty"`
	ModelLabel              string        `json:"model_label,omitempty"`
	Services                []ServiceHit  `json:"services,omitempty"`
	Partial                 bool          `json:"partial,omitempty"`
	StopReason              string        `json:"stop_reason,omitempty"`
	SteeredMessages         []string      `json:"steered_messages,omitempty"`
	WaitingApproval         bool          `json:"waiting_approval,omitempty"`
	PendingStepID           string        `json:"pending_step_id,omitempty"`
	UpdatedAt               time.Time     `json:"updated_at,omitempty"`
	Todos                   []TodoItem    `json:"todos,omitempty"`
	TeamTasks               []TeamTask    `json:"team_tasks,omitempty"`
	Plan                    *PlanState    `json:"plan,omitempty"`
	WaitingPlan             bool          `json:"waiting_plan,omitempty"`
	WaitingQuestion         bool          `json:"waiting_question,omitempty"`
	PendingQuestion         *UserQuestion `json:"pending_question,omitempty"`
	PendingFollowUps        int           `json:"pending_follow_ups,omitempty"`
}
