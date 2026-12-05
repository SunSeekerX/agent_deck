package ui

import (
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	envmgr "agent_deck/internal/modules/env_manager"
)

// LoadDemoData 实现 host.DemoLoader：为演示模式预置完整可交互的多环境、运行时、环境变量、缓存与工具商店数据
func (m *Module) LoadDemoData() {
	now := time.Now()
	envs := m.localEnvsForTools()
	if len(envs) == 0 {
		envs = []envscan.Environment{
			{
				ID:       "windows",
				Kind:     envscan.KindWindows,
				Label:    "Windows 11 (24H2)",
				OSFamily: "windows11",
				HomeDir:  `C:\Users\demo`,
			},
			{
				ID:       "wsl:ubuntu-24.04:demo",
				Kind:     envscan.KindWSL,
				Distro:   "Ubuntu-24.04",
				Label:    "WSL · Ubuntu 24.04 (demo)",
				OSFamily: "ubuntu",
				HomeDir:  "/home/demo",
			},
		}
	}

	winEnv := envs[0]
	m.selectedEnvID = winEnv.ID
	m.proxyDraft = "http://127.0.0.1:7897"
	m.npmRegDraft = "https://registry.npmjs.org/"
	m.reports[winEnv.ID] = envmgr.EnvReport{
		Env:       winEnv,
		ScannedAt: now,
		ElapsedMs: 318,
		OSArch:    "windows/amd64",
		Shell:     "PowerShell 7 (pwsh.exe)",
		Proxy: envmgr.ResolveProxyConfig(envmgr.ProxyConfig{
			SysProxyEnabled: true,
			SysProxyServer:  "127.0.0.1:7897",
		}),
		NpmRegistry:     "https://registry.npmjs.org/",
		NpmGlobalPrefix: `C:\Users\demo\AppData\Roaming\npm`,
		Tools: []envmgr.ToolInfo{
			{ID: "node", Name: "Node.js", Category: "runtime", Command: "node", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "22.14.0", Path: `C:\Program Files\nodejs\node.exe`, InstallCmdWin: "winget install OpenJS.NodeJS.LTS", DownloadURL: "https://nodejs.org/en/download"},
			{ID: "bun", Name: "Bun", Category: "runtime", Command: "bun", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "1.2.4", Path: `C:\Users\demo\.bun\bin\bun.exe`, InstallCmdWin: "irm https://bun.sh/install.ps1 | iex", DownloadURL: "https://bun.sh"},
			{ID: "python", Name: "Python", Category: "runtime", Command: "python", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "3.12.8", Path: `C:\Users\demo\AppData\Local\Programs\Python\Python312\python.exe`, InstallCmdWin: "winget install Python.Python.3.12", DownloadURL: "https://www.python.org/downloads/"},
			{ID: "go", Name: "Go", Category: "runtime", Command: "go", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "1.27.3", Path: `C:\Program Files\Go\bin\go.exe`, InstallCmdWin: "winget install GoLang.Go", DownloadURL: "https://go.dev/dl/"},
			{ID: "rustc", Name: "Rust (rustc)", Category: "runtime", Command: "rustc", Installed: false, InPath: false, Status: envmgr.ToolStatusMissing, InstallCmdWin: "winget install Rustlang.Rustup", DownloadURL: "https://rustup.rs"},
			{ID: "npm", Name: "npm", Category: "pkgmgr", Command: "npm", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "10.9.2", Path: `C:\Program Files\nodejs\npm.cmd`, InstallCmdWin: "winget install OpenJS.NodeJS.LTS", DownloadURL: "https://nodejs.org/en/download"},
			{ID: "pnpm", Name: "pnpm", Category: "pkgmgr", Command: "pnpm", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "10.6.1", Path: `C:\Users\demo\AppData\Local\pnpm\pnpm.exe`, InstallCmdWin: "npm install -g pnpm", DownloadURL: "https://pnpm.io/installation"},
			{ID: "uv", Name: "uv (Python)", Category: "pkgmgr", Command: "uv", Installed: false, InPath: false, Status: envmgr.ToolStatusMissing, InstallCmdWin: "irm https://astral.sh/uv/install.ps1 | iex", DownloadURL: "https://docs.astral.sh/uv/"},
			{ID: "winget", Name: "WinGet", Category: "pkgmgr", Command: "winget", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "1.10.340", Path: `C:\Users\demo\AppData\Local\Microsoft\WindowsApps\winget.exe`, DownloadURL: "https://learn.microsoft.com/windows/package-manager/winget/"},
			{ID: "git", Name: "Git", Category: "dev", Command: "git", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "2.48.1", Path: `C:\Program Files\Git\cmd\git.exe`, InstallCmdWin: "winget install Git.Git", DownloadURL: "https://git-scm.com/downloads"},
			{ID: "git_bash", Name: "Git Bash", Category: "dev", Command: "bash", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "5.2.37", Path: `C:\Program Files\Git\bin\bash.exe`, Detail: i18n.T("t_env_demo_git_bash_ready"), InstallCmdWin: "winget install Git.Git", DownloadURL: "https://git-scm.com/download/win"},
			{ID: "gh", Name: "GitHub CLI (gh)", Category: "dev", Command: "gh", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "2.67.0", Path: `C:\Program Files\GitHub CLI\gh.exe`},
			{ID: "pwsh", Name: "PowerShell 7", Category: "dev", Command: "pwsh", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "7.5.0", Path: `C:\Program Files\PowerShell\7\pwsh.exe`},
		},
		AgentCLIs: []envmgr.ToolInfo{
			{ID: "cli:claude", AgentID: "claude", Name: "Claude Code", Category: "agent_cli", Command: "claude", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "2.1.48", Path: `C:\Users\demo\.local\bin\claude.exe`},
			{ID: "cli:codex", AgentID: "codex", Name: "Codex CLI", Category: "agent_cli", Command: "codex", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "0.34.0", Path: `C:\Users\demo\AppData\Roaming\npm\codex.cmd`},
			{ID: "cli:gemini", AgentID: "gemini", Name: "Gemini CLI", Category: "agent_cli", Command: "gemini", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "0.18.2", Path: `C:\Users\demo\AppData\Roaming\npm\gemini.cmd`},
			{ID: "cli:opencode", AgentID: "opencode", Name: "OpenCode", Category: "agent_cli", Command: "opencode", Installed: false, InPath: false, Status: envmgr.ToolStatusMissing},
		},
		PathDiags: []envmgr.PathDiagnostic{
			{ID: "win_npm", Label: i18n.T("t_env_path_preset_win_npm_label"), Dir: `C:\Users\demo\AppData\Roaming\npm`, ExistsOnDisk: true, InPath: true, CanAutoFix: false, Hint: i18n.T("t_env_path_preset_win_npm_hint")},
			{ID: "win_local_bin", Label: i18n.T("t_env_path_preset_win_local_bin_label"), Dir: `C:\Users\demo\.local\bin`, ExistsOnDisk: true, InPath: false, CanAutoFix: true, Hint: i18n.T("t_env_path_preset_win_local_bin_hint")},
			{ID: "win_nodejs", Label: i18n.T("t_env_path_preset_win_nodejs_label"), Dir: `C:\Program Files\nodejs`, ExistsOnDisk: true, InPath: true, CanAutoFix: false, Hint: i18n.T("t_env_path_preset_win_nodejs_hint")},
			{ID: "win_git_cmd", Label: i18n.T("t_env_path_preset_win_git_cmd_label"), Dir: `C:\Program Files\Git\cmd`, ExistsOnDisk: true, InPath: true, CanAutoFix: false, Hint: i18n.T("t_env_path_preset_win_git_cmd_hint")},
		},
		PathEntries: []string{
			`C:\Program Files\nodejs`,
			`C:\Users\demo\AppData\Roaming\npm`,
			`C:\Program Files\Git\cmd`,
			`C:\Program Files\Go\bin`,
			`C:\Users\demo\.bun\bin`,
		},
		RuntimeGroups: []envmgr.RuntimeGroup{
			{
				ID: "node", Name: "Node.js", Category: "language", Manager: "nvm-windows v1.2.2",
				ManagerPath: `C:\Users\demo\AppData\Local\nvm\nvm.exe`, ActiveVersion: "22.14.0",
				ActivePath: `C:\nvm4w\nodejs\node.exe`, HomeEnvKey: "NVM_SYMLINK", HomeEnvValue: `C:\nvm4w\nodejs`,
				SupportsRemote: true, CanDirectDownload: true, VerifyCmd: "node -v && npm -v", DocsURL: "https://nodejs.org/en/download",
				Versions: []envmgr.RuntimeVersion{
					{ID: "node:nvm:22.14.0", RuntimeID: "node", Version: "22.14.0", Label: "v22.14.0 (nvm)", Source: "nvm", RootDir: `C:\Users\demo\AppData\Local\nvm\v22.14.0`, BinDir: `C:\Users\demo\AppData\Local\nvm\v22.14.0`, Executable: `C:\Users\demo\AppData\Local\nvm\v22.14.0\node.exe`, Active: true, InPath: true, CanSwitch: true, SwitchHint: "nvm use 22.14.0"},
					{ID: "node:nvm:24.13.0", RuntimeID: "node", Version: "24.13.0", Label: "v24.13.0 (nvm)", Source: "nvm", RootDir: `C:\Users\demo\AppData\Local\nvm\v24.13.0`, BinDir: `C:\Users\demo\AppData\Local\nvm\v24.13.0`, Executable: `C:\Users\demo\AppData\Local\nvm\v24.13.0\node.exe`, Active: false, InPath: false, CanSwitch: true, CanUninstall: true, SwitchHint: "nvm use 24.13.0"},
					{ID: "node:nvm:20.19.0", RuntimeID: "node", Version: "20.19.0", Label: "v20.19.0 (nvm)", Source: "nvm", RootDir: `C:\Users\demo\AppData\Local\nvm\v20.19.0`, BinDir: `C:\Users\demo\AppData\Local\nvm\v20.19.0`, Executable: `C:\Users\demo\AppData\Local\nvm\v20.19.0\node.exe`, Active: false, InPath: false, CanSwitch: true, CanUninstall: true, SwitchHint: "nvm use 20.19.0"},
				},
			},
			{
				ID: "java", Name: "Java (JDK)", Category: "language", Manager: "JAVA_HOME + PATH",
				ActiveVersion: "17.0.16", ActivePath: `C:\Program Files\Java\jdk-17\bin\java.exe`,
				HomeEnvKey: "JAVA_HOME", HomeEnvValue: `C:\Program Files\Java\jdk-17`,
				SupportsRemote: true, CanDirectDownload: true, VerifyCmd: "java -version", DocsURL: "https://adoptium.net",
				Versions: []envmgr.RuntimeVersion{
					{ID: "java:17", RuntimeID: "java", Version: "17.0.16", Label: "JDK 17.0.16 · Oracle", Source: "system", RootDir: `C:\Program Files\Java\jdk-17`, BinDir: `C:\Program Files\Java\jdk-17\bin`, Executable: `C:\Program Files\Java\jdk-17\bin\java.exe`, Active: true, InPath: true, CanSwitch: true, SwitchHint: "Update JAVA_HOME & PATH"},
					{ID: "java:21", RuntimeID: "java", Version: "21.0.8", Label: "JDK 21.0.8 · Oracle", Source: "system", RootDir: `C:\Program Files\Java\jdk-21`, BinDir: `C:\Program Files\Java\jdk-21\bin`, Executable: `C:\Program Files\Java\jdk-21\bin\java.exe`, Active: false, InPath: false, CanSwitch: true, SwitchHint: "Update JAVA_HOME & PATH"},
				},
			},
			{
				ID: "python", Name: "Python", Category: "language", Manager: "uv + PATH",
				ActiveVersion: "3.12.8", ActivePath: `C:\Users\demo\AppData\Local\Programs\Python\Python312\python.exe`,
				SupportsRemote: true, VerifyCmd: "python --version && pip --version", DocsURL: "https://www.python.org/downloads/",
				Versions: []envmgr.RuntimeVersion{
					{ID: "py:312", RuntimeID: "python", Version: "3.12.8", Label: "Python 3.12.8 (official)", Source: "official", RootDir: `C:\Users\demo\AppData\Local\Programs\Python\Python312`, BinDir: `C:\Users\demo\AppData\Local\Programs\Python\Python312`, Executable: `C:\Users\demo\AppData\Local\Programs\Python\Python312\python.exe`, Active: true, InPath: true, CanSwitch: true, SwitchHint: "Promote Python & Scripts in PATH"},
					{ID: "py:314", RuntimeID: "python", Version: "3.14.0", Label: "Python 3.14.0 (official)", Source: "official", RootDir: `C:\Users\demo\AppData\Local\Programs\Python\Python314`, BinDir: `C:\Users\demo\AppData\Local\Programs\Python\Python314`, Executable: `C:\Users\demo\AppData\Local\Programs\Python\Python314\python.exe`, Active: false, InPath: true, CanSwitch: true, SwitchHint: "Promote Python & Scripts in PATH"},
				},
			},
			{
				ID: "go", Name: "Go", Category: "language", Manager: "GOROOT + Official DL",
				ActiveVersion: "1.27.3", ActivePath: `C:\Program Files\Go\bin\go.exe`,
				HomeEnvKey: "GOPATH", HomeEnvValue: `C:\Users\demo\go`,
				SupportsRemote: true, CanDirectDownload: true, VerifyCmd: "go version", DocsURL: "https://go.dev/dl/",
				Versions: []envmgr.RuntimeVersion{
					{ID: "go:127", RuntimeID: "go", Version: "1.27.3", Label: "go1.27.3 (system)", Source: "system", RootDir: `C:\Program Files\Go`, BinDir: `C:\Program Files\Go\bin`, Executable: `C:\Program Files\Go\bin\go.exe`, Active: true, InPath: true, CanSwitch: true, SwitchHint: "Update GOROOT & PATH"},
				},
			},
			{
				ID: "rust", Name: "Rust (rustup)", Category: "language", Manager: "rustup",
				ActiveVersion: "1.100.0 (stable)", ActivePath: `C:\Users\demo\.rustup\toolchains\stable-x86_64-pc-windows-msvc\bin\rustc.exe`,
				SupportsRemote: true, VerifyCmd: "rustc --version && cargo --version", DocsURL: "https://rustup.rs",
				Versions: []envmgr.RuntimeVersion{
					{ID: "rust:stable", RuntimeID: "rust", Version: "stable", Label: "stable-x86_64-pc-windows-msvc", Source: "rustup", RootDir: `C:\Users\demo\.rustup\toolchains\stable-x86_64-pc-windows-msvc`, BinDir: `C:\Users\demo\.rustup\toolchains\stable-x86_64-pc-windows-msvc\bin`, Executable: `C:\Users\demo\.rustup\toolchains\stable-x86_64-pc-windows-msvc\bin\rustc.exe`, Active: true, InPath: true, CanSwitch: true, SwitchHint: "rustup default stable-x86_64-pc-windows-msvc"},
					{ID: "rust:nightly", RuntimeID: "rust", Version: "nightly", Label: "nightly-x86_64-pc-windows-msvc", Source: "rustup", RootDir: `C:\Users\demo\.rustup\toolchains\nightly-x86_64-pc-windows-msvc`, BinDir: `C:\Users\demo\.rustup\toolchains\nightly-x86_64-pc-windows-msvc\bin`, Executable: `C:\Users\demo\.rustup\toolchains\nightly-x86_64-pc-windows-msvc\bin\rustc.exe`, Active: false, InPath: true, CanSwitch: true, CanUninstall: true, SwitchHint: "rustup default nightly-x86_64-pc-windows-msvc"},
				},
			},
		},
		WinEnv: func() envmgr.WinEnvState {
			userRaw := `C:\Users\demo\AppData\Local\Programs\Python\Python312;C:\Users\demo\AppData\Local\Programs\Python\Python314;C:\Users\demo\go\bin;C:\Users\demo\missing\old_sdk;C:\Users\demo\go\bin`
			machRaw := `C:\Windows\System32;C:\Program Files\Java\jdk-17\bin;C:\nvm4w\nodejs;C:\Program Files\Go\bin`
			items, invCnt, dupCnt := envmgr.BuildPathItems(machRaw, userRaw, nil, func(p string) bool {
				return !strings.Contains(strings.ToLower(p), "missing")
			})
			ps, _ := envmgr.BuildEnvRefreshScripts()
			return envmgr.WinEnvState{
				IsAdmin:        false,
				UserPathRaw:    userRaw,
				MachinePathRaw: machRaw,
				UserPathLen:    len(userRaw),
				MachinePathLen: len(machRaw),
				InvalidPathCnt: invCnt,
				DupPathCnt:     dupCnt,
				PowerShellSync: ps,
				Vars: []envmgr.EnvVarEntry{
					{Name: "GOPATH", Value: `C:\Users\demo\go`, Expanded: `C:\Users\demo\go`, Scope: envmgr.ScopeUser, RegType: "REG_SZ", IsPathLike: true, PathExists: true},
					{Name: "NVM_HOME", Value: `C:\Users\demo\AppData\Local\nvm`, Expanded: `C:\Users\demo\AppData\Local\nvm`, Scope: envmgr.ScopeUser, RegType: "REG_SZ", IsPathLike: true, PathExists: true},
					{Name: "JAVA_HOME", Value: `C:\Program Files\Java\jdk-17`, Expanded: `C:\Program Files\Java\jdk-17`, Scope: envmgr.ScopeMachine, RegType: "REG_SZ", IsPathLike: true, PathExists: true},
					{Name: "GEMINI_API_KEY", Value: "AIzaSyDemoKeyExample123456", Expanded: "AIzaSyDemoKeyExample123456", Scope: envmgr.ScopeMachine, RegType: "REG_SZ", IsSecret: true},
				},
				PathItems: items,
			}
		}(),
		Shadows: []envmgr.CommandShadow{
			{
				Command:     "python",
				ActivePath:  `C:\Users\demo\AppData\Local\Programs\Python\Python312\python.exe`,
				Candidates:  []string{`C:\Users\demo\AppData\Local\Programs\Python\Python312\python.exe`, `C:\Users\demo\AppData\Local\Programs\Python\Python314\python.exe`},
				HasConflict: true,
			},
			{
				Command:    "node",
				ActivePath: `C:\nvm4w\nodejs\node.exe`,
				Candidates: []string{`C:\nvm4w\nodejs\node.exe`},
			},
		},
		Mirrors: []envmgr.EcoMirrorStatus{
			{EcoID: "npm", Name: "npm / Node.js", CurrentURL: "https://registry.npmjs.org/", ConfigTarget: "npm config set registry", Available: true, Presets: envmgr.OrderedNpmRegistries()},
			{EcoID: "go", Name: "Go (GOPROXY)", CurrentURL: "https://goproxy.cn,direct", ConfigTarget: "go env -w GOPROXY", Available: true, Presets: envmgr.BuiltinGoProxyPresets},
			{EcoID: "pip", Name: "Python pip", CurrentURL: "https://pypi.tuna.tsinghua.edu.cn/simple", ConfigTarget: `C:\Users\demo\AppData\Roaming\pip\pip.ini`, Available: true, Presets: envmgr.BuiltinPipPresets},
			{EcoID: "uv", Name: "uv (UV_DEFAULT_INDEX)", CurrentURL: "", ConfigTarget: `HKCU\Environment\UV_DEFAULT_INDEX`, Available: true, Presets: envmgr.BuiltinPipPresets},
			{EcoID: "rustup", Name: "Rust (RUSTUP_DIST_SERVER)", CurrentURL: "https://rsproxy.cn", ConfigTarget: `HKCU\Environment\RUSTUP_DIST_SERVER`, Available: true, Presets: envmgr.BuiltinRustupPresets},
		},
	}

	m.ws.RemoteVersions[envRemoteCacheKey(winEnv.ID, "node")] = buildDemoRemoteVersions("node")
	m.ws.RemoteProgress[envRemoteCacheKey(winEnv.ID, "node")] = buildDemoRemoteFetchProgress("node", 3)
	m.ws.Snapshots = []envmgr.EnvSnapshotSummary{
		{Path: `C:\Users\demo\AppData\Roaming\agent_deck\snapshots\win_env_20261204_001000.envsnap.json`, FileName: "win_env_20261204_001000.envsnap.json", Timestamp: now.Add(-12 * time.Minute), Summary: "Switch Java (JDK) to 17.0.16", Scope: "machine"},
	}
	m.ws.CacheReports[winEnv.ID] = envmgr.EcoCacheReport{
		Env:        winEnv,
		TotalBytes: 23680000000,
		ElapsedMs:  412,
		ScannedAt:  now,
		Entries: []envmgr.EcoCacheEntry{
			{ID: "go_build", Name: "Go Build Cache", Ecosystem: "go", Path: `C:\Users\demo\AppData\Local\go-build`, Exists: true, SizeBytes: 14800000000, CleanCmd: "go clean -cache", CanDirectClean: true},
			{ID: "pnpm", Name: "pnpm Store", Ecosystem: "node", Path: `D:\.pnpm-store\v11`, Exists: true, SizeBytes: 3850000000, CleanCmd: "pnpm store prune", CanDirectClean: true},
			{ID: "go_mod", Name: "Go Module Cache", Ecosystem: "go", Path: `C:\Users\demo\go\pkg\mod`, Exists: true, SizeBytes: 2420000000, CleanCmd: "go clean -modcache", Caution: true, CanDirectClean: true},
			{ID: "pip", Name: "Python pip Cache", Ecosystem: "python", Path: `C:\Users\demo\AppData\Local\pip\cache`, Exists: true, SizeBytes: 1580000000, CleanCmd: "pip cache purge", CanDirectClean: true},
			{ID: "cargo", Name: "Cargo Registry Cache", Ecosystem: "rust", Path: `C:\Users\demo\.cargo\registry`, Exists: true, SizeBytes: 1030000000, CleanCmd: "clean ~/.cargo/registry/{cache,src}", CanDirectClean: true},
		},
	}
	m.ws.ProjectDirDraft = `D:\code\demo_workspace`
	if m.host != nil {
		m.host.UpdateConfig(func(cfg *appcfg.Config) {
			if len(cfg.EnvProjectDirs) == 0 {
				cfg.EnvProjectDirs = []string{`D:\code\demo_workspace`, `D:\code\agent_deck`}
			}
		})
	}
	node24Target := m.reports[winEnv.ID].RuntimeGroups[0].Versions[1]
	m.ws.ProjectPin = &envmgr.ProjectPinInspection{
		ProjectDir:    `D:\code\demo_workspace`,
		MismatchCount: 1,
		ScannedAt:     now,
		Files: []envmgr.ProjectVersionFile{
			{FileName: ".nvmrc", FilePath: `D:\code\demo_workspace\.nvmrc`, Kind: "nvmrc", RuntimeID: "node", RuntimeName: "Node.js", PinnedVersion: "v24.13.0", CurrentVersion: "22.14.0", Matched: false, CanSwitchLocal: true, LocalTarget: &node24Target},
			{FileName: ".python-version", FilePath: `D:\code\demo_workspace\.python-version`, Kind: "python_version", RuntimeID: "python", RuntimeName: "Python", PinnedVersion: "3.12", CurrentVersion: "3.12.8", Matched: true},
			{FileName: "go.mod", FilePath: `D:\code\demo_workspace\go.mod`, Kind: "go_mod", RuntimeID: "go", RuntimeName: "Go", PinnedVersion: "1.27", CurrentVersion: "1.27.3", Matched: true, ReadOnly: true},
		},
	}
	demoWinRep := m.reports[winEnv.ID]
	m.ws.StoreReports[winEnv.ID] = buildDemoDevStoreReport(winEnv, &demoWinRep, now)
	demoNpmRep := buildDemoGlobalNpmReport(winEnv, now)
	m.ws.GlobalPkgReports[globalPkgReportKey(winEnv.ID, "npm")] = demoNpmRep
	for _, pkg := range demoNpmRep.Packages {
		ik := globalPkgItemKey(winEnv.ID, "npm", pkg.Name)
		if pkg.Outdated && pkg.LatestVersion != "" {
			m.ws.GlobalPkgTargetVer[ik] = pkg.LatestVersion
			m.ws.GlobalPkgSelected[ik] = true
		} else {
			m.ws.GlobalPkgTargetVer[ik] = "latest"
		}
	}

	for _, env := range envs[1:] {
		if env.Kind != envscan.KindWSL {
			continue
		}
		m.reports[env.ID] = envmgr.EnvReport{
			Env:       env,
			ScannedAt: now,
			ElapsedMs: 246,
			OSArch:    "linux/x86_64",
			Shell:     "/bin/bash",
			Proxy: envmgr.ResolveProxyConfig(envmgr.ProxyConfig{
				EnvHTTPSProxy: "http://127.0.0.1:7897",
			}),
			NpmRegistry:     "https://registry.npmmirror.com/",
			NpmGlobalPrefix: "/home/demo/.npm-global",
			Tools: []envmgr.ToolInfo{
				{ID: "node", Name: "Node.js", Category: "runtime", Command: "node", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "22.12.0", Path: "/home/demo/.nvm/versions/node/v22.12.0/bin/node"},
				{ID: "npm", Name: "npm", Category: "pkgmgr", Command: "npm", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "10.9.0", Path: "/home/demo/.nvm/versions/node/v22.12.0/bin/npm"},
				{ID: "python", Name: "Python", Category: "runtime", Command: "python3", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "3.12.3", Path: "/usr/bin/python3"},
				{ID: "git", Name: "Git", Category: "dev", Command: "git", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "2.43.0", Path: "/usr/bin/git"},
			},
			AgentCLIs: []envmgr.ToolInfo{
				{ID: "cli:claude", AgentID: "claude", Name: "Claude Code", Category: "agent_cli", Command: "claude", Installed: true, InPath: true, Status: envmgr.ToolStatusOK, Version: "2.1.48", Path: "/home/demo/.local/bin/claude"},
				{ID: "cli:codex", AgentID: "codex", Name: "Codex CLI", Category: "agent_cli", Command: "codex", Installed: false, InPath: false, Status: envmgr.ToolStatusMissing},
			},
			PathDiags: []envmgr.PathDiagnostic{
				{ID: "local_bin", Label: i18n.T("t_env_path_preset_local_bin_label"), Dir: "/home/demo/.local/bin", ExistsOnDisk: true, InPath: true, Hint: i18n.T("t_env_path_preset_local_bin_hint")},
				{ID: "npm_prefix_bin", Label: i18n.T("t_env_path_preset_npm_prefix_bin_label"), Dir: "/home/demo/.npm-global/bin", ExistsOnDisk: true, InPath: true, Hint: i18n.T("t_env_path_preset_npm_prefix_bin_hint")},
			},
			PathEntries: []string{"/home/demo/.local/bin", "/home/demo/.npm-global/bin", "/usr/local/bin", "/usr/bin"},
			RuntimeGroups: []envmgr.RuntimeGroup{
				{
					ID: "node", Name: "Node.js", Category: "language", Manager: "nvm", ManagerPath: "/home/demo/.nvm/nvm.sh",
					ActiveVersion: "22.12.0", ActivePath: "/home/demo/.nvm/versions/node/v22.12.0/bin/node",
					SupportsRemote: true, VerifyCmd: "node -v && npm -v", DocsURL: "https://nodejs.org/en/download",
					Versions: []envmgr.RuntimeVersion{
						{ID: "wsl:node:nvm:22.12.0", RuntimeID: "node", Version: "22.12.0", Label: "v22.12.0 (nvm)", Source: "nvm", RootDir: "/home/demo/.nvm/versions/node/v22.12.0", BinDir: "/home/demo/.nvm/versions/node/v22.12.0/bin", Executable: "/home/demo/.nvm/versions/node/v22.12.0/bin/node", Active: true, InPath: true, CanSwitch: true, SwitchHint: "nvm alias default v22.12.0"},
					},
				},
			},
		}
	}
}

// RefreshDemoLocalizedData 实现 host.DemoLoader：语言热切换后刷新演示数据的本地化标签
func (m *Module) RefreshDemoLocalizedData() {
	for envID, rep := range m.reports {
		for i := range rep.PathDiags {
			pd := &rep.PathDiags[i]
			pd.Label = i18n.Lookup("t_env_path_preset_"+pd.ID+"_label", pd.Label)
			pd.Hint = i18n.Lookup("t_env_path_preset_"+pd.ID+"_hint", pd.Hint)
		}
		for i := range rep.Tools {
			if rep.Tools[i].ID == "git_bash" && strings.TrimSpace(rep.Tools[i].Detail) != "" {
				rep.Tools[i].Detail = i18n.T("t_env_demo_git_bash_ready")
			}
		}
		m.reports[envID] = rep
	}
	if m.doctor.Scanned && m.doctor.EnvID != "" {
		m.doctor.Scanned = false
	}
}

func buildDemoRemoteVersions(runtimeID string) []envmgr.RemoteVersion {
	switch runtimeID {
	case "node":
		return []envmgr.RemoteVersion{
			{RuntimeID: "node", Version: "24.13.0", Label: "v24.13.0 · Current", Channel: "current", ReleaseDate: "2026-11-18", InstallMethod: "nvm", InstallCmd: "nvm install 24.13.0", DownloadURL: "https://nodejs.org/dist/v24.13.0/node-v24.13.0-win-x64.zip", Installed: true},
			{RuntimeID: "node", Version: "22.14.0", Label: "v22.14.0 · LTS Jod", Channel: "lts", ReleaseDate: "2026-11-10", InstallMethod: "nvm", InstallCmd: "nvm install 22.14.0", DownloadURL: "https://nodejs.org/dist/v22.14.0/node-v22.14.0-win-x64.zip", Installed: true},
			{RuntimeID: "node", Version: "20.19.0", Label: "v20.19.0 · LTS Iron", Channel: "lts", ReleaseDate: "2026-10-20", InstallMethod: "nvm", InstallCmd: "nvm install 20.19.0", DownloadURL: "https://nodejs.org/dist/v20.19.0/node-v20.19.0-win-x64.zip"},
		}
	case "java":
		return []envmgr.RemoteVersion{
			{RuntimeID: "java", Version: "25", Label: "Eclipse Temurin JDK 25", Channel: "lts", InstallMethod: "direct_zip", DownloadURL: "https://api.adoptium.net/v3/binary/latest/25/ga/windows/x64/jdk/hotspot/normal/eclipse?project=jdk", InstallCmd: "winget install EclipseAdoptium.Temurin.25.JDK"},
			{RuntimeID: "java", Version: "21", Label: "Eclipse Temurin JDK 21", Channel: "lts", InstallMethod: "direct_zip", DownloadURL: "https://api.adoptium.net/v3/binary/latest/21/ga/windows/x64/jdk/hotspot/normal/eclipse?project=jdk", InstallCmd: "winget install EclipseAdoptium.Temurin.21.JDK", Installed: true},
			{RuntimeID: "java", Version: "17", Label: "Eclipse Temurin JDK 17", Channel: "lts", InstallMethod: "direct_zip", DownloadURL: "https://api.adoptium.net/v3/binary/latest/17/ga/windows/x64/jdk/hotspot/normal/eclipse?project=jdk", InstallCmd: "winget install EclipseAdoptium.Temurin.17.JDK", Installed: true},
		}
	case "go":
		return []envmgr.RemoteVersion{
			{RuntimeID: "go", Version: "1.27.4", Label: "Go 1.27.4", Channel: "stable", InstallMethod: "direct_zip", DownloadURL: "https://go.dev/dl/go1.27.4.windows-amd64.zip", InstallCmd: "winget install GoLang.Go", Installed: true},
			{RuntimeID: "go", Version: "1.26.2", Label: "Go 1.26.2", Channel: "stable", InstallMethod: "direct_zip", DownloadURL: "https://go.dev/dl/go1.26.2.windows-amd64.zip", InstallCmd: "winget install GoLang.Go"},
		}
	case "python":
		return []envmgr.RemoteVersion{
			{RuntimeID: "python", Version: "3.14", Label: "Python 3.14", Channel: "current", InstallMethod: "uv", InstallCmd: "uv python install 3.14"},
			{RuntimeID: "python", Version: "3.13", Label: "Python 3.13", Channel: "stable", InstallMethod: "uv", InstallCmd: "uv python install 3.13"},
			{RuntimeID: "python", Version: "3.12", Label: "Python 3.12", Channel: "lts", InstallMethod: "uv", InstallCmd: "uv python install 3.12", Installed: true},
		}
	case "rust":
		return []envmgr.RemoteVersion{
			{RuntimeID: "rust", Version: "stable", Label: "Rust stable", Channel: "stable", InstallMethod: "rustup", InstallCmd: "rustup toolchain install stable", Installed: true},
			{RuntimeID: "rust", Version: "nightly", Label: "Rust nightly", Channel: "nightly", InstallMethod: "rustup", InstallCmd: "rustup toolchain install nightly"},
		}
	default:
		return nil
	}
}

func buildDemoRemoteFetchProgress(runtimeID string, count int) envmgr.RemoteFetchProgress {
	cmd := "GET official release catalog"
	switch runtimeID {
	case "node":
		cmd = "nvm ls available  +  GET https://npmmirror.com/mirrors/node/index.json"
	case "java":
		cmd = "GET https://api.adoptium.net/v3/info/available_releases"
	case "go":
		cmd = "GET https://golang.google.cn/dl/?mode=json&include=all"
	case "python":
		cmd = "uv python list"
	case "rust":
		cmd = "rustup toolchain channels"
	}
	return envmgr.RemoteFetchProgress{
		RuntimeID: runtimeID,
		Active:    false,
		Command:   cmd,
		BytesRead: 492300,
		SpeedBps:  418200,
		ElapsedMs: 1180,
		ResultCnt: count,
	}
}

func buildDemoDevStoreReport(env envscan.Environment, _ *envmgr.EnvReport, now time.Time) envmgr.DevStoreReport {
	catalog := envmgr.DevStoreCatalog()
	demoInstalled := map[string]struct{ ver, path string }{
		"nvm_windows": {ver: "1.2.2", path: `C:\Users\demo\AppData\Local\nvm\nvm.exe`},
		"node":        {ver: "22.14.0", path: `C:\nvm4w\nodejs\node.exe`},
		"python":      {ver: "3.12.8", path: `C:\Users\demo\AppData\Local\Programs\Python\Python312\python.exe`},
		"go":          {ver: "1.27.3", path: `C:\Program Files\Go\bin\go.exe`},
		"rustup":      {ver: "1.29.3", path: `C:\Users\demo\.cargo\bin\rustup.exe`},
		"java":        {ver: "17.0.16", path: `C:\Program Files\Java\jdk-17\bin\java.exe`},
		"bun":         {ver: "1.2.4", path: `C:\Users\demo\.bun\bin\bun.exe`},
		"pnpm":        {ver: "10.6.1", path: `C:\Users\demo\AppData\Local\pnpm\pnpm.exe`},
		"vscode":      {ver: "1.97.0", path: `C:\Users\demo\AppData\Local\Programs\Microsoft VS Code\Code.exe`},
		"cursor":      {ver: "0.48.2", path: `C:\Users\demo\AppData\Local\Programs\cursor\Cursor.exe`},
		"git":         {ver: "2.48.1", path: `C:\Program Files\Git\cmd\git.exe`},
		"gh":          {ver: "2.67.0", path: `C:\Program Files\GitHub CLI\gh.exe`},
		"pwsh":        {ver: "7.5.0", path: `C:\Program Files\PowerShell\7\pwsh.exe`},
		"wt":          {ver: "1.22.1", path: `C:\Users\demo\AppData\Local\Microsoft\WindowsApps\wt.exe`},
		"ripgrep":     {ver: "14.1.1", path: `C:\Users\demo\AppData\Local\Microsoft\WinGet\Links\rg.exe`},
		"docker":      {ver: "27.5.1", path: `C:\Program Files\Docker\Docker\resources\bin\docker.exe`},
		"claude_code": {ver: "2.1.48", path: `C:\Users\demo\.local\bin\claude.exe`},
		"codex_cli":   {ver: "0.34.0", path: `C:\Users\demo\AppData\Roaming\npm\codex.cmd`},
		"gemini_cli":  {ver: "0.18.2", path: `C:\Users\demo\AppData\Roaming\npm\gemini.cmd`},
	}
	demoUpdates := map[string]string{
		"git":    "2.49.0",
		"vscode": "1.98.2",
	}
	items := make([]envmgr.DevStoreStatus, 0, len(catalog))
	instCnt, updCnt := 0, 0
	for _, it := range catalog {
		st := envmgr.DevStoreStatus{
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
		if d, ok := demoInstalled[it.ID]; ok {
			st.Installed = true
			st.Version = d.ver
			st.InstallPath = d.path
			st.Source = "tool"
			instCnt++
			if av, hasUpd := demoUpdates[it.ID]; hasUpd {
				st.HasUpdate = true
				st.AvailableVer = av
				updCnt++
			}
		}
		items = append(items, st)
	}
	return envmgr.DevStoreReport{
		Env:           env,
		Items:         items,
		InstalledCnt:  instCnt,
		UpdatableCnt:  updCnt,
		CheckedUpdate: true,
		UpdateCmd:     "winget upgrade --disable-interactivity",
		ElapsedMs:     24,
		ScannedAt:     now,
	}
}

func buildDemoPkgVersionOptions(pkgName string) []envmgr.GlobalPackageVersionOption {
	switch pkgName {
	case "@openai/codex":
		return []envmgr.GlobalPackageVersionOption{
			{Value: "0.175.0", Label: "latest (0.175.0)", IsTag: true},
			{Value: "0.176.0-alpha.1", Label: "next (0.176.0-alpha.1)", IsTag: true},
			{Value: "0.174.0", Label: "0.174.0"},
			{Value: "0.172.0", Label: "0.172.0"},
			{Value: "0.170.0", Label: "0.170.0"},
		}
	default:
		return []envmgr.GlobalPackageVersionOption{
			{Value: "latest", Label: "latest", IsTag: true},
			{Value: "2.0.0", Label: "2.0.0"},
			{Value: "1.9.5", Label: "1.9.5"},
			{Value: "1.8.0", Label: "1.8.0"},
		}
	}
}

func buildDemoGlobalNpmReport(env envscan.Environment, now time.Time) envmgr.GlobalPackagesReport {
	return envmgr.GlobalPackagesReport{
		Env:           env,
		RuntimeID:     "node",
		ManagerID:     "npm",
		ListCmd:       "npm list -g --depth=0 --json",
		OutdatedCmd:   "npm outdated -g --json",
		CheckedUpdate: true,
		OutdatedCount: 3,
		ElapsedMs:     186,
		ScannedAt:     now,
		Packages: []envmgr.GlobalPackage{
			{Name: "@openai/codex", Version: "0.172.0", LatestVersion: "0.175.0", Outdated: true, ManagerID: "npm", Homepage: "https://www.npmjs.com/package/@openai/codex"},
			{Name: "@google/gemini-cli", Version: "0.71.1", LatestVersion: "0.73.0", Outdated: true, ManagerID: "npm", Homepage: "https://www.npmjs.com/package/@google/gemini-cli"},
			{Name: "pnpm", Version: "10.6.1", LatestVersion: "10.9.0", Outdated: true, ManagerID: "npm", Homepage: "https://www.npmjs.com/package/pnpm"},
			{Name: "typescript", Version: "5.8.2", LatestVersion: "5.8.2", Outdated: false, ManagerID: "npm", Homepage: "https://www.npmjs.com/package/typescript"},
			{Name: "tsx", Version: "4.19.3", LatestVersion: "4.19.3", Outdated: false, ManagerID: "npm", Homepage: "https://www.npmjs.com/package/tsx"},
		},
	}
}
