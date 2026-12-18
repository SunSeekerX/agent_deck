package appcfg

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigCloneDeepCopyIsolation(t *testing.T) {
	orig := DefaultConfig()
	orig.PrivacyMask = true
	orig.AutoStartOnLogin = true
	orig.NotifyDesktop = false
	orig.AwakeMode = AwakeModeAlways
	orig.WorktreeCopyEnv = false
	orig.WorktreePortOffset = true
	orig.MCPServerEnabled = true
	orig.MCPServerListenAddr = "127.0.0.1:19999"
	orig.BudgetDailyUSD = 12.5
	orig.BudgetMonthlyUSD = 250.0
	orig.WebDAVSync = WebDAVSyncConfig{
		Enabled:    true,
		URL:        "https://dav.example.com/dav",
		Username:   "alice",
		RemotePath: "/agent_deck/backup.enc",
	}
	orig.AgentPathOverrides = map[string]string{"claude": "/orig/claude"}
	orig.EnvScanDirs = []string{"/scan/a", "/scan/b"}
	orig.EnvProjectDirs = []string{"/proj/a", "/proj/b"}
	orig.IgnoredDoctorEnvVars = []string{"OPENAI_BASE_URL", "ANTHROPIC_API_KEY"}
	orig.Gateway.OAuthPoolEnabled = true
	orig.Gateway.OAuthPoolAgents = []string{"claude", "codex"}
	orig.Gateway.BreakerThreshold = 5
	orig.Gateway.BreakerCooldownSec = 60
	orig.Gateway.AgentModes = map[string]string{"claude": "routing"}
	orig.Gateway.DirectBackups = map[string]DirectEndpointBackup{
		"claude": {BaseURL: "https://orig.example.com", APIKey: "sk-orig"},
	}
	orig.Gateway.ModelRoutes = map[string]string{"gpt-5": "up1"}
	orig.Gateway.AgentModelMaps = map[string]map[string]string{
		"claude": {"claude-sonnet": "claude-sonnet-4-5"},
	}
	orig.Gateway.Upstreams = []GatewayUpstream{
		{
			ID:           "up1",
			Name:         "Primary",
			Protocol:     ProtocolOpenAIChat,
			BaseURL:      "https://api.example.com/v1",
			APIKey:       "sk-1",
			Models:       []string{"m1", "m2"},
			ModelMap:     map[string]string{"alias": "m1"},
			Priority:     1,
			Weight:       10,
			Enabled:      true,
			ExtraHeaders: map[string]string{"X-Test": "orig"},
		},
	}
	orig.Profiles = []ProviderProfile{
		{
			ID:      "p1",
			AgentID: "claude",
			Name:    "Prof1",
			Env:     map[string]string{"FOO": "bar"},
		},
	}
	orig.MCPServers = []MCPServerConfig{
		{
			ID:            "mcp1",
			Name:          "FS",
			Transport:     "stdio",
			Command:       "npx",
			Args:          []string{"-y", "@mcp/fs"},
			Env:           map[string]string{"ROOT": "/tmp"},
			Headers:       map[string]string{"X-H": "1"},
			EnabledAgents: map[string]bool{"claude": true},
		},
	}
	orig.CustomConfigs = []CustomConfigEntry{
		{ID: "c1", Name: "Custom1", Path: "/tmp/c1.json"},
	}
	orig.RemoteTargets = []RemoteTargetConfig{
		{ID: "r1", Name: "Box", Host: "10.0.0.1", Port: 22, User: "root", Tags: []string{"prod", "gpu"}},
	}

	cp := orig.Clone()

	// Mutate every slice and map on the cloned copy
	cp.AgentPathOverrides["claude"] = "/mutated"
	cp.AgentPathOverrides["new"] = "/added"
	cp.EnvScanDirs[0] = "/mutated/scan"
	cp.EnvProjectDirs[0] = "/mutated/proj"
	cp.IgnoredDoctorEnvVars[0] = "MUTATED_VAR"
	cp.Gateway.OAuthPoolAgents[0] = "gemini"
	cp.Gateway.AgentModes["claude"] = "direct"
	cp.Gateway.DirectBackups["claude"] = DirectEndpointBackup{BaseURL: "https://mutated", APIKey: "sk-mut"}
	cp.Gateway.ModelRoutes["gpt-5"] = "up2"
	cp.Gateway.AgentModelMaps["claude"]["claude-sonnet"] = "mutated-model"
	cp.Gateway.Upstreams[0].Name = "Mutated"
	cp.Gateway.Upstreams[0].Weight = 99
	cp.Gateway.Upstreams[0].Models[0] = "mut-m1"
	cp.Gateway.Upstreams[0].ModelMap["alias"] = "mut-m1"
	cp.Gateway.Upstreams[0].ExtraHeaders["X-Test"] = "mutated"
	cp.Profiles[0].Env["FOO"] = "mutated"
	cp.MCPServers[0].Args[0] = "mut"
	cp.MCPServers[0].Env["ROOT"] = "/mut"
	cp.MCPServers[0].Headers["X-H"] = "2"
	cp.MCPServers[0].EnabledAgents["claude"] = false
	cp.CustomConfigs[0].Name = "MutatedCustom"
	cp.RemoteTargets[0].Tags[0] = "staging"

	// Verify original remains completely untouched
	if orig.AgentPathOverrides["claude"] != "/orig/claude" || len(orig.AgentPathOverrides) != 1 {
		t.Fatalf("AgentPathOverrides leaked mutation: %#v", orig.AgentPathOverrides)
	}
	if orig.EnvScanDirs[0] != "/scan/a" {
		t.Fatalf("EnvScanDirs leaked mutation: %#v", orig.EnvScanDirs)
	}
	if orig.EnvProjectDirs[0] != "/proj/a" {
		t.Fatalf("EnvProjectDirs leaked mutation: %#v", orig.EnvProjectDirs)
	}
	if orig.IgnoredDoctorEnvVars[0] != "OPENAI_BASE_URL" {
		t.Fatalf("IgnoredDoctorEnvVars leaked mutation: %#v", orig.IgnoredDoctorEnvVars)
	}
	if orig.Gateway.OAuthPoolAgents[0] != "claude" {
		t.Fatalf("Gateway.OAuthPoolAgents leaked mutation: %#v", orig.Gateway.OAuthPoolAgents)
	}
	if orig.Gateway.AgentModes["claude"] != "routing" {
		t.Fatalf("Gateway.AgentModes leaked mutation: %#v", orig.Gateway.AgentModes)
	}
	if orig.Gateway.DirectBackups["claude"].BaseURL != "https://orig.example.com" {
		t.Fatalf("Gateway.DirectBackups leaked mutation: %#v", orig.Gateway.DirectBackups)
	}
	if orig.Gateway.ModelRoutes["gpt-5"] != "up1" {
		t.Fatalf("Gateway.ModelRoutes leaked mutation: %#v", orig.Gateway.ModelRoutes)
	}
	if orig.Gateway.AgentModelMaps["claude"]["claude-sonnet"] != "claude-sonnet-4-5" {
		t.Fatalf("Gateway.AgentModelMaps leaked mutation: %#v", orig.Gateway.AgentModelMaps)
	}
	if orig.Gateway.Upstreams[0].Name != "Primary" || orig.Gateway.Upstreams[0].Weight != 10 {
		t.Fatalf("Gateway.Upstreams struct leaked mutation: %#v", orig.Gateway.Upstreams[0])
	}
	if orig.Gateway.Upstreams[0].Models[0] != "m1" {
		t.Fatalf("Gateway.Upstreams.Models leaked mutation: %#v", orig.Gateway.Upstreams[0].Models)
	}
	if orig.Gateway.Upstreams[0].ModelMap["alias"] != "m1" {
		t.Fatalf("Gateway.Upstreams.ModelMap leaked mutation: %#v", orig.Gateway.Upstreams[0].ModelMap)
	}
	if orig.Gateway.Upstreams[0].ExtraHeaders["X-Test"] != "orig" {
		t.Fatalf("Gateway.Upstreams.ExtraHeaders leaked mutation: %#v", orig.Gateway.Upstreams[0].ExtraHeaders)
	}
	if orig.Profiles[0].Env["FOO"] != "bar" {
		t.Fatalf("Profiles.Env leaked mutation: %#v", orig.Profiles[0].Env)
	}
	if orig.MCPServers[0].Args[0] != "-y" || orig.MCPServers[0].Env["ROOT"] != "/tmp" || orig.MCPServers[0].Headers["X-H"] != "1" || !orig.MCPServers[0].EnabledAgents["claude"] {
		t.Fatalf("MCPServers leaked mutation: %#v", orig.MCPServers[0])
	}
	if orig.CustomConfigs[0].Name != "Custom1" {
		t.Fatalf("CustomConfigs leaked mutation: %#v", orig.CustomConfigs[0])
	}
	if orig.RemoteTargets[0].Tags[0] != "prod" {
		t.Fatalf("RemoteTargets.Tags leaked mutation: %#v", orig.RemoteTargets[0].Tags)
	}
}

func TestConfigP0DefaultsNormalizeAndRoundtrip(t *testing.T) {
	def := DefaultConfig()
	if !def.NotifyDesktop {
		t.Fatalf("expected NotifyDesktop default true")
	}
	if def.AwakeMode != AwakeModeSmart {
		t.Fatalf("expected AwakeMode default %q, got %q", AwakeModeSmart, def.AwakeMode)
	}
	if !def.WorktreeCopyEnv {
		t.Fatalf("expected WorktreeCopyEnv default true")
	}
	if def.WorktreePortOffset {
		t.Fatalf("expected WorktreePortOffset default false")
	}
	if def.MCPServerEnabled {
		t.Fatalf("expected MCPServerEnabled default false")
	}
	if def.MCPServerListenAddr != DefaultMCPServerListenAddr {
		t.Fatalf("expected MCPServerListenAddr default %q, got %q", DefaultMCPServerListenAddr, def.MCPServerListenAddr)
	}
	if def.Gateway.BreakerThreshold != 3 || def.Gateway.BreakerCooldownSec != 30 {
		t.Fatalf("expected default breaker 3/30, got %d/%d", def.Gateway.BreakerThreshold, def.Gateway.BreakerCooldownSec)
	}

	// Normalize sanitizes invalid / negative values while preserving explicit false booleans
	cfg := DefaultConfig()
	cfg.NotifyDesktop = false
	cfg.WorktreeCopyEnv = false
	cfg.AwakeMode = "INVALID"
	cfg.MCPServerListenAddr = "   "
	cfg.BudgetDailyUSD = -5
	cfg.BudgetMonthlyUSD = -100
	cfg.Gateway.BreakerThreshold = -1
	cfg.Gateway.BreakerCooldownSec = 0
	cfg.WebDAVSync = WebDAVSyncConfig{
		Enabled:    true,
		URL:        "  https://dav.example.com  ",
		Username:   "  bob ",
		RemotePath: " /sync/agent_deck.enc ",
	}
	cfg.Normalize()

	if cfg.NotifyDesktop || cfg.WorktreeCopyEnv {
		t.Fatalf("Normalize should preserve explicit false bools")
	}
	if cfg.AwakeMode != AwakeModeSmart {
		t.Fatalf("expected invalid AwakeMode to normalize to smart, got %q", cfg.AwakeMode)
	}
	if cfg.MCPServerListenAddr != DefaultMCPServerListenAddr {
		t.Fatalf("expected blank MCPServerListenAddr to normalize to default, got %q", cfg.MCPServerListenAddr)
	}
	if cfg.BudgetDailyUSD != 0 || cfg.BudgetMonthlyUSD != 0 {
		t.Fatalf("expected negative budgets clamped to 0, got %v/%v", cfg.BudgetDailyUSD, cfg.BudgetMonthlyUSD)
	}
	if cfg.Gateway.BreakerThreshold != 3 || cfg.Gateway.BreakerCooldownSec != 30 {
		t.Fatalf("expected breaker defaults 3/30, got %d/%d", cfg.Gateway.BreakerThreshold, cfg.Gateway.BreakerCooldownSec)
	}
	if cfg.WebDAVSync.URL != "https://dav.example.com" || cfg.WebDAVSync.Username != "bob" || cfg.WebDAVSync.RemotePath != "/sync/agent_deck.enc" {
		t.Fatalf("expected WebDAVSync trimmed, got %#v", cfg.WebDAVSync)
	}

	// TOML Store roundtrip
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	saveCfg := DefaultConfig()
	saveCfg.PrivacyMask = true
	saveCfg.AutoStartOnLogin = true
	saveCfg.NotifyDesktop = false
	saveCfg.AwakeMode = AwakeModeOff
	saveCfg.WorktreeCopyEnv = false
	saveCfg.WorktreePortOffset = true
	saveCfg.MCPServerEnabled = true
	saveCfg.MCPServerListenAddr = "127.0.0.1:19888"
	saveCfg.BudgetDailyUSD = 20.5
	saveCfg.BudgetMonthlyUSD = 400.25
	saveCfg.WebDAVSync = WebDAVSyncConfig{
		Enabled:    true,
		URL:        "https://dav.example.com/remote.php/dav",
		Username:   "ssx",
		RemotePath: "/AgentDeck/config.enc",
	}
	saveCfg.Gateway.OAuthPoolEnabled = true
	saveCfg.Gateway.OAuthPoolAgents = []string{"claude", "codex"}
	saveCfg.Gateway.BreakerThreshold = 5
	saveCfg.Gateway.BreakerCooldownSec = 45
	saveCfg.Gateway.Upstreams = []GatewayUpstream{
		{ID: "u1", Name: "Weighted", Protocol: ProtocolOpenAIChat, BaseURL: "https://api.example.com/v1", Weight: 80, Priority: 1, Enabled: true},
	}

	if err := SaveAtomic(cfgPath, saveCfg); err != nil {
		t.Fatalf("SaveAtomic failed: %v", err)
	}
	res, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	loaded := res.Config
	if !loaded.PrivacyMask || !loaded.AutoStartOnLogin || loaded.NotifyDesktop {
		t.Fatalf("bool fields mismatch after roundtrip: %+v", loaded)
	}
	if loaded.AwakeMode != AwakeModeOff || loaded.WorktreeCopyEnv || !loaded.WorktreePortOffset {
		t.Fatalf("awake/worktree fields mismatch after roundtrip: %+v", loaded)
	}
	if !loaded.MCPServerEnabled || loaded.MCPServerListenAddr != "127.0.0.1:19888" {
		t.Fatalf("MCP server fields mismatch after roundtrip: %+v", loaded)
	}
	if loaded.BudgetDailyUSD != 20.5 || loaded.BudgetMonthlyUSD != 400.25 {
		t.Fatalf("budget fields mismatch after roundtrip: %v/%v", loaded.BudgetDailyUSD, loaded.BudgetMonthlyUSD)
	}
	if !loaded.WebDAVSync.Enabled || loaded.WebDAVSync.URL != saveCfg.WebDAVSync.URL || loaded.WebDAVSync.Username != "ssx" || loaded.WebDAVSync.RemotePath != "/AgentDeck/config.enc" {
		t.Fatalf("WebDAVSync mismatch after roundtrip: %+v", loaded.WebDAVSync)
	}
	if !loaded.Gateway.OAuthPoolEnabled || len(loaded.Gateway.OAuthPoolAgents) != 2 || loaded.Gateway.OAuthPoolAgents[1] != "codex" {
		t.Fatalf("Gateway OAuthPool mismatch after roundtrip: %+v", loaded.Gateway)
	}
	if loaded.Gateway.BreakerThreshold != 5 || loaded.Gateway.BreakerCooldownSec != 45 {
		t.Fatalf("Gateway breaker mismatch after roundtrip: %d/%d", loaded.Gateway.BreakerThreshold, loaded.Gateway.BreakerCooldownSec)
	}
	if len(loaded.Gateway.Upstreams) != 1 || loaded.Gateway.Upstreams[0].Weight != 80 {
		t.Fatalf("Gateway upstream weight mismatch after roundtrip: %+v", loaded.Gateway.Upstreams)
	}
}

func TestPrivacyMaskDefaultTrueAndLegacyMigration(t *testing.T) {
	t.Parallel()

	def := DefaultConfig()
	if !def.PrivacyMask || !def.PrivacyMaskInitialized {
		t.Fatalf("expected DefaultConfig PrivacyMask=true and PrivacyMaskInitialized=true, got %+v", def)
	}

	// 旧版 config.toml 未含 privacy_mask_initialized 且落盘了旧默认值 privacy_mask = false 时，自动迁移为默认开启隐私保护。
	legacyPath := filepath.Join(t.TempDir(), "legacy_config.toml")
	if err := os.WriteFile(legacyPath, []byte("language = \"zh-Hans\"\nprivacy_mask = false\n"), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	res, err := Load(legacyPath)
	if err != nil {
		t.Fatalf("load legacy config: %v", err)
	}
	if !res.Config.PrivacyMask || !res.Config.PrivacyMaskInitialized {
		t.Fatalf("expected legacy config to migrate PrivacyMask to true, got mask=%v init=%v", res.Config.PrivacyMask, res.Config.PrivacyMaskInitialized)
	}

	// 用户显式关闭隐私保护并保存后，再次加载必须保留用户选择（false）。
	cfg := res.Config
	cfg.SetPrivacyMask(false)
	if err := SaveAtomic(legacyPath, cfg); err != nil {
		t.Fatalf("SaveAtomic(false): %v", err)
	}
	reloaded, err := Load(legacyPath)
	if err != nil {
		t.Fatalf("reload after explicit disable: %v", err)
	}
	if reloaded.Config.PrivacyMask || !reloaded.Config.PrivacyMaskInitialized {
		t.Fatalf("expected explicit PrivacyMask=false to persist, got mask=%v init=%v", reloaded.Config.PrivacyMask, reloaded.Config.PrivacyMaskInitialized)
	}
}
