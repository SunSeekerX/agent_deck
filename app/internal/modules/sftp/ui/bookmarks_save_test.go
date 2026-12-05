package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

type bookmarkSaveTestHost struct {
	*stubSFTPHost
	updates chan func()
}

func (h *bookmarkSaveTestHost) UpdateUI(fn func()) { h.updates <- fn }

func TestBookmarkSaveDelayedErrorNotification(t *testing.T) {
	h := &bookmarkSaveTestHost{stubSFTPHost: newStubSFTPHost(t.TempDir(), false), updates: make(chan func(), 1)}
	configDir := filepath.Join(h.dataDir, "config")
	if err := os.WriteFile(configDir, []byte("block directory creation"), 0600); err != nil {
		t.Fatal(err)
	}
	m := &Module{host: h}
	m.registerBookmarkSaveParticipant()
	q := m.bmSavePart.Queue()
	defer q.DiscardPending()
	if err := q.SaveSync([]sftpDualBookmark{{ID: "bookmark"}}); err == nil {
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
		t.Fatal("recovered bookmark save displayed a delayed failure")
	}
}
