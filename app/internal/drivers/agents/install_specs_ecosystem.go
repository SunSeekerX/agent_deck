package registry

// ecosystemInstallMeta 维护 51 个第二梯队扩展生态 Agent 的安装文档链接与官方安装方式
var ecosystemInstallMeta = map[string]agentExtraMeta{
	"droid": {
		DocsURL: "https://docs.factory.ai",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 Factory Droid CLI",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g droid",
					UpgradeCmd:  "npm install -g droid@latest",
					VerifyCmd:   "droid --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "运行 Factory Droid CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 droid"},
					},
				},
			},
		},
	},
	"qwen_code": {
		DocsURL: "https://qwenlm.github.io/qwen-code-docs/",
		Install: &InstallSpec{
			Summary: "通过 Node.js (>= 20) + npm 全局安装 @qwen-code/qwen-code",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @qwen-code/qwen-code",
					UpgradeCmd:  "npm install -g @qwen-code/qwen-code@latest",
					VerifyCmd:   "qwen --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 Qwen Code CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @qwen-code/qwen-code"},
					},
				},
			},
		},
	},
	"crush": {
		DocsURL: "https://github.com/charmbracelet/crush",
		Install: &InstallSpec{
			Summary: "通过 npm 安装 @charmland/crush 或从 GitHub Releases 下载预编译二进制",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @charmland/crush",
					UpgradeCmd:  "npm install -g @charmland/crush@latest",
					VerifyCmd:   "crush --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "通过 npm 安装 Crush"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @charmland/crush"},
					},
				},
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					DownloadURL: "https://github.com/charmbracelet/crush/releases",
				},
			},
		},
	},
	"forge": {
		DocsURL: "https://forgecode.dev/docs",
		Install: &InstallSpec{
			Summary: "通过 npm 全局安装 forgecode 或从 GitHub Releases 下载原生二进制",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g forgecode",
					UpgradeCmd:  "npm install -g forgecode@latest",
					VerifyCmd:   "forge --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "通过 npm 安装 forgecode"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 forgecode"},
					},
				},
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					DownloadURL: "https://github.com/tailcallhq/forgecode/releases",
				},
			},
		},
	},
	"kode": {
		DocsURL: "https://github.com/shareAI-lab/kode",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 @shareai-lab/kode",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @shareai-lab/kode",
					UpgradeCmd:  "npm install -g @shareai-lab/kode@latest",
					VerifyCmd:   "kode --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "运行 Kode CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @shareai-lab/kode"},
					},
				},
			},
		},
	},
	"openhands": {
		DocsURL: "https://docs.all-hands.dev",
		Install: &InstallSpec{
			Summary: "通过 npm 全局安装 @openhands/agent-canvas",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @openhands/agent-canvas",
					UpgradeCmd:  "npm install -g @openhands/agent-canvas@latest",
					VerifyCmd:   "openhands --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 OpenHands Agent Canvas"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @openhands/agent-canvas"},
					},
				},
			},
		},
	},
	"openinterpreter": {
		DocsURL: "https://docs.openinterpreter.com",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 Open Interpreter 或按官方文档安装",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "interpreter --version",
					DownloadURL: "https://github.com/openinterpreter/openinterpreter/releases",
					Recommended: true,
				},
			},
		},
	},
	"trae": {
		DocsURL: "https://docs.trae.ai",
		Install: &InstallSpec{
			Summary: "从 Trae 官网下载桌面 IDE 安装包（支持国际版 Trae 与国内版 Trae CN）",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Trae IDE (推荐)",
					Platform:    "all",
					DownloadURL: "https://www.trae.ai",
					Recommended: true,
				},
			},
		},
	},
	"trae_cli": {
		DocsURL: "https://github.com/bytedance/trae-agent",
		Install: &InstallSpec{
			Summary: "通过 uv tool 或 pip 安装字节跳动开源 trae-agent",
			Methods: []InstallMethod{
				{
					ID:          "uv",
					Label:       "uv tool 安装 (推荐)",
					Platform:    "all",
					Command:     "uv tool install git+https://github.com/bytedance/trae-agent.git",
					UpgradeCmd:  "uv tool upgrade trae-agent",
					VerifyCmd:   "trae-cli --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "uv", Label: "uv (Python 工具链)", Reason: "独立环境安装 trae-agent"},
						{ToolID: "git", Label: "Git", Reason: "GitHub"},
					},
				},
				{
					ID:         "pip",
					Label:      "pip 安装",
					Platform:   "all",
					Command:    "pip install -U git+https://github.com/bytedance/trae-agent.git",
					UpgradeCmd: "pip install -U git+https://github.com/bytedance/trae-agent.git",
					VerifyCmd:  "trae-cli --version",
					Requires: []ToolRequirement{
						{ToolID: "python", Label: "Python (>= 3.12)", MinVersion: "3.12.0", Reason: "运行 trae-agent"},
						{ToolID: "git", Label: "Git", Reason: "GitHub"},
					},
				},
			},
		},
	},
	"qoder": {
		DocsURL: "https://docs.qoder.com",
		Install: &InstallSpec{
			Summary: "从 Qoder 官网下载桌面 IDE 安装包",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Qoder IDE (推荐)",
					Platform:    "all",
					DownloadURL: "https://qoder.com",
					Recommended: true,
				},
			},
		},
	},
	"qoder_cli": {
		DocsURL: "https://docs.qoder.com",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 @qoder-ai/qodercli",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @qoder-ai/qodercli",
					UpgradeCmd:  "npm install -g @qoder-ai/qodercli@latest",
					VerifyCmd:   "qodercli --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "运行 Qoder CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @qoder-ai/qodercli"},
					},
				},
			},
		},
	},
	"jetbrains": {
		DocsURL: "https://www.jetbrains.com/help/ai-assistant/installation-guide-ai-assistant.html",
		Install: &InstallSpec{
			Summary: "通过 JetBrains Toolbox 安装 IDE 并在插件市场启用 JetBrains AI Assistant",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "下载 JetBrains Toolbox",
					Platform:    "all",
					DownloadURL: "https://www.jetbrains.com/toolbox-app/",
					Recommended: true,
				},
			},
		},
	},
	"warp": {
		DocsURL: "https://docs.warp.dev",
		Install: &InstallSpec{
			Summary: "从 Warp 官网下载或通过 WinGet 安装现代 AI 终端桌面端",
			Methods: []InstallMethod{
				{
					ID:          "winget",
					Label:       "WinGet 安装 (Windows)",
					Platform:    "windows",
					Command:     "winget install Warp.Warp",
					UpgradeCmd:  "winget upgrade Warp.Warp",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "winget", Label: "WinGet (Windows 包管理器)", Platforms: "windows", Reason: "安装 Warp.Warp"},
					},
				},
				{
					ID:          "download",
					Label:       "官网下载 Warp",
					Platform:    "all",
					DownloadURL: "https://www.warp.dev",
					Recommended: true,
				},
			},
		},
	},
	"warp_cli": {
		DocsURL: "https://github.com/warpdotdev/warp",
		Install: &InstallSpec{
			Summary: "从 Warp 官方仓库或 Releases 获取 warp-tui 命令行智能体",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "warp-tui --version",
					DownloadURL: "https://github.com/warpdotdev/warp/releases",
					Recommended: true,
				},
			},
		},
	},
	"dyad": {
		DocsURL: "https://www.dyad.sh/docs",
		Install: &InstallSpec{
			Summary: "从 Dyad 官网或 GitHub Releases 下载桌面安装包",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Dyad (推荐)",
					Platform:    "all",
					DownloadURL: "https://www.dyad.sh",
					Recommended: true,
				},
			},
		},
	},
	"cline_cli": {
		DocsURL: "https://docs.cline.bot",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 Cline CLI",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g cline",
					UpgradeCmd:  "npm install -g cline@latest",
					VerifyCmd:   "cline --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "运行 Cline CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 cline"},
					},
				},
			},
		},
	},
	"kilo_cli": {
		DocsURL: "https://kilocode.ai/docs",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 @kilocode/cli",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @kilocode/cli",
					UpgradeCmd:  "npm install -g @kilocode/cli@latest",
					VerifyCmd:   "kilo --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 Kilo CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @kilocode/cli"},
					},
				},
			},
		},
	},
	"amp": {
		DocsURL: "https://ampcode.com/manual",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 Sourcegraph Amp CLI (@ampcode/cli)",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @ampcode/cli",
					UpgradeCmd:  "npm install -g @ampcode/cli@latest",
					VerifyCmd:   "amp --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 Amp CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @ampcode/cli"},
					},
				},
			},
		},
	},
	"amp_ext": {
		DocsURL: "https://ampcode.com/manual",
		Install: &InstallSpec{
			Summary: "在 VS Code 扩展市场安装 Sourcegraph Amp (sourcegraph.amp)",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=sourcegraph.amp",
					Recommended: true,
				},
			},
		},
	},
	"auggie": {
		DocsURL: "https://docs.augmentcode.com/cli/overview",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 @augmentcode/auggie",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @augmentcode/auggie",
					UpgradeCmd:  "npm install -g @augmentcode/auggie@latest",
					VerifyCmd:   "auggie --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 Auggie CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @augmentcode/auggie"},
					},
				},
			},
		},
	},
	"augment": {
		DocsURL: "https://docs.augmentcode.com",
		Install: &InstallSpec{
			Summary: "在 VS Code 扩展市场安装 Augment Code (augment.vscode-augment)",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=augment.vscode-augment",
					Recommended: true,
				},
			},
		},
	},
	"mimo_code": {
		DocsURL: "https://github.com/XiaomiMiMo/MiMo-Code",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装小米官方 @mimo-ai/cli",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @mimo-ai/cli",
					UpgradeCmd:  "npm install -g @mimo-ai/cli@latest",
					VerifyCmd:   "mimo --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 MiMo Code CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @mimo-ai/cli"},
					},
				},
			},
		},
	},
	"mimo_desktop": {
		DocsURL: "https://github.com/XiaomiMiMo/MiMo-Code",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 MiMo Desktop 官方桌面客户端",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					DownloadURL: "https://github.com/XiaomiMiMo/MiMo-Code/releases",
					Recommended: true,
				},
			},
		},
	},
	"mistral_vibe": {
		DocsURL: "https://github.com/mistralai/mistral-vibe",
		Install: &InstallSpec{
			Summary: "推荐通过 uv tool 或 pip 安装 Mistral 官方 mistral-vibe",
			Methods: []InstallMethod{
				{
					ID:          "uv",
					Label:       "uv tool 安装 (推荐)",
					Platform:    "all",
					Command:     "uv tool install mistral-vibe",
					UpgradeCmd:  "uv tool upgrade mistral-vibe",
					VerifyCmd:   "vibe --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "uv", Label: "uv (Python 工具链)", Reason: "独立隔离安装 mistral-vibe"},
					},
				},
				{
					ID:         "pip",
					Label:      "pip 安装",
					Platform:   "all",
					Command:    "pip install -U mistral-vibe",
					UpgradeCmd: "pip install -U mistral-vibe",
					VerifyCmd:  "vibe --version",
					Requires: []ToolRequirement{
						{ToolID: "python", Label: "Python (>= 3.12)", MinVersion: "3.12.0", Reason: "运行 mistral-vibe"},
					},
				},
			},
		},
	},
	"junie": {
		DocsURL: "https://www.jetbrains.com/junie/",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 @jetbrains/junie-cli",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @jetbrains/junie-cli",
					UpgradeCmd:  "npm install -g @jetbrains/junie-cli@latest",
					VerifyCmd:   "junie --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 Junie CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @jetbrains/junie-cli"},
					},
				},
			},
		},
	},
	"comate": {
		DocsURL: "https://comate.baidu.com/docs",
		Install: &InstallSpec{
			Summary: "在 VS Code 扩展市场安装百度文心快码 (Baidu.comate)",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=Baidu.comate",
					Recommended: true,
				},
			},
		},
	},
	"codebuff": {
		DocsURL: "https://www.codebuff.com/docs",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 freebuff (Codebuff CLI)",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g freebuff",
					UpgradeCmd:  "npm install -g freebuff@latest",
					VerifyCmd:   "freebuff --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 Codebuff CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 freebuff"},
					},
				},
			},
		},
	},
	"letta_code": {
		DocsURL: "https://docs.letta.com",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 @letta-ai/letta-code",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @letta-ai/letta-code",
					UpgradeCmd:  "npm install -g @letta-ai/letta-code@latest",
					VerifyCmd:   "letta --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 Letta Code CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @letta-ai/letta-code"},
					},
				},
			},
		},
	},
	"void": {
		DocsURL: "https://voideditor.com",
		Install: &InstallSpec{
			Summary: "从 Void 官网或 GitHub Releases 下载桌面编辑器安装包",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Void Editor (推荐)",
					Platform:    "all",
					DownloadURL: "https://voideditor.com/download-beta",
					Recommended: true,
				},
			},
		},
	},
	"gptme": {
		DocsURL: "https://gptme.org/docs/",
		Install: &InstallSpec{
			Summary: "通过 uv tool / pipx / pip 安装开源终端 AI 助理 gptme",
			Methods: []InstallMethod{
				{
					ID:          "uv",
					Label:       "uv tool 安装 (推荐)",
					Platform:    "all",
					Command:     "uv tool install gptme",
					UpgradeCmd:  "uv tool upgrade gptme",
					VerifyCmd:   "gptme --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "uv", Label: "uv (Python 工具链)", Reason: "独立隔离安装 gptme"},
					},
				},
				{
					ID:         "pipx",
					Label:      "pipx 安装",
					Platform:   "all",
					Command:    "pipx install gptme",
					UpgradeCmd: "pipx upgrade gptme",
					VerifyCmd:  "gptme --version",
					Requires: []ToolRequirement{
						{ToolID: "pipx", Label: "pipx", Reason: "独立隔离安装 gptme"},
					},
				},
			},
		},
	},
	"nanocoder": {
		DocsURL: "https://github.com/Nano-Collective/nanocoder",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 @nanocollective/nanocoder",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @nanocollective/nanocoder",
					UpgradeCmd:  "npm install -g @nanocollective/nanocoder@latest",
					VerifyCmd:   "nanocoder --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 Nanocoder CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @nanocollective/nanocoder"},
					},
				},
			},
		},
	},
	"jcode": {
		DocsURL: "https://github.com/1jehuang/jcode",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 jcode 预编译二进制",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "jcode --version",
					DownloadURL: "https://github.com/1jehuang/jcode/releases",
					Recommended: true,
				},
			},
		},
	},
	"claurst": {
		DocsURL: "https://github.com/Kuberwastaken/claurst",
		Install: &InstallSpec{
			Summary: "通过 npm 全局安装 claurst 或从 GitHub Releases 下载",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g claurst",
					UpgradeCmd:  "npm install -g claurst@latest",
					VerifyCmd:   "claurst --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "通过 npm 安装 claurst"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 claurst"},
					},
				},
			},
		},
	},
	"claw_code": {
		DocsURL: "https://github.com/ultraworkers/claw-code",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 Claw Code 预编译二进制",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "claw --version",
					DownloadURL: "https://github.com/ultraworkers/claw-code/releases",
					Recommended: true,
				},
			},
		},
	},
	"every_code": {
		DocsURL: "https://github.com/just-every/code",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 @just-every/code",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @just-every/code",
					UpgradeCmd:  "npm install -g @just-every/code@latest",
					VerifyCmd:   "coder --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 Every Code CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @just-every/code"},
					},
				},
			},
		},
	},
	"plandex": {
		DocsURL: "https://docs.plandex.ai",
		Install: &InstallSpec{
			Summary: "通过官方 Shell 脚本或 GitHub Releases 安装 Plandex CLI",
			Methods: []InstallMethod{
				{
					ID:          "sh",
					Label:       "Shell 官方脚本 (WSL / Linux)",
					Platform:    "unix",
					Command:     "curl -sL https://plandex.ai/install.sh | bash",
					VerifyCmd:   "plandex version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "curl", Label: "curl", Reason: "下载 Plandex 官方安装脚本"},
					},
				},
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					DownloadURL: "https://github.com/plandex-ai/plandex/releases",
					Recommended: true,
				},
			},
		},
	},
	"codewhale": {
		DocsURL: "https://github.com/codewhale-hq/CodeWhale",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 CodeWhale CLI 预编译二进制",
			Methods: []InstallMethod{
				{ID: "npm", Label: "npm (codewhale)", Platform: "all", Command: "npm install -g codewhale", UpgradeCmd: "npm install -g codewhale@latest", VerifyCmd: "codewhale --version", Requires: []ToolRequirement{{ToolID: "node", Label: "Node.js", Reason: "npm"}}},
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "codewhale --version",
					DownloadURL: "https://github.com/codewhale-hq/CodeWhale/releases",
					Recommended: true,
				},
			},
		},
	},
	"ante": {
		DocsURL: "https://github.com/AntigmaLabs/ante",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 Ante CLI 预编译二进制",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "ante --version",
					DownloadURL: "https://github.com/AntigmaLabs/ante/releases",
					Recommended: true,
				},
			},
		},
	},
	"fx": {
		DocsURL: "https://github.com/vercel-labs/fx",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 Vercel fx CLI",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "fx --version",
					DownloadURL: "https://github.com/vercel-labs/fx/releases",
					Recommended: true,
				},
			},
		},
	},
	"openharness": {
		DocsURL: "https://github.com/HKUDS/OpenHarness",
		Install: &InstallSpec{
			Summary: "通过 uv tool 或 pip 安装 openharness-ai",
			Methods: []InstallMethod{
				{
					ID:          "uv",
					Label:       "uv tool 安装 (推荐)",
					Platform:    "all",
					Command:     "uv tool install openharness-ai",
					UpgradeCmd:  "uv tool upgrade openharness-ai",
					VerifyCmd:   "oh --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "uv", Label: "uv (Python 工具链)", Reason: "独立隔离安装 openharness-ai"},
					},
				},
				{
					ID:         "pip",
					Label:      "pip 安装",
					Platform:   "all",
					Command:    "pip install -U openharness-ai",
					UpgradeCmd: "pip install -U openharness-ai",
					VerifyCmd:  "oh --version",
					Requires: []ToolRequirement{
						{ToolID: "python", Label: "Python (>= 3.10)", MinVersion: "3.10.0", Reason: "运行 openharness-ai"},
					},
				},
			},
		},
	},
	"tabby": {
		DocsURL: "https://tabby.tabbyml.com/docs/welcome/",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 Tabby 服务端，或通过 npm 安装 tabby-agent",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 安装 tabby-agent",
					Platform:    "all",
					Command:     "npm install -g tabby-agent",
					UpgradeCmd:  "npm install -g tabby-agent@latest",
					VerifyCmd:   "tabby-agent --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 18)", MinVersion: "18.0.0", Reason: "运行 tabby-agent"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "安装 tabby-agent"},
					},
				},
				{
					ID:          "download",
					Label:       "GitHub Releases 下载 Tabby",
					Platform:    "all",
					DownloadURL: "https://github.com/TabbyML/tabby/releases",
				},
			},
		},
	},
	"twinny": {
		DocsURL: "https://twinnydotdev.github.io/twinny-docs/",
		Install: &InstallSpec{
			Summary: "在 VS Code 扩展市场安装 Twinny (rjmacarthy.twinny)",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "VS Code 扩展市场安装",
					Platform:    "all",
					DownloadURL: "https://marketplace.visualstudio.com/items?itemName=rjmacarthy.twinny",
					Recommended: true,
				},
			},
		},
	},
	"zeroclaw": {
		DocsURL: "https://github.com/zeroclaw-labs/zeroclaw",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 ZeroClaw CLI 原生二进制",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "zeroclaw --version",
					DownloadURL: "https://github.com/zeroclaw-labs/zeroclaw/releases",
					Recommended: true,
				},
			},
		},
	},
	"zeroclaw_desktop": {
		DocsURL: "https://github.com/zeroclaw-labs/zeroclaw",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 ZeroClaw Desktop 桌面客户端",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					DownloadURL: "https://github.com/zeroclaw-labs/zeroclaw/releases",
					Recommended: true,
				},
			},
		},
	},
	"picoclaw": {
		DocsURL: "https://github.com/sipeed/picoclaw",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 PicoClaw 预编译二进制",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "picoclaw --version",
					DownloadURL: "https://github.com/sipeed/picoclaw/releases",
					Recommended: true,
				},
			},
		},
	},
	"nanobot": {
		DocsURL: "https://github.com/HKUDS/nanobot",
		Install: &InstallSpec{
			Summary: "通过 uv tool 或 pip 安装 nanobot-ai",
			Methods: []InstallMethod{
				{
					ID:          "uv",
					Label:       "uv tool 安装 (推荐)",
					Platform:    "all",
					Command:     "uv tool install nanobot-ai",
					UpgradeCmd:  "uv tool upgrade nanobot-ai",
					VerifyCmd:   "nanobot --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "uv", Label: "uv (Python 工具链)", Reason: "独立隔离安装 nanobot-ai"},
					},
				},
				{
					ID:         "pip",
					Label:      "pip 安装",
					Platform:   "all",
					Command:    "pip install -U nanobot-ai",
					UpgradeCmd: "pip install -U nanobot-ai",
					VerifyCmd:  "nanobot --version",
					Requires: []ToolRequirement{
						{ToolID: "python", Label: "Python (>= 3.10)", MinVersion: "3.10.0", Reason: "运行 nanobot-ai"},
					},
				},
			},
		},
	},
	"nanoclaw": {
		DocsURL: "https://github.com/nanocoai/nanoclaw",
		Install: &InstallSpec{
			Summary: "从 GitHub Releases 下载 NanoClaw (ncl) 预编译二进制",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载",
					Platform:    "all",
					VerifyCmd:   "ncl --version",
					DownloadURL: "https://github.com/nanocoai/nanoclaw/releases",
					Recommended: true,
				},
			},
		},
	},
	"chatbox": {
		DocsURL: "https://chatboxai.app",
		Install: &InstallSpec{
			Summary: "从 Chatbox 官网或 GitHub Releases 下载跨平台桌面客户端",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 Chatbox (推荐)",
					Platform:    "all",
					DownloadURL: "https://chatboxai.app",
					Recommended: true,
				},
			},
		},
	},
	"cherry_studio": {
		DocsURL: "https://docs.cherry-ai.com",
		Install: &InstallSpec{
			Summary: "从 Cherry Studio 官网或 GitHub Releases 下载桌面安装包",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "GitHub Releases 下载 (推荐)",
					Platform:    "all",
					DownloadURL: "https://github.com/CherryHQ/cherry-studio/releases",
					Recommended: true,
				},
			},
		},
	},
	"lobehub": {
		DocsURL: "https://lobehub.com/docs",
		Install: &InstallSpec{
			Summary: "从 LobeHub 官网或 GitHub Releases 下载桌面客户端",
			Methods: []InstallMethod{
				{
					ID:          "download",
					Label:       "官网下载 LobeHub Desktop (推荐)",
					Platform:    "all",
					DownloadURL: "https://lobehub.com",
					Recommended: true,
				},
			},
		},
	},
	"lobehub_cli": {
		DocsURL: "https://lobehub.com/docs",
		Install: &InstallSpec{
			Summary: "通过 Node.js + npm 全局安装 @lobehub/cli",
			Methods: []InstallMethod{
				{
					ID:          "npm",
					Label:       "npm 全局安装 (推荐)",
					Platform:    "all",
					Command:     "npm install -g @lobehub/cli",
					UpgradeCmd:  "npm install -g @lobehub/cli@latest",
					VerifyCmd:   "lh --version",
					Recommended: true,
					Requires: []ToolRequirement{
						{ToolID: "node", Label: "Node.js (>= 20)", MinVersion: "20.0.0", Reason: "运行 LobeHub CLI"},
						{ToolID: "npm", Label: "npm 包管理器", Reason: "全局安装 @lobehub/cli"},
					},
				},
			},
		},
	},
}
