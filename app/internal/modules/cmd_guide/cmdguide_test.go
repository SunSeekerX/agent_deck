package cmdguide

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCatalogMatrixAndPlaybooksIntegrity(t *testing.T) {
	guides := Catalog()
	if len(guides) != len(CoreAgentIDs) {
		t.Fatalf("expected %d core guides, got %d", len(CoreAgentIDs), len(guides))
	}
	seenIDs := make(map[string]bool)
	for _, g := range guides {
		if g.ID == "" || g.Name == "" || g.CLI == "" || len(g.Commands) == 0 {
			t.Fatalf("incomplete guide: %+v", g)
		}
		hotCount := 0
		prevHot := true
		prevRank := 1 << 30
		for _, c := range g.Commands {
			if seenIDs[c.ID] {
				t.Fatalf("duplicate command id %q", c.ID)
			}
			seenIDs[c.ID] = true
			if c.AgentID != g.ID {
				t.Fatalf("command %q has mismatched agentId %q != %q", c.ID, c.AgentID, g.ID)
			}
			if c.Command == "" || c.DescKey == "" {
				t.Fatalf("command %q missing command or descKey", c.ID)
			}
			if c.Hot {
				hotCount++
				if !prevHot {
					t.Fatalf("guide %q command %q is Hot after non-Hot item (ranking broken)", g.ID, c.ID)
				}
			}
			if prevHot == c.Hot && c.Rank > prevRank {
				t.Fatalf("guide %q command %q rank %d > previous %d (ranking not descending)", g.ID, c.ID, c.Rank, prevRank)
			}
			prevHot = c.Hot
			prevRank = c.Rank
		}
		if hotCount == 0 {
			t.Fatalf("guide %q must mark at least one high-frequency Hot command", g.ID)
		}
		hotFiltered := FilterCommands(g.Commands, true, "", "", "", nil)
		if len(hotFiltered) != hotCount {
			t.Fatalf("FilterCommands(hotOnly=true) for %q returned %d, want %d", g.ID, len(hotFiltered), hotCount)
		}
	}

	if _, ok := FindGuide("agy"); !ok {
		t.Fatalf("FindGuide should normalize alias 'agy' -> 'antigravity'")
	}
	if _, ok := FindGuide("grok"); !ok {
		t.Fatalf("FindGuide should normalize alias 'grok' -> 'grokbuild'")
	}

	mx := Matrix()
	if len(mx) < 12 {
		t.Fatalf("expected comprehensive cross-agent matrix, got %d rows", len(mx))
	}
	hotMx := FilterMatrix(mx, true, "", "", nil)
	if len(hotMx) == 0 || len(hotMx) >= len(mx) {
		t.Fatalf("expected strict subset of hot matrix rows, got %d of %d", len(hotMx), len(mx))
	}
	for _, row := range mx {
		for _, agID := range CoreAgentIDs {
			if _, ok := row.Cells[agID]; !ok {
				t.Fatalf("matrix row %q missing cell for agent %q", row.ID, agID)
			}
		}
	}

	pbs := Playbooks()
	if len(pbs) != 6 {
		t.Fatalf("expected 6 playbooks, got %d", len(pbs))
	}
	for _, pb := range pbs {
		if len(pb.Steps) == 0 {
			t.Fatalf("playbook %q has no steps", pb.ID)
		}
	}
}

func TestSnippetsStoreAndPlaceholders(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "config", snippetsFileName)

	def, err := LoadSnippets(path)
	if err != nil || len(def) == 0 {
		t.Fatalf("expected default snippets, got len=%d err=%v", len(def), err)
	}

	custom := append(def, Snippet{
		ID:      "custom_1",
		Title:   "My Review Prompt",
		Content: "/goal review {{module}} focusing on {{risk}}",
		AgentID: "agy",
		Kind:    KindPrompt,
		Group:   "review",
		Pinned:  true,
	})
	if err := SaveSnippets(path, custom); err != nil {
		t.Fatalf("SaveSnippets: %v", err)
	}
	loaded, err := LoadSnippets(path)
	if err != nil {
		t.Fatalf("LoadSnippets: %v", err)
	}
	found := false
	for _, s := range loaded {
		if s.ID == "custom_1" {
			found = true
			if s.AgentID != "antigravity" {
				t.Fatalf("expected normalized agentId 'antigravity', got %q", s.AgentID)
			}
			vars := ExtractPlaceholders(s.Content)
			if len(vars) != 2 || vars[0] != "module" || vars[1] != "risk" {
				t.Fatalf("unexpected placeholders: %v", vars)
			}
			filled := FillPlaceholders(s.Content, map[string]string{"module": "gateway", "risk": "concurrency"})
			if filled != "/goal review gateway focusing on concurrency" {
				t.Fatalf("unexpected filled result: %q", filled)
			}
		}
	}
	if !found {
		t.Fatalf("saved snippet not found after reload")
	}
}

func TestLoadSnippetsErrorDoesNotReturnDefaults(t *testing.T) {
	tmp := t.TempDir()
	corruptPath := filepath.Join(tmp, "command_snippets.json")
	if err := os.WriteFile(corruptPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	if items, err := LoadSnippets(corruptPath); err == nil || items != nil {
		t.Fatalf("expected nil, err on corrupt JSON, got len=%d err=%v", len(items), err)
	}

	dirPath := filepath.Join(tmp, "dir_as_file")
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if items, err := LoadSnippets(dirPath); err == nil || items != nil {
		t.Fatalf("expected nil, err on read failure, got len=%d err=%v", len(items), err)
	}
}

func TestOfficialCatalogAndMatrixAccuracy(t *testing.T) {
	codex, ok := FindGuide("codex")
	if !ok {
		t.Fatal("missing codex guide")
	}
	for _, c := range codex.Commands {
		if strings.TrimSpace(c.Command) == "codex apply" {
			t.Fatalf("retired command 'codex apply' must not be in codex guide")
		}
	}

	grok, ok := FindGuide("grokbuild")
	if !ok {
		t.Fatal("missing grokbuild guide")
	}
	var sawGrokSingle, sawGrokExportWithArg bool
	for _, c := range grok.Commands {
		if strings.HasPrefix(c.Command, "grok agent ") {
			t.Fatalf("invalid grok command %q must not exist", c.Command)
		}
		if c.Command == `grok -p "{{prompt}}"` {
			sawGrokSingle = true
		}
		if c.ID == "gk_cli_export" {
			if !strings.Contains(c.Command, "{{session_id}}") {
				t.Fatalf("grok export must include required {{session_id}}, got %q", c.Command)
			}
			sawGrokExportWithArg = true
		}
	}
	if !sawGrokSingle || !sawGrokExportWithArg {
		t.Fatalf("missing corrected grok commands: single=%v export=%v", sawGrokSingle, sawGrokExportWithArg)
	}

	rowByID := map[string]MatrixRow{}
	for _, r := range Matrix() {
		rowByID[r.ID] = r
	}
	if got := rowByID["compact_context"].Cells["opencode"].Command; got != "/compact" {
		t.Fatalf("opencode compact_context = %q, want /compact", got)
	}
	if got := rowByID["review_diff"].Cells["opencode"].Command; got != "/diff" {
		t.Fatalf("opencode review_diff = %q, want /diff", got)
	}
	if got := rowByID["review_diff"].Cells["gemini"].Command; got != "" {
		t.Fatalf("gemini review_diff = %q, want empty (no native review command)", got)
	}
	if got := rowByID["official_update"].Cells["cursor"].Command; got != "agent update" {
		t.Fatalf("cursor official_update = %q, want 'agent update'", got)
	}
	if got := rowByID["headless_pipe"].Cells["grokbuild"].Command; got != `grok -p "{{prompt}}"` {
		t.Fatalf("grokbuild headless_pipe = %q, want grok -p", got)
	}
}

func TestFuzzyFilterCommandsMatrixSnippetsAndPlaybooks(t *testing.T) {
	// 1. Subsequence fuzzy match ranks exact/tight matches first (e.g. "gtst" -> "git status").
	custom := []CommandEntry{
		{ID: "other", AgentID: "claude", Command: "go test ./...", Kind: KindShell, Category: CatDaily, Rank: 90, Hot: true, DescKey: "d1"},
		{ID: "git_status", AgentID: "claude", Command: "git status", Kind: KindShell, Category: CatDaily, Rank: 50, DescKey: "d2"},
		{ID: "claude_resume", AgentID: "claude", Command: "claude --resume", Kind: KindCLI, Category: CatSession, Rank: 80, DescKey: "d3", Keywords: []string{"previous", "resume"}},
	}
	gtstHits := FilterCommands(custom, false, "", "", "gtst", nil)
	if len(gtstHits) == 0 || gtstHits[0].ID != "git_status" {
		t.Fatalf("expected 'gtst' to rank 'git status' first, got %+v", gtstHits)
	}

	// 2. Fuzzy match on built-in Claude guide: "cpr" hits claude -p "{{prompt}}" and "clres" hits claude -r.
	claude, ok := FindGuide("claude")
	if !ok {
		t.Fatal("missing claude guide")
	}
	cprHits := FilterCommands(claude.Commands, false, "", "", "cpr", nil)
	foundPrint := false
	for _, h := range cprHits {
		if h.ID == "cc_cli_print" {
			foundPrint = true
			break
		}
	}
	if !foundPrint {
		t.Fatalf("expected 'cpr' to fuzzy-match cc_cli_print, got %d hits", len(cprHits))
	}

	// 3. Matrix fuzzy match orders tight command matches at the top.
	mxHits := FilterMatrix(Matrix(), false, "", "cldr", nil)
	if len(mxHits) == 0 {
		t.Fatal("expected 'cldr' to fuzzy-match matrix rows")
	}

	// 4. Snippets fuzzy match ranks "git status" ahead of looser matches.
	snips := []Snippet{
		{ID: "s1", Title: "General Task List", Content: "echo task", Group: "dev"},
		{ID: "s2", Title: "Git Status Check", Content: "git status", Group: "git"},
		{ID: "s3", Title: "Resume Claude", Content: "claude --resume", Group: "agent"},
	}
	snHits := FilterSnippets(snips, "all", "gtst")
	if len(snHits) == 0 || snHits[0].ID != "s2" {
		t.Fatalf("expected FilterSnippets('gtst') to rank git status first, got %+v", snHits)
	}
	clHits := FilterSnippets(snips, "all", "clres")
	if len(clHits) == 0 || clHits[0].ID != "s3" {
		t.Fatalf("expected FilterSnippets('clres') to rank claude --resume first, got %+v", clHits)
	}

	// 5. Playbooks fuzzy match works against step commands.
	pbHits := FilterPlaybooks(Playbooks(), "cxdr", nil)
	if len(pbHits) == 0 {
		t.Fatal("expected FilterPlaybooks('cxdr') to match codex doctor playbook")
	}
}
