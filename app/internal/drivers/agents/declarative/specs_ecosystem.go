package declarative

import "agent_deck/internal/drivers/agents/contract"

// ecosystemTier2Specs declares the 51 extended-tier ecosystem agent drivers.
var ecosystemTier2Specs = []Spec{
	{
		ID:            "droid",
		DisplayName:   "Factory Droid",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"FACTORY_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "droid",
					SourceLabel: "npm",
					ReleaseURL:  "https://factory.ai",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (droid)", Command: "npm install -g droid@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".factory/settings.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"droid"},
			ExclusiveConfigDirs: []string{"home:.factory"},
		},
	},
	{
		ID:            "qwen_code",
		DisplayName:   "Qwen Code",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://dashscope.aliyuncs.com/compatible-mode/v1", "https://dashscope-intl.aliyuncs.com/compatible-mode/v1"},
		EnvKeys:       []string{"OPENAI_API_KEY", "DASHSCOPE_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "openai_responses"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@qwen-code/qwen-code",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/QwenLM/qwen-code/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@qwen-code/qwen-code)", Command: "npm install -g @qwen-code/qwen-code@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "gpt-5.4",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".qwen/settings.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@qwen-code/qwen-code"},
			ExclusiveConfigDirs: []string{"home:.qwen"},
		},
	},
	{
		ID:            "crush",
		DisplayName:   "Crush",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/charmbracelet/crush/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "crush_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/charmbracelet/crush/releases",
				},
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@charmland/crush",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/charmbracelet/crush/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@charmland/crush)", Command: "npm install -g @charmland/crush@latest"},
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/charmbracelet/crush/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "xdg_config", RelPath: "crush/crush.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcp",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@charmland/crush"},
			ExclusiveConfigDirs: []string{"xdg_config:crush"},
		},
	},
	{
		ID:            "forge",
		DisplayName:   "Forge Code",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/tailcallhq/forgecode/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "forge_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/tailcallhq/forgecode/releases",
				},
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "forgecode",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/tailcallhq/forgecode/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (forgecode)", Command: "npm install -g forgecode@latest"},
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/tailcallhq/forgecode/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:          true,
			DefaultModel:       "claude-sonnet-4-5",
			ProtocolRule:       contract.QSProtocolAnthropicOnURL,
			AnthropicProbeMode: contract.QSProbeEnsureV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".forge/.forge.toml"},
				{BaseDir: "home", RelPath: ".forge/.env"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"forgecode"},
			ExclusiveConfigDirs: []string{"home:.forge"},
		},
	},
	{
		ID:            "kode",
		DisplayName:   "Kode",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@shareai-lab/kode",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/shareAI-lab/kode",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@shareai-lab/kode)", Command: "npm install -g @shareai-lab/kode@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".kode.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@shareai-lab/kode"},
			ExclusiveConfigDirs: []string{"home:.kode"},
		},
	},
	{
		ID:            "openhands",
		DisplayName:   "OpenHands",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"LLM_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@openhands/agent-canvas",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/OpenHands/OpenHands/releases",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/OpenHands/OpenHands/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "openhands_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/OpenHands/OpenHands/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@openhands/agent-canvas)", Command: "npm install -g @openhands/agent-canvas@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".openhands/profiles/relay.json"},
			},
		},
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@openhands/agent-canvas"},
			ExclusiveConfigDirs: []string{"home:.openhands"},
		},
	},
	{
		ID:            "openinterpreter",
		DisplayName:   "Open Interpreter",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "openai_responses", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/openinterpreter/openinterpreter/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "openinterpreter_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/openinterpreter/openinterpreter/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/openinterpreter/openinterpreter/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicOrCodex,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".openinterpreter/config.toml"},
			},
		},
		MCPFormat: "toml",
		MCPTopKey: "mcp_servers",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"home:.openinterpreter"},
		},
	},
	{
		ID:            "trae",
		DisplayName:   "Trae IDE",
		Aliases:       []string{"trae_cn"},
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "Trae Official Download", DownloadURL: "https://www.trae.ai"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:      true,
			ManualOnly:     true,
			DefaultModel:   "claude-sonnet-4-5",
			ManualMenuPath: "Settings -> Models -> + Add Model -> OpenAI Compatible",
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "Trae",
			SiblingAgentIDs:      []string{"trae_cli"},
		},
	},
	{
		ID:            "trae_cli",
		DisplayName:   "Trae Agent CLI",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "uv",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/bytedance/trae-agent/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "trae_cli_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/bytedance/trae-agent/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "uv", Label: "uv tool (trae-agent)", Command: "uv tool upgrade trae-agent"},
				{Channel: "pip", Label: "pip (trae-agent)", Command: "pip install -U git+https://github.com/bytedance/trae-agent.git"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".trae/trae_config.yaml"},
			},
		},
		MCPFormat: "yaml",
		MCPTopKey: "mcp_servers",
		Uninstall: contract.UninstallSpec{
			PipPackages:     []string{"trae-agent"},
			UVToolPackages:  []string{"trae-agent"},
			SiblingAgentIDs: []string{"trae"},
		},
	},
	{
		ID:            "qoder",
		DisplayName:   "Qoder IDE",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "Qoder Official Download", DownloadURL: "https://qoder.com"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:      true,
			ManualOnly:     true,
			DefaultModel:   "claude-sonnet-4-5",
			ManualMenuPath: "Settings (Ctrl+,) -> Personal -> Models -> + Add Model -> OpenAI Compatible",
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "Qoder",
			SiblingAgentIDs:      []string{"qoder_cli"},
		},
	},
	{
		ID:            "qoder_cli",
		DisplayName:   "Qoder CLI",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"QODER_API_KEY", "OPENAI_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@qoder-ai/qodercli",
					SourceLabel: "npm",
					ReleaseURL:  "https://qoder.com",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@qoder-ai/qodercli)", Command: "npm install -g @qoder-ai/qodercli@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{Supported: true, ManualOnly: true, DefaultModel: "gpt-5.4", ManualMenuPath: "Qoder CLI → /model"},
		MCPFormat:  "json",
		MCPTopKey:  "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:     []string{"@qoder-ai/qodercli"},
			SiblingAgentIDs: []string{"qoder"},
		},
	},
	{
		ID:            "jetbrains",
		DisplayName:   "JetBrains AI Assistant",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "JetBrains Toolbox", DownloadURL: "https://www.jetbrains.com/toolbox-app/"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:      true,
			ManualOnly:     true,
			DefaultModel:   "claude-sonnet-4-5",
			ManualMenuPath: "Settings | Tools | AI Assistant | Providers & API keys -> OpenAI-compatible",
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "JetBrains",
		},
	},
	{
		ID:            "warp",
		DisplayName:   "Warp",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "winget", Label: "WinGet (Warp.Warp)", Command: "winget upgrade --id Warp.Warp -e", Platform: "windows"},
				{Channel: "download", Label: "Warp Official Download", DownloadURL: "https://www.warp.dev"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:      true,
			ManualOnly:     true,
			DefaultModel:   "claude-sonnet-4-5",
			ManualMenuPath: "Settings -> AI -> Custom Inference Endpoint (OpenAI Chat Completions)",
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			WingetIDs:            []string{"Warp.Warp"},
			SoftwareManagerQuery: "Warp",
			SiblingAgentIDs:      []string{"warp_cli"},
		},
	},
	{
		ID:            "warp_cli",
		DisplayName:   "Warp TUI CLI",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/warpdotdev/warp/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "warp_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/warpdotdev/warp/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/warpdotdev/warp/releases"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{

			SiblingAgentIDs: []string{"warp"},
		},
	},
	{
		ID:            "dyad",
		DisplayName:   "Dyad",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "Dyad Official Download", DownloadURL: "https://www.dyad.sh"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:           true,
			ManualOnly:          true,
			DefaultModel:        "claude-sonnet-4-5",
			ManualMenuPath:      "Settings -> Model Providers -> Add Custom Provider (OpenAI Compatible)",
			RuntimeAPIKeyEnvVar: "RELAY_API_KEY",
		},
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "Dyad",
			ExclusiveConfigDirs:  []string{"appdata:dyad"},
		},
	},
	{
		ID:            "cline_cli",
		DisplayName:   "Cline CLI",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "cline",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/cline/cline",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (cline)", Command: "npm install -g cline@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:          true,
			DefaultModel:       "claude-sonnet-4-5",
			ProtocolRule:       contract.QSProtocolAnthropicOnURL,
			AnthropicProbeMode: contract.QSProbeEnsureV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".cline/data/settings/providers.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages: []string{"cline"},

			SiblingAgentIDs: []string{"cline"},
		},
	},
	{
		ID:            "kilo_cli",
		DisplayName:   "Kilo CLI",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@kilocode/cli",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/Kilo-Org/kilocode",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@kilocode/cli)", Command: "npm install -g @kilocode/cli@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:          true,
			DefaultModel:       "claude-sonnet-4-5",
			ProtocolRule:       contract.QSProtocolAnthropicOnURL,
			AnthropicProbeMode: contract.QSProbeEnsureV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "xdg_config", RelPath: "kilo/kilo.json"},
			},
		},
		MCPFormat: "jsonc",
		MCPTopKey: "mcp",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@kilocode/cli"},
			ExclusiveConfigDirs: []string{"xdg_config:kilo"},
			SiblingAgentIDs:     []string{"kilocode"},
		},
	},
	{
		ID:            "amp",
		DisplayName:   "Amp CLI",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://ampcode.com"},
		EnvKeys:       []string{"AMP_API_KEY"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@ampcode/cli",
					SourceLabel: "npm",
					ReleaseURL:  "https://ampcode.com",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@ampcode/cli)", Command: "npm install -g @ampcode/cli@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{Supported: true, ManualOnly: true, DefaultModel: "gpt-5.4", ManualMenuPath: "Amp → BYOK → Gateway (Enterprise)"},
		MCPFormat:  "json",
		MCPTopKey:  "amp.mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:     []string{"@ampcode/cli", "@sourcegraph/amp"},
			SiblingAgentIDs: []string{"amp_ext"},
		},
	},
	{
		ID:            "amp_ext",
		DisplayName:   "Amp Extension",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://ampcode.com"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		MCPFormat:     "json",
		MCPTopKey:     "amp.mcpServers",
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs: []string{"sourcegraph.amp"},
			SiblingAgentIDs:    []string{"amp"},
		},
	},
	{
		ID:            "auggie",
		DisplayName:   "Auggie CLI",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://api.augmentcode.com"},
		EnvKeys:       []string{"AUGMENT_API_TOKEN", "AUGMENT_SESSION_AUTH"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@augmentcode/auggie",
					SourceLabel: "npm",
					ReleaseURL:  "https://www.augmentcode.com",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@augmentcode/auggie)", Command: "npm install -g @augmentcode/auggie@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{Supported: true, ManualOnly: true, DefaultModel: "gpt-5.4", ManualMenuPath: "auggie --list-models → auggie --model <id>"},
		MCPFormat:  "json",
		MCPTopKey:  "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:     []string{"@augmentcode/auggie"},
			SiblingAgentIDs: []string{"augment"},
		},
	},
	{
		ID:            "augment",
		DisplayName:   "Augment Code",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://api.augmentcode.com"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		MCPFormat:     "json",
		MCPTopKey:     "mcpServers",
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs: []string{"augment.vscode-augment"},
			SiblingAgentIDs:    []string{"auggie"},
		},
	},
	{
		ID:            "mimo_code",
		DisplayName:   "MiMo Code CLI",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"MIMO_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@mimo-ai/cli",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/XiaomiMiMo/MiMo-Code/releases",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/XiaomiMiMo/MiMo-Code/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "mimo_code_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/XiaomiMiMo/MiMo-Code/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@mimo-ai/cli)", Command: "npm install -g @mimo-ai/cli@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "xdg_config", RelPath: "mimocode/mimocode.json"},
			},
		},
		MCPFormat: "jsonc",
		MCPTopKey: "mcp",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@mimo-ai/cli"},
			ExclusiveConfigDirs: []string{"xdg_config:mimocode"},
			SiblingAgentIDs:     []string{"mimo_desktop"},
		},
	},
	{
		ID:            "mimo_desktop",
		DisplayName:   "MiMo Desktop",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"MIMO_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		GatewayPrefix: "/proxy/mimo_code",
		Release: contract.ReleaseChannelSpec{
			DesktopSources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/XiaomiMiMo/MiMo-Code/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "mimo_code_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/XiaomiMiMo/MiMo-Code/releases",
				},
			},
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/XiaomiMiMo/MiMo-Code/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "mimo_code_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/XiaomiMiMo/MiMo-Code/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "MiMo Desktop Releases", DownloadURL: "https://github.com/XiaomiMiMo/MiMo-Code/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "xdg_config", RelPath: "mimocode/mimocode.json"},
			},
		},
		MCPFormat: "jsonc",
		MCPTopKey: "mcp",
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "MiMo",
			SiblingAgentIDs:      []string{"mimo_code"},
		},
	},
	{
		ID:            "mistral_vibe",
		DisplayName:   "Mistral Vibe",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://api.mistral.ai/v1"},
		EnvKeys:       []string{"MISTRAL_API_KEY", "OPENAI_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "uv",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbePyPI,
					URL:         "https://pypi.org/pypi/mistral-vibe/json",
					OverrideKey: "mistral_vibe_pypi",
					SourceLabel: "PyPI",
					ReleaseURL:  "https://pypi.org/project/mistral-vibe/",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "uv", Label: "uv tool (mistral-vibe)", Command: "uv tool upgrade mistral-vibe"},
				{Channel: "pip", Label: "pip (mistral-vibe)", Command: "pip install -U mistral-vibe"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "devstral-small-2505",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".vibe/config.toml"},
				{BaseDir: "home", RelPath: ".vibe/.env"},
			},
		},
		MCPFormat: "toml",
		MCPTopKey: "mcp_servers",
		Uninstall: contract.UninstallSpec{
			UVToolPackages:      []string{"mistral-vibe"},
			PipPackages:         []string{"mistral-vibe"},
			ExclusiveConfigDirs: []string{"home:.vibe"},
		},
	},
	{
		ID:            "junie",
		DisplayName:   "JetBrains Junie CLI",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"JUNIE_API_KEY", "ANTHROPIC_API_KEY", "OPENAI_API_KEY"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@jetbrains/junie-cli",
					SourceLabel: "npm",
					ReleaseURL:  "https://www.jetbrains.com/junie/",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@jetbrains/junie-cli)", Command: "npm install -g @jetbrains/junie-cli@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{Supported: true, ManualOnly: true, DefaultModel: "gpt-5.4", ManualMenuPath: "Junie → Settings → API Keys (BYOK)"},
		MCPFormat:  "json",
		MCPTopKey:  "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@jetbrains/junie-cli", "@jetbrains/junie"},
			ExclusiveConfigDirs: []string{"home:.junie"},
		},
	},
	{
		ID:            "comate",
		DisplayName:   "Baidu Comate",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://comate.baidu.com"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat"},
		MCPFormat:     "json",
		MCPTopKey:     "mcpServers",
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs:  []string{"Baidu.comate"},
			ExclusiveConfigDirs: []string{"home:.comate"},
		},
	},
	{
		ID:            "codebuff",
		DisplayName:   "Codebuff",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://www.codebuff.com"},
		EnvKeys:       []string{"CODEBUFF_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "freebuff",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/CodebuffAI/codebuff/releases",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/CodebuffAI/codebuff/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "codebuff_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/CodebuffAI/codebuff/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (freebuff)", Command: "npm install -g freebuff@latest"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"freebuff", "codebuff"},
			ExclusiveConfigDirs: []string{"xdg_config:manicode"},
		},
	},
	{
		ID:            "letta_code",
		DisplayName:   "Letta Code",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://api.letta.com"},
		EnvKeys:       []string{"LETTA_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@letta-ai/letta-code",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/letta-ai/letta-code/releases",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/letta-ai/letta-code/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "letta_code_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/letta-ai/letta-code/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@letta-ai/letta-code)", Command: "npm install -g @letta-ai/letta-code@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".letta/settings.json"},
			},
		},
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@letta-ai/letta-code"},
			ExclusiveConfigDirs: []string{"home:.letta"},
		},
	},
	{
		ID:            "void",
		DisplayName:   "Void Editor",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/voideditor/void/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "void_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/voideditor/void/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "Void Official Download", DownloadURL: "https://voideditor.com/download-beta"},
			},
		},
		Quickstart: contract.QuickstartCapability{Supported: true, ManualOnly: true, DefaultModel: "gpt-5.4", ManualMenuPath: "Void Settings → Providers → OpenAI Compatible"},
		MCPFormat:  "json",
		MCPTopKey:  "mcpServers",
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "Void",
			ExclusiveConfigDirs:  []string{"appdata:Void", "home:.void-editor"},
		},
	},
	{
		ID:            "gptme",
		DisplayName:   "gptme",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "uv",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbePyPI,
					URL:         "https://pypi.org/pypi/gptme/json",
					OverrideKey: "gptme_pypi",
					SourceLabel: "PyPI",
					ReleaseURL:  "https://pypi.org/project/gptme/",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/gptme/gptme/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "gptme_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/gptme/gptme/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "uv", Label: "uv tool (gptme)", Command: "uv tool upgrade gptme"},
				{Channel: "pipx", Label: "pipx (gptme)", Command: "pipx upgrade gptme"},
				{Channel: "pip", Label: "pip (gptme)", Command: "pip install -U gptme"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "xdg_config", RelPath: "gptme/config.toml"},
			},
		},
		MCPFormat: "toml",
		MCPTopKey: "mcp.servers",
		Uninstall: contract.UninstallSpec{
			UVToolPackages:      []string{"gptme"},
			PipxPackages:        []string{"gptme"},
			PipPackages:         []string{"gptme"},
			ExclusiveConfigDirs: []string{"xdg_config:gptme"},
		},
	},
	{
		ID:            "nanocoder",
		DisplayName:   "Nanocoder",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@nanocollective/nanocoder",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/Nano-Collective/nanocoder/releases",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/Nano-Collective/nanocoder/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "nanocoder_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/Nano-Collective/nanocoder/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@nanocollective/nanocoder)", Command: "npm install -g @nanocollective/nanocoder@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "gpt-5.4",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "xdg_config", RelPath: "nanocoder/agents.config.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@nanocollective/nanocoder"},
			ExclusiveConfigDirs: []string{"xdg_config:nanocoder", "appdata:nanocoder"},
		},
	},
	{
		ID:            "jcode",
		DisplayName:   "jcode",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/1jehuang/jcode/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "jcode_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/1jehuang/jcode/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/1jehuang/jcode/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".jcode/config.toml"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"home:.jcode"},
		},
	},
	{
		ID:            "claurst",
		DisplayName:   "Claurst",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://api.anthropic.com"},
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "claurst",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/Kuberwastaken/claurst/releases",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/Kuberwastaken/claurst/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "claurst_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/Kuberwastaken/claurst/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (claurst)", Command: "npm install -g claurst@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:          true,
			DefaultModel:       "claude-sonnet-4-5",
			ProtocolRule:       contract.QSProtocolFixed,
			FixedProtocol:      "anthropic_messages",
			AnthropicProbeMode: contract.QSProbeKeepRaw,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "xdg_config", RelPath: "claurst/settings.json"},
			},
		},
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"claurst"},
			ExclusiveConfigDirs: []string{"xdg_config:claurst", "home:.claurst"},
		},
	},
	{
		ID:            "claw_code",
		DisplayName:   "Claw Code",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/ultraworkers/claw-code/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "claw_code_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/ultraworkers/claw-code/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/ultraworkers/claw-code/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".claw/settings.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"home:.claw"},
		},
	},
	{
		ID:            "every_code",
		DisplayName:   "Every Code",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://api.openai.com/v1"},
		EnvKeys:       []string{"OPENAI_API_KEY"},
		PrimaryProto:  "openai_responses",
		SupportProtos: []string{"openai_responses", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@just-every/code",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/just-every/code/releases",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/just-every/code/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "every_code_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/just-every/code/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@just-every/code)", Command: "npm install -g @just-every/code@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:     true,
			DefaultModel:  "gpt-5.4",
			ProtocolRule:  contract.QSProtocolFixed,
			FixedProtocol: "openai_responses",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".code/config.toml"},
				{BaseDir: "home", RelPath: ".code/auth.json"},
			},
		},
		MCPFormat: "toml",
		MCPTopKey: "mcp_servers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@just-every/code"},
			ExclusiveConfigDirs: []string{"home:.code"},
		},
	},
	{
		ID:            "plandex",
		DisplayName:   "Plandex",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENROUTER_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/plandex-ai/plandex/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "plandex_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/plandex-ai/plandex/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/plandex-ai/plandex/releases"},
			},
		},
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"home:.plandex-home-v2"},
		},
	},
	{
		ID:            "codewhale",
		DisplayName:   "CodeWhale",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{Kind: contract.ReleaseProbeNPM, Package: "codewhale", SourceLabel: "npm", ReleaseURL: "https://www.npmjs.com/package/codewhale"},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/codewhale-hq/CodeWhale/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "codewhale_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/codewhale-hq/CodeWhale/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (codewhale)", Command: "npm install -g codewhale@latest"},
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/codewhale-hq/CodeWhale/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".codewhale/config.toml"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"codewhale"},
			WingetIDs:           []string{"HunterBown.CodeWhale"},
			ExclusiveConfigDirs: []string{"home:.codewhale"},
		},
	},
	{
		ID:            "ante",
		DisplayName:   "Ante",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/AntigmaLabs/ante/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "ante_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/AntigmaLabs/ante/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/AntigmaLabs/ante/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".ante/settings.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"home:.ante"},
		},
	},
	{
		ID:            "fx",
		DisplayName:   "Vercel fx",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"AI_GATEWAY_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/vercel-labs/fx/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "fx_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/vercel-labs/fx/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/vercel-labs/fx/releases"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"home:.fx"},
		},
	},
	{
		ID:            "openharness",
		DisplayName:   "OpenHarness",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "uv",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbePyPI,
					URL:         "https://pypi.org/pypi/openharness-ai/json",
					OverrideKey: "openharness_pypi",
					SourceLabel: "PyPI",
					ReleaseURL:  "https://pypi.org/project/openharness-ai/",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/HKUDS/OpenHarness/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "openharness_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/HKUDS/OpenHarness/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "uv", Label: "uv tool (openharness-ai)", Command: "uv tool upgrade openharness-ai"},
				{Channel: "pip", Label: "pip (openharness-ai)", Command: "pip install -U openharness-ai"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".openharness/settings.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcp_servers",
		Uninstall: contract.UninstallSpec{
			UVToolPackages:      []string{"openharness-ai"},
			PipPackages:         []string{"openharness-ai"},
			ExclusiveConfigDirs: []string{"home:.openharness", "home:.ohmo"},
		},
	},
	{
		ID:            "tabby",
		DisplayName:   "Tabby",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"TABBY_AUTH_TOKEN"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/TabbyML/tabby/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "tabby_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/TabbyML/tabby/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (tabby-agent)", Command: "npm install -g tabby-agent@latest"},
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/TabbyML/tabby/releases"},
			},
		},
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"tabby-agent"},
			ExclusiveConfigDirs: []string{"home:.tabby", "home:.tabby-client"},
		},
	},
	{
		ID:            "twinny",
		DisplayName:   "Twinny",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs: []string{"rjmacarthy.twinny"},
		},
	},
	{
		ID:            "zeroclaw",
		DisplayName:   "ZeroClaw CLI",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/zeroclaw-labs/zeroclaw/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "zeroclaw_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/zeroclaw-labs/zeroclaw/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/zeroclaw-labs/zeroclaw/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".zeroclaw/config.toml"},
			},
		},
		MCPFormat: "toml",
		MCPTopKey: "mcp.servers",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"home:.zeroclaw"},
			SiblingAgentIDs:     []string{"zeroclaw_desktop"},
		},
	},
	{
		ID:            "zeroclaw_desktop",
		DisplayName:   "ZeroClaw Desktop",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		GatewayPrefix: "/proxy/zeroclaw",
		Release: contract.ReleaseChannelSpec{
			DesktopSources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/zeroclaw-labs/zeroclaw/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "zeroclaw_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/zeroclaw-labs/zeroclaw/releases",
				},
			},
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/zeroclaw-labs/zeroclaw/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "zeroclaw_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/zeroclaw-labs/zeroclaw/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "ZeroClaw Desktop Releases", DownloadURL: "https://github.com/zeroclaw-labs/zeroclaw/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".zeroclaw/config.toml"},
			},
		},
		MCPFormat: "toml",
		MCPTopKey: "mcp.servers",
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "ZeroClaw",
			SiblingAgentIDs:      []string{"zeroclaw"},
		},
	},
	{
		ID:            "picoclaw",
		DisplayName:   "PicoClaw",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/sipeed/picoclaw/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "picoclaw_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/sipeed/picoclaw/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/sipeed/picoclaw/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".picoclaw/config.json"},
				{BaseDir: "home", RelPath: ".picoclaw/.security.yml"},
			},
		},
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"home:.picoclaw"},
		},
	},
	{
		ID:            "nanobot",
		DisplayName:   "Nanobot",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "uv",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbePyPI,
					URL:         "https://pypi.org/pypi/nanobot-ai/json",
					OverrideKey: "nanobot_pypi",
					SourceLabel: "PyPI",
					ReleaseURL:  "https://pypi.org/project/nanobot-ai/",
				},
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/HKUDS/nanobot/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "nanobot_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/HKUDS/nanobot/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "uv", Label: "uv tool (nanobot-ai)", Command: "uv tool upgrade nanobot-ai"},
				{Channel: "pip", Label: "pip (nanobot-ai)", Command: "pip install -U nanobot-ai"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".nanobot/config.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "tools.mcpServers",
		Uninstall: contract.UninstallSpec{
			UVToolPackages:      []string{"nanobot-ai"},
			PipPackages:         []string{"nanobot-ai"},
			ExclusiveConfigDirs: []string{"home:.nanobot"},
		},
	},
	{
		ID:            "nanoclaw",
		DisplayName:   "NanoClaw",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/nanocoai/nanoclaw/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "nanoclaw_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/nanocoai/nanoclaw/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/nanocoai/nanoclaw/releases"},
			},
		},
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"xdg_config:nanoclaw"},
		},
	},
	{
		ID:            "chatbox",
		DisplayName:   "Chatbox",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages", "gemini"},
		Release: contract.ReleaseChannelSpec{
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/chatboxai/chatbox/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "chatbox_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/chatboxai/chatbox/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "Chatbox Official Download", DownloadURL: "https://chatboxai.app"},
			},
		},
		Quickstart: contract.QuickstartCapability{Supported: true, ManualOnly: true, DefaultModel: "gpt-5.4", ManualMenuPath: "Chatbox → Settings → Model Provider → Custom Provider"},
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "Chatbox",
			ExclusiveConfigDirs:  []string{"appdata:Chatbox"},
		},
	},
	{
		ID:            "cherry_studio",
		DisplayName:   "Cherry Studio",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages", "gemini"},
		Release: contract.ReleaseChannelSpec{
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/CherryHQ/cherry-studio/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "cherry_studio_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/CherryHQ/cherry-studio/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "Cherry Studio Releases", DownloadURL: "https://github.com/CherryHQ/cherry-studio/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{Supported: true, ManualOnly: true, DefaultModel: "gpt-5.4", ManualMenuPath: "Cherry Studio → Settings → Model Provider → Add → OpenAI"},
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "Cherry Studio",
			ExclusiveConfigDirs:  []string{"home:.cherrystudio", "appdata:CherryStudio"},
		},
	},
	{
		ID:            "lobehub",
		DisplayName:   "LobeHub Desktop",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages", "gemini"},
		Release: contract.ReleaseChannelSpec{
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/lobehub/lobehub/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "lobehub_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/lobehub/lobehub/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "LobeHub Official Download", DownloadURL: "https://lobehub.com"},
			},
		},
		Quickstart: contract.QuickstartCapability{Supported: true, ManualOnly: true, DefaultModel: "gpt-5.4", ManualMenuPath: "LobeHub → Settings → AI Service Provider → OpenAI"},
		Uninstall: contract.UninstallSpec{
			SoftwareManagerQuery: "LobeHub",
			ExclusiveConfigDirs:  []string{"appdata:LobeHub"},
			SiblingAgentIDs:      []string{"lobehub_cli"},
		},
	},
	{
		ID:            "lobehub_cli",
		DisplayName:   "LobeHub CLI",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@lobehub/cli",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/lobehub/lobehub/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@lobehub/cli)", Command: "npm install -g @lobehub/cli@latest"},
			},
		},
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@lobehub/cli"},
			ExclusiveConfigDirs: []string{"home:.lobehub"},
			SiblingAgentIDs:     []string{"lobehub"},
		},
	},
}
