package codex

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for OpenAI Codex CLI.
type Driver struct{}

var (
	_ contract.AgentDriver           = (*Driver)(nil)
	_ contract.AuthPolicyDriver      = (*Driver)(nil)
	_ contract.VersionSourceDriver   = (*Driver)(nil)
	_ contract.ProtocolProfileDriver = (*Driver)(nil)
	_ contract.OAuthAccountDriver    = (*Driver)(nil)
	_ contract.QuickstartMetaDriver  = (*Driver)(nil)
	_ contract.MCPFormatDriver       = (*Driver)(nil)
)

// New returns a new Codex CLI driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "codex" }
func (*Driver) DisplayName() string { return "Codex CLI" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "chatgpt" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "api_key" }

func (*Driver) OfficialEndpoints() []string {
	return []string{
		"https://api.openai.com/v1",
		"https://chatgpt.com/backend-api/codex",
	}
}

func (*Driver) EnvKeyNames() []string {
	return []string{"OPENAI_API_KEY"}
}

func (*Driver) AuthHintKeys() []string {
	return []string{
		"model_provider",
		"openai_base_url",
		"chatgpt_base_url",
		"OPENAI_BASE_URL",
		"OPENAI_API_KEY",
		"auth_mode",
		"requires_openai_auth",
		"env_key",
	}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel:  "npm",
		SkipDesktopRemote:  true,
		UnavailableMessage: "codex latest version unavailable",
		Sources: []contract.ReleaseSourceSpec{
			{
				Kind:        contract.ReleaseProbeGitHub,
				URL:         "https://api.github.com/repos/openai/codex/releases/latest",
				TagPrefix:   "rust-v",
				OverrideKey: "codex_github",
				SourceLabel: "GitHub Releases",
				ReleaseURL:  "https://github.com/openai/codex/releases",
			},
			{
				Kind:        contract.ReleaseProbeNPM,
				Package:     "@openai/codex",
				SourceLabel: "npm",
				ReleaseURL:  "https://www.npmjs.com/package/@openai/codex",
			},
		},
		UpdateOptions: []contract.UpdateCommandSpec{
			{Channel: "npm", Label: "npm (@openai/codex)", Command: "npm install -g @openai/codex@latest"},
			{Channel: "pnpm", Label: "pnpm (@openai/codex)", Command: "pnpm add -g @openai/codex@latest"},
			{Channel: "bun", Label: "bun (@openai/codex)", Command: "bun install -g @openai/codex@latest"},
			{Channel: "winget", Label: "WinGet (OpenAI.Codex)", Command: "winget upgrade --id OpenAI.Codex -e", Platform: "windows"},
			{
				Channel:        "desktop",
				Label:          "Microsoft Store (Codex Desktop)",
				Command:        "winget upgrade 9PLM9XGG6VKS --source msstore",
				DownloadURL:    "ms-windows-store://pdp/?ProductId=9PLM9XGG6VKS",
				Platform:       "windows",
				RequireDesktop: true,
			},
		},
	}
}

func (*Driver) PrimaryProtocol() string      { return "openai_responses" }
func (*Driver) SupportedProtocols() []string { return []string{"openai_responses", "openai_chat"} }
func (*Driver) GatewayPathPrefix() string    { return "/proxy/codex" }

func (*Driver) WireProtocol() contract.WireProtocolDescriptor {
	return contract.WireProtocolDescriptor{
		Code:              "openai_responses",
		Label:             "OpenAI Responses",
		WirePath:          "/v1/responses",
		AllowVendorRefine: true,
		AllowChatFallback: true,
	}
}

func (*Driver) OAuthCredentialFiles() []string {
	return []string{".codex/auth.json"}
}

func (*Driver) OAuthProviderLabel() string { return "OpenAI ChatGPT" }

func (*Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot {
	return []contract.OAuthProfileSlot{
		{
			Role:    "auth",
			Label:   "Codex Auth (auth.json)",
			RelPath: ".codex/auth.json",
			BaseDir: "home",
			Path:    ".codex/auth.json",
			Format:  "json",
		},
	}
}

func (*Driver) QuickstartSpec() contract.QuickstartCapability {
	return contract.QuickstartCapability{
		Supported:     true,
		DefaultModel:  "gpt-5.4",
		ProtocolRule:  contract.QSProtocolFixed,
		FixedProtocol: "openai_responses",
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".codex/config.toml"},
			{BaseDir: "home", RelPath: ".codex/auth.json"},
		},
	}
}

func (*Driver) MCPConfigFormat() string { return "toml" }
func (*Driver) MCPTopKey() string       { return "mcp_servers" }
