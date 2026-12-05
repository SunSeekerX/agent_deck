package shell

import (
	"errors"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"github.com/egoist/mygo"
)

func TestConfigSaveDelayedErrorNotification(t *testing.T) {
	for _, state := range []string{"current", "saved", "pending", "discarded"} {
		t.Run(state, func(t *testing.T) {
			updates := make(chan func(), 1)
			a := &App{
				win:          &mygo.Window{},
				saveCoord:    host.NewSaveCoordinator(),
				uiUpdateHook: func(fn func()) { updates <- fn },
				cfgSaveFn: func(_ string, cfg appcfg.Config) error {
					if cfg.ThemePreset == "failed" {
						return errors.New("disk full")
					}
					return nil
				},
			}
			a.initConfigSaveQueue()
			q := a.cfgSavePart.Queue()
			defer q.DiscardPending()
			if err := q.SaveSync(appcfg.Config{ThemePreset: "failed"}); err == nil {
				t.Fatal("expected save failure")
			}
			var apply func()
			select {
			case apply = <-updates:
			case <-time.After(3 * time.Second):
				t.Fatal("error notification was not dispatched")
			}
			switch state {
			case "saved":
				if err := q.SaveSync(appcfg.Config{}); err != nil {
					t.Fatal(err)
				}
			case "pending":
				q.Enqueue(appcfg.Config{}, time.Hour)
			case "discarded":
				q.DiscardPending()
			}
			apply()
			want := 0
			if state == "current" {
				want = 1
			}
			if got := len(a.pendingToasts); got != want {
				t.Fatalf("toasts=%d, want %d for %s error", got, want, state)
			}
		})
	}
}
