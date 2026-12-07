//go:build windows

package registry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/env"
	winreg "golang.org/x/sys/windows/registry"
)

type localAgentVersionProbe struct {
	Version        string
	RawVersion     string
	InstallChannel string
	FromDesktop    bool
	Error          string
}

func buildProxyAwareTransport() *http.Transport {
	tr := newBaseVersionTransport()
	tr.Proxy = http.ProxyFromEnvironment

	// 若环境变量未设代理，读取 Windows Internet Settings 注册表代理以兼容系统代理软件
	if os.Getenv("HTTPS_PROXY") == "" && os.Getenv("https_proxy") == "" && os.Getenv("HTTP_PROXY") == "" && os.Getenv("http_proxy") == "" && os.Getenv("ALL_PROXY") == "" && os.Getenv("all_proxy") == "" {
		if sysProxy := readWindowsSystemProxyURL(); sysProxy != "" {
			if u, err := url.Parse(sysProxy); err == nil {
				tr.Proxy = http.ProxyURL(u)
			}
		}
	}
	return tr
}

func readWindowsSystemProxyURL() string {
	k, err := winreg.OpenKey(winreg.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, winreg.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return ""
	}
	srv, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return ""
	}
	srv = strings.TrimSpace(srv)
	if srv == "" {
		return ""
	}
	if strings.Contains(srv, "=") {
		for _, part := range strings.Split(srv, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
			if ok && (strings.EqualFold(k, "https") || strings.EqualFold(k, "http")) && strings.TrimSpace(v) != "" {
				srv = strings.TrimSpace(v)
				break
			}
		}
	}
	if !strings.Contains(srv, "://") {
		srv = "http://" + srv
	}
	return srv
}

func probeLocalAgentVersions(ctx context.Context, agents []DiscoveredAgent) map[string]localAgentVersionProbe {
	out := make(map[string]localAgentVersionProbe, len(agents))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)

	// 按 (WSL 发行版, 用户) 聚合，使用 -e /bin/sh -s + stdin 并行子 shell 单脚本批处理
	type wslBatchKey struct {
		distro string
		user   string
	}
	wslByTarget := map[wslBatchKey][]DiscoveredAgent{}

	for _, ag := range agents {
		if ag.Env.Kind == envscan.KindWSL {
			distro := strings.TrimSpace(ag.Env.Distro)
			if distro != "" && (strings.TrimSpace(ag.Spec.CLICommand) != "" || strings.TrimSpace(ag.CLIPath) != "") {
				bk := wslBatchKey{distro: distro, user: extractWSLUserFromEnv(ag.Env)}
				wslByTarget[bk] = append(wslByTarget[bk], ag)
			}
			continue
		}

		// 纯桌面端 / IDE 轨道直接复用零子进程探测到的 AppVersion，并显式标记 FromDesktop
		if isDesktopOrIDECategory(ag.Spec.Category) || !ag.HasCLI {
			if strings.TrimSpace(ag.AppVersion) != "" {
				mu.Lock()
				out[ag.Key] = localAgentVersionProbe{
					Version:        ExtractAgentSemVer(ag.AppVersion),
					RawVersion:     strings.TrimSpace(ag.AppVersion),
					InstallChannel: "desktop",
					FromDesktop:    true,
				}
				mu.Unlock()
			}
			continue
		}

		agentCopy := ag
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				mu.Lock()
				out[agentCopy.Key] = localAgentVersionProbe{
					InstallChannel: DetectInstallChannel(agentCopy),
					Error:          "probe canceled",
				}
				mu.Unlock()
				return
			}
			exe := strings.TrimSpace(agentCopy.CLIPath)
			if exe == "" {
				exe = strings.TrimSpace(agentCopy.Spec.CLICommand)
			}
			if exe == "" {
				return
			}
			ch := DetectInstallChannel(agentCopy)
			if ver, rawVer, cacheKey, cacheable, hit := lookupLocalCLIVersionCache(exe); hit {
				mu.Lock()
				out[agentCopy.Key] = localAgentVersionProbe{
					Version:        ver,
					RawVersion:     rawVer,
					InstallChannel: ch,
				}
				mu.Unlock()
				return
			} else {
				var (
					raw string
					err error
				)
				if strings.HasSuffix(strings.ToLower(exe), ".ps1") {
					raw, err = runHiddenCmdInJob(ctx, 4*time.Second, "", "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", exe, "--version")
				} else {
					raw, err = runHiddenCmdInJob(ctx, 4*time.Second, "", exe, "--version")
				}
				ver = ExtractAgentSemVer(raw)
				first := firstNonEmptyLine(raw)
				errMsg := ""
				if err != nil {
					ver = ""
					errMsg = err.Error()
				} else if ver == "" {
					errMsg = "version output empty"
				} else if cacheable {
					storeLocalCLIVersionCache(cacheKey, ver, first)
				}
				// 严禁在 HasCLI 探测失败时静默回退到桌面端 AppVersion，避免与 CLI 发布源混比
				mu.Lock()
				out[agentCopy.Key] = localAgentVersionProbe{
					Version:        ver,
					RawVersion:     first,
					InstallChannel: ch,
					Error:          errMsg,
				}
				mu.Unlock()
			}
		}()
	}

	for bk, list := range wslByTarget {
		target := bk
		batch := list
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := probeWSLAgentVersionsBatch(ctx, target.distro, target.user, batch)
			mu.Lock()
			for k, v := range res {
				out[k] = v
			}
			mu.Unlock()
		}()
	}

	wg.Wait()
	return out
}

func extractWSLUserFromEnv(env envscan.Environment) string {
	// env.ID 格式通常为 wsl:<distro>:<user>
	if parts := strings.Split(strings.TrimSpace(env.ID), ":"); len(parts) >= 3 {
		u := strings.TrimSpace(parts[len(parts)-1])
		if u != "" && !strings.ContainsAny(u, " ;&|`$(){}[]'\"\\/") {
			return u
		}
	}
	normHome := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(env.HomeDir), `\`, "/"), "/")
	if strings.HasSuffix(normHome, "/root") {
		return "root"
	}
	if idx := strings.LastIndex(normHome, "/home/"); idx >= 0 {
		u := strings.TrimSpace(normHome[idx+len("/home/"):])
		if u != "" && !strings.ContainsAny(u, " ;&|`$(){}[]'\"\\/") {
			return u
		}
	}
	return ""
}

func runHiddenVersionCmd(parent context.Context, timeout time.Duration, stdinScript string, name string, args ...string) string {
	out, _ := runHiddenCmdInJob(parent, timeout, stdinScript, name, args...)
	return out
}

func wslUnixCLIPath(cliPath string) string {
	p := strings.TrimSpace(cliPath)
	if p == "" {
		return ""
	}
	if _, u, ok := envscan.ToWSLUnixPath(p); ok && strings.HasPrefix(u, "/") {
		return u
	}
	if strings.HasPrefix(p, "/") {
		return p
	}
	return ""
}

func shSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// buildWSLVersionBatchScript 保留独立脚本构造入口供离线验证。
func buildWSLVersionBatchScript(agents []DiscoveredAgent) string {
	return buildWSLVersionBatchScriptWithPath(agents, "")
}

func buildWSLVersionBatchScriptWithPath(agents []DiscoveredAgent, runtimePath string) string {
	var sb strings.Builder
	if runtimePath != "" {
		sb.WriteString("export PATH=" + shSingleQuote(runtimePath) + "\n")
	}
	sb.WriteString("td=$(mktemp -d) || exit 1\n")
	sb.WriteString("mkdir -p \"$td\"\n")
	sb.WriteString("trap 'rm -rf \"$td\"' EXIT\n")

	for idx, ag := range agents {
		cmds := specCLICommands(ag.Spec)
		explicitPath := wslUnixCLIPath(ag.CLIPath)
		validCmds := make([]string, 0, len(cmds))
		for _, c := range cmds {
			if c != "" && !strings.ContainsAny(c, " ;&|`$(){}[]'\"\\\r\n") {
				validCmds = append(validCmds, c)
			}
		}
		if explicitPath == "" && len(validCmds) == 0 {
			continue
		}
		sb.WriteString("(\n")
		sb.WriteString("  p=\"\"\n")
		for _, cmdName := range validCmds {
			sb.WriteString("  if [ -z \"$p\" ]; then p=$(command -v " + shSingleQuote(cmdName) + " 2>/dev/null || true); fi\n")
		}
		if explicitPath != "" {
			sb.WriteString("  ep=" + shSingleQuote(explicitPath) + "\n")
			sb.WriteString("  if [ -z \"$p\" ] && [ -f \"$ep\" ] && [ -x \"$ep\" ]; then p=\"$ep\"; fi\n")
		}

		sb.WriteString(fmt.Sprintf("  outf=\"$td/r_%03d\"\n", idx))
		sb.WriteString("  if [ -z \"$p\" ] || [ ! -f \"$p\" ] || [ ! -x \"$p\" ]; then\n")
		sb.WriteString("    printf 'VER|%s|missing||\\n' " + shSingleQuote(ag.Key) + " > \"$outf\"\n")
		sb.WriteString("    exit 0\n")
		sb.WriteString("  fi\n")
		sb.WriteString("  v=$(timeout -k 1 3 \"$p\" --version </dev/null 2>&1)\n")
		sb.WriteString("  rc=$?\n")
		sb.WriteString("  first=$(printf '%s\\n' \"$v\" | head -n 1 | tr '\\r\\n|' '   ')\n")
		sb.WriteString("  if [ \"$rc\" -eq 124 ]; then\n")
		sb.WriteString("    printf 'VER|%s|timeout|%s|%s\\n' " + shSingleQuote(ag.Key) + " \"$p\" \"$first\" > \"$outf\"\n")
		sb.WriteString("  elif [ \"$rc\" -ne 0 ]; then\n")
		sb.WriteString("    printf 'VER|%s|error|%s|exit %d\\n' " + shSingleQuote(ag.Key) + " \"$p\" \"$rc\" > \"$outf\"\n")
		sb.WriteString("  else\n")
		sb.WriteString("    printf 'VER|%s|ok|%s|%s\\n' " + shSingleQuote(ag.Key) + " \"$p\" \"$first\" > \"$outf\"\n")
		sb.WriteString("  fi\n")
		sb.WriteString(") &\n")
	}
	sb.WriteString("wait\n")
	sb.WriteString("cat \"$td\"/r_* 2>/dev/null || true\n")
	return sb.String()
}

func probeWSLAgentVersionsBatch(ctx context.Context, distro, user string, agents []DiscoveredAgent) map[string]localAgentVersionProbe {
	out := make(map[string]localAgentVersionProbe, len(agents))
	if distro == "" || len(agents) == 0 {
		return out
	}
	pending := make([]DiscoveredAgent, 0, len(agents))
	cacheKeys := make(map[string]localCLIVersionCacheKey, len(agents))
	for _, ag := range agents {
		if strings.TrimSpace(ag.CLIPath) != "" {
			if ver, rawVer, ck, cacheable, hit := lookupLocalCLIVersionCache(ag.CLIPath); hit {
				out[ag.Key] = localAgentVersionProbe{
					Version:        ver,
					RawVersion:     rawVer,
					InstallChannel: DetectInstallChannel(ag),
				}
				continue
			} else if cacheable {
				cacheKeys[ag.Key] = ck
			}
		}
		pending = append(pending, ag)
	}
	if len(pending) == 0 {
		return out
	}
	runtimePath := ""
	if lookup := buildWSLEnvLookup(pending[0].Env); lookup != nil {
		runtimePath = lookup("PATH")
	}
	script := buildWSLVersionBatchScriptWithPath(pending, runtimePath)
	wslArgs := []string{"-d", distro}
	if user != "" {
		wslArgs = append(wslArgs, "-u", user)
	}
	wslArgs = append(wslArgs, "-e", "/bin/sh", "-s")

	budget := 10*time.Second + time.Duration(len(pending))*time.Second
	if budget < 12*time.Second {
		budget = 12 * time.Second
	}
	if budget > 25*time.Second {
		budget = 25 * time.Second
	}
	raw, runErr := runHiddenCmdInJob(ctx, budget, script, "wsl.exe", wslArgs...)

	byKey := make(map[string]DiscoveredAgent, len(pending))
	for _, ag := range pending {
		byKey[ag.Key] = ag
	}

	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(line, "VER|") {
			continue
		}
		parts := strings.SplitN(line, "|", 5)
		if len(parts) < 5 {
			continue
		}
		key, status, cliPath, rawVer := parts[1], strings.TrimSpace(parts[2]), strings.TrimSpace(parts[3]), strings.TrimSpace(parts[4])
		matched := byKey[key]
		if cliPath != "" {
			matched.CLIPath = cliPath
		}
		ch := DetectInstallChannel(matched)
		ver := ExtractAgentSemVer(rawVer)
		errMsg := ""
		switch status {
		case "timeout":
			errMsg = "wsl version probe timed out"
		case "missing":
			errMsg = "wsl cli executable not found"
		case "error":
			errMsg = firstNonEmptyStr(rawVer, "wsl version probe failed")
		default:
			if ver == "" {
				errMsg = "wsl version output empty"
			}
		}
		if errMsg != "" {
			ver = ""
		} else if ck, ok := cacheKeys[key]; ok {
			storeLocalCLIVersionCache(ck, ver, rawVer)
		}
		out[key] = localAgentVersionProbe{
			Version:        ver,
			RawVersion:     rawVer,
			InstallChannel: ch,
			Error:          errMsg,
		}
	}

	// 若整体批次超时或中止，给尚未产出的 Agent 明确标注失败原因，避免静默丢失
	for _, ag := range pending {
		if _, seen := out[ag.Key]; !seen {
			errMsg := "wsl batch probe incomplete"
			if errors.Is(runErr, context.DeadlineExceeded) {
				errMsg = "wsl batch probe timed out"
			} else if runErr != nil {
				errMsg = runErr.Error()
			}
			out[ag.Key] = localAgentVersionProbe{
				InstallChannel: DetectInstallChannel(ag),
				Error:          errMsg,
			}
		}
	}
	return out
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if t != "" {
			return t
		}
	}
	return ""
}
