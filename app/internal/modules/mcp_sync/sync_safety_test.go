package syncmgr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

// TestAuditCodexMCPSyncPreservesToolRestrictionsAndAuth 回归测试 #14：
// 同步 Codex TOML MCP 配置时必须原地更新，保留 disabled_tools / enabled_tools / bearer_token_env_var 等安全限制。
func TestAuditCodexMCPSyncPreservesToolRestrictionsAndAuth(t *testing.T) {
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o755); err != nil {
		t.Fatal(err)
	}

	orig := `model = "gpt-5.4"

[mcp_servers.github]
command = "npx"
args = ["-y", "@modelcontextprotocol/server-github"]
disabled_tools = ["delete_repository", "force_push"]
enabled_tools = ["list_issues", "get_pull_request"]
bearer_token_env_var = "GITHUB_MCP_TOKEN"
startup_timeout_sec = 45
`
	if err := os.WriteFile(codexPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	rep := SyncMCPServerToAgent(appcfg.MCPServerConfig{
		ID:        "github",
		Name:      "github",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "@modelcontextprotocol/server-github@latest"},
	}, "codex", env, true, snapDir, 10)
	if !rep.Success {
		t.Fatalf("SyncMCPServerToAgent(codex) failed: %+v", rep)
	}

	afterBytes, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	after := string(afterBytes)
	for _, mustKeep := range []string{
		`disabled_tools = ["delete_repository", "force_push"]`,
		`enabled_tools = ["list_issues", "get_pull_request"]`,
		`bearer_token_env_var = "GITHUB_MCP_TOKEN"`,
		`startup_timeout_sec = 45`,
		`@modelcontextprotocol/server-github@latest`,
	} {
		if !strings.Contains(after, mustKeep) {
			t.Fatalf("expected Codex MCP TOML to retain %q, got:\n%s", mustKeep, after)
		}
	}
	if _, err := formats.ParseTOML(after); err != nil {
		t.Fatalf("resulting Codex TOML invalid: %v\n%s", err, after)
	}
}

// TestAuditSyncAllMCPCapturesPreBatchSnapshot 回归测试 #34：
// 批量同步多条 MCP 到同一个目标文件时，所有报告都必须引用批前初始快照，支持一键撤销整批改动。
func TestAuditSyncAllMCPCapturesPreBatchSnapshot(t *testing.T) {
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	claudePath := filepath.Join(home, ".claude.json")
	origContent := `{"mcpServers":{"existing":{"command":"node","args":["orig.js"]}}}`
	if err := os.WriteFile(claudePath, []byte(origContent), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	servers := []appcfg.MCPServerConfig{
		{ID: "s1", Name: "s1", Transport: "stdio", Command: "npx", Args: []string{"s1"}, EnabledAgents: map[string]bool{"claude": true}},
		{ID: "s2", Name: "s2", Transport: "stdio", Command: "npx", Args: []string{"s2"}, EnabledAgents: map[string]bool{"claude": true}},
	}
	reports := SyncAllMCP(servers, env, snapDir, 10)
	if len(reports) < 2 {
		t.Fatalf("expected >=2 reports, got %+v", reports)
	}
	var snapPath string
	for _, r := range reports {
		if !r.Success {
			t.Fatalf("unexpected failed report: %+v", r)
		}
		if r.SnapshotPath == "" {
			t.Fatalf("expected pre-batch SnapshotPath populated, got %+v", r)
		}
		if snapPath == "" {
			snapPath = r.SnapshotPath
		} else if r.SnapshotPath != snapPath {
			t.Fatalf("expected all reports for same target to share pre-batch snapshot %q, got %q", snapPath, r.SnapshotPath)
		}
	}
	snapBytes, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("read pre-batch snapshot failed: %v", err)
	}
	if string(snapBytes) != origContent {
		t.Fatalf("expected pre-batch snapshot to match original file before batch, got %s", string(snapBytes))
	}
}
