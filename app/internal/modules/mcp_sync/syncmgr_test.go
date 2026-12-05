package syncmgr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

func newTestEnv(t *testing.T, id string) envscan.Environment {
	t.Helper()
	base := t.TempDir()
	return envscan.Environment{
		ID:           id,
		Kind:         envscan.KindWindows,
		Label:        "测试环境-" + id,
		HomeDir:      filepath.Join(base, "home"),
		AppDataDir:   filepath.Join(base, "appdata"),
		XDGConfigDir: filepath.Join(base, "xdg_config"),
		XDGDataDir:   filepath.Join(base, "xdg_data"),
		Available:    true,
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建父目录失败 %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入测试文件失败 %s: %v", path, err)
	}
}

func TestSupportedMCPAgentsAndTargetPaths(t *testing.T) {
	env := newTestEnv(t, "win")
	agents := SupportedMCPAgents()
	expected := []string{
		"claude", "claude_desktop", "codex", "gemini",
		"grokbuild", "opencode", "cursor", "kiro", "antigravity",
	}
	if len(agents) < len(expected) {
		t.Fatalf("期望至少支持 %d 个 Agent，实际 %d: %v", len(expected), len(agents), agents)
	}

	for _, id := range expected {
		p, format, ok := MCPTargetPath(id, env)
		if !ok || p == "" || format == "" {
			t.Fatalf("Agent %s 路径解析失败: path=%q format=%q ok=%v", id, p, format, ok)
		}
	}

	// OpenCode 在 opencode.jsonc 存在时优先返回 JSONC
	ocJSONC := env.JoinXDGConfig("opencode", "opencode.jsonc")
	mustWriteFile(t, ocJSONC, "{\n  // 注释\n  \"mcp\": {}\n}\n")
	p, format, ok := MCPTargetPath("opencode", env)
	if !ok || p != ocJSONC || format != formats.FormatJSONC {
		t.Fatalf("期望优先命中 opencode.jsonc，实际 path=%q format=%q ok=%v", p, format, ok)
	}

	if _, _, ok := MCPTargetPath("unknown_agent", env); ok {
		t.Fatalf("未知 Agent 不应返回有效路径")
	}
}

func TestImportAllMCPServersAndMerge(t *testing.T) {
	envWin := newTestEnv(t, "win")
	envWSL := newTestEnv(t, "wsl-ubuntu")

	// Claude JSON (stdio)
	mustWriteFile(t, envWin.JoinHome(".claude.json"), `{
  "numStartups": 12,
  "mcpServers": {
    "filesystem": {
      "type": "stdio",
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "D:/code"],
      "env": {"NODE_ENV": "production"}
    }
  }
}`)

	// Codex TOML (相同服务器 filesystem + 远程 context7 + 历史错误段落 legacy_srv)
	mustWriteFile(t, envWSL.JoinHome(".codex", "config.toml"), `
model = "gpt-5.3-codex"

[mcp_servers.filesystem]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-filesystem", "D:/code"]

[mcp_servers.context7]
url = "https://mcp.context7.com/mcp"
http_headers = { Authorization = "Bearer tok-c7" }

[mcp.servers.legacy_srv]
command = "uvx"
args = ["mcp-legacy"]
`)

	// Gemini JSON (httpUrl + sse url)
	mustWriteFile(t, envWin.JoinHome(".gemini", "settings.json"), `{
  "mcpServers": {
    "context7": {
      "httpUrl": "https://mcp.context7.com/mcp",
      "headers": {"Authorization": "Bearer tok-c7"}
    },
    "sse_only": {
      "url": "https://example.test/sse"
    }
  }
}`)

	// OpenCode JSONC (mcp 对象格式 + 注释)
	mustWriteFile(t, envWin.JoinXDGConfig("opencode", "opencode.jsonc"), `{
  // OpenCode MCP 测试
  "mcp": {
    "filesystem": {
      "type": "local",
      "command": ["npx", "-y", "@modelcontextprotocol/server-filesystem", "D:/code"],
      "environment": {"NODE_ENV": "production"},
      "enabled": true
    },
    "disabled_oc": {
      "type": "remote",
      "url": "https://disabled.example.test/mcp",
      "enabled": false
    }
  }
}`)

	// Antigravity (遗留 serverUrl 归一化)
	mustWriteFile(t, envWin.JoinHome(".gemini", "antigravity", "mcp_config.json"), `{
  "mcpServers": {
    "context7": {
      "serverUrl": "https://mcp.context7.com/mcp",
      "disabled": false
    }
  }
}`)

	// Grok Build TOML
	mustWriteFile(t, envWin.JoinHome(".grok", "config.toml"), `
[mcp_servers.context7]
url = "https://mcp.context7.com/mcp"
headers = { Authorization = "Bearer tok-c7" }
`)

	servers, err := ImportAllMCPServers([]envscan.Environment{envWin, envWSL})
	if err != nil {
		t.Fatalf("ImportAllMCPServers 返回意外错误: %v", err)
	}

	byID := make(map[string]appcfg.MCPServerConfig, len(servers))
	for _, s := range servers {
		byID[s.ID] = s
	}

	fsSrv, ok := byID["filesystem"]
	if !ok {
		t.Fatalf("缺少归并后的 filesystem 服务器")
	}
	if fsSrv.Transport != "stdio" || fsSrv.Command != "npx" || len(fsSrv.Args) != 3 || fsSrv.Env["NODE_ENV"] != "production" {
		t.Fatalf("filesystem 字段解析错误: %+v", fsSrv)
	}
	for _, agent := range []string{"claude", "codex", "opencode"} {
		if !fsSrv.EnabledAgents[agent] {
			t.Fatalf("filesystem 应标记已在 %s 启用，实际: %+v", agent, fsSrv.EnabledAgents)
		}
	}

	c7Srv, ok := byID["context7"]
	if !ok {
		t.Fatalf("缺少归并后的 context7 服务器")
	}
	if c7Srv.Transport != "http" || c7Srv.URL != "https://mcp.context7.com/mcp" || c7Srv.Headers["Authorization"] != "Bearer tok-c7" {
		t.Fatalf("context7 字段解析错误: %+v", c7Srv)
	}
	for _, agent := range []string{"codex", "gemini", "grokbuild", "antigravity"} {
		if !c7Srv.EnabledAgents[agent] {
			t.Fatalf("context7 应标记已在 %s 启用，实际: %+v", agent, c7Srv.EnabledAgents)
		}
	}

	if sseSrv, ok := byID["sse_only"]; !ok || sseSrv.Transport != "sse" || !sseSrv.EnabledAgents["gemini"] {
		t.Fatalf("Gemini 仅含 url 的条目应识别为 sse: %+v", sseSrv)
	}
	if legacy, ok := byID["legacy_srv"]; !ok || legacy.Command != "uvx" || !legacy.EnabledAgents["codex"] {
		t.Fatalf("Codex 历史段落 [mcp.servers] 导入失败: %+v", legacy)
	}
	if disabledOC, ok := byID["disabled_oc"]; !ok || disabledOC.EnabledAgents["opencode"] {
		t.Fatalf("OpenCode enabled=false 应保留条目但标记 opencode=false: %+v", disabledOC)
	}
}

func TestSyncMCPServerAcrossAgentsAndRemove(t *testing.T) {
	env := newTestEnv(t, "win")
	snapDir := filepath.Join(t.TempDir(), "snaps")

	stdioSrv := appcfg.MCPServerConfig{
		ID:        "playwright",
		Name:      "playwright",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "@playwright/mcp@latest"},
		Env:       map[string]string{"PW_HEADLESS": "1"},
	}
	httpSrv := appcfg.MCPServerConfig{
		ID:        "context7",
		Name:      "context7",
		Transport: "http",
		URL:       "https://mcp.context7.com/mcp",
		Headers:   map[string]string{"Authorization": "Bearer secret-key"},
	}

	// 1. Claude JSON：保留无关顶层字段并生成快照
	claudePath := env.JoinHome(".claude.json")
	mustWriteFile(t, claudePath, `{"theme":"dark","mcpServers":{"keep":{"type":"stdio","command":"echo"}}}`)
	rep := SyncMCPServerToAgent(stdioSrv, "claude", env, true, snapDir, 10)
	if !rep.Success || rep.Action != "upsert" {
		t.Fatalf("同步至 Claude 失败: %+v", rep)
	}
	snaps, err := appcfg.ListSnapshots(snapDir, "claude", claudePath)
	if err != nil || len(snaps) != 2 || !snaps[0].IsBaseline {
		t.Fatalf("期望 Claude 首次写入前生成初始默认备份 + 时间戳快照共 2 份，实际 len=%d err=%v", len(snaps), err)
	}
	rawClaude, _ := os.ReadFile(claudePath)
	claudeObj, err := formats.ParseJSONObject(string(rawClaude))
	if err != nil {
		t.Fatalf("解析写回的 Claude JSON 失败: %v", err)
	}
	if claudeObj["theme"] != "dark" {
		t.Fatalf("Claude 无关顶层字段被破坏: %v", claudeObj)
	}
	claudeServers := claudeObj["mcpServers"].(map[string]any)
	if _, ok := claudeServers["keep"]; !ok {
		t.Fatalf("Claude 原有未管理 MCP 服务器被误删")
	}
	pwClaude := claudeServers["playwright"].(map[string]any)
	if pwClaude["command"] != "npx" || pwClaude["type"] != "stdio" {
		t.Fatalf("Claude 写入字段异常: %+v", pwClaude)
	}

	// 2. Codex TOML：保留注释与无关表，stdio 与 http (http_headers) 均不写 type，移除时清理子表
	codexPath := env.JoinHome(".codex", "config.toml")
	mustWriteFile(t, codexPath, "# 用户顶部注释\nmodel = \"gpt-5.3-codex\"\n\n[mcp_servers.playwright]\ncommand = \"old\"\n\n[mcp_servers.playwright.env]\nOLD_VAR = \"stale\"\n\n[[profiles]]\nname = \"default\"\n")
	if r := SyncMCPServerToAgent(stdioSrv, "codex", env, true, snapDir, 10); !r.Success {
		t.Fatalf("同步 stdio 至 Codex 失败: %+v", r)
	}
	if r := SyncMCPServerToAgent(httpSrv, "codex", env, true, snapDir, 10); !r.Success {
		t.Fatalf("同步 http 至 Codex 失败: %+v", r)
	}
	codexBytes, _ := os.ReadFile(codexPath)
	codexText := string(codexBytes)
	if !strings.Contains(codexText, "# 用户顶部注释") || !strings.Contains(codexText, "[[profiles]]") {
		t.Fatalf("Codex 注释或 array_of_tables 丢失:\n%s", codexText)
	}
	codexParsed, err := formats.ParseTOML(codexText)
	if err != nil {
		t.Fatalf("解析 Codex TOML 失败: %v", err)
	}
	codexMCP := codexParsed["mcp_servers"].(map[string]any)
	pwCodex := codexMCP["playwright"].(map[string]any)
	if _, hasType := pwCodex["type"]; hasType {
		t.Fatalf("Codex 不应写出 type 字段: %+v", pwCodex)
	}
	pwCodexEnv := pwCodex["env"].(map[string]any)
	if pwCodexEnv["PW_HEADLESS"] != "1" || pwCodexEnv["OLD_VAR"] != nil {
		t.Fatalf("Codex 覆盖更新未清理旧子表 env: %+v", pwCodexEnv)
	}
	c7Codex := codexMCP["context7"].(map[string]any)
	if c7Codex["url"] != httpSrv.URL || c7Codex["http_headers"].(map[string]any)["Authorization"] != "Bearer secret-key" {
		t.Fatalf("Codex http_headers 写入异常: %+v", c7Codex)
	}
	// 移除 Codex 中的 playwright
	if r := SyncMCPServerToAgent(stdioSrv, "codex", env, false, snapDir, 10); !r.Success || r.Action != "remove" {
		t.Fatalf("从 Codex 移除失败: %+v", r)
	}
	codexAfterBytes, _ := os.ReadFile(codexPath)
	codexAfter, err := formats.ParseTOML(string(codexAfterBytes))
	if err != nil {
		t.Fatalf("移除后 Codex TOML 非法: %v", err)
	}
	if _, stillExists := codexAfter["mcp_servers"].(map[string]any)["playwright"]; stillExists {
		t.Fatalf("playwright 应已从 Codex 移除")
	}
	if _, keepC7 := codexAfter["mcp_servers"].(map[string]any)["context7"]; !keepC7 {
		t.Fatalf("移除 playwright 不应影响 context7")
	}

	// 3. Grok Build TOML：http 使用 headers 字段
	if r := SyncMCPServerToAgent(httpSrv, "grokbuild", env, true, snapDir, 10); !r.Success {
		t.Fatalf("同步至 Grok Build 失败: %+v", r)
	}
	grokRaw, _ := os.ReadFile(env.JoinHome(".grok", "config.toml"))
	grokParsed, err := formats.ParseTOML(string(grokRaw))
	if err != nil {
		t.Fatalf("解析 Grok TOML 失败: %v", err)
	}
	c7Grok := grokParsed["mcp_servers"].(map[string]any)["context7"].(map[string]any)
	if c7Grok["headers"].(map[string]any)["Authorization"] != "Bearer secret-key" {
		t.Fatalf("Grok Build 应写入 headers 而非 http_headers: %+v", c7Grok)
	}
	if _, hasHTTPHeaders := c7Grok["http_headers"]; hasHTTPHeaders {
		t.Fatalf("Grok Build 不应写出 http_headers: %+v", c7Grok)
	}

	// 4. Gemini JSON：HTTP 写 httpUrl、SSE 写 url 且不含 type
	sseSrv := appcfg.MCPServerConfig{
		ID:        "sse_stream",
		Name:      "sse_stream",
		Transport: "sse",
		URL:       "https://stream.example.test/sse",
	}
	if r := SyncMCPServerToAgent(httpSrv, "gemini", env, true, snapDir, 10); !r.Success {
		t.Fatalf("同步 http 至 Gemini 失败: %+v", r)
	}
	if r := SyncMCPServerToAgent(sseSrv, "gemini", env, true, snapDir, 10); !r.Success {
		t.Fatalf("同步 sse 至 Gemini 失败: %+v", r)
	}
	geminiRaw, _ := os.ReadFile(env.JoinHome(".gemini", "settings.json"))
	geminiObj, _ := formats.ParseJSONObject(string(geminiRaw))
	geminiMCP := geminiObj["mcpServers"].(map[string]any)
	c7Gemini := geminiMCP["context7"].(map[string]any)
	if c7Gemini["httpUrl"] != httpSrv.URL || c7Gemini["type"] != nil || c7Gemini["url"] != nil {
		t.Fatalf("Gemini http 映射错误: %+v", c7Gemini)
	}
	sseGemini := geminiMCP["sse_stream"].(map[string]any)
	if sseGemini["url"] != sseSrv.URL || sseGemini["type"] != nil {
		t.Fatalf("Gemini sse 映射错误: %+v", sseGemini)
	}

	// 5. OpenCode JSONC：保留注释，写入 mcp 对象（local/remote + command 数组 + environment + enabled）
	ocPath := env.JoinXDGConfig("opencode", "opencode.jsonc")
	mustWriteFile(t, ocPath, "{\n  // OpenCode 顶部自定义注释\n  \"theme\": \"dark\" // 行尾注释\n}\n")
	if r := SyncMCPServerToAgent(stdioSrv, "opencode", env, true, snapDir, 10); !r.Success {
		t.Fatalf("同步 stdio 至 OpenCode 失败: %+v", r)
	}
	if r := SyncMCPServerToAgent(httpSrv, "opencode", env, true, snapDir, 10); !r.Success {
		t.Fatalf("同步 http 至 OpenCode 失败: %+v", r)
	}
	ocRawBytes, _ := os.ReadFile(ocPath)
	ocText := string(ocRawBytes)
	if !strings.Contains(ocText, "// OpenCode 顶部自定义注释") {
		t.Fatalf("OpenCode JSONC 注释未保留:\n%s", ocText)
	}
	ocObj, err := formats.ParseJSONObject(ocText)
	if err != nil {
		t.Fatalf("解析 OpenCode JSONC 失败: %v\n内容:\n%s", err, ocText)
	}
	ocMCP := ocObj["mcp"].(map[string]any)
	pwOC := ocMCP["playwright"].(map[string]any)
	if pwOC["type"] != "local" || pwOC["enabled"] != true {
		t.Fatalf("OpenCode local 条目字段异常: %+v", pwOC)
	}
	cmdArr := pwOC["command"].([]any)
	if len(cmdArr) != 3 || cmdArr[0] != "npx" || cmdArr[1] != "-y" || cmdArr[2] != "@playwright/mcp@latest" {
		t.Fatalf("OpenCode command 数组拼接错误: %+v", cmdArr)
	}
	if pwOC["environment"].(map[string]any)["PW_HEADLESS"] != "1" {
		t.Fatalf("OpenCode environment 映射错误: %+v", pwOC)
	}
	c7OC := ocMCP["context7"].(map[string]any)
	if c7OC["type"] != "remote" || c7OC["url"] != httpSrv.URL || c7OC["enabled"] != true {
		t.Fatalf("OpenCode remote 条目字段异常: %+v", c7OC)
	}
	// OpenCode 移除同样保留注释
	if r := SyncMCPServerToAgent(stdioSrv, "opencode", env, false, snapDir, 10); !r.Success || r.Action != "remove" {
		t.Fatalf("OpenCode 移除失败: %+v", r)
	}
	ocAfterBytes, _ := os.ReadFile(ocPath)
	if !strings.Contains(string(ocAfterBytes), "// OpenCode 顶部自定义注释") {
		t.Fatalf("OpenCode 移除后注释丢失:\n%s", string(ocAfterBytes))
	}
	ocAfterObj, _ := formats.ParseJSONObject(string(ocAfterBytes))
	if _, still := ocAfterObj["mcp"].(map[string]any)["playwright"]; still {
		t.Fatalf("playwright 应已从 OpenCode 移除")
	}

	// 6. Cursor 与 Kiro（Kiro 保留 autoApprove 等扩展字段）
	if r := SyncMCPServerToAgent(stdioSrv, "cursor", env, true, snapDir, 10); !r.Success {
		t.Fatalf("同步至 Cursor 失败: %+v", r)
	}
	cursorRaw, _ := os.ReadFile(env.JoinHome(".cursor", "mcp.json"))
	cursorObj, _ := formats.ParseJSONObject(string(cursorRaw))
	if cursorObj["mcpServers"].(map[string]any)["playwright"].(map[string]any)["command"] != "npx" {
		t.Fatalf("Cursor 写入内容异常: %s", string(cursorRaw))
	}

	kiroPath := env.JoinHome(".kiro", "settings", "mcp.json")
	mustWriteFile(t, kiroPath, `{"mcpServers":{"playwright":{"command":"old","autoApprove":["snapshot"]}}}`)
	if r := SyncMCPServerToAgent(stdioSrv, "kiro", env, true, snapDir, 10); !r.Success {
		t.Fatalf("同步至 Kiro 失败: %+v", r)
	}
	kiroRaw, _ := os.ReadFile(kiroPath)
	kiroObj, _ := formats.ParseJSONObject(string(kiroRaw))
	pwKiro := kiroObj["mcpServers"].(map[string]any)["playwright"].(map[string]any)
	if pwKiro["command"] != "npx" || pwKiro["disabled"] != false || len(pwKiro["autoApprove"].([]any)) != 1 {
		t.Fatalf("Kiro 更新未保留扩展字段或字段异常: %+v", pwKiro)
	}

	// 7. Antigravity：0 字节空文件可写入，拒绝 SSE
	agyPath := env.JoinHome(".gemini", "antigravity", "mcp_config.json")
	mustWriteFile(t, agyPath, "")
	if r := SyncMCPServerToAgent(httpSrv, "antigravity", env, true, snapDir, 10); !r.Success {
		t.Fatalf("Antigravity 0 字节文件同步失败: %+v", r)
	}
	if r := SyncMCPServerToAgent(sseSrv, "antigravity", env, true, snapDir, 10); r.Success {
		t.Fatalf("Antigravity 应拒绝 SSE 传输")
	}

	// 8. 损坏配置拒绝静默覆盖
	brokenPath := env.JoinAppData("Claude", "claude_desktop_config.json")
	mustWriteFile(t, brokenPath, "{broken json")
	if r := SyncMCPServerToAgent(stdioSrv, "claude_desktop", env, true, snapDir, 10); r.Success {
		t.Fatalf("损坏 JSON 配置不应覆盖写入")
	}
	afterBroken, _ := os.ReadFile(brokenPath)
	if string(afterBroken) != "{broken json" {
		t.Fatalf("损坏配置文件内容被意外改写")
	}
}

func TestSyncAllMCPBatchAndDisable(t *testing.T) {
	env := newTestEnv(t, "win")
	snapDir := filepath.Join(t.TempDir(), "snaps")

	servers := []appcfg.MCPServerConfig{
		{
			ID:        "docs",
			Name:      "docs",
			Transport: "http",
			URL:       "https://docs.example.test/mcp",
			EnabledAgents: map[string]bool{
				"claude": true,
				"cursor": true,
				"kiro":   true,
			},
		},
	}

	reports := SyncAllMCP(servers, env, snapDir, 10)
	if len(reports) != 3 {
		t.Fatalf("期望仅产生 3 条实际写入报告，实际 %d: %+v", len(reports), reports)
	}
	for _, r := range reports {
		if !r.Success || r.Action != "upsert" {
			t.Fatalf("批量同步报告异常: %+v", r)
		}
	}

	// 停用 kiro 后再全量同步，应自动移除 kiro 中的条目
	servers[0].EnabledAgents["kiro"] = false
	reports2 := SyncAllMCP(servers, env, snapDir, 10)
	var kiroRemoved bool
	for _, r := range reports2 {
		if r.AgentID == "kiro" && r.Action == "remove" && r.Success {
			kiroRemoved = true
		}
	}
	if !kiroRemoved {
		t.Fatalf("期望 SyncAllMCP 自动移除已取消勾选的 kiro 条目，实际报告: %+v", reports2)
	}

	kiroRaw, _ := os.ReadFile(env.JoinHome(".kiro", "settings", "mcp.json"))
	var parsed map[string]map[string]any
	if err := json.Unmarshal(kiroRaw, &parsed); err != nil {
		t.Fatalf("解析 Kiro 配置失败: %v", err)
	}
	if _, exists := parsed["mcpServers"]["docs"]; exists {
		t.Fatalf("docs 应已从 Kiro 移除")
	}
}

func TestDiscoverAndSyncRuleFiles(t *testing.T) {
	env := newTestEnv(t, "win")
	snapDir := filepath.Join(t.TempDir(), "snaps")

	mustWriteFile(t, env.JoinHome(".claude", "CLAUDE.md"), "# Claude Rule\n")
	mustWriteFile(t, env.JoinHome(".kiro", "steering", "coding.md"), "# Kiro Coding\n")
	mustWriteFile(t, env.JoinHome(".kiro", "steering", "review.md"), "# Kiro Review\n")
	mustWriteFile(t, env.JoinHome(".gemini", "config", "rules", "AGENTS.md"), "# AGY Agents\n")

	discovered := DiscoverRuleFiles([]envscan.Environment{env})
	foundClaude := false
	kiroCount := 0
	foundAGYAgents := false
	var syncTargets []RuleFile
	for _, rf := range discovered {
		switch rf.AgentID {
		case "claude":
			foundClaude = true
			if !rf.Exists || rf.Content != "# Claude Rule\n" {
				t.Fatalf("Claude 规则读取异常: %+v", rf)
			}
			syncTargets = append(syncTargets, rf)
		case "codex", "gemini", "opencode", "cursor":
			if rf.Exists {
				t.Fatalf("%s 规则文件尚未创建，Exists 应为 false", rf.AgentID)
			}
			syncTargets = append(syncTargets, rf)
		case "kiro":
			kiroCount++
		case "antigravity":
			if strings.HasSuffix(rf.Path, filepath.Join("config", "rules", "AGENTS.md")) && rf.Exists {
				foundAGYAgents = true
			}
		}
	}
	if !foundClaude || kiroCount != 2 || !foundAGYAgents {
		t.Fatalf("规则发现不完整: claude=%v kiroCount=%d agyAgents=%v all=%+v", foundClaude, kiroCount, foundAGYAgents, discovered)
	}

	// 验证 Kiro steering 为空时回退默认 global.md
	emptyEnv := newTestEnv(t, "empty")
	emptyRules := DiscoverRuleFiles([]envscan.Environment{emptyEnv})
	hasDefaultKiro := false
	for _, rf := range emptyRules {
		if rf.AgentID == "kiro" && filepath.Base(rf.Path) == "global.md" && !rf.Exists {
			hasDefaultKiro = true
		}
	}
	if !hasDefaultKiro {
		t.Fatalf("空环境下 Kiro 应回退默认 global.md")
	}

	// 多目标同步并核验快照留存
	unifiedRule := "# 统一全局工程规范\n- 严禁盲杀进程\n"
	reports := SyncRuleToTargets(unifiedRule, syncTargets, snapDir, 5)
	if len(reports) != len(syncTargets) {
		t.Fatalf("期望 %d 条同步报告，实际 %d", len(syncTargets), len(reports))
	}
	for _, rep := range reports {
		if !rep.Success {
			t.Fatalf("规则同步失败: %+v", rep)
		}
		got, err := os.ReadFile(rep.TargetPath)
		if err != nil || string(got) != unifiedRule {
			t.Fatalf("规则落盘内容不符 path=%s err=%v got=%q", rep.TargetPath, err, string(got))
		}
	}
	// Claude 原先已有文件，首次覆盖后应留下初始默认备份 + 时间戳快照
	claudeSnaps, err := appcfg.ListSnapshots(snapDir, "claude", env.JoinHome(".claude", "CLAUDE.md"))
	if err != nil || len(claudeSnaps) != 2 || !claudeSnaps[0].IsBaseline {
		t.Fatalf("期望 Claude 规则首次覆盖前留存初始默认备份 + 时间戳快照共 2 份，实际 len=%d err=%v", len(claudeSnaps), err)
	}
}

func TestDiscoverSkillsAndSafeCopy(t *testing.T) {
	env := newTestEnv(t, "win")

	// 标准 YAML frontmatter（含 CRLF + BOM）与附属脚本
	claudeSkillDir := env.JoinHome(".claude", "skills", "go-reviewer")
	mustWriteFile(t, filepath.Join(claudeSkillDir, "SKILL.md"), "\ufeff---\r\nname: go-reviewer\r\ndescription: Go 代码审查技能\r\n---\r\n\r\n# 使用说明\r\n检查并发与资源释放。\r\n")
	mustWriteFile(t, filepath.Join(claudeSkillDir, "scripts", "check.txt"), "ok")

	// 内置 .system 技能（应标记只读）与含未加引号冒号的容错 frontmatter
	codexSysDir := env.JoinHome(".codex", "skills", ".system", "sys-audit")
	mustWriteFile(t, filepath.Join(codexSysDir, "SKILL.md"), "---\nname: sys-audit\ndescription: Use when: auditing build pipelines\n---\n正文内容\n")

	// 共享 ~/.agents/skills 目录
	sharedDir := env.JoinHome(".agents", "skills", "plain-skill")
	mustWriteFile(t, filepath.Join(sharedDir, "SKILL.md"), "# 无 frontmatter 技能\n直接正文。\n")

	skills := DiscoverSkills([]envscan.Environment{env})
	if len(skills) != 3 {
		t.Fatalf("期望发现 3 个技能，实际 %d: %+v", len(skills), skills)
	}

	var goReviewer, sysAudit, plainSkill SkillEntry
	for _, s := range skills {
		switch s.Name {
		case "go-reviewer":
			goReviewer = s
		case "sys-audit":
			sysAudit = s
		case "plain-skill":
			plainSkill = s
		}
	}
	if goReviewer.Description != "Go 代码审查技能" || !strings.HasPrefix(goReviewer.Content, "# 使用说明") || goReviewer.ReadOnly {
		t.Fatalf("go-reviewer 解析异常: %+v", goReviewer)
	}
	if !sysAudit.ReadOnly || !strings.Contains(sysAudit.Description, "auditing build pipelines") {
		t.Fatalf("sys-audit 只读或容错 frontmatter 解析异常: %+v", sysAudit)
	}
	if plainSkill.AgentID != "agents" || !strings.Contains(plainSkill.Content, "直接正文") {
		t.Fatalf("shared plain-skill 解析异常: %+v", plainSkill)
	}

	// 跨 Agent 安全复制：claude -> codex
	copiedDir, err := CopySkillToAgent(goReviewer, "codex", env)
	if err != nil {
		t.Fatalf("复制技能到 Codex 失败: %v", err)
	}
	expectedDir := env.JoinHome(".codex", "skills", "go-reviewer")
	if copiedDir != expectedDir {
		t.Fatalf("目标目录不符: got=%s want=%s", copiedDir, expectedDir)
	}
	copiedScript, err := os.ReadFile(filepath.Join(copiedDir, "scripts", "check.txt"))
	if err != nil || string(copiedScript) != "ok" {
		t.Fatalf("嵌套子文件未完整复制: err=%v content=%q", err, string(copiedScript))
	}

	// 再次复制到 Codex（验证安全覆盖更新）
	mustWriteFile(t, filepath.Join(claudeSkillDir, "scripts", "check.txt"), "v2")
	if _, err := CopySkillToAgent(goReviewer, "codex", env); err != nil {
		t.Fatalf("更新覆盖目标 Skill 失败: %v", err)
	}
	copiedScriptV2, _ := os.ReadFile(filepath.Join(copiedDir, "scripts", "check.txt"))
	if string(copiedScriptV2) != "v2" {
		t.Fatalf("覆盖更新后内容未刷新: %q", string(copiedScriptV2))
	}

	// 防止自我覆盖：claude -> claude（同环境同目录）
	if _, err := CopySkillToAgent(goReviewer, "claude", env); err == nil {
		t.Fatalf("应拒绝同目录自我覆盖复制")
	}

	// 防止路径穿越：非法 Skill 名称
	evilSkill := goReviewer
	evilSkill.Name = "../escape"
	if _, err := CopySkillToAgent(evilSkill, "cursor", env); err == nil {
		t.Fatalf("应拒绝含路径穿越字符的 Skill 名称")
	}

	// 防止源目录内越界符号链接（仅在系统支持无特权创建符号链接时校验）
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	mustWriteFile(t, outsideFile, "secret")
	symSkillDir := env.JoinHome(".gemini", "skills", "sym-escape")
	mustWriteFile(t, filepath.Join(symSkillDir, "SKILL.md"), "---\nname: sym-escape\n---\nbody\n")
	if err := os.Symlink(outsideFile, filepath.Join(symSkillDir, "leak.txt")); err == nil {
		symSkill := SkillEntry{Name: "sym-escape", DirPath: symSkillDir}
		if _, copyErr := CopySkillToAgent(symSkill, "kiro", env); copyErr == nil {
			t.Fatalf("应拒绝复制指向源目录外部的符号链接 (os=%s)", runtime.GOOS)
		}
	}
}
