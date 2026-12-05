package ui

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	termkit "agent_deck/internal/drivers/terminal/kit"
)

func TestTerminalSaveDelayedErrorNotification(t *testing.T) {
	for _, queue := range []string{"workspaces", "archives"} {
		t.Run(queue, func(t *testing.T) {
			h := newStubHost(false)
			updates := make(chan func(), 1)
			h.updateUI = func(fn func()) { updates <- fn }
			m := &Module{host: h}
			var fail atomic.Bool
			fail.Store(true)
			save := func() error {
				if fail.Load() {
					return errors.New("disk full")
				}
				return nil
			}
			m.ws.WorkspacesSaveFn = func(string, []termkit.ProjectWorkspace) error { return save() }
			m.ws.ArchivesSaveFn = func(string, []termkit.ArchivedConversation) error { return save() }
			var saveOnce, retry func() error
			if queue == "workspaces" {
				q := m.newWorkspacesSaveQueue()
				defer q.DiscardPending()
				saveOnce = func() error { return q.SaveSync(workspacesSavePayload{}) }
				retry = q.RetryLatest
			} else {
				q := m.newArchivesSaveQueue()
				defer q.DiscardPending()
				saveOnce = func() error { return q.SaveSync(archivesSavePayload{}) }
				retry = q.RetryLatest
			}
			if err := saveOnce(); err == nil {
				t.Fatal("expected save failure")
			}
			var apply func()
			select {
			case apply = <-updates:
			case <-time.After(3 * time.Second):
				t.Fatal("error notification was not dispatched")
			}
			fail.Store(false)
			if err := retry(); err != nil {
				t.Fatal(err)
			}
			apply()
			if len(h.toasts) != 0 {
				t.Fatal("recovered terminal save displayed a delayed failure")
			}
		})
	}
}
