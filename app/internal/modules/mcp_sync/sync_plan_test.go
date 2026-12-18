package syncmgr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
)

func TestPlanSyncAllMCPReadOnlyClassificationAndRealRemovalsOnly(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	env := envscan.Environment{
		ID:      "win",
		Kind:    envscan.KindWindows,
		Label:   "Windows Test",
		HomeDir: home,
	}

	// Pre-populate:
	// - claude: already has "docs" with old URL (should be classified as Update)
	// - kiro: has "docs" and "keep_other" while kiro is UNCHECKED (should report Remove ONLY for "docs")
	// - codex: already has "local_fs" identical (should be unchanged — NOT Add/Update) + unchecked "docs" (should report Remove)
	// - hermes: has "docs" in YAML while unchecked (should report Remove)
	// - cursor: does NOT exist and is CHECKED for "docs" (should be Add)
	// - gemini: does NOT exist and is UNCHECKED for "docs" (must NOT report Remove!)
	claudePath := env.JoinHome(".claude.json")
	kiroPath := env.JoinHome(".kiro", "settings", "mcp.json")
	codexPath := env.JoinHome(".codex", "config.toml")
	hermesPath := env.JoinHome(".hermes", "config.yaml")

	mustWriteFile(t, claudePath, `{"mcpServers":{"docs":{"type":"http","url":"https://old.example.test/mcp"}}}`)
	mustWriteFile(t, kiroPath, `{"mcpServers":{"docs":{"url":"https://old.example.test/mcp","disabled":false},"keep_other":{"command":"npx"}}}`)
	mustWriteFile(t, codexPath, "[mcp_servers.docs]\nurl = \"https://old.example.test/mcp\"\n\n[mcp_servers.local_fs]\ncommand = \"npx\"\nargs = [\"-y\", \"fs\"]\n")
	mustWriteFile(t, hermesPath, "mcp_servers:\n  docs:\n    url: https://old.example.test/mcp\n")

	// Seed codex identical entry via actual SyncMCPServerToAgent so formatting matches canonical output
	snapDir := filepath.Join(t.TempDir(), "snaps")
	localFS := appcfg.MCPServerConfig{
		ID:        "local_fs",
		Name:      "local_fs",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "fs"},
		EnabledAgents: map[string]bool{
			"codex": true,
		},
	}
	if rep := SyncMCPServerToAgent(localFS, "codex", env, true, snapDir, 5); !rep.Success {
		t.Fatalf("seed codex local_fs failed: %+v", rep)
	}

	servers := []appcfg.MCPServerConfig{
		{
			ID:        "docs",
			Name:      "Docs MCP",
			Transport: "http",
			URL:       "https://new.example.test/mcp",
			EnabledAgents: map[string]bool{
				"claude": true,
				"cursor": true,
				"kiro":   false,
				"codex":  false,
				"hermes": false,
				"gemini": false,
			},
		},
		localFS,
	}

	// Capture file contents before planning to prove PlanSyncAllMCP never modifies disk
	beforeClaude, _ := os.ReadFile(claudePath)
	beforeKiro, _ := os.ReadFile(kiroPath)
	beforeCodex, _ := os.ReadFile(codexPath)
	beforeHermes, _ := os.ReadFile(hermesPath)

	agents := []string{"claude", "cursor", "kiro", "codex", "hermes", "gemini"}
	plan := PlanSyncAllMCP(servers, env, agents)

	// Verify read-only guarantee (no new cursor file, no changes to existing files)
	if _, err := os.Stat(env.JoinHome(".cursor", "mcp.json")); !os.IsNotExist(err) {
		t.Fatalf("PlanSyncAllMCP must not create cursor config on disk")
	}
	if after, _ := os.ReadFile(claudePath); string(after) != string(beforeClaude) {
		t.Fatalf("PlanSyncAllMCP modified claude config")
	}
	if after, _ := os.ReadFile(kiroPath); string(after) != string(beforeKiro) {
		t.Fatalf("PlanSyncAllMCP modified kiro config")
	}
	if after, _ := os.ReadFile(codexPath); string(after) != string(beforeCodex) {
		t.Fatalf("PlanSyncAllMCP modified codex config")
	}
	if after, _ := os.ReadFile(hermesPath); string(after) != string(beforeHermes) {
		t.Fatalf("PlanSyncAllMCP modified hermes config")
	}

	// Verify locked deep clone of servers
	servers[0].URL = "https://mutated-after-plan.example.test/mcp"
	if plan.Servers[0].URL != "https://new.example.test/mcp" {
		t.Fatalf("expected plan.Servers to hold a locked deep copy, got %q", plan.Servers[0].URL)
	}

	// Expected:
	// - Adds: 1 (cursor:docs)
	// - Updates: 1 (claude:docs) — codex:local_fs is unchanged so NOT listed!
	// - Removes: 3 (kiro:docs, codex:docs, hermes:docs) — gemini:docs does NOT exist on disk so NOT listed!
	if len(plan.Adds) != 1 || plan.Adds[0].AgentID != "cursor" || plan.Adds[0].ServerID != "docs" {
		t.Fatalf("unexpected Adds: %+v", plan.Adds)
	}
	if len(plan.Updates) != 1 || plan.Updates[0].AgentID != "claude" || plan.Updates[0].ServerID != "docs" {
		t.Fatalf("unexpected Updates: %+v", plan.Updates)
	}
	if len(plan.Removes) != 3 {
		t.Fatalf("expected 3 real removals (kiro, codex, hermes), got %d: %+v", len(plan.Removes), plan.Removes)
	}
	removedAgents := map[string]bool{}
	for _, r := range plan.Removes {
		if r.ServerID != "docs" || r.Action != MCPPlanRemove {
			t.Fatalf("unexpected remove item: %+v", r)
		}
		removedAgents[r.AgentID] = true
	}
	if !removedAgents["kiro"] || !removedAgents["codex"] || !removedAgents["hermes"] || removedAgents["gemini"] {
		t.Fatalf("unexpected removed agents set: %+v", removedAgents)
	}
	if len(plan.Errors) != 0 {
		t.Fatalf("expected 0 plan errors, got %+v", plan.Errors)
	}
	if plan.TotalCount(false) != 2 || plan.TotalCount(true) != 5 {
		t.Fatalf("unexpected TotalCount: false=%d true=%d", plan.TotalCount(false), plan.TotalCount(true))
	}
}

func TestSyncAllMCPWithOptionsPreserveVsRemoveUnchecked(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{
		ID:      "win",
		Kind:    envscan.KindWindows,
		Label:   "Windows Test",
		HomeDir: home,
	}

	// Pre-populate Kiro with an existing "docs" entry and a custom "private_tool" entry
	kiroPath := env.JoinHome(".kiro", "settings", "mcp.json")
	kiroOrig := `{"mcpServers":{"docs":{"url":"https://kiro-custom.example.test/mcp","disabled":false},"private_tool":{"command":"node","args":["tool.js"]}}}`
	mustWriteFile(t, kiroPath, kiroOrig)

	past := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(kiroPath, past, past); err != nil {
		t.Fatal(err)
	}

	servers := []appcfg.MCPServerConfig{
		{
			ID:        "docs",
			Name:      "docs",
			Transport: "http",
			URL:       "https://docs.example.test/mcp",
			EnabledAgents: map[string]bool{
				"claude": true,
				"cursor": true,
				"kiro":   false, // unchecked!
			},
		},
	}
	agents := []string{"claude", "cursor", "kiro"}

	// 1) Safe default mode (RemoveUnchecked: false): must write claude & cursor, NEVER touch kiro!
	reportsKeep := SyncAllMCPWithOptions(servers, env, agents, snapDir, 5, SyncAllMCPOptions{
		RemoveUnchecked: false,
	})
	if len(reportsKeep) != 2 {
		t.Fatalf("expected 2 reports (claude + cursor only), got %d: %+v", len(reportsKeep), reportsKeep)
	}
	for _, r := range reportsKeep {
		if !r.Success || r.Action != "upsert" || r.AgentID == "kiro" {
			t.Fatalf("unexpected report in RemoveUnchecked=false mode: %+v", r)
		}
	}
	kiroAfterKeep, err := os.ReadFile(kiroPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(kiroAfterKeep) != kiroOrig {
		t.Fatalf("RemoveUnchecked=false must preserve kiro config untouched, got: %s", string(kiroAfterKeep))
	}
	if info, err := os.Stat(kiroPath); err != nil || !info.ModTime().Equal(past) {
		t.Fatalf("expected kiro file mtime untouched when RemoveUnchecked=false")
	}
	if snaps, _ := appcfg.ListSnapshots(snapDir, "kiro", kiroPath); len(snaps) != 0 {
		t.Fatalf("expected 0 snapshots for untouched kiro, got %d", len(snaps))
	}

	// 2) Explicit opt-in removal mode (RemoveUnchecked: true): must remove docs from kiro while preserving private_tool + snapshot!
	reportsRemove := SyncAllMCPWithOptions(servers, env, agents, snapDir, 5, SyncAllMCPOptions{
		RemoveUnchecked: true,
	})
	foundKiroRemove := false
	for _, r := range reportsRemove {
		if r.AgentID == "kiro" && r.Action == "remove" && r.Success {
			foundKiroRemove = true
			if r.SnapshotPath == "" {
				t.Fatalf("expected snapshot created before removing kiro entry: %+v", r)
			}
		}
	}
	if !foundKiroRemove {
		t.Fatalf("expected kiro remove report when RemoveUnchecked=true, got: %+v", reportsRemove)
	}

	kiroAfterRemove, err := os.ReadFile(kiroPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]map[string]any
	if err := json.Unmarshal(kiroAfterRemove, &parsed); err != nil {
		t.Fatalf("parse kiro json after remove: %v", err)
	}
	if _, exists := parsed["mcpServers"]["docs"]; exists {
		t.Fatalf("expected docs removed from kiro when RemoveUnchecked=true")
	}
	if _, exists := parsed["mcpServers"]["private_tool"]; !exists {
		t.Fatalf("expected unrelated private_tool preserved in kiro")
	}

	// 3) Re-plan after removal must report 0 adds, 0 updates, 0 removes
	planAfter := PlanSyncAllMCP(servers, env, agents)
	if planAfter.HasAnyChanges() {
		t.Fatalf("expected empty plan after full convergence, got adds=%d updates=%d removes=%d",
			len(planAfter.Adds), len(planAfter.Updates), len(planAfter.Removes))
	}
	if !strings.Contains(planAfter.EnvID, "win") {
		t.Fatalf("unexpected plan EnvID: %q", planAfter.EnvID)
	}
}

func TestExecuteMCPSyncPlanRechecksUnchangedAndUpdatedTargets(t *testing.T) {
	for _, initial := range []string{"dummy", "old"} {
		t.Run(initial, func(t *testing.T) {
			env := newTestEnv(t, "win")
			path := env.JoinHome(".kiro", "settings", "mcp.json")
			srv := appcfg.MCPServerConfig{ID: "docs", Name: "docs", Transport: "stdio", Command: "dummy", EnabledAgents: map[string]bool{"kiro": true, "claude": true}}
			seed := srv
			seed.Command = initial
			dir := t.TempDir()
			if r := SyncMCPServerToAgent(seed, "kiro", env, true, dir, 5); !r.Success {
				t.Fatal(r.Error)
			}
			plan := PlanSyncAllMCP([]appcfg.MCPServerConfig{srv}, env, []string{"kiro", "claude"})
			if len(plan.Adds) != 1 || (initial == "dummy") != (len(plan.Updates) == 0) {
				t.Fatal("unexpected initial plan")
			}
			external := `{"mcpServers":{"docs":{"command":"changed-while-waiting"}}}`
			mustWriteFile(t, path, external)
			results := ExecuteMCPSyncPlan(plan, dir, 5, false)
			if len(results) != 1 || results[0].Action != "conflict" || results[0].Success {
				t.Fatalf("expected conflict, got %+v", results)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != external {
				t.Fatal("changed target overwritten")
			}
			if _, err := os.Stat(env.JoinHome(".claude.json")); !os.IsNotExist(err) {
				t.Fatal("partial sync before conflict")
			}
		})
	}
}

func TestExecuteMCPSyncPlanPreventsRemovalScopeDrift(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{
		ID:      "win",
		Kind:    envscan.KindWindows,
		Label:   "Windows Test",
		HomeDir: home,
	}

	// Only Kiro has "docs" when the read-only preview plan is computed.
	kiroPath := env.JoinHome(".kiro", "settings", "mcp.json")
	geminiPath := env.JoinHome(".gemini", "settings.json")
	claudePath := env.JoinHome(".claude.json")
	seedCfg := `{"mcpServers":{"docs":{"command":"dummy"}}}`
	mustWriteFile(t, kiroPath, seedCfg)

	servers := []appcfg.MCPServerConfig{
		{
			ID:        "docs",
			Name:      "docs",
			Transport: "stdio",
			Command:   "dummy",
			EnabledAgents: map[string]bool{
				"claude": true,
			},
		},
		{
			ID:        "extra",
			Name:      "extra",
			Transport: "stdio",
			Command:   "dummy",
			EnabledAgents: map[string]bool{
				"claude": true,
			},
		},
	}

	plan := PlanSyncAllMCP(servers, env, []string{"kiro", "gemini", "claude"})
	if len(plan.Removes) != 1 || plan.Removes[0].AgentID != "kiro" || plan.Removes[0].ServerID != "docs" {
		t.Fatalf("expected only kiro:docs in planned removals, got %+v", plan.Removes)
	}

	// While the confirmation preview is open, an external change adds "docs" to Gemini
	// AND adds "extra" to Kiro (neither was shown in the confirmed preview).
	mustWriteFile(t, geminiPath, seedCfg)
	mustWriteFile(t, kiroPath, `{"mcpServers":{"docs":{"command":"dummy"},"extra":{"command":"dummy"}}}`)

	reports := ExecuteMCPSyncPlan(plan, snapDir, 5, true)
	foundKiroRemove := false
	for _, r := range reports {
		if r.AgentID == "gemini" {
			t.Fatalf("gemini must not be touched when not in preview removal scope: %+v", r)
		}
		if r.AgentID == "kiro" && r.Action == "remove" && r.Success {
			foundKiroRemove = true
		}
	}
	if !foundKiroRemove {
		t.Fatalf("expected planned kiro:docs removal report, got %+v", reports)
	}

	// Gemini entry added after preview MUST remain completely intact (no snapshot, no modification).
	geminiAfter, err := os.ReadFile(geminiPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(geminiAfter) != seedCfg {
		t.Fatalf("gemini entry outside preview removal scope was modified: %s", string(geminiAfter))
	}
	if snaps, _ := appcfg.ListSnapshots(snapDir, "gemini", geminiPath); len(snaps) != 0 {
		t.Fatalf("expected 0 snapshots for untouched gemini, got %d", len(snaps))
	}

	// Kiro must have planned "docs" removed while preserving post-preview "extra".
	kiroAfter, err := os.ReadFile(kiroPath)
	if err != nil {
		t.Fatal(err)
	}
	var kiroDoc map[string]map[string]any
	if err := json.Unmarshal(kiroAfter, &kiroDoc); err != nil {
		t.Fatalf("parse kiro json: %v", err)
	}
	if _, exists := kiroDoc["mcpServers"]["docs"]; exists {
		t.Fatalf("expected planned kiro:docs removed, got %s", string(kiroAfter))
	}
	if _, exists := kiroDoc["mcpServers"]["extra"]; !exists {
		t.Fatalf("expected post-preview kiro:extra preserved, got %s", string(kiroAfter))
	}

	// Claude (checked) must still be written normally.
	claudeAfter, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatalf("expected claude config written: %v", err)
	}
	if !strings.Contains(string(claudeAfter), `"docs"`) || !strings.Contains(string(claudeAfter), `"extra"`) {
		t.Fatalf("expected claude config synced, got %s", string(claudeAfter))
	}

	// Empty-scope guard: when EnforceRemovalScope is true and AllowedRemovals is empty,
	// nothing may be removed even if RemoveUnchecked is true.
	reportsEmptyScope := SyncAllMCPWithOptions(servers, env, []string{"gemini"}, snapDir, 5, SyncAllMCPOptions{
		RemoveUnchecked:     true,
		EnforceRemovalScope: true,
	})
	if len(reportsEmptyScope) != 0 {
		t.Fatalf("expected 0 reports when EnforceRemovalScope=true with empty AllowedRemovals, got %+v", reportsEmptyScope)
	}
	geminiFinal, err := os.ReadFile(geminiPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(geminiFinal) != seedCfg {
		t.Fatalf("gemini entry removed despite empty enforced scope: %s", string(geminiFinal))
	}
}
