package claude

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for Anthropic Claude Code.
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

// New returns a new Claude Code driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "claude" }
func (*Driver) DisplayName() string { return "Claude Code" }
func (*Driver) Tier() int           { return contract.TierCore }

func (*Driver) DefaultOfficialAuthMode() string { return "oauth" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "auth_token" }

func (*Driver) OfficialEndpoints() []string {
	return []string{"https://api.anthropic.com"}
}

func (*Driver) EnvKeyNames() []string {
	return []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}
}

func (*Driver) AuthHintKeys() []string {
	return []string{
		"ANTHROPIC_BASE_URL",
		"ANTHROPIC_API_KEY",
		"ANTHROPIC_AUTH_TOKEN",
		"CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_USE_BEDROCK",
		"CLAUDE_CODE_USE_VERTEX",
		"CLAUDE_CODE_USE_FOUNDRY",
		"apiKeyHelper",
	}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel:  "native",
		UnavailableMessage: "claude latest version unavailable",
		Sources: []contract.ReleaseSourceSpec{
			{
				Kind:        contract.ReleaseProbePlainText,
				URL:         "https://downloads.claude.ai/claude-code-releases/latest",
				OverrideKey: "claude_gcs",
				SourceLabel: "Anthropic Official",
				ReleaseURL:  "https://docs.anthropic.com/en/docs/claude-code",
			},
			{
				Kind:        contract.ReleaseProbeNPM,
				Package:     "@anthropic-ai/claude-code",
				SourceLabel: "npm",
				ReleaseURL:  "https://www.npmjs.com/package/@anthropic-ai/claude-code",
			},
		},
		UpdateOptions: []contract.UpdateCommandSpec{
			{Channel: "native", Label: "Claude Native (claude update)", Command: "claude update"},
			{Channel: "winget", Label: "WinGet (Anthropic.ClaudeCode)", Command: "winget upgrade --id Anthropic.ClaudeCode -e", Platform: "windows"},
			{Channel: "npm", Label: "npm (@anthropic-ai/claude-code)", Command: "npm install -g @anthropic-ai/claude-code@latest"},
			{Channel: "pnpm", Label: "pnpm (@anthropic-ai/claude-code)", Command: "pnpm add -g @anthropic-ai/claude-code@latest"},
		},
	}
}

func (*Driver) PrimaryProtocol() string      { return "anthropic_messages" }
func (*Driver) SupportedProtocols() []string { return []string{"anthropic_messages"} }
func (*Driver) GatewayPathPrefix() string    { return "/proxy/claude" }

func (*Driver) WireProtocol() contract.WireProtocolDescriptor {
	return contract.WireProtocolDescriptor{
		Code:              "claude_messages",
		Label:             "Claude Messages",
		WirePath:          "/v1/messages",
		AllowVendorRefine: true,
	}
}

func (*Driver) OAuthCredentialFiles() []string {
	return []string{".claude/.credentials.json", ".claude.json"}
}

func (*Driver) OAuthProviderLabel() string { return "Anthropic Claude" }

func (*Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot {
	return []contract.OAuthProfileSlot{
		{
			Role:    "oauth_credentials",
			Label:   "Claude OAuth (.credentials.json)",
			RelPath: ".claude/.credentials.json",
			BaseDir: "home",
			Path:    ".claude/.credentials.json",
			Format:  "json",
		},
		{
			Role:    "claude_oauth_patch",
			Label:   "Claude OAuth Account (.claude.json#oauthAccount)",
			RelPath: ".claude.json#oauthAccount",
			BaseDir: "home",
			Path:    ".claude.json",
			Format:  "json",
		},
	}
}

func (*Driver) QuickstartSpec() contract.QuickstartCapability {
	return contract.QuickstartCapability{
		Supported:          true,
		DefaultModel:       "claude-sonnet-4-5",
		ProtocolRule:       contract.QSProtocolFixed,
		FixedProtocol:      "anthropic_messages",
		AnthropicProbeMode: contract.QSProbeKeepRaw,
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".claude/settings.json"},
			{BaseDir: "home", RelPath: ".claude/config.json", RequireSyncVSCode: true},
		},
	}
}

func (*Driver) MCPConfigFormat() string { return "json" }
func (*Driver) MCPTopKey() string       { return "mcpServers" }

func (*Driver) AutoCompactSpec() contract.AutoCompactSpec {
	return contract.AutoCompactSpec{
		Supported:       true,
		StorageKind:     contract.AutoCompactStorageConfigFile,
		KeyName:         "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE",
		FormatKind:      "percent_int",
		Placeholder:     "80",
		DefaultLabelKey: "t_agents_compact_default_claude",
		NoteKey:         "t_agents_compact_note_claude_1m",
		Presets: []contract.AutoCompactPreset{
			{ID: "default", Value: "", LabelKey: "t_agents_compact_preset_claude_default", HintKey: "t_agents_compact_hint_claude_default"},
			{ID: "fast", Value: "65", LabelKey: "t_agents_compact_preset_claude_fast", HintKey: "t_agents_compact_hint_claude_fast"},
			{ID: "balanced", Value: "80", LabelKey: "t_agents_compact_preset_claude_balanced", HintKey: "t_agents_compact_hint_claude_balanced", Recommended: true},
			{ID: "deep", Value: "90", LabelKey: "t_agents_compact_preset_claude_deep", HintKey: "t_agents_compact_hint_claude_deep"},
		},
	}
}

func (*Driver) UninstallSpec() contract.UninstallSpec {
	return contract.UninstallSpec{
		NPMPackages:         []string{"@anthropic-ai/claude-code"},
		PNPMPackages:        []string{"@anthropic-ai/claude-code"},
		WingetIDs:           []string{"Anthropic.ClaudeCode"},
		BrewCasks:           []string{"claude-code", "claude-code@latest"},
		NativeLayoutKind:    "claude",
		ExclusiveConfigDirs: []string{"home:.claude"},
	}
}
