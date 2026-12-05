package envmgr

import (
	"fmt"
	"strings"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/agents"
)

type toolSpec struct {
	ID             string
	Name           string
	Category       string // runtime | pkgmgr | dev
	Commands       []string
	VersionArgs    []string
	InstallCmdWin  string
	InstallCmdUnix string
	DownloadURL    string
}

var coreToolSpecs = []toolSpec{
	// 运行时
	{
		ID:             "node",
		Name:           "Node.js",
		Category:       "runtime",
		Commands:       []string{"node"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install OpenJS.NodeJS.LTS",
		InstallCmdUnix: "curl -fsSL https://fnm.vercel.app/install | bash && fnm install --lts",
		DownloadURL:    "https://nodejs.org/en/download",
	},
	{
		ID:             "bun",
		Name:           "Bun",
		Category:       "runtime",
		Commands:       []string{"bun"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "irm https://bun.sh/install.ps1 | iex",
		InstallCmdUnix: "curl -fsSL https://bun.sh/install | bash",
		DownloadURL:    "https://bun.sh",
	},
	{
		ID:             "python",
		Name:           "Python",
		Category:       "runtime",
		Commands:       []string{"python", "python3", "py"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Python.Python.3.12",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y python3 python3-pip",
		DownloadURL:    "https://www.python.org/downloads/",
	},
	{
		ID:             "go",
		Name:           "Go",
		Category:       "runtime",
		Commands:       []string{"go"},
		VersionArgs:    []string{"version"},
		InstallCmdWin:  "winget install GoLang.Go",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y golang-go",
		DownloadURL:    "https://go.dev/dl/",
	},
	{
		ID:             "rustc",
		Name:           "Rust (rustc)",
		Category:       "runtime",
		Commands:       []string{"rustc"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Rustlang.Rustup",
		InstallCmdUnix: "curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh",
		DownloadURL:    "https://rustup.rs",
	},
	{
		ID:             "java",
		Name:           "Java (JDK)",
		Category:       "runtime",
		Commands:       []string{"java"},
		VersionArgs:    []string{"-version"},
		InstallCmdWin:  "winget install EclipseAdoptium.Temurin.21.JDK",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y openjdk-21-jdk",
		DownloadURL:    "https://adoptium.net/temurin/releases/",
	},
	{
		ID:             "php",
		Name:           "PHP",
		Category:       "runtime",
		Commands:       []string{"php"},
		VersionArgs:    []string{"-v"},
		InstallCmdWin:  "winget install PHP.PHP.8.3",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y php-cli",
		DownloadURL:    "https://windows.php.net/download/",
	},
	{
		ID:             "dotnet",
		Name:           ".NET SDK",
		Category:       "runtime",
		Commands:       []string{"dotnet"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Microsoft.DotNet.SDK.9",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y dotnet-sdk-8.0",
		DownloadURL:    "https://dotnet.microsoft.com/download",
	},
	{
		ID:             "swift",
		Name:           "Swift",
		Category:       "runtime",
		Commands:       []string{"swift"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Swift.Toolchain",
		InstallCmdUnix: "curl -sL https://www.swift.org/install/linux/ | less",
		DownloadURL:    "https://www.swift.org/install/windows/",
	},
	{
		ID:             "deno",
		Name:           "Deno",
		Category:       "runtime",
		Commands:       []string{"deno"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "irm https://deno.land/install.ps1 | iex",
		InstallCmdUnix: "curl -fsSL https://deno.land/install.sh | sh",
		DownloadURL:    "https://deno.com",
	},

	// 包管理器与版本管理器
	{
		ID:             "nvm",
		Name:           "nvm-windows",
		Category:       "pkgmgr",
		Commands:       []string{"nvm"},
		VersionArgs:    []string{"version"},
		InstallCmdWin:  "winget install CoreyButler.NVMforWindows",
		DownloadURL:    "https://github.com/coreybutler/nvm-windows",
	},
	{
		ID:             "rustup",
		Name:           "rustup",
		Category:       "pkgmgr",
		Commands:       []string{"rustup"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Rustlang.Rustup",
		InstallCmdUnix: "curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh",
		DownloadURL:    "https://rustup.rs",
	},
	{
		ID:             "npm",
		Name:           "npm",
		Category:       "pkgmgr",
		Commands:       []string{"npm"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install OpenJS.NodeJS.LTS",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y nodejs npm",
		DownloadURL:    "https://nodejs.org/en/download",
	},
	{
		ID:             "pnpm",
		Name:           "pnpm",
		Category:       "pkgmgr",
		Commands:       []string{"pnpm"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "npm install -g pnpm",
		InstallCmdUnix: "npm install -g pnpm",
		DownloadURL:    "https://pnpm.io/installation",
	},
	{
		ID:             "yarn",
		Name:           "Yarn",
		Category:       "pkgmgr",
		Commands:       []string{"yarn"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "npm install -g yarn",
		InstallCmdUnix: "npm install -g yarn",
		DownloadURL:    "https://yarnpkg.com",
	},
	{
		ID:             "composer",
		Name:           "Composer (PHP)",
		Category:       "pkgmgr",
		Commands:       []string{"composer"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Composer.Composer",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y composer",
		DownloadURL:    "https://getcomposer.org",
	},
	{
		ID:             "uv",
		Name:           "uv (Python)",
		Category:       "pkgmgr",
		Commands:       []string{"uv"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "irm https://astral.sh/uv/install.ps1 | iex",
		InstallCmdUnix: "curl -fsSL https://astral.sh/uv/install.sh | sh",
		DownloadURL:    "https://docs.astral.sh/uv/",
	},
	{
		ID:             "pipx",
		Name:           "pipx",
		Category:       "pkgmgr",
		Commands:       []string{"pipx"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "python -m pip install --user pipx && python -m pipx ensurepath",
		InstallCmdUnix: "python3 -m pip install --user pipx && python3 -m pipx ensurepath",
		DownloadURL:    "https://pipx.pypa.io",
	},
	{
		ID:             "cargo",
		Name:           "Cargo",
		Category:       "pkgmgr",
		Commands:       []string{"cargo"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Rustlang.Rustup",
		InstallCmdUnix: "curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh",
		DownloadURL:    "https://rustup.rs",
	},
	{
		ID:            "winget",
		Name:          "WinGet",
		Category:      "pkgmgr",
		Commands:      []string{"winget"},
		VersionArgs:   []string{"--version"},
		InstallCmdWin: "ms-windows-store://pdp/?ProductId=9NBLGGH4NNS1",
		DownloadURL:   "https://learn.microsoft.com/windows/package-manager/winget/",
	},
	{
		ID:            "scoop",
		Name:          "Scoop",
		Category:      "pkgmgr",
		Commands:      []string{"scoop"},
		VersionArgs:   []string{"--version"},
		InstallCmdWin: "Set-ExecutionPolicy -ExecutionPolicy RemoteSigned -Scope CurrentUser; Invoke-RestMethod -Uri https://get.scoop.sh | Invoke-Expression",
		DownloadURL:   "https://scoop.sh",
	},
	{
		ID:            "choco",
		Name:          "Chocolatey",
		Category:      "pkgmgr",
		Commands:      []string{"choco"},
		VersionArgs:   []string{"--version"},
		InstallCmdWin: "winget install Chocolatey.Chocolatey",
		DownloadURL:   "https://chocolatey.org/install",
	},

	// 开发与终端基础设施
	{
		ID:             "git",
		Name:           "Git",
		Category:       "dev",
		Commands:       []string{"git"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Git.Git",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y git",
		DownloadURL:    "https://git-scm.com/downloads",
	},
	{
		ID:            "git_bash",
		Name:          "Git Bash",
		Category:      "dev",
		Commands:      []string{"bash"},
		VersionArgs:   []string{"--version"},
		InstallCmdWin: "winget install Git.Git",
		DownloadURL:   "https://git-scm.com/download/win",
	},
	{
		ID:             "curl",
		Name:           "curl",
		Category:       "dev",
		Commands:       []string{"curl"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install cURL.cURL",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y curl",
		DownloadURL:    "https://curl.se/download.html",
	},
	{
		ID:             "gh",
		Name:           "GitHub CLI (gh)",
		Category:       "dev",
		Commands:       []string{"gh"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install GitHub.cli",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y gh",
		DownloadURL:    "https://cli.github.com",
	},
	{
		ID:            "pwsh",
		Name:          "PowerShell 7",
		Category:      "dev",
		Commands:      []string{"pwsh"},
		VersionArgs:   []string{"--version"},
		InstallCmdWin: "winget install Microsoft.PowerShell",
		DownloadURL:   "https://learn.microsoft.com/powershell/",
	},
	{
		ID:            "wsl",
		Name:          "WSL",
		Category:      "dev",
		Commands:      []string{"wsl"},
		VersionArgs:   []string{"--version"},
		InstallCmdWin: "wsl --install",
		DownloadURL:   "https://learn.microsoft.com/windows/wsl/install",
	},
	{
		ID:            "wt",
		Name:          "Windows Terminal",
		Category:      "dev",
		Commands:      []string{"wt"},
		VersionArgs:   []string{"--version"},
		InstallCmdWin: "winget install Microsoft.WindowsTerminal",
		DownloadURL:   "https://aka.ms/terminal",
	},
	{
		ID:             "gcc",
		Name:           "GCC (MinGW)",
		Category:       "dev",
		Commands:       []string{"gcc"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install BrechtSanders.WinLibs.POSIX.UCRT",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y build-essential",
		DownloadURL:    "https://winlibs.com/",
	},
	{
		ID:             "clang",
		Name:           "Clang / LLVM",
		Category:       "dev",
		Commands:       []string{"clang"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install LLVM.LLVM",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y clang",
		DownloadURL:    "https://llvm.org/",
	},
	{
		ID:             "cmake",
		Name:           "CMake",
		Category:       "dev",
		Commands:       []string{"cmake"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Kitware.CMake",
		InstallCmdUnix: "sudo apt-get update && sudo apt-get install -y cmake",
		DownloadURL:    "https://cmake.org/download/",
	},
	{
		ID:             "docker",
		Name:           "Docker",
		Category:       "dev",
		Commands:       []string{"docker"},
		VersionArgs:    []string{"--version"},
		InstallCmdWin:  "winget install Docker.DockerDesktop",
		InstallCmdUnix: "curl -fsSL https://get.docker.com | sh",
		DownloadURL:    "https://www.docker.com/products/docker-desktop/",
	},
	{
		ID:             "kubectl",
		Name:           "kubectl",
		Category:       "dev",
		Commands:       []string{"kubectl"},
		VersionArgs:    []string{"version", "--client"},
		InstallCmdWin:  "winget install Kubernetes.kubectl",
		InstallCmdUnix: "sudo snap install kubectl --classic",
		DownloadURL:    "https://kubernetes.io/docs/tasks/tools/",
	},
	{
		ID:            "adb",
		Name:          "Android ADB",
		Category:      "dev",
		Commands:      []string{"adb"},
		VersionArgs:   []string{"version"},
		InstallCmdWin: "winget install Google.PlatformTools",
		DownloadURL:   "https://developer.android.com/tools/releases/platform-tools",
	},
}

func findToolSpec(id string) (toolSpec, bool) {
	for _, s := range coreToolSpecs {
		if strings.EqualFold(s.ID, id) {
			return s, true
		}
	}
	return toolSpec{}, false
}

// FindTool 在环境报告中按工具 ID 查找核心运行时或工具条目
func (r *EnvReport) FindTool(id string) (ToolInfo, bool) {
	if r == nil {
		return ToolInfo{}, false
	}
	for _, t := range r.Tools {
		if strings.EqualFold(t.ID, id) {
			return t, true
		}
	}
	return ToolInfo{}, false
}

// FindAgentCLI 在环境报告中按 Agent ID 查找 CLI 安装探测结果
func (r *EnvReport) FindAgentCLI(agentID string) (ToolInfo, bool) {
	if r == nil {
		return ToolInfo{}, false
	}
	for _, t := range r.AgentCLIs {
		if strings.EqualFold(t.AgentID, agentID) || strings.EqualFold(t.ID, agentID) {
			return t, true
		}
	}
	return ToolInfo{}, false
}

// EvaluateAgentPreflight 结合当前环境扫描报告，评估某 Agent 的所有适用安装方案与前置依赖状态
func EvaluateAgentPreflight(spec registry.AgentSpec, env envscan.Environment, report *EnvReport, configDetected bool) AgentPreflight {
	pf := AgentPreflight{
		Spec:           spec,
		Env:            env,
		ConfigDetected: configDetected,
		RecommendedIdx: 0,
	}

	if cli, ok := report.FindAgentCLI(spec.ID); ok {
		pf.CLIInstalled = cli.Installed
		pf.CLIInPath = cli.InPath
		pf.CLIVersion = cli.Version
		pf.CLIPath = cli.Path
	}

	if spec.Install == nil || len(spec.Install.Methods) == 0 {
		return pf
	}

	targetPlat := "unix"
	if env.Kind == envscan.KindWindows {
		targetPlat = "windows"
	}

	for _, method := range spec.Install.Methods {
		if method.Platform != "" && method.Platform != "all" && method.Platform != targetPlat {
			continue
		}
		mp := MethodPreflight{
			Method: method,
			Ready:  true,
		}
		for _, req := range method.Requires {
			if req.Platforms != "" && req.Platforms != "all" && req.Platforms != targetPlat {
				continue
			}
			chk := evaluateSingleRequirement(req, targetPlat, report)
			mp.Checks = append(mp.Checks, chk)
			switch chk.Severity {
			case "missing":
				if !req.Optional {
					mp.Ready = false
					mp.MissingCount++
				} else {
					mp.WarnCount++
				}
			case "warn":
				mp.WarnCount++
				if !req.Optional && !chk.Satisfied {
					mp.Ready = false
				}
			}
		}
		pf.Methods = append(pf.Methods, mp)
	}

	// 智能挑选默认展示的安装方式：优先选“推荐且就绪” > “任意已就绪” > “官方推荐”
	bestIdx := 0
	foundBest := false
	for i, m := range pf.Methods {
		if m.Method.Recommended && m.Ready {
			bestIdx = i
			foundBest = true
			break
		}
	}
	if !foundBest {
		for i, m := range pf.Methods {
			if m.Ready {
				bestIdx = i
				foundBest = true
				break
			}
		}
	}
	if !foundBest {
		for i, m := range pf.Methods {
			if m.Method.Recommended {
				bestIdx = i
				break
			}
		}
	}
	pf.RecommendedIdx = bestIdx
	return pf
}

func evaluateSingleRequirement(req registry.ToolRequirement, targetPlat string, report *EnvReport) RequirementCheck {
	ts, _ := findToolSpec(req.ToolID)
	fixCmd := ts.InstallCmdWin
	if targetPlat != "windows" {
		fixCmd = ts.InstallCmdUnix
	}
	chk := RequirementCheck{
		Req:        req,
		FixCommand: fixCmd,
		FixURL:     ts.DownloadURL,
	}

	if report == nil {
		chk.Severity = "warn"
		chk.Message = i18n.T("t_envmgr_preflight_not_scanned")
		return chk
	}

	tool, ok := report.FindTool(req.ToolID)
	if (ok && tool.Status == ToolStatusUnknown) || (!ok && strings.TrimSpace(report.ScanError) != "") {
		chk.Satisfied = false
		chk.Severity = "warn"
		chk.Message = i18n.T("t_envmgr_preflight_not_scanned")
		return chk
	}
	if !ok || !tool.Installed {
		chk.Satisfied = false
		if req.Optional {
			chk.Severity = "warn"
			chk.Message = i18n.T("t_envmgr_preflight_optional_missing")
		} else {
			chk.Severity = "missing"
			chk.Message = i18n.T("t_envmgr_preflight_required_missing")
		}
		return chk
	}

	chk.DetectedVersion = tool.Version
	chk.DetectedPath = tool.Path

	if !tool.InPath {
		chk.Satisfied = false
		chk.Severity = "warn"
		chk.Message = i18n.Tf("t_envmgr_preflight_not_in_path", i18n.Args{"path": tool.Path})
		return chk
	}

	if req.MinVersion != "" {
		if tool.Version == "" {
			chk.Satisfied = false
			chk.Severity = "warn"
			chk.Message = i18n.Tf("t_envmgr_preflight_version_too_low", i18n.Args{
				"current": "unknown",
				"min":     FormatMinVersionShort(req.MinVersion),
			})
			return chk
		}
		if okVer, valid := SatisfiesVersionConstraint(tool.Version, req.MinVersion); valid && !okVer {
			chk.Satisfied = false
			chk.Severity = "warn"
			chk.Message = i18n.Tf("t_envmgr_preflight_version_too_low", i18n.Args{
				"current": tool.Version,
				"min":     FormatMinVersionShort(req.MinVersion),
			})
			return chk
		}
	}

	chk.Satisfied = true
	chk.Severity = "ok"
	if tool.Version != "" {
		chk.Message = i18n.Tf("t_envmgr_preflight_satisfied_ver", i18n.Args{"version": tool.Version})
	} else {
		chk.Message = i18n.T("t_envmgr_preflight_satisfied")
	}
	return chk
}

// FormatDiagnosticReport 生成结构化本地化环境诊断报告，方便用户复制或排查问题
func FormatDiagnosticReport(r EnvReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", i18n.T("t_envmgr_report_title"))
	fmt.Fprintf(&b, "- %s: %s (%s)\n", i18n.T("t_envmgr_report_target_env"), r.Env.Label, r.Env.ID)
	fmt.Fprintf(&b, "- %s: %s / %s\n", i18n.T("t_envmgr_report_arch_shell"), firstNonEmptyStr(r.OSArch, "-"), firstNonEmptyStr(r.Shell, "-"))
	fmt.Fprintf(&b, "- %s: %dms\n", i18n.T("t_envmgr_report_elapsed"), r.ElapsedMs)
	if r.Proxy.EffectiveProxy != "" {
		fmt.Fprintf(&b, "- %s: %s (%s)\n", i18n.T("t_envmgr_report_proxy"), RedactProxyURL(r.Proxy.EffectiveProxy), r.Proxy.Source)
	} else {
		fmt.Fprintf(&b, "- %s: %s\n", i18n.T("t_envmgr_report_proxy"), i18n.T("t_envmgr_report_proxy_none"))
	}
	if r.NpmRegistry != "" {
		fmt.Fprintf(&b, "- %s: %s\n", i18n.T("t_envmgr_report_npm_registry"), r.NpmRegistry)
	}
	if r.NpmGlobalPrefix != "" {
		fmt.Fprintf(&b, "- %s: %s\n", i18n.T("t_envmgr_report_npm_prefix"), r.NpmGlobalPrefix)
	}

	fmt.Fprintf(&b, "\n## %s\n", i18n.T("t_envmgr_report_section_tools"))
	for _, t := range r.Tools {
		state := i18n.T("t_envmgr_report_state_missing")
		if t.Installed && t.InPath {
			state = i18n.T("t_envmgr_report_state_ready")
		} else if t.Installed {
			state = i18n.T("t_envmgr_report_state_not_in_path")
		} else if t.Status == ToolStatusUnknown {
			state = i18n.T("t_network_status_unknown")
		}
		ver := t.Version
		if ver == "" {
			ver = "-"
		}
		fmt.Fprintf(&b, "- %-16s [%s] v%-12s %s\n", t.Name, state, ver, t.Path)
	}

	fmt.Fprintf(&b, "\n## %s\n", i18n.T("t_envmgr_report_section_clis"))
	cliCnt := 0
	for _, c := range r.AgentCLIs {
		if !c.Installed {
			continue
		}
		cliCnt++
		ver := c.Version
		if ver == "" {
			ver = "-"
		}
		fmt.Fprintf(&b, "- %-18s v%-12s %s\n", c.Name, ver, c.Path)
	}
	if cliCnt == 0 {
		fmt.Fprintf(&b, "- %s\n", i18n.T("t_envmgr_report_no_clis"))
	}

	if len(r.RuntimeGroups) > 0 {
		fmt.Fprintf(&b, "\n## Runtime Versions\n")
		for _, g := range r.RuntimeGroups {
			if len(g.Versions) == 0 {
				continue
			}
			fmt.Fprintf(&b, "- %s (%d installed, active=%s, manager=%s)\n", g.Name, len(g.Versions), firstNonEmptyStr(g.ActiveVersion, "-"), firstNonEmptyStr(g.Manager, "-"))
			for _, v := range g.Versions {
				mark := " "
				if v.Active {
					mark = "*"
				}
				fmt.Fprintf(&b, "  %s %-24s [%s] %s\n", mark, v.Label, v.Source, v.Executable)
			}
		}
	}

	if len(r.Shadows) > 0 {
		conflicts := 0
		for _, sh := range r.Shadows {
			if sh.HasConflict {
				conflicts++
			}
		}
		if conflicts > 0 {
			fmt.Fprintf(&b, "\n## Command PATH Shadows (%d conflicts)\n", conflicts)
			for _, sh := range r.Shadows {
				if !sh.HasConflict {
					continue
				}
				fmt.Fprintf(&b, "- %s -> %s (shadows %d others)\n", sh.Command, sh.ActivePath, len(sh.Candidates)-1)
			}
		}
	}

	if len(r.PathDiags) > 0 {
		fmt.Fprintf(&b, "\n## %s\n", i18n.T("t_envmgr_report_section_path"))
		for _, pd := range r.PathDiags {
			status := i18n.T("t_envmgr_report_path_ok")
			if pd.ExistsOnDisk && !pd.InPath {
				status = i18n.T("t_envmgr_report_path_missing_env")
			} else if !pd.ExistsOnDisk && !pd.InPath {
				status = i18n.T("t_envmgr_report_path_not_created")
			}
			fmt.Fprintf(&b, "- %-20s [%s] %s\n", pd.LocalizedLabel(), status, pd.Dir)
		}
	}
	return b.String()
}
