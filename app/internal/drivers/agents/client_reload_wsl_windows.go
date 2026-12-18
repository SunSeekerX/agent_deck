//go:build windows

package registry

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"golang.org/x/sys/windows"
)

type wslCodexDaemonRestartOptions struct {
	EnvVars         map[string]string
	Home, CodexHome string
	Expected        DaemonPIDRecord
}

var (
	runWSLReloadProbe        = runHiddenCmdInJob
	runWSLCodexDaemonRestart = runWSLCodexDaemonRestartNoJob
	lookupWSLCodexEnv        = probeLiveWSLEnvCtx
)

type lockedBoundedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *lockedBoundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if remaining := b.limit - b.buf.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.buf.Write(p)
	}
	return n, nil
}

func (b *lockedBoundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// resolveSystemWSLExecutable 定位受信任的系统 wsl.exe 绝对路径，严格拒绝 exec.ErrDot 与相对路径。
func resolveSystemWSLExecutable() (string, error) {
	if sysDir, err := windows.GetSystemDirectory(); err == nil && strings.TrimSpace(sysDir) != "" {
		cand := filepath.Join(sysDir, "wsl.exe")
		if filepath.IsAbs(cand) {
			return cand, nil
		}
	}
	return "", fmt.Errorf("system wsl.exe is unavailable")
}

// runWSLCodexDaemonRestartNoJob 严守 DEC.md 守护进程约束：
// 绝不绑定 KILL_ON_JOB_CLOSE Job Object、绝不在退出时调用 TerminateJobObject，
// 仅依赖统一 context 预算 + WaitDelay 回收超时卡死的 wsl.exe，且强制使用受信任的系统 wsl.exe 绝对路径。
func runWSLCodexDaemonRestartNoJob(ctx context.Context, script string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	wslExe, err := resolveSystemWSLExecutable()
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, wslExe, args...)
	cmd.Stdin = strings.NewReader(script)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	cmd.WaitDelay = 2 * time.Second
	outBuf := &lockedBoundedBuffer{limit: 128 * 1024}
	cmd.Stdout = outBuf
	cmd.Stderr = outBuf
	runErr := cmd.Run()
	return strings.TrimSpace(outBuf.String()), runErr
}

func sanitizeWSLExecPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasSuffix(trimmed, " (deleted)") {
		return ""
	}
	if !strings.HasPrefix(trimmed, "/") || strings.ContainsAny(trimmed, "\r\n\x00") {
		return ""
	}
	return trimmed
}

func sanitizeWSLPathEnv(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return ""
	}
	return trimmed
}

// 只转交当前 provider 引用的认证项和代理。预检与其它候选程序不接触这些值。
func codexDaemonEnv(config []byte, login map[string]string) (map[string]string, error) {
	doc, err := formats.ParseTOML(string(config))
	if err != nil {
		return nil, fmt.Errorf("cannot parse Codex config.toml; restart manually")
	}
	provider := stringField(doc, "model_provider")
	if profile := mapField(mapField(doc, "profiles"), stringField(doc, "profile")); profile != nil {
		if id := stringField(profile, "model_provider"); id != "" {
			provider = id
		}
	}
	table := mapField(mapField(doc, "model_providers"), provider)
	keys := []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "all_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR", "CODEX_CA_CERTIFICATE", "OPENAI_BASE_URL"}
	if provider == "" || provider == "openai" {
		keys = append(keys, "OPENAI_API_KEY", "CODEX_API_KEY")
	}
	if key := stringField(table, "env_key"); key != "" {
		if login[key] == "" {
			return nil, fmt.Errorf("Codex provider credential is missing in the login shell; restart manually")
		}
		keys = append(keys, key)
	}
	for _, value := range mapField(table, "env_http_headers") {
		if key, ok := value.(string); ok {
			keys = append(keys, key)
		}
	}
	out := make(map[string]string)
	for _, key := range keys {
		if val := login[key]; val != "" {
			if !shellEnvKeyRe.MatchString(key) || key == "CODEX_HOME" || key == "HOME" || key == "PATH" || key == "IFS" || strings.HasPrefix(key, "LD_") || key == "BASH_ENV" || key == "ENV" {
				return nil, fmt.Errorf("unsafe Codex provider environment reference; restart manually")
			}
			out[key] = val
		}
	}
	return out, nil
}

// 入口由 env -i 隔离。凭据只在通过内核身份校验后交给 /proc 中正在运行的镜像。
func buildWSLCodexDaemonRestartScript(opts wslCodexDaemonRestartOptions) string {
	var sb strings.Builder
	prev := opts.Expected
	sb.WriteString("set -eu\ncd /\nexport HOME=" + shSingleQuote(opts.Home) + "\nexport CODEX_HOME=" + shSingleQuote(opts.CodexHome) + "\n")
	sb.WriteString("target_pid=" + strconv.Itoa(prev.PID) + "\nboot=" + shSingleQuote(prev.BootID) + "\nticks=" + strconv.FormatUint(prev.StartTicks, 10) + "\n")
	sb.WriteString("pid_record=" + shSingleQuote(strings.TrimRight(prev.pidRecord, "\n")) + "\n")
	sb.WriteString("login_path=" + shSingleQuote(sanitizeWSLPathEnv(opts.EnvVars["PATH"])) + "\n")
	sb.WriteString(`check_target() (
  IFS= read -r live_boot < /proc/sys/kernel/random/boot_id || exit 1
  [ "$live_boot" = "$boot" ] || exit 1
  live_record=$(/bin/cat "$CODEX_HOME/app-server-daemon/daemon.pid") || exit 1
  [ "$live_record" = "$pid_record" ] || exit 1
  IFS= read -r stat_raw < "/proc/$target_pid/stat" || exit 1
  stat_tail=${stat_raw##*')'}
  set -f
  set -- $stat_tail
  [ "$#" -ge 20 ] && [ "$1" != Z ] && [ "$1" != X ] || exit 1
  shift 19
  [ "$1" = "$ticks" ]
)
require_target() {
  check_target || { echo 'Codex daemon identity changed or unavailable; re-check processes' >&2; exit 1; }
}
require_target
`)
	keys := make([]string, 0, len(opts.EnvVars))
	for k := range opts.EnvVars {
		if k != "PATH" {
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		sort.Strings(keys)
		sb.WriteString(`[ -x "/proc/$target_pid/exe" ] || { echo 'Cannot verify Codex executable; restart manually' >&2; exit 1; }
require_target
export PATH="${login_path:+$login_path:}/usr/bin:/bin"
`)
		for _, k := range keys {
			sb.WriteString("export " + k + "=" + shSingleQuote(opts.EnvVars[k]) + "\n")
		}
		sb.WriteString("exec \"/proc/" + strconv.Itoa(prev.PID) + "/exe\" app-server daemon restart </dev/null\n")
		return sb.String()
	}
	sb.WriteString(`tried="
"
try_candidate() {
  cand=$1
  case "$cand" in /mnt/[a-zA-Z]/*) return 0 ;; /*) ;; *) return 0 ;; esac
  [ -f "$cand" ] && [ -x "$cand" ] || return 0
  case "$tried" in *"
$cand
"*) return 0 ;; esac
  tried="${tried}${cand}
"
  bin_path="${cand%/*}:${login_path:+$login_path:}/usr/bin:/bin"
  help=$(PATH="$bin_path" /usr/bin/timeout -k 1 4 "$cand" app-server daemon --help </dev/null 2>/dev/null) || return 0
  case "$help" in *restart*) ;; *) return 0 ;; esac
  require_target
  export PATH="$bin_path"
  exec "$cand" app-server daemon restart </dev/null
}
rest=$login_path
while [ -n "$rest" ]; do
  case "$rest" in
    *:*) dir=${rest%%:*}; rest=${rest#*:} ;;
    *) dir=$rest; rest="" ;;
  esac
  case "$dir" in /*) try_candidate "${dir%/}/codex" ;; esac
done
for d in "$HOME/.local/bin" "$HOME/.npm-global/bin" "$HOME/.local/share/pnpm" "$HOME/.volta/bin" "$HOME/.bun/bin" "$HOME/.cargo/bin" "$HOME/go/bin" /usr/local/bin /usr/bin /bin; do
  try_candidate "$d/codex"
done
for cand in "$HOME"/.nvm/versions/node/*/bin/codex "$HOME"/.local/share/fnm/node-versions/*/installation/bin/codex "$HOME"/.fnm/node-versions/*/installation/bin/codex; do
  try_candidate "$cand"
done
try_candidate "$CODEX_HOME/packages/app-server-daemon/current/bin/codex"
require_target
exec "/proc/$target_pid/exe" app-server daemon restart </dev/null
`)
	return sb.String()
}

func formatCodexDaemonRestartError(output string, err error) string {
	trimmed := strings.TrimSpace(output)
	if trimmed != "" {
		lines := strings.Split(trimmed, "\n")
		var nonJSON []string
		for _, ln := range lines {
			s := strings.TrimSpace(ln)
			if s == "" {
				continue
			}
			if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
				continue
			}
			nonJSON = append(nonJSON, s)
		}
		detail := trimmed
		if len(nonJSON) > 0 {
			detail = strings.Join(nonJSON, "\n")
		}
		if len(detail) > 400 {
			detail = detail[:400] + "..."
		}
		return detail
	}
	if err != nil {
		return err.Error()
	}
	return "codex app-server daemon restart failed"
}

func listWSLReloadProcesses(env envscan.Environment) ([]ProcessRecord, error) {
	return listWSLReloadProcessesCtx(context.Background(), env)
}

func listWSLReloadProcessesCtx(ctx context.Context, env envscan.Environment) ([]ProcessRecord, error) {
	if strings.TrimSpace(env.Distro) == "" || strings.TrimSpace(env.HomeDir) == "" || extractWSLUser(env) == "" {
		return nil, fmt.Errorf("incomplete WSL distribution or user identity")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("WSL process inspection failed: %w", err)
	}
	budget := 8 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		rem := time.Until(dl)
		if rem <= 0 {
			return nil, fmt.Errorf("WSL process inspection failed: %w", context.DeadlineExceeded)
		}
		if rem < budget {
			budget = rem
		}
	}
	args := []string{"-d", env.Distro, "-u", extractWSLUser(env), "--cd", "/", "-e", "/bin/sh", "-s"}
	subCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// Linux timeout 同时限制 WSL 内部后代；Windows Job Object 回收本次只读探针 wsl.exe。
	script := "export PATH=/usr/bin:/bin\nexec setsid -w timeout -k 1 5 /bin/sh -c " + shSingleQuote(wslReloadProcessScript) + " </dev/null\n"
	exe, err := resolveSystemWSLExecutable()
	if err != nil {
		return nil, err
	}
	raw, err := runWSLReloadProbe(subCtx, budget, script, exe, args...)
	if err != nil {
		return nil, fmt.Errorf("WSL process inspection failed: %w", err)
	}
	return parseWSLReloadSnapshot(raw)
}

const wslReloadProcessScript = `set -eu
if [ -x /usr/bin/python3 ]; then
  exec /usr/bin/python3 -I -c '
import base64, os, subprocess, sys
uid_s = str(os.getuid())
targets = {"codex","claude","node","code","code-insiders","cursor","bash","sh","dash","zsh","fish","pwsh"}
out = sys.stdout.buffer
def rd(p):
    with open(p, "rb") as f:
        return f.read()
boot_id = rd("/proc/sys/kernel/random/boot_id").decode("utf-8", "replace").strip()
boot_time = ""
for ln in rd("/proc/stat").decode("utf-8", "replace").splitlines():
    if ln.startswith("btime "):
        ps = ln.split()
        if len(ps) >= 2:
            boot_time = ps[1]
        break
hz = str(os.sysconf("SC_CLK_TCK"))
out.write(("AGENT_DECK_RELOAD_V1\0" + boot_id + "\0" + boot_time + "\0" + hz + "\0").encode("utf-8"))
for d in os.listdir("/proc"):
    if not d.isdigit():
        continue
    base = "/proc/" + d
    try:
        name = rd(base + "/comm").decode("utf-8", "replace").splitlines()[0]
    except Exception:
        continue
    try:
        st_lines = rd(base + "/status").decode("utf-8", "replace").splitlines()
    except Exception:
        continue
    owner_ok = False
    for ln in st_lines:
        if ln.startswith("Uid:"):
            ps = ln.split()
            if len(ps) >= 3 and ps[1] == uid_s and ps[2] == uid_s:
                owner_ok = True
            break
    if not owner_ok:
        continue
    try:
        exe = os.readlink(base + "/exe")
    except Exception:
        exe = ""
    if exe:
        name = exe.rsplit("/", 1)[-1]
        if name.endswith(" (deleted)"):
            name = name[:-10]
    if name not in targets:
        continue
    try:
        before = rd(base + "/stat").decode("utf-8", "replace").rstrip("\r\n")
    except Exception:
        continue
    try:
        command = base64.b64encode(rd(base + "/cmdline")).decode("ascii")
    except Exception:
        command = ""
    try:
        fd1 = os.readlink(base + "/fd/1")
    except Exception:
        fd1 = ""
    if fd1.startswith("pipe:") or fd1.startswith("socket:"):
        output_kind = "pipe"
    elif fd1 == "":
        output_kind = "unknown"
    elif fd1.startswith("/dev/pts/") or fd1.startswith("/dev/tty"):
        output_kind = "terminal"
    else:
        output_kind = "file"
    origin = ""
    if name == "claude":
        try:
            if b"CLAUDE_CODE_ENTRYPOINT=claude-vscode" in rd(base + "/environ").split(b"\0"):
                origin = "claude-vscode"
        except Exception:
            origin = ""
    started = ""
    if name == "codex":
        try:
            started = subprocess.check_output(["ps", "-o", "lstart=", "-p", d], stderr=subprocess.DEVNULL).decode("utf-8", "replace").strip()
        except Exception:
            started = ""
    try:
        after = rd(base + "/stat").decode("utf-8", "replace").rstrip("\r\n")
    except Exception:
        continue
    rec = "P\0" + d + "\0" + name + "\0" + exe + "\0" + before + "\0" + command + "\0" + started + "\0" + after + "\0" + output_kind + "\0" + origin + "\0"
    out.write(rec.encode("utf-8", "surrogateescape"))
out.write(b"AGENT_DECK_RELOAD_END\0")
out.flush()
'
fi
uid=$(id -u)
IFS= read -r boot_id < /proc/sys/kernel/random/boot_id
boot_time=''
while read -r k v _; do
  if [ "$k" = 'btime' ]; then
    boot_time=$v
    break
  fi
done < /proc/stat
hz=$(getconf CLK_TCK)
printf 'AGENT_DECK_RELOAD_V1\000%s\000%s\000%s\000' "$boot_id" "$boot_time" "$hz"
for directory in /proc/[0-9]*; do
  name=''
  IFS= read -r name < "$directory/comm" 2>/dev/null || continue
  owner=''
  while read -r k u1 u2 _; do
    if [ "$k" = 'Uid:' ]; then
      owner="$u1:$u2"
      break
    fi
  done < "$directory/status" 2>/dev/null || continue
  [ "$owner" = "$uid:$uid" ] || continue
  exe=$(readlink "$directory/exe" 2>/dev/null) || exe=''
  if [ -n "$exe" ]; then name=${exe##*/}; name=${name%' (deleted)'}; fi
  case "$name" in codex|claude|node|code|code-insiders|cursor|bash|sh|dash|zsh|fish|pwsh) ;; *) continue ;; esac
  pid=${directory##*/}
  IFS= read -r before < "$directory/stat" 2>/dev/null || continue
  command=$(base64 2>/dev/null < "$directory/cmdline") || command=''
  output=$(readlink "$directory/fd/1" 2>/dev/null) || output=''
  case "$output" in pipe:*|socket:*) output_kind=pipe ;; '') output_kind=unknown ;; /dev/pts/*|/dev/tty*) output_kind=terminal ;; *) output_kind=file ;; esac
  origin=''
  if [ "$name" = claude ]; then origin=$(grep -azm1 '^CLAUDE_CODE_ENTRYPOINT=claude-vscode$' "$directory/environ" 2>/dev/null | tr -d '\000') || origin=''; fi
  [ "$origin" != 'CLAUDE_CODE_ENTRYPOINT=claude-vscode' ] || origin=claude-vscode
  started=''
  case "$name" in codex) started=$(ps -o lstart= -p "$pid" 2>/dev/null) || started='' ;; esac
  IFS= read -r after < "$directory/stat" 2>/dev/null || continue
  printf 'P\000%s\000%s\000%s\000%s\000%s\000%s\000%s\000%s\000%s\000' "$pid" "$name" "$exe" "$before" "$command" "$started" "$after" "$output_kind" "$origin"
done
printf 'AGENT_DECK_RELOAD_END\000'
`
