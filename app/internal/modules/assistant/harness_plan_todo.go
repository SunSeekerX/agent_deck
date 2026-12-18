package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agent_deck/internal/drivers/protocols/ir"
)

const (
	maxPlanMarkdownBytes = 128 << 10
	maxPlanTitleBytes    = 512
	maxTodoItems         = 100
	maxTodoContentBytes  = 2048
	maxQuestionBytes     = 2048
	maxQuestionOptions   = 12
	maxOptionBytes       = 256
)

type brokerKey struct {
	threadID string
	stepID   string
}

// PlanStatus tracks the lifecycle of structured planning mode for a thread.
type PlanStatus string

const (
	PlanIdle             PlanStatus = "idle"
	PlanDrafting         PlanStatus = "drafting"
	PlanAwaitingApproval PlanStatus = "awaiting_approval"
	PlanApproved         PlanStatus = "approved"
	PlanRejected         PlanStatus = "rejected"
)

// Valid reports whether s is a recognized PlanStatus value.
func (s PlanStatus) Valid() bool {
	switch s {
	case "", PlanIdle, PlanDrafting, PlanAwaitingApproval, PlanApproved, PlanRejected:
		return true
	}
	return false
}

// PlanState captures the current planning mode state and draft Markdown plan.
type PlanState struct {
	Active    bool       `json:"active,omitempty"`
	Status    PlanStatus `json:"status,omitempty"`
	Title     string     `json:"title,omitempty"`
	Markdown  string     `json:"markdown,omitempty"`
	Feedback  string     `json:"feedback,omitempty"`
	UpdatedAt time.Time  `json:"updated_at,omitempty"`
}

// Clone returns a value copy of PlanState.
func (p PlanState) Clone() PlanState {
	return p
}

// PlanDecision records the user's approval or revision feedback on a submitted plan.
type PlanDecision struct {
	Approved bool   `json:"approved"`
	Feedback string `json:"feedback,omitempty"`
}

type pendingPlan struct {
	title    string
	markdown string
	ch       chan PlanDecision
}

// PlanBroker coordinates thread-safe pause/resume waiting for exit_plan_mode approval.
type PlanBroker struct {
	mu      sync.Mutex
	pending map[brokerKey]*pendingPlan
}

// NewPlanBroker creates a new PlanBroker instance.
func NewPlanBroker() *PlanBroker {
	return &PlanBroker{
		pending: make(map[brokerKey]*pendingPlan),
	}
}

// Wait blocks until the user resolves the pending plan for (threadID, stepID) or ctx is canceled.
func (b *PlanBroker) Wait(ctx context.Context, threadID, stepID, title, markdown string) (PlanDecision, error) {
	if b == nil {
		return PlanDecision{}, errors.New("plan broker is nil")
	}
	threadID = strings.TrimSpace(threadID)
	stepID = strings.TrimSpace(stepID)
	if stepID == "" {
		return PlanDecision{}, ErrInput
	}
	if err := ctx.Err(); err != nil {
		return PlanDecision{}, err
	}

	key := brokerKey{threadID: threadID, stepID: stepID}
	entry := &pendingPlan{
		title:    strings.TrimSpace(title),
		markdown: markdown,
		ch:       make(chan PlanDecision, 1),
	}

	b.mu.Lock()
	if b.pending == nil {
		b.pending = make(map[brokerKey]*pendingPlan)
	}
	b.pending[key] = entry
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		if b.pending[key] == entry {
			delete(b.pending, key)
		}
		b.mu.Unlock()
	}()

	select {
	case dec := <-entry.ch:
		return dec, nil
	case <-ctx.Done():
		return PlanDecision{}, ctx.Err()
	}
}

// Resolve delivers a user PlanDecision to a waiting (threadID, stepID) caller.
func (b *PlanBroker) Resolve(threadID, stepID string, decision PlanDecision) bool {
	if b == nil {
		return false
	}
	key := brokerKey{
		threadID: strings.TrimSpace(threadID),
		stepID:   strings.TrimSpace(stepID),
	}
	b.mu.Lock()
	entry, ok := b.pending[key]
	if !ok {
		b.mu.Unlock()
		return false
	}
	delete(b.pending, key)
	b.mu.Unlock()

	decision.Feedback = strings.TrimSpace(decision.Feedback)
	select {
	case entry.ch <- decision:
	default:
	}
	return true
}

// HasPending reports whether (threadID, stepID) currently has an active plan waiter.
func (b *PlanBroker) HasPending(threadID, stepID string) bool {
	if b == nil {
		return false
	}
	key := brokerKey{
		threadID: strings.TrimSpace(threadID),
		stepID:   strings.TrimSpace(stepID),
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.pending[key]
	return ok
}

// PendingForThread returns the first pending plan entry associated with threadID.
func (b *PlanBroker) PendingForThread(threadID string) (stepID, title, markdown string, ok bool) {
	if b == nil {
		return "", "", "", false
	}
	tid := strings.TrimSpace(threadID)
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, v := range b.pending {
		if k.threadID == tid {
			return k.stepID, v.title, v.markdown, true
		}
	}
	return "", "", "", false
}

// PendingCount returns the total number of active plan waiters across all threads.
func (b *PlanBroker) PendingCount() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// PlanToolDefs returns the tool declarations for enter_plan_mode and exit_plan_mode.
func PlanToolDefs() []ir.ToolDef {
	return []ir.ToolDef{
		{
			Kind:        "function",
			Name:        "enter_plan_mode",
			Description: "Enter structured plan mode to inspect the codebase and design an implementation plan before making mutating file edits or running side-effect commands.",
			InputSchema: toolSchemaObj(map[string]any{
				"title":  map[string]any{"type": "string", "description": "Optional short title for the upcoming plan."},
				"reason": map[string]any{"type": "string", "description": "Optional brief reason for entering plan mode."},
			}),
		},
		{
			Kind:        "function",
			Name:        "exit_plan_mode",
			Description: "Submit the completed Markdown implementation plan to the user for approval before exiting plan mode and starting execution.",
			InputSchema: toolSchemaObj(map[string]any{
				"title": map[string]any{"type": "string", "description": "Short descriptive title of the implementation plan."},
				"plan":  map[string]any{"type": "string", "description": "Complete Markdown implementation plan detailing steps, affected files, and verification."},
			}, "title", "plan"),
		},
	}
}

// ParseEnterPlanArgs extracts optional title and reason parameters for enter_plan_mode.
func ParseEnterPlanArgs(args map[string]any) (title, reason string) {
	title = strings.TrimSpace(argString(args, "title"))
	reason = strings.TrimSpace(argString(args, "reason"))
	if len(title) > maxPlanTitleBytes {
		title = truncateBytes(title, maxPlanTitleBytes)
	}
	if len(reason) > maxPlanTitleBytes {
		reason = truncateBytes(reason, maxPlanTitleBytes)
	}
	return title, reason
}

// ParseExitPlanArgs validates and extracts title and Markdown content for exit_plan_mode.
func ParseExitPlanArgs(args map[string]any) (title, markdown string, err error) {
	title = strings.TrimSpace(argString(args, "title"))
	markdown = strings.TrimSpace(argString(args, "plan"))
	if markdown == "" {
		markdown = strings.TrimSpace(argString(args, "markdown"))
	}
	if title == "" {
		return "", "", errors.New("plan title is required")
	}
	if markdown == "" {
		return "", "", errors.New("plan markdown content is required")
	}
	if !utf8.ValidString(title) || strings.IndexByte(title, 0) >= 0 || len(title) > maxPlanTitleBytes {
		return "", "", ErrInput
	}
	if !utf8.ValidString(markdown) || strings.IndexByte(markdown, 0) >= 0 || len(markdown) > maxPlanMarkdownBytes {
		return "", "", ErrLimit
	}
	return title, markdown, nil
}

// FormatPlanDecisionResult renders a concise tool result string for exit_plan_mode.
func FormatPlanDecisionResult(title string, dec PlanDecision) string {
	if dec.Approved {
		if dec.Feedback != "" {
			return fmt.Sprintf("Plan %q approved by user. Additional guidance: %s\nYou may now exit plan mode and execute the plan.", title, dec.Feedback)
		}
		return fmt.Sprintf("Plan %q approved by user. You may now exit plan mode and execute the plan.", title)
	}
	if dec.Feedback != "" {
		return fmt.Sprintf("Plan %q was not approved; remain in plan mode and revise according to user feedback: %s", title, dec.Feedback)
	}
	return fmt.Sprintf("Plan %q was not approved; remain in plan mode and refine the plan before requesting approval again.", title)
}

// TodoStatus tracks the execution state of a live checklist item.
type TodoStatus string

const (
	TodoPending    TodoStatus = "pending"
	TodoInProgress TodoStatus = "in_progress"
	TodoCompleted  TodoStatus = "completed"
)

// Valid reports whether s is a valid TodoStatus value.
func (s TodoStatus) Valid() bool {
	switch s {
	case TodoPending, TodoInProgress, TodoCompleted:
		return true
	}
	return false
}

// TodoItem represents one item in the assistant's live todo checklist.
type TodoItem struct {
	ID      string     `json:"id"`
	Content string     `json:"content"`
	Status  TodoStatus `json:"status"`
}

// CloneTodoItems returns a shallow copy of items (all fields are value types).
func CloneTodoItems(items []TodoItem) []TodoItem {
	return slices.Clone(items)
}

// ParseTodoWriteArgs validates and parses the "todos" array passed to todo_write.
func ParseTodoWriteArgs(args map[string]any) ([]TodoItem, error) {
	if args == nil {
		return nil, errors.New("todos array is required")
	}
	raw, exists := args["todos"]
	if !exists || raw == nil {
		return nil, errors.New("todos array is required")
	}

	var entries []map[string]any
	switch v := raw.(type) {
	case []TodoItem:
		entries = make([]map[string]any, len(v))
		for i, item := range v {
			entries[i] = map[string]any{
				"id":      item.ID,
				"content": item.Content,
				"status":  string(item.Status),
			}
		}
	case []map[string]any:
		entries = v
	case []any:
		entries = make([]map[string]any, 0, len(v))
		for i, el := range v {
			m, ok := el.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("todo item #%d must be an object", i+1)
			}
			entries = append(entries, m)
		}
	case string:
		var parsed []map[string]any
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			return nil, fmt.Errorf("parse todos JSON: %w", err)
		}
		entries = parsed
	default:
		return nil, errors.New("todos must be an array of {id?, content, status} objects")
	}

	if len(entries) > maxTodoItems {
		return nil, fmt.Errorf("todos exceeds maximum of %d items: %w", maxTodoItems, ErrLimit)
	}

	out := make([]TodoItem, 0, len(entries))
	seenIDs := make(map[string]bool, len(entries))
	nextAuto := 1
	for i, m := range entries {
		content := strings.TrimSpace(argString(m, "content"))
		if content == "" {
			return nil, fmt.Errorf("todo item #%d requires non-empty content", i+1)
		}
		if !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 || len(content) > maxTodoContentBytes {
			return nil, fmt.Errorf("todo item #%d has invalid or overly long content", i+1)
		}

		rawStatus := strings.ToLower(strings.TrimSpace(argString(m, "status")))
		status := TodoPending
		if rawStatus != "" {
			status = TodoStatus(rawStatus)
			if !status.Valid() {
				return nil, fmt.Errorf("todo item #%d has invalid status %q (allowed: pending, in_progress, completed)", i+1, rawStatus)
			}
		}

		id := strings.TrimSpace(argString(m, "id"))
		if id != "" {
			if !utf8.ValidString(id) || strings.IndexByte(id, 0) >= 0 || len(id) > 128 {
				return nil, fmt.Errorf("todo item #%d has invalid id", i+1)
			}
			if seenIDs[id] {
				return nil, fmt.Errorf("duplicate todo id %q", id)
			}
		} else {
			for {
				candidate := fmt.Sprintf("todo_%d", nextAuto)
				nextAuto++
				if !seenIDs[candidate] {
					id = candidate
					break
				}
			}
		}
		seenIDs[id] = true
		out = append(out, TodoItem{
			ID:      id,
			Content: content,
			Status:  status,
		})
	}
	return out, nil
}

// FormatTodoSummary renders a compact human- and model-readable checklist summary.
func FormatTodoSummary(items []TodoItem) string {
	if len(items) == 0 {
		return "Todo list is empty."
	}
	var completed, inProgress, pending int
	for _, it := range items {
		switch it.Status {
		case TodoCompleted:
			completed++
		case TodoInProgress:
			inProgress++
		default:
			pending++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Todos (%d/%d completed, %d in progress, %d pending):", completed, len(items), inProgress, pending)
	for _, it := range items {
		marker := "[ ]"
		switch it.Status {
		case TodoCompleted:
			marker = "[x]"
		case TodoInProgress:
			marker = "[~]"
		}
		fmt.Fprintf(&b, "\n- %s %s", marker, it.Content)
	}
	return b.String()
}

// TodoToolDef returns the tool declaration for todo_write.
func TodoToolDef() ir.ToolDef {
	return ir.ToolDef{
		Kind:        "function",
		Name:        "todo_write",
		Description: "Create or replace the live task checklist shown to the user to track progress on multi-step work.",
		InputSchema: toolSchemaObj(map[string]any{
			"todos": map[string]any{
				"type":        "array",
				"description": "Ordered list of todo items representing the complete current checklist.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":      map[string]any{"type": "string", "description": "Optional stable item identifier."},
						"content": map[string]any{"type": "string", "description": "Concise action description."},
						"status":  map[string]any{"type": "string", "enum": []string{string(TodoPending), string(TodoInProgress), string(TodoCompleted)}, "description": "Current item status."},
					},
					"required": []string{"content", "status"},
				},
			},
		}, "todos"),
	}
}

// UserQuestion represents an interactive clarifying question card presented to the user.
type UserQuestion struct {
	ID               string   `json:"id"`
	Question         string   `json:"question"`
	Options          []string `json:"options,omitempty"`
	MultiSelect      bool     `json:"multi_select,omitempty"`
	RecommendedIndex int      `json:"recommended_index"`
	Answer           string   `json:"answer,omitempty"`
	Selected         []string `json:"selected,omitempty"`
	Answered         bool     `json:"answered,omitempty"`
}

// Clone returns a deep copy of UserQuestion.
func (q UserQuestion) Clone() UserQuestion {
	q.Options = slices.Clone(q.Options)
	q.Selected = slices.Clone(q.Selected)
	return q
}

// QuestionAnswer carries the user's selected choices and/or custom text response.
type QuestionAnswer struct {
	Answer   string   `json:"answer,omitempty"`
	Selected []string `json:"selected,omitempty"`
}

type pendingQuestion struct {
	question UserQuestion
	ch       chan QuestionAnswer
}

// QuestionBroker coordinates thread-safe pause/resume waiting for ask_user_question responses.
type QuestionBroker struct {
	mu      sync.Mutex
	pending map[brokerKey]*pendingQuestion
}

// NewQuestionBroker creates a new QuestionBroker instance.
func NewQuestionBroker() *QuestionBroker {
	return &QuestionBroker{
		pending: make(map[brokerKey]*pendingQuestion),
	}
}

// Wait blocks until the user answers the question for (threadID, stepID) or ctx is canceled.
func (b *QuestionBroker) Wait(ctx context.Context, threadID, stepID string, q UserQuestion) (UserQuestion, error) {
	if b == nil {
		return UserQuestion{}, errors.New("question broker is nil")
	}
	threadID = strings.TrimSpace(threadID)
	stepID = strings.TrimSpace(stepID)
	if stepID == "" {
		return UserQuestion{}, ErrInput
	}
	if err := ctx.Err(); err != nil {
		return UserQuestion{}, err
	}

	stored := q.Clone()
	if stored.ID == "" {
		stored.ID = stepID
	}
	key := brokerKey{threadID: threadID, stepID: stepID}
	entry := &pendingQuestion{
		question: stored,
		ch:       make(chan QuestionAnswer, 1),
	}

	b.mu.Lock()
	if b.pending == nil {
		b.pending = make(map[brokerKey]*pendingQuestion)
	}
	b.pending[key] = entry
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		if b.pending[key] == entry {
			delete(b.pending, key)
		}
		b.mu.Unlock()
	}()

	select {
	case ans := <-entry.ch:
		selected := normalizeUniqueStrings(ans.Selected)
		if !stored.MultiSelect && len(selected) > 1 {
			selected = selected[:1]
		}
		answer := strings.TrimSpace(ans.Answer)
		if answer == "" && len(selected) > 0 {
			answer = strings.Join(selected, ", ")
		}
		resolved := stored.Clone()
		resolved.Selected = selected
		resolved.Answer = answer
		resolved.Answered = true
		return resolved, nil
	case <-ctx.Done():
		return UserQuestion{}, ctx.Err()
	}
}

// Resolve delivers a QuestionAnswer to a waiting (threadID, stepID) caller.
func (b *QuestionBroker) Resolve(threadID, stepID string, ans QuestionAnswer) bool {
	if b == nil {
		return false
	}
	key := brokerKey{
		threadID: strings.TrimSpace(threadID),
		stepID:   strings.TrimSpace(stepID),
	}
	b.mu.Lock()
	entry, ok := b.pending[key]
	if !ok {
		b.mu.Unlock()
		return false
	}
	delete(b.pending, key)
	b.mu.Unlock()

	payload := QuestionAnswer{
		Answer:   strings.TrimSpace(ans.Answer),
		Selected: slices.Clone(ans.Selected),
	}
	select {
	case entry.ch <- payload:
	default:
	}
	return true
}

// Answer delivers answer text and/or selected options to a waiting (threadID, stepID) caller.
func (b *QuestionBroker) Answer(threadID, stepID, answer string, selected []string) bool {
	return b.Resolve(threadID, stepID, QuestionAnswer{
		Answer:   answer,
		Selected: selected,
	})
}

// HasPending reports whether (threadID, stepID) currently has an active question waiter.
func (b *QuestionBroker) HasPending(threadID, stepID string) bool {
	if b == nil {
		return false
	}
	key := brokerKey{
		threadID: strings.TrimSpace(threadID),
		stepID:   strings.TrimSpace(stepID),
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.pending[key]
	return ok
}

// PendingForThread returns the first pending UserQuestion associated with threadID.
func (b *QuestionBroker) PendingForThread(threadID string) (stepID string, q UserQuestion, ok bool) {
	if b == nil {
		return "", UserQuestion{}, false
	}
	tid := strings.TrimSpace(threadID)
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, v := range b.pending {
		if k.threadID == tid {
			return k.stepID, v.question.Clone(), true
		}
	}
	return "", UserQuestion{}, false
}

// PendingCount returns the total number of active question waiters across all threads.
func (b *QuestionBroker) PendingCount() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// ParseAskUserQuestionArgs validates and extracts a UserQuestion from ask_user_question tool args.
func ParseAskUserQuestionArgs(args map[string]any) (UserQuestion, error) {
	question := strings.TrimSpace(argString(args, "question"))
	if question == "" {
		return UserQuestion{}, errors.New("question is required")
	}
	if !utf8.ValidString(question) || strings.IndexByte(question, 0) >= 0 || len(question) > maxQuestionBytes {
		return UserQuestion{}, ErrInput
	}

	rawOpts := extractStringListArg(args, "options")
	if len(rawOpts) > maxQuestionOptions {
		rawOpts = rawOpts[:maxQuestionOptions]
	}
	opts := make([]string, 0, len(rawOpts))
	for _, opt := range rawOpts {
		if !utf8.ValidString(opt) || strings.IndexByte(opt, 0) >= 0 {
			return UserQuestion{}, ErrInput
		}
		if len(opt) > maxOptionBytes {
			opt = truncateBytes(opt, maxOptionBytes)
		}
		opts = append(opts, opt)
	}
	opts = normalizeUniqueStrings(opts)

	recIdx := -1
	if args != nil {
		if _, hasRec := args["recommended_index"]; hasRec {
			idx := argInt(args, "recommended_index", -1)
			if idx >= 0 && idx < len(opts) {
				recIdx = idx
			}
		}
	}

	return UserQuestion{
		ID:               strings.TrimSpace(argString(args, "id")),
		Question:         question,
		Options:          opts,
		MultiSelect:      argBool(args, "multi_select"),
		RecommendedIndex: recIdx,
	}, nil
}

// FormatUserQuestionResult renders the user's answer into a concise tool result string.
func FormatUserQuestionResult(q UserQuestion) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Question: %s", q.Question)
	if len(q.Selected) > 0 {
		fmt.Fprintf(&b, "\nSelected: %s", strings.Join(q.Selected, ", "))
	}
	if q.Answer != "" && (len(q.Selected) == 0 || q.Answer != strings.Join(q.Selected, ", ")) {
		fmt.Fprintf(&b, "\nAnswer: %s", q.Answer)
	} else if len(q.Selected) == 0 {
		b.WriteString("\nAnswer: (empty)")
	}
	return b.String()
}

// AskUserToolDef returns the tool declaration for ask_user_question.
func AskUserToolDef() ir.ToolDef {
	return ir.ToolDef{
		Kind:        "function",
		Name:        "ask_user_question",
		Description: "Pause and ask the user a focused clarifying question with structured choices (and optional custom text answer) when a decision is needed.",
		InputSchema: toolSchemaObj(map[string]any{
			"question": map[string]any{"type": "string", "description": "Clear, concise question for the user."},
			"options": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Suggested answer choices (typically 2 to 6 short options).",
			},
			"multi_select":      map[string]any{"type": "boolean", "description": "Allow selecting multiple options instead of a single choice."},
			"recommended_index": map[string]any{"type": "integer", "description": "Optional 0-based index of the recommended option."},
		}, "question", "options"),
	}
}

func extractStringListArg(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	switch arr := v.(type) {
	case []string:
		return normalizeUniqueStrings(arr)
	case []any:
		out := make([]string, 0, len(arr))
		for _, el := range arr {
			if s, ok := el.(string); ok {
				out = append(out, s)
			}
		}
		return normalizeUniqueStrings(out)
	default:
		return nil
	}
}

func normalizeUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
