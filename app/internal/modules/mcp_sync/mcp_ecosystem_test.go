package syncmgr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/formats"
)

func TestEcosystemMCPTargetPathsWinAndWSL(t *testing.T) {
	t.Parallel()
	winEnv := makeP2TestEnv(t, "win", envscan.KindWindows)
	wslEnv := makeP2TestEnv(t, "wsl:Ubuntu", envscan.KindWSL)

	supported := SupportedMCPAgents()
	supportedSet := make(map[string]bool, len(supported))
	for _, id := range supported {
		if supportedSet[id] {
			t.Fatalf("duplicate agent %q in SupportedMCPAgents()", id)
		}
		supportedSet[id] = true
	}

	newAgents := []struct {
		id         string
		wantFormat formats.Format
	}{
		{"mcode", formats.FormatJSON},
		{"dsh", formats.FormatYAML},
		{"amazon_q", formats.FormatJSON},
		{"droid", formats.FormatJSON},
		{"qwen_code", formats.FormatJSON},
		{"forge", formats.FormatJSON},
		{"kode", formats.FormatJSON},
		{"trae", formats.FormatJSON},
		{"trae_cli", formats.FormatYAML},
		{"qoder", formats.FormatJSON},
		{"jetbrains", formats.FormatJSON},
		{"warp", formats.FormatJSON},
		{"warp_cli", formats.FormatJSON},
		{"auggie", formats.FormatJSON},
		{"junie", formats.FormatJSON},
		{"comate", formats.FormatJSON},
		{"codebuff", formats.FormatJSON},
		{"void", formats.FormatJSON},
		{"nanocoder", formats.FormatJSON},
		{"jcode", formats.FormatJSON},
		{"claw_code", formats.FormatJSON},
		{"codewhale", formats.FormatJSON},
		{"ante", formats.FormatJSON},
		{"fx", formats.FormatJSON},
		{"crush", formats.FormatJSON},
		{"kilo_cli", formats.FormatJSONC},
		{"mimo_code", formats.FormatJSONC},
		{"amp", formats.FormatJSON},
		{"openharness", formats.FormatJSON},
		{"nanobot", formats.FormatJSON},
		{"openinterpreter", formats.FormatTOML},
		{"every_code", formats.FormatTOML},
		{"zeroclaw", formats.FormatTOML},
		{"mistral_vibe", formats.FormatTOML},
		{"gptme", formats.FormatTOML},
	}

	for _, tc := range newAgents {
		if !supportedSet[tc.id] {
			t.Fatalf("SupportedMCPAgents() missing %q", tc.id)
		}
		wp, wf, wok := MCPTargetPath(tc.id, winEnv)
		if !wok || wp == "" || wf != tc.wantFormat {
			t.Fatalf("win MCPTargetPath(%q) = (%q, %q, %v), want format %q", tc.id, wp, wf, wok, tc.wantFormat)
		}
		lp, lf, lok := MCPTargetPath(tc.id, wslEnv)
		if !lok || lp == "" || lf != tc.wantFormat {
			t.Fatalf("wsl MCPTargetPath(%q) = (%q, %q, %v), want format %q", tc.id, lp, lf, lok, tc.wantFormat)
		}
	}

	// Verify nanocoder uses AppData on Windows and XDG on WSL
	nanoWin, _, _ := MCPTargetPath("nanocoder", winEnv)
	if nanoWin != winEnv.JoinAppData("nanocoder", ".mcp.json") {
		t.Fatalf("nanocoder win path = %q, want %q", nanoWin, winEnv.JoinAppData("nanocoder", ".mcp.json"))
	}
	nanoWSL, _, _ := MCPTargetPath("nanocoder", wslEnv)
	if nanoWSL != wslEnv.JoinXDGConfig("nanocoder", ".mcp.json") {
		t.Fatalf("nanocoder wsl path = %q, want %q", nanoWSL, wslEnv.JoinXDGConfig("nanocoder", ".mcp.json"))
	}

	// Verify aliases resolve cleanly
	aliases := map[string]string{
		"trae_cn":          "trae",
		"qoder_cli":        "qoder",
		"cline_cli":        "cline",
		"augment":          "auggie",
		"mimo_desktop":     "mimo_code",
		"amp_ext":          "amp",
		"zeroclaw_desktop": "zeroclaw",
	}
	for alias, canonical := range aliases {
		if got := NormalizeAgentID(alias); got != canonical {
			t.Fatalf("NormalizeAgentID(%q) = %q, want %q", alias, got, canonical)
		}
		ap, af, aok := MCPTargetPath(alias, winEnv)
		cp, cf, cok := MCPTargetPath(canonical, winEnv)
		if !aok || !cok || ap != cp || af != cf {
			t.Fatalf("alias %q path (%q,%q,%v) != canonical %q (%q,%q,%v)", alias, ap, af, aok, canonical, cp, cf, cok)
		}
	}

	// Verify fallback paths when alternate config exists
	dshDesk := winEnv.JoinHome(".dsh", "profiles", "desktop", "cordis.patch.yml")
	p2MustWriteFile(t, dshDesk, "[]\n")
	if got, _, _ := MCPTargetPath("dsh", winEnv); got != dshDesk {
		t.Fatalf("dsh should fall back to desktop profile when web missing: got %q want %q", got, dshDesk)
	}
	dshWeb := winEnv.JoinHome(".dsh", "profiles", "web", "cordis.patch.yml")
	p2MustWriteFile(t, dshWeb, "[]\n")
	if got, _, _ := MCPTargetPath("dsh", winEnv); got != dshWeb {
		t.Fatalf("dsh should prefer web profile when present: got %q want %q", got, dshWeb)
	}

	warpAlt := winEnv.JoinHome(".warp-oss", ".mcp.json")
	p2MustWriteFile(t, warpAlt, "{}\n")
	if got, _, _ := MCPTargetPath("warp", winEnv); got != warpAlt {
		t.Fatalf("warp fallback got %q, want %q", got, warpAlt)
	}

	junieAlt := winEnv.JoinHome(".junie", "mcp.json")
	p2MustWriteFile(t, junieAlt, "{}\n")
	if got, _, _ := MCPTargetPath("junie", winEnv); got != junieAlt {
		t.Fatalf("junie fallback got %q, want %q", got, junieAlt)
	}

	// Verify antigravity legacy fallback & modern preference
	agyLegacy := winEnv.JoinHome(".gemini", "antigravity", "mcp_config.json")
	agyModern := winEnv.JoinHome(".gemini", "config", "mcp_config.json")
	if got, _, _ := MCPTargetPath("antigravity", winEnv); got != agyLegacy {
		t.Fatalf("antigravity default should stay legacy %q when neither exists, got %q", agyLegacy, got)
	}
	p2MustWriteFile(t, agyModern, `{"mcpServers":{}}`)
	if got, _, _ := MCPTargetPath("antigravity", winEnv); got != agyModern {
		t.Fatalf("antigravity should prefer modern %q when present, got %q", agyModern, got)
	}
}

func TestDSHCordisYAMLSequenceMCPRoundTrip(t *testing.T) {
	t.Parallel()
	env := makeP2TestEnv(t, "win", envscan.KindWindows)
	snapDir := filepath.Join(t.TempDir(), "snaps")

	dshPath, format, ok := MCPTargetPath("dsh", env)
	if !ok || format != formats.FormatYAML {
		t.Fatalf("dsh target path unexpected: %q %q %v", dshPath, format, ok)
	}

	orig := `# Cordis patch config
- id: "@deepseek-ai/dsh-llm-pi-ai"
  config:
    provider: deepseek
    model: deepseek-reasoner
- id: "@deepseek-ai/dsh-session-log-deepseek"
  config:
    enabled: true
`
	p2MustWriteFile(t, dshPath, orig)

	stdioSrv := appcfg.MCPServerConfig{
		ID:            "filesystem",
		Name:          "filesystem",
		Transport:     "stdio",
		Command:       "npx",
		Args:          []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
		Env:           map[string]string{"NODE_ENV": "production"},
		EnabledAgents: map[string]bool{"dsh": true},
	}
	httpSrv := appcfg.MCPServerConfig{
		ID:            "docs",
		Name:          "docs",
		Transport:     "http",
		URL:           "https://docs.example.test/mcp",
		Headers:       map[string]string{"Authorization": "Bearer tok"},
		EnabledAgents: map[string]bool{"dsh": true},
	}

	if rep := SyncMCPServerToAgent(stdioSrv, "dsh", env, true, snapDir, 5); !rep.Success {
		t.Fatalf("dsh stdio sync failed: %+v", rep)
	}
	if rep := SyncMCPServerToAgent(httpSrv, "dsh", env, true, snapDir, 5); !rep.Success {
		t.Fatalf("dsh http sync failed: %+v", rep)
	}

	after := p2MustReadFile(t, dshPath)
	for _, mustKeep := range []string{
		"dsh-llm-pi-ai",
		"deepseek-reasoner",
		"dsh-session-log-deepseek",
		"@deepseek-ai/dsh-mcp-manager",
		"streamable-http",
		"https://docs.example.test/mcp",
	} {
		if !strings.Contains(after, mustKeep) {
			t.Fatalf("dsh YAML missing %q:\n%s", mustKeep, after)
		}
	}

	imported, err := ImportAllMCPServers([]envscan.Environment{env})
	if err != nil {
		t.Fatalf("ImportAllMCPServers(dsh) failed: %v", err)
	}
	byID := map[string]appcfg.MCPServerConfig{}
	for _, s := range imported {
		byID[s.ID] = s
	}
	if s, ok := byID["filesystem"]; !ok || !s.EnabledAgents["dsh"] || s.Command != "npx" || len(s.Args) != 3 {
		t.Fatalf("dsh stdio round-trip mismatch: %+v", s)
	}
	if s, ok := byID["docs"]; !ok || !s.EnabledAgents["dsh"] || s.Transport != "http" || s.URL != "https://docs.example.test/mcp" {
		t.Fatalf("dsh http round-trip mismatch: %+v", s)
	}

	// Idempotent plan should report zero changes
	plan := PlanSyncAllMCP([]appcfg.MCPServerConfig{stdioSrv, httpSrv}, env, []string{"dsh"})
	if plan.HasAnyChanges() {
		t.Fatalf("expected idempotent dsh plan with no changes, got %+v", plan)
	}

	// Remove docs and ensure other Cordis plugins + filesystem remain untouched
	if rep := SyncMCPServerToAgent(httpSrv, "dsh", env, false, snapDir, 5); !rep.Success {
		t.Fatalf("dsh remove failed: %+v", rep)
	}
	afterDel := p2MustReadFile(t, dshPath)
	if strings.Contains(afterDel, "docs.example.test") {
		t.Fatalf("dsh remove did not delete docs:\n%s", afterDel)
	}
	for _, mustKeep := range []string{"dsh-llm-pi-ai", "dsh-session-log-deepseek", "filesystem"} {
		if !strings.Contains(afterDel, mustKeep) {
			t.Fatalf("dsh remove lost %q:\n%s", mustKeep, afterDel)
		}
	}
}

func TestTOMLArrayOfTablesMCPRoundTrip(t *testing.T) {
	t.Parallel()
	env := makeP2TestEnv(t, "win", envscan.KindWindows)
	snapDir := filepath.Join(t.TempDir(), "snaps")

	vibePath, _, _ := MCPTargetPath("mistral_vibe", env)
	p2MustWriteFile(t, vibePath, `# Mistral Vibe config
active_model = "devstral-2"

[[models]]
name = "devstral-2"

[[mcp_servers]]
name = "keep_vibe"
transport = "stdio"
command = "node"
args = ["keep.js"]
custom_note = "preserve-me"
`)

	gptmePath, _, _ := MCPTargetPath("gptme", env)
	p2MustWriteFile(t, gptmePath, `# gptme config
[mcp]
enabled = true

[[mcp.servers]]
name = "keep_gptme"
transport = "stdio"
command = "uvx"
args = ["mcp-server-fetch"]

[chat]
model = "anthropic/claude-sonnet-4"
`)

	stdioSrv := appcfg.MCPServerConfig{
		ID:            "fs",
		Name:          "fs",
		Transport:     "stdio",
		Command:       "npx",
		Args:          []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
		Env:           map[string]string{"DEBUG": "1"},
		EnabledAgents: map[string]bool{"mistral_vibe": true, "gptme": true},
	}
	httpSrv := appcfg.MCPServerConfig{
		ID:            "docs",
		Name:          "docs",
		Transport:     "http",
		URL:           "https://mcp.example.test/v1",
		Headers:       map[string]string{"X-API-Key": "secret"},
		EnabledAgents: map[string]bool{"mistral_vibe": true, "gptme": true},
	}

	for _, ag := range []string{"mistral_vibe", "gptme"} {
		if rep := SyncMCPServerToAgent(stdioSrv, ag, env, true, snapDir, 5); !rep.Success {
			t.Fatalf("%s stdio sync failed: %+v", ag, rep)
		}
		if rep := SyncMCPServerToAgent(httpSrv, ag, env, true, snapDir, 5); !rep.Success {
			t.Fatalf("%s http sync failed: %+v", ag, rep)
		}
	}

	// Update existing keep_vibe and verify custom_note is preserved
	updatedKeep := appcfg.MCPServerConfig{
		ID:        "keep_vibe",
		Name:      "keep_vibe",
		Transport: "stdio",
		Command:   "node",
		Args:      []string{"keep-v2.js"},
	}
	if rep := SyncMCPServerToAgent(updatedKeep, "mistral_vibe", env, true, snapDir, 5); !rep.Success {
		t.Fatalf("mistral_vibe update failed: %+v", rep)
	}

	vibeRaw := p2MustReadFile(t, vibePath)
	for _, must := range []string{"# Mistral Vibe config", `active_model = "devstral-2"`, "[[models]]", `custom_note = "preserve-me"`, "keep-v2.js", `transport = "streamable-http"`} {
		if !strings.Contains(vibeRaw, must) {
			t.Fatalf("mistral_vibe TOML missing %q:\n%s", must, vibeRaw)
		}
	}
	gptmeRaw := p2MustReadFile(t, gptmePath)
	for _, must := range []string{"# gptme config", "[mcp]", "enabled = true", "[[mcp.servers]]", "keep_gptme", "[chat]", `model = "anthropic/claude-sonnet-4"`} {
		if !strings.Contains(gptmeRaw, must) {
			t.Fatalf("gptme TOML missing %q:\n%s", must, gptmeRaw)
		}
	}

	// Verify round-trip import
	imported, err := ImportAllMCPServers([]envscan.Environment{env})
	if err != nil {
		t.Fatalf("ImportAllMCPServers(TOML array) failed: %v", err)
	}
	byID := map[string]appcfg.MCPServerConfig{}
	for _, s := range imported {
		byID[s.ID] = s
	}
	for _, srvID := range []string{"fs", "docs"} {
		s, ok := byID[srvID]
		if !ok || !s.EnabledAgents["mistral_vibe"] || !s.EnabledAgents["gptme"] {
			t.Fatalf("missing imported TOML array server %q: %+v", srvID, s)
		}
	}

	// Verify idempotent plan reports no changes
	plan := PlanSyncAllMCP([]appcfg.MCPServerConfig{stdioSrv, httpSrv}, env, []string{"mistral_vibe", "gptme"})
	if plan.HasAnyChanges() {
		t.Fatalf("expected idempotent TOML array plan, got %+v", plan)
	}

	// Verify removal leaves unrelated blocks intact
	for _, ag := range []string{"mistral_vibe", "gptme"} {
		if rep := SyncMCPServerToAgent(httpSrv, ag, env, false, snapDir, 5); !rep.Success {
			t.Fatalf("%s remove failed: %+v", ag, rep)
		}
	}
	if afterVibe := p2MustReadFile(t, vibePath); strings.Contains(afterVibe, "mcp.example.test") || !strings.Contains(afterVibe, "keep_vibe") {
		t.Fatalf("mistral_vibe remove corrupted config:\n%s", afterVibe)
	}
	if afterGptme := p2MustReadFile(t, gptmePath); strings.Contains(afterGptme, "mcp.example.test") || !strings.Contains(afterGptme, "keep_gptme") || !strings.Contains(afterGptme, "[chat]") {
		t.Fatalf("gptme remove corrupted config:\n%s", afterGptme)
	}
}

func TestSpecialJSONAndYAMLEcosystemMCPSchemas(t *testing.T) {
	t.Parallel()
	env := makeP2TestEnv(t, "win", envscan.KindWindows)
	snapDir := filepath.Join(t.TempDir(), "snaps")

	// Seed existing files for comment preservation, nested fields, disable flag, dual-read
	kiloPath, _, _ := MCPTargetPath("kilo_cli", env)
	p2MustWriteFile(t, kiloPath, "{\n  // keep kilo comment\n  \"theme\": \"dark\"\n}\n")

	mimoPath, _, _ := MCPTargetPath("mimo_code", env)
	p2MustWriteFile(t, mimoPath, "{\n  // keep mimo comment\n  \"model\": \"mimo-v2\"\n}\n")

	nanobotPath, _, _ := MCPTargetPath("nanobot", env)
	p2MustWriteFile(t, nanobotPath, `{
  "agents": {"default": "main"},
  "tools": {
    "restrictToWorkspace": true,
    "exec": {"timeout": 60}
  }
}
`)

	forgePath, _, _ := MCPTargetPath("forge", env)
	p2MustWriteFile(t, forgePath, `{
  "mcpServers": {
    "paused_srv": {
      "command": "npx",
      "args": ["-y", "paused"],
      "disable": true
    }
  }
}
`)

	jcodePath, _, _ := MCPTargetPath("jcode", env)
	p2MustWriteFile(t, jcodePath, `{
  "servers": {
    "from_servers": {
      "type": "http",
      "url": "https://jcode-servers.example.test/mcp"
    }
  }
}
`)

	codewhalePath, _, _ := MCPTargetPath("codewhale", env)
	p2MustWriteFile(t, codewhalePath, `{
  "servers": {
    "whale_legacy": {
      "command": "uvx",
      "args": ["whale-mcp"]
    }
  }
}
`)

	stdioSrv := appcfg.MCPServerConfig{
		ID:        "fs",
		Name:      "fs",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
		Env:       map[string]string{"FOO": "bar"},
	}
	httpSrv := appcfg.MCPServerConfig{
		ID:        "docs",
		Name:      "docs",
		Transport: "http",
		URL:       "https://docs.example.test/mcp",
		Headers:   map[string]string{"Authorization": "Bearer xyz"},
	}
	sseSrv := appcfg.MCPServerConfig{
		ID:        "events",
		Name:      "events",
		Transport: "sse",
		URL:       "https://events.example.test/sse",
	}

	// Verify Forge reads "disable": true as disabled BEFORE we overwrite anything
	preImport, err := ImportAllMCPServers([]envscan.Environment{env})
	if err != nil {
		t.Fatalf("pre-import failed: %v", err)
	}
	preByID := map[string]appcfg.MCPServerConfig{}
	for _, s := range preImport {
		preByID[s.ID] = s
	}
	if srv, ok := preByID["paused_srv"]; !ok || srv.EnabledAgents["forge"] {
		t.Fatalf("forge disable:true should import as disabled, got %+v", srv)
	}
	if srv, ok := preByID["from_servers"]; !ok || !srv.EnabledAgents["jcode"] {
		t.Fatalf("jcode should read legacy servers container, got %+v", srv)
	}
	if srv, ok := preByID["whale_legacy"]; !ok || !srv.EnabledAgents["codewhale"] {
		t.Fatalf("codewhale should read legacy servers container, got %+v", srv)
	}

	targets := []string{
		"amp", "crush", "kilo_cli", "mimo_code", "openharness", "nanobot",
		"forge", "cline", "jcode", "codewhale", "mcode", "trae_cli",
		"openinterpreter", "every_code", "zeroclaw", "amazon_q",
	}
	for _, ag := range targets {
		if rep := SyncMCPServerToAgent(stdioSrv, ag, env, true, snapDir, 5); !rep.Success {
			t.Fatalf("SyncMCPServerToAgent(stdio, %s) failed: %s", ag, rep.Error)
		}
		if rep := SyncMCPServerToAgent(httpSrv, ag, env, true, snapDir, 5); !rep.Success {
			t.Fatalf("SyncMCPServerToAgent(http, %s) failed: %s", ag, rep.Error)
		}
	}
	if rep := SyncMCPServerToAgent(sseSrv, "trae_cli", env, true, snapDir, 5); !rep.Success {
		t.Fatalf("SyncMCPServerToAgent(sse, trae_cli) failed: %s", rep.Error)
	}

	// Check container keys & schema specifics
	ampPath, _, _ := MCPTargetPath("amp", env)
	if raw := p2MustReadFile(t, ampPath); !strings.Contains(raw, `"amp.mcpServers"`) {
		t.Fatalf("amp missing amp.mcpServers:\n%s", raw)
	}

	crushPath, _, _ := MCPTargetPath("crush", env)
	if raw := p2MustReadFile(t, crushPath); !strings.Contains(raw, `"mcp"`) || !strings.Contains(raw, `"type": "stdio"`) || !strings.Contains(raw, `"disabled": false`) {
		t.Fatalf("crush schema mismatch:\n%s", raw)
	}

	if raw := p2MustReadFile(t, kiloPath); !strings.Contains(raw, "keep kilo comment") || !strings.Contains(raw, `"local"`) || !strings.Contains(raw, `"environment"`) {
		t.Fatalf("kilo_cli JSONC/OpenCode schema mismatch:\n%s", raw)
	}
	if raw := p2MustReadFile(t, mimoPath); !strings.Contains(raw, "keep mimo comment") || !strings.Contains(raw, `"local"`) || !strings.Contains(raw, `"remote"`) {
		t.Fatalf("mimo_code JSONC/OpenCode schema mismatch:\n%s", raw)
	}

	ohPath, _, _ := MCPTargetPath("openharness", env)
	if raw := p2MustReadFile(t, ohPath); !strings.Contains(raw, `"mcp_servers"`) {
		t.Fatalf("openharness missing mcp_servers:\n%s", raw)
	}

	// Verify nanobot preserved sibling fields in tools and placed servers under tools.mcpServers
	var nanoObj map[string]any
	if err := json.Unmarshal([]byte(p2MustReadFile(t, nanobotPath)), &nanoObj); err != nil {
		t.Fatalf("nanobot invalid JSON: %v", err)
	}
	toolsObj, _ := nanoObj["tools"].(map[string]any)
	if toolsObj == nil || toolsObj["restrictToWorkspace"] != true {
		t.Fatalf("nanobot lost tools.restrictToWorkspace: %+v", nanoObj)
	}
	if execObj, _ := toolsObj["exec"].(map[string]any); execObj == nil {
		t.Fatalf("nanobot lost tools.exec: %+v", nanoObj)
	}
	nanoMCP, _ := toolsObj["mcpServers"].(map[string]any)
	if nanoMCP == nil || nanoMCP["fs"] == nil || nanoMCP["docs"] == nil {
		t.Fatalf("nanobot missing tools.mcpServers entries: %+v", nanoObj)
	}
	if rep := SyncMCPServerToAgent(httpSrv, "nanobot", env, false, snapDir, 5); !rep.Success {
		t.Fatalf("nanobot remove failed: %+v", rep)
	}
	if err := json.Unmarshal([]byte(p2MustReadFile(t, nanobotPath)), &nanoObj); err != nil {
		t.Fatalf("nanobot invalid JSON after remove: %v", err)
	}
	toolsObj, _ = nanoObj["tools"].(map[string]any)
	nanoMCP, _ = toolsObj["mcpServers"].(map[string]any)
	if _, exists := nanoMCP["docs"]; exists || toolsObj["restrictToWorkspace"] != true {
		t.Fatalf("nanobot remove failed to keep sibling tools fields or drop docs: %+v", nanoObj)
	}
	// Re-add docs for final import check
	_ = SyncMCPServerToAgent(httpSrv, "nanobot", env, true, snapDir, 5)

	// Verify forge wrote "disable": false
	if raw := p2MustReadFile(t, forgePath); !strings.Contains(raw, `"disable": false`) {
		t.Fatalf("forge missing disable:false:\n%s", raw)
	}

	// Verify cline_cli used Cline schema
	clineCLIPath, _, _ := MCPTargetPath("cline_cli", env)
	if raw := p2MustReadFile(t, clineCLIPath); !strings.Contains(raw, `"streamableHttp"`) || !strings.Contains(raw, `"disabled": false`) {
		t.Fatalf("cline_cli schema mismatch:\n%s", raw)
	}

	for _, p := range []string{jcodePath, codewhalePath} {
		if raw := p2MustReadFile(t, p); strings.Contains(raw, `"mcpServers"`) || !strings.Contains(raw, `"servers"`) {
			t.Fatalf("must preserve the original server map: %s", raw)
		}
	}

	// Verify trae_cli YAML used http_url for HTTP and url for SSE
	traeCLIPath, _, _ := MCPTargetPath("trae_cli", env)
	if raw := p2MustReadFile(t, traeCLIPath); !strings.Contains(raw, "mcp_servers:") || !strings.Contains(raw, "http_url:") || !strings.Contains(raw, "https://events.example.test/sse") {
		t.Fatalf("trae_cli YAML mismatch:\n%s", raw)
	}

	// Verify ImportAllMCPServers imports everything back cleanly
	postImport, err := ImportAllMCPServers([]envscan.Environment{env})
	if err != nil {
		t.Fatalf("post-import failed: %v", err)
	}
	postByID := map[string]appcfg.MCPServerConfig{}
	for _, s := range postImport {
		postByID[s.ID] = s
	}
	for _, srvID := range []string{"fs", "docs"} {
		s, ok := postByID[srvID]
		if !ok {
			t.Fatalf("post-import missing %q", srvID)
		}
		for _, ag := range targets {
			if !s.EnabledAgents[ag] {
				t.Fatalf("post-import %q missing enabled flag for %q", srvID, ag)
			}
		}
	}
	if ev, ok := postByID["events"]; !ok || !ev.EnabledAgents["trae_cli"] || ev.Transport != "sse" {
		t.Fatalf("trae_cli SSE import mismatch: %+v", ev)
	}
}

func TestCatalogDrivenDiscoverRuleFiles(t *testing.T) {
	t.Parallel()
	env := makeP2TestEnv(t, "win", envscan.KindWindows)

	// Windsurf file exists
	p2MustWriteFile(t, env.JoinHome(".codeium", "windsurf", "memories", "global_rules.md"), "# Windsurf rules\n")
	// Roo rules directory with .md and .mdc
	p2MustWriteFile(t, env.JoinHome(".roo", "rules", "01_style.md"), "# Roo style\n")
	p2MustWriteFile(t, env.JoinHome(".roo", "rules", "02_arch.mdc"), "# Roo arch\n")
	// Continue empty rules directory should emit global.md placeholder
	if err := os.MkdirAll(env.JoinHome(".continue", "rules"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Kimi config directory exists (even before AGENTS.md is created)
	if err := os.MkdirAll(env.JoinHome(".kimi-code"), 0o755); err != nil {
		t.Fatal(err)
	}
	// ZCode rule exists (must not duplicate between zcode and zcode_cli)
	p2MustWriteFile(t, env.JoinHome(".zcode", "AGENTS.md"), "# ZCode rules\n")

	discovered := DiscoverRuleFiles([]envscan.Environment{env})
	seenPaths := map[string]bool{}
	found := map[string]int{}
	hasGrok := false
	hasWindsurf := false
	hasKimi := false
	hasContinueDefault := false
	hasAider := false

	for _, rf := range discovered {
		pk := normalizedPathKey(rf.Path)
		if seenPaths[pk] {
			t.Fatalf("duplicate rule path emitted: %q (%+v)", rf.Path, rf)
		}
		seenPaths[pk] = true
		found[rf.AgentID]++

		switch rf.AgentID {
		case "grokbuild":
			hasGrok = true
			if rf.Exists || !strings.HasSuffix(filepath.ToSlash(rf.Path), "/.grok/AGENTS.md") {
				t.Fatalf("unexpected grokbuild rule: %+v", rf)
			}
		case "windsurf":
			hasWindsurf = rf.Exists && strings.Contains(rf.Content, "Windsurf rules")
		case "kimi":
			hasKimi = !rf.Exists && strings.HasSuffix(filepath.ToSlash(rf.Path), "/.kimi-code/AGENTS.md")
		case "continue":
			if filepath.Base(rf.Path) == "global.md" && !rf.Exists {
				hasContinueDefault = true
			}
		case "aider":
			hasAider = true
		}
	}

	if !hasGrok {
		t.Fatalf("expected TierCore grokbuild rule always emitted")
	}
	if !hasWindsurf {
		t.Fatalf("expected windsurf rule discovered")
	}
	if found["roo"] != 2 {
		t.Fatalf("expected 2 roo rule files (.md + .mdc), got %d", found["roo"])
	}
	if !hasContinueDefault {
		t.Fatalf("expected empty .continue/rules dir to emit global.md fallback")
	}
	if !hasKimi {
		t.Fatalf("expected kimi rule emitted when .kimi-code dir exists")
	}
	if found["zcode"] != 1 {
		t.Fatalf("expected zcode/zcode_cli deduped to 1 rule, got %d", found["zcode"])
	}
	if hasAider {
		t.Fatalf("aider .aider.conf.yml in home root should not be emitted when file does not exist")
	}

	// The Aider config contains credentials and must never be a rules source.
	p2MustWriteFile(t, env.JoinHome(".aider.conf.yml"), "model: gpt-5\n")
	discovered2 := DiscoverRuleFiles([]envscan.Environment{env})
	foundAiderAfter := false
	for _, rf := range discovered2 {
		if rf.AgentID == "aider" && rf.Exists {
			foundAiderAfter = true
		}
	}
	if foundAiderAfter {
		t.Fatalf("Aider credentials exposed as rules")
	}
}

func TestCatalogDrivenDiscoverAndCopySkills(t *testing.T) {
	t.Parallel()
	env := makeP2TestEnv(t, "win", envscan.KindWindows)

	// Verify SupportedSkillAgents stability & core order
	skillAgents := SupportedSkillAgents()
	wantPrefix := []string{"agents", "claude", "codex", "gemini", "antigravity", "kiro", "cursor", "grokbuild", "opencode"}
	if len(skillAgents) < len(wantPrefix) {
		t.Fatalf("SupportedSkillAgents() too short: %v", skillAgents)
	}
	for i, w := range wantPrefix {
		if skillAgents[i] != w {
			t.Fatalf("SupportedSkillAgents()[%d] = %q, want %q", i, skillAgents[i], w)
		}
	}
	skillAgentSet := map[string]bool{}
	for _, id := range skillAgents {
		if skillAgentSet[id] {
			t.Fatalf("duplicate skill agent %q in SupportedSkillAgents()", id)
		}
		skillAgentSet[id] = true
	}

	// Seed skills across core, modern antigravity/cursor, opencode, and Tier-2 catalog agents
	claudeSkill := env.JoinHome(".claude", "skills", "demo-skill")
	p2MustWriteFile(t, filepath.Join(claudeSkill, "SKILL.md"), "---\nname: demo-skill\ndescription: Demo\n---\n# Demo\n")
	p2MustWriteFile(t, env.JoinXDGConfig("opencode", "skills", "oc-skill", "SKILL.md"), "---\nname: oc-skill\n---\n# OpenCode\n")
	p2MustWriteFile(t, env.JoinHome(".gemini", "config", "skills", "agy-modern", "SKILL.md"), "---\nname: agy-modern\n---\n# Modern AGY\n")
	p2MustWriteFile(t, env.JoinHome(".cursor", "skills", "cur-modern", "SKILL.md"), "---\nname: cur-modern\n---\n# Modern Cursor\n")
	p2MustWriteFile(t, env.JoinHome(".kimi-code", "skills", "kimi-skill", "SKILL.md"), "---\nname: kimi-skill\n---\n# Kimi\n")

	// Also seed qwen_code and crush dynamically whenever present in registry.Catalog()
	dynamicAgents := []string{"qwen_code", "crush"}
	activeDynamic := make([]string, 0, len(dynamicAgents))
	for _, id := range dynamicAgents {
		spec, ok := registry.FindSpec(id)
		if !ok || strings.TrimSpace(spec.SkillsRelPath) == "" {
			continue
		}
		activeDynamic = append(activeDynamic, id)
		if !skillAgentSet[id] {
			t.Fatalf("SupportedSkillAgents() missing catalog skill agent %q", id)
		}
		root := resolveCatalogRelPath(env, spec.SkillsRelPath)
		p2MustWriteFile(t, filepath.Join(root, id+"-skill", "SKILL.md"), "---\nname: "+id+"-skill\n---\n# "+id+"\n")
	}

	discovered := DiscoverSkills([]envscan.Environment{env})
	byName := map[string]SkillEntry{}
	for _, sk := range discovered {
		byName[sk.Name] = sk
	}

	for name, wantAgent := range map[string]string{
		"demo-skill": "claude",
		"oc-skill":   "opencode",
		"agy-modern": "antigravity",
		"cur-modern": "cursor",
		"kimi-skill": "kimi",
	} {
		sk, ok := byName[name]
		if !ok || sk.AgentID != wantAgent {
			t.Fatalf("expected skill %q under agent %q, got ok=%v entry=%+v", name, wantAgent, ok, sk)
		}
	}
	for _, id := range activeDynamic {
		name := id + "-skill"
		if sk, ok := byName[name]; !ok || sk.AgentID != id {
			t.Fatalf("expected dynamic catalog skill %q under %q, got ok=%v entry=%+v", name, id, ok, sk)
		}
	}

	// Copy demo-skill from claude to opencode and kimi (and qwen_code/crush when in catalog)
	srcSkill := byName["demo-skill"]
	ocCopied, err := CopySkillToAgent(srcSkill, "opencode", env)
	if err != nil {
		t.Fatalf("CopySkillToAgent(opencode) failed: %v", err)
	}
	if want := env.JoinXDGConfig("opencode", "skills", "demo-skill"); ocCopied != want {
		t.Fatalf("opencode copied dir = %q, want %q", ocCopied, want)
	}
	if err := DeleteSkillDir(SkillEntry{DirPath: ocCopied}, env); err != nil {
		t.Fatalf("DeleteSkillDir(opencode) failed: %v", err)
	}

	for _, id := range activeDynamic {
		spec, _ := registry.FindSpec(id)
		copied, cErr := CopySkillToAgent(srcSkill, id, env)
		if cErr != nil {
			t.Fatalf("CopySkillToAgent(%s) failed: %v", id, cErr)
		}
		want := filepath.Join(resolveCatalogRelPath(env, spec.SkillsRelPath), "demo-skill")
		if copied != want {
			t.Fatalf("CopySkillToAgent(%s) = %q, want %q", id, copied, want)
		}
	}
}
