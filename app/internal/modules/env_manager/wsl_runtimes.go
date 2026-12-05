package envmgr

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

func runWSLCommandCross(ctx context.Context, timeout time.Duration, env envscan.Environment, script string) (string, error) {
	if runtime.GOOS != "windows" {
		return "", i18n.NewError("t_err_envmgr_wsl_windows_only", "WSL commands are only supported on Windows", nil, nil)
	}
	args := make([]string, 0, 8)
	if d := strings.TrimSpace(env.Distro); d != "" {
		args = append(args, "-d", d)
	}
	if u := extractWSLUserIDCross(env); u != "" {
		args = append(args, "-u", u)
	}
	// 使用 --exec 直接启动 bash -ls 并通过 stdin 喂入脚本，彻底绕过默认登录 shell（如 zsh/fish）的二次变量展开与转义截断
	args = append(args, "--exec", "bash", "-ls")
	return runCmdHiddenWithStdinCross(ctx, timeout, script+"\n", "wsl.exe", args...)
}

func extractWSLUserIDCross(env envscan.Environment) string {
	parts := strings.Split(strings.TrimSpace(env.ID), ":")
	if len(parts) >= 3 && strings.EqualFold(parts[0], "wsl") && parts[2] != "" {
		return parts[2]
	}
	return ""
}

const wslInitManagersPrefix = `export NVM_DIR="${NVM_DIR:-$HOME/.nvm}"; [ -s "$NVM_DIR/nvm.sh" ] && . "$NVM_DIR/nvm.sh" >/dev/null 2>&1; export PATH="$HOME/.local/bin:$HOME/.cargo/bin:$HOME/.bun/bin:$HOME/.fnm:$HOME/.local/share/fnm:$HOME/.pyenv/shims:$HOME/.pyenv/bin:/usr/local/go/bin:$PATH"; `

// SwitchWSLRuntimeVersion 通过 WSL 发行版内原生版本管理器切换默认版本（绝不擅改 ~/.bashrc）
func SwitchWSLRuntimeVersion(ctx context.Context, env envscan.Environment, rv RuntimeVersion) (EnvMutationResult, error) {
	var cmd string
	switch {
	case rv.RuntimeID == "node" && rv.Source == "nvm":
		ver := strings.TrimPrefix(strings.TrimSpace(rv.Version), "v")
		cmd = fmt.Sprintf(`nvm alias default "v%s" && nvm use "v%s"`, shellSafeToken(ver), shellSafeToken(ver))
	case rv.RuntimeID == "node" && rv.Source == "fnm":
		ver := strings.TrimPrefix(strings.TrimSpace(rv.Version), "v")
		cmd = fmt.Sprintf(`fnm default "%s"`, shellSafeToken(ver))
	case rv.RuntimeID == "rust" && rv.Source == "rustup":
		cmd = fmt.Sprintf(`rustup default "%s"`, shellSafeToken(rv.Label))
	case rv.RuntimeID == "python" && rv.Source == "pyenv":
		cmd = fmt.Sprintf(`pyenv global "%s"`, shellSafeToken(rv.Version))
	default:
		return EnvMutationResult{}, i18n.NewError("t_err_envmgr_wsl_switch_unsupported", "WSL version switching requires nvm, fnm, rustup, or pyenv in this distro", nil, nil)
	}

	out, err := runWSLCommandCross(ctx, 15*time.Second, env, wslInitManagersPrefix+cmd)
	if err != nil {
		return EnvMutationResult{}, i18n.NewError("t_err_envmgr_wsl_switch_failed", "Failed to switch version in WSL ({output})", i18n.Args{"output": strings.TrimSpace(out)}, err)
	}
	return EnvMutationResult{
		Summary:   fmt.Sprintf("WSL (%s): %s", env.Distro, cmd),
		Changed:   true,
		Refreshed: true,
		Detail:    strings.TrimSpace(out),
	}, nil
}

// UninstallWSLRuntimeVersion 通过 WSL 发行版内原生版本管理器卸载非激活版本
func UninstallWSLRuntimeVersion(ctx context.Context, env envscan.Environment, rv RuntimeVersion) error {
	if rv.Active {
		return i18n.NewError("t_err_envmgr_uninstall_active", "Cannot uninstall the currently active version; switch to another version first", nil, nil)
	}
	var cmd string
	switch {
	case rv.RuntimeID == "node" && rv.Source == "nvm":
		ver := strings.TrimPrefix(strings.TrimSpace(rv.Version), "v")
		cmd = fmt.Sprintf(`nvm uninstall "v%s"`, shellSafeToken(ver))
	case rv.RuntimeID == "node" && rv.Source == "fnm":
		ver := strings.TrimPrefix(strings.TrimSpace(rv.Version), "v")
		cmd = fmt.Sprintf(`fnm uninstall "%s"`, shellSafeToken(ver))
	case rv.RuntimeID == "rust" && rv.Source == "rustup":
		cmd = fmt.Sprintf(`rustup toolchain uninstall "%s"`, shellSafeToken(rv.Label))
	case rv.RuntimeID == "python" && rv.Source == "uv":
		cmd = fmt.Sprintf(`uv python uninstall "%s"`, shellSafeToken(rv.Version))
	case rv.RuntimeID == "python" && rv.Source == "pyenv":
		cmd = fmt.Sprintf(`pyenv uninstall -f "%s"`, shellSafeToken(rv.Version))
	default:
		return i18n.NewError("t_err_envmgr_uninstall_unsupported", "Uninstall is only supported for nvm, fnm, rustup, uv, or pyenv managed versions", nil, nil)
	}

	out, err := runWSLCommandCross(ctx, 25*time.Second, env, wslInitManagersPrefix+cmd)
	if err != nil {
		return i18n.NewError("t_err_envmgr_uninstall_failed", "Failed to uninstall {label} ({output})", i18n.Args{"label": rv.Label, "output": strings.TrimSpace(out)}, err)
	}
	return nil
}

// FetchWSLRemoteVersions 拉取 WSL 环境中指定运行时的官方/管理器可安装版本清单
func FetchWSLRemoteVersions(ctx context.Context, env envscan.Environment, runtimeID string, installed []RuntimeVersion, manager string) ([]RemoteVersion, error) {
	return FetchWSLRemoteVersionsWithProgress(ctx, env, runtimeID, installed, manager, nil)
}

// FetchWSLRemoteVersionsWithProgress 拉取 WSL 远程版本清单并实时回调执行命令、来源与传输网速
func FetchWSLRemoteVersionsWithProgress(ctx context.Context, env envscan.Environment, runtimeID string, installed []RuntimeVersion, manager string, onProgress func(RemoteFetchProgress)) ([]RemoteVersion, error) {
	started := time.Now()
	curProg := RemoteFetchProgress{
		RuntimeID: runtimeID,
		Active:    true,
	}
	emit := func(fn func(*RemoteFetchProgress)) {
		if fn != nil {
			fn(&curProg)
		}
		curProg.ElapsedMs = time.Since(started).Milliseconds()
		if onProgress != nil {
			onProgress(curProg)
		}
	}

	installedSet := buildInstalledVerSet(installed)
	var list []RemoteVersion
	var err error

	switch runtimeID {
	case "node":
		hasNVM := strings.Contains(strings.ToLower(manager), "nvm")
		hasFNM := strings.Contains(strings.ToLower(manager), "fnm")
		// 复用官方/镜像完整 Node LTS + Current 清单，并绑定 WSL 原生 nvm/fnm 安装命令
		baseList, ferr := fetchNodeIndexJSON(ctx, false, emit)
		err = ferr
		for _, it := range baseList {
			rv := it
			if hasNVM {
				rv.InstallMethod = "nvm"
				rv.InstallCmd = fmt.Sprintf(`export NVM_DIR="${NVM_DIR:-$HOME/.nvm}"; [ -s "$NVM_DIR/nvm.sh" ] && . "$NVM_DIR/nvm.sh" && nvm install v%s`, rv.Version)
			} else if hasFNM {
				rv.InstallMethod = "fnm"
				rv.InstallCmd = "fnm install " + rv.Version
			} else {
				rv.InstallMethod = "terminal"
				rv.InstallCmd = "curl -fsSL https://fnm.vercel.app/install | bash && fnm install " + rv.Version
			}
			list = append(list, rv)
		}
	case "python":
		if strings.Contains(strings.ToLower(manager), "uv") {
			emit(func(p *RemoteFetchProgress) {
				p.Command = fmt.Sprintf("wsl -d %s -- uv python list", env.Distro)
			})
			if out, rerr := runWSLCommandCross(ctx, 8*time.Second, env, wslInitManagersPrefix+"uv python list"); rerr == nil {
				emit(func(p *RemoteFetchProgress) { p.BytesRead = int64(len(out)) })
				list = ParseUVPythonList(out)
			}
		}
		if len(list) == 0 {
			hasUV := strings.Contains(strings.ToLower(manager), "uv")
			hasPyenv := strings.Contains(strings.ToLower(manager), "pyenv")
			for _, v := range []struct{ ver, ch string }{{"3.14", "current"}, {"3.13", "stable"}, {"3.12", "lts"}, {"3.11", "stable"}, {"3.10", "stable"}} {
				m, cmd := "apt", "sudo apt-get update && sudo apt-get install -y python3"
				if hasUV {
					m, cmd = "uv", "uv python install "+v.ver
				} else if hasPyenv {
					m, cmd = "pyenv", "pyenv install "+v.ver
				}
				list = append(list, RemoteVersion{
					RuntimeID:     "python",
					Version:       v.ver,
					Label:         "Python " + v.ver,
					Channel:       v.ch,
					InstallMethod: m,
					InstallCmd:    cmd,
				})
			}
		}
	case "rust":
		emit(func(p *RemoteFetchProgress) { p.Command = fmt.Sprintf("wsl -d %s -- rustup toolchain channels", env.Distro) })
		list = builtinRustRemoteVersions("rustup")
	case "go":
		emit(func(p *RemoteFetchProgress) { p.Command = fmt.Sprintf("wsl -d %s -- golang.org/dl", env.Distro) })
		for _, v := range []string{"1.24.2", "1.23.8", "1.22.12"} {
			list = append(list, RemoteVersion{
				RuntimeID:     "go",
				Version:       v,
				Label:         "Go " + v,
				Channel:       "stable",
				InstallMethod: "go_dl",
				InstallCmd:    fmt.Sprintf("go install golang.org/dl/go%s@latest && go%s download", v, v),
			})
		}
	case "java":
		emit(func(p *RemoteFetchProgress) { p.Command = fmt.Sprintf("wsl -d %s -- apt-cache openjdk", env.Distro) })
		for _, maj := range []string{"21", "17", "11", "8"} {
			list = append(list, RemoteVersion{
				RuntimeID:     "java",
				Version:       maj,
				Label:         "OpenJDK " + maj,
				Channel:       "lts",
				InstallMethod: "apt",
				InstallCmd:    fmt.Sprintf("sudo apt-get update && sudo apt-get install -y openjdk-%s-jdk", maj),
			})
		}
	}

	for i := range list {
		v := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(list[i].Version)), "v")
		if installedSet[v] {
			list[i].Installed = true
			continue
		}
		if runtimeID == "rust" {
			for k := range installedSet {
				if strings.HasPrefix(k, v+"-") || k == v {
					list[i].Installed = true
					break
				}
			}
		}
	}
	emit(func(p *RemoteFetchProgress) {
		p.Active = false
		p.ResultCnt = len(list)
		if err != nil {
			p.ErrText = err.Error()
		}
	})
	return list, err
}

func shellSafeToken(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' || r == '+' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func buildInstalledVerSet(installed []RuntimeVersion) map[string]bool {
	installedVers := map[string]bool{}
	for _, iv := range installed {
		if v := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(iv.Version)), "v"); v != "" {
			installedVers[v] = true
			if sv, ok := ParseSemVer(v); ok {
				installedVers[fmt.Sprintf("%d.%d.%d", sv.Major, sv.Minor, sv.Patch)] = true
				installedVers[fmt.Sprintf("%d.%d", sv.Major, sv.Minor)] = true
				installedVers[fmt.Sprintf("%d", sv.Major)] = true
			}
		}
		if lbl := strings.ToLower(strings.TrimSpace(iv.Label)); lbl != "" {
			installedVers[lbl] = true
		}
	}
	return installedVers
}

func sortWSLRuntimeVersionsDesc(vers []RuntimeVersion) {
	sort.SliceStable(vers, func(i, j int) bool {
		if vers[i].Active != vers[j].Active {
			return vers[i].Active
		}
		if cmp, ok := CompareVersion(vers[i].Version, vers[j].Version); ok && cmp != 0 {
			return cmp > 0
		}
		return vers[i].Label > vers[j].Label
	})
}
