package envmgr

import (
	"fmt"
	"path/filepath"
	"strings"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/drivers/agents"
)

// buildWSLProbeScript 生成单次执行即可完成全部工具、Agent CLI、代理与 PATH 诊断的轻量 POSIX 脚本
// 严格保留并上报用户真实 PATH（$ORIG_PATH），仅在真实 PATH 缺失时以 inPath=0 辅助探测常见目录，避免把临时补全或非默认 nvm 版本伪报为已生效配置。
func buildWSLProbeScript(cliSpecs []registry.AgentSpec) string {
	var b strings.Builder
	b.WriteString(`ORIG_PATH="$PATH"; `)
	// 构造仅供“已安装但未入 PATH”辅助探测的补充搜索路径（nvm 仅采纳用户显式设置的 default 别名，绝不强选最高版）
	b.WriteString(`EXTRA_PATH="$HOME/.local/bin:$HOME/.cargo/bin:$HOME/.bun/bin:$HOME/.npm-global/bin:$HOME/.volta/bin:$HOME/.fnm/current/bin:$HOME/.pyenv/shims:$HOME/.pyenv/bin:/usr/local/go/bin:$HOME/go/bin"; `)
	b.WriteString(`NVM_DIR="${NVM_DIR:-$HOME/.nvm}"; `)
	b.WriteString(`resolve_nvm_default() { [ -f "$NVM_DIR/alias/default" ] || return 0; tgt=$(tr -d '\r\n' < "$NVM_DIR/alias/default" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'); depth=0; while [ -n "$tgt" ] && [ "$depth" -lt 8 ]; do depth=$((depth + 1)); case "$tgt" in system) return 0 ;; esac; if [ -x "$NVM_DIR/versions/node/$tgt/bin/node" ]; then printf '%s' "$tgt"; return 0; fi; clean="${tgt#v}"; clean="${clean%.}"; if [ -n "$clean" ] && [ -x "$NVM_DIR/versions/node/v$clean/bin/node" ]; then printf 'v%s' "$clean"; return 0; fi; if [ -f "$NVM_DIR/alias/$tgt" ]; then next=$(tr -d '\r\n' < "$NVM_DIR/alias/$tgt" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'); if [ -n "$next" ] && [ "$next" != "$tgt" ]; then tgt="$next"; continue; fi; fi; case "$tgt" in node|stable) best=$(for vd in "$NVM_DIR"/versions/node/v*; do [ -x "$vd/bin/node" ] && basename "$vd"; done | sed 's/^v//' | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1); [ -n "$best" ] && [ -x "$NVM_DIR/versions/node/v$best/bin/node" ] && printf 'v%s' "$best"; return 0 ;; esac; case "$clean" in *[!0-9.]*|'') return 0 ;; esac; best=$(for vd in "$NVM_DIR"/versions/node/v"$clean".*; do [ -x "$vd/bin/node" ] && basename "$vd"; done | sed 's/^v//' | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1); [ -n "$best" ] && [ -x "$NVM_DIR/versions/node/v$best/bin/node" ] && printf 'v%s' "$best"; return 0; done; }; `)
	b.WriteString(`NVM_DEF_VER=$(resolve_nvm_default); if [ -n "$NVM_DEF_VER" ] && [ -x "$NVM_DIR/versions/node/$NVM_DEF_VER/bin/node" ]; then EXTRA_PATH="$NVM_DIR/versions/node/$NVM_DEF_VER/bin:$EXTRA_PATH"; fi; `)
	b.WriteString(`printf 'META|ARCH|%s\n' "$(uname -m 2>/dev/null)"; `)
	b.WriteString(`printf 'META|SHELL|%s\n' "${SHELL:-/bin/bash}"; `)
	b.WriteString(`printf 'META|PATH|%s\n' "$ORIG_PATH"; `)
	b.WriteString(`printf 'ENV|HTTP_PROXY|%s\n' "${HTTP_PROXY:-$http_proxy}"; `)
	b.WriteString(`printf 'ENV|HTTPS_PROXY|%s\n' "${HTTPS_PROXY:-$https_proxy}"; `)
	b.WriteString(`printf 'ENV|ALL_PROXY|%s\n' "${ALL_PROXY:-$all_proxy}"; `)
	b.WriteString(`printf 'ENV|NO_PROXY|%s\n' "${NO_PROXY:-$no_proxy}"; `)

	// 单个工具探测辅助函数：优先在真实 ORIG_PATH 中查找（inPath=1），缺失时再查 EXTRA_PATH（inPath=0）
	b.WriteString(`probe_tool() { id="$1"; cmd="$2"; arg="$3"; p=$(PATH="$ORIG_PATH" command -v "$cmd" 2>/dev/null || true); inp=1; if [ -z "$p" ]; then p=$(PATH="$EXTRA_PATH" command -v "$cmd" 2>/dev/null || true); inp=0; fi; if [ -n "$p" ]; then v=$(timeout 2 "$p" $arg 2>&1 | head -n 2 | tr '\r\n' '  '); printf 'TOOL|%s|1|%d|%s|%s\n' "$id" "$inp" "$p" "$v"; else printf 'TOOL|%s|0|0||\n' "$id"; fi; }; `)

	for _, ts := range coreToolSpecs {
		// 跳过 Windows 专属工具
		switch ts.ID {
		case "winget", "scoop", "choco", "git_bash", "pwsh", "wsl", "wt", "nvm":
			continue
		}
		cmd := ts.Commands[0]
		if ts.ID == "python" {
			b.WriteString(`p=$(PATH="$ORIG_PATH" command -v python3 2>/dev/null || PATH="$ORIG_PATH" command -v python 2>/dev/null || true); inp=1; if [ -z "$p" ]; then p=$(PATH="$EXTRA_PATH" command -v python3 2>/dev/null || PATH="$EXTRA_PATH" command -v python 2>/dev/null || true); inp=0; fi; if [ -n "$p" ]; then v=$(timeout 2 "$p" --version 2>&1 | head -n 1 | tr '\r\n' ' '); printf 'TOOL|python|1|%d|%s|%s\n' "$inp" "$p" "$v"; else printf 'TOOL|python|0|0||\n'; fi; `)
			continue
		}
		arg := strings.Join(ts.VersionArgs, " ")
		fmt.Fprintf(&b, `probe_tool %s %s %q; `, ts.ID, cmd, arg)
	}

	b.WriteString(`npm_bin=$(PATH="$ORIG_PATH" command -v npm 2>/dev/null || PATH="$EXTRA_PATH" command -v npm 2>/dev/null || true); if [ -n "$npm_bin" ]; then printf 'META|NPM_REG|%s\n' "$(timeout 2 "$npm_bin" config get registry 2>/dev/null | head -n 1)"; printf 'META|NPM_PREFIX|%s\n' "$(timeout 2 "$npm_bin" prefix -g 2>/dev/null | head -n 1)"; fi; `)

	// 探测已安装的 Agent CLI（同样区分真实 PATH 与补充发现路径）
	seenCmd := map[string]bool{}
	for _, spec := range cliSpecs {
		cmd := strings.TrimSpace(spec.CLICommand)
		if cmd == "" || seenCmd[spec.ID] {
			continue
		}
		seenCmd[spec.ID] = true
		safe := shellSafeWord(cmd)
		fmt.Fprintf(&b, `p=$(PATH="$ORIG_PATH" command -v %s 2>/dev/null || true); inp=1; if [ -z "$p" ]; then p=$(PATH="$EXTRA_PATH" command -v %s 2>/dev/null || true); inp=0; fi; if [ -n "$p" ]; then v=$(timeout 2 "$p" --version 2>&1 | head -n 1 | tr '\r\n' ' '); printf 'CLI|%s|%s|1|%%d|%%s|%%s\n' "$inp" "$p" "$v"; fi; `,
			safe, safe, spec.ID, safe)
	}

	// 检查常见用户目录是否存在于磁盘
	b.WriteString(`for d in "$HOME/.local/bin" "$HOME/.cargo/bin" "$HOME/.bun/bin" "$HOME/.npm-global/bin"; do if [ -d "$d" ]; then printf 'DIR|%s|1\n' "$d"; else printf 'DIR|%s|0\n' "$d"; fi; done; `)

	// 深度探测 WSL 内多版本运行时（nvm / fnm / rustup / uv / pyenv / go / java / php / bun）
	b.WriteString(`NVM_DIR="${NVM_DIR:-$HOME/.nvm}"; `)
	b.WriteString(`if [ -s "$NVM_DIR/nvm.sh" ] || [ -d "$NVM_DIR/versions/node" ]; then printf 'MGR|node|nvm|%s\n' "$NVM_DIR/nvm.sh"; for vd in "$NVM_DIR"/versions/node/*; do [ -x "$vd/bin/node" ] || continue; vn=$(basename "$vd"); act=0; if [ -n "$NVM_DEF_VER" ] && [ "$vn" = "$NVM_DEF_VER" ]; then act=1; fi; printf 'RT|node|nvm|%s|%d|%s|%s\n' "${vn#v}" "$act" "$vd" "$vd/bin/node"; done; fi; `)
	b.WriteString(`if [ -d "$HOME/.local/share/fnm/node-versions" ]; then printf 'MGR|node|fnm|%s\n' "$(command -v fnm 2>/dev/null || echo fnm)"; for vd in "$HOME/.local/share/fnm/node-versions"/*; do [ -x "$vd/installation/bin/node" ] || continue; vn=$(basename "$vd"); printf 'RT|node|fnm|%s|0|%s|%s\n' "${vn#v}" "$vd/installation" "$vd/installation/bin/node"; done; fi; `)
	b.WriteString(`if command -v rustup >/dev/null 2>&1; then printf 'MGR|rust|rustup|%s\n' "$(command -v rustup)"; rustup toolchain list -v 2>/dev/null | while IFS= read -r line; do tc=$(echo "$line" | awk '{print $1}'); [ -n "$tc" ] || continue; act=0; echo "$line" | grep -Eq 'default|active' && act=1; tp=$(echo "$line" | awk '{print $NF}'); [ -d "$tp" ] || tp="$HOME/.rustup/toolchains/$tc"; printf 'RT|rust|rustup|%s|%d|%s|%s\n' "$tc" "$act" "$tp" "$tp/bin/rustc"; done; fi; `)
	b.WriteString(`if command -v uv >/dev/null 2>&1; then printf 'MGR|python|uv|%s\n' "$(command -v uv)"; fi; `)
	b.WriteString(`if [ -d "$HOME/.local/share/uv/python" ]; then for pd in "$HOME/.local/share/uv/python"/*; do [ -x "$pd/bin/python3" ] || continue; pn=$(basename "$pd"); printf 'RT|python|uv|%s|0|%s|%s\n' "$pn" "$pd" "$pd/bin/python3"; done; fi; `)
	b.WriteString(`if command -v pyenv >/dev/null 2>&1; then printf 'MGR|python|pyenv|%s\n' "$(command -v pyenv)"; pg=$(pyenv global 2>/dev/null | head -n 1); for pd in "$HOME/.pyenv/versions"/*; do [ -x "$pd/bin/python" ] || continue; pn=$(basename "$pd"); act=0; [ "$pn" = "$pg" ] && act=1; printf 'RT|python|pyenv|%s|%d|%s|%s\n' "$pn" "$act" "$pd" "$pd/bin/python"; done; fi; `)
	b.WriteString(`if [ -x /usr/local/go/bin/go ]; then gv=""; [ -f /usr/local/go/VERSION ] && gv=$(head -n 1 /usr/local/go/VERSION 2>/dev/null); [ -z "$gv" ] && gv=$(timeout 2 /usr/local/go/bin/go version 2>/dev/null | head -n 1); printf 'RT|go|system|%s|1|/usr/local/go|/usr/local/go/bin/go\n' "$gv"; fi; `)
	b.WriteString(`if [ -d "$HOME/sdk" ]; then for gd in "$HOME"/sdk/go*; do [ -x "$gd/bin/go" ] || continue; gv=""; [ -f "$gd/VERSION" ] && gv=$(head -n 1 "$gd/VERSION" 2>/dev/null); [ -z "$gv" ] && gv=$(basename "$gd"); printf 'RT|go|sdk|%s|0|%s|%s\n' "$gv" "$gd" "$gd/bin/go"; done; fi; `)
	b.WriteString(`if [ -d /usr/lib/jvm ]; then for jd in /usr/lib/jvm/*; do [ -x "$jd/bin/java" ] || continue; jn=$(basename "$jd"); printf 'RT|java|system|%s|0|%s|%s\n' "$jn" "$jd" "$jd/bin/java"; done; fi; `)
	b.WriteString(`env 2>/dev/null | grep -Ev '^(PATH|LS_COLORS|_)=|^BASH_FUNC_' | head -n 50 | while IFS='=' read -r k v; do [ -n "$k" ] && printf 'WENV|%s|%s\n' "$k" "$v"; done; printf 'META|DONE|1\n'`)
	return b.String()
}

func shellSafeWord(s string) string {
	var out strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// parseWSLProbeOutput 解析 WSL 合并脚本的结构化行输出，构建 EnvReport
func parseWSLProbeOutput(env envscan.Environment, raw string, catalog []registry.AgentSpec) EnvReport {
	return parseWSLProbeOutputWithState(env, raw, catalog, false)
}

func parseWSLProbeOutputWithState(env envscan.Environment, raw string, catalog []registry.AgentSpec, incomplete bool) EnvReport {
	report := EnvReport{
		Env: env,
	}

	toolResults := map[string]ToolInfo{}
	cliResults := map[string]ToolInfo{}
	dirExists := map[string]bool{}
	rtByID := map[string][]RuntimeVersion{}
	mgrByID := map[string][2]string{} // [name, path]
	var wslVars []EnvVarEntry
	var proxy ProxyConfig

	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 7)
		switch parts[0] {
		case "META":
			if len(parts) < 3 {
				continue
			}
			switch parts[1] {
			case "ARCH":
				report.OSArch = "linux/" + strings.TrimSpace(parts[2])
			case "SHELL":
				report.Shell = strings.TrimSpace(parts[2])
			case "PATH":
				for _, seg := range strings.Split(parts[2], ":") {
					if s := strings.TrimSpace(seg); s != "" {
						report.PathEntries = append(report.PathEntries, s)
					}
				}
			case "NPM_REG":
				reg := strings.TrimSpace(parts[2])
				if strings.HasPrefix(reg, "http://") || strings.HasPrefix(reg, "https://") {
					report.NpmRegistry = reg
				}
			case "NPM_PREFIX":
				report.NpmGlobalPrefix = strings.TrimSpace(parts[2])
			}
		case "ENV":
			if len(parts) < 3 {
				continue
			}
			val := strings.TrimSpace(parts[2])
			switch parts[1] {
			case "HTTP_PROXY":
				proxy.EnvHTTPProxy = val
			case "HTTPS_PROXY":
				proxy.EnvHTTPSProxy = val
			case "ALL_PROXY":
				proxy.EnvAllProxy = val
			case "NO_PROXY":
				proxy.EnvNoProxy = val
			}
		case "TOOL":
			if len(parts) < 5 {
				continue
			}
			id := parts[1]
			found := parts[2] == "1"
			inPath := found
			pathStr := strings.TrimSpace(parts[3])
			rawVer := strings.TrimSpace(parts[4])
			// 兼容新 6 字段格式 TOOL|id|found|inPath|path|ver 与旧 5 字段格式
			if len(parts) >= 6 && (parts[3] == "0" || parts[3] == "1") {
				inPath = parts[3] == "1"
				pathStr = strings.TrimSpace(parts[4])
				rawVer = strings.TrimSpace(parts[5])
			}
			ts, ok := findToolSpec(id)
			if !ok {
				continue
			}
			ti := ToolInfo{
				ID:             ts.ID,
				Name:           ts.Name,
				Category:       ts.Category,
				Command:        ts.Commands[0],
				Installed:      found,
				InPath:         inPath,
				Status:         ToolStatusMissing,
				Path:           pathStr,
				RawVersion:     rawVer,
				Version:        ExtractVersion(rawVer),
				InstallCmdWin:  ts.InstallCmdWin,
				InstallCmdUnix: ts.InstallCmdUnix,
				DownloadURL:    ts.DownloadURL,
			}
			if found && inPath {
				ti.Status = ToolStatusOK
			} else if found {
				ti.Status = ToolStatusWarn
			}
			toolResults[id] = ti
		case "CLI":
			if len(parts) < 6 {
				continue
			}
			agentID := parts[1]
			cmd := parts[2]
			found := parts[3] == "1"
			inPath := found
			pathStr := strings.TrimSpace(parts[4])
			rawVer := strings.TrimSpace(parts[5])
			if len(parts) >= 7 && (parts[4] == "0" || parts[4] == "1") {
				inPath = parts[4] == "1"
				pathStr = strings.TrimSpace(parts[5])
				rawVer = strings.TrimSpace(parts[6])
			}
			if found {
				st := ToolStatusOK
				if !inPath {
					st = ToolStatusWarn
				}
				cliResults[agentID] = ToolInfo{
					ID:         "cli:" + agentID,
					AgentID:    agentID,
					Category:   "agent_cli",
					Command:    cmd,
					Installed:  true,
					InPath:     inPath,
					Status:     st,
					Path:       pathStr,
					RawVersion: rawVer,
					Version:    ExtractVersion(rawVer),
				}
			}
		case "DIR":
			if len(parts) >= 3 {
				dirExists[strings.TrimSpace(parts[1])] = parts[2] == "1"
			}
		case "MGR":
			if len(parts) >= 4 {
				mgrByID[strings.TrimSpace(parts[1])] = [2]string{strings.TrimSpace(parts[2]), strings.TrimSpace(parts[3])}
			}
		case "RT":
			if len(parts) >= 7 {
				rtID := strings.TrimSpace(parts[1])
				src := strings.TrimSpace(parts[2])
				rawVer := strings.TrimSpace(parts[3])
				active := parts[4] == "1"
				rootDir := strings.TrimSpace(parts[5])
				exePath := strings.TrimSpace(parts[6])
				ver := ExtractVersion(rawVer)
				if ver == "" {
					ver = rawVer
				}
				label := rawVer
				switchHint := ""
				canSwitch := false
				canUninstall := false
				switch {
				case rtID == "node" && src == "nvm":
					label = "v" + ver + " (nvm)"
					canSwitch = true
					canUninstall = !active
					switchHint = "nvm alias default v" + ver
				case rtID == "node" && src == "fnm":
					label = "v" + ver + " (fnm)"
					canSwitch = true
					canUninstall = !active
					switchHint = "fnm default " + ver
				case rtID == "rust" && src == "rustup":
					label = rawVer
					canSwitch = true
					canUninstall = !active
					switchHint = "rustup default " + rawVer
				case rtID == "python" && src == "pyenv":
					label = "Python " + ver + " (pyenv)"
					canSwitch = true
					canUninstall = !active
					switchHint = "pyenv global " + ver
				case rtID == "python" && src == "uv":
					label = "Python " + ver + " (uv)"
					canUninstall = !active
				default:
					label = runtimeDisplayName(rtID) + " " + ver + " (" + src + ")"
				}
				rtByID[rtID] = append(rtByID[rtID], RuntimeVersion{
					ID:           fmt.Sprintf("wsl:%s:%s:%s", rtID, src, rawVer),
					RuntimeID:    rtID,
					Version:      ver,
					Label:        label,
					Source:       src,
					RootDir:      rootDir,
					BinDir:       filepath.ToSlash(filepath.Dir(exePath)),
					Executable:   exePath,
					Active:       active,
					InPath:       active,
					CanSwitch:    canSwitch,
					CanUninstall: canUninstall,
					SwitchHint:   switchHint,
				})
			}
		case "WENV":
			if len(parts) >= 3 {
				k := strings.TrimSpace(parts[1])
				v := strings.TrimSpace(parts[2])
				if k != "" {
					wslVars = append(wslVars, EnvVarEntry{
						Name:       k,
						Value:      v,
						Expanded:   v,
						Scope:      ScopeUser,
						RegType:    "POSIX",
						IsPathLike: strings.HasPrefix(v, "/"),
						PathExists: strings.HasPrefix(v, "/"),
						IsSecret:   IsSensitiveEnvName(k),
					})
				}
			}
		}
	}

	report.Proxy = ResolveProxyConfig(proxy)

	for _, ts := range coreToolSpecs {
		switch ts.ID {
		case "winget", "scoop", "choco", "git_bash", "pwsh", "wsl", "wt", "nvm":
			continue
		}
		if ti, ok := toolResults[ts.ID]; ok {
			report.Tools = append(report.Tools, ti)
		} else {
			st := ToolStatusMissing
			detail := ""
			if incomplete {
				st = ToolStatusUnknown
				detail = i18n.T("t_envmgr_preflight_not_scanned")
			}
			report.Tools = append(report.Tools, ToolInfo{
				ID:             ts.ID,
				Name:           ts.Name,
				Category:       ts.Category,
				Command:        ts.Commands[0],
				Status:         st,
				Detail:         detail,
				InstallCmdWin:  ts.InstallCmdWin,
				InstallCmdUnix: ts.InstallCmdUnix,
				DownloadURL:    ts.DownloadURL,
			})
		}
	}

	for _, spec := range catalog {
		if strings.TrimSpace(spec.CLICommand) == "" {
			continue
		}
		if ti, ok := cliResults[spec.ID]; ok {
			ti.Name = spec.Name
			ti.DownloadURL = spec.Homepage
			report.AgentCLIs = append(report.AgentCLIs, ti)
		} else {
			st := ToolStatusMissing
			detail := ""
			if incomplete {
				st = ToolStatusUnknown
				detail = i18n.T("t_envmgr_preflight_not_scanned")
			}
			report.AgentCLIs = append(report.AgentCLIs, ToolInfo{
				ID:          "cli:" + spec.ID,
				AgentID:     spec.ID,
				Name:        spec.Name,
				Category:    "agent_cli",
				Command:     spec.CLICommand,
				Status:      st,
				Detail:      detail,
				DownloadURL: spec.Homepage,
			})
		}
	}

	// 组装 WSL PATH 目录体检项
	pathSet := map[string]bool{}
	for _, p := range report.PathEntries {
		pathSet[strings.TrimRight(p, "/")] = true
	}
	dirLabels := []struct {
		suffix string
		id     string
		label  string
		hint   string
	}{
		{"/.local/bin", "local_bin", "用户工具目录 (~/.local/bin)", "uv / Claude Code / pipx 等 CLI 默认安装位置"},
		{"/.cargo/bin", "cargo_bin", "Cargo 工具目录 (~/.cargo/bin)", "Rust / Cargo 全局工具目录"},
		{"/.bun/bin", "bun_bin", "Bun 全局目录 (~/.bun/bin)", "Bun 全局安装的 CLI 目录"},
		{"/.npm-global/bin", "npm_global", "npm 用户全局目录 (~/.npm-global/bin)", "自定义用户级 npm 全局安装目录"},
	}
	for dir, exists := range dirExists {
		for _, dl := range dirLabels {
			if strings.HasSuffix(dir, dl.suffix) {
				inPath := pathSet[strings.TrimRight(dir, "/")]
				report.PathDiags = append(report.PathDiags, PathDiagnostic{
					ID:           dl.id,
					Label:        dl.label,
					Dir:          dir,
					ExistsOnDisk: exists,
					InPath:       inPath,
					CanAutoFix:   false,
					Hint:         dl.hint,
				})
			}
		}
	}

	if report.NpmGlobalPrefix != "" {
		binDir := filepath.ToSlash(filepath.Join(report.NpmGlobalPrefix, "bin"))
		inPath := pathSet[strings.TrimRight(binDir, "/")]
		report.PathDiags = append(report.PathDiags, PathDiagnostic{
			ID:           "npm_prefix_bin",
			Label:        "npm 全局可执行目录",
			Dir:          binDir,
			ExistsOnDisk: true,
			InPath:       inPath,
			CanAutoFix:   false,
			Hint:         "通过 npm install -g 安装的 CLI（如 codex/gemini）所在目录",
		})
	}

	// 组装 WSL 多版本运行时组（Node / Python / Go / Rust / Java 等）
	groupMeta := []struct {
		id, name, toolID, verify, docs string
		supportsRemote                 bool
	}{
		{"node", "Node.js", "node", "node -v && npm -v", "https://nodejs.org/en/download", true},
		{"python", "Python", "python", "python3 --version", "https://www.python.org/downloads/", true},
		{"go", "Go", "go", "go version", "https://go.dev/dl/", true},
		{"rust", "Rust (rustup)", "rustc", "rustc --version && cargo --version", "https://rustup.rs", true},
		{"java", "Java (JDK)", "java", "java -version", "https://adoptium.net", true},
	}
	for _, gm := range groupMeta {
		vers := rtByID[gm.id]
		tInfo := toolResults[gm.toolID]
		// 若通过工具探测发现了系统安装版但多版本列表里未含该路径，补入
		if tInfo.Installed && tInfo.Path != "" {
			found := false
			for i := range vers {
				if vers[i].Executable == tInfo.Path || (tInfo.Version != "" && vers[i].Version == tInfo.Version && gm.id == "node") {
					if !vers[i].Active && vers[i].Executable == tInfo.Path {
						vers[i].Active = true
						vers[i].CanUninstall = false
					}
					found = true
					break
				}
			}
			if !found {
				vers = append(vers, RuntimeVersion{
					ID:         fmt.Sprintf("wsl:%s:system", gm.id),
					RuntimeID:  gm.id,
					Version:    tInfo.Version,
					Label:      gm.name + " " + tInfo.Version + " (system)",
					Source:     "system",
					RootDir:    filepath.ToSlash(filepath.Dir(filepath.Dir(tInfo.Path))),
					BinDir:     filepath.ToSlash(filepath.Dir(tInfo.Path)),
					Executable: tInfo.Path,
					Active:     tInfo.InPath,
					InPath:     tInfo.InPath,
				})
			}
		}
		sortWSLRuntimeVersionsDesc(vers)
		actVer := tInfo.Version
		actPath := tInfo.Path
		for _, v := range vers {
			if v.Active {
				if v.Version != "" {
					actVer = v.Version
				}
				if v.Executable != "" {
					actPath = v.Executable
				}
				break
			}
		}
		mgr := mgrByID[gm.id]
		if len(vers) > 0 || gm.id == "node" || gm.id == "python" || gm.id == "go" || gm.id == "rust" {
			report.RuntimeGroups = append(report.RuntimeGroups, RuntimeGroup{
				ID:             gm.id,
				Name:           gm.name,
				Category:       "language",
				Manager:        mgr[0],
				ManagerPath:    mgr[1],
				ActiveVersion:  actVer,
				ActivePath:     actPath,
				Versions:       vers,
				SupportsRemote: gm.supportsRemote,
				VerifyCmd:      gm.verify,
				DocsURL:        gm.docs,
			})
		}
	}

	// 组装 WSL 只读环境变量与 PATH 列表
	wslPathItems := make([]PathItem, 0, len(report.PathEntries))
	seenP := map[string]bool{}
	dupCnt := 0
	for i, seg := range report.PathEntries {
		dup := seenP[seg]
		if dup {
			dupCnt++
		}
		seenP[seg] = true
		wslPathItems = append(wslPathItems, PathItem{
			Index:       i,
			Scope:       ScopeUser,
			Raw:         seg,
			Expanded:    seg,
			Exists:      true,
			Duplicate:   dup,
			RuntimeHint: DetectPathRuntimeHint(seg),
		})
	}
	report.WinEnv = WinEnvState{
		Vars:        wslVars,
		PathItems:   wslPathItems,
		UserPathRaw: strings.Join(report.PathEntries, ":"),
		UserPathLen: len(strings.Join(report.PathEntries, ":")),
		DupPathCnt:  dupCnt,
	}
	return report
}
