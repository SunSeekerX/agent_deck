package host

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

type annotationSaveTestHost struct {
	annotationTestHost
	toasts []ToastSpec
}

func (h *annotationSaveTestHost) Toast(spec ToastSpec) { h.toasts = append(h.toasts, spec) }

func TestAnnotationsSaveDelayedErrorNotification(t *testing.T) {
	h := &annotationSaveTestHost{annotationTestHost: annotationTestHost{
		dir: t.TempDir(), updates: make(chan func(), 1), saves: NewSaveCoordinator(),
	}}
	configDir := filepath.Join(h.dir, "config")
	if err := os.WriteFile(configDir, []byte("block directory creation"), 0600); err != nil {
		t.Fatal(err)
	}
	s := NewSessionAnnotationStore(h)
	q := s.savePart.Queue()
	defer q.DiscardPending()
	snapshot := map[string]SessionAnnotation{"session": {Pinned: true}}
	if err := q.SaveSync(snapshot); err == nil {
		t.Fatal("expected blocked directory to fail the save")
	}
	var apply func()
	select {
	case apply = <-h.updates:
	case <-time.After(3 * time.Second):
		t.Fatal("error notification was not dispatched")
	}
	if err := os.Remove(configDir); err != nil {
		t.Fatal(err)
	}
	if err := q.RetryLatest(); err != nil {
		t.Fatal(err)
	}
	apply()
	if len(h.toasts) != 0 {
		t.Fatal("recovered annotation save displayed a delayed failure")
	}
}
