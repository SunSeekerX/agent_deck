package registry

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
)

type extensionProfileFixture struct {
	ag                      DiscoveredAgent
	root, data, dir, config string
}

func newExtensionProfileFixture(t *testing.T) extensionProfileFixture {
	t.Helper()
	home := t.TempDir()
	spec, _ := FindSpec("continue")
	f := extensionProfileFixture{
		root:   filepath.Join(home, ".vscode", "extensions"),
		data:   filepath.Join(home, "AppData", "Roaming", "Code"),
		config: filepath.Join(home, ".continue"),
		ag:     DiscoveredAgent{Spec: spec, Env: envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}, Installed: true},
	}
	f.dir = filepath.Join(f.root, "continue.continue-1.0.0")
	for _, path := range []string{f.dir, f.config} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(f.config, "config.yaml"), []byte("name: preserved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.writeManifest(t, f.defaultManifest(), true, false)
	f.writeProfiles(t, []any{map[string]any{"name": "Work & Research", "location": "work"}})
	f.writeManifest(t, f.namedManifest(), true, false)
	return f
}

func (f extensionProfileFixture) defaultManifest() string {
	return filepath.Join(f.root, "extensions.json")
}
func (f extensionProfileFixture) namedManifest() string {
	return filepath.Join(f.data, "User", "profiles", "work", "extensions.json")
}
func (f extensionProfileFixture) statePath() string {
	return filepath.Join(f.data, "User", "globalStorage", "storage.json")
}

func writeExtensionProfileJSON(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f extensionProfileFixture) writeProfiles(t *testing.T, profiles []any) {
	t.Helper()
	writeExtensionProfileJSON(t, f.statePath(), map[string]any{"userDataProfiles": profiles})
}

func (f extensionProfileFixture) writeManifest(t *testing.T, path string, installed, global bool) {
	t.Helper()
	entries := []any{}
	if installed {
		entries = append(entries, map[string]any{
			"identifier": map[string]string{"id": "Continue.continue"},
			"version":    "1.0.0", "relativeLocation": filepath.Base(f.dir),
			"metadata": map[string]bool{"isApplicationScoped": global},
		})
	}
	writeExtensionProfileJSON(t, path, entries)
}

func (f extensionProfileFixture) inspect() ([]AgentInstallLocation, error) {
	return inspectIDEExtensionLocations(f.ag, "vscode", "VS Code", f.root, f.data, "code.cmd", []string{"Continue.continue"})
}

func TestExtensionProfilesKeepOtherProfileAndLockSharedConfig(t *testing.T) {
	f := newExtensionProfileFixture(t)
	locations, err := f.inspect()
	if err != nil || len(locations) != 2 {
		t.Fatalf("expected two profile registrations: %v %+v", err, locations)
	}
	first, work := locations[0], locations[1]
	if first.Path != work.Path || first.ID == work.ID || first.Plan == nil || work.Plan == nil {
		t.Fatalf("profiles must have distinct identities over one physical directory: %+v", locations)
	}
	if slices.Contains(first.Plan.Args, "--profile") || !slices.Contains(work.Plan.Args, "Work & Research") ||
		!slices.Contains(work.Plan.Args, "--user-data-dir") || !slices.Contains(work.Plan.Args, f.data) || !slices.Contains(work.Plan.Args, f.root) {
		t.Fatalf("commands must bind the selected profile and IDE paths: %+v", locations)
	}
	if first.Plan.SameTarget(*work.Plan) {
		t.Fatal("different profiles were treated as the same target")
	}
	prev := inspectLocationsOverrideHook
	t.Cleanup(func() { inspectLocationsOverrideHook = prev })
	inspectLocationsOverrideHook = func(context.Context, DiscoveredAgent, contract.UninstallSpec) ([]AgentInstallLocation, error) {
		return f.inspect()
	}
	verified, err := VerifyAgentUninstallPlan(context.Background(), f.ag, *work.Plan, []DiscoveredAgent{f.ag})
	if err != nil || verified.ExtensionProfileID != "profile:work" {
		t.Fatalf("wrong profile selected during confirmation: %v %+v", err, verified)
	}

	// The official CLI removes only the selected profile's registration, keeping shared files.
	f.writeManifest(t, f.namedManifest(), false, false)
	if !extensionRemovedFromProfile(*work.Plan) || extensionRemovedFromProfile(*first.Plan) {
		t.Fatal("completion must be scoped to the selected profile")
	}
	remaining, err := f.inspect()
	if err != nil || len(remaining) != 1 || remaining[0].Plan.ExtensionProfileID != "default" {
		t.Fatalf("default profile was lost after named-profile uninstall: %v %+v", err, remaining)
	}
	cleanup := ExecuteAgentCleanupTargetsWithLocations(f.ag, []DiscoveredAgent{f.ag}, remaining, "", []string{f.config}, filepath.Join(f.data, "snaps"), 5, false)
	if len(cleanup.SkippedPaths) != 1 || len(cleanup.CleanedPaths) != 0 {
		t.Fatalf("remaining profile must lock shared config: %+v", cleanup)
	}
	if _, err := os.Stat(filepath.Join(f.config, "config.yaml")); err != nil {
		t.Fatal(err)
	}

	// Removing the final registration permits explicit cleanup even if physical files await GC.
	f.writeManifest(t, f.defaultManifest(), false, false)
	remaining, err = f.inspect()
	if err != nil || len(remaining) != 0 {
		t.Fatalf("removed profile registrations were resurrected: %v %+v", err, remaining)
	}
	targets := ScanAgentCleanupTargetsWithLocations(f.ag, []DiscoveredAgent{f.ag}, remaining, "")
	if len(targets) == 0 || targets[0].SharedWithSibling {
		t.Fatalf("final removal should release shared lock: %+v", targets)
	}
	if _, err := os.Stat(f.dir); err != nil {
		t.Fatal("verification must not require deleting the shared extension directory")
	}
}

func TestExtensionOnlyInNamedProfileRemainsDiscoverable(t *testing.T) {
	t.Parallel()
	f := newExtensionProfileFixture(t)
	f.writeManifest(t, f.defaultManifest(), false, false)
	locations, err := f.inspect()
	if err != nil || len(locations) != 1 || locations[0].ProfileName != "Work & Research" || locations[0].Plan == nil {
		t.Fatalf("named-only extension disappeared: %v %+v", err, locations)
	}
}

func TestSharedExtensionListsCannotRemoveOtherProfiles(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"inherit", "application", "builtin"} {
		t.Run(mode, func(t *testing.T) {
			f := newExtensionProfileFixture(t)
			profile := map[string]any{"name": "Work & Research", "location": "work"}
			if mode == "inherit" {
				profile["useDefaultFlags"] = map[string]bool{"extensions": true}
			}
			if mode == "builtin" {
				profile = map[string]any{"name": "Agents", "location": "builtin/agents"}
				_ = os.RemoveAll(filepath.Join(f.data, "User", "profiles", "work"))
			}
			if mode == "application" {
				f.writeManifest(t, f.defaultManifest(), true, true)
				f.writeManifest(t, f.namedManifest(), false, false)
			}
			f.writeProfiles(t, []any{profile})
			locations, err := f.inspect()
			if err != nil || len(locations) != 2 {
				t.Fatalf("shared profiles missing: %v %+v", err, locations)
			}
			for _, loc := range locations {
				if loc.Plan != nil || loc.UnavailableReason == "" {
					t.Fatalf("single-profile operation could alter a shared list: %+v", loc)
				}
			}
		})
	}
}

func TestExtensionProfileErrorsFailClosed(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"registry", "manifest", "null_manifest", "unknown_profile", "duplicate_name", "outside_profile"} {
		t.Run(mode, func(t *testing.T) {
			f := newExtensionProfileFixture(t)
			switch mode {
			case "registry":
				_ = os.WriteFile(f.statePath(), []byte("{"), 0o600)
			case "manifest":
				_ = os.WriteFile(f.namedManifest(), []byte("{"), 0o600)
			case "null_manifest":
				_ = os.WriteFile(f.namedManifest(), []byte("null"), 0o600)
			case "unknown_profile":
				f.writeProfiles(t, []any{})
			case "duplicate_name":
				f.writeProfiles(t, []any{map[string]any{"name": "Work & Research", "location": "work"}, map[string]any{"name": "Work & Research", "location": "second"}})
			case "outside_profile":
				f.writeProfiles(t, []any{map[string]any{"name": "Outside", "location": "../outside"}})
			}
			locations, err := f.inspect()
			if err == nil {
				t.Fatalf("%s must be reported as unknown inventory", mode)
			}
			for _, loc := range locations {
				if loc.Plan != nil {
					t.Fatalf("uncertain profile inventory produced an automatic plan: %+v", loc)
				}
			}
		})
	}
}

func TestExtensionProfileConfirmationIncludesManifestAndName(t *testing.T) {
	f := newExtensionProfileFixture(t)
	locations, err := f.inspect()
	if err != nil {
		t.Fatal(err)
	}
	plan := *locations[1].Plan
	prev := inspectLocationsOverrideHook
	t.Cleanup(func() { inspectLocationsOverrideHook = prev })
	inspectLocationsOverrideHook = func(context.Context, DiscoveredAgent, contract.UninstallSpec) ([]AgentInstallLocation, error) {
		return f.inspect()
	}
	f.writeProfiles(t, []any{map[string]any{"name": "Renamed", "location": "work"}})
	if _, err := VerifyAgentUninstallPlan(context.Background(), f.ag, plan, []DiscoveredAgent{f.ag}); err == nil {
		t.Fatal("renamed profile must require renewed confirmation")
	}
	for _, field := range []string{"manifest", "profile", "extension", "data"} {
		changed := plan
		switch field {
		case "manifest":
			changed.ExtensionManifest += ".changed"
		case "profile":
			changed.ExtensionProfileID += "changed"
		case "extension":
			changed.ExtensionID += "changed"
		case "data":
			changed.ExtensionUserData += "changed"
		}
		if plan.EqualForConfirmation(changed) {
			t.Fatalf("confirmation ignored changed %s", field)
		}
	}
}

func TestExtensionProfileLegacyURIStorage(t *testing.T) {
	t.Parallel()
	f := newExtensionProfileFixture(t)
	location := filepath.ToSlash(filepath.Dir(f.namedManifest()))
	if hostIsWindows() {
		location = "/" + location
	}
	f.writeProfiles(t, []any{map[string]any{"name": "Legacy URI", "location": map[string]any{"scheme": "file", "path": location, "$mid": 1}}})
	locations, err := f.inspect()
	if err != nil || len(locations) != 2 || !strings.Contains(locations[1].SourceLabel, "Legacy URI") {
		t.Fatalf("legacy file URI profile was not resolved: %v %+v", err, locations)
	}
}
