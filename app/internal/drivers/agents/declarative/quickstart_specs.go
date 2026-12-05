package declarative

import "agent_deck/internal/drivers/agents/contract"

// standaloneQuickstartSpecs registers quickstart onboarding metadata for targets
// that are outside the 31 catalog agent specs (e.g., IDE plugins, desktop variants, universal batch).
var standaloneQuickstartSpecs = map[string]contract.QuickstartCapability{
	"vscode_claude": {
		Supported:          true,
		DefaultModel:       "claude-sonnet-4-5",
		ProtocolRule:       contract.QSProtocolFixed,
		FixedProtocol:      "anthropic_messages",
		AnthropicProbeMode: contract.QSProbeKeepRaw,
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".claude/settings.json"},
			{BaseDir: "home", RelPath: ".claude/config.json"},
		},
	},
	"codex_desktop": {
		Supported:     true,
		DefaultModel:  "gpt-5.4",
		ProtocolRule:  contract.QSProtocolFixed,
		FixedProtocol: "openai_responses",
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".codex/config.toml"},
			{BaseDir: "home", RelPath: ".codex/auth.json"},
		},
	},
	"universal": {
		Supported:          true,
		DefaultModel:       "claude-sonnet-4-5",
		ProtocolRule:       contract.QSProtocolFixed,
		FixedProtocol:      "anthropic_messages",
		AnthropicProbeMode: contract.QSProbeKeepRaw,
	},
	"droid": {
		Supported:    true,
		DefaultModel: "claude-sonnet-4-5",
		ProtocolRule: contract.QSProtocolAnthropicNoV1,
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".factory/settings.json"},
		},
	},
	"qwen_code": {
		Supported:    true,
		DefaultModel: "gpt-5.4",
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".qwen/settings.json"},
		},
	},
	"crush": {
		Supported:    true,
		DefaultModel: "claude-sonnet-4-5",
		ProtocolRule: contract.QSProtocolAnthropicNoV1,
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".config/crush/crush.json"},
		},
	},
	"forge": {
		Supported:          true,
		DefaultModel:       "claude-sonnet-4-5",
		ProtocolRule:       contract.QSProtocolAnthropicOnURL,
		AnthropicProbeMode: contract.QSProbeEnsureV1,
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".forge/.forge.toml"},
			{BaseDir: "home", RelPath: ".forge/.env"},
		},
	},
	"kode": {
		Supported:    true,
		DefaultModel: "claude-sonnet-4-5",
		ProtocolRule: contract.QSProtocolAnthropicNoV1,
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".kode.json"},
		},
	},
	"openhands": {
		Supported:    true,
		DefaultModel: "claude-sonnet-4-5",
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".openhands/profiles/relay.json"},
		},
	},
	"openinterpreter": {
		Supported:    true,
		DefaultModel: "claude-sonnet-4-5",
		ProtocolRule: contract.QSProtocolAnthropicOrCodex,
		PreviewPaths: []contract.QuickstartPathSpec{
			{BaseDir: "home", RelPath: ".openinterpreter/config.toml"},
		},
	},
	"trae_cn": {
		Supported:      true,
		ManualOnly:     true,
		DefaultModel:   "claude-sonnet-4-5",
		ManualMenuPath: "Settings -> Models -> + Add Model -> OpenAI Compatible",
	},
	"qoder": {
		Supported:      true,
		ManualOnly:     true,
		DefaultModel:   "claude-sonnet-4-5",
		ManualMenuPath: "Settings (Ctrl+,) -> Personal -> Models -> + Add Model -> OpenAI Compatible",
	},
	"jetbrains": {
		Supported:      true,
		ManualOnly:     true,
		DefaultModel:   "claude-sonnet-4-5",
		ManualMenuPath: "Settings | Tools | AI Assistant | Providers & API keys -> OpenAI-compatible",
	},
	"warp": {
		Supported:      true,
		ManualOnly:     true,
		DefaultModel:   "claude-sonnet-4-5",
		ManualMenuPath: "Settings -> AI -> Custom Inference Endpoint (OpenAI Chat Completions)",
	},
	"dyad": {
		Supported:           true,
		ManualOnly:          true,
		DefaultModel:        "claude-sonnet-4-5",
		ManualMenuPath:      "Settings -> Model Providers -> Add Custom Provider (OpenAI Compatible)",
		RuntimeAPIKeyEnvVar: "RELAY_API_KEY",
	},
}
