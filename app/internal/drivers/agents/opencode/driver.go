package opencode

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for OpenCode.
type Driver struct{}

var (
	_ contract.AgentDriver           = (*Driver)(nil)
	_ contract.AuthPolicyDriver      = (*Driver)(nil)
	_ contract.VersionSourceDriver   = (*Driver)(nil)
	_ contract.ProtocolProfileDriver = (*Driver)(nil)
	_ contract.OAuthAccountDriver    = (*Driver)(nil)
	_ contract.QuickstartMetaDriver  = (*Driver)(nil)
	_ contract.MCPFormatDriver       = (*Driver)(nil)
	_ contract.LifecycleSpecDriver   = (*Driver)(nil)
)

// New returns a new OpenCode driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "opencode" }
func (*Driver) DisplayName() string { return "OpenCode CLI" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "api_key" }
func (*Driver) OfficialEndpoints() []string     { return nil }

func (*Driver) EnvKeyNames() []string {
	return []string{
		"ANTHROPIC_API_KEY",
		"OPENAI_API_KEY",
		"OPENROUTER_API_KEY",
		"GEMINI_API_KEY",
		"DEEPSEEK_API_KEY",
	}
}

func (*Driver) AuthHintKeys() []string {
	return []string{
		"provider",
		"model",
		"ANTHROPIC_API_KEY",
		"OPENAI_API_KEY",
		"OPENROUTER_API_KEY",
		"GEMINI_API_KEY",
		"DEEPSEEK_API_KEY",
	}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel:  "npm",
		UnavailableMessage: "opencode latest version unavailable",
		Sources: []contract.ReleaseSourceSpec{
			{
				Kind:        contract.ReleaseProbeNPM,
				Package:     "opencode-ai",
				SourceLabel: "npm",
				ReleaseURL:  "https://github.com/anomalyco/opencode/releases",
			},
			{
				Kind:        contract.ReleaseProbeGitHub,
				URL:         "https://api.github.com/repos/anomalyco/opencode/releases/latest",
				TagPrefix:   "v",
				OverrideKey: "opencode_github",
				SourceLabel: "GitHub Releases",
				ReleaseURL:  "https://github.com/anomalyco/opencode/releases",
			},
		},
		UpdateOptions: []contract.UpdateCommandSpec{
			{Channel: "npm", Label: "npm (opencode-ai)", Command: "npm install -g opencode-ai@latest"},
			{Channel: "bun", Label: "bun (opencode-ai)", Command: "bun install -g opencode-ai@latest"},
			{Channel: "native", Label: "OpenCode (opencode upgrade)", Command: "opencode upgrade"},
			{Channel: "scoop", Label: "Scoop (opencode)", Command: "scoop update opencode", Platform: "windows"},
		},
	}
}

func (*Driver) PrimaryProtocol() string { return "openai_chat" }

func (*Driver) SupportedProtocols() []string {
	return []string{"openai_chat", "openai_responses", "anthropic_messages", "gemini", "grok_responses"}
}

func (*Driver) GatewayPathPrefix() string { return "/proxy/opencode" }

func (*Driver) WireProtocol() contract.WireProtocolDescriptor {
	return contract.WireProtocolDescriptor{
		DetectFromConfig: true,
	}
}

func (*Driver) OAuthCredentialFiles() []string {
	return []string{"opencode/auth.json"}
}

func (*Driver) OAuthProviderLabel() string { return "OpenCode OAuth" }

func (*Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot {
	return []contract.OAuthProfileSlot{
		{
			Role:    "oauth_credentials",
			Label:   "OpenCode Auth (auth.json)",
			RelPath: "opencode/auth.json",
			BaseDir: "xdg_data",
			Path:    "opencode/auth.json",
			Format:  "json",
		},
	}
}

func (*Driver) QuickstartSpec() contract.QuickstartCapability {
	return contract.QuickstartCapability{
		Supported:    true,
		DefaultModel: "claude-sonnet-4-5",
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "xdg_config", RelPath: "opencode/opencode.json"},
		},
	}
}

func (*Driver) MCPConfigFormat() string { return "jsonc" }
func (*Driver) MCPTopKey() string       { return "mcp" }

func (*Driver) UninstallSpec() contract.UninstallSpec {
	return contract.UninstallSpec{
		NPMPackages:         []string{"opencode-ai", "@opencode/cli"},
		PNPMPackages:        []string{"opencode-ai", "@opencode/cli"},
		BunPackages:         []string{"opencode-ai", "@opencode/cli"},
		ScoopPackages:       []string{"opencode"},
		BrewFormulae:        []string{"opencode", "opencode-v2", "anomalyco/tap/opencode", "anomalyco/tap/opencode-v2"},
		NativeLayoutKind:    "opencode",
		ExclusiveConfigDirs: []string{"xdg_config:opencode", "xdg_data:opencode"},
		SiblingAgentIDs:     []string{"opencode_desktop"},
	}
}
