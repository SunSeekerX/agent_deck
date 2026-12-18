package ui

import (
	"fmt"
	"math"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestAgentsCommandsCategoryAndNoUninstalledTruncationAcrossLocales(t *testing.T) {
	origLocale := i18n.Active()
	defer i18n.SetActive(origLocale)

	h := newStubAgentsHost(false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	sup := NewSupportedFeature(m)
	if err := sup.Init(h); err != nil {
		t.Fatalf("SupportedFeature.Init failed: %v", err)
	}

	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11", IsPrimary: true, Available: true}
	wslEnv := envscan.Environment{ID: "wsl:Ubuntu", Kind: envscan.KindWSL, Label: "WSL · Ubuntu", Distro: "Ubuntu", Available: true}

	// 前置 15 条未安装占位 Agent，再在第 16/17 条放入 WSL 与 Windows 已安装 Agent
	agents := make([]registry.DiscoveredAgent, 0, 17)
	for i := 0; i < 15; i++ {
		id := fmt.Sprintf("uninstalled_%02d", i+1)
		agents = append(agents, registry.DiscoveredAgent{
			Key:       "windows:" + id,
			Env:       winEnv,
			Spec:      registry.AgentSpec{ID: id, Name: fmt.Sprintf("Uninstalled Tool %02d", i+1)},
			Installed: false,
		})
	}
	agents = append(agents,
		registry.DiscoveredAgent{
			Key:               "wsl:Ubuntu:codex",
			Env:               wslEnv,
			Spec:              registry.AgentSpec{ID: "codex", Name: "Codex CLI", Tier: registry.TierCore},
			Installed:         true,
			PrimaryConfigPath: `\\wsl.localhost\Ubuntu\home\demo\.codex\config.toml`,
		},
		registry.DiscoveredAgent{
			Key:               "windows:claude",
			Env:               winEnv,
			Spec:              registry.AgentSpec{ID: "claude", Name: "Claude Code", Tier: registry.TierCore},
			Installed:         true,
			Running:           true,
			PrimaryConfigPath: `C:\Users\demo\.claude\settings.json`,
			Files: []registry.DiscoveredFile{
				{Spec: registry.ConfigFileSpec{Role: "settings", Label: "settings.json", Primary: true, Editable: true}, AbsPath: `C:\Users\demo\.claude\settings.json`, Exists: true},
			},
		},
	)
	m.agents = agents
	m.configProfiles = []registry.ConfigProfile{
		{ID: "prof-gw", EnvID: "windows", AgentID: "claude", Name: "Local Gateway", Kind: "gateway", Model: "claude-sonnet-4-5"},
		{ID: "prof-relay", EnvID: "windows", AgentID: "claude", Name: "Relay API", Kind: "relay", BaseURL: "https://relay.example.com/v1"},
	}

	reg := host.NewFeatureRegistry()
	reg.Register(m)
	reg.Register(sup)

	for _, loc := range []string{"zh-Hans", "en"} {
		t.Run(loc, func(t *testing.T) {
			i18n.SetActive(loc)
			allCmds := reg.CollectCommands()
			agentCmds := host.FilterAndRankCommands(allCmds, "agent", "", 60)
			if len(agentCmds) == 0 {
				t.Fatalf("locale=%s: expected commands under canonical category 'agent', got 0", loc)
			}

			ids := make(map[string]bool, len(agentCmds))
			for _, cmd := range agentCmds {
				if cmd.Category != "agent" {
					t.Fatalf("locale=%s: expected canonical Category='agent' for %s, got %q", loc, cmd.ID, cmd.Category)
				}
				ids[cmd.ID] = true
			}
			for _, wantID := range []string{
				"agents.edit.wsl:Ubuntu:codex",
				"agents.edit.windows:claude",
				"agents.profile.windows:claude.prof-gw",
				"agents.profile.windows:claude.prof-relay",
				"supported.browse_catalog",
			} {
				if !ids[wantID] {
					t.Fatalf("locale=%s: missing expected command %q in 'agent' category (got %d cmds)", loc, wantID, len(agentCmds))
				}
			}
			// 确认未安装占位项绝不会出现在命令列表里
			for id := range ids {
				if strings.Contains(id, "uninstalled_") {
					t.Fatalf("locale=%s: uninstalled agent command leaked into palette: %s", loc, id)
				}
			}
			// 跨环境搜索验证：第 16 条 WSL 已安装 Agent 在全量与 agent 分类均可精准搜到
			wslHitsAll := host.FilterAndRankCommands(allCmds, "all", "Ubuntu codex", 60)
			if len(wslHitsAll) == 0 || wslHitsAll[0].ID != "agents.edit.wsl:Ubuntu:codex" {
				t.Fatalf("locale=%s: expected WSL 16th installed agent searchable in 'all', got %+v", loc, wslHitsAll)
			}
			wslHitsAgent := host.FilterAndRankCommands(allCmds, "agent", "Ubuntu codex", 60)
			if len(wslHitsAgent) == 0 || wslHitsAgent[0].ID != "agents.edit.wsl:Ubuntu:codex" {
				t.Fatalf("locale=%s: expected WSL 16th installed agent searchable in 'agent', got %+v", loc, wslHitsAgent)
			}
			relayHits := host.FilterAndRankCommands(allCmds, "agent", "Relay API", 60)
			if len(relayHits) == 0 || relayHits[0].ID != "agents.profile.windows:claude.prof-relay" {
				t.Fatalf("locale=%s: expected profile switch command searchable in 'agent', got %+v", loc, relayHits)
			}
		})
	}
}

func TestAgentsLargeEnglishCardsBottomAlignedAndExpandableEndpoints(t *testing.T) {
	origLocale := i18n.Active()
	defer i18n.SetActive(origLocale)
	i18n.SetActive("en")

	h := newStubAgentsHost(true)
	h.UpdateConfig(func(cfg *appcfg.Config) {
		cfg.Language = "en"
		cfg.FontSize = 18
		cfg.ViewMode = string(appcfg.ViewGrid)
		cfg.SidebarCollapsed = false
	})
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	m.RegisterOverlays(h.Overlays())

	winEnv := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Windows 11", OSFamily: "windows11", IsPrimary: true, Available: true}
	longEP1 := "http://127.0.0.1:18787/proxy/anthropic/v1/messages/custom-long-gateway-endpoint"
	longEP2 := "https://chatgpt.com/backend-api/codex/responses/v2/organization-long-endpoint"
	cfgPath1 := `C:\Users\developer\AppData\Roaming\ClaudeCode\very-long-workspace-config\settings.json`
	cfgPath2 := `C:\Users\developer\.codex\config.toml`

	m.agents = []registry.DiscoveredAgent{
		{
			Key:               "windows:claude",
			Env:               winEnv,
			Spec:              registry.AgentSpec{ID: "claude", Name: "Claude Code", Tier: registry.TierCore},
			Installed:         true,
			Running:           true,
			InstallKind:       registry.InstallKindCLI,
			CLIPath:           `C:\Users\developer\AppData\Roaming\npm\claude.cmd`,
			PrimaryConfigPath: cfgPath1,
			ActiveProfileID:   "p1",
			ActiveProfile:     "Local Gateway",
			Visual: registry.VisualConfig{
				Model:         "claude-sonnet-4-5-20250929",
				BaseURL:       longEP1,
				GatewayActive: true,
			},
			OAuth: &registry.OAuthAccount{Active: true, Account: "dev.primary@gmail.com", Plan: "Max 20x"},
			Files: []registry.DiscoveredFile{
				{Spec: registry.ConfigFileSpec{Role: "settings", Label: "settings.json", Primary: true, Editable: true}, AbsPath: cfgPath1, Exists: true},
				{Spec: registry.ConfigFileSpec{Role: "mcp", Label: ".claude.json", Editable: true}, AbsPath: `C:\Users\developer\.claude.json`, Exists: true},
			},
		},
		{
			Key:               "windows:codex",
			Env:               winEnv,
			Spec:              registry.AgentSpec{ID: "codex", Name: "Codex CLI", Tier: registry.TierCore},
			Installed:         true,
			Running:           true,
			InstallKind:       registry.InstallKindCLI,
			CLIPath:           `C:\Users\developer\AppData\Roaming\npm\codex.cmd`,
			PrimaryConfigPath: cfgPath2,
			ActiveProfileID:   "p3",
			ActiveProfile:     "ChatGPT Official",
			Visual: registry.VisualConfig{
				Model:   "gpt-5.4",
				BaseURL: longEP2,
			},
			OAuth: &registry.OAuthAccount{Active: true, Account: "codex.pro@example.com", Plan: "ChatGPT Plus"},
			Files: []registry.DiscoveredFile{
				{Spec: registry.ConfigFileSpec{Role: "config", Label: "config.toml", Primary: true, Editable: true}, AbsPath: cfgPath2, Exists: true},
			},
		},
	}
	// 让左卡带更新条（多一行），右卡无更新条（更矮），验证同排两卡仍能等高并底对齐操作条
	m.agentVersions["windows:claude"] = registry.AgentVersionInfo{
		InstalledVersion: "v2.1.318",
		LatestVersion:    "v2.1.336",
		HasUpdate:        true,
	}
	m.agentVersions["windows:codex"] = registry.AgentVersionInfo{
		InstalledVersion: "v0.175.0",
		LatestVersion:    "v0.175.0",
		HasUpdate:        false,
	}
	m.configProfiles = []registry.ConfigProfile{
		{ID: "p1", EnvID: "windows", AgentID: "claude", Name: "Local Gateway", Kind: "gateway"},
		{ID: "p2", EnvID: "windows", AgentID: "claude", Name: "Official Account", Kind: "official"},
		{ID: "p3", EnvID: "windows", AgentID: "codex", Name: "ChatGPT Official", Kind: "official"},
		{ID: "p4", EnvID: "windows", AgentID: "codex", Name: "Relay API", Kind: "relay"},
	}

	p := uikit.PaletteFor(false)
	p.FontScale = 18.0 / 14.0
	// 1080×680 真实窗口：左侧 245px 侧栏占位 + 右侧主内容区（含顶部 46px + 底部 26px 壳层高度）
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Width(245), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				ui.Box().Style(s.Height(46), s.NoShrink(true))
				m.Render(p)
				ui.Box().Style(s.Height(26), s.NoShrink(true))
			})
		})
		h.Overlays().RenderAll(p)
	}, 1080, 680)
	defer tt.Close()
	tt.Frame()

	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("unexpected untracked reads in large-font agents grid: %v", untracked)
	}

	moreSuffix := " · " + i18n.T("t_agents_table_col_actions") + ": " + i18n.T("t_agents_table_more_actions")
	claudeMoreName := "Claude Code" + moreSuffix
	codexMoreName := "Codex CLI" + moreSuffix
	claudeProfMenu := "Claude Code · " + i18n.T("t_agents_table_col_profile") + ": " + i18n.T("t_profiles_menu_btn")
	codexProfMenu := "Codex CLI · " + i18n.T("t_agents_table_col_profile") + ": " + i18n.T("t_profiles_menu_btn")

	var (
		claudeMoreRect, codexMoreRect         ui.Rect
		claudeProfRect, codexProfRect         ui.Rect
		foundClaudeMore, foundCodexMore       bool
		foundClaudeProf, foundCodexProf       bool
		foundEndpointTip1, foundEndpointTip2  bool
	)
	for _, acc := range tt.AccessAll() {
		if acc.Offscreen {
			continue
		}
		switch acc.Name {
		case claudeMoreName:
			claudeMoreRect, foundClaudeMore = acc.Bounds, true
		case codexMoreName:
			codexMoreRect, foundCodexMore = acc.Bounds, true
		case claudeProfMenu:
			claudeProfRect, foundClaudeProf = acc.Bounds, true
		case codexProfMenu:
			codexProfRect, foundCodexProf = acc.Bounds, true
		}
		if strings.Contains(acc.Description, longEP1) {
			foundEndpointTip1 = true
		}
		if strings.Contains(acc.Description, longEP2) {
			foundEndpointTip2 = true
		}
	}

	if !foundClaudeMore || !foundCodexMore {
		t.Fatalf("expected both cards' More action buttons visible: claude=%v codex=%v", foundClaudeMore, foundCodexMore)
	}
	if codexMoreRect.X <= claudeMoreRect.X {
		t.Fatalf("expected side-by-side 2-column layout, got claude=%+v codex=%+v", claudeMoreRect, codexMoreRect)
	}
	// 核心验收：左右两张高度不同的卡片，底部操作条 Y 坐标与底边必须水平对齐
	if diffY := math.Abs(float64(claudeMoreRect.Y - codexMoreRect.Y)); diffY > 2.0 {
		t.Fatalf("expected side-by-side cards' bottom action rows aligned on Y axis, got claude.Y=%.1f codex.Y=%.1f (diff=%.1f)", claudeMoreRect.Y, codexMoreRect.Y, diffY)
	}
	if !foundClaudeProf || !foundCodexProf {
		t.Fatalf("expected both cards' Profiles menu buttons visible: claude=%v codex=%v", foundClaudeProf, foundCodexProf)
	}
	if diffProfY := math.Abs(float64(claudeProfRect.Y - codexProfRect.Y)); diffProfY > 2.0 {
		t.Fatalf("expected side-by-side cards' profile strips aligned on Y axis, got claude.Y=%.1f codex.Y=%.1f (diff=%.1f)", claudeProfRect.Y, codexProfRect.Y, diffProfY)
	}
	// 验证长端点可通过完整悬停 Tooltip 查看，未丢失 URL 尾部
	if !foundEndpointTip1 || !foundEndpointTip2 {
		t.Fatalf("expected full endpoint tooltips on both cards: ep1=%v ep2=%v", foundEndpointTip1, foundEndpointTip2)
	}
	// 验证端点文本可直接点击展开并完整可见（不截断为 38 字符）
	epRect, ok := tt.Find(longEP1)
	if !ok {
		t.Fatalf("expected untruncated endpoint text node %q to exist in card", longEP1)
	}
	tt.ClickAt(ui.Point{X: epRect.X + min(epRect.W/2, 24), Y: epRect.Y + epRect.H/2})
	tt.Frame()
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("unexpected untracked reads after expanding endpoint: %v", untracked)
	}

	// 验证卡片主入口可正常点击
	if err := tt.Click(claudeProfMenu); err != nil {
		t.Fatalf("click Claude Profiles menu failed: %v", err)
	}
	tt.Frame()
	if len(agentsTestMenuItems(tt)) == 0 {
		t.Fatal("expected Claude Profiles menu items to open")
	}
	agentsTestCloseMenu(tt)

	if err := tt.Click(codexMoreName); err != nil {
		t.Fatalf("click Codex More menu failed: %v", err)
	}
	tt.Frame()
	if len(agentsTestMenuItems(tt)) == 0 {
		t.Fatal("expected Codex More menu items to open")
	}
	agentsTestCloseMenu(tt)
}
