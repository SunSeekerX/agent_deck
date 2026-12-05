package uistore

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestSerialSaveQueueLatestErrorValidity(t *testing.T) {
	q := NewSerialSaveQueue(func(value string) error {
		if value == "bad" {
			return errors.New("write failed")
		}
		return nil
	}, nil)
	defer q.DiscardPending()
	if q.IsLatestError(0) || q.IsLatestError(1) {
		t.Fatal("empty queue must not report a current error")
	}
	seq := q.Enqueue("bad", 0)
	if err := q.Flush(); err == nil || !q.IsLatestError(seq) {
		t.Fatalf("failed save should remain current: %v", err)
	}
	next := q.Enqueue("good", time.Hour)
	if q.IsLatestError(seq) || q.IsLatestError(next) {
		t.Fatal("new pending snapshot must invalidate the previous error")
	}
	if err := q.Flush(); err != nil || q.IsLatestError(next) {
		t.Fatalf("successful save must not report an error: %v", err)
	}
	seq = q.Enqueue("bad", 0)
	if err := q.Flush(); err == nil || !q.IsLatestError(seq) {
		t.Fatalf("latest failed save should be current: %v", err)
	}
	if err := q.RetryLatest(); err == nil || q.IsLatestError(seq) || !q.IsLatestError(seq+1) {
		t.Fatalf("retry must invalidate the old error sequence: %v", err)
	}
	seq++
	q.DiscardPending()
	if q.IsLatestError(seq) {
		t.Fatal("discarded queue must invalidate outstanding error notifications")
	}
}

func TestSerialSaveQueueErrorNotificationsCoalesce(t *testing.T) {
	for _, state := range []string{"failed", "saved", "pending", "discarded"} {
		t.Run(state, func(t *testing.T) {
			const failures = 65
			writeErrors := make([]error, failures)
			for i := range writeErrors {
				writeErrors[i] = fmt.Errorf("write %d failed", i)
			}
			type notification struct {
				seq    uint64
				latest bool
			}
			notifications := make(chan notification, failures)
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			q := NewSerialSaveQueue(func(value int) error {
				if value < failures {
					return writeErrors[value]
				}
				return nil
			}, func(seq uint64, latest bool, _ error) {
				if seq == 1 {
					close(entered)
					<-release
				}
				notifications <- notification{seq: seq, latest: latest}
			})
			waitIdle := func() {
				t.Helper()
				deadline := time.Now().Add(3 * time.Second)
				for {
					q.mu.Lock()
					alive := q.errWorkerAlive
					q.mu.Unlock()
					if !alive {
						return
					}
					if time.Now().After(deadline) {
						t.Fatal("error notification worker did not stop")
					}
					time.Sleep(time.Millisecond)
				}
			}
			defer func() {
				releaseOnce.Do(func() { close(release) })
				q.DiscardPending()
				waitIdle()
			}()
			if err := q.SaveSync(0); err != writeErrors[0] {
				t.Fatalf("explicit save lost its result: %v", err)
			}
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("initial notification did not start")
			}
			for i := 1; i < failures; i++ {
				if i%8 == 0 {
					if err := <-q.Submit(i); err != writeErrors[i] {
						t.Fatalf("explicit save %d lost its result: %v", i, err)
					}
				} else {
					q.Enqueue(i, 0)
				}
				if err := q.Flush(); err != writeErrors[i] {
					t.Fatalf("latest error %d lost: %v", i, err)
				}
			}
			switch state {
			case "saved":
				if err := q.SaveSync(failures); err != nil {
					t.Fatal(err)
				}
			case "pending":
				q.Enqueue(failures, time.Hour)
			case "discarded":
				q.DiscardPending()
			}
			q.mu.Lock()
			pending := q.pendingError
			q.mu.Unlock()
			if state == "failed" {
				if pending.seq != failures || pending.err != writeErrors[failures-1] {
					t.Fatalf("pending notification did not retain the latest failure: %+v", pending)
				}
			} else if pending.err != nil {
				t.Fatal("obsolete pending error reference was not released")
			}
			releaseOnce.Do(func() { close(release) })
			waitIdle()
			want := 1
			if state == "failed" {
				want = 2
			}
			if len(notifications) != want {
				t.Fatalf("notifications=%d, want %d", len(notifications), want)
			}
			<-notifications // The first notification had already started before it was superseded.
			if state == "failed" {
				last := <-notifications
				if last.seq != failures || !last.latest {
					t.Fatalf("unexpected latest notification: %+v", last)
				}
			}
		})
	}
}
