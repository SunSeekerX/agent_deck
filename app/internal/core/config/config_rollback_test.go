package appcfg

import (
	"os"
	"path/filepath"
	"testing"
)

// TestRecheck29ConfigDeepCloneIsolation 回归测试 #4：
// Config.Clone 必须深拷贝全部嵌套 map 与 slice，修改原配置绝不能影响异步落盘快照。
func TestRecheck29ConfigDeepCloneIsolation(t *testing.T) {
	orig := DefaultConfig()
	orig.AgentPathOverrides["claude"] = `C:\orig\claude`
	orig.Gateway.AgentModes["windows:claude"] = string(RouteRouting)
	orig.Gateway.DirectBackups["windows:claude"] = DirectEndpointBackup{BaseURL: "https://a.example", APIKey: "sk-a"}
	orig.Gateway.ModelRoutes["claude-opus"] = "u1"
	orig.Gateway.Upstreams = []GatewayUpstream{
		{
			ID:           "u1",
			Name:         "Up1",
			Models:       []string{"m1"},
			ModelMap:     map[string]string{"a": "b"},
			ExtraHeaders: map[string]string{"X-Test": "1"},
		},
	}
	orig.Profiles = []ProviderProfile{{ID: "p1", Env: map[string]string{"K": "V"}}}
	orig.MCPServers = []MCPServerConfig{{
		ID:            "mcp1",
		Args:          []string{"-y", "pkg"},
		Env:           map[string]string{"TOKEN": "orig"},
		Headers:       map[string]string{"Authorization": "Bearer orig"},
		EnabledAgents: map[string]bool{"claude": true},
	}}
	orig.CustomConfigs = []CustomConfigEntry{{ID: "c1", Name: "cfg1"}}
	orig.RemoteTargets = []RemoteTargetConfig{{ID: "r1", Tags: []string{"prod"}}}

	snap := orig.Clone()

	// 篡改原对象全部嵌套引用字段
	orig.AgentPathOverrides["claude"] = `C:\mutated`
	orig.Gateway.AgentModes["windows:claude"] = string(RouteDirect)
	orig.Gateway.DirectBackups["windows:claude"] = DirectEndpointBackup{BaseURL: "https://mutated"}
	orig.Gateway.ModelRoutes["claude-opus"] = "mutated"
	orig.Gateway.Upstreams[0].Models[0] = "mutated"
	orig.Gateway.Upstreams[0].ModelMap["a"] = "mutated"
	orig.Gateway.Upstreams[0].ExtraHeaders["X-Test"] = "mutated"
	orig.Profiles[0].Env["K"] = "mutated"
	orig.MCPServers[0].Args[0] = "mutated"
	orig.MCPServers[0].Env["TOKEN"] = "mutated"
	orig.MCPServers[0].Headers["Authorization"] = "mutated"
	orig.MCPServers[0].EnabledAgents["claude"] = false
	orig.CustomConfigs[0].Name = "mutated"
	orig.RemoteTargets[0].Tags[0] = "mutated"

	if snap.AgentPathOverrides["claude"] != `C:\orig\claude` {
		t.Fatalf("AgentPathOverrides shared reference: %+v", snap.AgentPathOverrides)
	}
	if snap.Gateway.AgentModes["windows:claude"] != string(RouteRouting) {
		t.Fatalf("Gateway.AgentModes shared reference: %+v", snap.Gateway.AgentModes)
	}
	if snap.Gateway.DirectBackups["windows:claude"].BaseURL != "https://a.example" {
		t.Fatalf("Gateway.DirectBackups shared reference: %+v", snap.Gateway.DirectBackups)
	}
	if snap.Gateway.ModelRoutes["claude-opus"] != "u1" {
		t.Fatalf("Gateway.ModelRoutes shared reference: %+v", snap.Gateway.ModelRoutes)
	}
	if snap.Gateway.Upstreams[0].Models[0] != "m1" || snap.Gateway.Upstreams[0].ModelMap["a"] != "b" || snap.Gateway.Upstreams[0].ExtraHeaders["X-Test"] != "1" {
		t.Fatalf("Gateway.Upstreams nested fields shared reference: %+v", snap.Gateway.Upstreams[0])
	}
	if snap.Profiles[0].Env["K"] != "V" {
		t.Fatalf("Profiles.Env shared reference: %+v", snap.Profiles[0].Env)
	}
	if snap.MCPServers[0].Args[0] != "-y" || snap.MCPServers[0].Env["TOKEN"] != "orig" ||
		snap.MCPServers[0].Headers["Authorization"] != "Bearer orig" || !snap.MCPServers[0].EnabledAgents["claude"] {
		t.Fatalf("MCPServers nested fields shared reference: %+v", snap.MCPServers[0])
	}
	if snap.CustomConfigs[0].Name != "cfg1" || snap.RemoteTargets[0].Tags[0] != "prod" {
		t.Fatalf("CustomConfigs/RemoteTargets shared reference")
	}
}

// TestRecheck29BaselineDirectoryOccupancyRejected 回归测试 #24：
// baseline 路径被目录占用时，CreateSnapshot 与 CreateRawSnapshotBytes 必须显式报错，绝不可静默放行覆盖。
func TestRecheck29BaselineDirectoryOccupancyRejected(t *testing.T) {
	tmp := t.TempDir()
	snapDir := filepath.Join(tmp, "snaps")
	target := filepath.Join(tmp, "settings.json")
	if err := os.WriteFile(target, []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	bucket := snapshotBucket(snapDir, "claude", target)
	baseDir, _ := baselineFilePath(bucket, target)
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := CreateSnapshot(snapDir, "claude", target, 10); err == nil {
		t.Fatal("expected CreateSnapshot to fail when baseline path is occupied by a directory")
	}
	if _, err := CreateRawSnapshotBytes(snapDir, "claude", target, ".json", []byte(`{"ok":true}`), 10); err == nil {
		t.Fatal("expected CreateRawSnapshotBytes to fail when baseline path is occupied by a directory")
	}
}

// TestRecheck29RawSnapshotPermanentBaseline 回归测试 #23：
// CreateRawSnapshotBytes（如 Kiro CLI SQLite 快照）必须创建永久初始默认备份，且不受 maxKeep 裁剪影响。
func TestRecheck29RawSnapshotPermanentBaseline(t *testing.T) {
	tmp := t.TempDir()
	snapDir := filepath.Join(tmp, "snaps")
	dbTarget := filepath.Join(tmp, "kiro-cli", "data.sqlite3")

	firstPayload := []byte(`{"authKV":{"k":"initial-state"}}`)
	if _, err := CreateRawSnapshotBytes(snapDir, "kiro", dbTarget, ".kiro_cli_snap.json", firstPayload, 2); err != nil {
		t.Fatalf("first CreateRawSnapshotBytes failed: %v", err)
	}
	for i := 0; i < 5; i++ {
		if _, err := CreateRawSnapshotBytes(snapDir, "kiro", dbTarget, ".kiro_cli_snap.json", []byte(`{"authKV":{"k":"newer"}}`), 2); err != nil {
			t.Fatalf("subsequent CreateRawSnapshotBytes #%d failed: %v", i, err)
		}
	}

	base, ok := GetBaselineSnapshot(snapDir, "kiro", dbTarget)
	if !ok {
		t.Fatal("expected permanent baseline snapshot found for Kiro CLI SQLite raw snapshots")
	}
	got, err := os.ReadFile(base.SnapPath)
	if err != nil {
		t.Fatalf("read baseline failed: %v", err)
	}
	if string(got) != string(firstPayload) {
		t.Fatalf("expected permanent baseline to retain initial payload, got %s", string(got))
	}
}

// TestRecheck29EffectiveStartupWindowBounds 回归测试 #27：
// RememberWindowBounds 开启时还原记忆边界，关闭时严格遵循预设启动尺寸。
func TestRecheck29EffectiveStartupWindowBounds(t *testing.T) {
	cfg := DefaultConfig()
	cfg.WindowWidth = 1280
	cfg.WindowHeight = 800
	cfg.StartMaximized = false
	cfg.RememberWindowBounds = true
	cfg.LastWindowWidth = 1520
	cfg.LastWindowHeight = 910
	cfg.LastWindowX = 120
	cfg.LastWindowY = 80
	cfg.HasLastWindowPos = true
	cfg.LastWindowMaximized = false

	w, h, x, y, hasPos, maximized := cfg.EffectiveStartupWindowBounds()
	if w != 1520 || h != 910 || x != 120 || y != 80 || !hasPos || maximized {
		t.Fatalf("expected remembered bounds restored, got w=%d h=%d x=%d y=%d hasPos=%v max=%v", w, h, x, y, hasPos, maximized)
	}

	cfg.RememberWindowBounds = false
	w, h, _, _, hasPos, maximized = cfg.EffectiveStartupWindowBounds()
	if w != 1280 || h != 800 || hasPos || maximized {
		t.Fatalf("expected preset bounds when RememberWindowBounds=false, got w=%d h=%d hasPos=%v max=%v", w, h, hasPos, maximized)
	}
}
