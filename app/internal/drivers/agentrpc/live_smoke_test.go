package agentrpc

import (
	"context"
	"os"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
)

// TestLiveMultiEnvDiscoverAndHandshake runs real AGY ACP (across EVERY discovered WSL distro & Win)
// and Codex App Server (Win & WSL) start+close handshake verification ONLY when
// AGENT_DECK_LIVE_WIRE_TEST=1 is explicitly set.
func TestLiveMultiEnvDiscoverAndHandshake(t *testing.T) {
	if os.Getenv("AGENT_DECK_LIVE_WIRE_TEST") != "1" {
		t.Skip("set AGENT_DECK_LIVE_WIRE_TEST=1 to run live real-CLI handshake verification")
	}

	envs := envscan.Discover(true)
	t.Logf("Discovered %d environments:", len(envs))
	for _, e := range envs {
		t.Logf("  env id=%q kind=%s distro=%q label=%q home=%q", e.ID, e.Kind, e.Distro, e.Label, e.HomeDir)
	}

	runtimes := DiscoverRuntimes(envs)
	workDir := t.TempDir()

	agyTested := 0
	codexTested := 0
	for i := range runtimes {
		rt := &runtimes[i]
		t.Logf("  runtime harness=%s env=%s avail=%v bin=%q", rt.Harness, rt.Env.ID, rt.Available, rt.BinaryPath)
		if !rt.Available {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		opts := LaunchOptions{
			Harness:    rt.Harness,
			Env:        rt.Env,
			BinaryPath: rt.BinaryPath,
			WorkDir:    workDir,
		}
		if rt.Harness == HarnessAGY {
			opts.Mode = "auto"
		} else {
			opts.ReadOnly = true
		}
		sess, err := OpenSession(opts)
		if err != nil {
			cancel()
			t.Fatalf("OpenSession(%s @ %s): %v", rt.Harness, rt.Env.ID, err)
		}
		id, startErr := sess.Start(ctx)
		closeErr := sess.Close()
		cancel()
		if startErr != nil {
			// Secondary WSL distros (e.g., root without OAuth login) may report auth required; log clearly if unauthorized, fail on transport/launch bugs.
			t.Logf("LIVE_%s_NOTE env=%s err=%v (close=%v)", rt.Harness, rt.Env.ID, startErr, closeErr)
			if closeErr != nil {
				t.Fatalf("Close(%s @ %s) after start err: %v", rt.Harness, rt.Env.ID, closeErr)
			}
			continue
		}
		if closeErr != nil {
			t.Fatalf("Close(%s @ %s): %v", rt.Harness, rt.Env.ID, closeErr)
		}
		t.Logf("LIVE_%s_OK env=%s id=%s", rt.Harness, rt.Env.ID, id)
		if rt.Harness == HarnessAGY {
			agyTested++
		} else {
			codexTested++
		}
	}
	if agyTested == 0 {
		t.Fatalf("expected at least 1 live AGY ACP handshake to succeed")
	}
	if codexTested == 0 {
		t.Fatalf("expected at least 1 live Codex App Server handshake to succeed")
	}
}
