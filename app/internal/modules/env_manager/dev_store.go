package envmgr

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// DevStoreCategory 描述全能开发者工具商店的 8 大分类
type DevStoreCategory struct {
	ID       string `json:"id"`
	LabelKey string `json:"labelKey"`
}

// DevStoreBundle 描述面向典型研发场景的一键套装预设
type DevStoreBundle struct {
	ID       string   `json:"id"`
	LabelKey string   `json:"labelKey"`
	DescKey  string   `json:"descKey"`
	ItemIDs  []string `json:"itemIds"`
}

// DevStoreItem 描述工具商店中的一款精选开发工具或软件及其全生命周期命令（装/切/更/卸/清）
type DevStoreItem struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Category          string   `json:"category"` // runtime | pkg_build | editor_ide | git_shell | db_api | cloud_devops | mobile_sys | ai_collab
	Desc              string   `json:"desc"`     // 英文兜底说明，优先按 t_env_store_desc_<id> 本地化
	Homepage          string   `json:"homepage"`
	WingetID          string   `json:"wingetId,omitempty"`
	ToolID            string   `json:"toolId,omitempty"`    // 对应 EnvReport.Tools.ID
	AgentID           string   `json:"agentId,omitempty"`   // 对应 EnvReport.AgentCLIs.AgentID
	RuntimeID         string   `json:"runtimeId,omitempty"` // 对应 RuntimeGroup.ID（有值即支持一键跳转「切换版本」）
	CacheID           string   `json:"cacheId,omitempty"`   // 对应 EcoCacheEntry.ID（有值可直接联动「生态缓存清理」）
	Commands          []string `json:"commands,omitempty"`
	RegHints          []string `json:"regHints,omitempty"`          // Windows 卸载注册表 DisplayName 关键词（"=名称" 表示精确/带版本号匹配）
	RegPublisherHints []string `json:"regPublisherHints,omitempty"` // 可选：Windows 卸载注册表 Publisher 校验关键词
	PathHints         []string `json:"pathHints,omitempty"`         // Windows 常见安装路径模板（支持 %LOCALAPPDATA% / %ProgramFiles%）
	InstallCmdWin     string   `json:"installCmdWin,omitempty"`
	UpgradeCmdWin     string   `json:"upgradeCmdWin,omitempty"`
	UninstallCmdWin   string   `json:"uninstallCmdWin,omitempty"`
	CleanCmdWin       string   `json:"cleanCmdWin,omitempty"`
	InstallCmdUnix    string   `json:"installCmdUnix,omitempty"`
	UpgradeCmdUnix    string   `json:"upgradeCmdUnix,omitempty"`
	UninstallCmdUnix  string   `json:"uninstallCmdUnix,omitempty"`
	CleanCmdUnix      string   `json:"cleanCmdUnix,omitempty"`
	AptPkg            string   `json:"aptPkg,omitempty"` // WSL apt 可更新比对包名
	Recommended       bool     `json:"recommended,omitempty"`
}

// LocalizedDesc 返回当前语言下的工具简介
func (it DevStoreItem) LocalizedDesc() string {
	return i18n.Lookup("t_env_store_desc_"+it.ID, it.Desc)
}

// DevStoreUpgradeInfo 表示通过 winget upgrade 或 apt list --upgradable 探测到的新版本信息
type DevStoreUpgradeInfo struct {
	ItemID       string `json:"itemId"`
	CurrentVer   string `json:"currentVer"`
	AvailableVer string `json:"availableVer"`
}

// DevStoreStatus 表示工具商店单条软件在当前目标环境（Windows 或 WSL）下的实时探测与操作能力
type DevStoreStatus struct {
	Item         DevStoreItem `json:"item"`
	Installed    bool         `json:"installed"`
	Version      string       `json:"version,omitempty"`
	InstallPath  string       `json:"installPath,omitempty"`
	Source       string       `json:"source,omitempty"` // runtime | tool | cli | path | registry | wsl
	HasUpdate    bool         `json:"hasUpdate,omitempty"`
	AvailableVer string       `json:"availableVer,omitempty"`
	InstallCmd   string       `json:"installCmd,omitempty"`
	UpgradeCmd   string       `json:"upgradeCmd,omitempty"`
	UninstallCmd string       `json:"uninstallCmd,omitempty"`
	CleanCmd     string       `json:"cleanCmd,omitempty"`
	CanSwitch    bool         `json:"canSwitch,omitempty"`
	CanUpgrade   bool         `json:"canUpgrade,omitempty"`
	CanUninstall bool         `json:"canUninstall,omitempty"`
	CanClean     bool         `json:"canClean,omitempty"`
}

// DevStoreReport 汇总指定目标环境下的开发者工具商店状态
type DevStoreReport struct {
	Env           envscan.Environment `json:"env"`
	Items         []DevStoreStatus    `json:"items"`
	InstalledCnt  int                 `json:"installedCnt"`
	UpdatableCnt  int                 `json:"updatableCnt"`
	CheckedUpdate bool                `json:"checkedUpdate"`
	UpdateCmd     string              `json:"updateCmd,omitempty"`
	ElapsedMs     int64               `json:"elapsedMs"`
	ScannedAt     time.Time           `json:"scannedAt"`
}

func (r *DevStoreReport) ApplyUpgradeResults(updates map[string]DevStoreUpgradeInfo, command string) {
	r.UpdatableCnt = 0
	for i := range r.Items {
		st := &r.Items[i]
		info, ok := updates[st.Item.ID]
		st.HasUpdate = ok
		st.AvailableVer = ""
		if ok {
			st.AvailableVer = info.AvailableVer
			r.UpdatableCnt++
		}
	}
	r.CheckedUpdate = true
	r.UpdateCmd = command
}

type regAppMatch struct {
	Name              string
	Publisher         string
	Version           string
	InstallPath       string
	InstallPathIsFile bool
}

// DevStoreCategories 返回 8 大全能开发者工具商店分类
func DevStoreCategories() []DevStoreCategory {
	return []DevStoreCategory{
		{ID: "runtime", LabelKey: "t_env_store_cat_runtime"},
		{ID: "pkg_build", LabelKey: "t_env_store_cat_pkg_build"},
		{ID: "editor_ide", LabelKey: "t_env_store_cat_editor_ide"},
		{ID: "git_shell", LabelKey: "t_env_store_cat_git_shell"},
		{ID: "db_api", LabelKey: "t_env_store_cat_db_api"},
		{ID: "cloud_devops", LabelKey: "t_env_store_cat_cloud_devops"},
		{ID: "mobile_sys", LabelKey: "t_env_store_cat_mobile_sys"},
		{ID: "ai_collab", LabelKey: "t_env_store_cat_ai_collab"},
	}
}

// DevStoreBundles 返回 5 套主流研发场景一键装机套装
func DevStoreBundles() []DevStoreBundle {
	return []DevStoreBundle{
		{
			ID:       "web_fullstack",
			LabelKey: "t_env_store_bundle_web",
			DescKey:  "t_env_store_bundle_web_desc",
			ItemIDs:  []string{"nvm_windows", "node", "pnpm", "git", "vscode", "docker", "bruno"},
		},
		{
			ID:       "go_cloud",
			LabelKey: "t_env_store_bundle_go_cloud",
			DescKey:  "t_env_store_bundle_go_cloud_desc",
			ItemIDs:  []string{"go", "git", "gh", "docker", "kubectl", "helm", "k9s", "ripgrep"},
		},
		{
			ID:       "python_ai",
			LabelKey: "t_env_store_bundle_python_ai",
			DescKey:  "t_env_store_bundle_python_ai_desc",
			ItemIDs:  []string{"python", "uv", "git", "vscode", "ollama", "claude_code", "codex_cli", "gemini_cli"},
		},
		{
			ID:       "java_mobile",
			LabelKey: "t_env_store_bundle_java_mobile",
			DescKey:  "t_env_store_bundle_java_mobile_desc",
			ItemIDs:  []string{"java", "gradle", "maven", "android_studio", "flutter", "scrcpy", "dbeaver"},
		},
		{
			ID:       "dev_essentials",
			LabelKey: "t_env_store_bundle_essentials",
			DescKey:  "t_env_store_bundle_essentials_desc",
			ItemIDs:  []string{"git", "pwsh", "wt", "vscode", "powertoys", "everything", "ripgrep", "fd", "fzf", "jq"},
		},
	}
}

func wingetInstallCmd(id string) string {
	return "winget install --id " + id + " --exact --accept-source-agreements --accept-package-agreements"
}

func wingetUpgradeCmd(id string) string {
	return "winget upgrade --id " + id + " --exact --accept-source-agreements --accept-package-agreements"
}

func wingetUninstallCmd(id string) string {
	return "winget uninstall --id " + id + " --exact"
}

// DevStoreCatalog 返回覆盖全能开发者 8 大分类的 67 款精选软件与工具链目录
func DevStoreCatalog() []DevStoreItem {
	items := []DevStoreItem{
		// 1. 语言与版本管理 (12)
		{
			ID: "nvm_windows", Name: "nvm-windows", Category: "runtime", Recommended: true,
			Desc:     "Native Node.js multi-version manager on Windows (nvm ls / use / install).",
			Homepage: "https://github.com/coreybutler/nvm-windows", WingetID: "CoreyButler.NVMforWindows",
			ToolID: "nvm", RuntimeID: "node", Commands: []string{"nvm"}, RegHints: []string{"NVM for Windows"},
			InstallCmdUnix: `curl -o- https://raw.githubusercontent.com/nvm-sh/nvm/v0.40.1/install.sh | bash`,
		},
		{
			ID: "node", Name: "Node.js", Category: "runtime", Recommended: true,
			Desc:     "JavaScript/TypeScript runtime powering frontend, tooling, and AI CLIs.",
			Homepage: "https://nodejs.org/", WingetID: "OpenJS.NodeJS.LTS",
			ToolID: "node", RuntimeID: "node", CacheID: "npm", Commands: []string{"node"}, RegHints: []string{"Node.js"},
			CleanCmdWin: "npm cache clean --force", CleanCmdUnix: "npm cache clean --force",
			InstallCmdUnix: "curl -fsSL https://fnm.vercel.app/install | bash && fnm install --lts",
		},
		{
			ID: "fnm", Name: "fnm (Fast Node Manager)", Category: "runtime",
			Desc:     "Ultra-fast Rust-based Node.js version manager with auto .nvmrc switching.",
			Homepage: "https://github.com/Schniz/fnm", WingetID: "Schniz.fnm",
			RuntimeID: "node", Commands: []string{"fnm"},
			InstallCmdUnix: "curl -fsSL https://fnm.vercel.app/install | bash",
		},
		{
			ID: "python", Name: "Python", Category: "runtime", Recommended: true,
			Desc:     "Core runtime for AI engineering, scripting, data science, and automation.",
			Homepage: "https://www.python.org/", WingetID: "Python.Python.3.12",
			ToolID: "python", RuntimeID: "python", CacheID: "pip", Commands: []string{"python", "python3"}, RegHints: []string{"Python 3."},
			CleanCmdWin: "pip cache purge", CleanCmdUnix: "python3 -m pip cache purge",
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y python3 python3-pip python3-venv", AptPkg: "python3",
		},
		{
			ID: "uv", Name: "uv (Python Manager)", Category: "runtime", Recommended: true,
			Desc:     "Blazing-fast Rust Python version, virtualenv, and package manager from Astral.",
			Homepage: "https://docs.astral.sh/uv/", WingetID: "astral-sh.uv",
			ToolID: "uv", RuntimeID: "python", CacheID: "uv", Commands: []string{"uv"},
			UpgradeCmdWin: "uv self update", CleanCmdWin: "uv cache clean",
			InstallCmdUnix: "curl -LsSf https://astral.sh/uv/install.sh | sh", UpgradeCmdUnix: "uv self update", CleanCmdUnix: "uv cache clean",
		},
		{
			ID: "go", Name: "Go (Golang)", Category: "runtime", Recommended: true,
			Desc:     "Compiled systems and cloud-native language with fast builds and static binaries.",
			Homepage: "https://go.dev/", WingetID: "GoLang.Go",
			ToolID: "go", RuntimeID: "go", CacheID: "go_build", Commands: []string{"go"}, RegHints: []string{"Go Programming Language"},
			CleanCmdWin: "go clean -cache", CleanCmdUnix: "go clean -cache",
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y golang-go", AptPkg: "golang-go",
		},
		{
			ID: "rustup", Name: "Rust (rustup + Cargo)", Category: "runtime", Recommended: true,
			Desc:     "Official Rust toolchain manager for stable/nightly targets and Cargo crates.",
			Homepage: "https://rustup.rs/", WingetID: "Rustlang.Rustup",
			ToolID: "rustup", RuntimeID: "rust", CacheID: "cargo", Commands: []string{"rustup", "rustc"},
			UpgradeCmdWin: "rustup update", UninstallCmdWin: "rustup self uninstall",
			InstallCmdUnix: "curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh", UpgradeCmdUnix: "rustup update", UninstallCmdUnix: "rustup self uninstall",
		},
		{
			ID: "java", Name: "Java (Eclipse Temurin JDK)", Category: "runtime", Recommended: true,
			Desc:     "Production-grade OpenJDK LTS distribution for backend services and Android.",
			Homepage: "https://adoptium.net/", WingetID: "EclipseAdoptium.Temurin.21.JDK",
			ToolID: "java", RuntimeID: "java", Commands: []string{"java"}, RegHints: []string{"Eclipse Temurin", "Java(TM) SE Development Kit"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y openjdk-21-jdk", AptPkg: "openjdk-21-jdk",
		},
		{
			ID: "php", Name: "PHP", Category: "runtime",
			Desc:     "Web backend scripting runtime paired with Composer and Laravel/WordPress stacks.",
			Homepage: "https://www.php.net/", WingetID: "PHP.PHP.8.3",
			ToolID: "php", RuntimeID: "php", Commands: []string{"php"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y php-cli", AptPkg: "php-cli",
		},
		{
			ID: "dotnet", Name: ".NET SDK", Category: "runtime",
			Desc:     "Cross-platform SDK for C#, ASP.NET Core, MAUI, and desktop/cloud workloads.",
			Homepage: "https://dotnet.microsoft.com/", WingetID: "Microsoft.DotNet.SDK.9",
			ToolID: "dotnet", RuntimeID: "dotnet", CacheID: "nuget", Commands: []string{"dotnet"}, RegHints: []string{"Microsoft .NET SDK"},
			CleanCmdWin: "dotnet nuget locals http-cache --clear", CleanCmdUnix: "dotnet nuget locals http-cache --clear",
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y dotnet-sdk-8.0", AptPkg: "dotnet-sdk-8.0",
		},
		{
			ID: "bun", Name: "Bun", Category: "runtime", Recommended: true,
			Desc:     "All-in-one ultra-fast JavaScript runtime, bundler, test runner, and package manager.",
			Homepage: "https://bun.sh/", WingetID: "Oven-sh.Bun",
			ToolID: "bun", RuntimeID: "bun", CacheID: "bun", Commands: []string{"bun"},
			UpgradeCmdWin: "bun upgrade", CleanCmdWin: "bun pm cache rm",
			InstallCmdUnix: "curl -fsSL https://bun.sh/install | bash", UpgradeCmdUnix: "bun upgrade", CleanCmdUnix: "bun pm cache rm",
		},
		{
			ID: "deno", Name: "Deno", Category: "runtime",
			Desc:     "Secure TypeScript/JavaScript runtime with built-in linter, formatter, and standard library.",
			Homepage: "https://deno.com/", WingetID: "DenoLand.Deno",
			ToolID: "deno", Commands: []string{"deno"},
			UpgradeCmdWin:  "deno upgrade",
			InstallCmdUnix: "curl -fsSL https://deno.land/install.sh | sh", UpgradeCmdUnix: "deno upgrade",
		},

		// 2. 包管理与构建 (8)
		{
			ID: "pnpm", Name: "pnpm", Category: "pkg_build", Recommended: true,
			Desc:     "Disk-efficient content-addressable Node package manager for monorepos.",
			Homepage: "https://pnpm.io/", WingetID: "pnpm.pnpm",
			ToolID: "pnpm", CacheID: "pnpm", Commands: []string{"pnpm"},
			InstallCmdWin: "npm install -g pnpm", UpgradeCmdWin: "npm install -g pnpm@latest", UninstallCmdWin: "npm uninstall -g pnpm", CleanCmdWin: "pnpm store prune",
			InstallCmdUnix: "npm install -g pnpm", UpgradeCmdUnix: "npm install -g pnpm@latest", UninstallCmdUnix: "npm uninstall -g pnpm", CleanCmdUnix: "pnpm store prune",
		},
		{
			ID: "yarn", Name: "Yarn", Category: "pkg_build",
			Desc:     "Fast, reliable JavaScript dependency manager for classic and Berry workspaces.",
			Homepage: "https://yarnpkg.com/",
			ToolID:   "yarn", CacheID: "yarn", Commands: []string{"yarn"},
			InstallCmdWin: "npm install -g yarn", UpgradeCmdWin: "npm install -g yarn@latest", UninstallCmdWin: "npm uninstall -g yarn", CleanCmdWin: "yarn cache clean",
			InstallCmdUnix: "npm install -g yarn", UpgradeCmdUnix: "npm install -g yarn@latest", UninstallCmdUnix: "npm uninstall -g yarn", CleanCmdUnix: "yarn cache clean",
		},
		{
			ID: "composer", Name: "Composer (PHP)", Category: "pkg_build",
			Desc:     "Standard dependency manager and autoloader for modern PHP projects.",
			Homepage: "https://getcomposer.org/", WingetID: "Composer.Composer",
			ToolID: "composer", CacheID: "composer", Commands: []string{"composer"}, RegHints: []string{"Composer"},
			UpgradeCmdWin: "composer self-update", CleanCmdWin: "composer clear-cache",
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y composer", UpgradeCmdUnix: "composer self-update", CleanCmdUnix: "composer clear-cache", AptPkg: "composer",
		},
		{
			ID: "scoop", Name: "Scoop", Category: "pkg_build",
			Desc:     "Command-line installer for portable Windows dev binaries without UAC prompts.",
			Homepage: "https://scoop.sh/",
			ToolID:   "scoop", Commands: []string{"scoop"},
			InstallCmdWin: `Set-ExecutionPolicy -ExecutionPolicy RemoteSigned -Scope CurrentUser; Invoke-RestMethod -Uri https://get.scoop.sh | Invoke-Expression`,
			UpgradeCmdWin: "scoop update", CleanCmdWin: "scoop cache rm *",
		},
		{
			ID: "cmake", Name: "CMake", Category: "pkg_build", Recommended: true,
			Desc:     "Cross-platform meta-build system for C/C++, CGO, and native SDK compilation.",
			Homepage: "https://cmake.org/", WingetID: "Kitware.CMake",
			ToolID: "cmake", RuntimeID: "cpp", Commands: []string{"cmake"}, RegHints: []string{"CMake"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y cmake", AptPkg: "cmake",
		},
		{
			ID: "ninja", Name: "Ninja Build", Category: "pkg_build",
			Desc:     "High-speed low-level build executor paired with CMake and Meson.",
			Homepage: "https://ninja-build.org/", WingetID: "Ninja-build.Ninja",
			Commands:       []string{"ninja"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y ninja-build", AptPkg: "ninja-build",
		},
		{
			ID: "gradle", Name: "Gradle", Category: "pkg_build",
			Desc:     "JVM & Android incremental build automation tool with build caching.",
			Homepage: "https://gradle.org/", WingetID: "Gradle.Gradle",
			CacheID: "gradle", Commands: []string{"gradle"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y gradle", AptPkg: "gradle",
		},
		{
			ID: "maven", Name: "Apache Maven", Category: "pkg_build",
			Desc:     "Standard POM-based project build and dependency manager for Java ecosystems.",
			Homepage: "https://maven.apache.org/", WingetID: "Apache.Maven",
			Commands:       []string{"mvn"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y maven", AptPkg: "maven",
		},

		// 3. 编辑器与 IDE (7)
		{
			ID: "vscode", Name: "Visual Studio Code", Category: "editor_ide", Recommended: true,
			Desc:     "Industry-standard extensible code editor with native WSL Remote and AI extensions.",
			Homepage: "https://code.visualstudio.com/", WingetID: "Microsoft.VisualStudioCode",
			Commands: []string{"code"}, RegHints: []string{"Microsoft Visual Studio Code"},
			PathHints: []string{`%LOCALAPPDATA%\Programs\Microsoft VS Code\Code.exe`, `%ProgramFiles%\Microsoft VS Code\Code.exe`},
		},
		{
			ID: "cursor", Name: "Cursor", Category: "editor_ide", Recommended: true,
			Desc:     "AI-first code editor built on VS Code with multi-file Agent editing and Tab completion.",
			Homepage: "https://www.cursor.com/", WingetID: "Anysphere.Cursor",
			AgentID: "cursor", Commands: []string{"cursor"}, RegHints: []string{"Cursor"},
			PathHints: []string{`%LOCALAPPDATA%\Programs\cursor\Cursor.exe`},
		},
		{
			ID: "jetbrains_toolbox", Name: "JetBrains Toolbox", Category: "editor_ide",
			Desc:     "Unified manager for IntelliJ IDEA, GoLand, PyCharm, WebStorm, and DataGrip updates.",
			Homepage: "https://www.jetbrains.com/toolbox-app/", WingetID: "JetBrains.Toolbox",
			RegHints:  []string{"JetBrains Toolbox"},
			PathHints: []string{`%LOCALAPPDATA%\JetBrains\Toolbox\bin\jetbrains-toolbox.exe`},
		},
		{
			ID: "neovim", Name: "Neovim", Category: "editor_ide",
			Desc:     "Hyperextensible Lua-powered terminal editor with native LSP and Treesitter.",
			Homepage: "https://neovim.io/", WingetID: "Neovim.Neovim",
			Commands: []string{"nvim"}, RegHints: []string{"Neovim"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y neovim", AptPkg: "neovim",
		},
		{
			ID: "zed", Name: "Zed", Category: "editor_ide",
			Desc:     "GPU-accelerated Rust code editor built for ultra-low latency and multiplayer coding.",
			Homepage: "https://zed.dev/", WingetID: "ZedIndustries.Zed",
			Commands: []string{"zed"}, RegHints: []string{"Zed"},
			InstallCmdUnix: "curl -f https://zed.dev/install.sh | sh",
		},
		{
			ID: "windsurf", Name: "Windsurf", Category: "editor_ide",
			Desc:     "Agentic IDE with Cascade deep codebase context and flow-aware editing.",
			Homepage: "https://windsurf.com/", WingetID: "Codeium.Windsurf",
			Commands: []string{"windsurf"}, RegHints: []string{"Windsurf"},
		},
		{
			ID: "sublime", Name: "Sublime Text 4", Category: "editor_ide",
			Desc:     "Instant-launch lightweight editor ideal for huge log files and quick edits.",
			Homepage: "https://www.sublimetext.com/", WingetID: "SublimeHQ.SublimeText.4",
			Commands: []string{"subl"}, RegHints: []string{"Sublime Text"},
			PathHints: []string{`%ProgramFiles%\Sublime Text\sublime_text.exe`},
		},

		// 4. Git 与终端效率 (10)
		{
			ID: "git", Name: "Git", Category: "git_shell", Recommended: true,
			Desc:     "Essential distributed version control and Git Bash runtime on Windows.",
			Homepage: "https://git-scm.com/", WingetID: "Git.Git",
			ToolID: "git", Commands: []string{"git"}, RegHints: []string{"Git"},
			CleanCmdWin: "git gc --auto", CleanCmdUnix: "git gc --auto",
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y git", AptPkg: "git",
		},
		{
			ID: "gh", Name: "GitHub CLI (gh)", Category: "git_shell", Recommended: true,
			Desc:     "Official CLI for GitHub PRs, Issues, Releases, Actions, and repo workflows.",
			Homepage: "https://cli.github.com/", WingetID: "GitHub.cli",
			ToolID: "gh", Commands: []string{"gh"}, RegHints: []string{"GitHub CLI"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y gh", AptPkg: "gh",
		},
		{
			ID: "pwsh", Name: "PowerShell 7", Category: "git_shell", Recommended: true,
			Desc:     "Modern cross-platform PowerShell with UTF-8 defaults and fast pipeline execution.",
			Homepage: "https://learn.microsoft.com/powershell/", WingetID: "Microsoft.PowerShell",
			ToolID: "pwsh", Commands: []string{"pwsh"}, RegHints: []string{"PowerShell 7"},
		},
		{
			ID: "wt", Name: "Windows Terminal", Category: "git_shell", Recommended: true,
			Desc:     "Modern GPU-accelerated multi-tab terminal integrating PowerShell, Git Bash, and WSL.",
			Homepage: "https://github.com/microsoft/terminal", WingetID: "Microsoft.WindowsTerminal",
			ToolID: "wt", Commands: []string{"wt"},
		},
		{
			ID: "starship", Name: "Starship Prompt", Category: "git_shell",
			Desc:     "Minimal, blazing-fast Rust shell prompt displaying Git branch and active SDK versions.",
			Homepage: "https://starship.rs/", WingetID: "Starship.Starship",
			Commands:       []string{"starship"},
			InstallCmdUnix: "curl -sS https://starship.rs/install.sh | sh",
		},
		{
			ID: "ripgrep", Name: "ripgrep (rg)", Category: "git_shell", Recommended: true,
			Desc:     "Lightning-fast recursive code search engine respecting .gitignore (used by AI agents).",
			Homepage: "https://github.com/BurntSushi/ripgrep", WingetID: "BurntSushi.ripgrep.MSVC",
			Commands:       []string{"rg"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y ripgrep", AptPkg: "ripgrep",
		},
		{
			ID: "fd", Name: "fd (Fast Find)", Category: "git_shell",
			Desc:     "Simple, fast, user-friendly alternative to find with regex and smart ignore.",
			Homepage: "https://github.com/sharkdp/fd", WingetID: "sharkdp.fd",
			Commands:       []string{"fd", "fdfind"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y fd-find", AptPkg: "fd-find",
		},
		{
			ID: "fzf", Name: "fzf (Fuzzy Finder)", Category: "git_shell",
			Desc:     "Interactive terminal fuzzy finder for files, command history, and Git commits.",
			Homepage: "https://github.com/junegunn/fzf", WingetID: "junegunn.fzf",
			Commands:       []string{"fzf"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y fzf", AptPkg: "fzf",
		},
		{
			ID: "jq", Name: "jq (JSON CLI)", Category: "git_shell", Recommended: true,
			Desc:     "Lightweight command-line JSON processor for API inspection and shell scripts.",
			Homepage: "https://jqlang.org/", WingetID: "jqlang.jq",
			Commands:       []string{"jq"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y jq", AptPkg: "jq",
		},
		{
			ID: "lazygit", Name: "lazygit", Category: "git_shell",
			Desc:     "Intuitive terminal UI for staging hunks, interactive rebase, and Git branch workflows.",
			Homepage: "https://github.com/jesseduffield/lazygit", WingetID: "JesseDuffield.lazygit",
			Commands:       []string{"lazygit"},
			InstallCmdUnix: "go install github.com/jesseduffield/lazygit@latest",
		},

		// 5. 数据库与 API 调试 (6)
		{
			ID: "dbeaver", Name: "DBeaver Community", Category: "db_api", Recommended: true,
			Desc:     "Universal open-source SQL client supporting PostgreSQL, MySQL, SQLite, DuckDB, and more.",
			Homepage: "https://dbeaver.io/", WingetID: "dbeaver.dbeaver",
			RegHints: []string{"DBeaver"}, PathHints: []string{`%LOCALAPPDATA%\DBeaver\dbeaver.exe`, `%ProgramFiles%\DBeaver\dbeaver.exe`},
		},
		{
			ID: "bruno", Name: "Bruno API Client", Category: "db_api", Recommended: true,
			Desc:     "Fast, offline, Git-friendly open-source API client storing collections as plain text.",
			Homepage: "https://www.usebruno.com/", WingetID: "Bruno.Bruno",
			RegHints: []string{"Bruno"},
		},
		{
			ID: "postman", Name: "Postman", Category: "db_api",
			Desc:     "Full-featured REST/GraphQL/gRPC API testing, mocking, and team documentation suite.",
			Homepage: "https://www.postman.com/", WingetID: "Postman.Postman",
			RegHints: []string{"Postman"}, PathHints: []string{`%LOCALAPPDATA%\Postman\Postman.exe`},
		},
		{
			ID: "postgresql", Name: "PostgreSQL 17", Category: "db_api",
			Desc:     "Advanced open-source relational database server with psql CLI and pgvector support.",
			Homepage: "https://www.postgresql.org/", WingetID: "PostgreSQL.PostgreSQL.17",
			Commands: []string{"psql"}, RegHints: []string{"PostgreSQL"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y postgresql postgresql-client", AptPkg: "postgresql",
		},
		{
			ID: "sqlite", Name: "SQLite Tools", Category: "db_api",
			Desc:     "Official sqlite3 CLI for inspecting local embedded databases and FTS5 indexes.",
			Homepage: "https://www.sqlite.org/", WingetID: "SQLite.SQLite",
			Commands:       []string{"sqlite3"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y sqlite3", AptPkg: "sqlite3",
		},
		{
			ID: "mkcert", Name: "mkcert (Local HTTPS)", Category: "db_api",
			Desc:     "Zero-config tool for generating locally trusted TLS development certificates.",
			Homepage: "https://github.com/FiloSottile/mkcert", WingetID: "FiloSottile.mkcert",
			Commands:       []string{"mkcert"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y mkcert", AptPkg: "mkcert",
		},

		// 6. 容器与云原生 (8)
		{
			ID: "docker", Name: "Docker Desktop", Category: "cloud_devops", Recommended: true,
			Desc:     "Container engine with WSL2 backend, Docker Compose, and local Kubernetes support.",
			Homepage: "https://www.docker.com/products/docker-desktop/", WingetID: "Docker.DockerDesktop",
			ToolID: "docker", Commands: []string{"docker"}, RegHints: []string{"Docker Desktop"},
			CleanCmdWin: "docker system prune -f", CleanCmdUnix: "docker system prune -f",
			InstallCmdUnix: "curl -fsSL https://get.docker.com | sh",
		},
		{
			ID: "kubectl", Name: "kubectl", Category: "cloud_devops", Recommended: true,
			Desc:     "Official Kubernetes command-line client for cluster inspection and deployments.",
			Homepage: "https://kubernetes.io/docs/tasks/tools/", WingetID: "Kubernetes.kubectl",
			ToolID: "kubectl", Commands: []string{"kubectl"},
			InstallCmdUnix: "sudo snap install kubectl --classic",
		},
		{
			ID: "helm", Name: "Helm", Category: "cloud_devops",
			Desc:     "Kubernetes package manager for templating and releasing charts.",
			Homepage: "https://helm.sh/", WingetID: "Helm.Helm",
			Commands:       []string{"helm"},
			InstallCmdUnix: "curl https://raw.githubusercontent.com/helm/helm/main/scripts/get-helm-3 | bash",
		},
		{
			ID: "k9s", Name: "k9s", Category: "cloud_devops",
			Desc:     "Real-time terminal UI for navigating Kubernetes pods, logs, and contexts effortlessly.",
			Homepage: "https://k9scli.io/", WingetID: "Derailed.k9s",
			Commands:       []string{"k9s"},
			InstallCmdUnix: "go install github.com/derailed/k9s@latest",
		},
		{
			ID: "terraform", Name: "Terraform", Category: "cloud_devops",
			Desc:     "Declarative Infrastructure-as-Code CLI for provisioning multi-cloud resources.",
			Homepage: "https://www.terraform.io/", WingetID: "Hashicorp.Terraform",
			Commands:       []string{"terraform"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y terraform", AptPkg: "terraform",
		},
		{
			ID: "awscli", Name: "AWS CLI v2", Category: "cloud_devops",
			Desc:     "Official unified command-line tool for managing AWS cloud services and S3/IAM.",
			Homepage: "https://aws.amazon.com/cli/", WingetID: "Amazon.AWSCLI",
			Commands: []string{"aws"}, RegHints: []string{"AWS Command Line Interface"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y awscli", AptPkg: "awscli",
		},
		{
			ID: "cloudflared", Name: "Cloudflare Tunnel (cloudflared)", Category: "cloud_devops",
			Desc:     "Zero-trust tunnel daemon exposing local dev servers over HTTPS without port forwarding.",
			Homepage: "https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/", WingetID: "Cloudflare.cloudflared",
			Commands:       []string{"cloudflared"},
			InstallCmdUnix: "curl -fsSL https://pkg.cloudflare.com/cloudflare-main.gpg | sudo tee /usr/share/keyrings/cloudflare-main.gpg >/dev/null && sudo apt-get update && sudo apt-get install -y cloudflared",
		},
		{
			ID: "tailscale", Name: "Tailscale", Category: "cloud_devops",
			Desc:     "Zero-config WireGuard mesh VPN for instant secure SSH and LAN dev access.",
			Homepage: "https://tailscale.com/", WingetID: "Tailscale.Tailscale",
			Commands: []string{"tailscale"}, RegHints: []string{"Tailscale"},
			InstallCmdUnix: "curl -fsSL https://tailscale.com/install.sh | sh",
		},

		// 7. 移动桌面与底层编译 (7)
		{
			ID: "android_studio", Name: "Android Studio", Category: "mobile_sys",
			Desc:     "Official Android IDE with SDK Manager, AVD emulator, and Gradle profiler.",
			Homepage: "https://developer.android.com/studio", WingetID: "Google.AndroidStudio",
			RuntimeID: "android", RegHints: []string{"Android Studio"},
			PathHints: []string{`%ProgramFiles%\Android\Android Studio\bin\studio64.exe`},
		},
		{
			ID: "flutter", Name: "Flutter SDK", Category: "mobile_sys",
			Desc:     "Cross-platform UI toolkit for iOS, Android, Windows, macOS, and Web from one codebase.",
			Homepage: "https://flutter.dev/", WingetID: "Google.Flutter",
			Commands: []string{"flutter"}, CleanCmdWin: "flutter pub cache repair", CleanCmdUnix: "flutter pub cache repair",
		},
		{
			ID: "mingw_gcc", Name: "WinLibs GCC (MinGW-w64 UCRT)", Category: "mobile_sys", Recommended: true,
			Desc:     "Standalone GCC/G++/GDB UCRT toolchain for CGO and native Windows C/C++ builds.",
			Homepage: "https://winlibs.com/", WingetID: "BrechtSanders.WinLibs.POSIX.UCRT",
			ToolID: "gcc", RuntimeID: "cpp", Commands: []string{"gcc"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y build-essential", AptPkg: "build-essential",
		},
		{
			ID: "llvm", Name: "LLVM / Clang", Category: "mobile_sys",
			Desc:     "Modern Clang C/C++ compiler, clangd LSP, lld linker, and static analyzers.",
			Homepage: "https://llvm.org/", WingetID: "LLVM.LLVM",
			ToolID: "clang", RuntimeID: "cpp", Commands: []string{"clang"}, RegHints: []string{"LLVM"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y clang llvm", AptPkg: "clang",
		},
		{
			ID: "msys2", Name: "MSYS2", Category: "mobile_sys",
			Desc:     "Pacman-powered POSIX build environment and native MinGW library ecosystem on Windows.",
			Homepage: "https://www.msys2.org/", WingetID: "MSYS2.MSYS2",
			RegHints: []string{"MSYS2"}, PathHints: []string{`C:\msys64\msys2.exe`},
			CleanCmdWin: `C:\msys64\usr\bin\pacman.exe -Sc --noconfirm`,
		},
		{
			ID: "scrcpy", Name: "scrcpy (Android Screen)", Category: "mobile_sys",
			Desc:     "Ultra-low-latency USB/Wi-Fi Android device mirroring and control for mobile debugging.",
			Homepage: "https://github.com/Genymobile/scrcpy", WingetID: "Genymobile.scrcpy",
			Commands:       []string{"scrcpy"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y scrcpy", AptPkg: "scrcpy",
		},
		{
			ID: "wireshark", Name: "Wireshark", Category: "mobile_sys",
			Desc:     "Deep packet capture and network protocol analyzer for debugging HTTP/TLS/gRPC traffic.",
			Homepage: "https://www.wireshark.org/", WingetID: "WiresharkFoundation.Wireshark",
			Commands: []string{"tshark", "wireshark"}, RegHints: []string{"Wireshark"},
			InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y tshark", AptPkg: "tshark",
		},

		// 8. AI 编码与效率软件 (9)
		{
			ID: "ollama", Name: "Ollama", Category: "ai_collab", Recommended: true,
			Desc:     "Run local open-weight LLMs (Qwen, DeepSeek, Llama) with an OpenAI-compatible API.",
			Homepage: "https://ollama.com/", WingetID: "Ollama.Ollama",
			Commands: []string{"ollama"}, RegHints: []string{"Ollama"},
			InstallCmdUnix: "curl -fsSL https://ollama.com/install.sh | sh",
		},
		{
			ID: "claude_code", Name: "Claude Code CLI", Category: "ai_collab", Recommended: true,
			Desc:     "Anthropic's agentic coding CLI for deep repository editing and terminal automation.",
			Homepage: "https://docs.anthropic.com/en/docs/claude-code",
			AgentID:  "claude", Commands: []string{"claude"},
			InstallCmdWin: "npm install -g @anthropic-ai/claude-code", UpgradeCmdWin: "npm install -g @anthropic-ai/claude-code@latest", UninstallCmdWin: "npm uninstall -g @anthropic-ai/claude-code",
			InstallCmdUnix: "npm install -g @anthropic-ai/claude-code", UpgradeCmdUnix: "npm install -g @anthropic-ai/claude-code@latest", UninstallCmdUnix: "npm uninstall -g @anthropic-ai/claude-code",
		},
		{
			ID: "codex_cli", Name: "OpenAI Codex CLI", Category: "ai_collab", Recommended: true,
			Desc:     "OpenAI's local terminal coding agent supporting sandboxing and MCP tools.",
			Homepage: "https://github.com/openai/codex",
			AgentID:  "codex", Commands: []string{"codex"},
			InstallCmdWin: "npm install -g @openai/codex", UpgradeCmdWin: "npm install -g @openai/codex@latest", UninstallCmdWin: "npm uninstall -g @openai/codex",
			InstallCmdUnix: "npm install -g @openai/codex", UpgradeCmdUnix: "npm install -g @openai/codex@latest", UninstallCmdUnix: "npm uninstall -g @openai/codex",
		},
		{
			ID: "gemini_cli", Name: "Gemini CLI", Category: "ai_collab", Recommended: true,
			Desc:     "Google's open-source terminal AI agent with 1M+ token context and search grounding.",
			Homepage: "https://github.com/google-gemini/gemini-cli",
			AgentID:  "gemini", Commands: []string{"gemini"},
			InstallCmdWin: "npm install -g @google/gemini-cli", UpgradeCmdWin: "npm install -g @google/gemini-cli@latest", UninstallCmdWin: "npm uninstall -g @google/gemini-cli",
			InstallCmdUnix: "npm install -g @google/gemini-cli", UpgradeCmdUnix: "npm install -g @google/gemini-cli@latest", UninstallCmdUnix: "npm uninstall -g @google/gemini-cli",
		},
		{
			ID: "opencode", Name: "OpenCode", Category: "ai_collab",
			Desc:     "Open-source multi-provider TUI coding agent supporting Anthropic, OpenAI, and local models.",
			Homepage: "https://opencode.ai/",
			AgentID:  "opencode", Commands: []string{"opencode"},
			InstallCmdWin: "npm install -g opencode-ai", UpgradeCmdWin: "npm install -g opencode-ai@latest", UninstallCmdWin: "npm uninstall -g opencode-ai",
			InstallCmdUnix: "npm install -g opencode-ai", UpgradeCmdUnix: "npm install -g opencode-ai@latest", UninstallCmdUnix: "npm uninstall -g opencode-ai",
		},
		{
			ID: "powertoys", Name: "Microsoft PowerToys", Category: "ai_collab", Recommended: true,
			Desc:     "Essential Windows power suite: FancyZones, Command Palette, Color Picker, Hosts Editor.",
			Homepage: "https://github.com/microsoft/PowerToys", WingetID: "Microsoft.PowerToys",
			RegHints: []string{"PowerToys"}, PathHints: []string{`%ProgramFiles%\PowerToys\PowerToys.exe`, `%LOCALAPPDATA%\PowerToys\PowerToys.exe`},
		},
		{
			ID: "everything", Name: "Everything Search", Category: "ai_collab", Recommended: true,
			Desc:     "Instant NTFS filename search across all drives in milliseconds.",
			Homepage: "https://www.voidtools.com/", WingetID: "voidtools.Everything",
			RegHints: []string{"Everything"}, PathHints: []string{`%ProgramFiles%\Everything\Everything.exe`},
		},
		{
			ID: "argus", Name: "Argus", Category: "ai_collab", Recommended: true,
			Desc:     "Fast open-source Rust + GPUI Windows Task Manager replacement with hardware monitoring, file locks, and local MCP diagnostics.",
			Homepage: "https://argustask.com/", WingetID: "Ray-lea.Argus",
			RegHints: []string{"=Argus"}, RegPublisherHints: []string{"Argus contributors", "Ray-lea", "=Argus"},
			PathHints: []string{`%ProgramFiles%\Argus\argus.exe`, `%LOCALAPPDATA%\Programs\Argus\argus.exe`},
		},
		{
			ID: "devtoys", Name: "DevToys", Category: "ai_collab",
			Desc:     "Offline Swiss Army knife for developers: JWT, JSON/YAML, Base64, Regex, Diff, Hash.",
			Homepage: "https://devtoys.app/", WingetID: "DevToys-app.DevToys",
			RegHints: []string{"DevToys"},
		},
	}

	// 自动为带 WingetID 的项目填充标准官方 WinGet 安装/更新/卸载命令（未被更优原生命令覆盖时）
	for i := range items {
		it := &items[i]
		if it.WingetID != "" {
			if it.InstallCmdWin == "" {
				it.InstallCmdWin = wingetInstallCmd(it.WingetID)
			}
			if it.UpgradeCmdWin == "" {
				it.UpgradeCmdWin = wingetUpgradeCmd(it.WingetID)
			}
			if it.UninstallCmdWin == "" {
				it.UninstallCmdWin = wingetUninstallCmd(it.WingetID)
			}
		}
		if it.AptPkg != "" {
			if it.UpgradeCmdUnix == "" {
				it.UpgradeCmdUnix = "sudo apt-get update && sudo apt-get install --only-upgrade -y " + it.AptPkg
			}
			if it.UninstallCmdUnix == "" {
				it.UninstallCmdUnix = "sudo apt-get remove -y " + it.AptPkg
			}
		}
	}
	return items
}

// ScanDevStore 快速探测开发者工具商店中全部 67 款软件在当前环境的安装状态、版本与路径
func ScanDevStore(ctx context.Context, env envscan.Environment, report *EnvReport) DevStoreReport {
	start := time.Now()
	catalog := DevStoreCatalog()

	// 1. 建立已有 EnvReport 的 O(1) 查找索引（零额外子进程开销）
	toolByID := map[string]ToolInfo{}
	cliByAgent := map[string]ToolInfo{}
	rtByID := map[string]RuntimeGroup{}
	if report != nil {
		for _, t := range report.Tools {
			toolByID[t.ID] = t
		}
		for _, c := range report.AgentCLIs {
			if c.AgentID != "" {
				cliByAgent[c.AgentID] = c
			}
		}
		for _, g := range report.RuntimeGroups {
			rtByID[g.ID] = g
		}
	}

	// 2. Windows 环境下零子进程扫描卸载注册表；WSL 环境下单次轻量批量探测补充 CLI
	var regApps []regAppMatch
	wslCmdPath := map[string]string{}
	if env.Kind == envscan.KindWindows && runtime.GOOS == "windows" {
		regApps = scanInstalledSoftwareRegistry()
	} else if env.Kind == envscan.KindWSL && runtime.GOOS == "windows" {
		wslCmdPath = probeWSLStoreCommands(ctx, env, catalog)
	}

	out := make([]DevStoreStatus, 0, len(catalog))
	installedCnt := 0

	for _, it := range catalog {
		st := DevStoreStatus{
			Item:      it,
			CanSwitch: it.RuntimeID != "",
		}
		if env.Kind == envscan.KindWSL {
			st.InstallCmd = it.InstallCmdUnix
			st.UpgradeCmd = it.UpgradeCmdUnix
			st.UninstallCmd = it.UninstallCmdUnix
			st.CleanCmd = it.CleanCmdUnix
		} else {
			st.InstallCmd = it.InstallCmdWin
			st.UpgradeCmd = it.UpgradeCmdWin
			st.UninstallCmd = it.UninstallCmdWin
			st.CleanCmd = it.CleanCmdWin
		}
		st.CanUpgrade = st.UpgradeCmd != ""
		st.CanUninstall = st.UninstallCmd != ""
		st.CanClean = st.CleanCmd != "" || it.CacheID != ""

		// 优先复用已扫描到的 EnvReport 精确信息
		if it.ToolID != "" {
			if ti, ok := toolByID[it.ToolID]; ok && ti.Installed {
				st.Installed = true
				st.Version = ti.Version
				st.InstallPath = ti.Path
				st.Source = "tool"
			}
		}
		if !st.Installed && it.AgentID != "" {
			if ci, ok := cliByAgent[it.AgentID]; ok && ci.Installed {
				st.Installed = true
				st.Version = ci.Version
				st.InstallPath = ci.Path
				st.Source = "cli"
			}
		}
		if !st.Installed && it.RuntimeID != "" {
			if rg, ok := rtByID[it.RuntimeID]; ok && len(rg.Versions) > 0 && it.ID == it.RuntimeID {
				st.Installed = true
				st.Version = rg.ActiveVersion
				st.InstallPath = rg.ActivePath
				st.Source = "runtime"
			}
		}

		// 补充探测：PATH 可执行命令 / Windows 路径与注册表 / WSL 批量探测结果
		if env.Kind == envscan.KindWSL {
			if !st.Installed {
				for _, cmd := range it.Commands {
					if p, ok := wslCmdPath[cmd]; ok && p != "" {
						st.Installed = true
						st.InstallPath = p
						st.Source = "wsl"
						break
					}
				}
			}
		} else if runtime.GOOS == "windows" {
			probeWinDevStoreFallback(&st, it, regApps, exec.LookPath, os.Stat)
		}

		if st.Installed {
			installedCnt++
		}
		out = append(out, st)
	}

	return DevStoreReport{
		Env:          env,
		Items:        out,
		InstalledCnt: installedCnt,
		ElapsedMs:    time.Since(start).Milliseconds(),
		ScannedAt:    time.Now(),
	}
}

func isStoreAliasPath(p string) bool {
	low := strings.ToLower(strings.ReplaceAll(p, "/", `\`))
	return strings.Contains(low, `\microsoft\windowsapps\`) && !strings.HasSuffix(low, `\wt.exe`) && !strings.HasSuffix(low, `\winget.exe`)
}

func expandStoreEnvHint(s string) string {
	out := s
	for _, k := range []string{"LOCALAPPDATA", "ProgramFiles", "ProgramFiles(x86)", "APPDATA", "USERPROFILE"} {
		if v := os.Getenv(k); v != "" {
			out = strings.ReplaceAll(out, "%"+k+"%", v)
		}
	}
	return filepath.Clean(out)
}

func probeWinDevStoreFallback(st *DevStoreStatus, it DevStoreItem, regApps []regAppMatch, lookPath func(string) (string, error), statFn func(string) (os.FileInfo, error)) {
	if !st.Installed {
		if lookPath != nil {
			for _, cmd := range it.Commands {
				if p, err := lookPath(cmd); err == nil && p != "" && !isStoreAliasPath(p) {
					st.Installed = true
					st.InstallPath = p
					st.Source = "path"
					break
				}
			}
		}
		if !st.Installed && statFn != nil && len(it.PathHints) > 0 {
			for _, rawHint := range it.PathHints {
				exp := expandStoreEnvHint(rawHint)
				if exp != "" {
					if _, err := statFn(exp); err == nil {
						st.Installed = true
						st.InstallPath = exp
						st.Source = "path"
						break
					}
				}
			}
		}
		if !st.Installed && len(it.RegHints) > 0 && len(regApps) > 0 {
			if m, ok := matchRegistryApp(regApps, it, ""); ok {
				st.Installed = true
				st.Version = m.Version
				st.InstallPath = m.InstallPath
				st.Source = "registry"
			}
		}
	}
	// 仅从当前安装路径对应的注册表记录补齐版本，避免混用便携版与安装版。
	if st.Installed && st.Version == "" && st.InstallPath != "" && len(it.RegHints) > 0 && len(regApps) > 0 {
		if m, ok := matchRegistryApp(regApps, it, st.InstallPath); ok {
			st.Version = m.Version
		}
	}
}

func cleanRegistryInstallPath(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	if s == "" {
		return ""
	}
	return filepath.Clean(s)
}

func cleanRegistryIconPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndex(s, ","); idx > 0 {
		tail := strings.TrimSpace(s[idx+1:])
		if tail != "" {
			allDigits := true
			for i, r := range tail {
				if i == 0 && r == '-' && len(tail) > 1 {
					continue
				}
				if r < '0' || r > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				s = s[:idx]
			}
		}
	}
	return cleanRegistryInstallPath(s)
}

func matchRegHint(value, hint string) bool {
	lv := strings.ToLower(strings.TrimSpace(value))
	lh := strings.ToLower(strings.TrimSpace(hint))
	if lv == "" || lh == "" {
		return false
	}
	if strings.HasPrefix(lh, "=") {
		target := strings.TrimSpace(strings.TrimPrefix(lh, "="))
		if target == "" {
			return false
		}
		if lv == target {
			return true
		}
		if strings.HasPrefix(lv, target+" ") {
			rest := strings.TrimSpace(lv[len(target)+1:])
			return looksLikeVersionOrArchSuffix(rest)
		}
		return false
	}
	return strings.Contains(lv, lh)
}

func looksLikeVersionOrArchSuffix(s string) bool {
	if s == "" {
		return false
	}
	if s[0] >= '0' && s[0] <= '9' {
		return true
	}
	if s[0] == '(' {
		return true
	}
	return (s[0] == 'v' || s[0] == 'V') && len(s) >= 2 && s[1] >= '0' && s[1] <= '9'
}

func registryInstallPathMatchScore(app regAppMatch, detectedPath string) int {
	registered := strings.ToLower(cleanRegistryInstallPath(app.InstallPath))
	detected := strings.ToLower(cleanRegistryInstallPath(detectedPath))
	if !filepath.IsAbs(registered) || !filepath.IsAbs(detected) {
		return 0
	}
	if registered == detected {
		return len(registered) + 1
	}
	if app.InstallPathIsFile {
		return 0
	}
	rel, err := filepath.Rel(registered, detected)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return 0
	}
	return len(registered) + 1
}

func matchRegistryApp(apps []regAppMatch, it DevStoreItem, detectedPath string) (regAppMatch, bool) {
	var best regAppMatch
	bestScore := 0
	for _, h := range it.RegHints {
		if strings.TrimSpace(h) == "" {
			continue
		}
		for _, a := range apps {
			if !matchRegHint(a.Name, h) {
				continue
			}
			if len(it.RegPublisherHints) > 0 && strings.TrimSpace(a.Publisher) != "" {
				pubOK := false
				for _, ph := range it.RegPublisherHints {
					if matchRegHint(a.Publisher, ph) {
						pubOK = true
						break
					}
				}
				if !pubOK {
					continue
				}
			}
			if detectedPath == "" {
				return a, true
			}
			score := registryInstallPathMatchScore(a, detectedPath)
			if score > bestScore || (score > 0 && score == bestScore && best.Version == "" && a.Version != "") {
				best, bestScore = a, score
			}
		}
	}
	return best, bestScore > 0
}

func probeWSLStoreCommands(ctx context.Context, env envscan.Environment, catalog []DevStoreItem) map[string]string {
	res := map[string]string{}
	seen := map[string]bool{}
	var cmds []string
	for _, it := range catalog {
		if it.ToolID != "" || it.AgentID != "" {
			continue
		}
		for _, c := range it.Commands {
			w := shellSafeWord(c)
			if w != "" && !seen[w] {
				seen[w] = true
				cmds = append(cmds, w)
			}
		}
	}
	if len(cmds) == 0 {
		return res
	}
	script := wslInitManagersPrefix + "for c in " + strings.Join(cmds, " ") + `; do p=$(command -v "$c" 2>/dev/null || true); [ -n "$p" ] && printf '%s|%s\n' "$c" "$p"; done`
	out, err := runWSLCommandCross(ctx, 5*time.Second, env, script)
	if err != nil && strings.TrimSpace(out) == "" {
		return res
	}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(strings.TrimSpace(strings.TrimSuffix(line, "\r")), "|", 2)
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			res[parts[0]] = parts[1]
		}
	}
	return res
}

// CheckStoreUpgrades 按需调用原生包管理器（Windows: winget upgrade / WSL: apt list --upgradable）检测可更新版本
func CheckStoreUpgrades(ctx context.Context, env envscan.Environment, items []DevStoreStatus) (map[string]DevStoreUpgradeInfo, string, error) {
	if env.Kind == envscan.KindWSL {
		cmdStr := fmt.Sprintf("wsl -d %s -- apt list --upgradable", env.Distro)
		out, err := runWSLCommandCross(ctx, 15*time.Second, env, "apt list --upgradable 2>/dev/null")
		if err != nil && strings.TrimSpace(out) == "" {
			return nil, cmdStr, err
		}
		return ParseAptUpgradableOutput(out, items), cmdStr, nil
	}

	cmdStr := "winget upgrade --disable-interactivity"
	if runtime.GOOS != "windows" {
		return map[string]DevStoreUpgradeInfo{}, cmdStr, nil
	}
	wingetExe, err := exec.LookPath("winget")
	if err != nil {
		return nil, cmdStr, err
	}
	out, runErr := runCmdHiddenCross(ctx, 25*time.Second, wingetExe, "upgrade", "--disable-interactivity", "--accept-source-agreements")
	if runErr != nil && strings.TrimSpace(out) == "" {
		return nil, cmdStr, runErr
	}
	return ParseWingetUpgradeOutput(out, items), cmdStr, nil
}

// ParseWingetUpgradeOutput 解析 `winget upgrade` 表格输出并按 WingetID 精确匹配商店工具
func ParseWingetUpgradeOutput(raw string, items []DevStoreStatus) map[string]DevStoreUpgradeInfo {
	byWinget := map[string]string{}
	for _, st := range items {
		if id := strings.ToLower(strings.TrimSpace(st.Item.WingetID)); id != "" {
			byWinget[id] = st.Item.ID
		}
	}
	out := map[string]DevStoreUpgradeInfo{}
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if s == "" || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "\\") || strings.HasPrefix(s, "/") {
			continue
		}
		fields := strings.Fields(s)
		if len(fields) < 4 {
			continue
		}
		// 从右向左扫描，定位精确匹配的 WingetID（避开含空格的软件显示名干扰列宽）
		for idx := 0; idx < len(fields)-2; idx++ {
			tok := strings.ToLower(fields[idx])
			if itemID, ok := byWinget[tok]; ok {
				curVer := fields[idx+1]
				availVer := fields[idx+2]
				if availVer != "" && !strings.EqualFold(availVer, "winget") && !strings.EqualFold(availVer, "msstore") {
					out[itemID] = DevStoreUpgradeInfo{
						ItemID:       itemID,
						CurrentVer:   curVer,
						AvailableVer: availVer,
					}
				}
				break
			}
		}
	}
	return out
}

// ParseAptUpgradableOutput 解析 WSL `apt list --upgradable` 输出并按 AptPkg 匹配商店工具
func ParseAptUpgradableOutput(raw string, items []DevStoreStatus) map[string]DevStoreUpgradeInfo {
	byApt := map[string]string{}
	for _, st := range items {
		if pkg := strings.ToLower(strings.TrimSpace(st.Item.AptPkg)); pkg != "" {
			byApt[pkg] = st.Item.ID
		}
	}
	out := map[string]DevStoreUpgradeInfo{}
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.Contains(s, "/") {
			continue
		}
		pkg := strings.ToLower(strings.SplitN(s, "/", 2)[0])
		itemID, ok := byApt[pkg]
		if !ok {
			continue
		}
		fields := strings.Fields(s)
		availVer := ""
		if len(fields) >= 2 {
			availVer = fields[1]
		}
		if availVer != "" {
			out[itemID] = DevStoreUpgradeInfo{
				ItemID:       itemID,
				AvailableVer: availVer,
			}
		}
	}
	return out
}

// BuildBundleBatchInstallCmd 将套装内所有未安装且具备安装命令的工具串联为可读的一键安装脚本
func BuildBundleBatchInstallCmd(env envscan.Environment, missing []DevStoreStatus) string {
	var cmds []string
	for _, st := range missing {
		c := strings.TrimSpace(st.InstallCmd)
		if c == "" {
			continue
		}
		cmds = append(cmds, c)
	}
	if len(cmds) == 0 {
		return ""
	}
	if env.Kind == envscan.KindWSL {
		return strings.Join(cmds, " && ")
	}
	return strings.Join(cmds, "; ")
}
