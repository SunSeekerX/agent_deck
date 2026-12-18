//go:build windows

package registry

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent_deck/internal/drivers/agents/contract"
)

func TestExtensionProfileBackgroundUninstallProtectsRemainingProfile(t *testing.T) {
	f := newExtensionProfileFixture(t)
	cli := filepath.Join(f.data, "isolated_code.cmd")
	writeCLI := func(manifest string) {
		t.Helper()
		body := "@echo off\r\n>\"" + manifest + "\" echo []\r\nexit /b 0\r\n"
		if err := os.WriteFile(cli, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inspect := func() ([]AgentInstallLocation, error) {
		return inspectIDEExtensionLocations(f.ag, "vscode", "VS Code", f.root, f.data, cli, []string{"Continue.continue"})
	}
	prev := inspectLocationsOverrideHook
	t.Cleanup(func() { inspectLocationsOverrideHook = prev })
	inspectLocationsOverrideHook = func(context.Context, DiscoveredAgent, contract.UninstallSpec) ([]AgentInstallLocation, error) {
		return inspect()
	}
	locations, err := inspect()
	if err != nil || len(locations) != 2 {
		t.Fatalf("inspect fixture: %v %+v", err, locations)
	}
	writeCLI(f.namedManifest())
	opts := UninstallExecOptions{
		Timeout: 20 * time.Second, AllAgents: []DiscoveredAgent{f.ag},
		CleanupPaths: []string{f.config}, SnapDir: filepath.Join(f.data, "snapshots"), DisableRecycleBin: true,
	}
	result := ExecuteAgentUninstall(context.Background(), f.ag, *locations[1].Plan, opts)
	if !result.Success || !result.VerifiedRemoved || len(result.CleanedPaths) != 0 || len(result.SkippedPaths) != 1 {
		t.Fatalf("named-profile removal must preserve data used by the default profile: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(f.config, "config.yaml")); err != nil {
		t.Fatal(err)
	}
	if extensionRemovedFromProfile(*locations[0].Plan) {
		t.Fatal("default profile was removed as a side effect")
	}
	remaining, err := inspect()
	if err != nil || len(remaining) != 1 {
		t.Fatalf("remaining profile missing: %v %+v", err, remaining)
	}
	writeCLI(f.defaultManifest())
	result = ExecuteAgentUninstall(context.Background(), f.ag, *remaining[0].Plan, opts)
	if !result.Success || len(result.CleanedPaths) != 1 || len(result.BackupPaths) == 0 {
		t.Fatalf("explicit cleanup after final profile removal failed: %+v", result)
	}
	if _, err := os.Stat(result.BackupPaths[0]); err != nil {
		t.Fatal("configuration snapshot was not preserved")
	}
	if _, err := os.Stat(f.dir); err != nil {
		t.Fatal("test uninstaller must keep the shared physical extension directory")
	}
}
