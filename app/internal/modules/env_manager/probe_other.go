//go:build !windows

package envmgr

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/agents"
)

// DetectProxyConfig 读取当前非 Windows 进程代理环境变量
func DetectProxyConfig() ProxyConfig {
	cfg := ProxyConfig{
		EnvHTTPProxy:  firstNonEmptyStr(os.Getenv("HTTP_PROXY"), os.Getenv("http_proxy")),
		EnvHTTPSProxy: firstNonEmptyStr(os.Getenv("HTTPS_PROXY"), os.Getenv("https_proxy")),
		EnvAllProxy:   firstNonEmptyStr(os.Getenv("ALL_PROXY"), os.Getenv("all_proxy")),
		EnvNoProxy:    firstNonEmptyStr(os.Getenv("NO_PROXY"), os.Getenv("no_proxy")),
	}
	return ResolveProxyConfig(cfg)
}

// ScanEnvironment 在非 Windows 环境下探测本机工具链、Agent CLI、代理与 PATH
func ScanEnvironment(ctx context.Context, env envscan.Environment) EnvReport {
	return ScanEnvironmentWithOptions(ctx, env, ScanOptions{})
}

// ScanEnvironmentWithOptions 在非 Windows 环境下探测本机工具链、多版本、环境变量与镜像源
func ScanEnvironmentWithOptions(ctx context.Context, env envscan.Environment, opts ScanOptions) EnvReport {
	InvalidateToolVersionCache()
	ctx = withToolVersionCache(ctx)
	start := time.Now()
	winEnv := ReadWinEnvState()
	report := EnvReport{
		Env:       env,
		ScannedAt: time.Now(),
		OSArch:    runtime.GOOS + "/" + runtime.GOARCH,
		Shell:     firstNonEmptyStr(os.Getenv("SHELL"), "/bin/sh"),
		Proxy:     DetectProxyConfig(),
		WinEnv:    winEnv,
	}
	for _, seg := range filepath.SplitList(os.Getenv("PATH")) {
		if s := strings.TrimSpace(seg); s != "" {
			report.PathEntries = append(report.PathEntries, s)
		}
	}

	for _, ts := range coreToolSpecs {
		switch ts.ID {
		case "winget", "scoop", "choco", "git_bash", "pwsh", "wsl", "wt", "nvm":
			continue
		}
		ti := ToolInfo{
			ID:             ts.ID,
			Name:           ts.Name,
			Category:       ts.Category,
			Command:        ts.Commands[0],
			Status:         ToolStatusMissing,
			InstallCmdWin:  ts.InstallCmdWin,
			InstallCmdUnix: ts.InstallCmdUnix,
			DownloadURL:    ts.DownloadURL,
		}
		for _, c := range ts.Commands {
			if p, err := exec.LookPath(c); err == nil {
				ti.Installed = true
				ti.InPath = true
				ti.Path = p
				ti.Status = ToolStatusOK
				ti.Command = c
				if out, ver, err := probeBinaryVersionCached(ctx, 2*time.Second, p, ts.VersionArgs...); err == nil || strings.TrimSpace(out) != "" {
					ti.RawVersion = strings.TrimSpace(out)
					if ver != "" {
						ti.Version = ver
					} else {
						ti.Version = ExtractVersion(out)
					}
				}
				break
			}
		}
		report.Tools = append(report.Tools, ti)
	}

	for _, sp := range registry.Catalog() {
		cmd := strings.TrimSpace(sp.CLICommand)
		if cmd == "" {
			continue
		}
		ti := ToolInfo{
			ID:          "cli:" + sp.ID,
			AgentID:     sp.ID,
			Name:        sp.Name,
			Category:    "agent_cli",
			Command:     cmd,
			Status:      ToolStatusMissing,
			DownloadURL: sp.Homepage,
		}
		if p, err := exec.LookPath(cmd); err == nil {
			ti.Installed = true
			ti.InPath = true
			ti.Path = p
			ti.Status = ToolStatusOK
			if out, ver, err := probeBinaryVersionCached(ctx, 2*time.Second, p, "--version"); err == nil || strings.TrimSpace(out) != "" {
				ti.RawVersion = strings.TrimSpace(out)
				if ver != "" {
					ti.Version = ver
				} else {
					ti.Version = ExtractVersion(out)
				}
			}
		}
		report.AgentCLIs = append(report.AgentCLIs, ti)
	}

	if _, err := exec.LookPath("npm"); err == nil {
		if reg := readNpmRegistryFast(env); reg != "" {
			report.NpmRegistry = reg
		} else if out, err := runCmd(ctx, 2*time.Second, "npm", "config", "get", "registry"); err == nil {
			line := strings.TrimSpace(out)
			if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
				report.NpmRegistry = line
			}
		}
	}
	report.RuntimeGroups = DiscoverRuntimeGroups(ctx, env, winEnv, opts.ExtraScanDirs)
	report.Shadows = ScanCommandShadows(winEnv)
	report.Mirrors = ProbeEcoMirrors(ctx, env, winEnv, report.NpmRegistry)
	report.ElapsedMs = time.Since(start).Milliseconds()
	return report
}

// AppendUserPathWithBackup 仅在 Windows 支持修改用户注册表 PATH
func AppendUserPathWithBackup(_, _ string) (PathUpdateResult, error) {
	return PathUpdateResult{}, i18n.NewError("t_err_envmgr_path_windows_only", "Automatic user PATH update is only supported on Windows", nil, nil)
}

// SetNpmRegistry 切换本机 npm registry
func SetNpmRegistry(ctx context.Context, _ envscan.Environment, registryURL string) error {
	u := strings.TrimSpace(registryURL)
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return i18n.NewError("t_err_envmgr_npm_reg_invalid_url", "Registry URL must start with http:// or https://: {url}", i18n.Args{"url": u}, nil)
	}
	out, err := runCmd(ctx, 5*time.Second, "npm", "config", "set", "registry", u)
	if err != nil {
		return i18n.NewError("t_err_envmgr_npm_reg_failed", "Failed to switch npm registry ({output})", i18n.Args{"output": strings.TrimSpace(out)}, err)
	}
	return nil
}

func runCmdHiddenCross(parent context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	return runCmd(parent, timeout, name, args...)
}

func runCmdHiddenWithStdinCross(parent context.Context, timeout time.Duration, stdin, name string, args ...string) (string, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runCmd(parent context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	return string(out), err
}
