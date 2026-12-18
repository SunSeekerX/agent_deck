package declarative

import "agent_deck/internal/drivers/agents/contract"

// builtinTier2Specs declares the 28 extended-tier ecosystem agent drivers.
var builtinTier2Specs = []Spec{
	{
		ID:            "claude_desktop",
		DisplayName:   "Claude Desktop",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://api.anthropic.com"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages"},
		WireProto: contract.WireProtocolDescriptor{
			Code:              "claude_messages",
			Label:             "Claude Messages",
			WirePath:          "/v1/messages",
			AllowVendorRefine: true,
		},
		Release: contract.ReleaseChannelSpec{
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "winget", Label: "WinGet (Anthropic.Claude)", Command: "winget upgrade --id Anthropic.Claude -e", Platform: "windows"},
				{Channel: "download", Label: "Claude Desktop Download", DownloadURL: "https://claude.ai/download"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:          true,
			DefaultModel:       "claude-sonnet-4-5",
			ProtocolRule:       contract.QSProtocolFixed,
			FixedProtocol:      "anthropic_messages",
			AnthropicProbeMode: contract.QSProbeStripV1,
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			WingetIDs:            []string{"Anthropic.Claude"},
			ExclusiveConfigDirs:  []string{"appdata:Claude"},
			SoftwareManagerQuery: "Claude",
		},
	},
	{
		ID:           "codex_desktop",
		DisplayName:  "Codex Desktop",
		OfficialAuth: "chatgpt",
		APIKeyAuth:   "api_key",
		Endpoints: []string{
			"https://api.openai.com/v1",
			"https://chatgpt.com/backend-api/codex",
		},
		EnvKeys: []string{"OPENAI_API_KEY"},
		AuthHints: []string{
			"model_provider",
			"openai_base_url",
			"chatgpt_base_url",
			"OPENAI_BASE_URL",
			"OPENAI_API_KEY",
			"auth_mode",
		},
		PrimaryProto:  "openai_responses",
		SupportProtos: []string{"openai_responses"},
		GatewayPrefix: "/proxy/codex",
		WireProto: contract.WireProtocolDescriptor{
			Code:              "openai_responses",
			Label:             "OpenAI Responses",
			WirePath:          "/v1/responses",
			AllowVendorRefine: true,
			AllowChatFallback: false,
		},
		Release: contract.ReleaseChannelSpec{
			SkipDesktopRemote: true,
			UpdateOptions: []contract.UpdateCommandSpec{
				{
					Channel:     "desktop",
					Label:       "Microsoft Store (Codex Desktop)",
					Command:     "winget upgrade 9PLM9XGG6VKS --source msstore",
					DownloadURL: "ms-windows-store://pdp/?ProductId=9PLM9XGG6VKS",
					Platform:    "windows",
				},
			},
		},
		OAuthFiles:    []string{".codex/auth.json"},
		OAuthProvider: "OpenAI ChatGPT",
		ProfileOAuth: []contract.OAuthProfileSlot{
			{
				Role:    "auth",
				Label:   "Codex Auth (auth.json)",
				RelPath: ".codex/auth.json",
				BaseDir: "home",
				Path:    ".codex/auth.json",
				Format:  "json",
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:     true,
			DefaultModel:  "gpt-5.4",
			ProtocolRule:  contract.QSProtocolFixed,
			FixedProtocol: "openai_responses",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".codex/config.toml"},
				{BaseDir: "home", RelPath: ".codex/auth.json"},
			},
		},
		MCPFormat: "toml",
		MCPTopKey: "mcp_servers",
		AutoCompact: contract.AutoCompactSpec{
			Supported:       true,
			StorageKind:     contract.AutoCompactStorageConfigFile,
			KeyName:         "model_auto_compact_token_limit",
			FormatKind:      "tokens_int",
			Placeholder:     "180000",
			DefaultLabelKey: "t_agents_compact_default_codex",
			NoteKey:         "t_agents_compact_note_codex_cap",
			Presets: []contract.AutoCompactPreset{
				{ID: "default", Value: "", LabelKey: "t_agents_compact_preset_codex_default", HintKey: "t_agents_compact_hint_codex_default"},
				{ID: "fast", Value: "128000", LabelKey: "t_agents_compact_preset_codex_fast", HintKey: "t_agents_compact_hint_codex_fast"},
				{ID: "balanced", Value: "180000", LabelKey: "t_agents_compact_preset_codex_balanced", HintKey: "t_agents_compact_hint_codex_balanced", Recommended: true},
				{ID: "deep", Value: "300000", LabelKey: "t_agents_compact_preset_codex_deep", HintKey: "t_agents_compact_hint_codex_deep"},
			},
		},
		Uninstall: contract.UninstallSpec{
			MSStoreIDs:           []string{"9PLM9XGG6VKS"},
			SiblingAgentIDs:      []string{"codex"},
			SoftwareManagerQuery: "Codex",
		},
	},
	{
		ID:            "opencode_desktop",
		DisplayName:   "OpenCode Desktop",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY", "DEEPSEEK_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "openai_responses", "anthropic_messages", "gemini", "grok_responses"},
		GatewayPrefix: "/proxy/opencode",
		WireProto: contract.WireProtocolDescriptor{
			DetectFromConfig: true,
		},
		Release: contract.ReleaseChannelSpec{
			UnavailableMessage: "opencode desktop latest version unavailable",
			DesktopSources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/anomalyco/opencode/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "opencode_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/anomalyco/opencode/releases",
				},
			},
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/anomalyco/opencode/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "opencode_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/anomalyco/opencode/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "OpenCode Desktop Download", DownloadURL: "https://opencode.ai/download"},
			},
		},
		OAuthFiles:    []string{"opencode/auth.json"},
		OAuthProvider: "OpenCode OAuth",
		ProfileOAuth: []contract.OAuthProfileSlot{
			{
				Role:    "oauth_credentials",
				Label:   "OpenCode Auth (auth.json)",
				RelPath: "opencode/auth.json",
				BaseDir: "xdg_data",
				Path:    "opencode/auth.json",
				Format:  "json",
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "xdg_config", RelPath: "opencode/opencode.json"},
			},
		},
		MCPFormat: "jsonc",
		MCPTopKey: "mcp",
		Uninstall: contract.UninstallSpec{
			SiblingAgentIDs:      []string{"opencode"},
			SoftwareManagerQuery: "OpenCode",
		},
	},
	{
		ID:          "copilot",
		DisplayName: "GitHub Copilot CLI",
		APIKeyAuth:  "api_key",
		Endpoints: []string{
			"https://api.githubcopilot.com",
			"https://githubcopilot.com",
			"*.githubcopilot.com",
		},
		EnvKeys:       []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"},
		AuthHints:     []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "COPILOT_PROVIDER_BASE_URL"},
		PrimaryProto:  "openai_responses",
		SupportProtos: []string{"openai_responses", "openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@github/copilot",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/features/copilot/cli",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@github/copilot)", Command: "npm install -g @github/copilot@latest"},
				{Channel: "winget", Label: "WinGet (GitHub.Copilot)", Command: "winget upgrade --id GitHub.Copilot -e", Platform: "windows"},
			},
		},
		OAuthFiles:    []string{".copilot/hosts.json", ".copilot/config.json", "gh/hosts.yml"},
		OAuthProvider: "GitHub OAuth",
		ProfileOAuth: []contract.OAuthProfileSlot{
			{
				Role:    "oauth_credentials",
				Label:   "Copilot Hosts (hosts.json)",
				RelPath: ".copilot/hosts.json",
				BaseDir: "home",
				Path:    ".copilot/hosts.json",
				Format:  "json",
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:      true,
			ManualOnly:     true,
			DefaultModel:   "claude-sonnet-4-5",
			ProtocolRule:   contract.QSProtocolAnthropicOnURL,
			ManualMenuPath: "BYOK Environment Variables -> copilot",
			CopilotBYOKEnv: true,
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@github/copilot"},
			WingetIDs:           []string{"GitHub.Copilot"},
			BrewCasks:           []string{"copilot-cli"},
			ExclusiveConfigDirs: []string{"home:.copilot"},
			SiblingAgentIDs:     []string{"vscode_copilot"},
		},
	},
	{
		ID:          "vscode_copilot",
		DisplayName: "VS Code Copilot Chat",
		APIKeyAuth:  "api_key",
		Endpoints: []string{
			"https://api.githubcopilot.com",
			"https://githubcopilot.com",
			"*.githubcopilot.com",
		},
		EnvKeys:       []string{"COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"},
		PrimaryProto:  "openai_responses",
		SupportProtos: []string{"openai_responses", "openai_chat"},
		OAuthFiles:    []string{".copilot/hosts.json", ".copilot/config.json", "gh/hosts.yml"},
		OAuthProvider: "GitHub OAuth",
		MCPFormat:     "jsonc",
		MCPTopKey:     "servers",
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs: []string{"GitHub.copilot-chat", "GitHub.copilot"},
			SiblingAgentIDs:    []string{"copilot"},
		},
	},
	{
		ID:            "cline",
		DisplayName:   "Cline",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "VS Code Marketplace", DownloadURL: "https://marketplace.visualstudio.com/items?itemName=saoudrizwan.claude-dev"},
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
			VSCodeExtensionIDs: []string{"saoudrizwan.claude-dev"},
			SiblingAgentIDs:    []string{"cline_cli"},
		},
	},
	{
		ID:            "roo",
		DisplayName:   "Roo Code",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Quickstart: contract.QuickstartCapability{
			Supported:           true,
			DefaultModel:        "claude-sonnet-4-5",
			ManualMenuPath:      "VS Code -> Roo Code: Import Settings (~/roo-code-settings.json)",
			ManualStaticSnippet: `"roo-cline.autoImportSettingsPath": "~/roo-code-settings.json"`,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: "roo-code-settings.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs:  []string{"RooVeterinaryInc.roo-cline"},
			ExclusiveConfigDirs: []string{"home:.roo"},
		},
	},
	{
		ID:            "hermes",
		DisplayName:   "Hermes Agent",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENROUTER_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "openai_responses", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/NousResearch/hermes-agent/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "hermes_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/NousResearch/hermes-agent/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "native", Label: "Official Shell Installer", Command: "curl -fsSL https://hermes-agent.nousresearch.com/install.sh | bash", Platform: "wsl"},
				{Channel: "native", Label: "Official PowerShell Installer", Command: "iex (irm https://hermes-agent.nousresearch.com/install.ps1)", Platform: "windows"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "gpt-5.4",
			ProtocolRule: contract.QSProtocolAnthropicOrCodex,
		},
		MCPFormat: "yaml",
		MCPTopKey: "mcp_servers",
		Uninstall: contract.UninstallSpec{
			SelfUninstallArgs:   []string{"uninstall", "--yes"},
			ExclusiveConfigDirs: []string{"home:.hermes"},
		},
	},
	{
		ID:            "pi",
		DisplayName:   "Pi Coding Agent",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_responses", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@earendil-works/pi-coding-agent",
					SourceLabel: "npm",
					ReleaseURL:  "https://pi.dev",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@earendil-works/pi-coding-agent)", Command: "npm install -g --ignore-scripts @earendil-works/pi-coding-agent@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "gpt-5.4",
			ProtocolRule: contract.QSProtocolAnthropicOrCodex,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".pi/agent/models.json"},
				{BaseDir: "home", RelPath: ".pi/agent/settings.json"},
			},
		},
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@earendil-works/pi-coding-agent"},
			ExclusiveConfigDirs: []string{"home:.pi"},
		},
	},
	{
		ID:            "omp",
		DisplayName:   "Oh My Pi",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_responses", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "bun",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@oh-my-pi/pi-coding-agent",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/can1357/oh-my-pi",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "bun", Label: "bun (@oh-my-pi/pi-coding-agent)", Command: "bun install -g @oh-my-pi/pi-coding-agent@latest"},
				{Channel: "npm", Label: "npm (@oh-my-pi/pi-coding-agent)", Command: "npm install -g @oh-my-pi/pi-coding-agent@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "gpt-5.4",
			ProtocolRule: contract.QSProtocolAnthropicOrCodex,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".omp/agent/models.yml"},
				{BaseDir: "home", RelPath: ".omp/agent/config.yml"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			BunPackages:         []string{"@oh-my-pi/pi-coding-agent"},
			NPMPackages:         []string{"@oh-my-pi/pi-coding-agent"},
			NativeLayoutKind:    "omp",
			ExclusiveConfigDirs: []string{"home:.omp"},
		},
	},
	{
		ID:          "kimi",
		DisplayName: "Kimi Code",
		APIKeyAuth:  "api_key",
		Endpoints: []string{
			"https://api.moonshot.cn/v1",
			"https://api.moonshot.ai/v1",
			"https://api.kimi.com/v1",
		},
		EnvKeys:       []string{"KIMI_API_KEY", "MOONSHOT_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@moonshot-ai/kimi-code",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/MoonshotAI/kimi-code",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@moonshot-ai/kimi-code)", Command: "npm install -g @moonshot-ai/kimi-code@latest"},
				{Channel: "native", Label: "Official Shell Installer", Command: "curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash", Platform: "wsl"},
				{Channel: "native", Label: "Official PowerShell Installer", Command: "irm https://code.kimi.com/kimi-code/install.ps1 | iex", Platform: "windows"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "kimi-k2.5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".kimi-code/config.toml"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@moonshot-ai/kimi-code"},
			ExclusiveConfigDirs: []string{"home:.kimi-code", "home:.kimi"},
		},
	},
	{
		ID:            "openclaw",
		DisplayName:   "OpenClaw CLI",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "openclaw",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/OpenClaw/OpenClaw",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (openclaw)", Command: "npm install -g openclaw@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".openclaw/openclaw.json"},
			},
		},
		MCPFormat: "jsonc",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"openclaw"},
			PNPMPackages:        []string{"openclaw"},
			BunPackages:         []string{"openclaw"},
			PreUninstallSvcArgs: []string{"uninstall", "--service", "--yes", "--non-interactive"},
			ExclusiveConfigDirs: []string{"home:.openclaw"},
			SiblingAgentIDs:     []string{"openclaw_desktop"},
		},
	},
	{
		ID:            "openclaw_desktop",
		DisplayName:   "OpenClaw Desktop",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		GatewayPrefix: "/proxy/openclaw",
		Release: contract.ReleaseChannelSpec{
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "OpenClaw Desktop Releases", DownloadURL: "https://github.com/OpenClaw/OpenClaw/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".openclaw/openclaw.json"},
			},
		},
		MCPFormat: "jsonc",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			SiblingAgentIDs:      []string{"openclaw"},
			SoftwareManagerQuery: "OpenClaw",
		},
	},
	{
		ID:            "workbuddy",
		DisplayName:   "WorkBuddy",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"Tencent CodeBuddy"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat"},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".workbuddy/models.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs:  []string{"home:.workbuddy"},
			SoftwareManagerQuery: "WorkBuddy",
		},
	},
	{
		ID:            "codebuddy",
		DisplayName:   "CodeBuddy",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"Tencent CodeBuddy"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@tencent-ai/codebuddy-code",
					SourceLabel: "npm",
					ReleaseURL:  "https://www.codebuddy.ai",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@tencent-ai/codebuddy-code)", Command: "npm install -g @tencent-ai/codebuddy-code@latest"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".codebuddy/models.json"},
				{BaseDir: "home", RelPath: ".codebuddy/settings.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@tencent-ai/codebuddy-code"},
			ExclusiveConfigDirs: []string{"home:.codebuddy"},
		},
	},
	{
		ID:            "zcode",
		DisplayName:   "ZCode Desktop",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://open.bigmodel.cn", "https://api.z.ai"},
		EnvKeys:       []string{"ZHIPU_API_KEY", "BIGMODEL_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "openai_responses", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DesktopSources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/zai-org/ZCode/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "zcode_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://zcode.z.ai",
				},
			},
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/zai-org/ZCode/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "zcode_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://zcode.z.ai",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "ZCode Desktop Download", DownloadURL: "https://zcode.z.ai"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicOrCodex,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".zcode/v2/provider_config.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			SiblingAgentIDs:      []string{"zcode_cli"},
			SoftwareManagerQuery: "ZCode",
		},
	},
	{
		ID:            "zcode_cli",
		DisplayName:   "ZCode CLI",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://open.bigmodel.cn", "https://api.z.ai"},
		EnvKeys:       []string{"ZHIPU_API_KEY", "BIGMODEL_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "openai_responses", "anthropic_messages"},
		GatewayPrefix: "/proxy/zcode",
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/zai-org/ZCode/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "zcode_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/zai-org/ZCode/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "ZCode CLI Releases", DownloadURL: "https://github.com/zai-org/ZCode/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicOrCodex,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".zcode/v2/provider_config.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"home:.zcode/cli"},
			SiblingAgentIDs:     []string{"zcode"},
		},
	},
	{
		ID:            "mcode",
		DisplayName:   "MCode",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://api.minimaxi.com", "https://api.minimax.chat"},
		EnvKeys:       []string{"MINIMAX_API_KEY"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@minimax-ai/code",
					SourceLabel: "npm",
					ReleaseURL:  "https://www.minimaxi.com",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@minimax-ai/code)", Command: `npm install -g @minimax-ai/code@latest --ignore-scripts=false --include=optional "--allow-scripts=@minimax-ai/code,better-sqlite3"`},
				{Channel: "native", Label: "Official PowerShell Installer", Command: "irm https://filecdn.minimax.chat/public/install.ps1 | iex", Platform: "windows"},
				{Channel: "native", Label: "Official Shell Installer", Command: "curl -fsSL https://filecdn.minimax.chat/public/install.sh | bash", Platform: "wsl"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:          true,
			DefaultModel:       "claude-sonnet-4-5",
			ProtocolRule:       contract.QSProtocolFixed,
			FixedProtocol:      "anthropic_messages",
			AnthropicProbeMode: contract.QSProbeKeepRaw,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".minimax/config.yaml"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@minimax-ai/code"},
			ExclusiveConfigDirs: []string{"home:.minimax"},
		},
	},
	{
		ID:            "dsh",
		DisplayName:   "DeepSeek Harness",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://api.deepseek.com"},
		EnvKeys:       []string{"DEEPSEEK_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "npm",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeNPM,
					Package:     "@deepseek-ai/dsh",
					SourceLabel: "npm",
					ReleaseURL:  "https://github.com/deepseek-ai/deepseek-harness",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "npm", Label: "npm (@deepseek-ai/dsh)", Command: "npm install -g @deepseek-ai/dsh@latest --engine-strict"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:           true,
			DefaultModel:        "deepseek-chat",
			ProtocolRule:        contract.QSProtocolAnthropicNoV1,
			ManualMenuPath:      "DSH Web/CLI -> DSH_RELAY_KEY",
			RuntimeAPIKeyEnvVar: "DSH_RELAY_KEY",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".dsh/profiles/web/cordis.patch.yml"},
			},
		},
		MCPFormat: "yaml",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			NPMPackages:         []string{"@deepseek-ai/dsh"},
			ExclusiveConfigDirs: []string{"home:.dsh"},
		},
	},
	{
		ID:            "aider",
		DisplayName:   "Aider",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "DEEPSEEK_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "uv",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbePyPI,
					URL:         "https://pypi.org/pypi/aider-chat/json",
					OverrideKey: "aider_pypi",
					SourceLabel: "PyPI",
					ReleaseURL:  "https://pypi.org/project/aider-chat/",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "uv", Label: "uv tool (aider-chat)", Command: "uv tool upgrade aider-chat"},
				{Channel: "pipx", Label: "pipx (aider-chat)", Command: "pipx upgrade aider-chat"},
				{Channel: "pip", Label: "pip (aider-chat)", Command: "pip install -U aider-chat"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".aider.conf.yml"},
			},
		},
		Uninstall: contract.UninstallSpec{
			UVToolPackages: []string{"aider-chat"},
			PipxPackages:   []string{"aider-chat"},
			PipPackages:    []string{"aider-chat"},
		},
	},
	{
		ID:            "goose",
		DisplayName:   "Goose CLI",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Release: contract.ReleaseChannelSpec{
			DefaultCLIChannel: "native",
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/aaif-goose/goose/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "goose_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/aaif-goose/goose/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "native", Label: "Official Shell Installer", Command: "curl -fsSL https://github.com/aaif-goose/goose/releases/download/stable/download_cli.sh | bash", Platform: "wsl"},
				{Channel: "download", Label: "GitHub Releases", DownloadURL: "https://github.com/aaif-goose/goose/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
		},
		MCPFormat: "yaml",
		MCPTopKey: "extensions",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs: []string{"xdg_config:goose"},
			SiblingAgentIDs:     []string{"goose_desktop"},
		},
	},
	{
		ID:            "goose_desktop",
		DisplayName:   "Goose Desktop",
		APIKeyAuth:    "api_key",
		EnvKeys:       []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY"},
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		GatewayPrefix: "/proxy/goose",
		Release: contract.ReleaseChannelSpec{
			DesktopSources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/aaif-goose/goose/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "goose_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/aaif-goose/goose/releases",
				},
			},
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/aaif-goose/goose/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "goose_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://github.com/aaif-goose/goose/releases",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "download", Label: "Goose Desktop Releases", DownloadURL: "https://github.com/aaif-goose/goose/releases"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			ProtocolRule: contract.QSProtocolAnthropicNoV1,
		},
		MCPFormat: "yaml",
		MCPTopKey: "extensions",
		Uninstall: contract.UninstallSpec{
			SiblingAgentIDs:      []string{"goose"},
			SoftwareManagerQuery: "Goose",
		},
	},
	{
		ID:            "continue",
		DisplayName:   "Continue",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "openai_chat",
		SupportProtos: []string{"openai_chat", "anthropic_messages"},
		Quickstart: contract.QuickstartCapability{
			Supported:    true,
			DefaultModel: "claude-sonnet-4-5",
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "home", RelPath: ".continue/config.yaml"},
			},
		},
		MCPFormat: "yaml",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs:  []string{"Continue.continue"},
			ExclusiveConfigDirs: []string{"home:.continue"},
		},
	},
	{
		ID:            "kilocode",
		DisplayName:   "Kilo Code",
		APIKeyAuth:    "api_key",
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Quickstart: contract.QuickstartCapability{
			Supported:          true,
			DefaultModel:       "claude-sonnet-4-5",
			ProtocolRule:       contract.QSProtocolAnthropicOnURL,
			AnthropicProbeMode: contract.QSProbeEnsureV1,
			PreviewPaths: []contract.QuickstartPathSpec{
				{BaseDir: "xdg_config", RelPath: "kilo/kilo.json"},
			},
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs:  []string{"kilocode.kilo-code"},
			ExclusiveConfigDirs: []string{"home:.kilocode"},
			SiblingAgentIDs:     []string{"kilo_cli"},
		},
	},
	{
		ID:            "cody",
		DisplayName:   "Sourcegraph Cody",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"https://sourcegraph.com"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages"},
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs:  []string{"sourcegraph.cody-ai"},
			ExclusiveConfigDirs: []string{"xdg_config:cody"},
		},
	},
	{
		ID:            "windsurf",
		DisplayName:   "Windsurf",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"Windsurf Cloud"},
		PrimaryProto:  "windsurf",
		SupportProtos: []string{"windsurf", "openai_chat"},
		WireProto: contract.WireProtocolDescriptor{
			Code:        "windsurf",
			Label:       "Windsurf Cascade",
			WirePath:    "Cascade gRPC",
			FixedNative: true,
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			ExclusiveConfigDirs:  []string{"appdata:Windsurf", "home:.codeium/windsurf"},
			SoftwareManagerQuery: "Windsurf",
		},
	},
	{
		ID:            "amazon_q",
		DisplayName:   "Amazon Q Developer",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"AWS Q Developer"},
		PrimaryProto:  "kiro",
		SupportProtos: []string{"kiro", "anthropic_messages"},
		WireProto: contract.WireProtocolDescriptor{
			Code:        "kiro",
			Label:       "Amazon Kiro",
			WirePath:    "AWS EventStream",
			FixedNative: true,
		},
		MCPFormat: "json",
		MCPTopKey: "mcpServers",
		Uninstall: contract.UninstallSpec{
			VSCodeExtensionIDs:  []string{"amazonwebservices.amazon-q-vscode"},
			ExclusiveConfigDirs: []string{"home:.aws/amazonq"},
		},
	},
	{
		ID:            "zed",
		DisplayName:   "Zed AI",
		APIKeyAuth:    "api_key",
		Endpoints:     []string{"Zed AI"},
		PrimaryProto:  "anthropic_messages",
		SupportProtos: []string{"anthropic_messages", "openai_chat"},
		Release: contract.ReleaseChannelSpec{
			Sources: []contract.ReleaseSourceSpec{
				{
					Kind:        contract.ReleaseProbeGitHub,
					URL:         "https://api.github.com/repos/zed-industries/zed/releases/latest",
					TagPrefix:   "v",
					OverrideKey: "zed_github",
					SourceLabel: "GitHub Releases",
					ReleaseURL:  "https://zed.dev/download",
				},
			},
			UpdateOptions: []contract.UpdateCommandSpec{
				{Channel: "winget", Label: "WinGet (ZedIndustries.Zed)", Command: "winget upgrade --id ZedIndustries.Zed -e", Platform: "windows"},
				{Channel: "download", Label: "Zed Official Download", DownloadURL: "https://zed.dev/download"},
			},
		},
		Quickstart: contract.QuickstartCapability{
			Supported:           true,
			DefaultModel:        "claude-sonnet-4-5",
			ManualMenuPath:      "Zed Settings -> Agent Panel -> Configure Providers (RELAY_API_KEY)",
			RuntimeAPIKeyEnvVar: "RELAY_API_KEY",
		},
		MCPFormat: "jsonc",
		MCPTopKey: "context_servers",
		Uninstall: contract.UninstallSpec{
			WingetIDs:            []string{"ZedIndustries.Zed"},
			ExclusiveConfigDirs:  []string{"appdata:Zed", "xdg_config:zed"},
			SoftwareManagerQuery: "Zed",
		},
	},
}
