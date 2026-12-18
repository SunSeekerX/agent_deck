package assistant

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func dueFixture(t *testing.T, dir string, q Request, grant string) Task {
	t.Helper()
	past := time.Now().AddDate(0, 0, -3)
	job := Task{ID: uuid.NewString(), Request: q, Created: past, Next: past, Schedule: Schedule{Repeat: "daily", Hour: 10}, Automatic: grant != "", AuthorizedForm: grant}
	job.begin(uuid.NewString(), time.Time{}, past)
	job.Current.Phase = Done
	if e := taskStore(dir).put(job); e != nil {
		t.Fatal(e)
	}
	return job
}
func TestWaitingForOriginalProvider(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	job := dueFixture(t, dir, Request{Instruction: "x", Engine: "selected"}, "")
	rt, n := testRuntime(t)
	s := testOpen(t, dir, rt)
	s.dispatch(time.Now())
	if s.Snapshot().Tasks[0].Current.ID != job.Current.ID || n.Load() != 0 {
		t.Fatal("incorrect fallback or lost occurrence")
	}
	rt.SetSources([]Source{{ID: "selected", Generate: func(context.Context, string, string) (Answer, error) {
		return Answer{Text: "delayed"}, nil
	}}})
	limit := time.After(4 * time.Second)
	for {
		a := s.Snapshot().Tasks[0]
		if a.Current.Phase == Done && a.Current.ID != job.Current.ID {
			if a.Current.Result != "delayed" {
				t.Fatal(a.Current)
			}
			break
		}
		select {
		case <-limit:
			t.Fatal("late discovery did not wake scheduler")
		case <-s.Changes():
		}
	}
}
func TestScheduledFormChangeRevokesAutoApproval(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	q := Request{Instruction: "x", Engine: "writer", Web: Web{URL: "https://docs.example.org/form", Fields: "msg={{result}}"}, Delivery: Delivery{Channel: Submit}}
	job := dueFixture(t, dir, q, "old")
	rt, _ := testRuntime(t)
	var sent atomic.Int32
	rt.browser = func(_ context.Context, _ Web, _ string, submit bool, _ ...string) (page, error) {
		if submit {
			sent.Add(1)
		}
		return page{Text: "new", Action: "https://docs.example.org/other", FormHash: "new"}, nil
	}
	s := testOpen(t, dir, rt)
	got := await(t, s, job.ID, Review)
	if sent.Load() != 0 || got.Automatic || !got.Paused || got.AuthorizedForm != "" {
		t.Fatalf("claim drift %+v", got)
	}
}
func TestTaskAutoSendAndManualRerun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	q := Request{Instruction: "test", Engine: "writer", Delivery: Delivery{Channel: SMTP, Account: "test@example.org", Address: "team@example.org", Server: "smtp.example.org:465", Password: "test"}}
	job := dueFixture(t, dir, q, "approved")
	rt, _ := testRuntime(t)
	var sent atomic.Int32
	rt.sendMail = func(_ context.Context, d Delivery, id, text string) error {
		if d.Address != "team@example.org" || id == "" || text != "draft" {
			return ErrSend
		}
		sent.Add(1)
		return nil
	}
	s := testOpen(t, dir, rt)
	// Observe the real twenty-second undo period on an automated run.
	got := await(t, s, job.ID, Grace)
	if sent.Load() != 0 || got.Current.Scheduled.IsZero() {
		t.Fatal("no undo period")
	}
	limit := time.After(SendDelay + 7*time.Second)
	for {
		got = s.Snapshot().Tasks[0]
		if got.Current.Phase == Done {
			break
		}
		select {
		case <-s.Changes():
		case <-limit:
			t.Fatal("no receipt")
		}
	}
	if sent.Load() != 1 || got.Current.Finished.Sub(got.Current.Started) < SendDelay {
		t.Fatal("incorrect automatic delivery")
	}
	issue(t, s, got, StartNow)
	await(t, s, job.ID, Review)
	if sent.Load() != 1 {
		t.Fatal("manual run bypassed approval")
	}
}
