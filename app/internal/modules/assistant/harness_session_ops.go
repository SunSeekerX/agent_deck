package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/inference"
	"agent_deck/internal/drivers/protocols/ir"
	"github.com/google/uuid"
)

const sideQuestionTimeout = 60 * time.Second

// RewindResult reports the outcome of Chats.Rewind.
type RewindResult struct {
	RestoredPrompt     string
	RestoredPaths      []string
	RestoredImagePaths []string
	RevertedSteps      int
	FailedReverts      []string
}

// Fork non-destructively clones turns up to and including atTurnID (or all turns
// when atTurnID is empty) into a new independent conversation with independent
// undo backup copies and exact agent state (Todos, TeamTasks, PlanMode) at the
// fork point. The parent conversation is never modified.
func (b *Chats) Fork(threadID, atTurnID string) (string, error) {
	threadID = strings.TrimSpace(threadID)
	atTurnID = strings.TrimSpace(atTurnID)
	if threadID == "" {
		return "", ErrInvalid
	}

	b.mu.Lock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		b.mu.Unlock()
		return "", ErrStore
	}
	src, ok := b.threads[threadID]
	if !ok || len(src.Turns) == 0 {
		b.mu.Unlock()
		return "", ErrInvalid
	}
	if b.active[threadID] != nil || b.undoing[threadID] || b.compacting[threadID] {
		b.mu.Unlock()
		return "", ErrBusy
	}

	endIdx := len(src.Turns) - 1
	if atTurnID != "" {
		endIdx = -1
		for i, turn := range src.Turns {
			if turn.Reply.ID == atTurnID {
				endIdx = i
				break
			}
		}
		if endIdx < 0 {
			b.mu.Unlock()
			return "", ErrInvalid
		}
	}

	srcCopy := src.clone()
	dataDir := b.dataDir
	b.undoing[threadID] = true
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.undoing, threadID)
		b.mu.Unlock()
	}()

	clonedTurns := make([]Turn, endIdx+1)
	for i := 0; i <= endIdx; i++ {
		clonedTurns[i] = srcCopy.Turns[i].clone()
	}

	// Create independent undo backup copies so undoing in the fork never
	// mutates or deletes the parent's backup files.
	undoRoot := filepath.Join(dataDir, "assistant", "undo")
	var createdBackups []string
	cleanupCreated := func() {
		for _, p := range createdBackups {
			_ = os.Remove(p)
		}
	}
	for ti := range clonedTurns {
		for si := range clonedTurns[ti].Reply.Steps {
			st := &clonedTurns[ti].Reply.Steps[si]
			if !st.Undoable || st.Undone || st.UndoBackupPath == "" {
				continue
			}
			if !isPathWithin(st.UndoBackupPath, undoRoot) {
				st.Undoable = false
				st.UndoBackupPath = ""
				continue
			}
			rawBak, err := os.ReadFile(st.UndoBackupPath)
			if errors.Is(err, os.ErrNotExist) {
				st.Undoable = false
				st.UndoBackupPath = ""
				continue
			}
			if err != nil {
				cleanupCreated()
				return "", ErrFile
			}
			if err := os.MkdirAll(undoRoot, 0700); err != nil {
				cleanupCreated()
				return "", ErrFile
			}
			newBak := filepath.Join(undoRoot, uuid.NewString()+".bak")
			if err := appcfg.AtomicWriteFile(newBak, rawBak, 0600); err != nil {
				cleanupCreated()
				return "", ErrFile
			}
			createdBackups = append(createdBackups, newBak)
			st.UndoBackupPath = newBak
		}
	}

	var compSummary string
	var compUntil int
	if srcCopy.CompactedUntil > 0 && srcCopy.CompactedUntil <= len(clonedTurns) && strings.TrimSpace(srcCopy.CompactedSummary) != "" {
		compSummary = srcCopy.CompactedSummary
		compUntil = srcCopy.CompactedUntil
	}

	endTurn := clonedTurns[endIdx]
	forkTodos := CloneTodoItems(endTurn.SnapshotTodos)
	forkTeamTasks := cloneTeamTasks(endTurn.SnapshotTeamTasks)
	forkPlanMode := endTurn.SnapshotPlanMode
	if endIdx == len(srcCopy.Turns)-1 {
		if len(forkTodos) == 0 && len(srcCopy.Todos) > 0 {
			forkTodos = CloneTodoItems(srcCopy.Todos)
		}
		if len(forkTeamTasks) == 0 && len(srcCopy.TeamTasks) > 0 {
			forkTeamTasks = cloneTeamTasks(srcCopy.TeamTasks)
		}
		if !forkPlanMode && srcCopy.PlanMode {
			forkPlanMode = true
		}
	}

	fallbackLabel, fallbackTarget := "", ""
	if len(clonedTurns) == len(srcCopy.Turns) {
		fallbackLabel = srcCopy.ModelLabel
		fallbackTarget = srcCopy.ModelTarget
	}
	fork := Conversation{
		ID:               uuid.NewString(),
		Title:            formatForkTitle(srcCopy.Title),
		Updated:          time.Now(),
		Pinned:           false,
		Turns:            clonedTurns,
		CompactedSummary: compSummary,
		CompactedUntil:   compUntil,
		ModelLabel:       latestModelLabel(clonedTurns, fallbackLabel),
		ModelTarget:      latestModelTarget(clonedTurns, fallbackTarget),
		WorkDir:          latestWorkDir(clonedTurns, srcCopy.WorkDir),
		ParentID:         threadID,
		ForkedFromTurnID: atTurnID,
		Todos:            forkTodos,
		TeamTasks:        forkTeamTasks,
		PlanMode:         forkPlanMode,
		OutboundAttempts: slices.Clone(srcCopy.OutboundAttempts),
	}

	if raw, err := json.Marshal(fork); err != nil || len(raw) > maxChatJSONBytes {
		cleanupCreated()
		return "", ErrChatFull
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		cleanupCreated()
		return "", ErrStore
	}
	if err := b.disk.write(fork.ID+".chat", fork); err != nil {
		cleanupCreated()
		return "", err
	}
	b.threads[fork.ID] = fork
	signal(b.changes)
	return fork.ID, nil
}

func formatForkTitle(base string) string {
	const suffix = " (fork)"
	base = strings.Join(strings.Fields(base), " ")
	if base == "" {
		base = "Conversation"
	}
	maxBase := 120 - utf8.RuneCountInString(suffix)
	runes := []rune(base)
	if len(runes) > maxBase {
		base = string(runes[:maxBase-1]) + "…"
	}
	return base + suffix
}

func formatRevertFailure(st AgentStep, err error) string {
	label := strings.TrimSpace(st.ToolName)
	if label == "" {
		label = strings.TrimSpace(st.Title)
	}
	if label == "" {
		label = st.ID
	}
	target := st.UndoTargetPath
	if target == "" {
		target = st.UndoMoveRoot
	}
	if target != "" {
		return fmt.Sprintf("%s (%s): %v", label, target, err)
	}
	return fmt.Sprintf("%s: %v", label, err)
}

// Rewind rolls threadID back to just before toTurnID and returns the prompt of
// toTurnID so the composer can restore it. When revertFiles is true, Phase 1
// pre-flight verifies every undoable step in reverse chronological order before
// touching disk or history; if any conflict or missing backup is detected, zero
// files and zero history are modified and ErrConflict is returned.
func (b *Chats) Rewind(threadID, toTurnID string, revertFiles bool) (RewindResult, error) {
	threadID = strings.TrimSpace(threadID)
	toTurnID = strings.TrimSpace(toTurnID)
	if threadID == "" || toTurnID == "" {
		return RewindResult{}, ErrInvalid
	}

	b.mu.Lock()
	if b.ctx.Err() != nil || len(b.dirty) != 0 {
		b.mu.Unlock()
		return RewindResult{}, ErrStore
	}
	c, ok := b.threads[threadID]
	if !ok || len(c.Turns) == 0 {
		b.mu.Unlock()
		return RewindResult{}, ErrInvalid
	}
	if b.active[threadID] != nil || b.undoing[threadID] || b.compacting[threadID] {
		b.mu.Unlock()
		return RewindResult{}, ErrBusy
	}

	idx := -1
	for i, turn := range c.Turns {
		if turn.Reply.ID == toTurnID {
			idx = i
			break
		}
	}
	if idx < 0 {
		b.mu.Unlock()
		return RewindResult{}, ErrInvalid
	}

	res := RewindResult{
		RestoredPrompt:     c.Turns[idx].Request.Instruction,
		RestoredPaths:      slices.Clone(c.Turns[idx].Request.Paths),
		RestoredImagePaths: slices.Clone(c.Turns[idx].Request.ImagePaths),
	}
	type revertEntry struct {
		turnIdx int
		stepIdx int
		step    AgentStep
	}
	var entries []revertEntry
	if revertFiles {
		for ti := len(c.Turns) - 1; ti >= idx; ti-- {
			steps := c.Turns[ti].Reply.Steps
			for si := len(steps) - 1; si >= 0; si-- {
				st := steps[si]
				if st.CanUndo() {
					entries = append(entries, revertEntry{
						turnIdx: ti,
						stepIdx: si,
						step:    st.clone(),
					})
				}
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

	// Phase 1: pre-flight verify ALL steps against current disk state (tracking
	// virtual multi-step same-file chains) BEFORE touching any file or history.
	if len(entries) > 0 {
		virtual := make(map[string]virtualFileState, len(entries))
		for _, entry := range entries {
			if err := verifyStepRevertWithVirtual(entry.step, dataDir, virtual); err != nil {
				res.FailedReverts = append(res.FailedReverts, formatRevertFailure(entry.step, err))
			}
		}
		if len(res.FailedReverts) > 0 {
			return res, ErrConflict
		}
	}

	// Phase 2: apply filesystem rollbacks in reverse execution order, recording
	// exact steps that succeeded and deferring undo backup deletion until .chat
	// persistence succeeds.
	succeeded := make([]revertEntry, 0, len(entries))
	var revertedBackups []string
	for _, entry := range entries {
		bakPath, err := revertStepFiles(b.ctx, entry.step, dataDir)
		if err != nil {
			res.FailedReverts = append(res.FailedReverts, formatRevertFailure(entry.step, err))
			break
		}
		if bakPath != "" {
			revertedBackups = append(revertedBackups, bakPath)
		}
		succeeded = append(succeeded, entry)
		res.RevertedSteps++
	}

	b.mu.Lock()
	if len(res.FailedReverts) > 0 {
		var cleanupPlan *conversationArtifactPlan
		if cur, ok := b.threads[threadID]; ok && len(succeeded) > 0 {
			cur = cur.clone()
			for _, entry := range succeeded {
				if entry.turnIdx < len(cur.Turns) &&
					entry.stepIdx < len(cur.Turns[entry.turnIdx].Reply.Steps) &&
					cur.Turns[entry.turnIdx].Reply.Steps[entry.stepIdx].ID == entry.step.ID {
					cur.Turns[entry.turnIdx].Reply.Steps[entry.stepIdx].Undone = true
				}
			}
			cur.Updated = time.Now()
			// Store updated Undone state in memory BEFORE disk write so RetrySave converges cleanly.
			b.threads[threadID] = cur
			if err := b.disk.write(cur.ID+".chat", cur); err != nil {
				b.dirty[cur.ID] = true
				if len(revertedBackups) > 0 {
					b.queuePendingBackupCleanupLocked(cur.ID, revertedBackups...)
				}
			} else {
				pending := append(b.takePendingBackupCleanupLocked(cur.ID), revertedBackups...)
				if len(pending) > 0 {
					plan := b.collectTurnsArtifactsLocked(cur.ID, false, nil, pending, nil)
					cleanupPlan = &plan
				}
			}
			signal(b.changes)
		}
		b.mu.Unlock()
		if cleanupPlan != nil {
			cleanupConversationArtifacts(*cleanupPlan, b.collectExternalArtifactRefs())
		}
		return res, ErrFile
	}

	cur, ok := b.threads[threadID]
	if !ok || idx >= len(cur.Turns) || cur.Turns[idx].Reply.ID != toTurnID {
		b.mu.Unlock()
		return res, ErrInvalid
	}

	if idx == 0 {
		for _, ext := range []string{".chat.bak", ".chat"} {
			if err := os.Remove(filepath.Join(b.disk.root, threadID+ext)); err != nil && !errors.Is(err, os.ErrNotExist) {
				if len(succeeded) > 0 {
					cur = cur.clone()
					for _, entry := range succeeded {
						if entry.turnIdx < len(cur.Turns) &&
							entry.stepIdx < len(cur.Turns[entry.turnIdx].Reply.Steps) &&
							cur.Turns[entry.turnIdx].Reply.Steps[entry.stepIdx].ID == entry.step.ID {
							cur.Turns[entry.turnIdx].Reply.Steps[entry.stepIdx].Undone = true
						}
					}
					cur.Updated = time.Now()
					b.threads[threadID] = cur
					b.dirty[threadID] = true
					if len(revertedBackups) > 0 {
						b.queuePendingBackupCleanupLocked(threadID, revertedBackups...)
					}
					signal(b.changes)
				}
				b.mu.Unlock()
				return res, ErrStore
			}
		}
		deletedConv := cur.clone()
		pendingBackups := append(b.takePendingBackupCleanupLocked(threadID), revertedBackups...)
		delete(b.threads, threadID)
		delete(b.dirty, threadID)
		delete(b.sessionApproved, threadID)
		delete(b.steerCh, threadID)
		delete(b.followUp, threadID)
		delete(b.followUpErr, threadID)
		// Preserve turn 0's RestoredImagePaths so the composer can restore and resend them.
		artifactPlan := b.collectTurnsArtifactsLocked(deletedConv.ID, true, deletedConv.Turns, pendingBackups, res.RestoredImagePaths)
		b.mu.Unlock()

		cleanupConversationArtifacts(artifactPlan, b.collectExternalArtifactRefs())
		signal(b.changes)
		return res, nil
	}

	cur = cur.clone()
	discardedTurns := cloneTurns(cur.Turns[idx:])
	cur.Turns = slices.Clip(cur.Turns[:idx])
	if cur.CompactedUntil > idx {
		cur.CompactedSummary = ""
		cur.CompactedUntil = 0
	}
	prevTurn := cur.Turns[idx-1]
	cur.Todos = CloneTodoItems(prevTurn.SnapshotTodos)
	cur.TeamTasks = cloneTeamTasks(prevTurn.SnapshotTeamTasks)
	cur.PlanMode = prevTurn.SnapshotPlanMode
	cur.ModelLabel = latestModelLabel(cur.Turns, "")
	cur.ModelTarget = latestModelTarget(cur.Turns, "")
	cur.WorkDir = latestWorkDir(cur.Turns, "")
	cur.Updated = time.Now()
	// Store rewound conversation in memory BEFORE disk write so RetrySave never
	// persists stale pre-rewind steps after target files were already reverted.
	b.threads[threadID] = cur
	if err := b.disk.write(cur.ID+".chat", cur); err != nil {
		b.dirty[cur.ID] = true
		b.pendingRewindCleanup[cur.ID] = rewindCleanup{discarded: discardedTurns, keep: append(slices.Clone(res.RestoredImagePaths), res.RestoredPaths...)}
		if len(revertedBackups) > 0 {
			b.queuePendingBackupCleanupLocked(cur.ID, revertedBackups...)
		}
		b.mu.Unlock()
		signal(b.changes)
		return res, err
	}
	pendingBackups := append(b.takePendingBackupCleanupLocked(cur.ID), revertedBackups...)
	artifactPlan := b.collectTurnsArtifactsLocked(cur.ID, false, discardedTurns, pendingBackups, res.RestoredImagePaths)
	b.mu.Unlock()

	cleanupConversationArtifacts(artifactPlan, b.collectExternalArtifactRefs())
	signal(b.changes)
	return res, nil
}

// Steer enqueues mid-flight user guidance for an active turn on threadID so the
// Harness loop can drain and inject it before the next LLM step.
func (b *Chats) Steer(threadID, guidance string) error {
	threadID = strings.TrimSpace(threadID)
	guidance = strings.TrimSpace(guidance)
	if threadID == "" || guidance == "" || !utf8.ValidString(guidance) || len(guidance) > 24000 {
		return ErrInput
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return ErrStore
	}
	run := b.active[threadID]
	if run == nil || run.stopped || b.compacting[threadID] {
		return ErrInvalid
	}
	if run.revoked.Load() || (run.engineID != "" && !b.rt.available(Request{Engine: run.engineID, Reviewer: run.reviewerID})) {
		return ErrSource
	}
	ch := b.steerCh[threadID]
	if ch == nil {
		return ErrInvalid
	}
	select {
	case ch <- guidance:
		return nil
	default:
		return ErrLimit
	}
}

// DrainSteer performs a non-blocking drain of any pending mid-flight steer
// messages for threadID. Safe to call between Harness steps.
func (b *Chats) DrainSteer(threadID string) []string {
	b.mu.Lock()
	ch := b.steerCh[threadID]
	b.mu.Unlock()
	if ch == nil {
		return nil
	}
	var out []string
	for {
		select {
		case msg := <-ch:
			if msg = strings.TrimSpace(msg); msg != "" {
				out = append(out, msg)
			}
		default:
			return out
		}
	}
}

// QueueFollowUp enqueues a follow-up request while a turn is actively running on
// threadID (up to maxFollowUpQueue=8). When the active turn finishes cleanly,
// answer() automatically pops and dispatches the next queued follow-up. If
// threadID is already idle (e.g. active turn just finished), the follow-up is
// dispatched immediately.
func (b *Chats) QueueFollowUp(threadID string, q Request) error {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return ErrInvalid
	}
	norm, err := normalizeChatRequest(q)
	if err != nil {
		return err
	}
	if !b.rt.available(norm) {
		return ErrSource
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
	if len(c.Turns) > 0 {
		if err := checkModelSwitch(c.Turns, norm.Engine, norm.AllowModelSwitch); err != nil {
			return err
		}
	}
	if b.active[threadID] == nil {
		return b.dispatchTurnLocked(c, norm)
	}
	if len(b.followUp[threadID]) >= maxFollowUpQueue {
		return ErrLimit
	}
	norm.followUpID = uuid.NewString()
	b.followUp[threadID] = append(b.followUp[threadID], norm)
	delete(b.followUpErr, threadID)
	signal(b.changes)
	return nil
}

// PendingFollowUps returns the number of queued follow-up requests waiting on threadID.
func (b *Chats) PendingFollowUps(threadID string) int {
	threadID = strings.TrimSpace(threadID)
	b.mu.Lock()
	n := len(b.followUp[threadID])
	b.mu.Unlock()
	return n
}

// ClearFollowUps removes any queued follow-up requests pending for threadID.
func (b *Chats) ClearFollowUps(threadID string) {
	threadID = strings.TrimSpace(threadID)
	b.mu.Lock()
	_, had := b.followUp[threadID]
	_, hadErr := b.followUpErr[threadID]
	delete(b.followUp, threadID)
	delete(b.followUpErr, threadID)
	b.mu.Unlock()
	if had || hadErr {
		signal(b.changes)
	}
}

// RetryFollowUp dispatches the head queued follow-up request on an idle threadID.
func (b *Chats) RetryFollowUp(threadID string) error {
	cfg, err := LoadSettings(b.dataDir)
	if err != nil {
		cfg = FailSafeSettings()
	}
	current := requestSettingsOverlay(cfg)
	current.WorkDir = cfg.DefaultWorkDir
	current.Reviewer = cfg.DefaultReviewer
	return b.RetryFollowUpWith(threadID, "", current)
}

func (b *Chats) RetryFollowUpWith(threadID, expectedID string, current Request) error {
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
	if b.active[threadID] != nil || b.undoing[threadID] || b.compacting[threadID] {
		return ErrBusy
	}
	q := b.followUp[threadID]
	if len(q) == 0 {
		return ErrInvalid
	}
	if expectedID != "" && q[0].followUpID != expectedID {
		return ErrConflict
	}
	current.PlanMode = current.PlanMode || c.PlanMode
	nextReq := q[0].WithExecution(current)
	if err := b.dispatchTurnLocked(c, nextReq); err != nil {
		b.followUpErr[threadID] = failure(err)
		signal(b.changes)
		return err
	}
	if len(q) == 1 {
		delete(b.followUp, threadID)
	} else {
		rest := slices.Clone(q[1:])
		for i := range rest {
			rest[i] = rest[i].WithExecution(current)
		}
		b.followUp[threadID] = rest
	}
	delete(b.followUpErr, threadID)
	signal(b.changes)
	return nil
}

// AskSide answers a quick tool-free side question (/btw) using an optional
// read-only snapshot of threadID's conversation history and the selected engine.
// It never invokes tools and never mutates b.threads or .chat files.
func (b *Chats) AskSide(ctx context.Context, threadID, engineID, question string) (string, error) {
	return b.AskSideWithOptions(ctx, threadID, engineID, question, false)
}

// AskSideWithOptions answers a quick tool-free side question (/btw), enforcing
// ErrModelChanged when switching away from threadID's active engine unless
// allowModelSwitch is true.
func (b *Chats) AskSideWithOptions(ctx context.Context, threadID, engineID, question string, allowModelSwitch bool) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	question = strings.TrimSpace(question)
	if question == "" || !utf8.ValidString(question) || len(question) > 24000 {
		return "", ErrInput
	}
	threadID = strings.TrimSpace(threadID)
	chosenEngine := strings.TrimSpace(engineID)

	var snap Conversation
	var hasSnap bool
	var lang string

	b.mu.Lock()
	if b.ctx.Err() != nil {
		b.mu.Unlock()
		return "", ErrStore
	}
	if threadID != "" {
		c, ok := b.threads[threadID]
		if !ok {
			b.mu.Unlock()
			return "", ErrInvalid
		}
		if len(c.Turns) > 0 && chosenEngine != "" && !allowModelSwitch {
			if prevEngine := lastTurnEngine(c.Turns); prevEngine != "" && chosenEngine != prevEngine {
				b.mu.Unlock()
				return "", ErrModelChanged
			}
		}
		snap = c.clone()
		hasSnap = true
		if chosenEngine == "" {
			chosenEngine = lastTurnEngine(snap.Turns)
		}
		for i := len(snap.Turns) - 1; i >= 0; i-- {
			if l := strings.TrimSpace(snap.Turns[i].Request.Language); l != "" {
				lang = l
				break
			}
		}
	}
	if chosenEngine == "" {
		b.mu.Unlock()
		return "", ErrSource
	}
	sideCtx, cancel := context.WithTimeout(b.ctx, sideQuestionTimeout)
	run := &activeRun{engineID: chosenEngine, cancel: cancel}
	if b.sideRuns == nil {
		b.sideRuns = make(map[*activeRun]struct{})
	}
	b.sideRuns[run] = struct{}{}
	b.wg.Add(1)
	b.mu.Unlock()
	stopLink := context.AfterFunc(ctx, cancel)
	defer func() {
		stopLink()
		cancel()
		b.mu.Lock()
		delete(b.sideRuns, run)
		b.mu.Unlock()
		b.wg.Done()
	}()
	src, hasSrc := b.rt.source(chosenEngine)
	if !hasSrc {
		return "", ErrSource
	}

	var prior []Exchange
	if hasSnap {
		prior = snap.PreviousForBudget(len(snap.Turns), ContextTurnsUnlimited, src.Label)
	}

	if src, hasSrc = b.rt.source(chosenEngine); !hasSrc || run.revoked.Load() {
		return "", ErrSource
	}
	raw, err := callSideModelSafe(sideCtx, src, lang, prior, question)
	if run.revoked.Load() {
		return "", ErrSource
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if b.ctx.Err() != nil {
		return "", b.ctx.Err()
	}
	if err != nil {
		return "", err
	}
	clean := strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(raw, ""), "\x00", ""))
	if clean == "" {
		return "", ErrModel
	}
	return capUTF8Bytes(clean, maxResult), nil
}

func callSideModelSafe(ctx context.Context, src Source, language string, prior []Exchange, question string) (text string, err error) {
	defer func() {
		if recover() != nil {
			text = ""
			err = ErrModel
		}
	}()
	return answerSideQuestion(ctx, src, language, prior, question)
}

func answerSideQuestion(ctx context.Context, src Source, language string, prior []Exchange, question string) (string, error) {
	system := "You are answering a quick, read-only side question (/btw) about the current conversation. You have NO tools and cannot read/edit files or run commands. Use the prior conversation only as read-only context, answer concisely and directly in the user's language, and do not claim to have taken any actions."
	if lang := strings.TrimSpace(language); lang != "" {
		system += " UI locale: " + lang + "."
	}

	switch {
	case src.RunTurn != nil:
		messages := make([]ir.CanonicalMessage, 0, len(prior)*2+1)
		for _, ex := range prior {
			messages = append(messages,
				ir.CanonicalMessage{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: ex.Question}}},
				ir.CanonicalMessage{Role: "assistant", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: ex.Reply}}},
			)
		}
		messages = append(messages, ir.CanonicalMessage{
			Role:   "user",
			Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: question}},
		})
		resp, err := src.RunTurn(ctx, inference.TurnRequest{
			System:    system,
			Messages:  messages,
			Tools:     nil, // strictly zero tools
			MaxTokens: 4096,
		}, inference.TurnCallbacks{})
		if err != nil {
			return "", err
		}
		return extractBlocksText(resp.Blocks), nil

	case src.Converse != nil:
		ans, err := src.Converse(ctx, system, prior, question)
		if err != nil {
			return "", err
		}
		return ans.Text, nil

	case src.Stream != nil:
		var streamed strings.Builder
		ans, err := src.Stream(ctx, system, prior, question, func(delta string) {
			if streamed.Len()+len(delta) <= maxResult*2 {
				streamed.WriteString(delta)
			}
		})
		if err != nil {
			return "", err
		}
		if txt := strings.TrimSpace(streamed.String()); txt != "" {
			return txt, nil
		}
		return ans.Text, nil

	case src.Generate != nil:
		ans, err := src.Generate(ctx, system, buildSideQuestionPrompt(prior, question))
		if err != nil {
			return "", err
		}
		return ans.Text, nil

	default:
		return "", ErrSource
	}
}

func buildSideQuestionPrompt(prior []Exchange, question string) string {
	if len(prior) == 0 {
		return question
	}
	var b strings.Builder
	b.WriteString("[Read-only conversation context]\n")
	for _, ex := range prior {
		block := "User: " + capCompactExcerpt(ex.Question, 4096) + "\nAssistant: " + capCompactExcerpt(ex.Reply, 4096) + "\n\n"
		if b.Len()+len(block) > maxCompactTranscriptBytes {
			break
		}
		b.WriteString(block)
	}
	b.WriteString("[Side question]\n")
	b.WriteString(question)
	return b.String()
}
