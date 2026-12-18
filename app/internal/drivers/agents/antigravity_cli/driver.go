package antigravitycli

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for Google Antigravity CLI (agy).
type Driver struct{}

var (
	_ contract.AgentDriver           = (*Driver)(nil)
	_ contract.AuthPolicyDriver      = (*Driver)(nil)
	_ contract.VersionSourceDriver   = (*Driver)(nil)
	_ contract.ProtocolProfileDriver = (*Driver)(nil)
	_ contract.OAuthAccountDriver    = (*Driver)(nil)
	_ contract.QuickstartMetaDriver  = (*Driver)(nil)
	_ contract.MCPFormatDriver       = (*Driver)(nil)
	_ contract.AutoCompactDriver     = (*Driver)(nil)
	_ contract.LifecycleSpecDriver   = (*Driver)(nil)
)

// New returns a new Antigravity CLI driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "antigravity_cli" }
func (*Driver) DisplayName() string { return "Antigravity CLI" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "api_key" }

func (*Driver) OfficialEndpoints() []string {
	return []string{
		"Google Antigravity",
		"https://cloudcode-pa.googleapis.com",
		"https://daily-cloudcode-pa.googleapis.com",
		"https://aicode.googleapis.com",
		"https://generativelanguage.googleapis.com",
	}
}

func (*Driver) EnvKeyNames() []string {
	return []string{"GEMINI_API_KEY"}
}

func (*Driver) AuthHintKeys() []string {
	return []string{"GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "antigravity-oauth-token"}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel:  "native",
		UnavailableMessage: "antigravity-cli latest version unavailable",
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
				Label:       "Antigravity CLI (agy update)",
				Command:     "agy update",
				DownloadURL: "https://antigravity.google",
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
	}
}

func (*Driver) OAuthProviderLabel() string                     { return "Google (Antigravity CLI)" }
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

func (*Driver) AutoCompactSpec() contract.AutoCompactSpec {
	return contract.AutoCompactSpec{
		Supported:       true,
		StorageKind:     contract.AutoCompactStorageEnv,
		KeyName:         "AGY_CLI_AUTO_COMPACT_OVERRIDE",
		FormatKind:      "agy_override",
		Placeholder:     "650K / 65% / 650000",
		DefaultLabelKey: "t_agents_compact_default_agy",
		NoteKey:         "t_agents_compact_note_agy_scope",
		Presets: []contract.AutoCompactPreset{
			{ID: "default", Value: "", LabelKey: "t_agents_compact_preset_agy_default", HintKey: "t_agents_compact_hint_agy_default"},
			{ID: "fast", Value: "384K", LabelKey: "t_agents_compact_preset_agy_fast", HintKey: "t_agents_compact_hint_agy_fast"},
			{ID: "sweet_spot", Value: "650K", LabelKey: "t_agents_compact_preset_agy_sweet", HintKey: "t_agents_compact_hint_agy_sweet", Recommended: true},
			{ID: "deep", Value: "720K", LabelKey: "t_agents_compact_preset_agy_deep", HintKey: "t_agents_compact_hint_agy_deep"},
		},
	}
}

func (*Driver) UninstallSpec() contract.UninstallSpec {
	return contract.UninstallSpec{
		BrewCasks:           []string{"antigravity-cli"},
		NativeLayoutKind:    "antigravity_cli",
		ExclusiveConfigDirs: []string{"home:.gemini/antigravity-cli"},
		SiblingAgentIDs:     []string{"antigravity"},
	}
}
