package syncmgr

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
)

func countFilesUnderDir(t *testing.T, root string) int {
	t.Helper()
	count := 0
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			count++
		}
		return nil
	})
	return count
}

func TestSyncAllMCPInvertedSingleWriteAndNoOpSkip(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{
		ID:      "win",
		Kind:    envscan.KindWindows,
		HomeDir: home,
	}

	claudePath := filepath.Join(home, ".claude.json")
	cursorPath := filepath.Join(home, ".cursor", "mcp.json")
	codexPath := filepath.Join(home, ".codex", "config.toml")
	for p, content := range map[string]string{
		claudePath: `{"theme":"dark","mcpServers":{"legacy":{"command":"node","args":["old.js"]}}}`,
		cursorPath: `{"mcpServers":{}}`,
		codexPath:  "model = \"o3\"\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	servers := []appcfg.MCPServerConfig{
		{
			ID:        "alpha",
			Name:      "alpha",
			Transport: "stdio",
			Command:   "npx",
			Args:      []string{"-y", "alpha"},
			EnabledAgents: map[string]bool{
				"claude": true,
				"cursor": true,
				"codex":  true,
			},
		},
		{
			ID:        "beta",
			Name:      "beta",
			Transport: "http",
			URL:       "https://beta.example.test/mcp",
			EnabledAgents: map[string]bool{
				"claude": true,
				"cursor": true,
				"codex":  true,
			},
		},
	}

	reports := SyncAllMCP(servers, env, snapDir, 5)
	if len(reports) != 6 {
		t.Fatalf("expected 6 reports across 2 servers x 3 agents, got %d: %+v", len(reports), reports)
	}

	snapByAgent := map[string]string{}
	for _, r := range reports {
		if !r.Success || !r.ExistedBefore || r.SnapshotPath == "" {
			t.Fatalf("expected successful pre-batch snapshot report, got %+v", r)
		}
		if prev, ok := snapByAgent[r.AgentID]; ok {
			if prev != r.SnapshotPath {
				t.Fatalf("expected single shared snapshot per target file for %s, got %q vs %q", r.AgentID, prev, r.SnapshotPath)
			}
		} else {
			snapByAgent[r.AgentID] = r.SnapshotPath
		}
	}

	// Verify JSON content preserved existing non-MCP keys and wrote both servers
	claudeRaw, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(claudeRaw, &parsed); err != nil {
		t.Fatalf("invalid claude json: %v", err)
	}
	if parsed["theme"] != "dark" {
		t.Fatalf("expected non-MCP field preserved, got %+v", parsed["theme"])
	}
	mcpMap, _ := parsed["mcpServers"].(map[string]any)
	if _, ok := mcpMap["alpha"]; !ok {
		t.Fatalf("missing alpha in claude mcpServers")
	}
	if _, ok := mcpMap["beta"]; !ok {
		t.Fatalf("missing beta in claude mcpServers")
	}

	// Pin mtimes to past and snapshot count before identical second SyncAllMCP
	past := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	for _, p := range []string{claudePath, cursorPath, codexPath} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	snapsBefore := countFilesUnderDir(t, snapDir)

	// Byte-identical second sync must skip atomic writes & snapshots
	reports2 := SyncAllMCP(servers, env, snapDir, 5)
	if len(reports2) != 0 {
		t.Fatalf("expected 0 reports on byte-identical re-sync, got %d: %+v", len(reports2), reports2)
	}
	snapsAfter := countFilesUnderDir(t, snapDir)
	if snapsAfter != snapsBefore {
		t.Fatalf("expected no extra snapshots on no-op re-sync: before=%d after=%d", snapsBefore, snapsAfter)
	}
	for _, p := range []string{claudePath, cursorPath, codexPath} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(past) {
			t.Fatalf("expected %s not rewritten on byte-identical sync: got mtime %v want %v", p, info.ModTime(), past)
		}
	}
}

func TestSyncAllMCPPartialValidationErrorIsolatesValidOps(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	env := envscan.Environment{ID: "win", Kind: envscan.KindWindows, HomeDir: home}

	servers := []appcfg.MCPServerConfig{
		{
			ID:            "bad_sse",
			Name:          "bad_sse",
			Transport:     "sse",
			URL:           "https://sse.example.test/events",
			EnabledAgents: map[string]bool{"antigravity": true},
		},
		{
			ID:            "good_http",
			Name:          "good_http",
			Transport:     "http",
			URL:           "https://ok.example.test/mcp",
			EnabledAgents: map[string]bool{"antigravity": true},
		},
	}

	reports := SyncAllMCP(servers, env, snapDir, 5)
	if len(reports) != 2 {
		t.Fatalf("expected 2 reports (1 validation failure + 1 success), got %d: %+v", len(reports), reports)
	}
	if reports[0].Success || reports[0].Error == "" {
		t.Fatalf("expected first report (bad_sse) to fail validation, got %+v", reports[0])
	}
	if !reports[1].Success || reports[1].Action != "upsert" {
		t.Fatalf("expected second report (good_http) to succeed despite sibling validation error, got %+v", reports[1])
	}

	raw, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"))
	if err != nil {
		t.Fatalf("expected antigravity config written: %v", err)
	}
	if !strings.Contains(string(raw), "good_http") || strings.Contains(string(raw), "bad_sse") {
		t.Fatalf("unexpected antigravity config content: %s", string(raw))
	}
}

func TestDiscoverRuleFilesAndSkillsParallelDeterministicOrder(t *testing.T) {
	t.Parallel()
	home1 := t.TempDir()
	home2 := t.TempDir()
	env1 := envscan.Environment{ID: "env1", Kind: envscan.KindWindows, HomeDir: home1, Label: "Env 1"}
	env2 := envscan.Environment{ID: "env2", Kind: envscan.KindWSL, HomeDir: home2, Label: "Env 2"}

	for p, body := range map[string]string{
		filepath.Join(home1, ".claude", "CLAUDE.md"):              "# Claude 1\n",
		filepath.Join(home1, ".kiro", "steering", "b.md"):         "# B\n",
		filepath.Join(home1, ".kiro", "steering", "a.md"):         "# A\n",
		filepath.Join(home2, ".codex", "AGENTS.md"):               "# Codex 2\n",
		filepath.Join(home1, ".claude", "skills", "z", "SKILL.md"): "---\nname: z-skill\n---\nbody\n",
		filepath.Join(home1, ".claude", "skills", "a", "SKILL.md"): "---\nname: a-skill\n---\nbody\n",
		filepath.Join(home2, ".agents", "skills", "s", "SKILL.md"): "---\nname: shared-s\n---\nbody\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	envs := []envscan.Environment{env1, env2}
	firstRules := DiscoverRuleFiles(envs)
	firstSkills := DiscoverSkills(envs)
	if len(firstRules) == 0 || len(firstSkills) != 3 {
		t.Fatalf("unexpected discovery counts: rules=%d skills=%d", len(firstRules), len(firstSkills))
	}

	for iter := 0; iter < 5; iter++ {
		rules := DiscoverRuleFiles(envs)
		if len(rules) != len(firstRules) {
			t.Fatalf("rules len drift: %d vs %d", len(rules), len(firstRules))
		}
		for i := range rules {
			if rules[i].ID != firstRules[i].ID || rules[i].Exists != firstRules[i].Exists {
				t.Fatalf("rules order/content mismatch at %d: %+v vs %+v", i, rules[i], firstRules[i])
			}
		}

		skills := DiscoverSkills(envs)
		if len(skills) != len(firstSkills) {
			t.Fatalf("skills len drift: %d vs %d", len(skills), len(firstSkills))
		}
		for i := range skills {
			if skills[i].ID != firstSkills[i].ID || skills[i].Name != firstSkills[i].Name {
				t.Fatalf("skills order/content mismatch at %d: %+v vs %+v", i, skills[i], firstSkills[i])
			}
		}
	}
}
