package cursorcli

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for Anysphere Cursor CLI (cursor-agent / agent).
type Driver struct{}

var (
	_ contract.AgentDriver           = (*Driver)(nil)
	_ contract.AuthPolicyDriver      = (*Driver)(nil)
	_ contract.VersionSourceDriver   = (*Driver)(nil)
	_ contract.ProtocolProfileDriver = (*Driver)(nil)
	_ contract.MCPFormatDriver       = (*Driver)(nil)
	_ contract.LifecycleSpecDriver   = (*Driver)(nil)
)

// New returns a new Cursor CLI driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "cursor_cli" }
func (*Driver) DisplayName() string { return "Cursor CLI" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "api_key" }

func (*Driver) OfficialEndpoints() []string {
	return []string{"https://api2.cursor.sh"}
}

func (*Driver) EnvKeyNames() []string {
	return []string{"CURSOR_API_KEY"}
}

func (*Driver) AuthHintKeys() []string {
	return []string{"CURSOR_API_KEY", "CURSOR_API_ENDPOINT"}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel: "native",
		UpdateOptions: []contract.UpdateCommandSpec{
			{Channel: "native", Label: "Cursor CLI (cursor-agent update)", Command: "cursor-agent update"},
			{Channel: "download", Label: "Cursor CLI Docs", DownloadURL: "https://docs.cursor.com/en/cli/overview"},
		},
	}
}

func (*Driver) PrimaryProtocol() string      { return "cursor" }
func (*Driver) SupportedProtocols() []string { return []string{"cursor", "openai_chat"} }
func (*Driver) GatewayPathPrefix() string    { return "/proxy/cursor" }

func (*Driver) WireProtocol() contract.WireProtocolDescriptor {
	return contract.WireProtocolDescriptor{
		Code:        "cursor",
		Label:       "Cursor Agent",
		WirePath:    "Connect / Protobuf",
		FixedNative: true,
	}
}

func (*Driver) MCPConfigFormat() string { return "json" }
func (*Driver) MCPTopKey() string       { return "mcpServers" }

func (*Driver) UninstallSpec() contract.UninstallSpec {
	return contract.UninstallSpec{
		NativeLayoutKind:    "cursor_cli",
		ExclusiveConfigDirs: []string{"localappdata:cursor-agent"},
		SiblingAgentIDs:     []string{"cursor"},
	}
}
