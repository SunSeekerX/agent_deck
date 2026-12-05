package host

import (
	"agent_deck/internal/kit/uistore"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type annotationTestHost struct {
	HostContext
	dir     string
	updates chan func()
	saves   *SaveCoordinator
	bus     *uistore.EventBus
}

func (h *annotationTestHost) DataDir() string              { return h.dir }
func (h *annotationTestHost) IsDemo() bool                 { return false }
func (h *annotationTestHost) SaveQueues() *SaveCoordinator { return h.saves }
func (h *annotationTestHost) UpdateUI(fn func())           { h.updates <- fn }
func (h *annotationTestHost) Events() *uistore.EventBus    { return h.bus }
func (h *annotationTestHost) Toast(ToastSpec)              {}
func TestAnnotationsLateLoadPreservesDeletion(t *testing.T) {
	h := &annotationTestHost{dir: t.TempDir(), updates: make(chan func(), 4), saves: NewSaveCoordinator(), bus: uistore.NewEventBus()}
	p := filepath.Join(h.dir, "config", "session_annotations.json")
	os.MkdirAll(filepath.Dir(p), 0700)
	if err := os.WriteFile(p, []byte(`{"old":{"pinned":true,"updatedAt":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := NewSessionAnnotationStore(h)
	s.EnsureLoaded()
	var apply func()
	select {
	case apply = <-h.updates:
	case <-time.After(time.Second * 5):
		t.Fatal("load callback timeout")
	}
	if pinned := s.TogglePin("old"); pinned {
		t.Fatal("expected old pin removed")
	}
	apply()
	s.TogglePin("new")
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if s.IsPinned("old") {
		raw, _ := os.ReadFile(p)
		t.Fatalf("delayed initial load resurrected removed pin and persisted it: %s", raw)
	}
}
