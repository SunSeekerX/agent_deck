package assistant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testRuntime(t *testing.T) (*Runtime, *atomic.Int32) {
	t.Helper()
	n := &atomic.Int32{}
	rt := NewRuntime()
	rt.SetSources([]Source{{ID: "writer", Generate: func(_ context.Context, system, user string) (Answer, error) {
		n.Add(1)
		response := "draft"
		if strings.Contains(system, "Verify every") {
			response = "checked"
		}
		return Answer{Text: response, Tokens: 3}, nil
	}}})
	return rt, n
}
func testOpen(t *testing.T, dir string, rt *Runtime) *Service {
	t.Helper()
	s, err := Open(dir, rt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	})
	return s
}
func await(t *testing.T, s *Service, id string, p Phase) Task {
	t.Helper()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	var last Task
	for {
		for _, j := range s.Snapshot().Tasks {
			if j.ID == id {
				last = j
				if j.Current.Phase == p {
					return j
				}
			}
		}
		select {
		case <-s.Changes():
		case <-timer.C:
			t.Fatalf("expected %s got %s err=%q log=%+v", p, last.Current.Phase, last.Current.Error, last.Current.Log)
		}
	}
}
func issue(t *testing.T, s *Service, q Task, op Operation) {
	t.Helper()
	e := s.Control(Command{ID: q.ID, RunID: q.Current.ID, Op: op})
	if e != nil {
		t.Fatalf("command %s: %v", op, e)
	}
}
func TestScheduleCalendar(t *testing.T) {
	loc := time.FixedZone("local", 8*3600)
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		freq       string
		day        int
		next, last string
	}{
		{"daily", 0, "2026-03-01 09:00", "2026-02-28 09:00"},
		{"weekly", 5, "2026-03-06 09:00", "2026-02-27 09:00"},
		{"monthly", 31, "2026-03-31 09:00", "2026-02-28 09:00"},
		{"weekdays", 0, "2026-03-02 09:00", "2026-02-27 09:00"},
	} {
		s := Schedule{c.freq, 9, 0, c.day}
		now := at("2026-02-28 09:00")
		if !s.Next(now).Equal(at(c.next)) || !s.latest(now).Equal(at(c.last)) {
			t.Errorf("schedule=%s next=%s latest=%s", c.freq, s.Next(now), s.latest(now))
		}
	}
}
func TestTaskProgressReviewAndSealedHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := []string{filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")}
	for _, p := range files {
		if err := os.WriteFile(p, []byte("our private content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rt, n := testRuntime(t)
	s := testOpen(t, dir, rt)
	id, e := s.Create(Request{Instruction: "versioned secret task", Engine: "writer", Reviewer: "writer", Paths: files})
	if e != nil {
		t.Fatal(e)
	}
	task := await(t, s, id, Done)
	if task.Current.Result != "checked" || task.Current.Calls != 4 || n.Load() != 4 || task.Current.Tokens != 12 || len(task.Current.Evidence) != 2 {
		t.Fatalf("invalid review %+v", task.Current)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "assistant", id+".task"))
	if err != nil || strings.Contains(string(raw), "versioned secret") {
		t.Fatal("plaintext or missing record")
	}
	issue(t, s, task, StartNow)
	var next Task
	limit := time.After(10 * time.Second)
	for {
		next = s.Snapshot().Tasks[0]
		if next.Current.Phase == Done && next.Current.ID != task.Current.ID {
			break
		}
		select {
		case <-s.Changes():
		case <-limit:
			t.Fatal("run did not finish")
		}
	}
	if len(next.History) != 1 || next.History[0].ID != task.Current.ID {
		t.Fatal("missing history")
	}
	if s.Control(Command{ID: id, RunID: task.Current.ID, Op: Forget}) == nil {
		t.Fatal("stale action accepted")
	}
	issue(t, s, next, Forget)
	if len(s.Snapshot().Tasks) != 0 {
		t.Fatal("delete")
	}
	if _, err := os.Stat(filepath.Join(dir, "assistant", id+".task.bak")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("backup still contains deleted history")
	}
}
func TestMissedScheduleAndRecovery(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	disk := taskStore(dir)
	now := time.Now()
	past := now.Add(-7 * 24 * time.Hour)
	plan := Schedule{"daily", now.Hour(), now.Minute(), 0}
	newTask := func(p Phase) Task {
		tsk := Task{ID: uuid.NewString(), Request: Request{Instruction: "test", Engine: "writer"}, Created: past, Schedule: plan, Next: past}
		tsk.begin(uuid.NewString(), time.Time{}, past)
		tsk.Current.Phase = p
		if e := disk.put(tsk); e != nil {
			t.Fatal(e)
		}
		return tsk
	}
	interrupted := newTask(Applying)
	due := newTask(Done)
	pending := newTask(Review)
	rt, n := testRuntime(t)
	s := testOpen(t, dir, rt)
	a := await(t, s, interrupted.ID, Uncertain)
	if !a.Paused || a.Automatic {
		t.Fatal("ambiguous job rearmed")
	}
	await(t, s, pending.ID, Review)
	var run Task
	limit := time.After(8 * time.Second)
	for {
		run = await(t, s, due.ID, Done)
		if run.Current.ID != due.Current.ID {
			break
		}
		select {
		case <-s.Changes():
		case <-limit:
			t.Fatal("no catchup")
		}
	}
	if !run.Current.Scheduled.Equal(plan.latest(time.Now())) || !run.Next.After(now) || n.Load() != 1 {
		t.Fatalf("unexpected catchup: calls=%d %+v", n.Load(), run)
	}
	issue(t, s, run, Pause)
	if !await(t, s, run.ID, Done).Paused {
		t.Fatal("pause failed")
	}
	issue(t, s, run, Resume)
	issue(t, s, run, Unset)
	if await(t, s, run.ID, Done).Schedule.Valid() {
		t.Fatal("remove plan")
	}
}
func TestSendRequiresApprovalAndGrace(t *testing.T) {
	t.Parallel()
	rt, _ := testRuntime(t)
	var sends atomic.Int32
	rt.sendMail = func(context.Context, Delivery, string, string) error { sends.Add(1); return nil }
	s := testOpen(t, t.TempDir(), rt)
	q := Request{Instruction: "send", Engine: "writer", Delivery: Delivery{Channel: SMTP, Account: "user@example.org", Server: "mail.example.org:465", Password: "test-password", Address: "other@example.org"}}
	id, e := s.Create(q)
	if e != nil {
		t.Fatal(e)
	}
	task := await(t, s, id, Review)
	if sends.Load() != 0 {
		t.Fatal("sent before approval")
	}
	issue(t, s, task, Approve)
	await(t, s, id, Grace)
	issue(t, s, task, Stop)
	await(t, s, id, Canceled)
	if sends.Load() != 0 {
		t.Fatal("sent after cancellation")
	}
	s.mu.Lock()
	s.grace = time.Millisecond
	s.mu.Unlock()
	id, e = s.Create(q)
	if e != nil {
		t.Fatal(e)
	}
	task = await(t, s, id, Review)
	issue(t, s, task, Approve)
	await(t, s, id, Done)
	if sends.Load() != 1 {
		t.Fatal("expected once")
	}
	if s.Control(Command{ID: id, RunID: task.Current.ID, Op: Approve}) == nil {
		t.Fatal("duplicate approval")
	}
}

func TestUnknownReceiptAndCorruptRecords(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assistant"), 0700); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "assistant", "broken.task")
	if err := os.WriteFile(bad, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	rt, _ := testRuntime(t)
	rt.sendMail = func(context.Context, Delivery, string, string) error { return ErrSend }
	s := testOpen(t, dir, rt)
	s.mu.Lock()
	s.grace = time.Millisecond
	s.mu.Unlock()
	id, e := s.Create(Request{Instruction: "send", Engine: "writer", Delivery: Delivery{Channel: SMTP, Account: "a@example.org", Server: "smtp.example.org:587", Password: "p", Address: "b@example.org"}})
	if e != nil {
		t.Fatal(e)
	}
	task := await(t, s, id, Review)
	issue(t, s, task, Approve)
	job := await(t, s, id, Uncertain)
	if job.Automatic || s.Snapshot().Damaged != 1 {
		t.Fatal("unsafe retry")
	}
	if e = s.Control(Command{ID: id, RunID: job.Current.ID, Op: StartNow}); e == nil {
		t.Fatal("unsafe rerun")
	}
	b, _ := os.ReadFile(bad)
	if string(b) != "broken" {
		t.Fatal("corrupt record overwritten")
	}
}
func TestStopAndShutdownCancelWorkers(t *testing.T) {
	t.Parallel()
	rt, _ := testRuntime(t)
	entered := make(chan bool, 1)
	rt.SetSources([]Source{{ID: "writer", Generate: func(ctx context.Context, _, _ string) (Answer, error) {
		entered <- true
		<-ctx.Done()
		return Answer{}, ctx.Err()
	}}})
	dir := t.TempDir()
	s := testOpen(t, dir, rt)
	id, err := s.Create(Request{Engine: "writer", Instruction: "test"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no worker")
	}
	issue(t, s, await(t, s, id, Writing), Stop)
	task := await(t, s, id, Canceled)
	issue(t, s, task, StartNow)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no second worker")
	}
	if err = s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	reopened := testOpen(t, dir, rt)
	await(t, reopened, id, Interrupted)
}
