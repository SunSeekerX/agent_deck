package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
	"github.com/google/uuid"
)

// Turns retain the question and visible answer. Raw files and page bodies are
// collected only for the authorized turn, never silently reopened on follow-up.
type Turn struct {
	Request           Request
	Reply             Receipt
	SnapshotTodos     []TodoItem `json:"snapshot_todos,omitempty"`
	SnapshotTeamTasks []TeamTask `json:"snapshot_team_tasks,omitempty"`
	SnapshotPlanMode  bool       `json:"snapshot_plan_mode,omitempty"`
}

func (t Turn) clone() Turn {
	t.Request = t.Request.clone()
	t.Reply = t.Reply.clone()
	t.SnapshotTodos = CloneTodoItems(t.SnapshotTodos)
	t.SnapshotTeamTasks = cloneTeamTasks(t.SnapshotTeamTasks)
	return t
}

func formatTurnQuestionWithSteers(t Turn) string {
	base := t.Request.Instruction
	if len(t.Reply.SteeredMessages) == 0 {
		return base
	}
	var b strings.Builder
	b.WriteString(base)
	hasSteer := false
	for _, msg := range t.Reply.SteeredMessages {
		if s := strings.TrimSpace(msg); s != "" {
			if !hasSteer {
				b.WriteString("\n\n[User Steering]")
				hasSteer = true
			}
			b.WriteString("\n- ")
			b.WriteString(s)
		}
	}
	if !hasSteer {
		return base
	}
	return b.String()
}

type Conversation struct {
	ID, Title        string
	Updated          time.Time
	Pinned           bool
	Turns            []Turn
	CompactedSummary string            `json:"compacted_summary,omitempty"`
	CompactedUntil   int               `json:"compacted_until,omitempty"`
	ModelLabel       string            `json:"model_label,omitempty"`
	ModelTarget      string            `json:"model_target,omitempty"`
	WorkDir          string            `json:"work_dir,omitempty"`
	ParentID         string            `json:"parent_id,omitempty"`
	ForkedFromTurnID string            `json:"forked_from_turn_id,omitempty"`
	PlanMode         bool              `json:"plan_mode,omitempty"`
	Todos            []TodoItem        `json:"todos,omitempty"`
	TeamTasks        []TeamTask        `json:"team_tasks,omitempty"`
	OutboundAttempts []OutboundAttempt `json:"outbound_attempts,omitempty"`
}

func (c Conversation) clone() Conversation {
	if len(c.Turns) > 0 {
		turns := make([]Turn, len(c.Turns))
		for i := range c.Turns {
			turns[i] = c.Turns[i].clone()
		}
		c.Turns = turns
	}
	c.Todos = CloneTodoItems(c.Todos)
	c.TeamTasks = cloneTeamTasks(c.TeamTasks)
	c.OutboundAttempts = slices.Clone(c.OutboundAttempts)
	return c
}

func cloneTurns(turns []Turn) []Turn {
	if len(turns) == 0 {
		return nil
	}
	out := make([]Turn, len(turns))
	for i := range turns {
		out[i] = turns[i].clone()
	}
	return out
}

const maxPersistedOutboundAttempts = 256
const outboundPending = "pending"

// An intent is durable before any network operation. While a send is in flight
// there is at most one pending key because external tools execute sequentially.
func (b *Chats) checkpointOutbound(id string, att OutboundAttempt) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.threads[id]
	if !ok || c.Last().Reply.ID != att.TurnID || b.active[id] == nil || b.dirty[id] {
		return ErrStore
	}
	if att.Status == outboundPending {
		if b.active[id].stopped {
			return context.Canceled
		}
		if b.ctx.Err() != nil || slices.ContainsFunc(c.OutboundAttempts, func(a OutboundAttempt) bool { return a.Key == att.Key || a.Status == outboundPending }) {
			return ErrConflict
		}
		c.OutboundAttempts = append(slices.Clip(c.OutboundAttempts), att)
	} else {
		idx := slices.IndexFunc(c.OutboundAttempts, func(a OutboundAttempt) bool {
			return a.Key == att.Key && a.TurnID == att.TurnID && a.Status == outboundPending
		})
		if idx < 0 {
			return ErrStore
		}
		c.OutboundAttempts = slices.Delete(slices.Clone(c.OutboundAttempts), idx, idx+1)
		if att.Status != "" {
			c.OutboundAttempts = mergeOutboundAttempts(c.OutboundAttempts, []OutboundAttempt{att})
		}
	}
	if err := b.disk.write(id+".chat", c); err != nil {
		return err
	}
	b.threads[id] = c
	return nil
}

func (c *Conversation) recoverOutbound(turnID string) bool {
	uncertain := false
	c.OutboundAttempts = slices.Clone(c.OutboundAttempts)
	for i, a := range c.OutboundAttempts {
		if a.TurnID != turnID {
			continue
		}
		if a.Status == outboundPending || a.Status == OutboundStatusUncertain {
			c.OutboundAttempts[i].Status = OutboundStatusUncertain
			uncertain = true
		}
	}
	return uncertain
}

func mergeOutboundAttempts(existing, added []OutboundAttempt) []OutboundAttempt {
	if len(added) == 0 {
		return existing
	}
	out := slices.Clone(existing)
	idxByKey := make(map[string]int, len(out))
	for i, att := range out {
		if k := strings.TrimSpace(att.Key); k != "" {
			idxByKey[k] = i
		}
	}
	for _, att := range added {
		k := strings.TrimSpace(att.Key)
		if k == "" {
			continue
		}
		att.Key = k
		if idx, ok := idxByKey[k]; ok {
			prev := out[idx]
			if prev.Status == OutboundStatusUncertain {
				att.Status = OutboundStatusUncertain
			}
			if att.Target == "" {
				att.Target = prev.Target
			}
			if att.ToolName == "" {
				att.ToolName = prev.ToolName
			}
			out[idx] = att
			continue
		}
		idxByKey[k] = len(out)
		out = append(out, att)
	}
	if len(out) > maxPersistedOutboundAttempts {
		// Never evict an unresolved attempt to make room for an ordinary receipt.
		excess := len(out) - maxPersistedOutboundAttempts
		out = slices.DeleteFunc(out, func(a OutboundAttempt) bool {
			if excess == 0 || a.Status != OutboundStatusSent {
				return false
			}
			excess--
			return true
		})
	}
	return out
}

func (c Conversation) Last() Turn {
	if len(c.Turns) == 0 {
		return Turn{}
	}
	return c.Turns[len(c.Turns)-1]
}

// NeedsConsent only applies to explicit external delivery channels.
// Normal chat, attachments, web URLs, and model switches rely on inline Harness tool approval.
func (c Conversation) NeedsConsent(q Request) bool {
	return q.Delivery != (Delivery{})
}

func (c Conversation) previous(end int, limit ...int) []Exchange {
	if end > len(c.Turns) {
		end = len(c.Turns)
	}
	if end <= 0 {
		return nil
	}
	maxTurns := DefaultContextTurns
	if len(limit) > 0 {
		maxTurns = effectiveContextTurns(limit[0])
	}

	origStart := c.CompactedUntil
	if origStart < 0 {
		origStart = 0
	}
	start := origStart
	if start > end {
		start = end
	}

	summary := strings.TrimSpace(c.CompactedSummary)
	hasSummary := summary != "" && origStart > 0 && end >= origStart
	var summaryEx Exchange
	size := 0
	turnCap := maxTurns
	if hasSummary {
		summary = capUTF8Bytes(summary, maxCompactedSummaryBytes)
		summaryEx = Exchange{Question: compactedSummaryQuestion, Reply: summary}
		size = len(summaryEx.Question) + len(summaryEx.Reply)
		if size > MaxContextBytes {
			hasSummary = false
			size = 0
		} else if turnCap > 0 {
			turnCap--
		}
	}

	var history []Exchange
	for i := end - 1; i >= start && len(history) < turnCap; i-- {
		t := c.Turns[i]
		if t.Reply.Phase != Done || t.Reply.Result == "" {
			continue
		}
		qText := formatTurnQuestionWithSteers(t)
		entryBytes := len(qText) + len(t.Reply.Result)
		if size+entryBytes > MaxContextBytes {
			break
		}
		size += entryBytes
		history = append(history, Exchange{Question: qText, Reply: t.Reply.Result})
	}
	slices.Reverse(history)
	if hasSummary {
		out := make([]Exchange, 0, len(history)+1)
		out = append(out, summaryEx)
		out = append(out, history...)
		return out
	}
	return history
}

// PreviousForBudget returns completed prior exchanges before index end scaled to
// modelName's context window. Passing maxTurns <= 0 enables full-pull mode with
// no turn-count ceiling and a dynamic byte cap of clamp(budgetTokens*4, 256 KiB, 16 MiB),
// respecting CompactedUntil and CompactedSummary.
func (c Conversation) PreviousForBudget(end int, maxTurns int, modelName string) []Exchange {
	effModel := strings.TrimSpace(modelName)
	if effModel == "" {
		effModel = strings.TrimSpace(c.ModelLabel)
	}
	if effModel == "" {
		effModel = latestModelLabel(c.Turns, "")
	}
	return c.PreviousForTokenBudget(end, maxTurns, ModelContextBudget(effModel))
}

// PreviousForTokenBudget returns completed prior exchanges before index end
// bounded by budgetTokens and maxTurns. When maxTurns <= 0, no turn-count cap
// is enforced and the byte cap scales dynamically to clamp(budgetTokens*4, 256 KiB, 16 MiB).
func (c Conversation) PreviousForTokenBudget(end int, maxTurns int, budgetTokens int64) []Exchange {
	if end > len(c.Turns) {
		end = len(c.Turns)
	}
	if end <= 0 {
		return nil
	}
	if budgetTokens <= 0 {
		budgetTokens = 128_000
	}
	unlimited := maxTurns <= 0
	byteBudget := contextBytesBudgetForTokens(budgetTokens)

	origStart := c.CompactedUntil
	if origStart < 0 {
		origStart = 0
	}
	start := origStart
	if start > end {
		start = end
	}

	summary := strings.TrimSpace(c.CompactedSummary)
	hasSummary := summary != "" && origStart > 0 && end >= origStart
	var summaryEx Exchange
	size := 0
	var estTokens int64
	turnCap := maxTurns
	if hasSummary {
		summary = capUTF8Bytes(summary, maxCompactedSummaryBytes)
		summaryEx = Exchange{Question: compactedSummaryQuestion, Reply: summary}
		summaryBytes := len(summaryEx.Question) + len(summaryEx.Reply)
		summaryToks := EstimateTokens(summaryEx.Question) + EstimateTokens(summaryEx.Reply)
		if summaryBytes > byteBudget || summaryToks > budgetTokens {
			hasSummary = false
		} else {
			size = summaryBytes
			estTokens = summaryToks
			if !unlimited && turnCap > 0 {
				turnCap--
			}
		}
	}

	var history []Exchange
	for i := end - 1; i >= start; i-- {
		if !unlimited && len(history) >= turnCap {
			break
		}
		t := c.Turns[i]
		if t.Reply.Phase != Done || t.Reply.Result == "" {
			continue
		}
		qText := formatTurnQuestionWithSteers(t)
		entryBytes := len(qText) + len(t.Reply.Result)
		if size+entryBytes > byteBudget {
			break
		}
		entryTokens := EstimateTokens(qText) + EstimateTokens(t.Reply.Result)
		if estTokens+entryTokens > budgetTokens {
			break
		}
		size += entryBytes
		estTokens += entryTokens
		history = append(history, Exchange{Question: qText, Reply: t.Reply.Result})
	}
	slices.Reverse(history)
	if hasSummary {
		out := make([]Exchange, 0, len(history)+1)
		out = append(out, summaryEx)
		out = append(out, history...)
		return out
	}
	return history
}

func latestModelLabel(turns []Turn, fallback string) string {
	for i := len(turns) - 1; i >= 0; i-- {
		if lbl := strings.TrimSpace(turns[i].Reply.ModelLabel); lbl != "" {
			return lbl
		}
	}
	return strings.TrimSpace(fallback)
}

func latestModelTarget(turns []Turn, fallback string) string {
	for i := len(turns) - 1; i >= 0; i-- {
		if tgt := strings.TrimSpace(turns[i].Reply.ModelTarget); tgt != "" {
			return tgt
		}
	}
	return strings.TrimSpace(fallback)
}

func latestWorkDir(turns []Turn, fallback string) string {
	if len(turns) > 0 {
		return strings.TrimSpace(turns[len(turns)-1].Request.WorkDir)
	}
	return strings.TrimSpace(fallback)
}

// AsTask takes a snapshot at the selected reply. Later turns and their
// permissions cannot change it. No job exists until the user confirms a plan.
func (c Conversation) AsTask(turnID string) (Task, error) {
	for i, t := range c.Turns {
		if t.Reply.ID != turnID || t.Reply.Phase != Done {
			continue
		}
		q := t.Request.clone()
		q.OriginReply = turnID
		// History supplies content only. A scheduler without an explicit current
		// execution policy must never inherit the old turn's tool grants.
		policy := requestSettingsOverlay(FailSafeSettings())
		policy.PlanMode = q.PlanMode || t.SnapshotPlanMode || c.PlanMode
		policy.WorkDir = q.WorkDir
		policy.ContextTurns = q.ContextTurns
		q = q.WithExecution(policy)
		q.AllowModelSwitch = false
		if q.ContextTurns == ContextTurnsUnlimited {
			q.Prior = c.PreviousForBudget(i, ContextTurnsUnlimited, t.Reply.ModelLabel)
		} else {
			q.Prior = c.previous(i, q.ContextTurns)
		}
		return Task{Request: q, Current: t.Reply.clone()}, nil
	}
	return Task{}, ErrInvalid
}

func (s *Service) ScheduleReply(t Task, plan Schedule) (string, error) {
	q := t.Request
	if !plan.Valid() || t.Current.Phase != Done || t.Current.Result == "" || q.Delivery != (Delivery{}) || !q.Chat || q.Validate() != nil {
		return "", ErrInvalid
	}
	if !s.runtime.available(q) {
		return "", ErrSource
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || len(s.unsaved) > 0 {
		return "", ErrStore
	}
	now := time.Now()
	t = Task{ID: uuid.NewString(), Request: q, Created: now, Schedule: plan, Next: plan.Next(now), Current: t.Current}.clone()
	t.Current.ID = uuid.NewString()
	t.Current.Log = append(t.Current.Log, Event{At: now, Phase: Done, Detail: "repeat"})
	if err := s.put(t); err != nil {
		return "", err
	}
	signal(s.wake)
	return t.ID, nil
}

// ScheduleProposal turns a user-confirmed inline ScheduleProposal into a durable scheduled Task.
func (s *Service) ScheduleProposal(prop ScheduleProposal, base Request, plan Schedule) (string, error) {
	t, _, err := s.ScheduleProposalWithStatus(prop, base, plan)
	if err != nil {
		return "", err
	}
	return t.ID, nil
}

// ScheduleProposalWithStatus turns a user-confirmed inline ScheduleProposal into
// a durable scheduled Task, reporting created=false along with the existing
// task's actual persisted schedule and delivery when OriginProposalID already exists.
func (s *Service) ScheduleProposalWithStatus(prop ScheduleProposal, base Request, plan Schedule) (Task, bool, error) {
	return s.commitScheduleProposal(prop, base, plan, nil)
}

func (s *Service) commitScheduleProposal(prop ScheduleProposal, base Request, plan Schedule, confirm func(Task) error) (Task, bool, error) {
	if !plan.Valid() || strings.TrimSpace(prop.Instruction) == "" {
		return Task{}, false, ErrInvalid
	}
	workDir := strings.TrimSpace(prop.WorkDir)
	if workDir == "" {
		workDir = strings.TrimSpace(base.WorkDir)
	}
	q := Request{
		OriginProposalID:    strings.TrimSpace(base.OriginProposalID),
		Chat:                true,
		UseHarness:          true,
		Instruction:         strings.TrimSpace(prop.Instruction),
		Paths:               slices.Clone(prop.Paths),
		Web:                 Web{URL: strings.TrimSpace(prop.WebURL), Link: strings.TrimSpace(prop.WebLink), Fields: strings.TrimSpace(prop.WebFields)},
		Engine:              base.Engine,
		Reviewer:            base.Reviewer,
		Language:            base.Language,
		WorkDir:             workDir,
		PermissionMode:      base.PermissionMode,
		Reasoning:           base.Reasoning,
		AllowCLIDelegate:    base.AllowCLIDelegate,
		PlanMode:            base.PlanMode || prop.PlanMode,
		DisableAutoCompact:  base.DisableAutoCompact,
		DisableProjectRules: base.DisableProjectRules,
		DisableMemory:       base.DisableMemory,
		DisableMCPBridge:    base.DisableMCPBridge,
		DisableHooks:        base.DisableHooks,
		SystemPrompt:        base.SystemPrompt,
		MaxSteps:            base.MaxSteps,
		ContextTurns:        base.ContextTurns,
		DisabledToolGroups:  slices.Clone(base.DisabledToolGroups),
		DisabledTools:       slices.Clone(base.DisabledTools),
		CustomTools:         cloneCustomTools(base.CustomTools),
		ScheduledTools:      slices.Clone(base.ScheduledTools),
	}
	// Never silently degrade an explicit external delivery channel to Draft;
	// populate full Delivery fields and let q.Validate() enforce required fields.
	if prop.DeliveryChannel != Draft {
		q.Delivery = Delivery{
			Channel:  prop.DeliveryChannel,
			Address:  strings.TrimSpace(prop.DeliveryAddress),
			Server:   strings.TrimSpace(prop.DeliveryServer),
			Account:  strings.TrimSpace(prop.DeliveryAccount),
			Password: prop.DeliveryPassword,
			Secret:   prop.DeliverySecret,
		}
	}
	if err := q.Validate(); err != nil {
		return Task{}, false, err
	}
	if !s.runtime.available(q) {
		return Task{}, false, ErrSource
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || len(s.unsaved) > 0 {
		return Task{}, false, ErrStore
	}
	if q.OriginProposalID != "" {
		for _, existing := range s.tasks {
			if existing.Request.OriginProposalID == q.OriginProposalID {
				if confirm != nil {
					if err := confirm(existing); err != nil {
						return Task{}, false, err
					}
				}
				return existing.clone(), false, nil
			}
		}
	}
	now := time.Now()
	title := strings.TrimSpace(prop.Title)
	if title == "" {
		title = chatTitle(q.Instruction)
	}
	t := Task{
		ID:       uuid.NewString(),
		Request:  q,
		Created:  now,
		Schedule: plan,
		Next:     plan.Next(now),
		Current: Receipt{
			ID:       uuid.NewString(),
			Started:  now,
			Finished: now,
			Phase:    Done,
			Result:   title,
			Log:      []Event{{At: now, Phase: Done, Detail: "schedule_proposal"}},
		},
	}.clone()
	if confirm != nil {
		// A staged task is never dispatched before its confirmed card is durable.
		staged := t
		staged.PendingConfirmation = true
		staged.Paused = true
		if err := s.disk.put(staged); err != nil {
			return Task{}, false, err
		}
		if err := confirm(t); err != nil {
			if removeErr := s.disk.remove(t.ID); removeErr != nil {
				return Task{}, false, errors.Join(err, removeErr)
			}
			return Task{}, false, err
		}
	}
	if err := s.put(t); err != nil {
		if confirm != nil {
			s.tasks[t.ID] = t
		}
		return Task{}, false, err
	}
	signal(s.wake)
	return t.clone(), true, nil
}

func (c Conversation) Matches(query string) bool {
	if query == "" {
		return true
	}
	if strings.Contains(strings.ToLower(c.Title), query) {
		return true
	}
	for _, turn := range c.Turns {
		if strings.Contains(strings.ToLower(turn.Request.Instruction), query) || strings.Contains(strings.ToLower(turn.Reply.Result), query) {
			return true
		}
	}
	return false
}

type activeRun struct {
	stopped    bool
	revoked    atomic.Bool
	engineID   string
	reviewerID string
	turnID     string
	cancel     context.CancelFunc
	broker     *approvalBroker
	live       *liveSink
	planActive *atomic.Bool
}

const (
	maxActiveTurns    = 512
	maxStoredTurns    = 2048
	maxChatJSONBytes  = 24 << 20
	maxSteerQueue     = 8
	maxFollowUpQueue  = 8
	compactChunkBytes = 64 << 10
)

// Conversation snapshots are immutable. Changes replace a single thread.
// All filesystem operations and search run outside the rendering thread.
type Chats struct {
	mu                          sync.Mutex
	disk                        store
	dataDir                     string
	rt                          *Runtime
	threads                     map[string]Conversation
	active                      map[string]*activeRun
	sideRuns                    map[*activeRun]struct{}
	undoing                     map[string]bool
	compacting                  map[string]bool
	sessionApproved             map[string]map[string]bool
	steerCh                     map[string]chan string
	followUp                    map[string][]Request
	followUpErr                 map[string]string
	dirty                       map[string]bool
	pendingBackupCleanup        map[string][]string
	pendingRewindCleanup        map[string]rewindCleanup
	externalArtifactRefProvider func() map[string]bool
	changes                     chan struct{}
	liveChanges                 chan struct{}
	damaged                     int
	ctx                         context.Context
	cancel                      context.CancelFunc
	unwatchCatalog              func()
	wg                          sync.WaitGroup
}

type FollowUpPreview struct {
	ID, Instruction string
	Count           int
}

type ChatSnapshot struct {
	FollowUps      map[string]FollowUpPreview
	Threads        []Conversation
	ByID           map[string]Conversation
	FollowUpErrors map[string]string
	Damaged        int
	SaveFailed     bool
}

func OpenChats(ctx context.Context, dir string, rt *Runtime) (*Chats, error) {
	if dir == "" || rt == nil {
		return nil, ErrStore
	}
	if rt.getDataDir() == "" {
		rt.SetDataDir(dir)
	}
	disk := taskStore(dir)
	entries, err := os.ReadDir(disk.root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, ErrStore
	}
	b := &Chats{
		disk:                 disk,
		dataDir:              dir,
		rt:                   rt,
		threads:              map[string]Conversation{},
		active:               map[string]*activeRun{},
		undoing:              map[string]bool{},
		compacting:           map[string]bool{},
		sessionApproved:      map[string]map[string]bool{},
		steerCh:              map[string]chan string{},
		followUp:             map[string][]Request{},
		followUpErr:          map[string]string{},
		dirty:                map[string]bool{},
		pendingBackupCleanup: map[string][]string{},
		pendingRewindCleanup: map[string]rewindCleanup{},
		changes:              make(chan struct{}, 1),
		liveChanges:          make(chan struct{}, 1),
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".chat") {
			continue
		}
		var c Conversation
		if disk.read(name, &c) != nil || uuid.Validate(c.ID) != nil || c.ID+".chat" != name || len(c.Turns) == 0 || c.Title == "" {
			b.damaged++
			continue
		}
		if c.CompactedUntil < 0 || c.CompactedUntil > len(c.Turns) || !utf8.ValidString(c.CompactedSummary) || len(c.CompactedSummary) > maxCompactedSummaryBytes {
			b.damaged++
			continue
		}
		valid := true
		for _, t := range c.Turns {
			if !t.Request.Chat || t.Request.Validate() != nil || t.Request.Delivery != (Delivery{}) || len(t.Request.Prior) > 0 || uuid.Validate(t.Reply.ID) != nil {
				valid = false
				break
			}
		}
		if !valid {
			b.damaged++
			continue
		}
		if c.Last().Reply.Phase.Busy() {
			// A stopped or crashed chat is never automatically re-sent.
			r := &c.Turns[len(c.Turns)-1].Reply
			now := time.Now()
			finalizeInterruptedSteps(r.Steps, "interrupted", now)
			r.Phase = Interrupted
			if c.recoverOutbound(r.ID) {
				r.Phase = Uncertain
				r.Error = "delivery_uncertain"
			}
			r.Finished = now
			if disk.write(name, c) != nil {
				b.dirty[c.ID] = true
			}
		}
		if c.ModelLabel == "" {
			c.ModelLabel = latestModelLabel(c.Turns, "")
		}
		if c.ModelTarget == "" {
			c.ModelTarget = latestModelTarget(c.Turns, "")
		}
		if c.WorkDir == "" {
			c.WorkDir = latestWorkDir(c.Turns, "")
		}
		b.threads[c.ID] = c
	}
	b.ctx, b.cancel = context.WithCancel(ctx)
	b.unwatchCatalog = rt.watchCatalog(b.onCatalogChanged)
	return b, nil
}

// onCatalogChanged drains pending steer messages and marks queued follow-ups whose engines
// were removed from Runtime; subsequent iterations/retries/subagents are blocked in runHarness.
func (b *Chats) onCatalogChanged() {
	b.mu.Lock()
	changed := false
	for tid, run := range b.active {
		if run == nil || run.engineID == "" {
			continue
		}
		if b.rt.available(Request{Engine: run.engineID, Reviewer: run.reviewerID}) {
			continue
		}
		if ch := b.steerCh[tid]; ch != nil {
			for {
				select {
				case <-ch:
					changed = true
				default:
					goto drainedSteer
				}
			}
		}
	drainedSteer:
	}
	for tid, q := range b.followUp {
		if len(q) == 0 {
			continue
		}
		if !b.rt.available(q[0]) && b.followUpErr[tid] != string(ErrSource) {
			b.followUpErr[tid] = string(ErrSource)
			changed = true
		}
	}
	b.mu.Unlock()
	if changed {
		signal(b.liveChanges)
		signal(b.changes)
	}
}

// RevokeEngines immediately cancels all in-flight turns bound to any of the revoked engine IDs
// (used when the user explicitly disables local Agent reuse or deletes a custom model).
func (b *Chats) RevokeEngines(ids ...string) {
	if b == nil || len(ids) == 0 {
		return
	}
	revoked := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			revoked[id] = true
		}
	}
	if len(revoked) == 0 {
		return
	}
	b.mu.Lock()
	changed := false
	for tid, run := range b.active {
		if run == nil || (!revoked[run.engineID] && !revoked[run.reviewerID]) {
			continue
		}
		run.revoked.Store(true)
		run.stopped = true
		if run.cancel != nil {
			run.cancel()
		}
		if ch := b.steerCh[tid]; ch != nil {
			for {
				select {
				case <-ch:
				default:
					goto drainedRevoked
				}
			}
		}
	drainedRevoked:
		changed = true
	}
	for run := range b.sideRuns {
		if revoked[run.engineID] {
			run.revoked.Store(true)
			run.cancel()
		}
	}
	for tid, q := range b.followUp {
		if len(q) > 0 && (revoked[q[0].Engine] || revoked[q[0].Reviewer]) {
			if b.followUpErr[tid] != string(ErrSource) {
				b.followUpErr[tid] = string(ErrSource)
				changed = true
			}
		}
	}
	b.mu.Unlock()
	if changed {
		signal(b.liveChanges)
		signal(b.changes)
	}
}

func (b *Chats) Changes() <-chan struct{}     { return b.changes }
func (b *Chats) LiveChanges() <-chan struct{} { return b.liveChanges }

// LiveState returns a zero-disk-I/O in-memory snapshot of an active streaming turn.
func (b *Chats) LiveState(threadID string) (LiveTurnState, bool) {
	b.mu.Lock()
	run := b.active[threadID]
	pendingFU := len(b.followUp[threadID])
	b.mu.Unlock()
	if run == nil || run.live == nil {
		return LiveTurnState{}, false
	}
	snap := run.live.snapshot()
	snap.PendingFollowUps = pendingFU
	return snap, true
}

func (b *Chats) IsBusy(threadID string) bool {
	b.mu.Lock()
	busy := b.active[threadID] != nil || b.undoing[threadID] || b.compacting[threadID]
	b.mu.Unlock()
	return busy
}

func (b *Chats) IsCompacting(threadID string) bool {
	b.mu.Lock()
	compacting := b.compacting[threadID]
	b.mu.Unlock()
	return compacting
}

func (b *Chats) ActiveTurnID(threadID string) string {
	b.mu.Lock()
	run := b.active[threadID]
	b.mu.Unlock()
	if run == nil {
		return ""
	}
	return run.turnID
}

func (b *Chats) FollowUpError(threadID string) string {
	b.mu.Lock()
	msg := b.followUpErr[threadID]
	b.mu.Unlock()
	return msg
}

func (b *Chats) Snapshot() ChatSnapshot {
	b.mu.Lock()
	out := ChatSnapshot{
		FollowUps:      make(map[string]FollowUpPreview, len(b.followUp)),
		Damaged:        b.damaged,
		SaveFailed:     len(b.dirty) > 0,
		ByID:           make(map[string]Conversation, len(b.threads)),
		Threads:        make([]Conversation, 0, len(b.threads)),
		FollowUpErrors: maps.Clone(b.followUpErr),
	}
	for id, requests := range b.followUp {
		if len(requests) > 0 {
			out.FollowUps[id] = FollowUpPreview{ID: requests[0].followUpID, Instruction: requests[0].Instruction, Count: len(requests)}
		}
	}
	for id, c := range b.threads {
		cp := c.clone()
		out.ByID[id] = cp
		out.Threads = append(out.Threads, cp)
	}
	b.mu.Unlock()
	slices.SortFunc(out.Threads, func(a, c Conversation) int {
		if a.Pinned != c.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		return c.Updated.Compare(a.Updated)
	})
	return out
}

func chatTitle(v string) string {
	title := []rune(strings.Join(strings.Fields(v), " "))
	if len(title) > 48 {
		return string(title[:47]) + "…"
	}
	return string(title)
}

func normalizeChatRequest(q Request) (Request, error) {
	if q.OriginReply != "" || len(q.Prior) > 0 || q.Delivery != (Delivery{}) || q.Web.Fields != "" {
		return Request{}, ErrScope
	}
	q = q.clone()
	q.Chat = true
	q.Instruction = strings.TrimSpace(q.Instruction)
	q.WorkDir = strings.TrimSpace(q.WorkDir)
	q.SystemPrompt = strings.TrimSpace(q.SystemPrompt)
	q.SkillSlug = strings.TrimSpace(q.SkillSlug)
	if len(q.ImagePaths) > 0 {
		imgs := make([]string, 0, len(q.ImagePaths))
		for _, img := range q.ImagePaths {
			if s := strings.TrimSpace(img); s != "" {
				imgs = append(imgs, s)
			}
		}
		q.ImagePaths = imgs
	}
	if err := q.Validate(); err != nil {
		return Request{}, err
	}
	return q, nil
}

func lastTurnEngine(turns []Turn) string {
	for i := len(turns) - 1; i >= 0; i-- {
		if eng := strings.TrimSpace(turns[i].Request.Engine); eng != "" {
			return eng
		}
	}
	return ""
}

func checkModelSwitch(turns []Turn, newEngine string, allowSwitch bool) error {
	if allowSwitch || len(turns) == 0 {
		return nil
	}
	prev := lastTurnEngine(turns)
	if prev != "" && strings.TrimSpace(newEngine) != prev {
		return ErrModelChanged
	}
	return nil
}

func activeTurnCount(c Conversation) int {
	comp := c.CompactedUntil
	if comp < 0 {
		comp = 0
	}
	if comp > len(c.Turns) {
		comp = len(c.Turns)
	}
	return len(c.Turns) - comp
}

// trimCompactedArchive bounds total stored turns after compaction by trimming the
// oldest already-compacted turns while keeping CompactedUntil >= 1 so
// CompactedSummary remains active and valid across restarts.
func trimCompactedArchive(c *Conversation) {
	if len(c.Turns) < maxStoredTurns {
		return
	}
	if c.CompactedUntil <= 1 || strings.TrimSpace(c.CompactedSummary) == "" {
		return
	}
	comp := min(c.CompactedUntil, len(c.Turns))
	maxDrop := comp - 1
	if maxDrop <= 0 {
		return
	}
	targetLen := maxStoredTurns - 64
	drop := len(c.Turns) - targetLen
	if drop <= 0 {
		return
	}
	if drop > maxDrop {
		drop = maxDrop
	}
	c.Turns = slices.Clone(c.Turns[drop:])
	c.CompactedUntil = comp - drop
}

func (b *Chats) Send(id, lastID string, q Request, allowModelSwitch bool) (string, error) {
	allowSwitch := allowModelSwitch || q.AllowModelSwitch
	q, err := normalizeChatRequest(q)
	if err != nil {
		return "", err
	}
	if !b.rt.available(q) {
		return "", ErrSource
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		return "", ErrStore
	}
	c, ok := b.threads[id]
	if !ok && id != "" {
		return "", ErrInvalid
	}
	if b.active[id] != nil || b.undoing[id] || b.compacting[id] || c.Last().Reply.ID != lastID || len(b.active) >= MaxActive {
		return "", ErrBusy
	}
	if ok && len(c.Turns) > 0 {
		if err := checkModelSwitch(c.Turns, q.Engine, allowSwitch); err != nil {
			return "", err
		}
	}
	if !ok {
		c.ID = uuid.NewString()
		c.Title = chatTitle(q.Instruction)
	}
	if activeTurnCount(c) >= maxActiveTurns {
		return "", ErrChatFull
	}
	trimCompactedArchive(&c)
	if len(c.Turns) >= maxStoredTurns {
		return "", ErrChatFull
	}
	now := time.Now()
	c.Updated = now
	r := Receipt{ID: uuid.NewString(), Started: now, Phase: Collecting}
	if src, ok := b.rt.source(q.Engine); ok {
		r.ModelLabel = src.Label
		r.ModelTarget = src.Target
	}
	if r.ModelLabel != "" {
		c.ModelLabel = r.ModelLabel
	}
	if r.ModelTarget != "" {
		c.ModelTarget = r.ModelTarget
	}
	c.WorkDir = q.WorkDir
	c.Turns = append(slices.Clip(c.Turns), Turn{Request: q, Reply: r})
	// Reserve space for even a fully escaped response before making the call.
	if raw, e := json.Marshal(c); e != nil || len(raw) > maxChatJSONBytes {
		return "", ErrChatFull
	}
	if err := b.disk.write(c.ID+".chat", c); err != nil {
		return "", err
	}
	delete(b.followUpErr, c.ID)
	b.startTurnLocked(c)
	return c.ID, nil
}

func requestSettingsOverlay(cfg Settings) Request {
	return Request{
		PermissionMode:      cfg.PermissionMode,
		Reasoning:           cfg.Reasoning,
		AllowCLIDelegate:    cfg.CLIDelegateEnabled(),
		DisableAutoCompact:  cfg.DisableAutoCompact,
		DisableProjectRules: cfg.DisableProjectRules,
		DisableMemory:       cfg.DisableMemory,
		DisableMCPBridge:    cfg.DisableMCPBridge,
		DisableHooks:        cfg.DisableHooks,
		SystemPrompt:        cfg.SystemPrompt,
		MaxSteps:            cfg.MaxSteps,
		ContextTurns:        cfg.ContextTurns,
		DisabledToolGroups:  slices.Clone(cfg.DisabledToolGroups),
		DisabledTools:       slices.Clone(cfg.DisabledTools),
		CustomTools:         cloneCustomTools(cfg.CustomTools),
	}
}

// Regenerate re-runs the last turn in threadID after refreshing current user
// settings and permissions from disk (engaging FailSafeSettings on load error).
func (b *Chats) Regenerate(threadID string) error {
	cfg, err := LoadSettings(b.dataDir)
	if err != nil {
		cfg = FailSafeSettings()
	}
	return b.regenerate(threadID, requestSettingsOverlay(cfg), true, strings.TrimSpace(cfg.DefaultWorkDir))
}

// RegenerateWith re-runs the last turn in threadID applying current user
// settings/permissions from current while preserving the original turn's
// instruction, attachments, web target, and skill content.
func (b *Chats) RegenerateWith(threadID string, current Request) error {
	return b.regenerate(threadID, current, false, "")
}

func (b *Chats) regenerate(threadID string, current Request, fromDiskSettings bool, defaultWorkDir string) error {
	b.mu.Lock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		b.mu.Unlock()
		return ErrStore
	}
	c, ok := b.threads[threadID]
	if !ok || len(c.Turns) == 0 {
		b.mu.Unlock()
		return ErrInvalid
	}
	if b.active[threadID] != nil || b.undoing[threadID] || b.compacting[threadID] || len(b.active) >= MaxActive {
		b.mu.Unlock()
		return ErrBusy
	}
	discardedTurn := c.Turns[len(c.Turns)-1].clone()
	orig := discardedTurn.Request.clone()
	q := orig
	q.PermissionMode = current.PermissionMode
	q.Reasoning = current.Reasoning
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
	q.AllowModelSwitch = current.AllowModelSwitch
	if fromDiskSettings {
		if strings.TrimSpace(q.WorkDir) == "" && defaultWorkDir != "" {
			q.WorkDir = defaultWorkDir
		}
		q.PlanMode = c.PlanMode
	} else {
		q.WorkDir = strings.TrimSpace(current.WorkDir)
		q.Reviewer = strings.TrimSpace(current.Reviewer)
		q.PlanMode = current.PlanMode
	}
	if eng := strings.TrimSpace(current.Engine); eng != "" {
		q.Engine = eng
	}
	if lang := strings.TrimSpace(current.Language); lang != "" {
		q.Language = lang
	}
	norm, err := normalizeChatRequest(q)
	if err != nil {
		b.mu.Unlock()
		return err
	}
	q = norm

	prevEngine := strings.TrimSpace(orig.Engine)
	if prevEngine == "" && len(c.Turns) > 1 {
		prevEngine = lastTurnEngine(c.Turns[:len(c.Turns)-1])
	}
	if prevEngine != "" && q.Engine != prevEngine && !q.AllowModelSwitch {
		b.mu.Unlock()
		return ErrModelChanged
	}
	if !b.rt.available(q) {
		b.mu.Unlock()
		return ErrSource
	}
	now := time.Now()
	r := Receipt{ID: uuid.NewString(), Started: now, Phase: Collecting}
	if src, ok := b.rt.source(q.Engine); ok {
		r.ModelLabel = src.Label
		r.ModelTarget = src.Target
	}
	if r.ModelLabel != "" {
		c.ModelLabel = r.ModelLabel
	}
	if r.ModelTarget != "" {
		c.ModelTarget = r.ModelTarget
	}
	c.WorkDir = q.WorkDir
	if c.CompactedUntil >= len(c.Turns) {
		c.CompactedSummary = ""
		c.CompactedUntil = 0
	}
	c.Turns = slices.Clone(c.Turns)
	if len(c.Turns) >= 2 {
		prev := c.Turns[len(c.Turns)-2]
		c.Todos = CloneTodoItems(prev.SnapshotTodos)
		c.TeamTasks = cloneTeamTasks(prev.SnapshotTeamTasks)
		c.PlanMode = q.PlanMode
	} else {
		c.Todos = nil
		c.TeamTasks = nil
		c.PlanMode = q.PlanMode
	}
	r.Steps = retainUndoSteps([]Turn{discardedTurn})
	c.Turns[len(c.Turns)-1].Request = q
	c.Turns[len(c.Turns)-1].Reply = r
	c.Turns[len(c.Turns)-1].SnapshotTodos = nil
	c.Turns[len(c.Turns)-1].SnapshotTeamTasks = nil
	c.Turns[len(c.Turns)-1].SnapshotPlanMode = false
	c.Updated = now
	if raw, e := json.Marshal(c); e != nil || len(raw) > maxChatJSONBytes {
		b.mu.Unlock()
		return ErrChatFull
	}
	if err := b.disk.write(c.ID+".chat", c); err != nil {
		b.mu.Unlock()
		return err
	}
	delete(b.followUpErr, c.ID)
	b.startTurnLocked(c)
	artifactPlan := b.collectTurnsArtifactsLocked(c.ID, false, []Turn{discardedTurn}, nil, nil)
	b.mu.Unlock()

	cleanupConversationArtifacts(artifactPlan, b.collectExternalArtifactRefs())
	return nil
}

// EditAndResend replaces turnID and any subsequent turns with a new Request and runs it.
func (b *Chats) EditAndResend(threadID, turnID string, newRequest Request) error {
	q, err := normalizeChatRequest(newRequest)
	if err != nil {
		return err
	}
	if !b.rt.available(q) {
		return ErrSource
	}
	b.mu.Lock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		b.mu.Unlock()
		return ErrStore
	}
	c, ok := b.threads[threadID]
	if !ok || len(c.Turns) == 0 {
		b.mu.Unlock()
		return ErrInvalid
	}
	if b.active[threadID] != nil || b.undoing[threadID] || b.compacting[threadID] || len(b.active) >= MaxActive {
		b.mu.Unlock()
		return ErrBusy
	}
	idx := -1
	for i, turn := range c.Turns {
		if turn.Reply.ID == turnID {
			idx = i
			break
		}
	}
	if idx < 0 {
		b.mu.Unlock()
		return ErrInvalid
	}
	if idx > 0 {
		if err := checkModelSwitch(c.Turns[:idx], q.Engine, q.AllowModelSwitch); err != nil {
			b.mu.Unlock()
			return err
		}
	}
	discardedTurns := cloneTurns(c.Turns[idx:])
	now := time.Now()
	r := Receipt{ID: uuid.NewString(), Started: now, Phase: Collecting}
	if src, ok := b.rt.source(q.Engine); ok {
		r.ModelLabel = src.Label
		r.ModelTarget = src.Target
	}
	if idx == 0 && c.Title == chatTitle(c.Turns[0].Request.Instruction) {
		c.Title = chatTitle(q.Instruction)
	}
	if c.CompactedUntil > idx {
		c.CompactedSummary = ""
		c.CompactedUntil = 0
	}
	if idx > 0 {
		prev := c.Turns[idx-1]
		c.Todos = CloneTodoItems(prev.SnapshotTodos)
		c.TeamTasks = cloneTeamTasks(prev.SnapshotTeamTasks)
		c.PlanMode = prev.SnapshotPlanMode
	} else {
		c.Todos = nil
		c.TeamTasks = nil
		c.PlanMode = q.PlanMode
	}
	r.Steps = retainUndoSteps(discardedTurns)
	c.Turns = append(slices.Clone(c.Turns[:idx]), Turn{Request: q, Reply: r})
	c.ModelLabel = latestModelLabel(c.Turns, r.ModelLabel)
	c.ModelTarget = latestModelTarget(c.Turns, r.ModelTarget)
	c.WorkDir = latestWorkDir(c.Turns, q.WorkDir)
	c.Updated = now
	if raw, e := json.Marshal(c); e != nil || len(raw) > maxChatJSONBytes {
		b.mu.Unlock()
		return ErrChatFull
	}
	if err := b.disk.write(c.ID+".chat", c); err != nil {
		b.mu.Unlock()
		return err
	}
	delete(b.followUpErr, c.ID)
	b.startTurnLocked(c)
	artifactPlan := b.collectTurnsArtifactsLocked(c.ID, false, discardedTurns, nil, nil)
	b.mu.Unlock()

	cleanupConversationArtifacts(artifactPlan, b.collectExternalArtifactRefs())
	return nil
}

func (b *Chats) dispatchTurnLocked(c Conversation, q Request) error {
	q.followUpID = ""
	if err := q.Validate(); err != nil {
		return err
	}
	if len(c.Turns) > 0 {
		if err := checkModelSwitch(c.Turns, q.Engine, q.AllowModelSwitch); err != nil {
			return err
		}
	}
	if activeTurnCount(c) >= maxActiveTurns {
		return ErrChatFull
	}
	trimCompactedArchive(&c)
	if len(c.Turns) >= maxStoredTurns {
		return ErrChatFull
	}
	if len(b.active) >= MaxActive {
		return ErrBusy
	}
	if !b.rt.available(q) {
		return ErrSource
	}
	now := time.Now()
	c.Updated = now
	r := Receipt{ID: uuid.NewString(), Started: now, Phase: Collecting}
	if src, ok := b.rt.source(q.Engine); ok {
		r.ModelLabel = src.Label
		r.ModelTarget = src.Target
	}
	if r.ModelLabel != "" {
		c.ModelLabel = r.ModelLabel
	}
	if r.ModelTarget != "" {
		c.ModelTarget = r.ModelTarget
	}
	c.WorkDir = q.WorkDir
	c.Turns = append(slices.Clip(c.Turns), Turn{Request: q, Reply: r})
	if raw, e := json.Marshal(c); e != nil || len(raw) > maxChatJSONBytes {
		return ErrChatFull
	}
	if err := b.disk.write(c.ID+".chat", c); err != nil {
		return err
	}
	delete(b.followUpErr, c.ID)
	b.startTurnLocked(c)
	return nil
}

func (b *Chats) startTurnLocked(c Conversation) {
	b.threads[c.ID] = c
	turn := c.Last()
	ctx, stop := context.WithTimeout(b.ctx, RunTimeout)
	threadID := c.ID
	turnID := turn.Reply.ID
	modelLabel := turn.Reply.ModelLabel

	sink := newLiveSink(threadID, turnID, modelLabel, func() {
		signal(b.liveChanges)
	}, func(p Phase) {
		b.mu.Lock()
		cur, exists := b.threads[threadID]
		if exists && len(cur.Turns) > 0 && cur.Turns[len(cur.Turns)-1].Reply.ID == turnID {
			cur.Turns = slices.Clone(cur.Turns)
			cur.Turns[len(cur.Turns)-1].Reply.Phase = p
			b.threads[threadID] = cur
		}
		b.mu.Unlock()
		signal(b.changes)
	})

	sink.steps = cloneSteps(turn.Reply.Steps)
	broker := newApprovalBroker(b.sessionApproved[threadID], func(toolName string) {
		b.mu.Lock()
		if b.sessionApproved[threadID] == nil {
			b.sessionApproved[threadID] = map[string]bool{}
		}
		b.sessionApproved[threadID][toolName] = true
		b.mu.Unlock()
	})

	planActive := new(atomic.Bool)
	planActive.Store(c.PlanMode || turn.Request.PlanMode)
	run := &activeRun{
		engineID:   strings.TrimSpace(turn.Request.Engine),
		reviewerID: strings.TrimSpace(turn.Request.Reviewer),
		turnID:     turnID,
		cancel:     stop,
		broker:     broker,
		live:       sink,
		planActive: planActive,
	}
	b.steerCh[threadID] = make(chan string, maxSteerQueue)
	b.active[threadID] = run
	b.wg.Add(1)
	go b.answer(ctx, c, run)
	signal(b.liveChanges)
	signal(b.changes)
}

const ErrChatFull Fault = "chat_full"

func (b *Chats) answer(ctx context.Context, c Conversation, run *activeRun) {
	defer b.wg.Done()
	t := Task{Request: c.Last().Request.clone(), Current: c.Last().Reply}
	src, hasSrc := b.rt.source(t.Request.Engine)
	if hasSrc {
		if t.Current.ModelLabel == "" {
			t.Current.ModelLabel = src.Label
		}
		if t.Current.ModelTarget == "" {
			t.Current.ModelTarget = src.Target
		}
	}
	usedHarness := false
	usedStream := false
	var hOutcome harnessOutcome
	var err error

	defer func() {
		if recover() != nil {
			err = ErrModel
		}
		b.mu.Lock()
		liveSnap := run.live.snapshot()
		defer b.mu.Unlock()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if run.revoked.Load() || errors.Is(err, ErrSource) {
			t.Current.SourceRevoked = true
			err = ErrSource
		}
		run.cancel()
		var leftoverSteers []string
		if ch := b.steerCh[c.ID]; ch != nil {
			for {
				select {
				case msg := <-ch:
					if msg = strings.TrimSpace(msg); msg != "" {
						leftoverSteers = append(leftoverSteers, msg)
					}
				default:
					goto drainedLeftoverSteers
				}
			}
		}
	drainedLeftoverSteers:
		delete(b.active, c.ID)
		delete(b.steerCh, c.ID)
		now := time.Now()

		if usedHarness || usedStream {
			if liveSnap.ModelLabel != "" {
				t.Current.ModelLabel = liveSnap.ModelLabel
			}
			if hOutcome.ResolvedTarget != "" {
				t.Current.ModelTarget = hOutcome.ResolvedTarget
			}
			t.Current.setHits(liveSnap.Services)
			t.Current.Thinking = strings.TrimSpace(liveSnap.Thinking)
			t.Current.Steps = liveSnap.Steps
			if len(hOutcome.Evidence) > 0 {
				t.Current.Evidence = slices.Clone(hOutcome.Evidence)
			}
			if len(hOutcome.SteeredMessages) > 0 {
				t.Current.SteeredMessages = slices.Clone(hOutcome.SteeredMessages)
			} else if len(liveSnap.SteeredMessages) > 0 {
				t.Current.SteeredMessages = slices.Clone(liveSnap.SteeredMessages)
			}
			if liveSnap.Calls > 0 {
				t.Current.Calls = liveSnap.Calls
				t.Current.InputTokens = liveSnap.Usage.InputTokens
				t.Current.OutputTokens = liveSnap.Usage.OutputTokens
				t.Current.CacheReadTokens = liveSnap.Usage.CacheReadTokens
				t.Current.ReasoningTokens = liveSnap.Usage.ReasoningTokens
				if sum := liveSnap.Usage.InputTokens + liveSnap.Usage.OutputTokens; sum > 0 {
					t.Current.Tokens = sum
				}
			}
			if hOutcome.LastPromptTokens > 0 {
				t.Current.LastPromptTokens = hOutcome.LastPromptTokens
				t.Current.LastOutputTokens = hOutcome.LastOutputTokens
			} else if liveSnap.LastPromptTokens > 0 {
				t.Current.LastPromptTokens = liveSnap.LastPromptTokens
				t.Current.LastOutputTokens = liveSnap.LastOutputTokens
			}
			if hOutcome.SubagentInputTokens > 0 || hOutcome.SubagentOutputTokens > 0 {
				t.Current.SubagentInputTokens = hOutcome.SubagentInputTokens
				t.Current.SubagentOutputTokens = hOutcome.SubagentOutputTokens
			} else if liveSnap.SubagentInputTokens > 0 || liveSnap.SubagentOutputTokens > 0 {
				t.Current.SubagentInputTokens = liveSnap.SubagentInputTokens
				t.Current.SubagentOutputTokens = liveSnap.SubagentOutputTokens
			}
			t.Current.SubagentCacheReadTokens = liveSnap.SubagentCacheReadTokens
			if hOutcome.SubagentCostUSD > 0 {
				t.Current.SubagentCostUSD = hOutcome.SubagentCostUSD
			} else if liveSnap.SubagentCostUSD > 0 {
				t.Current.SubagentCostUSD = liveSnap.SubagentCostUSD
			}
		}

		if cur, ok := b.threads[c.ID]; ok {
			c = cur
		}
		if c.recoverOutbound(t.Current.ID) {
			hOutcome.DeliveryUncertain = true
		}
		if err == nil || hOutcome.DeliveryUncertain {
			if usedHarness || usedStream {
				if txt := strings.TrimSpace(liveSnap.Text); txt != "" {
					t.Current.Result = txt
				}
				if hOutcome.Partial {
					t.Current.Partial = true
				}
			}
			if hOutcome.DeliveryUncertain {
				if err != nil {
					t.Current.Partial = true
					finalizeInterruptedSteps(t.Current.Steps, "delivery_uncertain", now)
				}
				expirePendingInteractiveCards(t.Current.Steps, "delivery_uncertain", now)
				t.Current.Error = "delivery_uncertain"
				t.transition(Uncertain, "delivery_uncertain", now)
			} else if hOutcome.Partial {
				reason := strings.TrimSpace(hOutcome.StopReason)
				if reason == "" {
					reason = "max_tokens"
				}
				expirePendingInteractiveCards(t.Current.Steps, reason, now)
				t.Current.Error = reason
				t.transition(Interrupted, reason, now)
			} else {
				expirePendingInteractiveCards(t.Current.Steps, "", now)
				t.transition(Done, "", now)
			}
		} else {
			reason := failure(err)
			if errors.Is(err, context.Canceled) {
				reason = "canceled"
			}
			if len(t.Current.Steps) > 0 {
				finalizeInterruptedSteps(t.Current.Steps, reason, now)
			}
			hasPartial := (usedHarness || usedStream) && (strings.TrimSpace(liveSnap.Text) != "" || strings.TrimSpace(liveSnap.Thinking) != "" || len(liveSnap.Steps) > 0)
			if hasPartial {
				t.Current.Result = strings.TrimSpace(liveSnap.Text)
				t.Current.Partial = true
			} else {
				t.Current.Result = ""
			}
			switch {
			case b.ctx.Err() != nil:
				t.transition(Interrupted, "", now)
			case errors.Is(err, context.Canceled):
				t.transition(Canceled, "", now)
			default:
				t.Current.Error = failure(err)
				t.transition(Failed, t.Current.Error, now)
			}
		}
		c.Turns = slices.Clone(c.Turns)
		lastIdx := len(c.Turns) - 1
		c.Turns[lastIdx].Reply = t.Current.clone()
		if usedHarness {
			c.Todos = CloneTodoItems(liveSnap.Todos)
			c.TeamTasks = cloneTeamTasks(liveSnap.TeamTasks)
			c.PlanMode = hOutcome.PlanMode
		}
		if len(hOutcome.OutboundAttempts) > 0 {
			c.OutboundAttempts = mergeOutboundAttempts(c.OutboundAttempts, hOutcome.OutboundAttempts)
		}
		c.Turns[lastIdx].SnapshotTodos = CloneTodoItems(c.Todos)
		c.Turns[lastIdx].SnapshotTeamTasks = cloneTeamTasks(c.TeamTasks)
		c.Turns[lastIdx].SnapshotPlanMode = c.PlanMode
		if t.Current.ModelLabel != "" {
			c.ModelLabel = t.Current.ModelLabel
		}
		if t.Current.ModelTarget != "" {
			c.ModelTarget = t.Current.ModelTarget
		}
		c.WorkDir = t.Request.WorkDir
		c.Updated = now
		b.threads[c.ID] = c
		if b.disk.write(c.ID+".chat", c) != nil {
			b.dirty[c.ID] = true
		}
		if len(leftoverSteers) > 0 && !run.stopped && b.ctx.Err() == nil {
			queued := make([]Request, 0, len(leftoverSteers)+len(b.followUp[c.ID]))
			for _, text := range leftoverSteers {
				q := Request{Chat: true, Engine: t.Request.Engine, Language: t.Request.Language, Instruction: text, followUpID: uuid.NewString()}.WithExecution(t.Request)
				q.PlanMode = c.PlanMode
				queued = append(queued, q)
			}
			b.followUp[c.ID] = append(queued, b.followUp[c.ID]...)
			if err != nil {
				b.followUpErr[c.ID] = failure(err)
			}
		}
		if err == nil && !hOutcome.Partial && !hOutcome.DeliveryUncertain && b.ctx.Err() == nil && len(b.dirty) == 0 && len(b.followUp[c.ID]) > 0 {
			nextReq := b.followUp[c.ID][0]
			if dispatchErr := b.dispatchTurnLocked(c, nextReq); dispatchErr == nil {
				if len(b.followUp[c.ID]) == 1 {
					delete(b.followUp, c.ID)
				} else {
					b.followUp[c.ID] = slices.Clone(b.followUp[c.ID][1:])
				}
				delete(b.followUpErr, c.ID)
			} else {
				b.followUpErr[c.ID] = failure(dispatchErr)
			}
		}
		signal(b.liveChanges)
		signal(b.changes)
	}()

	if !t.Request.DisableAutoCompact && len(c.Turns) > 1 {
		compactMaxTurns := t.Request.ContextTurns
		if compactMaxTurns <= 0 {
			compactMaxTurns = ContextTurnsUnlimited
		}
		ran, _ := b.compactWithRange(ctx, c.ID, t.Request.Engine, true, true, t.Current.ModelLabel, compactMaxTurns, run)
		if ctx.Err() != nil {
			err = ctx.Err()
			return
		}
		if ran {
			b.mu.Lock()
			if latest, ok := b.threads[c.ID]; ok {
				c = latest.clone()
			}
			b.mu.Unlock()
		}
	}

	t.Request.Prior = c.PreviousForBudget(len(c.Turns)-1, t.Request.ContextTurns, t.Current.ModelLabel)

	// Re-check engine availability right before dispatching network I/O (after optional compaction).
	if liveSrc, ok := b.rt.source(t.Request.Engine); ok {
		src, hasSrc = liveSrc, true
	} else {
		err = ErrSource
		return
	}

	if hasSrc && src.RunTurn != nil {
		usedHarness = true
		hOutcome, err = runHarness(ctx, b.rt, b.dataDir, t.Request, src, run.broker, run.live, harnessRunOpts{
			threadID:           c.ID,
			turnID:             t.Current.ID,
			modelLabel:         t.Current.ModelLabel,
			priorOutbound:      slices.Clone(c.OutboundAttempts),
			checkpointOutbound: func(a OutboundAttempt) error { return b.checkpointOutbound(c.ID, a) },
			initialPlanMode:    c.PlanMode || t.Request.PlanMode,
			initialTodos:       CloneTodoItems(c.Todos),
			initialTeamTasks:   cloneTeamTasks(c.TeamTasks),
			planActive:         run.planActive,
			isPlanMode:         func() bool { return run.planActive.Load() },
			steerFn:            func() []string { return b.DrainSteer(c.ID) },
		})
		return
	}

	if hasSrc && src.Stream != nil && t.Request.Reviewer == "" && len(t.Request.Paths) == 0 && t.Request.Web == (Web{}) {
		usedStream = true
		run.live.setPhase(Writing)
		system := "You are a helpful conversational assistant. Respond naturally in the user's language, respecting corrections and follow-up questions. UI locale: " + t.Request.Language + ". Current local time: " + time.Now().Format("2006-01-02 15:04 MST") + "."
		if pref := capUTF8Bytes(strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(t.Request.SystemPrompt, ""), "\x00", "")), MaxSystemPromptBytes); pref != "" {
			system += "\n\nUser preferences (follow unless they conflict with safety or tool authority rules):\n" + pref
		}
		var ans Answer
		ans, err = src.Stream(ctx, system, t.Request.Prior, t.Request.Instruction, func(delta string) {
			run.live.appendText(delta)
		})
		t.Current.Calls = 1
		t.Current.Tokens = ans.Tokens
		if ans.ResolvedTarget != "" {
			t.Current.ModelTarget = ans.ResolvedTarget
		}
		if err == nil || ans.ResolvedTarget != "" {
			run.live.recordService(src.hit(ans.ResolvedTarget, ans.ResolvedUpstream))
		}
		if err == nil && strings.TrimSpace(run.live.snapshot().Text) == "" && strings.TrimSpace(ans.Text) != "" {
			run.live.appendText(ans.Text)
		}
		return
	}

	err = b.rt.prepare(ctx, &t, func(p Phase, detail string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		t.transition(p, detail, time.Now())
		run.live.setPhase(p)
		return nil
	})
}

func expirePendingInteractiveCards(steps []AgentStep, reason string, now time.Time) {
	if reason == "" {
		reason = "expired"
	}
	for i := range steps {
		if ps := steps[i].PlanState; ps != nil && ps.Status == PlanAwaitingApproval {
			ps.Status = PlanRejected
			ps.Active = false
			if strings.TrimSpace(ps.Feedback) == "" {
				ps.Feedback = reason
			}
			ps.UpdatedAt = now
		}
		if q := steps[i].Question; q != nil && !q.Answered {
			q.Answered = true
			if strings.TrimSpace(q.Answer) == "" {
				q.Answer = "(" + reason + ")"
			}
		}
	}
}

func finalizeInterruptedSteps(steps []AgentStep, reason string, now time.Time) {
	for i := range steps {
		if steps[i].Status == StepRunning || steps[i].Status == StepWaitingApproval || steps[i].Status == StepApproved {
			steps[i].Status = StepError
			if steps[i].Error == "" {
				steps[i].Error = reason
			}
			steps[i].FinishedAt = now
			if !steps[i].StartedAt.IsZero() {
				steps[i].DurationMs = now.Sub(steps[i].StartedAt).Milliseconds()
			}
		}
		for j := range steps[i].Subagents {
			if steps[i].Subagents[j].Status == StepRunning {
				steps[i].Subagents[j].Status = StepError
				if steps[i].Subagents[j].Error == "" {
					steps[i].Subagents[j].Error = reason
				}
				steps[i].Subagents[j].FinishedAt = now
				if !steps[i].Subagents[j].StartedAt.IsZero() {
					steps[i].Subagents[j].DurationMs = now.Sub(steps[i].Subagents[j].StartedAt).Milliseconds()
				}
			}
		}
	}
	expirePendingInteractiveCards(steps, reason, now)
}

// ResolveApproval delivers a user's inline ApproveOnce / ApproveSession / DenyAction decision to a paused Harness turn.
func (b *Chats) ResolveApproval(threadID, turnID, stepID string, decision ApprovalDecision) error {
	if !decision.Valid() || threadID == "" || turnID == "" || stepID == "" {
		return ErrInput
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return ErrStore
	}
	run := b.active[threadID]
	if run == nil || run.turnID != turnID || run.broker == nil {
		return ErrInvalid
	}
	toolName, ok := run.broker.peekPending(stepID)
	if !ok {
		return ErrInvalid
	}
	if decision == ApproveSession {
		if b.sessionApproved[threadID] == nil {
			b.sessionApproved[threadID] = map[string]bool{}
		}
		b.sessionApproved[threadID][toolName] = true
	}
	if c, exists := b.threads[threadID]; exists && len(c.Turns) > 0 && c.Turns[len(c.Turns)-1].Reply.ID == turnID {
		snap := run.live.snapshot()
		for i := range snap.Steps {
			if snap.Steps[i].ID == stepID {
				if decision == DenyAction {
					snap.Steps[i].Status = StepDenied
				} else {
					snap.Steps[i].Status = StepApproved
				}
			}
		}
		c.Turns = slices.Clone(c.Turns)
		c.Turns[len(c.Turns)-1].Reply.Steps = snap.Steps
		b.threads[threadID] = c
		if b.disk.write(c.ID+".chat", c) != nil {
			b.dirty[c.ID] = true
		}
	}
	run.broker.resolve(stepID, decision)
	signal(b.liveChanges)
	signal(b.changes)
	return nil
}

func normalizedFilePathKey(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	c := filepath.Clean(trimmed)
	if runtime.GOOS == "windows" {
		return strings.ToLower(c)
	}
	return c
}

func sameFilePath(a, b string) bool {
	ca := normalizedFilePathKey(a)
	cb := normalizedFilePathKey(b)
	return ca != "" && cb != "" && ca == cb
}

func stepTouchedPaths(st AgentStep) []string {
	var paths []string
	if strings.TrimSpace(st.UndoTargetPath) != "" {
		paths = append(paths, st.UndoTargetPath)
	}
	if len(st.UndoMoves) > 0 && strings.TrimSpace(st.UndoMoveRoot) != "" {
		for _, m := range st.UndoMoves {
			paths = append(paths, filepath.Join(st.UndoMoveRoot, m.Name))
			paths = append(paths, filepath.Join(st.UndoMoveRoot, m.Destination))
		}
	}
	return paths
}

func stepsSharePath(a, b AgentStep) bool {
	pa := stepTouchedPaths(a)
	if len(pa) == 0 {
		return false
	}
	pb := stepTouchedPaths(b)
	if len(pb) == 0 {
		return false
	}
	for _, x := range pa {
		for _, y := range pb {
			if sameFilePath(x, y) {
				return true
			}
		}
	}
	return false
}

// UndoStep atomically reverts a completed undoable write_file, edit_file, export_artifact, or organize_folder step.
func (b *Chats) UndoStep(threadID, turnID, stepID string) error {
	b.mu.Lock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		b.mu.Unlock()
		return ErrStore
	}
	c, ok := b.threads[threadID]
	if !ok {
		b.mu.Unlock()
		return ErrInvalid
	}
	if b.active[threadID] != nil || b.undoing[threadID] || b.compacting[threadID] {
		b.mu.Unlock()
		return ErrBusy
	}
	var targetStep *AgentStep
	targetTI, targetSI := -1, -1
	for ti := range c.Turns {
		if c.Turns[ti].Reply.ID != turnID {
			continue
		}
		for si := range c.Turns[ti].Reply.Steps {
			if c.Turns[ti].Reply.Steps[si].ID == stepID {
				cp := c.Turns[ti].Reply.Steps[si].clone()
				targetStep = &cp
				targetTI, targetSI = ti, si
				break
			}
		}
		break
	}
	if targetStep == nil || !targetStep.CanUndo() {
		b.mu.Unlock()
		return ErrInvalid
	}
	// Refuse undoing an earlier step if any later non-undone step touched the same file path(s).
	for ti := targetTI; ti < len(c.Turns); ti++ {
		startSI := 0
		if ti == targetTI {
			startSI = targetSI + 1
		}
		for si := startSI; si < len(c.Turns[ti].Reply.Steps); si++ {
			later := c.Turns[ti].Reply.Steps[si]
			if later.Undone || (later.Status != StepDone && !later.CanUndo()) {
				continue
			}
			if stepsSharePath(*targetStep, later) {
				b.mu.Unlock()
				return fmt.Errorf("%w: a later step modified the same file", ErrConflict)
			}
		}
	}
	b.undoing[threadID] = true
	dataDir := b.dataDir
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.undoing, threadID)
		b.mu.Unlock()
	}()

	// Execute filesystem rollback outside b.mu (keeping UndoBackupPath intact
	// until .chat persistence succeeds!).
	bakPath, err := revertStepFiles(b.ctx, *targetStep, dataDir)
	if err != nil {
		return err
	}

	b.mu.Lock()
	cur, ok := b.threads[threadID]
	if !ok {
		b.mu.Unlock()
		return ErrInvalid
	}
	cur = cur.clone()
	updated := false
	for ti := range cur.Turns {
		if cur.Turns[ti].Reply.ID != turnID {
			continue
		}
		for si := range cur.Turns[ti].Reply.Steps {
			if cur.Turns[ti].Reply.Steps[si].ID == stepID {
				cur.Turns[ti].Reply.Steps[si].Undone = true
				updated = true
				break
			}
		}
		break
	}
	if !updated {
		b.mu.Unlock()
		return ErrInvalid
	}
	// Persist in-memory Undone=true BEFORE writing .chat so RetrySave() never
	// overwrites the reverted step back to Undone=false on disk write failure.
	b.threads[threadID] = cur
	if err := b.disk.write(cur.ID+".chat", cur); err != nil {
		b.dirty[cur.ID] = true
		if bakPath != "" {
			b.queuePendingBackupCleanupLocked(cur.ID, bakPath)
		}
		b.mu.Unlock()
		signal(b.changes)
		return err
	}
	pending := b.takePendingBackupCleanupLocked(cur.ID)
	if bakPath != "" {
		pending = append(pending, bakPath)
	}
	backupPlan := b.collectTurnsArtifactsLocked(cur.ID, false, nil, pending, nil)
	b.mu.Unlock()

	cleanupConversationArtifacts(backupPlan, b.collectExternalArtifactRefs())
	signal(b.changes)
	return nil
}

// ConfirmScheduleProposal promotes an inline propose_schedule card into a real Service scheduled task.
func (b *Chats) ConfirmScheduleProposal(threadID, turnID, stepID string, svc *Service, override *Schedule) (string, error) {
	return b.ConfirmScheduleProposalWithDelivery(threadID, turnID, stepID, svc, override, nil)
}

// ConfirmScheduleProposalWithDelivery atomically and idempotently promotes an inline
// propose_schedule card into a durable Service scheduled task with optional schedule
// and delivery overrides (e.g. full SMTP configuration supplied by the user).
func (b *Chats) ConfirmScheduleProposalWithDelivery(
	threadID, turnID, stepID string,
	svc *Service,
	override *Schedule,
	overrideDelivery *Delivery,
) (string, error) {
	return b.ConfirmScheduleWithExecution(threadID, turnID, stepID, svc, override, overrideDelivery, nil)
}

// ConfirmScheduleWithExecution serializes live updates, durable approval and turn
// completion. Only the local scheduler can promote a staged task to runnable.
func (b *Chats) ConfirmScheduleWithExecution(threadID, turnID, stepID string, svc *Service, override *Schedule, overrideDelivery *Delivery, current *Request) (string, error) {
	if svc == nil || threadID == "" || turnID == "" || stepID == "" {
		return "", ErrInvalid
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		return "", ErrStore
	}
	c, ok := b.threads[threadID]
	if !ok {
		return "", ErrInvalid
	}
	if b.undoing[threadID] || b.compacting[threadID] {
		return "", ErrBusy
	}
	idx := slices.IndexFunc(c.Turns, func(t Turn) bool { return t.Reply.ID == turnID })
	if idx < 0 {
		return "", ErrInvalid
	}
	c.Turns = slices.Clone(c.Turns)
	turn := &c.Turns[idx]
	baseReq := turn.Request.clone()
	threadPlanMode := c.PlanMode || baseReq.PlanMode || turn.SnapshotPlanMode
	var live *liveSink
	if run := b.active[threadID]; run != nil && run.turnID == turnID && run.live != nil {
		live = run.live
		turn.Reply.Steps = live.snapshot().Steps
		threadPlanMode = threadPlanMode || (run.planActive != nil && run.planActive.Load())
	} else {
		turn.Reply.Steps = cloneSteps(turn.Reply.Steps)
	}
	si := slices.IndexFunc(turn.Reply.Steps, func(s AgentStep) bool { return s.ID == stepID && s.ScheduleProposal != nil })
	if si < 0 {
		return "", ErrInvalid
	}
	card := turn.Reply.Steps[si].ScheduleProposal
	if card.Confirmed || card.Dismissed {
		return card.TaskID, ErrInvalid
	}
	prop := card.clone()
	plan := prop.Schedule()
	if override != nil {
		plan = *override
	}
	if strings.TrimSpace(prop.WorkDir) == "" {
		prop.WorkDir = baseReq.WorkDir
	}
	if current != nil {
		baseReq = baseReq.WithExecution(*current)
		baseReq.WorkDir = prop.WorkDir
	}
	if overrideDelivery != nil {
		prop.DeliveryChannel = overrideDelivery.Channel
		prop.DeliveryAddress = strings.TrimSpace(overrideDelivery.Address)
		prop.DeliveryServer = strings.TrimSpace(overrideDelivery.Server)
		prop.DeliveryAccount = strings.TrimSpace(overrideDelivery.Account)
		prop.DeliveryPassword = overrideDelivery.Password
		prop.DeliverySecret = overrideDelivery.Secret
	}
	baseReq.OriginProposalID = threadID + ":" + turnID + ":" + stepID
	baseReq.PlanMode = baseReq.PlanMode || threadPlanMode
	task, _, err := svc.commitScheduleProposal(*prop, baseReq, plan, func(task Task) error {
		applyConfirmed := func(p *ScheduleProposal) {
			p.Confirmed = true
			p.TaskID = task.ID
			p.Repeat = task.Schedule.Repeat
			p.Hour = task.Schedule.Hour
			p.Minute = task.Schedule.Minute
			p.Day = task.Schedule.Day
			p.WorkDir = strings.TrimSpace(task.Request.WorkDir)
			p.PlanMode = task.Request.PlanMode
			p.DeliveryChannel = task.Request.Delivery.Channel
			p.DeliveryAddress = strings.TrimSpace(task.Request.Delivery.Address)
			p.DeliveryServer = strings.TrimSpace(task.Request.Delivery.Server)
			p.DeliveryAccount = strings.TrimSpace(task.Request.Delivery.Account)
			p.DeliveryPassword = ""
			p.DeliverySecret = ""
		}
		applyConfirmed(card)
		if err := b.disk.write(threadID+".chat", c); err != nil {
			return err
		}
		b.threads[threadID] = c
		if live != nil {
			live.updateStep(stepID, func(st *AgentStep) { st.ScheduleProposal = card.clone() })
		}
		signal(b.liveChanges)
		signal(b.changes)
		return nil
	})
	return task.ID, err
}

// DismissScheduleProposal marks an inline schedule proposal card as dismissed.
func (b *Chats) DismissScheduleProposal(threadID, turnID, stepID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		return ErrStore
	}
	if run := b.active[threadID]; run != nil && run.turnID == turnID && run.live != nil {
		found := false
		confirmed := false
		run.live.updateStep(stepID, func(st *AgentStep) {
			if st.ScheduleProposal != nil {
				found = true
				if st.ScheduleProposal.Confirmed {
					confirmed = true
					return
				}
				st.ScheduleProposal.Dismissed = true
			}
		})
		if confirmed {
			return ErrInvalid
		}
		if found {
			signal(b.liveChanges)
			return nil
		}
	}
	cur, ok := b.threads[threadID]
	if !ok {
		return ErrInvalid
	}
	cur = cur.clone()
	updated := false
	for ti := range cur.Turns {
		if cur.Turns[ti].Reply.ID != turnID {
			continue
		}
		for si := range cur.Turns[ti].Reply.Steps {
			if cur.Turns[ti].Reply.Steps[si].ID == stepID && cur.Turns[ti].Reply.Steps[si].ScheduleProposal != nil {
				p := cur.Turns[ti].Reply.Steps[si].ScheduleProposal
				if p.Confirmed {
					return ErrInvalid
				}
				p.Dismissed = true
				updated = true
				break
			}
		}
		break
	}
	if !updated {
		return ErrInvalid
	}
	if err := b.disk.write(cur.ID+".chat", cur); err != nil {
		b.dirty[cur.ID] = true
		return err
	}
	b.threads[threadID] = cur
	signal(b.changes)
	return nil
}

const compactTimeout = 45 * time.Second

type virtualFileState struct {
	existed bool
	sha256  string
}

func lookupMoveAfterHash(hashes map[string]string, destAbs string) string {
	if len(hashes) == 0 {
		return ""
	}
	if h, ok := hashes[destAbs]; ok {
		return h
	}
	clean := filepath.Clean(destAbs)
	if h, ok := hashes[clean]; ok {
		return h
	}
	for k, v := range hashes {
		if sameFilePath(k, clean) {
			return v
		}
	}
	return ""
}

func verifyStepRevertSafe(st AgentStep, dataDir string) error {
	return verifyStepRevertWithVirtual(st, dataDir, nil)
}

func verifyStepRevertWithVirtual(st AgentStep, dataDir string, virtual map[string]virtualFileState) error {
	if len(st.UndoMoves) > 0 && st.UndoMoveRoot != "" {
		if isHardBlockedWritePath(st.UndoMoveRoot, dataDir) {
			return ErrScope
		}
		if len(st.UndoMoveAfterHashes) == 0 {
			return fmt.Errorf("%w: step missing moved file content hashes", ErrConflict)
		}
		type plannedUpdate struct {
			destKey string
			srcKey  string
			srcSHA  string
		}
		var updates []plannedUpdate
		for _, m := range st.UndoMoves {
			destAbs := filepath.Clean(filepath.Join(st.UndoMoveRoot, m.Destination))
			srcAbs := filepath.Clean(filepath.Join(st.UndoMoveRoot, m.Name))
			destKey := normalizedFilePathKey(destAbs)
			srcKey := normalizedFilePathKey(srcAbs)

			var destExisted bool
			var destSHA string
			if virtual != nil {
				if vf, ok := virtual[destKey]; ok {
					destExisted = vf.existed
					destSHA = vf.sha256
				} else {
					var err error
					destSHA, destExisted, err = sha256File(destAbs)
					if err != nil {
						return fmt.Errorf("%w: moved file unreadable (%s)", ErrConflict, m.Destination)
					}
				}
			} else {
				var err error
				destSHA, destExisted, err = sha256File(destAbs)
				if err != nil {
					return fmt.Errorf("%w: moved file unreadable (%s)", ErrConflict, m.Destination)
				}
			}
			if !destExisted {
				return fmt.Errorf("%w: moved file missing (%s)", ErrConflict, m.Destination)
			}
			wantHash := lookupMoveAfterHash(st.UndoMoveAfterHashes, destAbs)
			if wantHash == "" {
				return fmt.Errorf("%w: moved file missing expected content hash (%s)", ErrConflict, m.Destination)
			}
			if destSHA != wantHash {
				return fmt.Errorf("%w: moved file modified since step (%s)", ErrConflict, m.Destination)
			}

			var srcExisted bool
			if virtual != nil {
				if vf, ok := virtual[srcKey]; ok {
					srcExisted = vf.existed
				} else {
					_, statErr := os.Lstat(srcAbs)
					srcExisted = !errors.Is(statErr, os.ErrNotExist)
				}
			} else {
				_, statErr := os.Lstat(srcAbs)
				srcExisted = !errors.Is(statErr, os.ErrNotExist)
			}
			if srcExisted {
				return fmt.Errorf("%w: original path already exists (%s)", ErrConflict, m.Name)
			}
			updates = append(updates, plannedUpdate{destKey: destKey, srcKey: srcKey, srcSHA: destSHA})
		}
		if virtual != nil {
			for _, u := range updates {
				virtual[u.destKey] = virtualFileState{existed: false}
				virtual[u.srcKey] = virtualFileState{existed: true, sha256: u.srcSHA}
			}
		}
		return nil
	}

	if st.UndoTargetPath == "" {
		return ErrInvalid
	}
	if isHardBlockedWritePath(st.UndoTargetPath, dataDir) {
		return ErrScope
	}
	if strings.TrimSpace(st.UndoAfterSHA256) == "" {
		return fmt.Errorf("%w: step missing target content hash", ErrConflict)
	}

	var bakSHA string
	if st.UndoExisted {
		if strings.TrimSpace(st.UndoBeforeSHA256) == "" {
			return fmt.Errorf("%w: step missing original backup content hash", ErrConflict)
		}
		if st.UndoBackupPath == "" {
			return fmt.Errorf("%w: missing undo backup", ErrFile)
		}
		undoRoot := filepath.Join(dataDir, "assistant", "undo")
		if !isPathWithin(st.UndoBackupPath, undoRoot) {
			return ErrScope
		}
		bakBytes, err := os.ReadFile(st.UndoBackupPath)
		if err != nil {
			return fmt.Errorf("%w: undo backup unreadable", ErrFile)
		}
		bakSHA = sha256Bytes(bakBytes)
		if bakSHA != st.UndoBeforeSHA256 {
			return fmt.Errorf("%w: undo backup hash mismatch (%w)", ErrConflict, ErrFile)
		}
	}

	targetKey := normalizedFilePathKey(st.UndoTargetPath)
	var curExisted bool
	var curSHA string
	if virtual != nil {
		if vf, ok := virtual[targetKey]; ok {
			curExisted = vf.existed
			curSHA = vf.sha256
		} else {
			var err error
			curSHA, curExisted, err = sha256File(st.UndoTargetPath)
			if err != nil {
				return fmt.Errorf("%w: cannot inspect target file: %v", ErrConflict, err)
			}
		}
	} else {
		var err error
		curSHA, curExisted, err = sha256File(st.UndoTargetPath)
		if err != nil {
			return fmt.Errorf("%w: cannot inspect target file: %v", ErrConflict, err)
		}
	}

	if !curExisted || curSHA != st.UndoAfterSHA256 {
		return fmt.Errorf("%w: file modified since step", ErrConflict)
	}

	if virtual != nil {
		if st.UndoExisted {
			virtual[targetKey] = virtualFileState{existed: true, sha256: st.UndoBeforeSHA256}
		} else {
			virtual[targetKey] = virtualFileState{existed: false}
		}
	}
	return nil
}

// revertStepFiles reverts the target project file(s) of st without deleting
// st.UndoBackupPath; callers must clean up the returned backup path ONLY AFTER
// the updated .chat record has been persisted safely to disk.
func revertStepFiles(ctx context.Context, st AgentStep, dataDir string) (string, error) {
	if err := verifyStepRevertSafe(st, dataDir); err != nil {
		return "", err
	}
	if len(st.UndoMoves) > 0 && st.UndoMoveRoot != "" {
		return "", UndoMoves(ctx, st.UndoMoveRoot, st.UndoMoves)
	}
	if st.UndoExisted {
		orig, err := os.ReadFile(st.UndoBackupPath)
		if err != nil {
			return "", ErrFile
		}
		if strings.TrimSpace(st.UndoBeforeSHA256) == "" || sha256Bytes(orig) != st.UndoBeforeSHA256 {
			return "", fmt.Errorf("%w: undo backup hash mismatch (%w)", ErrConflict, ErrFile)
		}
		if err := writeProjectFileChecked(st.UndoTargetPath, orig, 0600, true, st.UndoAfterSHA256); err != nil {
			if errors.Is(err, ErrConflict) || errors.Is(err, ErrScope) {
				return "", err
			}
			return "", fmt.Errorf("%w: %v", ErrFile, err)
		}
		return st.UndoBackupPath, nil
	}
	if err := removeProjectFileChecked(st.UndoTargetPath, st.UndoAfterSHA256); err != nil {
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrScope) {
			return "", err
		}
		return "", fmt.Errorf("%w: %v", ErrFile, err)
	}
	return "", nil
}

// ResolvePlan delivers the user's approval or revision feedback to a paused exit_plan_mode step.
func (b *Chats) ResolvePlan(threadID, stepID string, dec PlanDecision) error {
	threadID = strings.TrimSpace(threadID)
	stepID = strings.TrimSpace(stepID)
	if threadID == "" || stepID == "" {
		return ErrInput
	}
	b.mu.Lock()
	if b.ctx.Err() != nil {
		b.mu.Unlock()
		return ErrStore
	}
	rt := b.rt
	b.mu.Unlock()
	if rt == nil || rt.plans == nil {
		return ErrInvalid
	}
	if !rt.plans.Resolve(threadID, stepID, dec) {
		return ErrInvalid
	}
	signal(b.liveChanges)
	signal(b.changes)
	return nil
}

// ResolveQuestion delivers the user's answer to a paused ask_user_question step.
func (b *Chats) ResolveQuestion(threadID, stepID string, ans QuestionAnswer) error {
	threadID = strings.TrimSpace(threadID)
	stepID = strings.TrimSpace(stepID)
	if threadID == "" || stepID == "" {
		return ErrInput
	}
	b.mu.Lock()
	if b.ctx.Err() != nil {
		b.mu.Unlock()
		return ErrStore
	}
	rt := b.rt
	b.mu.Unlock()
	if rt == nil || rt.questions == nil {
		return ErrInvalid
	}
	if !rt.questions.Resolve(threadID, stepID, ans) {
		return ErrInvalid
	}
	signal(b.liveChanges)
	signal(b.changes)
	return nil
}

// SetPlanMode toggles read-only Plan Mode for threadID (persisted on Conversation and reflected live if active).
func (b *Chats) SetPlanMode(threadID string, active bool) error {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return ErrInvalid
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		return ErrStore
	}
	c, ok := b.threads[threadID]
	if !ok {
		return ErrInvalid
	}
	if b.undoing[threadID] || b.compacting[threadID] {
		return ErrBusy
	}
	c = c.clone()
	c.PlanMode = active
	if b.active[threadID] == nil && len(c.Turns) > 0 {
		c.Turns[len(c.Turns)-1].SnapshotPlanMode = active
	}
	c.Updated = time.Now()
	if err := b.disk.write(c.ID+".chat", c); err != nil {
		b.dirty[c.ID] = true
		return err
	}
	b.threads[threadID] = c
	if run := b.active[threadID]; run != nil {
		if run.planActive != nil {
			run.planActive.Store(active)
		}
		if run.live != nil {
			status := PlanIdle
			if active {
				status = PlanDrafting
			}
			run.live.setPlan(PlanState{
				Active:    active,
				Status:    status,
				UpdatedAt: time.Now(),
			})
		}
		signal(b.liveChanges)
	}
	signal(b.changes)
	return nil
}

// ContextBreakdown aggregates ContextStats alongside active rules, memory files, MCP statuses, and skill count.
func (b *Chats) ContextBreakdown(threadID string, s Settings, modelName string) ContextBreakdownInfo {
	var c Conversation
	b.mu.Lock()
	if tid := strings.TrimSpace(threadID); tid != "" {
		if existing, ok := b.threads[tid]; ok {
			c = existing.clone()
		}
	}
	dataDir := b.dataDir
	rt := b.rt
	b.mu.Unlock()

	workDir := strings.TrimSpace(c.WorkDir)
	if workDir == "" {
		workDir = strings.TrimSpace(s.DefaultWorkDir)
	}
	maxTurns := normalizeContextTurns(s.ContextTurns)
	info := ContextBreakdownInfo{
		Stats: c.ContextStats(maxTurns, modelName),
	}
	if info.Stats.WorkDir == "" {
		info.Stats.WorkDir = workDir
	}
	if s.ProjectRulesEnabled() {
		userHome, _ := os.UserHomeDir()
		pi := LoadProjectInstructions(workDir, userHome)
		info.RuleSources = pi.Sources
	}
	if s.MemoryEnabled() {
		_, memFiles := LoadMemoryPrompt(dataDir, workDir)
		info.MemoryFiles = memFiles
	}
	if s.MCPBridgeEnabled() && rt != nil {
		info.MCPStatuses = rt.MCPStatus()
	}
	if rt != nil {
		info.SkillsCount = len(rt.SkillsForWorkDir(workDir))
	} else {
		info.SkillsCount = len(DiscoverSkills(workDir, nil))
	}
	return info
}

// Compact summarizes completed turns up to the current end of threadID into
// CompactedSummary and advances CompactedUntil so subsequent turns receive
// the compact summary instead of old raw turns.
func (b *Chats) Compact(ctx context.Context, threadID, engineID string) error {
	return b.CompactWithOptions(ctx, threadID, engineID, false)
}

// CompactWithOptions summarizes completed turns of threadID using engineID,
// enforcing ErrModelChanged when switching away from the thread's active engine
// unless allowModelSwitch is true.
func (b *Chats) CompactWithOptions(ctx context.Context, threadID, engineID string, allowModelSwitch bool) error {
	_, err := b.compactWithRange(ctx, threadID, engineID, allowModelSwitch, false, "", 0, nil)
	return err
}

// AutoCompactIfNeeded checks NeedsAutoCompact(stats) for threadID and, when
// triggered, summarizes only [CompactedUntil .. len(Turns)-retainTurns] while
// keeping the recent 20% tail (retainTurns = max(2, len(activeTurns)/5))
// verbatim. Returns (true, nil) when compaction ran and persisted.
func (b *Chats) AutoCompactIfNeeded(ctx context.Context, threadID, engineID, modelName string, maxTurns int) (bool, error) {
	return b.compactWithRange(ctx, threadID, engineID, false, true, modelName, maxTurns, nil)
}

func (b *Chats) compactWithRange(ctx context.Context, threadID, engineID string, allowModelSwitch bool, autoTail bool, modelName string, maxTurns int, forRun *activeRun) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return false, ErrInvalid
	}

	b.mu.Lock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		b.mu.Unlock()
		return false, ErrStore
	}
	c, ok := b.threads[threadID]
	if !ok || len(c.Turns) == 0 {
		b.mu.Unlock()
		return false, ErrInvalid
	}
	if forRun == nil {
		if b.active[threadID] != nil || b.undoing[threadID] || b.compacting[threadID] {
			b.mu.Unlock()
			return false, ErrBusy
		}
	} else {
		if b.active[threadID] != forRun || b.undoing[threadID] || b.compacting[threadID] {
			b.mu.Unlock()
			return false, ErrBusy
		}
	}

	chosenEngine := strings.TrimSpace(engineID)
	if len(c.Turns) > 0 && chosenEngine != "" && !allowModelSwitch {
		if prevEngine := lastTurnEngine(c.Turns); prevEngine != "" && chosenEngine != prevEngine {
			b.mu.Unlock()
			return false, ErrModelChanged
		}
	}

	targetEnd := len(c.Turns)
	if autoTail {
		stats := c.ContextStats(maxTurns, modelName)
		if !NeedsAutoCompact(stats) {
			b.mu.Unlock()
			return false, nil
		}
		compactedUntil := c.CompactedUntil
		if compactedUntil < 0 {
			compactedUntil = 0
		}
		if compactedUntil > len(c.Turns) {
			compactedUntil = len(c.Turns)
		}
		var activeIdxs []int
		for i := compactedUntil; i < len(c.Turns); i++ {
			if c.Turns[i].Reply.Phase == Done && strings.TrimSpace(c.Turns[i].Reply.Result) != "" {
				activeIdxs = append(activeIdxs, i)
			}
		}
		if len(activeIdxs) < 2 {
			b.mu.Unlock()
			return false, nil
		}
		retainTurns := max(2, len(activeIdxs)/5)
		if len(activeIdxs) <= retainTurns {
			retainTurns = 1
		}
		targetEnd = activeIdxs[len(activeIdxs)-retainTurns]
		if targetEnd <= compactedUntil {
			b.mu.Unlock()
			return false, nil
		}
	} else {
		completed := 0
		for _, t := range c.Turns {
			if t.Reply.Phase == Done && strings.TrimSpace(t.Reply.Result) != "" {
				completed++
			}
		}
		if completed == 0 {
			b.mu.Unlock()
			return false, ErrInvalid
		}
	}

	snap := c.clone()
	snapPrefix := snap.clone()
	if targetEnd < len(snapPrefix.Turns) {
		snapPrefix.Turns = snapPrefix.Turns[:targetEnd]
	}
	if chosenEngine == "" {
		chosenEngine = lastTurnEngine(snap.Turns)
	}
	lang := ""
	for i := len(snap.Turns) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(snap.Turns[i].Request.Language); l != "" {
			lang = l
			break
		}
	}

	var initialSummary string
	if prev := strings.TrimSpace(snapPrefix.CompactedSummary); prev != "" && snapPrefix.CompactedUntil > 0 {
		initialSummary = prev
	}
	chunks := BuildCompactionSegmentChunks(snapPrefix, defaultCompactionChunkBytes)
	totalTimeout := compactTimeout
	if len(chunks) > 1 {
		totalTimeout = min(5*time.Minute, time.Duration(len(chunks))*compactTimeout)
	}
	compactCtx, cancel := context.WithTimeout(b.ctx, totalTimeout)
	var ownRun *activeRun
	b.compacting[threadID] = true
	if forRun == nil {
		ownRun = &activeRun{engineID: chosenEngine, cancel: cancel}
		b.active[threadID] = ownRun
		b.wg.Add(1)
	}
	b.mu.Unlock()
	signal(b.changes)

	stopLink := context.AfterFunc(ctx, cancel)
	cleaned := false
	defer func() {
		stopLink()
		cancel()
		if !cleaned {
			b.mu.Lock()
			delete(b.compacting, threadID)
			if ownRun != nil && b.active[threadID] == ownRun {
				delete(b.active, threadID)
			}
			b.mu.Unlock()
			signal(b.changes)
		}
		if ownRun != nil {
			b.wg.Done()
		}
	}()

	rolling := strings.TrimSpace(initialSummary)
	callChunk := func(prompt string) (string, error) {
		src, ok := b.rt.source(chosenEngine)
		if !ok || (ownRun != nil && ownRun.revoked.Load()) {
			return "", ErrSource
		}
		var observe func(ServiceHit)
		if forRun != nil && forRun.live != nil {
			observe = forRun.live.recordService
		}
		raw, err := callCompactModelSafe(compactCtx, src, lang, prompt, observe)
		if ownRun != nil && ownRun.revoked.Load() {
			return "", ErrSource
		}
		return raw, err
	}

	var summary string
	if chosenEngine != "" {
		if len(chunks) > 0 {
			for _, ch := range chunks {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				if b.ctx.Err() != nil {
					return false, b.ctx.Err()
				}
				if compactCtx.Err() != nil {
					return false, compactCtx.Err()
				}
				chunkPrompt := FormatCompactionSegmentChunk(rolling, ch)
				raw, callErr := callChunk(chunkPrompt)
				if errors.Is(callErr, ErrSource) {
					return false, ErrSource
				}
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				if b.ctx.Err() != nil {
					return false, b.ctx.Err()
				}
				if errors.Is(compactCtx.Err(), context.Canceled) {
					return false, context.Canceled
				}
				text := strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(raw, ""), "\x00", ""))
				if callErr != nil || text == "" {
					// NEVER fall back to lossy local extractive summary or advance CompactedUntil on model failure!
					if callErr != nil {
						return false, callErr
					}
					return false, ErrModel
				}
				if len(text) > maxCompactedSummaryBytes {
					return false, ErrLimit
				}
				rolling = text
			}
			summary = rolling
		} else if rolling != "" {
			chunkPrompt := FormatCompactionSegmentChunk(rolling, nil)
			raw, callErr := callChunk(chunkPrompt)
			if errors.Is(callErr, ErrSource) {
				return false, ErrSource
			}
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			if b.ctx.Err() != nil {
				return false, b.ctx.Err()
			}
			if errors.Is(compactCtx.Err(), context.Canceled) {
				return false, context.Canceled
			}
			text := strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(raw, ""), "\x00", ""))
			if callErr != nil || text == "" {
				if callErr != nil {
					return false, callErr
				}
				return false, ErrModel
			}
			summary = text
		}
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if b.ctx.Err() != nil {
		return false, b.ctx.Err()
	}
	if errors.Is(compactCtx.Err(), context.Canceled) {
		return false, context.Canceled
	}
	if summary == "" {
		// Only reached when no model engine is configured at all (chosenEngine == "").
		summary = buildLocalCompactSummary(snapPrefix)
	}
	summary = strings.TrimSpace(summary)
	if len(summary) > maxCompactedSummaryBytes {
		return false, ErrLimit
	}
	if summary == "" {
		summary = "Compacted conversation."
	}

	b.mu.Lock()
	if ctx.Err() != nil {
		b.mu.Unlock()
		return false, ctx.Err()
	}
	if b.ctx.Err() != nil {
		b.mu.Unlock()
		return false, b.ctx.Err()
	}
	cur, ok := b.threads[threadID]
	if !ok {
		b.mu.Unlock()
		return false, ErrInvalid
	}
	cur = cur.clone()
	cur.CompactedSummary = summary
	cur.CompactedUntil = min(targetEnd, len(cur.Turns))
	trimCompactedArchive(&cur)
	cur.Updated = time.Now()
	if err := b.disk.write(cur.ID+".chat", cur); err != nil {
		b.mu.Unlock()
		return false, err
	}
	b.threads[threadID] = cur
	delete(b.compacting, threadID)
	if ownRun != nil && b.active[threadID] == ownRun {
		delete(b.active, threadID)
	}
	cleaned = true
	b.mu.Unlock()
	signal(b.changes)
	return true, nil
}

func callCompactModelSafe(ctx context.Context, src Source, language, transcript string, observe func(ServiceHit)) (text string, err error) {
	defer func() {
		if recover() != nil {
			text = ""
			err = ErrModel
		}
	}()
	return summarizeForCompact(ctx, src, language, transcript, observe)
}

func summarizeForCompact(ctx context.Context, src Source, language, transcript string, observe func(ServiceHit)) (string, error) {
	system := "You are a conversation compactor. Summarize the conversation concisely in the same language as the user's messages. Preserve key goals, constraints, facts, file paths, decisions, and open next steps. Omit filler and pleasantries. Output clean structured Markdown only. Do not invoke tools."
	if lang := strings.TrimSpace(language); lang != "" {
		system += " UI locale: " + lang + "."
	}
	userPrompt := "Summarize the following conversation so it can replace earlier chat history without losing critical context:\n\n" + transcript

	switch {
	case src.Generate != nil:
		ans, err := src.Generate(ctx, system, userPrompt)
		if err != nil {
			return "", err
		}
		if observe != nil {
			observe(src.hit(ans.ResolvedTarget, ans.ResolvedUpstream))
		}
		return ans.Text, nil
	case src.RunTurn != nil:
		resp, err := src.runObserved(ctx, inference.TurnRequest{
			System: system,
			Messages: []ir.CanonicalMessage{{
				Role:   "user",
				Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: userPrompt}},
			}},
			MaxTokens: 2048,
		}, inference.TurnCallbacks{}, observe)
		if err != nil {
			return "", err
		}
		if resp.Partial || resp.StopReason == "max_tokens" {
			return "", errPartialTruncated
		}
		return extractBlocksText(resp.Blocks), nil
	case src.Converse != nil:
		ans, err := src.Converse(ctx, system, nil, userPrompt)
		if err != nil {
			return "", err
		}
		return ans.Text, nil
	case src.Stream != nil:
		var streamed strings.Builder
		var exceeded bool
		ans, err := src.Stream(ctx, system, nil, userPrompt, func(delta string) {
			if streamed.Len()+len(delta) <= maxCompactedSummaryBytes {
				streamed.WriteString(delta)
			} else {
				exceeded = true
			}
		})
		if err != nil {
			return "", err
		}
		if exceeded {
			return "", ErrLimit
		}
		if txt := strings.TrimSpace(streamed.String()); txt != "" {
			return txt, nil
		}
		return ans.Text, nil
	default:
		return "", ErrSource
	}
}

func (b *Chats) Stop(id, lastID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if run := b.active[id]; run != nil && b.threads[id].Last().Reply.ID == lastID {
		delete(b.followUp, id)
		delete(b.followUpErr, id)
		run.stopped = true
		run.cancel()
		signal(b.changes)
		return nil
	}
	return ErrBusy
}

func (b *Chats) Update(id, lastID, title string, pinned bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.threads[id]
	if !ok || b.ctx.Err() != nil || b.active[id] != nil || b.undoing[id] || b.compacting[id] || b.dirty[id] || c.Last().Reply.ID != lastID {
		return ErrBusy
	}
	title = strings.Join(strings.Fields(title), " ")
	if title == "" || utf8.RuneCountInString(title) > 120 {
		return ErrInput
	}
	c.Title = title
	c.Pinned = pinned
	if e := b.disk.write(id+".chat", c); e != nil {
		return e
	}
	b.threads[id] = c
	signal(b.changes)
	return nil
}

// SetExternalArtifactRefProvider registers a callback returning file paths
// currently referenced outside Chats (e.g. active scheduled tasks and composer drafts).
func (b *Chats) SetExternalArtifactRefProvider(fn func() map[string]bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.externalArtifactRefProvider = fn
	b.mu.Unlock()
}

// collectExternalArtifactRefs returns normalized file path keys referenced by
// active scheduled Service tasks (via Runtime.listTasks) and any external ref
// provider (e.g. UI composer drafts). Must be called WITHOUT holding b.mu.
func (b *Chats) collectExternalArtifactRefs() map[string]bool {
	refs := make(map[string]bool)
	if b == nil {
		return refs
	}
	b.mu.Lock()
	fn := b.externalArtifactRefProvider
	rt := b.rt
	b.mu.Unlock()

	addPath := func(p string) {
		if key := normalizedFilePathKey(p); key != "" {
			refs[key] = true
		}
	}
	if rt != nil {
		for _, task := range rt.listTasks() {
			for _, p := range task.Request.Paths {
				addPath(p)
			}
			for _, img := range task.Request.ImagePaths {
				addPath(img)
			}
			for _, st := range task.Current.Steps {
				addPath(st.UndoBackupPath)
				addPath(st.SpilledPath)
			}
			for _, h := range task.History {
				for _, st := range h.Steps {
					addPath(st.UndoBackupPath)
					addPath(st.SpilledPath)
				}
			}
		}
	}
	if fn != nil {
		for p, active := range fn() {
			if active {
				addPath(p)
			}
		}
	}
	return refs
}

func (b *Chats) queuePendingBackupCleanupLocked(threadID string, paths ...string) {
	existing := b.pendingBackupCleanup[threadID]
	seen := make(map[string]bool, len(existing))
	for _, p := range existing {
		if key := normalizedFilePathKey(p); key != "" {
			seen[key] = true
		}
	}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		key := normalizedFilePathKey(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		existing = append(existing, p)
	}
	if len(existing) > 0 {
		b.pendingBackupCleanup[threadID] = existing
	}
}

func (b *Chats) takePendingBackupCleanupLocked(threadID string) []string {
	pending := b.pendingBackupCleanup[threadID]
	delete(b.pendingBackupCleanup, threadID)
	return pending
}

type rewindCleanup struct {
	discarded []Turn
	keep      []string
}
type conversationArtifactPlan struct {
	convID        string
	stopJobs      bool
	dataDir       string
	rt            *Runtime
	files         []string
	spillPrefixes []string
	inUse         map[string]bool
}

// collectConversationArtifactsLocked gathers all managed files owned by c that
// are not referenced by any other surviving thread or excludePaths. Caller must
// hold b.mu and have already removed c.ID from b.threads.
func (b *Chats) collectConversationArtifactsLocked(c Conversation, excludePaths ...string) conversationArtifactPlan {
	return b.collectTurnsArtifactsLocked(c.ID, true, c.Turns, nil, excludePaths)
}

// collectTurnsArtifactsLocked gathers managed files owned by discardedTurns and
// extraBackups that are not referenced by any surviving turn in b.threads or
// excludePaths. Caller must hold b.mu AFTER updating/removing threadID in b.threads.
func (b *Chats) collectTurnsArtifactsLocked(
	convID string,
	wholeConversation bool,
	discardedTurns []Turn,
	extraBackups []string,
	excludePaths []string,
) conversationArtifactPlan {
	plan := conversationArtifactPlan{
		convID:   convID,
		stopJobs: wholeConversation,
		dataDir:  b.dataDir,
		rt:       b.rt,
		inUse:    make(map[string]bool),
	}
	for otherID, other := range b.threads {
		isDirty := b.dirty[otherID]
		for _, turn := range other.Turns {
			for _, st := range turn.Reply.Steps {
				if st.UndoBackupPath != "" && (!st.Undone || isDirty) {
					plan.inUse[normalizedFilePathKey(st.UndoBackupPath)] = true
				}
				if st.SpilledPath != "" {
					plan.inUse[normalizedFilePathKey(st.SpilledPath)] = true
				}
			}
			for _, img := range turn.Request.ImagePaths {
				if img != "" {
					plan.inUse[normalizedFilePathKey(img)] = true
				}
			}
			for _, p := range turn.Request.Paths {
				if p != "" {
					plan.inUse[normalizedFilePathKey(p)] = true
				}
			}
		}
	}
	// A failed rewind still owns its old on-disk attachments until that
	// conversation has been saved, even if a different thread saves first.
	for _, pending := range b.pendingRewindCleanup {
		for _, turn := range pending.discarded {
			for _, st := range turn.Reply.Steps {
				if st.UndoBackupPath != "" {
					plan.inUse[normalizedFilePathKey(st.UndoBackupPath)] = true
				}
				if st.SpilledPath != "" {
					plan.inUse[normalizedFilePathKey(st.SpilledPath)] = true
				}
			}
			for _, img := range turn.Request.ImagePaths {
				plan.inUse[normalizedFilePathKey(img)] = true
			}
			for _, p := range turn.Request.Paths {
				plan.inUse[normalizedFilePathKey(p)] = true
			}
		}
	}
	for _, requests := range b.followUp {
		for _, q := range requests {
			for _, p := range q.Paths {
				plan.inUse[normalizedFilePathKey(p)] = true
			}
			for _, p := range q.ImagePaths {
				plan.inUse[normalizedFilePathKey(p)] = true
			}
		}
	}
	for _, ex := range excludePaths {
		if key := normalizedFilePathKey(ex); key != "" {
			plan.inUse[key] = true
		}
	}
	if strings.TrimSpace(b.dataDir) == "" {
		return plan
	}
	undoRoot := filepath.Join(b.dataDir, "assistant", "undo")
	spillRoot := filepath.Join(b.dataDir, "assistant", "spill")
	attRoot := filepath.Join(b.dataDir, "assistant", "attachments")
	clipRoot := filepath.Join(b.dataDir, "assistant", "clipboard")
	imgRoot := filepath.Join(b.dataDir, "assistant", "images")

	seen := make(map[string]bool)
	addIfOwned := func(p string, allowedRoots ...string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		key := normalizedFilePathKey(p)
		if seen[key] || plan.inUse[key] {
			return
		}
		for _, root := range allowedRoots {
			if isPathWithin(p, root) {
				seen[key] = true
				plan.files = append(plan.files, p)
				return
			}
		}
	}

	if wholeConversation {
		if safeConv := sanitizeSpillToken(convID, ""); safeConv != "" {
			plan.spillPrefixes = append(plan.spillPrefixes, safeConv)
		}
	}
	for _, turn := range discardedTurns {
		if safeTurn := sanitizeSpillToken(turn.Reply.ID, ""); safeTurn != "" {
			plan.spillPrefixes = append(plan.spillPrefixes, safeTurn+"_")
		}
		for _, st := range turn.Reply.Steps {
			addIfOwned(st.UndoBackupPath, undoRoot)
			addIfOwned(st.SpilledPath, spillRoot)
		}
		for _, img := range turn.Request.ImagePaths {
			addIfOwned(img, attRoot, clipRoot, imgRoot)
		}
	}
	for _, bak := range extraBackups {
		addIfOwned(bak, undoRoot)
	}
	return plan
}

func cleanupConversationArtifacts(plan conversationArtifactPlan, extRefs map[string]bool) {
	if plan.stopJobs && plan.rt != nil && plan.rt.jobs != nil && strings.TrimSpace(plan.convID) != "" {
		plan.rt.jobs.StopByConversation(plan.convID)
	}
	for _, p := range plan.files {
		key := normalizedFilePathKey(p)
		if plan.inUse[key] || extRefs[key] {
			continue
		}
		_ = os.Remove(p)
	}
	if strings.TrimSpace(plan.dataDir) == "" || len(plan.spillPrefixes) == 0 {
		return
	}
	spillRoot := filepath.Join(plan.dataDir, "assistant", "spill")
	entries, err := os.ReadDir(spillRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		matched := false
		for _, pref := range plan.spillPrefixes {
			if strings.HasPrefix(name, pref) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		full := filepath.Join(spillRoot, name)
		key := normalizedFilePathKey(full)
		if isPathWithin(full, spillRoot) && !plan.inUse[key] && !extRefs[key] {
			_ = os.Remove(full)
		}
	}
}

func (b *Chats) Delete(id, lastID string) error {
	b.mu.Lock()
	c, ok := b.threads[id]
	if !ok || b.ctx.Err() != nil || b.active[id] != nil || b.undoing[id] || b.compacting[id] || c.Last().Reply.ID != lastID {
		b.mu.Unlock()
		return ErrBusy
	}
	for _, ext := range []string{".chat.bak", ".chat"} {
		if e := os.Remove(filepath.Join(b.disk.root, id+ext)); e != nil && !errors.Is(e, os.ErrNotExist) {
			b.mu.Unlock()
			return ErrStore
		}
	}
	deletedConv := c.clone()
	pendingBackups := b.takePendingBackupCleanupLocked(id)
	delete(b.threads, id)
	delete(b.dirty, id)
	delete(b.sessionApproved, id)
	delete(b.steerCh, id)
	delete(b.followUp, id)
	delete(b.followUpErr, id)
	artifactPlan := b.collectTurnsArtifactsLocked(deletedConv.ID, true, deletedConv.Turns, pendingBackups, nil)
	b.mu.Unlock()

	cleanupConversationArtifacts(artifactPlan, b.collectExternalArtifactRefs())
	signal(b.changes)
	return nil
}

func (b *Chats) RetrySave() error {
	b.mu.Lock()
	var result error
	var saved []string
	for id := range b.dirty {
		if b.disk.write(id+".chat", b.threads[id]) != nil {
			result = ErrStore
			continue
		}
		delete(b.dirty, id)
		saved = append(saved, id)
	}
	var plans []conversationArtifactPlan
	for _, id := range saved {
		pending := b.takePendingBackupCleanupLocked(id)
		cleanup := b.pendingRewindCleanup[id]
		delete(b.pendingRewindCleanup, id)
		if len(pending) > 0 || len(cleanup.discarded) > 0 {
			plans = append(plans, b.collectTurnsArtifactsLocked(id, false, cleanup.discarded, pending, cleanup.keep))
		}
	}
	b.mu.Unlock()
	if len(plans) > 0 {
		extRefs := b.collectExternalArtifactRefs()
		for _, p := range plans {
			cleanupConversationArtifacts(p, extRefs)
		}
	}
	signal(b.changes)
	return result
}

func (b *Chats) Shutdown(ctx context.Context) error {
	b.mu.Lock()
	unwatch := b.unwatchCatalog
	b.unwatchCatalog = nil
	b.cancel()
	rt := b.rt
	b.mu.Unlock()
	if unwatch != nil {
		unwatch()
	}
	done := make(chan struct{})
	go func() { b.wg.Wait(); close(done) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
	}
	if rt != nil {
		_ = rt.Close()
	}
	return b.RetrySave()
}

// Retained file operations precede new ones so path conflicts and reverse order
// continue to follow the actual sequence of disk changes, including after restart.
func retainUndoSteps(turns []Turn) []AgentStep {
	var steps []AgentStep
	for _, t := range turns {
		for _, s := range t.Reply.Steps {
			if !s.CanUndo() {
				continue
			}
			op := AgentStep{ID: s.ID, Kind: s.Kind, ToolName: s.ToolName, Title: s.Title, Summary: s.Summary, Risk: s.Risk, Status: s.Status, Error: s.Error, StartedAt: s.StartedAt, FinishedAt: s.FinishedAt, DurationMs: s.DurationMs, RetainedOperation: true}
			op.copyUndoFrom(s)
			steps = append(steps, op)
		}
	}
	return steps
}
