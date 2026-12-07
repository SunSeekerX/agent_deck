//go:build windows

package envmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/agents"
	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"
)

var (
	user32EnvDLL            = windows.NewLazySystemDLL("user32.dll")
	procSendMessageTimeoutW = user32EnvDLL.NewProc("SendMessageTimeoutW")
)

const (
	hwndBroadcast    = 0xFFFF
	wmSettingChange  = 0x001A
	smtoAbortIfHung  = 0x0002
)

// DetectProxyConfig 读取当前 Windows 进程环境变量与系统注册表代理配置（纯 Go 零子进程）
func DetectProxyConfig() ProxyConfig {
	cfg := ProxyConfig{
		EnvHTTPProxy:  firstNonEmptyStr(os.Getenv("HTTP_PROXY"), os.Getenv("http_proxy")),
		EnvHTTPSProxy: firstNonEmptyStr(os.Getenv("HTTPS_PROXY"), os.Getenv("https_proxy")),
		EnvAllProxy:   firstNonEmptyStr(os.Getenv("ALL_PROXY"), os.Getenv("all_proxy")),
		EnvNoProxy:    firstNonEmptyStr(os.Getenv("NO_PROXY"), os.Getenv("no_proxy")),
	}

	k, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, winreg.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		if enabled, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
			cfg.SysProxyEnabled = enabled != 0
		}
		if srv, _, err := k.GetStringValue("ProxyServer"); err == nil {
			cfg.SysProxyServer = strings.TrimSpace(srv)
		}
		if ov, _, err := k.GetStringValue("ProxyOverride"); err == nil {
			cfg.SysProxyOverride = strings.TrimSpace(ov)
		}
		if pac, _, err := k.GetStringValue("AutoConfigURL"); err == nil {
			cfg.SysAutoConfigURL = strings.TrimSpace(pac)
		}
	}
	return ResolveProxyConfig(cfg)
}

// ScanEnvironment 对目标环境（Windows 本机或 WSL 发行版）执行有界并发运行时、CLI、代理与 PATH 体检
func ScanEnvironment(ctx context.Context, env envscan.Environment) EnvReport {
	return ScanEnvironmentWithOptions(ctx, env, ScanOptions{})
}

// ScanEnvironmentWithOptions 执行带扩展扫描选项（自定义扫描目录、多版本、Windows 环境变量与镜像源）的完整环境体检
func ScanEnvironmentWithOptions(ctx context.Context, env envscan.Environment, opts ScanOptions) EnvReport {
	start := time.Now()
	if env.Kind == envscan.KindWSL {
		return scanWSLEnvironment(ctx, env, start)
	}
	return scanWindowsEnvironment(ctx, env, start, opts)
}

func scanWindowsEnvironment(ctx context.Context, env envscan.Environment, start time.Time, opts ScanOptions) EnvReport {
	InvalidateToolVersionCache()
	ctx = withToolVersionCache(ctx)
	winEnv := ReadWinEnvState()
	report := EnvReport{
		Env:       env,
		ScannedAt: time.Now(),
		OSArch:    runtime.GOOS + "/" + runtime.GOARCH,
		Proxy:     DetectProxyConfig(),
		WinEnv:    winEnv,
	}

	// 读取最新合并 PATH（优先组合用户注册表 + 进程 PATH，准确反映刚写入的更改）
	pathEntries := collectWindowsPathEntries()
	report.PathEntries = pathEntries

	if _, err := exec.LookPath("pwsh.exe"); err == nil {
		report.Shell = "PowerShell 7 (pwsh.exe)"
	} else {
		report.Shell = "Windows PowerShell (powershell.exe)"
	}

	// 预先在微秒级无子进程读取 npm registry / prefix，使全部探测可收敛为单趟并发 DAG
	_, npmLookErr := exec.LookPath("npm")
	npmLikelyInstalled := npmLookErr == nil || findWindowsFallbackToolPath(env, "npm") != ""
	npmRegFast := ""
	npmPrefixFast := ""
	if npmLikelyInstalled {
		npmRegFast = readNpmRegistryFast(env)
		npmPrefixFast = resolveNpmGlobalPrefixFast(env)
	}

	// 单趟并发 DAG：核心运行时 + 多版本深度发现 + PATH 命令遮蔽 + 全部 Agent CLI + 多生态镜像源同时执行
	// （重叠二进制版本探测由 probeBinaryVersionCached 的 (path, mtime, size) 缓存与 singleflight 自动合并）
	tools := make([]ToolInfo, len(coreToolSpecs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 10)
	for i, ts := range coreToolSpecs {
		wg.Add(1)
		go func(idx int, spec toolSpec) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			tools[idx] = probeWindowsTool(ctx, env, spec)
		}(i, ts)
	}

	var runtimeGroups []RuntimeGroup
	var shadows []CommandShadow
	var mirrors []EcoMirrorStatus
	wg.Add(3)
	go func() {
		defer wg.Done()
		runtimeGroups = DiscoverRuntimeGroups(ctx, env, winEnv, opts.ExtraScanDirs)
	}()
	go func() {
		defer wg.Done()
		shadows = ScanCommandShadows(winEnv)
	}()
	go func() {
		defer wg.Done()
		mirrors = ProbeEcoMirrors(ctx, env, winEnv, npmRegFast)
	}()

	catalog := registry.Catalog()
	cliSpecs := make([]registry.AgentSpec, 0, len(catalog))
	for _, sp := range catalog {
		if strings.TrimSpace(sp.CLICommand) != "" {
			cliSpecs = append(cliSpecs, sp)
		}
	}
	agentCLIs := make([]ToolInfo, len(cliSpecs))
	for i, sp := range cliSpecs {
		wg.Add(1)
		go func(idx int, spec registry.AgentSpec) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			agentCLIs[idx] = probeWindowsAgentCLI(ctx, env, spec, npmPrefixFast)
		}(i, sp)
	}

	wg.Wait()
	report.Tools = tools
	report.RuntimeGroups = runtimeGroups
	report.Shadows = shadows
	report.Mirrors = mirrors

	// 若 npm 已安装但静态配置未解析到 registry 或全局 prefix，再按需兜底调用 npm CLI
	npmFound := false
	for _, t := range tools {
		if t.ID == "npm" && t.Installed {
			npmFound = true
			break
		}
	}
	if npmFound {
		report.NpmRegistry = npmRegFast
		report.NpmGlobalPrefix = npmPrefixFast
		var npmWG sync.WaitGroup
		if report.NpmRegistry == "" {
			npmWG.Add(1)
			go func() {
				defer npmWG.Done()
				if out, err := runHiddenCommand(ctx, 2500*time.Millisecond, "npm", "config", "get", "registry"); err == nil {
					line := strings.TrimSpace(firstLine(out))
					if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
						report.NpmRegistry = line
					}
				}
			}()
		}
		if report.NpmGlobalPrefix == "" {
			npmWG.Add(1)
			go func() {
				defer npmWG.Done()
				if out, err := runHiddenCommand(ctx, 2500*time.Millisecond, "npm", "prefix", "-g"); err == nil {
					report.NpmGlobalPrefix = strings.TrimSpace(firstLine(out))
				}
			}()
		}
		npmWG.Wait()
		if report.NpmRegistry != "" && npmRegFast == "" {
			for i := range report.Mirrors {
				if report.Mirrors[i].EcoID == "npm" && report.Mirrors[i].CurrentURL == "" {
					report.Mirrors[i].CurrentURL = report.NpmRegistry
					report.Mirrors[i].Available = true
				}
			}
		}
		if report.NpmGlobalPrefix != "" && npmPrefixFast == "" {
			for i, sp := range cliSpecs {
				if !agentCLIs[i].Installed {
					agentCLIs[i] = probeWindowsAgentCLI(ctx, env, sp, report.NpmGlobalPrefix)
				}
			}
		}
	}
	report.AgentCLIs = agentCLIs

	report.PathDiags = buildWindowsPathDiagnostics(env, pathEntries, report.NpmGlobalPrefix)
	report.ElapsedMs = time.Since(start).Milliseconds()
	return report
}

func scanWSLEnvironment(ctx context.Context, env envscan.Environment, start time.Time) EnvReport {
	catalog := registry.Catalog()
	script := buildWSLProbeScript(catalog)
	out, err := runWSLCommandCross(ctx, 15*time.Second, env, script)
	completed := err == nil && strings.Contains(out, "META|DONE|1")
	report := parseWSLProbeOutputWithState(env, out, catalog, !completed)
	report.ScannedAt = time.Now()
	report.ElapsedMs = time.Since(start).Milliseconds()
	if err != nil {
		report.ScanError = i18n.Tf("t_envmgr_err_wsl_probe_failed", i18n.Args{"err": err.Error()})
	} else if !completed {
		report.ScanError = i18n.Tf("t_envmgr_err_wsl_probe_failed", i18n.Args{"err": "incomplete WSL probe output (missing completion sentinel)"})
	}
	return report
}

func probeWindowsTool(ctx context.Context, env envscan.Environment, spec toolSpec) ToolInfo {
	ti := ToolInfo{
		ID:             spec.ID,
		Name:           spec.Name,
		Category:       spec.Category,
		Command:        spec.Commands[0],
		Status:         ToolStatusMissing,
		InstallCmdWin:  spec.InstallCmdWin,
		InstallCmdUnix: spec.InstallCmdUnix,
		DownloadURL:    spec.DownloadURL,
	}

	// Git Bash 专项探测：避开 System32\bash.exe (WSL)，精准识别 Git for Windows 的 bash.exe
	if spec.ID == "git_bash" {
		if bashPath, inPath := findGitBashPath(env); bashPath != "" {
			ti.Installed = true
			ti.InPath = inPath
			ti.Path = bashPath
			ti.Status = ToolStatusOK
			if out, ver, err := probeBinaryVersionCached(ctx, 2*time.Second, bashPath, "--version"); err == nil || strings.TrimSpace(out) != "" {
				ti.RawVersion = strings.TrimSpace(firstLine(out))
				if ver != "" {
					ti.Version = ver
				} else {
					ti.Version = ExtractVersion(out)
				}
			}
			ti.Detail = i18n.T("t_envmgr_tool_git_bash_ready")
		}
		return ti
	}

	// Windows Terminal 避免跑 --version 弹窗或耗时，仅检查可执行定位
	if spec.ID == "wt" {
		if p, err := exec.LookPath("wt.exe"); err == nil {
			ti.Installed = true
			ti.InPath = true
			ti.Path = p
			ti.Status = ToolStatusOK
			ti.Detail = i18n.T("t_envmgr_tool_wt_ready")
		}
		return ti
	}

	// 1. 先按 PATH 查找
	var exePath string
	inPath := false
	for _, cmdName := range spec.Commands {
		if p, err := exec.LookPath(cmdName); err == nil {
			// 过滤 Windows Store Python 占位符
			if spec.ID == "python" && isWindowsStoreAlias(p) {
				out, verr := runHiddenCommand(ctx, 2*time.Second, p, "--version")
				if verr != nil || ExtractVersion(out) == "" {
					continue
				}
			}
			exePath = p
			inPath = true
			ti.Command = cmdName
			break
		}
	}

	// 2. 若 PATH 未命中，检查常见默认安装目录（标记为已安装但未入 PATH）
	if exePath == "" {
		if fallback := findWindowsFallbackToolPath(env, spec.ID); fallback != "" {
			exePath = fallback
			inPath = false
		}
	}

	if exePath == "" {
		return ti
	}

	ti.Installed = true
	ti.InPath = inPath
	ti.Path = exePath
	if inPath {
		ti.Status = ToolStatusOK
	} else {
		ti.Status = ToolStatusWarn
		ti.Detail = i18n.T("t_envmgr_tool_not_in_path")
	}

	if len(spec.VersionArgs) > 0 {
		out, ver, err := probeBinaryVersionCached(ctx, 2500*time.Millisecond, exePath, spec.VersionArgs...)
		if err == nil || strings.TrimSpace(out) != "" {
			ti.RawVersion = strings.TrimSpace(firstLine(out))
			if ver != "" {
				ti.Version = ver
			} else {
				ti.Version = ExtractVersion(out)
			}
		}
	}
	return ti
}

func probeWindowsAgentCLI(ctx context.Context, env envscan.Environment, spec registry.AgentSpec, npmPrefix string) ToolInfo {
	cmd := strings.TrimSpace(spec.CLICommand)
	ti := ToolInfo{
		ID:          "cli:" + spec.ID,
		AgentID:     spec.ID,
		Name:        spec.Name,
		Category:    "agent_cli",
		Command:     cmd,
		Status:      ToolStatusMissing,
		DownloadURL: spec.Homepage,
	}

	exePath := ""
	inPath := false
	if p, err := exec.LookPath(cmd); err == nil {
		exePath = p
		inPath = true
	} else {
		// 检查 npm 全局目录、~/.local/bin、~/.cargo/bin、scoop shims
		candidates := buildWindowsCLIFallbackDirs(env, npmPrefix)
		exts := []string{".exe", ".cmd", ".bat", ".ps1", ""}
		for _, dir := range candidates {
			if dir == "" {
				continue
			}
			for _, ext := range exts {
				cand := filepath.Join(dir, cmd+ext)
				if info, err := os.Stat(cand); err == nil && !info.IsDir() {
					exePath = cand
					inPath = false
					break
				}
			}
			if exePath != "" {
				break
			}
		}
	}

	if exePath == "" {
		return ti
	}

	ti.Installed = true
	ti.InPath = inPath
	ti.Path = exePath
	if inPath {
		ti.Status = ToolStatusOK
	} else {
		ti.Status = ToolStatusWarn
		ti.Detail = i18n.T("t_envmgr_cli_not_in_path")
	}

	// 跳过纯 GUI 启动器避免拉起窗口（cursor/zed 有时拉起编辑器）
	if spec.ID != "cursor" && spec.ID != "zed" {
		if out, ver, err := probeBinaryVersionCached(ctx, 2200*time.Millisecond, exePath, "--version"); err == nil || strings.TrimSpace(out) != "" {
			ti.RawVersion = strings.TrimSpace(firstLine(out))
			if ver != "" {
				ti.Version = ver
			} else {
				ti.Version = ExtractVersion(out)
			}
		}
	}
	return ti
}

func findGitBashPath(env envscan.Environment) (string, bool) {
	candidates := []string{
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
		`C:\Program Files (x86)\Git\bin\bash.exe`,
	}
	if env.LocalAppDataDir != "" {
		candidates = append(candidates,
			filepath.Join(env.LocalAppDataDir, "Programs", "Git", "bin", "bash.exe"),
			filepath.Join(env.LocalAppDataDir, "Programs", "Git", "usr", "bin", "bash.exe"),
		)
	}
	if gitPath, err := exec.LookPath("git.exe"); err == nil {
		gitRoot := filepath.Dir(filepath.Dir(gitPath))
		candidates = append([]string{
			filepath.Join(gitRoot, "bin", "bash.exe"),
			filepath.Join(gitRoot, "usr", "bin", "bash.exe"),
		}, candidates...)
	}
	if env.HomeDir != "" {
		candidates = append(candidates,
			filepath.Join(env.HomeDir, "scoop", "apps", "git", "current", "bin", "bash.exe"),
		)
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			// Git Bash 只要存在于标准安装位置即可被 Claude Code 直接发现（不强依赖 bash.exe 在系统 PATH 首位）
			return cand, true
		}
	}
	return "", false
}

func findWindowsFallbackToolPath(env envscan.Environment, toolID string) string {
	var candidates []string
	home := env.HomeDir
	local := env.LocalAppDataDir
	appData := env.AppDataDir
	switch toolID {
	case "node":
		candidates = []string{
			`C:\Program Files\nodejs\node.exe`,
			filepath.Join(home, "scoop", "shims", "node.exe"),
			filepath.Join(local, "fnm_multishells", "node.exe"),
		}
	case "npm":
		candidates = []string{
			`C:\Program Files\nodejs\npm.cmd`,
			filepath.Join(home, "scoop", "shims", "npm.cmd"),
		}
	case "pnpm":
		candidates = []string{
			filepath.Join(local, "pnpm", "pnpm.exe"),
			filepath.Join(appData, "npm", "pnpm.cmd"),
		}
	case "bun":
		candidates = []string{filepath.Join(home, ".bun", "bin", "bun.exe")}
	case "uv":
		candidates = []string{
			filepath.Join(home, ".local", "bin", "uv.exe"),
			filepath.Join(home, ".cargo", "bin", "uv.exe"),
		}
	case "pipx":
		candidates = []string{filepath.Join(home, ".local", "bin", "pipx.exe")}
	case "git":
		candidates = []string{
			`C:\Program Files\Git\cmd\git.exe`,
			filepath.Join(local, "Programs", "Git", "cmd", "git.exe"),
		}
	case "cargo":
		candidates = []string{filepath.Join(home, ".cargo", "bin", "cargo.exe")}
	case "rustc":
		candidates = []string{filepath.Join(home, ".cargo", "bin", "rustc.exe")}
	case "go":
		candidates = []string{`C:\Program Files\Go\bin\go.exe`}
	case "scoop":
		candidates = []string{filepath.Join(home, "scoop", "shims", "scoop.cmd")}
	}
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func buildWindowsCLIFallbackDirs(env envscan.Environment, npmPrefix string) []string {
	dirs := []string{}
	if npmPrefix != "" {
		dirs = append(dirs, npmPrefix)
	}
	if env.AppDataDir != "" {
		dirs = append(dirs, filepath.Join(env.AppDataDir, "npm"))
	}
	if env.HomeDir != "" {
		dirs = append(dirs,
			filepath.Join(env.HomeDir, ".local", "bin"),
			filepath.Join(env.HomeDir, ".cargo", "bin"),
			filepath.Join(env.HomeDir, ".bun", "bin"),
			filepath.Join(env.HomeDir, "scoop", "shims"),
		)
	}
	if env.LocalAppDataDir != "" {
		dirs = append(dirs, filepath.Join(env.LocalAppDataDir, "pnpm"))
	}
	return dirs
}

func buildWindowsPathDiagnostics(env envscan.Environment, pathEntries []string, npmPrefix string) []PathDiagnostic {
	inPathMap := map[string]bool{}
	for _, p := range pathEntries {
		norm := normalizeWinDir(p)
		if norm != "" {
			inPathMap[norm] = true
		}
	}

	type cand struct {
		id    string
		label string
		dir   string
		hint  string
	}
	cands := []cand{}
	npmDir := npmPrefix
	if npmDir == "" && env.AppDataDir != "" {
		npmDir = filepath.Join(env.AppDataDir, "npm")
	}
	if npmDir != "" {
		cands = append(cands, cand{
			id:    "win_npm",
			label: i18n.Lookup("t_envmgr_path_win_npm_label", "npm Global CLI Directory"),
			dir:   npmDir,
			hint:  i18n.Lookup("t_envmgr_path_win_npm_hint", "Directory for npm global CLIs such as Codex, Gemini, OpenCode, and Copilot"),
		})
	}
	if env.HomeDir != "" {
		cands = append(cands,
			cand{
				id:    "win_local_bin",
				label: i18n.Lookup("t_envmgr_path_win_local_bin_label", "User Local CLI Directory (~\\.local\\bin)"),
				dir:   filepath.Join(env.HomeDir, ".local", "bin"),
				hint:  i18n.Lookup("t_envmgr_path_win_local_bin_hint", "Common directory for Claude Code native installer, uv, Aider, and pipx"),
			},
			cand{
				id:    "win_cargo_bin",
				label: i18n.Lookup("t_envmgr_path_win_cargo_bin_label", "Cargo Bin Directory (~\\.cargo\\bin)"),
				dir:   filepath.Join(env.HomeDir, ".cargo", "bin"),
				hint:  i18n.Lookup("t_envmgr_path_win_cargo_bin_hint", "Rust and Cargo toolchain executables directory"),
			},
			cand{
				id:    "win_bun_bin",
				label: i18n.Lookup("t_envmgr_path_win_bun_bin_label", "Bun Global Directory (~\\.bun\\bin)"),
				dir:   filepath.Join(env.HomeDir, ".bun", "bin"),
				hint:  i18n.Lookup("t_envmgr_path_win_bun_bin_hint", "Bun runtime and globally installed CLIs directory"),
			},
			cand{
				id:    "win_scoop_shims",
				label: i18n.Lookup("t_envmgr_path_win_scoop_shims_label", "Scoop Shims Directory"),
				dir:   filepath.Join(env.HomeDir, "scoop", "shims"),
				hint:  i18n.Lookup("t_envmgr_path_win_scoop_shims_hint", "Unified shim entry directory for Scoop tools"),
			},
		)
	}
	cands = append(cands,
		cand{
			id:    "win_nodejs",
			label: i18n.Lookup("t_envmgr_path_win_nodejs_label", "Node.js Install Directory"),
			dir:   `C:\Program Files\nodejs`,
			hint:  i18n.Lookup("t_envmgr_path_win_nodejs_hint", "Node.js and npm main installation directory"),
		},
		cand{
			id:    "win_git_cmd",
			label: i18n.Lookup("t_envmgr_path_win_git_cmd_label", "Git Command Directory"),
			dir:   `C:\Program Files\Git\cmd`,
			hint:  i18n.Lookup("t_envmgr_path_win_git_cmd_hint", "Global git.exe command directory"),
		},
	)

	seen := map[string]bool{}
	out := make([]PathDiagnostic, 0, len(cands))
	for _, c := range cands {
		norm := normalizeWinDir(c.dir)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		info, err := os.Stat(c.dir)
		exists := err == nil && info.IsDir()
		inPath := inPathMap[norm]
		out = append(out, PathDiagnostic{
			ID:           c.id,
			Label:        c.label,
			Dir:          filepath.Clean(c.dir),
			ExistsOnDisk: exists,
			InPath:       inPath,
			CanAutoFix:   exists && !inPath,
			Hint:         c.hint,
		})
	}
	return out
}

func collectWindowsPathEntries() []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		for _, seg := range strings.Split(raw, ";") {
			s := strings.TrimSpace(seg)
			if s == "" {
				continue
			}
			expanded := expandWinEnvVars(s)
			norm := normalizeWinDir(expanded)
			if norm == "" || seen[norm] {
				continue
			}
			seen[norm] = true
			out = append(out, filepath.Clean(expanded))
		}
	}
	add(os.Getenv("PATH"))
	if k, err := winreg.OpenKey(winreg.CURRENT_USER, `Environment`, winreg.QUERY_VALUE); err == nil {
		if userPath, _, err := k.GetStringValue("Path"); err == nil {
			add(userPath)
		}
		_ = k.Close()
	}
	return out
}

// AppendUserPathWithBackup 在创建时间戳快照备份后，安全将指定目录追加到 Windows 当前用户 PATH 并广播刷新
func AppendUserPathWithBackup(dir, snapDir string) (PathUpdateResult, error) {
	cleanDir := filepath.Clean(strings.TrimSpace(dir))
	if cleanDir == "" || cleanDir == "." {
		return PathUpdateResult{}, i18n.NewError("t_err_envmgr_path_empty", "Directory path cannot be empty", nil, nil)
	}
	info, err := os.Stat(cleanDir)
	if err != nil || !info.IsDir() {
		return PathUpdateResult{}, i18n.NewError("t_err_envmgr_dir_not_found", "Target directory does not exist: {dir}", i18n.Args{"dir": cleanDir}, nil)
	}

	k, _, err := winreg.CreateKey(winreg.CURRENT_USER, `Environment`, winreg.QUERY_VALUE|winreg.SET_VALUE)
	if err != nil {
		return PathUpdateResult{}, i18n.NewError("t_err_envmgr_open_env_reg", "Failed to open HKCU\\Environment registry key", nil, err)
	}
	defer k.Close()

	before, valType, err := k.GetStringValue("Path")
	if err != nil {
		before = ""
		valType = winreg.EXPAND_SZ
	}

	targetNorm := normalizeWinDir(cleanDir)
	existing := make([]string, 0, 16)
	for _, seg := range strings.Split(before, ";") {
		s := strings.TrimSpace(seg)
		if s == "" {
			continue
		}
		if normalizeWinDir(expandWinEnvVars(s)) == targetNorm {
			return PathUpdateResult{
				Dir:        cleanDir,
				BeforePath: before,
				AfterPath:  before,
				Changed:    false,
			}, nil
		}
		existing = append(existing, s)
	}

	after := strings.Join(append(existing, cleanDir), ";")
	res := PathUpdateResult{
		Dir:        cleanDir,
		BeforePath: before,
		AfterPath:  after,
		Changed:    true,
	}

	// 写入前强制留档备份快照：备份失败则严禁修改真实 Windows 注册表
	backupPath, berr := writeUserPathBackupSnapshot(snapDir, cleanDir, before, after, valType)
	if berr != nil {
		return PathUpdateResult{
			Dir:        cleanDir,
			BeforePath: before,
			AfterPath:  before,
			Changed:    false,
		}, berr
	}
	res.BackupPath = backupPath

	if valType == winreg.EXPAND_SZ {
		err = k.SetExpandStringValue("Path", after)
	} else {
		err = k.SetStringValue("Path", after)
	}
	if err != nil {
		return res, i18n.NewError("t_err_envmgr_write_user_path", "Failed to write user PATH", nil, err)
	}

	// 同步当前进程 PATH 并广播 WM_SETTINGCHANGE 通知新开终端生效
	curProcPath := os.Getenv("PATH")
	if !strings.Contains(strings.ToLower(curProcPath), targetNorm) {
		_ = os.Setenv("PATH", curProcPath+";"+cleanDir)
	}
	broadcastEnvironmentChange()
	return res, nil
}

var (
	envBroadcastMu      sync.Mutex
	envBroadcastRunning bool
	envBroadcastPending bool
)

func broadcastEnvironmentChange() {
	envBroadcastMu.Lock()
	if envBroadcastRunning {
		envBroadcastPending = true
		envBroadcastMu.Unlock()
		return
	}
	envBroadcastRunning = true
	envBroadcastMu.Unlock()

	go func() {
		for {
			sendEnvironmentSettingChangeOnce()
			envBroadcastMu.Lock()
			if !envBroadcastPending {
				envBroadcastRunning = false
				envBroadcastMu.Unlock()
				return
			}
			envBroadcastPending = false
			envBroadcastMu.Unlock()
		}
	}()
}

func sendEnvironmentSettingChangeOnce() {
	envPtr, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = procSendMessageTimeoutW.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envPtr)),
		smtoAbortIfHung,
		500,
		uintptr(unsafe.Pointer(&result)),
	)
}

// SetNpmRegistry 为指定目标环境安全切换 npm registry 镜像源
func SetNpmRegistry(ctx context.Context, env envscan.Environment, registryURL string) error {
	u := strings.TrimSpace(registryURL)
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return i18n.NewError("t_err_envmgr_npm_reg_invalid_url", "Registry URL must start with http:// or https://: {url}", i18n.Args{"url": u}, nil)
	}
	if env.Kind == envscan.KindWSL {
		escaped := strings.ReplaceAll(u, `'`, `'\''`)
		out, err := runWSLCommandCross(ctx, 6*time.Second, env, fmt.Sprintf("%snpm config set registry '%s'", wslInitManagersPrefix, escaped))
		if err != nil {
			return i18n.NewError("t_err_envmgr_wsl_npm_reg_failed", "Failed to switch npm registry in WSL ({output})", i18n.Args{"output": strings.TrimSpace(out)}, err)
		}
		return nil
	}
	out, err := runHiddenCommand(ctx, 5*time.Second, "npm", "config", "set", "registry", u)
	if err != nil {
		return i18n.NewError("t_err_envmgr_npm_reg_failed", "Failed to switch npm registry ({output})", i18n.Args{"output": strings.TrimSpace(out)}, err)
	}
	return nil
}

func writeUserPathBackupSnapshot(snapDir, cleanDir, before, after string, valType uint32) (string, error) {
	dir := strings.TrimSpace(snapDir)
	if dir == "" {
		return "", i18n.NewError("t_err_envmgr_backup_user_path", "Backup snapshot directory is required before modifying user PATH", nil, errors.New("empty snapshot directory"))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", i18n.NewError("t_err_envmgr_backup_user_path", "Failed to create PATH backup snapshot directory", nil, err)
	}
	payload, err := json.MarshalIndent(map[string]any{
		"timestamp":  time.Now().UTC().Format(time.RFC3339),
		"registry":   `HKCU\Environment\Path`,
		"valueType":  valType,
		"addedDir":   cleanDir,
		"beforePath": before,
		"afterPath":  after,
	}, "", "  ")
	if err != nil {
		return "", i18n.NewError("t_err_envmgr_backup_user_path", "Failed to serialize PATH backup snapshot", nil, err)
	}
	snapFile := filepath.Join(dir, fmt.Sprintf("win_user_path_%s_%d.json", time.Now().UTC().Format("20060102_150405"), time.Now().UTC().UnixNano()%1_000_000))
	tmpFile := snapFile + ".tmp"
	if err := os.WriteFile(tmpFile, payload, 0o600); err != nil {
		_ = os.Remove(tmpFile)
		return "", i18n.NewError("t_err_envmgr_backup_user_path", "Failed to write PATH backup snapshot", nil, err)
	}
	if err := os.Rename(tmpFile, snapFile); err != nil {
		_ = os.Remove(tmpFile)
		return "", i18n.NewError("t_err_envmgr_backup_user_path", "Failed to finalize PATH backup snapshot", nil, err)
	}
	return snapFile, nil
}

func runCmdHiddenCross(parent context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	return runHiddenCommand(parent, timeout, name, args...)
}

func runCmdHiddenWithStdinCross(parent context.Context, timeout time.Duration, stdin, name string, args ...string) (string, error) {
	return runHiddenCommandWin(parent, timeout, &stdin, name, args...)
}

func runHiddenCommand(parent context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	return runHiddenCommandWin(parent, timeout, nil, name, args...)
}

// runHiddenCommandWin 使用 CREATE_SUSPENDED + Windows Job Object (KILL_ON_JOB_CLOSE) 有界运行子进程：
// 在首条用户态指令执行前完成 Job 绑定再 ResumeThread，彻底消除子进程逃逸窗口，超时或取消时原子回收整棵子进程树。
func runHiddenCommandWin(parent context.Context, timeout time.Duration, stdin *string, name string, args ...string) (string, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}

	appName, cmdLine, err := resolveWindowsCommandLine(name, args)
	if err != nil {
		return "", err
	}
	appNameUTF16, err := windows.UTF16PtrFromString(appName)
	if err != nil {
		return "", err
	}
	cmdLineUTF16, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		return "", err
	}

	// 1. 先创建 KILL_ON_JOB_CLOSE Job Object，供挂起进程在 ResumeThread 前原子绑定
	job, _ := createWindowsKillOnCloseJob()
	jobClosed := false
	closeJob := func() {
		if job != 0 && !jobClosed {
			jobClosed = true
			_ = windows.CloseHandle(job)
		}
	}
	defer closeJob()

	// 2. 创建隔离标准输入/合并输出管道，并通过 PROC_THREAD_ATTRIBUTE_HANDLE_LIST 仅向子进程暴露这 2 个句柄
	var (
		inR, inW   windows.Handle
		outR, outW windows.Handle
	)
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		return "", err
	}
	if err := windows.SetHandleInformation(outW, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return "", err
	}

	if stdin != nil {
		if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
			_ = windows.CloseHandle(outR)
			_ = windows.CloseHandle(outW)
			return "", err
		}
		if err := windows.SetHandleInformation(inR, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			_ = windows.CloseHandle(inR)
			_ = windows.CloseHandle(inW)
			_ = windows.CloseHandle(outR)
			_ = windows.CloseHandle(outW)
			return "", err
		}
	} else {
		nulPath, _ := windows.UTF16PtrFromString("NUL")
		saInherit := windows.SecurityAttributes{
			Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			InheritHandle: 1,
		}
		inR, err = windows.CreateFile(
			nulPath,
			windows.GENERIC_READ,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
			&saInherit,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err != nil {
			_ = windows.CloseHandle(outR)
			_ = windows.CloseHandle(outW)
			return "", err
		}
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		_ = windows.CloseHandle(inR)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return "", err
	}
	defer attrList.Delete()

	inheritHandles := []windows.Handle{inR, outW}
	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&inheritHandles[0]),
		uintptr(len(inheritHandles))*unsafe.Sizeof(inheritHandles[0]),
	); err != nil {
		_ = windows.CloseHandle(inR)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		_ = windows.CloseHandle(outW)
		return "", err
	}

	var siEx windows.StartupInfoEx
	siEx.StartupInfo.Cb = uint32(unsafe.Sizeof(siEx))
	siEx.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	siEx.StartupInfo.StdInput = inR
	siEx.StartupInfo.StdOutput = outW
	siEx.StartupInfo.StdErr = outW
	siEx.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	createFlags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.EXTENDED_STARTUPINFO_PRESENT)
	createErr := windows.CreateProcess(
		appNameUTF16,
		cmdLineUTF16,
		nil,
		nil,
		true,
		createFlags,
		nil,
		nil,
		&siEx.StartupInfo,
		&pi,
	)
	runtime.KeepAlive(inheritHandles)
	runtime.KeepAlive(attrList)

	// 子进程已继承其端点，父进程立即关闭子端句柄
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	if createErr != nil {
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		return "", createErr
	}
	defer windows.CloseHandle(pi.Process)

	// 3. 在挂起状态下（首条指令执行前）绑定 Job Object，确保所有派生子孙进程 100% 归属该 Job
	assigned := false
	if job != 0 {
		if aerr := windows.AssignProcessToJobObject(job, pi.Process); aerr == nil {
			assigned = true
		} else {
			closeJob()
		}
	}

	if _, rerr := windows.ResumeThread(pi.Thread); rerr != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		if inW != 0 {
			_ = windows.CloseHandle(inW)
		}
		_ = windows.CloseHandle(outR)
		return "", rerr
	}
	_ = windows.CloseHandle(pi.Thread)

	// 4. 后台投递 stdin 与流式读取合并输出
	if inW != 0 {
		inFile := os.NewFile(uintptr(inW), "cmd_stdin")
		inputData := *stdin
		go func() {
			_, _ = io.WriteString(inFile, inputData)
			_ = inFile.Close()
		}()
	}

	outFile := os.NewFile(uintptr(outR), "cmd_stdout")
	var closeOutOnce sync.Once
	closeOutFile := func(cancelIO bool) {
		closeOutOnce.Do(func() {
			if cancelIO {
				_ = windows.CancelIoEx(windows.Handle(outFile.Fd()), nil)
			}
			_ = outFile.Close()
		})
	}
	var outBuf bytes.Buffer
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		_, _ = io.Copy(&outBuf, outFile)
		closeOutFile(false)
	}()

	waitCh := make(chan error, 1)
	go func() {
		_, werr := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		if werr != nil {
			waitCh <- werr
			return
		}
		var code uint32
		if gerr := windows.GetExitCodeProcess(pi.Process, &code); gerr != nil {
			waitCh <- gerr
			return
		}
		if code != 0 {
			waitCh <- fmt.Errorf("exit status %d", code)
			return
		}
		waitCh <- nil
	}()

	var runErr error
	select {
	case runErr = <-waitCh:
		// 进程已退出：优先短等管道自然 EOF，随后关闭 Job 回收可能残留并占用管道的孤儿孙进程
		select {
		case <-outDone:
		case <-time.After(150 * time.Millisecond):
			closeJob()
			select {
			case <-outDone:
			case <-time.After(1000 * time.Millisecond):
				closeOutFile(true)
				<-outDone
			}
		}
	case <-ctx.Done():
		killWindowsProcessTree(job, assigned, pi.Process, int(pi.ProcessId))
		closeJob()
		select {
		case <-waitCh:
		case <-time.After(1500 * time.Millisecond):
		}
		select {
		case <-outDone:
		case <-time.After(800 * time.Millisecond):
			closeOutFile(true)
			<-outDone
		}
		runErr = ctx.Err()
	}
	return outBuf.String(), runErr
}

func resolveWindowsCommandLine(name string, args []string) (appName, cmdLine string, err error) {
	exePath, lerr := exec.LookPath(name)
	if lerr != nil && !errors.Is(lerr, exec.ErrDot) {
		return "", "", lerr
	}
	if !filepath.IsAbs(exePath) {
		if abs, aerr := filepath.Abs(exePath); aerr == nil {
			exePath = abs
		}
	}
	ext := strings.ToLower(filepath.Ext(exePath))
	if ext == ".cmd" || ext == ".bat" {
		comSpec := strings.TrimSpace(os.Getenv("ComSpec"))
		if comSpec == "" {
			comSpec = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
		}
		if resolved, cerr := exec.LookPath(comSpec); cerr == nil {
			comSpec = resolved
		}
		return comSpec, fmt.Sprintf(`"%s" /d /c "%s"`, comSpec, buildCmdBatchCommand(exePath, args)), nil
	}
	all := make([]string, 0, len(args)+1)
	all = append(all, exePath)
	all = append(all, args...)
	return exePath, windows.ComposeCommandLine(all), nil
}

func buildCmdBatchCommand(exePath string, args []string) string {
	var b strings.Builder
	b.WriteByte('"')
	b.WriteString(strings.ReplaceAll(exePath, `"`, `""`))
	b.WriteByte('"')
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(syscall.EscapeArg(a))
	}
	return b.String()
}

func createWindowsKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil || job == 0 {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func killWindowsProcessTree(job windows.Handle, assigned bool, proc windows.Handle, pid int) {
	if assigned && job != 0 {
		_ = windows.TerminateJobObject(job, 1)
		return
	}
	if proc != 0 {
		_ = windows.TerminateProcess(proc, 1)
	}
	if pid <= 0 {
		return
	}
	// 兜底：若受旧环境限制未能绑定子作业，按精确 PID 终止整棵进程树
	tk := exec.Command("taskkill.exe", "/F", "/T", "/PID", strconv.Itoa(pid))
	tk.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	_ = tk.Run()
}

func isWindowsStoreAlias(p string) bool {
	low := strings.ToLower(strings.ReplaceAll(p, "/", `\`))
	return strings.Contains(low, `\microsoft\windowsapps\`)
}

func normalizeWinDir(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	return strings.ToLower(strings.TrimRight(filepath.Clean(s), `\/`))
}

func expandWinEnvVars(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	// 简单展开常见 %VAR%
	for _, key := range []string{"USERPROFILE", "APPDATA", "LOCALAPPDATA", "ProgramFiles", "SystemRoot", "WINDIR"} {
		if val := os.Getenv(key); val != "" {
			s = replaceCaseInsensitive(s, "%"+key+"%", val)
		}
	}
	return s
}

func replaceCaseInsensitive(src, old, repl string) string {
	lowSrc := strings.ToLower(src)
	lowOld := strings.ToLower(old)
	idx := strings.Index(lowSrc, lowOld)
	if idx < 0 {
		return src
	}
	return src[:idx] + repl + src[idx+len(old):]
}

func extractWSLUserID(env envscan.Environment) string {
	parts := strings.Split(strings.TrimSpace(env.ID), ":")
	if len(parts) >= 3 && strings.EqualFold(parts[0], "wsl") && parts[2] != "" {
		return parts[2]
	}
	return ""
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(strings.TrimSuffix(l, "\r")); t != "" {
			return t
		}
	}
	return ""
}
