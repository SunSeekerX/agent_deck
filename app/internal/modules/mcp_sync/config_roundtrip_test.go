package syncmgr

import (
	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPNativeLayouts(t *testing.T) {
	t.Parallel()
	env := makeP2TestEnv(t, "win", envscan.KindWindows)
	snap := t.TempDir()
	for id, want := range map[string]string{
		"cline":     env.JoinHome(".cline", "data", "settings", "cline_mcp_settings.json"),
		"cline_cli": env.JoinHome(".cline", "data", "settings", "cline_mcp_settings.json"),
		"warp_cli":  env.JoinLocalAppData("warp", "Warp", "config", "cli", ".mcp.json"),
		"warp":      env.JoinHome(".warp", ".mcp.json"),
		"mcode":     env.JoinHome(".minimax", "mcp.json"),
	} {
		if path, format, ok := MCPTargetPath(id, env); !ok || path != want || format != formats.FormatJSON {
			t.Fatal(id, path, format)
		}
	}
	wsl := makeP2TestEnv(t, "wsl", envscan.KindWSL)
	if p, _, _ := MCPTargetPath("warp_cli", wsl); p != wsl.JoinXDGConfig("warp-terminal", "cli", ".mcp.json") {
		t.Fatal(p)
	}
	srv := appcfg.MCPServerConfig{ID: "remote", Name: "remote", Transport: "http", URL: "https://server.example/mcp"}
	for _, id := range []string{"qwen_code", "mcode", "zeroclaw"} {
		t.Run(id, func(t *testing.T) {
			p, format, _ := MCPTargetPath(id, env)
			if id == "zeroclaw" {
				p2MustWriteFile(t, p, "schema_version = 4\n[agents.default]\nmcp_bundles=[\"trusted\"]\n")
			}
			for _, transport := range []string{"http", "sse"} {
				srv.Transport = transport
				if r := SyncMCPServerToAgent(srv, id, env, true, snap, 2); !r.Success {
					t.Fatal(r)
				}
				raw := p2MustReadFile(t, p)
				if id == "qwen_code" && (strings.Contains(raw, `"httpUrl"`) != (transport == "http")) {
					t.Fatal(raw)
				}
				if id == "zeroclaw" && (!strings.Contains(raw, "[[mcp.servers]]") || !strings.Contains(raw, "trusted") || strings.Contains(raw, "mcp_servers")) {
					t.Fatal(raw)
				}
				if id == "mcode" && !strings.Contains(raw, `"type": "`+transport+`"`) {
					t.Fatal(raw)
				}
				parsed, err := parseAgentMCPServers(id, format, raw)
				if err != nil || len(parsed) != 1 || parsed[0].server.Transport != transport {
					t.Fatal(raw, parsed, err)
				}
			}
		})
	}
}

func TestMCPServerContainerOwnership(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"jcode", "codewhale"} {
		env := makeP2TestEnv(t, "win", envscan.KindWindows)
		p, _, _ := MCPTargetPath(id, env)
		snap := t.TempDir()
		p2MustWriteFile(t, p, `{"servers":{"other":{"command":"keep"},"test":{"command":"old"}}}`)
		srv := appcfg.MCPServerConfig{ID: "test", Name: "test", Transport: "stdio", Command: "new", EnabledAgents: map[string]bool{id: true}}
		plan := PlanSyncAllMCP([]appcfg.MCPServerConfig{srv}, env, []string{id})
		if !plan.HasWriteChanges() {
			t.Fatal("missing update", plan)
		}
		if reports := plan.Execute(snap, 3, false); len(reports) != 1 || !reports[0].Success {
			t.Fatal(reports)
		}
		if raw := p2MustReadFile(t, p); strings.Contains(raw, "mcpServers") || !strings.Contains(raw, "new") || !strings.Contains(raw, "keep") {
			t.Fatal(raw)
		}
		srv.EnabledAgents[id] = false
		plan = PlanSyncAllMCP([]appcfg.MCPServerConfig{srv}, env, []string{id})
		if !plan.HasRemovals() {
			t.Fatal("missing removal", plan)
		}
		if reports := plan.Execute(snap, 3, true); len(reports) != 1 || !reports[0].Success {
			t.Fatal(reports)
		}
		if raw := p2MustReadFile(t, p); strings.Contains(raw, "test") || !strings.Contains(raw, "keep") {
			t.Fatal(raw)
		}
		broken := `{"servers":{},"mcpServers":{}}`
		p2MustWriteFile(t, p, broken)
		if r := SyncMCPServerToAgent(srv, id, env, true, snap, 3); r.Success || p2MustReadFile(t, p) != broken {
			t.Fatal("ambiguous config overwritten")
		}
	}
}

func TestVibeDoesNotForwardCredentials(t *testing.T) {
	t.Parallel()
	env := makeP2TestEnv(t, "win", envscan.KindWindows)
	p, fmtType, _ := MCPTargetPath("mistral_vibe", env)
	snap := t.TempDir()
	before := `[[mcp_servers]]
name = "local"
transport = "stdio"
command = ["node", "server.js"]
args = ["--quiet"]
[[mcp_servers]]
name = "remote"
transport = "streamable-http"
url = "https://old.example/mcp"
[mcp_servers.auth]
type = "static"
api_key_env = "PRIVATE_TOKEN"
[mcp_servers.auth.headers]
Authorization = "old"
`
	parsed, err := parseAgentMCPServers("mistral_vibe", fmtType, before)
	if err != nil || len(parsed) != 2 || parsed[0].server.Command != "node" || strings.Join(parsed[0].server.Args, " ") != "server.js --quiet" {
		t.Fatal(parsed, err)
	}
	srv := appcfg.MCPServerConfig{ID: "remote", Name: "remote", Transport: "http", URL: "https://new.example/mcp"}
	for _, headers := range []map[string]string{nil, {"X-Test": "new-header"}, {"Authorization": "old", "X-Test": "changed"}} {
		p2MustWriteFile(t, p, before)
		srv.Headers = headers
		if r := SyncMCPServerToAgent(srv, "mistral_vibe", env, true, snap, 3); !r.Success {
			t.Fatal(r)
		}
		raw := p2MustReadFile(t, p)
		if strings.Contains(raw, "PRIVATE_TOKEN") || strings.Contains(raw, "old") {
			t.Fatal(raw)
		}
		doc, err := formats.ParseTOML(raw)
		if err != nil {
			t.Fatal(err)
		}
		entry := lookupTOMLArrayTables("mistral_vibe", doc)[1]
		if entry["headers"] != nil || (headers == nil && entry["auth"] != nil) {
			t.Fatal(entry)
		}
		parsed, err = parseAgentMCPServers("mistral_vibe", fmtType, raw)
		if err != nil || len(parsed) != 2 || parsed[1].server.Headers["X-Test"] != headers["X-Test"] {
			t.Fatal(parsed, err)
		}
	}
	srv.Transport = "sse"
	if r := SyncMCPServerToAgent(srv, "mistral_vibe", env, true, snap, 3); r.Success {
		t.Fatal("invalid SSE accepted")
	}
}

func TestCatalogRulesAndSkillDestinations(t *testing.T) {
	t.Parallel()
	env := makeP2TestEnv(t, "win", envscan.KindWindows)
	cfg := env.JoinHome(".aider.conf.yml")
	p2MustWriteFile(t, cfg, "openai-api-key: private\n")
	if err := SaveRuleFile("aider", cfg, "# overwrite", t.TempDir(), 2); err == nil || !strings.Contains(p2MustReadFile(t, cfg), "private") {
		t.Fatal("unsafe rule write")
	}
	cursor := env.JoinHome(".cursor", "rules", "demo.mdc")
	agy := env.JoinHome(".gemini", "config", "AGENTS.md")
	for _, p := range []string{cursor, agy} {
		p2MustWriteFile(t, p, "# rules")
	}
	seen := map[string]bool{}
	for _, rf := range DiscoverRuleFiles([]envscan.Environment{env}) {
		seen[rf.Path] = true
	}
	if seen[cfg] || !seen[cursor] || !seen[agy] {
		t.Fatal(seen)
	}
	for id, dirs := range map[string][]string{
		"cursor":      {".cursor/skills", ".cursor/skills-cursor"},
		"antigravity": {".gemini/config/skills", ".gemini/antigravity/skills"},
	} {
		for _, dir := range dirs {
			p2MustWriteFile(t, env.JoinHome(filepath.FromSlash(dir), "demo", "SKILL.md"), "# "+dir)
		}
		path, err := CreateSkillFile(id, env, "new-skill", "new-skill", "", "body")
		if err != nil || !strings.HasPrefix(path, env.JoinHome(filepath.FromSlash(dirs[0]))) {
			t.Fatal(path, err)
		}
		if _, err := os.Stat(env.JoinHome(filepath.FromSlash(dirs[1]), "new-skill")); !os.IsNotExist(err) {
			t.Fatal("created in legacy path")
		}
		ids := map[string]bool{}
		for _, sk := range DiscoverSkills([]envscan.Environment{env}) {
			if sk.AgentID == id && filepath.Base(sk.DirPath) == "demo" {
				ids[sk.ID] = true
			}
		}
		if len(ids) != 2 {
			t.Fatal(ids)
		}
	}
}
