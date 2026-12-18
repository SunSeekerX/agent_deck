package grokbuild

import "agent_deck/internal/drivers/agents/contract"

// Driver implements the tier-1 capability driver for xAI Grok Build.
type Driver struct{}

var (
	_ contract.AgentDriver           = (*Driver)(nil)
	_ contract.AliasProvider         = (*Driver)(nil)
	_ contract.AuthPolicyDriver      = (*Driver)(nil)
	_ contract.VersionSourceDriver   = (*Driver)(nil)
	_ contract.ProtocolProfileDriver = (*Driver)(nil)
	_ contract.OAuthAccountDriver    = (*Driver)(nil)
	_ contract.QuickstartMetaDriver  = (*Driver)(nil)
	_ contract.MCPFormatDriver       = (*Driver)(nil)
	_ contract.LifecycleSpecDriver   = (*Driver)(nil)
)

// New returns a new Grok Build driver instance.
func New() *Driver { return &Driver{} }

func init() {
	contract.DefaultRegistry.Register(New())
}

func (*Driver) ID() string          { return "grokbuild" }
func (*Driver) DisplayName() string { return "Grok Build" }
func (*Driver) Tier() int           { return contract.TierCore }
func (*Driver) Aliases() []string   { return []string{"grok"} }

func (*Driver) DefaultOfficialAuthMode() string { return "oauth" }
func (*Driver) DefaultAPIKeyAuthMode() string   { return "api_key" }

func (*Driver) OfficialEndpoints() []string {
	return []string{
		"https://api.x.ai/v1",
		"https://cli-chat-proxy.grok.com/v1",
	}
}

func (*Driver) EnvKeyNames() []string {
	return []string{"GROK_DEPLOYMENT_KEY", "XAI_API_KEY", "GROK_CODE_XAI_API_KEY"}
}

func (*Driver) AuthHintKeys() []string {
	return []string{
		"GROK_DEPLOYMENT_KEY",
		"XAI_API_KEY",
		"GROK_CODE_XAI_API_KEY",
		"base_url",
		"api_key",
		"env_key",
	}
}

func (*Driver) ReleaseChannel() contract.ReleaseChannelSpec {
	return contract.ReleaseChannelSpec{
		DefaultCLIChannel:  "native",
		UnavailableMessage: "grokbuild latest version unavailable",
		Sources: []contract.ReleaseSourceSpec{
			{
				Kind:        contract.ReleaseProbePlainText,
				URL:         "https://x.ai/cli/stable",
				OverrideKey: "grok_stable",
				SourceLabel: "xAI Official",
				ReleaseURL:  "https://docs.x.ai",
			},
			{
				Kind:        contract.ReleaseProbePlainText,
				URL:         "https://storage.googleapis.com/grok-build-public-artifacts/cli/stable",
				OverrideKey: "grok_gcs",
				SourceLabel: "xAI Official",
				ReleaseURL:  "https://docs.x.ai",
			},
			{
				Kind:        contract.ReleaseProbeNPM,
				Package:     "@xai-official/grok",
				SourceLabel: "npm",
				ReleaseURL:  "https://docs.x.ai",
			},
		},
		UpdateOptions: []contract.UpdateCommandSpec{
			{Channel: "native", Label: "Grok Build (grok update)", Command: "grok update"},
			{Channel: "winget", Label: "WinGet (xAI.GrokBuild)", Command: "winget upgrade --id xAI.GrokBuild -e", Platform: "windows"},
			{Channel: "npm", Label: "npm (@xai-official/grok)", Command: "npm install -g @xai-official/grok@latest"},
		},
	}
}

func (*Driver) PrimaryProtocol() string      { return "grok_responses" }
func (*Driver) SupportedProtocols() []string {
	return []string{"grok_responses", "openai_chat", "anthropic_messages"}
}
func (*Driver) GatewayPathPrefix() string    { return "/proxy/grokbuild" }

func (*Driver) WireProtocol() contract.WireProtocolDescriptor {
	return contract.WireProtocolDescriptor{
		Code:              "grok_responses",
		Label:             "Grok Responses",
		WirePath:          "/v1/responses",
		AllowChatFallback: true,
	}
}

func (*Driver) OAuthCredentialFiles() []string {
	return []string{".grok/auth.json"}
}

func (*Driver) OAuthProviderLabel() string { return "xAI OIDC" }

func (*Driver) ProfileOAuthSlots() []contract.OAuthProfileSlot {
	return []contract.OAuthProfileSlot{
		{
			Role:    "oauth_credentials",
			Label:   "Grok Auth (auth.json)",
			RelPath: ".grok/auth.json",
			BaseDir: "home",
			Path:    ".grok/auth.json",
			Format:  "json",
		},
	}
}

func (*Driver) QuickstartSpec() contract.QuickstartCapability {
	return contract.QuickstartCapability{
		Supported:     true,
		DefaultModel:  "grok-4.6",
		ProtocolRule:  contract.QSProtocolFixed,
		FixedProtocol: "grok_responses",
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".grok/config.toml"},
		},
	}
}

func (*Driver) MCPConfigFormat() string { return "toml" }
func (*Driver) MCPTopKey() string       { return "mcp_servers" }

func (*Driver) UninstallSpec() contract.UninstallSpec {
	return contract.UninstallSpec{
		NPMPackages:         []string{"@xai-official/grok"},
		WingetIDs:           []string{"xAI.GrokBuild"},
		NativeLayoutKind:    "grok",
		ExclusiveConfigDirs: []string{"home:.grok"},
	}
}
