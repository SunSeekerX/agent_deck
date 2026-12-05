package applog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArchiveOwnershipRejectsInvalidLargeRecord(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app_20200101_120000_000.jsonl")
	if err := os.WriteFile(p, []byte(strings.Repeat("unrelated-user-data", 2000)), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	os.Chtimes(p, old, old)
	if IsOwnedLogFile(p, false) {
		t.Error("large invalid file incorrectly classified as owned")
	}
	w, err := NewRotatingWriter(RotatorConfig{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := os.Stat(p); os.IsNotExist(err) {
		t.Error("unrelated file deleted by initialization")
	}
}

type partialLogSink struct {
	data    []byte
	fail    bool
	partial int
}

func (s *partialLogSink) Write(p []byte) (int, error) {
	if s.fail {
		s.fail = false
		n := min(s.partial, len(p))
		s.data = append(s.data, p[:n]...)
		return n, os.ErrPermission
	}
	s.data = append(s.data, p...)
	return len(p), nil
}
func (s *partialLogSink) Close() error               { return nil }
func (s *partialLogSink) Sync() error                { return nil }
func (s *partialLogSink) Stat() (os.FileInfo, error) { return nil, nil }
func TestAcceptedRecordsSurvivePartialFlush(t *testing.T) {
	for _, n := range []int{0, 16} {
		t.Run(string(rune('A'+n)), func(t *testing.T) {
			w, err := NewRotatingWriter(RotatorConfig{Dir: t.TempDir(), FlushInterval: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			s := &partialLogSink{fail: true, partial: n}
			w.mu.Lock()
			w.file.Close()
			w.file = s
			w.pending = nil
			w.mu.Unlock()
			a := []byte("{\"msg\":\"accepted-before-failure\"}\n")
			b := []byte("{\"msg\":\"after-recovery\"}\n")
			if err := w.WriteRecord(a, false); err != nil {
				t.Fatal(err)
			}
			if err := w.Sync(); err == nil {
				t.Fatal("expected injected failure")
			}
			if err := w.WriteRecord(b, true); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(s.data), "accepted-before-failure") {
				t.Errorf("already accepted buffered record lost after recovery: %q", s.data)
			}
			for _, line := range strings.Split(strings.TrimSpace(string(s.data)), "\n") {
				var v any
				if json.Unmarshal([]byte(line), &v) != nil {
					t.Errorf("partial flush damaged subsequent JSONL record: %q", line)
				}
			}
		})
	}
}

func TestPendingLogLimitRetainsAcceptedData(t *testing.T) {
	w, err := NewRotatingWriter(RotatorConfig{Dir: t.TempDir(), FlushInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	sink := &flakyLogSink{failNext: 100}
	w.mu.Lock()
	w.file.Close()
	w.file = sink
	w.openFileFn = func(string) (logSink, error) { return sink, nil }
	w.mu.Unlock()
	accepted := []byte(strings.Repeat("a", maxPendingLogBytes-1) + "\n")
	if err := w.WriteRecord(accepted, false); err == nil {
		t.Fatal("expected injected flush failure")
	}
	if err := w.WriteRecord([]byte("rejected-new-record\n"), true); err == nil {
		t.Fatal("full pending buffer accepted another record")
	}
	w.mu.Lock()
	pending := len(w.pending)
	w.mu.Unlock()
	if pending != len(accepted) {
		t.Fatalf("accepted bytes lost or queue grew: %d", pending)
	}
	sink.mu.Lock()
	sink.failNext = 0
	sink.mu.Unlock()
	if err := w.Sync(); err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	got := sink.buf.String()
	sink.mu.Unlock()
	if got != string(accepted) {
		t.Fatal("accepted bytes changed while recovering a full queue")
	}
}
