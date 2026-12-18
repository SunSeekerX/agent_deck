package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	MaxActive  = 3
	SendDelay  = 20 * time.Second
	RunTimeout = 15 * time.Minute
)

type Snapshot struct {
	Tasks      []Task
	Damaged    int
	SaveFailed bool
}

type Service struct {
	mu            sync.Mutex // Only used by background callers. Never held during model or web requests.
	disk          store
	dataDir       string
	tasks         map[string]Task
	active        map[string]context.CancelCauseFunc
	jobs          sync.WaitGroup
	ctx           context.Context
	cancel        context.CancelFunc
	wake, changes chan struct{}
	runtime       *Runtime
	damaged       int
	unsaved       map[string]bool
	grace         time.Duration
}

func Open(dir string, rt *Runtime) (*Service, error) {
	if dir == "" || rt == nil {
		return nil, ErrStore
	}
	disk := taskStore(dir)
	tasks, bad, err := disk.load()
	if err != nil {
		return nil, err
	}
	if rt.getDataDir() == "" {
		rt.SetDataDir(dir)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		disk: disk, dataDir: dir, tasks: tasks, active: make(map[string]context.CancelCauseFunc),
		ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), changes: make(chan struct{}, 1),
		runtime: rt, damaged: bad, grace: SendDelay, unsaved: make(map[string]bool),
	}
	for id, t := range tasks {
		if t.PendingConfirmation {
			if !disk.hasConfirmedProposal(t) {
				delete(tasks, id)
				bad++
				continue
			}
			t.PendingConfirmation = false
			t.Paused = false
			if err = disk.put(t); err != nil {
				cancel()
				return nil, err
			}
			tasks[id] = t
		}
		if t.Current.Phase.Busy() {
			s.recover(&t)
			if err = s.disk.put(t); err != nil {
				cancel()
				return nil, err
			}
			tasks[id] = t
		}
	}
	s.jobs.Add(1)
	go s.loop()
	rt.setDefaultTaskLister(s, func() []Task { return s.Snapshot().Tasks })
	return s, nil
}

// RevokeEngines cancels active LLM-preparation scheduled runs bound to explicitly revoked engines.
func (s *Service) RevokeEngines(ids ...string) {
	if s == nil || len(ids) == 0 {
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
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, cancel := range s.active {
		t, ok := s.tasks[id]
		if !ok || cancel == nil || (!revoked[t.Request.Engine] && !revoked[t.Request.Reviewer]) {
			continue
		}
		// Never interrupt an already-approved Applying/Reversing delivery phase;
		// only cancel LLM preparation phases whose engine was explicitly revoked.
		switch t.Current.Phase {
		case Queued, Collecting, Writing, Checking:
			cancel(ErrSource)
		}
	}
}

func (s *Service) recover(t *Task) {
	phase := Interrupted
	switch t.Current.Phase {
	case Applying, Reversing:
		phase = Uncertain
	case Grace:
		if t.Current.ActiveTool == "" {
			phase = Review
		}
	}
	revoke(t)
	t.transition(phase, "", time.Now())
}

func revoke(t *Task) {
	t.Paused = t.Schedule.Valid()
	t.Automatic = false
	t.AuthorizedForm = ""
}

func (s *Service) Changes() <-chan struct{} { return s.changes }
func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	state := Snapshot{Damaged: s.damaged, SaveFailed: len(s.unsaved) > 0, Tasks: make([]Task, 0, len(s.tasks))}
	for _, t := range s.tasks {
		state.Tasks = append(state.Tasks, t)
	}
	s.mu.Unlock()
	// No mutable slice in a public snapshot can alter a pending approval.
	for i, t := range state.Tasks {
		c := t.clone()
		c.Current.Evidence = slices.Clone(c.Current.Evidence)
		c.Current.Changes = slices.Clone(c.Current.Changes)
		for j := range c.History {
			h := &c.History[j]
			h.Evidence = slices.Clone(h.Evidence)
			h.Changes = slices.Clone(h.Changes)
			h.Log = slices.Clone(h.Log)
		}
		state.Tasks[i] = c
	}
	slices.SortFunc(state.Tasks, func(a, b Task) int { return b.Current.Started.Compare(a.Current.Started) })
	return state
}

func (s *Service) Shutdown(ctx context.Context) error {
	if s.runtime != nil {
		s.runtime.clearDefaultTaskLister(s)
	}
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.jobs.Wait(); close(done) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.unsaved) > 0 {
		return ErrStore
	}
	return nil
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
func (s *Service) put(t Task) error {
	if err := s.disk.put(t); err != nil {
		s.unsaved[t.ID] = true
		signal(s.changes)
		return err
	}
	s.tasks[t.ID] = t
	signal(s.changes)
	return nil
}

func (s *Service) Create(q Request) (string, error) {
	if err := q.Validate(); err != nil {
		return "", err
	}
	if q.Delivery.Channel != Organize && !s.runtime.available(q) {
		return "", ErrSource
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return "", s.ctx.Err()
	}
	if len(s.unsaved) > 0 {
		return "", ErrStore
	}
	now := time.Now()
	t := Task{ID: uuid.NewString(), Created: now, Request: q.clone()}
	t.begin(uuid.NewString(), time.Time{}, now)
	if err := s.put(t); err != nil {
		return "", err
	}
	signal(s.wake)
	return t.ID, nil
}

type Operation string

const (
	Repeat         Operation = "repeat"
	Pause          Operation = "pause"
	Resume         Operation = "resume"
	Unset          Operation = "unset"
	StartNow       Operation = "start"
	Stop           Operation = "stop"
	Approve        Operation = "approve"
	Reject         Operation = "reject"
	Undo           Operation = "undo"
	ConfirmOutcome Operation = "confirm_outcome"
	Forget         Operation = "forget"
)

type Command struct {
	ScheduledTools *[]ScheduledTool
	ID, RunID      string
	Op             Operation
	Plan           Schedule
	Automatic      bool
}

var errStopped = errors.New("assistant task stopped")

func (s *Service) Control(c Command) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[c.ID]
	if !ok || c.RunID != t.Current.ID || s.ctx.Err() != nil {
		return ErrInvalid
	}
	r := t.Current
	now := time.Now()
	if c.Op == Stop {
		if r.Phase == Applying || r.Phase == Reversing {
			return ErrBusy
		}
		if cancel := s.active[c.ID]; cancel != nil {
			cancel(errStopped)
			return nil
		}
		if r.Phase != Queued && r.Phase != Grace {
			return ErrBusy
		}
		t.transition(Canceled, "", now)
		s.tasks[t.ID] = t
		signal(s.wake)
		return s.put(t)
	}
	deescalate := c.Op == Reject || c.Op == Pause || c.Op == Unset
	if len(s.unsaved) > 0 && !deescalate {
		return ErrStore
	}
	if r.Phase.Busy() || s.active[c.ID] != nil {
		return ErrBusy
	}
	switch c.Op {
	case Repeat:
		if !c.Plan.Valid() || r.Phase == Uncertain || r.Phase == Interrupted {
			return ErrInvalid
		}
		if c.ScheduledTools != nil {
			t.Request.ScheduledTools = slices.Clone(*c.ScheduledTools)
			if err := t.Request.Validate(); err != nil {
				return err
			}
		}
		t.Schedule = c.Plan
		t.Paused = false
		t.Next = c.Plan.Next(now)
		t.Automatic = c.Automatic && t.Request.Delivery.Channel != Draft
		t.AuthorizedForm = ""
		if t.Automatic {
			if r.Phase != Review && r.Phase != Done && r.Phase != Canceled {
				return ErrInvalid
			}
			if t.Request.Delivery.Channel == Submit {
				if r.FormHash == "" || r.FormAction == "" {
					return ErrTarget
				}
				t.AuthorizedForm = r.FormHash
			}
		}
	case Pause, Resume, Unset:
		if !t.Schedule.Valid() {
			return ErrInvalid
		}
		if c.Op == Resume && (r.Phase == Uncertain || r.Phase == Interrupted) {
			return ErrInvalid
		}
		t.Paused = c.Op == Pause
		t.Next = t.Schedule.Next(now)
		if c.Op == Unset {
			t.Schedule = Schedule{}
			t.Next = time.Time{}
			revoke(&t)
		}
	case StartNow:
		if r.Phase == Review || r.Phase == Uncertain {
			return ErrBusy
		}
		if t.Request.Delivery.Channel != Organize && !s.runtime.available(t.Request) {
			return ErrSource
		}
		t.begin(uuid.NewString(), time.Time{}, now)
	case Approve:
		if r.Phase != Review || t.Request.Delivery.Channel == Draft {
			return ErrInvalid
		}
		t.transition(Grace, "", now)
	case Reject:
		if r.Phase != Review {
			return ErrInvalid
		}
		t.transition(Canceled, "", now)
	case ConfirmOutcome:
		// An ambiguous delivery must be resolved by a person before resuming.
		if r.Phase != Uncertain {
			return ErrInvalid
		}
		t.transition(Canceled, "acknowledged", now)
		revoke(&t)
	case Undo:
		if r.Phase != Done || t.Request.Delivery.Channel != Organize || len(r.Changes) == 0 {
			return ErrInvalid
		}
		revoke(&t)
		t.Current.Error = ""
		t.transition(Reversing, "", now)
	case Forget:
		if r.Phase == Uncertain {
			return ErrBusy
		}
		if err := s.disk.remove(c.ID); err != nil {
			return err
		}
		delete(s.tasks, c.ID)
		signal(s.changes)
		signal(s.wake)
		return nil
	default:
		return ErrInvalid
	}
	if c.Op != Approve && c.Op != Undo && c.Op != StartNow && c.Op != Reject && c.Op != ConfirmOutcome {
		t.Current.Log = append(slices.Clone(r.Log), Event{now, r.Phase, string(c.Op)})
		if len(t.Current.Log) > 64 {
			t.Current.Log = t.Current.Log[1:]
		}
	}
	// Retain cancellations even when the disk is unavailable. RetrySave must
	// never restore a state that the user has just explicitly revoked.
	if deescalate {
		s.tasks[t.ID] = t
	}
	signal(s.wake)
	return s.put(t)
}

func (s *Service) loop() {
	defer s.jobs.Done()
	for s.ctx.Err() == nil {
		next := s.dispatch(time.Now())
		var timer *time.Timer
		var deadline <-chan time.Time
		if !next.IsZero() {
			timer = time.NewTimer(max(time.Until(next), time.Millisecond))
			deadline = timer.C
		}
		select {
		case <-s.ctx.Done():
		case <-s.wake:
		case <-s.runtime.catalogChanged:
		case <-deadline:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// A durable run is claimed before dispatch. A missed schedule coalesces to
// its latest occurrence. Never replace work waiting for a user's decision.
func (s *Service) dispatch(now time.Time) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	var next time.Time
	if s.ctx.Err() != nil || len(s.unsaved) > 0 {
		return next
	}
	for _, t := range s.tasks {
		if len(s.active) >= MaxActive {
			break
		}
		if t.PendingConfirmation || s.active[t.ID] != nil {
			continue
		}
		p := t.Current.Phase
		if p != Queued && p != Grace && p != Reversing {
			if t.Paused || !t.Schedule.Valid() || p == Review || p == Uncertain || p == Interrupted {
				continue
			}
			if now.Before(t.Next) {
				if next.IsZero() || t.Next.Before(next) {
					next = t.Next
				}
				continue
			}
			if t.Request.Delivery.Channel != Organize && !s.runtime.available(t.Request) {
				// Discovery and gateway startup complete asynchronously. Leave the
				// due time unclaimed until this exact execution target is available.
				continue
			}
			due := t.Schedule.latest(now)
			t.Next = t.Schedule.Next(now)
			t.begin(uuid.NewString(), due, now)
			if s.put(t) != nil {
				break
			}
		}
		ctx, cancel := context.WithCancelCause(s.ctx)
		s.active[t.ID] = cancel
		s.jobs.Add(1)
		go s.work(ctx, t.clone(), s.grace)
	}
	return next
}

func (s *Service) progress(ctx context.Context, t *Task, p Phase, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(s.unsaved) > 0 {
		return ErrStore
	}
	// Applying is a durable boundary. A failed write here means no call was made.
	next := *t
	next.transition(p, detail, time.Now())
	if err := s.put(next.clone()); err != nil {
		return err
	}
	*t = next
	return nil
}

func (s *Service) work(ctx context.Context, t Task, grace time.Duration) {
	defer s.jobs.Done()
	ctx, stop := context.WithTimeout(ctx, RunTimeout)
	defer stop()
	var err error
	defer func() {
		if recover() != nil {
			err = ErrInvalid
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		// Stop and completion can race. Honor an accepted stop even when the
		// source returned successfully just before cancellation or shutdown.
		stopped := errors.Is(context.Cause(ctx), errStopped)
		if errors.Is(context.Cause(ctx), ErrSource) || errors.Is(err, ErrSource) {
			t.Current.SourceRevoked = true
			err = ErrSource
		}
		s.active[t.ID](nil)
		delete(s.active, t.ID)
		if stopped {
			t.transition(Canceled, "", time.Now())
		} else if err != nil {
			p := Failed
			if t.Current.Phase == Applying || t.Current.Phase == Reversing {
				revoke(&t)
				if !confirmedNoDelivery(err) {
					p = Uncertain
					if t.Current.ActiveTool != "" {
						t.Current.Error = "delivery_uncertain"
					}
				} else if t.Current.Phase == Reversing {
					// A rejected or fully rolled-back undo preserves the original
					// completed move. The user can resolve a conflict and try again.
					p = Done
				}
			} else if errors.Is(err, errPartialTruncated) {
				p = Interrupted
				if t.Current.Error == "" {
					t.Current.Error = "max_tokens"
				}
			} else if s.ctx.Err() != nil {
				s.recover(&t)
				p = t.Current.Phase
			} else if errors.Is(err, context.Canceled) {
				p = Canceled
			}
			if p == Failed || p == Uncertain || p == Done {
				if t.Current.Error == "" {
					t.Current.Error = failure(err)
				}
			}
			if t.Current.Phase != p {
				t.transition(p, t.Current.Error, time.Now())
			}
		}
		if s.put(t) != nil {
			// Keep the in-memory receipt and stop new work until persistence recovers.
			s.tasks[t.ID] = t
		}
		signal(s.wake)
	}()
	phase := func(p Phase, detail string) error {
		if e := s.progress(ctx, &t, p, detail); e != nil {
			return e
		}
		if p == Grace && t.Current.ActiveTool != "" {
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
		return nil
	}
	switch t.Current.Phase {
	case Queued:
		if err = phase(Collecting, ""); err != nil {
			return
		}
		if err = s.runtime.prepareWithDir(ctx, s.dataDir, &t, phase); err != nil {
			return
		}
		if ctx.Err() != nil {
			err = ctx.Err()
			return
		}
		if t.Request.Delivery.Channel == Draft || t.Current.Unchanged || (t.Request.Delivery.Channel == Organize && len(t.Current.Changes) == 0) {
			t.transition(Done, "", time.Now())
			return
		}
		if t.Request.Delivery.Channel == Submit && t.Automatic && (t.AuthorizedForm == "" || t.AuthorizedForm != t.Current.FormHash) {
			// A changed form needs new consent, even if the source URL stayed the same.
			revoke(&t)
		}
		if !t.Automatic || t.Current.Scheduled.IsZero() {
			t.transition(Review, "", time.Now())
			return
		}
		if err = phase(Grace, "auto"); err != nil {
			return
		}
	case Reversing:
		err = applyMoves(ctx, t.Request.Paths[0], t.Current.Changes, true)
		if err == nil {
			t.transition(Undone, "", time.Now())
		}
		return
	case Grace:
	default:
		err = ErrInvalid
		return
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		err = ctx.Err()
		return
	case <-timer.C:
	}
	if err = phase(Applying, ""); err != nil {
		return
	}
	if err = s.runtime.apply(ctx, t); err == nil {
		t.transition(Done, "", time.Now())
	}
}

// RetrySave never restarts an in-flight delivery.
func (s *Service) RetrySave() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	for id := range s.unsaved {
		if t, exists := s.tasks[id]; exists {
			if err := s.disk.put(t); err != nil {
				return err
			}
		}
		delete(s.unsaved, id)
	}
	signal(s.changes)
	signal(s.wake)
	return nil
}
