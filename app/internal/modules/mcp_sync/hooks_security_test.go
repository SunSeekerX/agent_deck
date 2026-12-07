package syncmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

func makeP2TestEnv(t *testing.T, id string, kind envscan.Kind) envscan.Environment {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	appData := filepath.Join(root, "appdata")
	localAppData := filepath.Join(root, "localappdata")
	xdgCfg := filepath.Join(home, ".config")
	for _, d := range []string{home, appData, localAppData, xdgCfg} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	return envscan.Environment{
		ID:              id,
		Kind:            kind,
		Label:           id,
		HomeDir:         home,
		AppDataDir:      appData,
		LocalAppDataDir: localAppData,
		XDGConfigDir:    xdgCfg,
		IsPrimary:       kind == envscan.KindWindows,
	}
}

func TestP2SupportedMCPAgentsAnd25Paths(t *testing.T) {
	agents := SupportedMCPAgents()
	if len(agents) < 25 {
		t.Fatalf("expected at least 25 supported MCP agents, got %d: %v", len(agents), agents)
	}
	required := []string{
		"claude", "claude_desktop", "codex", "gemini", "grokbuild", "opencode", "cursor", "kiro", "antigravity",
		"copilot", "vscode_copilot", "cline", "roo", "kilocode", "windsurf", "zed", "hermes",
		"omp", "kimi", "openclaw", "goose", "continue", "workbuddy", "codebuddy", "zcode",
	}
	seen := make(map[string]bool, len(agents))
	for _, id := range agents {
		seen[id] = true
	}
	for _, id := range required {
		if !seen[id] {
			t.Fatalf("missing required MCP agent %q in SupportedMCPAgents()", id)
		}
	}

	winEnv := makeP2TestEnv(t, "windows", envscan.KindWindows)
	for _, id := range required {
		p, format, ok := MCPTargetPath(id, winEnv)
		if !ok || strings.TrimSpace(p) == "" {
			t.Fatalf("MCPTargetPath(%q) failed on windows env", id)
		}
		if format == "" {
			t.Fatalf("MCPTargetPath(%q) returned empty format", id)
		}
	}

	wslEnv := makeP2TestEnv(t, "wsl:Ubuntu", envscan.KindWSL)
	for _, id := range []string{"claude", "codex", "copilot", "windsurf", "zed", "hermes", "omp", "kimi", "openclaw", "goose", "continue", "workbuddy", "codebuddy", "zcode"} {
		p, _, ok := MCPTargetPath(id, wslEnv)
		if !ok || strings.TrimSpace(p) == "" {
			t.Fatalf("MCPTargetPath(%q) failed on WSL env", id)
		}
	}

	snapDir := filepath.Join(t.TempDir(), "snapshots")

	// 1. 验证 JSONC 注释保真（vscode_copilot + zed）
	vsPath, _, _ := MCPTargetPath("vscode_copilot", winEnv)
	p2MustWriteFile(t, vsPath, "{\n  // keep vscode comment\n  \"inputs\": []\n}\n")
	zedPath, _, _ := MCPTargetPath("zed", winEnv)
	p2MustWriteFile(t, zedPath, "{\n  // keep zed comment\n  \"theme\": \"One Dark\"\n}\n")

	// 2. 验证 YAML 注释保真与扩展保留（hermes + goose + continue）
	hermesPath, _, _ := MCPTargetPath("hermes", winEnv)
	p2MustWriteFile(t, hermesPath, "# hermes top comment\nmodel: claude-sonnet-4\n")
	goosePath, _, _ := MCPTargetPath("goose", winEnv)
	p2MustWriteFile(t, goosePath, "# goose config\nGOOSE_PROVIDER: anthropic\nextensions:\n  developer:\n    type: builtin\n    enabled: true\n")
	contPath, _, _ := MCPTargetPath("continue", winEnv)
	p2MustWriteFile(t, contPath, "# continue config\nname: dev\nmodels:\n  - name: default\n")

	stdioSrv := appcfg.MCPServerConfig{
		ID:        "filesystem",
		Name:      "filesystem",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
		Env:       map[string]string{"NODE_ENV": "production"},
	}
	httpSrv := appcfg.MCPServerConfig{
		ID:        "context7",
		Name:      "context7",
		Transport: "http",
		URL:       "https://mcp.context7.com/mcp",
		Headers:   map[string]string{"Authorization": "Bearer test-token"},
	}

	newAgents := []string{
		"copilot", "vscode_copilot", "cline", "roo", "kilocode", "windsurf", "zed",
		"hermes", "omp", "kimi", "openclaw", "goose", "continue", "workbuddy", "codebuddy", "zcode",
	}
	for _, ag := range newAgents {
		rep1 := SyncMCPServerToAgent(stdioSrv, ag, winEnv, true, snapDir, 5)
		if !rep1.Success {
			t.Fatalf("SyncMCPServerToAgent(stdio, %s) failed: %s", ag, rep1.Error)
		}
		rep2 := SyncMCPServerToAgent(httpSrv, ag, winEnv, true, snapDir, 5)
		if !rep2.Success {
			t.Fatalf("SyncMCPServerToAgent(http, %s) failed: %s", ag, rep2.Error)
		}
	}

	// 检查各配置文件注释与无关字段未被破坏
	if raw := p2MustReadFile(t, vsPath); !strings.Contains(raw, "keep vscode comment") || !strings.Contains(raw, `"servers"`) {
		t.Fatalf("vscode_copilot config lost comment or servers key:\n%s", raw)
	}
	if raw := p2MustReadFile(t, zedPath); !strings.Contains(raw, "keep zed comment") || !strings.Contains(raw, `"context_servers"`) {
		t.Fatalf("zed config lost comment or context_servers key:\n%s", raw)
	}
	if raw := p2MustReadFile(t, hermesPath); !strings.Contains(raw, "hermes top comment") || !strings.Contains(raw, "claude-sonnet-4") {
		t.Fatalf("hermes YAML lost comment or unrelated model key:\n%s", raw)
	}
	if raw := p2MustReadFile(t, goosePath); !strings.Contains(raw, "goose config") || !strings.Contains(raw, "developer:") || !strings.Contains(raw, "streamable_http") {
		t.Fatalf("goose YAML lost comment/builtin extension or streamable_http:\n%s", raw)
	}
	if raw := p2MustReadFile(t, contPath); !strings.Contains(raw, "continue config") || !strings.Contains(raw, "models:") {
		t.Fatalf("continue YAML lost comment or models key:\n%s", raw)
	}
	if wsPath, _, _ := MCPTargetPath("windsurf", winEnv); !strings.Contains(p2MustReadFile(t, wsPath), `"serverUrl"`) {
		t.Fatalf("windsurf config missing serverUrl for HTTP transport")
	}

	// 验证 ImportAllMCPServers 可全部反向解析并合并 EnabledAgents
	imported, err := ImportAllMCPServers([]envscan.Environment{winEnv})
	if err != nil {
		t.Fatalf("ImportAllMCPServers returned error: %v", err)
	}
	byID := map[string]appcfg.MCPServerConfig{}
	for _, s := range imported {
		byID[s.ID] = s
	}
	for _, srvID := range []string{"filesystem", "context7"} {
		srv, ok := byID[srvID]
		if !ok {
			t.Fatalf("expected imported MCP %q", srvID)
		}
		for _, ag := range newAgents {
			if !srv.EnabledAgents[ag] {
				t.Fatalf("imported MCP %q missing enabled flag for agent %q", srvID, ag)
			}
		}
	}

	// 验证移除（disabled）对 YAML 与 JSONC 均安全删除且不删无关键
	for _, ag := range []string{"vscode_copilot", "zed", "hermes", "goose", "continue"} {
		rep := SyncMCPServerToAgent(httpSrv, ag, winEnv, false, snapDir, 5)
		if !rep.Success {
			t.Fatalf("remove MCP from %s failed: %s", ag, rep.Error)
		}
	}
	if raw := p2MustReadFile(t, goosePath); strings.Contains(raw, "context7") || !strings.Contains(raw, "developer:") {
		t.Fatalf("goose remove should drop context7 and keep developer:\n%s", raw)
	}
}

func TestP2ParseMCPJSONSnippet(t *testing.T) {
	// 1. mcpServers 包装 + Markdown 代码块 + 注释
	snippet1 := "```json\n{\n  // comment\n  \"mcpServers\": {\n    \"github\": {\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@modelcontextprotocol/server-github\"],\n      \"env\": {\"GITHUB_PERSONAL_ACCESS_TOKEN\": \"ghp_demo\"}\n    }\n  }\n}\n```"
	list1, err := ParseMCPJSONSnippet(snippet1)
	if err != nil || len(list1) != 1 || list1[0].ID != "github" || list1[0].Command != "npx" {
		t.Fatalf("snippet1 parse mismatch: list=%+v err=%v", list1, err)
	}

	// 2. VS Code servers 包装
	snippet2 := `{"servers":{"docs":{"type":"http","url":"https://docs.example.com/mcp","headers":{"Authorization":"Bearer abc"}}}}`
	list2, err := ParseMCPJSONSnippet(snippet2)
	if err != nil || len(list2) != 1 || list2[0].Transport != "http" || list2[0].URL != "https://docs.example.com/mcp" {
		t.Fatalf("snippet2 parse mismatch: list=%+v err=%v", list2, err)
	}

	// 3. OpenCode mcp 包装
	snippet3 := `{"mcp":{"local_fs":{"type":"local","command":["npx","-y","@modelcontextprotocol/server-filesystem","."],"enabled":true}}}`
	list3, err := ParseMCPJSONSnippet(snippet3)
	if err != nil || len(list3) != 1 || list3[0].Command != "npx" || len(list3[0].Args) != 3 {
		t.Fatalf("snippet3 parse mismatch: list=%+v err=%v", list3, err)
	}

	// 4. 单条对象自动推断名称
	snippet4 := `{"command":"npx","args":["-y","@upstash/context7-mcp@latest"]}`
	list4, err := ParseMCPJSONSnippet(snippet4)
	if err != nil || len(list4) != 1 || list4[0].ID != "context7" {
		t.Fatalf("snippet4 parse mismatch: list=%+v err=%v", list4, err)
	}

	// 5. 非法或空片段拒绝
	if _, err := ParseMCPJSONSnippet("   "); err == nil {
		t.Fatalf("expected error for empty snippet")
	}
	if _, err := ParseMCPJSONSnippet(`{"hello": "world"}`); err == nil {
		t.Fatalf("expected error for non-MCP JSON object")
	}
}

func TestP2BuiltinMCPTemplatesAndSmartMerge(t *testing.T) {
	tpls := BuiltinMCPTemplates()
	if len(tpls) != 8 {
		t.Fatalf("expected 8 builtin MCP templates, got %d", len(tpls))
	}
	for _, tpl := range tpls {
		if tpl.ID == "" || tpl.Name == "" || tpl.DescKey == "" || tpl.Server.Command == "" {
			t.Fatalf("invalid builtin template: %+v", tpl)
		}
	}

	existing := []appcfg.MCPServerConfig{
		{
			ID:            "custom_only",
			Name:          "custom_only",
			Transport:     "http",
			URL:           "https://internal.example.com/mcp",
			EnabledAgents: map[string]bool{"claude": true},
		},
		{
			ID:            "filesystem",
			Name:          "filesystem",
			Transport:     "stdio",
			Command:       "npx",
			EnabledAgents: map[string]bool{"claude": true},
		},
	}
	incoming := []appcfg.MCPServerConfig{
		{
			ID:            "filesystem",
			Name:          "filesystem",
			Transport:     "stdio",
			Command:       "npx",
			Args:          []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
			EnabledAgents: map[string]bool{"codex": true},
		},
		{
			ID:            "fetch",
			Name:          "fetch",
			Transport:     "stdio",
			Command:       "uvx",
			Args:          []string{"mcp-server-fetch"},
			EnabledAgents: map[string]bool{"cursor": true},
		},
	}

	merged, added, updated := MergeMCPServers(existing, incoming)
	if added != 1 || updated != 1 || len(merged) != 3 {
		t.Fatalf("MergeMCPServers unexpected counts: added=%d updated=%d len=%d", added, updated, len(merged))
	}
	foundCustom := false
	for _, s := range merged {
		if s.ID == "custom_only" {
			foundCustom = true
		}
		if s.ID == "filesystem" {
			if !s.EnabledAgents["claude"] || !s.EnabledAgents["codex"] || len(s.Args) != 3 {
				t.Fatalf("merged filesystem lost agent flags or backfilled args: %+v", s)
			}
		}
	}
	if !foundCustom {
		t.Fatalf("MergeMCPServers dropped existing custom_only server")
	}
}

func TestP2AuditMCPServerHTTPAndTokenWarning(t *testing.T) {
	// 1. 普通 JSON-RPC HTTP 端点 + 自定义认证 Header + Session ID
	srvSmall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "secret-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		method, _ := req["method"].(string)
		w.Header().Set("Mcp-Session-Id", "sess-ok-1")
		switch method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"mock-mcp","version":"1.2.0"}}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if r.Header.Get("Mcp-Session-Id") != "sess-ok-1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"read_file\",\"description\":\"Read file content\",\"inputSchema\":{\"type\":\"object\",\"properties\":{\"path\":{\"type\":\"string\"}}}},{\"name\":\"list_dir\",\"description\":\"List directory entries\",\"inputSchema\":{\"type\":\"object\"}}]}}\n\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srvSmall.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	resSmall := AuditMCPServer(ctx, appcfg.MCPServerConfig{
		ID:        "mock_small",
		Name:      "mock_small",
		Transport: "http",
		URL:       srvSmall.URL,
		Headers:   map[string]string{"X-API-Key": "secret-123"},
	})
	if !resSmall.Reachable || resSmall.ToolCount != 2 || resSmall.HighContextWarning || resSmall.EstimatedContextTokens <= 0 {
		t.Fatalf("unexpected small audit result: %+v", resSmall)
	}
	if resSmall.ServerInfo != "mock-mcp 1.2.0" {
		t.Fatalf("expected serverInfo mock-mcp 1.2.0, got %q", resSmall.ServerInfo)
	}

	// 2. 高上下文占用告警端点（> 2000 tokens）
	largeTools := make([]map[string]any, 0, 28)
	longDesc := strings.Repeat("Detailed tool parameter guidance for complex database schema and query planning. ", 5)
	for i := 0; i < 28; i++ {
		largeTools = append(largeTools, map[string]any{
			"name":        fmt.Sprintf("heavy_tool_%02d", i),
			"description": longDesc,
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":   map[string]any{"type": "string", "description": "SQL query string"},
					"options": map[string]any{"type": "object", "description": "Execution options"},
				},
			},
		})
	}
	toolsPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"result":  map[string]any{"tools": largeTools},
	})
	srvHeavy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req["method"] == "initialize" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`))
			return
		}
		if req["method"] == "tools/list" {
			_, _ = w.Write(toolsPayload)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srvHeavy.Close()

	resHeavy := AuditMCPServer(ctx, appcfg.MCPServerConfig{
		ID:        "mock_heavy",
		Name:      "mock_heavy",
		Transport: "http",
		URL:       srvHeavy.URL,
	})
	if !resHeavy.Reachable || resHeavy.ToolCount != 28 || !resHeavy.HighContextWarning || resHeavy.EstimatedContextTokens <= HighContextTokensThreshold {
		t.Fatalf("expected high context warning (> %d tokens), got: %+v", HighContextTokensThreshold, resHeavy)
	}

	// 3. 失败端点返回不可达与错误信息
	srvFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("internal boom"))
	}))
	defer srvFail.Close()

	resFail := AuditMCPServer(ctx, appcfg.MCPServerConfig{
		ID:        "mock_fail",
		Name:      "mock_fail",
		Transport: "http",
		URL:       srvFail.URL,
	})
	if resFail.Reachable || resFail.Error == "" {
		t.Fatalf("expected unreachable audit error, got: %+v", resFail)
	}
}

func TestP2ProjectAssetsAndSkillLifecycle(t *testing.T) {
	projectDir := t.TempDir()
	p2MustWriteFile(t, filepath.Join(projectDir, "CLAUDE.md"), "# Existing Claude Rules\n")
	p2MustWriteFile(t, filepath.Join(projectDir, ".cursor", "rules", "style.mdc"), "---\ndescription: Style\n---\n# Style\n")
	p2MustWriteFile(t, filepath.Join(projectDir, ".claude", "skills", "code_review", "SKILL.md"), "---\nname: Code Review\ndescription: Review diffs\n---\n# Review\n")

	rep := DiscoverProjectAssets(projectDir)
	if rep.RuleCount != 2 || rep.SkillCount != 1 || rep.HasMCPConfig {
		t.Fatalf("DiscoverProjectAssets unexpected summary: %+v", rep)
	}

	// 创建缺失的 .mcp.json 与 AGENTS.md 模板
	mcpPath, err := CreateProjectAssetTemplate(projectDir, ".mcp.json", "", 5)
	if err != nil {
		t.Fatalf("CreateProjectAssetTemplate(.mcp.json): %v", err)
	}
	if err := formats.Validate(formats.FormatJSON, p2MustReadFile(t, mcpPath)); err != nil {
		t.Fatalf("created .mcp.json invalid JSON: %v", err)
	}
	if _, err := CreateProjectAssetTemplate(projectDir, "CLAUDE.md", "", 5); err == nil {
		t.Fatalf("expected error refusing to overwrite existing CLAUDE.md")
	}
	if _, err := CreateProjectAssetTemplate(projectDir, "../escape.md", "", 5); err == nil {
		t.Fatalf("expected error rejecting path traversal")
	}

	// 新建 Skill -> 分发到另一 Agent -> 删除 Skill
	env := makeP2TestEnv(t, "windows", envscan.KindWindows)
	skillMD, err := CreateSkillFile("agents", env, "release_check", "Release Check", "Verify build before release", "# Checklist\n- Run tests")
	if err != nil {
		t.Fatalf("CreateSkillFile failed: %v", err)
	}
	if !fileExists(skillMD) {
		t.Fatalf("expected created SKILL.md at %s", skillMD)
	}

	discovered := DiscoverSkills([]envscan.Environment{env})
	if len(discovered) != 1 || discovered[0].Name != "Release Check" {
		t.Fatalf("DiscoverSkills expected Release Check, got %+v", discovered)
	}

	dstDir, mode, err := DistributeSkillViaLink(discovered[0], "claude", env, true)
	if err != nil {
		t.Fatalf("DistributeSkillViaLink failed: %v", err)
	}
	if mode != "symlink" && mode != "copy" {
		t.Fatalf("unexpected distribute mode: %q", mode)
	}
	if !dirExists(dstDir) {
		t.Fatalf("expected distributed skill dir at %s", dstDir)
	}

	// 删除分发到 claude 的副本/链接，必须不影响 ~/.agents/skills 中的 SSOT 源目录
	distributedSkills := DiscoverSkills([]envscan.Environment{env})
	var claudeSkill *SkillEntry
	for i := range distributedSkills {
		if distributedSkills[i].AgentID == "claude" {
			cp := distributedSkills[i]
			claudeSkill = &cp
			break
		}
	}
	if claudeSkill == nil {
		t.Fatalf("expected distributed claude skill in DiscoverSkills")
	}
	if err := DeleteSkillDir(*claudeSkill, env); err != nil {
		t.Fatalf("DeleteSkillDir(claude copy/symlink) failed: %v", err)
	}
	if !fileExists(skillMD) {
		t.Fatalf("deleting distributed skill must not delete SSOT source %s", skillMD)
	}

	// 验证内置 .system 只读技能禁止删除
	sysSkillDir := filepath.Join(env.HomeDir, ".codex", "skills", ".system", "builtin_demo")
	p2MustWriteFile(t, filepath.Join(sysSkillDir, "SKILL.md"), "---\nname: Builtin\n---\n")
	if err := DeleteSkillDir(SkillEntry{DirPath: sysSkillDir, ReadOnly: true}, env); err == nil {
		t.Fatalf("expected DeleteSkillDir to reject .system built-in skill")
	}
}

func TestP2ClaudeHooksPermissionsAndCodexSecurityWithRollback(t *testing.T) {
	env := makeP2TestEnv(t, "windows", envscan.KindWindows)
	snapDir := filepath.Join(t.TempDir(), "snapshots")

	// 1. Claude settings.json 保留其他字段 + 预设应用 + 快照回滚
	claudePath := ClaudeSettingsPath(env, "")
	origClaude := "{\n  \"model\": \"claude-sonnet-4-5\",\n  \"theme\": \"dark\",\n  \"env\": {\n    \"ANTHROPIC_MODEL\": \"claude-sonnet-4-5\"\n  },\n  \"permissions\": {\n    \"defaultMode\": \"default\",\n    \"allow\": [\"Read\"]\n  },\n  \"hooks\": {\n    \"CustomHookEvent\": [\n      {\n        \"matcher\": \"Custom\",\n        \"hooks\": [{\"type\": \"command\", \"command\": \"echo custom\"}]\n      }\n    ]\n  }\n}\n"
	p2MustWriteFile(t, claudePath, origClaude)

	cfg, err := LoadClaudeSecurityConfig(claudePath)
	if err != nil {
		t.Fatalf("LoadClaudeSecurityConfig failed: %v", err)
	}
	if !cfg.Exists || len(cfg.Permissions.Allow) != 1 || cfg.Permissions.Allow[0] != "Read" {
		t.Fatalf("unexpected loaded claude security config: %+v", cfg)
	}

	var changed bool
	cfg, changed = ApplySecurityPresetToClaude(cfg, "danger_command_guard")
	if !changed || len(cfg.Permissions.Deny) < 5 {
		t.Fatalf("danger_command_guard preset did not add deny rules: %+v", cfg.Permissions.Deny)
	}
	// 再次应用必须幂等
	if _, again := ApplySecurityPresetToClaude(cfg, "danger_command_guard"); again {
		t.Fatalf("expected danger_command_guard preset to be idempotent")
	}
	cfg, _ = ApplySecurityPresetToClaude(cfg, "auto_format_on_edit")
	cfg, _ = ApplySecurityPresetToClaude(cfg, "agentdeck_radar_notify")
	AddClaudePermissionRule(&cfg, "ask", "Bash(git push *)")

	rep, err := SaveClaudeSecurityConfig(claudePath, cfg, snapDir, 10)
	if err != nil || !rep.Success || rep.SnapshotPath == "" {
		t.Fatalf("SaveClaudeSecurityConfig failed: rep=%+v err=%v", rep, err)
	}

	// 验证所有无关顶层字段、permissions.defaultMode 与 CustomHookEvent 均完整保留
	savedObj, err := formats.ParseJSONObject(p2MustReadFile(t, claudePath))
	if err != nil {
		t.Fatalf("saved claude settings invalid JSON: %v", err)
	}
	if savedObj["model"] != "claude-sonnet-4-5" || savedObj["theme"] != "dark" {
		t.Fatalf("unrelated top-level keys lost: %+v", savedObj)
	}
	permObj, _ := savedObj["permissions"].(map[string]any)
	if permObj["defaultMode"] != "default" {
		t.Fatalf("permissions.defaultMode lost: %+v", permObj)
	}
	hooksObj, _ := savedObj["hooks"].(map[string]any)
	if _, hasCustom := hooksObj["CustomHookEvent"]; !hasCustom {
		t.Fatalf("CustomHookEvent lost in hooks: %+v", hooksObj)
	}
	if _, hasNotify := hooksObj["Notification"]; !hasNotify {
		t.Fatalf("expected Notification hook from radar preset")
	}
	if _, hasStop := hooksObj["Stop"]; !hasStop {
		t.Fatalf("expected Stop hook from radar preset")
	}

	// 快照回滚恢复原始文件
	if err := appcfg.RestoreSnapshot(snapDir, "claude", rep.SnapshotPath, claudePath, 10); err != nil {
		t.Fatalf("RestoreSnapshot(claude) failed: %v", err)
	}
	if got := p2MustReadFile(t, claudePath); got != origClaude {
		t.Fatalf("claude rollback mismatch:\ngot:\n%s\nwant:\n%s", got, origClaude)
	}

	// 2. Codex config.toml 注释与无关节保真 + 快照回滚
	codexPath := CodexConfigPath(env)
	origCodex := "# Codex user comment\nmodel = \"gpt-5.4\"\n\n[mcp_servers.filesystem]\ncommand = \"npx\"\nargs = [\"-y\", \"@modelcontextprotocol/server-filesystem\", \".\"]\n"
	p2MustWriteFile(t, codexPath, origCodex)

	codexCfg, err := LoadCodexSecurityConfig(codexPath)
	if err != nil || !codexCfg.Exists {
		t.Fatalf("LoadCodexSecurityConfig failed: cfg=%+v err=%v", codexCfg, err)
	}
	codexCfg, changed = ApplySecurityPresetToCodex(codexCfg, "codex_safe_workspace")
	if !changed || codexCfg.ApprovalPolicy != "on-request" || codexCfg.SandboxMode != "workspace-write" {
		t.Fatalf("codex preset failed: %+v", codexCfg)
	}
	codexRep, err := SaveCodexSecurityConfig(codexPath, codexCfg, snapDir, 10)
	if err != nil || !codexRep.Success || codexRep.SnapshotPath == "" {
		t.Fatalf("SaveCodexSecurityConfig failed: rep=%+v err=%v", codexRep, err)
	}
	savedCodex := p2MustReadFile(t, codexPath)
	if !strings.Contains(savedCodex, "# Codex user comment") ||
		!strings.Contains(savedCodex, "[mcp_servers.filesystem]") ||
		!strings.Contains(savedCodex, `approval_policy = "on-request"`) ||
		!strings.Contains(savedCodex, `sandbox_mode = "workspace-write"`) {
		t.Fatalf("saved codex config lost comments/tables or missing keys:\n%s", savedCodex)
	}

	if err := appcfg.RestoreSnapshot(snapDir, "codex", codexRep.SnapshotPath, codexPath, 10); err != nil {
		t.Fatalf("RestoreSnapshot(codex) failed: %v", err)
	}
	if got := p2MustReadFile(t, codexPath); got != origCodex {
		t.Fatalf("codex rollback mismatch:\ngot:\n%s\nwant:\n%s", got, origCodex)
	}

	// 3. 损坏 JSON 拒绝静默覆盖
	corruptPath := filepath.Join(t.TempDir(), "corrupt_settings.json")
	p2MustWriteFile(t, corruptPath, "{ broken json")
	if _, err := SaveClaudeSecurityConfig(corruptPath, cfg, snapDir, 5); err == nil {
		t.Fatalf("expected SaveClaudeSecurityConfig to refuse overwriting corrupt JSON")
	}
	if got := p2MustReadFile(t, corruptPath); got != "{ broken json" {
		t.Fatalf("corrupt JSON file should remain untouched")
	}
}

func TestCodexSecurityWindowsSandboxRoundTripAndValidation(t *testing.T) {
	snapDir := filepath.Join(t.TempDir(), "snapshots")
	codexPath := filepath.Join(t.TempDir(), ".codex", "config.toml")
	orig := strings.Join([]string{
		`# keep comment`,
		`approval_policy = "on-request"`,
		`sandbox_mode = "workspace-write"`,
		``,
		`[windows]`,
		`sandbox = "elevated"`,
		``,
		`[mcp_servers.fs]`,
		`command = "npx"`,
		``,
	}, "\n")
	p2MustWriteFile(t, codexPath, orig)

	loaded, err := LoadCodexSecurityConfig(codexPath)
	if err != nil {
		t.Fatalf("LoadCodexSecurityConfig failed: %v", err)
	}
	if loaded.WindowsSandbox != "elevated" {
		t.Fatalf("expected WindowsSandbox=elevated, got %q", loaded.WindowsSandbox)
	}

	// 1. 切换为 unelevated 保留注释与其余节
	loaded.WindowsSandbox = "unelevated"
	rep, err := SaveCodexSecurityConfig(codexPath, loaded, snapDir, 10)
	if err != nil || !rep.Success {
		t.Fatalf("SaveCodexSecurityConfig(unelevated) failed: rep=%+v err=%v", rep, err)
	}
	saved := p2MustReadFile(t, codexPath)
	if !strings.Contains(saved, "# keep comment") ||
		!strings.Contains(saved, "[mcp_servers.fs]") ||
		!strings.Contains(saved, `sandbox = "unelevated"`) {
		t.Fatalf("unexpected saved config:\n%s", saved)
	}

	// 2. 兼容官方企业托管值 mxc
	loaded.WindowsSandbox = "mxc"
	if rep, err := SaveCodexSecurityConfig(codexPath, loaded, snapDir, 10); err != nil || !rep.Success {
		t.Fatalf("SaveCodexSecurityConfig(mxc) failed: rep=%+v err=%v", rep, err)
	}

	// 3. 置空删除 [windows].sandbox
	loaded.WindowsSandbox = ""
	if rep, err := SaveCodexSecurityConfig(codexPath, loaded, snapDir, 10); err != nil || !rep.Success {
		t.Fatalf("SaveCodexSecurityConfig(default) failed: rep=%+v err=%v", rep, err)
	}
	reloaded, err := LoadCodexSecurityConfig(codexPath)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if reloaded.WindowsSandbox != "" {
		t.Fatalf("expected cleared WindowsSandbox, got %q", reloaded.WindowsSandbox)
	}

	// 4. 非法值直接拒绝且不覆写文件
	beforeInvalid := p2MustReadFile(t, codexPath)
	reloaded.WindowsSandbox = "invalid-mode"
	if _, err := SaveCodexSecurityConfig(codexPath, reloaded, snapDir, 10); err == nil {
		t.Fatalf("expected invalid [windows].sandbox to fail validation")
	}
	if after := p2MustReadFile(t, codexPath); after != beforeInvalid {
		t.Fatalf("invalid save should not modify file")
	}
}

func TestClaudeSecuritySavePreservesAllHookTypesAndExtraFields(t *testing.T) {
	snapDir := filepath.Join(t.TempDir(), "snapshots")
	claudePath := filepath.Join(t.TempDir(), ".claude", "settings.json")

	origSettings := `{
  "model": "claude-sonnet-4-5",
  "permissions": {
    "defaultMode": "default",
    "allow": ["Read"]
  },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "matcherMeta": "keep-me",
        "hooks": [
          {
            "type": "command",
            "command": "echo guard",
            "async": true,
            "statusMessage": "Running...",
            "timeout": 12,
            "once": true
          },
          {
            "type": "http",
            "url": "http://127.0.0.1:9999/hook",
            "headers": {
              "X-Test": "1"
            },
            "allowedEnvVars": ["HOOK_TOKEN"]
          }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "Edit|Write",
        "hooks": [
          {
            "type": "prompt",
            "prompt": "Check diff",
            "model": "haiku"
          },
          {
            "type": "agent",
            "prompt": "Verify tests"
          }
        ]
      }
    ]
  }
}
`
	p2MustWriteFile(t, claudePath, origSettings)

	// 加载时不得丢弃 prompt / agent / http 等非 command Hook
	cfg, err := LoadClaudeSecurityConfig(claudePath)
	if err != nil {
		t.Fatalf("LoadClaudeSecurityConfig failed: %v", err)
	}
	if len(cfg.Hooks["PreToolUse"]) != 1 || len(cfg.Hooks["PreToolUse"][0].Hooks) != 2 {
		t.Fatalf("expected 2 PreToolUse hooks (command + http), got %+v", cfg.Hooks["PreToolUse"])
	}
	if len(cfg.Hooks["PostToolUse"]) != 1 || len(cfg.Hooks["PostToolUse"][0].Hooks) != 2 {
		t.Fatalf("expected 2 PostToolUse hooks (prompt + agent), got %+v", cfg.Hooks["PostToolUse"])
	}

	assertAllOriginalHooksIntact := func(t *testing.T, hooksObj map[string]any, wantPreCount int) {
		t.Helper()
		preList, _ := hooksObj["PreToolUse"].([]any)
		if len(preList) != 1 {
			t.Fatalf("PreToolUse matcher count mismatch: %+v", preList)
		}
		preMatcher, _ := preList[0].(map[string]any)
		if preMatcher["matcher"] != "Bash" || preMatcher["matcherMeta"] != "keep-me" {
			t.Fatalf("PreToolUse matcher or extra metadata lost: %+v", preMatcher)
		}
		preHooks, _ := preMatcher["hooks"].([]any)
		if len(preHooks) != wantPreCount {
			t.Fatalf("PreToolUse hook count=%d, want %d: %+v", len(preHooks), wantPreCount, preHooks)
		}

		cmdHook, _ := preHooks[0].(map[string]any)
		if cmdHook["type"] != "command" || cmdHook["command"] != "echo guard" ||
			cmdHook["async"] != true || cmdHook["statusMessage"] != "Running..." ||
			cmdHook["once"] != true || cmdHook["timeout"] != float64(12) {
			t.Fatalf("command hook extra fields lost/mutated: %+v", cmdHook)
		}

		httpHook, _ := preHooks[1].(map[string]any)
		if httpHook["type"] != "http" || httpHook["url"] != "http://127.0.0.1:9999/hook" {
			t.Fatalf("http hook lost/mutated: %+v", httpHook)
		}
		hdrs, _ := httpHook["headers"].(map[string]any)
		if hdrs["X-Test"] != "1" {
			t.Fatalf("http hook headers lost: %+v", httpHook)
		}
		allowedEnv, _ := httpHook["allowedEnvVars"].([]any)
		if !reflect.DeepEqual(allowedEnv, []any{"HOOK_TOKEN"}) {
			t.Fatalf("http hook allowedEnvVars lost: %+v", httpHook)
		}

		postList, _ := hooksObj["PostToolUse"].([]any)
		if len(postList) != 1 {
			t.Fatalf("PostToolUse matcher count mismatch: %+v", postList)
		}
		postMatcher, _ := postList[0].(map[string]any)
		postHooks, _ := postMatcher["hooks"].([]any)
		if len(postHooks) != 2 {
			t.Fatalf("PostToolUse hook count=%d, want 2: %+v", len(postHooks), postHooks)
		}
		promptHook, _ := postHooks[0].(map[string]any)
		if promptHook["type"] != "prompt" || promptHook["prompt"] != "Check diff" || promptHook["model"] != "haiku" {
			t.Fatalf("prompt hook lost/mutated: %+v", promptHook)
		}
		agentHook, _ := postHooks[1].(map[string]any)
		if agentHook["type"] != "agent" || agentHook["prompt"] != "Verify tests" {
			t.Fatalf("agent hook lost/mutated: %+v", agentHook)
		}
	}

	// 场景 A：仅修改 permissions.allow / deny 后保存（模拟 UI 浅拷贝 matcher 路径同样保真）
	uiClone := ClaudeSecurityConfig{
		Path:   cfg.Path,
		Exists: cfg.Exists,
		Permissions: ClaudePermissions{
			Allow: append([]string{}, cfg.Permissions.Allow...),
			Ask:   append([]string{}, cfg.Permissions.Ask...),
			Deny:  append([]string{}, cfg.Permissions.Deny...),
		},
		Hooks: make(map[string][]ClaudeHookMatcher, len(cfg.Hooks)),
	}
	for ev, ms := range cfg.Hooks {
		cp := make([]ClaudeHookMatcher, len(ms))
		for i, m := range ms {
			cp[i] = ClaudeHookMatcher{
				Matcher: m.Matcher,
				Hooks:   append([]ClaudeHookCommand{}, m.Hooks...),
			}
		}
		uiClone.Hooks[ev] = cp
	}
	AddClaudePermissionRule(&uiClone, "allow", "Edit")
	AddClaudePermissionRule(&uiClone, "deny", "Bash(rm -rf *)")

	repA, err := SaveClaudeSecurityConfig(claudePath, uiClone, snapDir, 5)
	if err != nil || !repA.Success {
		t.Fatalf("Scenario A SaveClaudeSecurityConfig failed: rep=%+v err=%v", repA, err)
	}
	savedA, err := formats.ParseJSONObject(p2MustReadFile(t, claudePath))
	if err != nil {
		t.Fatalf("Scenario A invalid JSON: %v", err)
	}
	permA, _ := savedA["permissions"].(map[string]any)
	if permA["defaultMode"] != "default" {
		t.Fatalf("Scenario A lost permissions.defaultMode: %+v", permA)
	}
	hooksA, _ := savedA["hooks"].(map[string]any)
	assertAllOriginalHooksIntact(t, hooksA, 2)

	// 场景 B：新增一条 command Hook 并保存 -> 原有 4 种 Hook 与扩展字段全部保留，新 Hook 正确写入
	cfgB, err := LoadClaudeSecurityConfig(claudePath)
	if err != nil {
		t.Fatalf("Scenario B LoadClaudeSecurityConfig failed: %v", err)
	}
	if !AddClaudeHookEntry(&cfgB, "PreToolUse", "Bash", "echo extra-guard", 8) {
		t.Fatalf("Scenario B expected AddClaudeHookEntry to append new command hook")
	}
	repB, err := SaveClaudeSecurityConfig(claudePath, cfgB, snapDir, 5)
	if err != nil || !repB.Success {
		t.Fatalf("Scenario B SaveClaudeSecurityConfig failed: rep=%+v err=%v", repB, err)
	}
	savedB, err := formats.ParseJSONObject(p2MustReadFile(t, claudePath))
	if err != nil {
		t.Fatalf("Scenario B invalid JSON: %v", err)
	}
	hooksB, _ := savedB["hooks"].(map[string]any)
	assertAllOriginalHooksIntact(t, hooksB, 3)

	preHooksB := hooksB["PreToolUse"].([]any)[0].(map[string]any)["hooks"].([]any)
	addedHook, _ := preHooksB[2].(map[string]any)
	if addedHook["type"] != "command" || addedHook["command"] != "echo extra-guard" || addedHook["timeout"] != float64(8) {
		t.Fatalf("Scenario B newly added hook mismatch: %+v", addedHook)
	}
}

func TestAutoFormatPresetExtractsStdinFilePath(t *testing.T) {
	var presetCmd string
	for _, p := range BuiltinSecurityPresets() {
		if p.ID == "auto_format_on_edit" {
			matchers := p.ClaudeHooks["PostToolUse"]
			if len(matchers) > 0 && len(matchers[0].Hooks) > 0 {
				presetCmd = matchers[0].Hooks[0].Command
			}
		}
	}
	if presetCmd == "" {
		t.Fatal("auto_format_on_edit preset command not found")
	}
	for _, token := range []string{"tool_input", "file_path", "CLAUDE_FILE_PATH", "gofmt", "prettier", "ruff", "rustfmt"} {
		if !strings.Contains(presetCmd, token) {
			t.Fatalf("auto_format_on_edit preset missing expected token %q:\n%s", token, presetCmd)
		}
	}

	shPath, shErr := exec.LookPath("sh")
	_, gofmtErr := exec.LookPath("gofmt")
	hasJSONHelper := false
	for _, bin := range []string{"jq", "python3", "python", "node"} {
		if _, err := exec.LookPath(bin); err == nil {
			hasJSONHelper = true
			break
		}
	}
	if shErr != nil || gofmtErr != nil || !hasJSONHelper {
		t.Skipf("skipping live shell verification (sh=%v gofmt=%v jsonHelper=%v)", shErr == nil, gofmtErr == nil, hasJSONHelper)
	}

	// 验证含空格路径的官方 Claude PostToolUse stdin JSON 能正确提取文件路径并格式化
	spacedDir := filepath.Join(t.TempDir(), "dir with spaces")
	goFile := filepath.Join(spacedDir, "sample file.go")
	unformatted := "package demo\n\nfunc  hello(  ){\nprintln(\"hi\")\n}\n"
	p2MustWriteFile(t, goFile, unformatted)

	payloadBytes, err := json.Marshal(map[string]any{
		"tool_name": "Edit",
		"tool_input": map[string]any{
			"file_path": goFile,
		},
	})
	if err != nil {
		t.Fatalf("marshal hook payload: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shPath, "-c", presetCmd)
	cmd.Stdin = strings.NewReader(string(payloadBytes))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("auto_format_on_edit hook failed: err=%v out=%s", err, string(out))
	}

	formatted := p2MustReadFile(t, goFile)
	if !strings.Contains(formatted, "func hello() {\n\tprintln(\"hi\")\n}") {
		t.Fatalf("expected gofmt to format file with spaces via stdin JSON, got:\n%s", formatted)
	}

	// 空输入或不存在路径应安静 exit 0
	cmdEmpty := exec.CommandContext(ctx, shPath, "-c", presetCmd)
	cmdEmpty.Stdin = strings.NewReader(`{"tool_name":"Edit","tool_input":{"file_path":""}}`)
	if out, err := cmdEmpty.CombinedOutput(); err != nil {
		t.Fatalf("expected empty file_path to exit 0 cleanly, got err=%v out=%s", err, string(out))
	}
}

func p2MustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func p2MustReadFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}
