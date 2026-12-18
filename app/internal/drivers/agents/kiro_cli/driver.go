package kirocli

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for AWS Kiro CLI (kiro-cli).
type Driver struct{}

var (
	_ contract.AgentDriver           = (*Driver)(nil)
	_ contract.AuthPolicyDriver      = (*Driver)(nil)
	_ contract.VersionSourceDriver   = (*Driver)(nil)
	_ contract.ProtocolProfileDriver = (*Driver)(nil)
	_ contract.OAuthAccountDriver    = (*Driver)(nil)
	_ contract.MCPFormatDriver       = (*Driver)(nil)
	_ contract.LifecycleSpecDriver   = (*Driver)(nil)
)

// New returns a new Kiro CLI driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "kiro_cli" }
func (*Driver) DisplayName() string { return "Kiro CLI" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "api_key" }

func (*Driver) OfficialEndpoints() []string {
	return []string{
		"AWS Kiro / CodeWhisperer",
		"https://codewhisperer.us-east-1.amazonaws.com",
		"https://q.us-east-1.amazonaws.com",
		"https://q.eu-central-1.amazonaws.com",
		"*.amazonaws.com",
		"*.kiro.dev",
	}
}

func (*Driver) EnvKeyNames() []string { return nil }

func (*Driver) AuthHintKeys() []string {
	return []string{"authMethod", "provider"}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel:  "native",
		UnavailableMessage: "kiro-cli latest version unavailable",
		Sources: []contract.ReleaseSourceSpec{
			{
				Kind:        contract.ReleaseProbeJSONField,
				URL:         "https://prod.download.cli.kiro.dev/stable/latest/manifest.json",
				JSONField:   "version",
				OverrideKey: "kiro_cli",
				SourceLabel: "Kiro CLI Official",
				ReleaseURL:  "https://kiro.dev/cli/",
			},
		},
		UpdateOptions: []contract.UpdateCommandSpec{
			{Channel: "native", Label: "Kiro CLI (kiro-cli update)", Command: "kiro-cli update"},
			{Channel: "download", Label: "Kiro CLI Official Download", DownloadURL: "https://kiro.dev/cli/"},
		},
	}
}

func (*Driver) PrimaryProtocol() string      { return "kiro" }
func (*Driver) SupportedProtocols() []string {
	return []string{"kiro", "kiro_eventstream", "anthropic_messages"}
}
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
	return []string{"kiro-cli/data.sqlite3"}
}

func (*Driver) OAuthProviderLabel() string                     { return "AWS Kiro CLI" }
func (*Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot { return nil }

func (*Driver) MCPConfigFormat() string { return "json" }
func (*Driver) MCPTopKey() string       { return "mcpServers" }

func (*Driver) UninstallSpec() contract.UninstallSpec {
	return contract.UninstallSpec{
		NativeLayoutKind:    "kiro_cli",
		ExclusiveConfigDirs: []string{"localappdata:Kiro-Cli", "xdg_data:kiro-cli"},
		SiblingAgentIDs:     []string{"kiro"},
	}
}
