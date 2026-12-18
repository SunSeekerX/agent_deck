package contract_test

import (
	"slices"
	"sync"
	"testing"

	"agent_deck/internal/drivers/agents/all"
	"agent_deck/internal/drivers/agents/contract"
)

func TestDefaultRegistryRegistersAllTier1AndTier2Drivers(t *testing.T) {
	all.RegisterAll(contract.DefaultRegistry)

	tier1IDs := []string{
		"claude",
		"codex",
		"grokbuild",
		"gemini",
		"kiro",
		"kiro_cli",
		"cursor",
		"cursor_cli",
		"opencode",
		"antigravity",
		"antigravity_cli",
	}
	tier2IDs := []string{
		"claude_desktop",
		"codex_desktop",
		"opencode_desktop",
		"copilot",
		"vscode_copilot",
		"cline",
		"roo",
		"hermes",
		"pi",
		"omp",
		"kimi",
		"openclaw",
		"openclaw_desktop",
		"workbuddy",
		"codebuddy",
		"zcode",
		"zcode_cli",
		"mcode",
		"dsh",
		"aider",
		"goose",
		"goose_desktop",
		"continue",
		"kilocode",
		"cody",
		"windsurf",
		"amazon_q",
		"zed",
		// 51 ecosystem tier-2 drivers
		"droid",
		"qwen_code",
		"crush",
		"forge",
		"kode",
		"openhands",
		"openinterpreter",
		"trae",
		"trae_cli",
		"qoder",
		"qoder_cli",
		"jetbrains",
		"warp",
		"warp_cli",
		"dyad",
		"cline_cli",
		"kilo_cli",
		"amp",
		"amp_ext",
		"auggie",
		"augment",
		"mimo_code",
		"mimo_desktop",
		"mistral_vibe",
		"junie",
		"comate",
		"codebuff",
		"letta_code",
		"void",
		"gptme",
		"nanocoder",
		"jcode",
		"claurst",
		"claw_code",
		"every_code",
		"plandex",
		"codewhale",
		"ante",
		"fx",
		"openharness",
		"tabby",
		"twinny",
		"zeroclaw",
		"zeroclaw_desktop",
		"picoclaw",
		"nanobot",
		"nanoclaw",
		"chatbox",
		"cherry_studio",
		"lobehub",
		"lobehub_cli",
	}

	gotAll := contract.DefaultRegistry.All()
	wantTotal := len(tier1IDs) + len(tier2IDs)
	if len(gotAll) != wantTotal {
		t.Fatalf("expected %d registered drivers, got %d (IDs=%v)", wantTotal, len(gotAll), contract.DefaultRegistry.IDs())
	}

	for _, id := range tier1IDs {
		drv, ok := contract.DefaultRegistry.Get(id)
		if !ok {
			t.Fatalf("tier-1 driver %q not registered", id)
		}
		if drv.Tier() != contract.TierCore {
			t.Errorf("driver %q expected tier %d, got %d", id, contract.TierCore, drv.Tier())
		}
		if drv.DisplayName() == "" {
			t.Errorf("driver %q has empty display name", id)
		}
	}

	for _, id := range tier2IDs {
		drv, ok := contract.DefaultRegistry.Get(id)
		if !ok {
			t.Fatalf("tier-2 declarative driver %q not registered", id)
		}
		if drv.Tier() != contract.TierExtended {
			t.Errorf("driver %q expected tier %d, got %d", id, contract.TierExtended, drv.Tier())
		}
		if drv.DisplayName() == "" {
			t.Errorf("driver %q has empty display name", id)
		}
	}

	ids := contract.DefaultRegistry.IDs()
	if !slices.IsSorted(ids) {
		t.Fatalf("expected Registry.IDs() sorted ascending, got %v", ids)
	}
}

func TestTier1DriversExposeExpectedOfficialMetadata(t *testing.T) {
	reg := contract.NewRegistry()
	all.RegisterAll(reg)

	// Alias resolution: "grok" -> "grokbuild"
	if got := reg.ResolveID(" GROK "); got != "grokbuild" {
		t.Fatalf("expected alias GROK to resolve to grokbuild, got %q", got)
	}
	if drv, ok := reg.Get("grok"); !ok || drv.ID() != "grokbuild" {
		t.Fatalf("expected Get(grok) to return grokbuild driver, got ok=%v drv=%v", ok, drv)
	}

	type expectation struct {
		id              string
		officialAuth    string
		apiKeyAuth      string
		primaryEndpoint string
		primaryProto    string
		gatewayPrefix   string
		mcpFormat       string
		mcpTopKey       string
		oauthProvider   string
		hasRemoteCLI    bool
		hasRemoteDesk   bool
		hasQuickstart   bool
	}
	cases := []expectation{
		{
			id: "claude", officialAuth: "oauth", apiKeyAuth: "auth_token",
			primaryEndpoint: "https://api.anthropic.com", primaryProto: "anthropic_messages",
			gatewayPrefix: "/proxy/claude", mcpFormat: "json", mcpTopKey: "mcpServers",
			oauthProvider: "Anthropic Claude", hasRemoteCLI: true, hasRemoteDesk: true, hasQuickstart: true,
		},
		{
			id: "codex", officialAuth: "chatgpt", apiKeyAuth: "api_key",
			primaryEndpoint: "https://api.openai.com/v1", primaryProto: "openai_responses",
			gatewayPrefix: "/proxy/codex", mcpFormat: "toml", mcpTopKey: "mcp_servers",
			oauthProvider: "OpenAI ChatGPT", hasRemoteCLI: true, hasRemoteDesk: false, hasQuickstart: true,
		},
		{
			id: "grokbuild", officialAuth: "oauth", apiKeyAuth: "api_key",
			primaryEndpoint: "https://api.x.ai/v1", primaryProto: "grok_responses",
			gatewayPrefix: "/proxy/grokbuild", mcpFormat: "toml", mcpTopKey: "mcp_servers",
			oauthProvider: "xAI OIDC", hasRemoteCLI: true, hasRemoteDesk: true, hasQuickstart: true,
		},
		{
			id: "gemini", officialAuth: "oauth-personal", apiKeyAuth: "gemini-api-key",
			primaryEndpoint: "https://generativelanguage.googleapis.com", primaryProto: "gemini",
			gatewayPrefix: "/proxy/gemini", mcpFormat: "json", mcpTopKey: "mcpServers",
			oauthProvider: "Google OAuth", hasRemoteCLI: true, hasRemoteDesk: true, hasQuickstart: true,
		},
		{
			id: "kiro", officialAuth: "", apiKeyAuth: "api_key",
			primaryEndpoint: "AWS Kiro / CodeWhisperer", primaryProto: "kiro",
			gatewayPrefix: "/proxy/kiro", mcpFormat: "json", mcpTopKey: "mcpServers",
			oauthProvider: "AWS Kiro", hasRemoteCLI: true, hasRemoteDesk: true, hasQuickstart: false,
		},
		{
			id: "kiro_cli", officialAuth: "", apiKeyAuth: "api_key",
			primaryEndpoint: "AWS Kiro / CodeWhisperer", primaryProto: "kiro",
			gatewayPrefix: "/proxy/kiro", mcpFormat: "json", mcpTopKey: "mcpServers",
			oauthProvider: "AWS Kiro CLI", hasRemoteCLI: true, hasRemoteDesk: true, hasQuickstart: false,
		},
		{
			id: "cursor", officialAuth: "", apiKeyAuth: "api_key",
			primaryEndpoint: "https://api2.cursor.sh", primaryProto: "cursor",
			gatewayPrefix: "/proxy/cursor", mcpFormat: "json", mcpTopKey: "mcpServers",
			oauthProvider: "Cursor Account", hasRemoteCLI: true, hasRemoteDesk: true, hasQuickstart: true,
		},
		{
			id: "cursor_cli", officialAuth: "", apiKeyAuth: "api_key",
			primaryEndpoint: "https://api2.cursor.sh", primaryProto: "cursor",
			gatewayPrefix: "/proxy/cursor", mcpFormat: "json", mcpTopKey: "mcpServers",
			oauthProvider: "", hasRemoteCLI: false, hasRemoteDesk: false, hasQuickstart: false,
		},
		{
			id: "opencode", officialAuth: "", apiKeyAuth: "api_key",
			primaryEndpoint: "", primaryProto: "openai_chat",
			gatewayPrefix: "/proxy/opencode", mcpFormat: "jsonc", mcpTopKey: "mcp",
			oauthProvider: "OpenCode OAuth", hasRemoteCLI: true, hasRemoteDesk: true, hasQuickstart: true,
		},
		{
			id: "antigravity", officialAuth: "", apiKeyAuth: "api_key",
			primaryEndpoint: "Google Antigravity", primaryProto: "gemini",
			gatewayPrefix: "/proxy/antigravity", mcpFormat: "json", mcpTopKey: "mcpServers",
			oauthProvider: "Google (Antigravity)", hasRemoteCLI: false, hasRemoteDesk: false, hasQuickstart: true,
		},
		{
			id: "antigravity_cli", officialAuth: "", apiKeyAuth: "api_key",
			primaryEndpoint: "Google Antigravity", primaryProto: "gemini",
			gatewayPrefix: "/proxy/antigravity", mcpFormat: "json", mcpTopKey: "mcpServers",
			oauthProvider: "Google (Antigravity CLI)", hasRemoteCLI: true, hasRemoteDesk: true, hasQuickstart: true,
		},
	}

	for _, tc := range cases {
		auth, ok := reg.LookupAuthPolicy(tc.id)
		if !ok {
			t.Fatalf("%s: expected AuthPolicyDriver", tc.id)
		}
		if auth.DefaultOfficialAuthMode() != tc.officialAuth {
			t.Errorf("%s: officialAuth=%q want %q", tc.id, auth.DefaultOfficialAuthMode(), tc.officialAuth)
		}
		if auth.DefaultAPIKeyAuthMode() != tc.apiKeyAuth {
			t.Errorf("%s: apiKeyAuth=%q want %q", tc.id, auth.DefaultAPIKeyAuthMode(), tc.apiKeyAuth)
		}
		if tc.primaryEndpoint != "" {
			eps := auth.OfficialEndpoints()
			if len(eps) == 0 || eps[0] != tc.primaryEndpoint {
				t.Errorf("%s: endpoints=%v want first=%q", tc.id, eps, tc.primaryEndpoint)
			}
		}

		proto, ok := reg.LookupProtocolProfile(tc.id)
		if !ok {
			t.Fatalf("%s: expected ProtocolProfileDriver", tc.id)
		}
		if proto.PrimaryProtocol() != tc.primaryProto {
			t.Errorf("%s: primaryProto=%q want %q", tc.id, proto.PrimaryProtocol(), tc.primaryProto)
		}
		if proto.GatewayPathPrefix() != tc.gatewayPrefix {
			t.Errorf("%s: gatewayPrefix=%q want %q", tc.id, proto.GatewayPathPrefix(), tc.gatewayPrefix)
		}

		mcp, ok := reg.LookupMCPFormat(tc.id)
		if !ok {
			t.Fatalf("%s: expected MCPFormatDriver", tc.id)
		}
		if mcp.MCPConfigFormat() != tc.mcpFormat || mcp.MCPTopKey() != tc.mcpTopKey {
			t.Errorf("%s: mcp=(%q,%q) want (%q,%q)", tc.id, mcp.MCPConfigFormat(), mcp.MCPTopKey(), tc.mcpFormat, tc.mcpTopKey)
		}

		if tc.oauthProvider != "" {
			oauth, ok := reg.LookupOAuthAccount(tc.id)
			if !ok {
				t.Fatalf("%s: expected OAuthAccountDriver", tc.id)
			}
			if oauth.OAuthProviderLabel() != tc.oauthProvider {
				t.Errorf("%s: oauthProvider=%q want %q", tc.id, oauth.OAuthProviderLabel(), tc.oauthProvider)
			}
			if len(oauth.OAuthCredentialFiles()) == 0 {
				t.Errorf("%s: expected non-empty OAuthCredentialFiles", tc.id)
			}
		} else if _, ok := reg.LookupOAuthAccount(tc.id); ok {
			t.Errorf("%s: unexpected OAuthAccountDriver", tc.id)
		}

		ver, ok := reg.LookupVersionSource(tc.id)
		if !ok {
			t.Fatalf("%s: expected VersionSourceDriver", tc.id)
		}
		rc := ver.ReleaseChannel()
		if rc.HasRemoteSources(false) != tc.hasRemoteCLI {
			t.Errorf("%s: HasRemoteSources(cli)=%v want %v", tc.id, rc.HasRemoteSources(false), tc.hasRemoteCLI)
		}
		if rc.HasRemoteSources(true) != tc.hasRemoteDesk {
			t.Errorf("%s: HasRemoteSources(desktop)=%v want %v", tc.id, rc.HasRemoteSources(true), tc.hasRemoteDesk)
		}

		_, gotQS := reg.LookupQuickstartMeta(tc.id)
		if gotQS != tc.hasQuickstart {
			t.Errorf("%s: LookupQuickstartMeta=%v want %v", tc.id, gotQS, tc.hasQuickstart)
		}
	}
}

func TestDeclarativeCapabilitiesAndISPBorders(t *testing.T) {
	reg := contract.NewRegistry()
	all.RegisterAll(reg)

	// Alias resolution: "trae_cn" -> "trae"
	if got := reg.ResolveID(" TRAE_CN "); got != "trae" {
		t.Fatalf("expected alias TRAE_CN to resolve to trae, got %q", got)
	}
	if drv, ok := reg.Get("trae_cn"); !ok || drv.ID() != "trae" {
		t.Fatalf("expected Get(trae_cn) to return trae driver, got ok=%v drv=%v", ok, drv)
	}

	// MCPFormatDriver ISP boundaries: agents without MCP sync must NOT expose MCPFormatDriver
	for _, noMCP := range []string{
		"aider", "pi", "cody",
		"openhands", "dyad", "letta_code", "claurst", "plandex", "tabby",
		"twinny", "picoclaw", "nanoclaw", "chatbox", "cherry_studio", "lobehub", "lobehub_cli",
	} {
		if _, ok := reg.LookupMCPFormat(noMCP); ok {
			t.Errorf("%s: should not expose MCPFormatDriver", noMCP)
		}
	}
	// Specific non-default MCP formats
	wantMCP := map[string][2]string{
		"vscode_copilot":   {"jsonc", "servers"},
		"zed":              {"jsonc", "context_servers"},
		"hermes":           {"yaml", "mcp_servers"},
		"goose":            {"yaml", "extensions"},
		"continue":         {"yaml", "mcpServers"},
		"crush":            {"json", "mcp"},
		"openinterpreter":  {"toml", "mcp_servers"},
		"trae_cli":         {"yaml", "mcp_servers"},
		"kilo_cli":         {"jsonc", "mcp"},
		"amp":              {"json", "amp.mcpServers"},
		"amp_ext":          {"json", "amp.mcpServers"},
		"mimo_code":        {"jsonc", "mcp"},
		"mimo_desktop":     {"jsonc", "mcp"},
		"mistral_vibe":     {"toml", "mcp_servers"},
		"gptme":            {"toml", "mcp.servers"},
		"every_code":       {"toml", "mcp_servers"},
		"openharness":      {"json", "mcp_servers"},
		"zeroclaw":         {"toml", "mcp.servers"},
		"zeroclaw_desktop": {"toml", "mcp.servers"},
		"nanobot":          {"json", "tools.mcpServers"},
	}
	for id, pair := range wantMCP {
		mcp, ok := reg.LookupMCPFormat(id)
		if !ok {
			t.Fatalf("%s: expected MCPFormatDriver", id)
		}
		if mcp.MCPConfigFormat() != pair[0] || mcp.MCPTopKey() != pair[1] {
			t.Errorf("%s: mcp=(%q,%q) want (%q,%q)", id, mcp.MCPConfigFormat(), mcp.MCPTopKey(), pair[0], pair[1])
		}
	}

	// Copilot CLI captures .copilot/hosts.json in profiles; VS Code Copilot must NOT.
	if cop, ok := reg.LookupOAuthAccount("copilot"); !ok || len(cop.ProfileOAuthSlots()) == 0 {
		t.Fatalf("copilot: expected ProfileOAuthSlots")
	}
	if vsc, ok := reg.LookupOAuthAccount("vscode_copilot"); !ok || len(vsc.ProfileOAuthSlots()) != 0 {
		t.Fatalf("vscode_copilot: expected OAuthAccountDriver without ProfileOAuthSlots")
	}
	// Claude Desktop must NOT expose OAuthAccountDriver or remote version feeds.
	if _, ok := reg.LookupOAuthAccount("claude_desktop"); ok {
		t.Errorf("claude_desktop: must not expose OAuthAccountDriver")
	}
	if cdVer, ok := reg.LookupVersionSource("claude_desktop"); !ok || cdVer.ReleaseChannel().HasRemoteSources(true) {
		t.Errorf("claude_desktop: expected update options without remote feed")
	}

	// Standalone & promoted quickstart targets resolve cleanly.
	for _, target := range []string{
		"vscode_claude", "codex_desktop", "universal", "droid", "qwen_code",
		"crush", "forge", "kode", "openhands", "openinterpreter",
		"trae", "trae_cn", "trae_cli", "qoder", "jetbrains", "warp", "dyad",
		"cline_cli", "kilo_cli", "mimo_code", "mimo_desktop", "mistral_vibe",
		"gptme", "nanocoder", "jcode", "claurst", "claw_code", "every_code",
		"codewhale", "ante", "openharness", "zeroclaw", "zeroclaw_desktop",
		"picoclaw", "nanobot", "letta_code",
	} {
		if spec, ok := reg.LookupQuickstartSpec(target); !ok || !spec.Supported {
			t.Errorf("standalone quickstart target %q missing or unsupported", target)
		}
	}
}

func TestRegistryConcurrencySafety(t *testing.T) {
	reg := contract.NewRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			all.RegisterAll(reg)
			_ = reg.All()
			_ = reg.IDs()
			_, _ = reg.Get("claude")
			_, _ = reg.Get("grok")
			_, _ = reg.LookupAuthPolicy("codex")
			_, _ = reg.LookupVersionSource("gemini")
			_, _ = reg.LookupProtocolProfile("kiro")
			_, _ = reg.LookupOAuthAccount("antigravity")
			_, _ = reg.LookupQuickstartSpec("droid")
			_, _ = reg.LookupMCPFormat("zed")
		}()
	}
	wg.Wait()
}
