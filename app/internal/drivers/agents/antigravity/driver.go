package antigravity

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for Google Antigravity IDE and agy CLI.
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

// New returns a new Antigravity driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "antigravity" }
func (*Driver) DisplayName() string { return "Antigravity" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "api_key" }

func (*Driver) OfficialEndpoints() []string {
	return []string{"Google Antigravity"}
}

func (*Driver) EnvKeyNames() []string {
	return []string{"GEMINI_API_KEY"}
}

func (*Driver) AuthHintKeys() []string {
	return []string{"GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "antigravity-oauth-token"}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel: "native",
		SkipDesktopRemote: true,
		Sources: []contract.ReleaseSourceSpec{
			{
				Kind:         contract.ReleaseProbeJSONField,
				URL:          "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/windows_amd64.json",
				LinuxURL:     "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_amd64.json",
				JSONField:    "version",
				OverrideKey:  "agy_win",
				LinuxOverKey: "agy_linux",
				SourceLabel:  "Google Official",
				ReleaseURL:   "https://antigravity.google",
			},
		},
		UpdateOptions: []contract.UpdateCommandSpec{
			{
				Channel:     "native",
				Label:       "Antigravity CLI (Linux)",
				Command:     "curl -fsSL https://antigravity.google/cli/install.sh | bash",
				DownloadURL: "https://antigravity.google",
				Platform:    "wsl",
				CLIOnly:     true,
			},
			{
				Channel:     "download",
				Label:       "Antigravity Official Download",
				DownloadURL: "https://antigravity.google",
				Platform:    "windows",
				CLIOnly:     true,
			},
			{
				Channel:     "download",
				Label:       "Antigravity Official Download",
				DownloadURL: "https://antigravity.google",
				DesktopOnly: true,
			},
		},
	}
}

func (*Driver) PrimaryProtocol() string { return "gemini" }

func (*Driver) SupportedProtocols() []string {
	return []string{"antigravity_ccpa", "gemini", "anthropic_messages", "openai_responses"}
}

func (*Driver) GatewayPathPrefix() string { return "/proxy/antigravity" }

func (*Driver) WireProtocol() contract.WireProtocolDescriptor {
	return contract.WireProtocolDescriptor{
		Code:                 "antigravity_ccpa",
		Label:                "Antigravity CCPA",
		WirePath:             "CCPA / AICode",
		GatewayRelayFallback: "gemini_generate",
	}
}

func (*Driver) OAuthCredentialFiles() []string {
	return []string{
		".gemini/antigravity-cli/antigravity-oauth-token",
		".gemini/antigravity/antigravity-oauth-token",
		".gemini/antigravity-cli/google_accounts.json",
		"Antigravity/User/globalStorage/state.vscdb",
	}
}

func (*Driver) OAuthProviderLabel() string                     { return "Google (Antigravity)" }
func (*Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot { return nil }

func (*Driver) QuickstartSpec() contract.QuickstartCapability {
	return contract.QuickstartCapability{
		Supported:     true,
		DefaultModel:  "gemini-2.5-pro",
		ProtocolRule:  contract.QSProtocolFixed,
		FixedProtocol: "gemini",
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".gemini/antigravity-cli/settings.json"},
			{BaseDir: "home", RelPath: ".gemini/.env"},
		},
	}
}

func (*Driver) MCPConfigFormat() string { return "json" }
func (*Driver) MCPTopKey() string       { return "mcpServers" }
