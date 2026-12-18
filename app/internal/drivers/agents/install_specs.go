package registry

import (
	"strings"

	"agent_deck/internal/kit/i18n"
)

const ZCodeCLIQuickstartURL = "https://github.com/zai-org/ZCode/blob/main/apps/zcode-cli/docs/usage/01-quickstart.md"

type agentExtraMeta struct {
	DocsURL string
	Install *InstallSpec
}

// builtinInstallMeta 维护各官方 Agent 的安装文档链接与前置依赖规格（与官方 CLI/桌面端实际规范对齐）
var builtinInstallMeta = map[string]agentExtraMeta{
	"codex": {
		DocsURL: "https://developers.openai.com/codex/cli",
		Install: &InstallSpec{
			Summary: "支持通过 Node.js + npm 全局安装 @openai/codex，或在 Windows 下通过 WinGet 原生安装",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @openai/codex",
					UpgradeCmd:  "npm install -g @openai/codex@latest",
					VerifyCmd:   "codex --version",
					Recommended: true,
					Notes:       "需确保 npm 全局 bin 目录（Windows 默认 %APPDATA%\\npm）已在 PATH 中；安装完成后新开终端验证",
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20 LTS)", MinVersion: "20.0.0", Reason: "运行 npm 与 @openai/codex 包装入口所需"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "从 npm registry 安装 @openai/codex"},
						{ToolID: "git", Label: "Git", Optional: true, Reason: "在 Git 仓库内使用 Codex 代码变更与回退功能推荐安装"},
					},
				},
				{
					ID:         "winget",
					Label:      "WinGet 原生安装 (Windows)",
					Platform:   "windows",
					Command:    "winget install OpenAI.Codex",
					UpgradeCmd: "winget upgrade OpenAI.Codex",
					VerifyCmd:  "codex --version",
					Notes:      "无需 Node.js，直接拉取官方原生可执行文件；安装后请重开终端刷新 PATH",
					Requires: []ToolRequirement{
						{ToolID: "winget", Label: "WinGet (Windows 包管理器)", Platforms: "windows", Reason: "通过 Windows 官方源安装 OpenAI.Codex"},
						{ToolID: "git", Label: "Git", Optional: true, Reason: "推荐安装以支持仓库级上下文与补丁回退"},
					},
				},
				{
					ID:         "ps1",
					Label:      "PowerShell 独立安装脚本 (Windows)",
					Platform:   "windows",
					Command:    "irm https://chatgpt.com/codex/install.ps1 | iex",
					UpgradeCmd: "irm https://chatgpt.com/codex/install.ps1 | iex",
					VerifyCmd:  "codex --version",
					Notes:      "OpenAI 官方独立发布包，免 Node.js 运行时，安装到 %LOCALAPPDATA%\\Programs\\OpenAI\\Codex\\bin",
				},
				{
					ID:         "sh",
					Label:      "Shell 独立安装脚本 (WSL / Linux)",
					Platform:   "unix",
					Command:    "curl -fsSL https://chatgpt.com/codex/install.sh | sh",
					UpgradeCmd: "curl -fsSL https://chatgpt.com/codex/install.sh | sh",
					VerifyCmd:  "codex --version",
					Notes:      "OpenAI 官方独立发布包，免 Node.js 运行时，安装到 ~/.codex/packages/standalone 并链接至 ~/.local/bin",
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载官方独立安装脚本"},
					},
				},
			},
		},
	},
	"codex_desktop": {
		DocsURL: "https://developers.openai.com/codex/app",
		Install: &InstallSpec{
			Summary: "从 Microsoft Store 或 WinGet 安装 OpenAI 官方 Codex Desktop 客户端（与 Codex CLI 共享 ~/.codex 配置）",
			Methods: []InstallMethod{
				{
					ID:          "desktop_store",
					Label:       "Codex Desktop 桌面版 (Microsoft Store)",
					Platform:    "windows",
					Command:     "winget install 9PLM9XGG6VKS --source msstore --accept-package-agreements --accept-source-agreements",
					UpgradeCmd:  "winget upgrade 9PLM9XGG6VKS --source msstore",
					DownloadURL: "ms-windows-store://pdp/?ProductId=9PLM9XGG6VKS",
					Recommended: true,
					Notes:       "OpenAI 官方桌面端，与 Codex CLI 共用 ~/.codex/config.toml 和 ~/.codex/auth.json",
					Requires: []ToolRequirement{
						{ToolID: "winget", Label: "WinGet (Windows 包管理器)", Optional: true, Platforms: "windows", Reason: "可通过微软商店源静默安装，也可直接点击商店链接安装"},
					},
				},
			},
		},
	},
	"claude": {
		DocsURL: "https://docs.anthropic.com/en/docs/claude-code/getting-started",
		Install: &InstallSpec{
			Summary: "Windows 推荐使用官方 PowerShell 原生安装脚本或 WinGet（建议安装 Git for Windows / Git Bash），也支持 npm 全局安装",
			Methods: []InstallMethod{
				{
					ID:          "ps1",
					Label:       "PowerShell 原生安装器 (推荐)",
					Platform:    "windows",
					Command:     "irm https://claude.ai/install.ps1 | iex",
					UpgradeCmd:  "claude update",
					VerifyCmd:   "claude --version",
					Recommended: true,
					Notes:       "官方推荐方式，内置后台自动更新且无需管理 Node.js 版本；Windows 下依赖 Git Bash 执行工具命令",
					Requires: []ToolRequirement{
						{ToolID: "git_bash", Label: "Git for Windows (Git Bash)", Platforms: "windows", Reason: "Claude Code 在 Windows 下使用 Git Bash 安全执行 shell 命令"},
						{ToolID: "git", Label: "Git", Optional: true, Reason: "版本追踪与工作区检查"},
					},
				},
				{
					ID:         "winget",
					Label:      "WinGet 安装 (Windows)",
					Platform:   "windows",
					Command:    "winget install Anthropic.ClaudeCode",
					UpgradeCmd: "winget upgrade Anthropic.ClaudeCode",
					VerifyCmd:  "claude --version",
					Notes:      "通过 WinGet 维护，升级需手动执行 winget upgrade",
					Requires: []ToolRequirement{
						{ToolID: "winget", Label: "WinGet (Windows 包管理器)", Platforms: "windows", Reason: "拉取官方 Anthropic.ClaudeCode 安装包"},
						{ToolID: "git_bash", Label: "Git for Windows (Git Bash)", Platforms: "windows", Reason: "Claude Code 工具命令执行依赖"},
					},
				},
				{
					ID:          "sh",
					Label:       "Shell 原生安装脚本 (WSL / Linux)",
					Platform:    "unix",
					Command:     "curl -fsSL https://claude.ai/install.sh | bash",
					UpgradeCmd:  "claude update",
					VerifyCmd:   "claude --version",
					Recommended: true,
					Notes:       "适用于 WSL 与 Linux 环境，自动安装原生二进制",
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载官方安装脚本"},
						{ToolID: "git", Label: "Git", Optional: true, Reason: "推荐安装用于代码仓库协作"},
					},
				},
				{
					ID:         "npm",
					Label:      "npm 全局安装",
					Platform:   "all",
					Command:    "npm install -g @anthropic-ai/claude-code",
					UpgradeCmd: "npm install -g @anthropic-ai/claude-code@latest",
					VerifyCmd:  "claude --version",
					Notes:      "跨平台通用方案，需 Node.js >= 18",
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "运行 npm 全局安装的 claude CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 @anthropic-ai/claude-code"},
						{ToolID: "git_bash", Label: "Git for Windows (Git Bash)", Platforms: "windows", Reason: "Windows 下运行 Claude Code 所需"},
					},
				},
			},
		},
	},
	"gemini": {
		DocsURL: "https://geminicli.com/docs",
		Install: &InstallSpec{
			Summary: "基于 Node.js (>= 20) 通过 npm 全局安装 @google/gemini-cli",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @google/gemini-cli",
					UpgradeCmd:  "npm install -g @google/gemini-cli@latest",
					VerifyCmd:   "gemini --version",
					Recommended: true,
					Notes:       "官方要求 Node.js >= 20.0.0；也可使用 npx @google/gemini-cli 临时免安装体验",
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "Gemini CLI 官方最低运行时版本要求"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @google/gemini-cli"},
					},
				},
			},
		},
	},
	"grokbuild": {
		DocsURL: "https://docs.x.ai",
		Install: &InstallSpec{
			Summary: "支持通过官方 PowerShell / Shell 脚本或 WinGet 安装 grok CLI，内置 grok update 自更新",
			Methods: []InstallMethod{
				{
					ID:          "ps1",
					Label:       "PowerShell 官方脚本 (Windows)",
					Platform:    "windows",
					Command:     "irm https://x.ai/cli/install.ps1 | iex",
					UpgradeCmd:  "grok update",
					VerifyCmd:   "grok --version",
					Recommended: true,
					Notes:       "安装后重开终端并配置 ~/.grok/config.toml 或 XAI_API_KEY；支持 grok update 自更新",
					Requires: []ToolRequirement{
						{ToolID: "git", Label: "Git", Optional: true, Reason: "在 Git 仓库内协作推荐"},
					},
				},
				{
					ID:         "winget",
					Label:      "WinGet 安装 (Windows)",
					Platform:   "windows",
					Command:    "winget install --id xAI.GrokBuild -e",
					UpgradeCmd: "winget upgrade --id xAI.GrokBuild -e",
					VerifyCmd:  "grok --version",
					Requires: []ToolRequirement{
						{ToolID: "winget", Label: "WinGet (Windows 包管理器)", Platforms: "windows", Reason: "通过 WinGet 安装与更新 xAI.GrokBuild"},
					},
				},
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux)",
					Platform:    "unix",
					Command:     "curl -fsSL https://x.ai/cli/install.sh | bash",
					UpgradeCmd:  "grok update",
					VerifyCmd:   "grok --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "拉取官方安装脚本"},
					},
				},
			},
		},
	},
	"opencode": {
		DocsURL: "https://opencode.ai/docs",
		Install: &InstallSpec{
			Summary: "支持 npm / Bun / Scoop 或 WSL Shell 脚本安装 opencode-ai，支持 opencode upgrade 自更新",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g opencode-ai",
					UpgradeCmd:  "npm install -g opencode-ai@latest",
					VerifyCmd:   "opencode --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "运行 npm 与 opencode-ai"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 opencode-ai"},
					},
				},
				{
					ID:         "bun",
					Label:      "Bun 全局安装",
					Platform:   "all",
					Command:    "bun install -g opencode-ai",
					UpgradeCmd: "bun install -g opencode-ai@latest",
					VerifyCmd:  "opencode --version",
					Requires: []ToolRequirement{
						{ToolID: "bun", Label: "Bun 运行时", Reason: "通过 bun 快速全局安装"},
					},
				},
				{
					ID:         "scoop",
					Label:      "Scoop 安装 (Windows)",
					Platform:   "windows",
					Command:    "scoop install opencode",
					UpgradeCmd: "scoop update opencode",
					VerifyCmd:  "opencode --version",
					Requires: []ToolRequirement{
						{ToolID: "scoop", Label: "Scoop 包管理器", Platforms: "windows", Reason: "通过 Scoop 安装原生 opencode"},
					},
				},
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux)",
					Platform:    "unix",
					Command:     "curl -fsSL https://opencode.ai/install | bash",
					UpgradeCmd:  "opencode upgrade",
					VerifyCmd:   "opencode --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载官方安装脚本"},
					},
				},
			},
		},
	},
	"opencode_desktop": {
		DocsURL: "https://opencode.ai/docs",
		Install: &InstallSpec{
			Summary: "从 OpenCode 官网或 GitHub Releases 下载官方桌面客户端（与 OpenCode CLI 共享 opencode.json[c]）",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 OpenCode Desktop (推荐)",
					Platform:    "all",
					DownloadURL: "https://opencode.ai/download",
					Recommended: true,
				},
			},
		},
	},
	"copilot": {
		DocsURL: "https://docs.github.com/en/copilot/how-tos/copilot-cli",
		Install: &InstallSpec{
			Summary: "支持通过 Node.js (>= 22) + npm 安装 @github/copilot，或在 Windows 下通过 WinGet 安装（Windows 需 PowerShell >= 6）",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @github/copilot",
					UpgradeCmd:  "npm install -g @github/copilot@latest",
					VerifyCmd:   "copilot --version",
					Recommended: true,
					Notes:       "官方要求 Node.js >= 22，Windows 需 PowerShell v6 或更高版本；首次运行输入 /login 完成 GitHub 认证",
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 22)", MinVersion: "22.0.0", Reason: "GitHub Copilot CLI 官方要求 Node.js 22+"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 @github/copilot"},
						{ToolID: "pwsh", Label: "PowerShell (>= 6)", MinVersion: "6.0.0", Platforms: "windows", Reason: "GitHub Copilot CLI 官方 Windows 前置要求 PowerShell v6 或更高版本"},
					},
				},
				{
					ID:         "winget",
					Label:      "WinGet 安装 (Windows)",
					Platform:   "windows",
					Command:    "winget install GitHub.Copilot",
					UpgradeCmd: "winget upgrade GitHub.Copilot",
					VerifyCmd:  "copilot --version",
					Requires: []ToolRequirement{
						{ToolID: "winget", Label: "WinGet (Windows 包管理器)", Platforms: "windows", Reason: "安装 GitHub.Copilot 官方包"},
						{ToolID: "pwsh", Label: "PowerShell (>= 6)", MinVersion: "6.0.0", Platforms: "windows", Reason: "GitHub Copilot CLI 官方 Windows 前置要求 PowerShell v6 或更高版本"},
					},
				},
			},
		},
	},
	"aider": {
		DocsURL: "https://aider.chat/docs/install.html",
		Install: &InstallSpec{
			Summary: "推荐通过官方 PowerShell 脚本、uv tool 或 pipx 在独立 Python 环境中安装",
			Methods: []InstallMethod{
				{
					ID:          "uv",
					Label:       "uv tool 独立安装 (推荐)",
					Platform:    "all",
					Command:     "uv tool install --force --python python3.12 --with pip aider-chat@latest",
					UpgradeCmd:  "uv tool upgrade aider-chat",
					VerifyCmd:   "aider --version",
					Recommended: true,
					Notes:       "uv 会自动管理独立 Python 3.12 环境，避免污染系统 Python",
					Requires: []ToolRequirement{
						{ToolID: "uv", Label: "uv (Astral Python 工具链)", Reason: "拉取独立 Python 环境并安装 aider-chat"},
						{ToolID: "git", Label: "Git", Optional: true, Reason: "Aider 核心代码图谱与自动提交功能依赖 Git"},
					},
				},
				{
					ID:        "ps1",
					Label:     "PowerShell 官方脚本 (Windows)",
					Platform:  "windows",
					Command:   "powershell -ExecutionPolicy ByPass -c \"irm https://aider.chat/install.ps1 | iex\"",
					VerifyCmd: "aider --version",
					Notes:     "官方一键脚本，缺失 uv 时自动引导安装",
					Requires: []ToolRequirement{
						{ToolID: "git", Label: "Git", Optional: true, Reason: "仓库自动提交推荐"},
					},
				},
				{
					ID:         "pipx",
					Label:      "pipx 隔离安装",
					Platform:   "all",
					Command:    "pipx install aider-chat",
					UpgradeCmd: "pipx upgrade aider-chat",
					VerifyCmd:  "aider --version",
					Requires: []ToolRequirement{
						{ToolID: "python", Label: "Python (>= 3.10)", MinVersion: "3.10.0", Reason: "运行 pipx 与 aider-chat"},
						{ToolID: "pipx", Label: "pipx", Reason: "独立隔离安装 aider-chat"},
						{ToolID: "git", Label: "Git", Optional: true, Reason: "仓库自动提交推荐"},
					},
				},
			},
		},
	},
	"kimi": {
		DocsURL: "https://github.com/MoonshotAI/kimi-code",
		Install: &InstallSpec{
			Summary: "支持官方 PowerShell / Shell 安装脚本，也支持通过 Node.js (>= 22.19) + npm 安装 @moonshot-ai/kimi-code（Windows 需安装 Git Bash）",
			Methods: []InstallMethod{
				{
					ID:          "ps1",
					Label:       "PowerShell 官方脚本 (Windows)",
					Platform:    "windows",
					Command:     "irm https://code.kimi.com/kimi-code/install.ps1 | iex",
					VerifyCmd:   "kimi --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "git_bash", Label: "Git for Windows (Git Bash)", Platforms: "windows", Reason: "Kimi Code 在 Windows 首次运行前需要安装 Git for Windows (Git Bash)"},
					},
				},
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux)",
					Platform:    "unix",
					Command:     "curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash",
					VerifyCmd:   "kimi --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载官方安装脚本"},
					},
				},
				{
					ID:         "npm",
					Label:      "npm 全局安装",
					Platform:   "all",
					Command:    "npm install -g @moonshot-ai/kimi-code",
					UpgradeCmd: "npm install -g @moonshot-ai/kimi-code@latest",
					VerifyCmd:  "kimi --version",
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 22.19)", MinVersion: "22.19.0", Reason: "Kimi Code 官方要求 Node.js 22.19.0 或更高版本"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 @moonshot-ai/kimi-code"},
						{ToolID: "git_bash", Label: "Git for Windows (Git Bash)", Platforms: "windows", Reason: "Kimi Code 在 Windows 首次运行前需要安装 Git for Windows (Git Bash)"},
					},
				},
			},
		},
	},
	"hermes": {
		DocsURL: "https://hermes-agent.nousresearch.com",
		Install: &InstallSpec{
			Summary: "支持 Windows PowerShell 脚本或 WSL/Linux 官方 Shell 一键安装",
			Methods: []InstallMethod{
				{
					ID:          "ps1",
					Label:       "PowerShell 官方脚本 (Windows)",
					Platform:    "windows",
					Command:     "iex (irm https://hermes-agent.nousresearch.com/install.ps1)",
					VerifyCmd:   "hermes --version",
					Recommended: true,
				},
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux)",
					Platform:    "unix",
					Command:     "curl -fsSL https://hermes-agent.nousresearch.com/install.sh | bash",
					VerifyCmd:   "hermes --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载官方安装脚本"},
					},
				},
			},
		},
	},
	"pi": {
		DocsURL: "https://pi.dev",
		Install: &InstallSpec{
			Summary: "通过 npm 安装 @earendil-works/pi-coding-agent 或使用 Shell 脚本安装",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g --ignore-scripts @earendil-works/pi-coding-agent",
					UpgradeCmd:  "npm install -g --ignore-scripts @earendil-works/pi-coding-agent@latest",
					VerifyCmd:   "pi --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 22.19)", MinVersion: "22.19.0", Reason: "Pi Coding Agent 官方要求 Node.js 22.19 或更高版本"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 @earendil-works/pi-coding-agent"},
					},
				},
				{
					ID:        "sh",
					Label:     "Shell 安装脚本 (WSL / Linux)",
					Platform:  "unix",
					Command:   "curl -fsSL https://pi.dev/install.sh | sh",
					VerifyCmd: "pi --version",
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "拉取官方安装脚本"},
					},
				},
			},
		},
	},
	"omp": {
		DocsURL: "https://omp.sh",
		Install: &InstallSpec{
			Summary: "推荐使用 Bun 或 npm 全局安装 @oh-my-pi/pi-coding-agent",
			Methods: []InstallMethod{
				{
					ID:          "bun",
					Label:       "Bun 全局安装 (推荐)",
					Platform:    "all",
					Command:     "bun install -g @oh-my-pi/pi-coding-agent",
					UpgradeCmd:  "bun install -g @oh-my-pi/pi-coding-agent@latest",
					VerifyCmd:   "omp --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "bun", Label: "Bun 运行时", Reason: "Oh My Pi 推荐运行时与全局包管理器"},
					},
				},
				{
					ID:         "npm",
					Label:      "npm 全局安装",
					Platform:   "all",
					Command:    "npm install -g @oh-my-pi/pi-coding-agent",
					UpgradeCmd: "npm install -g @oh-my-pi/pi-coding-agent@latest",
					VerifyCmd:  "omp --version",
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 npm 与包装入口"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 @oh-my-pi/pi-coding-agent"},
					},
				},
				{
					ID:         "ps1",
					Label:      "PowerShell 原生脚本 (Windows)",
					Platform:   "windows",
					Command:    "irm https://omp.sh/install.ps1 | iex",
					UpgradeCmd: "irm https://omp.sh/install.ps1 | iex",
					VerifyCmd:  "omp --version",
					Notes:      "未安装 Bun 时自动拉取官方预编译原生二进制至 %LOCALAPPDATA%\\omp",
				},
				{
					ID:         "sh",
					Label:      "Shell 原生脚本 (WSL / Linux)",
					Platform:   "unix",
					Command:    "curl -fsSL https://omp.sh/install | sh",
					UpgradeCmd: "curl -fsSL https://omp.sh/install | sh",
					VerifyCmd:  "omp --version",
					Notes:      "未安装 Bun 时自动拉取官方预编译原生二进制至 ~/.local/bin/omp",
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载官方安装脚本"},
					},
				},
			},
		},
	},
	"codebuddy": {
		DocsURL: "https://www.codebuddy.ai",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装腾讯官方 @tencent-ai/codebuddy-code",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @tencent-ai/codebuddy-code",
					UpgradeCmd:  "npm install -g @tencent-ai/codebuddy-code@latest",
					VerifyCmd:   "codebuddy --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "运行 CodeBuddy CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 @tencent-ai/codebuddy-code"},
					},
				},
			},
		},
	},
	"goose": {
		DocsURL: "https://block.github.io/goose/docs/getting-started/installation",
		Install: &InstallSpec{
			Summary: "WSL/Linux 支持官方 Shell 脚本安装 goose CLI，Windows 可从 GitHub Releases 获取 CLI 二进制",
			Methods: []InstallMethod{
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux)",
					Platform:    "unix",
					Command:     "curl -fsSL https://github.com/aaif-goose/goose/releases/download/stable/download_cli.sh | bash",
					VerifyCmd:   "goose --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载官方 CLI 安装脚本"},
					},
				},
				{
					ID:          "download",
					Label:       "GitHub Releases 下载 CLI",
					Platform:    "windows",
					DownloadURL: "https://github.com/aaif-goose/goose/releases",
					Recommended: true,
				},
			},
		},
	},
	"goose_desktop": {
		DocsURL: "https://block.github.io/goose/docs/getting-started/installation",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 Goose Desktop 官方桌面安装包（与 Goose CLI 共享 config.yaml）",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Goose Desktop (推荐)",
					Platform:    "all",
					DownloadURL: "https://github.com/aaif-goose/goose/releases",
					Recommended: true,
				},
			},
		},
	},
	"kiro": {
		DocsURL: "https://kiro.dev/docs",
		Install: &InstallSpec{
			Summary: "从 Kiro 官网下载桌面 IDE 安装包（与 Kiro CLI 独立版本追踪）",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Kiro IDE (推荐)",
					Platform:    "all",
					DownloadURL: "https://kiro.dev/downloads/",
					Recommended: true,
					Notes:       "支持 Windows / macOS / Linux，安装后自动启用 Kiro IDE 设置与 MCP 热加载",
				},
			},
		},
	},
	"kiro_cli": {
		DocsURL: "https://kiro.dev/docs/cli/",
		Install: &InstallSpec{
			Summary: "支持通过官方 Shell / PowerShell 安装器安装 kiro-cli，内置 kiro-cli update 自更新",
			Methods: []InstallMethod{
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux / macOS)",
					Platform:    "unix",
					Command:     "curl -fsSL https://cli.kiro.dev/install | bash",
					UpgradeCmd:  "kiro-cli update",
					VerifyCmd:   "kiro-cli --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载官方 kiro-cli 安装脚本"},
					},
				},
				{
					ID:          "download",
					Label:       "官网下载 Kiro CLI (Windows)",
					Platform:    "windows",
					UpgradeCmd:  "kiro-cli update",
					VerifyCmd:   "kiro-cli --version",
					DownloadURL: "https://kiro.dev/cli/",
					Recommended: true,
					Notes:       "Windows 安装后默认位于 %LOCALAPPDATA%\\Kiro-Cli\\kiro-cli.exe，支持 kiro-cli update 原地自更新",
				},
			},
		},
	},
	"cursor": {
		DocsURL: "https://docs.cursor.com",
		Install: &InstallSpec{
			Summary: "从 Cursor 官网下载桌面 IDE 安装包，或在 Windows 通过 WinGet 安装",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Cursor IDE (推荐)",
					Platform:    "all",
					DownloadURL: "https://www.cursor.com/downloads",
					Recommended: true,
				},
				{
					ID:         "winget",
					Label:      "WinGet 安装 (Windows)",
					Platform:   "windows",
					Command:    "winget install Anysphere.Cursor",
					UpgradeCmd: "winget upgrade Anysphere.Cursor",
					Requires: []ToolRequirement{
						{ToolID: "winget", Label: "WinGet (Windows 包管理器)", Platforms: "windows", Reason: "拉取 Anysphere.Cursor 安装包"},
					},
				},
			},
		},
	},
	"cursor_cli": {
		DocsURL: "https://docs.cursor.com/en/cli/overview",
		Install: &InstallSpec{
			Summary: "支持通过 Cursor 官方 PowerShell / Shell 脚本安装 cursor-agent（别名 agent），内置 cursor-agent update 自更新",
			Methods: []InstallMethod{
				{
					ID:          "ps1",
					Label:       "PowerShell 官方脚本 (Windows)",
					Platform:    "windows",
					Command:     "irm 'https://cursor.com/install?win32=true' | iex",
					UpgradeCmd:  "cursor-agent update",
					VerifyCmd:   "cursor-agent --version",
					Recommended: true,
					Notes:       "默认安装到 %LOCALAPPDATA%\\cursor-agent，提供 cursor-agent 与 agent 命令入口",
				},
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux / macOS)",
					Platform:    "unix",
					Command:     "curl https://cursor.com/install -fsS | bash",
					UpgradeCmd:  "cursor-agent update",
					VerifyCmd:   "cursor-agent --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载 Cursor CLI 官方安装脚本"},
					},
				},
			},
		},
	},
	"antigravity": {
		DocsURL: "https://antigravity.google",
		Install: &InstallSpec{
			Summary: "从 Google Antigravity 官网下载桌面 IDE 安装包",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Antigravity IDE (推荐)",
					Platform:    "all",
					DownloadURL: "https://antigravity.google",
					Recommended: true,
				},
			},
		},
	},
	"antigravity_cli": {
		DocsURL: "https://antigravity.google",
		Install: &InstallSpec{
			Summary: "支持通过官方 PowerShell / Shell 脚本安装 agy CLI，已安装后内置 agy update 自更新",
			Methods: []InstallMethod{
				{
					ID:          "ps1",
					Label:       "PowerShell 官方脚本 (Windows)",
					Platform:    "windows",
					Command:     "irm https://antigravity.google/cli/install.ps1 | iex",
					UpgradeCmd:  "agy update",
					VerifyCmd:   "agy --version",
					Recommended: true,
					Notes:       "安装官方原生二进制并自动配置 PATH，后续可直接执行 agy update 自更新",
				},
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux)",
					Platform:    "unix",
					Command:     "curl -fsSL https://antigravity.google/cli/install.sh | bash",
					UpgradeCmd:  "agy update",
					VerifyCmd:   "agy --version",
					Recommended: true,
					Notes:       "安装至 ~/.local/bin/agy，后续可直接执行 agy update 自更新",
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载官方 agy 安装脚本"},
					},
				},
				{
					ID:          "download",
					Label:       "官网获取 Antigravity CLI (agy)",
					Platform:    "all",
					UpgradeCmd:  "agy update",
					VerifyCmd:   "agy --version",
					DownloadURL: "https://antigravity.google",
					Notes:       "已安装 agy 后可直接执行 agy update 自动升级至官方最新清单版本",
				},
			},
		},
	},
	"claude_desktop": {
		DocsURL: "https://claude.ai/download",
		Install: &InstallSpec{
			Summary: "从 Claude 官网或 WinGet 安装官方桌面客户端",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Claude Desktop",
					Platform:    "all",
					DownloadURL: "https://claude.ai/download",
					Recommended: true,
				},
				{
					ID:         "winget",
					Label:      "WinGet 安装 (Windows)",
					Platform:   "windows",
					Command:    "winget install Anthropic.Claude",
					UpgradeCmd: "winget upgrade Anthropic.Claude",
					Requires: []ToolRequirement{
						{ToolID: "winget", Label: "WinGet (Windows 包管理器)", Platforms: "windows", Reason: "安装 Anthropic.Claude 桌面客户端"},
					},
				},
			},
		},
	},
	"cline": {
		DocsURL: "https://docs.cline.bot",
		Install: &InstallSpec{
			Summary: "在 VS Code 扩展市场安装 Cline 扩展 (saoudrizwan.claude-dev)",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=saoudrizwan.claude-dev",
					Recommended: true,
				},
			},
		},
	},
	"roo": {
		DocsURL: "https://docs.roocode.com",
		Install: &InstallSpec{
			Summary: "在 VS Code 扩展市场搜索安装 Roo Code (RooVeterinaryInc.roo-cline)",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=RooVeterinaryInc.roo-cline",
					Recommended: true,
				},
			},
		},
	},
	"openclaw": {
		DocsURL: "https://github.com/OpenClaw/OpenClaw",
		Install: &InstallSpec{
			Summary: "通过 Node.js (>=24.16.0 <25 || >=26.1.0) + npm 安装 OpenClaw CLI",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装",
					Platform:    "all",
					Command:     "npm install -g openclaw@latest",
					UpgradeCmd:  "npm install -g openclaw@latest",
					VerifyCmd:   "openclaw --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>=24.16.0 <25 || >=26.1.0)", MinVersion: ">=24.16.0 <25 || >=26.1.0", Reason: "OpenClaw 官方运行时契约要求 Node.js >=24.16.0 <25 或 >=26.1.0（不支持 22/23/25）"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 openclaw"},
					},
				},
			},
		},
	},
	"openclaw_desktop": {
		DocsURL: "https://github.com/OpenClaw/OpenClaw",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 OpenClaw Desktop 桌面客户端",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "下载 OpenClaw Desktop",
					Platform:    "all",
					DownloadURL: "https://github.com/OpenClaw/OpenClaw/releases",
					Recommended: true,
				},
			},
		},
	},
	"workbuddy": {
		DocsURL: "https://www.codebuddy.ai",
		Install: &InstallSpec{
			Summary: "从 CodeBuddy / WorkBuddy 官网下载桌面客户端",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 WorkBuddy",
					Platform:    "all",
					DownloadURL: "https://www.codebuddy.ai",
					Recommended: true,
				},
			},
		},
	},
	"zcode": {
		DocsURL: "https://github.com/zai-org/ZCode",
		Install: &InstallSpec{
			Summary: "从智谱 ZCode 官网或 GitHub Releases 下载 ZCode Desktop 桌面安装包",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 ZCode Desktop",
					Platform:    "all",
					DownloadURL: "https://zcode.z.ai",
					Recommended: true,
				},
			},
		},
	},
	"zcode_cli": {
		DocsURL: ZCodeCLIQuickstartURL,
		Install: &InstallSpec{
			Summary: "从智谱 ZCode 官方仓库获取并安装 zcode CLI",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "查看 ZCode CLI 安装指引",
					Platform:    "all",
					VerifyCmd:   "zcode --version",
					DownloadURL: ZCodeCLIQuickstartURL,
					Recommended: true,
				},
			},
		},
	},
	"mcode": {
		DocsURL: "https://www.minimaxi.com",
		Install: &InstallSpec{
			Summary: "支持通过 MiniMax 官方脚本或 npm 全局安装 @minimax-ai/code",
			Methods: []InstallMethod{
				{
					ID:          "ps1",
					Label:       "PowerShell 官方脚本 (Windows)",
					Platform:    "windows",
					Command:     "irm https://filecdn.minimax.chat/public/install.ps1 | iex",
					UpgradeCmd:  "irm https://filecdn.minimax.chat/public/install.ps1 | iex",
					VerifyCmd:   "mcode --version",
					Recommended: true,
				},
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux)",
					Platform:    "unix",
					Command:     "curl -fsSL https://filecdn.minimax.chat/public/install.sh | bash",
					UpgradeCmd:  "curl -fsSL https://filecdn.minimax.chat/public/install.sh | bash",
					VerifyCmd:   "mcode --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载 MiniMax Code 官方安装脚本"},
					},
				},
				{
					ID:         "npm",
					Label:      "npm 全局安装 (@minimax-ai/code)",
					Platform:   "all",
					Command:    `npm install -g @minimax-ai/code@latest --ignore-scripts=false --include=optional "--allow-scripts=@minimax-ai/code,better-sqlite3"`,
					UpgradeCmd: `npm install -g @minimax-ai/code@latest --ignore-scripts=false --include=optional "--allow-scripts=@minimax-ai/code,better-sqlite3"`,
					VerifyCmd:  "mcode --version",
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 @minimax-ai/code"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 @minimax-ai/code"},
					},
				},
				{
					ID:          "download",
					Label:       "访问 MiniMax 官网",
					Platform:    "all",
					DownloadURL: "https://www.minimaxi.com",
				},
			},
		},
	},
	"dsh": {
		DocsURL: "https://github.com/deepseek-ai/deepseek-harness",
		Install: &InstallSpec{
			Summary: "支持通过 npm 全局安装 @deepseek-ai/dsh 或参考开源仓库指引安装",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (@deepseek-ai/dsh)",
					Platform:    "all",
					Command:     "npm install -g @deepseek-ai/dsh@latest --engine-strict",
					UpgradeCmd:  "npm install -g @deepseek-ai/dsh@latest --engine-strict",
					VerifyCmd:   "dsh --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 22)", MinVersion: "22.0.0", Reason: "DeepSeek Harness 运行时依赖"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 @deepseek-ai/dsh"},
					},
				},
				{
					ID:          "download",
					Label:       "查看 GitHub 安装指引",
					Platform:    "all",
					DownloadURL: "https://github.com/deepseek-ai/deepseek-harness",
				},
			},
		},
	},
	"vscode_copilot": {
		DocsURL: "https://code.visualstudio.com/docs/copilot/overview",
		Install: &InstallSpec{
			Summary: "在 VS Code 内安装官方 GitHub Copilot Chat 插件",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=GitHub.copilot-chat",
					Recommended: true,
				},
			},
		},
	},
	"continue": {
		DocsURL: "https://docs.continue.dev",
		Install: &InstallSpec{
			Summary: "在 VS Code / JetBrains 插件市场安装 Continue 扩展",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=Continue.continue",
					Recommended: true,
				},
			},
		},
	},
	"kilocode": {
		DocsURL: "https://kilocode.ai/docs",
		Install: &InstallSpec{
			Summary: "在 VS Code 扩展市场安装 Kilo Code (kilocode.kilo-code)",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=kilocode.kilo-code",
					Recommended: true,
				},
			},
		},
	},
	"cody": {
		DocsURL: "https://sourcegraph.com/docs/cody",
		Install: &InstallSpec{
			Summary: "在 VS Code / JetBrains 插件市场安装 Sourcegraph Cody",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=sourcegraph.cody-ai",
					Recommended: true,
				},
			},
		},
	},
	"windsurf": {
		DocsURL: "https://docs.windsurf.com",
		Install: &InstallSpec{
			Summary: "从 Windsurf 官网下载桌面 IDE 安装包",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Windsurf IDE",
					Platform:    "all",
					DownloadURL: "https://windsurf.com/editor",
					Recommended: true,
				},
			},
		},
	},
	"amazon_q": {
		DocsURL: "https://docs.aws.amazon.com/amazonq/latest/qdeveloper-ug/",
		Install: &InstallSpec{
			Summary: "在 VS Code / JetBrains 安装 Amazon Q 插件，或按官方文档安装 CLI",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载与安装文档",
					Platform:    "all",
					DownloadURL: "https://aws.amazon.com/q/developer",
					Recommended: true,
				},
			},
		},
	},
	"zed": {
		DocsURL: "https://zed.dev/docs",
		Install: &InstallSpec{
			Summary: "从 Zed 官网下载或通过 WinGet / Linux 脚本安装高性能原生编辑器",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Zed 编辑器",
					Platform:    "all",
					DownloadURL: "https://zed.dev/download",
					Recommended: true,
				},
				{
					ID:         "winget",
					Label:      "WinGet 安装 (Windows)",
					Platform:   "windows",
					Command:    "winget install ZedIndustries.Zed",
					UpgradeCmd: "winget upgrade ZedIndustries.Zed",
					VerifyCmd:  "zed --version",
					Requires: []ToolRequirement{
						{ToolID: "winget", Label: "WinGet (Windows 包管理器)", Platforms: "windows", Reason: "拉取 ZedIndustries.Zed 安装包"},
					},
				},
			},
		},
	},
}

func cloneInstallSpec(src *InstallSpec) *InstallSpec {
	if src == nil {
		return nil
	}
	dst := &InstallSpec{
		Summary: src.Summary,
	}
	if len(src.Methods) > 0 {
		dst.Methods = make([]InstallMethod, len(src.Methods))
		for i, m := range src.Methods {
			dst.Methods[i] = m
			if len(m.Requires) > 0 {
				dst.Methods[i].Requires = append([]ToolRequirement(nil), m.Requires...)
			}
		}
	}
	return dst
}

// LocalizeInstallSpec 按当前全局活跃语言返回指定 Agent 安装规格的本地化深拷贝
func LocalizeInstallSpec(agentID string, spec *InstallSpec) *InstallSpec {
	if spec == nil {
		return nil
	}
	dst := cloneInstallSpec(spec)
	id := strings.ToLower(strings.TrimSpace(agentID))
	if id == "" {
		return dst
	}
	prefix := "t_registry_install_" + id
	if dst.Summary != "" {
		dst.Summary = i18n.Lookup(prefix+"_summary", dst.Summary)
	}
	for i := range dst.Methods {
		dst.Methods[i] = localizeInstallMethod(id, dst.Methods[i])
	}
	return dst
}

func localizeInstallMethod(agentID string, m InstallMethod) InstallMethod {
	id := strings.ToLower(strings.TrimSpace(agentID))
	mid := strings.ToLower(strings.TrimSpace(m.ID))
	if id == "" || mid == "" {
		return m
	}
	dst := m
	if len(m.Requires) > 0 {
		dst.Requires = append([]ToolRequirement(nil), m.Requires...)
	}
	mprefix := "t_registry_install_" + id + "_" + mid
	dst.Label = i18n.Lookup(mprefix+"_label", dst.Label)
	if dst.Notes != "" {
		dst.Notes = i18n.Lookup(mprefix+"_notes", dst.Notes)
	}
	for i := range dst.Requires {
		tid := strings.ToLower(strings.TrimSpace(dst.Requires[i].ToolID))
		if tid == "" {
			continue
		}
		rprefix := mprefix + "_req_" + tid
		dst.Requires[i].Label = i18n.Lookup(rprefix+"_label", dst.Requires[i].Label)
		if dst.Requires[i].Reason != "" {
			dst.Requires[i].Reason = i18n.Lookup(rprefix+"_reason", dst.Requires[i].Reason)
		}
	}
	return dst
}

// RecommendedInstallMethod 返回某 Agent 针对目标平台（"windows" | "unix"）的推荐安装方式（按当前语言本地化）
func RecommendedInstallMethod(spec AgentSpec, platform string) (InstallMethod, bool) {
	if spec.Install == nil || len(spec.Install.Methods) == 0 {
		return InstallMethod{}, false
	}
	plat := platform
	if plat == "" {
		plat = "windows"
	}
	// 先匹配同平台推荐命令型安装，再匹配同平台任意推荐，再回退通用
	var firstCmd *InstallMethod
	var firstAny *InstallMethod
	for i := range spec.Install.Methods {
		m := spec.Install.Methods[i]
		if m.Platform != "" && m.Platform != "all" && m.Platform != plat {
			continue
		}
		if firstAny == nil {
			cp := m
			firstAny = &cp
		}
		if m.Command != "" && firstCmd == nil {
			cp := m
			firstCmd = &cp
		}
		if m.Recommended && m.Command != "" {
			return localizeInstallMethod(spec.ID, m), true
		}
	}
	for i := range spec.Install.Methods {
		m := spec.Install.Methods[i]
		if m.Platform != "" && m.Platform != "all" && m.Platform != plat {
			continue
		}
		if m.Recommended {
			return localizeInstallMethod(spec.ID, m), true
		}
	}
	if firstCmd != nil {
		return localizeInstallMethod(spec.ID, *firstCmd), true
	}
	if firstAny != nil {
		return localizeInstallMethod(spec.ID, *firstAny), true
	}
	return localizeInstallMethod(spec.ID, spec.Install.Methods[0]), true
}
