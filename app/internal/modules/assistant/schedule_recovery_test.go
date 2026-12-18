package assistant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func mailJob() Request {
	return Request{Instruction: "send", Engine: "writer", Delivery: Delivery{
		Channel: SMTP, Account: "sender@example.org", Server: "smtp.example.org:465",
		Password: "fixture", Address: "recipient@example.org",
	}}
}

// Prevent the atomic writer from replacing its backup without relying on
// filesystem permissions, which differ between test users on Windows.
func blockBackup(t *testing.T, dir, id string) func() {
	t.Helper()
	p := filepath.Join(dir, "assistant", id+".task.bak")
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScheduleRecoveryPreservesConsentBoundaries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt, calls := testRuntime(t)
	var sends atomic.Int32
	rt.sendMail = func(context.Context, Delivery, string, string) error {
		sends.Add(1)
		return nil
	}
	expected := map[string]Phase{}
	for prior, next := range map[Phase]Phase{
		Queued: Interrupted, Collecting: Interrupted, Writing: Interrupted,
		Checking: Interrupted, Grace: Review, Applying: Uncertain, Reversing: Uncertain,
	} {
		task := dueFixture(t, dir, mailJob(), "approved")
		task.Current.Result = "reviewed"
		task.Current.Phase = prior
		if err := taskStore(dir).put(task); err != nil {
			t.Fatal(err)
		}
		expected[task.ID] = next
	}
	for range 2 {
		s := testOpen(t, dir, rt)
		if len(s.Snapshot().Tasks) != len(expected) {
			t.Fatal("in-flight receipts disappeared")
		}
		s.dispatch(time.Now())
		for _, task := range s.Snapshot().Tasks {
			if task.Current.Phase != expected[task.ID] || !task.Paused || task.Automatic || task.AuthorizedForm != "" {
				t.Fatalf("unexpected recovery state: %q paused=%t auto=%t", task.Current.Phase, task.Paused, task.Automatic)
			}
			if task.Current.Phase == Uncertain {
				for _, op := range []Operation{StartNow, Resume, Forget, Approve} {
					if s.Control(Command{ID: task.ID, RunID: task.Current.ID, Op: op}) == nil {
						t.Fatalf("accepted %s while delivery outcome was unknown", op)
					}
				}
			}
		}
		if err := s.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 0 || sends.Load() != 0 {
		t.Fatal("recovery replayed a claimed task")
	}
}

func TestScheduleRecoveryRejectsUnknownOrSwappedRecords(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt, calls := testRuntime(t)
	task := dueFixture(t, dir, mailJob(), "approved")
	task.Current.Phase = Phase("future_state")
	disk := taskStore(dir)
	if err := disk.put(task); err != nil {
		t.Fatal(err)
	}
	from := filepath.Join(disk.root, task.ID+".task")
	raw, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(disk.root, uuid.NewString()+".task"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	s := testOpen(t, dir, rt)
	s.dispatch(time.Now())
	if state := s.Snapshot(); state.Damaged != 2 || len(state.Tasks) != 0 || calls.Load() != 0 {
		t.Fatalf("unknown record was dispatched, damaged=%d tasks=%d", state.Damaged, len(state.Tasks))
	}
}

func TestScheduleCancellationSurvivesSaveRetry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt, _ := testRuntime(t)
	var sent atomic.Int32
	rt.sendMail = func(context.Context, Delivery, string, string) error {
		sent.Add(1)
		return nil
	}
	s := testOpen(t, dir, rt)
	id, err := s.Create(mailJob())
	if err != nil {
		t.Fatal(err)
	}
	mail := await(t, s, id, Review)

	// Occupy all worker slots, leaving the approved run in the grace queue.
	wait := make(chan struct{})
	defer close(wait)
	rt.SetSources([]Source{{ID: "writer", Generate: func(ctx context.Context, _, _ string) (Answer, error) {
		select {
		case <-wait:
			return Answer{Text: "finished"}, nil
		case <-ctx.Done():
			return Answer{}, ctx.Err()
		}
	}}})
	for range MaxActive {
		wid, err := s.Create(Request{Instruction: "wait", Engine: "writer"})
		if err != nil {
			t.Fatal(err)
		}
		await(t, s, wid, Writing)
	}
	issue(t, s, mail, Approve)
	s.dispatch(time.Now())
	unblock := blockBackup(t, dir, mail.ID)
	if err = s.Control(Command{ID: mail.ID, RunID: mail.Current.ID, Op: Stop}); !errors.Is(err, ErrStore) {
		t.Fatalf("expected a failed save, got %v", err)
	}
	if !s.Snapshot().SaveFailed || !errors.Is(s.RetrySave(), ErrStore) {
		t.Fatal("a failed cancellation was hidden")
	}
	await(t, s, id, Canceled)
	unblock()
	if err = s.RetrySave(); err != nil {
		t.Fatal(err)
	}
	if s.Snapshot().SaveFailed || sent.Load() != 0 {
		t.Fatal("retry rearmed the canceled delivery")
	}
	tasks, damaged, err := taskStore(dir).load()
	if err != nil || damaged != 0 || tasks[id].Current.Phase != Canceled {
		t.Fatal("cancellation not durable")
	}
}

func TestScheduleApplyRequiresDurableReceipt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt, _ := testRuntime(t)
	var sent atomic.Int32
	rt.sendMail = func(context.Context, Delivery, string, string) error {
		sent.Add(1)
		return nil
	}
	s := testOpen(t, dir, rt)
	id, err := s.Create(mailJob())
	if err != nil {
		t.Fatal(err)
	}
	task := await(t, s, id, Review)
	unblock := blockBackup(t, dir, id)
	if err = s.progress(context.Background(), &task, Applying, ""); !errors.Is(err, ErrStore) {
		t.Fatalf("expected failed apply marker, got %v", err)
	}
	if task.Current.Phase != Review || !s.Snapshot().SaveFailed {
		t.Fatal("a never-attempted send was marked in flight")
	}
	unblock()
	if err = s.RetrySave(); err != nil {
		t.Fatal(err)
	}
	if sent.Load() != 0 || s.Snapshot().Tasks[0].Current.Phase != Review {
		t.Fatal("save retry accidentally approved the send")
	}
}

func TestScheduleFinalReceiptRetryNeverReplays(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt, _ := testRuntime(t)
	var sent atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	rt.sendMail = func(ctx context.Context, _ Delivery, _, _ string) error {
		sent.Add(1)
		started <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s := testOpen(t, dir, rt)
	s.mu.Lock()
	s.grace = time.Millisecond
	s.mu.Unlock()
	id, err := s.Create(mailJob())
	if err != nil {
		t.Fatal(err)
	}
	task := await(t, s, id, Review)
	issue(t, s, task, Approve)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery not started")
	}
	if err = s.Control(Command{ID: id, RunID: task.Current.ID, Op: Stop}); !errors.Is(err, ErrBusy) {
		t.Fatal("promised undo after send started")
	}
	unblock := blockBackup(t, dir, id)
	close(release)
	await(t, s, id, Done)
	if !s.Snapshot().SaveFailed {
		t.Fatal("missing save warning")
	}
	unblock()
	if err = s.RetrySave(); err != nil {
		t.Fatal(err)
	}
	if err = s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.RetrySave(), context.Canceled) {
		t.Fatal("closed service may overwrite a newly restored store")
	}
	reopened := testOpen(t, dir, rt)
	last := await(t, reopened, id, Done)
	if sent.Load() != 1 || last.Current.ID != task.Current.ID {
		t.Fatal("successful send replayed")
	}
}

func TestScheduleDeliveryOutcomes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		label string
		err   error
		want  Phase
	}{
		{"rejected", noDelivery(ErrSend), Failed},
		{"ambiguous", ErrSend, Uncertain},
	} {
		t.Run(tc.label, func(t *testing.T) {
			dir := t.TempDir()
			task := dueFixture(t, dir, mailJob(), "approved")
			task.Paused = true
			task.Current.Phase = Review
			task.Current.Result = "approved draft"
			if err := taskStore(dir).put(task); err != nil {
				t.Fatal(err)
			}
			rt, _ := testRuntime(t)
			rt.sendMail = func(context.Context, Delivery, string, string) error { return tc.err }
			s := testOpen(t, dir, rt)
			s.mu.Lock()
			s.grace = time.Millisecond
			s.mu.Unlock()
			issue(t, s, task, Resume)
			issue(t, s, task, Approve)
			last := await(t, s, task.ID, tc.want)
			if !last.Paused || last.Automatic || last.Current.Error != string(ErrSend) {
				t.Fatalf("failure did not revoke auto approval: phase=%s, error=%q", last.Current.Phase, last.Current.Error)
			}
		})
	}
}

func TestScheduleStopBeforeShutdownIsFinal(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rt := NewRuntime()
	wait := make(chan struct{})
	rt.SetSources([]Source{{ID: "writer", Generate: func(context.Context, string, string) (Answer, error) {
		<-wait
		return Answer{Text: "late result"}, nil
	}}})
	s := testOpen(t, dir, rt)
	id, err := s.Create(mailJob())
	if err != nil {
		t.Fatal(err)
	}
	issue(t, s, await(t, s, id, Writing), Stop)
	done := make(chan error, 1)
	go func() { done <- s.Shutdown(context.Background()) }()
	<-s.ctx.Done()
	close(wait)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	reopened := testOpen(t, dir, rt)
	if state := reopened.Snapshot(); len(state.Tasks) != 1 || state.Tasks[0].Current.Phase != Canceled {
		t.Fatal("shutdown lost an explicit stop")
	}
}

func TestScheduleFileApprovalAndUndoAcrossRestarts(t *testing.T) {
	t.Parallel()
	dir, files := t.TempDir(), t.TempDir()
	name := filepath.Join(files, "report.txt")
	createFile(t, name, "original")
	rt := NewRuntime()
	s := testOpen(t, dir, rt)
	s.mu.Lock()
	s.grace = time.Millisecond
	s.mu.Unlock()
	id, err := s.Create(Request{Paths: []string{files}, Delivery: Delivery{Channel: Organize}})
	if err != nil {
		t.Fatal(err)
	}
	task := await(t, s, id, Review)
	if len(task.Current.Changes) != 1 {
		t.Fatal("missing file preview")
	}
	dest := filepath.Join(files, task.Current.Changes[0].Destination)
	// The public snapshot cannot redirect a previously approved operation.
	task.Current.Changes[0].Destination = "wrong"
	task.Request.Paths[0] = dir
	next := time.Now().Add(time.Hour)
	if err = s.Control(Command{ID: id, RunID: task.Current.ID, Op: Repeat, Automatic: true,
		Plan: Schedule{Repeat: "daily", Hour: next.Hour(), Minute: next.Minute()}}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(name); err != nil {
		t.Fatal("creating a recurring plan moved the current preview")
	}
	issue(t, s, task, Approve)
	await(t, s, id, Done)
	if got, err := os.ReadFile(dest); err != nil || string(got) != "original" {
		t.Fatal("wrong move")
	}
	if err = s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	reopened := testOpen(t, dir, rt)
	createFile(t, name, "conflict")
	issue(t, reopened, await(t, reopened, id, Done), Undo)
	blocked := await(t, reopened, id, Done)
	if blocked.Current.Error == "" || !blocked.Paused || blocked.Automatic {
		t.Fatal("a reversible conflict lost the original completed move")
	}
	if got, err := os.ReadFile(name); err != nil || string(got) != "conflict" {
		t.Fatal("undo overwrote a conflicting file")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	issue(t, reopened, blocked, Undo)
	undone := await(t, reopened, id, Undone)
	if !undone.Paused || undone.Automatic || undone.Current.Error != "" {
		t.Fatal("undo left the recurring task armed")
	}
	if got, err := os.ReadFile(name); err != nil || string(got) != "original" {
		t.Fatal("undo after restart failed")
	}
}
