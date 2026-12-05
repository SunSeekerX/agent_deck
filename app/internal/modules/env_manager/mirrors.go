package envmgr

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/i18n"
)

// BuiltinGoProxyPresets 提供常用 Go 模块代理镜像预设
var BuiltinGoProxyPresets = []NpmRegistryPreset{
	{ID: "goproxy_cn", Label: "七牛 goproxy.cn", URL: "https://goproxy.cn,direct", Hint: "国内高速 Go 模块代理"},
	{ID: "goproxy_ali", Label: "阿里云 GOPROXY", URL: "https://mirrors.aliyun.com/goproxy/,direct", Hint: "国内阿里云高速 Go 代理"},
	{ID: "goproxy_official", Label: "Go 官方源", URL: "https://proxy.golang.org,direct", Hint: "官方直连/海外环境推荐"},
}

// BuiltinPipPresets 提供常用 Python pip / uv 镜像预设
var BuiltinPipPresets = []NpmRegistryPreset{
	{ID: "pypi_tuna", Label: "清华 TUNA", URL: "https://pypi.tuna.tsinghua.edu.cn/simple", Hint: "国内高校高速 PyPI 镜像"},
	{ID: "pypi_ali", Label: "阿里云镜像", URL: "https://mirrors.aliyun.com/pypi/simple/", Hint: "国内阿里云 PyPI 镜像"},
	{ID: "pypi_tencent", Label: "腾讯云镜像", URL: "https://mirrors.cloud.tencent.com/pypi/simple", Hint: "国内腾讯云 PyPI 镜像"},
	{ID: "pypi_official", Label: "PyPI 官方源", URL: "https://pypi.org/simple", Hint: "官方默认 PyPI 源"},
}

// BuiltinRustupPresets 提供 Rustup 国内加速镜像预设
var BuiltinRustupPresets = []NpmRegistryPreset{
	{ID: "rust_rsproxy", Label: "字节 rsproxy", URL: "https://rsproxy.cn", Hint: "国内高速 Rustup 与 crates 镜像"},
	{ID: "rust_ustc", Label: "中科大 USTC", URL: "https://mirrors.ustc.edu.cn/rust-static", Hint: "国内高校 Rustup 镜像"},
	{ID: "rust_official", Label: "Rust 官方源", URL: "https://static.rust-lang.org", Hint: "恢复默认官方 Rustup 源"},
}

// BuiltinAptPresets 提供 WSL Ubuntu/Debian APT 镜像源只读/引导预设
var BuiltinAptPresets = []NpmRegistryPreset{
	{ID: "apt_tuna", Label: "清华 TUNA APT", URL: "https://mirrors.tuna.tsinghua.edu.cn/ubuntu/", Hint: "国内高校高速 Ubuntu/Debian APT 镜像（需在 WSL 终端以 sudo 备份后修改）"},
	{ID: "apt_ali", Label: "阿里云 APT", URL: "https://mirrors.aliyun.com/ubuntu/", Hint: "阿里云 Ubuntu/Debian APT 镜像（只读引导，绝不静默覆盖系统源）"},
	{ID: "apt_ustc", Label: "中科大 USTC APT", URL: "https://mirrors.ustc.edu.cn/ubuntu/", Hint: "中科大 Ubuntu/Debian APT 镜像"},
	{ID: "apt_official", Label: "Ubuntu 官方源", URL: "http://archive.ubuntu.com/ubuntu/", Hint: "官方默认 Ubuntu 源"},
}

// ProbeEcoMirrors 并发检测 npm / Go / pip / uv / Rustup（WSL 下额外包含 APT 只读探测）当前生效镜像源
func ProbeEcoMirrors(ctx context.Context, env envscan.Environment, winEnv WinEnvState, npmRegistry string) []EcoMirrorStatus {
	if env.Kind == envscan.KindWSL {
		return probeWSLEcoMirrors(ctx, env, npmRegistry)
	}

	var goProxy, pipIndex string
	var goAvail, pipAvail, uvAvail, rustAvail bool

	_, errGo := exec.LookPath("go")
	goAvail = errGo == nil
	_, errPy := exec.LookPath("python")
	if errPy != nil {
		_, errPy = exec.LookPath("python3")
	}
	pipAvail = errPy == nil
	_, errUV := exec.LookPath("uv")
	uvAvail = errUV == nil
	_, errRust := exec.LookPath("rustup")
	rustAvail = errRust == nil

	var wg sync.WaitGroup
	if goAvail {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if out, err := runCmdHiddenCross(ctx, 2*time.Second, "go", "env", "GOPROXY"); err == nil {
				goProxy = strings.TrimSpace(firstLineCross(out))
			}
		}()
	}
	if pipAvail {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pipIndex = readPipIniIndexURL(env)
			if pipIndex == "" {
				if out, err := runCmdHiddenCross(ctx, 2*time.Second, "pip", "config", "get", "global.index-url"); err == nil {
					line := strings.TrimSpace(firstLineCross(out))
					if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
						pipIndex = line
					}
				}
			}
		}()
	}
	wg.Wait()

	uvIndex := lookupVarFromWinEnv(winEnv, "UV_DEFAULT_INDEX")
	rustDist := lookupVarFromWinEnv(winEnv, "RUSTUP_DIST_SERVER")

	return []EcoMirrorStatus{
		{
			EcoID:        "npm",
			Name:         "npm / Node.js",
			CurrentURL:   npmRegistry,
			ConfigTarget: "npm config set registry",
			Available:    npmRegistry != "",
			Presets:      OrderedNpmRegistries(),
		},
		{
			EcoID:        "go",
			Name:         "Go (GOPROXY)",
			CurrentURL:   goProxy,
			ConfigTarget: "go env -w GOPROXY",
			Available:    goAvail,
			Presets:      BuiltinGoProxyPresets,
		},
		{
			EcoID:        "pip",
			Name:         "Python pip",
			CurrentURL:   pipIndex,
			ConfigTarget: pipConfigPath(env),
			Available:    pipAvail,
			Presets:      BuiltinPipPresets,
		},
		{
			EcoID:        "uv",
			Name:         "uv (UV_DEFAULT_INDEX)",
			CurrentURL:   uvIndex,
			ConfigTarget: `HKCU\Environment\UV_DEFAULT_INDEX`,
			Available:    uvAvail,
			Presets:      BuiltinPipPresets,
		},
		{
			EcoID:        "rustup",
			Name:         "Rust (RUSTUP_DIST_SERVER)",
			CurrentURL:   rustDist,
			ConfigTarget: `HKCU\Environment\RUSTUP_DIST_SERVER`,
			Available:    rustAvail,
			Presets:      BuiltinRustupPresets,
		},
	}
}

// SwitchEcoMirror 一键切换指定开发生态的镜像源配置
func SwitchEcoMirror(ctx context.Context, env envscan.Environment, ecoID, mirrorURL, snapDir string) error {
	u := strings.TrimSpace(mirrorURL)
	if env.Kind == envscan.KindWSL {
		return switchWSLEcoMirror(ctx, env, ecoID, u)
	}
	switch ecoID {
	case "npm":
		return SetNpmRegistry(ctx, env, u)
	case "go":
		if u == "" {
			return i18n.NewError("t_err_envmgr_mirror_empty", "Mirror URL cannot be empty", nil, nil)
		}
		out, err := runCmdHiddenCross(ctx, 5*time.Second, "go", "env", "-w", "GOPROXY="+u)
		if err != nil {
			return fmt.Errorf("go env -w GOPROXY failed: %s (%w)", strings.TrimSpace(out), err)
		}
		return nil
	case "pip":
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return i18n.NewError("t_err_envmgr_npm_reg_invalid_url", "Mirror URL must start with http:// or https://: {url}", i18n.Args{"url": u}, nil)
		}
		return writePipIniIndexURL(env, u)
	case "uv":
		if u == "" || strings.EqualFold(u, "https://pypi.org/simple") {
			_, err := DeleteEnvVarWithBackup(ScopeUser, "UV_DEFAULT_INDEX", snapDir)
			return err
		}
		_, err := SetEnvVarWithBackup(ScopeUser, "UV_DEFAULT_INDEX", u, "REG_SZ", snapDir)
		return err
	case "rustup":
		if u == "" || strings.Contains(strings.ToLower(u), "static.rust-lang.org") {
			_, err := ApplyEnvBatchWithBackup([]EnvVarChange{
				{Scope: ScopeUser, Name: "RUSTUP_DIST_SERVER", Delete: true},
				{Scope: ScopeUser, Name: "RUSTUP_UPDATE_ROOT", Delete: true},
			}, "Reset Rustup mirror to official", snapDir)
			return err
		}
		updateRoot := strings.TrimRight(u, "/") + "/rustup"
		_, err := ApplyEnvBatchWithBackup([]EnvVarChange{
			{Scope: ScopeUser, Name: "RUSTUP_DIST_SERVER", Value: u, RegType: "REG_SZ"},
			{Scope: ScopeUser, Name: "RUSTUP_UPDATE_ROOT", Value: updateRoot, RegType: "REG_SZ"},
		}, "Switch Rustup mirror to "+u, snapDir)
		return err
	default:
		return fmt.Errorf("unsupported ecosystem: %s", ecoID)
	}
}

func pipConfigPath(env envscan.Environment) string {
	if runtime.GOOS == "windows" {
		base := env.AppDataDir
		if base == "" {
			base = os.Getenv("APPDATA")
		}
		if base != "" {
			return filepath.Join(base, "pip", "pip.ini")
		}
	}
	if env.HomeDir != "" {
		return filepath.Join(env.HomeDir, ".config", "pip", "pip.conf")
	}
	return "pip.ini"
}

func readPipIniIndexURL(env envscan.Environment) string {
	p := pipConfigPath(env)
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "index-url") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func writePipIniIndexURL(env envscan.Environment, indexURL string) error {
	p := pipConfigPath(env)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	var lines []string
	if b, err := os.ReadFile(p); err == nil {
		lines = strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	}
	updated := false
	inGlobal := false
	hasGlobal := false
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			inGlobal = strings.EqualFold(t, "[global]")
			if inGlobal {
				hasGlobal = true
			}
			continue
		}
		if inGlobal {
			if k, _, ok := strings.Cut(t, "="); ok && strings.EqualFold(strings.TrimSpace(k), "index-url") {
				lines[i] = "index-url = " + indexURL
				updated = true
			}
		}
	}
	if !updated {
		if !hasGlobal {
			lines = append(lines, "[global]", "index-url = "+indexURL)
		} else {
			out := make([]string, 0, len(lines)+1)
			inserted := false
			for _, raw := range lines {
				out = append(out, raw)
				if !inserted && strings.EqualFold(strings.TrimSpace(raw), "[global]") {
					out = append(out, "index-url = "+indexURL)
					inserted = true
				}
			}
			lines = out
		}
	}
	content := strings.TrimSpace(strings.Join(lines, "\n")) + "\n"
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func lookupVarFromWinEnv(winEnv WinEnvState, name string) string {
	for _, scope := range []EnvVarScope{ScopeUser, ScopeMachine} {
		for _, v := range winEnv.Vars {
			if v.Scope == scope && strings.EqualFold(v.Name, name) {
				return strings.TrimSpace(v.Expanded)
			}
		}
	}
	return strings.TrimSpace(os.Getenv(name))
}

func firstLineCross(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(strings.TrimSuffix(l, "\r")); t != "" {
			return t
		}
	}
	return ""
}

// --- WSL 多生态镜像探测与安全切换（npm / go / pip / uv / rustup / apt 引导） ---

func probeWSLEcoMirrors(ctx context.Context, env envscan.Environment, npmFallback string) []EcoMirrorStatus {
	if runtime.GOOS != "windows" {
		return ParseWSLMirrorProbeOutput("", npmFallback)
	}
	script := wslInitManagersPrefix + `
npm_avail=0; npm_val=""
if command -v npm >/dev/null 2>&1; then npm_avail=1; npm_val=$(npm config get registry 2>/dev/null | head -n 1); fi
printf 'MIRROR|npm|%s|%s\n' "$npm_avail" "$npm_val"

go_avail=0; go_val=""
if command -v go >/dev/null 2>&1; then go_avail=1; go_val=$(go env GOPROXY 2>/dev/null | head -n 1); fi
printf 'MIRROR|go|%s|%s\n' "$go_avail" "$go_val"

pip_avail=0; pip_val=""
if command -v pip3 >/dev/null 2>&1 || command -v pip >/dev/null 2>&1 || command -v python3 >/dev/null 2>&1; then
  pip_avail=1
  if [ -f "$HOME/.config/pip/pip.conf" ]; then
    pip_val=$(awk -F= '/^[[:space:]]*index-url[[:space:]]*=/{gsub(/^[[:space:]]+|[[:space:]]+$/, "", $2); print $2; exit}' "$HOME/.config/pip/pip.conf" 2>/dev/null)
  fi
  if [ -z "$pip_val" ] && command -v pip3 >/dev/null 2>&1; then
    pip_val=$(pip3 config get global.index-url 2>/dev/null | head -n 1)
  fi
fi
printf 'MIRROR|pip|%s|%s\n' "$pip_avail" "$pip_val"

uv_avail=0; uv_val="${UV_DEFAULT_INDEX:-}"
if command -v uv >/dev/null 2>&1; then
  uv_avail=1
  if [ -z "$uv_val" ] && [ -f "$HOME/.config/uv/uv.toml" ]; then
    uv_val=$(awk -F= '/^[[:space:]]*url[[:space:]]*=/{gsub(/["'"'"'[:space:]]/, "", $2); print $2; exit}' "$HOME/.config/uv/uv.toml" 2>/dev/null)
  fi
fi
printf 'MIRROR|uv|%s|%s\n' "$uv_avail" "$uv_val"

rust_avail=0; rust_val="${RUSTUP_DIST_SERVER:-}"
if command -v rustup >/dev/null 2>&1; then
  rust_avail=1
  if [ -z "$rust_val" ] && [ -f "$HOME/.config/agent_deck/rustup_mirror.sh" ]; then
    rust_val=$(awk -F= '/RUSTUP_DIST_SERVER=/{gsub(/["'"'"'[:space:]]/, "", $2); print $2; exit}' "$HOME/.config/agent_deck/rustup_mirror.sh" 2>/dev/null)
  fi
fi
printf 'MIRROR|rustup|%s|%s\n' "$rust_avail" "$rust_val"

apt_avail=0; apt_val=""
if command -v apt-get >/dev/null 2>&1 || [ -f /etc/apt/sources.list ] || [ -f /etc/apt/sources.list.d/ubuntu.sources ]; then
  apt_avail=1
  if [ -f /etc/apt/sources.list.d/ubuntu.sources ]; then
    apt_val=$(awk '/^[[:space:]]*URIs:[[:space:]]*/{print $2; exit}' /etc/apt/sources.list.d/ubuntu.sources 2>/dev/null)
  fi
  if [ -z "$apt_val" ] && [ -f /etc/apt/sources.list ]; then
    apt_val=$(awk '/^[[:space:]]*deb[[:space:]]/{for(i=2;i<=NF;i++){if($i ~ /^https?:\/\//){print $i; exit}}}' /etc/apt/sources.list 2>/dev/null)
  fi
fi
printf 'MIRROR|apt|%s|%s\n' "$apt_avail" "$apt_val"
`
	out, _ := runWSLCommandCross(ctx, 8*time.Second, env, script)
	return ParseWSLMirrorProbeOutput(out, npmFallback)
}

// ParseWSLMirrorProbeOutput 解析 WSL 镜像探测脚本输出为结构化多生态镜像状态列表
func ParseWSLMirrorProbeOutput(out, npmFallback string) []EcoMirrorStatus {
	type probed struct {
		avail bool
		val   string
	}
	found := map[string]probed{}
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		parts := strings.SplitN(line, "|", 4)
		if len(parts) != 4 || parts[0] != "MIRROR" {
			continue
		}
		v := strings.TrimSpace(parts[3])
		if strings.EqualFold(v, "undefined") {
			v = ""
		}
		found[parts[1]] = probed{
			avail: parts[2] == "1",
			val:   v,
		}
	}

	npm := found["npm"]
	if npm.val == "" {
		npm.val = strings.TrimSpace(npmFallback)
	}
	if npm.val != "" {
		npm.avail = true
	}

	goM := found["go"]
	pipM := found["pip"]
	uvM := found["uv"]
	rustM := found["rustup"]
	aptM := found["apt"]

	return []EcoMirrorStatus{
		{
			EcoID:        "npm",
			Name:         "npm / Node.js",
			CurrentURL:   npm.val,
			ConfigTarget: "npm config set registry (WSL)",
			Available:    npm.avail,
			Presets:      OrderedNpmRegistries(),
		},
		{
			EcoID:        "go",
			Name:         "Go (GOPROXY)",
			CurrentURL:   goM.val,
			ConfigTarget: "go env -w GOPROXY (WSL)",
			Available:    goM.avail,
			Presets:      BuiltinGoProxyPresets,
		},
		{
			EcoID:        "pip",
			Name:         "Python pip",
			CurrentURL:   pipM.val,
			ConfigTarget: "~/.config/pip/pip.conf",
			Available:    pipM.avail,
			Presets:      BuiltinPipPresets,
		},
		{
			EcoID:        "uv",
			Name:         "uv (uv.toml)",
			CurrentURL:   uvM.val,
			ConfigTarget: "~/.config/uv/uv.toml",
			Available:    uvM.avail,
			Presets:      BuiltinPipPresets,
		},
		{
			EcoID:        "rustup",
			Name:         "Rust (RUSTUP_DIST_SERVER)",
			CurrentURL:   rustM.val,
			ConfigTarget: "~/.config/agent_deck/rustup_mirror.sh",
			Available:    rustM.avail,
			Presets:      BuiltinRustupPresets,
		},
		{
			EcoID:        "apt",
			Name:         "APT (Ubuntu / Debian)",
			CurrentURL:   aptM.val,
			ConfigTarget: "/etc/apt/sources.list (read-only / guided)",
			Available:    aptM.avail,
			Presets:      BuiltinAptPresets,
		},
	}
}

func sanitizeWSLMirrorURL(u string) (string, error) {
	u = strings.TrimSpace(u)
	if u == "" {
		return "", i18n.NewError("t_err_envmgr_mirror_empty", "Mirror URL cannot be empty", nil, nil)
	}
	if strings.ContainsAny(u, "\r\n\x00'\"`$;|&<> \t") {
		return "", i18n.NewError("t_err_envmgr_npm_reg_invalid_url", "Mirror URL must start with http:// or https://: {url}", i18n.Args{"url": u}, nil)
	}
	return u, nil
}

func switchWSLEcoMirror(ctx context.Context, env envscan.Environment, ecoID, mirrorURL string) error {
	switch ecoID {
	case "npm":
		return SetNpmRegistry(ctx, env, mirrorURL)
	case "go":
		u, err := sanitizeWSLMirrorURL(mirrorURL)
		if err != nil {
			return err
		}
		script := wslInitManagersPrefix + fmt.Sprintf(`go env -w GOPROXY='%s'`, u)
		out, err := runWSLCommandCross(ctx, 8*time.Second, env, script)
		if err != nil {
			return fmt.Errorf("WSL go env -w GOPROXY failed: %s (%w)", strings.TrimSpace(out), err)
		}
		return nil
	case "pip":
		u, err := sanitizeWSLMirrorURL(mirrorURL)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return i18n.NewError("t_err_envmgr_npm_reg_invalid_url", "Mirror URL must start with http:// or https://: {url}", i18n.Args{"url": u}, nil)
		}
		script := fmt.Sprintf(`set -e
mkdir -p "$HOME/.config/pip"
cfg="$HOME/.config/pip/pip.conf"
[ -f "$cfg" ] && cp -f "$cfg" "$cfg.bak"
tmp="$cfg.tmp.$$"
cat <<'EOF_AGENTDECK_PIP' > "$tmp"
[global]
index-url = %s
EOF_AGENTDECK_PIP
mv -f "$tmp" "$cfg"
`, u)
		out, err := runWSLCommandCross(ctx, 8*time.Second, env, script)
		if err != nil {
			return fmt.Errorf("WSL pip.conf update failed: %s (%w)", strings.TrimSpace(out), err)
		}
		return nil
	case "uv":
		u, err := sanitizeWSLMirrorURL(mirrorURL)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return i18n.NewError("t_err_envmgr_npm_reg_invalid_url", "Mirror URL must start with http:// or https://: {url}", i18n.Args{"url": u}, nil)
		}
		var script string
		if strings.EqualFold(strings.TrimRight(u, "/"), "https://pypi.org/simple") {
			script = `set -e
cfg="$HOME/.config/uv/uv.toml"
if [ -f "$cfg" ]; then cp -f "$cfg" "$cfg.bak"; rm -f "$cfg"; fi
`
		} else {
			script = fmt.Sprintf(`set -e
mkdir -p "$HOME/.config/uv"
cfg="$HOME/.config/uv/uv.toml"
[ -f "$cfg" ] && cp -f "$cfg" "$cfg.bak"
tmp="$cfg.tmp.$$"
cat <<'EOF_AGENTDECK_UV' > "$tmp"
[[index]]
url = "%s"
default = true
EOF_AGENTDECK_UV
mv -f "$tmp" "$cfg"
`, u)
		}
		out, err := runWSLCommandCross(ctx, 8*time.Second, env, script)
		if err != nil {
			return fmt.Errorf("WSL uv.toml update failed: %s (%w)", strings.TrimSpace(out), err)
		}
		return nil
	case "rustup":
		u, err := sanitizeWSLMirrorURL(mirrorURL)
		if err != nil {
			return err
		}
		var script string
		if strings.Contains(strings.ToLower(u), "static.rust-lang.org") {
			script = `set -e
cfg="$HOME/.config/agent_deck/rustup_mirror.sh"
if [ -f "$cfg" ]; then cp -f "$cfg" "$cfg.bak"; rm -f "$cfg"; fi
`
		} else {
			updateRoot := strings.TrimRight(u, "/") + "/rustup"
			script = fmt.Sprintf(`set -e
mkdir -p "$HOME/.config/agent_deck"
cfg="$HOME/.config/agent_deck/rustup_mirror.sh"
[ -f "$cfg" ] && cp -f "$cfg" "$cfg.bak"
tmp="$cfg.tmp.$$"
cat <<'EOF_AGENTDECK_RUSTUP' > "$tmp"
export RUSTUP_DIST_SERVER="%s"
export RUSTUP_UPDATE_ROOT="%s"
EOF_AGENTDECK_RUSTUP
mv -f "$tmp" "$cfg"
`, u, updateRoot)
		}
		out, err := runWSLCommandCross(ctx, 8*time.Second, env, script)
		if err != nil {
			return fmt.Errorf("WSL rustup mirror snippet update failed: %s (%w)", strings.TrimSpace(out), err)
		}
		return nil
	case "apt":
		return i18n.NewError(
			"t_err_envmgr_apt_readonly_guided",
			"APT sources (/etc/apt/sources.list) require root privileges and are read-only here. Back up the file and apply {url} manually in your WSL terminal.",
			i18n.Args{"url": mirrorURL},
			nil,
		)
	default:
		return fmt.Errorf("unsupported WSL ecosystem: %s", ecoID)
	}
}
