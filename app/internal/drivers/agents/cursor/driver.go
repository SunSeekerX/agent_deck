package cursor

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for Anysphere Cursor IDE.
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

// New returns a new Cursor driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "cursor" }
func (*Driver) DisplayName() string { return "Cursor IDE" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "api_key" }

func (*Driver) OfficialEndpoints() []string {
	return []string{"https://api2.cursor.sh"}
}

func (*Driver) EnvKeyNames() []string { return nil }

func (*Driver) AuthHintKeys() []string {
	return []string{"cursorAuth/cachedEmail", "cursorAuth/accessToken", "openaiBaseUrl"}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	ideSource := contract.ReleaseSourceSpec{
		Kind:        contract.ReleaseProbeJSONField,
		URL:         "https://api2.cursor.sh/updates/api/update/win32-x64-user/cursor/0.0.0/stable",
		JSONField:   "version",
		OverrideKey: "cursor_api",
		SourceLabel: "Cursor Official",
		ReleaseURL:  "https://www.cursor.com/downloads",
	}
	return contract.ReleaseChannelSpec{
		DesktopSources: []contract.ReleaseSourceSpec{ideSource},
		Sources:        []contract.ReleaseSourceSpec{ideSource},
		UpdateOptions: []contract.UpdateCommandSpec{
			{Channel: "winget", Label: "WinGet (Anysphere.Cursor)", Command: "winget upgrade --id Anysphere.Cursor -e", Platform: "windows"},
			{Channel: "download", Label: "Cursor Official Download", DownloadURL: "https://www.cursor.com/downloads"},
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

func (*Driver) OAuthCredentialFiles() []string {
	return []string{"Cursor/User/globalStorage/state.vscdb"}
}

func (*Driver) OAuthProviderLabel() string                     { return "Cursor Account" }
func (*Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot { return nil }

func (*Driver) QuickstartSpec() contract.QuickstartCapability {
	return contract.QuickstartCapability{
		Supported:      true,
		ManualOnly:     true,
		DefaultModel:   "claude-sonnet-4-5",
		ManualMenuPath: "Settings (Ctrl+Shift+J / Cmd+Shift+J) -> Models -> Override OpenAI Base URL",
	}
}

func (*Driver) MCPConfigFormat() string { return "json" }
func (*Driver) MCPTopKey() string       { return "mcpServers" }

func (*Driver) UninstallSpec() contract.UninstallSpec {
	return contract.UninstallSpec{
		WingetIDs:            []string{"Anysphere.Cursor"},
		ExclusiveConfigDirs:  []string{"appdata:Cursor"},
		SiblingAgentIDs:      []string{"cursor_cli"},
		SoftwareManagerQuery: "Cursor",
	}
}
