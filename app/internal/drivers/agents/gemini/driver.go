package gemini

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for Google Gemini CLI.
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

// New returns a new Gemini CLI driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "gemini" }
func (*Driver) DisplayName() string { return "Gemini CLI" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "oauth-personal" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "gemini-api-key" }

func (*Driver) OfficialEndpoints() []string {
	return []string{
		"https://generativelanguage.googleapis.com",
		"https://cloudcode-pa.googleapis.com",
	}
}

func (*Driver) EnvKeyNames() []string {
	return []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"}
}

func (*Driver) AuthHintKeys() []string {
	return []string{
		"GOOGLE_GEMINI_BASE_URL",
		"GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"CODE_ASSIST_ENDPOINT",
		"GOOGLE_GENAI_USE_VERTEXAI",
		"security.auth.selectedType",
	}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel: "npm",
		Sources: []contract.ReleaseSourceSpec{
			{
				Kind:        contract.ReleaseProbeNPM,
				Package:     "@google/gemini-cli",
				SourceLabel: "npm",
				ReleaseURL:  "https://github.com/google-gemini/gemini-cli/releases",
			},
		},
		UpdateOptions: []contract.UpdateCommandSpec{
			{Channel: "npm", Label: "npm (@google/gemini-cli)", Command: "npm install -g @google/gemini-cli@latest"},
			{Channel: "pnpm", Label: "pnpm (@google/gemini-cli)", Command: "pnpm add -g @google/gemini-cli@latest"},
			{Channel: "bun", Label: "bun (@google/gemini-cli)", Command: "bun install -g @google/gemini-cli@latest"},
		},
	}
}

func (*Driver) PrimaryProtocol() string      { return "gemini" }
func (*Driver) SupportedProtocols() []string { return []string{"gemini"} }
func (*Driver) GatewayPathPrefix() string    { return "/proxy/gemini" }

func (*Driver) WireProtocol() contract.WireProtocolDescriptor {
	return contract.WireProtocolDescriptor{
		Code:                 "gemini_generate",
		Label:                "Gemini Generate",
		WirePath:             "/v1beta/models",
		SupportsInteractions: true,
	}
}

func (*Driver) OAuthCredentialFiles() []string {
	return []string{".gemini/oauth_creds.json", ".gemini/google_accounts.json"}
}

func (*Driver) OAuthProviderLabel() string { return "Google OAuth" }

func (*Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot {
	return []contract.OAuthProfileSlot{
		{
			Role:    "oauth_credentials",
			Label:   "Gemini OAuth (oauth_creds.json)",
			RelPath: ".gemini/oauth_creds.json",
			BaseDir: "home",
			Path:    ".gemini/oauth_creds.json",
			Format:  "json",
		},
		{
			Role:    "oauth_accounts",
			Label:   "Gemini Accounts (google_accounts.json)",
			RelPath: ".gemini/google_accounts.json",
			BaseDir: "home",
			Path:    ".gemini/google_accounts.json",
			Format:  "json",
		},
	}
}

func (*Driver) QuickstartSpec() contract.QuickstartCapability {
	return contract.QuickstartCapability{
		Supported:     true,
		DefaultModel:  "gemini-2.5-pro",
		ProtocolRule:  contract.QSProtocolFixed,
		FixedProtocol: "gemini",
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".gemini/.env"},
			{BaseDir: "home", RelPath: ".gemini/settings.json"},
		},
	}
}

func (*Driver) MCPConfigFormat() string { return "json" }
func (*Driver) MCPTopKey() string       { return "mcpServers" }

func (*Driver) UninstallSpec() contract.UninstallSpec {
	return contract.UninstallSpec{
		NPMPackages:     []string{"@google/gemini-cli"},
		PNPMPackages:    []string{"@google/gemini-cli"},
		BunPackages:     []string{"@google/gemini-cli"},
		BrewFormulae:    []string{"gemini-cli"},
		SiblingAgentIDs: []string{"antigravity", "antigravity_cli"},
	}
}
