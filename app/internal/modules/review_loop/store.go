package reviewloop

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/storage"
	"github.com/google/uuid"
)

func init() {
	storage.RegisterCoreMigration("review_loop", 1, migrateReviewLoopV1)
	storage.RegisterCoreMigration("review_loop", 2, migrateReviewLoopV2)
	storage.RegisterCoreMigration("review_loop", 3, migrateReviewLoopV3)
}

func migrateReviewLoopV1(db *sql.DB) error {
	if db == nil {
		return nil
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS review_loop_tasks (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			project_root TEXT NOT NULL,
			worktree_path TEXT NOT NULL DEFAULT '',
			branch TEXT NOT NULL DEFAULT '',
			base_ref TEXT NOT NULL DEFAULT '',
			base_sha TEXT NOT NULL DEFAULT '',
			use_worktree INTEGER NOT NULL DEFAULT 1,
			dev_env_id TEXT NOT NULL DEFAULT '',
			dev_env_label TEXT NOT NULL DEFAULT '',
			dev_agent TEXT NOT NULL DEFAULT 'antigravity_cli',
			dev_model TEXT NOT NULL DEFAULT '',
			dev_effort TEXT NOT NULL DEFAULT '',
			dev_session_id TEXT NOT NULL DEFAULT '',
			review_env_id TEXT NOT NULL DEFAULT '',
			review_env_label TEXT NOT NULL DEFAULT '',
			review_agent TEXT NOT NULL DEFAULT 'codex',
			review_model TEXT NOT NULL DEFAULT '',
			review_effort TEXT NOT NULL DEFAULT '',
			review_thread_id TEXT NOT NULL DEFAULT '',
			context_pack_id TEXT NOT NULL DEFAULT '',
			auto_review_loop INTEGER NOT NULL DEFAULT 0,
			max_rounds INTEGER NOT NULL DEFAULT 3,
			current_round INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'planning',
			last_checkpoint_ref TEXT NOT NULL DEFAULT '',
			approved_fingerprint TEXT NOT NULL DEFAULT '',
			unread_attention INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '',
			created_at_ms INTEGER NOT NULL DEFAULT 0,
			updated_at_ms INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE INDEX IF NOT EXISTS idx_review_loop_tasks_updated ON review_loop_tasks(updated_at_ms DESC);`,
		`CREATE TABLE IF NOT EXISTS review_loop_turns (
			id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			role TEXT NOT NULL,
			kind TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL DEFAULT '',
			meta_json TEXT NOT NULL DEFAULT '',
			created_at_ms INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE INDEX IF NOT EXISTS idx_review_loop_turns_task_seq ON review_loop_turns(task_id, seq);`,
		`CREATE TABLE IF NOT EXISTS review_loop_rounds (
			id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL,
			round_no INTEGER NOT NULL,
			before_ref TEXT NOT NULL DEFAULT '',
			after_ref TEXT NOT NULL DEFAULT '',
			verdict TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			scope_files_json TEXT NOT NULL DEFAULT '[]',
			resolved_prev_json TEXT NOT NULL DEFAULT '[]',
			raw_json TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			created_at_ms INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE INDEX IF NOT EXISTS idx_review_loop_rounds_task_round ON review_loop_rounds(task_id, round_no);`,
		`CREATE TABLE IF NOT EXISTS review_loop_findings (
			id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL,
			round_no INTEGER NOT NULL,
			code TEXT NOT NULL,
			prev_code TEXT NOT NULL DEFAULT '',
			severity TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT '',
			file TEXT NOT NULL DEFAULT '',
			line_start INTEGER NOT NULL DEFAULT 0,
			line_end INTEGER NOT NULL DEFAULT 0,
			title TEXT NOT NULL DEFAULT '',
			trigger_path TEXT NOT NULL DEFAULT '',
			evidence TEXT NOT NULL DEFAULT '',
			suggested_fix TEXT NOT NULL DEFAULT '',
			disposition TEXT NOT NULL DEFAULT 'pending',
			user_note TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_review_loop_findings_task_round ON review_loop_findings(task_id, round_no);`,
		`CREATE TABLE IF NOT EXISTS review_loop_notes (
			id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL,
			file TEXT NOT NULL,
			line_start INTEGER NOT NULL DEFAULT 0,
			line_end INTEGER NOT NULL DEFAULT 0,
			body TEXT NOT NULL,
			sent_at_ms INTEGER NOT NULL DEFAULT 0,
			created_at_ms INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE INDEX IF NOT EXISTS idx_review_loop_notes_task ON review_loop_notes(task_id, created_at_ms);`,
		`CREATE TABLE IF NOT EXISTS review_loop_packs (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			project_pattern TEXT NOT NULL DEFAULT '',
			goal_prefix TEXT NOT NULL DEFAULT '',
			reference_paths TEXT NOT NULL DEFAULT '',
			review_rules TEXT NOT NULL DEFAULT '',
			default_dev_env_id TEXT NOT NULL DEFAULT '',
			default_review_env_id TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			updated_at_ms INTEGER NOT NULL DEFAULT 0
		);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("review_loop v1 migration: %w", err)
		}
	}
	return nil
}

func migrateReviewLoopV2(db *sql.DB) error {
	if db == nil {
		return nil
	}
	rows, err := db.Query(`PRAGMA table_info(review_loop_tasks)`)
	if err != nil {
		return fmt.Errorf("review_loop v2 inspect table_info: %w", err)
	}
	existing := make(map[string]bool)
	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notNull int
			dfltVal sql.NullString
			pk      int
		)
		if serr := rows.Scan(&cid, &name, &ctype, &notNull, &dfltVal, &pk); serr != nil {
			_ = rows.Close()
			return fmt.Errorf("review_loop v2 scan table_info: %w", serr)
		}
		existing[strings.ToLower(strings.TrimSpace(name))] = true
	}
	readErr := rows.Err()
	_ = rows.Close()
	if readErr != nil {
		return fmt.Errorf("review_loop v2 iterate table_info: %w", readErr)
	}
	if len(existing) == 0 {
		return nil
	}
	addCols := []struct {
		name string
		ddl  string
	}{
		{
			name: "materialize_deps",
			ddl:  `ALTER TABLE review_loop_tasks ADD COLUMN materialize_deps INTEGER NOT NULL DEFAULT 1`,
		},
		{
			name: "paused_branch",
			ddl:  `ALTER TABLE review_loop_tasks ADD COLUMN paused_branch TEXT NOT NULL DEFAULT ''`,
		},
		{
			name: "is_existing_branch",
			ddl:  `ALTER TABLE review_loop_tasks ADD COLUMN is_existing_branch INTEGER NOT NULL DEFAULT 0`,
		},
	}
	for _, col := range addCols {
		if existing[col.name] {
			continue
		}
		if _, err := db.Exec(col.ddl); err != nil {
			return fmt.Errorf("review_loop v2 add column %s: %w", col.name, err)
		}
	}
	return nil
}

func migrateReviewLoopV3(db *sql.DB) error {
	if db == nil {
		return nil
	}
	rows, err := db.Query(`PRAGMA table_info(review_loop_tasks)`)
	if err != nil {
		return fmt.Errorf("review_loop v3 inspect table_info: %w", err)
	}
	hasTable := false
	hasCol := false
	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notNull int
			dfltVal sql.NullString
			pk      int
		)
		if serr := rows.Scan(&cid, &name, &ctype, &notNull, &dfltVal, &pk); serr != nil {
			_ = rows.Close()
			return fmt.Errorf("review_loop v3 scan table_info: %w", serr)
		}
		hasTable = true
		if strings.EqualFold(strings.TrimSpace(name), "checkpoint_seq") {
			hasCol = true
		}
	}
	readErr := rows.Err()
	_ = rows.Close()
	if readErr != nil {
		return fmt.Errorf("review_loop v3 iterate table_info: %w", readErr)
	}
	if !hasTable || hasCol {
		return nil
	}
	if _, err := db.Exec(`ALTER TABLE review_loop_tasks ADD COLUMN checkpoint_seq INTEGER NOT NULL DEFAULT 0`); err != nil {
		return fmt.Errorf("review_loop v3 add column checkpoint_seq: %w", err)
	}
	return nil
}

// Store persists review-loop domain records in the core SQL database, or cleanly in-memory when db == nil.
type Store struct {
	mu       sync.RWMutex
	db       *sql.DB
	tasks    map[string]Task
	turns    map[string][]TurnEntry
	rounds   map[string][]ReviewRound
	findings map[string][]Finding
	notes    map[string][]DiffNote
	packs    map[string]ContextPack
}

// NewStore creates a Store backed by db (running idempotent v1 DDL when non-nil) or pure in-memory storage when db == nil.
func NewStore(db *sql.DB) (*Store, error) {
	s := &Store{
		db:       db,
		tasks:    make(map[string]Task),
		turns:    make(map[string][]TurnEntry),
		rounds:   make(map[string][]ReviewRound),
		findings: make(map[string][]Finding),
		notes:    make(map[string][]DiffNote),
		packs:    make(map[string]ContextPack),
	}
	if db != nil {
		if err := migrateReviewLoopV1(db); err != nil {
			return nil, err
		}
		if err := migrateReviewLoopV2(db); err != nil {
			return nil, err
		}
		if err := migrateReviewLoopV3(db); err != nil {
			return nil, err
		}
	}
	packs, err := s.ListContextPacks()
	if err != nil {
		return nil, err
	}
	if len(packs) == 0 {
		def := DefaultContextPack()
		def.UpdatedAt = time.Now().UTC()
		if err := s.SaveContextPack(def); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func intToBool(v int) bool {
	return v != 0
}

func timeToMs(ts time.Time) int64 {
	if ts.IsZero() {
		return 0
	}
	return ts.UnixMilli()
}

func msToTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func newID(prefix string) string {
	return prefix + "_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
}

// SaveTask inserts or updates a Task record.
func (s *Store) SaveTask(task Task) error {
	if strings.TrimSpace(task.ID) == "" {
		return fmt.Errorf("task id cannot be empty")
	}
	task.MaxRounds = ClampMaxRounds(task.MaxRounds)
	if task.DevAgent == "" {
		task.DevAgent = DefaultDevAgent
	}
	if task.ReviewAgent == "" {
		task.ReviewAgent = DefaultReviewAgent
	}
	if task.Status == "" {
		task.Status = StatusPlanning
	}
	now := time.Now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	if task.UpdatedAt.IsZero() {
		task.UpdatedAt = now
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		s.tasks[task.ID] = task
		return nil
	}
	_, err := s.db.Exec(`
		INSERT INTO review_loop_tasks (
			id, title, project_root, worktree_path, branch, base_ref, base_sha, use_worktree,
			materialize_deps, paused_branch, is_existing_branch,
			dev_env_id, dev_env_label, dev_agent, dev_model, dev_effort, dev_session_id,
			review_env_id, review_env_label, review_agent, review_model, review_effort, review_thread_id,
			context_pack_id, auto_review_loop, max_rounds, current_round, checkpoint_seq, status,
			last_checkpoint_ref, approved_fingerprint, unread_attention, last_error,
			created_at_ms, updated_at_ms
		) VALUES (
			?, ?, ?, ?, ?, ?, ?, ?,
			?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?, ?, ?,
			?, ?, ?, ?,
			?, ?
		)
		ON CONFLICT(id) DO UPDATE SET
			title = excluded.title,
			project_root = excluded.project_root,
			worktree_path = excluded.worktree_path,
			branch = excluded.branch,
			base_ref = excluded.base_ref,
			base_sha = excluded.base_sha,
			use_worktree = excluded.use_worktree,
			materialize_deps = excluded.materialize_deps,
			paused_branch = excluded.paused_branch,
			is_existing_branch = excluded.is_existing_branch,
			dev_env_id = excluded.dev_env_id,
			dev_env_label = excluded.dev_env_label,
			dev_agent = excluded.dev_agent,
			dev_model = excluded.dev_model,
			dev_effort = excluded.dev_effort,
			dev_session_id = excluded.dev_session_id,
			review_env_id = excluded.review_env_id,
			review_env_label = excluded.review_env_label,
			review_agent = excluded.review_agent,
			review_model = excluded.review_model,
			review_effort = excluded.review_effort,
			review_thread_id = excluded.review_thread_id,
			context_pack_id = excluded.context_pack_id,
			auto_review_loop = excluded.auto_review_loop,
			max_rounds = excluded.max_rounds,
			current_round = excluded.current_round,
			checkpoint_seq = excluded.checkpoint_seq,
			status = excluded.status,
			last_checkpoint_ref = excluded.last_checkpoint_ref,
			approved_fingerprint = excluded.approved_fingerprint,
			unread_attention = excluded.unread_attention,
			last_error = excluded.last_error,
			updated_at_ms = excluded.updated_at_ms
	`,
		task.ID, task.Title, task.ProjectRoot, task.WorktreePath, task.Branch, task.BaseRef, task.BaseSHA, boolToInt(task.UseWorktree),
		boolToInt(task.MaterializeDeps), task.PausedBranch, boolToInt(task.IsExistingBranch),
		task.DevEnvID, task.DevEnvLabel, task.DevAgent, task.DevModel, task.DevEffort, task.DevSessionID,
		task.ReviewEnvID, task.ReviewEnvLabel, task.ReviewAgent, task.ReviewModel, task.ReviewEffort, task.ReviewThreadID,
		task.ContextPackID, boolToInt(task.AutoReviewLoop), task.MaxRounds, task.CurrentRound, task.CheckpointSeq, string(task.Status),
		task.LastCheckpointRef, task.ApprovedFingerprint, boolToInt(task.UnreadAttention), task.LastError,
		timeToMs(task.CreatedAt), timeToMs(task.UpdatedAt),
	)
	return err
}

// GetTask loads a single task by ID.
func (s *Store) GetTask(taskID string) (Task, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		task, ok := s.tasks[taskID]
		return task, ok, nil
	}
	row := s.db.QueryRow(`
		SELECT
			id, title, project_root, worktree_path, branch, base_ref, base_sha, use_worktree,
			materialize_deps, paused_branch, is_existing_branch,
			dev_env_id, dev_env_label, dev_agent, dev_model, dev_effort, dev_session_id,
			review_env_id, review_env_label, review_agent, review_model, review_effort, review_thread_id,
			context_pack_id, auto_review_loop, max_rounds, current_round, checkpoint_seq, status,
			last_checkpoint_ref, approved_fingerprint, unread_attention, last_error,
			created_at_ms, updated_at_ms
		FROM review_loop_tasks WHERE id = ?
	`, taskID)
	task, err := scanTask(row)
	if err == sql.ErrNoRows {
		return Task{}, false, nil
	}
	if err != nil {
		return Task{}, false, err
	}
	return task, true, nil
}

// ListTasks returns all persisted tasks sorted by UpdatedAt descending.
func (s *Store) ListTasks() ([]Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		out := make([]Task, 0, len(s.tasks))
		for _, task := range s.tasks {
			out = append(out, task)
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		})
		return out, nil
	}
	rows, err := s.db.Query(`
		SELECT
			id, title, project_root, worktree_path, branch, base_ref, base_sha, use_worktree,
			materialize_deps, paused_branch, is_existing_branch,
			dev_env_id, dev_env_label, dev_agent, dev_model, dev_effort, dev_session_id,
			review_env_id, review_env_label, review_agent, review_model, review_effort, review_thread_id,
			context_pack_id, auto_review_loop, max_rounds, current_round, checkpoint_seq, status,
			last_checkpoint_ref, approved_fingerprint, unread_attention, last_error,
			created_at_ms, updated_at_ms
		FROM review_loop_tasks
		ORDER BY updated_at_ms DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		task, serr := scanTask(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

type sqlRowScanner interface {
	Scan(dest ...any) error
}

func scanTask(sc sqlRowScanner) (Task, error) {
	var (
		t                Task
		useWorktree      int
		materializeDeps  int
		isExistingBranch int
		autoLoop         int
		unread           int
		status           string
		createdMs        int64
		updatedMs        int64
	)
	err := sc.Scan(
		&t.ID, &t.Title, &t.ProjectRoot, &t.WorktreePath, &t.Branch, &t.BaseRef, &t.BaseSHA, &useWorktree,
		&materializeDeps, &t.PausedBranch, &isExistingBranch,
		&t.DevEnvID, &t.DevEnvLabel, &t.DevAgent, &t.DevModel, &t.DevEffort, &t.DevSessionID,
		&t.ReviewEnvID, &t.ReviewEnvLabel, &t.ReviewAgent, &t.ReviewModel, &t.ReviewEffort, &t.ReviewThreadID,
		&t.ContextPackID, &autoLoop, &t.MaxRounds, &t.CurrentRound, &t.CheckpointSeq, &status,
		&t.LastCheckpointRef, &t.ApprovedFingerprint, &unread, &t.LastError,
		&createdMs, &updatedMs,
	)
	if err != nil {
		return Task{}, err
	}
	t.UseWorktree = intToBool(useWorktree)
	t.MaterializeDeps = intToBool(materializeDeps)
	t.IsExistingBranch = intToBool(isExistingBranch)
	t.AutoReviewLoop = intToBool(autoLoop)
	t.UnreadAttention = intToBool(unread)
	t.Status = TaskStatus(status)
	t.MaxRounds = ClampMaxRounds(t.MaxRounds)
	t.CreatedAt = msToTime(createdMs)
	t.UpdatedAt = msToTime(updatedMs)
	return t, nil
}

// UpdateTaskSessionID atomically updates only the dev session ID or review thread ID on a task
// without clobbering concurrent status or checkpoint transitions.
func (s *Store) UpdateTaskSessionID(taskID, role, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if strings.TrimSpace(taskID) == "" || sid == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		task, ok := s.tasks[taskID]
		if !ok {
			return nil
		}
		if role == RoleCodex {
			task.ReviewThreadID = sid
		} else {
			task.DevSessionID = sid
		}
		s.tasks[taskID] = task
		return nil
	}
	if role == RoleCodex {
		_, err := s.db.Exec(`UPDATE review_loop_tasks SET review_thread_id = ? WHERE id = ?`, sid, taskID)
		return err
	}
	_, err := s.db.Exec(`UPDATE review_loop_tasks SET dev_session_id = ? WHERE id = ?`, sid, taskID)
	return err
}

// DeleteTask deletes a task and all associated turns, rounds, findings, and diff notes.
func (s *Store) DeleteTask(taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		delete(s.tasks, taskID)
		delete(s.turns, taskID)
		delete(s.rounds, taskID)
		delete(s.findings, taskID)
		delete(s.notes, taskID)
		return nil
	}
	stmts := []string{
		`DELETE FROM review_loop_turns WHERE task_id = ?`,
		`DELETE FROM review_loop_rounds WHERE task_id = ?`,
		`DELETE FROM review_loop_findings WHERE task_id = ?`,
		`DELETE FROM review_loop_notes WHERE task_id = ?`,
		`DELETE FROM review_loop_tasks WHERE id = ?`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q, taskID); err != nil {
			return err
		}
	}
	return nil
}

// AppendTurn appends a TurnEntry to a task timeline, auto-assigning ID, Seq, and CreatedAt if missing.
func (s *Store) AppendTurn(entry TurnEntry) (TurnEntry, error) {
	if strings.TrimSpace(entry.TaskID) == "" {
		return TurnEntry{}, fmt.Errorf("turn task_id cannot be empty")
	}
	if entry.ID == "" {
		entry.ID = newID("turn")
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		list := s.turns[entry.TaskID]
		if entry.Seq <= 0 {
			maxSeq := 0
			for _, item := range list {
				if item.Seq > maxSeq {
					maxSeq = item.Seq
				}
			}
			entry.Seq = maxSeq + 1
		}
		s.turns[entry.TaskID] = append(list, entry)
		return entry, nil
	}

	if entry.Seq <= 0 {
		var maxSeq int
		_ = s.db.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM review_loop_turns WHERE task_id = ?`, entry.TaskID).Scan(&maxSeq)
		entry.Seq = maxSeq + 1
	}
	_, err := s.db.Exec(`
		INSERT INTO review_loop_turns (id, task_id, seq, role, kind, title, content, meta_json, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, entry.ID, entry.TaskID, entry.Seq, entry.Role, entry.Kind, entry.Title, entry.Content, entry.MetaJSON, timeToMs(entry.CreatedAt))
	if err != nil {
		return TurnEntry{}, err
	}
	return entry, nil
}

// ListTurns returns all timeline turns for taskID ordered by Seq ascending.
func (s *Store) ListTurns(taskID string) ([]TurnEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		src := s.turns[taskID]
		out := make([]TurnEntry, len(src))
		copy(out, src)
		sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
		return out, nil
	}
	rows, err := s.db.Query(`
		SELECT id, task_id, seq, role, kind, title, content, meta_json, created_at_ms
		FROM review_loop_turns
		WHERE task_id = ?
		ORDER BY seq ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TurnEntry
	for rows.Next() {
		var (
			e         TurnEntry
			createdMs int64
		)
		if serr := rows.Scan(&e.ID, &e.TaskID, &e.Seq, &e.Role, &e.Kind, &e.Title, &e.Content, &e.MetaJSON, &createdMs); serr != nil {
			return nil, serr
		}
		e.CreatedAt = msToTime(createdMs)
		out = append(out, e)
	}
	return out, rows.Err()
}

// SaveRound inserts or updates a ReviewRound record.
func (s *Store) SaveRound(round ReviewRound) error {
	if strings.TrimSpace(round.TaskID) == "" {
		return fmt.Errorf("round task_id cannot be empty")
	}
	if round.ID == "" {
		round.ID = newID("rnd")
	}
	if round.CreatedAt.IsZero() {
		round.CreatedAt = time.Now().UTC()
	}

	scopeBytes, _ := json.Marshal(round.ScopeFiles)
	resolvedBytes, _ := json.Marshal(round.ResolvedPrev)

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		list := s.rounds[round.TaskID]
		replaced := false
		for i := range list {
			if list[i].ID == round.ID {
				list[i] = cloneRound(round)
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, cloneRound(round))
		}
		s.rounds[round.TaskID] = list
		return nil
	}
	_, err := s.db.Exec(`
		INSERT INTO review_loop_rounds (
			id, task_id, round_no, before_ref, after_ref, verdict, summary,
			scope_files_json, resolved_prev_json, raw_json, duration_ms, created_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			before_ref = excluded.before_ref,
			after_ref = excluded.after_ref,
			verdict = excluded.verdict,
			summary = excluded.summary,
			scope_files_json = excluded.scope_files_json,
			resolved_prev_json = excluded.resolved_prev_json,
			raw_json = excluded.raw_json,
			duration_ms = excluded.duration_ms
	`,
		round.ID, round.TaskID, round.RoundNo, round.BeforeRef, round.AfterRef, round.Verdict, round.Summary,
		string(scopeBytes), string(resolvedBytes), round.RawJSON, round.DurationMs, timeToMs(round.CreatedAt),
	)
	return err
}

func cloneRound(r ReviewRound) ReviewRound {
	cp := r
	if len(r.ScopeFiles) > 0 {
		cp.ScopeFiles = append([]string(nil), r.ScopeFiles...)
	}
	if len(r.ResolvedPrev) > 0 {
		cp.ResolvedPrev = append([]string(nil), r.ResolvedPrev...)
	}
	return cp
}

// ListRounds returns all review rounds for taskID ordered by RoundNo ascending.
func (s *Store) ListRounds(taskID string) ([]ReviewRound, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		src := s.rounds[taskID]
		out := make([]ReviewRound, len(src))
		for i, r := range src {
			out[i] = cloneRound(r)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].RoundNo != out[j].RoundNo {
				return out[i].RoundNo < out[j].RoundNo
			}
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		})
		return out, nil
	}
	rows, err := s.db.Query(`
		SELECT id, task_id, round_no, before_ref, after_ref, verdict, summary,
		       scope_files_json, resolved_prev_json, raw_json, duration_ms, created_at_ms
		FROM review_loop_rounds
		WHERE task_id = ?
		ORDER BY round_no ASC, created_at_ms ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReviewRound
	for rows.Next() {
		var (
			r           ReviewRound
			scopeJSON   string
			resolvedJS  string
			createdMs   int64
		)
		if serr := rows.Scan(
			&r.ID, &r.TaskID, &r.RoundNo, &r.BeforeRef, &r.AfterRef, &r.Verdict, &r.Summary,
			&scopeJSON, &resolvedJS, &r.RawJSON, &r.DurationMs, &createdMs,
		); serr != nil {
			return nil, serr
		}
		_ = json.Unmarshal([]byte(scopeJSON), &r.ScopeFiles)
		_ = json.Unmarshal([]byte(resolvedJS), &r.ResolvedPrev)
		r.CreatedAt = msToTime(createdMs)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveFindings stores all findings for a given task and review round, replacing prior items of the same round if re-saved.
func (s *Store) SaveFindings(taskID string, roundNo int, items []Finding) error {
	if strings.TrimSpace(taskID) == "" {
		return fmt.Errorf("finding task_id cannot be empty")
	}
	normalized := make([]Finding, len(items))
	for i, f := range items {
		f.TaskID = taskID
		f.RoundNo = roundNo
		if f.ID == "" {
			f.ID = newID("fnd")
		}
		if f.Disposition == "" {
			f.Disposition = DispositionPending
		}
		normalized[i] = f
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		var kept []Finding
		for _, existing := range s.findings[taskID] {
			if existing.RoundNo != roundNo {
				kept = append(kept, existing)
			}
		}
		s.findings[taskID] = append(kept, normalized...)
		return nil
	}
	if _, err := s.db.Exec(`DELETE FROM review_loop_findings WHERE task_id = ? AND round_no = ?`, taskID, roundNo); err != nil {
		return err
	}
	for _, f := range normalized {
		_, err := s.db.Exec(`
			INSERT INTO review_loop_findings (
				id, task_id, round_no, code, prev_code, severity, category,
				file, line_start, line_end, title, trigger_path, evidence, suggested_fix,
				disposition, user_note
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`,
			f.ID, f.TaskID, f.RoundNo, f.Code, f.PrevCode, f.Severity, f.Category,
			f.File, f.LineStart, f.LineEnd, f.Title, f.TriggerPath, f.Evidence, f.SuggestedFix,
			f.Disposition, f.UserNote,
		)
		if err != nil {
			return err
		}
	}
	return nil
}

// ListFindings returns all findings for taskID ordered by RoundNo ascending, then Code ascending.
func (s *Store) ListFindings(taskID string) ([]Finding, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		src := s.findings[taskID]
		out := make([]Finding, len(src))
		copy(out, src)
		sort.Slice(out, func(i, j int) bool {
			if out[i].RoundNo != out[j].RoundNo {
				return out[i].RoundNo < out[j].RoundNo
			}
			return out[i].Code < out[j].Code
		})
		return out, nil
	}
	rows, err := s.db.Query(`
		SELECT id, task_id, round_no, code, prev_code, severity, category,
		       file, line_start, line_end, title, trigger_path, evidence, suggested_fix,
		       disposition, user_note
		FROM review_loop_findings
		WHERE task_id = ?
		ORDER BY round_no ASC, code ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Finding
	for rows.Next() {
		var f Finding
		if serr := rows.Scan(
			&f.ID, &f.TaskID, &f.RoundNo, &f.Code, &f.PrevCode, &f.Severity, &f.Category,
			&f.File, &f.LineStart, &f.LineEnd, &f.Title, &f.TriggerPath, &f.Evidence, &f.SuggestedFix,
			&f.Disposition, &f.UserNote,
		); serr != nil {
			return nil, serr
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// UpdateFindingDisposition updates disposition and optional userNote for a single finding.
func (s *Store) UpdateFindingDisposition(taskID, findingID, disposition, userNote string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		list := s.findings[taskID]
		for i := range list {
			if list[i].ID == findingID {
				list[i].Disposition = disposition
				if userNote != "" {
					list[i].UserNote = userNote
				}
				return nil
			}
		}
		return fmt.Errorf("finding not found: %s", findingID)
	}
	var (
		res sql.Result
		err error
	)
	if userNote != "" {
		res, err = s.db.Exec(
			`UPDATE review_loop_findings SET disposition = ?, user_note = ? WHERE task_id = ? AND id = ?`,
			disposition, userNote, taskID, findingID,
		)
	} else {
		res, err = s.db.Exec(
			`UPDATE review_loop_findings SET disposition = ? WHERE task_id = ? AND id = ?`,
			disposition, taskID, findingID,
		)
	}
	if err != nil {
		return err
	}
	if n, rerr := res.RowsAffected(); rerr == nil && n == 0 {
		return fmt.Errorf("finding not found: %s", findingID)
	}
	return nil
}

// BatchUpdateFindingDispositions updates the disposition of multiple finding IDs for taskID.
func (s *Store) BatchUpdateFindingDispositions(taskID string, ids []string, disposition string) error {
	if len(ids) == 0 {
		return nil
	}
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		list := s.findings[taskID]
		for i := range list {
			if _, ok := idSet[list[i].ID]; ok {
				list[i].Disposition = disposition
			}
		}
		return nil
	}
	for _, id := range ids {
		if _, err := s.db.Exec(
			`UPDATE review_loop_findings SET disposition = ? WHERE task_id = ? AND id = ?`,
			disposition, taskID, id,
		); err != nil {
			return err
		}
	}
	return nil
}

// MarkFindingsVerifiedByCode marks findings whose Code is in resolvedCodes as verified.
func (s *Store) MarkFindingsVerifiedByCode(taskID string, resolvedCodes []string) error {
	if len(resolvedCodes) == 0 {
		return nil
	}
	codeSet := make(map[string]struct{}, len(resolvedCodes))
	for _, c := range resolvedCodes {
		c = strings.TrimSpace(c)
		if c != "" {
			codeSet[strings.ToUpper(c)] = struct{}{}
		}
	}
	if len(codeSet) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		list := s.findings[taskID]
		for i := range list {
			if _, ok := codeSet[strings.ToUpper(list[i].Code)]; ok {
				list[i].Disposition = DispositionVerified
			}
		}
		return nil
	}
	for code := range codeSet {
		if _, err := s.db.Exec(
			`UPDATE review_loop_findings SET disposition = ? WHERE task_id = ? AND UPPER(code) = ?`,
			DispositionVerified, taskID, code,
		); err != nil {
			return err
		}
	}
	return nil
}

// SaveNote inserts or updates a human DiffNote.
func (s *Store) SaveNote(note DiffNote) error {
	if strings.TrimSpace(note.TaskID) == "" {
		return fmt.Errorf("note task_id cannot be empty")
	}
	if note.ID == "" {
		note.ID = newID("note")
	}
	if note.CreatedAt.IsZero() {
		note.CreatedAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		list := s.notes[note.TaskID]
		replaced := false
		for i := range list {
			if list[i].ID == note.ID {
				list[i] = note
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, note)
		}
		s.notes[note.TaskID] = list
		return nil
	}
	_, err := s.db.Exec(`
		INSERT INTO review_loop_notes (id, task_id, file, line_start, line_end, body, sent_at_ms, created_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			file = excluded.file,
			line_start = excluded.line_start,
			line_end = excluded.line_end,
			body = excluded.body,
			sent_at_ms = excluded.sent_at_ms
	`, note.ID, note.TaskID, note.File, note.LineStart, note.LineEnd, note.Body, timeToMs(note.SentAt), timeToMs(note.CreatedAt))
	return err
}

// ListNotes returns all DiffNotes for taskID ordered by CreatedAt ascending.
func (s *Store) ListNotes(taskID string) ([]DiffNote, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		src := s.notes[taskID]
		out := make([]DiffNote, len(src))
		copy(out, src)
		sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
		return out, nil
	}
	rows, err := s.db.Query(`
		SELECT id, task_id, file, line_start, line_end, body, sent_at_ms, created_at_ms
		FROM review_loop_notes
		WHERE task_id = ?
		ORDER BY created_at_ms ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DiffNote
	for rows.Next() {
		var (
			n         DiffNote
			sentMs    int64
			createdMs int64
		)
		if serr := rows.Scan(&n.ID, &n.TaskID, &n.File, &n.LineStart, &n.LineEnd, &n.Body, &sentMs, &createdMs); serr != nil {
			return nil, serr
		}
		n.SentAt = msToTime(sentMs)
		n.CreatedAt = msToTime(createdMs)
		out = append(out, n)
	}
	return out, rows.Err()
}

// DeleteNote removes a single DiffNote by task and note ID.
func (s *Store) DeleteNote(taskID, noteID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		list := s.notes[taskID]
		kept := list[:0]
		for _, n := range list {
			if n.ID != noteID {
				kept = append(kept, n)
			}
		}
		s.notes[taskID] = kept
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM review_loop_notes WHERE task_id = ? AND id = ?`, taskID, noteID)
	return err
}

// MarkNotesSent stamps SentAt on the specified note IDs.
func (s *Store) MarkNotesSent(taskID string, ids []string, sentAt time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	if sentAt.IsZero() {
		sentAt = time.Now().UTC()
	}
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		list := s.notes[taskID]
		for i := range list {
			if _, ok := idSet[list[i].ID]; ok {
				list[i].SentAt = sentAt
			}
		}
		return nil
	}
	ms := timeToMs(sentAt)
	for _, id := range ids {
		if _, err := s.db.Exec(
			`UPDATE review_loop_notes SET sent_at_ms = ? WHERE task_id = ? AND id = ?`,
			ms, taskID, id,
		); err != nil {
			return err
		}
	}
	return nil
}

// SaveContextPack inserts or updates a ContextPack.
func (s *Store) SaveContextPack(pack ContextPack) error {
	if strings.TrimSpace(pack.Name) == "" {
		return fmt.Errorf("context pack name cannot be empty")
	}
	if pack.ID == "" {
		pack.ID = newID("pack")
	}
	if pack.UpdatedAt.IsZero() {
		pack.UpdatedAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		s.packs[pack.ID] = pack
		return nil
	}
	_, err := s.db.Exec(`
		INSERT INTO review_loop_packs (
			id, name, project_pattern, goal_prefix, reference_paths, review_rules,
			default_dev_env_id, default_review_env_id, enabled, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			project_pattern = excluded.project_pattern,
			goal_prefix = excluded.goal_prefix,
			reference_paths = excluded.reference_paths,
			review_rules = excluded.review_rules,
			default_dev_env_id = excluded.default_dev_env_id,
			default_review_env_id = excluded.default_review_env_id,
			enabled = excluded.enabled,
			updated_at_ms = excluded.updated_at_ms
	`,
		pack.ID, pack.Name, pack.ProjectPattern, pack.GoalPrefix, pack.ReferencePaths, pack.ReviewRules,
		pack.DefaultDevEnvID, pack.DefaultReviewEnvID, boolToInt(pack.Enabled), timeToMs(pack.UpdatedAt),
	)
	return err
}

// GetContextPack returns a single ContextPack by ID.
func (s *Store) GetContextPack(id string) (ContextPack, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		p, ok := s.packs[id]
		return p, ok, nil
	}
	row := s.db.QueryRow(`
		SELECT id, name, project_pattern, goal_prefix, reference_paths, review_rules,
		       default_dev_env_id, default_review_env_id, enabled, updated_at_ms
		FROM review_loop_packs WHERE id = ?
	`, id)
	var (
		p         ContextPack
		enabled   int
		updatedMs int64
	)
	err := row.Scan(
		&p.ID, &p.Name, &p.ProjectPattern, &p.GoalPrefix, &p.ReferencePaths, &p.ReviewRules,
		&p.DefaultDevEnvID, &p.DefaultReviewEnvID, &enabled, &updatedMs,
	)
	if err == sql.ErrNoRows {
		return ContextPack{}, false, nil
	}
	if err != nil {
		return ContextPack{}, false, err
	}
	p.Enabled = intToBool(enabled)
	p.UpdatedAt = msToTime(updatedMs)
	return p, true, nil
}

// ListContextPacks returns all ContextPacks ordered with the built-in pack first, then by Name ascending.
func (s *Store) ListContextPacks() ([]ContextPack, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.db == nil {
		out := make([]ContextPack, 0, len(s.packs))
		for _, p := range s.packs {
			out = append(out, p)
		}
		sortContextPacks(out)
		return out, nil
	}
	rows, err := s.db.Query(`
		SELECT id, name, project_pattern, goal_prefix, reference_paths, review_rules,
		       default_dev_env_id, default_review_env_id, enabled, updated_at_ms
		FROM review_loop_packs
		ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ContextPack
	for rows.Next() {
		var (
			p         ContextPack
			enabled   int
			updatedMs int64
		)
		if serr := rows.Scan(
			&p.ID, &p.Name, &p.ProjectPattern, &p.GoalPrefix, &p.ReferencePaths, &p.ReviewRules,
			&p.DefaultDevEnvID, &p.DefaultReviewEnvID, &enabled, &updatedMs,
		); serr != nil {
			return nil, serr
		}
		p.Enabled = intToBool(enabled)
		p.UpdatedAt = msToTime(updatedMs)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sortContextPacks(out)
	return out, nil
}

func sortContextPacks(packs []ContextPack) {
	sort.Slice(packs, func(i, j int) bool {
		if packs[i].ID == DefaultContextPackID && packs[j].ID != DefaultContextPackID {
			return true
		}
		if packs[j].ID == DefaultContextPackID && packs[i].ID != DefaultContextPackID {
			return false
		}
		return strings.ToLower(packs[i].Name) < strings.ToLower(packs[j].Name)
	})
}

// DeleteContextPack deletes a ContextPack by ID.
func (s *Store) DeleteContextPack(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db == nil {
		delete(s.packs, id)
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM review_loop_packs WHERE id = ?`, id)
	return err
}
