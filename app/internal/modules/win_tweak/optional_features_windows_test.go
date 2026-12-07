//go:build windows

package wintweak

import (
	"context"
	"os"
	"testing"
)

func TestNativeOptionalFeatureQuery(t *testing.T) {
	if os.Getenv("AGENT_DECK_NATIVE_FEATURE_TEST") != "1" {
		t.Skip("native optional feature smoke test is opt-in")
	}
	const wsl = "Microsoft-Windows-Subsystem-Linux"
	const vmp = "VirtualMachinePlatform"
	states, err := queryOptionalFeatureStates(context.Background(), wsl, vmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{wsl, vmp} {
		enabled, err := optionalFeatureEnabled(states, name)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s install state=%d enabled=%v", name, states[name], enabled)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = queryOptionalFeatureStates(ctx, wsl, vmp); err != context.Canceled {
		t.Fatalf("canceled query: %v", err)
	}
}
