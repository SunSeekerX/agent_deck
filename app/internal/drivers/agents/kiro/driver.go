package kiro

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for AWS Kiro IDE and CLI.
type Driver struct{}

var (
	_ contract.AgentDriver           = (*Driver)(nil)
	_ contract.AuthPolicyDriver      = (*Driver)(nil)
	_ contract.VersionSourceDriver   = (*Driver)(nil)
	_ contract.ProtocolProfileDriver = (*Driver)(nil)
	_ contract.OAuthAccountDriver    = (*Driver)(nil)
	_ contract.MCPFormatDriver       = (*Driver)(nil)
)

// New returns a new Kiro driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "kiro" }
func (*Driver) DisplayName() string { return "Kiro" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "api_key" }

func (*Driver) OfficialEndpoints() []string {
	return []string{"AWS Kiro / CodeWhisperer"}
}

func (*Driver) EnvKeyNames() []string { return nil }

func (*Driver) AuthHintKeys() []string {
	return []string{"authMethod", "provider", "clientIdHash"}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel:  "native",
		UnavailableMessage: "kiro latest version unavailable",
		DesktopSources: []contract.ReleaseSourceSpec{
			{
				Kind:        contract.ReleaseProbeJSONField,
				URL:         "https://prod.download.desktop.kiro.dev/stable/metadata-win32-x64-user-stable.json",
				JSONField:   "currentRelease",
				OverrideKey: "kiro_ide",
				SourceLabel: "Kiro Official",
				ReleaseURL:  "https://kiro.dev/downloads/",
			},
		},
		Sources: []contract.ReleaseSourceSpec{
			{
				Kind:        contract.ReleaseProbeJSONField,
				URL:         "https://prod.download.cli.kiro.dev/stable/latest/manifest.json",
				JSONField:   "version",
				OverrideKey: "kiro_cli",
				SourceLabel: "Kiro CLI Official",
				ReleaseURL:  "https://kiro.dev/downloads/",
			},
		},
		UpdateOptions: []contract.UpdateCommandSpec{
			{Channel: "native", Label: "Kiro CLI (kiro-cli update)", Command: "kiro-cli update", CLIOnly: true},
			{Channel: "download", Label: "Kiro Official Download", DownloadURL: "https://kiro.dev/downloads/"},
		},
	}
}

func (*Driver) PrimaryProtocol() string      { return "kiro" }
func (*Driver) SupportedProtocols() []string { return []string{"kiro", "anthropic_messages"} }
func (*Driver) GatewayPathPrefix() string    { return "/proxy/kiro" }

func (*Driver) WireProtocol() contract.WireProtocolDescriptor {
	return contract.WireProtocolDescriptor{
		Code:        "kiro",
		Label:       "Amazon Kiro",
		WirePath:    "AWS EventStream",
		FixedNative: true,
	}
}

func (*Driver) OAuthCredentialFiles() []string {
	return []string{".aws/sso/cache/kiro-auth-token.json", "kiro-cli/data.sqlite3"}
}

func (*Driver) OAuthProviderLabel() string { return "AWS Kiro" }

func (*Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot {
	return []contract.OAuthProfileSlot{
		{
			Role:    "oauth_credentials",
			Label:   "Kiro Token (kiro-auth-token.json)",
			RelPath: ".aws/sso/cache/kiro-auth-token.json",
			BaseDir: "home",
			Path:    ".aws/sso/cache/kiro-auth-token.json",
			Format:  "json",
		},
	}
}

func (*Driver) MCPConfigFormat() string { return "json" }
func (*Driver) MCPTopKey() string       { return "mcpServers" }
