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

// TestRecheck29MCPEnableDisabledServer 回归测试 #15：
// 对已有 enabled = false 或 disabled = true 的 Codex TOML MCP 服务重新启用同步时，必须同步开启 enabled = true 并保留安全限制字段。
func TestRecheck29MCPEnableDisabledServer(t *testing.T) {
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o755); err != nil {
		t.Fatal(err)
	}

	orig := `model = "gpt-5.4"

[mcp_servers.fs]
command = "npx"
args = ["-y", "old-fs"]
enabled = false
disabled_tools = ["delete_file"]
`
	if err := os.WriteFile(codexPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	rep := SyncMCPServerToAgent(appcfg.MCPServerConfig{
		ID:        "fs",
		Name:      "fs",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "new-fs"},
	}, "codex", env, true, snapDir, 10)
	if !rep.Success {
		t.Fatalf("SyncMCPServerToAgent failed: %+v", rep)
	}

	raw, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := formats.ParseTOML(string(raw))
	if err != nil {
		t.Fatalf("invalid TOML after enable: %v\n%s", err, string(raw))
	}
	ms, _ := parsed["mcp_servers"].(map[string]any)
	fsTbl, _ := ms["fs"].(map[string]any)
	if en, ok := fsTbl["enabled"].(bool); !ok || !en {
		t.Fatalf("expected enabled=true after enabling Codex MCP server, got %#v\nTOML:\n%s", fsTbl["enabled"], string(raw))
	}
	dt, _ := fsTbl["disabled_tools"].([]any)
	if len(dt) != 1 || dt[0] != "delete_file" {
		t.Fatalf("expected disabled_tools preserved, got %#v", fsTbl["disabled_tools"])
	}
}

// TestRecheck29MCPInlinePermissionArray 回归测试 #16：
// 带 disabled_tools=["danger"] 数组的 Codex TOML 行内表 MCP 配置必须成功同步且保留权限数组与启用状态。
func TestRecheck29MCPInlinePermissionArray(t *testing.T) {
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0o755); err != nil {
		t.Fatal(err)
	}

	orig := `[mcp_servers]
guard = { command = "node", args = ["old.js"], disabled_tools = ["danger", "exec"], enabled = false, bearer_token_env_var = "MY_TOK" }
`
	if err := os.WriteFile(codexPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	rep := SyncMCPServerToAgent(appcfg.MCPServerConfig{
		ID:        "guard",
		Name:      "guard",
		Transport: "stdio",
		Command:   "node",
		Args:      []string{"new.js"},
	}, "codex", env, true, snapDir, 10)
	if !rep.Success {
		t.Fatalf("inline TOML MCP with array failed: %+v", rep)
	}

	raw, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := formats.ParseTOML(string(raw))
	if err != nil {
		t.Fatalf("invalid TOML: %v\n%s", err, string(raw))
	}
	ms, _ := parsed["mcp_servers"].(map[string]any)
	guard, _ := ms["guard"].(map[string]any)
	dt, _ := guard["disabled_tools"].([]any)
	if len(dt) != 2 || dt[0] != "danger" || dt[1] != "exec" {
		t.Fatalf("expected disabled_tools array preserved from inline table, got %#v\n%s", guard["disabled_tools"], string(raw))
	}
	if en, ok := guard["enabled"].(bool); !ok || !en {
		t.Fatalf("expected enabled=true after migrating disabled inline table, got %#v\n%s", guard["enabled"], string(raw))
	}
	if guard["bearer_token_env_var"] != "MY_TOK" {
		t.Fatalf("expected bearer_token_env_var preserved, got %#v", guard["bearer_token_env_var"])
	}
}

// TestRecheck29MCPBatchSnapshotRetention 回归测试 #17：
// 同一批次向同文件同步多条 MCP 且 maxSnaps 很小（如 2）时，仅首次写入前建快照，批次前快照绝不能被裁剪删除。
func TestRecheck29MCPBatchSnapshotRetention(t *testing.T) {
	home := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")
	claudePath := filepath.Join(home, ".claude.json")
	origContent := `{"mcpServers":{"orig":{"command":"node","args":["orig.js"]}}}`
	if err := os.WriteFile(claudePath, []byte(origContent), 0o600); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: home}
	var servers []appcfg.MCPServerConfig
	for i := 0; i < 6; i++ {
		id := "srv" + string(rune('a'+i))
		servers = append(servers, appcfg.MCPServerConfig{
			ID:            id,
			Name:          id,
			Transport:     "stdio",
			Command:       "npx",
			Args:          []string{id},
			EnabledAgents: map[string]bool{"claude": true},
		})
	}

	// maxSnaps=2 小于本次写入条目数 6：批次前快照必须依然完好存在
	reports := SyncAllMCP(servers, env, snapDir, 2)
	if len(reports) < 6 {
		t.Fatalf("expected >=6 reports, got %d", len(reports))
	}
	snapPath := reports[0].SnapshotPath
	if snapPath == "" {
		t.Fatalf("expected non-empty pre-batch SnapshotPath")
	}
	for _, r := range reports {
		if !r.Success || r.SnapshotPath != snapPath {
			t.Fatalf("expected all reports to succeed and point to %q, got %+v", snapPath, r)
		}
	}
	gotSnap, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatalf("pre-batch snapshot was pruned or missing: %v", err)
	}
	if strings.TrimSpace(string(gotSnap)) != origContent {
		t.Fatalf("expected pre-batch snapshot content %s, got %s", origContent, string(gotSnap))
	}
}
