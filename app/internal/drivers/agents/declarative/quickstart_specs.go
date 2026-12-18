package declarative

import "agent_deck/internal/drivers/agents/contract"

// standaloneQuickstartSpecs registers quickstart onboarding metadata for virtual targets
// that are outside the builtin catalog agent specs (VS Code Claude companion and universal batch).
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
	"universal": {
		Supported:          true,
		DefaultModel:       "claude-sonnet-4-5",
		ProtocolRule:       contract.QSProtocolFixed,
		FixedProtocol:      "anthropic_messages",
		AnthropicProbeMode: contract.QSProbeKeepRaw,
	},
}
